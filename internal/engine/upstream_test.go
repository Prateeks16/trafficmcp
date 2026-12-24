package engine

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/sirupsen/logrus"
)

// The password has every kind of character that a URL writes differently.
const (
	corpUser     = "corp user"
	corpPassword = `p@ss:w%rd/+?#é`
)

// corpProxy is an upstream proxy that wants a login. It alone knows where the
// hosts ending in .test are. So a connection that goes around it fails, as it
// would in a company.
type corpProxy struct {
	*httptest.Server
	hosts map[string]string // "shop.test:443" -> "127.0.0.1:1234"

	mu    sync.Mutex
	asked []string // "CONNECT shop.test:443", one for each request with a good login
}

func startCorpProxy(t *testing.T, secure bool) *corpProxy {
	p := &corpProxy{hosts: make(map[string]string)}
	p.Server = httptest.NewUnstartedServer(p)
	p.EnableHTTP2 = true // Go must not choose it, as it cannot ask for tunnels with it
	if secure {
		p.StartTLS()
	} else {
		p.Start()
	}
	t.Cleanup(p.Close)
	return p
}

func (p *corpProxy) url(password string) *url.URL {
	address, _ := url.Parse(p.URL)
	address.User = url.UserPassword(corpUser, password)
	return address
}

func (p *corpProxy) take() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	asked := p.asked
	p.asked = nil
	return asked
}

