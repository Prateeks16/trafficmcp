package api

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/store"
)

func addSession(st *store.Store, url string) {
	st.Add(store.Session{Method: "GET", URL: url, Status: 200})
}

// startStream runs the stream handler in a goroutine of the synctest bubble. The
// test fails if that goroutine is still there at the end of the bubble.
func startStream(ctx context.Context, st *store.Store, target, lastEventID string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(ctx, "GET", target, nil)
	req.Host = "localhost"
	if lastEventID != "" {
		req.Header.Set("Last-Event-ID", lastEventID)
	}
	rec := httptest.NewRecorder()
	go newHandler(Options{Store: st, MCP: http.NotFoundHandler()}).ServeHTTP(rec, req)
	return rec
}

// events returns what has been sent so far, in a short form: "hello", "rules", "ping" or
// the ID of a session, with a "-" in front if it does not match the filter.
func events(rec *httptest.ResponseRecorder) string {
	var out []string
	for event := range strings.SplitSeq(strings.TrimSuffix(rec.Body.String(), "\n\n"), "\n\n") {
		id, data, _ := strings.Cut(event, "\n")
		switch {
		case id == "event: hello":
			out = append(out, "hello")
		case id == "event: rules":
			out = append(out, "rules")
		case id == "event: network" && strings.Contains(data, `"preset":""`):
			// it is off, which is said once at the start
		case event == "event: paused\ndata: []":
			// nothing waits, which is said once at the start
		case id == ": ping":
			out = append(out, "ping")
		case strings.HasSuffix(data, `"match":true}`):
			out = append(out, strings.TrimPrefix(id, "id: "))
		case strings.HasSuffix(data, `"match":false}`):
			out = append(out, "-"+strings.TrimPrefix(id, "id: "))
		default:
			out = append(out, "unknown event "+event)
		}
	}
	return strings.Join(out, " ")
}

func TestStream(t *testing.T) {
	tests := []struct {
		name, target, lastEventID string
		want                      string // after the store got sessions 4 and 5
	}{
		{"everything", "/api/stream", "", "hello rules 1 2 3 4 5"},
		{"only newer", "/api/stream?since=3", "", "hello rules 4 5"},
		{"back after a lost connection", "/api/stream?since=1", "4", "hello rules 5"},
		{"ID from before a restart", "/api/stream?since=50", "", "hello rules 1 2 3 4 5"},
		{"with a filter", "/api/stream?since=2&filter=/new", "", "hello rules -3 4 5"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				st := store.New(store.DefaultMaxBodyBytes)
				for range 3 {
					addSession(st, "http://a.example/old")
				}
				if tt.lastEventID != "" {
					addSession(st, "http://a.example/new") // arrived while nobody was connected
				}
				ctx, cancel := context.WithCancel(t.Context())
				rec := startStream(ctx, st, tt.target, tt.lastEventID)
				synctest.Wait()
				for st.LastID() < 5 {
					addSession(st, "http://a.example/new")
					synctest.Wait() // the event has to come right after each one
				}
				if got := events(rec); got != tt.want {
					t.Errorf("events = %s, want %s", got, tt.want)
				}
				if got := rec.Header().Get("Content-Type"); got != "text/event-stream" {
					t.Errorf("Content-Type = %q", got)
				}
				cancel()
			})
		})
	}
}

func TestStreamPings(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := store.New(store.DefaultMaxBodyBytes)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		rec := startStream(ctx, st, "/api/stream", "")
		time.Sleep(31 * time.Second) // two pings
		addSession(st, "http://a.example/")
		synctest.Wait()
		if got := events(rec); got != "hello rules ping ping 1" {
			t.Errorf("events = %s, want hello rules ping ping 1", got)
		}
	})
}

// The same over a real connection: events arrive one by one, and the handler
// ends when the client closes the connection.
func TestStreamEndsWithClient(t *testing.T) {
	st := store.New(store.DefaultMaxBodyBytes)
	ended := make(chan struct{})
	handler := newHandler(Options{Store: st, MCP: http.NotFoundHandler()})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(w, r)
		close(ended)
	}))
	defer server.Close()

	res, err := server.Client().Get(server.URL + "/api/stream")
	if err != nil {
		t.Fatal(err)
	}
	lines := bufio.NewScanner(res.Body)
	expect := func(want string) {
		t.Helper()
		for lines.Scan() {
			if strings.HasPrefix(lines.Text(), want) {
				return
			}
		}
		t.Fatalf("the stream ended before %q: %v", want, lines.Err())
	}
	expect("event: hello")
	for _, id := range []string{"id: 1", "id: 2"} {
		addSession(st, "http://a.example/")
		expect(id)
	}

	res.Body.Close()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Error("the handler still runs, 5 seconds after the client has gone")
	}
}
