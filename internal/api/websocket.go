package api

import (
	"net/http"
	"strings"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/body"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// webSocketJSON is what went over a WebSocket connection.
type webSocketJSON struct {
	Open        bool   `json:"open"`
	CloseCode   int    `json:"close_code,omitempty"`
	CloseReason string `json:"close_reason,omitempty"`

	// These count all messages, also those that are no longer stored.
	Sent          int64 `json:"sent"`
	Received      int64 `json:"received"`
	SentBytes     int64 `json:"sent_bytes"`
	ReceivedBytes int64 `json:"received_bytes"`

	First    int64                  `json:"first"` // the number of the oldest stored message
	Messages []webSocketMessageJSON `json:"messages"`
}

type webSocketMessageJSON struct {
	Number     int64     `json:"number"` // 1 for the first message of the connection
	Time       time.Time `json:"time"`
	FromClient bool      `json:"from_client"`
	Binary     bool      `json:"binary"`
	Size       int64     `json:"size"`
	Captured   int64     `json:"captured"` // how much of that the store has
	IsText     bool      `json:"is_text"`  // binary messages can hold text too
	Text       string    `json:"text"`
}

// serveMessages is for a page that has a part of the messages already. It sends
// those with a number above "after".
func (u *ui) serveMessages(w http.ResponseWriter, r *http.Request) {
	after, err := parseNumber("after", r.URL.Query().Get("after"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s, ok := findSession(w, r, u.store)
	if !ok {
		return
	}
	if s.WebSocket == nil {
		http.Error(w, "this request is not a WebSocket connection", http.StatusNotFound)
		return
	}
	writeJSON(w, newWebSocketJSON(s.WebSocket, int64(min(after, 1<<62))))
}

// newWebSocketJSON returns nil for a session that is not a WebSocket connection.
func newWebSocketJSON(ws *store.WebSocket, after int64) *webSocketJSON {
	if ws == nil {
		return nil
	}
	out := &webSocketJSON{
		Open: ws.Open, CloseCode: ws.CloseCode, CloseReason: ws.CloseReason,
		Sent: ws.Sent, Received: ws.Received, SentBytes: ws.SentBytes, ReceivedBytes: ws.ReceivedBytes,
		First: ws.First(), Messages: []webSocketMessageJSON{},
	}
	for i, m := range ws.Messages {
		number := out.First + int64(i)
		if number <= after {
			continue
		}
		message := webSocketMessageJSON{
			Number: number, Time: m.Time, FromClient: m.FromClient, Binary: m.Binary,
			Size: m.Size, Captured: int64(len(m.Data)), IsText: true,
		}
		if decoded := body.Decode(m.Data, http.Header{}); decoded.IsText {
			message.Text = decoded.Text
		} else if m.Binary {
			message.IsText = false
		} else {
			message.Text = strings.ToValidUTF8(string(m.Data), "\uFFFD")
		}
		out.Messages = append(out.Messages, message)
	}
	return out
}
