package engine

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/rules"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// startWithRules runs a proxy with these rules, from top to bottom.
func startWithRules(t *testing.T, list ...rules.Rule) (*rules.Set, *store.Store, *http.Client) {
	t.Helper()
	set := rules.NewSet(redact.New(nil))
	if err := set.Import(list); err != nil {
		t.Fatal(err)
	}
	st, client := startProxyWithOptions(t, Options{InsecureUpstream: true, Rules: set})
	return set, st, client
}

// countingServer counts the connections to it. An answered request must not
// make one.
type countingServer struct {
	*httptest.Server
	connections atomic.Int64
	host        string // with the port
}

func startServer(t *testing.T, secure, http2 bool, handler http.HandlerFunc) *countingServer {
	t.Helper()
	s := &countingServer{Server: httptest.NewUnstartedServer(handler)}
	s.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			s.connections.Add(1)
		}
	}
	s.EnableHTTP2 = http2
	if secure {
		s.StartTLS()
	} else {
		s.Start()
	}
	t.Cleanup(s.Close)
	s.host = s.Listener.Addr().String()
	return s
}

func get(t *testing.T, client *http.Client, address string) (*http.Response, string) {
	t.Helper()
	res, err := client.Get(address)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res, string(body)
}

func last(t *testing.T, st *store.Store) store.Session {
	t.Helper()
	s, ok := st.Get(st.LastID())
	if !ok {
		t.Fatal("the store is empty")
	}
	return s
}

var mockAction = rules.Actions{Mock: &rules.Mock{
	Status: 418, Headers: []rules.Header{{Name: "X-Mock", Value: "yes"}}, Body: `{"ok":true}`,
}}

// Mock, map local and block must work without a server, and must not touch one
// that is there.
func TestAnswersWithoutServer(t *testing.T) {
	file := filepath.Join(t.TempDir(), "answer.json")
	if err := os.WriteFile(file, []byte("[1,2]"), 0600); err != nil {
		t.Fatal(err)
	}
	actions := []struct {
		kind       string
		actions    rules.Actions
		wantStatus int
		wantBody   string
	}{
		{"mock", mockAction, 418, `{"ok":true}`},
		{"file", rules.Actions{MapLocal: &rules.MapLocal{File: file}}, 200, "[1,2]"},
		{"block", rules.Actions{Block: true}, 403, "Blocked by a rule of trafficmcp.\n"},
	}
	plain := startServer(t, false, false, echo)
	secure := startServer(t, true, true, echo)
	closed := startServer(t, true, false, echo)
	closed.Close()
	addresses := []string{
		plain.URL, secure.URL, "https://" + closed.host, "http://does-not-exist.invalid", "https://does-not-exist.invalid",
	}
	for _, action := range actions {
		for _, address := range addresses {
			t.Run(action.kind+" "+address, func(t *testing.T) {
				_, st, client := startWithRules(t, rules.Rule{Name: "The rule", Actions: action.actions})
				status, body := post(t, client, address+"/a?b=1", "sent by the client")
				if status != action.wantStatus || body != action.wantBody {
					t.Errorf("got %d %q", status, body)
				}
				s := last(t, st)
				if s.Status != action.wantStatus || string(s.ResponseBody) != action.wantBody || string(s.RequestBody) != "sent by the client" {
					t.Errorf("stored %d %q for %q", s.Status, s.ResponseBody, s.RequestBody)
				}
				if s.Answer != action.kind || len(s.Rules) != 1 || s.Rules[0].Name != "The rule" || s.Rules[0].Note != "" {
					t.Errorf("answer = %q, rules = %+v", s.Answer, s.Rules)
				}
				if s.URL != address+"/a?b=1" || s.Error != "" || s.Server != "" {
					t.Errorf("url %q, error %q, server %q", s.URL, s.Error, s.Server)
				}
			})
		}
	}
	if n := plain.connections.Load() + secure.connections.Load(); n != 0 {
		t.Errorf("the servers got %d connections", n)
	}
}

