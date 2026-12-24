package mcp

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/Prateeks16/trafficmcp/internal/compare"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// An agent pays for each line, so it gets fewer than the web UI. What is left out can
// be read with get_body.
const (
	maxComparedRows  = 40  // of each part
	maxComparedLines = 60  // of a body that is no JSON
	maxComparedValue = 200 // characters
)

// compare answers why one request worked and the other did not, with nothing but the
// differences.
func (t *tools) compare(idA, idB uint64) (string, error) {
	if idA == idB {
		return "", errors.New("id and compare_with name the same request")
	}
	a, err := t.findRaw(idA)
	if err != nil {
		return "", err
	}
	b, err := t.findRaw(idB)
	if err != nil {
		return "", err
	}
	// Each one can repeat a secret of the other.
	found := compare.Sessions(a, b, compare.Masks{
		A: t.mask(a).WithOthers(b.RequestSecrets), B: t.mask(b).WithOthers(a.RequestSecrets),
	})

	var out strings.Builder
	fmt.Fprintf(&out, "What differs between request %d and request %d, as \"value of %d -> value of %d\". What is not listed is the same. A note like [masked, 9 chars] hides a secret. Whether two of them are the same secret is known only where it is said.\n", idA, idB, idA, idB)
	for _, s := range []store.Session{a, b} {
		if about := describeRules(s) + describeSlowdown(s); about != "" {
			fmt.Fprintf(&out, "About request %d: %s", s.ID, about)
		}
	}

	var text comparison
	text.rows("", found.Facts)
	text.message("Request", found.Request)
	text.message("Response", found.Response)
	if len(text.lines) == 0 {
		text.add("No differences.")
	}
	if len(text.equalSecrets) > 0 {
		text.add("Masked, and the same in both: " + strings.Join(text.equalSecrets, ", "))
	}
	out.WriteString(captured(strings.Join(text.lines, "\n")))
	return out.String(), nil
}

// findRaw returns a session as it was captured, and with its secrets known.
func (t *tools) findRaw(id uint64) (store.Session, error) {
	if _, err := t.find(id); err != nil {
		return store.Session{}, err
	}
	s, _ := t.source.Get(id)
	return t.withSecrets(s), nil
}

// comparison collects the lines of an answer.
type comparison struct {
	lines        []string
	equalSecrets []string // the names of masked values that do not differ
}

func (c *comparison) add(line string) { c.lines = append(c.lines, line) }

func (c *comparison) rows(prefix string, rows []compare.Row) {
	listed := 0
	for _, row := range rows {
		name := short(row.Name)
		if row.Same {
			if strings.Contains(row.A, "[masked, ") && len(c.equalSecrets) < maxComparedRows {
				c.equalSecrets = append(c.equalSecrets, prefix+name)
			}
			continue
		}
		if listed++; listed > maxComparedRows {
			continue
		}
		a, b := short(row.A), short(row.B)
		switch row.Only {
		case "a":
			b = "(missing)"
		case "b":
			a = "(missing)"
		}
		c.add(prefix + name + ": " + a + " -> " + b + hiddenDifference(row))
	}
	if listed > maxComparedRows {
		c.add(fmt.Sprintf("%s(%d more)", prefix, listed-maxComparedRows))
	}
}

// onlyNote is a value that is nothing but a masked secret, maybe in quotes.
var onlyNote = regexp.MustCompile(`^"?\[masked, \d+ chars\]"?$`)

// hiddenDifference explains two values that differ and do not look like it. If there
// is other text around the note, it is not certain that the secret is what differs.
func hiddenDifference(row compare.Row) string {
	switch {
	case row.Only != "":
		return ""
	case onlyNote.MatchString(row.A) && onlyNote.MatchString(row.B):
		return " (different secrets)"
	case short(row.A) == short(row.B):
		return " (the difference is in a part that is masked or cut off)"
	}
	return ""
}

func (c *comparison) message(name string, m compare.Message) {
	c.rows(name+" header ", m.Headers)
	body := m.Body
	if body.Same {
		return
	}
	c.add(fmt.Sprintf("%s body: %s -> %s", name, body.A, body.B))
	c.rows("  ", body.Rows)
	for i, line := range body.Lines {
		if i == maxComparedLines {
			c.add(fmt.Sprintf("  (%d more lines)", len(body.Lines)-i))
			break
		}
		sign, number := map[string]string{"a": "-", "b": "+", "=": " ", "...": "..."}[line.Kind], max(line.A, line.B)
		if line.Kind == "..." {
			c.add("  ...")
			continue
		}
		c.add(fmt.Sprintf("  %s%d: %s", sign, number, short(line.Text)))
	}
	for _, note := range body.Notes {
		c.add("  (" + note + ")")
	}
}

// short keeps a value on one line.
func short(text string) string {
	text = strings.ReplaceAll(text, "\n", ", ")
	if start, end := slice(text, 0, maxComparedValue); end < len(text) {
		return start + "..."
	}
	return text
}
