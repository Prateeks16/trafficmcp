package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestLoadConfig(t *testing.T) {
	env := map[string]string{"BOARD_API": "http://api"}
	cfg, err := loadConfig(func(k string) string { return env[k] })
	if err != nil || cfg.User != "demo" || cfg.Workers != defaultWorkers {
		t.Fatalf("defaults: got %+v, %v", cfg, err)
	}
	if _, err := loadConfig(func(string) string { return "" }); err == nil {
		t.Fatal("missing BOARD_API was accepted")
	}
	env["BOARD_WORKERS"] = "0"
	if _, err := loadConfig(func(k string) string { return env[k] }); err == nil {
		t.Fatal("BOARD_WORKERS=0 was accepted")
	}
}

func TestWorkersSetting(t *testing.T) {
	env := map[string]string{"BOARD_API": "http://api", "BOARD_WORKERS": "7"}
	cfg, err := loadConfig(func(k string) string { return env[k] })
	if err != nil || cfg.Workers != 7 {
		t.Fatalf("got %+v, %v; want 7 workers", cfg, err)
	}
}

func TestRefreshAllKeepsOrder(t *testing.T) {
	widgets := []string{"a", "b", "c"}
	errs := refreshAll(context.Background(), widgets, 2, func(_ context.Context, w string) error {
		if w == "b" {
			return context.Canceled
		}
		return nil
	})
	if errs[0] != nil || errs[1] == nil || errs[2] != nil {
		t.Fatalf("got %v", errs)
	}
}

func TestRefreshAllLimitsWorkers(t *testing.T) {
	for _, workers := range []int{1, 3, 8} {
		var now, peak atomic.Int32
		widgets := make([]string, 30)
		refreshAll(context.Background(), widgets, workers, func(context.Context, string) error {
			n := now.Add(1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			time.Sleep(5 * time.Millisecond)
			now.Add(-1)
			return nil
		})
		if got := peak.Load(); got > int32(workers) {
			t.Errorf("workers=%d: %d ran at once", workers, got)
		}
	}
}

// fakeAPI answers like the team's API.
func fakeAPI(t *testing.T) (*httptest.Server, *sync.Map) {
	seen := &sync.Map{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Store(r.URL.Path, r.Header.Get("Authorization"))
		switch r.URL.Path {
		case "/login":
			json.NewEncoder(w).Encode(map[string]string{"token": "t0k3n"})
		case "/me":
			if r.Header.Get("Authorization") != "Bearer t0k3n" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			json.NewEncoder(w).Encode(map[string]string{"user": "demo"})
		default:
			w.Write([]byte(`{"ok":true}`))
		}
	}))
	t.Cleanup(server.Close)
	return server, seen
}

func TestLoginSendsToken(t *testing.T) {
	server, seen := fakeAPI(t)
	api := newClient(server.URL)
	if err := api.Login(context.Background(), "demo"); err != nil {
		t.Fatal(err)
	}
	user, err := api.Me(context.Background())
	if err != nil || user != "demo" {
		t.Fatalf("Me: got %q, %v", user, err)
	}
	if got, _ := seen.Load("/me"); got != "Bearer t0k3n" {
		t.Fatalf("Authorization on /me: got %q", got)
	}
}

func TestRun(t *testing.T) {
	server, _ := fakeAPI(t)
	if err := run(context.Background(), config{API: server.URL, User: "demo", Workers: 4}); err != nil {
		t.Fatal(err)
	}
}
