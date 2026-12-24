package har

import (
	"encoding/base64"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/body"
	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/secrets"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

const webSocketType = "websocket" // the resource type

const (
	opcodeText   = 1
	opcodeBinary = 2
)

// addMessages puts the messages of a WebSocket connection into its entry.
func addMessages(entry *Entry, w *store.WebSocket, mask *redact.Redactor) {
	entry.ResourceType = webSocketType
	for _, m := range w.Messages {
		out := WebSocketMessage{Type: "receive", Time: float64(m.Time.UnixMicro()) / 1e6, Opcode: opcodeText}
		if m.FromClient {
			out.Type = "send"
		}
		if int64(len(m.Data)) < m.Size {
			out.Size = m.Size
		}
		data := Message(m, mask)
		if m.Binary {
			out.Opcode, out.Data = opcodeBinary, base64.StdEncoding.EncodeToString(data)
		} else {
			out.Data = strings.ToValidUTF8(string(data), "\uFFFD")
		}
		entry.Messages = append(entry.Messages, out)
	}
}

// Message returns the data of a message, masked if there is a mask. That goes for
// binary messages that hold text too, because many programs send their JSON like
// that.
func Message(m store.Message, mask *redact.Redactor) []byte {
	if mask == nil {
		return m.Data
	}
	if m.Binary && !body.Decode(m.Data, http.Header{}).IsText {
		return m.Data
	}
	return []byte(secrets.ForMessage(m, mask).Text(string(m.Data)))
}

// readMessages is the way back, for our own files and those of Chrome.
func readMessages(e Entry) (*store.WebSocket, error) {
	var messages []store.Message
	for _, m := range e.Messages {
		data := []byte(m.Data)
		if m.Opcode == opcodeBinary {
			var err error
			if data, err = base64.StdEncoding.DecodeString(m.Data); err != nil {
				return nil, err
			}
		}
		messages = append(messages, store.Message{
			Time: fromSeconds(m.Time), FromClient: m.Type == "send", Binary: m.Opcode == opcodeBinary,
			Size: max(m.Size, int64(len(data))), Data: data,
		})
	}
	w := store.NewWebSocket(slices.Values(messages))
	e.WebSocket.Restore(w)
	return w, nil
}

// Restore writes the totals into a connection that has its messages already.
func (t *WebSocketTotals) Restore(w *store.WebSocket) {
	if t == nil {
		return
	}
	w.CloseCode, w.CloseReason = t.CloseCode, t.CloseReason
	w.Sent, w.Received = credible(t.Sent, w.Sent), credible(t.Received, w.Received)
	w.SentBytes, w.ReceivedBytes = credible(t.SentBytes, w.SentBytes), credible(t.ReceivedBytes, w.ReceivedBytes)
}

// credible returns a total from the file. It cannot be less than what the
// messages in the file add up to, or so much that sums of it would overflow.
func credible(total, counted int64) int64 {
	return max(counted, min(total, 1<<60))
}

func fromSeconds(seconds float64) time.Time {
	if math.IsNaN(seconds) || math.Abs(seconds) > 1e11 { // about the year 5000
		return time.Time{}
	}
	return time.UnixMicro(int64(math.Round(seconds * 1e6))).UTC()
}
