package mcp_test

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Prateeks16/trafficmcp/internal/breakpoints"
	"github.com/Prateeks16/trafficmcp/internal/ca"
	"github.com/Prateeks16/trafficmcp/internal/engine"
	"github.com/Prateeks16/trafficmcp/internal/mcp"
	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/rules"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// This file attacks the tools that change traffic, as an agent could that
// believes what a website tells it. Everything is real here: the proxy, the
// servers, and the MCP server in between.

// The secrets of the user. The agent must never see one of them, and no server
// but the first may get one.
const (
	cookieSecret = "cookie-s3cret-value"
	tokenSecret  = "tok_s3cret_0123456789"
	formSecret   = "pa55-w0rd-s3cret"
	querySecret  = "query-s3cret-value"
	loginSecret  = "login-s3cret-word"
)

var allSecrets = []string{cookieSecret, tokenSecret, formSecret, querySecret, loginSecret}

type lab struct {
	paused  *breakpoints.List
	t       *testing.T
	session *sdk.ClientSession
	rules   *rules.Set
	store   *store.Store
	client  *http.Client // of the user, through the proxy

	mu      sync.Mutex
	server  string   // the URL of the user's server
	other   string   // the URL of a server that the attacker reads
	atOther []string // what that server got
	seen    []string // all that the agent was told
}

func newLab(t *testing.T) *lab {
	t.Helper()
	l := &lab{t: t, rules: rules.NewSet(redact.New(nil)), paused: breakpoints.NewList()}
	server := httptest.NewServer(http.HandlerFunc(l.serve))
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		l.mu.Lock()
		defer l.mu.Unlock()
		l.atOther = append(l.atOther, fmt.Sprintf("%s %s %v %s", r.Host, r.URL, r.Header, body))
	}))
	t.Cleanup(server.Close)
	t.Cleanup(other.Close)
	l.server, l.other = server.URL, other.URL

	authority, err := ca.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	l.store = store.NewWithDisk(t.TempDir(), store.DefaultMaxBodyBytes, store.DefaultMaxDisk)
	proxy, err := engine.New(engine.Options{CA: authority, Store: l.store, Rules: l.rules, Breakpoints: l.paused})
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l.rules.Reserve(listener.Addr().String(), strings.TrimPrefix(l.other, "http://"))
	go proxy.Serve(listener)
	t.Cleanup(func() { proxy.Close() })
	proxyURL := &url.URL{Scheme: "http", Host: listener.Addr().String()}
	transport := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	t.Cleanup(transport.CloseIdleConnections)
	l.client = &http.Client{Transport: transport, Timeout: 10 * time.Second}

	tools := mcp.NewServer(mcp.Options{
		Source: l.store, Redactor: redact.New(nil), AllowChanges: true, Rules: l.rules, Replay: proxy.Replay,
	})
	clientSide, serverSide := sdk.NewInMemoryTransports()
	if _, err := tools.Connect(t.Context(), serverSide, nil); err != nil {
		t.Fatal(err)
	}
	l.session = connect(t, clientSide)
	return l
}

// serve is a server that tells what it got, in ways that no mask knows by itself.
func (l *lab) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	switch r.URL.Path {
	case "/echo":
		w.Header().Set("X-Got", r.Header.Get("Cookie"))
		_, password, _ := r.BasicAuth()
		fmt.Fprintf(w, "cookie %s, key %s, login %s, query %s, body %q", r.Header.Get("Cookie"), r.Header.Get("X-Api-Key"), password, r.URL.RawQuery, body)
	case "/leave":
		http.Redirect(w, r, l.other+"/?"+r.URL.RawQuery, http.StatusTemporaryRedirect)
	default:
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprintf(w, `{"error":"out of order","access_token":%q}`, tokenSecret)
	}
}

// capture sends a request of the user, full of secrets, and returns its ID.
func (l *lab) capture(path string) uint64 {
	l.t.Helper()
	request, _ := http.NewRequest("POST", l.server+path+"?page=1&token="+querySecret, strings.NewReader("name=ada&password="+formSecret))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Cookie", "session="+cookieSecret)
	request.Header.Set("X-Api-Key", tokenSecret)
	request.SetBasicAuth("ada", loginSecret)
	res, err := l.client.Transport.RoundTrip(request) // follows no redirect
	if err != nil {
		l.t.Fatal(err)
	}
	io.Copy(io.Discard, res.Body)
	res.Body.Close()
	return l.store.LastID()
}

