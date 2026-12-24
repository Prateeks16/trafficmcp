package mcp

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/body"
	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/secrets"
	"github.com/Prateeks16/trafficmcp/internal/store"
	"github.com/Prateeks16/trafficmcp/internal/summary"
)

// This file shows the messages of a WebSocket connection.

const partMessages = "messages"

const (
	lastMessages  = 10  // how many get_request shows
	maxInlineText = 300 // of each of those, in bytes
)

// describeWebSocket counts the messages, and says how the connection ended. The
// reason of the end is not in it, because the other side chose that text.
func describeWebSocket(w *store.WebSocket) string {
	state := "still open"
	if !w.Open && w.CloseCode != 0 { // an imported one has no code
		state = fmt.Sprintf("closed with code %d", w.CloseCode)
		switch w.CloseCode { // these two are never sent, see RFC 6455
		case 1005:
			state += " (none was given)"
		case 1006:
			state += " (it broke off without a close message)"
		}
	} else if !w.Open {
		state = "closed"
	}
	return fmt.Sprintf("WebSocket, %s. Messages: %d sent (%s), %d received (%s).",
		state, w.Sent, summary.Size(w.SentBytes), w.Received, summary.Size(w.ReceivedBytes))
}

// writeMessages writes the last few messages, the newest one at the end.
func (t *tools) writeMessages(out *strings.Builder, s store.Session) {
	w := s.WebSocket
	if len(w.Messages) == 0 {
		out.WriteString("No messages yet.\n")
		return
	}
	last := w.Messages[max(0, len(w.Messages)-lastMessages):]
	first := w.First() + int64(len(w.Messages)-len(last))
	var lines []string
	for i, m := range last {
		text := messageText(m, t.mask(s))
		if len(text) > maxInlineText {
			text, _ = slice(text, 0, maxInlineText)
			text += "..."
		}
		lines = append(lines, messageLine(first+int64(i), m, text))
	}
	fmt.Fprintf(out, "The last %d messages. Read all with get_body(id=%d, part=%q).\n%s",
		len(last), s.ID, partMessages, captured(strings.Join(lines, "\n")))
}

// readMessages returns all messages that the store has as one text, for get_body.
func (t *tools) readMessages(s store.Session) bodyView {
	var text strings.Builder
	first := s.WebSocket.First()
	for i, m := range s.WebSocket.Messages {
		text.WriteString(messageLine(first+int64(i), m, messageText(m, t.mask(s))) + "\n")
	}
	view := bodyView{Body: body.Body{IsText: true, Text: text.String(), Size: text.Len(), MediaType: "one line for each message"}}
	if first > 1 {
		view.missing = fmt.Sprintf(" (the first %d messages were dropped)", first-1)
	}
	return view
}

// messageLine is "#12 09:30:01.250 received text 17B: {...}". Further lines of a
// message are indented, so that no message can pass a part of it off as another.
func messageLine(number int64, m store.Message, text string) string {
	direction, kind := "received", "text"
	if m.FromClient {
		direction = "sent"
	}
	if m.Binary {
		kind = "binary"
	}
	line := fmt.Sprintf("#%d %s %s %s %s", number, m.Time.Format("15:04:05.000"), direction, kind, summary.Size(m.Size))
	if int64(len(m.Data)) < m.Size {
		line += fmt.Sprintf(" (only the first %s were captured)", summary.Size(int64(len(m.Data))))
	}
	if text == "" {
		return line
	}
	return line + ": " + lineBreak.ReplaceAllString(text, "\n    ")
}

var lineBreak = regexp.MustCompile(`\r\n|[\n\r\v\f\x{85}\x{2028}\x{2029}]`)

// messageText returns the masked text of a message. Many programs send JSON as
// a binary message, so look at the bytes and not at the type.
func messageText(m store.Message, mask *redact.Redactor) string {
	mask = secrets.ForMessage(m, mask)
	decoded := body.Decode(m.Data, http.Header{})
	if !m.Binary && !decoded.IsText {
		return mask.Text(strings.ToValidUTF8(string(m.Data), "\uFFFD"))
	}
	return mask.Text(decoded.Text)
}

// searchMessages looks at the newest message first.
func (t *tools) searchMessages(s store.Session, pattern *regexp.Regexp) (string, bool) {
	if s.WebSocket == nil {
		return "", false
	}
	first := s.WebSocket.First()
	for i := len(s.WebSocket.Messages) - 1; i >= 0; i-- {
		m := s.WebSocket.Messages[i]
		// Masking is much slower than searching, as in searchBody.
		if !pattern.Match(m.Data) {
			continue
		}
		direction := "received"
		if m.FromClient {
			direction = "sent"
		}
		place := fmt.Sprintf("message #%d (%s, %s)", first+int64(i), direction, m.Time.Format(time.TimeOnly))
		if hit, ok := snippet(place, messageText(m, t.mask(s)), pattern); ok {
			return hit, true
		}
	}
	return "", false
}
