package engine

import (
	"bufio"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/lqqyt2423/go-mitmproxy/proxy"

	"github.com/Prateeks16/trafficmcp/internal/store"
)

type tunnels struct {
	proxy.BaseAddon
	store  *store.Store
	listed []string
	active sync.Map
	noAuto bool
	now    func() time.Time

	mu        sync.Mutex
	closed    bool
	verified  map[string]bool
	autoUntil map[string]time.Time
}

func newTunnels(st *store.Store, patterns []string) *tunnels {
	return &tunnels{
		store: st, listed: patterns, now: time.Now,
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

func hostName(authority string) string {
	host, _, err := net.SplitHostPort(authority)
	if err != nil {
		host = authority
	}
	return strings.TrimSuffix(strings.ToLower(strings.Trim(host, "[]")), ".")
}

func matchHost(host, pattern string) bool {
	pattern = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(pattern)), ".")
	if suffix, ok := strings.CutPrefix(pattern, "*."); ok {
		return suffix != "" && strings.HasSuffix(host, "."+suffix)
	}
	return pattern != "" && pattern == host
}

func (t *tunnels) reason(host string) string {
	for _, pattern := range t.listed {
		if matchHost(host, pattern) {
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

func (t *tunnels) handle(w http.ResponseWriter, r *http.Request) (bool, error) {
	if r.Method != http.MethodConnect {
		return true, nil
	}
	reason := t.reason(hostName(r.Host))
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
	s := store.Session{Method: r.Method, URL: r.Host, Proto: r.Proto, Start: started, TunnelReason: reason}
	defer func() {
		s.Duration = time.Since(started)
		t.store.Add(s)
	}()
	address := r.Host
	if _, _, err := net.SplitHostPort(address); err != nil {
		address = net.JoinHostPort(hostName(address), "443")
	}
	dialer := net.Dialer{Timeout: 30 * time.Second}
	upstream, err := dialer.DialContext(r.Context(), "tcp", address)
	if err != nil {
		s.Error = err.Error()
		http.Error(w, "could not connect upstream", http.StatusBadGateway)
		return
	}
	defer upstream.Close()
	s.ServerIP, _, _ = net.SplitHostPort(upstream.RemoteAddr().String())
	client, buffered, err := w.(http.Hijacker).Hijack()
	if err != nil {
		s.Error = err.Error()
		http.Error(w, "could not begin tunnel", http.StatusBadGateway)
		return
	}
	defer client.Close()
	if !t.track(client, upstream) {
		return
	}
	defer t.active.Delete(client)

	if _, err := io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		s.Error = err.Error()
		return
	}
	s.Status = http.StatusOK
	upload := make(chan int64, 1)
	go func() {
		n, _ := io.Copy(upstream, buffered.Reader)
		if conn, ok := upstream.(*net.TCPConn); ok {
			conn.CloseWrite()
		}
		upload <- n
	}()
	s.ResponseSize, _ = io.Copy(client, upstream)
	client.Close() // also unblocks the upload if the upstream closed first
	upstream.Close()
	s.RequestSize = <-upload
}

func (t *tunnels) track(client, upstream net.Conn) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return false
	}
	t.active.Store(client, upstream)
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
