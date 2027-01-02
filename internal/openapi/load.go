// Package openapi compares captured requests with an OpenAPI file, the usual
// description of an HTTP API. It answers what in a request breaks the
// description, without another request that works.
//
// A problem never has the value that is wrong, only its place and what belongs
// there. So no secret can get into a message. Names of fields do come from the
// request, if the description does not know them.
package openapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"go.yaml.in/yaml/v3"
)

const (
	maxFile  = 24 << 20  // bytes
	maxYAML  = 10 << 20  // the same for YAML, which takes more memory to read
	maxNodes = 5_000_000 // values in a file, with those that YAML repeats
	maxDepth = 200       // values inside of each other
)

// Files opens descriptions, and remembers them until they change on disk. So
// somebody can correct a description while sentreq runs.
type Files struct {
	mu    sync.Mutex
	known map[string]knownFile
}

type knownFile struct {
	size    int64
	changed time.Time
	spec    *Spec
}

// maxKnown is how many descriptions stay in memory.
const maxKnown = 8

// Open returns the description in a file.
func (f *Files) Open(path string) (*Spec, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a file", path)
	}
	if info.Size() > maxFile {
		return nil, fmt.Errorf("%s is larger than %d MB", path, maxFile>>20)
	}
	if known, ok := f.known[path]; ok && known.size == info.Size() && known.changed.Equal(info.ModTime()) {
		return known.spec, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	spec, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	if f.known == nil || len(f.known) >= maxKnown {
		f.known = make(map[string]knownFile)
	}
	f.known[path] = knownFile{info.Size(), info.ModTime(), spec}
	return spec, nil
}

// A Spec is a description that is ready to compare with.
type Spec struct {
	Title string

	doc    map[string]any // as written
	old    bool           // version 3.0, which has rules of its own for schemas
	routes []route

	mu          sync.Mutex // guards the next one
	expressions map[string]*regexp.Regexp
}

