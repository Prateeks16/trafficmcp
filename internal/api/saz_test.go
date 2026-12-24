package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Prateeks16/trafficmcp/internal/archive"
	"github.com/Prateeks16/trafficmcp/internal/filter"
	"github.com/Prateeks16/trafficmcp/internal/har"
	"github.com/Prateeks16/trafficmcp/internal/saz"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

func TestSAZAPI(t *testing.T) {
	folder := t.TempDir()
	st := store.NewWithDisk(folder, store.DefaultMaxBodyBytes, store.DefaultMaxDisk)
	defer st.Close()
	st.Add(store.Session{
		Method: "GET", URL: "https://example.test/?token=url-secret", Status: http.StatusOK,
		RequestHeader: http.Header{"Authorization": {"Bearer header-secret"}},
	})
	st.Add(store.Session{Method: "GET", URL: "https://other.test/", Status: http.StatusOK})
	handler := newHandler(Options{Store: st, MCP: http.NotFoundHandler()})
	request := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(method, "http://127.0.0.1"+path, strings.NewReader(body)))
		return w
	}
	load := func(file string) store.Session {
		t.Helper()
		answer := request(http.MethodPost, "/api/saz", file)
		var result har.ImportResult
		if err := json.Unmarshal(answer.Body.Bytes(), &result); answer.Code != http.StatusOK || err != nil || result.Imported != 1 {
			t.Fatalf("import: %d %s, %v", answer.Code, answer.Body, err)
		}
		s, _ := st.Get(st.LastID())
		return s
	}

	masked := request(http.MethodGet, "/api/saz?filter=host:example.test", "")
	if masked.Code != http.StatusOK || masked.Header().Get("Content-Disposition") != `attachment; filename="trafficmcp.saz"` {
		t.Fatalf("export: %d %v", masked.Code, masked.Header())
	}
	if s := load(masked.Body.String()); !s.Imported || strings.Contains(s.URL+s.RequestHeader.Get("Authorization"), "-secret") {
		t.Errorf("masked: %s %v", s.URL, s.RequestHeader)
	}
	raw := request(http.MethodGet, "/api/saz?unmask=1&filter=host:example.test+-token=[masked", "")
	if s := load(raw.Body.String()); s.URL != "https://example.test/?token=url-secret" || s.RequestHeader.Get("Authorization") != "Bearer header-secret" {
		t.Errorf("raw: %s %v", s.URL, s.RequestHeader)
	}

	last := st.LastID()
	if answer := request(http.MethodPost, "/api/saz", `{"log":{}}`); answer.Code != http.StatusBadRequest || !strings.Contains(answer.Body.String(), "this is not a SAZ file") || st.LastID() != last {
		t.Errorf("a HAR as SAZ: %d %s", answer.Code, answer.Body)
	}
	if left, _ := os.ReadDir(folder); len(left) != 0 {
		t.Errorf("files are left behind: %v", left)
	}
}

func TestImportWithPassword(t *testing.T) {
	st := store.New(store.DefaultMaxBodyBytes)
	handler := newHandler(Options{Store: st, MCP: http.NotFoundHandler()})
	// This one is not base64, so it must not get as far as the file.
	r := httptest.NewRequest("POST", "http://localhost/api/saz", strings.NewReader("no archive"))
	r.Header.Set("Content-Type", "application/zip")
	r.Header.Set(archive.PasswordHeader, "hunter2 ä")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "base64") || strings.Contains(w.Body.String(), "hunter2") {
		t.Errorf("got %d %s", w.Code, w.Body)
	}
}

// A page of another program on this computer must not be able to fill the list.
func TestImportOnlyFromOwnPage(t *testing.T) {
	const entry = `{"log":{"entries":[{"request":{"method":"GET","url":"http://a.test/"},"response":{"status":200}}]}}`
	var archive bytes.Buffer
	if _, err := saz.ExportFiltered([]store.Session{{Method: "GET", URL: "http://a.test/"}}, &archive, filter.Filter{}, nil); err != nil {
		t.Fatal(err)
	}
	for path, file := range map[string]string{"/api/har": entry, "/api/saz": archive.String()} {
		for origin, status := range map[string]int{"": 200, "http://127.0.0.1:8889": 200, "http://localhost:3000": 403, "http://127.0.0.1:3000": 403, "null": 403} {
			st := store.New(store.DefaultMaxBodyBytes)
			r := httptest.NewRequest("POST", "http://127.0.0.1:8889"+path, strings.NewReader(file))
			if origin != "" { // curl and trafficmcp itself send none
				r.Header.Set("Origin", origin)
			}
			w := httptest.NewRecorder()
			newHandler(Options{Store: st, MCP: http.NotFoundHandler()}).ServeHTTP(w, r)
			if w.Code != status || (st.LastID() == 1) != (status == 200) {
				t.Errorf("%s from %q: %d %s", path, origin, w.Code, w.Body)
			}
		}
	}
}

// The client can leave while a large file is being read.
func TestImportStopsWithTheClient(t *testing.T) {
	var archive bytes.Buffer
	if _, err := saz.ExportFiltered([]store.Session{{Method: "GET", URL: "http://a.test/"}}, &archive, filter.Filter{}, nil); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	st := store.New(store.DefaultMaxBodyBytes)
	handler := newHandler(Options{Store: st, MCP: http.NotFoundHandler()})
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, "POST", "http://127.0.0.1/api/saz", &archive))
	if st.LastID() != 0 {
		t.Error("it was read although nobody waits")
	}
}
