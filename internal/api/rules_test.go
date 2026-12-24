package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/rules"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

const blockRule = `{"name": "Block", "match": {"host": "a.test"}, "actions": {"block": true}}`

func rulesHandler() (http.Handler, *rules.Set) {
	set := rules.NewSet(redact.New(nil))
	return newHandler(Options{Store: testStore(), MCP: http.NotFoundHandler(), Rules: set}), set
}

// send makes a request as our own page does.
func send(handler http.Handler, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://127.0.0.1:8889"+path, strings.NewReader(body))
	r.Header.Set("Origin", "http://127.0.0.1:8889")
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}

func ids(set *rules.Set) string {
	var out []string
	for _, r := range set.List() {
		out = append(out, r.ID)
	}
	return strings.Join(out, " ")
}

func TestRulesAPI(t *testing.T) {
	handler, set := rulesHandler()
	steps := []struct {
		method, path, body string
		want               string // IDs from top to bottom
	}{
		{"POST", "/api/rules", blockRule, "r1"},
		{"POST", "/api/rules", blockRule, "r2 r1"},
		{"POST", "/api/rules?at=1", blockRule, "r2 r3 r1"},
		{"POST", "/api/rules/r1/move", `{"to": 0}`, "r1 r2 r3"},
		{"PUT", "/api/rules/r2", `{"name": "Slow", "actions": {"delay_ms": 5}}`, "r1 r2 r3"},
		{"POST", "/api/rules/r3/switch", `{"on": false}`, "r1 r2 r3"},
		{"DELETE", "/api/rules/r1", "", "r2 r3"},
		{"POST", "/api/rules/import", `{"rules": [` + blockRule + `]}`, "r2 r3 r4"},
	}
	for _, step := range steps {
		res := send(handler, step.method, step.path, step.body)
		if res.Code != 200 || ids(set) != step.want {
			t.Fatalf("%s %s = %d %s, rules %s, want %s", step.method, step.path, res.Code, res.Body, ids(set), step.want)
		}
	}

	var list ruleListJSON
	if err := json.Unmarshal(send(handler, "GET", "/api/rules", "").Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if list.Active != 2 || list.AgentsMayWrite || len(list.Rules) != 3 || list.Rules[0].Then != "waits 5ms" || list.Rules[1].On || list.Rules[2].When != "a.test" {
		t.Errorf("list = %+v", list)
	}
	exported := send(handler, "GET", "/api/rules/export", "").Body.String()
	if res := send(handler, "POST", "/api/rules/import", exported); res.Code != 200 || len(set.List()) != 6 {
		t.Errorf("import of the export: %d %s", res.Code, res.Body)
	}
}

func TestRuleErrorsNameTheField(t *testing.T) {
	handler, set := rulesHandler()
	send(handler, "POST", "/api/rules", blockRule)
	tests := []struct {
		method, path, body string
		wantStatus         int
		wantField          string
	}{
		{"POST", "/api/rules", `{"match": {"path": "x"}, "actions": {"block": true}}`, 400, "match.path"},
		{"POST", "/api/rules", `{"actions": {"mock": {"status": "x"}}}`, 400, "actions.mock.status"},
		{"POST", "/api/rules", `{"action": {}}`, 400, "action"},
		{"POST", "/api/rules", `{`, 400, ""},
		{"POST", "/api/rules?at=x", blockRule, 400, ""},
		{"PUT", "/api/rules/r1", `{"actions": {}}`, 400, "actions"},
		{"PUT", "/api/rules/r9", blockRule, 404, ""},
		{"DELETE", "/api/rules/r9", "", 404, ""},
		{"POST", "/api/rules/r1/move", `{}`, 400, "to"},
		{"POST", "/api/rules/r1/switch", `{}`, 400, "on"},
		{"POST", "/api/rules/import", `{"rules": [` + blockRule + `, {"actions": {"delay_ms": -1}}]}`, 400, "actions.delay_ms"},
		{"POST", "/api/rules", `{"name": "` + strings.Repeat("a", maxRuleUpload) + `"}`, 413, ""},
		{"GET", "/api/rules/r9", "", 404, ""},
		{"GET", "/api/sessions/9/mock", "", 404, ""},
	}
	for _, tt := range tests {
		res := send(handler, tt.method, tt.path, tt.body)
		var out struct{ Error, Field string }
		json.Unmarshal(res.Body.Bytes(), &out)
		if res.Code != tt.wantStatus || out.Field != tt.wantField {
			t.Errorf("%s %s = %d %s", tt.method, tt.path, res.Code, res.Body)
		}
	}
	if len(set.List()) != 1 {
		t.Errorf("%d rules", len(set.List()))
	}
}

// A page that another program serves on this machine must not change rules, and
// neither must a website or a form.
func TestOnlyOwnPageWritesRules(t *testing.T) {
	const own = "http://127.0.0.1:8889"
	tests := []struct {
		name, origin, contentType string
		want                      int
	}{
		{"our page", own, "application/json", 200},
		{"our page, with a charset", own, "application/json; charset=utf-8", 200},
		{"a script", "", "application/json", 200},
		{"another local page", "http://127.0.0.1:3000", "application/json", 403},
		{"another name for us", "http://localhost:8889", "application/json", 403},
		{"https", "https://127.0.0.1:8889", "application/json", 403},
		{"a sandbox", "null", "application/json", 403},
		{"a website", "https://evil.test", "application/json", 403},
		{"a form", own, "text/plain", 415},
		{"no type", own, "", 415},
	}
	writes := []struct{ method, path, body string }{
		{"POST", "/api/rules", blockRule},
		{"PUT", "/api/rules/r1", blockRule},
		{"POST", "/api/rules/r1/move", `{"to": 0}`},
		{"POST", "/api/rules/r1/switch", `{"on": true}`},
		{"POST", "/api/rules/import", `{"rules": []}`},
		{"DELETE", "/api/rules/r1", ""},
	}
	for _, tt := range tests {
		for _, write := range writes {
			handler, set := rulesHandler()
			send(handler, "POST", "/api/rules", blockRule)
			_, before, _ := set.Changes()
			r := httptest.NewRequest(write.method, own+write.path, strings.NewReader(write.body))
			if tt.origin != "" {
				r.Header.Set("Origin", tt.origin)
			}
			r.Header.Set("Content-Type", tt.contentType)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if _, after, _ := set.Changes(); w.Code != tt.want || (after != before) != (tt.want == 200) {
				t.Errorf("%s: %s %s = %d %s", tt.name, write.method, write.path, w.Code, w.Body)
			}
		}
	}
}

func TestChangedAgentRuleIsTheUsers(t *testing.T) {
	handler, set := rulesHandler()
	made, err := set.Add(rules.Rule{By: rules.Agent, Match: rules.Match{Host: "a.test"}, Actions: rules.Actions{Block: true}}, rules.Usual)
	if err != nil {
		t.Fatal(err)
	}
	send(handler, "POST", "/api/rules/"+made.ID+"/switch", `{"on": false}`)
	if r, _ := set.Get(made.ID); r.By != rules.Agent {
		t.Error("the switch has changed the maker")
	}
	// What was deleted can come back as it was.
	var deleted struct {
		Rule  json.RawMessage
		Index int
	}
	json.Unmarshal(send(handler, "DELETE", "/api/rules/"+made.ID, "").Body.Bytes(), &deleted)
	send(handler, "POST", "/api/rules?at=0", string(deleted.Rule))
	if r := set.List()[0]; r.By != rules.Agent || !r.Off {
		t.Errorf("after undo: %+v", r)
	}
	send(handler, "PUT", "/api/rules/"+set.List()[0].ID, `{"by": "agent", "match": {"host": "a.test"}, "actions": {"block": true}}`)
	if r := set.List()[0]; r.By != rules.User {
		t.Errorf("after a change by the user: %+v", r)
	}
}

func TestDraftMock(t *testing.T) {
	handler, set := rulesHandler()
	res := send(handler, "GET", "/api/sessions/1/mock", "")
	var draft rules.Rule
	if err := json.Unmarshal(res.Body.Bytes(), &draft); err != nil || draft.Actions.Mock == nil {
		t.Fatalf("%d %s", res.Code, res.Body)
	}
	if m := draft.Match; m.Host != "api.example.com" || m.Path != "/v1/users" || m.Method != "POST" || draft.Actions.Mock.Body != `{"id":7}` || draft.Actions.Mock.Status != 201 {
		t.Errorf("draft = %+v", draft)
	}
	if len(set.List()) != 0 {
		t.Error("the draft is in the list already")
	}
	// The second click sends it back as it came.
	if res := send(handler, "POST", "/api/rules", res.Body.String()); res.Code != 200 {
		t.Errorf("save: %d %s", res.Code, res.Body)
	}
}

func TestStreamTellsRules(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		set := rules.NewSet(redact.New(nil))
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		r := httptest.NewRequestWithContext(ctx, "GET", "http://localhost/api/stream", nil)
		w := httptest.NewRecorder()
		go newHandler(Options{Store: store.New(1), MCP: http.NotFoundHandler(), Rules: set, AgentsMayWrite: true}).ServeHTTP(w, r)
		synctest.Wait()
		set.Add(rules.Rule{Actions: rules.Actions{Block: true}}, rules.Usual)
		synctest.Wait()
		for _, want := range []string{`{"active":0,"agents_may_write":true,"version":0}`, `{"active":1,"agents_may_write":true,"version":1}`} {
			if !strings.Contains(w.Body.String(), "event: rules\ndata: "+want+"\n\n") {
				t.Errorf("stream = %s", w.Body)
			}
		}
	})
}

