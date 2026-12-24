package process

import (
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// This program has both ends of the connections here, so it must find itself.
func TestAt(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, address := range []string{"127.0.0.1:0", "[::1]:0"} {
		listener, err := net.Listen("tcp", address)
		if err != nil {
			t.Logf("no %s here: %v", address, err)
			continue
		}
		defer listener.Close()
		client, err := net.Dial("tcp", listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now()
		got := At(client.LocalAddr(), client.RemoteAddr(), now)
		if want := (Program{Name: filepath.Base(self), PID: os.Getpid()}); got != want {
			t.Errorf("%s: got %+v, want %+v", address, got, want)
		}
		if got := At(client.LocalAddr(), &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1}, now); got != (Program{}) {
			t.Errorf("another connection: %+v", got)
		}
		client.Close()
	}
	if runtime.GOOS == "windows" { // the others do it in another way
		listener, client := connected(t)
		defer listener.Close()
		defer client.Close()
		if got := At(client.LocalAddr(), client.RemoteAddr(), time.Now().Add(-24*365*time.Hour)); got != (Program{}) {
			t.Errorf("a program that is younger than its connection: %+v", got)
		}
	}
	if got := At(&net.UnixAddr{}, &net.UnixAddr{}, time.Now()); got != (Program{}) {
		t.Errorf("not TCP: %+v", got)
	}
}

const procNet = `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:22B8 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 11111 1
   1: 0100007F:22B8 0100007F:C350 01 00000000:00000000 00:00000000 00000000  1000        0 22222 1
   2: 0100007F:C350 0100007F:22B8 01 00000000:00000000 00:00000000 00000000  1000        0 33333 1
   3: 0100007F:C351 0100007F:22B8 06 00000000:00000000 03:00000000 00000000     0        0 0 3
   4: nonsense
`

const procNet6 = `  sl  local_address                         remote_address                        st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 00000000000000000000000001000000:C350 00000000000000000000000001000000:22B8 01 00000000:00000000 00:00000000 00000000  1000        0 44444 1
   1: 0000000000000000FFFF00000100007F:C352 0000000000000000FFFF00000100007F:22B8 01 00000000:00000000 00:00000000 00000000  1000        0 55555 1
`

func TestSocketInode(t *testing.T) {
	for _, tt := range []struct{ table, client, server, want string }{
		{procNet, "127.0.0.1:50000", "127.0.0.1:8888", "33333"},
		{procNet, "127.0.0.1:50001", "127.0.0.1:8888", ""}, // closed
		{procNet, "127.0.0.1:50000", "127.0.0.1:8889", ""},
		{procNet6, "[::1]:50000", "[::1]:8888", "44444"},
		{procNet6, "127.0.0.1:50002", "127.0.0.1:8888", "55555"},
	} {
		if got := socketInode(tt.table, netip.MustParseAddrPort(tt.client), netip.MustParseAddrPort(tt.server)); got != tt.want {
			t.Errorf("%s: %q, want %q", tt.client, got, tt.want)
		}
	}
}

func TestFromLsof(t *testing.T) {
	output := strings.Join([]string{
		"p10", "ctrafficmcp", "f7", "n127.0.0.1:8888->127.0.0.1:50000",
		"p20", `cGoogle\x20Chrome\x20Helper`, "f21", "n127.0.0.1:50000->127.0.0.1:8888", "",
	}, "\n")
	client, server := netip.MustParseAddrPort("127.0.0.1:50000"), netip.MustParseAddrPort("127.0.0.1:8888")
	if got, want := fromLsof(output, client, server), (Program{"Google Chrome Helper", 20}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
	for _, other := range []string{"", "p10\nctrafficmcp\nn127.0.0.1:8888->127.0.0.1:50000\n", "n127.0.0.1:50000->127.0.0.1:8888"} {
		if got := fromLsof(other, client, server); got != (Program{}) {
			t.Errorf("%q: %+v", other, got)
		}
	}
}

func BenchmarkAt(b *testing.B) {
	listener, client := connected(b)
	defer listener.Close()
	defer client.Close()
	for b.Loop() {
		At(client.LocalAddr(), client.RemoteAddr(), time.Now())
	}
}

func connected(t testing.TB) (net.Listener, net.Conn) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	client, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return listener, client
}
