package api

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"

	"github.com/Prateeks16/trafficmcp/internal/rules"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// rulesAPI serves the rules, for the web UI and for scripts. Whoever can use it
// has all rights of the user. So a write is refused if it could come from a page
// of another program, see requireOwnPage.
type rulesAPI struct {
	store          *store.Store
	set            *rules.Set
	agentsMayWrite bool
}

// maxRuleUpload is enough for the largest body of a mock, even if JSON makes it
// some times longer.
const maxRuleUpload = 64 << 20 // 64 MB

func (a *rulesAPI) register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/rules", a.list)
	mux.HandleFunc("GET /api/rules/export", a.export)
	mux.HandleFunc("GET /api/rules/{id}", a.get)
	mux.HandleFunc("GET /api/sessions/{id}/mock", a.draftMock)

	write := func(pattern string, handler http.HandlerFunc) { mux.Handle(pattern, requireOwnPage(handler)) }
	write("POST /api/rules", a.create)
	write("POST /api/rules/import", a.importFile)
	write("PUT /api/rules/{id}", a.replace)
	write("DELETE /api/rules/{id}", a.delete)
	write("POST /api/rules/{id}/move", a.move)
	write("POST /api/rules/{id}/switch", a.turn)
}

// requireOwnPage protects a write from other web pages, also from those that
// another program on this machine serves. Browsers send an Origin with every
// POST, PUT and DELETE. And without the permission of the server, which we never
// give, a page of another origin cannot send application/json at all.
func requireOwnPage(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !fromOwnPage(r) {
			http.Error(w, "only the web UI of trafficmcp can do this in a browser", http.StatusForbidden)
			return
		}
		kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || kind != "application/json" {
			http.Error(w, "the Content-Type must be application/json", http.StatusUnsupportedMediaType)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxRuleUpload)
		next.ServeHTTP(w, r)
	})
}

func fromOwnPage(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	return origin == "" || origin == "http://"+r.Host
}

// ruleStateJSON is what the page shows at all times.
type ruleStateJSON struct {
	Active         int  `json:"active"` // rules that are on
	AgentsMayWrite bool `json:"agents_may_write"`
	Version        int  `json:"version"` // goes up with every change
}

func (a *rulesAPI) state() ruleStateJSON {
	active, version, _ := a.set.Changes()
	return ruleStateJSON{Active: active, AgentsMayWrite: a.agentsMayWrite, Version: version}
}

type ruleListJSON struct {
	ruleStateJSON
	Rules []ruleRowJSON `json:"rules"` // from top to bottom
}

// ruleRowJSON is a rule in words. The whole rule is at /api/rules/{id}.
type ruleRowJSON struct {
	ID   string      `json:"id"`
	Name string      `json:"name"`
	On   bool        `json:"on"`
	By   rules.Maker `json:"by"`
	When string      `json:"when"`
	Then string      `json:"then"`
}

func (a *rulesAPI) list(w http.ResponseWriter, _ *http.Request) {
	out := ruleListJSON{ruleStateJSON: a.state(), Rules: []ruleRowJSON{}}
	for _, r := range a.set.List() {
		out.Rules = append(out.Rules, ruleRowJSON{ID: r.ID, Name: r.Name, On: !r.Off, By: r.By, When: r.When(nil), Then: r.Then(nil)})
	}
	writeJSON(w, out)
}

func (a *rulesAPI) get(w http.ResponseWriter, r *http.Request) {
	rule, ok := a.set.Get(r.PathValue("id"))
	if !ok {
		writeRuleError(w, rules.ErrNotFound)
		return
	}
	writeIndentedJSON(w, rule)
}

// create adds a rule on top of the list. With an index, ?at=2, it brings a deleted
// one back, which may then be off, see rules.Set.Restore.
func (a *rulesAPI) create(w http.ResponseWriter, r *http.Request) {
	add, at := a.set.Add, rules.Usual
	if text := r.URL.Query().Get("at"); text != "" {
		index, err := strconv.Atoi(text)
		if err != nil || index < 0 {
			writeRuleError(w, errors.New("at must be a whole number, 0 or higher"))
			return
		}
		add, at = a.set.Restore, index
	}
	rule, err := readRule(r)
	if err == nil {
		rule, err = add(rule, at)
	}
	if err != nil {
		writeRuleError(w, err)
		return
	}
	w.Header().Set("Location", "/api/rules/"+rule.ID)
	writeJSON(w, rule)
}

