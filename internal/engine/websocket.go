package engine

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lqqyt2423/go-mitmproxy/proxy"
	"github.com/sirupsen/logrus"

	"github.com/Prateeks16/trafficmcp/internal/hosts"
	"github.com/Prateeks16/trafficmcp/internal/network"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// webSockets handles WebSocket connections instead of go-mitmproxy. That one
// answers the client by itself, and talks to the server on its own. On the way,
// it loses the subprotocol, the cookies that the server sets and any refusal,
// such as a 401. For ws:// the server does not even get the client's headers.
//
// Here, the client and the server do the handshake with each other, and then
// their bytes pass through as they are while a messageReader reads along.
//
// A WebSocket connection starts as an HTTP request with the header "Upgrade:
// websocket". It gets to us in three ways, which all end in relay:
//
//   - wss://, or any later request in a CONNECT tunnel: wrap
//   - ws:// as the first request in a CONNECT tunnel: Responseheaders
//   - ws:// without a tunnel, like any plain HTTP request: handle
type webSockets struct {
	proxy.BaseAddon
	store    *store.Store
	programs *programs
	upstream *upstream
	tunnels  *tunnels // closes the connections when the engine closes
	open     *atomic.Int64
	insecure bool // do not check the certificates of servers, for tests

	clients sync.Map // the *tunnel of each client that has one, by client address
}

// tunnel is a connection of a client that started with CONNECT.
type tunnel struct {
	*proxy.ConnContext
	address string // of the server; there may be no connection to it yet
}

// upgrade is a client's request for a WebSocket connection.
type upgrade struct {
	request    *http.Request
	secure     bool   // wss:// and not ws://
	connection string // the ID of the client's connection, if known
	client     net.Conn
	fromClient *bufio.Reader
	// dial connects to the server.
	dial func() (net.Conn, error)
}

// handshakeLimit is how long a server can take to answer the handshake. It is
// long, for servers that somebody is debugging step by step.
const handshakeLimit = 5 * time.Minute

// goodbyeLimit is how long a server can take to hang up after its client did.
const goodbyeLimit = 5 * time.Second

func isWebSocket(r *http.Request) bool {
	return r.Method == http.MethodGet && hasWord(r.Header, "Connection", "upgrade") && hasWord(r.Header, "Upgrade", "websocket")
}

// hasWord looks for a word in a header that is a list, such as the "Connection:
// keep-alive, Upgrade" of Firefox.
func hasWord(header http.Header, name, word string) bool {
	for _, value := range header.Values(name) {
		for part := range strings.SplitSeq(value, ",") {
			if strings.EqualFold(strings.TrimSpace(part), word) {
				return true
			}
		}
	}
	return false
}

// handle takes over a ws:// request that comes without a tunnel. It reports
// false for all other requests.
func (ws *webSockets) handle(w http.ResponseWriter, r *http.Request) bool {
	if !isWebSocket(r) || !r.URL.IsAbs() {
		return false
	}
	secure := r.URL.Scheme == "https" || r.URL.Scheme == "wss"
	ws.hijack(w, upgrade{request: r, secure: secure}, r.URL.Host)
	return true
}

// Requestheaders and ClientDisconnected remember which tunnel each client has.
func (ws *webSockets) Requestheaders(f *proxy.Flow) {
	if f.Request.Method == http.MethodConnect {
		client := f.ConnContext.ClientConn.Conn.RemoteAddr().String()
		ws.clients.Store(client, &tunnel{f.ConnContext, f.Request.URL.Host})
	}
}

func (ws *webSockets) ClientDisconnected(client *proxy.ClientConn) {
	address := client.Conn.RemoteAddr().String()
	// By now, the system can have given the same port to another client.
	if found, ok := ws.clients.Load(address); ok && found.(*tunnel).ClientConn == client {
		ws.clients.CompareAndDelete(address, found)
	}
}

// tunnelTo returns the address that this client has asked for with CONNECT.
func (ws *webSockets) tunnelTo(client *proxy.ClientConn) string {
	if found, ok := ws.clients.Load(client.Conn.RemoteAddr().String()); ok {
		return found.(*tunnel).address
	}
	return ""
}

