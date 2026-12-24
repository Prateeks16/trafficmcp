package engine

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/breakpoints"
	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/rules"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// pauseLab has a proxy with rules and an open list of breakpoints.
type pauseLab struct {
	t      *testing.T
	engine *Engine
	set    *rules.Set
	list   *breakpoints.List
	store  *store.Store
	client *http.Client
}

func newPauseLab(t *testing.T, list ...rules.Rule) *pauseLab {
	t.Helper()
	return newPauseLabWith(t, Options{}, list...)
}

func newPauseLabWith(t *testing.T, opts Options, list ...rules.Rule) *pauseLab {
	t.Helper()
	l := &pauseLab{t: t, set: rules.NewSet(redact.New(nil)), list: breakpoints.NewList()}
	if err := l.set.Import(list); err != nil {
		t.Fatal(err)
	}
	l.list.Open()
	opts.InsecureUpstream, opts.Rules, opts.Breakpoints = true, l.set, l.list
	l.engine, l.store, l.client = startEngine(t, opts)
	return l
}

func pauseRule(at string) rules.Rule {
	return rules.Rule{Name: "Stop", Actions: rules.Actions{Pause: &rules.Pause{At: at}}}
}

// next waits until something waits, and returns it.
func (l *pauseLab) next(part string) breakpoints.Waiting {
	l.t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		all, changed := l.list.All()
		for _, w := range all {
			if w.Part == part {
				return w
			}
		}
		select {
		case <-changed:
		case <-timeout:
			l.t.Fatalf("no %s waits", part)
		}
	}
}

func (l *pauseLab) decide(w breakpoints.Waiting, d breakpoints.Decision) {
	l.t.Helper()
	if err := l.list.Decide(w.ID, w.Part, d); err != nil {
		l.t.Fatal(err)
	}
}

// finished waits until nothing is under way, and returns a session.
func (l *pauseLab) finished(id uint64) store.Session {
	l.t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		all, changed := l.list.All()
		if len(all) == 0 {
			break
		}
		select {
		case <-changed:
		case <-timeout:
			l.t.Fatalf("not finished: %+v", all)
		}
	}
	s, found := l.store.Get(id)
	if !found {
		l.t.Fatalf("no session %d", id)
	}
	if s.Breakpoint == nil || s.Breakpoint.Open || s.Breakpoint.Waits != "" {
		l.t.Errorf("session %d is not finished: %+v", id, s.Breakpoint)
	}
	return s
}

type answer struct {
	status int
	header http.Header
	body   string
	err    error
}

// start sends a request in the background.
func (l *pauseLab) start(ctx context.Context, method, address, body string) <-chan answer {
	return l.send(newRequest(l.t, method, address, body).WithContext(ctx))
}

func (l *pauseLab) send(request *http.Request) <-chan answer {
	out := make(chan answer, 1)
	go func() {
		res, err := l.client.Do(request)
		if err != nil {
			out <- answer{err: err}
			return
		}
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		out <- answer{res.StatusCode, res.Header, string(data), err}
	}()
	return out
}