// Requests that no rule answers must still work on the same tunnel as those that
// one does, and so must hosts that are never answered.
func TestAnsweredAndRealRequestsShareATunnel(t *testing.T) {
	server := startServer(t, true, true, echo)
	_, st, client := startWithRules(t, rules.Rule{Match: rules.Match{Host: server.host, Path: "/mocked"}, Actions: mockAction})
	for i, path := range []string{"/real", "/mocked", "/real", "/mocked"} {
		status, _ := post(t, client, server.URL+path, "x")
		if want := map[string]int{"/real": 201, "/mocked": 418}[path]; status != want {
			t.Errorf("request %d to %s = %d", i, path, status)
		}
	}
	if n := server.connections.Load(); n != 1 {
		t.Errorf("%d connections", n)
	}
	list := st.Since(0)
	if len(list) != 4 || list[0].Connection != list[3].Connection {
		t.Errorf("%d sessions, or more than one tunnel", len(list))
	}
}

// A host without an answering rule keeps HTTP/2 with the client.
func TestHTTP2(t *testing.T) {
	server := startServer(t, true, true, echo)
	set, st, client := startWithRules(t, rules.Rule{Name: "Head", Actions: rules.Actions{
		SetRequestHeaders: []rules.Header{{Name: "X-A", Value: "1"}},
	}})
	if res, _ := get(t, client, server.URL); res.Proto != "HTTP/2.0" {
		t.Fatalf("proto = %s", res.Proto)
	}
	// The tunnel is open, and speaks HTTP/2, when this rule is made.
	if _, err := set.Add(rules.Rule{Name: "Mock", Match: rules.Match{Path: "/m"}, Actions: mockAction}, rules.Usual); err != nil {
		t.Fatal(err)
	}
	res, body := get(t, client, server.URL+"/m")
	if res.Proto != "HTTP/2.0" || res.StatusCode != 418 || body != `{"ok":true}` || res.Header.Get("X-Mock") != "yes" {
		t.Errorf("%s %d %q", res.Proto, res.StatusCode, body)
	}
	if s := last(t, st); s.Proto != "HTTP/2.0" || s.Answer != "mock" {
		t.Errorf("stored %s, %q", s.Proto, s.Answer)
	}
}

// The first tunnel to a server that is down opens for the rule. A request that
// no rule answers then has to fail with 502, every time.
func TestServerIsDown(t *testing.T) {
	down := startServer(t, true, false, echo)
	down.Close()
	// This one accepts connections, but does not speak TLS.
	broken := startServer(t, false, false, echo)
	for _, host := range []string{down.host, broken.host} {
		_, st, client := startWithRules(t, rules.Rule{Match: rules.Match{Path: "/mocked"}, Actions: mockAction})
		for _, path := range []string{"/a", "/mocked", "/b", "/c"} {
			want := 502
			if path == "/mocked" {
				want = 418
			}
			if status, body := post(t, client, "https://"+host+path, "x"); status != want {
				t.Errorf("%s = %d %q, want %d", path, status, body, want)
			}
			if s := last(t, st); (s.Error != "") != (want == 502) {
				t.Errorf("%s: error = %q", path, s.Error)
			}
		}
	}
}

// Some programs send plain HTTP through a tunnel too.
func TestAnswerInPlainTunnel(t *testing.T) {
	server := startServer(t, false, false, echo)
	_, st, client := startWithRules(t, rules.Rule{Match: rules.Match{Path: "/mocked"}, Actions: mockAction})
	conn := openTunnel(t, client, server.host)
	reader := bufio.NewReader(conn)
	for path, want := range map[string]int{"/mocked": 418, "/real": 201} {
		fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: %s\r\n\r\n", path, server.host)
		res, err := http.ReadResponse(reader, nil)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, res.Body)
		if res.StatusCode != want {
			t.Errorf("%s = %d", path, res.StatusCode)
		}
		if s := last(t, st); s.URL != server.URL+path || s.Status != want {
			t.Errorf("stored %s %d", s.URL, s.Status)
		}
	}
	if n := server.connections.Load(); n != 1 {
		t.Errorf("%d connections", n)
	}
}

