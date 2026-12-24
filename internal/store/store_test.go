package store

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/redact"
)

func ids(sessions []Session) []uint64 {
	var out []uint64
	for _, s := range sessions {
		out = append(out, s.ID)
	}
	return out
}

// withBody returns a session that holds n body bytes, split over both bodies.
func withBody(n int) Session {
	return Session{RequestBody: make([]byte, n/2), ResponseBody: make([]byte, n-n/2)}
}

func TestAddGivesIncreasingIDs(t *testing.T) {
	st := New(DefaultMaxBodyBytes)
	if got := st.LastID(); got != 0 {
		t.Errorf("LastID of an empty store = %d, want 0", got)
	}
	for want := uint64(1); want <= 3; want++ {
		if got := st.Add(Session{ID: 99}); got != want {
			t.Errorf("Add = %d, want %d", got, want)
		}
		if got := st.LastID(); got != want {
			t.Errorf("LastID = %d, want %d", got, want)
		}
	}
}

func TestGet(t *testing.T) {
	st := New(DefaultMaxBodyBytes)
	if _, ok := st.Get(1); ok {
		t.Error("Get(1) found a session in an empty store")
	}
	st.Add(Session{URL: "http://one/"})
	st.Add(Session{URL: "http://two/"})

	tests := []struct {
		id      uint64
		wantURL string
		wantOK  bool
	}{
		{0, "", false},
		{1, "http://one/", true},
		{2, "http://two/", true},
		{3, "", false},
	}
	for _, tt := range tests {
		got, ok := st.Get(tt.id)
		if ok != tt.wantOK || got.URL != tt.wantURL {
			t.Errorf("Get(%d) = %q, %v; want %q, %v", tt.id, got.URL, ok, tt.wantURL, tt.wantOK)
		}
	}
}

func TestSince(t *testing.T) {
	full := New(DefaultMaxBodyBytes)
	dropped := New(20) // room for two sessions of 10 bytes, so 1 and 2 get dropped
	for range 4 {
		full.Add(withBody(10))
		dropped.Add(withBody(10))
	}

	tests := []struct {
		name  string
		store *Store
		seq   uint64
		want  []uint64
	}{
		{"empty store", New(10), 0, nil},
		{"everything", full, 0, []uint64{1, 2, 3, 4}},
		{"only newer", full, 2, []uint64{3, 4}},
		{"nothing new", full, 4, nil},
		{"past the end", full, 100, nil},
		{"asks for dropped sessions", dropped, 0, []uint64{3, 4}},
		{"last dropped ID", dropped, 2, []uint64{3, 4}},
		{"first kept ID", dropped, 3, []uint64{4}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ids(tt.store.Since(tt.seq)); !slices.Equal(got, tt.want) {
				t.Errorf("Since(%d) = %v, want %v", tt.seq, got, tt.want)
			}
		})
	}
}

func TestSizeCapDropsOldest(t *testing.T) {
	st := New(100)
	st.Add(withBody(40))
	st.Add(withBody(40))
	st.Add(withBody(20)) // exactly at the cap, so nothing is dropped yet
	if got, want := ids(st.Since(0)), []uint64{1, 2, 3}; !slices.Equal(got, want) {
		t.Fatalf("at the cap: IDs = %v, want %v", got, want)
	}

	st.Add(withBody(50)) // 150 bytes: both 40s have to go
	if got, want := ids(st.Since(0)), []uint64{3, 4}; !slices.Equal(got, want) {
		t.Errorf("over the cap: IDs = %v, want %v", got, want)
	}
	if _, ok := st.Get(2); ok {
		t.Error("Get(2) still finds a dropped session")
	}
	if s, ok := st.Get(4); !ok || s.ID != 4 {
		t.Errorf("Get(4) = ID %d, %v; want ID 4, true", s.ID, ok)
	}

	st.Add(withBody(101)) // too big for the store even on its own
	if got := st.Since(0); len(got) != 0 {
		t.Errorf("after an oversized session: IDs = %v, want none", ids(got))
	}
	if got := st.Add(withBody(1)); got != 6 {
		t.Errorf("next ID = %d, want 6 (dropping must not reuse IDs)", got)
	}
}

// Secrets of a replay can be larger than its bodies.
func TestSecretsCountTowardTheCap(t *testing.T) {
	st := New(1000)
	for range 3 {
		st.Add(Session{Replay: &Replay{Secrets: redact.NewSecrets([]string{strings.Repeat("a", 400)})}})
	}
	if got := ids(st.Since(0)); len(got) != 1 {
		t.Errorf("IDs = %v, want only the last one", got)
	}
}

