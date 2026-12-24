package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/breakpoints"
	"github.com/Prateeks16/trafficmcp/internal/loopback"
	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/rules"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

func pausedHandler(st *store.Store) (http.Handler, *breakpoints.List) {
	set := rules.NewSet(redact.New(nil))
	set.Reserve("127.0.0.1:8889")
	list := breakpoints.NewList()
	return newHandler(Options{Store: st, MCP: http.NotFoundHandler(), Rules: set, Breakpoints: list}), list
}

func waitingRequest(t *testing.T) breakpoints.Waiting {
	t.Helper()
	address, _ := url.Parse("http://a.test/x")
	return breakpoints.Waiting{ID: 1, Part: "request", Rule: "Stop", Until: time.UnixMilli(5000), Message: breakpoints.Message{
		Method: "POST", URL: address, Body: gzipped(t, "hello"),
		Header: http.Header{"Content-Encoding": {"gzip"}, "Content-Length": {"30"}, "X-A": {"1"}},
	}}
}

func waitingResponse() breakpoints.Waiting {
	return breakpoints.Waiting{ID: 1, Part: "response", Message: breakpoints.Message{Status: 799, Header: http.Header{"X-A": {"1"}}, Body: []byte("hello")}}
}

func TestDecideAboutPaused(t *testing.T) {
	streams := waitingRequest(t)
	streams.Message.Streams, streams.Message.Body = true, nil
	tests := []struct {
		name       string
		waiting    breakpoints.Waiting
		body       string
		wantStatus int
		wantField  string
		want       breakpoints.Action
		wantBody   string
	}{
		{"continue", waitingRequest(t), `{"part":"request","action":"continue"}`, 200, "", breakpoints.Continue, ""},
		{"drop", waitingRequest(t), `{"part":"request","action":"drop"}`, 200, "", breakpoints.Drop, ""},
		{"edit", waitingRequest(t), `{"part":"request","action":"edit","method":"PUT","url":"http://a.test/y","body":"new"}`, 200, "", breakpoints.Edit, "new"},
		{"edit, same body", waitingRequest(t), `{"part":"request","action":"edit","method":"PUT","url":"http://a.test/y","body":"hello"}`, 200, "", breakpoints.Edit, string(gzipped(t, "hello"))},
		{"answer", waitingRequest(t), `{"part":"request","action":"answer","status":404,"body":"none"}`, 200, "", breakpoints.Answer, "none"},
		{"edit a response", waitingResponse(), `{"part":"response","action":"edit","status":799,"body":"bye"}`, 200, "", breakpoints.Edit, "bye"},
		{"edit a stream", streams, `{"part":"request","action":"edit","method":"PUT","url":"http://a.test/y","keep_body":true}`, 200, "", breakpoints.Edit, ""},
		{"body of a stream", streams, `{"part":"request","action":"edit","method":"PUT","url":"http://a.test/y","body":"x"}`, 400, "body", 0, ""},
		{"bad status", waitingResponse(), `{"part":"response","action":"edit","status":99}`, 400, "status", 0, ""},
		{"bad answer", waitingRequest(t), `{"part":"request","action":"answer","status":700}`, 400, "status", 0, ""},
		{"bad address", waitingRequest(t), `{"part":"request","action":"edit","method":"PUT","url":"y"}`, 400, "url", 0, ""},
		{"our own address", waitingRequest(t), `{"part":"request","action":"edit","method":"PUT","url":"http://localhost:8889/api/rules"}`, 400, "url", 0, ""},
		{"bad header", waitingRequest(t), `{"part":"request","action":"edit","method":"PUT","url":"http://a.test/","headers":[{"name":"Host","value":"x"}]}`, 400, "headers", 0, ""},
		{"too large", waitingResponse(), `{"part":"response","action":"edit","status":200,"body":"` + strings.Repeat("a", rules.MaxBody+1) + `"}`, 400, "body", 0, ""},
		{"answer a response", waitingResponse(), `{"part":"response","action":"answer","status":200}`, 400, "", 0, ""},
		{"no action", waitingRequest(t), `{"part":"request"}`, 400, "", 0, ""},
		{"no JSON", waitingRequest(t), `{`, 400, "", 0, ""},
		{"the other part", waitingResponse(), `{"part":"request","action":"continue"}`, 404, "", 0, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler, list := pausedHandler(store.New(1))
			decided := list.Wait(tt.waiting)
			res := send(handler, "POST", "/api/paused/1", tt.body)
			var out struct{ Error, Field string }
			json.Unmarshal(res.Body.Bytes(), &out)
			if res.Code != tt.wantStatus || out.Field != tt.wantField || (out.Error == "") != (tt.wantStatus == 200) {
				t.Fatalf("got %d %s", res.Code, res.Body)
			}
			select {
			case d := <-decided:
				if tt.wantStatus != 200 || d.Action != tt.want || string(d.Message.Body) != tt.wantBody {
					t.Errorf("decided %+v", d)
				}
				if res := send(handler, "POST", "/api/paused/1", tt.body); res.Code != 404 {
					t.Errorf("a second decision: %d", res.Code)
				}
			default:
				if tt.wantStatus == 200 {
					t.Error("nothing decided")
				}
			}
		})
	}
}

