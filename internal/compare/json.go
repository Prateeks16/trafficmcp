package compare

import (
	"encoding/json"
	"fmt"
	"hash/maphash"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Prateeks16/trafficmcp/internal/redact"
)

// node is a value in a JSON text. It knows its place, because what gets shown is
// the text itself, with its secrets masked.
type node struct {
	start, end int
	kind       byte   // '{', '[', or 'v' for all others
	sum        uint64 // the same for values that mean the same
	items      []*node
	names      []string       // of the items of an object, as shown
	byName     map[string]int // the index in items

	// whole says that something masked is larger than one of the items, such as all of
	// {"password":["a","b"]}. Then it must not be known which of the items differ.
	whole bool
}

// seed is another one in each run, so nobody can prepare a text where different
// values have the same sum.
var seed = maphash.MakeSeed()

// parser reads a JSON text that json.Valid has accepted. That also limits how deep
// it can go, to 10,000 levels.
type parser struct {
	text string
	at   int
	view redact.View
}

func (p *parser) skipSpace() {
	for p.at < len(p.text) && strings.IndexByte(" \t\r\n", p.text[p.at]) >= 0 {
		p.at++
	}
}

func (p *parser) value() *node {
	p.skipSpace()
	n := &node{start: p.at, kind: 'v'}
	switch p.text[p.at] {
	case '{', '[':
		n.kind = p.text[p.at]
		p.children(n)
	case '"':
		n.sum = maphash.String(seed, `"`+p.string())
	default: // a number, true, false or null
		for p.at < len(p.text) && strings.IndexByte(",]} \t\r\n", p.text[p.at]) < 0 {
			p.at++
		}
		n.sum = maphash.String(seed, p.text[n.start:p.at])
	}
	n.end = p.at
	return n
}

// string returns what a string means, so that "A" and "\u0041" are the same.
func (p *parser) string() string {
	start := p.at
	for p.at++; p.text[p.at] != '"'; p.at++ {
		if p.text[p.at] == '\\' {
			p.at++
		}
	}
	p.at++
	inner := p.text[start+1 : p.at-1]
	if !strings.Contains(inner, `\`) {
		return inner
	}
	var meaning string
	json.Unmarshal([]byte(p.text[start:p.at]), &meaning) // cannot fail, the text is valid
	return meaning
}

func (p *parser) children(n *node) {
	last := map[byte]byte{'{': '}', '[': ']'}[n.kind]
	if n.kind == '{' {
		n.byName = make(map[string]int)
	}
	for p.at++; ; {
		p.skipSpace()
		switch p.text[p.at] {
		case last:
			p.at++
			n.sum = n.sumOfItems()
			return
		case ',':
			p.at++
			continue
		}
		if n.kind == '[' {
			n.items = append(n.items, p.item(n))
			continue
		}
		nameAt := p.at
		name := p.string()
		shown := p.view.Show(nameAt+1, p.at-1)
		p.skipSpace()
		p.at++ // the colon
		item := p.item(n)
		if i, again := n.byName[name]; again { // the last one counts, as in most programs
			n.items[i] = item
			continue
		}
		n.byName[name] = len(n.items)
		n.items, n.names = append(n.items, item), append(n.names, shown)
	}
}

func (p *parser) item(of *node) *node {
	item := p.value()
	of.whole = of.whole || p.view.Splits(item.start) || p.view.Splits(item.end)
	return item
}

// sumOfItems does not depend on the order of the names in an object.
func (n *node) sumOfItems() uint64 {
	if n.kind == '[' {
		var h maphash.Hash
		h.SetSeed(seed)
		h.WriteByte('[')
		for _, item := range n.items {
			maphash.WriteComparable(&h, item.sum)
		}
		return h.Sum64()
	}
	total := maphash.String(seed, "{")
	for name, i := range n.byName {
		total += maphash.Comparable(seed, struct {
			name string
			sum  uint64
		}{name, n.items[i].sum})
	}
	return total
}

// jsonDiff walks through two texts at the same time. It never looks into values that
// have the same sum, so the time is about that of reading the texts.
type jsonDiff struct {
	a, b side
	path []string
	out  *Body
}

func (out *Body) compareJSON(a, b side) {
	parse := func(s side) *node { return (&parser{text: s.Text, view: s.view}).value() }
	(&jsonDiff{a: a, b: b, out: out}).walk(parse(a), parse(b))
}

func (d *jsonDiff) walk(a, b *node) {
	switch {
	case a != nil && b != nil && a.sum == b.sum && a.kind == b.kind:
	case a == nil || b == nil || a.kind != b.kind || a.kind == 'v' || a.whole || b.whole:
		d.report(a, b)
	case a.kind == '{':
		d.objects(a, b)
	default:
		d.lists(a, b)
	}
}

func (d *jsonDiff) objects(a, b *node) {
	other := make([]*node, len(a.items)) // the values of b, in the order of a
	var added []int
	for name, i := range b.byName {
		if at, found := a.byName[name]; found {
			other[at] = b.items[i]
		} else {
			added = append(added, i)
		}
	}
	for i, item := range a.items {
		d.at(fieldStep(a.names[i]), item, other[i])
	}
	slices.Sort(added) // a map has no order
	for _, i := range added {
		d.at(fieldStep(b.names[i]), nil, b.items[i])
	}
}

// lists leaves out what is the same at the start and at the end. So one item more in
// the middle is one difference, and not a difference in each item after it.
func (d *jsonDiff) lists(a, b *node) {
	start, endA, endB := trim(len(a.items), len(b.items), func(i, j int) bool { return a.items[i].sum == b.items[j].sum })
	for i := start; i < max(endA, endB); i++ {
		var itemA, itemB *node
		if i < endA {
			itemA = a.items[i]
		}
		if i < endB {
			itemB = b.items[i]
		}
		d.at("["+strconv.Itoa(i)+"]", itemA, itemB)
	}
}

func (d *jsonDiff) at(step string, a, b *node) {
	d.path = append(d.path, step)
	d.walk(a, b)
	d.path = d.path[:len(d.path)-1]
}

func (d *jsonDiff) report(a, b *node) {
	if len(d.out.Rows) == maxRows {
		d.out.left++ // without the work of writing it down
		return
	}
	row := Row{Name: strings.TrimPrefix(strings.Join(d.path, ""), ".")}
	if row.Name == "" {
		row.Name = "the whole body"
	}
	if a == nil {
		row.Only = "b"
	} else {
		row.A = showStart(a, d.a)
	}
	if b == nil {
		row.Only = "a"
	} else {
		row.B = showStart(b, d.b)
	}
	d.out.add(row)
}

// showStart returns enough of a value to be cut, but not all of a large one.
func showStart(n *node, s side) string {
	return strings.ToValidUTF8(s.view.Show(n.start, min(n.end, n.start+maxShown+10)), "")
}

var plainName = regexp.MustCompile(`^[\pL_$][\pL\pN_$-]*$`)

func fieldStep(name string) string {
	if plainName.MatchString(name) && len(name) <= 100 {
		return "." + name
	}
	return fmt.Sprintf(`["%s"]`, cut(name))
}
