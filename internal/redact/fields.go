package redact

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

type fieldKind int

const (
	jsonField fieldKind = iota
	queryField
	multipartField
)

// field is a name that was found in a text.
type field struct {
	kind  fieldKind
	name  string
	start int    // index of the value in the text
	quote string // JSON only: what a quote looks like here, such as \"
}

// secret reports whether the name says that the value is a secret.
func (f field) secret() bool {
	if f.kind == jsonField {
		return secretName(f.name)
	}
	return secretParameter(f.name)
}

// findFields finds the names of fields in any text. It does not parse the text as
// JSON or HTML, because the text can be a mix (JSON in a script in a page), can be
// damaged, and can end anywhere. There are three kinds:
//
//  1. "name":  in JSON. Inside a JSON string, the quotes are \" instead. A
//     name has no "=", or a quoted URL would count as one, and hide its query:
//     Get "http://host/?token=abc": EOF
//  2. name=    in a query, after ? or & or # (or their escaped forms), at the
//     very beginning of the text, or as the value of another one: ?a=name=
//  3. The head of one part of a multipart form, up to the empty line.
//
// A regular expression would do, but is slow. Long texts are common, such as the
// requests to a model API. The one in fields_test.go says the same as this code.
func findFields(text string) []field {
	var fields []field
	mayStart := true // a name may begin here without a sign in front of it
	for i := 0; i < len(text); {
		f, ok := fieldAt(text[i:], mayStart)
		mayStart = ok && f.kind == queryField
		if ok {
			f.start += i
			fields = append(fields, f)
			i = f.start
			continue
		}
		// None of these backslashes starts a field, but "\u0026" can use the last.
		if run := backslashes(text[i:]); run > 1 {
			i += run - 1
		} else {
			i++
		}
	}
	return fields
}

// fieldAt returns the field that begins right at the start of a text. With mayStart,
// that can be the name of a query field.
func fieldAt(rest string, mayStart bool) (field, bool) {
	switch rest[0] {
	case '"', '\\':
		if f, ok := jsonName(rest); ok {
			return f, true
		}
		if strings.HasPrefix(rest, `\u0026`) {
			return queryName(rest, len(`\u0026`))
		}
	case '?', '&', '#':
		if f, ok := queryName(rest, 1); ok {
			return f, true
		}
		if strings.HasPrefix(rest, "&amp;") {
			return queryName(rest, len("&amp;"))
		}
	case 'c', 'C':
		if f, ok := multipartName(rest); ok {
			return f, true
		}
	}
	if mayStart {
		return queryName(rest, 0)
	}
	return field{}, false
}

// maxName is the longest name of a field, in characters.
const maxName = 100

// jsonName reads "name": with any number of backslashes in front of the quotes.
func jsonName(text string) (field, bool) {
	open := backslashes(text) + 1 // the index after the first quote
	if open > len(text) || text[open-1] != '"' {
		return field{}, false
	}
	name, ok := nameUntil(text[open:], "\"\\=")
	if !ok {
		return field{}, false
	}
	end := open + len(name)
	end += backslashes(text[end:])
	if !strings.HasPrefix(text[end:], `"`) {
		return field{}, false
	}
	end = skipSpace(text, end+1)
	if !strings.HasPrefix(text[end:], ":") {
		return field{}, false
	}
	return field{kind: jsonField, name: name, quote: text[:open], start: skipSpace(text, end+1)}, true
}

// queryName reads name= from an index on.
func queryName(text string, from int) (field, bool) {
	name, ok := nameUntil(text[from:], "=&?# \t\n\f\r\"<>\\")
	end := from + len(name)
	if !ok || text[end] != '=' {
		return field{}, false
	}
	return field{kind: queryField, name: unescape(name), start: end + 1}, true
}

const partHeader = "content-disposition:"

// These are more than the head of a part of a form ever has, in bytes.
const (
	maxPartHead = 8 << 10
	maxPartName = 1 << 10 // up to its name
)

// partName finds the name in Content-Disposition: form-data; name="photo".
var partName = regexp.MustCompile(`^(?i)\s*form-data;[^\r\n]*\bname="([^"\r\n]{1,100})"`)

