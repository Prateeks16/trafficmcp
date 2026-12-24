package har

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/filter"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

func TestSlowedRoundTrip(t *testing.T) {
	want := store.Slowdown{Network: "3G", Added: 1500 * time.Millisecond}
	s := store.Session{Method: "GET", URL: "http://a.test/", Status: 200, Duration: 2 * time.Second, Slowed: &want}
	for _, name := range []string{"3G", strings.Repeat("x", 1000)} {
		s.Slowed.Network = name
		var file bytes.Buffer
		if _, err := ExportFiltered([]store.Session{s}, &file, filter.Filter{}, nil); err != nil {
			t.Fatal(err)
		}
		got, err := Import(&file)
		if err != nil {
			t.Fatal(err)
		}
		if name == "3G" && (got[0].Slowed == nil || *got[0].Slowed != want) || name != "3G" && got[0].Slowed != nil {
			t.Errorf("%.10s: got %+v", name, got[0].Slowed)
		}
	}
}
