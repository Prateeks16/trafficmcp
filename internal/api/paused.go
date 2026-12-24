package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"

	"github.com/Prateeks16/trafficmcp/internal/breakpoints"
	"github.com/Prateeks16/trafficmcp/internal/rules"
	"github.com/Prateeks16/trafficmcp/internal/summary"
)

// pausedAPI lets the user decide about what waits at a breakpoint. Like sendAPI,
// it is out of the reach of agents.
type pausedAPI struct {
	list *breakpoints.List
	set  *rules.Set
}

func (a *pausedAPI) register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/paused", a.serveList)
	mux.HandleFunc("GET /api/paused/{id}", a.serveOne)
	mux.Handle("POST /api/paused/{id}", requireOwnPage(http.HandlerFunc(a.decide)))
	mux.Handle("POST /api/paused/continue", requireOwnPage(http.HandlerFunc(a.continueAll)))
}

// pausedRow is an exchange that has waited and is not finished.
type pausedRow struct {
	ID   uint64 `json:"id"`
	Part string `json:"part"` // request or response, or "" if it goes on already
}

func pausedRows(all []breakpoints.Waiting) []pausedRow {
	rows := make([]pausedRow, 0, len(all))
	for _, w := range all {
		rows = append(rows, pausedRow{ID: w.ID, Part: w.Part})
	}
	return rows
}

func (a *pausedAPI) serveList(w http.ResponseWriter, _ *http.Request) {
	all, _ := a.list.All()
	writeJSON(w, pausedRows(all))
}

// find returns what waits, or answers the request with an error.
func (a *pausedAPI) find(w http.ResponseWriter, r *http.Request) (breakpoints.Waiting, bool) {
	id, _ := strconv.ParseUint(r.PathValue("id"), 10, 64)
	found, ok := a.list.Get(id)
	if !ok {
		writeNotWaiting(w)
	}
	return found, ok
}

func writeNotWaiting(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusNotFound)
	json.NewEncoder(w).Encode(map[string]string{"error": breakpoints.ErrNotWaiting.Error()})
}

func (a *pausedAPI) serveOne(w http.ResponseWriter, r *http.Request) {
	found, ok := a.find(w, r)
	if !ok {
		return
	}
	out := struct {
		pausedRow
		Rule    string `json:"rule"`
		UntilMS int64  `json:"until_ms"` // Unix time at which it goes on by itself
		draftJSON
	}{pausedRow{found.ID, found.Part}, found.Rule, found.Until.UnixMilli(), waitingMessage(found).draft()}
	out.Method, out.Status = found.Message.Method, found.Message.Status
	if found.Message.URL != nil {
		out.URL = found.Message.URL.String()
	}
	if found.Message.Streams {
		out.Kept.Streams = true
	}
	writeJSON(w, out)
}

func waitingMessage(w breakpoints.Waiting) message {
	m := message{method: w.Message.Method, header: w.Message.Header, body: w.Message.Body}
	if w.Message.URL != nil {
		m.url = w.Message.URL.String()
	}
	if w.Message.Streams {
		m.fixed = "it passes piece by piece"
	}
	return m
}

func (a *pausedAPI) decide(w http.ResponseWriter, r *http.Request) {
	found, ok := a.find(w, r)
	if !ok {
		return
	}
	data, err := io.ReadAll(r.Body)
	var in struct {
		editJSON
		Part   string `json:"part"`   // what the page showed
		Action string `json:"action"` // continue, edit, answer or drop
	}
	if err == nil && json.Unmarshal(data, &in) != nil {
		err = errors.New("this is not the JSON that belongs here")
	}
	if err != nil {
		writeRuleError(w, err)
		return
	}
	if in.Part != found.Part {
		writeNotWaiting(w) // the request is gone, and now its response waits
		return
	}
	decision, err := in.decision(in.Action, found, a.set)
	if err != nil {
		writeRuleError(w, err)
		return
	}
	if a.list.Decide(found.ID, found.Part, decision) != nil {
		writeNotWaiting(w)
		return
	}
	writeJSON(w, struct{}{})
}

// decision reads what the user wants to happen to found.
func (e editJSON) decision(action string, found breakpoints.Waiting, set *rules.Set) (breakpoints.Decision, error) {
	var out breakpoints.Decision
	var err error
	switch {
	case action == "continue":
	case action == "drop":
		out.Action = breakpoints.Drop
	case action == "edit" && found.Part == breakpoints.Request:
		out.Action = breakpoints.Edit
		if out.Message.Method, out.Message.URL, err = e.target(waitingMessage(found), set); err != nil {
			return out, err
		}
		err = e.fill(&out.Message, waitingMessage(found))
	case action == "edit":
		out.Action, out.Message.Status = breakpoints.Edit, e.Status
		if e.Status != found.Message.Status { // a strange one of the server can stay
			err = rules.CheckStatus(e.Status)
		}
		if err == nil {
			err = e.fill(&out.Message, waitingMessage(found))
		}
	case action == "answer" && found.Part == breakpoints.Request:
		out.Action, out.Message.Status = breakpoints.Answer, e.Status
		if err = rules.CheckStatus(e.Status); err == nil {
			err = e.fill(&out.Message, message{})
		}
	default:
		err = fmt.Errorf("the action %q is not possible here", action)
	}
	return out, err
}

func (e editJSON) fill(out *breakpoints.Message, original message) error {
	streams := original.fixed != ""
	if streams && !e.KeepBody {
		return &rules.FieldError{Field: "body", Message: "this body passes piece by piece, so it cannot be changed"}
	}
	var err error
	if out.Header, out.Body, err = e.apply(original); err != nil {
		return err
	}
	if len(out.Body) > rules.MaxBody {
		return &rules.FieldError{Field: "body", Message: "it is larger than " + summary.Size(rules.MaxBody)}
	}
	return nil
}

// continueAll lets everything go on that waits now.
func (a *pausedAPI) continueAll(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, map[string]int{"continued": a.list.ContinueAll()})
}