func TestHeadAndNoContent(t *testing.T) {
	_, _, client := startWithRules(t,
		rules.Rule{Match: rules.Match{Path: "/204"}, Actions: rules.Actions{Mock: &rules.Mock{Status: 204, Body: "ignored"}}},
		rules.Rule{Actions: rules.Actions{Mock: &rules.Mock{Status: 200, Body: "five!"}}},
	)
	res, err := client.Head("http://none.invalid/")
	if err != nil {
		t.Fatal(err)
	}
	if res.ContentLength != 5 {
		t.Errorf("HEAD says %d bytes", res.ContentLength)
	}
	// If the 204 had a body, the next answer on this connection would be broken.
	for path, want := range map[string]string{"/204": "", "/": "five!"} {
		if _, body := get(t, client, "http://none.invalid"+path); body != want {
			t.Errorf("%s = %q", path, body)
		}
	}
}

func TestMapRemote(t *testing.T) {
	asked := startServer(t, true, true, echo)
	other := startServer(t, false, false, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		fmt.Fprintf(w, "%s %s %s %s", r.Method, r.Host, r.URL, body)
	})
	_, st, client := startWithRules(t,
		rules.Rule{Name: "First", Match: rules.Match{Host: asked.host}, Actions: rules.Actions{MapRemote: other.URL + "/v2"}},
		rules.Rule{Name: "Second", Actions: rules.Actions{MapRemote: "http://none.invalid"}},
	)
	_, body := post(t, client, asked.URL+"/users?id=1", "hi")
	if want := "POST " + other.host + " /v2/users?id=1 hi"; body != want {
		t.Errorf("the other server got %q, want %q", body, want)
	}
	if asked.connections.Load() != 0 {
		t.Error("the first server got a connection")
	}
	s := last(t, st)
	if s.URL != other.URL+"/v2/users?id=1" || s.AskedURL != asked.URL+"/users?id=1" || len(s.Rules) != 1 || s.Rules[0].Name != "First" || s.Answer != "" {
		t.Errorf("stored %s for %s, %+v", s.URL, s.AskedURL, s.Rules)
	}
}

func TestHeaders(t *testing.T) {
	server := startServer(t, true, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Server", "real")
		w.Header().Set("X-Old", "1")
		w.WriteHeader(map[string]int{"/missing": 404}[r.URL.Path] + map[bool]int{true: 200}[r.URL.Path != "/missing"])
		fmt.Fprintf(w, "%s|%s|%s", r.Header.Get("X-A"), r.Header.Get("User-Agent"), r.Header.Values("X-B"))
	})
	_, st, client := startWithRules(t,
		rules.Rule{Name: "One", Actions: rules.Actions{
			SetRequestHeaders:    []rules.Header{{Name: "X-A", Value: "one"}, {Name: "X-B", Value: "1"}, {Name: "X-B", Value: "2"}},
			RemoveRequestHeaders: []string{"user-agent"},
		}},
		rules.Rule{Name: "Two", Actions: rules.Actions{
			SetRequestHeaders:     []rules.Header{{Name: "X-A", Value: "two"}},
			SetResponseHeaders:    []rules.Header{{Name: "Server", Value: "changed"}},
			RemoveResponseHeaders: []string{"X-Old"},
		}},
		rules.Rule{Name: "Only for 4xx", Match: rules.Match{Status: "4xx"}, Actions: rules.Actions{
			SetResponseHeaders: []rules.Header{{Name: "X-Failed", Value: "yes"}},
		}},
	)
	res, body := get(t, client, server.URL)
	if !strings.HasPrefix(body, "two|") || !strings.HasSuffix(body, "|[1 2]") {
		t.Errorf("the server got %q", body)
	}
	if res.Header.Get("Server") != "changed" || res.Header.Get("X-Old") != "" || res.Header.Get("X-Failed") != "" {
		t.Errorf("header = %v", res.Header)
	}
	s := last(t, st)
	if s.RequestHeader.Get("X-A") != "two" || s.ResponseHeader.Get("Server") != "changed" || len(s.Rules) != 2 {
		t.Errorf("stored %v, %v, %+v", s.RequestHeader, s.ResponseHeader, s.Rules)
	}
	if res, _ := get(t, client, server.URL+"/missing"); res.Header.Get("X-Failed") != "yes" {
		t.Errorf("header of the 404 = %v", res.Header)
	}
	if s := last(t, st); len(s.Rules) != 3 {
		t.Errorf("rules of the 404 = %+v", s.Rules)
	}
}

