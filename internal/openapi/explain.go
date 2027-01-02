package openapi

import (
	"cmp"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// A finding is one thing that is wrong with a value. It says nothing of what
// the value is, beyond its type.
type finding struct {
	at   *path  // the way to the value
	name string // of a field in it that is missing or too much
	text string

	types []string // the ones that it could have, if its type is wrong
	fixed bool     // the description lists the only values that are allowed
}

// explainChoice is for a value that fits none of several forms. Only the one
// that it is meant to be is of interest.
func explainChoice(results []verdict, value any, at *path) []finding {
	var near [][]finding
	var types []string
	onlyTypes := true
	for _, result := range results {
		far := false
		for _, found := range result.findings {
			// A field with another fixed value, such as type: "card", marks another form.
			deep := found.at.level() - at.level()
			far = far || deep == 0 && found.types != nil || deep <= 1 && found.fixed
		}
		if len(result.findings) == 1 && result.findings[0].types != nil && result.findings[0].at.level() == at.level() {
			types = append(types, result.findings[0].types...)
		} else {
			onlyTypes = false
		}
		if !far {
			near = append(near, result.findings)
		}
	}
	switch {
	case len(near) == 1:
		return near[0]
	case onlyTypes && len(types) > 0:
		return []finding{typeFinding(at, types, value)}
	case len(results) == 1:
		return results[0].findings
	}
	return []finding{{at: at, text: fmt.Sprintf("fits none of the %d forms that the description allows", len(results))}}
}

var typeNames = map[string]string{
	"integer": "a whole number", "number": "a number", "string": "text", "boolean": "true or false",
	"array": "a list", "object": "an object", "null": "null",
}

func typeFinding(at *path, wanted []string, value any) finding {
	var names []string
	for _, each := range wanted {
		if name := typeNames[each]; name != "" && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	is := typeNames[typeOf(value)]
	if typeOf(value) == "number" && slices.Contains(wanted, "integer") {
		is = "one with decimals"
	}
	return finding{at: at, text: "must be " + strings.Join(names, " or ") + ", but is " + is, types: wanted}
}

func count(n int, what string) string {
	switch {
	case n == 1:
		return "1 " + what
	case what == "entry":
		return fmt.Sprintf("%d entries", n)
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// choices lists values of the description.
func choices(values []any) string {
	var texts []string
	for _, value := range values[:min(len(values), 12)] {
		var text strings.Builder
		encoder := json.NewEncoder(&text)
		encoder.SetEscapeHTML(false)
		if encoder.Encode(value) != nil {
			continue
		}
		texts = append(texts, shorten(strings.TrimSpace(text.String())))
	}
	if len(values) > len(texts) {
		texts = append(texts, fmt.Sprintf("and %d more", len(values)-len(texts)))
	}
	if len(texts) == 1 {
		return texts[0]
	}
	return "one of " + strings.Join(texts, ", ")
}

// cut keeps a list short.
func cut(texts []string, most int) []string {
	if len(texts) <= most {
		return texts
	}
	return append(slices.Clone(texts[:most]), fmt.Sprintf("and %d more", len(texts)-most))
}

func shorten(text string) string {
	const most = 120
	if len(text) <= most {
		return text
	}
	if runes := []rune(text[:min(len(text), 4*most)]); len(runes) > most {
		return string(runes[:most]) + "..."
	}
	return text
}

// steps returns the whole way, from the outside in.
func (p *path) steps() []*path {
	var all []*path
	for ; p != nil; p = p.up {
		all = append(all, p)
	}
	slices.Reverse(all)
	return all
}

// byPlace sorts findings in the order of their fields.
func byPlace(a, b finding) int {
	return cmp.Or(slices.CompareFunc(a.at.down(a.name, -1).steps(), b.at.down(b.name, -1).steps(), func(a, b *path) int {
		return cmp.Or(cmp.Compare(a.index, b.index), cmp.Compare(a.name, b.name))
	}))
}

// shownSteps is how much of a long way is worth reading.
const shownSteps = 20

// where writes the way to a field as in JavaScript: items[0].quantity.
func (f finding) where() string {
	var out strings.Builder
	steps := f.at.steps()
	if f.name != "" {
		steps = append(steps, &path{name: f.name, index: -1})
	}
	if len(steps) > shownSteps {
		out.WriteString("...")
		steps = steps[len(steps)-shownSteps:]
	}
	for _, step := range steps {
		if step.index >= 0 {
			fmt.Fprintf(&out, "[%d]", step.index)
			continue
		}
		name := nameText(step.name)
		if out.Len() > 0 && name[0] != '[' {
			out.WriteByte('.')
		}
		out.WriteString(name)
	}
	return out.String()
}

var simpleName = regexp.MustCompile(`^[\pL_$@-][\pL\pN_$@:-]*$`)

// nameText writes a name, in brackets if it has special characters.
func nameText(name string) string {
	if simpleName.MatchString(name) {
		return shorten(name)
	}
	return "[" + quote(name) + "]"
}

// quote is for names from outside, which can have any characters.
func quote(text string) string {
	if !strings.ContainsFunc(text, func(r rune) bool { return !unicode.IsPrint(r) || r == '"' }) {
		return `"` + shorten(text) + `"`
	}
	return strconv.QuoteToASCII(shorten(text))
}
