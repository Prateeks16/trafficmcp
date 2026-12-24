package mcp

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// repeating is an exchange whose server repeats the secrets of the request at
// every place where neither a name nor the look gives them away.
func repeating() store.Session {
	const all = "k3y-of-header, pw-of-body, t0ken-of-url and c00kie-value"
	return store.Session{
		Method: "POST", URL: "https://api.example/t0ken-of-url?token=t0ken-of-url", Status: 400,
		Error: "failed with " + all,
		RequestHeader: http.Header{
			"X-Api-Key": {"k3y-of-header"}, "Cookie": {"sid=c00kie-value; theme=letters"}, "X-Note": {all}, "Content-Type": {"application/json"},
		},
		RequestBody:    []byte(`{"password":"pw-of-body","note":"pw-of-body"}`),
		ResponseHeader: http.Header{"Content-Type": {"text/plain"}, "X-Got": {all}},
		ResponseBody:   []byte("you sent " + all + ", and the theme has letters"),
		WebSocket: &store.WebSocket{
			CloseReason: "bad " + all,
			Messages:    []store.Message{{FromClient: false, Data: []byte("message with " + all), Size: 70}},
		},
	}
}

func TestSecretsOfTheRequestAreMaskedEverywhere(t *testing.T) {
	st := store.New(store.DefaultMaxBodyBytes)
	addSession(st, repeating())
	addSession(st, store.Session{Method: "GET", URL: "http://b.example/k3y-of-header", Status: 200})
	session := connectTo(t, newTestServer(st))

	path := filepath.Join(t.TempDir(), "masked.har")
	answers := map[string]string{}
	for name, arguments := range map[string]args{
		"list_requests": {"filter": "host:api.example"}, "changes_since": {"since": 0, "limit": 1}, "get_request": {"id": 1}, "export_curl": {"id": 1},
		"search": {"text": "you sent"}, "export_har": {"path": path, "filter": "host:api.example"},
	} {
		answers[name], _ = call(t, session, name, arguments)
	}
	for _, part := range []string{partRequest, partResponse, partMessages} {
		answers[part], _ = call(t, session, "get_body", args{"id": 1, "part": part})
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	answers["the HAR file"] = string(data)

	for name, answer := range answers {
		for _, secret := range []string{"k3y-of-header", "pw-of-body", "t0ken-of-url", "c00kie-value"} {
			if strings.Contains(answer, secret) {
				t.Errorf("%s shows %q:\n%s", name, secret, answer)
			}
		}
	}
	if !strings.Contains(answers[partResponse], "the theme has letters") {
		t.Errorf("an ordinary word is masked: %s", answers[partResponse])
	}
	if got, _ := call(t, session, "search", args{"text": "k3y-of-header"}); !strings.Contains(got, "/k3y-of-header") || strings.Contains(got, "api.example") {
		t.Errorf("search confirms the secret, or misses the other exchange:\n%s", got)
	}
}

func TestUnmaskWinsOverKnownSecrets(t *testing.T) {
	s := store.Session{
		Method: "GET", URL: "https://api.example/", Status: 200,
		RequestHeader:  http.Header{"X-Api-Key": {"k3y-of-header"}, "X-Auth-Token": {"k3y-of-header"}},
		ResponseHeader: http.Header{"Content-Type": {"application/json"}},
		ResponseBody:   []byte(`{"key_id":"k3y-of-header","text":"k3y-of-header"}`),
	}
	st := store.New(store.DefaultMaxBodyBytes)
	addSession(st, s)
	got, _ := call(t, connectTo(t, newTestServer(st, "x-api-key")), "get_request", args{"id": 1})
	if !strings.Contains(strings.ToLower(got), "x-api-key: k3y-of-header") || strings.Count(got, "k3y-of-header") != 1 {
		t.Errorf("only the unmasked header should be readable:\n%s", got)
	}

	s.RequestHeader.Del("X-Auth-Token") // so only the unmasked header has it
	st = store.New(store.DefaultMaxBodyBytes)
	addSession(st, s)
	got, _ = call(t, connectTo(t, newTestServer(st, "x-api-key")), "get_request", args{"id": 1})
	if strings.Contains(got, "[masked") {
		t.Errorf("the user wants to see this value:\n%s", got)
	}
}

// Finding the secrets takes time, so it happens once for each exchange.
func TestSecretsAreRemembered(t *testing.T) {
	st := store.New(store.DefaultMaxBodyBytes)
	addSession(st, repeating())
	session := connectTo(t, newTestServer(st))
	call(t, session, "list_requests", nil)
	s, _ := st.Get(1)
	if s.RequestSecrets.Size() == 0 {
		t.Fatal("nothing was kept")
	}
	call(t, session, "get_request", args{"id": 1})
	if again, _ := st.Get(1); again.RequestSecrets != s.RequestSecrets {
		t.Error("the secrets were searched again")
	}
}

// show returns every answer about an exchange, by the name of the tool.
func show(t *testing.T, s store.Session) map[string]string {
	t.Helper()
	st := store.New(store.DefaultMaxBodyBytes)
	st.Add(s)
	session := connectTo(t, newTestServer(st))
	path := filepath.Join(t.TempDir(), "masked.har")
	answers := map[string]string{}
	for name, arguments := range map[string]args{
		"list_requests": nil, "get_request": {"id": 1}, "get_body": {"id": 1, "part": partResponse},
		"search": {"text": "wrong key"},
	} {
		answers[name], _ = call(t, session, name, arguments)
	}
	call(t, session, "export_har", args{"path": path})
	if s.WebSocket != nil {
		answers["messages"], _ = call(t, session, "get_body", args{"id": 1, "part": partMessages})
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	answers["the HAR file"] = string(data)
	return answers
}

func TestNoPartOfASecretIsShown(t *testing.T) {
	const cut = "wrong key: SECRET-of-header-lo"
	answer := func(header, value, body string) store.Session {
		return store.Session{
			Method: "POST", URL: "http://a.example/", Status: 401, RequestHeader: http.Header{header: {value}},
			ResponseHeader: http.Header{"Content-Type": {"text/plain"}}, ResponseBody: []byte(body), ResponseSize: int64(len(body)),
		}
	}
	const tail = "SECRETwxyz9876"
	sessions := map[string]store.Session{}
	for _, key := range []string{
		"sk-abcdefghijklmnopqrstuv." + tail, "ghp_abcdefghijklmnopqrst+" + tail, "eyJhbGciOiJIUzI1.abc.def:" + tail, "p4ss?token=abc " + tail,
	} {
		sessions["a token and "+key] = answer("X-Api-Key", key, "wrong key: "+key+" sorry")
	}
	sessions["after a scheme"] = answer("X-Auth-Token", "Bearer "+tail, "wrong key: "+tail)
	sessions["of a proxy"] = answer("Proxy-Authorization", "MyScheme "+tail, "wrong key: "+tail)

	s := answer("X-Api-Key", "SECRET-of-header-long", cut)
	s.ResponseSize = 1000
	sessions["cut by a limit"] = s
	s = answer("X-Api-Key", "SECRET-of-header-long", cut)
	s.Error = "unexpected EOF"
	sessions["broken off"] = s
	s = answer("X-Api-Key", "SECRET-of-header-long", "")
	s.WebSocket = &store.WebSocket{Messages: []store.Message{{Data: []byte(cut), Size: 1000}}}
	sessions["in a message"] = s
	s = answer("X-Api-Key", "SECRET-of-header", "wrong key")
	s.ResponseHeader.Set("Content-Type", "text/SECRET-of-header; x=SECRET-of-header")
	sessions["in the type"] = s

	for name, s := range sessions {
		for tool, answer := range show(t, s) {
			if strings.Contains(strings.ToLower(answer), "secret") {
				t.Errorf("%s: %s shows a part:\n%s", name, tool, answer)
			}
		}
	}
	if s.ResponseHeader.Get("Content-Type") != "text/SECRET-of-header; x=SECRET-of-header" {
		t.Error("the captured header has changed")
	}
}

// The lists search every request for secrets, so one request must not stop them.
func TestListOfNestedTextsIsFast(t *testing.T) {
	st := store.New(store.DefaultMaxBodyBytes)
	for range 3 {
		addSession(st, store.Session{
			Method: "POST", URL: "http://a.example/", Status: 200, RequestHeader: http.Header{"Content-Type": {"text/plain"}},
			RequestBody: []byte(strings.Repeat("?a=", 100_000) + "%20"),
		})
	}
	session := connectTo(t, newTestServer(st))
	for _, tool := range []string{"list_requests", "changes_since"} {
		start := time.Now()
		call(t, session, tool, nil)
		if took := time.Since(start); took > 5*time.Second {
			t.Errorf("%s took %v", tool, took)
		}
	}
}

// An agent that gave up must not keep the processor busy.
func TestListsStop(t *testing.T) {
	st := store.New(store.DefaultMaxBodyBytes)
	addSession(st, repeating())
	tools := &tools{source: st, redactor: redact.New(nil)}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := tools.listRequests(ctx, listArgs{}); !errors.Is(err, context.Canceled) {
		t.Errorf("list_requests: %v", err)
	}
	if _, err := tools.changesSince(ctx, changesArgs{}); !errors.Is(err, context.Canceled) {
		t.Errorf("changes_since: %v", err)
	}
}
