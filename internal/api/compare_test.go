package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Prateeks16/trafficmcp/internal/store"
)

func TestCompareAPI(t *testing.T) {
	st := store.New(store.DefaultMaxBodyBytes)
	for _, body := range []string{`{"ok":true}`, `{"ok":false}`} {
		st.Add(store.Session{Method: "GET", URL: "http://a.test/", Status: 200, ResponseBody: []byte(body), ResponseSize: int64(len(body))})
	}
	handler := newHandler(Options{Store: st, MCP: http.NotFoundHandler()})
	ask := func(query string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "http://localhost/api/compare?"+query, nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	var got compareJSON
	if err := json.Unmarshal(ask("a=1&b=2").Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := differenceRow{Name: "ok", A: "true", B: "false"}
	if rows := got.Response.Body.Rows; got.A.ID != 1 || got.B.ID != 2 || len(rows) != 1 || rows[0] != want || got.Response.Body.Same || !got.Request.Body.Same {
		t.Errorf("got %+v", got)
	}
	if answer := ask("a=1&b=2").Body.String(); strings.Contains(answer, "null") {
		t.Errorf("the page expects lists, and gets %s", answer)
	}
	for query, status := range map[string]int{"a=1&b=9": 404, "a=1": 404, "a=x&b=1": 400} {
		if w := ask(query); w.Code != status {
			t.Errorf("%s: got %d", query, w.Code)
		}
	}
}
