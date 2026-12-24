package engine

import (
	"cmp"
	"context"
	"net"
	"net/http"
	"strings"

	"github.com/lqqyt2423/go-mitmproxy/proxy"
)

// For an https:// request, a client first asks with CONNECT for a tunnel to the
// server. go-mitmproxy then connects to the server at once, to learn what it can
// do. If a rule answers the request that comes next, that connection is not
// wanted, and it even breaks the rule if the server is down or has never
// existed.
//
// go-mitmproxy also has another way, in which it opens the tunnel first and
// connects to the server when a request really has to go there. We use it for
// the hosts that a rule could keep requests away from, and for no others,
// because there is a price: it speaks only HTTP/1.1 with the client.
//
// This file has what that way lacks.

// dialLate decides, for a CONNECT request, which of the two ways to take. Replays
// take their own connections to servers, see guard.
func (c *capture) dialLate(f *proxy.Flow) {
	f.ConnContext.ClientConn.UpstreamCert = !c.rules.MayDivert(f.Request.URL.Host) && c.replayOf(f) == nil
}

// dialsLate reports whether the tunnel of this client was opened before there is
// a connection to the server.
func dialsLate(c *proxy.ConnContext) bool { return !c.ClientConn.UpstreamCert }

// serveOpenTunnel takes over a tunnel with plain HTTP in it. Some programs, such
// as Node.js, use tunnels for http:// too. go-mitmproxy would still connect to
// the server before it reads the first request.
func (c *capture) serveOpenTunnel(f *proxy.Flow) {
	client, ok := f.ConnContext.ClientConn.Conn.(peeker)
	if !ok || !startsHTTP(client) {
		return
	}
	server := &http.Server{
		Handler: c.inTunnels,
		// go-mitmproxy finds the connection of a request in its context.
		ConnContext: func(context.Context, net.Conn) context.Context {
			return context.WithoutCancel(f.Request.Raw().Context())
		},
	}
	go server.Serve(&oneConn{Conn: client})
	panic(http.ErrAbortHandler) // as in tunnels.handle
}

// startsHTTP waits for the first bytes, and leaves them where they are.
func startsHTTP(client peeker) bool {
	const longest = len("PROPPATCH /") + 5
	for n := 1; n <= longest; n++ {
		head, err := client.Peek(n)
		if err != nil {
			return false
		}
		method, rest, found := strings.Cut(string(head), " ")
		if strings.Trim(method, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") != "" || method == "" {
			return false // TLS, for example, starts with the byte 0x16
		}
		if found && rest != "" {
			return rest == "/"
		}
	}
	return false
}

// oneConn is a listener that has one connection to accept, and then ends.
type oneConn struct {
	net.Conn
	taken bool
}

func (l *oneConn) Accept() (net.Conn, error) {
	if l.taken {
		return nil, net.ErrClosed
	}
	l.taken = true
	return l.Conn, nil
}

func (l *oneConn) Close() error   { return nil } // the server closes the connection itself
func (l *oneConn) Addr() net.Addr { return l.LocalAddr() }

// forgetServer runs when an exchange has failed. If TLS with the server did not
// work, go-mitmproxy would take the connection for a good one at the next
// request, and answer that with an empty 200.
func forgetServer(c *proxy.ConnContext) {
	server := c.ServerConn
	if server == nil || !c.ClientConn.Tls || !dialsLate(c) || server.TlsState() != nil {
		return
	}
	c.ServerConn = nil // the next request connects again
	server.Conn.Close()
}

// noteOtherServer remembers where the tunnel of a request leads, if the request
// names another host. It must not be sent again to the host that it names. This
// counts even if the request gets no further, because a rule answers it or the
// server is down.
func (c *capture) noteOtherServer(f *proxy.Flow) {
	if !f.ConnContext.ClientConn.Tls {
		return // plain HTTP goes to the host that it names, see Requestheaders
	}
	address := cmp.Or(c.tunnelTo(f.ConnContext.ClientConn), "unknown") // if the client has just left
	if !strings.EqualFold(withPort(address), withPort(f.Request.URL.Host)) {
		c.otherServers.Store(f.Id, address)
	}
}

func withPort(authority string) string {
	if _, _, err := net.SplitHostPort(authority); err != nil {
		return net.JoinHostPort(strings.Trim(authority, "[]"), "443")
	}
	return authority
}
