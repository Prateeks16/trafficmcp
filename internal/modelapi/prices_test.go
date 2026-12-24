package modelapi

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCost(t *testing.T) {
	for _, tt := range []struct {
		name, answered, asked string
		usage                 Usage
		want                  float64 // -1 if there is no price
	}{
		{"by name", "gpt-4o", "gpt-4o", Usage{Input: 1e6, Output: 1e6}, 12.5},
		{"with the date that the server adds", "gpt-4o-2024-08-06", "gpt-4o", Usage{Input: 1e6}, 2.5},
		{"a date that the program asked for", "gpt-4o-2024-08-06", "gpt-4o-2024-08-06", Usage{Input: 1e6}, -1},
		{"a similar name", "gpt-4o-audio", "gpt-4o", Usage{Input: 1e6}, -1},
		{"no name", "", "", Usage{Input: 1e6}, -1},
		{"another name of the same model", "claude-haiku-4-5-20251001", "", Usage{Input: 1e6}, 1},
		{"up to the size where it costs more", "claude-haiku-5-5", "", Usage{Input: 100_000}, 0.01},
		{"above it", "claude-haiku-5-5", "", Usage{Input: 100_001, CacheRead: 100_000}, 0.0050005},
		{"above it, with the output", "gpt-6.2-sol", "", Usage{Input: 300_000, Output: 1000}, 1.215},
		{"priority", "gpt-6.2-sol", "", Usage{Input: 1000, tier: "priority", isOpenAI: true}, 0.004},
		{"priority means something else for others", "claude-opus-5-6", "", Usage{Input: 1000, tier: "priority"}, -1},
		{"an unknown tier", "gpt-6.2-sol", "", Usage{Input: 1000, tier: "ultrafast"}, -1},
		{"only in the US", "claude-opus-5-6", "", Usage{Input: 1e6, onlyInOneRegion: true}, 4.4},
		{"cached tokens without a price", "gpt-5.4-pro", "", Usage{Input: 1000, CacheRead: 10}, -1},
		{"more cached than there are", "gpt-4o", "", Usage{Input: 0, CacheRead: 1e6}, 1.25},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := NewPrices().cost(tt.answered, tt.asked, &tt.usage)
			if tt.want < 0 {
				if got.Known || got.Why == "" {
					t.Errorf("got %+v, want no price and a reason", got)
				}
				return
			}
			checkCost(t, got, tt.want)
		})
	}
}

func TestLoadPrices(t *testing.T) {
	load := func(content string) (*Prices, error) {
		path := filepath.Join(t.TempDir(), "prices.json")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return LoadPrices(path)
	}

	p, err := load(`{"models": {
		"my-model": {"input": 1, "output": 2, "also": ["my-model-v2"]},
		"local": {"input": 0, "output": 0},
		"claude-haiku-4-5": {"input": 7, "output": 7}
	}}`)
	if err != nil {
		t.Fatal(err)
	}
	million := &Usage{Input: 1e6}
	checkCost(t, p.cost("my-model-v2", "", million), 1)
	checkCost(t, p.cost("local", "", million), 0)
	checkCost(t, p.cost("claude-haiku-4-5", "", million), 7)
	checkCost(t, p.cost("gpt-4o", "", million), 2.5) // the others stay
	if !p.cost("claude-haiku-4-5", "", million).Own || p.cost("gpt-4o", "", million).Own {
		t.Error("it must be clear which prices are from the file")
	}
	if got := p.cost("claude-haiku-4-5-20251001", "", million); got.Known {
		t.Errorf("another name of a replaced model still has the old price: %+v", got)
	}

	for content, want := range map[string]string{
		`{`:                            "unexpected EOF",
		`{"models":{}}`:                "no \"models\"",
		`{"models":{"a":{"input":1}}}`: `model "a": it needs "input" and "output"`,
		`{"models":{"a":{"input":1,"output":-1}}}`:                               "below 0",
		`{"models":{"a":{"input":1,"output":1,"outptu":1}}}`:                     "outptu",
		`{"models":{"a":{"input":1,"output":1,"tiers":{"x":-1}}}}`:               "below 0",
		`{"models":{"a":{"input":1,"output":1,"above":{"input":1,"output":1}}}}`: `needs "tokens"`,
	} {
		if _, err := load(content); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error = %v, want %q in it", content, err, want)
		}
	}
}