// wrap puts us in front of the handler that gets the requests in tunnels.
func (ws *webSockets) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		found, ok := ws.clients.Load(r.RemoteAddr)
		if !ok || !isWebSocket(r) {
			next.ServeHTTP(w, r)
			return
		}
		// go-mitmproxy has a connection to the server already, for the other
		// requests of this client, but does not give it to us. The server may
		// close it at any time, which must not end the WebSocket connection.
		open := found.(*tunnel)
		if err := keepOpen(open.ConnContext); err != nil {
			logrus.Warn(err)
		}
		ws.hijack(w, upgrade{
			request: r, secure: open.ClientConn.Tls, connection: open.ClientConn.Id.String(),
		}, open.address)
	})
}

// close ends all tunnels. go-mitmproxy leaves them alone when it closes. The
// exchanges in them then fail, and get stored like that.
func (ws *webSockets) close() {
	ws.clients.Range(func(_, found any) bool {
		found.(*tunnel).ClientConn.Conn.Close()
		return true
	})
}

// hijack takes the client's connection away from net/http, and relays it to the
// server at address.
func (ws *webSockets) hijack(w http.ResponseWriter, up upgrade, address string) {
	client, buffered, err := http.NewResponseController(w).Hijack()
	if err != nil {
		http.Error(w, "could not take over the connection", http.StatusBadGateway)
		return
	}
	up.client, up.fromClient = client, buffered.Reader
	up.dial = func() (net.Conn, error) { return ws.dial(address, up) }
	ws.relay(up)
}

func (ws *webSockets) dial(address string, up upgrade) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), dialTimeout)
	defer cancel()
	if _, _, err := net.SplitHostPort(address); err != nil {
		port := map[bool]string{false: "80", true: "443"}[up.secure]
		address = net.JoinHostPort(hosts.Name(address), port)
	}
	conn, err := ws.upstream.dial(ctx, address)
	if err != nil || !up.secure {
		return conn, err
	}
	name := hosts.Name(address)
	if net.ParseIP(name) != nil { // the certificate is more likely for a name
		name = hosts.Name(cmp.Or(up.request.Host, address))
	}
	secure := tls.Client(conn, &tls.Config{ServerName: name, InsecureSkipVerify: ws.insecure})
	if err := secure.HandshakeContext(ctx); err != nil {
		conn.Close()
		return nil, err
	}
	return secure, nil
}

// peeker is a connection that lets us look at bytes without taking them.
// go-mitmproxy's connections to clients are such.
type peeker interface {
	net.Conn
	Peek(n int) ([]byte, error)
}

// Responseheaders runs when a CONNECT tunnel is open, just before go-mitmproxy
// looks at the first bytes in it. For the handshake of a ws:// connection, we
// handle the whole tunnel here, and it never gets to see them.
func (ws *webSockets) Responseheaders(f *proxy.Flow) {
	if f.Request.Method != http.MethodConnect {
		return
	}
	client, ok := f.ConnContext.ClientConn.Conn.(peeker)
	if !ok || !startsWebSocket(client) {
		return
	}
	fromClient := bufio.NewReader(client)
	request, err := http.ReadRequest(fromClient)
	if err == nil {
		ws.relay(upgrade{
			request: request, connection: f.ConnContext.ClientConn.Id.String(),
			client: client, fromClient: fromClient,
			dial: func() (net.Conn, error) {
				if f.ConnContext.ServerConn == nil { // see late_dial.go
					return ws.dial(f.Request.URL.Host, upgrade{request: request})
				}
				return f.ConnContext.ServerConn.Conn, nil
			},
		})
	}
	client.Close()
	panic(http.ErrAbortHandler) // as in tunnels.handle
}

// startsWebSocket waits for the first bytes, as go-mitmproxy would do next, and
// leaves them where they are.
func startsWebSocket(client peeker) bool {
	const get = "GET "
	for n := len(get); ; n++ {
		head, err := client.Peek(n)
		if errors.Is(err, bufio.ErrBufferFull) {
			// Big cookies can make the head longer than what we can look at.
			return bytes.Contains(bytes.ToLower(head), []byte("\nupgrade: websocket"))
		}
		if err != nil || !bytes.HasPrefix(head, []byte(get)) {
			return false
		}
		if bytes.HasSuffix(head, []byte("\r\n\r\n")) {
			request, err := http.ReadRequest(bufio.NewReader(bytes.NewReader(head)))
			return err == nil && isWebSocket(request)
		}
	}
}

