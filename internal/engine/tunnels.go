package engine

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lqqyt2423/go-mitmproxy/proxy"

	"github.com/Prateeks16/trafficmcp/internal/hosts"
	"github.com/Prateeks16/trafficmcp/internal/network"
	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/rules"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

type tunnels struct {
	proxy.BaseAddon
	store    *store.Store
	programs *programs
	upstream *upstream
	open     *atomic.Int64 // see Engine.Settle
	rules    *rules.Set
	network  *network.Network
	listed   []string
	active   sync.Map
	noAuto   bool
	now      func() time.Time

	mu        sync.Mutex
	closed    bool
	verified  map[string]bool
	autoUntil map[string]time.Time
}

func newTunnels(st *store.Store, patterns []string) *tunnels {
	return &tunnels{
		store: st, upstream: new(upstream), open: new(atomic.Int64), listed: patterns, now: time.Now,
		rules: rules.NewSet(redact.New(nil)), network: network.New(),
		verified: make(map[string]bool), autoUntil: make(map[string]time.Time),
	}
}

// Passthrough reads the config file and combines it with the list from flags.
func Passthrough(path, list string) ([]string, error) {
	patterns := strings.Split(list, ",")
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return patterns, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	lines := bufio.NewScanner(file)
	for lines.Scan() {
		pattern, _, _ := strings.Cut(lines.Text(), "#")
		patterns = append(patterns, pattern)
	}
	return patterns, lines.Err()
}

func (t *tunnels) reason(host string) string {
	for _, pattern := range t.listed {
		if hosts.Match(host, pattern) {
			return "listed"
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.now().Before(t.autoUntil[host]) {
		return "auto"
	}
	delete(t.autoUntil, host)
	return ""
}

// passes is reason for a "host:port". An automatic passthrough would keep a rule
// from answering, so that does not count while there is such a rule. The list of
// the user counts always.
func (t *tunnels) passes(authority string) string {
	reason := t.reason(hosts.Name(authority))
	if reason == "auto" && t.rules.MayDivert(authority) {
		return ""
	}
	return reason
}

func (t *tunnels) handle(w http.ResponseWriter, r *http.Request) (bool, error) {
	if r.Method != http.MethodConnect {
		return true, nil
	}
	reason := t.passes(r.Host)
	if reason == "" {
		return true, nil
	}
	t.relay(w, r, reason)
	// The hook runs before go-mitmproxy handles CONNECT. After serving it
	// ourselves, use net/http's silent abort to stop that second handler.
	panic(http.ErrAbortHandler)
}

func (t *tunnels) relay(w http.ResponseWriter, r *http.Request, reason string) {
	started := time.Now()
	s := store.Session{Method: r.Method, URL: r.Host, Proto: r.Proto, Start: started, TunnelReason: reason, Sender: t.programs.at(r.RemoteAddr)}
	slow := &slowdown{network: t.network, host: r.Host}
	t.open.Add(1)
	defer func() {
		s.Duration = time.Since(started)
		slow.describe(&s)
		t.store.Add(s)
		t.open.Add(-1)
	}()
	if err := slow.delay(r.Context()); err != nil {
		s.Error = err.Error()
		http.Error(w, s.Error, http.StatusBadGateway)
		return
	}
	address := r.Host
	if _, _, err := net.SplitHostPort(address); err != nil {
		address = net.JoinHostPort(hosts.Name(address), "443")
	}
	server, err := t.upstream.dial(r.Context(), address)
	if err != nil {
		s.Error = err.Error()
		http.Error(w, "could not connect upstream", http.StatusBadGateway)
		return
	}
	defer server.Close()
	if !t.upstream.uses(address) { // else it is the address of the proxy
		s.ServerIP, _, _ = net.SplitHostPort(server.RemoteAddr().String())
	}
	client, buffered, err := w.(http.Hijacker).Hijack()
	if err != nil {
		s.Error = err.Error()
		http.Error(w, "could not begin tunnel", http.StatusBadGateway)
		return
	}
	defer client.Close()
	if !t.track(client, server) {
		return
	}
	defer t.active.Delete(client)

	if _, err := io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		s.Error = err.Error()
		return
	}
	s.Status = http.StatusOK
	// What is left of a client that hangs up is one piece, so nothing has to end
	// the waiting for it.
	ctx := context.Background()
	fromClient, fromServer := slow.reader(ctx, network.Up, buffered.Reader), slow.reader(ctx, network.Down, server)
	s.RequestSize, s.ResponseSize = pipe(client, fromClient, server, fromServer)
}

func (t *tunnels) track(client, server net.Conn) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return false
	}
	t.active.Store(client, server)
	return true
}

func (t *tunnels) close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closed = true
	t.active.Range(func(key, value any) bool {
		key.(net.Conn).Close()
		value.(net.Conn).Close()
		return true
	})
}
