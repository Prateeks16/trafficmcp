package engine

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/breakpoints"
	"github.com/Prateeks16/trafficmcp/internal/rules"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// startImpatient runs a server that soon closes a connection without requests.
func startImpatient(t *testing.T, http2 bool) *httptest.Server {
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path == "/events" {
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "data: 1\n\ndata: 2\n\n")
			return
		}
		w.Write(body)
	}))
	server.EnableHTTP2 = http2
	server.Config.IdleTimeout = 200 * time.Millisecond
	server.StartTLS()
	t.Cleanup(server.Close)
	return server
}

const longerThanIdle = 700 * time.Millisecond

// While something waits, its server can close the connection of the tunnel. The
// client must not notice that.
func TestServerLeavesDuringPause(t *testing.T) {
	large := strings.Repeat("z", 3<<20)
	for _, http2 := range []bool{false, true} {
		for _, part := range []string{"request", "response"} {
			t.Run(fmt.Sprintf("http2 %v, %s", http2, part), func(t *testing.T) {
				t.Parallel()
				server := startImpatient(t, http2)
				rule := pauseRule(part)
				rule.Match.Header = "X-Stop"
				l := newPauseLab(t, rule)
				for _, tt := range []struct{ path, body, want string }{
					{"/events", "x", "data: 1\n\ndata: 2\n\n"}, {"/large", large, large},
				} {
					done := l.startStopped(server.URL+tt.path, tt.body)
					w := l.next(part)
					time.Sleep(longerThanIdle)
					if http2 { // on the same connection
						for range 3 {
							if got := <-l.start(t.Context(), "POST", server.URL+"/go", "fast"); got.status != 200 || got.body != "fast" {
								t.Errorf("another request got %d, %v", got.status, got.err)
							}
						}
						first, _ := l.store.Get(w.ID)
						if other := last(t, l.store); other.Connection != first.Connection {
							t.Error("not the same connection")
						}
					}
					l.decide(w, breakpoints.Decision{})
					if got := <-done; got.err != nil || got.body != tt.want {
						t.Errorf("%s: %d bytes, %v", tt.path, len(got.body), got.err)
					}
					if s := l.finished(w.ID); s.Error != "" {
						t.Errorf("%s: stored %q", tt.path, s.Error)
					}
				}
			})
		}
	}
}

// startStopped is start with the header that the rule above wants.
func (l *pauseLab) startStopped(address, body string) <-chan answer {
	request := newRequest(l.t, "POST", address, body)
	request.Header.Set("X-Stop", "1")
	return l.send(request)
}

// The user may send a request to another server, but not to our own ports, also
// if a name leads there.
func TestEditToOurOwnPort(t *testing.T) {
	server, own := startServer(t, false, false, echo), startServer(t, false, false, echo)
	l := newPauseLab(t, pauseRule("request"))
	protect(l.engine, own)
	done := l.start(t.Context(), "POST", server.URL, "hi")
	w := l.next("request")
	w.Message.URL = newRequest(t, "GET", own.URL, "").URL
	l.decide(w, breakpoints.Decision{Action: breakpoints.Edit, Message: w.Message})
	<-done
	if s := l.finished(w.ID); own.connections.Load() != 0 || !strings.Contains(s.Error, "trafficmcp itself") {
		t.Errorf("%d connections to our own port, error %q", own.connections.Load(), s.Error)
	}
}

// Whatever the user makes of a message, the length in its head must be true, or
// the client waits for the rest.
func TestLengthAfterEdit(t *testing.T) {
	server := startServer(t, false, false, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/304" { // Go leaves out the length, but others do not
			conn, _, _ := http.NewResponseController(w).Hijack()
			defer conn.Close()
			fmt.Fprintf(conn, "HTTP/1.1 304 Not Modified\r\nContent-Length: %s\r\n\r\n", r.URL.Query().Get("length"))
			return
		}
		w.Header().Set("Content-Length", r.URL.Query().Get("length"))
	})
	for _, tt := range []struct {
		name, method, path, part string
		edit                     func(*breakpoints.Message)
		wantBody, wantLength     string
	}{
		{"304 to 200", "POST", "/304?length=500", "response", func(m *breakpoints.Message) { m.Status = 200 }, "", "0"},
		{"large 304 to 200", "POST", "/304?length=5000000", "response", func(m *breakpoints.Message) { m.Status = 200 }, "", "0"},
		{"304 stays", "POST", "/304?length=500", "response", func(m *breakpoints.Message) { m.Header = http.Header{"X-A": {"1"}} }, "", ""},
		{"to HEAD", "GET", "/?length=5", "request", func(m *breakpoints.Message) { m.Method = "HEAD" }, "", "0"},
		{"to HEAD, large", "GET", "/?length=5000000", "request", func(m *breakpoints.Message) { m.Method = "HEAD" }, "", "0"},
		{"to HEAD, with a body for the client", "GET", "/?length=5", "both", func(m *breakpoints.Message) {
			if m.Method, m.Body = "HEAD", nil; m.Status != 0 {
				m.Body = []byte("by hand")
			}
		}, "by hand", "7"},
		{"HEAD stays", "HEAD", "/?length=5", "response", func(m *breakpoints.Message) { m.Status = 201 }, "", "5"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			l := newPauseLab(t, pauseRule(tt.part))
			done := l.start(t.Context(), tt.method, server.URL+tt.path, "")
			for _, part := range []string{breakpoints.Request, breakpoints.Response} {
				if tt.part == part || tt.part == "both" {
					w := l.next(part)
					tt.edit(&w.Message)
					l.decide(w, breakpoints.Decision{Action: breakpoints.Edit, Message: w.Message})
				}
			}
			if got := <-done; got.err != nil || got.body != tt.wantBody || got.header.Get("Content-Length") != tt.wantLength {
				t.Errorf("client got %q, length %q, %v", got.body, got.header.Get("Content-Length"), got.err)
			}
		})
	}
}