// relay connects a client to its server, from the handshake to the end.
func (ws *webSockets) relay(up upgrade) {
	ws.open.Add(1)
	defer ws.open.Add(-1)
	defer up.client.Close()

	s := store.Session{
		Start: time.Now(), Method: up.request.Method, URL: webSocketURL(up), Proto: up.request.Proto,
		RequestHeader: up.request.Header.Clone(), Decrypted: up.secure, Connection: up.connection,
		Sender: ws.programs.at(up.client.RemoteAddr().String()),
	}
	slow := &slowdown{network: ws.tunnels.network, host: up.request.Host}
	err := slow.delay(context.Background())
	slow.describe(&s)
	if err != nil {
		ws.fail(up.client, s, err)
		return
	}
	server, err := up.dial()
	if err != nil {
		ws.fail(up.client, s, err)
		return
	}
	defer server.Close()
	if !ws.tunnels.track(up.client, server) {
		return // the engine has closed
	}
	defer ws.tunnels.active.Delete(up.client)
	if !ws.upstream.uses(up.request.Host) { // else it is the address of the proxy
		s.ServerIP, _, _ = net.SplitHostPort(server.RemoteAddr().String())
	}

	server.SetDeadline(time.Now().Add(handshakeLimit))
	fromServer := bufio.NewReader(server)
	clientLeft := watchClient(up, func() { server.Close() })
	response, err := askServer(up.request, server, fromServer)
	if clientLeft() { // even if an answer came just then, the server is closed now
		err = errors.New("the client left before the server answered")
	}
	if err != nil {
		ws.fail(up.client, s, err)
		return
	}
	server.SetDeadline(time.Time{})
	s.Status, s.ResponseHeader = response.StatusCode, response.Header.Clone()
	if response.StatusCode != http.StatusSwitchingProtocols {
		ws.refuse(up.client, s, response)
		return
	}

	// Store it first, so that a client that is connected is also in the store.
	s.Duration = time.Since(s.Start)
	s.WebSocket = &store.WebSocket{Open: true}
	id := ws.store.Add(s)
	response.Header = usualSpelling(response.Header)
	if err := response.Write(up.client); err != nil {
		ws.store.EndWebSocket(id, closeBroken, "")
		return
	}
	ws.passMessages(id, up, server, fromServer, slow)
}

// watchClient calls stop if the client hangs up. Until the server has answered,
// nobody else reads from the client, and so nobody would notice. The function
// that it returns ends the watch, and reports whether the client has left.
func watchClient(up upgrade, stop func()) (end func() bool) {
	left := make(chan bool, 1)
	go func() {
		// Peek takes nothing away. If the client sends something, it is there.
		_, err := up.fromClient.Peek(1)
		gone := err != nil && !errors.Is(err, os.ErrDeadlineExceeded)
		if gone {
			stop()
		}
		left <- gone
	}()
	return func() bool {
		up.client.SetReadDeadline(time.Now()) // ends Peek if it still waits
		defer up.client.SetReadDeadline(time.Time{})
		return <-left
	}
}

func webSocketURL(up upgrade) string {
	address := url.URL{Scheme: "ws", Host: up.request.Host, Path: up.request.URL.Path, RawPath: up.request.URL.RawPath, RawQuery: up.request.URL.RawQuery}
	if up.secure {
		address.Scheme = "wss"
	}
	return address.String()
}

// askServer sends the client's request to the server, and reads the answer.
func askServer(request *http.Request, server net.Conn, fromServer *bufio.Reader) (*http.Response, error) {
	ask := request.Clone(context.Background())
	ask.Header = usualSpelling(request.Header)
	// This is the offer to compress messages, which a server is free to ignore.
	// Without it, they come as plain text, and we can read along.
	ask.Header.Del("Sec-Websocket-Extensions")
	ask.Header.Del("Proxy-Connection") // these two are for us
	ask.Header.Del("Proxy-Authorization")
	if _, ok := ask.Header["User-Agent"]; !ok {
		ask.Header["User-Agent"] = []string{""} // or Go would add its own
	}
	if err := ask.Write(server); err != nil {
		return nil, err
	}
	return http.ReadResponse(fromServer, ask)
}