func TestDraftOfPaused(t *testing.T) {
	handler, list := pausedHandler(store.New(1))
	if res := send(handler, "GET", "/api/paused/1", ""); res.Code != 404 {
		t.Errorf("nothing waits: %d", res.Code)
	}
	list.Wait(waitingRequest(t))
	res := send(handler, "GET", "/api/paused/1", "")
	want := `{"id":1,"part":"request","rule":"Stop","until_ms":5000,"method":"POST","url":"http://a.test/x","headers":[{"name":"X-A","value":"1"}],"body":"hello"}`
	if got := strings.TrimSpace(res.Body.String()); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if res := send(handler, "GET", "/api/paused", ""); strings.TrimSpace(res.Body.String()) != `[{"id":1,"part":"request"}]` {
		t.Errorf("list = %s", res.Body)
	}
	if res := send(handler, "POST", "/api/paused/continue", `{}`); strings.TrimSpace(res.Body.String()) != `{"continued":1}` {
		t.Errorf("continue all = %s", res.Body)
	}
	if res := send(handler, "GET", "/api/paused", ""); strings.TrimSpace(res.Body.String()) != `[{"id":1,"part":""}]` {
		t.Errorf("list = %s", res.Body)
	}
}

// Neither other pages nor agents can decide.
func TestWhoCanDecide(t *testing.T) {
	for _, path := range []string{"/api/paused/1", "/api/paused/continue"} {
		for name, change := range map[string]func(http.Header){
			"another page": func(h http.Header) { h.Set("Origin", "http://127.0.0.1:3000") },
			"a form":       func(h http.Header) { h.Set("Content-Type", "text/plain") },
			"an agent":     func(h http.Header) { h.Set(loopback.AgentHeader, "1") },
		} {
			handler, list := pausedHandler(store.New(1))
			decided := list.Wait(waitingRequest(t))
			r := httptest.NewRequest("POST", "http://127.0.0.1:8889"+path, strings.NewReader(`{"part":"request","action":"continue"}`))
			r.Header.Set("Content-Type", "application/json")
			change(r.Header)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != 403 && w.Code != 415 || len(decided) != 0 {
				t.Errorf("%s, %s: %d %s", path, name, w.Code, w.Body)
			}
		}
	}
	handler, list := pausedHandler(store.New(1))
	list.Wait(waitingRequest(t))
	r := httptest.NewRequest("GET", "http://127.0.0.1:8889/api/paused/1", nil)
	r.Header.Set(loopback.AgentHeader, "1")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Errorf("an agent reads what waits: %d", w.Code)
	}
}

func TestStreamTellsPaused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := store.New(store.DefaultMaxBodyBytes)
		handler, list := pausedHandler(st)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		w := httptest.NewRecorder()
		go handler.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", "http://localhost/api/stream", nil))
		synctest.Wait()
		id := st.Add(store.Session{Method: "POST", URL: "http://a.test/", Breakpoint: &store.Breakpoint{Waits: "request", Open: true}})
		list.Wait(waitingRequest(t))
		synctest.Wait()
		if err := list.Decide(id, "request", breakpoints.Decision{}); err != nil {
			t.Error(err)
		}
		synctest.Wait()
		list.Finish(id)
		synctest.Wait()
		text := w.Body.String()
		for _, want := range []string{
			`"waits":"request","unfinished":true,"match":true}`, `event: paused` + "\n" + `data: [{"id":1,"part":"request"}]`,
			`data: [{"id":1,"part":""}]`, `data: []`,
		} {
			at := strings.Index(text, want)
			if at < 0 {
				t.Fatalf("no %s in the rest, or not in this order: %s", want, w.Body)
			}
			text = text[at:]
		}
	})
}

// What the user has not touched goes out byte for byte, also what JSON cannot say.
func TestEditKeepsOddBytes(t *testing.T) {
	const name, query = "attachment; filename=\"caf\xe9.pdf\"", "q=caf\xe9"
	address, err := url.Parse("http://a.test/x?" + query)
	if err != nil {
		t.Fatal(err)
	}
	waiting := breakpoints.Waiting{ID: 1, Part: "request", Message: breakpoints.Message{
		Method: "patch", URL: address, Header: http.Header{"X-File": {name, "caf\xe8", "plain"}},
	}}
	for _, change := range []func(*draftJSON){
		func(d *draftJSON) { d.Headers = append(d.Headers, headerJSON{Name: "X-New", Value: "1"}) },
		func(d *draftJSON) { d.URL = strings.Replace(d.URL, "/x", "/y", 1) },
		func(d *draftJSON) { d.Headers[1], d.Headers[2] = d.Headers[2], d.Headers[1] },
	} {
		handler, list := pausedHandler(store.New(1))
		decided := list.Wait(waiting)
		draft := draftOf(t, handler, "/api/paused/1")
		change(&draft)
		data, _ := json.Marshal(map[string]any{"part": "request", "action": "edit", "method": draft.Method, "url": draft.URL, "headers": draft.Headers})
		if res := send(handler, "POST", "/api/paused/1", string(data)); res.Code != 200 {
			t.Fatalf("%d %s", res.Code, res.Body)
		}
		m := (<-decided).Message
		if files := m.Header["X-File"]; len(files) != 3 || !slices.Contains(files, name) || !slices.Contains(files, "caf\xe8") || m.URL.RawQuery != query || m.Method != "patch" {
			t.Errorf("sent %s %q, %q", m.Method, m.URL, m.Header)
		}
	}
}
