package compare

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Prateeks16/trafficmcp/internal/redact"
)

// Line is a line of two texts, as in the output of diff.
type Line struct {
	Kind string // "=" is in both, "a" and "b" only in this one, "..." stands for lines that are left out
	A, B int    // its number in each text, from 1 on, or 0 if it is not in there
	Text string
}

const (
	maxLines   = 20_000 // of each text that are compared, after what is the same at the start
	maxChanges = 400    // see align
	around     = 2      // lines that are shown before and after a change
)

// lineSpan is the place of a line in its text.
type lineSpan struct{ start, end int }

// splitLines returns the lines that begin in the first 4 MB. They are always whole, and
// a secret with several lines, such as a private key, counts as one line: to compare a
// part of it would tell whether that part is right.
func splitLines(s side) []lineSpan {
	var lines []lineSpan
	for start := 0; start <= maxCompared; {
		end := indexOutside(s.Text, "\n", start, len(s.Text), s.view)
		lines = append(lines, lineSpan{start, end})
		if end == len(s.Text) {
			break
		}
		start = end + 1
	}
	return lines
}

// indexOutside returns the index of the first of these characters in text[start:end]
// that is not inside of something masked, or end if there is none.
func indexOutside(text, characters string, start, end int, view redact.View) int {
	for start < end {
		i := strings.IndexAny(text[start:end], characters)
		if i < 0 {
			return end
		}
		if start += i; !view.Splits(start) {
			return start
		}
		start++
	}
	return end
}

func (out *Body) compareLines(a, b side) {
	linesA, linesB := splitLines(a), splitLines(b)
	if len(a.Text) > maxCompared || len(b.Text) > maxCompared {
		out.note("Only the first 4 MB of each were compared.")
	}
	same := func(i, j int) bool {
		return a.Text[linesA[i].start:linesA[i].end] == b.Text[linesB[j].start:linesB[j].end]
	}
	start, endA, endB := trim(len(linesA), len(linesB), same)
	if endA-start > maxLines || endB-start > maxLines {
		out.note(fmt.Sprintf("Only the first %d lines from the first difference on were compared.", maxLines))
		endA, endB = min(endA, start+maxLines), min(endB, start+maxLines)
		linesA, linesB = linesA[:endA], linesB[:endB]
	}
	steps, aligned := align(endA-start, endB-start, func(i, j int) bool { return same(start+i, start+j) })
	if !aligned {
		out.note("The two are too different to tell which lines belong together.")
	}
	// The lines that are the same around the middle.
	before := slices.Repeat([]byte{'='}, min(start, around))
	after := slices.Repeat([]byte{'='}, min(len(linesA)-endA, around))
	start -= len(before)
	w := lineWriter{out: out, a: a, b: b, linesA: linesA, linesB: linesB, atA: start, atB: start}
	w.write(slices.Concat(before, steps, after))
}

func (out *Body) note(text string) { out.Notes = append(out.Notes, text) }

// trim finds what is the same at the start and at the end of two lists. It returns
// the first index that differs, and where the end that is the same begins in each.
func trim(lengthA, lengthB int, same func(i, j int) bool) (start, endA, endB int) {
	for start < min(lengthA, lengthB) && same(start, start) {
		start++
	}
	endA, endB = lengthA, lengthB
	for endA > start && endB > start && same(endA-1, endB-1) {
		endA--
		endB--
	}
	return start, endA, endB
}

// align finds the shortest way to turn one list into the other: '=' takes an item of
// both, 'a' one only of the first, and 'b' one only of the second.
//
// This is the algorithm of Eugene Myers ("An O(ND) Difference Algorithm and Its
// Variations", 1986), as in diff and Git. It tries ways with one more change at a
// time. ends[k] is how far the best one gets in the first list if it has taken k
// items more there than in the second. After maxChanges it gives up, and returns
// false with a way that has all of the first list before all of the second.
func align(lengthA, lengthB int, same func(i, j int) bool) (steps []byte, ok bool) {
	allA, allB := slices.Repeat([]byte{'a'}, lengthA), slices.Repeat([]byte{'b'}, lengthB)
	if lengthA == 0 || lengthB == 0 {
		return append(allA, allB...), true
	}
	ends := make([]int, 2*maxChanges+3)
	const middle = maxChanges + 1
	var history [][]int // ends before each round, for the way back
	for changes := 0; changes <= maxChanges; changes++ {
		history = append(history, slices.Clone(ends[middle-changes-1:middle+changes+2]))
		for k := -changes; k <= changes; k += 2 {
			i := ends[middle+k-1] + 1 // take one of the first list
			if k == -changes || k != changes && ends[middle+k-1] < ends[middle+k+1] {
				i = ends[middle+k+1] // or one of the second
			}
			for i < lengthA && i-k < lengthB && same(i, i-k) {
				i++
			}
			ends[middle+k] = i
			if i >= lengthA && i-k >= lengthB {
				return wayBack(history, lengthA, lengthB), true
			}
		}
	}
	return append(allA, allB...), false
}

