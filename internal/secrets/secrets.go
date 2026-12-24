// Package secrets finds the secrets in the request of a captured exchange, so
// that they can be masked in all of that exchange.
//
// Package redact finds a secret by its name or its look. But a server can repeat
// a key of the request at any place, such as "invalid key: 7f3a", where neither
// gives it away. The request itself says what to look for.
package secrets

import (
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Prateeks16/trafficmcp/internal/body"
	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// MaxSearched is how much of a body is searched for secrets. More would take
// long, and use much memory.
const MaxSearched = 1 << 20 // 1 MB

// Mask returns a Redactor for everything that belongs to this exchange.
func Mask(s store.Session, r *redact.Redactor) *redact.Redactor {
	return r.With(Of(s, r))
}

// Of returns the secrets that nobody may see in this exchange: those of its
// request, and for a replay also those of the original.
//
// Call it before the URL of s is masked. Once s.RequestSecrets is set, it goes by
// that.
func Of(s store.Session, r *redact.Redactor) *redact.Secrets {
	if s.RequestSecrets != nil {
		return s.RequestSecrets
	}
	inBody, _ := InBody(s, true, r)
	found := slices.Concat(InHead(s.RequestHeader, r, s.URL, s.AskedURL), inBody)
	if s.Replay != nil {
		found = append(found, s.Replay.Secrets.Texts()...)
	}
	return redact.NewSecrets(found)
}

// InHead returns the secrets in headers and in URLs.
func InHead(header http.Header, r *redact.Redactor, urls ...string) []string {
	found := r.SecretsInHeaders(header)
	for _, url := range urls {
		found = append(found, r.SecretsInURL(url)...)
	}
	return found
}

// InBody returns the secrets in the request or the response body. With cut, that
// was not searched to its end.
func InBody(s store.Session, request bool, r *redact.Redactor) (found []string, cut bool) {
	size, isDecoded := s.ResponseSize, s.ResponseDecoded
	if request {
		size, isDecoded = s.RequestSize, s.RequestDecoded
	}
	raw, _ := s.ReadBody(request, MaxSearched+1) // empty if it is no longer there
	notCaptured := !isDecoded && int64(len(raw)) < size
	decoded := body.Decode(raw, s.BodyHeaders(request))
	text := decoded.Text
	if (decoded.IsText || len(raw) == 0) && (len(raw) > MaxSearched || len(text) > MaxSearched || notCaptured) {
		cut = true
	}
	for _, secret := range r.SecretsInBody(start(text), decoded.MediaType) {
		// A copy, or a short secret would keep the whole text in memory.
		found = append(found, strings.Clone(secret))
	}
	return found, cut
}

// start returns at most MaxSearched bytes, without half a character at the end.
func start(text string) string {
	if len(text) <= MaxSearched {
		return text
	}
	end := MaxSearched
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end]
}

// Hide masks the parts of an exchange that lists and filters go by: its URLs, its
// error and the types of its bodies. Everything else stays as captured.
func Hide(s store.Session, mask *redact.Redactor) store.Session {
	s.URL, s.AskedURL, s.Error = mask.URL(s.URL), mask.URL(s.AskedURL), mask.Text(s.Error)
	s.RequestHeader = hideType(s.RequestHeader, mask)
	s.ResponseHeader = hideType(s.ResponseHeader, mask)
	return s
}

// hideType never changes the header itself, because the store has the same one.
func hideType(header http.Header, mask *redact.Redactor) http.Header {
	const name = "Content-Type"
	var types []string
	for _, value := range header.Values(name) {
		types = append(types, mask.Header(name, value))
	}
	if slices.Equal(types, header.Values(name)) {
		return header
	}
	header = header.Clone()
	header[name] = types
	return header
}

// ForBody returns what masks one body, of which this many bytes were captured. The
// end can be missing, and then the body can end inside of a secret.
func ForBody(s store.Session, request bool, captured int, mask *redact.Redactor) *redact.Redactor {
	size, isDecoded := s.ResponseSize, s.ResponseDecoded
	if request {
		size, isDecoded = s.RequestSize, s.RequestDecoded
	}
	return mask.Cut(s.Error != "" || !isDecoded && int64(captured) < size)
}

// ForMessage is ForBody for a WebSocket message.
func ForMessage(m store.Message, mask *redact.Redactor) *redact.Redactor {
	return mask.Cut(int64(len(m.Data)) < m.Size)
}
