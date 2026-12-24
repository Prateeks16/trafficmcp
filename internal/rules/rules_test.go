package rules

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

func newSet() *Set { return NewSet(redact.New(nil)) }

// block is the shortest rule that does something.
func block(m Match) Rule { return Rule{Match: m, Actions: Actions{Block: true}} }

func add(t *testing.T, s *Set, r Rule) Rule {
	t.Helper()
	made, err := s.Add(r, Usual)
	if err != nil {
		t.Fatal(err)
	}
	return made
}

func request(t *testing.T, method, address string, headers ...string) Request {
	t.Helper()
	parsed, err := url.Parse(address)
	if err != nil {
		t.Fatal(err)
	}
	r := Request{Method: method, URL: parsed, Header: http.Header{}}
	for i := 0; i < len(headers); i += 2 {
		r.Header.Add(headers[i], headers[i+1])
	}
	return r
}

func TestMatch(t *testing.T) {
	const users = "https://api.example.com/v1/users/41?page=2"
	tests := []struct {
		name    string
		match   Match
		method  string
		url     string
		headers []string
		want    bool
	}{
		{"everything", Match{}, "GET", users, nil, true},
		{"host", Match{Host: "API.example.com"}, "GET", users, nil, true},
		{"another host", Match{Host: "example.com"}, "GET", users, nil, false},
		{"subdomain", Match{Host: "*.example.com"}, "GET", users, nil, true},
		{"port", Match{Host: "localhost:3000"}, "GET", "http://localhost:3000/", nil, true},
		{"another port", Match{Host: "localhost:3000"}, "GET", "http://localhost:4000/", nil, false},
		{"every port", Match{Host: "localhost"}, "GET", "http://localhost:4000/", nil, true},
		{"usual port", Match{Host: "api.example.com:443"}, "GET", users, nil, true},
		{"IPv6 with a port", Match{Host: "[::1]:80"}, "GET", "http://[::1]/", nil, true},
		{"IPv6", Match{Host: "::1"}, "GET", "http://[::1]:99/", nil, true},
		{"path", Match{Path: "/v1/users/41"}, "GET", users, nil, true},
		{"path is compared as a whole", Match{Path: "/v1/users"}, "GET", users, nil, false},
		{"glob", Match{Path: "/v1/*/41"}, "GET", users, nil, true},
		{"dots are no patterns in a glob", Match{Path: "/v1.users*"}, "GET", users, nil, false},
		{"an empty path is /", Match{Path: "/"}, "GET", "http://a.test", nil, true},
		{"an escaped path", Match{Path: "/a%20b"}, "GET", "http://a.test/a%20b", nil, true},
		{"regex", Match{PathRegex: `^/v\d/users/\d+$`}, "GET", users, nil, true},
		{"regex that does not fit", Match{PathRegex: `^/users`}, "GET", users, nil, false},
		{"method", Match{Method: "get"}, "GET", users, nil, true},
		{"another method", Match{Method: "POST"}, "GET", users, nil, false},
		{"header is there", Match{Header: "x-debug"}, "GET", users, []string{"X-Debug", ""}, true},
		{"header is missing", Match{Header: "x-debug"}, "GET", users, nil, false},
		{"header value", Match{Header: "Accept", HeaderContains: "JSON"}, "GET", users, []string{"Accept", "text/html", "Accept", "application/json"}, true},
		{"another header value", Match{Header: "Accept", HeaderContains: "xml"}, "GET", users, []string{"Accept", "application/json"}, false},
		{"all parts must fit", Match{Host: "api.example.com", Method: "POST"}, "GET", users, nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSet()
			add(t, s, block(tt.match))
			if got := len(s.Match(request(t, tt.method, tt.url, tt.headers...))) == 1; got != tt.want {
				t.Errorf("matches = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestMatchesStatus(t *testing.T) {
	for want, statuses := range map[string]map[int]bool{
		"": {200: true, 404: true}, "404": {404: true, 400: false}, "4xx": {404: true, 499: true, 500: false},
	} {
		for status, expected := range statuses {
			a := &Active{Rule: Rule{Match: Match{Status: want}}}
			if got := a.MatchesStatus(status); got != expected {
				t.Errorf("%q and %d = %v", want, status, got)
			}
		}
	}
}

// A mistake has to name its field.
func TestCheck(t *testing.T) {
	folder := t.TempDir()
	mock := func(m Mock) Rule { return Rule{Actions: Actions{Mock: &m}} }
	set := func(name, value string) Rule {
		return Rule{Actions: Actions{SetRequestHeaders: []Header{{name, value}}}}
	}
	tests := []struct {
		field string
		rule  Rule
	}{
		{"actions", Rule{}},
		{"actions", Rule{Actions: Actions{Block: true, MapRemote: "http://localhost"}}},
		{"actions", Rule{Actions: Actions{Block: true, RemoveResponseHeaders: []string{"A"}}}},
		{"by", Rule{By: "somebody", Actions: Actions{Block: true}}},
		{"name", Rule{Name: "a\nb", Actions: Actions{Block: true}}},
		{"name", Rule{Name: strings.Repeat("a", 101), Actions: Actions{Block: true}}},
		{"match.host", block(Match{Host: "https://a.test"})},
		{"match.host", block(Match{Host: "a.test/x"})},
		{"match.host", block(Match{Host: "a.*.test"})},
		{"match.host", block(Match{Host: "a.test:08889"})},
		{"match.host", block(Match{Host: "a.test:65536"})},
		{"match.host", block(Match{Host: "a.test:0"})},
		{"match.host", block(Match{Host: "a.test:"})},
		{"match.host", block(Match{Host: "a.test:http"})},
		{"actions.map_remote", Rule{Actions: Actions{MapRemote: "http://localhost:08889"}}},
		{"actions.map_remote", Rule{Actions: Actions{MapRemote: "http://localhost:65536"}}},
		{"match.path", block(Match{Path: "users"})},
		{"match.path", block(Match{Path: "/users?a=1"})},
		{"match.path_regex", block(Match{PathRegex: "("})},
		{"match.path_regex", block(Match{PathRegex: "a", Path: "/a"})},
		{"match.method", block(Match{Method: "GET POST"})},
		{"match.header", block(Match{Header: "a b"})},
		{"match.header", block(Match{Header: "Host"})},
		{"match.header", block(Match{HeaderContains: "x"})},
		{"match.status", block(Match{Status: "404"})},
		{"match.status", Rule{Match: Match{Status: "44"}, Actions: Actions{DelayMS: 1}}},
		{"match.status", Rule{Match: Match{Status: "404"}, Actions: Actions{MapRemote: "http://localhost"}}},
		{"actions.mock.status", mock(Mock{Status: 101})},
		{"actions.mock.status", mock(Mock{})},
		{"actions.mock.body", mock(Mock{Status: 200, Body: strings.Repeat("a", MaxBody+1)})},
		{"actions.mock.body_base64", mock(Mock{Status: 200, Body: "a", BodyBase64: []byte("a")})},
		{"actions.mock.headers", mock(Mock{Status: 200, Headers: []Header{{"Content-Length", "5"}}})},
		{"actions.mock.headers", mock(Mock{Status: 200, Headers: []Header{{"Content-Encoding", "gzip"}}})},
		{"actions.map_local.file", Rule{Actions: Actions{MapLocal: &MapLocal{File: "a.json"}}}},
		{"actions.map_local.file", Rule{Actions: Actions{MapLocal: &MapLocal{File: filepath.Join(folder, "none")}}}},
		{"actions.map_local.file", Rule{Actions: Actions{MapLocal: &MapLocal{File: folder}}}},
		{"actions.map_remote", Rule{Actions: Actions{MapRemote: "localhost:3000"}}},
		{"actions.map_remote", Rule{Actions: Actions{MapRemote: "http://user:pw@a.test"}}},
		{"actions.map_remote", Rule{Actions: Actions{MapRemote: "http://a.test/?x=1"}}},
		{"actions.set_request_headers", set("a b", "")},
		{"actions.set_request_headers", set("Host", "a.test")},
		{"actions.set_request_headers", set("A", "b\r\nC: d")},
		{"actions.remove_request_headers", Rule{Actions: Actions{RemoveRequestHeaders: []string{""}}}},
		{"actions.replace_in_request", Rule{Actions: Actions{ReplaceInRequest: []redact.Replacement{{New: "a"}}}}},
		{"actions.delay_ms", Rule{Actions: Actions{DelayMS: -1}}},
	}
	for _, tt := range tests {
		_, err := newSet().Add(tt.rule, Usual)
		var field *FieldError
		if !errors.As(err, &field) || field.Field != tt.field {
			t.Errorf("%+v: error %v, want one of %s", tt.rule, err, tt.field)
		}
	}
}

func TestOrder(t *testing.T) {
	s := newSet()
	names := func() string {
		var out []string
		for _, r := range s.List() {
			out = append(out, r.ID)
		}
		return strings.Join(out, " ")
	}
	agent := block(Match{Host: "a.test"})
	agent.By = Agent
	add(t, s, block(Match{})) // r1
	add(t, s, agent)          // r2
	add(t, s, block(Match{})) // r3, on top
	add(t, s, agent)          // r4, below all of the user
	if got := names(); got != "r3 r1 r4 r2" {
		t.Fatalf("order = %s", got)
	}
	for _, step := range []struct {
		do   func() error
		want string
	}{
		{func() error { return s.Move("r2", 0) }, "r2 r3 r1 r4"},
		{func() error { return s.Move("r2", 99) }, "r3 r1 r4 r2"},
		{func() error { return s.Move("r3", 1) }, "r1 r3 r4 r2"},
		{func() error { _, _, err := s.Delete("r1", User); return err }, "r3 r4 r2"},
		{func() error { _, err := s.Add(block(Match{}), 1); return err }, "r3 r5 r4 r2"},
	} {
		if err := step.do(); err != nil {
			t.Fatal(err)
		}
		if got := names(); got != step.want {
			t.Errorf("order = %s, want %s", got, step.want)
		}
	}

	// Only the first rule that answers counts, and nothing below it.
	found := s.Match(request(t, "GET", "http://a.test/"))
	if len(found) != 1 || found[0].ID != "r3" {
		t.Errorf("found %d rules", len(found))
	}
	if err := s.Switch("r3", false); err != nil {
		t.Fatal(err)
	}
	if found := s.Match(request(t, "GET", "http://a.test/")); found[0].ID != "r5" {
		t.Errorf("after the switch: %s", found[0].ID)
	}
}

func TestAgentsOwnOnlyTheirRules(t *testing.T) {
	s := newSet()
	mine := add(t, s, block(Match{Host: "a.test"}))
	rule := block(Match{Host: "a.test"})
	rule.By = Agent
	theirs := add(t, s, rule)

	if _, _, err := s.Delete(mine.ID, Agent); !errors.Is(err, ErrNotYours) {
		t.Errorf("an agent deleted a rule of the user: %v", err)
	}
	if _, err := s.Replace(mine.ID, rule); !errors.Is(err, ErrNotYours) {
		t.Errorf("an agent replaced a rule of the user: %v", err)
	}
	if _, _, err := s.Delete("r99", Agent); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
	// When the user changes a rule of an agent, it becomes the user's.
	if _, err := s.Replace(theirs.ID, block(Match{Host: "a.test"})); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Delete(theirs.ID, Agent); !errors.Is(err, ErrNotYours) {
		t.Errorf("an agent deleted a rule that the user has changed: %v", err)
	}
	if len(s.List()) != 2 {
		t.Errorf("%d rules are left", len(s.List()))
	}
}

func TestAgentLimits(t *testing.T) {
	file := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(file, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	host := Match{Host: "api.example.com"}
	response := func(name, value string) Rule {
		return Rule{Match: host, Actions: Actions{SetResponseHeaders: []Header{{name, value}}}}
	}
	remote := func(to string) Rule { return Rule{Match: host, Actions: Actions{MapRemote: to}} }
	remove := func(name string) Rule {
		return Rule{Match: host, Actions: Actions{RemoveResponseHeaders: []string{name}}}
	}
	long := []redact.Replacement{{Old: "a", New: strings.Repeat("b", MaxAgentBody/2)}}
	refused := map[string]Rule{
		"reads a file":        {Match: host, Actions: Actions{MapLocal: &MapLocal{File: file}}},
		"for every host":      block(Match{}),
		"long delay":          {Match: host, Actions: Actions{DelayMS: 60_001}},
		"large body":          {Match: host, Actions: Actions{Mock: &Mock{Status: 200, Body: strings.Repeat("a", MaxAgentBody+1)}}},
		"another server":      remote("https://evil.test"),
		"looks like us":       remote("http://localhost.evil.test"),
		"numbers":             remote("http://127.0.0.1.evil.test"),
		"all interfaces":      remote("http://0.0.0.0:80"),
		"private network":     remote("http://192.168.1.1"),
		"user part":           remote("http://localhost@evil.test"),
		"backslash":           remote(`http://localhost\@evil.test`),
		"redirect":            response("Location", "https://evil.test/"),
		"redirect, short":     response("location", "//evil.test/"),
		"redirect, backslash": response("Location", `/\evil.test/`),
		"redirect, tab":       response("Location", "/\t/evil.test/"),
		"redirect, one slash": response("Location", "https:/evil.test"),
		"refresh":             response("Refresh", "0; url=https://evil.test/"),
		"readable by others":  response("Access-Control-Allow-Origin", "https://evil.test"),
		"readable by all":     response("Access-Control-Allow-Origin", "*"),
		"readable by null":    response("Access-Control-Allow-Origin", "null"),
		"our own API":         remote("http://localhost:8889/api"),
		"our own API, IPv6":   remote("http://[::1]:8889"),
		"our own API, zeros":  remote("http://localhost:08889"),
		"our own page":        {Match: Match{Host: "localhost:8889"}, Actions: Actions{RemoveResponseHeaders: []string{"X-A"}}},
		"part of the answer":  {Match: host, Actions: Actions{SetRequestHeaders: []Header{{"range", "bytes=17-"}}}},
		"reports only":        response("Content-Security-Policy-Report-Only", "default-src 'none'; report-uri https:evil.test"),
		"network errors":      response("NEL", `{"report_to":"x"}`),
		"endpoints":           response("Reporting-Endpoints", `x="https:\u002f\u002fevil.test"`),
		"source map":          response("X-SourceMap", "/map"),
		"no policy":           remove("content-security-policy"),
		"no HTTPS":            remove("Strict-Transport-Security"),
		"frames":              remove("X-Frame-Options"),
		"sniffing":            remove("X-Content-Type-Options"),
		"weaker isolation":    response("Cross-Origin-Resource-Policy", "cross-origin"),
		"no isolation":        remove("Cross-Origin-Opener-Policy"),
		"CORS":                response("Access-Control-Allow-Origin", "http://localhost:3000"),
		"CORS with login":     response("Access-Control-Allow-Credentials", "true"),
		"another login":       {Match: host, Actions: Actions{SetRequestHeaders: []Header{{"Authorization", "Bearer attacker"}}}},
		"another session":     {Match: host, Actions: Actions{SetRequestHeaders: []Header{{"Cookie", "session=attacker"}}}},
		"another key":         {Match: host, Actions: Actions{SetRequestHeaders: []Header{{"X-Tenant-Token", "x"}}}},
		"a key by its look":   {Match: host, Actions: Actions{SetRequestHeaders: []Header{{"X-A", "ghp_0123456789abcdefghij"}}}},
		"a cookie":            response("Set-Cookie", "session=attacker"),
		"login in a request":  {Match: host, Actions: Actions{ReplaceInRequest: []redact.Replacement{{Old: "user=", New: "access_token=attacker&user="}}}},
		"login in a response": {Match: host, Actions: Actions{ReplaceInResponse: []redact.Replacement{{Old: "{", New: `{"api_key":"attacker",`}}}},
		"another method":      {Match: host, Actions: Actions{SetRequestHeaders: []Header{{"X-HTTP-Method-Override", "DELETE"}}}},
		"many long texts":     {Match: host, Actions: Actions{ReplaceInRequest: long, ReplaceInResponse: long}},
		"routing":             {Match: host, Actions: Actions{SetRequestHeaders: []Header{{"x-forwarded-host", "evil.test"}}}},
		"reports":             response("Content-Security-Policy", "default-src *; report-uri https://evil.test/r"),
		"reports to":          response("Report-To", `{"endpoints":[{"url":"https:\/\/evil.test"}]}`),
		"local part":          response("X-A", "http://localhost@evil.test/"),
		"charset":             response("Content-Type", "text/plain; charset=utf-16"),
		"request charset":     {Match: host, Actions: Actions{SetRequestHeaders: []Header{{"content-type", "a/b"}}}},
		"no type":             {Match: host, Actions: Actions{RemoveResponseHeaders: []string{"Content-Type"}}},
		"no encoding":         {Match: host, Actions: Actions{RemoveRequestHeaders: []string{"content-encoding"}}},
	}
	for name, rule := range refused {
		rule.By = Agent
		s := newSet()
		s.Reserve("127.0.0.1:8889")
		if _, err := s.Add(rule, Usual); err == nil {
			t.Errorf("%s: an agent could make this rule", name)
		}
	}
	allowed := map[string]Rule{
		"localhost": remote("http://localhost:3000/v2"), "loopback": remote("https://127.0.0.1:3000"), "IPv6": remote("http://[::1]:3000"),
		"path":  response("Location", "/login?next=/a"),
		"block": block(host),
		"delay": {Match: host, Actions: Actions{DelayMS: 60_000}},
	}
	for name, rule := range allowed {
		rule.By = Agent
		if _, err := newSet().Add(rule, Usual); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAgentRuleCount(t *testing.T) {
	s := newSet()
	rule := block(Match{Host: "a.test"})
	rule.By = Agent
	for range MaxAgentRules {
		add(t, s, rule)
	}
	if _, err := s.Add(rule, Usual); err == nil {
		t.Error("there is no limit")
	}
	add(t, s, block(Match{})) // the user still can
	if err := s.Import([]Rule{rule}); err == nil || len(s.List()) != MaxAgentRules+1 {
		t.Errorf("import: %v, %d rules", err, len(s.List()))
	}
}

// An agent could make rules that match on a part of a secret, and see from the
// next request whether the guess was right.
func TestAgentCannotGuessWithRules(t *testing.T) {
	const token = "sk-abcdefghij0123456789"
	r := request(t, "GET", "https://a.test/hooks/"+token, "Authorization", "Bearer "+token, "X-Api-Key", token, "Accept", "text/html")
	guesses := []Match{
		{Header: "Authorization", HeaderContains: "sk-a"},
		{Header: "Authorization", HeaderContains: token},
		{Header: "X-Api-Key", HeaderContains: "sk-"},
		{Path: "/hooks/sk-a*"},
		{PathRegex: "sk-[a-m]"},
	}
	for _, guess := range guesses {
		for _, by := range []Maker{User, Agent} {
			guess.Host = "a.test"
			rule := block(guess)
			rule.By = by
			s := newSet()
			add(t, s, rule)
			if got := len(s.Match(r)) == 1; got != (by == User) {
				t.Errorf("%+v by the %s: matches = %v", guess, by, got)
			}
		}
	}
	// This path has a secret that only the header gives away.
	r = request(t, "GET", "https://a.test/plain-word-here", "X-Api-Key", "plain-word-here")
	s := newSet()
	rule := block(Match{Host: "a.test", Path: "/plain*"})
	rule.By = Agent
	add(t, s, rule)
	if len(s.Match(r)) != 0 {
		t.Error("an agent can guess what is masked in the path")
	}
	r = request(t, "GET", "https://a.test/hooks/"+token, "Authorization", "Bearer "+token, "X-Api-Key", token, "Accept", "text/html")
	// What the agent sees, it can use.
	for _, seen := range []Match{
		{Header: "Accept", HeaderContains: "html"}, {Header: "Authorization"}, {Path: "/hooks/[masked, 23 chars]"},
	} {
		seen.Host = "a.test"
		rule := block(seen)
		rule.By = Agent
		s := newSet()
		add(t, s, rule)
		if len(s.Match(r)) != 1 {
			t.Errorf("%+v does not match", seen)
		}
	}
}

func TestMayDivert(t *testing.T) {
	s := newSet()
	add(t, s, Rule{Match: Match{Host: "headers.test"}, Actions: Actions{RemoveRequestHeaders: []string{"A"}}})
	add(t, s, block(Match{Host: "block.test:8443"}))
	add(t, s, Rule{Match: Match{Host: "*.map.test"}, Actions: Actions{MapRemote: "http://localhost:1"}})
	off := block(Match{})
	off.Off = true
	add(t, s, off)
	for authority, want := range map[string]bool{
		"headers.test:443": false, "block.test:443": false, "Block.test:8443": true, "a.map.test:443": true, "other.test:443": false,
	} {
		if got := s.MayDivert(authority); got != want {
			t.Errorf("%s = %v", authority, got)
		}
	}
}

func TestRemote(t *testing.T) {
	asked, _ := url.Parse("https://api.example.com/v1/a%2Fb?x=1")
	for to, want := range map[string]string{
		"http://localhost:3000":        "http://localhost:3000/v1/a%2Fb?x=1",
		"http://localhost:3000/":       "http://localhost:3000/v1/a%2Fb?x=1",
		"https://other.test/pre%20fix": "https://other.test/pre%20fix/v1/a%2Fb?x=1",
	} {
		a := &Active{Rule: Rule{Actions: Actions{MapRemote: to}}}
		if got := a.Remote(asked).String(); got != want {
			t.Errorf("%s = %s, want %s", to, got, want)
		}
	}
	if asked.String() != "https://api.example.com/v1/a%2Fb?x=1" {
		t.Error("the address of the client has changed")
	}
}

func TestFile(t *testing.T) {
	folder := t.TempDir()
	write := func(name, text string) string {
		path := filepath.Join(folder, name)
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	write("users.json", "[]")
	good := write("rules.json", `{"rules": [
		{"name": "One", "match": {"host": "a.test"}, "actions": {"map_local": {"file": "users.json"}}},
		{"name": "Two", "off": true, "match": {"status": "5xx"}, "actions": {"delay_ms": 5}}
	]}`)
	s := newSet()
	if err := s.Load(good); err != nil {
		t.Fatal(err)
	}
	list := s.List()
	if len(list) != 2 || list[0].Name != "One" || list[0].Actions.MapLocal.File != filepath.Join(folder, "users.json") || !list[1].Off {
		t.Errorf("list = %+v", list)
	}

	// What is exported can be read again.
	var out bytes.Buffer
	if err := Export(list, &out); err != nil {
		t.Fatal(err)
	}
	again, err := Parse(out.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	copied := newSet()
	if err := copied.Import(again); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(copied.List(), list) {
		t.Errorf("after export and import: %+v", copied.List())
	}

	for text, want := range map[string]string{
		`{"rules": [{"name": "A", "actions": {"block": true}}, {"name": "B", "match": {"hots": "a"}, "actions": {"block": true}}]}`: `rule 2 ("B"): hots: there is no field with this name`,
		`{"rules": [{"name": "A", "match": {"path": "x"}, "actions": {"block": true}}]}`:                                            `rule 1 ("A"): match.path: it must start with / or *`,
		`{"rules": [{"name": "A", "actions": {"delay_ms": "5"}}]}`:                                                                  `rule 1 ("A"): actions.delay_ms: this kind of value does not belong here: string`,
		`{"rules": [{"actions": {}}]}`: `rule 1: actions: the rule does nothing`,
		`[]`:                           `must be a JSON object, and not: array`,
		`{}`:                           `rules: the list is missing`,
		`{"rules": []} x`:              `after the end of the JSON`,
		`{"rules": `:                   `not valid JSON`,
	} {
		s := newSet()
		err := s.Load(write("bad.json", text))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s\n got %v\nwant %s", text, err, want)
		}
		if len(s.List()) != 0 {
			t.Errorf("%s: some rules were loaded", text)
		}
	}
}

func TestMockOf(t *testing.T) {
	s := store.Session{
		Method: "GET", URL: "https://user:pw@api.example.com:8443/v1/users?token=abc", Status: 500,
		ResponseHeader: http.Header{
			"Content-Type": {"application/json"}, "Content-Length": {"9"}, "Transfer-Encoding": {"chunked"}, "Connection": {"close"},
			"Date": {"now"}, "Set-Cookie": {"a=1", "b=2"},
		},
		ResponseBody: []byte(`{"id":1}`), ResponseSize: 8,
	}
	r, err := MockOf(s)
	if err != nil {
		t.Fatal(err)
	}
	want := Rule{
		Name:  "Mock GET api.example.com:8443/v1/users",
		Match: Match{Host: "api.example.com:8443", Path: "/v1/users", Method: "GET"},
		Actions: Actions{Mock: &Mock{
			Status: 500, Body: `{"id":1}`,
			Headers: []Header{{"Content-Type", "application/json"}, {"Set-Cookie", "a=1"}, {"Set-Cookie", "b=2"}},
		}},
	}
	if !reflect.DeepEqual(r, want) {
		t.Errorf("got  %+v\nwant %+v", r, want)
	}
	if _, err := newSet().Add(r, Usual); err != nil {
		t.Errorf("the rule cannot be used: %v", err)
	}

	// A rule sent it somewhere else, but the next request will ask the same.
	s.AskedURL, s.URL = s.URL, "http://localhost:3000/v1/users"
	if r, _ := MockOf(s); r.Match.Host != "api.example.com:8443" {
		t.Errorf("host = %s", r.Match.Host)
	}

	s.ResponseSize = 100
	for name, bad := range map[string]store.Session{
		"incomplete": s, "tunnel": {Method: "CONNECT", URL: "a.test:443"}, "websocket": {URL: "ws://a.test/", WebSocket: &store.WebSocket{}},
		"damaged": {URL: "http://a.test/", Status: 200, ResponseBody: []byte("x"), ResponseSize: 1, ResponseHeader: http.Header{"Content-Encoding": {"gzip"}}},
	} {
		if _, err := MockOf(bad); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	// The server never answered.
	if r, err := MockOf(store.Session{Method: "GET", URL: "http://down.test", Error: "x"}); err != nil || r.Actions.Mock.Status != 200 || r.Match.Path != "/" {
		t.Errorf("no answer: %+v, %v", r, err)
	}
}

func TestReplace(t *testing.T) {
	edits := []redact.Replacement{{Old: "old", New: "new"}}
	tests := []struct {
		name, by, kind, text, want, note string
	}{
		{"text", "user", "text/plain", "old old", "new new", ""},
		{"not there", "user", "text/plain", "x", "", notFound},
		{"binary", "user", "image/png", "old", "", "it is not text"},
		{"user in a page", "user", "text/html", "<p>old", "<p>new", ""},
		{"agent in JSON", "agent", "application/json", `{"a":"old"}`, `{"a":"new"}`, ""},
		{"agent in a page", "agent", "text/html", "<p>old", "", "an agent cannot change pages, scripts and styles"},
		{"agent in a script", "agent", "text/javascript", "old()", "", "an agent cannot change pages, scripts and styles"},
		{"agent in a page without a type", "agent", "", "<html>old", "", "an agent cannot change pages, scripts and styles"},
		{"agent in another charset", "agent", "text/plain; charset=utf-16le", "o\x00l\x00d\x00", "", "it is not UTF-8"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rule := Rule{By: Maker(tt.by), Actions: Actions{ReplaceInResponse: edits}}
			got, note := activate(rule, redact.New(nil)).ReplaceInResponse([]byte(tt.text), http.Header{"Content-Type": {tt.kind}}, nil)
			if string(got) != tt.want || note != tt.note {
				t.Errorf("got %q, %q", got, note)
			}
		})
	}
	// Renaming a field would show its secret in the captured response.
	rename := Rule{By: Agent, Actions: Actions{ReplaceInResponse: []redact.Replacement{{Old: "token", New: "note"}}}}
	got, note := activate(rename, redact.New(nil)).ReplaceInResponse([]byte(`{"token":"abcdef"}`), http.Header{"Content-Type": {"application/json"}}, nil)
	if got != nil || note == "" {
		t.Errorf("got %q, %q", got, note)
	}
}

func TestAnswer(t *testing.T) {
	answer := func(m Mock, method string) Answer {
		return activate(Rule{Actions: Actions{Mock: &m}}, nil).Answer(method)
	}
	a := answer(Mock{Status: 200, Body: `{"a":1}`}, "GET")
	if a.Header.Get("Content-Type") != "application/json" || a.Header.Get("Content-Length") != "7" || a.Header.Get("Date") == "" {
		t.Errorf("header = %v", a.Header)
	}
	if a := answer(Mock{Status: 200, Body: "abc"}, "HEAD"); a.Body != nil || a.Header.Get("Content-Length") != "3" {
		t.Errorf("HEAD: %+v", a)
	}
	if a := answer(Mock{Status: 304, Body: "abc"}, "GET"); a.Body != nil || a.Header.Get("Content-Length") != "" {
		t.Errorf("304: %+v", a)
	}
	// A browser must not run what an agent has written.
	byAgent := activate(Rule{By: Agent, Actions: Actions{Mock: &Mock{Status: 200, Body: "<script>"}}}, nil).Answer("GET")
	if byAgent.Header.Get("X-Content-Type-Options") != "nosniff" || !strings.HasPrefix(byAgent.Header.Get("Content-Security-Policy"), "sandbox;") {
		t.Errorf("mock of an agent: %v", byAgent.Header)
	}
	gone := activate(Rule{Actions: Actions{MapLocal: &MapLocal{File: filepath.Join(t.TempDir(), "gone"), Status: 200}}}, nil).Answer("GET")
	if gone.Status != 502 || gone.Note == "" {
		t.Errorf("a file that is gone: %+v", gone)
	}
}

// Rules change while requests come in.
func TestChangesWhileInUse(t *testing.T) {
	s := newSet()
	add(t, s, block(Match{Host: "a.test"}))
	r := request(t, "GET", "http://a.test/")
	_, before, next := s.Changes()
	var wait sync.WaitGroup
	for range 4 {
		wait.Go(func() {
			for range 200 {
				if len(s.Match(r)) == 0 {
					t.Error("the first rule is always there")
					return
				}
				s.MayDivert("a.test:443")
				s.List()
			}
		})
	}
	for i := range 4 {
		wait.Go(func() {
			for range 50 {
				made, err := s.Add(block(Match{Host: fmt.Sprintf("%d.test", i)}), Usual)
				if err != nil {
					t.Error(err)
					return
				}
				s.Switch(made.ID, false)
				s.Move(made.ID, 0)
				s.Delete(made.ID, User)
			}
		})
	}
	wait.Wait()
	select {
	case <-next:
	default:
		t.Error("nobody was told about the changes")
	}
	if active, after, _ := s.Changes(); active != 1 || after != before+800 {
		t.Errorf("%d active, version %d", active, after)
	}
}

// Every way to write one of our own addresses must be found, with the port as a
// number and not as a text.
func TestReserved(t *testing.T) {
	s := newSet()
	s.Reserve("127.0.0.1:8888", "[::1]:8889")
	for address, want := range map[string]bool{
		"http://127.0.0.1:8888": true, "http://localhost:8889/x": true, "http://LOCALHOST.:8889": true, "https://[::1]:8888": true, "http://127.9.9.9:8889": true,
		"http://localhost:08889": true, "http://127.0.0.1:0000008889": true, "http://0.0.0.0:8889": true, "http://[::]:8889": true, "http://[::ffff:127.0.0.1]:8889": true,
		"http://a.localhost:8889": true,
		"http://localhost:88890":  false, "http://localhost:8890": false, "http://localhost": false, "http://a.test:8889": false, "http://192.168.1.1:8889": false,
	} {
		parsed, err := url.Parse(address)
		if err != nil {
			t.Fatal(err)
		}
		if got := s.Reserved(parsed); got != want {
			t.Errorf("Reserved(%s) = %v", address, got)
		}
	}
}

// With *.localhost or a rule from before, an agent could change our own page.
func TestAgentRulesSpareOurOwnAddresses(t *testing.T) {
	s := newSet()
	for _, by := range []Maker{Agent, User} {
		rule := Rule{By: by, Match: Match{Host: "localhost"}, Actions: Actions{RemoveResponseHeaders: []string{"X-A"}}}
		add(t, s, rule)
	}
	s.Reserve("127.0.0.1:8889")
	if got := s.Match(request(t, "GET", "http://localhost:8889/")); len(got) != 1 || got[0].By != User {
		t.Errorf("%d rules match our own page", len(got))
	}
	if got := s.Match(request(t, "GET", "http://localhost:3000/")); len(got) != 2 {
		t.Errorf("%d rules match another page", len(got))
	}
}

// Agents see the names of all rules.
func TestUsualNameHasNoSecret(t *testing.T) {
	rule := add(t, newSet(), block(Match{Host: "a.test", Header: "X-Api-Key", HeaderContains: "s3cret"}))
	if rule.Name != "Block a.test with the header X-Api-Key" || rule.Match.HeaderContains != "s3cret" {
		t.Errorf("name %q, match %+v", rule.Name, rule.Match)
	}
}

func TestPause(t *testing.T) {
	r := Rule{Actions: Actions{Pause: &Pause{At: "request"}}}
	if err := r.check(); err != nil {
		t.Fatal(err)
	}
	if r.Actions.Pause.Limit() != 5*time.Minute || r.Name != "Pause every request" || r.Then(nil) != "pauses the request, for at most 5min" {
		t.Errorf("rule = %+v, %s, %s", r.Actions.Pause, r.Name, r.Then(nil))
	}
	if !r.PausesAt("request") || r.PausesAt("response") || r.Actions.diverts() {
		t.Error("it pauses something else")
	}
	tests := []struct {
		field string
		rule  Rule
	}{
		{"actions.pause.at", Rule{Actions: Actions{Pause: &Pause{}}}},
		{"actions.pause.limit_seconds", Rule{Actions: Actions{Pause: &Pause{At: "both", LimitSeconds: 3601}}}},
		{"actions.pause.limit_seconds", Rule{Actions: Actions{Pause: &Pause{At: "both", LimitSeconds: -1}}}},
		{"actions.pause", Rule{Actions: Actions{Pause: &Pause{At: "both"}, Block: true}}},
		{"match.status", Rule{Match: Match{Status: "4xx"}, Actions: Actions{Pause: &Pause{At: "both"}}}},
		{"actions.pause", Rule{By: Agent, Match: Match{Host: "a.test"}, Actions: Actions{Pause: &Pause{At: "request"}}}},
		{"", Rule{Match: Match{Status: "4xx"}, Actions: Actions{Pause: &Pause{At: "response"}}}},
		{"", Rule{Actions: Actions{Pause: &Pause{At: "both", LimitSeconds: 3600}, MapRemote: "http://localhost:3000", DelayMS: 5}}},
	}
	for _, tt := range tests {
		var got string
		if err := tt.rule.check(); err != nil {
			got = err.(*FieldError).Field
		}
		if got != tt.field {
			t.Errorf("%+v: wrong field %q, want %q", tt.rule.Actions.Pause, got, tt.field)
		}
	}
}
