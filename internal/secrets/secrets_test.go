package secrets

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

func TestOf(t *testing.T) {
	body := `{"password":"in-the-body"}`
	s := store.Session{
		URL: "https://a.test/?token=in-the-url", AskedURL: "https://b.test/?token=in-the-asked-url",
		RequestHeader: http.Header{"X-Api-Key": {"in-the-header"}},
		RequestBody:   []byte(body), RequestSize: int64(len(body)),
		Replay: &store.Replay{Secrets: redact.NewSecrets([]string{"of-the-original"})},
	}
	want := []string{"in-the-asked-url", "in-the-body", "in-the-header", "in-the-url", "of-the-original"}
	if got := Of(s, redact.New(nil)).Texts(); !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}

	known := redact.NewSecrets([]string{"found-before"})
	s.RequestSecrets = known
	if Of(s, redact.New(nil)) != known {
		t.Error("the secrets were searched again")
	}
}

// Only the start of a huge body is searched, and that must be said.
func TestInBodyHasALimit(t *testing.T) {
	r := redact.New(nil)
	for size, wantCut := range map[int]bool{10: false, MaxSearched + 10: true} {
		body := `password=at-the-start&text=` + strings.Repeat("ä", size/2) + "&password=at-the-end"
		s := store.Session{
			ResponseHeader: http.Header{"Content-Type": {"application/x-www-form-urlencoded"}},
			ResponseBody:   []byte(body), ResponseSize: int64(len(body)),
		}
		found, cut := InBody(s, false, r)
		if cut != wantCut || !slices.Contains(found, "at-the-start") || slices.Contains(found, "at-the-end") == wantCut {
			t.Errorf("%d bytes: %q, %v", size, found, cut)
		}
	}
}
