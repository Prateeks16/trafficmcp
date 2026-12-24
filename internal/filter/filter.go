// Package filter is the small language that selects sessions. A filter is a
// list of terms, separated by spaces, and a session has to match all of them:
//
//	users              the URL contains "users" (upper and lower case are equal)
//	host:example.com   the host is example.com or ends in .example.com
//	status:404         this status; also 4xx, >=400, >399, <300 and <=299
//	method:POST        this method
//	type:json          this type, as in the TYPE column of package summary
//	type:model         a call to a language model, see package modelapi
//	process:node       the name of the program that sent it contains "node"
//	error              the exchange failed
//	rule               a rule changed it or answered it
//	-host:google.com   a minus in front of any term turns it around
//
// A failed exchange without a status matches no status term. An empty filter
// matches everything.
package filter

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/Prateeks16/trafficmcp/internal/modelapi"
	"github.com/Prateeks16/trafficmcp/internal/store"
	"github.com/Prateeks16/trafficmcp/internal/summary"
)

// Filter is a parsed filter. The zero value matches everything.
type Filter struct {
	terms []term
}

// term reports whether a session matches one part of a filter.
type term func(store.Session) bool

// Parse reads a filter. The error says which term is wrong, and why.
func Parse(text string) (Filter, error) {
	var f Filter
	for _, word := range strings.Fields(text) {
		positive, negated := strings.CutPrefix(word, "-")
		matches, err := parseTerm(positive)
		if err != nil {
			return Filter{}, fmt.Errorf("filter term %q: %w", word, err)
		}
		if negated {
			f.terms = append(f.terms, func(s store.Session) bool { return !matches(s) })
		} else {
			f.terms = append(f.terms, matches)
		}
	}
	return f, nil
}

// Match reports whether the session matches every term.
func (f Filter) Match(s store.Session) bool {
	for _, matches := range f.terms {
		if !matches(s) {
			return false
		}
	}
	return true
}

func parseTerm(word string) (term, error) {
	key, value, hasKey := strings.Cut(word, ":")
	switch {
	case word == "error":
		return func(s store.Session) bool { return s.Error != "" }, nil
	case word == "rule":
		return func(s store.Session) bool { return summary.RuleMark(s) != "" }, nil
	case word == "" || (hasKey && value == ""):
		return nil, errors.New("it is incomplete")
	case !hasKey:
		return func(s store.Session) bool { return containsFold(s.URL, word) }, nil
	}

	switch key {
	case "host":
		return func(s store.Session) bool { return matchesHost(s.URL, value) }, nil
	case "status":
		return parseStatus(value)
	case "method":
		return func(s store.Session) bool { return strings.EqualFold(s.Method, value) }, nil
	case "type":
		if strings.EqualFold(value, "model") {
			return modelapi.Is, nil
		}
		return func(s store.Session) bool {
			return strings.EqualFold(summary.SessionType(s), value) ||
				strings.EqualFold(summary.Type(s.ResponseHeader.Get("Content-Type")), value)
		}, nil
	case "process":
		return func(s store.Session) bool { return containsFold(s.Sender.Process().Name, value) }, nil
	default:
		return nil, fmt.Errorf("unknown key %q (the keys are host, status, method, type and process; words without a colon search in the URL)", key)
	}
}

func containsFold(text, part string) bool {
	return strings.Contains(strings.ToLower(text), strings.ToLower(part))
}

// matchesHost compares whole labels from the end, so that example.com matches
// api.example.com but not badexample.com.
func matchesHost(url, want string) bool {
	host := "." + strings.ToLower(hostOf(url))
	return strings.HasSuffix(host, "."+strings.ToLower(strings.TrimPrefix(want, ".")))
}

// hostOf takes the host out of a URL. It does not use url.Parse, because that
// rejects the plain "host:port" which the store has for failed connections.
func hostOf(url string) string {
	if _, rest, found := strings.Cut(url, "://"); found {
		url = rest
	}
	if end := strings.IndexAny(url, "/?#"); end >= 0 {
		url = url[:end]
	}
	url = url[strings.LastIndex(url, "@")+1:] // drops "user:password@"
	if host, _, err := net.SplitHostPort(url); err == nil {
		return host
	}
	return url
}

func parseStatus(value string) (term, error) {
	// The longer operators come first, or ">" would match the start of ">=".
	for _, operator := range []string{">=", "<=", ">", "<"} {
		digits, found := strings.CutPrefix(value, operator)
		if !found {
			continue
		}
		limit, err := parseCode(digits)
		if err != nil {
			return nil, err
		}
		return statusTerm(func(status int) bool { return compare(status, operator, limit) }), nil
	}

	// 4xx means 400 to 499.
	if len(value) == 3 && strings.EqualFold(value[1:], "xx") && value[0] >= '1' && value[0] <= '5' {
		class := int(value[0] - '0')
		return statusTerm(func(status int) bool { return status/100 == class }), nil
	}
	code, err := parseCode(value)
	if err != nil {
		return nil, err
	}
	return statusTerm(func(status int) bool { return status == code }), nil
}

// statusTerm makes a term that never matches a session without a status.
func statusTerm(matches func(status int) bool) term {
	return func(s store.Session) bool { return s.Status != 0 && matches(s.Status) }
}

func parseCode(digits string) (int, error) {
	code, err := strconv.Atoi(digits)
	if err != nil || code < 100 || code > 599 {
		return 0, fmt.Errorf("%q is not a status (use 404, 4xx or >=400)", digits)
	}
	return code, nil
}

func compare(status int, operator string, limit int) bool {
	switch operator {
	case ">=":
		return status >= limit
	case "<=":
		return status <= limit
	case ">":
		return status > limit
	default:
		return status < limit
	}
}
