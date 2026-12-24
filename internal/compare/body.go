package compare

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/Prateeks16/trafficmcp/internal/body"
	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/secrets"
	"github.com/Prateeks16/trafficmcp/internal/store"
	"github.com/Prateeks16/trafficmcp/internal/summary"
)

const (
	maxRead     = 32 << 20 // of a body as captured
	maxCompared = 4 << 20  // of a body as text
	maxHashed   = 256 << 20
	maxRows     = 200 // differences that are listed
	maxShown    = 300 // characters of one value or line
)

// Body has the differences between two bodies: Rows for JSON and forms, Lines for
// other texts, and only the two descriptions for all else.
type Body struct {
	A, B  string // what they are: "1.2KB, application/json"
	Same  bool
	Rows  []Row    // one for each value that differs, named by its place in the JSON
	Lines []Line   // what differs, with some lines around it
	Notes []string // what was left out, for example

	left int // differences that are not listed
}

// side is a body on its way to be compared.
type side struct {
	body.Body
	complete bool // all of it was captured and read
	view     redact.View
	about    string
}

func bodies(a, b store.Session, request bool, masks Masks) Body {
	left, right := readSide(a, request, masks.A), readSide(b, request, masks.B)
	out := Body{A: left.about, B: right.about}
	if !left.complete || !right.complete {
		out.note("Not all of both was captured, so the rest can differ too.")
	}
	switch {
	case left.IsText && right.IsText && left.Text == right.Text && left.complete && right.complete:
		out.Same = true
	case left.Size == 0 || right.Size == 0:
		out.Same = left.Size == right.Size && left.complete && right.complete
	case !left.IsText || !right.IsText:
		out.compareBytes(a, b, request, masks == Masks{})
	default:
		out.compareTexts(left, right)
	}
	return out
}

func readSide(s store.Session, request bool, mask *redact.Redactor) side {
	size, decoded := s.ResponseSize, s.ResponseDecoded
	if request {
		size, decoded = s.RequestSize, s.RequestDecoded
	}
	raw, err := s.ReadBody(request, maxRead)
	if mask != nil {
		s = secrets.Hide(s, mask) // the type of a body is shown too
	}
	out := side{Body: body.Decode(raw, s.BodyHeaders(request))}
	out.complete = err == nil && (decoded || int64(len(raw)) >= size) && len(raw) < maxRead
	if mask != nil {
		mask = secrets.ForBody(s, request, len(raw), mask)
	}
	out.view = mask.ViewBody(out.Text, out.MediaType)
	switch {
	case size == 0 && len(raw) == 0:
		out.about = "empty"
	case out.IsText:
		out.about = summary.Size(int64(out.Size)) + ", " + out.MediaType
	default:
		out.about = summary.Size(size) + ", " + out.Describe()
	}
	return out
}

// compareBytes is for everything that cannot be shown as text. The hashes are only for
// the user: with one, somebody could try all short passwords that a small body can have.
func (out *Body) compareBytes(a, b store.Session, request, showHashes bool) {
	hashA, doneA := hash(a, request)
	hashB, doneB := hash(b, request)
	out.Same = hashA == hashB && doneA && doneB
	if showHashes {
		out.A, out.B = out.A+", SHA-256 "+hashA, out.B+", SHA-256 "+hashB
	}
	if !out.Same {
		out.note("Their bytes differ.")
	}
	if !doneA || !doneB {
		out.note("Only the first " + summary.Size(maxHashed) + " of each were compared.")
	}
}

func hash(s store.Session, request bool) (text string, complete bool) {
	reader, size, err := s.OpenBody(request)
	if err != nil {
		return "unknown", false // it has expired
	}
	defer reader.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, io.LimitReader(reader, maxHashed)); err != nil {
		return "unknown", false
	}
	return hex.EncodeToString(sum.Sum(nil)[:8]), size <= maxHashed
}

func (out *Body) compareTexts(a, b side) {
	const formType = "application/x-www-form-urlencoded"
	small := len(a.Text) <= maxCompared && len(b.Text) <= maxCompared
	switch {
	case small && json.Valid([]byte(a.Text)) && json.Valid([]byte(b.Text)):
		out.compareJSON(a, b)
	case small && a.MediaType == formType && b.MediaType == formType:
		rows := match(parameters(a.Text, a.view, 0, len(a.Text), ""), parameters(b.Text, b.view, 0, len(b.Text), ""))
		for _, row := range rows {
			if !row.Same {
				out.add(row)
			}
		}
	default:
		out.compareLines(a, b)
	}
	out.finish()
}

// add keeps a row, or only counts it if there are too many.
func (out *Body) add(row Row) {
	row.Name, row.A, row.B = cut(row.Name), cut(row.A), cut(row.B)
	if len(out.Rows) < maxRows {
		out.Rows = append(out.Rows, row)
	} else {
		out.left++
	}
}

func (out *Body) finish() {
	if out.left > 0 {
		out.note(fmt.Sprintf("%d more differences are not listed.", out.left))
	}
	if len(out.Rows) > 0 || len(out.Lines) > 0 {
		return
	}
	if len(out.Notes) > 0 {
		out.note("What was compared is the same.")
	} else {
		out.note("They mean the same, and are only written in another way.")
	}
}

// cut shortens a text that is masked already.
func cut(text string) string {
	if len(text) <= maxShown {
		return text
	}
	end := maxShown
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	return strings.ToValidUTF8(text[:end], "") + "…"
}
