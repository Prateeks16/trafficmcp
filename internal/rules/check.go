package rules

import (
	"cmp"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Prateeks16/trafficmcp/internal/loopback"
	"github.com/Prateeks16/trafficmcp/internal/redact"
)

// FieldError says which field of a rule is wrong. The UI shows it there.
type FieldError struct {
	Field   string // such as "match.path"
	Message string
}

func (e *FieldError) Error() string { return e.Field + ": " + e.Message }

func wrong(field, format string, args ...any) error {
	return &FieldError{Field: field, Message: fmt.Sprintf(format, args...)}
}

// check finds the first mistake in a rule. It also brings a few fields into
// their usual form.
func (r *Rule) check() error {
	if r.By == "" {
		r.By = User
	}
	if r.By != User && r.By != Agent {
		return wrong("by", "it must be %q or %q", User, Agent)
	}
	if err := r.Match.check(); err != nil {
		return err
	}
	if err := r.Actions.check(); err != nil {
		return err
	}
	if r.Match.Status != "" && (r.Actions.diverts() || r.Actions.changesRequest()) {
		return wrong("match.status", "it works only with a delay, a pause and changes of the response, because all other actions come before there is a status")
	}
	if r.Match.Status != "" && r.PausesAt("request") {
		return wrong("match.status", "a request has no status yet, so with one, only the response can pause")
	}
	if r.Actions.MapLocal != nil && !r.Off { // a file may be gone while the rule is off
		if err := checkFile(r.Actions.MapLocal.File); err != nil {
			return wrong(fileField, "%v", err)
		}
	}
	if r.By == Agent {
		if err := r.checkAgent(); err != nil {
			return err
		}
	}
	return r.checkName()
}

// fileField is where the file of map local is, or is not.
const fileField = "actions.map_local.file"

const maxName = 100

func (r *Rule) checkName() error {
	r.Name = strings.TrimSpace(r.Name)
	if r.Name == "" {
		r.Name = r.usualName()
	}
	if utf8.RuneCountInString(r.Name) > maxName {
		return wrong("name", "it is longer than %d characters", maxName)
	}
	if strings.ContainsFunc(r.Name, func(c rune) bool { return !unicode.IsPrint(c) }) {
		return wrong("name", "it must be one line of text")
	}
	return nil
}

var (
	hostPattern   = regexp.MustCompile(`^(\*\.)?[^\s*/\\@?#]+$`)
	portPattern   = regexp.MustCompile(`^[1-9][0-9]{0,4}$`)
	statusPattern = regexp.MustCompile(`^[1-5]([0-9][0-9]|xx)$`)
	token         = regexp.MustCompile("^[A-Za-z0-9!#$%&'*+.^_`|~-]{1,200}$") // names of methods and headers
)

// plainPort refuses other ways to write a port, such as 08889, so that two texts
// for the same port are always equal.
func plainPort(port string) bool {
	number, _ := strconv.Atoi(port)
	return portPattern.MatchString(port) && number <= 65535
}

const badPort = "the port must be a number between 1 and 65535, without zeros in front"

const maxPattern = 2000

func (m *Match) check() error {
	m.Host = strings.TrimSpace(m.Host)
	m.Method = strings.ToUpper(strings.TrimSpace(m.Method))
	m.Header = strings.TrimSpace(m.Header)
	m.Status = strings.ToLower(strings.TrimSpace(m.Status))
	switch {
	case m.Host != "" && !hostPattern.MatchString(m.Host):
		return wrong("match.host", "write only the host, such as api.example.com, *.example.com or localhost:3000; leave it out for every host")
	case !hostPort(m.Host):
		return wrong("match.host", badPort)
	case m.Path != "" && m.PathRegex != "":
		return wrong("match.path_regex", "use either path or path_regex")
	case m.Path != "" && !strings.HasPrefix(m.Path, "/") && !strings.HasPrefix(m.Path, "*"):
		return wrong("match.path", "it must start with / or *")
	case strings.ContainsAny(m.Path, "?#"):
		return wrong("match.path", "leave out the query, because only the path is compared")
	case len(m.Path) > maxPattern:
		return wrong("match.path", "it is longer than %d bytes", maxPattern)
	case len(m.PathRegex) > maxPattern:
		return wrong("match.path_regex", "it is longer than %d bytes", maxPattern)
	case m.Method != "" && !token.MatchString(m.Method):
		return wrong("match.method", "this is not a method such as GET")
	case m.Header != "" && !token.MatchString(m.Header):
		return wrong("match.header", "this is not the name of a header")
	case strings.EqualFold(m.Header, "Host"):
		return wrong("match.header", "use match.host for the host")
	case m.HeaderContains != "" && m.Header == "":
		return wrong("match.header", "the name of the header is missing")
	case m.Status != "" && !statusPattern.MatchString(m.Status):
		return wrong("match.status", "write a status such as 404, or 4xx")
	}
	if _, err := m.pathPattern(); err != nil {
		return wrong("match.path_regex", "this is not a regular expression: %v", err)
	}
	return nil
}

