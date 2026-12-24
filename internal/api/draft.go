package api

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/Prateeks16/trafficmcp/internal/body"
	"github.com/Prateeks16/trafficmcp/internal/rules"
	"github.com/Prateeks16/trafficmcp/internal/summary"
)

// This file is for requests and responses that the user edits in the page: how
// they get into the form, and how they come back.

// message is a request or a response before it was edited.
type message struct {
	method string // of a request
	url    string // of a request
	header http.Header
	body   []byte // as it was sent, so maybe compressed

	// fixed says why the body can only stay as it is, or why body has only the
	// start of it. Usually it is empty.
	fixed string
}

// draftJSON is what the form shows. A request has a method and a URL, a response
// has a status.
type draftJSON struct {
	Method  string       `json:"method,omitempty"`
	URL     string       `json:"url,omitempty"`
	Status  int          `json:"status,omitempty"`
	Headers []headerJSON `json:"headers"`
	Body    string       `json:"body"` // after decompression

	// Kept is there if the body cannot be edited as text. Then Body is empty, and
	// the page asks us to keep the original.
	Kept *keptJSON `json:"kept,omitempty"`
}

type keptJSON struct {
	Size    int    `json:"size"`
	Why     string `json:"why"`
	Streams bool   `json:"streams,omitempty"` // so it cannot even be replaced
}

// editJSON is what the form sends back.
type editJSON struct {
	Method   string       `json:"method"`
	URL      string       `json:"url"`
	Status   int          `json:"status"`
	Headers  []headerJSON `json:"headers"`
	Body     string       `json:"body"`
	KeepBody bool         `json:"keep_body"`
}

// draft fills in the headers and the body.
func (m message) draft() draftJSON {
	out := draftJSON{Headers: []headerJSON{}}
	for _, h := range sortedHeaders(m.header) {
		if isEditable(h.Name) {
			out.Headers = append(out.Headers, h)
		}
	}
	text, problem := m.text()
	if problem != "" {
		out.Kept = &keptJSON{Size: len(m.body), Why: problem}
		return out
	}
	out.Body = text
	return out
}

// isEditable leaves out the headers about the transfer, which we work out from
// the body. A HAR file can also have names such as ":authority".
func isEditable(name string) bool {
	return !rules.IsOurs(name) && !strings.EqualFold(name, "Content-Encoding") &&
		!strings.EqualFold(name, "Expect") && !strings.HasPrefix(name, ":")
}

// text returns the body as text that can be edited, or why there is none.
func (m message) text() (text, problem string) {
	if m.fixed != "" {
		return "", m.fixed
	}
	if len(m.body) == 0 {
		return "", ""
	}
	data, decoded, err := body.DecodeAll(m.body, m.header)
	switch {
	case err != nil:
		return "", err.Error()
	case !decoded.IsText:
		return "", decoded.Describe()
	case decoded.Text != string(data):
		return "", "not UTF-8 text" // saving it would change more than the user has edited
	case len(data) > maxText:
		return "", "over " + summary.Size(maxText)
	}
	return decoded.Text, ""
}

// apply returns the headers and the body that the user wants. A body that has
// not changed stays compressed as it was. An edited one is sent plain, and
// whoever sends it works out the Content-Length.
func (e editJSON) apply(m message) (http.Header, []byte, error) {
	header, err := e.header(m.header)
	if err != nil {
		return nil, nil, err
	}
	// The body itself stays too if somebody has only looked at it.
	text, problem := m.text()
	if !e.KeepBody && (problem != "" || text != e.Body) {
		return header, []byte(e.Body), nil
	}
	if encoding := m.header.Values("Content-Encoding"); len(encoding) > 0 {
		header["Content-Encoding"] = slices.Clone(encoding)
	}
	return header, m.body, nil
}

// maxHeaderBytes leaves enough room under the 1 MB that Go accepts by default.
const maxHeaderBytes = 512 << 10

// asShown returns a text as the page gets it: JSON has only UTF-8, and puts
// U+FFFD in the place of every other byte. What comes back like this has not been
// edited, so the original counts.
func asShown(text string) string { return string([]rune(text)) }

func (e editJSON) header(original http.Header) (http.Header, error) {
	header, size := make(http.Header), 0
	left := original.Clone() // those that are not in header yet
	for _, h := range e.Headers {
		// A captured header is good enough to be sent again, however it looks.
		same := func(value string) bool { return asShown(value) == h.Value }
		known := slices.ContainsFunc(original.Values(h.Name), same) && !rules.IsOurs(h.Name)
		values := left.Values(h.Name)
		if i := slices.IndexFunc(values, same); i >= 0 {
			h.Value = values[i]
			left[http.CanonicalHeaderKey(h.Name)] = slices.Delete(values, i, i+1)
		}
		if err := rules.CheckHeader(rules.Header(h)); err != nil && !known {
			return nil, &rules.FieldError{Field: "headers", Message: err.Error()}
		}
		if strings.EqualFold(h.Name, "Content-Encoding") {
			return nil, &rules.FieldError{Field: "headers", Message: "leave out Content-Encoding, because trafficmcp works it out by itself"}
		}
		header.Add(h.Name, h.Value)
		size += len(h.Name) + len(h.Value)
	}
	if size > maxHeaderBytes {
		return nil, &rules.FieldError{Field: "headers", Message: "all headers together are larger than " + summary.Size(maxHeaderBytes)}
	}
	return header, nil
}

// target reads the method and the address of a request, which was m before.
func (e editJSON) target(m message, set *rules.Set) (method string, address *url.URL, err error) {
	method = strings.TrimSpace(e.Method)
	if method != m.method { // a program can have its own spelling
		method = strings.ToUpper(method)
	}
	if method == http.MethodConnect || !validMethod(method) {
		return "", nil, &rules.FieldError{Field: "method", Message: "write a method such as GET or POST"}
	}
	address, err = parseTarget(m.originalURL(e.URL))
	if err == nil && set.Reserved(address) {
		err = errors.New("this is the address of trafficmcp itself")
	}
	if err != nil {
		return "", nil, &rules.FieldError{Field: "url", Message: err.Error()}
	}
	return method, address, nil
}

// originalURL returns the address that the user wants, with the original bytes of
// a query that has not changed.
func (m message) originalURL(edited string) string {
	before, query, found := strings.Cut(m.url, "?")
	start, now, _ := strings.Cut(strings.TrimSpace(edited), "?")
	if !found || now != asShown(query) {
		return edited
	}
	if start == asShown(before) {
		start = before
	}
	return start + "?" + query
}

func validMethod(method string) bool {
	_, err := http.NewRequest(method, "http://localhost/", nil)
	return method != "" && err == nil
}

func parseTarget(text string) (*url.URL, error) {
	address, err := url.Parse(strings.TrimSpace(text))
	switch {
	case err != nil:
		var problem *url.Error
		if errors.As(err, &problem) {
			err = problem.Err // without the address, which the user sees anyway
		}
		return nil, fmt.Errorf("this is not a valid address: %w", err)
	case address.Scheme != "http" && address.Scheme != "https":
		return nil, errors.New("it must start with http:// or https://")
	case address.Hostname() == "":
		return nil, errors.New("the host is missing")
	case address.User != nil:
		return nil, errors.New("leave out the user and password, and write an Authorization header")
	}
	if port := address.Port(); port != "" {
		if number, err := strconv.Atoi(port); err != nil || number < 1 || number > 65535 {
			return nil, errors.New("the port must be a number between 1 and 65535")
		}
	}
	address.Fragment, address.RawFragment = "", "" // stays in the browser
	return address, nil
}
