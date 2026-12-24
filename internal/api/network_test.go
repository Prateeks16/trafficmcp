package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/network"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

func TestNetworkAPI(t *testing.T) {
	simulated := network.New()
	handler := newHandler(Options{Store: testStore(), MCP: http.NotFoundHandler(), Network: simulated})
	tests := []struct {
		body       string
		wantStatus int
		want       string // a part of the answer
	}{
		{`{"preset": "3g", "hosts": ["a.test"]}`, 200, `"name":"3G (1125 ms delay, down 1440 kbit/s, up 691 kbit/s)"`},
		{`{"preset": "custom", "delay_ms": 5}`, 200, `"delay_ms":5,"down_kbps":0`},
		{`{"preset": "warp"}`, 400, `"error":"unknown network`},
		{`{"preset": 3}`, 400, `"error":`},
		{`{"preset": ""}`, 200, `"name":"Off"`},
	}
	for _, tt := range tests {
		answer := send(handler, "PUT", "/api/network", tt.body)
		if answer.Code != tt.wantStatus || !strings.Contains(answer.Body.String(), tt.want) {
			t.Errorf("%s: got %d %s", tt.body, answer.Code, answer.Body)
		}
	}
	if simulated.On() {
		t.Error("it is still on")
	}

	// Another page must not be able to slow anything down.
	r := httptest.NewRequest("PUT", "http://127.0.0.1:8889/api/network", strings.NewReader(`{"preset": "offline"}`))
	r.Header.Set("Origin", "http://localhost:3000")
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden || simulated.On() {
		t.Errorf("another page got %d", w.Code)
	}
}

func TestStreamSaysNetwork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		simulated := network.New()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		r := httptest.NewRequestWithContext(ctx, "GET", "/api/stream", nil)
		r.Host = "localhost"
		w := httptest.NewRecorder()
		go newHandler(Options{Store: testStore(), MCP: http.NotFoundHandler(), Network: simulated}).ServeHTTP(w, r)
		synctest.Wait()
		simulated.Set(network.Settings{Preset: "offline"})
		synctest.Wait()
		if got := strings.Count(w.Body.String(), "event: network\n"); got != 2 || !strings.Contains(w.Body.String(), `"preset":"offline"`) {
			t.Errorf("%d events: %s", got, w.Body)
		}
		cancel()
	})
}

func TestDetailsSaySlowed(t *testing.T) {
	s := store.Session{ID: 1, Status: 200, Slowed: &store.Slowdown{Network: "3G", Added: 1500 * time.Millisecond}}
	for _, form := range []any{newDetail(s), newSessionJSON(s)} {
		if data, _ := json.Marshal(form); !strings.Contains(string(data), `"slowed":{"network":"3G","added_ms":1500}`) {
			t.Errorf("got %s", data)
		}
	}
}
