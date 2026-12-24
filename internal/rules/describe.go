package rules

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/summary"
)

// This file writes rules as short texts, for lists in the web UI and for agents.

// When says which requests a rule is for: "POST api.example.com/login". With a
// redactor, the value of a header is masked.
func (r Rule) When(mask *redact.Redactor) string {
	m := r.Match
	if mask != nil {
		m.HeaderContains = mask.Header(m.Header, m.HeaderContains)
	}
	words := []string{strings.TrimSpace(m.Method + " " + m.Host + m.Path)}
	if words[0] == "" {
		words[0] = "every request"
	}
	if m.PathRegex != "" {
		words = append(words, "with a path like "+m.PathRegex)
	}
	if m.Header != "" {
		words = append(words, "with the header "+m.Header)
	}
	if m.HeaderContains != "" {
		words = append(words, fmt.Sprintf("that contains %q", m.HeaderContains))
	}
	if m.Status != "" {
		words = append(words, "if the status is "+m.Status)
	}
	return strings.Join(words, " ")
}

// Then says what a rule does: "answers 200, application/json, 34B". With a
// redactor, the values of headers are masked.
func (r Rule) Then(mask *redact.Redactor) string {
	a := r.Actions
	var parts []string
	if a.DelayMS > 0 {
		parts = append(parts, fmt.Sprintf("waits %dms", a.DelayMS))
	}
	if a.Mock != nil {
		body := a.Mock.content()
		kind := newHeader(a.Mock.Headers).Get("Content-Type")
		if kind == "" && len(body) > 0 {
			kind = TypeOf(body)
		}
		answer := fmt.Sprintf("answers %d, %s", a.Mock.Status, summary.Size(int64(len(body))))
		if short := summary.Type(kind); short != "" {
			answer += " " + short
		}
		parts = append(parts, answer)
	}
	if a.MapLocal != nil {
		parts = append(parts, "answers with the file "+a.MapLocal.File)
	}
	if a.Block {
		parts = append(parts, "blocks it with 403")
	}
	if a.MapRemote != "" {
		parts = append(parts, "sends it to "+a.MapRemote)
	}
	parts = append(parts, describeHeaders("request", a.SetRequestHeaders, a.RemoveRequestHeaders, mask)...)
	parts = append(parts, describeEdits("request", a.ReplaceInRequest)...)
	parts = append(parts, describeHeaders("response", a.SetResponseHeaders, a.RemoveResponseHeaders, mask)...)
	parts = append(parts, describeEdits("response", a.ReplaceInResponse)...)
	if a.Pause != nil {
		what := map[string]string{"request": "the request", "response": "the response", "both": "the request and the response"}[a.Pause.At]
		parts = append(parts, fmt.Sprintf("pauses %s, for at most %s", what, minutes(a.Pause.LimitSeconds)))
	}
	return strings.Join(parts, ", ")
}

func minutes(seconds int) string {
	if seconds%60 == 0 {
		return fmt.Sprintf("%dmin", seconds/60)
	}
	return fmt.Sprintf("%ds", seconds)
}

func describeHeaders(kind string, set []Header, remove []string, mask *redact.Redactor) []string {
	var parts []string
	for _, h := range set {
		if mask != nil {
			h.Value = mask.Header(h.Name, h.Value)
		}
		parts = append(parts, fmt.Sprintf("sets the %s header %s: %s", kind, h.Name, h.Value))
	}
	for _, name := range remove {
		parts = append(parts, fmt.Sprintf("removes the %s header %s", kind, name))
	}
	return parts
}

func describeEdits(kind string, edits []redact.Replacement) []string {
	switch len(edits) {
	case 0:
		return nil
	case 1:
		return []string{"replaces a text in the " + kind + " body"}
	default:
		return []string{fmt.Sprintf("replaces %d texts in the %s body", len(edits), kind)}
	}
}

// usualName is for a rule that nobody gave a name.
func (r Rule) usualName() string {
	verb := "Change"
	switch a := r.Actions; {
	case a.Mock != nil:
		verb = "Mock"
	case a.MapLocal != nil:
		verb = "File for"
	case a.Block:
		verb = "Block"
	case a.MapRemote != "":
		verb = "Redirect"
	case a.Pause != nil && !a.changesRequest() && !a.changesResponse():
		verb = "Pause"
	case a.DelayMS > 0 && !a.changesRequest() && !a.changesResponse():
		verb = "Delay"
	}
	r.Match.HeaderContains = "" // can be a secret, and names are shown to agents
	name := []rune(strings.Map(func(c rune) rune {
		if !unicode.IsPrint(c) {
			return -1 // leave out what a name cannot have
		}
		return c
	}, verb+" "+r.When(nil)))
	if len(name) > maxName {
		return string(name[:maxName-3]) + "..."
	}
	return string(name)
}