// A request and its response stop, get edited, and go on. The other side sees
// only the edited version, and so does the store.
func TestPauseAndEdit(t *testing.T) {
	for _, kind := range []struct{ secure, http2 bool }{{false, false}, {true, false}, {true, true}} {
		server := startServer(t, kind.secure, kind.http2, func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			w.Header().Set("Content-Encoding", "gzip")
			w.Header().Set("Content-Type", "text/plain")
			w.Write(gzipped(fmt.Sprintf("%s %s %q %q %d", r.Method, r.URL, body, r.Header.Get("X-New"), r.ContentLength)))
		})
		l := newPauseLab(t, pauseRule("both"))
		done := l.start(t.Context(), "POST", server.URL+"/a", "first")

		w := l.next("request")
		if s, _ := l.store.Get(w.ID); s.Breakpoint == nil || s.Breakpoint.Waits != "request" || !s.Breakpoint.Open || string(s.RequestBody) != "first" {
			t.Fatalf("while it waits: %+v", s.Breakpoint)
		}
		if w.Message.Method != "POST" || string(w.Message.Body) != "first" || w.Rule != "Stop" || server.connections.Load() > 1 {
			t.Errorf("waiting = %+v", w)
		}
		edited := w.Message
		edited.Method, edited.Body = "PUT", []byte("much longer than before")
		edited.URL, _ = url.Parse(server.URL + "/b?x=1")
		edited.Header = http.Header{"X-New": {"yes"}}
		l.decide(w, breakpoints.Decision{Action: breakpoints.Edit, Message: edited})

		w = l.next("response")
		want := `PUT /b?x=1 "much longer than before" "yes" 23`
		if string(w.Message.Body) != string(gzipped(want)) {
			t.Errorf("the server got something else: status %d, %q", w.Message.Status, w.Message.Body)
		}
		s, _ := l.store.Get(w.ID)
		if s.Breakpoint.Waits != "response" || s.Method != "PUT" || s.Status != 200 {
			t.Errorf("response waits: %+v, %s, %d", s.Breakpoint, s.Method, s.Status)
		}
		changed := breakpoints.Message{Status: 404, Header: http.Header{"X-Hand": {"made"}}, Body: []byte("not found, says the user")}
		l.decide(w, breakpoints.Decision{Action: breakpoints.Edit, Message: changed})

		got := <-done
		if got.err != nil || got.status != 404 || got.body != "not found, says the user" || got.header.Get("X-Hand") != "made" || got.header.Get("Content-Encoding") != "" {
			t.Errorf("client got %+v", got)
		}
		s = l.finished(w.ID)
		if s.URL != server.URL+"/b?x=1" || s.AskedURL != server.URL+"/a" || string(s.RequestBody) != "much longer than before" ||
			s.RequestHeader.Get("Content-Length") != "23" || s.Status != 404 || string(s.ResponseBody) != "not found, says the user" ||
			s.Breakpoint.Edited != "both" || s.Error != "" || s.Server != "" || len(s.Rules) != 1 || l.store.LastID() != 1 {
			t.Errorf("stored %+v, %+v", s, s.Breakpoint)
		}
	}
}

func TestPauseDecisions(t *testing.T) {
	server := startServer(t, true, true, echo)
	tests := []struct {
		name     string
		decision breakpoints.Decision
		part     string
		want     answer
		answered string // of the session
		reached  bool   // the server got it
	}{
		{"continue the request", breakpoints.Decision{}, "request", answer{status: 201, body: "hi"}, "", true},
		{"continue the response", breakpoints.Decision{}, "response", answer{status: 201, body: "hi"}, "", true},
		{"answer", breakpoints.Decision{Action: breakpoints.Answer, Message: breakpoints.Message{Status: 503, Body: []byte("mine")}}, "request", answer{status: 503, body: "mine"}, "manual", false},
		{"drop the request", breakpoints.Decision{Action: breakpoints.Drop}, "request", answer{err: io.EOF}, "", false},
		{"drop the response", breakpoints.Decision{Action: breakpoints.Drop}, "response", answer{err: io.EOF}, "", true},
		{"no content", breakpoints.Decision{Action: breakpoints.Edit, Message: breakpoints.Message{Status: 204, Body: []byte("x")}}, "response", answer{status: 204}, "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l := newPauseLab(t, pauseRule(tt.part))
			done := l.start(t.Context(), "POST", server.URL, "hi")
			w := l.next(tt.part)
			l.decide(w, tt.decision)
			got := <-done
			if (got.err != nil) != (tt.want.err != nil) || got.status != tt.want.status || got.body != tt.want.body {
				t.Errorf("client got %+v", got)
			}
			s := l.finished(w.ID)
			if s.Answer != tt.answered || (s.Error != "") != (tt.want.err != nil) || (s.Status != 0) != (tt.reached || tt.answered != "") {
				t.Errorf("stored answer %q, status %d, error %q", s.Answer, s.Status, s.Error)
			}
			if l.engine.Settle(5*time.Second) != 0 {
				t.Error("an exchange is still open")
			}
		})
	}
}

