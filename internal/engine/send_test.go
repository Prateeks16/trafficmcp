package engine

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/loopback"
	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/rules"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// A request of the user goes anywhere but to our own ports, and nobody takes it
// for one of an agent.
func TestSendForUser(t *testing.T) {
	tell := func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%s %q%s", r.Method, r.Header.Values(loopback.AgentHeader), r.UserAgent())
	}
	mark := store.Replay{ByUser: true, Of: 3}
	for _, secure := range []bool{false, true} {
		server, own := startServer(t, secure, true, tell), startServer(t, secure, true, tell)
		set := rules.NewSet(redact.New(nil))
		engine, st, _ := startEngine(t, Options{InsecureUpstream: true, Rules: set})
		protect(engine, own)

		request := newRequest(t, "PATCH", server.URL, "x")
		request.Header["User-Agent"] = []string{""} // none, as in package api
		id, err := engine.Replay(t.Context(), request, mark)
		if err != nil {
			t.Fatal(err)
		}
		if s, _ := st.Get(id); string(s.ResponseBody) != "PATCH []" || !s.Replay.ByUser || s.Replay.Of != 3 || len(s.RequestHeader.Values("User-Agent")) != 0 {
			t.Errorf("stored %q, %+v", s.ResponseBody, s.Replay)
		}
		id, err = engine.Replay(t.Context(), newRequest(t, "GET", own.URL, ""), mark)
		if err != nil {
			t.Fatal(err)
		}
		if s, _ := st.Get(id); own.connections.Load() != 0 || !strings.Contains(s.Error, "trafficmcp itself") {
			t.Errorf("our own port got %d connections, error %q", own.connections.Load(), s.Error)
		}

		// Where the rule of an agent has a part in it, it counts as one of the agent.
		rule := rules.Rule{By: rules.Agent, Match: rules.Match{Host: "app.test"}, Actions: rules.Actions{MapRemote: server.URL}}
		if _, err := set.Add(rule, rules.Usual); err != nil {
			t.Fatal(err)
		}
		request = newRequest(t, "GET", "http://app.test/", "")
		request.Header["User-Agent"] = []string{""}
		id, err = engine.Replay(t.Context(), request, mark)
		if s, _ := st.Get(id); err != nil || string(s.ResponseBody) != `GET ["1"]` {
			t.Errorf("with the rule of an agent: %q, %v", s.ResponseBody, err)
		}
	}
}

// When the user does not want to wait any longer, the exchange ends as failed.
func TestSendCancelled(t *testing.T) {
	arrived := make(chan struct{})
	server := startServer(t, false, false, func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		close(arrived)
		<-r.Context().Done()
	})
	engine, st, _ := startEngine(t, Options{})
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		<-arrived
		cancel()
	}()
	started := time.Now()
	id, err := engine.Replay(ctx, newRequest(t, "POST", server.URL, "x"), store.Replay{ByUser: true})
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := st.Get(id); s.Error == "" || s.Status != 0 || time.Since(started) > storeLimit {
		t.Errorf("stored %d %q after %v", s.Status, s.Error, time.Since(started))
	}
}
