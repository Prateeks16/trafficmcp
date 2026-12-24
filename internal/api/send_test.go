package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/loopback"
	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/rules"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// sender stands for the engine. It keeps the last request.
type sender struct {
	request *http.Request
	body    string
	mark    store.Replay
	err     error
}

func (s *sender) send(_ context.Context, request *http.Request, mark store.Replay) (uint64, error) {
	body, _ := io.ReadAll(request.Body)
	s.request, s.body, s.mark = request, string(body), mark
	return 99, s.err
}

func sendHandler(st *store.Store) (http.Handler, *sender) {
	set := rules.NewSet(redact.New(nil))
	set.Reserve("127.0.0.1:8889")
	out := new(sender)
	return newHandler(Options{Store: st, MCP: http.NotFoundHandler(), Rules: set, Send: out.send}), out
}

func draftOf(t *testing.T, handler http.Handler, path string) draftJSON {
	t.Helper()
	res := send(handler, "GET", path, "")
	var draft draftJSON
	if err := json.Unmarshal(res.Body.Bytes(), &draft); err != nil || res.Code != 200 {
		t.Fatalf("%s = %d %s", path, res.Code, res.Body)
	}
	return draft
}

func TestDraftAndSend(t *testing.T) {
	st := store.New(store.DefaultMaxBodyBytes)
	packed := string(gzipped(t, `{"a":1}`))
	header := http.Header{
		"Content-Type": {"application/json"}, "Content-Encoding": {"gzip"}, "Content-Length": {"30"},
		"Cookie": {"a=1", "b=2"}, "Connection": {"keep-alive"}, ":authority": {"a.test"},
	}
	st.Add(store.Session{Method: "PUT", URL: "https://a.test/x?q=1", RequestHeader: header, RequestBody: []byte(packed), RequestSize: int64(len(packed))})
	handler, sent := sendHandler(st)

	draft := draftOf(t, handler, "/api/sessions/1/draft")
	if draft.Method != "PUT" || draft.URL != "https://a.test/x?q=1" || draft.Body != `{"a":1}` || draft.Kept != nil {
		t.Errorf("draft = %+v", draft)
	}
	if len(draft.Headers) != 3 {
		t.Errorf("headers = %+v", draft.Headers)
	}

	tests := []struct {
		name, body                   string
		keep                         bool
		wantBody, wantContentEncoded string
	}{
		{"unchanged", `{"a":1}`, false, packed, "gzip"},
		{"kept", "", true, packed, "gzip"},
		{"edited", `{"a":2}`, false, `{"a":2}`, ""},
		{"emptied", "", false, "", ""},
	}
	for _, tt := range tests {
		edit := map[string]any{"method": "post", "url": draft.URL, "headers": draft.Headers, "body": tt.body, "keep_body": tt.keep, "of": 1}
		data, _ := json.Marshal(edit)
		res := send(handler, "POST", "/api/send", string(data))
		if res.Code != 200 || strings.TrimSpace(res.Body.String()) != `{"id":99}` {
			t.Fatalf("%s: %d %s", tt.name, res.Code, res.Body)
		}
		r := sent.request
		if sent.body != tt.wantBody || r.Header.Get("Content-Encoding") != tt.wantContentEncoded || r.ContentLength != int64(len(tt.wantBody)) {
			t.Errorf("%s: sent %q, %v, length %d", tt.name, sent.body, r.Header, r.ContentLength)
		}
		if r.Method != "POST" || r.URL.String() != draft.URL || strings.Join(r.Header["Cookie"], ",") != "a=1,b=2" || r.Header.Get("User-Agent") != "" {
			t.Errorf("%s: sent %s %s %v", tt.name, r.Method, r.URL, r.Header)
		}
		if !sent.mark.ByUser || sent.mark.Of != 1 {
			t.Errorf("%s: mark = %+v", tt.name, sent.mark)
		}
	}
}