// Whatever happens, nothing waits forever, and the store has all of it.
func TestPauseEnds(t *testing.T) {
	server := startServer(t, true, true, echo)
	for _, part := range []string{"request", "response"} {
		t.Run(part+": client leaves", func(t *testing.T) {
			l := newPauseLab(t, pauseRule(part))
			ctx, leave := context.WithCancel(t.Context())
			l.start(ctx, "POST", server.URL, "hi")
			w := l.next(part)
			leave()
			if s := l.finished(w.ID); !strings.Contains(s.Error, "client disconnected while the "+part) {
				t.Errorf("error = %q", s.Error)
			}
		})
		t.Run(part+": time limit", func(t *testing.T) {
			rule := pauseRule(part)
			rule.Actions.Pause.LimitSeconds = 1
			l := newPauseLab(t, rule)
			got := <-l.start(t.Context(), "POST", server.URL, "hi")
			s := l.finished(1)
			if got.body != "hi" || len(s.Rules) != 1 || !strings.Contains(s.Rules[0].Note, "nobody continued the "+part) {
				t.Errorf("client got %+v, rules %+v", got, s.Rules)
			}
			if s.Breakpoint.Waited < time.Second || s.Duration > time.Second || s.Receive > time.Second {
				t.Errorf("waited %v, duration %v, receive %v", s.Breakpoint.Waited, s.Duration, s.Receive)
			}
		})
		t.Run(part+": trafficmcp ends", func(t *testing.T) {
			l := newPauseLab(t, pauseRule(part))
			done := l.start(t.Context(), "POST", server.URL, "hi")
			w := l.next(part)
			l.engine.Close()
			if got := <-done; got.err == nil {
				t.Errorf("client got %+v", got)
			}
			if s := l.finished(w.ID); s.Error == "" || l.engine.Settle(5*time.Second) != 0 {
				t.Errorf("stored %+v", s)
			}
		})
	}
	for name, release := range map[string]func(*pauseLab){
		"rule off":     func(l *pauseLab) { l.set.Switch("r1", false) },
		"rule deleted": func(l *pauseLab) { l.set.Delete("r1", rules.User) },
		"other part":   func(l *pauseLab) { l.set.Replace("r1", pauseRule("response")) },
	} {
		t.Run(name, func(t *testing.T) {
			l := newPauseLab(t, pauseRule("request"))
			done := l.start(t.Context(), "POST", server.URL, "hi")
			l.next("request")
			l.set.Add(rules.Rule{Match: rules.Match{Host: "a.test"}, Actions: rules.Actions{Block: true}}, rules.Usual) // changes nothing here
			l.next("request")
			release(l)
			if got := <-done; got.body != "hi" {
				t.Errorf("client got %+v", got)
			}
			l.finished(1)
		})
	}
}

// Only a real change counts as one.
func TestEditWithoutChange(t *testing.T) {
	server := startServer(t, false, false, echo)
	l := newPauseLab(t, pauseRule("both"))
	done := l.start(t.Context(), "POST", server.URL, "hi")
	for _, part := range []string{"request", "response"} {
		w := l.next(part)
		l.decide(w, breakpoints.Decision{Action: breakpoints.Edit, Message: w.Message})
	}
	if got := <-done; got.body != "hi" {
		t.Errorf("client got %+v", got)
	}
	if s := l.finished(1); s.Breakpoint.Edited != "" {
		t.Errorf("edited = %q", s.Breakpoint.Edited)
	}
}

// The time that the body took to arrive has nothing to do with a wait before it.
func TestReceiveTimeAfterPause(t *testing.T) {
	const slow = 300 * time.Millisecond
	server := startServer(t, false, false, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		http.NewResponseController(w).Flush()
		time.Sleep(slow)
		io.WriteString(w, "hi")
	})
	l := newPauseLab(t, pauseRule("request"))
	done := l.start(t.Context(), "POST", server.URL, "")
	w := l.next("request")
	time.Sleep(2 * slow)
	l.decide(w, breakpoints.Decision{})
	<-done
	if s := l.finished(w.ID); s.Receive < slow*8/10 || s.Receive > s.Duration || s.Duration >= 2*slow {
		t.Errorf("receive %v of %v, and waited %v", s.Receive, s.Duration, s.Breakpoint.Waited)
	}
}

// Without a page nothing can wait, as in the command record.
func TestNoPauseWithoutPage(t *testing.T) {
	server := startServer(t, false, false, echo)
	_, st, client := startWithRules(t, pauseRule("both"))
	post(t, client, server.URL, "hi")
	if s := last(t, st); s.Breakpoint != nil || !strings.Contains(s.Rules[0].Note, "it did not pause: there is no web UI") {
		t.Errorf("stored %+v, %+v", s.Rules, s.Breakpoint)
	}
}