// replace changes a rule. If an agent made it, it is a rule of the user now, who
// has seen it and can do more.
func (a *rulesAPI) replace(w http.ResponseWriter, r *http.Request) {
	rule, err := readRule(r)
	if err == nil {
		rule.By = rules.User
		rule, err = a.set.Replace(r.PathValue("id"), rule)
	}
	if err != nil {
		writeRuleError(w, err)
		return
	}
	writeJSON(w, rule)
}

// delete returns the rule and its place, so that the page can bring it back.
func (a *rulesAPI) delete(w http.ResponseWriter, r *http.Request) {
	rule, index, err := a.set.Delete(r.PathValue("id"), rules.User)
	if err != nil {
		writeRuleError(w, err)
		return
	}
	writeJSON(w, struct {
		Rule  rules.Rule `json:"rule"`
		Index int        `json:"index"`
	}{rule, index})
}

func (a *rulesAPI) move(w http.ResponseWriter, r *http.Request) {
	var to struct {
		To *int `json:"to"`
	}
	err := readJSON(r, &to)
	if err == nil && to.To == nil {
		err = &rules.FieldError{Field: "to", Message: "the new index is missing"}
	}
	if err == nil {
		err = a.set.Move(r.PathValue("id"), *to.To)
	}
	a.answerWrite(w, err)
}

func (a *rulesAPI) turn(w http.ResponseWriter, r *http.Request) {
	var to struct {
		On *bool `json:"on"`
	}
	err := readJSON(r, &to)
	if err == nil && to.On == nil {
		err = &rules.FieldError{Field: "on", Message: "it must be true or false"}
	}
	if err == nil {
		err = a.set.Switch(r.PathValue("id"), *to.On)
	}
	a.answerWrite(w, err)
}

func (a *rulesAPI) importFile(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(r.Body)
	var list []rules.Rule
	if err == nil {
		list, err = rules.Parse(data)
	}
	if err == nil {
		err = a.set.Import(list)
	}
	a.answerWrite(w, err)
}

func (a *rulesAPI) export(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", `attachment; filename="trafficmcp-rules.json"`)
	w.Header().Set("Cache-Control", "no-store")
	rules.Export(a.set.List(), w)
}

// draftMock returns a rule that would mock a captured request. It is not in the
// list yet: the page shows it in the editor first.
func (a *rulesAPI) draftMock(w http.ResponseWriter, r *http.Request) {
	s, ok := findSession(w, r, a.store)
	if !ok {
		return
	}
	rule, err := rules.MockOf(s)
	if err != nil {
		writeRuleError(w, err)
		return
	}
	writeJSON(w, rule)
}

func readRule(r *http.Request) (rules.Rule, error) {
	data, err := io.ReadAll(r.Body)
	if err != nil {
		return rules.Rule{}, err
	}
	return rules.ParseOne(data)
}

func readJSON(r *http.Request, into any) error {
	if err := json.NewDecoder(r.Body).Decode(into); err != nil {
		return errors.New("this is not the JSON that belongs here")
	}
	return nil
}

func (a *rulesAPI) answerWrite(w http.ResponseWriter, err error) {
	if err != nil {
		writeRuleError(w, err)
		return
	}
	writeJSON(w, a.state())
}

// writeRuleError tells which field is wrong, so that the page can show it there.
func writeRuleError(w http.ResponseWriter, err error) {
	out := struct {
		Error string `json:"error"`
		Field string `json:"field,omitempty"`
	}{Error: err.Error()}
	status := http.StatusBadRequest

	var field *rules.FieldError
	var tooLarge *http.MaxBytesError
	switch {
	case errors.Is(err, rules.ErrNotFound):
		status = http.StatusNotFound
	case errors.As(err, &tooLarge):
		status = http.StatusRequestEntityTooLarge
		out.Error = "this is larger than " + strconv.Itoa(maxRuleUpload>>20) + " MB"
	case errors.As(err, &field):
		out.Field = field.Field
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(out)
}