// The form cannot show these bodies. It says why, and they can go along as they are.
func TestDraftKeepsBody(t *testing.T) {
	large := bytes.Repeat([]byte("a"), maxText+1)
	tests := []struct {
		name string
		s    store.Session
		why  string
	}{
		{"binary", store.Session{RequestBody: []byte{0xff, 0}, RequestSize: 2, RequestHeader: http.Header{"Content-Type": {"image/png"}}}, "binary, image/png"},
		{"incomplete", store.Session{RequestBody: []byte("abc"), RequestSize: 5}, "only the first 3B of 5B were captured"},
		{"large", store.Session{RequestBody: large, RequestSize: int64(len(large))}, "over 1.0MB"},
		{"latin1", store.Session{RequestBody: []byte("\xe9"), RequestSize: 1, RequestHeader: http.Header{"Content-Type": {"text/plain; charset=latin1"}}}, "not UTF-8 text"},
		{"damaged", store.Session{RequestBody: []byte("x"), RequestSize: 1, RequestHeader: http.Header{"Content-Encoding": {"gzip"}}}, "damaged gzip data"},
	}
	for _, tt := range tests {
		st := store.New(store.DefaultMaxBodyBytes)
		tt.s.Method, tt.s.URL = "POST", "http://a.test/"
		st.Add(tt.s)
		handler, sent := sendHandler(st)
		draft := draftOf(t, handler, "/api/sessions/1/draft")
		if draft.Kept == nil || draft.Kept.Why != tt.why || draft.Kept.Size != len(tt.s.RequestBody) || draft.Body != "" {
			t.Errorf("%s: %+v, %+v", tt.name, draft.Kept, draft.Body)
		}
		send(handler, "POST", "/api/send", `{"method":"POST","url":"http://a.test/","keep_body":true,"of":1}`)
		if sent.body != string(tt.s.RequestBody) || sent.request.Header.Get("Content-Encoding") != tt.s.RequestHeader.Get("Content-Encoding") {
			t.Errorf("%s: sent %d bytes, %v", tt.name, len(sent.body), sent.request.Header)
		}
		send(handler, "POST", "/api/send", `{"method":"POST","url":"http://a.test/","body":"new","of":1}`)
		if sent.body != "new" || sent.request.Header.Get("Content-Encoding") != "" {
			t.Errorf("%s: sent %q, %v", tt.name, sent.body, sent.request.Header)
		}
	}
}

func TestSendErrorsNameTheField(t *testing.T) {
	st := testStore()
	tunnel := st.Add(store.Session{Method: "CONNECT", URL: "a.test:443"})
	handler, sent := sendHandler(st)
	tests := []struct {
		body       string
		wantStatus int
		wantField  string
	}{
		{`{`, 400, ""},
		{`{"method":"GET","url":""}`, 400, "url"},
		{`{"method":"GET","url":"a.test/x"}`, 400, "url"},
		{`{"method":"GET","url":"ftp://a.test/"}`, 400, "url"},
		{`{"method":"GET","url":"http:///x"}`, 400, "url"},
		{`{"method":"GET","url":"http://a b/"}`, 400, "url"},
		{`{"method":"GET","url":"http://a.test:99999/"}`, 400, "url"},
		{`{"method":"GET","url":"http://me:pw@a.test/"}`, 400, "url"},
		{`{"method":"GET","url":"http://localhost:8889/api/rules"}`, 400, "url"},
		{`{"method":"GET","url":"http://127.0.0.1:08889/"}`, 400, "url"},
		{`{"method":"G T","url":"http://a.test/"}`, 400, "method"},
		{`{"method":"","url":"http://a.test/"}`, 400, "method"},
		{`{"method":"CONNECT","url":"http://a.test/"}`, 400, "method"},
		{`{"method":"GET","url":"http://a.test/","headers":[{"name":"X Y","value":"1"}]}`, 400, "headers"},
		{`{"method":"GET","url":"http://a.test/","headers":[{"name":"X","value":"1\r\nY: 2"}]}`, 400, "headers"},
		{`{"method":"GET","url":"http://a.test/","headers":[{"name":"Content-Length","value":"1"}]}`, 400, "headers"},
		{`{"method":"GET","url":"http://a.test/","headers":[{"name":"content-encoding","value":"br"}]}`, 400, "headers"},
		{`{"method":"GET","url":"http://a.test/","keep_body":true,"of":77}`, 400, "body"},
		{`{"method":"POST","url":"http://a.test/","body":"` + strings.Repeat("a", maxRuleUpload) + `"}`, 413, ""},
	}
	for _, tt := range tests {
		res := send(handler, "POST", "/api/send", tt.body)
		var out struct{ Error, Field string }
		json.Unmarshal(res.Body.Bytes(), &out)
		if res.Code != tt.wantStatus || out.Field != tt.wantField || out.Error == "" {
			t.Errorf("%.90s = %d %s", tt.body, res.Code, res.Body)
		}
	}
	if sent.request != nil {
		t.Errorf("sent %s %s", sent.request.Method, sent.request.URL)
	}
	if res := send(handler, "GET", fmt.Sprintf("/api/sessions/%d/draft", tunnel), ""); res.Code != 400 {
		t.Errorf("draft of a CONNECT = %d", res.Code)
	}
	sent.err = errors.New("no way")
	if res := send(handler, "POST", "/api/send", `{"method":"GET","url":"http://a.test/"}`); res.Code != 400 || !strings.Contains(res.Body.String(), "no way") {
		t.Errorf("%d %s", res.Code, res.Body)
	}
}

