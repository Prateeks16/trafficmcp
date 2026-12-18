// Package demo makes up sessions, to try the web UI with a lot of traffic and
// without a program that causes it. "trafficmcp start -demo N" uses it.
package demo

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"strings"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/store"
)

// interval is the time between two new sessions.
const interval = 200 * time.Millisecond

// Run puts count sessions into the store, and then one more every interval,
// until ctx ends.
func Run(ctx context.Context, st *store.Store, count int) {
	now := time.Now()
	for i := range count {
		// As if they had come in at the same speed as the ones that follow.
		age := time.Duration(count-i) * interval
		st.Add(session(i, now.Add(-age)))
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for i := count; ; i++ {
		select {
		case now := <-ticker.C:
			st.Add(session(i, now))
		case <-ctx.Done():
			return
		}
	}
}

// session makes up session number i, which ended at the given time. The same
// number always gives the same session, so that a problem can be repeated.
func session(i int, end time.Time) store.Session {
	random := rand.New(rand.NewPCG(uint64(i), 0))
	s := store.Session{
		Duration:      time.Duration(5+random.ExpFloat64()*120) * time.Millisecond,
		Proto:         "HTTP/2.0",
		Decrypted:     true,
		RequestHeader: http.Header{"User-Agent": {"demo/1.0"}, "Accept": {"*/*"}, "Accept-Encoding": {"gzip, br"}},
	}
	s.Start = end.Add(-s.Duration)

	switch {
	case i%37 == 36:
		fail(&s, random)
	case i%5 == 1:
		page(&s, random)
	case i%5 == 3:
		image(&s, random)
	default:
		apiCall(&s, random)
	}
	s.RequestSize = int64(len(s.RequestBody))
	s.ResponseSize = int64(len(s.ResponseBody))
	return s
}

// pick returns one of the values. One that is listed twice comes twice as often.
func pick[T any](random *rand.Rand, values ...T) T {
	return values[random.IntN(len(values))]
}

func fail(s *store.Session, random *rand.Rand) {
	s.Method = http.MethodConnect
	s.URL = pick(random, "down.example:443", "staging.internal.example:8443")
	s.Proto, s.Decrypted = "HTTP/1.1", false
	s.Error = pick(random, "dial tcp: lookup down.example: no such host", "dial tcp 203.0.113.7:8443: i/o timeout")
}

func page(s *store.Session, random *rand.Rand) {
	s.Method = http.MethodGet
	s.URL = fmt.Sprintf("http://www.shop.example/products/%d?ref=home", random.IntN(5000))
	s.Proto, s.Decrypted = "HTTP/1.1", false
	s.Status = pick(random, 200, 200, 200, 304, 302)
	s.ResponseHeader = http.Header{"Content-Type": {"text/html; charset=utf-8"}, "Server": {"nginx"}}
	if s.Status == 302 {
		s.ResponseHeader.Set("Location", "http://www.shop.example/login")
	}
	if s.Status == 200 {
		// The script is here on purpose: it must show up as text in the UI, and
		// never run.
		s.ResponseBody = []byte("<!doctype html>\n<title>Product</title>\n<script>alert(1)</script>\n" +
			strings.Repeat("<p>A very good product, with a long description.</p>\n", 5+random.IntN(40)))
	}
}

func image(s *store.Session, random *rand.Rand) {
	s.Method = http.MethodGet
	s.URL = fmt.Sprintf("https://cdn.shop.example/img/%08x.png?w=640", random.Uint32())
	s.Status = pick(random, 200, 200, 200, 200, 404)
	s.ResponseHeader = http.Header{"Content-Type": {"image/png"}, "Cache-Control": {"max-age=31536000"}}
	if s.Status == 200 {
		s.ResponseBody = append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 500+random.IntN(8000))...)
	}
}

func apiCall(s *store.Session, random *rand.Rand) {
	host := pick(random, "api.shop.example", "api.shop.example", "auth.shop.example", "telemetry.vendor.example")
	path := pick(random, "users", "orders", "carts", "events")
	s.Method = pick(random, "GET", "GET", "GET", "POST", "PUT", "DELETE")
	s.URL = fmt.Sprintf("https://%s/v1/%s?page=%d", host, path, 1+random.IntN(40))
	s.Status = pick(random, 200, 200, 200, 200, 200, 201, 204, 400, 401, 404, 429, 500, 503)
	s.RequestHeader.Set("Authorization", fmt.Sprintf("Bearer demo-%016x", random.Uint64()))
	if s.Method == "POST" || s.Method == "PUT" {
		s.RequestHeader.Set("Content-Type", "application/json")
		s.RequestBody = toJSON(map[string]any{"name": "Ada", "quantity": random.IntN(9), "gift": true})
	}

	s.ResponseHeader = http.Header{"Content-Type": {"application/json"}, "X-Request-Id": {fmt.Sprintf("%016x", random.Uint64())}}
	s.ResponseHeader["Set-Cookie"] = []string{"sid=demo; Path=/; HttpOnly", "theme=dark; Path=/"}
	switch {
	case s.Status == 204:
		s.ResponseHeader.Del("Content-Type")
	case s.Status >= 400:
		s.ResponseBody = toJSON(map[string]any{"error": map[string]any{"code": "invalid_grant", "message": http.StatusText(s.Status)}})
	default:
		s.ResponseBody = toJSON(map[string]any{"items": items(random), "next": nil, "total": 1 + random.IntN(1000)})
	}
}

func items(random *rand.Rand) []any {
	var out []any
	for range 1 + random.IntN(60) {
		out = append(out, map[string]any{
			"id":     random.Uint64(), // too large for a JavaScript number, as real IDs are at times
			"name":   pick(random, "Ada", "Grace", "Linus", "Søren", "美咲"),
			"email":  fmt.Sprintf("user%d@example.com", random.IntN(10_000)),
			"active": random.IntN(2) == 0,
			"price":  float64(random.IntN(100_000)) / 100,
			"tags":   []string{"new", "sale"},
		})
	}
	return out
}

func toJSON(value any) []byte {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err) // only values from this file come here
	}
	return data
}
