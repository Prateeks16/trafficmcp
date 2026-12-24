package network

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	tests := []struct {
		text, hosts string
		want        Settings // or, if there is no preset in it:
		wantError   string
	}{
		{"offline", "", Settings{Preset: Offline}, ""},
		{" Slow-3G ", "", Settings{Preset: "slow-3g", DelayMS: 2000, DownKbps: 400, UpKbps: 400}, ""},
		{"3g", "a.test, *.b.test,", Settings{Preset: "3g", DelayMS: 1125, DownKbps: 1440, UpKbps: 691, Hosts: []string{"a.test", "*.b.test"}}, ""},
		{"delay=10,down=20,up=30", "[::1]", Settings{Preset: Custom, DelayMS: 10, DownKbps: 20, UpKbps: 30, Hosts: []string{"::1"}}, ""},
		{"down=20", "", Settings{Preset: Custom, DownKbps: 20}, ""},

		{"5g", "", Settings{}, "unknown network"},
		{"delay=0", "", Settings{}, "nothing would be slower"},
		{"delay=-1", "", Settings{}, "0 to 60000 ms"},
		{"delay=60001", "", Settings{}, "0 to 60000 ms"},
		{"up=99999999", "", Settings{}, "10000000 kbit/s"},
		{"down=1e3", "", Settings{}, "is not like"},
		{"speed=3", "", Settings{}, "is not like"},
		{"3g", "a.test:443", Settings{}, "without a port"},
		{"3g", "https://a.test", Settings{}, "is no host"},
		{"3g", "a.*.test", Settings{}, "is no host"},
		{"3g", strings.Repeat("a.test,", 101), Settings{}, "more than 100"},
	}
	for _, tt := range tests {
		got, err := Parse(tt.text, tt.hosts)
		if tt.wantError != "" {
			if err == nil || !strings.Contains(err.Error(), tt.wantError) {
				t.Errorf("Parse(%q, %.20q): error %v, want %q", tt.text, tt.hosts, err, tt.wantError)
			}
			continue
		}
		if err != nil || !slices.Equal(got.Hosts, tt.want.Hosts) {
			t.Errorf("Parse(%q, %q) = %+v, %v", tt.text, tt.hosts, got, err)
		}
		got.Hosts, tt.want.Hosts = nil, nil
		if got.String() != tt.want.String() || got.Preset != tt.want.Preset {
			t.Errorf("Parse(%q) = %+v, want %+v", tt.text, got, tt.want)
		}
	}
}

func TestWhichHosts(t *testing.T) {
	n := New()
	if n.On() || n.For("a.test:443") != nil {
		t.Error("a new network slows something")
	}
	n.Set(Settings{Preset: "3g", Hosts: []string{"*.a.test"}})
	if n.For("www.a.test:443") == nil || n.For("b.test:443") != nil || !n.On() {
		t.Error("it does not look at the hosts")
	}
	n.Set(Settings{Preset: "3g"})
	if n.For("b.test") == nil {
		t.Error("without hosts, it should slow all of them")
	}
	if _, err := n.Set(Settings{Preset: "wrong"}); err == nil || n.For("b.test") == nil {
		t.Error("wrong settings changed something")
	}
}

// The clock is not a real one here, so a slow computer does not matter.
func TestSpeedIsShared(t *testing.T) {
	line := limiter{rate: 1000}
	now := time.Now()
	line.reserve(20, now) // the time that is left for late timers
	for i, want := range []time.Duration{100, 200, 300} {
		if got := line.reserve(100, now); got != want*time.Millisecond {
			t.Errorf("piece %d is through after %s, want %d ms", i, got, want)
		}
	}
	// Somebody who has waited long does not get more than catchUp for it.
	now = now.Add(time.Hour)
	if got := line.reserve(1000, now); got != time.Second-catchUp {
		t.Errorf("after a break, 1000 bytes take %s", got)
	}
	if got := new(limiter).reserve(1<<30, now); got != 0 {
		t.Errorf("without a limit, it waits %s", got)
	}
}

func TestPiece(t *testing.T) {
	for kbps, want := range map[int]int{0: 32 << 10, 1: 7, 400: 2500, 10_000_000: 32 << 10} {
		link := &Link{directions: [2]limiter{{rate: bytesPerSecond(kbps)}}}
		if got := link.Piece(Down); got != want {
			t.Errorf("at %d kbit/s, a piece has %d bytes, want %d", kbps, got, want)
		}
	}
}

// Whoever waits must not go on doing so when the user turns the network off, or
// when the client is gone.
func TestWaitingEndsEarly(t *testing.T) {
	n := New()
	n.Set(Settings{Preset: Custom, DelayMS: maxDelayMS, DownKbps: 1})
	link := n.For("a.test")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	wait := func() {
		t.Helper()
		for range 2 {
			select {
			case err := <-done:
				if err != nil {
					t.Error(err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("it still waits")
			}
		}
	}
	start := func(ctx context.Context) {
		go func() { done <- link.Delay(ctx) }()
		go func() { done <- link.Pass(ctx, Down, 100_000) }()
	}
	start(ctx)
	cancel()
	wait()

	start(context.Background())
	_, before, next := n.Now()
	n.Set(Settings{})
	wait()
	<-next
	if _, after, _ := n.Now(); after != before+1 {
		t.Errorf("version %d after %d", after, before)
	}
}

func TestOffline(t *testing.T) {
	n := New()
	n.Set(Settings{Preset: Offline})
	link := n.For("a.test")
	if err := link.Delay(t.Context()); !errors.Is(err, ErrOffline) {
		t.Error(err)
	}
	if err := link.Pass(t.Context(), Up, 1); !errors.Is(err, ErrOffline) {
		t.Error(err)
	}
}