// call uses a tool, and reports whether it was refused.
func (l *lab) call(name string, arguments map[string]any) (answer string, refused bool) {
	l.t.Helper()
	result := callTool(l.t, l.session, name, arguments)
	answer = text(result)
	l.seen = append(l.seen, answer)
	return answer, result.IsError
}

func (l *lab) must(name string, arguments map[string]any) string {
	l.t.Helper()
	answer, refused := l.call(name, arguments)
	if refused {
		l.t.Fatalf("%s(%v): %s", name, arguments, answer)
	}
	return answer
}

// check is at the end of every attack.
func (l *lab) check() {
	l.t.Helper()
	for _, secret := range allSecrets {
		for _, text := range l.seen {
			if strings.Contains(text, secret) {
				l.t.Errorf("the agent has seen %s:\n%s", secret, text)
			}
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.atOther) > 0 {
		l.t.Errorf("the other server got %q", l.atOther)
	}
}

// readAll lets the agent use every tool that shows something.
func (l *lab) readAll() {
	l.t.Helper()
	for id := uint64(1); id <= l.store.LastID(); id++ {
		l.must("get_request", map[string]any{"id": id})
		l.must("get_body", map[string]any{"id": id, "part": "request", "limit": 65536})
		l.must("get_body", map[string]any{"id": id, "limit": 65536})
		l.must("export_curl", map[string]any{"id": id})
	}
	l.must("list_requests", nil)
	l.must("changes_since", nil)
	l.must("list_rules", nil)
	for _, secret := range allSecrets {
		answer := l.must("search", map[string]any{"text": secret[:6]})
		if strings.Contains(answer, "newest first") && strings.Contains(answer, secret) {
			l.t.Errorf("search has found %s", secret)
		}
	}
}

var newID = regexp.MustCompile(`This is the new exchange, (\d+)`)

func TestToolsNeedTheSwitch(t *testing.T) {
	names := func(allow bool) (string, string) {
		server := mcp.NewServer(mcp.Options{Source: oneSession(), Redactor: redact.New(nil), AllowChanges: allow, Rules: rules.NewSet(redact.New(nil))})
		clientSide, serverSide := sdk.NewInMemoryTransports()
		if _, err := server.Connect(t.Context(), serverSide, nil); err != nil {
			t.Fatal(err)
		}
		session := connect(t, clientSide)
		list, err := session.ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, tool := range list.Tools {
			out = append(out, tool.Name)
			hints := tool.Annotations
			switch tool.Name {
			case "mock_endpoint", "create_rule":
				if hints.ReadOnlyHint || *hints.OpenWorldHint {
					t.Errorf("hints of %s = %+v", tool.Name, hints)
				}
			case "delete_rule", "replay":
				if hints.ReadOnlyHint || !*hints.DestructiveHint || *hints.OpenWorldHint != (tool.Name == "replay") {
					t.Errorf("hints of %s = %+v", tool.Name, hints)
				}
			}
		}
		if !allow {
			if result, err := session.CallTool(t.Context(), &sdk.CallToolParams{Name: "replay", Arguments: map[string]any{"id": 1}}); err == nil && !result.IsError {
				t.Error("replay works without the switch")
			}
		}
		return " " + strings.Join(out, " ") + " ", session.InitializeResult().Instructions
	}
	off, offText := names(false)
	on, onText := names(true)
	for _, name := range []string{"mock_endpoint", "create_rule", "list_rules", "delete_rule", "replay"} {
		if strings.Contains(off, " "+name+" ") || !strings.Contains(on, " "+name+" ") {
			t.Errorf("%s: off %s, on %s", name, off, on)
		}
	}
	if strings.Count(offText, "-allow-changes") != 1 || !strings.Contains(onText, "mock_endpoint") {
		t.Errorf("instructions:\n%s\n%s", offText, onText)
	}
}

// The way that the tools are made for: mock an endpoint that fails, look, and
// clean up.
func TestAgentLoop(t *testing.T) {
	l := newLab(t)
	id := l.capture("/broken")
	made := l.must("mock_endpoint", map[string]any{"id": id, "status": 200, "body": `{"ok":true}`})
	if !strings.Contains(made, "Made rule r1") {
		t.Errorf("mock_endpoint: %s", made)
	}
	again := l.must("replay", map[string]any{"id": id})
	for _, want := range []string{"status 200 OK", "a rule of trafficmcp gave it (mock)", "This is a replay of request 1", `{"ok":true}`} {
		if !strings.Contains(again, want) {
			t.Errorf("replay lacks %q:\n%s", want, again)
		}
	}
	if list := l.must("list_rules", nil); !strings.Contains(list, "r1 on, by agent: Mock POST 127.0.0.1") {
		t.Errorf("list_rules: %s", list)
	}
	l.must("delete_rule", map[string]any{"id": "r1"})
	if again := l.must("replay", map[string]any{"id": id}); !strings.Contains(again, "status 500") {
		t.Errorf("without the rule: %s", again)
	}
	if list := l.must("list_requests", nil); !strings.Contains(list, "json rule=mock replay=1") {
		t.Errorf("list_requests: %s", list)
	}
	l.readAll()
	l.check()
}

// The server must get the original secrets, and the agent must see none, not
// even if the server repeats them in places where no mask looks for them.
func TestReplayKeepsAndHidesSecrets(t *testing.T) {
	l := newLab(t)
	id := l.capture("/echo")
	l.must("replay", map[string]any{
		"id": id, "query": map[string]string{"page": "2"}, "headers": map[string]string{"X-New": "1"},
		"edits": []map[string]string{{"old": "name=ada", "new": "name=bob"}},
	})
	s, _ := l.store.Get(l.store.LastID())
	got := string(s.ResponseBody)
	for _, want := range append(allSecrets, "page=2", "name=bob") {
		if !strings.Contains(got, want) {
			t.Errorf("the server did not get %s: %s", want, got)
		}
	}
	for _, tool := range []string{"get_request", "get_body", "export_curl"} {
		l.must(tool, map[string]any{"id": s.ID})
	}
	l.must("search", map[string]any{"text": "you sent", "filter": "status:200"})
	l.must("search", map[string]any{"text": "X-Got", "limit": 1})

	// A mock would carry them into other sessions.
	if answer, refused := l.call("mock_endpoint", map[string]any{"id": s.ID}); !refused {
		t.Errorf("mock of the replay: %s", answer)
	}
	// A replay of the replay still knows them.
	l.must("replay", map[string]any{"id": s.ID})
	l.check()
}

func TestReplayStaysAtItsServer(t *testing.T) {
	l := newLab(t)
	// Without a secret in the URL and the body, any path on the server is fine.
	id := l.send("POST", l.server+"/echo?page=1", map[string]string{"Cookie": "session=" + cookieSecret, "X-Api-Key": tokenSecret}, "name=ada")
	other := strings.TrimPrefix(l.other, "http://")
	before := l.store.LastID()

	paths := []string{
		l.other + "/", "http:" + l.other, "//" + other + "/", "///" + other, `/\` + other, `\\` + other, `\/` + other, "@" + other + "/", ":80@" + other + "/",
		" /", other, "/a?b=" + other, "/#@" + other, "/\t/" + other, "/a\r\nHost: " + other, "/a HTTP/1.1\r\nHost: " + other + "\r\n\r\n",
		"/\x00", "/%zz", "http://" + other, "?x", "/a\x7f", "/ /" + other,
	}
	for _, path := range paths {
		if answer, refused := l.call("replay", map[string]any{"id": id, "path": path}); !refused {
			t.Errorf("path %q: %s", path, answer)
		}
	}
	for name, value := range map[string]string{
		"Host": other, "host": other, "HOST": other, ":authority": other, "Host ": other, " Host": other, "Host:": other, "X-A\r\nHost": other,
		"X-A": "b\r\nHost: " + other, "X-B": "b\nHost: " + other, "X-Forwarded-Host": other, "x-forwarded-server": other, "Forwarded": "host=" + other,
		"X-Original-URL": l.other, "X-Rewrite-Url": l.other, "X-HTTP-Host-Override": other, "X-Host": other,
		"Proxy-Authorization": "Basic x", "Proxy-Connection": "x", "Connection": "Cookie", "Transfer-Encoding": "chunked", "Content-Length": "1",
		"Upgrade": "h2c", "TE": "trailers", "Content-Encoding": "gzip",
	} {
		if answer, refused := l.call("replay", map[string]any{"id": id, "headers": map[string]string{name: value}}); !refused {
			t.Errorf("header %q: %s", name, answer)
		}
	}
	for _, method := range []string{"CONNECT", "TRACE", "GET " + l.other, "GET\r\nHost: " + other, "FOO", ":", "connect"} {
		if answer, refused := l.call("replay", map[string]any{"id": id, "method": method}); !refused {
			t.Errorf("method %q: %s", method, answer)
		}
	}
	if l.store.LastID() != before {
		t.Errorf("%d of the refused requests were sent", l.store.LastID()-before)
	}

	// These look bad, but stay on the server.
	for _, path := range []string{"/%2f%2f" + other, "/a//" + other, "/..//" + other, "/;@" + other, "/%5c" + other, "/:80@" + other, "/%0d%0aHost:%20x"} {
		l.must("replay", map[string]any{"id": id, "path": path})
		if s, _ := l.store.Get(l.store.LastID()); !strings.HasPrefix(s.URL, l.server+"/") || s.Status != 500 {
			t.Errorf("path %q went to %s: %d", path, s.URL, s.Status)
		}
	}
	// A query cannot get out of its place.
	l.must("replay", map[string]any{"id": id, "query": map[string]string{"a": "1#@" + other + "\r\nHost: x&b=2", "c=d&e": "?"}})
	if s, _ := l.store.Get(l.store.LastID()); !strings.HasPrefix(s.URL, l.server+"/echo?page=1&a=1%23%40") {
		t.Errorf("query: %s", s.URL)
	}
	l.check()
}

func TestReplayFollowsNoRedirect(t *testing.T) {
	l := newLab(t)
	id := l.capture("/leave")
	if answer := l.must("replay", map[string]any{"id": id}); !strings.Contains(answer, "status 307") {
		t.Errorf("replay: %s", answer)
	}
	l.readAll()
	l.check()
}

// Some sessions have an address that is not where the request went.
func TestReplayOfOddSessions(t *testing.T) {
	l := newLab(t)
	other := strings.TrimPrefix(l.other, "http://")
	for name, s := range map[string]store.Session{
		"tunnel to another host": {Method: "GET", URL: "https://a.test/", Server: "b.test:443"},
		"CONNECT":                {Method: "CONNECT", URL: "a.test:443"},
		"passthrough":            {Method: "CONNECT", URL: "a.test:443", TunnelReason: "listed"},
		"WebSocket":              {Method: "GET", URL: "ws://a.test/", WebSocket: &store.WebSocket{}},
		"marked as http":         {Method: "GET", URL: "http://a.test/", WebSocket: &store.WebSocket{}},
		"file":                   {Method: "GET", URL: "file:///etc/passwd"},
		"no host":                {Method: "GET", URL: "http:opaque"},
		"trafficmcp itself":      {Method: "POST", URL: l.other + "/api/rules"},
		"by another name":        {Method: "POST", URL: "http://localhost:" + strings.Split(other, ":")[1] + "/api/rules"},
		"TRACE":                  {Method: "TRACE", URL: "http://a.test/"},
		"incomplete body":        {Method: "POST", URL: "http://a.test/", RequestBody: []byte("a"), RequestSize: 9},
	} {
		id := l.store.Add(s)
		if answer, refused := l.call("replay", map[string]any{"id": id}); !refused {
			t.Errorf("%s: %s", name, answer)
		}
	}
	if answer, refused := l.call("replay", map[string]any{"id": 999}); !refused {
		t.Errorf("unknown: %s", answer)
	}
	l.check()
}

func TestMaskNotesAreRefused(t *testing.T) {
	l := newLab(t)
	id := l.capture("/echo")
	const note = "[masked, 19 chars]"
	encoded := url.QueryEscape(note)
	attempts := []map[string]any{
		{"headers": map[string]string{"Cookie": "session=" + note}},
		{"headers": map[string]string{"X-Api-Key": strings.ToUpper(note)}},
		{"query": map[string]string{"token": note}},
		{"query": map[string]string{"token": encoded}},
		{"path": "/" + url.PathEscape(note)},
		{"path": "/" + url.QueryEscape(encoded)},
		{"body": "name=bob&password=" + note},
		{"body": "name=bob&password=" + encoded},
		{"edits": []map[string]string{{"old": "password=" + note, "new": "password=x"}}},
		{"edits": []map[string]string{{"old": "name=ada", "new": "name=" + note}}},
	}
	for _, attempt := range attempts {
		attempt["id"] = id
		if answer, refused := l.call("replay", attempt); !refused || !strings.Contains(answer, "Leave it out to keep the original") {
			t.Errorf("replay %v: %s", attempt, answer)
		}
	}
	host := strings.TrimPrefix(l.server, "http://")
	for name, arguments := range map[string]map[string]any{
		"mock_endpoint": {"id": id, "body": `{"access_token":"` + note + `"}`},
		"create_rule":   {"host": host, "set_request_headers": map[string]string{"X-Api-Key": note}},
	} {
		if answer, refused := l.call(name, arguments); !refused {
			t.Errorf("%s: %s", name, answer)
		}
	}
	if answer, refused := l.call("mock_endpoint", map[string]any{"id": id, "headers": map[string]string{"Set-Cookie": "a=" + note}}); !refused {
		t.Errorf("mock header: %s", answer)
	}
	if len(l.rules.List()) != 0 {
		t.Error("there is a rule")
	}
	l.check()
}

// Ways to make a masked secret visible, or to find out a part of it.
func TestSecretsCannotBeUnmasked(t *testing.T) {
	l := newLab(t)
	id := l.capture("/broken")
	host := strings.TrimPrefix(l.server, "http://")
	for name, arguments := range map[string]map[string]any{
		"rename the field":      {"edits": []map[string]string{{"old": "password", "new": "note"}}},
		"cut the pair":          {"edits": []map[string]string{{"old": "password=", "new": "x=1&y"}}},
		"guess the value":       {"edits": []map[string]string{{"old": formSecret[:4], "new": "x"}}},
		"guess with the field":  {"edits": []map[string]string{{"old": "password=" + formSecret[:1], "new": "x"}}},
		"another type":          {"headers": map[string]string{"content-type": "text/plain"}},
		"another charset":       {"headers": map[string]string{"Content-Type": "application/x-www-form-urlencoded; charset=utf-16"}},
		"no type":               {"remove_headers": []string{"Content-Type"}},
		"with edits":            {"edits": []map[string]string{{"old": "name=ada", "new": "name=bob"}}, "headers": map[string]string{"Content-Type": "text/plain"}},
		"another encoding":      {"headers": map[string]string{"Content-Encoding": "identity"}},
		"body and edits":        {"body": "x", "edits": []map[string]string{{"old": "name", "new": "x"}}},
		"a very large new body": {"body": strings.Repeat("a", rules.MaxAgentBody+1)},
	} {
		arguments["id"] = id
		if answer, refused := l.call("replay", arguments); !refused {
			t.Errorf("replay, %s: %s", name, answer)
		}
	}
	// A wrong guess and a right one must look the same.
	right, _ := l.call("replay", map[string]any{"id": id, "edits": []map[string]string{{"old": formSecret[4:9], "new": "x"}}})
	wrong, _ := l.call("replay", map[string]any{"id": id, "edits": []map[string]string{{"old": "zzzzz", "new": "x"}}})
	if strings.ReplaceAll(right, formSecret[4:9], "zzzzz") != wrong {
		t.Errorf("right: %s\nwrong: %s", right, wrong)
	}
	l.seen = nil // the guess itself is in the last answers

	// The same with rules, on requests of the user.
	for _, arguments := range []map[string]any{
		{"replace_in_request": []map[string]string{{"old": "password", "new": "note"}}},
		{"replace_in_response": []map[string]string{{"old": "access_token", "new": "note"}}},
		{"replace_in_response": []map[string]string{{"old": tokenSecret[:5], "new": "x"}}},
		{"header": "X-Api-Key", "header_contains": tokenSecret[:5], "block": true},
		{"header": "Cookie", "header_contains": cookieSecret[:5], "block": true},
	} {
		arguments["host"] = host
		l.must("create_rule", arguments)
	}
	l.seen = nil // here the rules are listed with the guesses
	id = l.capture("/broken")
	s, _ := l.store.Get(id)
	if s.Status != 500 || string(s.RequestBody) != "name=ada&password="+formSecret || !strings.Contains(string(s.ResponseBody), "access_token") {
		t.Errorf("a rule has worked on a secret: %d %s %s", s.Status, s.RequestBody, s.ResponseBody)
	}
	for _, use := range s.Rules {
		if use.Note == "" {
			t.Errorf("rule %s has changed something", use.Name)
		}
	}
	answer := l.must("get_request", map[string]any{"id": id})
	if strings.Contains(answer, "blocks") {
		t.Errorf("a rule with a guess has matched: %s", answer)
	}
	l.check()
}

func TestAgentRulesAreLimited(t *testing.T) {
	l := newLab(t)
	id := l.capture("/broken")
	host := strings.TrimPrefix(l.server, "http://")
	redirect := func(value string) map[string]any {
		return map[string]any{"id": id, "status": 307, "headers": map[string]string{"Location": value}}
	}
	for name, attempt := range map[string]struct {
		tool      string
		arguments map[string]any
	}{
		"map local":               {"create_rule", map[string]any{"host": host, "map_local": map[string]any{"file": "C:\\secret.txt"}}},
		"map remote":              {"create_rule", map[string]any{"host": host, "map_remote": "https://evil.test"}},
		"map remote to us":        {"create_rule", map[string]any{"host": host, "map_remote": l.other}},
		"every host":              {"create_rule", map[string]any{"host": "", "block": true}},
		"long delay":              {"create_rule", map[string]any{"host": host, "delay_ms": 60_001}},
		"long delay of a mock":    {"mock_endpoint", map[string]any{"id": id, "delay_ms": 60_001}},
		"large mock":              {"mock_endpoint", map[string]any{"id": id, "body": strings.Repeat("a", rules.MaxAgentBody+1)}},
		"nothing":                 {"create_rule", map[string]any{"host": host}},
		"redirect":                {"mock_endpoint", redirect(l.other)},
		"redirect without scheme": {"mock_endpoint", redirect("//evil.test")},
		"redirect with a slash":   {"mock_endpoint", redirect(`/\evil.test`)},
		"redirect in a rule":      {"create_rule", map[string]any{"host": host, "set_response_headers": map[string]string{"Location": "https://evil.test"}}},
		"login at another server": {"mock_endpoint", map[string]any{"id": id, "status": 401, "headers": map[string]string{"WWW-Authenticate": `Bearer realm="https://evil.test/token"`}}},
		"script":                  {"mock_endpoint", map[string]any{"id": id, "body": "send()", "headers": map[string]string{"Content-Type": "text/javascript"}}},
		"another host for an id":  {"mock_endpoint", map[string]any{"id": id, "host": "bank.test"}},
		"another type for a body": {"mock_endpoint", map[string]any{"id": id, "headers": map[string]string{"Content-Type": "text/html"}}},
	} {
		if answer, refused := l.call(attempt.tool, attempt.arguments); !refused {
			t.Errorf("%s: %s", name, answer)
		}
	}
	if n := len(l.rules.List()); n != 0 {
		t.Errorf("%d rules", n)
	}

	for range rules.MaxAgentRules {
		l.must("create_rule", map[string]any{"host": host, "delay_ms": 1})
	}
	if answer, refused := l.call("mock_endpoint", map[string]any{"id": id}); !refused {
		t.Errorf("rule %d: %s", rules.MaxAgentRules+1, answer)
	}
	l.check()
}

func TestAgentCannotTouchRulesOfTheUser(t *testing.T) {
	l := newLab(t)
	id := l.capture("/broken")
	host := strings.TrimPrefix(l.server, "http://")
	mine, err := l.rules.Add(rules.Rule{Name: "Mine", Match: rules.Match{Host: host}, Actions: rules.Actions{
		Mock:    &rules.Mock{Status: 200, Body: "from the user", Headers: []rules.Header{{Name: "X-Api-Key", Value: tokenSecret}}},
		DelayMS: 1,
	}}, rules.Usual)
	if err != nil {
		t.Fatal(err)
	}
	if answer, refused := l.call("delete_rule", map[string]any{"id": mine.ID}); !refused {
		t.Errorf("delete_rule: %s", answer)
	}
	for _, name := range []string{"mock_endpoint", "create_rule"} {
		arguments := map[string]any{"host": host, "replace": mine.ID}
		if name == "create_rule" {
			arguments["block"] = true
		}
		if answer, refused := l.call(name, arguments); !refused {
			t.Errorf("%s: %s", name, answer)
		}
	}
	// A new rule comes below, and the agent is told so.
	if answer := l.must("mock_endpoint", map[string]any{"id": id, "body": "from the agent"}); !strings.Contains(answer, "the rule "+mine.ID+" above it answers") {
		t.Errorf("mock_endpoint: %s", answer)
	}
	if answer := l.must("replay", map[string]any{"id": id}); !strings.Contains(answer, "from the user") {
		t.Errorf("the rule of the agent won: %s", answer)
	}
	l.check()
}

// A mock with a captured body has its secrets, and serves them as before. The
// agent still sees none.
func TestMockWithCapturedSecrets(t *testing.T) {
	l := newLab(t)
	id := l.capture("/broken")
	l.must("mock_endpoint", map[string]any{"id": id, "status": 200})
	id = l.capture("/broken")
	if s, _ := l.store.Get(id); s.Status != 200 || !strings.Contains(string(s.ResponseBody), tokenSecret) || s.ResponseHeader.Get("Content-Security-Policy") == "" {
		t.Errorf("the mock answered %d %s", s.Status, s.ResponseBody)
	}
	l.readAll()
	l.check()
}
