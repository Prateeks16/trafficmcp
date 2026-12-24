// Package compare finds the differences between two captured exchanges, for the
// question why one of them worked and the other did not.
//
// The two can come from anywhere, so the work has limits: no body is compared
// beyond its first 4 MB, and only so many differences are listed. A Result says
// what was left out.
package compare

import (
	"cmp"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/store"
	"github.com/Prateeks16/trafficmcp/internal/summary"
)

// Result has what two exchanges, A and B, have in common and what not.
type Result struct {
	Facts    []Row // everything but headers and bodies
	Request  Message
	Response Message
}

// Row is one thing that both can have, such as a header.
type Row struct {
	Name string
	A, B string // what to show, so two secrets can look the same and still differ
	Same bool
	Only string // "a" or "b" if the other one does not have it at all
}

// Message is a request or a response.
type Message struct {
	Headers []Row // sorted by name
	Body    Body
}

// Masks hide secrets in what a Result shows, in what comes from A and from B. Without
// them, everything is shown. Each knows the secrets of its own exchange, and those of
// the other one, see Redactor.WithOthers.
type Masks struct{ A, B *redact.Redactor }

// Sessions compares two exchanges.
//
// The comparison itself goes by the captured values. So it tells whether two masked
// values are the same, but never what they are. That has to be all that it tells. An
// agent can write one of the two itself, and if the answer changed with each letter
// that is right, it could guess a secret letter by letter. So a masked value is never
// taken apart (see View.Splits), and it is compared only as a whole.
func Sessions(a, b store.Session, masks Masks) Result {
	return Result{
		Facts:    facts(a, b, masks),
		Request:  message(a, b, true, masks),
		Response: message(a, b, false, masks),
	}
}

func message(a, b store.Session, request bool, masks Masks) Message {
	headerA, headerB := a.ResponseHeader, b.ResponseHeader
	if request {
		headerA, headerB = a.RequestHeader, b.RequestHeader
	}
	return Message{Headers: headers(headerA, headerB, masks), Body: bodies(a, b, request, masks)}
}

func facts(a, b store.Session, masks Masks) []Row {
	text := func(text string, mask *redact.Redactor) string {
		if mask == nil {
			return text
		}
		return mask.Text(text)
	}
	rows := []Row{newRow("Method", a.Method, b.Method)}
	rows = append(rows, addresses(a.URL, b.URL, masks)...)
	add := func(name, a, b string) {
		if a != "" || b != "" {
			rows = append(rows, Row{Name: name, A: text(a, masks.A), B: text(b, masks.B), Same: a == b})
		}
	}
	add("Status", status(a), status(b))
	add("Error", a.Error, b.Error)
	rows = append(rows, times(a.Duration, b.Duration))
	add("Size", size(a), size(b))
	add("Protocol", a.Proto, b.Proto)
	add("Program", a.Sender.Process().Name, b.Sender.Process().Name)
	add("Rules", ruleNames(a), ruleNames(b))
	add("Answered by", a.Answer, b.Answer)
	add("Simulated network", networkName(a), networkName(b))
	add("Tunnel", a.TunnelReason, b.TunnelReason)
	add("Messages", messages(a), messages(b))
	return rows
}

func newRow(name, a, b string) Row { return Row{Name: name, A: a, B: b, Same: a == b} }

func status(s store.Session) string {
	if s.Status == 0 {
		return "no answer"
	}
	return strings.TrimSpace(fmt.Sprintf("%d %s", s.Status, http.StatusText(s.Status)))
}

func size(s store.Session) string { return summary.Size(summary.ReceivedBytes(s)) }

func ruleNames(s store.Session) string {
	var names []string
	for _, use := range s.Rules {
		names = append(names, use.Name)
	}
	return strings.Join(names, ", ")
}

func networkName(s store.Session) string {
	if s.Slowed == nil {
		return ""
	}
	return s.Slowed.Network
}

func messages(s store.Session) string {
	if s.WebSocket == nil {
		return ""
	}
	return fmt.Sprintf("%d sent, %d received", s.WebSocket.Sent, s.WebSocket.Received)
}

// times never differ by chance alone: no two exchanges take equally long. So only a
// large difference counts.
func times(a, b time.Duration) Row {
	short, long := min(a, b), max(a, b)
	return Row{
		Name: "Time", A: a.Round(time.Millisecond).String(), B: b.Round(time.Millisecond).String(),
		Same: long < 2*short || long-short < 100*time.Millisecond,
	}
}

