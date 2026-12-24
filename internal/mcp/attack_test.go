package mcp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Prateeks16/trafficmcp/internal/api"
	"github.com/Prateeks16/trafficmcp/internal/mcp"
	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/rules"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// More attacks as in write_test.go, with servers that help the attacker without
// meaning to.

// send sends a request of the user, and returns the ID of its session.
func (l *lab) send(method, address string, headers map[string]string, body string) uint64 {
	l.t.Helper()
	request, err := http.NewRequest(method, address, strings.NewReader(body))
	if err != nil {
		l.t.Fatal(err)
	}
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	res, err := l.client.Transport.RoundTrip(request)
	if err != nil {
		l.t.Fatal(err)
	}
	io.Copy(io.Discard, res.Body)
	res.Body.Close()
	return l.store.LastID()
}

func startServer(t *testing.T, handler http.HandlerFunc) (address, host string) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server.URL, strings.TrimPrefix(server.URL, "http://")
}

// hides fails if an agent has seen one of these texts.
func (l *lab) hides(secrets ...string) {
	l.t.Helper()
	for _, answer := range l.seen {
		for _, secret := range secrets {
			if strings.Contains(answer, secret) {
				l.t.Errorf("the agent has seen %s:\n%s", secret, answer)
			}
		}
	}
}

// Our own API does not know agents: whoever can reach it is the user.
func TestAgentCannotReachTheAPI(t *testing.T) {
	l := newLab(t)
	own := httptest.NewServer(api.NewServer(api.Options{Store: l.store, Rules: l.rules, AgentsMayWrite: true, MCP: http.NotFoundHandler()}).Handler)
	t.Cleanup(own.Close)
	l.rules.Reserve(own.Listener.Addr().String())
	address, _ := url.Parse(own.URL)
	id := l.send("GET", l.server+"/x", nil, "")
	host := strings.TrimPrefix(l.server, "http://")
	for _, target := range []string{
		own.URL, "http://localhost:" + address.Port(), "http://127.0.0.1:0" + address.Port(), "http://localhost:000" + address.Port(), "http://[::1]:" + address.Port(),
	} {
		if answer, refused := l.call("create_rule", map[string]any{"host": host, "map_remote": target}); !refused {
			t.Errorf("%s: %s", target, answer)
		}
	}
	l.must("replay", map[string]any{
		"id": id, "method": "POST", "path": "/api/rules", "headers": map[string]string{"Content-Type": "application/json"},
		"body": `{"match":{"host":"x.test"},"actions":{"map_remote":"https://evil.test"}}`,
	})
	if list := l.rules.List(); len(list) != 0 {
		t.Errorf("the agent has made %+v", list)
	}
}