func (p *corpProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	login := "Basic " + base64.StdEncoding.EncodeToString([]byte(corpUser+":"+corpPassword))
	if r.Header.Get("Proxy-Authorization") != login {
		w.Header().Set("Proxy-Authenticate", `Basic realm="corp"`)
		http.Error(w, "who are you?", http.StatusProxyAuthRequired)
		return
	}
	p.mu.Lock()
	p.asked = append(p.asked, r.Method+" "+r.Host)
	p.mu.Unlock()
	target, ok := p.hosts[r.Host]
	if !ok {
		http.Error(w, "no such host", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodConnect {
		request := r.Clone(r.Context())
		request.RequestURI, request.URL.Host = "", target
		response, err := http.DefaultTransport.RoundTrip(request)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer response.Body.Close()
		w.WriteHeader(response.StatusCode)
		io.Copy(w, response.Body)
		return
	}
	server, err := net.Dial("tcp", target)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	client, buffered, err := w.(http.Hijacker).Hijack()
	if err != nil {
		server.Close()
		return
	}
	io.WriteString(client, "HTTP/1.1 200 OK\r\n\r\n")
	pipe(client, buffered, server, server)
}

// echoAll answers HTTP requests like echo, and sends WebSocket messages back.
func echoAll(w http.ResponseWriter, r *http.Request) {
	if !websocket.IsWebSocketUpgrade(r) {
		echo(w, r)
		return
	}
	conn, err := new(websocket.Upgrader).Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	for {
		kind, message, err := conn.ReadMessage()
		if err != nil {
			return
		}
		conn.WriteMessage(kind, message)
	}
}

func echoOverWebSocket(t *testing.T, client *http.Client, address string) {
	t.Helper()
	transport := client.Transport.(*http.Transport)
	dialer := websocket.Dialer{Proxy: transport.Proxy, TLSClientConfig: transport.TLSClientConfig.Clone(), HandshakeTimeout: 10 * time.Second}
	dialer.TLSClientConfig.NextProtos = nil
	conn, _, err := dialer.Dial(address, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	if err := conn.WriteMessage(websocket.TextMessage, []byte("hello")); err != nil {
		t.Fatal(err)
	}
	if _, message, err := conn.ReadMessage(); err != nil || string(message) != "hello" {
		t.Fatalf("got %q, %v", message, err)
	}
}

// Every way out of the proxy has to go through the upstream proxy.
func TestUpstreamCarriesEverything(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(echoAll))
	defer plain.Close()
	secure := httptest.NewTLSServer(http.HandlerFunc(echoAll))
	defer secure.Close()

	hello := func(t *testing.T, client *http.Client, address string) {
		if status, answer := post(t, client, address, "hello"); status != 201 || answer != "hello" {
			t.Fatalf("got %d %q", status, answer)
		}
	}
	tests := []struct {
		name, address string
		run           func(*testing.T, *http.Client, string)
		want          string // what the upstream proxy is asked, at least once
	}{
		{"plain HTTP", "http://plain.test/", hello, "POST plain.test"},
		{"decrypted HTTPS", "https://secure.test/", hello, "CONNECT secure.test:443"},
		{"passthrough", "https://tunnel.test/", hello, "CONNECT tunnel.test:443"},
		{"ws", "ws://plain.test/", echoOverWebSocket, "CONNECT plain.test:80"},
		{"wss", "wss://secure.test/", echoOverWebSocket, "CONNECT secure.test:443"},
	}
	for _, scheme := range []string{"http", "https"} {
		corp := startCorpProxy(t, scheme == "https")
		corp.hosts = map[string]string{
			"plain.test": plain.Listener.Addr().String(), "plain.test:80": plain.Listener.Addr().String(),
			"secure.test:443": secure.Listener.Addr().String(), "tunnel.test:443": secure.Listener.Addr().String(),
		}
		for _, tt := range tests {
			t.Run(scheme+" proxy, "+tt.name, func(t *testing.T) {
				st, client := startProxyWithOptions(t, Options{
					InsecureUpstream: true, Passthrough: []string{"tunnel.test"}, Upstream: corp.url(corpPassword),
				})
				if tt.name == "passthrough" {
					client.Transport.(*http.Transport).TLSClientConfig.InsecureSkipVerify = true
				}
				tt.run(t, client, tt.address)
				client.CloseIdleConnections()
				asked := corp.take()
				if len(asked) == 0 {
					t.Fatal("the upstream proxy was not asked")
				}
				for _, request := range asked {
					if request != tt.want {
						t.Errorf("the upstream proxy was asked for %q, want %q", request, tt.want)
					}
				}
				if s := waitForSession(t, st); s.Error != "" || s.ServerIP != "" {
					t.Errorf("error %q, server IP %q (the address of the server is not known)", s.Error, s.ServerIP)
				}
			})
		}
	}
}

func TestUpstreamBypass(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(echo))
	defer server.Close()
	corp := startCorpProxy(t, false)
	_, client := startProxyWithOptions(t, Options{InsecureUpstream: true, Upstream: corp.url(corpPassword)})
	for _, host := range []string{"127.0.0.1", "localhost"} {
		if status, _ := post(t, client, strings.Replace(server.URL, "127.0.0.1", host, 1), ""); status != 201 {
			t.Errorf("%s: status %d", host, status)
		}
	}
	if asked := corp.take(); len(asked) != 0 {
		t.Errorf("the upstream proxy was asked for %q", asked)
	}

	up := &upstream{proxy: corp.url(corpPassword), bypass: []string{" intra.example ", "*.corp.example", ""}}
	for host, want := range map[string]bool{
		"example.com": true, "example.com:443": true, "corp.example": true, "192.0.2.1:80": true, "[2001:db8::1]:443": true,
		"localhost:3000": false, "LOCALHOST": false, "127.1.2.3:80": false, "[::1]:443": false, "::1": false, "[::ffff:127.0.0.1]:80": false,
		"Intra.Example:8080": false, "git.corp.example": false,
		"0.0.0.0:3000": false, "[::]:3000": false, "app.localhost:3000": false, "App.Localhost.": false, "notlocalhost": true,
	} {
		if got := up.uses(host); got != want {
			t.Errorf("uses(%q) = %v, want %v", host, got, want)
		}
	}
	if new(upstream).uses("example.com") {
		t.Error("without an upstream proxy, everything has to be direct")
	}
}

// What goes wrong at the upstream proxy has to name it, and must not show its
// password anywhere, not even in the most detailed log.
func TestUpstreamFailures(t *testing.T) {
	const wrong = "S3cret@wrong"
	corp := startCorpProxy(t, false)
	gone := httptest.NewServer(nil)
	gone.Close()
	goneURL, _ := url.Parse(gone.URL)
	goneURL.User = url.UserPassword(corpUser, wrong)

	var logs syncBuffer
	logrus.SetOutput(&logs)
	SetVerbose(true)
	defer func() {
		logrus.SetOutput(io.Discard)
		SetVerbose(false)
	}()
	tests := []struct {
		name  string
		proxy *url.URL
		want  string
	}{
		{"refused login", corp.url(wrong), "the upstream proxy " + corp.URL + " refused the login (407"},
		{"no proxy there", goneURL, "cannot connect through the upstream proxy " + gone.URL},
	}
	addresses := []string{"http://plain.test/", "https://secure.test/", "https://tunnel.test/"}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st, client := startProxyWithOptions(t, Options{Passthrough: []string{"tunnel.test"}, Upstream: tt.proxy})
			for i, address := range addresses {
				if response, err := client.Get(address); err == nil {
					response.Body.Close()
					if response.StatusCode != http.StatusBadGateway {
						t.Errorf("%s: status %d, want 502", address, response.StatusCode)
					}
				}
				if err := st.Wait(t.Context(), uint64(i)); err != nil {
					t.Fatal(err)
				}
				s, _ := st.Get(uint64(i + 1))
				if s.Status != 0 || !strings.Contains(s.Error, tt.want) {
					t.Errorf("%s: status %d, error %q; want %q", address, s.Status, s.Error, tt.want)
				}
			}
			// Some clients send even https:// to a proxy without a tunnel.
			sendWithoutTunnel(t, client, "https://secure.test/")
			if err := st.Wait(t.Context(), uint64(len(addresses))); err != nil {
				t.Fatal(err)
			}
			if s, _ := st.Get(st.LastID()); s.Status != 0 || !strings.Contains(s.Error, tt.want) {
				t.Errorf("https without a tunnel: status %d, error %q; want %q", s.Status, s.Error, tt.want)
			}
			noPassword(t, "a session", fmt.Sprintf("%+v", st.Since(0)))
		})
	}
	if !strings.Contains(logs.String(), "refused the login") {
		t.Error("the log does not mention the refused login")
	}
	noPassword(t, "the log", logs.String())
}

