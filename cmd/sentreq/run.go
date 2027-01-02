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
	"net/url"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Prateeks16/sentreq/internal/api"
	"github.com/Prateeks16/sentreq/internal/breakpoints"
	"github.com/Prateeks16/sentreq/internal/ca"
	"github.com/Prateeks16/sentreq/internal/engine"
	"github.com/Prateeks16/sentreq/internal/loopback"
	"github.com/Prateeks16/sentreq/internal/mcp"
	"github.com/Prateeks16/sentreq/internal/modelapi"
	"github.com/Prateeks16/sentreq/internal/network"
	"github.com/Prateeks16/sentreq/internal/openapi"
	"github.com/Prateeks16/sentreq/internal/osint"
	"github.com/Prateeks16/sentreq/internal/redact"
	"github.com/Prateeks16/sentreq/internal/rules"
	"github.com/Prateeks16/sentreq/internal/shell"
	"github.com/Prateeks16/sentreq/internal/store"
)

// settings are the flags that the commands with a proxy have in common.
type settings struct {
	listen             string
	api                string
	unmask             []string
	systemProxy        bool
	verbose            bool
	maxMemory, maxDisk string
	passthrough        string
	noAutoPassthrough  bool
	upstream           string
	upstreamBypass     string
	rules              string
	allowChanges       bool
	prices             string
	network            string
	networkHosts       string
	openapi            string
	openapiHosts       string
}

func (s *settings) register(flags *flag.FlagSet) {
	flags.StringVar(&s.listen, "listen", defaultListen, "`address` of the proxy, on this machine only")
	flags.StringVar(&s.api, "api", defaultAPI, "`address` of the web UI, the API and the MCP server, on this machine only")
	flags.BoolVar(&s.systemProxy, "system-proxy", false, "make browsers and other programs of this user use the proxy, until sentreq ends")
	flags.BoolVar(&s.allowChanges, "allow-changes", false, "give agents tools that change traffic: mock and change responses, and send captured requests again")
	flags.StringVar(&s.openapi, "openapi", "", "compare requests with the OpenAPI description in this `file`, and show what breaks it")
	flags.StringVar(&s.openapiHosts, "openapi-hosts", "", "comma-separated hosts or *.domain patterns that -openapi is for, besides the servers in the file and this machine")
	s.registerCapture(flags)
	s.registerPrices(flags)
	s.registerOutput(flags)
}

func (s *settings) registerPrices(flags *flag.FlagSet) {
	flags.StringVar(&s.prices, "prices", "", "add or replace list prices of language models with those in this JSON `file`")
}

func (s *settings) registerOutput(flags *flag.FlagSet) {
	flags.BoolVar(&s.verbose, "v", false, "log everything the proxy engine does")
	flags.Func("unmask", "do not mask the value of the header or field with this `name`, such as X-Api-Key; can be repeated",
		func(name string) error {
			s.unmask = append(s.unmask, name)
			return nil
		})
}

func (s *settings) registerCapture(flags *flag.FlagSet) {
	flags.StringVar(&s.maxMemory, "max-memory", "1GB", "memory cap for retained sessions in bytes or KB, MB, GB")
	flags.StringVar(&s.maxDisk, "max-disk", "4GB", "disk cap for retained bodies in bytes or KB, MB, GB")
	flags.StringVar(&s.passthrough, "passthrough", "", "comma-separated hosts or *.domain patterns to tunnel")
	flags.StringVar(&s.upstream, "upstream", "", "send everything through another proxy at this `address`, http://user:password@host:port; the variable "+upstreamVariable+" does the same, and keeps the password out of the command line")
	flags.StringVar(&s.upstreamBypass, "upstream-bypass", "", "comma-separated hosts or *.domain patterns to reach without the upstream proxy")
	flags.StringVar(&s.rules, "rules", "", "start with the rules in this `file`, as the web UI exports them")
	flags.StringVar(&s.network, "network", "", "simulate a slow `network`: offline, slow-3g, 3g, slow-4g, or numbers in ms and kbit/s such as delay=300,down=1000,up=500")
	flags.StringVar(&s.networkHosts, "network-hosts", "", "comma-separated hosts or *.domain patterns that -network slows down; all by default")
	flags.BoolVar(&s.noAutoPassthrough, "no-auto-passthrough", false, "keep trying to decrypt hosts after a client rejects TLS")
}

