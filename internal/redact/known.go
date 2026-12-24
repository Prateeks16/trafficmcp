package redact

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"html"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// This file is for secrets that are known already. When an agent sends a request
// again, the server can repeat a password of that request in any form and at any
// place, where no name tells that it is one.

// SecretsInHeaders returns what Header masks in these headers.
func (r *Redactor) SecretsInHeaders(headers map[string][]string) []string {
	var found []string
	r = r.recording(&found)
	for name, values := range headers {
		for _, value := range values {
			r.Header(name, value)
			if strings.EqualFold(name, "Authorization") && !r.unmasked[plain(name)] && schemePattern.FindString(value) == "" {
				found = append(found, strings.Fields(value)...) // "MyScheme s3cret"
			}
		}
	}
	return found
}

// SecretsInURL returns what URL masks.
func (r *Redactor) SecretsInURL(raw string) []string {
	var found []string
	r.recording(&found).URL(raw)
	return found
}

// SecretsInBody returns what Body masks.
func (r *Redactor) SecretsInBody(text, mediaType string) []string {
	var found []string
	r.recording(&found).Body(text, mediaType)
	return found
}

// recording returns a Redactor that also writes down what it masks.
func (r *Redactor) recording(found *[]string) *Redactor {
	return &Redactor{unmasked: r.unmasked, found: found}
}

// minKnown is the length from which on a known secret is masked. A shorter one,
// such as the "1" of a cookie, is a part of too many other texts.
const minKnown = 6

// Secrets are known secrets, prepared for finding them in long texts. They never
// change. A nil *Secrets has none.
type Secrets struct {
	texts []string
	// forms are all ways to write the texts, in alphabetical order.
	forms []string
	// starts has the first bytes of all forms. Most places in a text can be
	// skipped with it.
	starts map[[minKnown]byte]bool
}

// NewSecrets prepares these texts, in the form that they have and in every other
// form that a server is likely to make of them.
func NewSecrets(texts []string) *Secrets {
	s := &Secrets{texts: slices.Compact(slices.Sorted(slices.Values(texts))), starts: make(map[[minKnown]byte]bool)}
	for _, text := range s.texts {
		for _, plain := range decodedForms(text) {
			for _, form := range encodedForms(plain) {
				if utf8.RuneCountInString(form) >= minKnown {
					s.forms = append(s.forms, form)
				}
			}
		}
	}
	slices.Sort(s.forms)
	s.forms = slices.Clip(slices.Compact(s.forms))
	for _, form := range s.forms {
		s.starts[[minKnown]byte([]byte(form[:minKnown]))] = true
	}
	return s
}

// Texts returns what NewSecrets got.
func (s *Secrets) Texts() []string {
	if s == nil {
		return nil
	}
	return s.texts
}

// Size is about how much memory the secrets take.
func (s *Secrets) Size() int64 {
	if s == nil {
		return 0
	}
	size := int64(24 * len(s.starts))
	for _, list := range [][]string{s.texts, s.forms} {
		for _, text := range list {
			size += int64(16 + len(text))
		}
	}
	return size
}

// decodedForms returns a secret as it is, and what it means if it is encoded, even
// if that is done more than once: a cookie can be base64, and that in a URL.
func decodedForms(secret string) []string {
	const maxForms = 50
	forms, seen := []string{secret}, map[string]bool{secret: true}
	for i := 0; i < len(forms) && len(forms) < maxForms; i++ {
		for _, form := range decode(forms[i]) {
			if !seen[form] {
				forms, seen[form] = append(forms, form), true
			}
		}
	}
	return forms
}

