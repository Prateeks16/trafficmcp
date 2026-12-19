package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Prateeks16/trafficmcp/internal/api"
	"github.com/Prateeks16/trafficmcp/internal/ca"
	"github.com/Prateeks16/trafficmcp/internal/engine"
	"github.com/Prateeks16/trafficmcp/internal/loopback"
	"github.com/Prateeks16/trafficmcp/internal/mcp"
	"github.com/Prateeks16/trafficmcp/internal/osint"
	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/shell"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// settings are the flags that "start" and "mcp" have in common.
type settings struct {
	listen             string
	api                string
	unmask             []string
	systemProxy        bool
	verbose            bool
	maxMemory, maxDisk string
	passthrough        string
	noAutoPassthrough  bool
}

func (s *settings) register(flags *flag.FlagSet) {
	flags.StringVar(&s.listen, "listen", defaultListen, "`address` of the proxy, on this machine only")
	flags.StringVar(&s.api, "api", defaultAPI, "`address` of the web UI, the API and the MCP server, on this machine only")
	flags.BoolVar(&s.systemProxy, "system-proxy", false, "make browsers and other programs of this user use the proxy, until trafficmcp ends")
	s.registerCapture(flags)
	flags.BoolVar(&s.verbose, "v", false, "log everything the proxy engine does")
	flags.Func("unmask", "show agents the value of the header or field with this `name`, such as X-Api-Key; can be repeated",
		func(name string) error {
			s.unmask = append(s.unmask, name)
			return nil
		})
}

func (s *settings) registerCapture(flags *flag.FlagSet) {
	flags.StringVar(&s.maxMemory, "max-memory", "1GB", "memory cap for retained sessions in bytes or KB, MB, GB")
	flags.StringVar(&s.maxDisk, "max-disk", "4GB", "disk cap for retained bodies in bytes or KB, MB, GB")
	flags.StringVar(&s.passthrough, "passthrough", "", "comma-separated hosts or *.domain patterns to tunnel")
	flags.BoolVar(&s.noAutoPassthrough, "no-auto-passthrough", false, "keep trying to decrypt hosts after a client rejects TLS")
}

func readCap(text string, fallback int64) (int64, error) {
	if text == "" {
		return fallback, nil
	}
	value := strings.ToUpper(strings.TrimSpace(text))
	var shift uint
	for _, unit := range []string{"GB", "MB", "KB"} {
		if before, found := strings.CutSuffix(value, unit); found {
			shift = map[string]uint{"GB": 30, "MB": 20, "KB": 10}[unit]
			value = strings.TrimSpace(before)
			break
		}
	}
	n, err := strconv.ParseUint(value, 10, 63-int(shift))
	if err != nil {
		return 0, fmt.Errorf("invalid size %q", text)
	}
	return int64(n << shift), nil
}

// setMemoryLimit gives the collector room for active traffic and runtime
// allocations in addition to the sessions that count against the store cap.
func setMemoryLimit(maxMemory int64) func() {
	if _, set := os.LookupEnv("GOMEMLIMIT"); set {
		return func() {}
	}
	headroom := maxMemory/4 + 32<<20
	limit := int64(math.MaxInt64)
	if maxMemory <= limit-headroom {
		limit = maxMemory + headroom
	}
	previous := debug.SetMemoryLimit(limit)
	return func() { debug.SetMemoryLimit(previous) }
}

// app is a complete trafficmcp: the proxy, and one web server for the UI, the
// API and MCP.
type app struct {
	sessions           *store.Store
	proxy              *engine.Engine
	proxyListener      net.Listener
	api                *http.Server
	apiListener        net.Listener
	mcp                *sdk.Server
	ca                 *ca.CA
	restoreMemoryLimit func()
}

