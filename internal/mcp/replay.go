package mcp

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/body"
	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/rules"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

type replayArgs struct {
	ID            uint64               `json:"id" jsonschema:"the captured request to send again"`
	Method        string               `json:"method,omitempty"`
	Path          string               `json:"path,omitempty" jsonschema:"a new path, starting with / and without the query"`
	Query         map[string]string    `json:"query,omitempty" jsonschema:"query parameters to set; the others stay"`
	RemoveQuery   []string             `json:"remove_query,omitempty" jsonschema:"names of query parameters to leave out"`
	Headers       map[string]string    `json:"headers,omitempty" jsonschema:"request headers to set; the others stay, with their real values"`
	RemoveHeaders []string             `json:"remove_headers,omitempty"`
	Body          *string              `json:"body,omitempty" jsonschema:"a whole new body"`
	Edits         []redact.Replacement `json:"edits,omitempty" jsonschema:"texts to replace in the original body, as an alternative to body; secrets stay as they are"`

	TimeoutSeconds int `json:"timeout_seconds,omitempty" jsonschema:"how long to wait for the answer; 30 by default, at most 120"`
}

const (
	defaultReplaySeconds = 30
	maxReplaySeconds     = 120
)

func (t *tools) replayRequest(ctx context.Context, args replayArgs) (string, error) {
	s, err := t.original(args.ID)
	if err != nil {
		return "", err
	}
	request, err := t.buildReplay(s, args)
	if err != nil {
		return "", err
	}
	seconds := args.TimeoutSeconds
	if seconds <= 0 {
		seconds = defaultReplaySeconds
	}
	seconds = min(seconds, maxReplaySeconds)
	secrets, cut := t.secretsOf(s) // takes a moment, which is not the server's fault
	mark := store.Replay{Of: s.ID, Secrets: redact.NewSecrets(secrets)}

	ctx, cancel := context.WithTimeout(ctx, time.Duration(seconds)*time.Second)
	defer cancel()
	id, err := t.replay(ctx, request, mark)
	timeIsUp := errors.Is(ctx.Err(), context.DeadlineExceeded)
	if timeIsUp && err != nil {
		return "", fmt.Errorf("the time of %d seconds was over before the answer was there; the server may have got the request", seconds)
	}
	if err != nil {
		return "", errors.New(t.redactor.With(mark.Secrets).Text(err.Error()))
	}
	sent, err := t.find(id)
	if err != nil {
		return "", err
	}
	out := fmt.Sprintf("Sent request %d again. This is the new exchange, %d.\n", s.ID, id)
	if timeIsUp && sent.Error != "" {
		out += fmt.Sprintf("The time of %d seconds was over before the answer was complete. Use timeout_seconds for more.\n", seconds)
	}
	if cut {
		out += "A body of the original is long or was not captured completely, and only its start was searched for secrets (at most 1 MB). Later ones are masked here only if their name or look gives them away.\n"
	}
	return out + t.detail(sent), nil
}

// buildReplay returns the captured request with the changes that the agent wants.
// It has the original secrets, which the agent sees only masked. So it must go to
// the server that it went to before, whatever the arguments say.
func (t *tools) buildReplay(s store.Session, args replayArgs) (*http.Request, error) {
	target, err := t.replayTarget(s)
	if err != nil {
		return nil, err
	}
	scheme, host := target.Scheme, target.Host
	if args.Path != "" {
		if err := setPath(target, args.Path); err != nil {
			return nil, err
		}
	}
	if err := setQuery(target, args.Query, args.RemoveQuery); err != nil {
		return nil, err
	}
	method, err := replayMethod(s.Method, args.Method)
	if err != nil {
		return nil, err
	}
	data, keepsBody, err := t.replayBody(s, args, method)
	if err != nil {
		return nil, err
	}
	header, err := replayHeader(s, args, keepsBody)
	if err != nil {
		return nil, err
	}
	if err := t.checkSecrets(s, args, method, keepsBody); err != nil {
		return nil, err
	}

	// Look at the address once more in the form that is sent. If the checks above
	// have a hole, this is where it ends.
	final, err := url.Parse(target.String())
	if err != nil || final.Scheme != scheme || final.Host != host || final.Opaque != "" {
		return nil, errors.New("a replay can only go to the server of the original request")
	}
	request, err := http.NewRequest(method, final.String(), bytes.NewReader(data))
	if err != nil {
		return nil, errors.New("this does not make a valid request")
	}
	request.Header = header
	return request, nil
}