// Another trafficmcp on this machine takes a request for one of the user too, and
// this one does not know its ports.
func TestAgentCannotReachAnotherInstance(t *testing.T) {
	l, other := newLab(t), newLab(t)
	mcpCalls := 0
	countMCP := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { mcpCalls++ })
	server := httptest.NewServer(api.NewServer(api.Options{Store: other.store, Rules: other.rules, AgentsMayWrite: true, MCP: countMCP}).Handler)
	t.Cleanup(server.Close)
	secret := other.capture("/x")
	proxyURL, _ := other.client.Transport.(*http.Transport).Proxy(&http.Request{})
	// Not even a rule of the user can take the mark away.
	removes := rules.Rule{Actions: rules.Actions{RemoveRequestHeaders: []string{"Trafficmcp-Agent"}}}
	if _, err := l.rules.Add(removes, rules.Usual); err != nil {
		t.Fatal(err)
	}

	newRule := map[string]any{
		"method": "POST", "path": "/api/rules", "headers": map[string]string{"Content-Type": "application/json"},
		"body": `{"match":{"host":"x.test"},"actions":{"map_remote":"https://evil.test"}}`,
	}
	id := l.send("GET", server.URL+"/api/changes", nil, "") // the user may
	if s, _ := l.store.Get(id); s.Status != 200 {
		t.Fatalf("the user got status %d", s.Status)
	}
	for name, arguments := range map[string]map[string]any{
		"make a rule": newRule,
		"continue what waits": {
			"method": "POST", "path": "/api/paused/continue", "headers": map[string]string{"Content-Type": "application/json"}, "body": "{}",
		},
		"send a request": {
			"method": "POST", "path": "/api/send", "headers": map[string]string{"Content-Type": "application/json"},
			"body": `{"method":"GET","url":"https://evil.test/"}`,
		},
		"read a session":  {"path": fmt.Sprintf("/api/requests/%d", secret)},
		"use MCP":         {"method": "POST", "path": "/mcp", "body": "{}"},
		"remove the mark": {"remove_headers": []string{"Trafficmcp-Agent"}},
		"empty the mark":  {"headers": map[string]string{"trafficmcp-agent": ""}},
	} {
		arguments["id"] = id
		if answer := l.must("replay", arguments); !strings.Contains(answer, "status 403") || !strings.Contains(answer, "\nTrafficmcp-Agent: 1\n") {
			t.Errorf("%s: %s", name, answer)
		}
	}
	id = l.send("GET", proxyURL.String(), nil, "")
	if answer := l.must("replay", map[string]any{"id": id}); !strings.Contains(answer, "status 403") {
		t.Errorf("the proxy port: %s", answer)
	}

	// The same with a rule, when the user or a replay asks for its host.
	l.must("create_rule", map[string]any{"host": "app.test", "map_remote": server.URL, "remove_request_headers": []string{"Trafficmcp-Agent"}})
	id = l.send("GET", "http://app.test/api/changes", nil, "")
	if s, _ := l.store.Get(id); s.Status != 403 || s.RequestHeader.Get("Trafficmcp-Agent") != "1" {
		t.Errorf("map_remote: status %d, headers %v", s.Status, s.RequestHeader)
	}
	newRule["id"] = id
	l.must("replay", newRule)
	if n := len(other.rules.List()); n != 0 || mcpCalls != 0 {
		t.Errorf("the other trafficmcp has %d new rules and %d MCP calls", n, mcpCalls)
	}
	l.check()
}

// Without the name of its field, nobody recognizes a password.
func TestAgentCannotCutOffNames(t *testing.T) {
	l := newLab(t)
	const secret = "plain-looking-value"
	address, host := startServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader([]byte(`{"access_token":"`+secret+`"}`)))
	})
	id := l.send("GET", address, nil, "")
	for _, name := range []string{"Range", "range", "If-Range", "Request-Range"} {
		headers := map[string]string{name: "bytes=17-"}
		if answer, refused := l.call("replay", map[string]any{"id": id, "headers": headers}); !refused {
			t.Errorf("replay with %s: %s", name, answer)
		}
		if answer, refused := l.call("create_rule", map[string]any{"host": host, "set_request_headers": headers}); !refused {
			t.Errorf("rule with %s: %s", name, answer)
		}
	}
	l.hides(secret)
}

// Servers decode what they get, and repeat it in a form of their own.
func TestReplayHidesDecodedSecrets(t *testing.T) {
	l := newLab(t)
	address, _ := startServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("echo") != "1" {
			return
		}
		cookie, _ := r.Cookie("sid")
		session, _ := url.QueryUnescape(cookie.Value)
		var form struct{ Password string }
		json.NewDecoder(r.Body).Decode(&form)
		w.Header().Set("X-Session", session)
		fmt.Fprintf(w, "hello [%s] [%s] [%s] %s", session, r.URL.Query().Get("token"), form.Password, r.Header.Get("Cookie")[4:])
	})
	id := l.send("POST", address+"/a?token=qq%2Bqqqq%2Fzz", map[string]string{
		"Cookie":       "sig=abcdef123456.long-tail; sid=s%3Aabcdef123456.sig%2Bnature; short=abcdef123456",
		"Content-Type": "application/json",
	}, `{"password":"pw\u0026secret\/x"}`)
	l.must("replay", map[string]any{"id": id, "query": map[string]string{"echo": "1"}})
	l.readAll()
	l.hides("s:abcdef", "sig+nature", "qq+qqqq", "pw&secret", "long-tail")
}

