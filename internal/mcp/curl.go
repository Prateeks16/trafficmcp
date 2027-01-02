package mcp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/Prateeks16/sentreq/internal/codegen"
	"github.com/Prateeks16/sentreq/internal/curl"
	"github.com/Prateeks16/sentreq/internal/shell"
	"github.com/Prateeks16/sentreq/internal/store"
)

// maxInlineBody is the longest body that becomes part of the command, in bytes.
const maxInlineBody = 1000

type exportArgs struct {
	ID       uint64 `json:"id" jsonschema:"the number at the start of a line in a list"`
	Language string `json:"language,omitempty" jsonschema:"\"curl\" (the default), \"python\", \"javascript\" or \"go\""`
}

func (t *tools) exportCurl(_ context.Context, args exportArgs) (string, error) {
	s, err := t.find(args.ID)
	if err != nil {
		return "", err
	}
	if s.Method == http.MethodConnect {
		return "", errors.New("this is a failed connection, and the real request was never sent, so there is nothing to repeat")
	}

	if args.Language != "" && args.Language != "curl" {
		return t.exportCode(s, args.Language)
	}

	body := t.readBody(s, partRequest)
	words, masked := t.curlWords(s)
	var notes []string
	switch {
	case body.Size == 0:
	case !body.IsText:
		notes = append(notes, fmt.Sprintf("The body (%s) is not included. The user has to provide it as the file body.bin.", body.describe()))
		words = append(words, "--data-binary @body.bin")
	case len(body.Text) <= maxInlineBody:
		// Not --data-binary here: with that, a body that starts with "@" would
		// make curl send a file of the user instead.
		words = append(words, "--data-raw "+shell.Quote(body.Text))
	default:
		notes = append(notes, fmt.Sprintf("curl reads the body (%s) from its input. Get it with get_body(id=%d, part=\"request\"), then add a heredoc: put <<'BODY' after @-, the body on the next lines, and BODY on a line of its own. That adds one line break at the end of the body.", body.describe(), s.ID))
		words = append(words, "--data-binary @-")
	}
	if hasMask(body.Text) {
		masked = append(masked, "request body")
	}
	if len(masked) > 0 {
		notes = append(notes, "These contain masked values, which the user has to fill in: "+strings.Join(masked, ", ")+".")
	}

	out := captured(curl.Join(words))
	for _, note := range notes {
		out += note + "\n"
	}
	return out, nil
}

// curlWords returns the command without the body, one option per word, and the
// places where a secret has been masked.
func (t *tools) curlWords(s store.Session) (words, masked []string) {
	headers := headerLines(s.RequestHeader, t.mask(s))
	words = curl.Words(curl.Request{Method: s.Method, URL: s.URL, Headers: headers, HasBody: s.RequestSize > 0})

	if hasMask(s.URL) {
		masked = append(masked, "URL")
	}
	for _, line := range headers {
		if hasMask(line) {
			name, _, _ := strings.Cut(line, ": ")
			masked = append(masked, name+" header")
		}
	}
	return words, slices.Compact(masked) // a header can occur twice
}

// exportCode returns the request as a program.
func (t *tools) exportCode(s store.Session, language string) (string, error) {
	body := t.readBody(s, partRequest)
	request := codegen.Request{Method: s.Method, URL: s.URL, Headers: headerLines(s.RequestHeader, t.mask(s))}
	var notes []string
	switch {
	case body.Size == 0:
	case body.IsText && len(body.Text) <= maxInlineBody:
		request.Body = body.Text
	case body.IsText:
		request.BodyFile = "body.txt"
		notes = append(notes, fmt.Sprintf("It reads the body (%s) from the file body.txt. Get it with get_body(id=%d, part=\"request\").", body.describe(), s.ID))
	default:
		request.BodyFile = "body.bin"
		notes = append(notes, fmt.Sprintf("The body (%s) is not included. The user has to provide it as the file body.bin.", body.describe()))
	}
	code, err := codegen.Write(language, request)
	if err != nil {
		return "", err
	}
	_, masked := t.curlWords(s)
	if hasMask(body.Text) {
		masked = append(masked, "request body")
	}
	if len(masked) > 0 {
		notes = append(notes, "These contain masked values, which the user has to fill in: "+strings.Join(masked, ", ")+".")
	}
	out := captured(code)
	for _, note := range notes {
		out += note + "\n"
	}
	return out, nil
}

// hasMask reports whether a secret has been masked in text. Inside of a query,
// the note can be URL-encoded.
func hasMask(text string) bool {
	return strings.Contains(text, "[masked, ") || strings.Contains(text, "%5Bmasked%2C+")
}