func gzipped(text string) []byte {
	var out bytes.Buffer
	w := gzip.NewWriter(&out)
	io.WriteString(w, text)
	w.Close()
	return out.Bytes()
}

func TestReplaceText(t *testing.T) {
	server := startServer(t, true, true, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/plain")
		w.Header().Set("Content-Encoding", "gzip")
		w.Write(gzipped(fmt.Sprintf("got %s in %d, encoding %q", body, r.ContentLength, r.Header.Get("Content-Encoding"))))
	})
	_, st, client := startWithRules(t, rules.Rule{Name: "Edit", Actions: rules.Actions{
		ReplaceInRequest:  []redact.Replacement{{Old: "cat", New: "elephant"}},
		ReplaceInResponse: []redact.Replacement{{Old: "got", New: "The server has got"}},
	}})

	request, _ := http.NewRequest("POST", server.URL, bytes.NewReader(gzipped("a cat")))
	request.Header.Set("Content-Type", "text/plain")
	request.Header.Set("Content-Encoding", "gzip")
	request.Header.Set("Accept-Encoding", "gzip") // so that Go does not decode it
	res, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	const want = `The server has got a elephant in 10, encoding ""`
	if err != nil || string(body) != want || res.ContentLength != int64(len(want)) || res.Header.Get("Content-Encoding") != "" {
		t.Errorf("got %q (%d bytes), %v, %v", body, res.ContentLength, res.Header, err)
	}
	s := last(t, st)
	if string(s.RequestBody) != "a elephant" || string(s.ResponseBody) != want || s.RequestSize != 10 || s.ResponseSize != int64(len(want)) {
		t.Errorf("stored %q and %q", s.RequestBody, s.ResponseBody)
	}

	// If there is nothing to replace, the compressed body stays, and we say why.
	other, _ := http.NewRequest("GET", server.URL, nil)
	other.Header.Set("Accept-Encoding", "gzip")
	if res, err = client.Do(other); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if note := last(t, st).Rules[0].Note; note != "the request has no body" {
		t.Errorf("note = %q", note)
	}
}

// Streamed bodies pass as they are, and the session has to say so.
func TestStreamedBodiesStay(t *testing.T) {
	large := strings.Repeat("old ", store.SpillThreshold/4+100)
	server := startServer(t, false, false, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/events" {
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "data: old\n\n")
			return
		}
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/plain")
		w.Write(body)
	})
	edits := []redact.Replacement{{Old: "old", New: "new"}}
	_, st, client := startWithRules(t, rules.Rule{Actions: rules.Actions{
		ReplaceInRequest: edits, ReplaceInResponse: edits,
		// Without its type, nobody would see that this is an event stream.
		SetResponseHeaders: []rules.Header{{Name: "Content-Type", Value: "text/plain"}},
	}})
	if _, body := post(t, client, server.URL, large); body != large {
		t.Errorf("a large body has changed (%d bytes)", len(body))
	}
	s := waitForSession(t, st)
	if note := s.Rules[0].Note; !strings.Contains(note, "request body was not changed: it was passed on") || !strings.Contains(note, "response body was not changed: it was passed on") {
		t.Errorf("note = %q", note)
	}
	if _, body := get(t, client, server.URL+"/events"); body != "data: old\n\n" {
		t.Errorf("events = %q", body)
	}
}