// decode undoes one encoding, in each way that is possible.
func decode(text string) []string {
	forms := []string{strings.Trim(text, "\" \t\r\n"), html.UnescapeString(text)}
	if form, err := url.QueryUnescape(text); err == nil {
		forms = append(forms, form)
	}
	if form, err := url.PathUnescape(text); err == nil {
		forms = append(forms, form)
	}
	var inJSON any
	if strings.HasPrefix(text, "{") || strings.HasPrefix(text, "[") {
		if json.Unmarshal([]byte(text), &inJSON) == nil {
			forms = append(forms, secretsIn(inJSON)...)
		}
	} else if strings.Contains(text, `\`) && json.Unmarshal([]byte(`"`+text+`"`), &inJSON) == nil {
		forms = append(forms, inJSON.(string))
	}
	// There are two alphabets, and "=" at the end is optional.
	usual := strings.NewReplacer("-", "+", "_", "/").Replace(strings.TrimRight(text, "="))
	if data, err := base64.RawStdEncoding.DecodeString(usual); err == nil && isReadable(data) {
		forms = append(forms, string(data))
		if _, password, found := strings.Cut(string(data), ":"); found { // a login is user:password
			forms = append(forms, password)
		}
	}
	return forms
}

// secretsIn returns those texts in a JSON value that can be secrets. A cookie with
// settings also has texts such as "status" and "en-GB". Masked everywhere, they
// would make an answer hard to read, and protect nothing.
func secretsIn(value any) []string {
	var found []string
	switch value := value.(type) {
	case string:
		if len(value) >= longText || looksRandom(value) {
			found = append(found, value)
		}
	case []any:
		for _, item := range value {
			found = append(found, secretsIn(item)...)
		}
	case map[string]any:
		for name, item := range value {
			if text, isText := item.(string); isText && secretName(name) {
				found = append(found, text)
			} else {
				found = append(found, secretsIn(item)...)
			}
		}
	}
	return found
}

// longText is the length from which on a text counts as a secret, even if it does
// not look like one.
const longText = 12

var (
	letters = regexp.MustCompile(`^\p{L}+$`)
	// digits next to letters, as in "x7k2", or capital letters inside of a word.
	random = regexp.MustCompile(`\p{L}\d|\d\p{L}|\p{Ll}\p{Lu}`)
)

func looksRandom(text string) bool { return random.MatchString(text) }

// isWord reports whether a text is a short plain word, such as "dark".
func isWord(text string) bool {
	return len(text) < longText && letters.MatchString(text) && !looksRandom(text)
}

// isReadable tells text from the noise that other data makes as base64.
func isReadable(data []byte) bool {
	return utf8.Valid(data) && !bytes.ContainsFunc(data, func(c rune) bool { return !unicode.IsPrint(c) && !unicode.IsSpace(c) })
}

var percentCode = regexp.MustCompile(`%[0-9A-F]{2}`)

// encodedForms returns a text as it can look in a URL, in JSON and in HTML.
func encodedForms(text string) []string {
	var inJSON strings.Builder
	encoder := json.NewEncoder(&inJSON)
	encoder.SetEscapeHTML(false)
	encoder.Encode(text) // cannot fail for a string
	plainJSON := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(inJSON.String()), `"`), `"`)
	escapedJSON, _ := json.Marshal(text)

	forms := []string{
		text, html.EscapeString(text), url.QueryEscape(text), url.PathEscape(text),
		plainJSON, strings.ReplaceAll(plainJSON, "/", `\/`), string(escapedJSON[1 : len(escapedJSON)-1]),
	}
	for _, form := range forms[2:4] {
		forms = append(forms, percentCode.ReplaceAllStringFunc(form, strings.ToLower))
	}
	return forms
}

// With returns a Redactor that also masks these secrets, whatever is around them.
func (r *Redactor) With(secrets *Secrets) *Redactor {
	if secrets == nil || len(secrets.forms) == 0 {
		return r
	}
	return &Redactor{unmasked: r.unmasked, known: secrets}
}

// HasKnown reports whether a text has one of the secrets that With added.
func (r *Redactor) HasKnown(text string) bool { return r.maskKnown(text) != text }

func (r *Redactor) maskKnown(text string) string {
	if r.known == nil {
		return text
	}
	return r.known.mask(text)
}

func (s *Secrets) mask(text string) string {
	var out strings.Builder
	done := 0 // everything before this index is already in out
	for i := 0; i < len(text); i++ {
		end := i + s.longestAt(text[i:])
		if end == i {
			continue
		}
		// Another secret can begin inside of this one, and end after it.
		for inside := i + 1; inside < end; inside++ {
			end = max(end, inside+s.longestAt(text[inside:]))
		}
		out.WriteString(text[done:i])
		out.WriteString(mask(text[i:end]))
		done = end
		i = end - 1
	}
	if done == 0 {
		return text
	}
	return out.String() + text[done:]
}

// longestAt returns the length of the longest form that a text starts with, or 0.
func (s *Secrets) longestAt(text string) int {
	for len(text) >= minKnown && s.starts[[minKnown]byte([]byte(text[:minKnown]))] {
		i, found := slices.BinarySearch(s.forms, text)
		if found {
			return len(text)
		}
		if i == 0 {
			return 0
		}
		// In alphabetical order, the form that we look for is this one, or a
		// shorter one that both texts start with.
		before := s.forms[i-1]
		same := commonStart(text, before)
		if same == len(before) {
			return same
		}
		text = text[:same]
	}
	return 0
}

func commonStart(a, b string) int {
	n := min(len(a), len(b))
	for i := range n {
		if a[i] != b[i] {
			return i
		}
	}
	return n
}
