package redact

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// This file is for agents that may change traffic. An agent sees only masked
// text, and must not find out a secret by the way it changes a text either.

// Replacement is one change of a text: every Old becomes New.
type Replacement struct {
	Old string `json:"old"`
	New string `json:"new"`
}

// piece is a part of a text: either one secret, or what stands between two.
type piece struct {
	text   string
	secret bool
}

var maskNote = regexp.MustCompile(`\[masked, (\d+) chars\]`)

// split finds the secrets of a text by comparing it with its masked form. It
// reports false if the two do not fit together, which happens for a secret
// inside of an encoded value.
func split(raw, masked string) ([]piece, bool) {
	var pieces []piece
	for {
		note := maskNote.FindStringSubmatchIndex(masked)
		if note == nil {
			return append(pieces, piece{text: raw}), raw == masked
		}
		shown := masked[:note[0]]
		rest, ok := strings.CutPrefix(raw, shown)
		if !ok {
			return nil, false
		}
		length, _ := strconv.Atoi(masked[note[2]:note[3]])
		end := runesEnd(rest, length)
		if end < 0 {
			return nil, false
		}
		pieces = append(pieces, piece{text: shown}, piece{text: rest[:end], secret: true})
		raw, masked = rest[end:], masked[note[1]:]
	}
}

// runesEnd returns the index after the first n characters, or -1 if the text is
// shorter.
func runesEnd(text string, n int) int {
	end := 0
	for range n {
		if end == len(text) {
			return -1
		}
		_, size := utf8.DecodeRuneInString(text[end:])
		end += size
	}
	return end
}

// ErrUnsafeEdit is the error of Edit for a change that has to do with a secret.
var ErrUnsafeEdit = errors.New("this would change a masked secret or the field that it is in, or add a new one. Change only other fields")

// maxEdited limits a text after its replacements. One letter that becomes a long
// text, at every place, would otherwise use up the memory.
const maxEdited = 64 << 20 // 64 MB

var errTooLong = errors.New("the text would be longer than 64 MB after this change")

// ReplaceAll replaces every old text, unless the result gets too long.
func (e Replacement) ReplaceAll(text string) (string, error) {
	if len(text)+strings.Count(text, e.Old)*(len(e.New)-len(e.Old)) > maxEdited {
		return "", errTooLong
	}
	return strings.ReplaceAll(text, e.Old, e.New), nil
}

// Edit replaces texts in a body, but only in the parts that Body shows. Missing
// lists the old texts that do not occur there.
//
// Three attacks end here. Whether a text was found must not depend on a secret,
// or an agent could guess it letter by letter. With "password" renamed to
// "comment", a server could publish the password. And with a new login in the
// body, the request would count for the account of somebody else.
func (r *Redactor) Edit(text, mediaType string, edits []Replacement) (changed string, missing []string, err error) {
	pieces, ok := split(text, r.Body(text, mediaType))
	if !ok {
		return "", nil, ErrUnsafeEdit
	}
	before := places(text, mediaType, pieces)
	for _, edit := range edits {
		found := false
		for i := range pieces {
			if !pieces[i].secret && edit.Old != "" && strings.Contains(pieces[i].text, edit.Old) {
				if pieces[i].text, err = edit.ReplaceAll(pieces[i].text); err != nil {
					return "", nil, err
				}
				found = true
			}
		}
		if !found {
			missing = append(missing, edit.Old)
		}
	}

	var out strings.Builder
	for _, p := range pieces {
		out.WriteString(p.text)
	}
	changed = out.String()
	masked, ok := split(changed, r.Body(changed, mediaType))
	if !ok || !slices.Equal(starts(masked), starts(pieces)) || !slices.Equal(places(changed, mediaType, masked), before) {
		return "", nil, ErrUnsafeEdit
	}
	return changed, missing, nil
}

// starts returns where the secrets begin.
func starts(pieces []piece) []int {
	var found []int
	at := 0
	for _, p := range pieces {
		if p.secret {
			found = append(found, at)
		}
		at += len(p.text)
	}
	return found
}

// place stands for a secret together with everything that tells what it is: the
// name of its field, and those of the fields around that. It is a hash, because
// a body can have many secrets, and long texts in front of them.
type place [sha256.Size]byte

// and returns the place of what follows after a text.
func (p place) and(text string) place { return sha256.Sum256(append(p[:], text...)) }

// places returns the place of every secret. If they are the same before and after
// a change, that has touched only other fields.
func places(text, mediaType string, pieces []piece) []place {
	if len(pieces) < 2 {
		return nil // no secret
	}
	switch {
	case json.Valid([]byte(text)):
		return placesInJSON(text, pieces)
	case mediaType == formType && !looksLikeJSON(text):
		return placesInForm(pieces)
	}
	// Who knows what a secret belongs to here. So nothing at all may change.
	return []place{place{}.and(text)}
}

// placesInForm is for "a=1&b=2".
func placesInForm(pieces []piece) []place {
	var found []place
	at := place{}
	for _, p := range pieces {
		if p.secret {
			at = at.and(p.text)
			found = append(found, at)
			continue
		}
		if start := strings.LastIndex(p.text, "&"); start >= 0 {
			at = place{}.and(p.text[start:])
		} else {
			at = at.and(p.text)
		}
	}
	return found
}

// placesInJSON goes through valid JSON, and remembers the text in front of every
// bracket that is open.
func placesInJSON(text string, pieces []piece) []place {
	var found, open []place
	at := place{} // of the field, up to start
	start := 0    // of the text that is not in at yet
	outer := at   // of the bracket that the field is in
	inString := false
	i := 0
	for _, p := range pieces {
		end := i + len(p.text)
		for ; i < end; i++ {
			switch c := text[i]; {
			case inString && c == '\\':
				i++ // the next one is not the end of the string
			case c == '"':
				inString = !inString
			case inString:
			case c == '{' || c == '[':
				open = append(open, outer)
				outer = at.and(text[start : i+1])
				at, start = outer, i+1
			case c == ',':
				at, start = outer, i+1
			case c == '}' || c == ']':
				at, start = outer, i+1
				outer, open = open[len(open)-1], open[:len(open)-1]
			}
		}
		if p.secret {
			at, start = at.and(text[start:i]), i
			found = append(found, at)
		}
	}
	return found
}