// newApp prepares the proxy and servers. It owns apiListener even if setup fails.
func newApp(s settings, apiListener net.Listener) (result *app, err error) {
	defer func() {
		if err != nil {
			apiListener.Close()
		}
	}()
	engine.SetVerbose(s.verbose)
	authority, err := openCA()
	if err != nil {
		return nil, err
	}
	maxMemory, err := readCap(s.maxMemory, store.DefaultMaxBodyBytes)
	if err != nil {
		return nil, fmt.Errorf("-max-memory: %w", err)
	}
	maxDisk, err := readCap(s.maxDisk, store.DefaultMaxDisk)
	if err != nil {
		return nil, fmt.Errorf("-max-disk: %w", err)
	}
	patterns, err := engine.Passthrough(filepath.Join(filepath.Dir(authority.CertPath()), "passthrough.txt"), s.passthrough)
	if err != nil {
		return nil, fmt.Errorf("read passthrough.txt: %w", err)
	}
	sessions, err := store.Open(maxMemory, maxDisk)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			sessions.Close()
		}
	}()
	proxy, err := engine.New(engine.Options{
		CA: authority, Store: sessions, Passthrough: patterns, NoAutoPassthrough: s.noAutoPassthrough,
	})
	if err != nil {
		return nil, err
	}
	proxyListener, err := loopback.Listen(s.listen)
	if err != nil {
		return nil, fmt.Errorf("-listen: %w", err)
	}

	mask := redact.New(s.unmask)
	mcpServer := mcp.NewServer(mcp.Options{
		Source:   sessions,
		Redactor: mask,
		ProxyURL: "http://" + proxyListener.Addr().String(),
		CertPath: authority.CertPath(),
	})
	return &app{
		sessions:           sessions,
		proxy:              proxy,
		proxyListener:      proxyListener,
		api:                api.NewServer(sessions, mcp.NewHTTPHandler(mcpServer), mask),
		apiListener:        apiListener,
		mcp:                mcpServer,
		ca:                 authority,
		restoreMemoryLimit: setMemoryLimit(maxMemory),
	}, nil
}

// closeListeners also works before serve starts, such as when device setup fails.
func (a *app) closeListeners() {
	a.proxyListener.Close()
	a.apiListener.Close()
	a.sessions.Close()
	a.restoreMemoryLimit()
}

// printAddresses tells the user where everything is.
func (a *app) printAddresses(out io.Writer) {
	fmt.Fprintf(out, "Web UI:         http://%s/\n", a.apiListener.Addr())
	fmt.Fprintf(out, "Proxy:          http://%s\n", a.proxyListener.Addr())
	fmt.Fprintf(out, "API:            http://%s/api/changes\n", a.apiListener.Addr())
	fmt.Fprintf(out, "MCP server:     http://%s/mcp\n", a.apiListener.Addr())
	fmt.Fprintf(out, "CA certificate: %s\n", a.ca.CertPath())
}

// trusted reports whether the system trusts our CA. If it cannot tell, the
// answer is no, and the user gets to see how to change that.
func (a *app) trusted() bool {
	trusted, err := osint.SystemTrust().Contains(a.ca.GetRootCA())
	return err == nil && trusted
}

// nextSteps tells the user how to get traffic into the proxy.
func nextSteps(trusted bool, s settings, shellName string) string {
	var out strings.Builder
	step := func(purpose, action string) { fmt.Fprintf(&out, "  %-14s %s\n", purpose+":", action) }

	out.WriteString("\nNext steps:\n")
	if !trusted {
		step("HTTPS", "trafficmcp trust")
	}
	command := "trafficmcp env"
	if s.listen != defaultListen {
		command += " -listen " + s.listen
	}
	step("Terminal", shell.Usage(shellName, command))
	if !s.systemProxy {
		step("Browsers", "trafficmcp start -system-proxy")
	}
	step("MCP client", "let it run \"trafficmcp mcp\", or connect it to http://"+s.api+"/mcp")
	out.WriteString("\n")
	return out.String()
}

// serve runs the proxy and the API until ctx ends, or until one of them fails.
func (a *app) serve(ctx context.Context) error {
	// Room for both results, so that neither goroutine blocks forever.
	failed := make(chan error, 2)
	go func() { failed <- a.proxy.Serve(a.proxyListener) }()
	go func() { failed <- a.api.Serve(a.apiListener) }()

	select {
	case err := <-failed:
		a.proxy.Close()
		a.api.Close()
		return err
	case <-ctx.Done():
		return errors.Join(a.proxy.Close(), a.api.Close())
	}
}
