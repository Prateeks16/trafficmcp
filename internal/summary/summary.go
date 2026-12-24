// Package summary writes a session as one short line of text, for coding
// agents and scripts that need an overview without reading whole exchanges.
//
// The columns are separated by one space and always come in this order:
//
//	ID STATUS METHOD URL SIZE DURATION TYPE
//	12 200 GET api.example.com/v1/users 1.2KB 84ms json
//
// What the columns hold:
//
//   - STATUS is "-" if the server never answered.
//   - URL has no scheme, and is cut to 120 characters (ending in "...").
//   - SIZE is the response body as sent over the wire: 532B, 1.2KB, 3.4MB
//     (1KB is 1000 bytes).
//   - DURATION is 84ms below one second, and 1.2s from there on.
//   - TYPE is a short form of the response Content-Type, or "-" if unknown.
//
// For a WebSocket connection, SIZE is the size of all messages received, TYPE is
// "websocket", and the number of messages in both directions comes at the end,
// with "open" until the connection is closed:
//
//	14 101 GET api.example.com/live 3.4KB 12.0s websocket messages=25 open
//
// A failed exchange has one more column at the end. It holds the reason in
// double quotes, cut to 120 characters:
//
//	13 - GET api.example.com/v1/users 0B 12ms - error="connection refused"
package summary

import (
	"cmp"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/Prateeks16/trafficmcp/internal/store"
)

// maxText is the longest URL or error text in a line, in characters. Some URLs
// run to thousands of characters, and an agent pays for each one it reads.
const maxText = 120

// Line returns the summary of one session, without a newline at the end.
func Line(s store.Session) string {
	line := fmt.Sprintf("%d %s %s %s %s %s %s",
		s.ID,
		status(s.Status),
		column(s.Method),
		column(shorten(withoutScheme(s.URL))),
		Size(ReceivedBytes(s)),
		duration(s.Duration),
		column(SessionType(s)),
	)
	if s.TunnelReason != "" {
		line += fmt.Sprintf(" up=%s reason=%s", Size(s.RequestSize), column(s.TunnelReason))
		if s.Imported {
			line += " imported"
		}
	}
	if s.WebSocket != nil {
		line += fmt.Sprintf(" messages=%d", s.WebSocket.Sent+s.WebSocket.Received)
		if s.WebSocket.Open {
			line += " open"
		}
		if s.Imported {
			line += " imported"
		}
	}
	if s.Error != "" {
		// %q also escapes newlines, which keeps the summary on one line.
		line += fmt.Sprintf(" error=%q", shorten(s.Error))
	}
	return line
}

func status(code int) string {
	if code == 0 {
		return "-"
	}
	return fmt.Sprint(code)
}

// column makes text safe to use as one column. Servers and clients choose this
// text, and a space or newline in it would shift or fake the other columns.
func column(text string) string {
	safe := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || !unicode.IsPrint(r) {
			return '_'
		}
		return r
	}, text)
	return cmp.Or(safe, "-")
}

func withoutScheme(url string) string {
	if _, rest, found := strings.Cut(url, "://"); found {
		return rest
	}
	return url
}

func shorten(text string) string {
	// Count runes, not bytes, so that a cut never splits a character.
	runes := []rune(text)
	if len(runes) <= maxText {
		return text
	}
	return string(runes[:maxText-3]) + "..."
}

// Size writes a number of bytes the short way, such as "1.2KB".
func Size(bytes int64) string {
	if bytes < 1000 {
		return fmt.Sprintf("%dB", bytes)
	}
	value, unit := float64(bytes)/1000, "KB"
	for _, next := range []string{"MB", "GB"} {
		// 999.95 and up would be printed as "1000.0", so use the next unit.
		if value < 999.95 {
			break
		}
		value, unit = value/1000, next
	}
	return fmt.Sprintf("%.1f%s", value, unit)
}

func duration(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	return fmt.Sprintf("%.1fs", d.Seconds())
}

// ReceivedBytes is what came from the server: the body, or all the messages of a
// WebSocket connection.
func ReceivedBytes(s store.Session) int64 {
	if s.WebSocket != nil {
		return s.WebSocket.ReceivedBytes
	}
	return s.ResponseSize
}

// SessionType names the origin or kind of an exchange in the table.
func SessionType(s store.Session) string {
	if s.TunnelReason != "" {
		return "tunnel"
	}
	if s.WebSocket != nil {
		return "websocket"
	}
	if s.Imported {
		return "imported"
	}
	return Type(s.ResponseHeader.Get("Content-Type"))
}

// Type shortens a Content-Type header to one word:
// "application/problem+json; charset=utf-8" becomes "json".
func Type(header string) string {
	mediaType, _, _ := strings.Cut(header, ";")
	_, subtype, _ := strings.Cut(strings.ToLower(strings.TrimSpace(mediaType)), "/")
	if strings.HasSuffix(subtype, "+json") {
		return "json"
	}
	subtype, _, _ = strings.Cut(subtype, "+") // "svg+xml" becomes "svg"
	if subtype == "plain" {
		return "text"
	}
	return strings.TrimPrefix(subtype, "x-")
}