// Where a pause stands among other rules.
func TestPauseAndOtherRules(t *testing.T) {
	server := startServer(t, false, false, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		fmt.Fprintf(w, "%s %s", r.Header.Get("X-Rule"), body)
	})
	change := rules.Rule{Name: "Change", Actions: rules.Actions{
		SetRequestHeaders: []rules.Header{{Name: "X-Rule", Value: "set"}}, ReplaceInRequest: edits("a", "aa"), ReplaceInResponse: edits("set", "SET"),
	}}
	mock := rules.Rule{Name: "Mock", Actions: rules.Actions{Mock: &rules.Mock{Status: 200, Body: "mock"}}}

	l := newPauseLab(t, pauseRule("both"), change)
	done := l.start(t.Context(), "POST", server.URL, "a")
	w := l.next("request")
	if w.Message.Header.Get("X-Rule") != "set" || string(w.Message.Body) != "aa" {
		t.Errorf("the rule below has not changed it yet: %+v", w.Message)
	}
	l.decide(w, breakpoints.Decision{})
	w = l.next("response")
	if string(w.Message.Body) != "SET aa" {
		t.Errorf("response = %q", w.Message.Body)
	}
	l.decide(w, breakpoints.Decision{})
	if got := <-done; got.body != "SET aa" {
		t.Errorf("client got %+v", got)
	}

	l = newPauseLab(t, pauseRule("both"), mock)
	before := server.connections.Load()
	done = l.start(t.Context(), "POST", server.URL, "a")
	l.decide(l.next("request"), breakpoints.Decision{})
	if got := <-done; got.body != "mock" || server.connections.Load() != before {
		t.Errorf("client got %+v", got)
	}
	if s := l.finished(1); s.Answer != "mock" {
		t.Errorf("answer = %q", s.Answer)
	}

	l = newPauseLab(t, mock, pauseRule("both"))
	if got := <-l.start(t.Context(), "POST", server.URL, "a"); got.body != "mock" {
		t.Errorf("client got %+v", got)
	}
}

// Our own page must never stop, or nobody could let it go on.
func TestOwnPageDoesNotPause(t *testing.T) {
	own := startServer(t, false, false, echo)
	l := newPauseLab(t, pauseRule("both"))
	l.set.Reserve(own.host)
	if got := <-l.start(t.Context(), "POST", own.URL, "hi"); got.body != "hi" {
		t.Errorf("client got %+v", got)
	}
	if s := last(t, l.store); s.Breakpoint != nil {
		t.Errorf("it waited: %+v", s.Breakpoint)
	}
}

// Large bodies and event streams do not stop. Their heads do.
func TestPauseOfStreams(t *testing.T) {
	large := strings.Repeat("x", store.SpillThreshold+10)
	server := startServer(t, false, false, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/events" {
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "data: 1\n\n")
			return
		}
		w.Header().Set("X-Got", r.Header.Get("X-New"))
		body, _ := io.ReadAll(r.Body) // first, as in echo
		w.Write(body)
	})
	l := newPauseLab(t, pauseRule("both"))
	for _, chunked := range []bool{false, true} {
		request := newRequest(t, "POST", server.URL, large)
		if chunked {
			request.ContentLength = -1 // so the proxy learns the size only while it reads
		}
		done := l.send(request)
		w := l.next("request")
		if !w.Message.Streams || len(w.Message.Body) != 0 {
			t.Errorf("chunked %v: a large body waits, %d bytes", chunked, len(w.Message.Body))
		}
		edited := w.Message
		edited.Header = http.Header{"X-New": {"yes"}}
		l.decide(w, breakpoints.Decision{Action: breakpoints.Edit, Message: edited})
		w = l.next("response")
		if !w.Message.Streams || w.Message.Header.Get("X-Got") != "yes" {
			t.Errorf("chunked %v: response = %+v", chunked, w.Message.Header)
		}
		if s, _ := l.store.Get(w.ID); s.RequestSize != int64(len(large)) {
			t.Errorf("chunked %v: while the response waits, the request has %d bytes", chunked, s.RequestSize)
		}
		l.decide(w, breakpoints.Decision{Action: breakpoints.Edit, Message: breakpoints.Message{Status: 202, Header: http.Header{"X-Mine": {"1"}}}})
		if got := <-done; got.err != nil || got.status != 202 || got.header.Get("X-Mine") != "1" || got.body != large {
			t.Errorf("chunked %v: client got %d, %v, %d bytes, %v", chunked, got.status, got.header, len(got.body), got.err)
		}
		if s := l.finished(w.ID); s.RequestSize != int64(len(large)) || s.ResponseSize != int64(len(large)) || s.Breakpoint.Edited != "both" {
			t.Errorf("stored %d and %d bytes, %+v", s.RequestSize, s.ResponseSize, s.Breakpoint)
		}
	}

	// Not a GET, because the client would send that again on a new connection.
	done := l.start(t.Context(), "POST", server.URL+"/events", "x")
	l.decide(l.next("request"), breakpoints.Decision{})
	w := l.next("response")
	l.decide(w, breakpoints.Decision{Action: breakpoints.Drop})
	if got := <-done; got.err == nil {
		t.Errorf("client got %+v", got)
	}
	l.finished(w.ID)
}