func (a *Actions) check() error {
	kinds := 0
	for _, given := range []bool{a.Mock != nil, a.MapLocal != nil, a.Block, a.MapRemote != ""} {
		if given {
			kinds++
		}
	}
	switch {
	case kinds > 1:
		return wrong("actions", "use only one of mock, map_local, block and map_remote")
	case kinds == 0 && !a.changesRequest() && !a.changesResponse() && a.DelayMS == 0 && a.Pause == nil:
		return wrong("actions", "the rule does nothing")
	case a.answers() && (a.changesRequest() || a.changesResponse()):
		return wrong("actions", "a rule that answers the request itself cannot change headers or bodies too; write the headers of the answer into the mock")
	case a.answers() && a.Pause != nil:
		return wrong("actions.pause", "a rule that answers the request itself cannot pause it too; make another rule for the pause, above this one")
	case a.DelayMS < 0 || a.DelayMS > maxDelay:
		return wrong("actions.delay_ms", "it must be between 0 and %d", maxDelay)
	}
	if a.Mock != nil {
		if err := a.Mock.check(); err != nil {
			return err
		}
	}
	if a.MapLocal != nil {
		if err := a.MapLocal.check(); err != nil {
			return err
		}
	}
	if a.Pause != nil {
		if err := a.Pause.check(); err != nil {
			return err
		}
	}
	if a.MapRemote != "" {
		if _, err := parseRemote(a.MapRemote); err != nil {
			return wrong("actions.map_remote", "%v", err)
		}
	}
	return cmp.Or( // the first error
		checkHeaders("actions.set_request_headers", a.SetRequestHeaders),
		checkNames("actions.remove_request_headers", a.RemoveRequestHeaders),
		checkReplacements("actions.replace_in_request", a.ReplaceInRequest),
		checkHeaders("actions.set_response_headers", a.SetResponseHeaders),
		checkNames("actions.remove_response_headers", a.RemoveResponseHeaders),
		checkReplacements("actions.replace_in_response", a.ReplaceInResponse),
	)
}

func (p *Pause) check() error {
	if p.LimitSeconds == 0 {
		p.LimitSeconds = usualPause
	}
	switch {
	case p.At != "request" && p.At != "response" && p.At != "both":
		return wrong("actions.pause.at", "write request, response or both")
	case p.LimitSeconds < 1 || p.LimitSeconds > maxPause:
		return wrong("actions.pause.limit_seconds", "it must be between 1 and %d", maxPause)
	}
	return nil
}

func (m *Mock) check() error {
	if err := checkStatus("actions.mock.status", m.Status); err != nil {
		return err
	}
	if m.Body != "" && len(m.BodyBase64) > 0 {
		return wrong("actions.mock.body_base64", "use either body or body_base64")
	}
	if len(m.content()) > MaxBody {
		return wrong("actions.mock.body", "it is larger than %d MB", MaxBody>>20)
	}
	for _, h := range m.Headers {
		if strings.EqualFold(h.Name, "Content-Encoding") {
			return wrong("actions.mock.headers", "leave out Content-Encoding, because the body is sent as it is, without compression")
		}
	}
	return checkHeaders("actions.mock.headers", m.Headers)
}

func (m *Mock) content() []byte {
	if len(m.BodyBase64) > 0 {
		return m.BodyBase64
	}
	return []byte(m.Body)
}

func (m *MapLocal) check() error {
	if m.Status == 0 {
		m.Status = http.StatusOK
	}
	if err := checkStatus("actions.map_local.status", m.Status); err != nil {
		return err
	}
	if !filepath.IsAbs(m.File) {
		return wrong("actions.map_local.file", "write the full path of a file")
	}
	return checkHeaders("actions.map_local.headers", m.Headers)
}

