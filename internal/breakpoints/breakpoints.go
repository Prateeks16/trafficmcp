// Package breakpoints has the list of the exchanges that wait until somebody
// lets them go on. Package engine puts them in and does the waiting, and package
// api lets the user decide.
//
// Many things can end a wait: the user, the time limit, a client that leaves, a
// rule that is turned off, or the end of trafficmcp. Exactly one of them counts,
// the first. Whoever comes later hears that nothing waits any more.
package breakpoints

import (
	"cmp"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"time"
)

// These are the parts of an exchange that can wait.
const (
	Request  = "request"
	Response = "response"
)

// How many exchanges can wait at the same time. Each of them has a connection
// and up to 1 MB of its body in memory. The requests of agents have a limit of
// their own, so that they cannot take the places of all others.
const (
	MaxWaiting  = 100
	maxOfAgents = 10
)

// Message is the request or the response that waits. Nobody changes one that is
// in the list.
type Message struct {
	Method string   // of a request
	URL    *url.URL // of a request
	Status int      // of a response
	Header http.Header
	Body   []byte

	// Streams says that the body does not wait but passes piece by piece later,
	// so that only the rest can be edited. Body is empty then.
	Streams bool
}

// Action is what happens to a message that waits.
type Action int

const (
	Continue Action = iota // as it is
	Edit                   // with the new Message
	Answer                 // the client gets the new Message, and the server nothing
	Drop                   // ends the exchange; the client gets no answer
)

// Decision ends a wait.
type Decision struct {
	Action  Action
	Message Message // for Edit and Answer
	Reason  string  // why, if the user has not decided it
}

// Waiting is one exchange in the list. It stays there until it is finished, since
// after its request, its response can wait too.
type Waiting struct {
	ID      uint64    // of its session in the store
	Part    string    // Request or Response, or "" while it goes on
	Rule    string    // the name of the rule that stopped it
	Until   time.Time // the end of the time limit
	Message Message

	decided chan Decision
}

// List is safe for concurrent use. A new one is closed: nothing can wait until
// Open says that there is somebody to let it go on.
type List struct {
	mu      sync.Mutex
	open    bool
	places  int // taken, also by those that are not in all yet
	agents  int // of these
	all     map[uint64]*Waiting
	changed chan struct{} // closed at the next change
	closed  chan struct{} // closed by Close
}

// NewList returns an empty list that is closed.
func NewList() *List {
	return &List{all: make(map[uint64]*Waiting), changed: make(chan struct{}), closed: make(chan struct{})}
}

// Open lets exchanges wait from now on.
func (l *List) Open() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.open = true
}

// Close ends all waits, for the end of the program. Nothing waits after it.
func (l *List) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.open = false
	select {
	case <-l.closed:
	default:
		close(l.closed)
	}
}

// Closed returns a channel that is closed by Close.
func (l *List) Closed() <-chan struct{} { return l.closed }

// Enter takes a place in the list, or says why there is none. Leave gives it back.
func (l *List) Enter(agent bool) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case !l.open:
		return errors.New("there is no web UI in which somebody could let it go on")
	case l.places >= MaxWaiting:
		return errors.New("too many others waited already")
	case agent && l.agents >= maxOfAgents:
		return errors.New("too many requests of agents waited already")
	}
	l.places++
	if agent {
		l.agents++
	}
	return nil
}

// Leave gives a place back that Enter has taken.
func (l *List) Leave(agent bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.places--
	if agent {
		l.agents--
	}
}

// Wait puts a message into the list. The channel gets exactly one decision, from
// Decide or from ContinueAll.
func (l *List) Wait(w Waiting) <-chan Decision {
	l.mu.Lock()
	defer l.mu.Unlock()
	w.decided = make(chan Decision, 1)
	l.all[w.ID] = &w
	l.tell()
	return w.decided
}

// ErrNotWaiting means that a decision came too late.
var ErrNotWaiting = errors.New("this does not wait any more")

// Decide ends the wait of one part of an exchange, if it still waits. The part
// has to be given, because the response can wait by the time somebody decides
// about the request.
func (l *List) Decide(id uint64, part string, d Decision) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	w := l.all[id]
	if w == nil || w.Part != part || part == "" {
		return ErrNotWaiting
	}
	l.settle(w, d)
	return nil
}

// ContinueAll lets everything go on that waits now, and returns how many it was.
func (l *List) ContinueAll() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	count := 0
	for _, w := range l.all {
		if w.Part != "" {
			l.settle(w, Decision{Action: Continue})
			count++
		}
	}
	return count
}

// settle makes a decision count. It takes the part out of sight at once, so there
// is no second one. The caller holds mu.
func (l *List) settle(w *Waiting, d Decision) {
	// Readers have copies, but a new value also lets the old body go.
	l.all[w.ID] = &Waiting{ID: w.ID}
	w.decided <- d
	l.tell()
}

// Finish takes an exchange out of the list, when it is complete in the store.
func (l *List) Finish(id uint64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.all, id)
	l.tell()
}

// tell wakes up those who wait for a change. The caller holds mu.
func (l *List) tell() {
	close(l.changed)
	l.changed = make(chan struct{})
}

// Get returns an exchange that waits.
func (l *List) Get(id uint64) (Waiting, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if w := l.all[id]; w != nil && w.Part != "" {
		return *w, true
	}
	return Waiting{}, false
}

// All returns the exchanges that are not finished, in the order of their IDs, and
// a channel that is closed when there is a change.
func (l *List) All() ([]Waiting, <-chan struct{}) {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]Waiting, 0, len(l.all))
	for _, w := range l.all {
		out = append(out, *w)
	}
	slices.SortFunc(out, func(a, b Waiting) int { return cmp.Compare(a.ID, b.ID) })
	return out, l.changed
}
