package rules

import (
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/Prateeks16/trafficmcp/internal/hosts"
	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/secrets"
)

// Request is what rules look at.
type Request struct {
	Method string
	URL    *url.URL
	Header http.Header
}

// Active is a rule that is on, prepared for comparing it with many requests.
type Active struct {
	Rule
	host, port string // of Match.Host
	path       *regexp.Regexp

	// mask is set for the rules of agents, which are compared with the masked
	// request. Otherwise an agent could guess a secret one letter at a time, by
	// trying which rules match.
	mask *redact.Redactor
}

func activate(r Rule, mask *redact.Redactor) *Active {
	a := &Active{Rule: r}
	a.host, a.port = splitPort(r.Match.Host)
	a.path, _ = r.Match.pathPattern() // check has found it to be right
	if r.By == Agent {
		a.mask = mask
	}
	return a
}

// pathPattern returns nil if every path fits.
func (m *Match) pathPattern() (*regexp.Regexp, error) {
	switch {
	case m.PathRegex != "":
		return regexp.Compile(m.PathRegex)
	case m.Path != "":
		quoted := strings.ReplaceAll(regexp.QuoteMeta(m.Path), `\*`, `.*`)
		return regexp.Compile(`^(?s:` + quoted + `)$`)
	default:
		return nil, nil
	}
}

func (a *Active) matches(r Request) bool {
	return (a.Match.Method == "" || strings.EqualFold(a.Match.Method, r.Method)) &&
		a.matchesHost(hosts.Name(r.URL.Host), portOf(r.URL)) &&
		a.matchesPathAndHeader(r)
}

func (a *Active) matchesPathAndHeader(r Request) bool {
	if a.path == nil && a.Match.Header == "" {
		return true
	}
	mask := a.mask
	if mask != nil { // a path can have a secret of the headers in it, for example
		mask = mask.With(redact.NewSecrets(secrets.InHead(r.Header, mask, r.URL.String())))
	}
	return a.matchesPath(r.URL, mask) && a.matchesHeader(r.Header, mask)
}

func (a *Active) matchesHost(host, port string) bool {
	return a.Match.Host == "" || (hosts.Match(host, a.host) && (a.port == "" || a.port == port))
}

// portOf returns the port as a plain number, the way in which the system reads
// it: "08889" is 8889.
func portOf(address *url.URL) string {
	if port := address.Port(); port != "" {
		return strings.TrimLeft(port, "0")
	}
	if address.Scheme == "https" {
		return "443"
	}
	return "80"
}

func (a *Active) matchesPath(address *url.URL, mask *redact.Redactor) bool {
	if a.path == nil {
		return true
	}
	path := address.EscapedPath() // as in the list of requests
	if path == "" {
		path = "/"
	}
	if mask != nil {
		path = mask.Text(path)
	}
	return a.path.MatchString(path)
}

func (a *Active) matchesHeader(header http.Header, mask *redact.Redactor) bool {
	if a.Match.Header == "" {
		return true
	}
	wanted := strings.ToLower(a.Match.HeaderContains)
	for _, value := range header.Values(a.Match.Header) {
		if mask != nil {
			value = mask.Header(a.Match.Header, value)
		}
		if strings.Contains(strings.ToLower(value), wanted) {
			return true
		}
	}
	return false
}

// MatchesStatus reports whether the rule is for a response with this status.
func (a *Active) MatchesStatus(status int) bool {
	want := a.Match.Status
	if class, ok := strings.CutSuffix(want, "xx"); ok {
		return status/100 == int(class[0]-'0')
	}
	return want == "" || want == strconv.Itoa(status)
}

// Answers reports whether the rule answers requests itself.
func (a *Active) Answers() bool { return a.Actions.answers() }

// Remote returns the address that the rule sends a request to, or nil.
func (a *Active) Remote(asked *url.URL) *url.URL {
	if a.Actions.MapRemote == "" {
		return nil
	}
	target, err := parseRemote(a.Actions.MapRemote)
	if err != nil {
		return nil // cannot happen after check
	}
	out := *asked
	out.Scheme, out.Host = target.Scheme, target.Host
	if prefix := strings.TrimSuffix(target.EscapedPath(), "/"); prefix != "" {
		out.RawPath = prefix + asked.EscapedPath()
		out.Path, _ = url.PathUnescape(out.RawPath)
	}
	return &out
}