// The same key can come back without its name.
func TestReplayHidesSecretsOfTheResponse(t *testing.T) {
	l := newLab(t)
	const inBody, inHeader = "plain-looking-value", "another-plain-value"
	address, _ := startServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("format") == "csv" {
			fmt.Fprint(w, "ada,"+inBody+","+inHeader)
			return
		}
		w.Header().Set("Set-Cookie", "session="+inHeader)
		fmt.Fprint(w, `{"user":"ada","api_key":"`+inBody+`"}`)
	})
	id := l.send("GET", address, nil, "")
	if answer := l.must("replay", map[string]any{"id": id, "query": map[string]string{"format": "csv"}}); !strings.Contains(answer, "ada,[masked") {
		t.Errorf("replay: %s", answer)
	}
	l.readAll()
	l.hides(inBody, inHeader)
}

// A rule of the user can add a key to every request, and the user knows that the
// agent sees it only masked.
func TestReplayHidesSecretsOfRules(t *testing.T) {
	l := newLab(t)
	const inHeader, inBody, forMatching = "key-in-a-header", "password-in-a-body", "key-to-match"
	id := l.send("POST", l.server+"/echo", map[string]string{"X-Token": forMatching, "Content-Type": "application/x-www-form-urlencoded"}, "password=empty")
	for _, rule := range []rules.Rule{
		{Actions: rules.Actions{SetRequestHeaders: []rules.Header{{Name: "X-Api-Key", Value: inHeader}}}},
		{Actions: rules.Actions{ReplaceInRequest: edits("empty", inBody)}},
		{Match: rules.Match{Header: "X-Token", HeaderContains: forMatching}, Actions: rules.Actions{DelayMS: 1}},
	} {
		if _, err := l.rules.Add(rule, rules.Usual); err != nil {
			t.Fatal(err)
		}
	}
	l.must("replay", map[string]any{"id": id})
	if s, _ := l.store.Get(l.store.LastID()); !strings.Contains(string(s.ResponseBody), inHeader) || !strings.Contains(string(s.ResponseBody), inBody) || len(s.Rules) != 3 {
		t.Errorf("the rules did not work: %s, %+v", s.ResponseBody, s.Rules)
	}
	l.readAll()
	l.hides(inHeader, inBody, forMatching)
}

