package api

import (
	"net/http"

	"github.com/Prateeks16/trafficmcp/internal/compare"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// compareJSON is a compare.Result, with the rows of the two sessions.
type compareJSON struct {
	A        rowJSON         `json:"a"`
	B        rowJSON         `json:"b"`
	Facts    []differenceRow `json:"facts"`
	Request  comparedMessage `json:"request"`
	Response comparedMessage `json:"response"`
}

type differenceRow struct {
	Name string `json:"name"`
	A    string `json:"a"`
	B    string `json:"b"`
	Same bool   `json:"same"`
	Only string `json:"only,omitempty"` // a or b, if the other one does not have it
}

type comparedMessage struct {
	Headers []differenceRow `json:"headers"`
	Body    comparedBody    `json:"body"`
}

type comparedBody struct {
	A     string          `json:"a"` // what it is
	B     string          `json:"b"`
	Same  bool            `json:"same"`
	Rows  []differenceRow `json:"rows"`
	Lines []comparedLine  `json:"lines"`
	Notes []string        `json:"notes"`
}

type comparedLine struct {
	Kind string `json:"kind"` // "=", "a", "b" or "...", see compare.Line
	A    int    `json:"a,omitempty"`
	B    int    `json:"b,omitempty"`
	Text string `json:"text"`
}

// serveCompare compares two sessions. Like the details, it masks nothing.
func (u *ui) serveCompare(w http.ResponseWriter, r *http.Request) {
	var both [2]store.Session
	for i, name := range []string{"a", "b"} {
		id, err := parseNumber(name, r.URL.Query().Get(name))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s, ok := u.store.Get(id)
		if !ok {
			http.Error(w, "request "+r.URL.Query().Get(name)+" is no longer in memory", http.StatusNotFound)
			return
		}
		both[i] = s
	}
	found := compare.Sessions(both[0], both[1], compare.Masks{})
	writeJSON(w, compareJSON{
		A: newRow(both[0]), B: newRow(both[1]), Facts: differenceRows(found.Facts),
		Request: newComparedMessage(found.Request), Response: newComparedMessage(found.Response),
	})
}

func differenceRows(rows []compare.Row) []differenceRow {
	out := make([]differenceRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, differenceRow(row))
	}
	return out
}

func newComparedMessage(m compare.Message) comparedMessage {
	body := comparedBody{
		A: m.Body.A, B: m.Body.B, Same: m.Body.Same, Rows: differenceRows(m.Body.Rows),
		Lines: []comparedLine{}, Notes: append([]string{}, m.Body.Notes...),
	}
	for _, line := range m.Body.Lines {
		body.Lines = append(body.Lines, comparedLine(line))
	}
	return comparedMessage{Headers: differenceRows(m.Headers), Body: body}
}
