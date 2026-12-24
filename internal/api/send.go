package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/Prateeks16/trafficmcp/internal/rules"
	"github.com/Prateeks16/trafficmcp/internal/store"
	"github.com/Prateeks16/trafficmcp/internal/summary"
)

// sendAPI sends the requests that the user writes in the page. They can go
// anywhere, with any header. An agent cannot do that, so it must not get here:
// see requireLocal and engine.Protect.
type sendAPI struct {
	store *store.Store
	set   *rules.Set
	send  func(context.Context, *http.Request, store.Replay) (uint64, error)
}

func (a *sendAPI) register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/sessions/{id}/draft", a.draft)
	mux.Handle("POST /api/send", requireOwnPage(http.HandlerFunc(a.serve)))
}

// draft returns a captured request for the form.
func (a *sendAPI) draft(w http.ResponseWriter, r *http.Request) {
	s, ok := findSession(w, r, a.store)
	if !ok {
		return
	}
	original, err := capturedRequest(s)
	if err != nil {
		writeRuleError(w, err)
		return
	}
	out := original.draft()
	out.Method, out.URL = s.Method, s.URL
	writeJSON(w, out)
}

// capturedRequest is the request of a session. If a part of its body is missing,
// the rest can be sent, but not edited.
func capturedRequest(s store.Session) (message, error) {
	if s.TunnelReason != "" || s.Method == http.MethodConnect {
		return message{}, errors.New("the real request is not known, because the connection was not decrypted")
	}
	if s.WebSocket != nil {
		return message{}, errors.New("this is a WebSocket connection, which cannot be sent again")
	}
	out := message{method: s.Method, url: s.URL, header: s.BodyHeaders(true)}
	var err error
	if out.body, err = s.ReadBody(true, -1); err != nil {
		return message{}, errors.New("the captured body is no longer there")
	}
	if captured := int64(len(out.body)); captured < s.RequestSize && !s.RequestDecoded {
		out.fixed = "only the first " + summary.Size(captured) + " of " + summary.Size(s.RequestSize) + " were captured"
	}
	return out, nil
}

// serve sends a request, and answers when the exchange is over. If the page does
// not want to wait any longer, it closes its connection, and that ends the
// exchange too.
func (a *sendAPI) serve(w http.ResponseWriter, r *http.Request) {
	// Read to the end: only then does Go notice that the page has gone.
	data, err := io.ReadAll(r.Body)
	var in struct {
		editJSON
		Of uint64 `json:"of"` // the captured request that this one is based on, or 0
	}
	if err == nil && json.Unmarshal(data, &in) != nil {
		err = errors.New("this is not the JSON that belongs here")
	}
	if err != nil {
		writeRuleError(w, err)
		return
	}
	request, mark, err := a.build(in.editJSON, in.Of)
	if err != nil {
		writeRuleError(w, err)
		return
	}
	id, err := a.send(r.Context(), request, mark)
	if err != nil {
		writeRuleError(w, err)
		return
	}
	writeJSON(w, struct {
		ID uint64 `json:"id"`
	}{id})
}

func (a *sendAPI) build(edit editJSON, of uint64) (*http.Request, store.Replay, error) {
	mark := store.Replay{ByUser: true}
	var original message
	if s, found := a.store.Get(of); found {
		mark.Of = of
		if s.Replay != nil {
			// The answer to an agent's replay can repeat secrets, and so can the
			// answer to this one.
			mark.Secrets = s.Replay.Secrets
		}
		var err error
		if original, err = capturedRequest(s); err != nil && edit.KeepBody {
			return nil, mark, err
		}
	} else if edit.KeepBody {
		return nil, mark, &rules.FieldError{Field: "body", Message: "the captured body is no longer there; write a new one"}
	}

	method, target, err := edit.target(original, a.set)
	if err != nil {
		return nil, mark, err
	}
	header, body, err := edit.apply(original)
	if err != nil {
		return nil, mark, err
	}
	request, err := http.NewRequest(method, target.String(), bytes.NewReader(body))
	if err != nil {
		return nil, mark, errors.New("this does not make a valid request")
	}
	if len(header.Values("User-Agent")) == 0 {
		header["User-Agent"] = []string{""} // or Go would add its own
	}
	request.Header = header
	return request, mark, nil
}