func TestDelay(t *testing.T) {
	server := startServer(t, false, false, echo)
	_, st, client := startWithRules(t,
		rules.Rule{Match: rules.Match{Path: "/slow"}, Actions: rules.Actions{DelayMS: 150}},
		rules.Rule{Match: rules.Match{Path: "/never"}, Actions: rules.Actions{DelayMS: 60_000, Mock: &rules.Mock{Status: 200}}},
	)
	start := time.Now()
	post(t, client, server.URL+"/fast", "")
	if took := time.Since(start); took > 140*time.Millisecond {
		t.Skipf("this machine is too slow to tell (%v)", took)
	}
	post(t, client, server.URL+"/slow", "")
	if s := last(t, st); s.Duration < 150*time.Millisecond || len(s.Rules) != 1 {
		t.Errorf("took %v, rules %+v", s.Duration, s.Rules)
	}

	// A client that does not want to wait any more ends the delay.
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	request, _ := http.NewRequestWithContext(ctx, "GET", server.URL+"/never", nil)
	if _, err := client.Do(request); err == nil {
		t.Fatal("there was an answer")
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if s := last(t, st); strings.HasSuffix(s.URL, "/never") {
			if s.Error == "" {
				t.Error("the session does not say that the client has left")
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the delay goes on without a client")
		}
	}
}

// An agent can make many rules, and each of them can wait for a minute.
func TestDelaysOfAgentsShareALimit(t *testing.T) {
	rule := &rules.Active{Rule: rules.Rule{ID: "r1", By: rules.Agent, Actions: rules.Actions{DelayMS: 5_000}}}
	r := &ruled{waited: rules.MaxAgentDelay - 20}
	start := time.Now()
	r.delay(t.Context(), rule)
	r.delay(t.Context(), rule)
	if took := time.Since(start); took < 20*time.Millisecond || took > 4*time.Second {
		t.Errorf("waited %v", took)
	}
	if note := r.uses[0].Note; !strings.Contains(note, "waited only 20ms") || !strings.Contains(note, "waited only 0ms") {
		t.Errorf("note = %q", note)
	}
}

// A part of an answer must stay as it is: a changed length would not fit to its
// Content-Range, and a client puts the parts together.
func TestPartialContentStays(t *testing.T) {
	server := startServer(t, false, false, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Range", "bytes 0-4/10")
		w.WriteHeader(http.StatusPartialContent)
		io.WriteString(w, "hello")
	})
	_, st, client := startWithRules(t, rules.Rule{Actions: rules.Actions{ReplaceInResponse: []redact.Replacement{{Old: "hello", New: "bye"}}}})
	if _, body := get(t, client, server.URL); body != "hello" {
		t.Errorf("the client got %q", body)
	}
	if s := last(t, st); len(s.Rules) != 1 || !strings.Contains(s.Rules[0].Note, "only a part") {
		t.Errorf("rules = %+v", s.Rules)
	}
}

// A large upload to a mock has to end, and be there in full.
func TestLargeUploadToMock(t *testing.T) {
	_, st, client := startWithRules(t, rules.Rule{Actions: mockAction})
	large := strings.Repeat("x", 2*store.SpillThreshold)
	if status, _ := post(t, client, "https://none.invalid/", large); status != 418 {
		t.Errorf("status = %d", status)
	}
	s := last(t, st)
	if body, err := s.ReadBody(true, -1); err != nil || len(body) != len(large) || s.RequestSize != int64(len(large)) {
		t.Errorf("stored %d of %d bytes, %v", len(body), s.RequestSize, err)
	}
}