// addresses compares the server and the path, and then each parameter.
func addresses(a, b string, masks Masks) []Row {
	partsA, partsB := splitURL(a, masks.A), splitURL(b, masks.B)
	rows := []Row{
		{"Server", partsA.server, partsB.server, partsA.rawServer == partsB.rawServer, ""},
		{"Path", partsA.path, partsB.path, partsA.rawPath == partsB.rawPath, ""},
	}
	return append(rows, match(partsA.query, partsB.query)...)
}

// address is a URL in parts, as captured and as shown.
type address struct {
	rawServer, server string
	rawPath, path     string
	query             []value
}

func splitURL(raw string, mask *redact.Redactor) address {
	view := mask.ViewURL(raw)
	start := 0
	if scheme := strings.Index(raw, "://"); scheme >= 0 {
		start = scheme + len("://")
	}
	pathAt := indexOutside(raw, "/?#", start, len(raw), view)
	end := indexOutside(raw, "#", pathAt, len(raw), view)
	queryAt := indexOutside(raw, "?", pathAt, end, view)
	return address{
		rawServer: raw[:pathAt], server: view.Show(0, pathAt),
		rawPath: raw[pathAt:queryAt], path: view.Show(pathAt, queryAt),
		query: parameters(raw, view, min(queryAt+1, end), end, "?"),
	}
}

// value is one of possibly many with the same name.
type value struct {
	name       string // as captured, because two masked names can look the same
	shownName  string
	raw, shown string
}

// maxFields is far more than a query, a form or a list of cookies has. What follows
// counts as one field.
const maxFields = 10_000

// parameters reads "a=1&b=2" from text[start:end].
func parameters(text string, view redact.View, start, end int, prefix string) []value {
	var found []value
	for start < end {
		if len(found) == maxFields {
			const rest = " all other fields" // no name starts with a space
			return append(found, value{rest, prefix + rest, text[start:end], view.Show(start, end)})
		}
		stop := indexOutside(text, "&", start, end, view)
		nameEnd := indexOutside(text, "=", start, stop, view)
		valueAt := min(nameEnd+1, stop)
		found = append(found, value{text[start:nameEnd], prefix + view.Show(start, nameEnd), text[valueAt:stop], view.Show(valueAt, stop)})
		start = stop + 1
	}
	return found
}

func headers(a, b http.Header, masks Masks) []Row {
	rows := match(headerValues(a, masks.A), headerValues(b, masks.B))
	slices.SortStableFunc(rows, func(a, b Row) int { return cmp.Compare(a.Name, b.Name) })
	return rows
}

func headerValues(header http.Header, mask *redact.Redactor) []value {
	var found []value
	for name, values := range header {
		for _, raw := range values {
			parts := []string{raw}
			if name == "Cookie" { // so that one cookie of many can differ
				parts = strings.SplitN(raw, ";", maxFields)
			}
			for _, part := range parts {
				found = append(found, headerValue(name, strings.TrimSpace(part), mask))
			}
		}
	}
	return found
}

func headerValue(name, raw string, mask *redact.Redactor) value {
	shown := raw
	if mask != nil {
		shown = mask.Header(name, raw)
	}
	if cookie, _, found := strings.Cut(shown, "="); name == "Cookie" && found {
		return value{name + " " + cookie, name + " " + cookie, raw, strings.TrimPrefix(shown, cookie+"=")}
	}
	return value{name, name, raw, shown}
}

// match brings the values of the same name together. The order of the names is that
// of a, and then that of b.
func match(a, b []value) []Row {
	type pair struct {
		name       string
		rawA, rawB []string
		a, b       []string
	}
	var pairs []*pair
	byName := make(map[string]*pair)
	find := func(v value) *pair {
		if byName[v.name] == nil {
			byName[v.name] = &pair{name: v.shownName}
			pairs = append(pairs, byName[v.name])
		}
		return byName[v.name]
	}
	for _, v := range a {
		p := find(v)
		p.rawA, p.a = append(p.rawA, v.raw), append(p.a, v.shown)
	}
	for _, v := range b {
		p := find(v)
		p.rawB, p.b = append(p.rawB, v.raw), append(p.b, v.shown)
	}
	rows := make([]Row, 0, len(pairs))
	for _, p := range pairs {
		row := Row{Name: p.name, A: strings.Join(p.a, "\n"), B: strings.Join(p.b, "\n"), Same: slices.Equal(p.rawA, p.rawB)}
		switch {
		case len(p.b) == 0:
			row.Only = "a"
		case len(p.a) == 0:
			row.Only = "b"
		}
		rows = append(rows, row)
	}
	return rows
}