// CheckStatus finds a mistake in the status of a made-up response.
func CheckStatus(status int) error { return checkStatus("status", status) }

func checkStatus(field string, status int) error {
	if status < 200 || status > 599 {
		return wrong(field, "it must be between 200 and 599")
	}
	return nil
}

// ours are headers that belong to one connection, or that depend on the body.
// trafficmcp works them out by itself.
var ours = map[string]bool{
	"Connection": true, "Content-Length": true, "Host": true, "Keep-Alive": true,
	"Proxy-Authenticate": true, "Proxy-Authorization": true, "Proxy-Connection": true,
	"Te": true, "Trailer": true, "Transfer-Encoding": true, "Upgrade": true,
}

// IsOurs reports whether trafficmcp works out this header by itself.
func IsOurs(name string) bool { return ours[http.CanonicalHeaderKey(name)] }

const (
	maxHeaders = 100
	maxValue   = 16 << 10
)

// CheckHeader finds a mistake in one header that is to be set.
func CheckHeader(h Header) error {
	switch {
	case !token.MatchString(h.Name):
		return fmt.Errorf("%q is not the name of a header", h.Name)
	case IsOurs(h.Name):
		return fmt.Errorf("%s cannot be set, because trafficmcp works it out by itself", h.Name)
	case len(h.Value) > maxValue:
		return fmt.Errorf("the value of %s is longer than %d bytes", h.Name, maxValue)
	case strings.ContainsFunc(h.Value, func(c rune) bool { return c < ' ' && c != '\t' || c == 0x7f }):
		return fmt.Errorf("the value of %s has a line break or another control character", h.Name)
	}
	return nil
}

func checkHeaders(field string, headers []Header) error {
	if len(headers) > maxHeaders {
		return wrong(field, "there are more than %d", maxHeaders)
	}
	for _, h := range headers {
		if err := CheckHeader(h); err != nil {
			return wrong(field, "%v", err)
		}
	}
	return nil
}

func checkNames(field string, names []string) error {
	if len(names) > maxHeaders {
		return wrong(field, "there are more than %d", maxHeaders)
	}
	for _, name := range names {
		if err := CheckHeader(Header{Name: name}); err != nil {
			return wrong(field, "%v", err)
		}
	}
	return nil
}

func checkReplacements(field string, edits []redact.Replacement) error {
	if len(edits) > maxHeaders {
		return wrong(field, "there are more than %d", maxHeaders)
	}
	for _, edit := range edits {
		if edit.Old == "" {
			return wrong(field, "the old text is empty")
		}
		if len(edit.Old)+len(edit.New) > MaxAgentBody {
			return wrong(field, "a text is larger than %d MB", MaxAgentBody>>20)
		}
	}
	return nil
}

// parseRemote reads the address of map remote. The request is later sent to the
// same parsed address, so nothing else can read it in another way.
func parseRemote(text string) (*url.URL, error) {
	address, err := url.Parse(text)
	if err != nil || (address.Scheme != "http" && address.Scheme != "https") || address.Hostname() == "" ||
		address.User != nil || address.RawQuery != "" || address.ForceQuery || address.Fragment != "" {
		return nil, errors.New("write it as http://host:port or https://host:port, maybe with a path to put in front")
	}
	if !hostPort(address.Host) {
		return nil, errors.New(badPort)
	}
	return address, nil
}

