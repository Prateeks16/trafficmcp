package api

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/store"
)

// getJSON calls the API and decodes the answer into out.
func getJSON(t *testing.T, st *store.Store, target string, out any) {
	t.Helper()
	rec := get(st, "127.0.0.1:8889", target)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d: %s", target, rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
		t.Fatalf("GET %s: %v", target, err)
	}
}

func gzipped(t *testing.T, text string) []byte {
	t.Helper()
	var out bytes.Buffer
	writer := gzip.NewWriter(&out)
	if _, err := writer.Write([]byte(text)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// withResponse returns a store with one session that has this response body.
func withResponse(body []byte, header http.Header) *store.Store {
	st := store.New(store.DefaultMaxBodyBytes)
	st.Add(store.Session{
		Method: "GET", URL: "http://a.example/", Status: 200,
		ResponseHeader: header, ResponseBody: body, ResponseSize: int64(len(body)),
	})
	return st
}

func TestList(t *testing.T) {
	st := store.New(store.DefaultMaxBodyBytes)
	for i := range 10 {
		st.Add(store.Session{Method: "GET", URL: "http://a.example/", Status: 200 + i%2})
	}
	tests := []struct {
		query    string
		wantIDs  []uint64
		wantMore bool
	}{
		{"", []uint64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}, false},
		{"?limit=3", []uint64{8, 9, 10}, true},
		{"?limit=3&before=8", []uint64{5, 6, 7}, true},
		{"?limit=3&before=4", []uint64{1, 2, 3}, false},
		{"?filter=status:201", []uint64{2, 4, 6, 8, 10}, false},
		{"?filter=status:201&limit=2&before=10", []uint64{6, 8}, true},
		{"?filter=nothing", nil, false},
	}
	for _, tt := range tests {
		var got listJSON
		getJSON(t, st, "/api/sessions"+tt.query, &got)
		var ids []uint64
		for _, row := range got.Rows {
			ids = append(ids, row.ID)
		}
		if !slices.Equal(ids, tt.wantIDs) || got.More != tt.wantMore {
			t.Errorf("%q: IDs = %v, more = %v; want %v, %v", tt.query, ids, got.More, tt.wantIDs, tt.wantMore)
		}
		if got.Total != 10 || got.LastID != 10 || got.Run == "" {
			t.Errorf("%q: total = %d, last_id = %d, run = %q", tt.query, got.Total, got.LastID, got.Run)
		}
	}
}

func TestListOfEmptyStore(t *testing.T) {
	rec := get(store.New(1), "localhost", "/api/sessions")
	if !strings.Contains(rec.Body.String(), `"rows":[]`) { // the page cannot handle null
		t.Errorf("got %s", rec.Body)
	}
}

func TestRow(t *testing.T) {
	var got listJSON
	getJSON(t, testStore(), "/api/sessions", &got)
	want := []rowJSON{
		{
			ID: 1, Status: 201, Method: "POST", Host: "api.example.com", Path: "/v1/users?a=1&b=2", Type: "json",
			RequestSize: 14, ResponseSize: 8, DurationMS: 84, Decrypted: true,
		},
		{ID: 2, Method: "GET", Host: "down.example", Path: "/", Failed: true},
	}
	if !slices.Equal(got.Rows, want) {
		t.Errorf("rows =\n%+v, want\n%+v", got.Rows, want)
	}
}

func TestHostAndPath(t *testing.T) {
	tests := []struct{ url, host, path string }{
		{"https://a.example/b?c=/d", "a.example", "/b?c=/d"},
		{"http://localhost:3000", "localhost:3000", ""},
		{"http://ann:pw@a.example?x=me@b", "a.example", "?x=me@b"},
		{"http://[::1]:80/", "[::1]:80", "/"},
		{"down.example:443", "down.example:443", ""},
	}
	for _, tt := range tests {
		if host, path := hostAndPath(tt.url); host != tt.host || path != tt.path {
			t.Errorf("hostAndPath(%q) = %q, %q; want %q, %q", tt.url, host, path, tt.host, tt.path)
		}
	}
	long := shorten("/" + strings.Repeat("é", 1000))
	if len(long) > 310 || !strings.HasSuffix(long, "é…") {
		t.Errorf("a long path becomes %q", long)
	}
}

func TestUIErrors(t *testing.T) {
	tests := []struct {
		target     string
		wantStatus int
		wantBody   string
	}{
		{"/api/sessions?filter=status:abc", 400, `filter term "status:abc": "abc" is not a status (use 404, 4xx or >=400)`},
		{"/api/stream?filter=color:red", 400, `filter term "color:red": unknown key "color"`},
		{"/api/sessions?before=x", 400, "before must be a whole number, 0 or higher"},
		{"/api/sessions?limit=-1", 400, "limit must be a whole number, 0 or higher"},
		{"/api/stream?since=x", 400, "since must be a whole number, 0 or higher"},
		{"/api/sessions/9", 404, "no request with ID 9"},
		{"/api/sessions/x", 400, "the request ID must be a whole number"},
		{"/api/sessions/9/curl", 404, "no request with ID 9"},
		{"/api/sessions/9/body/response?raw=1", 404, "no request with ID 9"},
		{"/api/sessions/1/body/other?raw=1", 404, "must be request or response"},
		{"/api/sessions/1/body/response", 400, "add ?raw=1"},
	}
	for _, tt := range tests {
		rec := get(testStore(), "localhost", tt.target)
		if rec.Code != tt.wantStatus || !strings.Contains(rec.Body.String(), tt.wantBody) {
			t.Errorf("GET %s = %d %s; want %d %s", tt.target, rec.Code, rec.Body, tt.wantStatus, tt.wantBody)
		}
	}
}

func TestDetail(t *testing.T) {
	const page = `<p>é</p><script>alert(1)</script><img src=x onerror=alert(1)>`
	raw := gzipped(t, page)
	st := store.New(store.DefaultMaxBodyBytes)
	start := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	st.Add(store.Session{
		Method: "GET", URL: "https://a.example/?token=abc", Proto: "HTTP/2.0", Status: 200, Start: start, Decrypted: true,
		RequestHeader: http.Header{"Cookie": {"sid=secret"}, "Accept": {"*/*"}},
		ResponseHeader: http.Header{
			"Content-Type": {"text/html; charset=utf-8"}, "Content-Encoding": {"gzip"}, "Set-Cookie": {"b=1", "a=2"},
		},
		ResponseBody: raw, ResponseSize: int64(len(raw)),
	})

	var got detailJSON
	getJSON(t, st, "/api/sessions/1", &got)
	if got.ID != 1 || got.Host != "a.example" || got.URL != "https://a.example/?token=abc" || !got.Start.Equal(start) || got.Proto != "HTTP/2.0" ||
		got.StartMS != start.UnixMilli() {
		t.Errorf("detail = %+v", got)
	}
	// Nothing is masked here, in contrast to the MCP tools.
	if want := []headerJSON{{"Accept", "*/*"}, {"Cookie", "sid=secret"}}; !slices.Equal(got.Request.Headers, want) {
		t.Errorf("request headers = %v, want %v", got.Request.Headers, want)
	}
	wantHeaders := []headerJSON{
		{"Content-Encoding", "gzip"}, {"Content-Type", "text/html; charset=utf-8"}, {"Set-Cookie", "b=1"}, {"Set-Cookie", "a=2"},
	}
	if !slices.Equal(got.Response.Headers, wantHeaders) {
		t.Errorf("response headers = %v, want %v", got.Response.Headers, wantHeaders)
	}
	wantBody := textJSON{
		Size: int64(len(raw)), Captured: int64(len(raw)), Encoding: "gzip",
		MediaType: "text/html", IsText: true, Text: page, TextSize: len(page),
	}
	if got.Response.Body != wantBody {
		t.Errorf("body = %+v\nwant %+v", got.Response.Body, wantBody)
	}

	// A body is always inside a JSON string, and even there without any "<". So
	// no browser can take the answer itself for a page.
	rec := get(st, "localhost", "/api/sessions/1")
	if rec.Header().Get("Content-Type") != "application/json" || strings.Contains(rec.Body.String(), "<") {
		t.Errorf("%v\n%s", rec.Header(), rec.Body)
	}
}

func TestProgramOfARequest(t *testing.T) {
	st := store.New(store.DefaultMaxBodyBytes)
	st.Add(store.Session{Method: "GET", URL: "http://a.example/", Sender: store.KnownSender(store.Process{Name: "node.exe", PID: 42})})
	var list listJSON
	getJSON(t, st, "/api/sessions?filter=process:node", &list)
	if len(list.Rows) != 1 || list.Rows[0].Process != "node.exe" {
		t.Errorf("rows = %+v", list.Rows)
	}
	for _, address := range []string{"/api/sessions/1", "/api/requests/1"} {
		var got struct {
			Process string
			PID     int
		}
		getJSON(t, st, address, &got)
		if got.Process != "node.exe" || got.PID != 42 {
			t.Errorf("%s: %+v", address, got)
		}
	}
}

func TestDetailOfFailedRequest(t *testing.T) {
	var got detailJSON
	getJSON(t, testStore(), "/api/sessions/2", &got)
	if got.Response != nil || got.Error != "connection refused" || !got.Failed {
		t.Errorf("detail = %+v", got)
	}
}

func TestDetailBodies(t *testing.T) {
	long := strings.Repeat("a", maxText-1) + "é" // the limit is in the middle of the é
	tests := []struct {
		name, mediaType, body string
		want                  textJSON
	}{
		{"binary", "image/png", "\x89PNG\x00", textJSON{MediaType: "image/png"}},
		{"long text", "text/plain", long, textJSON{
			MediaType: "text/plain", IsText: true, Text: long[:maxText-1], TextSize: maxText + 1, Truncated: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got detailJSON
			getJSON(t, withResponse([]byte(tt.body), http.Header{"Content-Type": {tt.mediaType}}), "/api/sessions/1", &got)
			tt.want.Size, tt.want.Captured = int64(len(tt.body)), int64(len(tt.body))
			if got.Response.Body != tt.want {
				t.Errorf("wrong body: is_text %v, %d of %d bytes, truncated %v",
					got.Response.Body.IsText, len(got.Response.Body.Text), got.Response.Body.TextSize, got.Response.Body.Truncated)
			}
		})
	}
}

func TestRawBody(t *testing.T) {
	page := gzipped(t, "<script>alert(1)</script>")
	tests := []struct {
		name     string
		body     []byte
		header   http.Header
		wantFile string
	}{
		{"binary", []byte("\x89PNG\r\n\x00\xff"), http.Header{"Content-Type": {"image/png"}}, "1-response.png"},
		{"compressed", page, http.Header{"Content-Type": {"text/html"}, "Content-Encoding": {"gzip"}}, "1-response.html.gzip"},
		{"strange headers", []byte("x"), http.Header{"Content-Type": {`a/../"x`}, "Content-Encoding": {"a/b"}}, "1-response.bin"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := get(withResponse(tt.body, tt.header), "localhost", "/api/sessions/1/body/response?raw=1")
			if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), tt.body) {
				t.Errorf("got %d %q, want the same bytes as captured", rec.Code, rec.Body)
			}
			if got := rec.Header().Get("Content-Type"); got != "application/octet-stream" {
				t.Errorf("Content-Type = %q", got)
			}
			if got, want := rec.Header().Get("Content-Disposition"), fmt.Sprintf("attachment; filename=%q", tt.wantFile); got != want {
				t.Errorf("Content-Disposition = %s, want %s", got, want)
			}
		})
	}
}

