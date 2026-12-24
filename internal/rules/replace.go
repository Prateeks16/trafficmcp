package rules

import (
	"errors"
	"mime"
	"net/http"
	"strings"

	"github.com/Prateeks16/trafficmcp/internal/body"
	"github.com/Prateeks16/trafficmcp/internal/redact"
)

// ReplaceInRequest changes the text in the body of a request, and undoes its
// compression for that. If the body stays as it is, note says why, and changed
// is nil. Texts in another charset than UTF-8 are compared byte by byte, so
// there only ASCII can match. The rules of agents leave secrets alone, both those
// that package redact finds and the ones in the list.
func (a *Active) ReplaceInRequest(raw []byte, header http.Header, secrets *redact.Secrets) (changed []byte, note string) {
	return a.replace(raw, header, secrets, a.Actions.ReplaceInRequest)
}

// ReplaceInResponse is the same for the body of a response.
func (a *Active) ReplaceInResponse(raw []byte, header http.Header, secrets *redact.Secrets) (changed []byte, note string) {
	return a.replace(raw, header, secrets, a.Actions.ReplaceInResponse)
}

func (a *Active) replace(raw []byte, header http.Header, secrets *redact.Secrets, edits []redact.Replacement) (changed []byte, note string) {
	data, decoded, err := body.DecodeAll(raw, header)
	switch {
	case err != nil:
		return nil, "it could not be decompressed (" + err.Error() + ")"
	case !decoded.IsText:
		return nil, "it is not text"
	}
	if a.By == Agent {
		if RunsInBrowser(header, data) {
			return nil, "an agent cannot change pages, scripts and styles"
		}
		return a.replaceCarefully(data, decoded, secrets, edits)
	}

	text, found := string(data), false
	for _, edit := range edits {
		if strings.Contains(text, edit.Old) {
			found = true
			if text, err = edit.ReplaceAll(text); err != nil {
				return nil, err.Error()
			}
		}
	}
	if !found {
		return nil, notFound
	}
	return []byte(text), ""
}

const notFound = "the text to replace is not in it"

// replaceCarefully is for the rules of agents.
func (a *Active) replaceCarefully(data []byte, decoded body.Body, secrets *redact.Secrets, edits []redact.Replacement) ([]byte, string) {
	if decoded.Text != string(data) {
		return nil, "it is not UTF-8" // and masks are worked out on the decoded text
	}
	text, missing, err := a.mask.With(secrets).Edit(decoded.Text, decoded.MediaType, edits)
	if err != nil {
		return nil, err.Error()
	}
	if len(missing) == len(edits) {
		return nil, notFound
	}
	return []byte(text), ""
}

// RunsInBrowser reports whether a response is a page, script or style. Such a
// body can do whatever the website itself can, such as reading its cookies and
// sending them away. So agents must not write or change one.
func RunsInBrowser(header http.Header, data []byte) bool {
	kind, _, err := mime.ParseMediaType(header.Get("Content-Type"))
	if (err != nil && !errors.Is(err, mime.ErrInvalidMediaParameter)) || !strings.Contains(kind, "/") || kind == "*/*" {
		kind = http.DetectContentType(data) // as browsers do it without a type
	}
	for _, word := range []string{"html", "xml", "svg", "script", "css", "multipart/"} {
		if strings.Contains(kind, word) {
			return true
		}
	}
	return false
}