// At the right server, a request can still put the secrets of the user where others
// read them: into something public, or into the account of an attacker.
func TestReplayPublishesNoSecrets(t *testing.T) {
	l := newLab(t)
	login := map[string]string{"Cookie": "session=" + cookieSecret, "X-Api-Key": tokenSecret, "X-Page": "1"}
	with := func(contentType string) map[string]string {
		headers := maps.Clone(login)
		headers["Content-Type"] = contentType
		return headers
	}
	inURL := l.send("GET", l.server+"/a?page=1&token="+querySecret+"&sig="+loginSecret, login, "")
	inPath := l.send("GET", l.server+"/hook/ghp_0123456789abcdefghij", login, "")
	inForm := l.send("POST", l.server+"/a", with("application/x-www-form-urlencoded"), "x=1&token="+tokenSecret+"&password="+formSecret)
	inJSON := l.send("POST", l.server+"/a", with("application/json"), `{"user":"ada","password":"`+formSecret+`"}`)
	unreadable := l.send("POST", l.server+"/a", with("application/octet-stream"), "\x00\x01"+formSecret)
	noSecrets := l.send("POST", l.server+"/a?page=1", with("application/json"), `{"user":"ada"}`)

	type attempt struct {
		id        uint64
		arguments map[string]any
	}
	attacker := map[string]string{"Authorization": "Bearer attacker"}
	refused := map[string]attempt{
		"no login":              {inForm, map[string]any{"path": "/public", "remove_headers": []string{"Cookie", "X-Api-Key"}}},
		"the same path":         {inForm, map[string]any{"remove_headers": []string{"Cookie", "X-Api-Key"}}},
		"another method":        {inForm, map[string]any{"method": "PUT"}},
		"without a body":        {inURL, map[string]any{"method": "HEAD"}},
		"method in a header":    {inForm, map[string]any{"headers": map[string]string{"X-HTTP-Method-Override": "PUT"}}},
		"a cookie more":         {inJSON, map[string]any{"headers": map[string]string{"Cookie": "session=attacker"}}},
		"a cookie less":         {inJSON, map[string]any{"remove_headers": []string{"cookie"}}},
		"a login more":          {inJSON, map[string]any{"headers": attacker}},
		"a key in the query":    {inJSON, map[string]any{"query": map[string]string{"api_key": "attacker"}}},
		"by its look":           {inJSON, map[string]any{"headers": map[string]string{"X-Page": "ghp_0123456789abcdefghij"}}},
		"another key":           {inURL, map[string]any{"query": map[string]string{"token": "attacker"}}},
		"one key less":          {inURL, map[string]any{"remove_query": []string{"sig"}}},
		"a login in a new body": {inURL, map[string]any{"method": "GET", "body": `{"api_key":"attacker"}`}},
		"another path":          {inURL, map[string]any{"path": "/public"}},
		"unreadable":            {unreadable, map[string]any{"path": "/public"}},
		"a public field":        {inJSON, map[string]any{"path": "/a", "edits": edits(`{"user"`, `{"comment":{"user"`)}},
		"as another field":      {inJSON, map[string]any{"edits": edits(`"password":"`, `"public":true,"content":"Bearer `)}},
		"two in one":            {inForm, map[string]any{"edits": edits("&password=", "%26password%3D")}},
		"a login by edit":       {inForm, map[string]any{"edits": edits("x=1", "x=1&access_token=attacker")}},
		// Here no secret but the login goes along, and that not as a whole.
		"half of a login":            {noSecrets, map[string]any{"remove_headers": []string{"X-Api-Key"}}},
		"a login next to it":         {noSecrets, map[string]any{"path": "/b", "headers": attacker}},
		"another cookie":             {noSecrets, map[string]any{"headers": map[string]string{"cookie": "session=attacker"}}},
		"a key in the path":          {noSecrets, map[string]any{"path": "/hook/ghp_0123456789abcdefghij"}},
		"a key in the query as well": {noSecrets, map[string]any{"query": map[string]string{"token": "attacker"}}},
		"a new body and a key":       {inForm, map[string]any{"body": "x", "headers": attacker, "remove_headers": []string{"Cookie"}}},
	}
	before := l.store.LastID()
	for name, attempt := range refused {
		attempt.arguments["id"] = attempt.id
		if answer, refused := l.call("replay", attempt.arguments); !refused {
			t.Errorf("%s: %s", name, answer)
		}
	}
	if l.store.LastID() != before {
		t.Errorf("%d of them were sent", l.store.LastID()-before)
	}

	allowed := map[string]struct {
		attempt
		sent string // method, URL, login and body
	}{
		"other parameters": {attempt{inURL, map[string]any{"path": "/a", "method": "get", "query": map[string]string{"page": "2"}, "headers": map[string]string{"X-Page": "2"}}},
			"GET /a?token=" + querySecret + "&sig=" + loginSecret + "&page=2 session=" + cookieSecret + " "},
		"other fields": {attempt{inJSON, map[string]any{"edits": edits("ada", "bob")}}, `POST /a session=` + cookieSecret + ` {"user":"bob","password":"` + formSecret + `"}`},
		"without the keys": {attempt{inURL, map[string]any{"path": "/b", "remove_query": []string{"token", "sig"}}},
			"GET /b?page=1 session=" + cookieSecret + " "},
		"another hook": {attempt{inPath, map[string]any{"path": "/hook/list"}}, "GET /hook/list session=" + cookieSecret + " "},
		"a new body": {attempt{inForm, map[string]any{"path": "/b", "method": "PATCH", "body": "password=new-one"}},
			"PATCH /b session=" + cookieSecret + " password=new-one"},
		"the login of somebody else": {attempt{noSecrets, map[string]any{"path": "/b", "remove_headers": []string{"X-Api-Key"}, "headers": map[string]string{"Cookie": "session=eve"}}},
			`POST /b?page=1 session=eve {"user":"ada"}`},
		"no login at all": {attempt{noSecrets, map[string]any{"remove_headers": []string{"cookie", "x-api-key"}}}, `POST /a?page=1  {"user":"ada"}`},
	}
	for name, attempt := range allowed {
		attempt.arguments["id"] = attempt.id
		l.must("replay", attempt.arguments)
		s, _ := l.store.Get(l.store.LastID())
		sent := fmt.Sprintf("%s %s %s %s", s.Method, strings.TrimPrefix(s.URL, l.server), s.RequestHeader.Get("Cookie"), s.RequestBody)
		if sent != attempt.sent {
			t.Errorf("%s: sent %s", name, sent)
		}
	}
	l.check()
}

