package store

import (
	"bytes"
	"iter"
	"slices"
	"time"
)

// A WebSocket connection can stay open for hours and carry any number of
// messages. So the store keeps only the newest ones of each connection.
const (
	MaxMessage      = 64 << 10 // bytes to keep of one message
	maxMessages     = 1000
	maxMessageBytes = 1 << 20 // of all messages of a connection together
)

// messageOverhead is what a message needs next to its data.
const messageOverhead = 64

// Message is one message of a WebSocket connection.
type Message struct {
	Time       time.Time
	FromClient bool // sent by the client, not received
	Binary     bool // else it is text
	Size       int64
	Data       []byte // the first MaxMessage bytes at most
}

// WebSocket is what went over a WebSocket connection until now.
//
// While the connection is open, messages keep coming. But a value that the store
// has handed out never changes: every message makes a new one. Read-only, like
// all that is shared between copies of a session.
type WebSocket struct {
	Messages []Message // the newest ones, oldest first

	// These count all messages, also those that are no longer in Messages.
	Sent, Received           int64
	SentBytes, ReceivedBytes int64

	Open        bool
	CloseCode   int // as in RFC 6455; 1006 means that the connection just broke
	CloseReason string

	kept    int64 // bytes of data in Messages
	dropped int64 // bytes of data in front of Messages, in the same array
}

// add returns a WebSocket that has one more message.
func (w WebSocket) add(m Message) *WebSocket {
	if m.FromClient {
		w.Sent++
		w.SentBytes += m.Size
	} else {
		w.Received++
		w.ReceivedBytes += m.Size
	}
	m.Data = bytes.Clone(m.Data[:min(len(m.Data), MaxMessage)])
	w.kept += int64(len(m.Data))

	// append can write into the array that readers of older values share. That
	// is safe: it writes behind the end of their slices, where they never look.
	w.Messages = append(w.Messages, m)
	for len(w.Messages) > maxMessages || w.kept > maxMessageBytes {
		size := int64(len(w.Messages[0].Data))
		w.kept -= size
		w.dropped += size
		w.Messages = w.Messages[1:]
	}
	// For the same reason, the old messages in front cannot be cleared. A new
	// array without them lets the memory go when the last reader is done.
	if w.dropped > maxMessageBytes {
		w.Messages = slices.Clone(w.Messages)
		w.dropped = 0
	}
	return &w
}

// First is the number of the first message in Messages. The first message of
// the connection has the number 1.
func (w *WebSocket) First() int64 {
	return w.Sent + w.Received - int64(len(w.Messages)) + 1
}

func (w *WebSocket) memory() int64 {
	if w == nil {
		return 0
	}
	return w.kept + w.dropped + messageOverhead*int64(len(w.Messages)) + int64(len(w.CloseReason))
}

// AddMessage adds a message to the WebSocket connection of a session. It does
// nothing if the session has been dropped.
func (st *Store) AddMessage(id uint64, m Message) {
	st.update(id, func(s *Session) {
		s.WebSocket = s.WebSocket.add(m)
		s.Duration = m.Time.Sub(s.Start)
	})
}

// EndWebSocket records the end of the WebSocket connection of a session.
func (st *Store) EndWebSocket(id uint64, code int, reason string) {
	st.update(id, func(s *Session) {
		ended := *s.WebSocket
		ended.Open, ended.CloseCode, ended.CloseReason = false, code, reason
		s.WebSocket = &ended
		s.Duration = time.Since(s.Start)
	})
}

// SlowWebSocket records what the simulated network did to a WebSocket connection
// since it was stored.
func (st *Store) SlowWebSocket(id uint64, slowed *Slowdown) {
	st.update(id, func(s *Session) { s.Slowed = slowed })
}

// update changes a WebSocket session that is in the store already.
func (st *Store) update(id uint64, change func(*Session)) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if len(st.sessions) == 0 || id < st.sessions[0].ID || id > st.lastID {
		return
	}
	s := &st.sessions[id-st.sessions[0].ID]
	if s.WebSocket == nil {
		return
	}
	before := s.bodyBytes()
	change(s)
	st.bodyBytes += s.bodyBytes() - before
	st.dropOldest()
}

// NewWebSocket returns a closed connection with these messages, within the
// limits. It is for imports.
func NewWebSocket(messages iter.Seq[Message]) *WebSocket {
	w := new(WebSocket)
	for m := range messages {
		w = w.add(m)
	}
	return w
}
