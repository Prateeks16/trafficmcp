// Package store keeps the captured HTTP exchanges ("sessions") and their bodies.
//
// Every session gets an ID when it is added: 1, 2, 3 and so on. The ID is also
// a position in time, so "everything after 12" is all a caller needs to ask to
// see what is new. IDs start again at 1 when the program restarts.
package store

import (
	"context"
	"net/http"
	"os"
	"sync"
	"time"
)

// DefaultMaxBodyBytes is how many bytes of bodies a store keeps by default (1 GB).
const DefaultMaxBodyBytes = 1 << 30

// Session is one finished exchange: a request and, if there was one, its response.
// A WebSocket connection is stored as soon as it is open, and changes until it
// is closed.
//
// The store hands out copies, but the headers and bodies inside them are
// shared, so treat those as read-only.
type Session struct {
	ID       uint64
	Start    time.Time
	Duration time.Duration

	Method string
	URL    string
	Proto  string // as spoken by the client, such as "HTTP/1.1"
	Status int    // 0 when the server never answered

	RequestHeader  http.Header
	ResponseHeader http.Header

	// The bodies are the bytes sent over the wire, so they may be compressed.
	// Large bodies live in files. The sizes count all bytes seen, including
	// bytes that could not be kept.
	RequestBody  []byte
	ResponseBody []byte
	RequestSize  int64
	ResponseSize int64

	WebSocket *WebSocket // nil if this is not a WebSocket connection

	requestFile, responseFile       bodyFile
	Imported                        bool
	RequestDecoded, ResponseDecoded bool
	TunnelReason                    string // listed or auto; sizes are bytes up and down
	ServerIP, Connection            string
	Receive                         time.Duration // time after response headers, if measured
	Decrypted                       bool          // true for HTTPS that the proxy decrypted, false for plain HTTP
	Error                           string        // why the exchange failed, empty if it did not
}

func (s *Session) bodyBytes() int64 {
	return int64(cap(s.RequestBody)+cap(s.ResponseBody)) + s.WebSocket.memory()
}

// Store holds sessions in ID order. It is safe for concurrent use.
type Store struct {
	maxBodyBytes int64
	maxDisk      int64
	dir          string

	mu        sync.RWMutex // guards everything below
	sessions  []Session    // oldest first, with no gaps between IDs
	lastID    uint64
	bodyBytes int64
	diskBytes int64 // includes bodies still being recorded
	closed    bool
	writing   map[*os.File]struct{}
	added     chan struct{} // closed by the next Add, to wake up Wait
}

// New returns an empty store that keeps at most maxBodyBytes of bodies.
func New(maxBodyBytes int64) *Store {
	return &Store{maxBodyBytes: maxBodyBytes, added: make(chan struct{})}
}

// Add stores a session under the next ID and returns that ID.
// It ignores any ID already set on the session.
func (st *Store) Add(s Session) uint64 {
	st.mu.Lock()
	defer st.mu.Unlock()

	if st.closed {
		st.removeFiles(s)
		return 0
	}
	st.lastID++
	s.ID = st.lastID
	st.sessions = append(st.sessions, s)
	st.bodyBytes += st.memorySize(s)
	st.dropOldest()

	// Closing a channel wakes up everyone who waits on it, however many there
	// are. It works only once, so the next Add needs a new channel.
	close(st.added)
	st.added = make(chan struct{})
	return s.ID
}

// dropOldest removes sessions until the bodies fit the cap. The caller holds mu.
func (st *Store) dropOldest() {
	for st.bodyBytes > st.maxBodyBytes && len(st.sessions) > 0 {
		st.dropFirst()
	}
}

func (st *Store) dropFirst() {
	s := st.sessions[0]
	st.bodyBytes -= st.memorySize(s)
	st.removeFiles(s)
	// Clear references before slicing so the old session can be freed.
	st.sessions[0] = Session{}
	st.sessions = st.sessions[1:]
}

func (st *Store) memorySize(s Session) int64 {
	size := s.bodyBytes()
	if st.dir == "" {
		return size
	}
	// Count session and header storage as well, so even empty HTTP traffic
	// and tunnels are bounded. Map and slice overhead is an estimate.
	size += int64(512 + len(s.URL) + len(s.Error) + len(s.Method) + len(s.Proto))
	for _, headers := range []http.Header{s.RequestHeader, s.ResponseHeader} {
		for name, values := range headers {
			size += int64(64 + len(name))
			for _, value := range values {
				size += int64(16 + len(value))
			}
		}
	}
	return size
}

func (st *Store) removeFiles(s Session) {
	for _, file := range []bodyFile{s.requestFile, s.responseFile} {
		if file.path != "" {
			os.Remove(file.path)
			st.diskBytes -= file.size
		}
	}
}

// Get returns the session with this ID. It reports false if there is none,
// because the ID was never used or the session has been dropped.
func (st *Store) Get(id uint64) (Session, bool) {
	st.mu.RLock()
	defer st.mu.RUnlock()

	if len(st.sessions) == 0 || id < st.sessions[0].ID || id > st.lastID {
		return Session{}, false
	}
	// IDs have no gaps, so the distance from the first one is the index.
	return st.sessions[id-st.sessions[0].ID], true
}

// Since returns every stored session with an ID greater than seq, oldest first.
func (st *Store) Since(seq uint64) []Session {
	st.mu.RLock()
	defer st.mu.RUnlock()

	if len(st.sessions) == 0 || seq >= st.lastID {
		return nil
	}
	skip := uint64(0)
	if first := st.sessions[0].ID; seq >= first {
		skip = seq - first + 1
	}
	// Copy, because dropOldest clears elements of the original in place.
	return append([]Session(nil), st.sessions[skip:]...)
}

// Usage reports retained memory and disk bytes. Disk includes open recordings.
func (st *Store) Usage() (memory, disk int64) {
	st.mu.RLock()
	defer st.mu.RUnlock()
	return st.bodyBytes, st.diskBytes
}

// LastID returns the newest ID given out so far, or 0 if nothing was added.
func (st *Store) LastID() uint64 {
	st.mu.RLock()
	defer st.mu.RUnlock()
	return st.lastID
}

// Wait blocks until there is a session with an ID greater than seq. It returns
// nil then, or the error of ctx if that ends first.
func (st *Store) Wait(ctx context.Context, seq uint64) error {
	for {
		// Read both under one lock. Otherwise an Add in between would go
		// unnoticed, and we would wait for the one after it.
		st.mu.RLock()
		lastID, added := st.lastID, st.added
		st.mu.RUnlock()

		if lastID > seq {
			return nil
		}
		select {
		case <-added:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