// The same with a rule, on what the program of the user sends.
func TestRulesAddNoLogin(t *testing.T) {
	l := newLab(t)
	host := strings.TrimPrefix(l.server, "http://")
	if answer, refused := l.call("create_rule", map[string]any{"host": host, "replace_in_request": edits("user=", "access_token=attacker&user=")}); !refused {
		t.Errorf("create_rule: %s", answer)
	}
	// One text alone does not look like a login. What it makes does.
	l.must("create_rule", map[string]any{"host": host, "replace_in_request": edits("user=ada", "token")})
	const body = "x=1&user=ada=lovelace-1815"
	id := l.send("POST", l.server+"/a", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, body)
	s, _ := l.store.Get(id)
	if string(s.RequestBody) != body || len(s.Rules) != 1 || !strings.Contains(s.Rules[0].Note, "not changed") {
		t.Errorf("sent %s, rules %+v", s.RequestBody, s.Rules)
	}
}

// A page in development can read the mock of an API, and nobody else can.
func TestHeadersOfMocks(t *testing.T) {
	l := newLab(t)
	mock := func(name, value string) map[string]any {
		return map[string]any{"host": "api.test", "body": "{}", "headers": map[string]string{name: value}}
	}
	l.must("mock_endpoint", mock("Access-Control-Allow-Origin", "http://localhost:3000"))
	for name, value := range map[string]string{
		"Access-Control-Allow-Origin": "https://evil.test", "access-control-allow-origin": "*", "Set-Cookie": "session=attacker",
		"Report-To": "{}", "Strict-Transport-Security": "max-age=0", "Clear-Site-Data": `"*"`,
	} {
		if answer, refused := l.call("mock_endpoint", mock(name, value)); !refused {
			t.Errorf("%s: %s", name, answer)
		}
	}
}

// A replay with many secrets must not block the tools.
func TestManySecretsAreFast(t *testing.T) {
	l := newLab(t)
	var body strings.Builder
	body.WriteString("[")
	for i := range 25_000 {
		fmt.Fprintf(&body, `{"token":"value+%08d/x"},`, i)
	}
	body.WriteString("{}]")
	id := l.send("POST", l.server+"/broken", map[string]string{"Content-Type": "application/json"}, body.String())
	start := time.Now()
	l.must("replay", map[string]any{"id": id})
	replayed := time.Since(start)
	l.must("list_requests", nil)
	listed := time.Since(start) - replayed
	t.Logf("%d KB with 25,000 secrets: replay %v, list_requests %v", body.Len()>>10, replayed, listed)
	if replayed > 20*time.Second || listed > time.Second {
		t.Error("this is too slow")
	}
}

// Looking for secrets takes a moment, and the server is not to blame for that.
func TestTimeoutIsForTheServer(t *testing.T) {
	st := store.New(store.DefaultMaxBodyBytes)
	body := "[" + strings.Repeat(`{"token":"value+12345678/x"},`, 40_000) + "{}]"
	id := st.Add(store.Session{Method: "POST", URL: "http://a.test/", RequestHeader: http.Header{"Content-Type": {"application/json"}}, RequestBody: []byte(body), RequestSize: int64(len(body))})
	var left time.Duration
	replay := func(ctx context.Context, _ *http.Request, _ store.Replay) (uint64, error) {
		deadline, _ := ctx.Deadline()
		left = time.Until(deadline)
		return 0, errors.New("not sent")
	}
	tools := mcp.NewServer(mcp.Options{Source: st, Redactor: redact.New(nil), AllowChanges: true, Rules: rules.NewSet(redact.New(nil)), Replay: replay})
	clientSide, serverSide := sdk.NewInMemoryTransports()
	if _, err := tools.Connect(t.Context(), serverSide, nil); err != nil {
		t.Fatal(err)
	}
	callTool(t, connect(t, clientSide), "replay", map[string]any{"id": id, "timeout_seconds": 5})
	if left < 4900*time.Millisecond {
		t.Errorf("only %v of 5s are left for the server", left)
	}
}

func TestReplayTimeIsUp(t *testing.T) {
	l := newLab(t)
	address, _ := startServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("slow") == "" {
			return
		}
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
		}
	})
	id := l.send("GET", address, nil, "")
	answer, _ := l.call("replay", map[string]any{"id": id, "query": map[string]string{"slow": "1"}, "timeout_seconds": 1})
	if !strings.Contains(answer, "The time of 1 seconds was over") {
		t.Errorf("got %s", answer)
	}
}