// upstreamVariable is for the password of the upstream proxy. Everybody on this
// machine can see the command line of a program, but not its variables.
const upstreamVariable = "SENTREQ_UPSTREAM"

// upstreamProxy returns the upstream proxy, or nil if the user wants none.
func (s settings) upstreamProxy() (*url.URL, error) {
	name, text := "-upstream", s.upstream
	if text == "" {
		name, text = upstreamVariable, os.Getenv(upstreamVariable)
	}
	if text == "" {
		return nil, nil
	}
	proxy, err := engine.ParseUpstream(text)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return proxy, nil
}

// slowNetwork returns the simulated network, which slows nothing without the flag.
func (s settings) slowNetwork() (*network.Network, error) {
	simulated := network.New()
	if s.network == "" {
		if s.networkHosts != "" {
			return nil, errors.New("-network-hosts needs -network")
		}
		return simulated, nil
	}
	wanted, err := network.Parse(s.network, s.networkHosts)
	if err == nil {
		_, err = simulated.Set(wanted)
	}
	if err != nil {
		return nil, fmt.Errorf("-network: %w", err)
	}
	return simulated, nil
}

// modelPrices returns the list prices, with the changes of the user.
func (s settings) modelPrices() (*modelapi.Prices, error) {
	if s.prices == "" {
		return modelapi.NewPrices(), nil
	}
	prices, err := modelapi.LoadPrices(s.prices)
	if err != nil {
		return nil, fmt.Errorf("-prices: %w", err)
	}
	return prices, nil
}

// description returns the OpenAPI file of the user, or nil without one.
func (s settings) description() (*openapi.Description, error) {
	if s.openapi == "" {
		if s.openapiHosts != "" {
			return nil, errors.New("-openapi-hosts needs -openapi")
		}
		return nil, nil
	}
	path, err := filepath.Abs(s.openapi)
	if err != nil {
		return nil, fmt.Errorf("-openapi: %w", err)
	}
	described := &openapi.Description{Files: new(openapi.Files), Path: path, Hosts: openapi.Hosts{Patterns: strings.Split(s.openapiHosts, ",")}}
	if _, err := described.Files.Open(path); err != nil {
		return nil, fmt.Errorf("-openapi: %w", err)
	}
	return described, nil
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

// capture is the part of sentreq that records: the proxy, and the store that
// it fills.
type capture struct {
	sessions           *store.Store
	proxy              *engine.Engine
	proxyListener      net.Listener
	rules              *rules.Set
	breakpoints        *breakpoints.List
	network            *network.Network
	ca                 *ca.CA
	restoreMemoryLimit func()
}

// newCapture prepares the proxy and opens its port.
func newCapture(s settings) (result *capture, err error) {
	engine.SetVerbose(s.verbose)
	// First, so that a mistake in the file stops us before anything has started.
	ruleSet := rules.NewSet(redact.New(s.unmask))
	if s.rules != "" {
		if err := ruleSet.Load(s.rules); err != nil {
			return nil, fmt.Errorf("-rules: %w", err)
		}
	}
	simulated, err := s.slowNetwork()
	if err != nil {
		return nil, err
	}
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
	upstream, err := s.upstreamProxy()
	if err != nil {
		return nil, err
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
	paused := breakpoints.NewList() // newApp opens it, together with the web UI
	proxy, err := engine.New(engine.Options{
		CA: authority, Store: sessions, Passthrough: patterns, NoAutoPassthrough: s.noAutoPassthrough,
		Upstream: upstream, UpstreamBypass: strings.Split(s.upstreamBypass, ","), Rules: ruleSet,
		Breakpoints: paused, Network: simulated,
	})
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			proxy.Close()
		}
	}()
	proxyListener, err := loopback.Listen(s.listen)
	if err != nil {
		return nil, fmt.Errorf("-listen: %w", err)
	}
	if upstream != nil && engine.PointsTo(upstream, proxyListener.Addr()) {
		proxyListener.Close()
		return nil, fmt.Errorf("the upstream proxy is this sentreq itself, at %s", proxyListener.Addr())
	}
	return &capture{
		sessions:           sessions,
		proxy:              proxy,
		proxyListener:      proxyListener,
		rules:              ruleSet,
		breakpoints:        paused,
		network:            simulated,
		ca:                 authority,
		restoreMemoryLimit: setMemoryLimit(maxMemory),
	}, nil
}