// Parse reads a description in JSON or YAML.
func Parse(data []byte) (spec *Spec, err error) {
	defer func() {
		if recover() != nil {
			spec, err = nil, errors.New("sentreq cannot read this description, which is a mistake in sentreq")
		}
	}()
	value, err := decode(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")))
	if err != nil {
		return nil, err
	}
	doc, _ := value.(map[string]any)
	version, _ := doc["openapi"].(string)
	if number, ok := doc["openapi"].(json.Number); ok {
		version = number.String() // "openapi: 3.1" without quotes
	}
	switch {
	case doc["swagger"] != nil:
		return nil, errors.New("this is Swagger 2.0. Convert it to OpenAPI 3 first, for example with \"npx swagger2openapi\"")
	case version == "":
		return nil, errors.New("this is no OpenAPI description: there is no \"openapi\" with a version at its start")
	case !strings.HasPrefix(version, "3."):
		return nil, errors.New("only OpenAPI 3.0 and later versions of 3 are supported")
	}
	if other := otherFile(doc); other != "" {
		return nil, fmt.Errorf("it refers to another file, %.200q. Make one file out of them first, for example with \"npx @redocly/cli bundle\"", other)
	}
	s := &Spec{doc: doc, old: strings.HasPrefix(version, "3.0"), expressions: make(map[string]*regexp.Regexp)}
	s.Title, _ = object(doc["info"])["title"].(string)
	if s.routes = s.readRoutes(); len(s.routes) == 0 {
		return nil, errors.New("it describes no paths")
	}
	return s, nil
}

var jsonNumber = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]+)?$`)

// decode reads JSON, or YAML as the JSON that it stands for. Numbers keep all
// of their digits.
func decode(data []byte) (any, error) {
	if start := bytes.TrimSpace(data); len(start) > 0 && start[0] == '{' {
		if value, err := decodeJSON(data); err == nil {
			return value, nil
		} // YAML can start like this too
	}
	if len(data) > maxYAML {
		return nil, fmt.Errorf("it is larger than %d MB. As JSON, it can have %d MB", maxYAML>>20, maxFile>>20)
	}
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		// The message of the library can quote the file, which an agent may have
		// named although it is no description at all.
		return nil, errors.New("it is not valid YAML or JSON" + lineOf(err))
	}
	left := maxNodes
	return fromYAML(&root, maxDepth, &left)
}

var lineNumber = regexp.MustCompile(`\bline \d+`)

func lineOf(err error) string {
	if line := lineNumber.FindString(err.Error()); line != "" {
		return ", see " + line
	}
	return ""
}

func decodeJSON(data []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, errors.New("there is more after the end")
	}
	return value, nil
}

// fromYAML goes through the nodes itself. The decoder of the library would turn
// dates into times and keys such as 200 into numbers. The limits are there
// because a few lines of YAML can repeat themselves billions of times.
func fromYAML(node *yaml.Node, depth int, left *int) (any, error) {
	if *left--; *left < 0 || depth == 0 {
		return nil, errors.New("it is too large, or nested too deeply")
	}
	switch node.Kind {
	case yaml.DocumentNode:
		if len(node.Content) == 1 {
			return fromYAML(node.Content[0], depth, left)
		}
		return nil, nil
	case yaml.AliasNode:
		return fromYAML(node.Alias, depth-1, left)
	case yaml.SequenceNode:
		list := make([]any, 0, len(node.Content))
		for _, item := range node.Content {
			value, err := fromYAML(item, depth-1, left)
			if err != nil {
				return nil, err
			}
			list = append(list, value)
		}
		return list, nil
	case yaml.MappingNode:
		out := make(map[string]any, len(node.Content)/2)
		var merged []any // "<<: *other" adds what is not there
		for i := 0; i+1 < len(node.Content); i += 2 {
			value, err := fromYAML(node.Content[i+1], depth-1, left)
			if err != nil {
				return nil, err
			}
			if node.Content[i].ShortTag() == "!!merge" {
				if list, ok := value.([]any); ok {
					merged = append(merged, list...)
				} else {
					merged = append(merged, value)
				}
				continue
			}
			out[node.Content[i].Value] = value
		}
		for _, each := range merged {
			for name, value := range object(each) {
				if _, there := out[name]; !there {
					out[name] = value
				}
			}
		}
		return out, nil
	case yaml.ScalarNode:
		return scalar(node)
	}
	return nil, nil
}

func scalar(node *yaml.Node) (any, error) {
	switch node.ShortTag() {
	case "!!null":
		return nil, nil
	case "!!bool":
		var value bool
		if node.Decode(&value) != nil {
			return node.Value, nil
		}
		return value, nil
	case "!!int", "!!float":
		if jsonNumber.MatchString(node.Value) {
			return json.Number(node.Value), nil
		}
		var value any // such as 0x1F
		if node.Decode(&value) != nil {
			return node.Value, nil
		}
		text, err := json.Marshal(value)
		if err != nil {
			return node.Value, nil // infinity, which JSON does not have
		}
		return json.Number(text), nil
	}
	return node.Value, nil
}

// otherFile returns the first reference that leaves the file.
func otherFile(value any) string {
	switch value := value.(type) {
	case []any:
		for _, each := range value {
			if found := otherFile(each); found != "" {
				return found
			}
		}
	case map[string]any:
		if ref, ok := value["$ref"].(string); ok && !strings.HasPrefix(ref, "#") {
			return ref
		}
		for name, each := range value {
			if name == "example" || name == "examples" || name == "default" || name == "enum" || strings.HasPrefix(name, "x-") {
				continue // these are data
			}
			if found := otherFile(each); found != "" {
				return found
			}
		}
	}
	return ""
}

func object(value any) map[string]any {
	found, _ := value.(map[string]any)
	return found
}

func list(value any) []any {
	found, _ := value.([]any)
	return found
}
