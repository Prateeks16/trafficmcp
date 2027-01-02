package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Prateeks16/sentreq/internal/openapi"
	"github.com/Prateeks16/sentreq/internal/store"
)

func TestCheckInDetail(t *testing.T) {
	file := filepath.Join(t.TempDir(), "shop.yaml")
	description := "openapi: 3.0.0\npaths: {/orders: {post: {requestBody: {content: {application/json: {schema: {properties: {n: {type: integer}}}}}}, responses: {200: {description: ok}}}}}"
	if err := os.WriteFile(file, []byte(description), 0o600); err != nil {
		t.Fatal(err)
	}
	st := store.New(store.DefaultMaxBodyBytes)
	add := func(url, answer string) {
		sent := []byte(`{"n":"1"}`)
		st.Add(store.Session{Method: "POST", URL: url, Status: 404, Answer: answer,
			RequestHeader: http.Header{"Content-Type": {"application/json"}}, RequestBody: sent, RequestSize: int64(len(sent))})
	}
	add("http://localhost:3000/orders", "")
	add("http://elsewhere.example/orders", "")
	handler := newHandler(Options{Store: st, MCP: http.NotFoundHandler(),
		Description: &openapi.Description{Files: new(openapi.Files), Path: file}})
	detail := func(id string) string {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest("GET", "http://localhost:8889/api/sessions/"+id, nil))
		return rec.Body.String()
	}
	if got := detail("1"); !strings.Contains(got, `"check":{"file":"shop.yaml","operation":"POST /orders","problems":[{"half":"request","where":"body n","text":"must be a whole number, but is text"},{"half":"response","where":"status 404","text":"is not in the description"}]}`) {
		t.Errorf("got %s", got)
	}
	if got := detail("2"); strings.Contains(got, `"check"`) {
		t.Errorf("another server: %s", got)
	}
	// The user can correct the file, or break it, without a restart.
	os.WriteFile(file, []byte("openapi: 3.0.0"), 0o600)
	if got := detail("1"); !strings.Contains(got, `"error":"shop.yaml: it describes no paths"`) {
		t.Errorf("a broken file: %s", got)
	}
}

func TestCode(t *testing.T) {
	st := store.New(store.DefaultMaxBodyBytes)
	for _, sent := range []string{"a=1", "\x00\x01"} {
		st.Add(store.Session{Method: "POST", URL: "https://a.example/x", Status: 200, RequestHeader: http.Header{"Content-Type": {"text/plain"}},
			RequestBody: []byte(sent), RequestSize: int64(len(sent))})
	}
	st.Add(store.Session{Method: "CONNECT", URL: "a.example:443"})
	for _, tt := range []struct {
		path   string
		status int
		want   string
	}{
		{"1/code/python", 200, `data="a=1".encode()`},
		{"1/code/javascript", 200, `body: "a=1"`},
		{"2/code/go", 200, "first, from http://localhost:8889/api/sessions/2/body/request?raw=1"},
		{"1/code/ruby", 409, "language must be"},
		{"3/code/go", 409, "nothing to repeat"},
		{"9/code/go", 404, "no request"},
	} {
		if rec := get(st, "localhost:8889", "/api/sessions/"+tt.path); rec.Code != tt.status || !strings.Contains(rec.Body.String(), tt.want) {
			t.Errorf("%s: %d %s", tt.path, rec.Code, rec.Body)
		}
	}
}