func (c *capture) close() {
	c.proxyListener.Close()
	c.sessions.Close()
	c.restoreMemoryLimit()
}

// app is a complete sentreq: the proxy, and one web server for the UI, the
// API and MCP.
type app struct {
	*capture
	api         *http.Server
	apiListener net.Listener
	mcp         *sdk.Server

	description    *openapi.Description // or nil
	agentsMayWrite bool                 // see -allow-changes
}

// newApp prepares the proxy and servers. It owns apiListener even if setup fails.
func newApp(s settings, apiListener net.Listener) (*app, error) {
	prices, err := s.modelPrices()
	if err != nil {
		apiListener.Close()
		return nil, err
	}
	described, err := s.description()
	if err != nil {
		apiListener.Close()
		return nil, err
	}
	proxy, err := newCapture(s)
	if err != nil {
		apiListener.Close()
		return nil, err
	}
	proxy.rules.Reserve(proxy.proxyListener.Addr().String(), apiListener.Addr().String())
	proxy.proxy.Protect(apiListener.Addr())
	proxy.breakpoints.Open()
	mask := redact.New(s.unmask)
	models := modelapi.NewReader(prices)
	mcpServer := mcp.NewServer(mcp.Options{
		Source:   proxy.sessions,
		Redactor: mask,
		Models:   models,
		ProxyURL: "http://" + proxy.proxyListener.Addr().String(),
		CertPath: proxy.ca.CertPath(),

		Description: described,

		AllowChanges: s.allowChanges,
		Rules:        proxy.rules,
		Replay:       proxy.proxy.Replay,
	})
	return &app{
		capture: proxy,
		api: api.NewServer(api.Options{
			Store: proxy.sessions, MCP: mcp.NewHTTPHandler(mcpServer), Mask: mask,
			Rules: proxy.rules, Send: proxy.proxy.Replay, Breakpoints: proxy.breakpoints, AgentsMayWrite: s.allowChanges, Models: models,
			Network: proxy.network, Description: described,
		}),
		apiListener:    apiListener,
		mcp:            mcpServer,
		description:    described,
		agentsMayWrite: s.allowChanges,
	}, nil
}

// closeListeners also works before serve starts, such as when device setup fails.
func (a *app) closeListeners() {
	a.apiListener.Close()
	a.capture.close()
}

// printAddresses tells the user where everything is.
func (a *app) printAddresses(out io.Writer) {
	fmt.Fprintf(out, "Web UI:         http://%s/\n", a.apiListener.Addr())
	fmt.Fprintf(out, "Proxy:          http://%s\n", a.proxyListener.Addr())
	if upstream := a.proxy.Upstream(); upstream != "" {
		fmt.Fprintf(out, "Upstream proxy: %s\n", upstream)
	}
	fmt.Fprintf(out, "API:            http://%s/api/changes\n", a.apiListener.Addr())
	fmt.Fprintf(out, "MCP server:     http://%s/mcp\n", a.apiListener.Addr())
	fmt.Fprintf(out, "CA certificate: %s\n", a.ca.CertPath())
	if a.description != nil {
		fmt.Fprintf(out, "API description: %s\n", a.description.Path)
	}
	if active, _, _ := a.rules.Changes(); active > 0 {
		fmt.Fprintf(out, "Rules:          %d on, see the web UI\n", active)
	}
	if simulated, _, _ := a.network.Now(); a.network.On() {
		hosts := "all hosts"
		if len(simulated.Hosts) > 0 {
			hosts = strings.Join(simulated.Hosts, ", ")
		}
		fmt.Fprintf(out, "Network:        simulated for %s: %s\n", hosts, simulated)
	}
	if a.agentsMayWrite {
		fmt.Fprintln(out, "Agents:         can change traffic and send captured requests again (-allow-changes)")
	}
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
		step("HTTPS", "sentreq trust")
	}
	command := "sentreq env"
	if s.listen != defaultListen {
		command += " -listen " + s.listen
	}
	step("Terminal", shell.Usage(shellName, command))
	if !s.systemProxy {
		step("Browsers", "sentreq start -system-proxy")
	}
	step("MCP client", "let it run \"sentreq mcp\", or connect it to http://"+s.api+"/mcp")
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