func wayBack(history [][]int, i, j int) []byte {
	var steps []byte
	for changes := len(history) - 1; changes >= 0; changes-- {
		ends, middle := history[changes], changes+1
		k := i - j
		from := k - 1
		if k == -changes || k != changes && ends[middle+k-1] < ends[middle+k+1] {
			from = k + 1
		}
		// Before the first round, there is nothing to come from.
		startA, startB := 0, 0
		if changes > 0 {
			startA = ends[middle+from]
			startB = startA - from
		}
		for i > startA && j > startB {
			steps = append(steps, '=')
			i--
			j--
		}
		if changes == 0 {
			break
		}
		if from == k-1 {
			steps = append(steps, 'a')
		} else {
			steps = append(steps, 'b')
		}
		i, j = startA, startB
	}
	slices.Reverse(steps)
	return steps
}

// lineWriter turns steps into lines.
type lineWriter struct {
	out            *Body
	a, b           side
	linesA, linesB []lineSpan
	atA, atB       int
}

func (w *lineWriter) write(steps []byte) {
	near := nearChange(steps)
	for i := 0; i < len(steps); i++ {
		if len(w.out.Lines) >= maxRows {
			w.out.left += countChanges(steps[i:])
			return
		}
		if steps[i] == '=' {
			if near[i] {
				w.add(Line{Kind: "=", A: w.atA + 1, B: w.atB + 1, Text: cut(w.textA(w.atA))})
			} else if i > 0 && near[i-1] {
				w.add(Line{Kind: "..."})
			}
			w.atA++
			w.atB++
			continue
		}
		i += w.change(steps[i:]) - 1
	}
}

// change writes the lines of one change, and returns how many steps that were.
func (w *lineWriter) change(steps []byte) int {
	countA, countB := 0, 0
	for _, step := range steps {
		if step == '=' {
			break
		}
		if step == 'a' {
			countA++
		} else {
			countB++
		}
	}
	for i := range countA {
		if len(w.out.Lines) >= maxRows {
			w.out.left += countA - i
			break
		}
		from := 0
		if i < countB {
			from = firstDifference(w.textA(w.atA+i), w.textB(w.atB+i))
		}
		w.add(Line{Kind: "a", A: w.atA + i + 1, Text: cutAround(w.textA(w.atA+i), from)})
	}
	for i := range countB {
		if len(w.out.Lines) >= maxRows {
			w.out.left += countB - i
			break
		}
		from := 0
		if i < countA {
			from = firstDifference(w.textA(w.atA+i), w.textB(w.atB+i))
		}
		w.add(Line{Kind: "b", B: w.atB + i + 1, Text: cutAround(w.textB(w.atB+i), from)})
	}
	w.atA += countA
	w.atB += countB
	return countA + countB
}

func (w *lineWriter) add(line Line)      { w.out.Lines = append(w.out.Lines, line) }
func (w *lineWriter) textA(i int) string { return w.a.view.Show(w.linesA[i].start, w.linesA[i].end) }
func (w *lineWriter) textB(i int) string { return w.b.view.Show(w.linesB[i].start, w.linesB[i].end) }

func countChanges(steps []byte) int {
	count := 0
	for _, step := range steps {
		if step != '=' {
			count++
		}
	}
	return count
}

// nearChange says for each step whether it is at most some lines away from a change.
func nearChange(steps []byte) []bool {
	near := make([]bool, len(steps))
	for _, forward := range []bool{true, false} {
		left := 0
		for n := range steps {
			i := n
			if !forward {
				i = len(steps) - 1 - n
			}
			if steps[i] != '=' {
				left = around + 1
			}
			if left > 0 {
				near[i] = true
				left--
			}
		}
	}
	return near
}

// firstDifference goes by what is shown, or it would tell where two secrets differ.
func firstDifference(a, b string) int {
	for i := range min(len(a), len(b)) {
		if a[i] != b[i] {
			return i
		}
	}
	return min(len(a), len(b))
}

// cutAround shortens a long line, such as a script in one line, to the part with the
// first difference.
func cutAround(text string, difference int) string {
	const before = 80
	if len(text) <= maxShown || difference < maxShown-before {
		return cut(text)
	}
	return "…" + cut(strings.ToValidUTF8(text[difference-before:], ""))
}
