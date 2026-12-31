package engine

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/Prateeks16/trafficmcp/internal/store"
)

// pickyServer opens a WebSocket connection only for a client that sends the
// right header, cookie and subprotocol. It echoes messages, and closes the
// connection with a code of its own when it gets the message "stop".
func pickyServer(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie("session")
	if r.Header.Get("Authorization") != "Bearer good" || err != nil || cookie.Value != "42" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"error":"who are you?"}`)
		return
	}
	upgrader := websocket.Upgrader{Subprotocols: []string{"chat.v2"}, CheckOrigin: func(r *http.Request) bool {
		return r.Header.Get("Origin") == "http://app.example"
	}}
	conn, err := upgrader.Upgrade(w, r, http.Header{"Set-Cookie": {"seen=yes"}})
	if err != nil {
		return
	}
	defer conn.Close()
	for {
		kind, message, err := conn.ReadMessage()
		if err != nil {
			return
		}
		if string(message) == "stop" {
			conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(4001, "as you wish"), time.Now().Add(time.Second))
			return
		}
		conn.WriteMessage(kind, message)
	}
}

// noTunnel dials the proxy itself and lets the client send "GET http://..." to
// it, as some clients do for ws://.
func noTunnel(proxyURL *url.URL) *websocket.Dialer {
	return &websocket.Dialer{NetDial: func(network, address string) (net.Conn, error) {
		conn, err := net.Dial(network, proxyURL.Host)
		return &absoluteConn{Conn: conn, host: address}, err
	}}
}

type absoluteConn struct {
	net.Conn
	host string
	done bool
}

func (c *absoluteConn) Write(p []byte) (int, error) {
	if c.done {
		return c.Conn.Write(p)
	}
	c.done = true
	_, err := c.Conn.Write(bytes.Replace(p, []byte("GET /"), []byte("GET http://"+c.host+"/"), 1))
	return len(p), err
}

// The client and the server have to agree through the proxy on exactly what they
// agree on without it.
func TestWebSocketHandshake(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(pickyServer))
	defer plain.Close()
	secure := httptest.NewTLSServer(http.HandlerFunc(pickyServer))
	defer secure.Close()
	st, client := startProxy(t, true)
	transport := client.Transport.(*http.Transport)
	proxyURL, _ := transport.Proxy(httptest.NewRequest("GET", "http://example.com", nil))

	wsURL := strings.Replace(plain.URL, "http", "ws", 1) + "/live?room=1"
	wssURL := strings.Replace(secure.URL, "https", "wss", 1) + "/live?room=1"
	tests := []struct {
		name, url string
		dialer    *websocket.Dialer
		direct    bool
	}{
		{"ws, direct", wsURL, new(websocket.Dialer), true},
		{"wss, direct", wssURL, &websocket.Dialer{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}, true},
		{"ws in a tunnel", wsURL, &websocket.Dialer{Proxy: transport.Proxy}, false},
		{"ws without a tunnel", wsURL, noTunnel(proxyURL), false},
		{"wss", wssURL, &websocket.Dialer{Proxy: transport.Proxy, TLSClientConfig: &tls.Config{RootCAs: transport.TLSClientConfig.RootCAs}}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.dialer.HandshakeTimeout = 10 * time.Second
			tt.dialer.Subprotocols = []string{"chat.v1", "chat.v2"}
			tt.dialer.EnableCompression = true
			before := st.LastID()

			// A client that the server does not want.
			header := http.Header{"Origin": {"http://app.example"}, "Cookie": {"session=42"}, "Authorization": {"Bearer bad"}}
			_, response, err := tt.dialer.Dial(tt.url, header)
			if !errors.Is(err, websocket.ErrBadHandshake) {
				t.Fatalf("refused handshake: %v", err)
			}
			body, _ := io.ReadAll(response.Body)
			if response.StatusCode != http.StatusUnauthorized || string(body) != `{"error":"who are you?"}` {
				t.Errorf("refused handshake: %d %q", response.StatusCode, body)
			}

			if !tt.direct {
				// It is stored a moment after its answer, and has to be the first one.
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				if err := st.Wait(ctx, before); err != nil {
					t.Fatal(err)
				}
			}

			header.Set("Authorization", "Bearer good")
			conn, response, err := tt.dialer.Dial(tt.url, header)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if conn.Subprotocol() != "chat.v2" || response.Header.Get("Set-Cookie") != "seen=yes" {
				t.Errorf("subprotocol %q, headers %v", conn.Subprotocol(), response.Header)
			}
			if !tt.direct {
				// It is in the store while it is still open.
				s, _ := st.Get(before + 2)
				if s.Status != 101 || s.WebSocket == nil || !s.WebSocket.Open || s.URL != tt.url {
					t.Errorf("open connection: %+v", s)
				}
			}

			conn.SetReadDeadline(time.Now().Add(10 * time.Second))
			conn.WriteMessage(websocket.TextMessage, []byte(`{"say":"hello"}`))
			conn.WriteMessage(websocket.BinaryMessage, []byte{0, 1, 2})
			for _, want := range []string{`{"say":"hello"}`, "\x00\x01\x02"} {
				if _, message, err := conn.ReadMessage(); err != nil || string(message) != want {
					t.Fatalf("got %q, %v; want %q", message, err, want)
				}
			}
			conn.WriteMessage(websocket.TextMessage, []byte("stop"))
			if _, _, err := conn.ReadMessage(); !websocket.IsCloseError(err, 4001) || !strings.Contains(err.Error(), "as you wish") {
				t.Errorf("the end of the connection: %v", err)
			}
			conn.Close()
			if tt.direct {
				return
			}

			refused, _ := st.Get(before + 1)
			if refused.Status != 401 || refused.WebSocket != nil || string(refused.ResponseBody) != `{"error":"who are you?"}` || refused.Error != "" {
				t.Errorf("refused session: %+v", refused)
			}
			s := waitForEnd(t, st, before+2)
			w := s.WebSocket
			if w.CloseCode != 4001 || w.CloseReason != "as you wish" || s.Error != "" {
				t.Errorf("closed session: %+v, %+v", s, w)
			}
			if w.Sent != 3 || w.Received != 2 || w.SentBytes != 22 || w.ReceivedBytes != 18 {
				t.Errorf("counts: %+v", w)
			}
			if got, want := describe(w), `sent text {"say":"hello"}|sent binary \x00\x01\x02|received text {"say":"hello"}|received binary \x00\x01\x02|sent text stop`; !sameInEachDirection(got, want) {
				t.Errorf("messages: %s\nwant: %s", got, want)
			}
			if s.RequestHeader.Get("Sec-Websocket-Protocol") != "chat.v1, chat.v2" || s.ResponseHeader.Get("Sec-Websocket-Protocol") != "chat.v2" {
				t.Errorf("headers: %v, %v", s.RequestHeader, s.ResponseHeader)
			}
			if last := st.LastID(); last != before+2 {
				t.Errorf("%d sessions, want 2", last-before)
			}
		})
	}
}

func waitForEnd(t *testing.T, st *store.Store, id uint64) store.Session {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if s, ok := st.Get(id); ok && s.WebSocket != nil && !s.WebSocket.Open {
			return s
		}
	}
	t.Fatalf("session %d never ended", id)
	return store.Session{}
}

func describe(w *store.WebSocket) string {
	var out []string
	for _, m := range w.Messages {
		direction, kind := "received", "text"
		if m.FromClient {
			direction = "sent"
		}
		if m.Binary {
			kind = "binary"
		}
		out = append(out, fmt.Sprintf("%s %s %s", direction, kind, strings.Trim(fmt.Sprintf("%q", m.Data), `"`)))
	}
	return strings.ReplaceAll(strings.Join(out, "|"), `\"`, `"`)
}