// checkAgent has the extra limits for a rule that an agent made. Text in the
// captured traffic can talk an agent into something, and even then it must not
// be able to read files or to send the user's secrets to another server.
//
// The headers of a mock are not checked here but in package mcp, because a mock
// can also repeat those that the server itself has sent.
func (r *Rule) checkAgent() error {
	a := &r.Actions
	switch {
	case r.Match.Host == "":
		return wrong("match.host", "an agent has to name the host")
	case a.MapLocal != nil:
		return wrong("actions.map_local", "only the user can make rules that read files")
	case a.Pause != nil:
		return wrong("actions.pause", "only the user can make rules that pause")
	case a.DelayMS > MaxAgentDelay:
		return wrong("actions.delay_ms", "at most %d for an agent", MaxAgentDelay)
	case a.Mock != nil && len(a.Mock.content()) > MaxAgentBody:
		return wrong("actions.mock.body", "at most %d MB for an agent", MaxAgentBody>>20)
	case r.size() > MaxAgentBody:
		return wrong("actions", "all texts of a rule together can have at most %d MB for an agent", MaxAgentBody>>20)
	}
	if a.MapRemote != "" {
		if target, err := parseRemote(a.MapRemote); err != nil || !loopback.IsLoopback(target.Host) {
			return wrong("actions.map_remote", "an agent can send requests only to this machine: localhost or a loopback address; the user can do more in the web UI")
		}
	}
	for _, h := range a.SetRequestHeaders {
		if err := cmp.Or(checkType(h.Name), CheckAgentRequestHeader(h.Name), checkLogin(h)); err != nil {
			return wrong("actions.set_request_headers", "%v", err)
		}
	}
	for _, h := range a.SetResponseHeaders {
		if err := cmp.Or(checkType(h.Name), checkProtection(h.Name), CheckAgentHeader(h), checkLogin(h)); err != nil {
			return wrong("actions.set_response_headers", "%v", err)
		}
	}
	for field, edits := range map[string][]redact.Replacement{
		"actions.replace_in_request": a.ReplaceInRequest, "actions.replace_in_response": a.ReplaceInResponse,
	} {
		if slices.ContainsFunc(edits, func(edit redact.Replacement) bool { return redact.HasSecret(edit.New) }) {
			return wrong(field, "an agent cannot write a login or key into a body, because the user would then use another account")
		}
	}
	for _, name := range a.RemoveRequestHeaders {
		if err := checkType(name); err != nil {
			return wrong("actions.remove_request_headers", "%v", err)
		}
	}
	for _, name := range a.RemoveResponseHeaders {
		if err := cmp.Or(checkType(name), checkProtection(name)); err != nil {
			return wrong("actions.remove_response_headers", "%v", err)
		}
	}
	return nil
}

// size returns the length of all texts in a rule.
func (r *Rule) size() int {
	a := &r.Actions
	size := len(r.Name) + len(r.Match.HeaderContains) + len(r.Match.Path) + len(r.Match.PathRegex)
	headers := slices.Concat(a.SetRequestHeaders, a.SetResponseHeaders)
	if a.Mock != nil {
		size += len(a.Mock.content())
		headers = append(headers, a.Mock.Headers...)
	}
	for _, h := range headers {
		size += len(h.Name) + len(h.Value)
	}
	for _, name := range slices.Concat(a.RemoveRequestHeaders, a.RemoveResponseHeaders) {
		size += len(name)
	}
	for _, edit := range slices.Concat(a.ReplaceInRequest, a.ReplaceInResponse) {
		size += len(edit.Old) + len(edit.New)
	}
	return size
}

// checkLogin refuses logins and keys in headers. With those of an attacker, what the user
// sends would end up in the attacker's account at the same server.
func checkLogin(h Header) error {
	if redact.IsCredential(h.Name, h.Value) {
		return fmt.Errorf("an agent cannot set %s, because the requests of the user would then count for another account", h.Name)
	}
	return nil
}

// checkProtection refuses the headers with which a website protects its users in
// a browser. An agent can neither take them away nor write others.
func checkProtection(name string) error {
	name = http.CanonicalHeaderKey(name)
	switch name {
	case "Content-Security-Policy", "Strict-Transport-Security", "X-Frame-Options", "X-Content-Type-Options":
	default:
		if !strings.HasPrefix(name, "Cross-Origin-") && !strings.HasPrefix(name, "Access-Control-") {
			return nil
		}
	}
	return fmt.Errorf("an agent cannot change %s, because it protects the website in a browser", name)
}

// checkType refuses the headers that say how to read a body. With another
// charset, a masked secret would become a text that nobody recognizes as one.
func checkType(name string) error {
	if strings.EqualFold(name, "Content-Type") || strings.EqualFold(name, "Content-Encoding") {
		return fmt.Errorf("an agent cannot change %s of a body that it did not write", name)
	}
	return nil
}

// routing headers tell a server which host, or which address, a request is for,
// whatever its Host header and its path say. Or they tell it to take another method
// than the one that it sees.
var routing = map[string]bool{
	"Forwarded": true, "X-Forwarded-Host": true, "X-Forwarded-Server": true, "X-Forwarded-Port": true, "X-Forwarded-Proto": true,
	"X-Host": true, "X-Http-Host-Override": true, "X-Original-Host": true, "X-Original-Url": true, "X-Rewrite-Url": true,
	"X-Http-Method": true, "X-Http-Method-Override": true, "X-Method-Override": true,
}