// Only our own page and programs of the user can send requests, but no other
// page, and no agent.
func TestWhoCanSend(t *testing.T) {
	const own = "http://127.0.0.1:8889"
	for _, tt := range []struct {
		name, origin, contentType, agent string
		want                             int
	}{
		{"our page", own, "application/json", "", 200},
		{"a script", "", "application/json", "", 200},
		{"another local page", "http://127.0.0.1:3000", "application/json", "", 403},
		{"another name for us", "http://localhost:8889", "application/json", "", 403},
		{"a sandbox", "null", "application/json", "", 403},
		{"a website", "https://evil.test", "application/json", "", 403},
		{"a form", own, "text/plain", "", 415},
		{"an agent", "", "application/json", "1", 403},
		{"an agent as our page", own, "application/json", "1", 403},
	} {
		handler, sent := sendHandler(testStore())
		r := httptest.NewRequest("POST", own+"/api/send", strings.NewReader(`{"method":"GET","url":"http://a.test/"}`))
		if tt.origin != "" {
			r.Header.Set("Origin", tt.origin)
		}
		if tt.agent != "" {
			r.Header.Set(loopback.AgentHeader, tt.agent)
		}
		r.Header.Set("Content-Type", tt.contentType)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tt.want || (sent.request != nil) != (tt.want == 200) {
			t.Errorf("%s: %d %s", tt.name, w.Code, w.Body)
		}
	}
}

// What an agent must not see in the answer to its replay, it must not see in the
// answer to a copy of that request either.
func TestSendInheritsSecrets(t *testing.T) {
	st := store.New(store.DefaultMaxBodyBytes)
	secrets := redact.NewSecrets([]string{"k3y-abcde"})
	st.Add(store.Session{Method: "GET", URL: "http://a.test/", Replay: &store.Replay{Of: 7, Secrets: secrets}})
	handler, sent := sendHandler(st)
	send(handler, "POST", "/api/send", `{"method":"GET","url":"http://a.test/","of":1}`)
	if sent.mark.Secrets != secrets || sent.mark.Of != 1 {
		t.Errorf("mark = %+v", sent.mark)
	}
}

func TestSendKeepsOddBytes(t *testing.T) {
	st := store.New(store.DefaultMaxBodyBytes)
	st.Add(store.Session{Method: "patch", URL: "http://a.test/?q=\xe9", RequestHeader: http.Header{"X-File": {"caf\xe9"}}})
	handler, sent := sendHandler(st)
	draft := draftOf(t, handler, "/api/sessions/1/draft")
	for method, want := range map[string]string{draft.Method: "patch", "put": "PUT"} {
		data, _ := json.Marshal(map[string]any{"method": method, "url": draft.URL, "headers": draft.Headers, "of": 1})
		send(handler, "POST", "/api/send", string(data))
		if r := sent.request; r.Method != want || r.URL.RawQuery != "q=\xe9" || r.Header.Get("X-File") != "caf\xe9" {
			t.Errorf("sent %s %q %q", r.Method, r.URL, r.Header)
		}
	}
}

// A client that ends its connection after the answer sends its body in a piece of
// its own. If nobody reads that, Windows ends the connection with an error, and
// the client may never see the answer.
func TestRefusalsReadTheBody(t *testing.T) {
	handler, _ := sendHandler(store.New(1))
	server := httptest.NewServer(handler)
	defer server.Close()
	host := strings.TrimPrefix(server.URL, "http://")
	refusals := map[string]string{
		"Origin: http://localhost:3000":                "403",
		"Origin: https://a.test":                       "403",
		"Trafficmcp-Agent: 1":                          "403",
		"Content-Type: text/plain":                     "415",
		"X-A: 1\r\nContent-Type: application/json\r\n": "200",
	}
	for header, want := range refusals {
		for range 60 {
			conn, err := net.Dial("tcp", host)
			if err != nil {
				t.Fatal(err)
			}
			fmt.Fprintf(conn, "POST /api/paused/continue HTTP/1.1\r\nHost: %s\r\nConnection: close\r\nContent-Length: 2\r\n%s\r\n\r\n", host, strings.TrimSpace(header))
			io.WriteString(conn, "{}")
			answer, err := io.ReadAll(conn)
			conn.Close()
			if err != nil || !strings.HasPrefix(string(answer), "HTTP/1.1 "+want) {
				t.Fatalf("%s: got %.60q, %v", header, answer, err)
			}
		}
	}
}

// A client that promises a body and never sends it must not hold us up.
func TestMissingBodyIsNotWaitedForLong(t *testing.T) {
	handler, _ := sendHandler(store.New(1))
	server := httptest.NewServer(handler)
	defer server.Close()
	conn, err := net.Dial("tcp", strings.TrimPrefix(server.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprintf(conn, "POST /api/send HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Length: 9\r\n\r\n")
	if start := make([]byte, 12); true {
		if _, err := io.ReadFull(conn, start); err != nil || string(start) != "HTTP/1.1 415" {
			t.Errorf("got %q, %v", start, err)
		}
	}
}
