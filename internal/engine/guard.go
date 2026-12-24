package engine

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"unicode"

	"github.com/lqqyt2423/go-mitmproxy/proxy"

	"github.com/Prateeks16/trafficmcp/internal/loopback"
)

// guard keeps requests that an agent causes away from our own ports. The API
// takes everything that comes from this machine for the user, who can do
// everything. So an agent that gets a request to it has no limits any more.
//
// It does the same for requests that the user writes in the web UI. These have
// no reason to go there, and would only confuse.
//
// rules.Set.Reserved refuses such an address where it is written. There are many
// ways to write an address, though, and every name can lead to 127.0.0.1. The
// guard does not depend on that: it looks at the address that the system is
// about to connect to.
//
// It knows only the ports of this process. Another trafficmcp can run on this
// machine, and that one refuses requests with loopback.AgentHeader.
type guard struct {
	upstream *upstream

	mu  sync.Mutex
	own []netip.AddrPort // see Engine.Protect
}

// Protect names our own addresses. The engine adds the one of the proxy by itself.
func (e *Engine) Protect(addresses ...net.Addr) {
	e.guard.mu.Lock()
	defer e.guard.mu.Unlock()
	for _, address := range addresses {
		if tcp, ok := address.(*net.TCPAddr); ok {
			e.guard.own = append(e.guard.own, tcp.AddrPort())
		}
	}
}

func (g *guard) isOurs(address netip.AddrPort) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.ContainsFunc(g.own, func(own netip.AddrPort) bool {
		return own.Port() == address.Port() &&
			(loopback.IsLocal(address.Addr()) || address.Addr().Unmap() == own.Addr().Unmap())
	})
}

func refusedByGuard(address string) error {
	return fmt.Errorf("not sent: %s is trafficmcp itself", address)
}

// dial connects to a server for a guarded request. The system calls control with each
// address that it found for a name, just before it connects there.
func (g *guard) dial(ctx context.Context, network, address string) (net.Conn, error) {
	control := func(_ context.Context, _, found string, _ syscall.RawConn) error {
		if ip, err := netip.ParseAddrPort(found); err != nil || g.isOurs(ip) {
			return refusedByGuard(found)
		}
		return nil
	}
	dialer := net.Dialer{Timeout: dialTimeout, ControlContext: control}
	return dialer.DialContext(ctx, network, address)
}

// checkUpstream is for a request that goes through the upstream proxy. That one
// can run on this machine too, and it does not say where it connects to. So look
// the name up here.
func (g *guard) checkUpstream(r *http.Request) error {
	port, _ := strconv.ParseUint(portOf(r.URL), 10, 16)
	found, _ := net.DefaultResolver.LookupNetIP(r.Context(), "ip", r.URL.Hostname())
	for _, ip := range found {
		if g.isOurs(netip.AddrPortFrom(ip, uint16(port))) {
			return refusedByGuard(r.URL.Host)
		}
	}
	return nil
}

// guarded is the key of a mark in the context of a request.
type guarded struct{}

// These are its values. No mark means that a program sent the request by itself.
const (
	forUser  = "user"
	forAgent = "agent"
)

// sendGuarded makes go-mitmproxy send this request with sharedTransport.guarded.
// The mark of an agent stays, whatever else has a part in the request.
func sendGuarded(f *proxy.Flow, by string) {
	f.UseSeparateClient = true
	// go-mitmproxy derives the context of the request to the server from the one
	// of this request, and reads it later.
	raw := f.Request.Raw()
	if raw.Context().Value(guarded{}) != forAgent {
		*raw = *raw.WithContext(context.WithValue(raw.Context(), guarded{}, by))
	}
}

// markForLoopback sets loopback.AgentHeader if an agent has caused this request.
// It has to run after all rules, so that none of them can change it. Only
// servers on this machine get the header: under any other name, the API does not
// answer anyway.
func markForLoopback(f *proxy.Flow) {
	if f.Request.Raw().Context().Value(guarded{}) != forAgent {
		return
	}
	f.Request.Header.Del(loopback.AgentHeader) // a captured request can have it
	if namesLoopback(f.Request.URL.Host) {
		f.Request.Header.Set(loopback.AgentHeader, "1")
	}
}

// namesLoopback reports whether a server can get this host as a loopback one. Go
// converts a name with other letters than ASCII before it sends it, and some of
// them, such as wide letters, can become "localhost".
func namesLoopback(host string) bool {
	converted := strings.ContainsFunc(host, func(c rune) bool { return c > unicode.MaxASCII })
	return converted || loopback.IsLoopback(host)
}

// sharedTransport is what go-mitmproxy's shared client sends requests with.
// Guarded requests have connections of their own. Among those of everybody, there
// can be an open one to our API.
type sharedTransport struct {
	everybody, guarded http.RoundTripper
	guard              *guard
}

func (t *sharedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Context().Value(guarded{}) == nil {
		return t.everybody.RoundTrip(r)
	}
	if t.guard.upstream.uses(r.URL.Host) {
		if err := t.guard.checkUpstream(r); err != nil {
			if r.Body != nil {
				r.Body.Close()
			}
			return nil, err
		}
	}
	return t.guarded.RoundTrip(r)
}
