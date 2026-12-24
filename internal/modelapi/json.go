package modelapi

import (
	"encoding/json"
	"io"
	"iter"
	"math"
	"strings"
)

// object is a JSON object. Its methods return an empty value if a field is not
// there or has another type. Structs would be shorter, but Go stops reading them
// at the first field that is not as expected, and we want to show the rest.
type object map[string]any

func parseObject(text string) (object, bool) {
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber() // as a float64, a long ID would come out changed
	var value map[string]any
	if decoder.Decode(&value) != nil || value == nil {
		return nil, false
	}
	_, err := decoder.Token()
	return value, err == io.EOF // else something follows
}

func (o object) text(name string) string {
	text, _ := o[name].(string)
	return text
}

func (o object) object(name string) object {
	value, _ := o[name].(map[string]any)
	return value
}

// objects returns the objects in a list, without anything else that is in it.
func (o object) objects(name string) []object { return objectsIn(o[name]) }

func objectsIn(value any) []object {
	list, _ := value.([]any)
	var found []object
	for _, each := range list {
		if value, ok := each.(map[string]any); ok {
			found = append(found, value)
		}
	}
	return found
}

func (o object) isTrue(name string) bool {
	value, _ := o[name].(bool)
	return value
}

func (o object) has(name string) bool { return o[name] != nil }

// count reads a number of tokens. No call has 1,000 billion of them, so a sum of
// these cannot overflow.
func (o object) count(name string) int64 {
	text, _ := o[name].(json.Number)
	number, _ := text.Float64()
	return int64(math.Min(math.Max(number, 0), 1e12))
}

// index reads the place of a piece in a list.
func (o object) index(name string) int { return int(min(o.count(name), math.MaxInt32)) }

// compact writes a value as JSON again. A string stays as it is, because APIs
// send the arguments of tools as JSON inside of a string.
func compact(value any) string {
	if value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	var out strings.Builder
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false) // keep & and < readable
	if encoder.Encode(value) != nil {
		return ""
	}
	return strings.TrimSuffix(out.String(), "\n")
}

// events returns the data of each event in an event stream, and the offset where
// it ends. All formats repeat the name of the event in its data, so the "event:"
// lines are not needed.
func events(text string) iter.Seq2[string, int64] {
	return func(yield func(string, int64) bool) {
		var data []string
		for start := 0; start < len(text); {
			end := len(text)
			if i := strings.IndexByte(text[start:], '\n'); i >= 0 {
				end = start + i + 1
			}
			line := strings.TrimRight(text[start:end], "\r\n")
			start = end
			if value, found := strings.CutPrefix(line, "data:"); found {
				data = append(data, strings.TrimPrefix(value, " "))
			}
			// An empty line ends an event. A stream that broke off has none after
			// the last one, which can still be complete.
			if (line == "" || end == len(text)) && len(data) > 0 {
				if !yield(strings.Join(data, "\n"), int64(end)) {
					return
				}
				data = nil
			}
		}
	}
}

// modelIn finds the "model" of a request without decoding all of it, which would
// take long for a conversation with images. Only a name at the top level counts.
func modelIn(text string) string {
	depth := 0
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '{', '[':
			depth++
		case '}', ']':
			depth--
		case '"':
			end := stringEnd(text, i)
			if depth == 1 && text[i:end] == `"model"` {
				if model, ok := stringAfterColon(text[end:]); ok {
					return model
				}
			}
			i = end - 1
		}
	}
	return ""
}

// stringEnd returns the index after the JSON string that starts at start.
func stringEnd(text string, start int) int {
	for i := start + 1; i < len(text); i++ {
		switch text[i] {
		case '\\':
			i++
		case '"':
			return i + 1
		}
	}
	return len(text)
}

func stringAfterColon(text string) (string, bool) {
	text, found := strings.CutPrefix(strings.TrimLeft(text, " \t\r\n"), ":")
	text = strings.TrimLeft(text, " \t\r\n")
	if !found || !strings.HasPrefix(text, `"`) {
		return "", false
	}
	var value string
	err := json.Unmarshal([]byte(text[:stringEnd(text, 0)]), &value)
	return value, err == nil
}
