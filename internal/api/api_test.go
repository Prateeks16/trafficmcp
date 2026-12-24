package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/store"
)

// testStore holds a good request (ID 1) and a failed one (ID 2).
func testStore() *store.Store {
	st := store.New(store.DefaultMaxBodyBytes)
	st.Add(store.Session{
		Method: "POST", URL: "https://api.example.com/v1/users?a=1&b=2", Proto: "HTTP/2.0",
		Status: 201, Duration: 84 * time.Millisecond, Decrypted: true,
		RequestHeader:  http.Header{"Content-Type": {"application/json"}},
		RequestBody:    []byte(`{"name":"Ada"}`),
		RequestSize:    14,
		ResponseHeader: http.Header{"Content-Type": {"application/json"}},
		ResponseBody:   []byte(`{"id":7}`),
		ResponseSize:   8,
	})
	st.Add(store.Session{Method: "GET", URL: "http://down.example/", Error: "connection refused"})
	return st
}

func get(st *store.Store, host, target string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", target, nil)
	req.Host = host
	rec := httptest.NewRecorder()
	newHandler(Options{Store: st, MCP: http.NotFoundHandler()}).ServeHTTP(rec, req)
	return rec
}

func TestChanges(t *testing.T) {
	const (
		line1 = "1 201 POST api.example.com/v1/users?a=1&b=2 8B 84ms json\n"
		line2 = "2 - GET down.example/ 0B 0ms - error=\"connection refused\"\n"
	)
	tests := []struct {
		name       string
		store      *store.Store
		target     string
		wantStatus int
		wantBody   string
	}{
		{"everything", testStore(), "/api/changes?since=0", 200, line1 + line2 + "next 2\n"},
		{"since is optional", testStore(), "/api/changes", 200, line1 + line2 + "next 2\n"},
		{"only newer", testStore(), "/api/changes?since=1", 200, line2 + "next 2\n"},
		{"nothing new", testStore(), "/api/changes?since=2", 200, "next 2\n"},
		{"ID from before a restart", testStore(), "/api/changes?since=50", 200, line1 + line2 + "next 2\n"},
		{"empty store", store.New(1), "/api/changes?since=0", 200, "next 0\n"},
		{"not a number", testStore(), "/api/changes?since=x", 400, "since must be a whole number, 0 or higher\n"},
		{"negative", testStore(), "/api/changes?since=-1", 400, "since must be a whole number, 0 or higher\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := get(tt.store, "127.0.0.1:8889", tt.target)
			if rec.Code != tt.wantStatus || rec.Body.String() != tt.wantBody {
				t.Errorf("got %d\n%s\nwant %d\n%s", rec.Code, rec.Body, tt.wantStatus, tt.wantBody)
			}
		})
	}
}

func TestRequest(t *testing.T) {
	rec := get(testStore(), "localhost", "/api/requests/1")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	var got sessionJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.ID != 1 || got.Method != "POST" || got.URL != "https://api.example.com/v1/users?a=1&b=2" || !got.Decrypted {
		t.Errorf("wrong session: %+v", got)
	}
	if got.Request.Body.Content != `{"name":"Ada"}` {
		t.Errorf("request body = %+v", got.Request.Body)
	}
	if got.Response == nil || got.Response.Status != 201 || got.Response.Body.Content != `{"id":7}` {
		t.Errorf("response = %+v", got.Response)
	}
}

func TestFailedRequestHasNoResponse(t *testing.T) {
	rec := get(testStore(), "localhost", "/api/requests/2")
	var got sessionJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Response != nil || got.Error != "connection refused" {
		t.Errorf("response = %+v, error = %q; want no response and an error", got.Response, got.Error)
	}
}

func TestRequestErrors(t *testing.T) {
	for target, want := range map[string]int{
		"/api/requests/3":   http.StatusNotFound,
		"/api/requests/abc": http.StatusBadRequest,
	} {
		if rec := get(testStore(), "localhost", target); rec.Code != want {
			t.Errorf("GET %s = %d, want %d", target, rec.Code, want)
		}
	}
}

func TestBodyJSON(t *testing.T) {
	long := strings.Repeat("a", maxBody)
	tests := []struct {
		name string
		body string
		size int64
		want bodyJSON
	}{
		{"empty", "", 0, bodyJSON{0, "text", "", false}},
		{"text", "hello", 5, bodyJSON{5, "text", "hello", false}},
		{"binary", "\xff\x00", 2, bodyJSON{2, "base64", "/wA=", false}},
		{"exactly the limit", long, maxBody, bodyJSON{maxBody, "text", long, false}},
		{"over the limit", long + "b", maxBody + 1, bodyJSON{maxBody + 1, "text", long, true}},
		{"cut inside a character", long[1:] + "é", maxBody + 1, bodyJSON{maxBody + 1, "text", long[1:], true}},
		{"store kept only a part", "hello", 9, bodyJSON{9, "text", "hello", true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := newBodyJSON([]byte(tt.body), tt.size); got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestHostHeader(t *testing.T) {
	tests := []struct {
		host string
		want int
	}{
		{"127.0.0.1:8889", 200},
		{"127.0.0.1", 200},
		{"localhost:8889", 200},
		{"LOCALHOST", 200},
		{"[::1]:8889", 200},
		{"[::1]", 200},
		{"evil.example", 403},
		{"evil.example:8889", 403},
		{"localhost.evil.example", 403},
		{"127.0.0.1.evil.example", 403},
		{"192.168.1.5:8889", 403},
		{"", 403},
	}
	for _, tt := range tests {
		for _, target := range []string{"/api/changes", "/api/requests/1"} {
			if rec := get(testStore(), tt.host, target); rec.Code != tt.want {
				t.Errorf("Host %q, GET %s = %d, want %d", tt.host, target, rec.Code, tt.want)
			}
		}
	}
}

func TestOrigin(t *testing.T) {
	mcpHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted) // shows that the request got here
	})
	tests := []struct {
		origin string
		want   int
	}{
		{"", http.StatusAccepted}, // programs other than browsers
		{"http://localhost:3000", http.StatusAccepted},
		{"http://127.0.0.1", http.StatusAccepted},
		{"https://evil.example", http.StatusForbidden},
		{"http://localhost.evil.example", http.StatusForbidden},
		{"null", http.StatusForbidden},
	}
	for _, tt := range tests {
		req := httptest.NewRequest("POST", "/mcp", nil)
		req.Host = "127.0.0.1:8889"
		if tt.origin != "" {
			req.Header.Set("Origin", tt.origin)
		}
		rec := httptest.NewRecorder()
		newHandler(Options{Store: testStore(), MCP: mcpHandler}).ServeHTTP(rec, req)
		if rec.Code != tt.want {
			t.Errorf("Origin %q = %d, want %d", tt.origin, rec.Code, tt.want)
		}
	}
}
