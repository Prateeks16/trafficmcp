package engine

import (
	"context"
	"io"
	"net/url"
	"runtime"
	"sync"
	"time"

	"github.com/lqqyt2423/go-mitmproxy/proxy"

	"github.com/Prateeks16/trafficmcp/internal/breakpoints"
	"github.com/Prateeks16/trafficmcp/internal/network"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// This file sends exchanges over the simulated network, see package network. It
// slows down two places: a request on its way from here to the server, and a
// response on its way from here to the client. There, HTTP/1.1, HTTP/2 and event
// streams all look the same. Nothing is collected: whoever sends too fast has to
// wait, because nobody reads.

// slowdown is what the network does to one exchange. A nil *slowdown is one that
// is never slowed.
type slowdown struct {
	network *network.Network
	host    string // that the client has asked for

	// Upload and download can happen at the same time.
	mu    sync.Mutex
	last  *network.Link // that slowed it, or nil if none did
	added time.Duration // the time that it waited because of them
}

func (s *slowdown) isOn() bool { return s != nil && s.network.For(s.host) != nil }

// wait runs one step on the network that the host has now, and writes down how
// long it took.
func (s *slowdown) wait(step func(*network.Link) error) error {
	if s == nil {
		return nil
	}
	link := s.network.For(s.host)
	if link == nil {
		return nil
	}
	started := time.Now()
	err := step(link)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.last = link
	s.added += time.Since(started)
	return err
}

func (s *slowdown) delay(ctx context.Context) error {
	if err := s.wait(func(link *network.Link) error { return link.Delay(ctx) }); err != nil {
		return err
	}
	return s.checkOnline() // it can have changed during the delay
}

// checkOnline fails if the network is offline now. It is for messages without a body,
// which nothing else would stop.
func (s *slowdown) checkOnline() error {
	return s.wait(func(link *network.Link) error {
		if link.Preset == network.Offline {
			return network.ErrOffline
		}
		return nil
	})
}

// transfer waits as long as a body needs that is complete already.
func (s *slowdown) transfer(ctx context.Context, direction network.Direction, bytes int) error {
	for bytes > 0 && ctx.Err() == nil {
		passed := bytes // all of it, if the network is off
		err := s.wait(func(link *network.Link) error {
			passed = min(bytes, link.Piece(direction))
			return link.Pass(ctx, direction, passed)
		})
		if err != nil {
			return err
		}
		bytes -= passed
	}
	return nil
}

// reader passes on a body as slowly as the network allows. That can change until
// the end of the body.
func (s *slowdown) reader(ctx context.Context, direction network.Direction, source io.Reader) io.Reader {
	if s == nil {
		return source
	}
	return &slowReader{source: source, slowdown: s, direction: direction, ctx: ctx}
}

type slowReader struct {
	source    io.Reader
	slowdown  *slowdown
	direction network.Direction
	ctx       context.Context // ends when nobody wants the body any more
}

func (r *slowReader) Read(p []byte) (int, error) {
	if link := r.slowdown.network.For(r.slowdown.host); link != nil {
		p = p[:min(len(p), link.Piece(r.direction))]
	}
	n, err := r.source.Read(p)
	// The source can have taken long, and the network be another one now.
	if slowed := r.slowdown.transfer(r.ctx, r.direction, n); slowed != nil {
		return 0, slowed
	}
	return n, err
}

// describe writes into the session that it was slowed, so that nobody blames the
// server.
func (s *slowdown) describe(session *store.Session) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.last != nil {
		session.Slowed = &store.Slowdown{Network: s.last.String(), Added: s.added}
	}
}

// isSlow reports whether the network can matter to a flow. While it is off, that is
// all that a small exchange has to ask.
func (c *capture) isSlow(f *proxy.Flow) bool {
	_, was := c.slowdowns.Load(f.Id)
	return was || c.network.On()
}

// slowdownOf returns the slowdown of a flow, and makes one if it has none yet.
func (c *capture) slowdownOf(f *proxy.Flow) *slowdown {
	if found, ok := c.slowdowns.Load(f.Id); ok {
		return found.(*slowdown)
	}
	asked := f.Request.URL
	if r := c.ruledFlow(f); r != nil && r.askedURL != "" { // a rule has led it elsewhere
		if u, err := url.Parse(r.askedURL); err == nil {
			asked = u
		}
	}
	if c.rules.Reserved(asked) {
		return nil // our own page must always be there, to turn this off
	}
	made := &slowdown{network: c.network, host: asked.Host}
	c.slowdowns.Store(f.Id, made)
	return made
}

// slowRequest lets a request wait before anything else happens to it.
func (c *capture) slowRequest(f *proxy.Flow) {
	if !c.isSlow(f) {
		return
	}
	keepClient(f) // its server can get tired of waiting
	if err := c.slowdownOf(f).delay(f.Request.Raw().Context()); err != nil {
		c.drop(f, err.Error())
	}
}

// slowResponse decides, when the head of a response is there, how its body gets
// slow. Best is to pass it on piece by piece, as it would come over the network. But
// some rules need all of it at once. Then it waits as a whole, see slowBody.
func (c *capture) slowResponse(f *proxy.Flow) {
	if !c.isSlow(f) || !c.slowdownOf(f).isOn() {
		return
	}
	if err := c.slowdownOf(f).checkOnline(); err != nil {
		c.drop(f, err.Error())
	}
	if r := c.ruledFlow(f); r == nil || !r.needsResponse(f.Response.StatusCode) {
		f.Stream = true
	}
}

// slowBody waits as long as a body takes that the client gets in one piece.
func (c *capture) slowBody(f *proxy.Flow, body []byte) {
	if !c.isSlow(f) {
		return
	}
	slowdown := c.slowdownOf(f)
	err := slowdown.checkOnline() // it can have waited at a breakpoint
	if err == nil {
		err = slowdown.transfer(f.Request.Raw().Context(), network.Down, len(body))
	}
	if err != nil {
		c.drop(f, err.Error())
	}
}

// needsResponse reports whether a rule has to see the whole body of a response.
func (r *ruled) needsResponse(status int) bool {
	for _, rule := range r.matched {
		if len(rule.Actions.ReplaceInResponse) > 0 && rule.MatchesStatus(status) || stops(rule, breakpoints.Response, status) {
			return true
		}
	}
	return false
}

// lastReader is what go-mitmproxy reads a streamed response from. It takes care of the
// end, where go-mitmproxy makes two mistakes.
type lastReader struct {
	flow *proxy.Flow
	body io.Reader
	err  error // that ended the body
}

func (r *lastReader) Read(p []byte) (int, error) {
	n := 0
	if r.err == nil {
		n, r.err = r.body.Read(p)
	}
	if r.err == nil {
		return n, nil
	}
	// The server can have closed its connection before keepClient. Then go-mitmproxy would
	// hang up on the client too, before that has the end of this answer. It does so only
	// for streams.
	r.flow.Stream = false
	if r.err == io.EOF {
		return n, io.EOF
	}
	if n > 0 {
		return n, nil // the client gets this much, and the next call ends it
	}
	// go-mitmproxy would end the answer as if this was all of it.
	runtime.Goexit() // as in capture.drop
	return 0, r.err
}
