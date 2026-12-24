package redact

import (
	"cmp"
	"slices"
	"strings"
)

// change says that text[start:end] must be shown as something else.
//
// A secret can be found in two ways at the same time: by its look, and because it
// is known. So everything is looked for in the original text first, and the text
// changes only at the end. Otherwise, the mask of a part would hide the rest from
// the other way to find it.
type change struct {
	start, end int
	text       string
}

// moved returns changes of a part of a text as changes of the whole text.
func moved(changes []change, by int) []change {
	for i := range changes {
		changes[i].start += by
		changes[i].end += by
	}
	return changes
}

// rewrite makes the changes.
func rewrite(text string, changes []change) string {
	var out strings.Builder
	done := 0 // everything before this index is already in out
	for _, next := range merge(text, changes) {
		out.WriteString(text[done:next.start])
		out.WriteString(next.text)
		done = next.end
	}
	if done == 0 {
		return text
	}
	return out.String() + text[done:]
}

// merge sorts the changes, and makes one of those that overlap. The larger one
// counts. If neither has all of the other, everything that they cover is masked.
func merge(text string, changes []change) []change {
	slices.SortStableFunc(changes, func(a, b change) int {
		return cmp.Or(cmp.Compare(a.start, b.start), cmp.Compare(b.end, a.end))
	})
	merged := changes[:0]
	for i := 0; i < len(changes); {
		next := changes[i]
		for i++; i < len(changes) && changes[i].start < next.end; i++ {
			if changes[i].end > next.end {
				next.end = changes[i].end
				next.text = mask(text[next.start:next.end])
			}
		}
		merged = append(merged, next)
	}
	return merged
}
