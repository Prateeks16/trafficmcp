package modelapi

import (
	"strings"
	"sync"

	"github.com/Prateeks16/trafficmcp/internal/store"
)

// maxKept is for how many calls a Reader remembers the tokens, at most 1 KB
// each.
const maxKept = 100_000

// Reader decodes calls, and remembers their tokens and cost. The web UI and the
// lists for agents ask for these again and again. It is safe for concurrent use.
type Reader struct {
	prices *Prices

	mu   sync.Mutex
	kept map[uint64]Call // see small, by the ID of the session
}

// NewReader returns a Reader for the sessions of one store.
func NewReader(prices *Prices) *Reader {
	return &Reader{prices: prices, kept: make(map[uint64]Call)}
}

// Read decodes a whole call. It returns false if the session is none.
func (r *Reader) Read(s store.Session) (Call, bool) { return Read(s, r.prices) }

// PricesFrom says when the prices were checked.
func (r *Reader) PricesFrom() string { return r.prices.Date() }

// Usage returns the model, tokens, cost and error of a call, and no texts.
func (r *Reader) Usage(s store.Session) (Call, bool) {
	r.mu.Lock()
	c, ok := r.kept[s.ID]
	r.mu.Unlock()
	if ok {
		return c, true
	}
	c, ok = ReadUsage(s, r.prices)
	if !ok {
		return Call{}, false
	}
	c = small(c)
	if s.Breakpoint == nil || !s.Breakpoint.Open { // else its end is still to come
		r.mu.Lock()
		if len(r.kept) >= maxKept {
			clear(r.kept)
		}
		r.kept[s.ID] = c
		r.mu.Unlock()
	}
	return c, true
}

// small returns what the lists and sums need of a call. The server chooses these
// texts, and could make them very long.
func small(c Call) Call {
	c.Cost.Why = start(c.Cost.Why)
	if c.Usage != nil {
		usage := *c.Usage
		usage.tier = "" // it is in the cost already
		c.Usage = &usage
	}
	return Call{
		Format: c.Format, Provider: start(c.Provider), Model: start(c.Model), Error: start(c.Error),
		Streamed: c.Streamed, Usage: c.Usage, Cost: c.Cost, FirstToken: c.FirstToken,
	}
}

// start returns the first 200 bytes of a text, as a copy: a part of a text would
// keep all of it in memory.
func start(text string) string {
	const limit = 200
	if len(text) > limit {
		text = strings.ToValidUTF8(text[:limit], "") + "..."
	}
	return strings.Clone(text)
}
