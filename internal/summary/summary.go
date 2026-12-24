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
// If a rule had a part in it, that comes next: "rule" if it changed something, or
// "rule=mock", "rule=file" and "rule=block" if it gave the answer itself, and no
// server has seen the request. "replay=12" is for a request that an agent has
// sent again, with the ID of the original. "sent=12" is for one that the user has
// sent from the web UI, or only "sent" if it has no original:
//
//	15 500 GET api.example.com/v1/users 17B 1ms json rule=mock
//
// "rule=manual" means that the user has written the answer by hand, at a
// breakpoint. "edited=request", "edited=response" or "edited=both" is for what
// they have changed there. While an exchange waits, it has "waiting=request" or
// "waiting=response", and after that "unfinished" until its end is known. DURATION
// is without the time that it waited:
//
//	16 - POST api.example.com/v1/orders 0B 2ms - rule waiting=request
//
// "slowed" means that the exchange went over the simulated slow network of
// trafficmcp, so DURATION says little about the server:
//
//	17 200 GET api.example.com/v1/users 1.2KB 2.1s json slowed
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
	switch mark := RuleMark(s); mark {
	case "":
	case RuleChanged:
		line += " rule"
	default:
		line += " rule=" + mark
	}
	if s.Replay != nil {
		word := " replay"
		if s.Replay.ByUser {
			word = " sent"
		}
		line += word
		if s.Replay.Of != 0 { // unknown for an imported one
			line += fmt.Sprintf("=%d", s.Replay.Of)
		}
	}
	if at := s.Breakpoint; at != nil {
		if at.Edited != "" {
			line += " edited=" + at.Edited
		}
		if at.Waits != "" {
			line += " waiting=" + at.Waits
		} else if at.Open {
			line += " unfinished"
		}
	}
	if s.Slowed != nil {
		line += " slowed"
	}
	if s.Error != "" {
		// %q also escapes newlines, which keeps the summary on one line.
		line += fmt.Sprintf(" error=%q", shorten(s.Error))
	}
	return line
}

// RuleChanged is the RuleMark of an exchange that a rule took part in, while the
// server gave the answer.
const RuleChanged = "changed"

// RuleMark says in one word what rules did: mock, file, block or changed. It is
// "" if there was no rule.
func RuleMark(s store.Session) string {
	if len(s.Rules) > 0 {
		return cmp.Or(s.Answer, RuleChanged)
	}
	return s.Answer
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
