package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Prateeks16/trafficmcp/internal/api"
	"github.com/Prateeks16/trafficmcp/internal/ca"
	"github.com/Prateeks16/trafficmcp/internal/engine"
	"github.com/Prateeks16/trafficmcp/internal/loopback"
	"github.com/Prateeks16/trafficmcp/internal/mcp"
	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// settings are the flags that "start" and "mcp" have in common.
type settings struct {
	listen  string
	api     string
	unmask  []string
	verbose bool
}

func (s *settings) register(flags *flag.FlagSet) {
	flags.StringVar(&s.listen, "listen", "127.0.0.1:8888", "`address` of the proxy, on this machine only")
	flags.StringVar(&s.api, "api", defaultAPI, "`address` of the web UI, the API and the MCP server, on this machine only")
	flags.BoolVar(&s.verbose, "v", false, "log everything the proxy engine does")
	flags.Func("unmask", "show agents the value of the header or field with this `name`, such as X-Api-Key; can be repeated",
		func(name string) error {
			s.unmask = append(s.unmask, name)
			return nil
		})
}

// app is a complete trafficmcp: the proxy, and one web server for the UI, the
// API and MCP.
type app struct {
	sessions      *store.Store
	proxy         *engine.Engine
	proxyListener net.Listener
	api           *http.Server
	apiListener   net.Listener
	mcp           *sdk.Server
	certPath      string
}

// newApp prepares everything. The caller has already opened the API port, and
// that is what makes sure that this is the only trafficmcp there: of two that
// start at the same time, only one gets the port.
func newApp(s settings, apiListener net.Listener) (*app, error) {
	engine.SetVerbose(s.verbose)
	dir, err := ca.DefaultDir()
	if err != nil {
		return nil, err
	}
	authority, err := ca.Open(dir)
	if err != nil {
		return nil, err
	}
	sessions := store.New(store.DefaultMaxBodyBytes)
	proxy, err := engine.New(engine.Options{CA: authority, Store: sessions})
	if err != nil {
		return nil, err
	}
	proxyListener, err := loopback.Listen(s.listen)
	if err != nil {
		return nil, fmt.Errorf("-listen: %w", err)
	}

	mcpServer := mcp.NewServer(mcp.Options{
		Source:   sessions,
		Redactor: redact.New(s.unmask),
		ProxyURL: "http://" + proxyListener.Addr().String(),
		CertPath: authority.CertPath(),
	})
	return &app{
		sessions:      sessions,
		proxy:         proxy,
		proxyListener: proxyListener,
		api:           api.NewServer(sessions, mcp.NewHTTPHandler(mcpServer)),
		apiListener:   apiListener,
		mcp:           mcpServer,
		certPath:      authority.CertPath(),
	}, nil
}

// printAddresses tells the user where everything is.
func (a *app) printAddresses(out io.Writer) {
	fmt.Fprintf(out, "Web UI:         http://%s/\n", a.apiListener.Addr())
	fmt.Fprintf(out, "Proxy:          http://%s\n", a.proxyListener.Addr())
	fmt.Fprintf(out, "API:            http://%s/api/changes\n", a.apiListener.Addr())
	fmt.Fprintf(out, "MCP server:     http://%s/mcp\n", a.apiListener.Addr())
	fmt.Fprintf(out, "CA certificate: %s\n", a.certPath)
}

// serve runs the proxy and the API until ctx ends, or until one of them fails.
func (a *app) serve(ctx context.Context) error {
	// Room for both results, so that neither goroutine blocks forever.
	failed := make(chan error, 2)
	go func() { failed <- a.proxy.Serve(a.proxyListener) }()
	go func() { failed <- a.api.Serve(a.apiListener) }()

	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
		return errors.Join(a.proxy.Close(), a.api.Close())
	}
}
