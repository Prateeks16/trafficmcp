package demo

import (
	"context"
	"reflect"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/store"
)

func TestRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := store.New(store.DefaultMaxBodyBytes)
		ctx, cancel := context.WithCancel(t.Context())
		go Run(ctx, st, 500)

		synctest.Wait()
		if got := st.LastID(); got != 500 {
			t.Fatalf("%d sessions at the start, want 500", got)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if got := st.LastID(); got != 505 {
			t.Errorf("%d sessions after one second, want 505", got)
		}

		cancel() // synctest fails if Run goes on after this
		seen := make(map[int]bool)
		failed := 0
		for _, s := range st.Since(0) {
			seen[s.Status/100] = true
			if s.Error != "" {
				failed++
			}
		}
		if !seen[2] || !seen[3] || !seen[4] || !seen[5] || failed == 0 {
			t.Errorf("kinds of statuses = %v, failed = %d; want some of each", seen, failed)
		}
	})
}

func TestSessionsAreRepeatable(t *testing.T) {
	now := time.Now()
	for i := range 40 {
		if !reflect.DeepEqual(session(i, now), session(i, now)) {
			t.Errorf("session %d is not the same the second time", i)
		}
	}
}
