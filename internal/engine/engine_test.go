package engine

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/ca"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// startProxy runs a real proxy on a free port. It returns the store that the
// proxy fills, and a client that uses the proxy and trusts its CA.
func startProxy(t *testing.T, insecureUpstream bool, passthrough ...string) (*store.Store, *http.Client) {
	t.Helper()
	return startProxyWithOptions(t, Options{InsecureUpstream: insecureUpstream, Passthrough: passthrough})
}

func startProxyWithOptions(t *testing.T, opts Options) (*store.Store, *http.Client) {
	t.Helper()
	_, st, client := startEngine(t, opts)
	return st, client
}

func startEngine(t *testing.T, opts Options) (*Engine, *store.Store, *http.Client) {
	t.Helper()
	authority, err := ca.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	st := store.NewWithDisk(t.TempDir(), store.DefaultMaxBodyBytes, store.DefaultMaxDisk)
	t.Cleanup(func() { st.Close() })
	opts.CA, opts.Store = authority, st
	engine, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go engine.Serve(ln)
	t.Cleanup(func() { engine.Close() })

	return engine, st, newClient(t, "http://"+ln.Addr().String(), authority.CertPath())
}

func newClient(t *testing.T, proxyURL, caPath string) *http.Client {
	t.Helper()
	// Read the CA from its file, because that is what a real client does.
	pem, err := os.ReadFile(caPath)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		t.Fatalf("no certificate in %s", caPath)
	}
	address, err := url.Parse(proxyURL)
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{
		Proxy:             http.ProxyURL(address),
		TLSClientConfig:   &tls.Config{RootCAs: roots},
		ForceAttemptHTTP2: true, // a custom TLSClientConfig turns HTTP/2 off otherwise
	}
	t.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Transport: transport, Timeout: 20 * time.Second}
}

// post sends a body and returns the status and the body of the answer.
func post(t *testing.T, client *http.Client, url, body string) (int, string) {
	t.Helper()
	res, err := client.Post(url, "text/plain", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	answer, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, string(answer)
}

// waitForSession returns session 1. Streamed exchanges are stored just after
// the client has received everything, so a test has to wait for them.
func waitForSession(t *testing.T, st *store.Store) store.Session {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		if s, ok := st.Get(1); ok {
			return s
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the exchange never reached the store")
	return store.Session{}
}

// echo answers with the request body and status 201.
func echo(w http.ResponseWriter, r *http.Request) {
	// Read everything before answering. Go's HTTP/1 server stops reading a
	// large request body as soon as the handler starts to write.
	body, _ := io.ReadAll(r.Body)
	w.Header().Set("Content-Type", "text/plain")
	w.WriteHeader(http.StatusCreated)
	w.Write(body)
}

func TestCaptureHTTPAndHTTPS(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(echo))
	defer plain.Close()
	secure := httptest.NewTLSServer(http.HandlerFunc(echo))
	defer secure.Close()
	secure2 := httptest.NewUnstartedServer(http.HandlerFunc(echo))
	secure2.EnableHTTP2 = true
	secure2.StartTLS()
	defer secure2.Close()

	// go-mitmproxy cannot be given extra root certificates. The certificate of
	// httptest is signed by nobody, so the check has to be off for this test.
	st, client := startProxy(t, true)

	tests := []struct {
		name          string
		url           string
		wantProto     string
		wantDecrypted bool
	}{
		{"plain HTTP", plain.URL + "/plain?q=1", "HTTP/1.1", false},
		{"HTTPS", secure.URL + "/secure?q=1", "HTTP/1.1", true},
		{"HTTPS with HTTP/2", secure2.URL + "/secure2?q=1", "HTTP/2.0", true},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if status, answer := post(t, client, tt.url, "hello"); status != 201 || answer != "hello" {
				t.Fatalf("client got %d %q, want 201 \"hello\"", status, answer)
			}

			// No waiting: the exchange is stored before the client gets its answer.
			got, ok := st.Get(uint64(i + 1))
			if !ok {
				t.Fatal("the exchange is not in the store")
			}
			if got.Method != "POST" || got.URL != tt.url || got.Status != 201 || got.Proto != tt.wantProto {
				t.Errorf("got %s %s %d %s, want POST %s 201 %s",
					got.Method, got.URL, got.Status, got.Proto, tt.url, tt.wantProto)
			}
			if got.Decrypted != tt.wantDecrypted {
				t.Errorf("Decrypted = %v, want %v", got.Decrypted, tt.wantDecrypted)
			}
			if string(got.RequestBody) != "hello" || string(got.ResponseBody) != "hello" {
				t.Errorf("bodies = %q and %q, want \"hello\" twice", got.RequestBody, got.ResponseBody)
			}
			if got.ResponseHeader.Get("Content-Type") != "text/plain" || got.Error != "" {
				t.Errorf("headers = %v, error = %q", got.ResponseHeader, got.Error)
			}
		})
	}
	if got := st.LastID(); got != uint64(len(tests)) {
		t.Errorf("stored %d exchanges, want %d (each one exactly once)", got, len(tests))
	}
}

