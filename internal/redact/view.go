package redact

import (
	"slices"
	"strings"
)

// View shows parts of a text, with the secrets masked that the whole text has. To
// mask a part on its own would not do: its name or its other half can be outside.
type View struct {
	text    string
	changes []change // sorted, and none overlaps another
}

// ViewURL and ViewBody mask like URL and Body. A nil Redactor masks nothing.
func (r *Redactor) ViewURL(raw string) View {
	return r.view(raw, func(r *Redactor) []change { return r.url(raw) })
}

func (r *Redactor) ViewBody(text, mediaType string) View {
	return r.view(text, inBody(text, mediaType))
}

func (r *Redactor) view(text string, find func(*Redactor) []change) View {
	if r == nil {
		return View{text: text}
	}
	return View{text, merge(text, r.changes(text, find))}
}

// Splits reports whether an index is inside of something that is masked as one. Whoever
// takes a text apart must not do it there, or would treat a part of a secret like a
// whole one.
func (v View) Splits(index int) bool {
	i := v.firstAfter(index)
	return i < len(v.changes) && v.changes[i].start < index
}

// firstAfter returns the index of the first change that ends after a place in the text.
func (v View) firstAfter(place int) int {
	i, _ := slices.BinarySearchFunc(v.changes, place, func(c change, place int) int {
		if c.end <= place {
			return -1
		}
		return 1
	})
	return i
}

// Show returns text[start:end]. If a secret is only partly in there, the note about
// all of it stands in its place.
func (v View) Show(start, end int) string {
	var out strings.Builder
	for _, next := range v.changes[v.firstAfter(start):] {
		if next.start >= end {
			break
		}
		out.WriteString(v.text[start:max(start, next.start)])
		out.WriteString(next.text)
		start = min(next.end, end)
	}
	out.WriteString(v.text[start:end])
	return out.String()
}