// While one request waits, the others on the same HTTP/2 connection go on.
func TestPauseHoldsUpNobodyElse(t *testing.T) {
	server := startServer(t, true, true, echo)
	rule := pauseRule("request")
	rule.Match.Path = "/stop"
	l := newPauseLab(t, rule)
	done := l.start(t.Context(), "POST", server.URL+"/stop", "slow")
	w := l.next("request")
	for range 5 {
		if got := <-l.start(t.Context(), "POST", server.URL+"/go", "fast"); got.body != "fast" {
			t.Fatalf("got %+v", got)
		}
	}
	first, _ := l.store.Get(w.ID)
	if other := last(t, l.store); other.Connection != first.Connection || other.Breakpoint != nil {
		t.Errorf("not the same connection, or %+v", other.Breakpoint)
	}
	l.decide(w, breakpoints.Decision{Action: breakpoints.Drop}) // must end only this one
	if got := <-done; got.err == nil {
		t.Errorf("dropped, but the client got %+v", got)
	}
	if got := <-l.start(t.Context(), "POST", server.URL+"/go", "fast"); got.body != "fast" {
		t.Errorf("after the drop: %+v", got)
	}
	if other := last(t, l.store); other.Connection != first.Connection {
		t.Error("the drop has closed the whole connection")
	}
}

func TestPauseLimit(t *testing.T) {
	server := startServer(t, false, false, echo)
	l := newPauseLab(t, pauseRule("request"))
	l.client.Transport.(*http.Transport).DisableKeepAlives = true
	var all []<-chan answer
	for range breakpoints.MaxWaiting {
		all = append(all, l.start(t.Context(), "POST", server.URL, "hi"))
	}
	waiting := func() (count int, changed <-chan struct{}) {
		list, changed := l.list.All()
		for _, w := range list {
			if w.Part != "" {
				count++
			}
		}
		return count, changed
	}
	for count, changed := waiting(); count < breakpoints.MaxWaiting; count, changed = waiting() {
		<-changed
	}
	if got := <-l.start(t.Context(), "POST", server.URL, "one more"); got.body != "one more" {
		t.Errorf("got %+v", got)
	}
	if s := last(t, l.store); s.Breakpoint != nil || !strings.Contains(s.Rules[0].Note, "too many") {
		t.Errorf("stored %+v", s.Rules)
	}
	l.list.ContinueAll()
	for _, done := range all {
		if got := <-done; got.body != "hi" {
			t.Errorf("got %+v", got)
		}
	}
}

// The user edits a request that an agent has sent again. The agent must not find
// out what the user has put into it, and cannot get to our own ports with it.
func TestPausedReplay(t *testing.T) {
	server := startServer(t, false, false, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, strings.Join(r.Header["X-Api-Key"], ""))
	})
	own := startServer(t, false, false, echo)
	l := newPauseLab(t, pauseRule("request"))
	protect(l.engine, own)
	replay := func(edit func(*breakpoints.Message)) store.Session {
		ids := make(chan uint64, 1)
		go func() {
			id, err := l.engine.Replay(t.Context(), newRequest(t, "GET", server.URL, ""), store.Replay{Of: 1})
			if err != nil {
				t.Error(err)
			}
			ids <- id
		}()
		w := l.next("request")
		if s, _ := l.store.Get(w.ID); s.Replay == nil {
			t.Error("nobody can see that an agent has sent it")
		}
		edit(&w.Message)
		l.decide(w, breakpoints.Decision{Action: breakpoints.Edit, Message: w.Message})
		return l.finished(<-ids)
	}
	s := replay(func(m *breakpoints.Message) { m.Header = http.Header{"X-Api-Key": {"k3y-of-the-user"}} })
	if string(s.ResponseBody) != "k3y-of-the-user" || !slices.Contains(s.Replay.Secrets.Texts(), "k3y-of-the-user") {
		t.Errorf("got %q, secrets %q", s.ResponseBody, s.Replay.Secrets.Texts())
	}
	s = replay(func(m *breakpoints.Message) { m.URL, _ = url.Parse(own.URL) })
	if own.connections.Load() != 0 || s.Error == "" {
		t.Errorf("%d connections to our own port, error %q", own.connections.Load(), s.Error)
	}
}

