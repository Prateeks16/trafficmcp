package modelapi

import (
	"strings"
	"testing"

	"github.com/Prateeks16/trafficmcp/internal/store"
)

func TestReader(t *testing.T) {
	r := NewReader(NewPrices())
	s := session(chatURL, chatRequest, "")
	s.ID, s.Breakpoint = 1, &store.Breakpoint{Open: true}
	if c, ok := r.Usage(s); !ok || c.Usage != nil {
		t.Fatalf("before its end: %+v, %v", c, ok)
	}

	// What it said while the end was still to come must not stay.
	done := session(chatURL, chatRequest, chatChunks)
	done.ID = 1
	c, ok := r.Usage(done)
	if !ok || c.Usage == nil || c.Usage.Input != 1000 || c.Reply != nil {
		t.Fatalf("after its end: %+v, %v", c, ok)
	}

	// Now it is remembered, without a look at the bodies.
	if c, ok := r.Usage(store.Session{ID: 1}); !ok || c.Usage == nil || c.Usage.Input != 1000 {
		t.Errorf("the second time: %+v, %v", c, ok)
	}
	if _, ok := r.Usage(store.Session{ID: 2}); ok {
		t.Error("a session that is no call has tokens")
	}
}

// The server chooses the texts, and nobody counts them toward the limit on memory.
func TestReaderKeepsLittle(t *testing.T) {
	long := strings.Repeat("ä", 1<<20)
	s := session("https://"+strings.Repeat("a", 1000)+".example/v1/messages", `{"model":"m","messages":[]}`,
		`{"model":"`+long+`","error":"`+long+`","usage":{"input_tokens":1,"service_tier":"`+long+`"}}`)
	s.ID = 1
	r := NewReader(NewPrices())
	c, ok := r.Usage(s)
	if !ok || !strings.HasPrefix(c.Model, "ää") || !strings.HasSuffix(c.Model, "ä...") || c.Usage.Input != 1 {
		t.Fatalf("got %.300v", c)
	}
	for name, text := range map[string]string{"model": c.Model, "error": c.Error, "provider": c.Provider, "why": c.Cost.Why, "tier": c.Usage.tier} {
		if len(text) > 210 {
			t.Errorf("%s has %d bytes", name, len(text))
		}
	}
	if c.Notes != nil || c.StopReason != "" || c.Reply != nil {
		t.Errorf("more is kept: %.300v", c)
	}

	for id := range uint64(maxKept) {
		r.kept[id+2] = Call{}
	}
	s.ID = maxKept + 10
	if r.Usage(s); len(r.kept) != 1 {
		t.Errorf("%d calls are kept", len(r.kept))
	}
}
