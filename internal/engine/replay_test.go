package engine

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/rules"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

func newRequest(t *testing.T, method, address, body string) *http.Request {
	t.Helper()
	request, err := http.NewRequest(method, address, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	return request
}

func TestReplay(t *testing.T) {
	answer := func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/elsewhere", http.StatusFound)
			return
		}
		body, _ := io.ReadAll(r.Body)
		fmt.Fprintf(w, "%s %s %s %s %s", r.Proto, r.Method, r.URL, r.Header.Get("Cookie"), body)
	}
	plain, secure := startServer(t, false, false, answer), startServer(t, true, true, answer)
	engine, st, _ := startEngine(t, Options{InsecureUpstream: true})
	for _, server := range []*countingServer{plain, secure} {
		request := newRequest(t, "POST", server.URL+"/a?b=1", "hello")
		request.Header.Set("Cookie", "session=1")
		proto := "HTTP/1.1"
		if server == secure {
			proto = "HTTP/2.0" // the best that the server can do
		}
		id, err := engine.Replay(t.Context(), request, store.Replay{Of: 7})
		if err != nil {
			t.Fatal(err)
		}
		s, _ := st.Get(id)
		if string(s.ResponseBody) != proto+" POST /a?b=1 session=1 hello" || s.Replay == nil || s.Replay.Of != 7 {
			t.Errorf("stored %q, %+v", s.ResponseBody, s.Replay)
		}
		id, err = engine.Replay(t.Context(), newRequest(t, "GET", server.URL+"/redirect", ""), store.Replay{Of: 7})
		if s, _ := st.Get(id); err != nil || s.Status != 302 || st.LastID() != id {
			t.Errorf("redirect: %d, %v", s.Status, err)
		}
	}
	// Those of other programs carry no mark.
	engine.replays.Range(func(own, _ any) bool {
		t.Errorf("%v is still marked", own)
		return true
	})
}

func TestReplayWithoutServer(t *testing.T) {
	engine, st, _ := startEngine(t, Options{InsecureUpstream: true})
	for _, address := range []string{"http://none.invalid/", "https://none.invalid/"} {
		id, err := engine.Replay(t.Context(), newRequest(t, "GET", address, ""), store.Replay{Of: 1})
		if err != nil {
			t.Fatal(err)
		}
		if s, _ := st.Get(id); s.Error == "" || s.Replay == nil {
			t.Errorf("%s: stored %+v", address, s)
		}
	}
}

// An answer that does not end must not keep the agent waiting.
func TestReplayTimeout(t *testing.T) {
	server := startServer(t, false, false, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: 1\n\n")
		http.NewResponseController(w).Flush()
		<-r.Context().Done()
	})
	engine, st, _ := startEngine(t, Options{})
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	id, err := engine.Replay(ctx, newRequest(t, "GET", server.URL, ""), store.Replay{Of: 1})
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := st.Get(id); string(s.ResponseBody) != "data: 1\n\n" || s.Error == "" {
		t.Errorf("stored %q, %q", s.ResponseBody, s.Error)
	}
}

func TestReplayRefusesPassthrough(t *testing.T) {
	engine, _, _ := startEngine(t, Options{Passthrough: []string{"*.bank.test"}})
	if _, err := engine.Replay(t.Context(), newRequest(t, "GET", "https://www.bank.test/", ""), store.Replay{}); err == nil {
		t.Error("no error")
	}
}

// A rule of the user can send requests to trafficmcp itself. With a replay, an
// agent could then call the API as if it were the user.
func TestReplayNeverReachesOurAPI(t *testing.T) {
	api := startServer(t, false, false, echo)
	original := startServer(t, false, false, echo)
	set := rules.NewSet(redact.New(nil))
	set.Reserve(api.host)
	if _, err := set.Add(rules.Rule{Actions: rules.Actions{MapRemote: api.URL}}, rules.Usual); err != nil {
		t.Fatal(err)
	}
	engine, st, client := startEngine(t, Options{Rules: set})
	id, err := engine.Replay(t.Context(), newRequest(t, "POST", original.URL, "x"), store.Replay{Of: 1})
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := st.Get(id); api.connections.Load() != 0 || !strings.HasPrefix(s.Rules[0].Note, "not applied") {
		t.Errorf("the API got %d connections, rules = %+v", api.connections.Load(), s.Rules)
	}
	// The user's own requests go there.
	if post(t, client, original.URL, "x"); api.connections.Load() != 1 {
		t.Error("the rule of the user does not work")
	}
}

// The note of a rule must not tell an agent whether its guess of a secret, which
// the answer to a replay repeats, was right.
func TestReplayHidesSecretsFromRules(t *testing.T) {
	server := startServer(t, false, false, echo)
	set := rules.NewSet(redact.New(nil))
	if _, err := set.Add(rules.Rule{By: rules.Agent, Match: rules.Match{Host: server.host}, Actions: rules.Actions{
		ReplaceInResponse: []redact.Replacement{{Old: "correct", New: "found"}},
	}}, rules.Usual); err != nil {
		t.Fatal(err)
	}
	engine, st, _ := startEngine(t, Options{Rules: set})
	mark := store.Replay{Of: 1, Secrets: redact.NewSecrets([]string{"correct-horse"})}
	id, err := engine.Replay(t.Context(), newRequest(t, "POST", server.URL, "you said correct-horse"), mark)
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := st.Get(id); string(s.ResponseBody) != "you said correct-horse" || !strings.Contains(s.Rules[0].Note, "not in it") {
		t.Errorf("stored %q, %+v", s.ResponseBody, s.Rules)
	}
}

// The same goes for ordinary requests, whose secrets are masked too.
func TestRequestHidesSecretsFromRules(t *testing.T) {
	server := startServer(t, false, false, echo)
	set, st, client := startWithRules(t)
	if _, err := set.Add(rules.Rule{By: rules.Agent, Match: rules.Match{Host: server.host}, Actions: rules.Actions{
		ReplaceInResponse: []redact.Replacement{{Old: "correct", New: "found"}},
	}}, rules.Usual); err != nil {
		t.Fatal(err)
	}
	request := newRequest(t, "POST", server.URL, "you said correct-horse")
	request.Header.Set("X-Api-Key", "correct-horse")
	res, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if s := waitForSession(t, st); string(s.ResponseBody) != "you said correct-horse" || !strings.Contains(s.Rules[0].Note, "not in it") {
		t.Errorf("stored %q, %+v", s.ResponseBody, s.Rules)
	}
}
