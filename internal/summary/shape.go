package summary

import (
	"encoding/json"
	"fmt"
	"strings"
)

// maxShape is the longest outline that Shape returns, in characters.
const maxShape = 1500

// fewKeys is how many keys of an object are always shown one by one. An object
// with more than manyKeys keys is never a record, whatever the keys look like.
const (
	fewKeys  = 8
	manyKeys = 30
)

// Shape describes what a JSON text looks like, without its values:
//
//	{"users": [{"id": number, "email": string}] (120 items), "next": string}
//
// An array shows its first element, and how many there are. Inside that
// element, nothing is counted, as it would be true for the first one only.
//
// Some objects are really lists, with a version or an ID as the key of each
// item. If the keys and values look like that (see isList), only the first one is
// shown:
//
//	{"versions": {<24 keys like "0.1.0">: {"name": string}}}
//
// A very long outline is cut and ends in "...". Shape reports false if the text
// is not one complete JSON value.
func Shape(text string) (string, bool) {
	// Valid also refuses texts with thousands of brackets inside each other.
	// The functions below call themselves for each level, and would run out of
	// memory.
	if !json.Valid([]byte(text)) {
		return "", false
	}
	root, err := readShape(json.NewDecoder(strings.NewReader(text)))
	if err != nil {
		return "", false
	}
	var out strings.Builder
	root.write(&out, true)
	if runes := []rune(out.String()); len(runes) > maxShape {
		return string(runes[:maxShape-3]) + "...", true
	}
	return out.String(), true
}

// shape is the outline of one JSON value.
type shape struct {
	kind   string   // "object", "array", "string", "number", "boolean" or "null"
	keys   []string // objects only
	values []*shape // of an object: one for each key; of an array: the first one
	items  int      // arrays only: how many there are
}

// readShape reads the next value. Unmarshal would work too, but it loses the
// order of the keys. Reading piece by piece keeps the order of the server.
func readShape(decoder *json.Decoder) (*shape, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	switch token := token.(type) {
	case json.Delim: // "{" or "[", since the decoder checks that brackets match
		if token == '{' {
			return readObject(decoder)
		}
		return readArray(decoder)
	case string:
		return &shape{kind: "string"}, nil
	case float64:
		return &shape{kind: "number"}, nil
	case bool:
		return &shape{kind: "boolean"}, nil
	default:
		return &shape{kind: "null"}, nil
	}
}

func readObject(decoder *json.Decoder) (*shape, error) {
	object := &shape{kind: "object"}
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		value, err := readShape(decoder)
		if err != nil {
			return nil, err
		}
		object.keys = append(object.keys, fmt.Sprint(key))
		object.values = append(object.values, value)
	}
	_, err := decoder.Token() // the closing bracket
	return object, err
}

func readArray(decoder *json.Decoder) (*shape, error) {
	array := &shape{kind: "array"}
	for ; decoder.More(); array.items++ {
		if array.items == 0 {
			first, err := readShape(decoder)
			if err != nil {
				return nil, err
			}
			array.values = append(array.values, first)
			continue
		}
		var skipped json.RawMessage
		if err := decoder.Decode(&skipped); err != nil {
			return nil, err
		}
	}
	_, err := decoder.Token() // the closing bracket
	return array, err
}

// write writes the outline. With counts, it says how many items arrays have.
func (s *shape) write(out *strings.Builder, counts bool) {
	switch s.kind {
	case "object":
		s.writeObject(out, counts)
	case "array":
		s.writeArray(out, counts)
	default:
		out.WriteString(s.kind)
	}
}

func (s *shape) writeObject(out *strings.Builder, counts bool) {
	if s.isList() {
		fmt.Fprintf(out, "{<%d keys like %q>: ", len(s.keys), s.keys[0])
		s.values[0].write(out, false)
		out.WriteString("}")
		return
	}
	out.WriteString("{")
	for i, key := range s.keys {
		if i > 0 {
			out.WriteString(", ")
		}
		fmt.Fprintf(out, "%q: ", key)
		s.values[i].write(out, counts)
	}
	out.WriteString("}")
}

func (s *shape) writeArray(out *strings.Builder, counts bool) {
	out.WriteString("[")
	if s.items > 0 {
		s.values[0].write(out, false)
	}
	out.WriteString("]")
	if counts && s.items == 1 {
		out.WriteString(" (1 item)")
	} else if counts && s.items > 1 {
		fmt.Fprintf(out, " (%d items)", s.items)
	}
}

// isList reports whether the keys of an object stand for items of the same
// kind, so that showing one of them is enough. A record with many fields is not
// a list: its keys are the names of the fields, and an agent needs those.
func (s *shape) isList() bool {
	if len(s.keys) <= fewKeys || (len(s.keys) <= manyKeys && !allData(s.keys)) {
		return false
	}
	first := s.values[0]
	firstKeys := make(map[string]bool)
	for _, key := range first.keys {
		firstKeys[key] = true
	}
	for _, value := range s.values[1:] {
		if value.kind != first.kind || !similar(firstKeys, value.keys) {
			return false
		}
	}
	return true
}

// similar reports whether the smaller of two objects has at least half of its
// keys in the other one. Not all of them, because the items of real lists have
// optional fields, and newer items often have many more than old ones.
func similar(a map[string]bool, b []string) bool {
	common := 0
	for _, key := range b {
		if a[key] {
			common++
		}
	}
	if common == 0 {
		return len(a) == 0 && len(b) == 0
	}
	return 2*common >= min(len(a), len(b))
}