// sameInEachDirection allows for the two directions to mix in any way.
func sameInEachDirection(a, b string) bool {
	pick := func(text, direction string) string {
		var out []string
		for _, part := range strings.Split(text, "|") {
			if strings.HasPrefix(part, direction) {
				out = append(out, part)
			}
		}
		return strings.Join(out, "|")
	}
	return pick(a, "sent") == pick(b, "sent") && pick(a, "received") == pick(b, "received")
}

// Both sides can break off at any time, without a goodbye.
func TestWebSocketBreaksOff(t *testing.T) {
	for _, first := range []string{"client", "server"} {
		t.Run(first, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := new(websocket.Upgrader).Upgrade(w, r, nil)
				if err != nil {
					return
				}
				defer conn.NetConn().Close()
				conn.WriteMessage(websocket.TextMessage, []byte("hello"))
				if first == "client" {
					conn.ReadMessage()
				}
			}))
			defer server.Close()
			st, client := startProxy(t, false)
			dialer := &websocket.Dialer{Proxy: client.Transport.(*http.Transport).Proxy}
			conn, _, err := dialer.Dial(strings.Replace(server.URL, "http", "ws", 1), nil)
			if err != nil {
				t.Fatal(err)
			}
			conn.SetReadDeadline(time.Now().Add(3 * time.Second))
			conn.ReadMessage()
			if first == "client" {
				conn.NetConn().Close()
			} else if _, _, err := conn.ReadMessage(); err == nil || strings.Contains(err.Error(), "timeout") {
				t.Errorf("the client does not learn that the server is gone: %v", err)
			}
			left := time.Now()
			s := waitForEnd(t, st, 1)
			if waited := time.Since(left); waited > goodbyeLimit/2 {
				t.Errorf("the other side learned of it only after %v", waited)
			}
			if s.WebSocket.CloseCode != 1006 || s.WebSocket.Received != 1 {
				t.Errorf("got %+v", s.WebSocket)
			}
		})
	}
}

