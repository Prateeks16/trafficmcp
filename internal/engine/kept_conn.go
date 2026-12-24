package engine

import (
	"net"
	"reflect"
	"sync/atomic"

	"github.com/lqqyt2423/go-mitmproxy/proxy"
)

// keptConn is the connection of a tunnel to its server. go-mitmproxy ties it to
// the one of the client: when the server closes it, go-mitmproxy hangs up on the
// client too, at once or after the next streamed answer. Usually the client then
// connects again.
//
// But while an exchange waits at a breakpoint, most servers get tired of the idle
// connection. That must not end what waits, or anything else that shares the
// connection of the client. So from the first wait on, go-mitmproxy does not hear
// about it, and later requests go over the shared client.
//
// The same goes for an answer that is passed on piece by piece. A server can close the
// connection right after its last byte, and go-mitmproxy would hang up before the
// client has got the end.
type keptConn struct {
	net.Conn          // the one of go-mitmproxy, which hangs up on the client
	inner    net.Conn // the one below it, which does not
	waited   atomic.Bool
	gone     atomic.Bool // the server left after that
}

// keepClient makes sure that the end of the connection to the server does not end the
// one to the client.
func keepClient(f *proxy.Flow) {
	if server := serverOf(f); server != nil {
		server.waited.Store(true)
	}
}

func (k *keptConn) Close() error {
	if !k.waited.Load() {
		return k.Conn.Close()
	}
	k.gone.Store(true)
	return k.inner.Close()
}

// CloseWrite tells the server that the client has stopped sending. go-mitmproxy's
// wrapper hides that a TCP connection can do that.
func (k *keptConn) CloseWrite() error { return closeWrite(k.inner) }

// ServerConnected runs when a tunnel has a connection to its server, before
// anybody uses it.
func (c *capture) ServerConnected(connection *proxy.ConnContext) {
	server := connection.ServerConn
	wrapper := reflect.Indirect(reflect.ValueOf(server.Conn))
	if wrapper.Kind() != reflect.Struct || !wrapper.FieldByName("Conn").IsValid() {
		return
	}
	if inner, ok := wrapper.FieldByName("Conn").Interface().(net.Conn); ok {
		server.Conn = &keptConn{Conn: server.Conn, inner: inner}
	}
}

// serverOf returns the connection of the tunnel that a request came through, or
// nil if there is none.
func serverOf(f *proxy.Flow) *keptConn {
	if f.ConnContext.ServerConn == nil {
		return nil
	}
	kept, _ := f.ConnContext.ServerConn.Conn.(*keptConn)
	return kept
}