func TestCurl(t *testing.T) {
	post := func(body string, header http.Header) store.Session {
		return store.Session{
			Method: "POST", URL: "http://a.example/", RequestHeader: header,
			RequestBody: []byte(body), RequestSize: int64(len(body)),
		}
	}
	const (
		fromAPI = "curl -sS 'http://localhost:8889/api/sessions/1/body/request?raw=1' |\n"
		noType  = "curl http://a.example/ \\\n  -X POST \\\n  -H 'Content-Type:' \\\n  "
	)
	tests := []struct {
		name    string
		session store.Session
		want    string
	}{
		{
			"secrets are not masked",
			store.Session{Method: "GET", URL: "http://a.example/?key=abc", RequestHeader: http.Header{"Authorization": {"Bearer abc"}}},
			"curl 'http://a.example/?key=abc' \\\n  -H 'Authorization: Bearer abc'",
		},
		{
			"text body",
			post(`@{"it's":1}`, http.Header{"Content-Type": {"application/json"}}),
			"curl http://a.example/ \\\n  -X POST \\\n  -H 'Content-Type: application/json' \\\n  --data-raw '@{\"it'\\''s\":1}'",
		},
		{"binary body", post("\x89PNG\x00", nil), fromAPI + noType + "--data-binary @-"},
		// The escape sequence would end a paste, and the rest be a new command.
		{"body that attacks the terminal", post("\x1b[201~\nreboot\n", nil), fromAPI + noType + "--data-binary @-"},
		{"large body", post(strings.Repeat("a", maxInlineBody+1), nil), fromAPI + noType + "--data-binary @-"},
		{
			"compressed body", post("abc", http.Header{"Content-Encoding": {"gzip"}}),
			fromAPI + noType + "-H 'Content-Encoding: gzip' \\\n  --data-binary @-",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := store.New(store.DefaultMaxBodyBytes)
			st.Add(tt.session)
			rec := get(st, "localhost:8889", "/api/sessions/1/curl")
			if got := rec.Body.String(); rec.Code != http.StatusOK || got != tt.want+"\n" {
				t.Errorf("got %d:\n%s\nwant:\n%s", rec.Code, got, tt.want)
			}
		})
	}

	st := store.New(store.DefaultMaxBodyBytes)
	st.Add(store.Session{Method: "CONNECT", URL: "down.example:443", Error: "no such host"})
	if rec := get(st, "localhost", "/api/sessions/1/curl"); rec.Code != http.StatusConflict {
		t.Errorf("failed connection: got %d %s, want 409", rec.Code, rec.Body)
	}
}

