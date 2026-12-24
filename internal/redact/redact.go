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
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Redactor masks secrets. It never changes, so it is safe for concurrent use.
type Redactor struct {
	unmasked map[string]bool // plain names that the user wants to see
	known    *Secrets        // to mask wherever they are, see With
	others   *Secrets        // of another exchange, see WithOthers
	cut      bool            // the texts can end inside of a known secret, see Cut
	found    *[]string       // gets every secret that is masked, see recording
	shown    *[]string       // gets every value that the user wants to see, see masked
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

// maskHere is mask for a value whose name can also belong to something harmless,
// such as a cookie or the "key" of a URL. If it is a short plain word, such as
// "dark", it does not get masked everywhere else too, see With.
func (r *Redactor) maskHere(value string) string {
	if isWord(strings.Trim(value, `"`)) {
		return mask(value)
	}
	return r.mask(value)
}

// show is for the value of a name that the user has unmasked.
func (r *Redactor) show(value string) {
	if r.shown != nil && value != "" {
		*r.shown = append(*r.shown, value)
	}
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
	return r.masked(value, func(r *Redactor) []change { return r.header(name, value) })
}

func (r *Redactor) header(name, value string) []change {
	if r.unmasked[plain(name)] {
		r.show(value)
		return nil
	}
	switch strings.ToLower(name) {
	case "authorization", "proxy-authorization":
		scheme := schemePattern.FindString(value)
		return []change{{len(scheme), len(value), r.mask(value[len(scheme):])}}
	case "cookie":
		var changes []change
		start := 0
		for cookie := range strings.SplitSeq(value, ";") {
			changes = append(changes, r.cookie(value, start, start+len(cookie)))
			start += len(cookie) + 1
		}
		return changes
	case "set-cookie":
		// After the cookie come attributes such as Path and HttpOnly. They are
		// not secret, and often the reason why a cookie does not work.
		cookie, attributes, _ := strings.Cut(value, ";")
		return append(moved(r.text(attributes, maxDepth), len(cookie)+1), r.cookie(value, 0, len(cookie)))
	}
	if secretName(name) {
		return []change{{0, len(value), r.mask(value)}}
	}
	return r.text(value, maxDepth)
}

// cookie masks the "name=value" at text[start:end]. Which cookies matter cannot be
// told from their names, so all of them are masked.
func (r *Redactor) cookie(text string, start, end int) change {
	name, value, found := strings.Cut(text[start:end], "=")
	if !found {
		return change{start, end, r.mask(name)}
	}
	start += len(name) + 1
	switch {
	case r.unmasked[plain(name)]:
		r.show(value)
		return change{}
	case secretName(name):
		return change{start, end, r.mask(value)}
	default:
		return change{start, end, r.maskHere(value)}
	}
}

// URL masks secrets in the query and fragment of a URL, and the password of
// "https://user:password@host/".
func (r *Redactor) URL(raw string) string {
	return r.masked(raw, func(r *Redactor) []change { return r.url(raw) })
}

func (r *Redactor) url(raw string) []change {
	address, fragment, _ := strings.Cut(raw, "#")
	path, query, _ := strings.Cut(address, "?")

	changes := r.text(path, maxDepth)
	changes = append(changes, moved(r.pairs(query, maxDepth), len(path)+1)...)
	return append(changes, moved(r.pairs(fragment, maxDepth), len(address)+1)...)
}

const formType = "application/x-www-form-urlencoded"

func looksLikeJSON(text string) bool {
	return strings.HasPrefix(text, "{") || strings.HasPrefix(text, "[")
}

// Body masks secrets in a decoded text body of the given media type.
func (r *Redactor) Body(text, mediaType string) string {
	return r.masked(text, inBody(text, mediaType))
}

func inBody(text, mediaType string) func(*Redactor) []change {
	// curl sends this type by default, whatever the body is. So look twice.
	if mediaType == formType && !looksLikeJSON(text) {
		return func(r *Redactor) []change { return r.pairs(text, maxDepth) }
	}
	return func(r *Redactor) []change { return r.text(text, maxDepth) }
}

// maxDepth is how often a value inside a value is unpacked. A redirect URL in
// a query, for example, can have a query of its own.
const maxDepth = 3

// pairs masks "a=1&b=2", the format of queries and HTML forms.
func (r *Redactor) pairs(text string, depth int) []change {
	var changes []change
	start := 0
	for pair := range strings.SplitSeq(text, "&") {
		changes = append(changes, moved(r.pair(pair, depth), start)...)
		start += len(pair) + 1
	}
	return changes
}

func (r *Redactor) pair(text string, depth int) []change {
	name, value, found := strings.Cut(text, "=")
	if !found {
		return r.text(text, depth-1)
	}
	start := len(name) + 1
	plainName := plain(unescape(name))
	switch {
	case r.unmasked[plainName]:
		r.show(value)
		return nil
	case secretName(plainName):
		return []change{{start, len(text), r.mask(value)}}
	case secretParameter(plainName):
		return []change{{start, len(text), r.maskHere(value)}}
	}
	return moved(r.unpack(value, depth, true), start)
}

// unpack masks a value whose name is harmless, but which can be a whole encoded
// URL or JSON. atEnd says that nothing follows this value.
func (r *Redactor) unpack(value string, depth int, atEnd bool) []change {
	decoded := unescape(value)
	changes := r.text(decoded, depth-1)
	if decoded == value {
		return changes
	}
	if rewrite(decoded, changes) == decoded {
		return nil // a known secret can still be in it, but masked finds that later
	}
	if r.known != nil {
		changes = append(changes, r.known.find(decoded, *r.shown, r.cut && atEnd)...)
	}
	if r.others != nil {
		changes = r.findOthers(decoded, changes, *r.shown)
	}
	return []change{{0, len(value), url.QueryEscape(rewrite(decoded, changes))}}
}

// unescape undoes the %20 encoding of a query. What is not valid stays as it is.
func unescape(text string) string {
	if decoded, err := url.QueryUnescape(text); err == nil {
		return decoded
	}
	var out strings.Builder
	for i := 0; i < len(text); i++ {
		switch {
		case text[i] == '+':
			out.WriteByte(' ')
		case text[i] == '%' && i+2 < len(text) && isHex(text[i+1]) && isHex(text[i+2]):
			code, _ := strconv.ParseUint(text[i+1:i+3], 16, 8)
			out.WriteByte(byte(code))
			i += 2
		default:
			out.WriteByte(text[i])
		}
	}
	return out.String()
}

func isHex(c byte) bool { return strings.IndexByte("0123456789abcdefABCDEF", c) >= 0 }

// Text masks secrets in any text: JSON, HTML, logs or error messages.
func (r *Redactor) Text(text string) string {
	return r.masked(text, func(r *Redactor) []change { return r.text(text, maxDepth) })
}

// text looks at every part of a text at most once for each depth. A web page can
// send texts that are made to be slow.
func (r *Redactor) text(text string, depth int) []change {
	changes := r.tokens(text)
	if depth <= 0 {
		return changes
	}
	done := 0     // nothing is left to do before this index
	unpacked := 0 // the values of harmless names before this index were unpacked
	for _, f := range findFields(text) {
		if f.start < done {
			continue // part of a value that has just been masked
		}
		shown := r.unmasked[plain(f.name)]
		isSecret := f.secret()
		if !shown && !isSecret && (f.kind != queryField || f.start < unpacked) {
			// A query can be a part of the value of another one, as in ?a=/x?b=y.
			// Both values end at the same place, so this one was unpacked too.
			continue
		}

		end := f.end(text)
		value := text[f.start:end]
		switch {
		case shown:
			r.show(value)
			changes = slices.DeleteFunc(changes, func(c change) bool { return f.start <= c.start && c.end <= end })
		case isSecret:
			changes = append(changes, change{f.start, end, r.field(f, value)})
		default:
			unpacked = end
			if unescape(value) == value {
				continue // there is nothing in it that this text does not show
			}
			found := moved(r.unpack(value, depth, end == len(text)), f.start)
			if len(found) == 0 {
				continue
			}
			changes = append(changes, found...)
		}
		done = end
	}
	return changes
}

// field returns what to show instead of the value of a secret field.
func (r *Redactor) field(f field, value string) string {
	if secretName(f.name) {
		return f.masked(value, r.mask)
	}
	return f.masked(value, r.maskHere)
}
