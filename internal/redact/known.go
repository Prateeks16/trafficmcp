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
			if !r.unmasked[plain(name)] {
				found = append(found, afterScheme(name, value)...)
			}
		}
	}
	return found
}

// afterScheme returns the secret in a header such as "X-Auth-Token: Bearer s3cret".
// Header masks both words, but a server repeats mostly the second one.
func afterScheme(name, value string) []string {
	name = plain(name)
	if !secretName(name) || name == "cookie" || name == "setcookie" {
		return nil
	}
	var found []string
	if _, secret, ok := strings.Cut(value, " "); ok {
		found = append(found, strings.TrimSpace(secret))
	}
	if strings.HasSuffix(name, "authorization") && schemePattern.FindString(value) == "" {
		found = append(found, strings.Fields(value)...) // "MyScheme id s3cret"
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

// maxForms is about how much memory the different ways to write the secrets of one
// request may take. A request can be made of nothing but secrets. Past this limit,
// only the way that the client used is known.
const maxForms = 2 << 20 // 2 MB

// NewSecrets prepares these texts, in the form that they have and in every other
// form that a server is likely to make of them.
func NewSecrets(texts []string) *Secrets {
	s := &Secrets{texts: slices.Compact(slices.Sorted(slices.Values(texts))), starts: make(map[[minKnown]byte]bool)}
	size := 0
	for _, text := range s.texts {
		for _, decoded := range decodedForms(text) {
			if secretNames[plain(decoded)] {
				continue // {"password":"password"}: masked, it would hide all such names
			}
			forms := []string{decoded}
			if size < maxForms {
				forms = encodedForms(decoded)
			}
			for _, form := range forms {
				if utf8.RuneCountInString(form) >= minKnown {
					s.forms = append(s.forms, pieces(form)...)
					size += len(form) + 100
				}
			}
			if size >= maxForms {
				break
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

const (
	pieceSize = 256
	pieceStep = 200
)

// pieces cuts a very long secret into parts that overlap. They are looked for one
// by one, or each letter in "aaaa..." would be compared with all that follow.
func pieces(form string) []string {
	var found []string
	for len(form) > pieceSize {
		found = append(found, form[:runeStart(form, pieceSize)])
		form = form[runeStart(form, pieceStep):]
	}
	return append(found, form)
}

// runeStart returns i, or the start of the character that i is inside of. A secret
// can also be bytes that are no text. These are cut at i, because going back
// further could end at 0, and then pieces would never get to the end.
func runeStart(text string, i int) int {
	for back := range utf8.UTFMax {
		if utf8.RuneStart(text[i-back]) {
			return i - back
		}
	}
	return i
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
	const maxCount = 50
	size := 0
	forms, seen := []string{secret}, map[string]bool{secret: true}
	for i := 0; i < len(forms) && len(forms) < maxCount && size < maxForms; i++ {
		for _, form := range decode(forms[i]) {
			if !seen[form] {
				forms, seen[form] = append(forms, form), true
				size += len(form)
			}
		}
	}
	return forms
}

// decode undoes one encoding, in each way that is possible.
func decode(text string) []string {
	forms := []string{strings.Trim(text, "\" \t\r\n"), html.UnescapeString(text), unescape(text)}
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

// Cut returns a Redactor for a text that may have been cut off anywhere, if cut is
// true. Then the start of a known secret is masked too, at the end of the text.
func (r *Redactor) Cut(cut bool) *Redactor {
	if r.known == nil || r.cut == cut {
		return r
	}
	other := *r
	other.cut = cut
	return &other
}

// HasKnown reports whether a text has one of the secrets that With added.
func (r *Redactor) HasKnown(text string) bool {
	return r.known != nil && len(r.known.find(text, nil, false)) > 0
}

// masked calls find, which finds the secrets of a text by their names and looks,
// and masks these and the known ones.
//
// The user can have unmasked a name whose value is one of the known secrets. That
// is a decision to see it. So where its value is shown, it is not masked.
func (r *Redactor) masked(text string, find func(*Redactor) []change) string {
	return rewrite(text, r.changes(text, find))
}

func (r *Redactor) changes(text string, find func(*Redactor) []change) []change {
	if r.known == nil && r.others == nil {
		return find(r)
	}
	var shown []string
	noting := *r
	noting.shown = &shown
	changes := find(&noting)
	if r.known != nil {
		changes = append(changes, r.known.find(text, shown, r.cut)...)
	}
	if r.others != nil {
		changes = r.findOthers(text, changes, shown)
	}
	return changes
}

// WithOthers returns a Redactor that also masks the secrets of another exchange, for
// an answer that shows both.
//
// An agent can write one of the two itself, with its guesses as "secrets" or as the
// text. So no answer may depend on whether a part of a secret was right: these count
// only as a whole, never at the end of a text that was cut off (see Cut), and only in
// the parts of the text that are shown anyway. If "token=h" could match over the
// border of a masked value, the mask would grow for the right letter.
func (r *Redactor) WithOthers(secrets *Secrets) *Redactor {
	if secrets == nil || len(secrets.forms) == 0 {
		return r
	}
	other := *r
	other.others = secrets
	return &other
}

// findOthers adds what WithOthers masks to the changes of a text.
func (r *Redactor) findOthers(text string, changes []change, shown []string) []change {
	changes = merge(text, changes)
	var found []change
	start := 0
	search := func(end int) {
		found = append(found, moved(r.others.find(text[start:end], shown, false), start)...)
	}
	for _, own := range changes {
		search(own.start)
		start = own.end
	}
	search(len(text))
	return append(changes, found...)
}

// find finds the secrets in a text, except in the values that are shown. With cut,
// the start of a secret counts too if the text ends inside of it.
func (s *Secrets) find(text string, shown []string, cut bool) []change {
	var changes []change
	add := func(start, end int) {
		if !slices.ContainsFunc(shown, func(value string) bool { return strings.Contains(value, text[start:end]) }) {
			changes = append(changes, change{start, end, mask(text[start:end])})
		}
	}
	for i := 0; i < len(text); i++ {
		end := i + s.longestAt(text[i:])
		if end == i {
			if cut && s.startsWith(text[i:]) {
				add(i, len(text))
				break
			}
			continue
		}
		// Another secret can begin inside of this one, and end after it.
		for inside := i + 1; inside < end; inside++ {
			end = max(end, inside+s.longestAt(text[inside:]))
			if cut && s.startsWith(text[inside:]) {
				end = len(text)
			}
		}
		add(i, end)
		i = end - 1
	}
	return changes
}

// startsWith reports whether a secret starts with this text. A text that is short
// is no sign of a secret.
func (s *Secrets) startsWith(text string) bool {
	if len(text) < minKnown || len(text) > pieceSize || !s.starts[[minKnown]byte([]byte(text[:minKnown]))] {
		return false
	}
	i, _ := slices.BinarySearch(s.forms, text)
	return i < len(s.forms) && strings.HasPrefix(s.forms[i], text)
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
