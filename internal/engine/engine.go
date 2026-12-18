// Package engine runs the proxy itself. go-mitmproxy does the network work
// (HTTP, CONNECT tunnels, TLS on both sides), and a capture addon copies every
// finished exchange into the store.
//
// Not captured, because go-mitmproxy has no hook that reports them: an HTTPS
// server whose certificate is not trusted, and a client that rejects our CA.
// Both only appear in the log. WebSocket connections work but are not stored.
//
// Known limit of go-mitmproxy 1.9.6: an HTTPS address with an IP instead of a
// name, such as https://1.1.1.1/, always fails. It checks the certificate
// against the name in the TLS handshake, and clients send none for an IP.
package engine

import (
	"net"
	"net/http"
	"net/url"

	"github.com/lqqyt2423/go-mitmproxy/cert"
	"github.com/lqqyt2423/go-mitmproxy/proxy"

	"github.com/Prateeks16/trafficmcp/internal/store"
)

// maxBuffered is the largest body that is held back until it is complete.
// The proxy passes bigger ones on piece by piece, and the store then gets only
// the first maxBuffered bytes.
const maxBuffered = 5 << 20 // 5 MB

// Options configures an Engine. CA and Store are required.
type Options struct {
	CA    cert.CA
	Store *store.Store

	// InsecureUpstream turns off certificate checks for the servers the proxy
	// connects to. It exists for tests that run their own HTTPS server.
	InsecureUpstream bool
}

// Engine is a proxy that stores what passes through it.
type Engine struct {
	proxy *proxy.Proxy
}

// New prepares an engine. Serve starts it.
func New(opts Options) (*Engine, error) {
	p, err := proxy.NewProxy(&proxy.Options{
		StreamLargeBodies: maxBuffered,
		SslInsecure:       opts.InsecureUpstream,
		NewCaFunc:         func() (cert.CA, error) { return opts.CA, nil },
	})
	if err != nil {
		return nil, err
	}
	// By default, go-mitmproxy obeys HTTP_PROXY and HTTPS_PROXY. Those often
	// point at this very proxy, which would then call itself without end.
	p.SetUpstreamProxy(func(*http.Request) (*url.URL, error) { return nil, nil })
	p.AddAddon(&capture{store: opts.Store})
	return &Engine{proxy: p}, nil
}

// Serve accepts proxy clients on ln until Close is called. Like
// http.Server.Serve, it always returns an error: http.ErrServerClosed after Close.
func (e *Engine) Serve(ln net.Listener) error {
	return e.proxy.Serve(ln)
}

// Close stops the engine.
func (e *Engine) Close() error {
	return e.proxy.Close()
}
