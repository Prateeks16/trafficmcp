package api

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/Prateeks16/trafficmcp/internal/store"
)

// maxBody is how many bytes of a body the API returns.
const maxBody = 4096

// maxLastMessages is how many WebSocket messages the API returns with a session.
const maxLastMessages = 20

// sessionJSON is the JSON form of a session. It is separate from store.Session
// so that the store can change without breaking programs that use the API.
type sessionJSON struct {
	ID           uint64      `json:"id"`
	Start        time.Time   `json:"start"`
	DurationMS   int64       `json:"duration_ms"`
	Method       string      `json:"method"`
	URL          string      `json:"url"`
	Proto        string      `json:"proto"`
	Imported     bool        `json:"imported"`
	TunnelReason string      `json:"tunnel_reason,omitempty"`
	Decrypted    bool        `json:"decrypted"`
	Process      string      `json:"process,omitempty"` // the program that sent it, or replay, composer or phone
	PID          int         `json:"pid,omitempty"`
	Error        string      `json:"error,omitempty"`
	Request      messageJSON `json:"request"`
	// Response is missing if the server never answered.
	Response *messageJSON `json:"response,omitempty"`
	// WebSocket has the last messages of a WebSocket connection.
	WebSocket *webSocketJSON `json:"websocket,omitempty"`

	Answer string `json:"answer,omitempty"` // mock, file or block if a rule answered, or manual if the user did
	Waits  string `json:"waits,omitempty"`  // request or response, if it waits at a breakpoint
	Edited string `json:"edited,omitempty"` // what the user has changed there: request, response or both
	rulesJSON
}

// rulesJSON says what rules did to a session. Its fields stand next to those of
// the struct that has it.
type rulesJSON struct {
	Rules    []store.RuleUse `json:"rules,omitempty"`     // that took part, with a note if something did not work
	AskedURL string          `json:"asked_url,omitempty"` // what the client asked for, if a rule or the user changed the URL
	ReplayOf uint64          `json:"replay_of,omitempty"` // the ID of the request that an agent or the user sent again

	// Slowed is there if the exchange went over the simulated slow network.
	Slowed *slowedJSON `json:"slowed,omitempty"`
}

type slowedJSON struct {
	Network string `json:"network"`  // its name and numbers
	AddedMS int64  `json:"added_ms"` // about how much longer it took, a part of duration_ms
}

func newRulesJSON(s store.Session) rulesJSON {
	out := rulesJSON{Rules: s.Rules, AskedURL: s.AskedURL}
	if s.Slowed != nil {
		out.Slowed = &slowedJSON{Network: s.Slowed.Network, AddedMS: s.Slowed.Added.Milliseconds()}
	}
	if s.Replay != nil {
		out.ReplayOf = s.Replay.Of
	}
	return out
}

// messageJSON is the part that requests and responses have in common.
type messageJSON struct {
	Status  int         `json:"status,omitempty"` // responses only
	Headers http.Header `json:"headers"`
	Body    bodyJSON    `json:"body"`
}

// bodyJSON holds the start of a body.
type bodyJSON struct {
	Size      int64  `json:"size"`     // full size in bytes
	Encoding  string `json:"encoding"` // of Content: "text" or "base64"
	Content   string `json:"content"`
	Truncated bool   `json:"truncated"` // Content is not the whole body
}

func newSessionJSON(s store.Session) sessionJSON {
	var at store.Breakpoint
	if s.Breakpoint != nil {
		at = *s.Breakpoint
	}
	process := s.Sender.Process()
	out := sessionJSON{
		ID:           s.ID,
		Start:        s.Start,
		DurationMS:   s.Duration.Milliseconds(),
		Method:       s.Method,
		URL:          s.URL,
		Proto:        s.Proto,
		Decrypted:    s.Decrypted,
		Imported:     s.Imported,
		TunnelReason: s.TunnelReason,
		Process:      process.Name,
		PID:          process.PID,
		Error:        s.Error,
		Answer:       s.Answer,
		Waits:        at.Waits,
		Edited:       at.Edited,
		rulesJSON:    newRulesJSON(s),
		Request: messageJSON{
			Headers: s.RequestHeader,
			Body:    sessionBodyJSON(s, true, s.RequestSize),
		},
	}
	if s.WebSocket != nil {
		all := s.WebSocket.Sent + s.WebSocket.Received
		out.WebSocket = newWebSocketJSON(s.WebSocket, all-maxLastMessages)
	}
	if s.Status != 0 {
		out.Response = &messageJSON{
			Status:  s.Status,
			Headers: s.ResponseHeader,
			Body:    sessionBodyJSON(s, false, s.ResponseSize),
		}
	}
	return out
}

func sessionBodyJSON(s store.Session, request bool, size int64) bodyJSON {
	data, _ := s.ReadBody(request, maxBody+utf8.UTFMax)
	return newBodyJSON(data, size)
}

func newBodyJSON(body []byte, size int64) bodyJSON {
	out := bodyJSON{Size: size}
	if text := cutText(body); utf8.Valid(text) {
		out.Encoding, out.Content = "text", string(text)
		out.Truncated = int64(len(text)) < size
		return out
	}
	// Images and compressed bodies are not text, and JSON strings cannot hold
	// arbitrary bytes. Base64 keeps them exact.
	data := body[:min(len(body), maxBody)]
	out.Encoding, out.Content = "base64", base64.StdEncoding.EncodeToString(data)
	out.Truncated = int64(len(data)) < size
	return out
}

// cutText cuts a body to maxBody bytes, or a little less, so that the cut does
// not go through the middle of a character and make valid text look like binary.
func cutText(body []byte) []byte {
	if len(body) <= maxBody {
		return body
	}
	end := maxBody
	for end > maxBody-utf8.UTFMax && !utf8.RuneStart(body[end]) {
		end--
	}
	return body[:end]
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	// The only possible error is a client that has gone away.
	_ = json.NewEncoder(w).Encode(value)
}

// writeIndentedJSON is for answers that people read without another program.
func writeIndentedJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false) // keep & and < in URLs and HTML readable
	encoder.SetIndent("", "  ")
	_ = encoder.Encode(value)
}
