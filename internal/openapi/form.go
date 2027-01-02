package openapi

import (
	"encoding/json"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// This file turns texts in a URL or a form into values. They have no types, so
// the description says what they can stand for.

// unclear is a value that can be read in more than one way.
type unclear struct{}

// shape is what a schema says about types, without all else.
type shape struct {
	types      []string
	items      any // of a list
	properties map[string]any
	rest       any // the schema of other fields
}

func (s *Spec) shape(schema any) shape {
	var out shape
	left := 1000 // schemas can go in circles
	s.addShape(&out, schema, &left)
	return out
}

func (s *Spec) addShape(out *shape, value any, left *int) {
	schema := object(s.follow(place{value}).value)
	if *left--; schema == nil || *left < 0 {
		return
	}
	out.types = append(out.types, typeList(schema["type"])...)
	if schema["items"] != nil {
		out.items = schema["items"]
	}
	if rest := object(schema["additionalProperties"]); rest != nil {
		out.rest = rest
	}
	for name, each := range object(schema["properties"]) {
		if out.properties == nil {
			out.properties = make(map[string]any)
		}
		out.properties[name] = each
	}
	for _, name := range []string{"allOf", "anyOf", "oneOf"} {
		for _, each := range list(schema[name]) {
			s.addShape(out, each, left)
		}
	}
}

// has says that a value can have one of these types, as far as is known.
func (s shape) has(types ...string) bool {
	return len(s.types) == 0 || s.says(types...)
}

// says is the same, but false if nothing is known.
func (s shape) says(types ...string) bool {
	return slices.ContainsFunc(s.types, func(kind string) bool { return slices.Contains(types, kind) })
}

// readings returns what a text can stand for. The first one is the most likely.
func (s shape) readings(text string) []any {
	var out []any
	if s.has("integer", "number") && jsonNumber.MatchString(text) {
		out = append(out, json.Number(text))
	}
	// Python writes them with a capital letter, and its servers read that.
	if lower := strings.ToLower(text); s.has("boolean") && (lower == "true" || lower == "false") {
		out = append(out, lower == "true")
	}
	if s.says("null") && (text == "" || text == "null") {
		out = append(out, nil)
	}
	if s.says("object", "array") && strings.ContainsAny(text[:min(1, len(text))], "{[") {
		if value, err := decodeJSON([]byte(text)); err == nil {
			out = append(out, value)
		}
	}
	return append(out, text)
}

// single returns one reading, for a value inside of another one.
func (s shape) single(text string) any {
	if s.types == nil || s.says("string") {
		return text
	}
	return s.readings(text)[0]
}

func (s *Spec) listOf(form shape, texts []string) []any {
	items := s.shape(form.items)
	out := make([]any, 0, len(texts))
	for _, text := range texts {
		out = append(out, items.single(text))
	}
	return out
}

// pair is one parameter of a query or a form.
type pair struct{ name, value, raw string }

// parsePairs keeps what it can read, other than url.ParseQuery, for which a
// semicolon is a mistake.
func parsePairs(text string) []pair {
	var out []pair
	for part := range strings.SplitSeq(text, "&") {
		if part == "" {
			continue
		}
		name, raw, _ := strings.Cut(part, "=")
		p := pair{name, raw, raw}
		if text, err := url.QueryUnescape(name); err == nil {
			p.name = text
		}
		if text, err := url.QueryUnescape(raw); err == nil {
			p.value = text
		}
		out = append(out, p)
	}
	return out
}

func valuesOf(pairs []pair, name string) (values, raw []string) {
	for _, p := range pairs {
		if p.name == name {
			values, raw = append(values, p.value), append(raw, p.raw)
		}
	}
	return values, raw
}

// A node is a field of a form. Names such as items[0][price] make a tree.
type node struct {
	texts  []string
	fields map[string]*node
}

func (n *node) field(name string) *node {
	if n.fields == nil {
		n.fields = make(map[string]*node)
	}
	if n.fields[name] == nil {
		n.fields[name] = new(node)
	}
	return n.fields[name]
}

// formValue reads a form as the object that the schema describes.
func (s *Spec) formValue(text string, schema any) any {
	form := s.shape(schema)
	var root node
	for _, p := range parsePairs(text) {
		at := &root
		for _, name := range nameParts(p.name, form) {
			at = at.field(name)
		}
		at.texts = append(at.texts, p.value)
	}
	out := make(map[string]any)
	for name, field := range root.fields {
		out[name] = s.nodeValue(field, form.inside(name), 20)
	}
	return out
}

// nameParts splits items[0][price] into three parts, unless the description
// itself has a field with such a name.
func nameParts(name string, form shape) []string {
	open := strings.IndexByte(name, '[')
	if _, known := form.properties[name]; known || open <= 0 || !strings.HasSuffix(name, "]") {
		return []string{name}
	}
	parts := append([]string{name[:open]}, strings.Split(name[open+1:len(name)-1], "][")...)
	if len(parts) > 20 {
		return []string{name}
	}
	return parts
}

func (s shape) inside(name string) any {
	if own, ok := s.properties[name]; ok {
		return own
	}
	return s.rest
}

func (s *Spec) nodeValue(n *node, schema any, depth int) any {
	form := s.shape(schema)
	switch {
	case len(n.fields) > 0 && len(n.texts) > 0 || depth == 0:
		return unclear{}
	case len(n.fields) == 0 && form.says("array"):
		if len(n.texts) == 1 {
			if value, ok := form.readings(n.texts[0])[0].([]any); ok {
				return value
			}
		}
		return s.listOf(form, n.texts)
	case len(n.fields) == 0 && len(n.texts) == 1:
		return form.single(n.texts[0])
	case len(n.fields) == 0:
		return unclear{} // one value, several times
	}
	// expand[]=a&expand[]=b
	if all := n.fields[""]; all != nil {
		if len(n.fields) > 1 || len(all.fields) > 0 {
			return unclear{} // it is not certain which ones belong together
		}
		return s.listOf(form, all.texts)
	}
	if !form.says("object") && numbered(n.fields) {
		out := make([]any, len(n.fields))
		for name, field := range n.fields {
			i, _ := strconv.Atoi(name)
			out[i] = s.nodeValue(field, form.items, depth-1)
		}
		return out
	}
	out := make(map[string]any)
	for name, field := range n.fields {
		out[name] = s.nodeValue(field, form.inside(name), depth-1)
	}
	return out
}

// numbered says that the names are 0, 1, 2 and so on.
func numbered(fields map[string]*node) bool {
	for i := range len(fields) {
		if fields[strconv.Itoa(i)] == nil {
			return false
		}
	}
	return true
}