// partial headers ask for a part of the answer. Without the name of its field, a
// secret in it looks like any other text.
var partial = map[string]bool{"Range": true, "If-Range": true, "Request-Range": true, "A-Im": true}

// CheckAgentRequestHeader refuses request headers with which a server, or a
// proxy in front of it, would pass the request on to somewhere else, or put
// another host into the links that it sends to the user. It also refuses those
// that cut the answer.
//
// Others can still change the answer. With Accept, a server may send CSV in place
// of JSON, and that has no names either. A replay masks the secrets that were in
// the first answer (see package mcp), but not those that are new.
func CheckAgentRequestHeader(name string) error {
	name = http.CanonicalHeaderKey(name)
	if routing[name] {
		return fmt.Errorf("an agent cannot set %s, because it can lead the request to another host, or give it another method", name)
	}
	if partial[name] {
		return fmt.Errorf("an agent cannot set %s, because secrets are hard to recognize in a part of an answer", name)
	}
	return nil
}

var otherServer = regexp.MustCompile(`//+([^/\s"'<>;,]*)`)

// forbidden are response headers that no agent can set. Most make a browser load
// something from another server, or report to one.
var forbidden = map[string]bool{
	"Alt-Svc": true, "Content-Location": true, "Link": true, "Refresh": true,
	"Content-Security-Policy": true, "Content-Security-Policy-Report-Only": true,
	"Nel": true, "Report-To": true, "Reporting-Endpoints": true,
	"Sourcemap": true, "X-Sourcemap": true,
	"Strict-Transport-Security": true, // counts for the whole website from then on
	"Clear-Site-Data":           true,
	"Set-Cookie":                true, // see checkLogin; a mock keeps the captured ones
}

// CheckAgentHeader refuses response headers that send a client to another server
// without asking anybody. A redirect with status 307, for example, makes many
// programs repeat the request there, with its body and its keys.
//
// Mocks of agents can allow a web page on this machine to read them, with
// Access-Control-*: a page in development often calls the API that is mocked. For
// the answers of a real server, see checkProtection.
func CheckAgentHeader(h Header) error {
	// Browsers read a backslash as a slash, and leave out tabs in addresses.
	value := strings.NewReplacer(`\`, "/", "\t", "").Replace(h.Value)
	if forbidden[http.CanonicalHeaderKey(h.Name)] {
		return fmt.Errorf("an agent cannot set %s", h.Name)
	}
	switch http.CanonicalHeaderKey(h.Name) {
	case "Location":
		if !strings.HasPrefix(value, "/") || strings.HasPrefix(value, "//") {
			return errors.New("an agent can redirect only to a path on the same server, such as /login")
		}
		return nil
	case "Access-Control-Allow-Origin":
		// "null" is the origin of any page in a sandbox.
		if value == "*" || strings.EqualFold(strings.TrimSpace(value), "null") {
			return errors.New("an agent can allow only one origin on this machine, such as http://localhost:3000")
		}
	}
	for _, match := range otherServer.FindAllStringSubmatch(value, -1) {
		host := match[1]
		if at := strings.LastIndex(host, "@"); at >= 0 {
			host = host[at+1:]
		}
		if !loopback.IsLoopback(host) {
			return fmt.Errorf("%s names another server, which an agent cannot do", h.Name)
		}
	}
	return nil
}

// checkFile finds out why a file cannot be used for map local.
func checkFile(name string) error {
	info, err := os.Stat(name)
	switch {
	case err != nil:
		var problem *os.PathError
		if errors.As(err, &problem) {
			err = problem.Err // without the name, which the caller knows
		}
		return err
	case !info.Mode().IsRegular():
		return errors.New("this is not a file")
	case info.Size() > maxFile:
		return fmt.Errorf("the file is larger than %d MB", maxFile>>20)
	}
	return nil
}

// hostPort reports whether a host has a good port, or none.
func hostPort(host string) bool {
	_, port, err := net.SplitHostPort(host)
	return err != nil || plainPort(port)
}

// splitPort takes the port off a host pattern, if there is one.
func splitPort(pattern string) (host, port string) {
	if host, port, err := net.SplitHostPort(pattern); err == nil {
		return host, port
	}
	return pattern, ""
}