func TestCaptureFailures(t *testing.T) {
	// Take a free port and give it back, so that nothing listens on it.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := ln.Addr().String()
	ln.Close()

	tests := []struct{ name, url, wantMethod, wantURL string }{
		{"plain HTTP", "http://" + closed + "/x", "GET", "http://" + closed + "/x"},
		{"HTTPS", "https://" + closed + "/x", "CONNECT", closed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st, client := startProxy(t, false)
			// HTTP gives a 502 answer here and HTTPS an error. Only the store matters.
			if res, err := client.Get(tt.url); err == nil {
				res.Body.Close()
			}
			got := waitForSession(t, st)
			if got.Method != tt.wantMethod || got.URL != tt.wantURL || got.Status != 0 || got.Error == "" {
				t.Errorf("got %s %s %d %q, want %s %s 0 and an error",
					got.Method, got.URL, got.Status, got.Error, tt.wantMethod, tt.wantURL)
			}
		})
	}
}

// Without InsecureUpstream, the proxy must not hide a bad certificate from the
// client: the client sees only our certificate and cannot check for itself.
func TestUntrustedServerIsRefused(t *testing.T) {
	secure := httptest.NewTLSServer(http.HandlerFunc(echo))
	defer secure.Close()
	// Use a name to isolate upstream verification from the IP and SNI fallback.
	address := strings.Replace(secure.URL, "127.0.0.1", "localhost", 1)

	_, client := startProxy(t, false)
	if res, err := client.Get(address); err == nil {
		res.Body.Close()
		t.Errorf("got status %d from a server with an untrusted certificate, want an error", res.StatusCode)
	}

	// The same request has to work without the check. Otherwise the error above
	// could have any cause.
	_, client = startProxy(t, true)
	if status, _ := post(t, client, address, ""); status != 201 {
		t.Errorf("status = %d with InsecureUpstream, want 201", status)
	}
}

func TestLargeBodiesSpill(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(echo))
	defer plain.Close()
	st, client := startProxy(t, false)

	large := strings.Repeat("0123456789", (3<<20)/10+1)
	if status, answer := post(t, client, plain.URL, large); status != 201 || answer != large {
		t.Fatalf("client got %d and %d bytes, want 201 and the %d bytes it sent", status, len(answer), len(large))
	}

	got := waitForSession(t, st)
	if size := int64(len(large)); got.RequestSize != size || got.ResponseSize != size {
		t.Errorf("sizes = %d and %d, want %d", got.RequestSize, got.ResponseSize, size)
	}
	if len(got.RequestBody) != 0 || len(got.ResponseBody) != 0 {
		t.Fatal("large bodies stayed in memory")
	}
	for _, request := range []bool{true, false} {
		data, err := got.ReadBody(request, -1)
		if err != nil || string(data) != large {
			t.Fatalf("read spilled body: got %d bytes, %v", len(data), err)
		}
	}
	if got.Error != "" {
		t.Errorf("Error = %q, want none", got.Error)
	}
}

func TestEventStream(t *testing.T) {
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		time.Sleep(20 * time.Millisecond) // the clock of Windows moves in steps, and the first event has to take some time
		io.WriteString(w, "data: one\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-release:
			io.WriteString(w, "data: two\n\n")
		case <-r.Context().Done():
		}
	}))
	defer upstream.Close()

	tests := []struct {
		name      string
		finish    func(body io.ReadCloser)
		wantBody  string
		wantError bool
	}{
		{"client disconnects", func(body io.ReadCloser) { body.Close() }, "data: one\n\n", true},
		{"complete", func(body io.ReadCloser) { time.Sleep(50 * time.Millisecond); close(release); io.ReadAll(body) }, "data: one\n\ndata: two\n\n", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st, client := startProxy(t, false)
			res, err := client.Get(upstream.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()

			// The first event must arrive while the server is still busy.
			first := make([]byte, len("data: one\n\n"))
			if _, err := io.ReadFull(res.Body, first); err != nil {
				t.Fatal(err)
			}
			tt.finish(res.Body)

			got := waitForSession(t, st)
			if string(got.ResponseBody) != tt.wantBody || got.Status != 200 || (got.Error != "") != tt.wantError {
				t.Errorf("got %d %q, error %q; want 200 %q, error: %v",
					got.Status, got.ResponseBody, got.Error, tt.wantBody, tt.wantError)
			}
			// When a piece was there matters for replies of language models.
			one, all := got.ArrivedAt(int64(len(first))), got.ArrivedAt(got.ResponseSize)
			if one <= 0 || all > got.Duration || (!tt.wantError && all-one < 40*time.Millisecond) {
				t.Errorf("the pieces came after %s and %s, and the end after %s", one, all, got.Duration)
			}
		})
	}
}