// A handshake can fail before the server has answered it.
func TestWebSocketWithoutServer(t *testing.T) {
	silent, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	go func() {
		for {
			conn, err := silent.Accept()
			if err != nil {
				return
			}
			bufio.NewReader(conn).ReadString('\n')
			conn.Close()
		}
	}()
	st, client := startProxy(t, false)
	proxyURL, _ := client.Transport.(*http.Transport).Proxy(httptest.NewRequest("GET", "http://example.com", nil))
	_, response, err := noTunnel(proxyURL).Dial("ws://"+silent.Addr().String()+"/", nil)
	if err == nil || response == nil || response.StatusCode != http.StatusBadGateway {
		t.Errorf("got %v, %v; want status 502", response, err)
	}
	if s := waitForSession(t, st); s.Status != 0 || s.Error == "" {
		t.Errorf("session: %+v", s)
	}
}

func TestIsWebSocket(t *testing.T) {
	for _, tt := range []struct {
		connection, upgrade string
		want                bool
	}{
		{"Upgrade", "websocket", true}, {"keep-alive, Upgrade", "WebSocket", true}, // the second is Firefox
		{"keep-alive", "websocket", false}, {"Upgrade", "h2c", false}, {"", "", false},
	} {
		r := httptest.NewRequest("GET", "http://example.com", nil)
		r.Header.Set("Connection", tt.connection)
		r.Header.Set("Upgrade", tt.upgrade)
		if got := isWebSocket(r); got != tt.want {
			t.Errorf("Connection %q, Upgrade %q: %v", tt.connection, tt.upgrade, got)
		}
	}
}

// frame builds a frame. first is its first byte: 0x80 for the last frame of a
// message, plus the kind.
func frame(first byte, mask string, content string) []byte {
	out := []byte{first}
	masked := byte(0)
	if mask != "" {
		masked = 0x80
	}
	switch n := len(content); {
	case n < 126:
		out = append(out, masked|byte(n))
	case n < 1<<16:
		out = append(out, masked|126, byte(n>>8), byte(n))
	default:
		out = append(out, masked|127, 0, 0, 0, 0, byte(n>>24), byte(n>>16), byte(n>>8), byte(n))
	}
	out = append(out, mask...)
	for i := range len(content) {
		b := content[i]
		if mask != "" {
			b ^= mask[i%4]
		}
		out = append(out, b)
	}
	return out
}

