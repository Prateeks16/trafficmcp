package engine

import (
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lqqyt2423/go-mitmproxy/proxy"

	"github.com/Prateeks16/trafficmcp/internal/process"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// slowLookup is more than the system needs to say who has a connection, also when
// other tests have just made thousands of them.
const slowLookup = 300 * time.Millisecond

// Every kind of exchange must say which program sent it. Here, that is the
// program of the test itself.
func TestProgramOfExchanges(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	want := store.Process{Name: filepath.Base(self), PID: os.Getpid()}
	check := func(what string, s store.Session, want store.Process) {
		t.Helper()
		if got := s.Sender.Process(); got != want {
			t.Errorf("%s: %+v, want %+v", what, got, want)
		}
	}

	plain := startServer(t, false, false, echo)
	secure := startServer(t, true, true, echo)
	for _, server := range []*countingServer{plain, secure} {
		st, client := startProxy(t, true)
		for range 2 { // the second goes over the same connection
			post(t, client, server.URL, "hi")
			check(server.URL, last(t, st), want)
		}
	}

	tunnels, client := startProxy(t, true, "127.0.0.1")
	transport := client.Transport.(*http.Transport)
	transport.TLSClientConfig.InsecureSkipVerify = true // it sees the certificate of the server now
	get(t, client, secure.URL)
	time.Sleep(slowLookup)
	transport.CloseIdleConnections()
	check("a tunnel", waitForSession(t, tunnels), want)

	engine, st, client := startEngine(t, Options{InsecureUpstream: true})
	for byUser, name := range map[bool]string{true: store.ProcessComposer, false: store.ProcessReplay} {
		id, err := engine.Replay(t.Context(), newRequest(t, "GET", secure.URL, ""), store.Replay{Of: 1, ByUser: byUser})
		if err != nil {
			t.Fatal(err)
		}
		s, _ := st.Get(id)
		check(name, s, store.Process{Name: name})
	}

	live := startServer(t, false, false, pickyServer)
	proxyURL, _ := client.Transport.(*http.Transport).Proxy(newRequest(t, "GET", live.URL, ""))
	before := st.LastID()
	conn, _, err := noTunnel(proxyURL).Dial("ws"+strings.TrimPrefix(live.URL, "http"), http.Header{
		"Origin": {"http://app.example"}, "Authorization": {"Bearer good"}, "Cookie": {"session=42"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := st.Wait(t.Context(), before); err != nil {
		t.Fatal(err)
	}
	s, _ := st.Get(before + 1)
	check("a WebSocket", s, want)
}

func TestPhoneIsNotADB(t *testing.T) {
	for name, want := range map[string]store.Process{
		"adb.exe": {Name: "phone"}, "adb": {Name: "phone"}, "node.exe": {Name: "node.exe", PID: 5},
	} {
		if got := behind(process.Program{Name: name, PID: 5}); got != want {
			t.Errorf("%s: %+v, want %+v", name, got, want)
		}
	}
}

// A program can be gone right after its answer, so the lookup gets a moment first.
func TestLookupHasAMoment(t *testing.T) {
	if process.Patience == 0 {
		t.Skip("this system cannot look up programs")
	}
	var p programs
	client := &proxy.ClientConn{}
	var found atomic.Bool
	p.byConn.Store(client.Id, store.FindSender(func() store.Process {
		time.Sleep(process.Patience / 10)
		found.Store(true)
		return store.Process{Name: "curl.exe"}
	}))
	p.of(client)
	if !found.Load() {
		t.Error("the answer went out before the program was known")
	}
}

// fakeConn is a connection of which only the addresses matter.
type fakeConn struct {
	net.Conn
	from net.Addr
}

func (c fakeConn) RemoteAddr() net.Addr { return c.from }
func (c fakeConn) LocalAddr() net.Addr  { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 8888} }

// The system can give the port of a closed connection to a new one, before the
// end of the old one is noticed here.
func TestProgramOfAReusedPort(t *testing.T) {
	var p programs
	from := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 50000}
	old := &proxy.ClientConn{Id: [16]byte{1}, Conn: fakeConn{from: from}}
	next := &proxy.ClientConn{Id: [16]byte{2}, Conn: fakeConn{from: from}}
	p.ClientConnected(old)
	p.ClientConnected(next)
	p.ClientDisconnected(old)
	if p.at(from.String()) == nil {
		t.Error("the end of the old connection removed the new one")
	}
	p.ClientDisconnected(next)
	if p.at(from.String()) != nil {
		t.Error("a closed connection is still known by its address")
	}
}

// The sender of a closed connection is kept for a while, but not the connection.
func TestClosedConnectionsAreFreed(t *testing.T) {
	var p programs
	freed := make(chan struct{})
	func() {
		client := &proxy.ClientConn{Id: [16]byte{1}, Conn: fakeConn{from: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 50000}}}
		runtime.AddCleanup(client, func(int) { close(freed) }, 0)
		p.ClientConnected(client)
		p.ClientDisconnected(client)
	}()
	for range 50 {
		runtime.GC()
		select {
		case <-freed:
			return
		case <-time.After(20 * time.Millisecond):
		}
	}
	t.Error("the connection is still in memory")
}