func TestPageAndSecurityHeaders(t *testing.T) {
	for _, target := range []string{"/", "/app.js", "/api/sessions", "/api/sessions/1", "/api/sessions/99", "/api/changes"} {
		header := get(testStore(), "127.0.0.1:8889", target).Header()
		policy := header.Get("Content-Security-Policy")
		if !strings.HasPrefix(policy, "default-src 'self';") || strings.Contains(policy, "unsafe") {
			t.Errorf("%s: Content-Security-Policy = %q", target, policy)
		}
		if got := header.Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("%s: X-Content-Type-Options = %q", target, got)
		}
	}
	rec := get(testStore(), "localhost", "/")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "<title>trafficmcp</title>") {
		t.Errorf("GET / = %d: %.200s", rec.Code, rec.Body)
	}
}

func TestUIRejectsWebsites(t *testing.T) {
	for _, target := range []string{
		"/", "/app.js", "/api/sessions", "/api/sessions/1", "/api/sessions/1/curl", "/api/sessions/1/body/response?raw=1", "/api/stream",
	} {
		for name, change := range map[string]func(*http.Request){
			"Host":   func(r *http.Request) { r.Host = "evil.example:8889" },
			"Origin": func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") },
		} {
			req := httptest.NewRequest("GET", target, nil)
			req.Host = "127.0.0.1:8889"
			change(req)
			rec := httptest.NewRecorder()
			newHandler(Options{Store: testStore(), MCP: http.NotFoundHandler()}).ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Errorf("GET %s with a foreign %s = %d, want 403", target, name, rec.Code)
			}
		}
	}
}