func TestMessageReader(t *testing.T) {
	long, veryLong := strings.Repeat("0123456789", 30), strings.Repeat("x", store.MaxMessage+5)
	stream := bytes.Join([][]byte{
		frame(0x81, "", "short"),
		frame(0x81, "abcd", "with a mask"),
		frame(0x82, "", ""),
		frame(0x01, "wxyz", "in "), // a message in three frames, with a ping in between
		frame(0x89, "", "ping"),
		frame(0x00, "1234", "three "),
		frame(0x80, "", "frames"),
		frame(0x82, "", long),
		frame(0x81, "abcd", veryLong),
		frame(0x81, "", "after"),
		frame(0x88, "abcd", "\x03\xe8bye"),
	}, nil)
	want := []string{
		"text 5 short", "text 11 with a mask", "binary 0 ", "text 15 in three frames", "binary 300 " + long,
		fmt.Sprintf("text %d %s", store.MaxMessage+5, veryLong[:store.MaxMessage]), "text 5 after", "close 1000 bye",
	}
	// The network can cut the stream anywhere.
	for _, step := range []int{1, 3, 1000, len(stream)} {
		var got []string
		reader := &messageReader{
			onMessage: func(binary bool, data []byte, size int64) {
				kind := map[bool]string{true: "binary", false: "text"}[binary]
				got = append(got, fmt.Sprintf("%s %d %s", kind, size, data))
			},
			onClose: func(code int, reason string) { got = append(got, fmt.Sprintf("close %d %s", code, reason)) },
		}
		for at := 0; at < len(stream); at += step {
			reader.read(stream[at:min(at+step, len(stream))])
		}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("in steps of %d: got %.300q", step, got)
		}
	}
	// A last frame without a first one is an error of the sender. It must not
	// bring back the message before it.
	var got []string
	stray := &messageReader{onMessage: func(_ bool, data []byte, size int64) { got = append(got, fmt.Sprintf("%d %s", size, data)) }}
	stray.read(append(frame(0x81, "", "one"), frame(0x80, "", "stray")...))
	if fmt.Sprint(got) != "[3 one 5 stray]" {
		t.Errorf("after a stray frame: %q", got)
	}
	var code int
	(&messageReader{onClose: func(c int, _ string) { code = c }}).read(frame(0x88, "", ""))
	if code != closeWithoutCode {
		t.Errorf("a close frame without a code: %d", code)
	}
}

// openTunnel asks the proxy for a tunnel to address. The caller speaks for the
// client in it, byte by byte.
func openTunnel(t *testing.T, client *http.Client, address string) *net.TCPConn {
	t.Helper()
	proxyURL, _ := client.Transport.(*http.Transport).Proxy(httptest.NewRequest("GET", "http://example.com", nil))
	conn, err := net.Dial("tcp", proxyURL.Host)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", address, address)
	if response, err := http.ReadResponse(bufio.NewReaderSize(conn, 16), nil); err != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT: %v, %v", response, err)
	}
	return conn.(*net.TCPConn)
}

const handshakeText = "GET / HTTP/1.1\r\nHost: a.example\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n" +
	"Sec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n"

// A client can stop sending and still listen. It has to get the last messages.
func TestWebSocketHalfClosed(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := new(websocket.Upgrader).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		conn.ReadMessage()
		time.Sleep(200 * time.Millisecond) // the client has stopped sending by now
		conn.WriteMessage(websocket.TextMessage, []byte("last words"))
	}))
	defer server.Close()
	st, client := startProxy(t, false)
	conn := openTunnel(t, client, server.Listener.Addr().String())
	io.WriteString(conn, handshakeText)
	fromServer := bufio.NewReader(conn)
	if response, err := http.ReadResponse(fromServer, nil); err != nil || response.StatusCode != 101 {
		t.Fatalf("handshake: %v, %v", response, err)
	}
	conn.Write(frame(0x81, "abcd", "bye"))
	conn.CloseWrite()
	if rest, _ := io.ReadAll(fromServer); !bytes.Contains(rest, []byte("last words")) {
		t.Errorf("the client got %q", rest)
	}
	if w := waitForEnd(t, st, 1).WebSocket; w.Sent != 1 || w.Received != 1 {
		t.Errorf("messages: %+v", w)
	}
}

