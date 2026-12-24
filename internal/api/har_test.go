package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Prateeks16/trafficmcp/internal/har"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

func TestHARAPI(t *testing.T) {
	sessions := store.New(store.DefaultMaxBodyBytes)
	sessions.Add(store.Session{
		Method: "GET", URL: "https://example.test/?token=url-secret", Status: http.StatusOK,
		RequestHeader: http.Header{"Authorization": {"Bearer header-secret"}},
	})
	handler := newHandler(Options{Store: sessions, MCP: http.NotFoundHandler()})
	request := func(method, path, body, origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://127.0.0.1"+path, strings.NewReader(body))
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	masked := request(http.MethodGet, "/api/har?filter=host:example.test", "", "")
	if masked.Code != http.StatusOK || strings.Contains(masked.Body.String(), "-secret") {
		t.Fatalf("masked export: %d %s", masked.Code, masked.Body.String())
	}
	raw := request(http.MethodGet, "/api/har?unmask=1", "", "")
	if raw.Code != http.StatusOK || !strings.Contains(raw.Body.String(), "header-secret") {
		t.Fatalf("raw export: %d %s", raw.Code, raw.Body.String())
	}
	blocked := request(http.MethodPost, "/api/har", raw.Body.String(), "https://example.test")
	if blocked.Code != http.StatusForbidden || sessions.LastID() != 1 {
		t.Fatalf("cross-origin upload: %d, ID %d", blocked.Code, sessions.LastID())
	}
	imported := request(http.MethodPost, "/api/har", raw.Body.String(), "")
	var result har.ImportResult
	if err := json.Unmarshal(imported.Body.Bytes(), &result); imported.Code != http.StatusOK || err != nil || result.Imported != 1 || result.Skipped != 0 {
		t.Fatalf("import: %d %s, %v", imported.Code, imported.Body.String(), err)
	}
	s, ok := sessions.Get(2)
	if !ok || !s.Imported || s.URL != "https://example.test/?token=url-secret" {
		t.Fatalf("imported session: %+v", s)
	}
}

func TestHARMixedEntries(t *testing.T) {
	file, err := os.Open("testdata/mixed.har")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	st := store.New(store.DefaultMaxBodyBytes)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/har", file)
	newHandler(Options{Store: st, MCP: http.NotFoundHandler()}).ServeHTTP(w, req)

	var result har.ImportResult
	if err := json.Unmarshal(w.Body.Bytes(), &result); w.Code != http.StatusOK || err != nil {
		t.Fatalf("import: %d %s", w.Code, w.Body.String())
	}
	if result.Imported != 3 || result.Skipped != 2 || result.FirstSkipReason != `entry 3: unsupported URL scheme "data"` {
		t.Fatalf("unexpected result: %+v", result)
	}
	ws, wsOK := st.Get(2)
	last, lastOK := st.Get(3)
	if !wsOK || ws.URL != "wss://example.test/socket" || ws.Status != 101 ||
		ws.ResponseHeader.Get("Upgrade") != "websocket" || len(ws.ResponseBody) != 0 ||
		!lastOK || last.Status != 204 || last.URL != "https://example.test/last" {
		t.Fatalf("unexpected sessions after skipped entries: %+v %+v", ws, last)
	}
}

func TestHARBrokenJSONReportsPartialImport(t *testing.T) {
	const har = `{"log":{"entries":[{"request":{"method":"GET","url":"https://example.test/"}},false,{"request":]}}`
	st := store.New(store.DefaultMaxBodyBytes)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/har", strings.NewReader(har))
	newHandler(Options{Store: st, MCP: http.NotFoundHandler()}).ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest || st.LastID() != 1 ||
		!strings.Contains(w.Body.String(), "Imported 1 entries, skipped 1 (entry 2: invalid HAR entry fields).") {
		t.Fatalf("partial import: %d %s, latest ID %d", w.Code, w.Body.String(), st.LastID())
	}
}