// replayTarget returns the address that the request went to.
func (t *tools) replayTarget(s store.Session) (*url.URL, error) {
	switch {
	case s.TunnelReason != "" || s.Method == http.MethodConnect:
		return nil, errors.New("the real request is not known, because the connection was not decrypted")
	case s.WebSocket != nil:
		return nil, errors.New("this is a WebSocket connection, which cannot be sent again")
	case s.Server != "":
		return nil, errors.New("this request went to another server than the one that it names, so it cannot be sent again")
	}
	target, err := url.Parse(s.URL)
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Host == "" || target.Opaque != "" {
		return nil, errors.New("this request has no http:// or https:// address")
	}
	if t.rules.Reserved(target) {
		return nil, errors.New("this request was for trafficmcp itself, where a replay would have the rights of the user")
	}
	target.Fragment, target.RawFragment = "", ""
	return target, nil
}

// setPath accepts only what every program reads as a path on the same server.
func setPath(target *url.URL, path string) error {
	if err := refuseMask("path", path); err != nil {
		return err
	}
	switch {
	case !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//"):
		return errors.New("path must start with a single /; the scheme, host and port cannot change")
	case strings.ContainsAny(path, "?#"):
		return errors.New("path must not have a query; use query and remove_query")
	case strings.Contains(path, `\`) || strings.ContainsFunc(path, func(c rune) bool { return c <= ' ' || c == 0x7f }):
		return errors.New("path must not have spaces, backslashes and control characters; encode them, such as %20")
	}
	parsed, err := url.ParseRequestURI(path)
	if err != nil || parsed.Host != "" || parsed.Scheme != "" {
		return errors.New("this is not a valid path")
	}
	target.Path, target.RawPath = parsed.Path, parsed.RawPath
	return nil
}

// setQuery changes single parameters, and leaves all others as they are.
func setQuery(target *url.URL, set map[string]string, remove []string) error {
	kept, _ := splitQuery(target.RawQuery, set, remove)
	for _, h := range sortedHeaders(set) { // just names and values, in a fixed order
		if err := errors.Join(refuseMask("query", h.Name), refuseMask("query parameter "+h.Name, h.Value)); err != nil {
			return err
		}
		kept = append(kept, url.QueryEscape(h.Name)+"="+url.QueryEscape(h.Value))
	}
	target.RawQuery = strings.Join(kept, "&")
	return nil
}

// splitQuery tells the captured parameters that stay from those that the agent
// replaces or removes.
func splitQuery(query string, set map[string]string, remove []string) (kept, dropped []string) {
	for pair := range strings.SplitSeq(query, "&") {
		name, _, _ := strings.Cut(pair, "=")
		name = unescape(name)
		_, replaced := set[name]
		switch {
		case replaced || slices.Contains(remove, name):
			dropped = append(dropped, pair)
		case pair != "":
			kept = append(kept, pair)
		}
	}
	return kept, dropped
}

func unescape(text string) string {
	if decoded, err := url.QueryUnescape(text); err == nil {
		return decoded
	}
	return text
}

// replayMethods has no CONNECT, which opens a tunnel, and no TRACE, which makes a
// server send back all headers.
var replayMethods = []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"}

func replayMethod(original, wanted string) (string, error) {
	if wanted == "" || wanted == original {
		if original == http.MethodTrace {
			return "", errors.New("a TRACE request cannot be sent again")
		}
		return original, nil
	}
	wanted = strings.ToUpper(wanted)
	if !slices.Contains(replayMethods, wanted) {
		return "", fmt.Errorf("method must be one of %s", strings.Join(replayMethods, ", "))
	}
	return wanted, nil
}

// replayBody returns the body to send, and whether it has parts of the captured
// one.
func (t *tools) replayBody(s store.Session, args replayArgs, method string) (data []byte, captured bool, err error) {
	switch {
	case args.Body != nil && len(args.Edits) > 0:
		return nil, false, errors.New("use either body or edits")
	case args.Body != nil:
		if len(*args.Body) > rules.MaxAgentBody {
			return nil, false, fmt.Errorf("body is larger than %d MB", rules.MaxAgentBody>>20)
		}
		return []byte(*args.Body), false, refuseMask("body", *args.Body)
	case len(args.Edits) > 0:
		data, err = t.editBody(s, args.Edits)
		return data, true, err
	case method != s.Method && (method == http.MethodGet || method == http.MethodHead):
		return nil, false, nil // such a request has no body
	}
	data, err = s.ReadBody(true, -1)
	if err != nil {
		return nil, false, errors.New("the captured body is no longer there")
	}
	if !s.RequestDecoded && int64(len(data)) < s.RequestSize {
		return nil, false, errors.New("only a part of the request body was captured; pass a whole body")
	}
	return data, true, nil
}

func (t *tools) editBody(s store.Session, edits []redact.Replacement) ([]byte, error) {
	if err := refuseMaskInEdits(edits); err != nil {
		return nil, err
	}
	raw, err := s.ReadBody(true, -1)
	if err == nil && !s.RequestDecoded && int64(len(raw)) < s.RequestSize {
		return nil, errors.New("only a part of the request body was captured; pass a whole body")
	}
	text, decoded, err := decodedText(s)
	if err != nil {
		return nil, err
	}
	changed, missing, err := t.mask(s).Edit(text, decoded.MediaType, edits)
	if err != nil {
		return nil, err
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("this old text is not in the body as you see it: %q", missing[0])
	}
	return []byte(changed), nil
}

// replayHeader returns the captured headers with the changes of the agent.
func replayHeader(s store.Session, args replayArgs, keepsBody bool) (http.Header, error) {
	header := make(http.Header)
	for name, values := range s.RequestHeader {
		// A HAR file of a browser can have names such as ":authority".
		if !strings.HasPrefix(name, ":") && !rules.IsOurs(name) && !strings.EqualFold(name, "Expect") {
			header[http.CanonicalHeaderKey(name)] = slices.Clone(values)
		}
	}
	if !keepsBody || s.RequestDecoded || len(args.Edits) > 0 {
		header.Del("Content-Encoding") // the body is plain now
	}
	if len(args.Headers)+len(args.RemoveHeaders) > maxChangedHeaders {
		return nil, fmt.Errorf("at most %d headers can change", maxChangedHeaders)
	}
	for _, name := range args.RemoveHeaders {
		if err := checkReplayHeader(rules.Header{Name: name}, keepsBody); err != nil {
			return nil, err
		}
		header.Del(name)
	}
	for _, h := range sortedHeaders(args.Headers) {
		if err := cmp.Or(refuseMask("header "+h.Name, h.Value), checkReplayHeader(h, keepsBody)); err != nil {
			return nil, err
		}
		header.Set(h.Name, h.Value)
	}
	if _, found := header["User-Agent"]; !found {
		header["User-Agent"] = []string{""} // or Go would add its own
	}
	return header, nil
}

const maxChangedHeaders = 100

func checkReplayHeader(h rules.Header, keepsBody bool) error {
	switch {
	case strings.EqualFold(h.Name, "Content-Encoding"):
		return errors.New("Content-Encoding cannot change")
	case strings.EqualFold(h.Name, "Content-Type") && keepsBody:
		// With another type, the masks would not know the secrets in it any more.
		return errors.New("the Content-Type belongs to the captured body; pass a body to change it")
	}
	return cmp.Or(rules.CheckHeader(h), rules.CheckAgentRequestHeader(h.Name))
}

// checkSecrets decides whether the secrets of the captured request may go along
// with the changes of an agent. They stay at the same server, but that is not
// enough: there, they could be published, or get into the account of somebody else.
//
// A password in the body or a key in the URL was meant for one purpose, so the
// request must stay what it is. The login in the headers is good for everything
// that the user can do. The agent may use it, but not mix it with another one.
func (t *tools) checkSecrets(s store.Session, args replayArgs, method string, keepsBody bool) error {
	changesLogin := t.changesLogin(s, args)
	if kept := t.keptSecrets(s, args, keepsBody); len(kept) > 0 {
		shown, err := url.Parse(t.safe(s).URL) // compared with the real path, a guess of a secret in it would be found out
		otherPath := args.Path != "" && (err != nil || args.Path != shown.EscapedPath())
		if method != s.Method || otherPath || changesLogin || t.changesKeyInURL(s, args) || (args.Body != nil && redact.HasSecret(*args.Body)) {
			return fmt.Errorf("there are masked secrets in %s. With them, the method, the path, and all logins, keys and cookies must stay as they are. To change those, leave the secrets out: with remove_query, and with a body of your own", strings.Join(kept, " and "))
		}
		return nil
	}
	if kept := t.keptLogins(s, args); changesLogin && len(kept) > 0 {
		return fmt.Errorf("the captured request has a login or key in %s. Logins, keys and cookies can go along only all together and as they are. To use none or another one, leave out all of them with remove_headers", strings.Join(kept, ", "))
	}
	return nil
}

// changesLogin reports whether the agent adds, changes or removes a login, key or
// cookie. In the URL, only adding counts, see changesKeyInURL.
func (t *tools) changesLogin(s store.Session, args replayArgs) bool {
	for name, value := range args.Headers {
		if redact.IsCredential(name, value) || t.isLogin(s, name, s.RequestHeader.Values(name)) {
			return true
		}
	}
	for _, name := range args.RemoveHeaders {
		if redact.IsCredential(name, "") || t.isLogin(s, name, s.RequestHeader.Values(name)) {
			return true
		}
	}
	for name, value := range args.Query {
		if redact.IsCredentialParameter(name, value) {
			return true
		}
	}
	return redact.HasSecret(args.Path)
}

// isLogin reports whether a captured header has a secret.
func (t *tools) isLogin(s store.Session, name string, values []string) bool {
	return slices.ContainsFunc(values, func(value string) bool {
		return redact.IsCredential(name, value) || t.mask(s).Header(name, value) != value
	})
}

// keptLogins names the captured headers with secrets that stay in the replay.
func (t *tools) keptLogins(s store.Session, args replayArgs) []string {
	changed := slices.Concat(args.RemoveHeaders, slices.Collect(maps.Keys(args.Headers)))
	var kept []string
	for name, values := range s.RequestHeader {
		isChanged := slices.ContainsFunc(changed, func(other string) bool { return strings.EqualFold(name, other) })
		if !isChanged && !rules.IsOurs(name) && t.isLogin(s, name, values) {
			kept = append(kept, name)
		}
	}
	slices.Sort(kept)
	return kept
}

// changesKeyInURL reports whether the agent replaces or removes a captured
// parameter with a secret.
func (t *tools) changesKeyInURL(s store.Session, args replayArgs) bool {
	captured, err := url.Parse(s.URL)
	if err != nil {
		return true
	}
	_, dropped := splitQuery(captured.RawQuery, args.Query, args.RemoveQuery)
	return slices.ContainsFunc(dropped, func(pair string) bool { return t.mask(s).URL("?"+pair) != "?"+pair })
}

// keptSecrets names the parts of the captured URL and body that have masked
// secrets and stay in the replay. It never looks at the values that the agent
// sends: the agent could guess a secret with that.
func (t *tools) keptSecrets(s store.Session, args replayArgs, keepsBody bool) []string {
	mask := t.mask(s)
	var places []string
	kept, err := url.Parse(s.URL)
	if err == nil {
		if args.Path != "" {
			kept.Path, kept.RawPath = "/", ""
		}
		pairs, _ := splitQuery(kept.RawQuery, args.Query, args.RemoveQuery)
		kept.RawQuery = strings.Join(pairs, "&")
	}
	if err != nil || mask.URL(kept.String()) != kept.String() {
		places = append(places, "the URL")
	}
	if keepsBody {
		raw, err := s.ReadBody(true, -1)
		decoded := body.Decode(raw, s.BodyHeaders(true))
		if !decoded.IsText && len(raw) > 0 { // the agent cannot know what is in it
			places = append(places, "the body (maybe, it is not text)")
		} else if err != nil || mask.Body(decoded.Text, decoded.MediaType) != decoded.Text {
			places = append(places, "the body")
		}
	}
	return places
}

// maxMasked is how much of a body is searched for secrets that the answer to a
// replay can repeat. More would take long, and use much memory.
const maxMasked = 1 << 20 // 1 MB

// secretsOf returns everything in an exchange that the agent sees only masked. The
// response counts too: asked for another format, the server can put the same key
// where no mask looks for it. With cut, a body was not searched to its end.
func (t *tools) secretsOf(s store.Session) (secrets []string, cut bool) {
	secrets = slices.Concat(
		t.redactor.SecretsInURL(s.URL), t.redactor.SecretsInURL(s.AskedURL),
		t.redactor.SecretsInHeaders(s.RequestHeader), t.redactor.SecretsInHeaders(s.ResponseHeader),
	)
	if s.Replay != nil {
		secrets = append(secrets, s.Replay.Secrets.Texts()...)
	}
	for _, request := range []bool{true, false} {
		size, isDecoded := s.ResponseSize, s.ResponseDecoded
		if request {
			size, isDecoded = s.RequestSize, s.RequestDecoded
		}
		raw, _ := s.ReadBody(request, maxMasked+1) // empty if it is no longer there
		notCaptured := !isDecoded && int64(len(raw)) < size
		decoded := body.Decode(raw, s.BodyHeaders(request))
		text := decoded.Text
		if (decoded.IsText || len(raw) == 0) && (len(raw) > maxMasked || len(text) > maxMasked || notCaptured) {
			cut = true
		}
		text = text[:runeStart(text, min(len(text), maxMasked))]
		secrets = append(secrets, t.redactor.SecretsInBody(text, decoded.MediaType)...)
	}
	return secrets, cut
}