// usualSpelling copies the headers, with "Sec-WebSocket-Key" where Go has made
// it "Sec-Websocket-Key". Both are correct, but some programs know only one.
func usualSpelling(header http.Header) http.Header {
	out := make(http.Header, len(header))
	for name, values := range header {
		if rest, ok := strings.CutPrefix(name, "Sec-Websocket-"); ok && rest != "Extensions" {
			name = "Sec-WebSocket-" + rest
		}
		out[name] = values
	}
	return out
}

// fail stores a handshake that got no answer, and tells the client.
func (ws *webSockets) fail(client net.Conn, s store.Session, err error) {
	s.Error, s.Duration = err.Error(), time.Since(s.Start)
	ws.store.Add(s)
	io.WriteString(client, "HTTP/1.1 502 Bad Gateway\r\nConnection: close\r\nContent-Length: 0\r\n\r\n")
}

// refuse passes on an answer that is not the start of a WebSocket connection,
// such as a 401 or a redirect. It is an HTTP exchange like any other.
func (ws *webSockets) refuse(client net.Conn, s store.Session, response *http.Response) {
	body := &bodyRecorder{source: response.Body, kept: ws.store.Record()}
	response.Body = struct {
		io.Reader
		io.Closer
	}{body, response.Body}
	response.Close = true
	if err := response.Write(client); err != nil {
		s.Error = err.Error()
	}
	body.finish(&s, false)
	s.Duration = time.Since(s.Start)
	ws.store.Add(s)
}

// passMessages copies both directions until the connection ends.
func (ws *webSockets) passMessages(id uint64, up upgrade, server net.Conn, fromServer *bufio.Reader, slow *slowdown) {
	ending := &goodbye{code: closeBroken, end: func(code int, reason string) {
		var s store.Session
		slow.describe(&s)
		ws.store.SlowWebSocket(id, s.Slowed)
		ws.store.EndWebSocket(id, code, reason)
	}}
	defer ending.finish()
	reader := func(fromClient bool) *messageReader {
		return &messageReader{
			// The two directions run at the same time. The store has a lock.
			onMessage: func(binary bool, data []byte, size int64) {
				ws.store.AddMessage(id, store.Message{
					Time: time.Now(), FromClient: fromClient, Binary: binary, Size: size, Data: data,
				})
			},
			onClose: ending.said,
		}
	}

	ctx := context.Background() // as in tunnels.relay
	uploaded := make(chan struct{})
	go func() {
		defer close(uploaded)
		copyMessages(server, slow.reader(ctx, network.Up, up.fromClient), reader(true))
		closeWrite(server)
		// A server that does not hang up now would keep us here for ever.
		server.SetReadDeadline(time.Now().Add(goodbyeLimit))
	}()
	copyMessages(up.client, slow.reader(ctx, network.Down, fromServer), reader(false))
	up.client.Close() // also ends the upload, if the server hung up first
	server.Close()
	<-uploaded
}

// goodbye finds out when and how a connection ends. One side sends a close
// frame, and the other answers with a copy. With that it is over, even if a side
// takes some seconds more to hang up.
type goodbye struct {
	end func(code int, reason string)

	mu     sync.Mutex // the two sides can close at the same time
	first  bool       // one side has sent its close frame
	done   bool
	code   int // of the first close frame
	reason string
}

func (g *goodbye) said(code int, reason string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.first {
		g.first, g.code, g.reason = true, code, reason
		return
	}
	g.finishLocked()
}

// finish is for the end of the connection itself, with or without goodbyes.
func (g *goodbye) finish() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.finishLocked()
}

func (g *goodbye) finishLocked() {
	if !g.done {
		g.done = true
		g.end(g.code, g.reason)
	}
}

func copyMessages(to io.Writer, from io.Reader, messages *messageReader) {
	buffer := make([]byte, 32<<10)
	for {
		n, err := from.Read(buffer)
		// Read them first, so that a message that has arrived is in the store.
		messages.read(buffer[:n])
		if n > 0 {
			if _, err := to.Write(buffer[:n]); err != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}