// A body of 1 MB or more goes out in pieces, without a length. The store says so.
func TestLargeEditedBody(t *testing.T) {
	server := startServer(t, false, false, func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		io.WriteString(w, r.Header.Get("Content-Length"))
	})
	for _, size := range []int{store.SpillThreshold - 1, store.SpillThreshold, store.SpillThreshold + 1} {
		l := newPauseLab(t, pauseRule("request"))
		done := l.start(t.Context(), "POST", server.URL, "small")
		w := l.next("request")
		w.Message.Body = []byte(strings.Repeat("a", size))
		l.decide(w, breakpoints.Decision{Action: breakpoints.Edit, Message: w.Message})
		got := <-done
		s := l.finished(w.ID)
		if stored := s.RequestHeader.Get("Content-Length"); stored != got.body || s.RequestSize != int64(size) {
			t.Errorf("the server got the length %q, and the store has %q and %d", got.body, stored, s.RequestSize)
		}

		l = newPauseLab(t, pauseRule("response"))
		done = l.start(t.Context(), "POST", server.URL, "small")
		w = l.next("response")
		w.Message.Body = []byte(strings.Repeat("b", size))
		l.decide(w, breakpoints.Decision{Action: breakpoints.Edit, Message: w.Message})
		if got := <-done; len(got.body) != size {
			t.Errorf("client got %d bytes, %v", len(got.body), got.err)
		}
		s = l.finished(w.ID)
		if s.ResponseSize != int64(size) || (len(s.ResponseBody) > 0) != (size <= store.SpillThreshold) {
			t.Errorf("%d of %d bytes of the response are in memory", len(s.ResponseBody), s.ResponseSize)
		}
	}
}

// Another rule with a pause must not keep what it does not match itself.
func TestDeletedRuleLetsGoInSpiteOfOthers(t *testing.T) {
	server := startServer(t, false, false, echo) // answers 201
	mine, other := pauseRule("response"), pauseRule("response")
	mine.Match.Status, other.Match.Status = "201", "5xx"
	l := newPauseLab(t, mine, other)
	done := l.start(t.Context(), "POST", server.URL, "hi")
	l.next("response")
	l.set.Delete("r1", rules.User)
	select {
	case got := <-done:
		if got.body != "hi" {
			t.Errorf("client got %+v", got)
		}
	case <-time.After(3 * time.Second):
		l.list.ContinueAll()
		t.Error("it still waits")
	}
}

// Uploads that wait take memory, for each request what the proxy reads and what
// can be under way to it. A client can have many of them at the same time.
func TestStalledUploadsTakeLittleMemory(t *testing.T) {
	const uploads, largest = 20, 30 << 20
	server := startServer(t, true, true, echo)
	l := newPauseLab(t, pauseRule("request"))
	var sent atomic.Int64
	for range uploads {
		body := io.TeeReader(io.LimitReader(zeros{}, 4<<20), counter{&sent})
		request, err := http.NewRequest("POST", server.URL, body)
		if err != nil {
			t.Fatal(err)
		}
		l.send(request.WithContext(t.Context()))
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		waiting, _ := l.list.All()
		if len(waiting) == uploads {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("only %d of them wait", len(waiting))
		}
	}
	time.Sleep(300 * time.Millisecond) // until nothing moves any more
	if sent.Load() > largest {
		t.Errorf("the client could send %d MB", sent.Load()>>20)
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

type counter struct{ bytes *atomic.Int64 }

func (c counter) Write(p []byte) (int, error) { c.bytes.Add(int64(len(p))); return len(p), nil }