// If the client gives up while the server thinks, nobody waits any longer.
func TestWebSocketClientLeavesEarly(t *testing.T) {
	arrived, left := make(chan struct{}, 9), make(chan struct{}, 9)
	thinking := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		<-r.Context().Done()
		left <- struct{}{}
	})
	plain := httptest.NewServer(thinking)
	defer plain.Close()
	secure := httptest.NewTLSServer(thinking)
	defer secure.Close()
	for _, server := range []*httptest.Server{plain, secure} {
		st, client := startProxy(t, true)
		var conn net.Conn = openTunnel(t, client, server.Listener.Addr().String())
		if server == secure {
			conn = tls.Client(conn, &tls.Config{ServerName: "127.0.0.1", RootCAs: client.Transport.(*http.Transport).TLSClientConfig.RootCAs})
		}
		if _, err := io.WriteString(conn, handshakeText); err != nil {
			t.Fatal(err)
		}
		<-arrived
		conn.Close()
		select {
		case <-left:
		case <-time.After(3 * time.Second):
			server.CloseClientConnections() // or closing the server would hang
			t.Fatalf("%s: the server still waits for the client", server.URL)
		}
		if s := waitForSession(t, st); s.Status != 0 || !strings.Contains(s.Error, "client left") {
			t.Errorf("%s: session %+v", server.URL, s)
		}
	}
}

// The name of the server is what the client connected to. The Host header can
// name something else, and only counts if the client connected to a number.
func TestWebSocketServerName(t *testing.T) {
	var names syncBuffer
	server := httptest.NewUnstartedServer(http.HandlerFunc(echoAll))
	server.TLS = &tls.Config{GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		fmt.Fprintf(&names, "%s ", hello.ServerName)
		return nil, nil
	}}
	server.StartTLS()
	defer server.Close()
	_, client := startProxy(t, true)
	transport := client.Transport.(*http.Transport)
	dialer := &websocket.Dialer{Proxy: transport.Proxy, TLSClientConfig: &tls.Config{RootCAs: transport.TLSClientConfig.RootCAs}}
	port := server.Listener.Addr().(*net.TCPAddr).Port
	for host, want := range map[string]string{"localhost": "localhost", "127.0.0.1": "other.example"} {
		conn, _, err := dialer.Dial(fmt.Sprintf("wss://%s:%d/", host, port), http.Header{"Host": {"other.example"}})
		if err != nil {
			t.Fatal(err)
		}
		conn.Close()
		all := strings.Split(strings.TrimSuffix(names.String(), " "), " ")
		if got := all[len(all)-1]; got != want {
			t.Errorf("connected to %s: the server was asked for %q, want %q", host, got, want)
		}
	}
}

// The connection that the client opens a WebSocket on can have carried other
// requests. The server then closes its side of those after a while.
func TestWebSocketOnUsedConnection(t *testing.T) {
	server := httptest.NewUnstartedServer(http.HandlerFunc(echoAll))
	server.Config.IdleTimeout = 300 * time.Millisecond
	server.StartTLS()
	defer server.Close()
	_, client := startProxy(t, true)
	address := server.Listener.Addr().String()
	roots := client.Transport.(*http.Transport).TLSClientConfig.RootCAs
	conn := tls.Client(openTunnel(t, client, address), &tls.Config{ServerName: "127.0.0.1", RootCAs: roots})
	fromServer := bufio.NewReader(conn)
	fmt.Fprintf(conn, "GET / HTTP/1.1\r\nHost: %s\r\n\r\n", address)
	response, err := http.ReadResponse(fromServer, nil)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, response.Body)
	io.WriteString(conn, handshakeText)
	if response, err := http.ReadResponse(fromServer, nil); err != nil || response.StatusCode != 101 {
		t.Fatalf("handshake: %v, %v", response, err)
	}
	time.Sleep(time.Second) // the connection of the first request is closed by now
	conn.Write(frame(0x81, "abcd", "still there?"))
	echo := make([]byte, 14)
	if _, err := io.ReadFull(fromServer, echo); err != nil || string(echo[2:]) != "still there?" {
		t.Errorf("got %q, %v", echo, err)
	}
}
