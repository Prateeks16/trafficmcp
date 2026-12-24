package redact

import (
	"strings"
	"testing"
)

func TestViewMasksPartsLikeTheWhole(t *testing.T) {
	const text = `{"password":"hunter2-hunter2","user":"ada"}`
	view := New(nil).ViewBody(text, "application/json")
	if whole := view.Show(0, len(text)); whole != New(nil).Body(text, "application/json") {
		t.Errorf("all of it: %s", whole)
	}
	at := strings.Index(text, "hunter2")
	// On its own, none of these parts looks like a secret.
	for _, part := range [][2]int{{at - 1, at + 16}, {at, at + 4}, {at + 3, at + 9}, {at + 14, at + 15}} {
		if got := view.Show(part[0], part[1]); got != `"[masked, 15 chars]"` {
			t.Errorf("%v: got %q", part, got)
		}
	}
	if got := view.Show(at+16, len(text)); got != `,"user":"ada"}` {
		t.Errorf("after it: %q", got)
	}
	if got := view.Show(0, at-1); got != `{"password":` {
		t.Errorf("before it: %q", got)
	}
	var none *Redactor
	if got := none.ViewURL("/?token=abc").Show(0, 11); got != "/?token=abc" {
		t.Errorf("without a redactor: %q", got)
	}
}