// The upstream proxy can also refuse to connect to one server.
func TestUpstreamRefusesServer(t *testing.T) {
	corp := startCorpProxy(t, false)
	st, client := startProxyWithOptions(t, Options{Upstream: corp.url(corpPassword)})
	if _, err := client.Get("https://unknown.test/"); err == nil {
		t.Error("connected to a server that the upstream proxy refuses")
	}
	sendWithoutTunnel(t, client, "https://unknown.test/")
	if err := st.Wait(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	want := "the upstream proxy " + corp.URL + " refused to connect to unknown.test:443: 403 Forbidden"
	for _, s := range st.Since(0) {
		if !strings.Contains(s.Error, want) {
			t.Errorf("session %d: error %q, want %q", s.ID, s.Error, want)
		}
	}
}

// sendWithoutTunnel sends "GET https://..." to the proxy, and expects a 502.
func sendWithoutTunnel(t *testing.T, client *http.Client, address string) {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, address, nil)
	proxyURL, _ := client.Transport.(*http.Transport).Proxy(request)
	conn, err := net.Dial("tcp", proxyURL.Host)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: %s\r\n\r\n", address, request.Host)
	response, err := http.ReadResponse(bufio.NewReader(conn), request)
	if err != nil || response.StatusCode != http.StatusBadGateway {
		t.Errorf("GET %s without a tunnel: %v, %v; want status 502", address, response, err)
	}
}

func noPassword(t *testing.T, place, text string) {
	t.Helper()
	encoded := base64.StdEncoding.EncodeToString([]byte(corpUser + ":S3cret@wrong"))
	for _, secret := range []string{"S3cret", encoded} {
		if strings.Contains(text, secret) {
			t.Errorf("%s shows the password of the upstream proxy:\n%s", place, text)
		}
	}
}

type syncBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}

// The relay must not let other programs on this machine use the login.
func TestRelayIsPrivate(t *testing.T) {
	up := &upstream{proxy: startCorpProxy(t, false).url(corpPassword)}
	if err := up.startRelay(); err != nil {
		t.Fatal(err)
	}
	defer up.close()
	relay := *up.relay
	relay.User = url.UserPassword("trafficmcp", "guess")
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(&relay)}, Timeout: 5 * time.Second}
	for _, address := range []string{"http://plain.test/", "https://secure.test/"} {
		response, err := client.Get(address)
		if err == nil {
			response.Body.Close()
		}
		if err == nil && response.StatusCode != http.StatusForbidden {
			t.Errorf("%s: status %d, want 403", address, response.StatusCode)
		}
	}
}

func TestParseUpstream(t *testing.T) {
	for text, want := range map[string]string{
		"http://proxy.corp:8080":                "http://proxy.corp:8080",
		"proxy.corp:8080":                       "http://proxy.corp:8080",
		"https://me:p%40ss@proxy.corp":          "https://proxy.corp",
		"http://me:secret@proxy.corp:3128/":     "http://proxy.corp:3128",
		"http://me:secret@proxy.corp:80 80":     "",
		"http://me:secret/more@proxy.corp:8080": "",
		"http://me:123/secret@proxy.corp:8080":  "",
		"http://me:12?secret@proxy.corp:8080":   "",
		"http://me:12#secret@proxy.corp:8080":   "",
		"http://me:sec%ret@proxy.corp:8080":     "",
		"socks5://me:secret@proxy.corp:1080":    "",
		"http://":                               "",
	} {
		proxy, err := ParseUpstream(text)
		if want == "" {
			if err == nil {
				t.Errorf("%s: no error", text)
			} else if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "12") {
				t.Errorf("%s: the error repeats the password: %v", text, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", text, err)
		} else if got := (&upstream{proxy: proxy}).name(); got != want {
			t.Errorf("%s: name %s, want %s", text, got, want)
		}
	}
}

func TestPointsTo(t *testing.T) {
	own := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 8888}
	for text, want := range map[string]bool{
		"http://127.0.0.1:8888": true, "http://me:pw@localhost:8888": true, "http://0.0.0.0:8888": true,
		"http://127.0.0.1:8889": false, "http://192.0.2.1:8888": false, "http://127.0.0.1": false,
	} {
		proxy, err := ParseUpstream(text)
		if err != nil {
			t.Fatal(err)
		}
		if got := PointsTo(proxy, own); got != want {
			t.Errorf("%s: %v, want %v", text, got, want)
		}
	}
}
