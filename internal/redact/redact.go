// Package redact hides secrets in captured traffic before an agent sees it. A
// secret is found in one of two ways: by the name of the header or field that
// holds it (names.go), or by its own look, such as "ghp_..." (tokens.go). It
// is replaced by a note about its length: "[masked, 42 chars]".
//
// This cannot find everything. A password in the middle of a sentence, or a
// secret that is part of a URL path, looks like any other text.
//
// Always mask a whole text first and cut it afterwards. A secret that was cut
// in half no longer looks like one, and its first half would be shown.
package redact

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Redactor masks secrets. It never changes, so it is safe for concurrent use.
type Redactor struct {
	unmasked map[string]bool // plain names that the user wants to see
	known    *Secrets        // to mask wherever they are, see With
	found    *[]string       // gets every secret that is masked, see recording
}

// New returns a Redactor that masks everything except the values of the given
// headers and fields.
func New(unmask []string) *Redactor {
	r := &Redactor{unmasked: make(map[string]bool)}
	for _, name := range unmask {
		r.unmasked[plain(name)] = true
	}
	return r
}

// mask is for a secret that r has found.
func (r *Redactor) mask(secret string) string {
	if r.found != nil && secret != "" {
		*r.found = append(*r.found, secret)
	}
	return mask(secret)
}

func mask(secret string) string {
	if secret == "" {
		return "" // that it is empty is worth knowing, and no secret
	}
	return fmt.Sprintf("[masked, %d chars]", utf8.RuneCountInString(secret))
}

// schemePattern finds the first word of an Authorization header. Only known
// words are shown, since some programs put the bare secret there.
var schemePattern = regexp.MustCompile(`^(?i:basic|bearer|digest|token|negotiate|apikey|aws4-hmac-sha256) +`)

// Header masks the value of a header.
func (r *Redactor) Header(name, value string) string {
	return r.maskKnown(r.header(name, value))
}

func (r *Redactor) header(name, value string) string {
	if r.unmasked[plain(name)] {
		return value
	}
	switch strings.ToLower(name) {
	case "authorization", "proxy-authorization":
		scheme := schemePattern.FindString(value)
		return scheme + r.mask(value[len(scheme):])
	case "cookie":
		cookies := strings.Split(value, ";")
		for i := range cookies {
			cookies[i] = r.cookie(cookies[i])
		}
		return strings.Join(cookies, ";")
	case "set-cookie":
		// After the cookie come attributes such as Path and HttpOnly. They are
		// not secret, and often the reason why a cookie does not work.
		cookie, attributes, found := strings.Cut(value, ";")
		if found {
			return r.cookie(cookie) + ";" + r.text(attributes, maxDepth)
		}
		return r.cookie(cookie)
	}
	if secretName(name) {
		return r.mask(value)
	}
	return r.text(value, maxDepth)
}

// cookie masks one "name=value". Which cookies matter cannot be told from
// their names, so all of them are masked.
func (r *Redactor) cookie(text string) string {
	name, value, found := strings.Cut(text, "=")
	if !found {
		return r.mask(text)
	}
	if r.unmasked[plain(name)] {
		return text
	}
	if !secretName(name) && isWord(strings.Trim(value, `"`)) {
		return name + "=" + mask(value) // but do not mask "dark" everywhere, see With
	}
	return name + "=" + r.mask(value)
}

// URL masks secrets in the query and fragment of a URL, and the password of
// "https://user:password@host/".
func (r *Redactor) URL(raw string) string {
	address, fragment, hasFragment := strings.Cut(raw, "#")
	path, query, hasQuery := strings.Cut(address, "?")

	out := r.text(path, maxDepth)
	if hasQuery {
		out += "?" + r.pairs(query, maxDepth)
	}
	if hasFragment {
		out += "#" + r.pairs(fragment, maxDepth)
	}
	return r.maskKnown(out)
}

const formType = "application/x-www-form-urlencoded"

func looksLikeJSON(text string) bool {
	return strings.HasPrefix(text, "{") || strings.HasPrefix(text, "[")
}

// Body masks secrets in a decoded text body of the given media type.
func (r *Redactor) Body(text, mediaType string) string {
	// curl sends this type by default, whatever the body is. So look twice.
	if mediaType == formType && !looksLikeJSON(text) {
		return r.maskKnown(r.pairs(text, maxDepth))
	}
	return r.Text(text)
}

// maxDepth is how often a value inside a value is unpacked. A redirect URL in
// a query, for example, can have a query of its own.
const maxDepth = 3

// pairs masks "a=1&b=2", the format of queries and HTML forms.
func (r *Redactor) pairs(text string, depth int) string {
	parts := strings.Split(text, "&")
	for i := range parts {
		parts[i] = r.pair(parts[i], depth)
	}
	return strings.Join(parts, "&")
}

func (r *Redactor) pair(text string, depth int) string {
	name, value, found := strings.Cut(text, "=")
	if !found {
		return r.text(text, depth-1)
	}
	plainName := plain(unescape(name))
	switch {
	case r.unmasked[plainName]:
		return text
	case secretParameter(plainName):
		return name + "=" + r.mask(value)
	}
	decoded := unescape(value)
	masked := r.text(decoded, depth-1)
	if masked == decoded {
		return text
	}
	if decoded != value {
		masked = url.QueryEscape(masked)
	}
	return name + "=" + masked
}

// unescape undoes the %20 encoding of a query, if the text is valid.
func unescape(text string) string {
	if decoded, err := url.QueryUnescape(text); err == nil {
		return decoded
	}
	return text
}

// Text masks secrets in any text: JSON, HTML, logs or error messages.
func (r *Redactor) Text(text string) string {
	return r.maskKnown(r.text(text, maxDepth))
}

func (r *Redactor) text(text string, depth int) string {
	if depth <= 0 {
		return r.maskTokens(text)
	}
	var out strings.Builder
	done := 0 // everything before this index is already in out
	for _, f := range findFields(text) {
		if f.start < done {
			continue // part of a value that has just been masked
		}
		value, end, handled := r.fieldValue(text, f, depth)
		if !handled {
			continue
		}
		out.WriteString(r.maskTokens(text[done:f.start]))
		out.WriteString(value)
		done = end
	}
	out.WriteString(r.maskTokens(text[done:]))
	return out.String()
}

// fieldValue returns what to show instead of text[f.start:end]. If it reports
// false, there is nothing special about the field.
func (r *Redactor) fieldValue(text string, f field, depth int) (value string, end int, handled bool) {
	shown := r.unmasked[plain(f.name)]
	if !shown && !f.secret() {
		if f.kind != queryField {
			return "", 0, false
		}
		// The name is harmless, but the value can be a whole encoded URL.
		end = f.end(text)
		original := text[f.start:end]
		decoded := unescape(original)
		if decoded == original {
			return "", 0, false
		}
		masked := r.text(decoded, depth-1)
		return url.QueryEscape(masked), end, masked != decoded
	}

	end = f.end(text)
	if shown {
		return text[f.start:end], end, true
	}
	return f.masked(text[f.start:end], r.mask), end, true
}
