package api

import (
	"cmp"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Prateeks16/sentreq/internal/body"
	"github.com/Prateeks16/sentreq/internal/openapi"
	"github.com/Prateeks16/sentreq/internal/store"
)

// maxText is how much of a body GET /api/sessions/{id} returns, in bytes. A
// browser gets slow with more. The rest is in the raw body.
const maxText = 1 << 20 // 1 MB

// detailJSON is everything about one session.
type detailJSON struct {
	rowJSON            // its fields stand next to the ones below
	PID      int       `json:"pid,omitempty"` // of the process
	URL      string    `json:"url"`
	Proto    string    `json:"proto"`
	Start    time.Time `json:"start"`
	Error    string    `json:"error,omitempty"`
	Comment  string    `json:"comment,omitempty"` // from an imported file
	Request  partJSON  `json:"request"`
	Response *partJSON `json:"response,omitempty"` // missing if the server never answered

	WebSocket *webSocketJSON `json:"websocket,omitempty"`
	ModelCall *modelJSON     `json:"model_call,omitempty"` // only for a call to a language model
	Check     *checkJSON     `json:"check,omitempty"`      // what an OpenAPI description says about it

	rulesJSON
}

// partJSON is a request or a response.
type partJSON struct {
	Headers []headerJSON `json:"headers"`
	Body    textJSON     `json:"body"`
}

type headerJSON struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// textJSON is a body after decompression. If it is not text, Text is empty.
type textJSON struct {
	Size      int64  `json:"size"`     // as sent over the wire
	Captured  int64  `json:"captured"` // how much of that the store has
	Encoding  string `json:"encoding"` // the Content-Encoding, such as "gzip"
	MediaType string `json:"media_type"`
	IsText    bool   `json:"is_text"`
	Text      string `json:"text"`
	TextSize  int    `json:"text_size"` // of the whole text, in bytes
	Truncated bool   `json:"truncated"` // Text is only the start
}

func (u *ui) serveDetail(w http.ResponseWriter, r *http.Request) {
	s, ok := findSession(w, r, u.store)
	if !ok {
		return
	}
	detail := newDetail(s)
	detail.ModelCall = u.newModelJSON(s)
	detail.Check = u.newCheckJSON(s)
	writeJSON(w, detail)
}

// checkJSON compares one session with the OpenAPI description of the user.
type checkJSON struct {
	File      string        `json:"file"`
	Error     string        `json:"error,omitempty"` // why the file cannot be read
	Operation string        `json:"operation,omitempty"`
	Problems  []problemJSON `json:"problems"`
	More      int           `json:"more,omitempty"`
	Notes     []string      `json:"notes,omitempty"`
}

type problemJSON struct {
	Half  string `json:"half"` // request or response
	Where string `json:"where"`
	Text  string `json:"text"`
}

// newCheckJSON returns nil if there is no description, or none for this address.
func (u *ui) newCheckJSON(s store.Session) *checkJSON {
	if u.describe == nil || s.TunnelReason != "" {
		return nil
	}
	out := &checkJSON{File: u.describe.Name(), Problems: []problemJSON{}}
	result, err := u.describe.Check(openapi.ExchangeOf(s, func(request bool) (body.Body, bool) {
		size, decoded := s.ResponseSize, s.ResponseDecoded
		if request {
			size, decoded = s.RequestSize, s.RequestDecoded
		}
		raw, err := s.ReadBody(request, -1)
		return body.Decode(raw, s.BodyHeaders(request)), err == nil && (decoded || int64(len(raw)) >= size)
	}))
	if err != nil {
		out.Error = err.Error()
		return out
	}
	if result == nil {
		return nil
	}
	out.Operation, out.More, out.Notes = result.Operation, result.More, result.Notes
	for _, problem := range result.Problems {
		out.Problems = append(out.Problems, problemJSON(problem))
	}
	return out
}

func newDetail(s store.Session) detailJSON {
	out := detailJSON{
		rowJSON: newRow(s),
		PID:     s.Sender.Process().PID,
		URL:     s.URL,
		Proto:   s.Proto,
		Start:   s.Start,
		Error:   s.Error,
		Comment: s.Comment,
		Request: partJSON{
			Headers: sortedHeaders(s.RequestHeader),
			Body:    newText(s, true),
		},
		WebSocket: newWebSocketJSON(s.WebSocket, 0),
		rulesJSON: newRulesJSON(s),
	}
	if s.Status != 0 {
		out.Response = &partJSON{
			Headers: sortedHeaders(s.ResponseHeader),
			Body:    newText(s, false),
		}
	}
	return out
}

// sortedHeaders lists headers by name. The order in which they were sent is not
// known: Go reads headers into a map. Values of the same name keep their order.
func sortedHeaders(header http.Header) []headerJSON {
	headers := []headerJSON{}
	for name, values := range header {
		for _, value := range values {
			headers = append(headers, headerJSON{Name: name, Value: value})
		}
	}
	slices.SortStableFunc(headers, func(a, b headerJSON) int { return cmp.Compare(a.Name, b.Name) })
	return headers
}

func newText(s store.Session, request bool) textJSON {
	size := s.ResponseSize
	if request {
		size = s.RequestSize
	}
	header := s.BodyHeaders(request)
	reader, captured, err := s.OpenBody(request)
	var raw []byte
	if err == nil {
		defer reader.Close()
		raw, _ = io.ReadAll(io.LimitReader(reader, 32<<20))
	}
	decoded := body.Decode(raw, header)
	out := textJSON{
		Size:      size,
		Captured:  captured,
		Encoding:  strings.Join(header.Values("Content-Encoding"), ", "),
		MediaType: decoded.MediaType,
		IsText:    decoded.IsText,
		Text:      decoded.Text,
		TextSize:  len(decoded.Text),
	}
	out.Truncated = int64(len(raw)) < captured
	if len(out.Text) > maxText {
		// The cut can go through a character, and ToValidUTF8 drops that part.
		out.Text = strings.ToValidUTF8(out.Text[:maxText], "")
		out.Truncated = true
	}
	return out
}