// Replay forgets a connection when it gives up. What still waits then must stay
// the replay of an agent, with its secrets.
func TestReplayStaysMarked(t *testing.T) {
	server := startServer(t, false, false, echo)
	l := newPauseLab(t, pauseRule("both"))
	mark := store.Replay{Of: 1, Secrets: redact.NewSecrets([]string{"plain-word"})}
	go l.engine.Replay(t.Context(), newRequest(t, "POST", server.URL, "x"), mark)
	w := l.next("request")
	l.engine.replays.Clear()
	l.decide(w, breakpoints.Decision{})
	l.decide(l.next("response"), breakpoints.Decision{})
	if s := l.finished(w.ID); s.Replay == nil || s.Replay.Of != 1 || !slices.Contains(s.Replay.Secrets.Texts(), "plain-word") {
		t.Errorf("replay = %+v", s.Replay)
	}
}

func TestPausesOfAgentsHaveALimit(t *testing.T) {
	server := startServer(t, false, false, echo)
	l := newPauseLab(t, pauseRule("request"))
	var all sync.WaitGroup
	for range 15 {
		all.Go(func() {
			if _, err := l.engine.Replay(t.Context(), newRequest(t, "POST", server.URL, "x"), store.Replay{Of: 1}); err != nil {
				t.Error(err)
			}
		})
	}
	for count := 0; count < 5; { // these did not wait
		count = 0
		for _, s := range l.store.Since(0) {
			if s.Breakpoint == nil && s.Status == 201 {
				count++
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if waiting, _ := l.list.All(); len(waiting) != 10 {
		t.Errorf("%d of an agent wait", len(waiting))
	}
	l.list.ContinueAll()
	all.Wait()
}

// The tunnel leads to another server than the request names. The note about that
// must survive an edit that leaves the host alone.
func TestPauseInTunnelToAnotherHost(t *testing.T) {
	server := startServer(t, true, false, echo)
	l := newPauseLab(t, pauseRule("request"))
	request := newRequest(t, "POST", server.URL, "hi")
	request.Host = "other.test"
	done := make(chan error, 1)
	go func() {
		res, err := l.client.Do(request)
		if err == nil {
			res.Body.Close()
		}
		done <- err
	}()
	w := l.next("request")
	w.Message.URL, _ = url.Parse(w.Message.URL.Scheme + "://" + w.Message.URL.Host + "/other")
	l.decide(w, breakpoints.Decision{Action: breakpoints.Edit, Message: w.Message})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if s := l.finished(w.ID); s.Server != server.host || s.Status != 201 || !strings.Contains(s.URL, "other.test/other") {
		t.Errorf("server %q, status %d, %s, %q", s.Server, s.Status, s.URL, s.Error)
	}
}

func edits(from, to string) []redact.Replacement { return []redact.Replacement{{Old: from, New: to}} }

// The pieces of a stream are timed, but not after a wait: that would look as if
// the server had been slow.
func TestTimesOfAStream(t *testing.T) {
	server := startServer(t, false, false, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: 1\n\n")
	})
	st, client := startProxy(t, false)
	get(t, client, server.URL)
	if s := waitForSession(t, st); len(s.Arrivals) != 1 || s.Arrivals[0].End != 9 {
		t.Errorf("arrivals = %+v", s.Arrivals)
	}

	l := newPauseLab(t, pauseRule("request"))
	done := l.start(t.Context(), "GET", server.URL, "")
	w := l.next("request")
	time.Sleep(20 * time.Millisecond)
	l.decide(w, breakpoints.Decision{})
	if got := <-done; got.err != nil {
		t.Fatal(got.err)
	}
	if s := l.finished(w.ID); len(s.Arrivals) != 0 {
		t.Errorf("after a wait: arrivals = %+v", s.Arrivals)
	}
}

func TestTimesHaveALimit(t *testing.T) {
	r := &bodyRecorder{
		source: iotest.OneByteReader(strings.NewReader(strings.Repeat("x", 100))),
		kept:   store.New(store.DefaultMaxBodyBytes).Record(), start: time.Now(),
	}
	if data, err := io.ReadAll(r); len(data) != 100 || err != nil {
		t.Fatal(len(data), err)
	}
	if len(r.arrivals) != maxArrivals || r.arrivals[maxArrivals-1].End != maxArrivals {
		t.Errorf("%d pieces are timed: %+v", len(r.arrivals), r.arrivals)
	}
}
