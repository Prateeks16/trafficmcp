package redact

import (
	"regexp"
	"strings"
)

// fieldPattern finds the names of fields in any text. It does not parse the
// text as JSON or HTML, because the text can be a mix (JSON in a script in a
// page), can be damaged, and can end anywhere. The three alternatives are:
//
//  1. "name":  in JSON. Inside a JSON string, the quotes are \" instead. A
//     name has no "=", or a quoted URL would count as one, and hide its query:
//     Get "http://host/?token=abc": EOF
//  2. name=    in a query, after ? or & or # (or their escaped forms), or at
//     the very beginning of the text.
//  3. The head of one part of a multipart form, up to the empty line.
var fieldPattern = regexp.MustCompile(
	`(\\*)"([^"\\=]{1,100})\\*"\s*:\s*` +
		`|(?:^|[?&#]|&amp;|\\u0026)([^=&?#\s"<>\\]{1,100})=` +
		`|(?i:content-disposition:\s*form-data;[^\r\n]*\bname=)"([^"\r\n]{1,100})"[^\r\n]*\r?\n(?:[^\r\n]+\r?\n)*\r?\n`)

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

func findFields(text string) []field {
	var fields []field
	for _, m := range fieldPattern.FindAllStringSubmatchIndex(text, -1) {
		// m holds pairs of indexes: first of the whole match, then of each
		// group in parentheses. They are -1 for a group that did not match.
		f := field{start: m[1]}
		switch {
		case m[4] >= 0:
			f.kind, f.name = jsonField, text[m[4]:m[5]]
			f.quote = text[m[2]:m[3]] + `"`
		case m[6] >= 0:
			f.kind, f.name = queryField, unescape(text[m[6]:m[7]])
		default:
			f.kind, f.name = multipartField, text[m[8]:m[9]]
		}
		fields = append(fields, f)
	}
	return fields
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