// A passthrough of the user wins over a rule, and an automatic one does not.
func TestRulesAndPassthrough(t *testing.T) {
	set := rules.NewSet(redact.New(nil))
	if _, err := set.Add(rules.Rule{Match: rules.Match{Host: "a.test"}, Actions: mockAction}, rules.Usual); err != nil {
		t.Fatal(err)
	}
	tunnels := newTunnels(store.New(1), []string{"listed.test"})
	tunnels.rules = set
	for _, host := range []string{"a.test", "b.test"} {
		tunnels.autoUntil[host] = time.Now().Add(time.Hour)
	}
	for authority, want := range map[string]string{"listed.test:443": "listed", "a.test:443": "", "b.test:443": "auto"} {
		if got := tunnels.passes(authority); got != want {
			t.Errorf("%s = %q, want %q", authority, got, want)
		}
	}
}

// A client that does not trust the CA must find the reason in the store, also in
// a tunnel that was opened for a rule.
func TestUntrustedClientWithRule(t *testing.T) {
	_, st, client := startWithRules(t, rules.Rule{Actions: mockAction})
	client.Transport.(*http.Transport).TLSClientConfig.RootCAs = nil
	for range 2 { // no automatic passthrough after the first one
		if _, err := client.Get("https://none.invalid/"); err == nil {
			t.Fatal("the certificate was accepted")
		}
	}
	for deadline := time.Now().Add(5 * time.Second); st.LastID() < 2; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d sessions", st.LastID())
		}
	}
	if s := last(t, st); !strings.Contains(s.Error, "may not trust the trafficmcp CA") {
		t.Errorf("error = %q", s.Error)
	}
}

// A request that names another host than its tunnel is marked, because sending
// it again would go to that other host.
func TestTunnelToAnotherHost(t *testing.T) {
	server := startServer(t, true, false, echo)
	st, client := startProxy(t, true)
	request, _ := http.NewRequest("GET", server.URL, nil)
	request.Host = "other.test"
	res, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if s := last(t, st); s.Server != server.host || s.URL != "https://other.test/" {
		t.Errorf("server = %q for %s", s.Server, s.URL)
	}

	// It is the same if the request never gets to the server.
	down := startServer(t, true, false, echo)
	down.Close()
	mock := rules.Rule{Match: rules.Match{Path: "/mocked"}, Actions: mockAction}
	for _, address := range []string{server.URL + "/mocked", down.URL + "/mocked", down.URL + "/down"} {
		_, st, client := startWithRules(t, mock)
		request, _ := http.NewRequest("GET", address, nil)
		request.Host = "other.test"
		if res, err := client.Do(request); err != nil {
			t.Fatal(err)
		} else {
			res.Body.Close()
		}
		if s := last(t, st); "https://"+s.Server+request.URL.Path != address {
			t.Errorf("server = %q for %s, which was sent to %s", s.Server, s.URL, address)
		}
	}
}

// A WebSocket connection to a host with a rule works, and no rule changes it.
func TestWebSocketIgnoresRules(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(echoAll))
	defer server.Close()
	_, st, client := startWithRules(t, rules.Rule{Actions: mockAction})
	address, _ := url.Parse(server.URL)
	echoOverWebSocket(t, client, "wss://"+address.Host)
	if s := last(t, st); s.WebSocket == nil || len(s.Rules) != 0 {
		t.Errorf("stored %+v", s)
	}
}

// Rules change while requests run through them.
func TestRulesChangeUnderLoad(t *testing.T) {
	server := startServer(t, false, false, echo)
	set, _, client := startWithRules(t)
	var wait sync.WaitGroup
	stop := make(chan struct{})
	wait.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
				made, err := set.Add(rules.Rule{Actions: mockAction}, rules.Usual)
				if err != nil {
					t.Error(err)
					return
				}
				set.Delete(made.ID, rules.User)
			}
		}
	})
	var requests sync.WaitGroup
	for range 4 {
		requests.Go(func() {
			for range 50 {
				res, err := client.Get(server.URL)
				if err != nil {
					t.Error(err)
					return
				}
				io.Copy(io.Discard, res.Body)
				res.Body.Close()
				if res.StatusCode != 201 && res.StatusCode != 418 {
					t.Errorf("status = %d", res.StatusCode)
				}
			}
		})
	}
	requests.Wait()
	close(stop)
	wait.Wait()
}