// An import can fill any of these with a megabyte.
func TestAllTextsCountTowardTheCap(t *testing.T) {
	text := strings.Repeat("a", 2000)
	for name, s := range map[string]Session{
		"Comment": {Comment: text}, "TunnelReason": {TunnelReason: text}, "ServerIP": {ServerIP: text}, "Connection": {Connection: text}, "Server": {Server: text},
		"Error": {Error: text}, "URL": {URL: text}, "AskedURL": {AskedURL: text}, "Method": {Method: text}, "Proto": {Proto: text},
		"CloseReason": {WebSocket: &WebSocket{CloseReason: text}}, "Rules": {Rules: []RuleUse{{Note: text}}}, "header": {RequestHeader: http.Header{"A": {text}}},
	} {
		st := NewWithDisk(t.TempDir(), 3000, 1000) // enough for one, but not for two
		for range 2 {
			st.Add(s)
		}
		if got := ids(st.Since(0)); len(got) != 1 {
			t.Errorf("%s: IDs = %v, want only the last one", name, got)
		}
		st.Close()
	}
}

// Run with -race: the race detector is what gives this test its value.
func TestConcurrentUse(t *testing.T) {
	const writers, each = 20, 50
	st := New(1000) // small, so that dropping happens during the test too

	var wg sync.WaitGroup
	for range writers {
		wg.Go(func() {
			for range each {
				id := st.Add(withBody(10))
				st.Get(id)
				st.Since(id - 1)
			}
		})
	}
	wg.Wait()

	if got, want := st.LastID(), uint64(writers*each); got != want {
		t.Errorf("LastID = %d, want %d", got, want)
	}
	got := ids(st.Since(0))
	if len(got) != 100 { // 1000 bytes / 10 bytes each
		t.Errorf("kept %d sessions, want 100", len(got))
	}
	if !slices.IsSorted(got) {
		t.Errorf("IDs are out of order: %v", got)
	}
}

// synctest runs the test with a fake clock that jumps ahead as soon as every
// goroutine is waiting. So the minutes below take no real time.
func TestWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := New(DefaultMaxBodyBytes)
		st.Add(Session{})
		if err := st.Wait(t.Context(), 0); err != nil {
			t.Errorf("Wait(0) = %v, want nil at once because session 1 exists", err)
		}

		// Three goroutines wait for something newer than 1, and one for newer than 2.
		woken := make(chan uint64, 4)
		for _, seq := range []uint64{1, 1, 1, 2} {
			go func() {
				if err := st.Wait(t.Context(), seq); err != nil {
					t.Error(err)
				}
				woken <- seq
			}()
		}
		synctest.Wait()
		if len(woken) != 0 {
			t.Fatalf("%d goroutines woke up before anything was added", len(woken))
		}

		st.Add(Session{})
		synctest.Wait()
		if len(woken) != 3 {
			t.Fatalf("%d goroutines woke up after session 2, want 3", len(woken))
		}
		st.Add(Session{})
		synctest.Wait()
		if len(woken) != 4 {
			t.Errorf("%d goroutines woke up after session 3, want 4", len(woken))
		}
	})
}

func TestWaitStopsWithContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		start := time.Now()
		err := New(DefaultMaxBodyBytes).Wait(ctx, 0)
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != time.Minute {
			t.Errorf("Wait = %v after %v, want a deadline error after 1m", err, time.Since(start))
		}
	})
}

func TestReplace(t *testing.T) {
	st := New(100)
	id := st.Add(Session{URL: "waits", RequestBody: make([]byte, 10)})
	st.Add(Session{RequestBody: make([]byte, 20)})
	if !st.Replace(id, Session{URL: "done", RequestBody: make([]byte, 30)}) {
		t.Fatal("not replaced")
	}
	if s, _ := st.Get(id); s.URL != "done" || s.ID != id || st.LastID() != 2 {
		t.Errorf("got %+v", s)
	}
	if memory, _ := st.Usage(); memory != 50 {
		t.Errorf("memory = %d", memory)
	}
	st.Replace(id, Session{RequestBody: make([]byte, 90)}) // too much, so the oldest goes
	if memory, _ := st.Usage(); memory != 20 || st.Replace(id, Session{}) || st.Replace(3, Session{}) {
		t.Errorf("memory = %d", memory)
	}
}

func TestKeepSecrets(t *testing.T) {
	secrets := redact.NewSecrets([]string{strings.Repeat("s3cret-", 100)})
	st := New(3000)
	st.Add(withBody(1000))
	id := st.Add(withBody(1000))
	old, _ := st.Get(id)
	st.Replace(id, withBody(1000))
	old.RequestSecrets = secrets
	st.KeepSecrets(old)
	now, _ := st.Get(id)
	if now.RequestSecrets != nil {
		t.Error("secrets of a session that was replaced since")
	}

	now.RequestSecrets = secrets
	st.KeepSecrets(now)
	st.KeepSecrets(now) // must count only once
	if kept, _ := st.Get(id); kept.RequestSecrets != secrets {
		t.Error("nothing was kept")
	}
	if want := int64(2000) + secrets.Size(); st.bodyBytes > 3000 || (want <= 3000 && st.bodyBytes != want) {
		t.Errorf("%d bytes are in use, want %d", st.bodyBytes, want)
	}
	if _, ok := st.Get(1); ok != (int64(2000)+secrets.Size() <= 3000) {
		t.Errorf("%d bytes of secrets do not count toward the cap", secrets.Size())
	}
	st.KeepSecrets(Session{ID: 99, RequestSecrets: secrets}) // must do nothing
}