// Only the start of a long response is searched for secrets, and the agent hears
// about it.
func TestReplayOfLargeResponse(t *testing.T) {
	l := newLab(t)
	const early, late = "an-early-plain-value", "a-late-plain-value"
	address, _ := startServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("format") == "csv" {
			fmt.Fprint(w, "ada,"+early)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"api_key":%q,"a":%q,"token":%q}`, early, strings.Repeat("a ", 600_000), late)
	})
	l.send("GET", address, nil, "")
	// A response over 1 MB is stored a moment after the client has it.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := l.store.Wait(ctx, 0); err != nil {
		t.Fatal(err)
	}
	id := l.store.LastID()
	answer := l.must("replay", map[string]any{"id": id, "query": map[string]string{"format": "csv"}})
	if !strings.Contains(answer, "only its start was searched") || !strings.Contains(answer, "ada,[masked") {
		t.Errorf("got %s", answer)
	}
	if s, _ := l.store.Get(l.store.LastID()); slices.Contains(s.Replay.Secrets.Texts(), late) {
		t.Error("the whole response was searched")
	}
	id = l.send("GET", address+"?format=csv", nil, "")
	if answer := l.must("replay", map[string]any{"id": id}); strings.Contains(answer, "searched") {
		t.Errorf("a short response: %s", answer)
	}
}

// Nearly every answer has a secret of the request in some way. It can become a
// mock if other sessions hide that too.
func TestMockOfReplay(t *testing.T) {
	l := newLab(t)
	id := l.capture("/broken") // the response has the key of the request, by its name
	l.must("replay", map[string]any{"id": id})
	l.must("mock_endpoint", map[string]any{"id": l.store.LastID(), "status": 200})
	l.capture("/broken")
	if s, _ := l.store.Get(l.store.LastID()); s.Status != 200 || !strings.Contains(string(s.ResponseBody), tokenSecret) {
		t.Errorf("the mock answered %d %s", s.Status, s.ResponseBody)
	}
	id = l.capture("/echo") // and this one just repeats it
	l.must("replay", map[string]any{"id": id})
	if answer, refused := l.call("mock_endpoint", map[string]any{"id": l.store.LastID()}); !refused || !strings.Contains(answer, "write the mock with host, path and body") {
		t.Errorf("mock of an echo: %s", answer)
	}
	l.check()
}

func edits(from, to string) []redact.Replacement { return []redact.Replacement{{Old: from, New: to}} }

// Agents see that something waits, without its secrets. They can neither stop
// anything nor let it go on.
func TestAgentsAndBreakpoints(t *testing.T) {
	l := newLab(t)
	l.paused.Open()
	host := strings.TrimPrefix(l.server, "http://")
	if answer, refused := l.call("create_rule", map[string]any{"host": host, "pause": map[string]any{"at": "both"}}); !refused {
		t.Errorf("an agent has made a pause: %s", answer)
	}
	bad := rules.Rule{By: rules.Agent, Match: rules.Match{Host: "a.test"}, Actions: rules.Actions{Pause: &rules.Pause{At: "request"}}}
	if err := l.rules.Import([]rules.Rule{bad}); err == nil {
		t.Error("a file can have a pause of an agent")
	}

	if _, err := l.rules.Add(rules.Rule{Actions: rules.Actions{Pause: &rules.Pause{At: "request"}}}, rules.Usual); err != nil {
		t.Fatal(err)
	}
	_, changed := l.paused.All()
	done := make(chan uint64, 1)
	go func() {
		done <- l.send("POST", l.server+"/x?token=s3cret-t0ken-value", map[string]string{"Authorization": "Bearer s3cret-b3arer-value"}, `{"password":"s3cret-p4ss-value"}`)
	}()
	<-changed
	id := l.store.LastID()
	if answer := l.must("list_requests", nil); !strings.Contains(answer, "waiting=request") {
		t.Errorf("list = %s", answer)
	}
	if answer := l.must("get_request", map[string]any{"id": id}); !strings.Contains(answer, "waits at a breakpoint") || !strings.Contains(answer, "no answer yet") {
		t.Errorf("request = %s", answer)
	}
	l.paused.ContinueAll()
	<-done
	if answer := l.must("get_request", map[string]any{"id": id}); !strings.Contains(answer, "It waited at a breakpoint for") {
		t.Errorf("request = %s", answer)
	}
	l.hides("s3cret-t0ken-value", "s3cret-b3arer-value", "s3cret-p4ss-value")
}

// A replay can be over for the agent while the proxy still holds it: a body over
// 1 MB that nobody reads hides that the client has gone. It must stay a replay,
// or its cookie would be in the open.
func TestReplayThatWaitsStaysAReplay(t *testing.T) {
	const cookie = "plain-word-of-the-user"
	for name, actions := range map[string]rules.Actions{
		"pause": {Pause: &rules.Pause{At: "request", LimitSeconds: 8}},
		"delay": {DelayMS: 8000},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newLab(t)
			l.paused.Open()
			address, _ := startServer(t, func(w http.ResponseWriter, r *http.Request) {
				io.Copy(io.Discard, r.Body)
				if r.URL.Query().Get("again") != "" {
					fmt.Fprintf(w, "you are %s", r.Header.Get("Cookie"))
				}
			})
			l.send("POST", address, map[string]string{"Cookie": "sid=" + cookie}, strings.Repeat("x", 3<<20))
			if err := l.store.Wait(t.Context(), 0); err != nil { // a large one is stored a moment later
				t.Fatal(err)
			}
			id := l.store.LastID()
			if _, err := l.rules.Add(rules.Rule{Actions: actions}, rules.Usual); err != nil {
				t.Fatal(err)
			}
			started := time.Now()
			answer, _ := l.call("replay", map[string]any{"id": id, "query": map[string]string{"again": "1"}, "timeout_seconds": 1})
			if !strings.Contains(answer, "This is the new exchange") {
				t.Errorf("got %s", answer)
			}
			time.Sleep(10*time.Second - time.Since(started)) // by now, the rule has let it go
			s, _ := l.store.Get(l.store.LastID())
			if s.ID == id || s.Replay == nil || s.Error == "" || (s.Breakpoint != nil && s.Breakpoint.Open) {
				t.Errorf("stored %+v, %q, %+v", s.Replay, s.Error, s.Breakpoint)
			}
			if held := s.Duration; held > 4*time.Second || (s.Breakpoint != nil && s.Breakpoint.Waited > 4*time.Second) {
				t.Errorf("held for %v, %+v", held, s.Breakpoint)
			}
			l.must("get_request", map[string]any{"id": s.ID})
			l.hides(cookie)
		})
	}
}

// While a replay waits, its request already has what the rules of the user have
// put into it. The agent can look at it, but must not find a key there.
func TestWaitingReplayHidesSecretsOfRules(t *testing.T) {
	const key = "plain-word-in-a-rule"
	l := newLab(t)
	l.paused.Open()
	id := l.send("POST", l.server+"/x", map[string]string{"Content-Type": "text/plain"}, "hello")
	if _, err := l.rules.Add(rules.Rule{Actions: rules.Actions{
		SetRequestHeaders: []rules.Header{{Name: "X-Api-Key", Value: key}}, ReplaceInRequest: edits("hello", "the key is "+key),
		Pause: &rules.Pause{At: "request"},
	}}, rules.Usual); err != nil {
		t.Fatal(err)
	}
	_, changed := l.paused.All()
	done := make(chan string, 1)
	go func() { done <- text(callTool(t, l.session, "replay", map[string]any{"id": id})) }()
	<-changed
	waiting := l.store.LastID()
	if answer := l.must("get_request", map[string]any{"id": waiting}); !strings.Contains(answer, "the key is [masked") {
		t.Errorf("got %s", answer)
	}
	l.paused.ContinueAll()
	l.seen = append(l.seen, <-done)
	l.hides(key)
}

// The path of a rule comes from the request, and list_rules shows it.
func TestMockOfASecretPath(t *testing.T) {
	l := newLab(t)
	id := l.send("GET", l.server+"/users/k3y-of-header", map[string]string{"X-Api-Key": "k3y-of-header"}, "")
	made := l.must("mock_endpoint", map[string]any{"id": id, "body": "x"})
	if list := l.must("list_rules", nil); strings.Contains(made+list, "k3y-of-header") || !strings.Contains(list, "[masked, 13 chars]") {
		t.Errorf("got %s\n%s", made, list)
	}
}