// A client keeps its connection to the proxy open and sends the next request
// over it, also when that request is for another server. Each request must
// reach the server it names, whether or not the earlier server still runs.
func TestKeptConnectionFollowsTheHost(t *testing.T) {
	named := func(name string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, name)
		}))
	}
	first, second, third := named("first"), named("second"), named("third")
	defer third.Close()
	_, client := startProxy(t, false)

	reused := 0
	get := func(server *httptest.Server) string {
		t.Helper()
		trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
			if info.Reused {
				reused++
			}
		}}
		request, err := http.NewRequest(http.MethodGet, server.URL, nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := client.Do(request.WithContext(httptrace.WithClientTrace(request.Context(), trace)))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return fmt.Sprintf("%d %s", res.StatusCode, body)
	}

	for _, step := range []struct {
		server *httptest.Server
		want   string
	}{{first, "200 first"}, {second, "200 second"}, {first, "200 first"}} {
		if got := get(step.server); got != step.want {
			t.Errorf("GET %s = %q, want %q", step.server.URL, got, step.want)
		}
	}
	if reused == 0 {
		t.Fatal("the client never reused its proxy connection, so the test proves nothing")
	}

	// A server stops: the one that was asked last, and then the one that was
	// asked first. A restarted program comes back on another port.
	second.Close()
	if got, want := get(third), "200 third"; got != want {
		t.Errorf("after a server stopped, GET %s = %q, want %q", third.URL, got, want)
	}
	first.Close()
	if got, want := get(third), "200 third"; got != want {
		t.Errorf("after the first server stopped, GET %s = %q, want %q", third.URL, got, want)
	}
}

// The engine reaches into go-mitmproxy's unexported fields to tune its shared
// client. New fails if a new go-mitmproxy version moves them.
func TestSharedClientIsTuned(t *testing.T) {
	authority, err := ca.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	st := store.NewWithDisk(t.TempDir(), store.DefaultMaxBodyBytes, store.DefaultMaxDisk)
	defer st.Close()
	engine, err := New(Options{CA: authority, Store: st})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	client, err := attackerField[*http.Client](engine.proxy, "client")
	if err != nil {
		t.Fatal(err)
	}
	transport := client.Transport.(*sharedTransport).everybody.(*http.Transport)
	if transport.MaxIdleConnsPerHost != keepIdlePerServer {
		t.Errorf("MaxIdleConnsPerHost = %d, want %d", transport.MaxIdleConnsPerHost, keepIdlePerServer)
	}
}

// Close ends all exchanges, and each one that was still open gets stored as
// failed. Without that, "record" could not show what a program was waiting for.
func TestCloseStoresOpenExchanges(t *testing.T) {
	arrived := make(chan struct{})
	never := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		<-r.Context().Done()
	})
	plain := httptest.NewServer(never)
	defer plain.Close()
	secure := httptest.NewTLSServer(never)
	defer secure.Close()
	for _, address := range []string{plain.URL, secure.URL} {
		engine, st, client := startEngine(t, Options{InsecureUpstream: true})
		failed := make(chan error, 1)
		go func() {
			response, err := client.Get(address)
			if err == nil {
				response.Body.Close()
			}
			failed <- err
		}()
		<-arrived
		engine.Close()
		if open := engine.Settle(3 * time.Second); open != 0 {
			t.Errorf("%s: %d exchanges are still open", address, open)
		}
		if s, ok := st.Get(1); !ok || s.Error == "" {
			t.Errorf("%s: stored %+v, want one that failed", address, s)
		}
		client.CloseIdleConnections()
		if t.Failed() {
			return // the client could wait for ever
		}
		<-failed
	}
}
