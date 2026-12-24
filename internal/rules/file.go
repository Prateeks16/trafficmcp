package rules

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Rules are written as JSON: {"rules": [...]}, with the first one on top.
type file struct {
	Rules []json.RawMessage `json:"rules"`
}

// Load reads a file with rules. Paths in it can be relative to its folder.
func (s *Set) Load(name string) error {
	data, err := os.ReadFile(name)
	if err != nil {
		return err
	}
	folder, err := filepath.Abs(filepath.Dir(name))
	if err != nil {
		return err
	}
	list, err := Parse(data)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	for i := range list {
		if local := list[i].Actions.MapLocal; local != nil && local.File != "" && !filepath.IsAbs(local.File) {
			local.File = filepath.Join(folder, local.File)
		}
	}
	if err := s.Import(list); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// Parse reads rules from JSON. Import checks what is in them.
func Parse(data []byte) ([]Rule, error) {
	var f file
	if err := decode(data, &f); err != nil {
		return nil, err
	}
	if f.Rules == nil {
		return nil, &FieldError{Field: "rules", Message: `the list is missing; write {"rules": [...]}`}
	}
	list := make([]Rule, len(f.Rules))
	for i, raw := range f.Rules {
		if err := decode(raw, &list[i]); err != nil {
			return nil, inRule(i, nameOf(raw), err)
		}
	}
	return list, nil
}

// ParseOne reads a single rule from JSON.
func ParseOne(data []byte) (Rule, error) {
	var r Rule
	err := decode(data, &r)
	return r, err
}

// Export writes rules in the form that Parse reads. It leaves out the IDs,
// which mean nothing in another run.
func Export(list []Rule, w io.Writer) error {
	out := struct {
		Rules []Rule `json:"rules"`
	}{Rules: []Rule{}}
	for _, r := range list {
		r.ID = ""
		out.Rules = append(out.Rules, r)
	}
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	return encoder.Encode(out)
}

// decode is strict: a name with a typing mistake is an error, or the user would
// wonder why the rule does not work.
func decode(data []byte, into any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		return explain(err)
	}
	if _, err := decoder.Token(); err != io.EOF {
		return errors.New("there is something after the end of the JSON")
	}
	return nil
}

// explain names the field, if the JSON itself is correct.
func explain(err error) error {
	var wrongType *json.UnmarshalTypeError
	if errors.As(err, &wrongType) {
		if wrongType.Field == "" {
			return errors.New("this must be a JSON object, and not: " + wrongType.Value)
		}
		return &FieldError{Field: wrongType.Field, Message: "this kind of value does not belong here: " + wrongType.Value}
	}
	if _, name, found := strings.Cut(err.Error(), "unknown field "); found {
		return &FieldError{Field: strings.Trim(name, `"`), Message: "there is no field with this name"}
	}
	return fmt.Errorf("this is not valid JSON: %w", err)
}

func inRule(index int, name string, err error) error {
	if name != "" {
		return fmt.Errorf("rule %d (%q): %w", index+1, name, err)
	}
	return fmt.Errorf("rule %d: %w", index+1, err)
}

// nameOf finds the name of a rule that has a mistake somewhere else.
func nameOf(raw []byte) string {
	var r struct {
		Name string `json:"name"`
	}
	json.Unmarshal(raw, &r) // without a name, the number has to do
	return r.Name
}