// multipartName reads the head of one part of a form.
func multipartName(text string) (field, bool) {
	if len(text) < len(partHeader) || !strings.EqualFold(text[:len(partHeader)], partHeader) {
		return field{}, false
	}
	head := text[:min(len(text), maxPartHead)]
	m := partName.FindStringSubmatchIndex(head[len(partHeader):min(len(head), maxPartName)])
	if m == nil {
		return field{}, false
	}
	name := head[len(partHeader)+m[2] : len(partHeader)+m[3]]
	i := len(partHeader) + m[1]
	for first := true; ; first = false {
		length := strings.IndexByte(head[i:], '\n')
		if length < 0 {
			return field{}, false
		}
		line := head[i : i+length]
		i += length + 1
		if !first && (line == "" || line == "\r") { // the first one is the rest after the name
			return field{kind: multipartField, name: name, start: i}, true
		}
	}
}

// nameUntil returns what stands before the first of these characters. It reports
// false if that is empty, too long for a name, or the end of the text.
func nameUntil(text, characters string) (string, bool) {
	near := text[:min(len(text), maxName*utf8.UTFMax+1)]
	end := strings.IndexAny(near, characters)
	if end < 1 || utf8.RuneCountInString(near[:end]) > maxName {
		return "", false
	}
	return near[:end], true
}

func backslashes(text string) int { return len(text) - len(strings.TrimLeft(text, `\`)) }

func skipSpace(text string, i int) int {
	return len(text) - len(strings.TrimLeft(text[i:], " \t\n\f\r"))
}

// end returns the index just after the value. If the text was cut off inside
// the value, that is the end of the text.
func (f field) end(text string) int {
	rest := text[f.start:]
	length := len(rest)
	switch f.kind {
	case jsonField:
		length = f.jsonLength(rest)
	case queryField:
		if i := strings.IndexAny(rest, "&#\"<>\\ \t\r\n"); i >= 0 {
			length = i
		}
	case multipartField:
		if i := strings.Index(rest, "\n--"); i >= 0 { // the next boundary
			length = i
		}
	}
	return f.start + length
}

// masked returns a value with its secret masked, so that JSON stays valid.
func (f field) masked(value string, mask func(string) string) string {
	if f.kind != jsonField {
		return mask(value)
	}
	switch value {
	case "null", "true", "false", "{}", "[]":
		return value // these say something about the program, but no secret
	}
	content := strings.TrimPrefix(value, f.quote)
	if len(content) < len(value) {
		content = strings.TrimSuffix(content, f.quote)
	}
	return f.quote + mask(content) + f.quote
}

// jsonLength returns the length of the JSON value at the start of text.
func (f field) jsonLength(text string) int {
	if strings.HasPrefix(text, f.quote) {
		return f.stringLength(text)
	}
	if !strings.HasPrefix(text, "{") && !strings.HasPrefix(text, "[") {
		if i := strings.IndexAny(text, ",}] \t\r\n\\<"); i >= 0 {
			return i // a number, true, false or null
		}
		return len(text)
	}

	// An object or array ends where every bracket has been closed. Brackets
	// inside of strings do not count.
	open := 0
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '{', '[':
			open++
		case '}', ']':
			open--
			if open == 0 {
				return i + 1
			}
		case f.quote[0]:
			if strings.HasPrefix(text[i:], f.quote) {
				i += f.stringLength(text[i:]) - 1
			}
		}
	}
	return len(text)
}

// stringLength returns the length of the JSON string at the start of text,
// with its quotes.
//
// The end is the first quote that is not escaped. At the top level, a quote is
// escaped if an odd number of backslashes comes before it. Every level of JSON
// in a JSON string doubles the backslashes: an end quote has 0, 1 or 3 of them
// at levels 0, 1 and 2, plus any multiple of 2, 4 or 8 for backslashes that
// belong to the content.
func (f field) stringLength(text string) int {
	own := len(f.quote) - 1 // backslashes of an end quote at this level
	backslashes := 0
	for i := len(f.quote); i < len(text); i++ {
		switch text[i] {
		case '\\':
			backslashes++
			continue
		case '"':
			if backslashes%(2*(own+1)) == own {
				return i + 1
			}
		}
		backslashes = 0
	}
	return len(text)
}
