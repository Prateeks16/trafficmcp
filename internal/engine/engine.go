// Package engine runs the proxy itself. go-mitmproxy does the network work
// (HTTP, CONNECT tunnels, TLS on both sides), and a capture addon copies every
// finished exchange into the store.
//
// Selected HTTPS connections pass through as opaque tunnels. WebSocket
// messages and upstream certificate verification failures are only logged.
package engine

import (
	"net"
	"net/http"
	"net/url"

	"github.com/lqqyt2423/go-mitmproxy/cert"
	"github.com/lqqyt2423/go-mitmproxy/proxy"

	"github.com/Prateeks16/trafficmcp/internal/store"
)

// Options configures an Engine. CA and Store are required.
type Options struct {
	CA                cert.CA
	Store             *store.Store
	Passthrough       []string
	NoAutoPassthrough bool

	// InsecureUpstream turns off certificate checks for the servers the proxy
	// connects to. It exists for tests that run their own HTTPS server.
	InsecureUpstream bool
}

// Engine is a proxy that stores what passes through it.
type Engine struct {
	proxy   *proxy.Proxy
	tunnels *tunnels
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
	// By default, go-mitmproxy obeys HTTP_PROXY and HTTPS_PROXY. Those often
	// point at this very proxy, which would then call itself without end.
	p.SetUpstreamProxy(func(*http.Request) (*url.URL, error) { return nil, nil })
	if err := tuneSharedClient(p); err != nil {
		return nil, err
	}
	tunnels := newTunnels(opts.Store, opts.Passthrough)
	tunnels.noAuto = opts.NoAutoPassthrough
	p.SetAuthProxy(tunnels.handle)
	p.AddAddon(tunnels)
	p.AddAddon(&capture{store: opts.Store})
	return &Engine{proxy: p, tunnels: tunnels}, nil
}

// Serve accepts proxy clients on ln until Close is called. Like
// http.Server.Serve, it always returns an error: http.ErrServerClosed after Close.
func (e *Engine) Serve(ln net.Listener) error {
	return e.proxy.Serve(ln)
}

// Close stops the engine.
func (e *Engine) Close() error {
	e.tunnels.close()
	return e.proxy.Close()
}