// With the switch on, the MCP server can change traffic, so it is not for pages
// of other programs any more.
func TestMCPIsClosedForPagesWithSwitch(t *testing.T) {
	mcp := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	for _, mayWrite := range []bool{false, true} {
		handler := newHandler(Options{Store: store.New(1), MCP: mcp, AgentsMayWrite: mayWrite})
		r := httptest.NewRequest("POST", "http://127.0.0.1:8889/mcp", nil)
		r.Header.Set("Origin", "http://localhost:5173")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if (w.Code == 403) != mayWrite {
			t.Errorf("may write = %v: %d", mayWrite, w.Code)
		}
	}
}

// Undo must not lose a rule because its file is gone.
func TestUndoWithoutFile(t *testing.T) {
	handler, set := rulesHandler()
	file := filepath.Join(t.TempDir(), "answer.json")
	if err := os.WriteFile(file, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	local := rules.Rule{Name: "Local", Actions: rules.Actions{MapLocal: &rules.MapLocal{File: file}}}
	if _, err := set.Add(local, rules.Usual); err != nil {
		t.Fatal(err)
	}
	var deleted struct{ Rule json.RawMessage }
	json.Unmarshal(send(handler, "DELETE", "/api/rules/r1", "").Body.Bytes(), &deleted)
	os.Remove(file)
	res := send(handler, "POST", "/api/rules?at=0", string(deleted.Rule))
	if list := set.List(); res.Code != 200 || len(list) != 1 || !list[0].Off || list[0].Actions.MapLocal.File != file || !strings.Contains(res.Body.String(), `"off":true`) {
		t.Errorf("got %d %s, rules %+v", res.Code, res.Body, list)
	}
	if res := send(handler, "POST", "/api/rules", string(deleted.Rule)); res.Code != 400 {
		t.Errorf("a new rule without its file: %d", res.Code)
	}
}

func TestMCPRequestsHaveALimit(t *testing.T) {
	var failed error
	handler := newHandler(Options{Store: testStore(), MCP: http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, failed = io.Copy(io.Discard, r.Body)
	})})
	for size, tooLarge := range map[int]bool{maxMCPUpload: false, maxMCPUpload + 1: true} {
		send(handler, "POST", "/mcp", strings.Repeat("a", size))
		if (failed != nil) != tooLarge {
			t.Errorf("%d bytes: %v", size, failed)
		}
	}
}
