// Package engine runs the proxy itself. go-mitmproxy does the network work
// (HTTP, CONNECT tunnels, TLS on both sides), and a capture addon copies every
// finished exchange into the store.
//
// WebSocket connections do not go through go-mitmproxy, see websocket.go.
// Selected HTTPS connections pass through as opaque tunnels. Upstream
// certificate verification failures are only logged.
package engine

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lqqyt2423/go-mitmproxy/cert"
	"github.com/lqqyt2423/go-mitmproxy/proxy"

	"github.com/Prateeks16/trafficmcp/internal/breakpoints"
	"github.com/Prateeks16/trafficmcp/internal/network"
	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/rules"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// Options configures an Engine. CA and Store are required.
type Options struct {
	CA                cert.CA
	Store             *store.Store
	Passthrough       []string
	NoAutoPassthrough bool

	// Upstream is a proxy that all connections to servers go through, except
	// for those to this machine and to the hosts in UpstreamBypass. Those are
	// patterns as in Passthrough.
	Upstream       *url.URL
	UpstreamBypass []string

	// Rules change the traffic. Without them, everything passes as it is.
	Rules *rules.Set

	// Breakpoints is where exchanges wait that a rule pauses. While it is closed,
	// or missing, none of them does.
	Breakpoints *breakpoints.List

	// Network is the simulated one that all exchanges go through. Without it, they
	// are as fast as they can be.
	Network *network.Network

	// InsecureUpstream turns off certificate checks for the servers the proxy
	// connects to. It exists for tests that run their own HTTPS server.
	InsecureUpstream bool
}

// Engine is a proxy that stores what passes through it.
type Engine struct {
	proxy      *proxy.Proxy
	tunnels    *tunnels
	webSockets *webSockets
	upstream   *upstream
	open       *atomic.Int64 // exchanges that are not in the store yet
	ca         cert.CA

	serving chan struct{} // closed when Serve has set the address
	address net.Addr
	replays *sync.Map // see capture.replays
	guard   *guard

	breakpoints *breakpoints.List
}

// New prepares an engine. Serve starts it.
func New(opts Options) (*Engine, error) {
	p, err := proxy.NewProxy(&proxy.Options{
		StreamLargeBodies: store.SpillThreshold,
		SslInsecure:       opts.InsecureUpstream,
		NewCaFunc:         func() (cert.CA, error) { return opts.CA, nil },
	})
	if err != nil {
		return nil, err
	}
	up := &upstream{proxy: opts.Upstream, bypass: opts.UpstreamBypass, insecure: opts.InsecureUpstream}
	guard := &guard{upstream: up}
	if err := tuneSharedClient(p, up, guard); err != nil {
		return nil, err
	}
	if up.proxy != nil {
		if err := up.startRelay(); err != nil {
			return nil, fmt.Errorf("start the relay to the upstream proxy: %w", err)
		}
	}
	// By default, go-mitmproxy obeys HTTP_PROXY and HTTPS_PROXY. Those often
	// point at this very proxy, which would then call itself without end.
	p.SetUpstreamProxy(func(r *http.Request) (*url.URL, error) {
		if up.uses(r.URL.Host) {
			return up.relay, nil
		}
		return nil, nil
	})
	open := new(atomic.Int64)
	if opts.Rules == nil {
		opts.Rules = rules.NewSet(redact.New(nil))
	}
	if opts.Breakpoints == nil {
		opts.Breakpoints = breakpoints.NewList()
	}
	if opts.Network == nil {
		opts.Network = network.New()
	}
	tunnels := newTunnels(opts.Store, opts.Passthrough)
	tunnels.open, tunnels.upstream, tunnels.rules = open, up, opts.Rules
	tunnels.noAuto, tunnels.network = opts.NoAutoPassthrough, opts.Network
	programs := new(programs)
	tunnels.programs = programs
	webSockets := &webSockets{store: opts.Store, programs: programs, upstream: up, tunnels: tunnels, open: open, insecure: opts.InsecureUpstream}
	inTunnels, err := attackerField[*http.Server](p, "server")
	if err != nil {
		return nil, err
	}
	inTunnels.Handler = webSockets.wrap(inTunnels.Handler)
	// An upload that waits unread, such as a large one at a breakpoint, fills its
	// own buffer and a part of the one of its HTTP/2 connection. By default, each
	// has 1 MB, so the other requests of the client stop too. With these sizes,
	// there is room for all the 100 that one connection can have, and they do not
	// need 100 MB of memory.
	inTunnels.HTTP2 = &http.HTTP2Config{MaxReceiveBufferPerStream: 256 << 10, MaxReceiveBufferPerConnection: 32 << 20}
	// The first Serve of an http.Server completes its settings. go-mitmproxy calls
	// it in the background, while an early HTTP/2 client may already read them. So
	// call it here once, with a listener that has nothing to accept.
	inTunnels.Serve(&oneConn{taken: true})
	// go-mitmproxy means this function for logins. It is the first to see each
	// request, so what it handles never gets to go-mitmproxy.
	p.SetAuthProxy(func(w http.ResponseWriter, r *http.Request) (bool, error) {
		if webSockets.handle(w, r) {
			panic(http.ErrAbortHandler) // as in tunnels.handle
		}
		return tunnels.handle(w, r)
	})
	p.AddAddon(programs)
	p.AddAddon(tunnels)
	p.AddAddon(webSockets)
	replays := new(sync.Map)
	p.AddAddon(&capture{store: opts.Store, upstream: up, open: open, rules: opts.Rules, inTunnels: inTunnels.Handler, replays: replays, tunnelTo: webSockets.tunnelTo, programs: programs, breakpoints: opts.Breakpoints, network: opts.Network})
	return &Engine{
		proxy: p, tunnels: tunnels, webSockets: webSockets, upstream: up, open: open,
		ca: opts.CA, serving: make(chan struct{}), replays: replays, guard: guard,
		breakpoints: opts.Breakpoints,
	}, nil
}

// Serve accepts proxy clients on ln until Close is called. Like
// http.Server.Serve, it always returns an error: http.ErrServerClosed after Close.
// Call it only once.
func (e *Engine) Serve(ln net.Listener) error {
	e.address = ln.Addr()
	e.Protect(e.address)
	close(e.serving)
	return e.proxy.Serve(ln)
}

// Upstream returns the address of the upstream proxy without its password, or ""
// if there is none.
func (e *Engine) Upstream() string {
	if e.upstream.proxy == nil {
		return ""
	}
	return e.upstream.name()
}

// Settle waits until all exchanges are in the store, but not longer than limit.
// It returns how many are still missing.
func (e *Engine) Settle(limit time.Duration) int64 {
	// A request can have arrived without anybody having read it yet. So only
	// believe a zero that lasts for a moment.
	const quiet = 50 * time.Millisecond
	busy := time.Now() // when we last saw an open exchange
	for deadline := busy.Add(limit); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if e.open.Load() > 0 {
			busy = time.Now()
		} else if time.Since(busy) >= quiet {
			break
		}
	}
	return e.open.Load()
}

// Close stops the engine and ends all connections. Exchanges that are still open
// get stored as failed a moment later, see Settle. That is also so for those that
// wait at a breakpoint: they could no longer reach their server or their client.
func (e *Engine) Close() error {
	e.breakpoints.Close()
	e.tunnels.close()
	err := e.proxy.Close()
	e.webSockets.close()
	e.upstream.close()
	return err
}
