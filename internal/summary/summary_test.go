package summary

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/store"
)

func header(contentType string) http.Header {
	return http.Header{"Content-Type": {contentType}}
}

func TestLine(t *testing.T) {
	tests := []struct {
		name    string
		session store.Session
		want    string
	}{
		{
			"the example in the package doc",
			store.Session{
				ID: 12, Status: 200, Method: "GET", URL: "https://api.example.com/v1/users",
				ResponseSize: 1234, Duration: 84 * time.Millisecond,
				ResponseHeader: header("application/json; charset=utf-8"),
			},
			"12 200 GET api.example.com/v1/users 1.2KB 84ms json",
		},
		{
			"plain HTTP with a port and a query, slow and empty",
			store.Session{
				ID: 1, Status: 204, Method: "DELETE", URL: "http://localhost:3000/items?id=7",
				Duration: 1250 * time.Millisecond,
			},
			"1 204 DELETE localhost:3000/items?id=7 0B 1.2s -",
		},
		{
			"an open WebSocket connection",
			store.Session{
				ID: 14, Status: 101, Method: "GET", URL: "wss://api.example.com/live", Duration: 12 * time.Second,
				WebSocket: &store.WebSocket{Sent: 5, Received: 20, ReceivedBytes: 3400, Open: true},
			},
			"14 101 GET api.example.com/live 3.4KB 12.0s websocket messages=25 open",
		},
		{
			"an imported WebSocket connection",
			store.Session{
				ID: 15, Status: 101, Method: "GET", URL: "ws://a/", Imported: true, WebSocket: &store.WebSocket{Sent: 1},
			},
			"15 101 GET a/ 0B 0ms websocket messages=1 imported",
		},
		{
			"a slow network",
			store.Session{
				ID: 17, Status: 200, Method: "GET", URL: "https://api.example.com/v1/users",
				ResponseSize: 1234, Duration: 2100 * time.Millisecond, ResponseHeader: header("application/json"),
				Slowed: &store.Slowdown{Network: "3G", Added: 2 * time.Second},
			},
			"17 200 GET api.example.com/v1/users 1.2KB 2.1s json slowed",
		},
		{
			"failed request has no status",
			store.Session{
				ID: 13, Method: "GET", URL: "https://api.example.com/v1/users",
				Duration: 12 * time.Millisecond, Error: "connection refused",
			},
			`13 - GET api.example.com/v1/users 0B 12ms - error="connection refused"`,
		},
		{
			"failed connection to an HTTPS server",
			store.Session{ID: 14, Method: "CONNECT", URL: "down.example:443", Error: "no such host"},
			`14 - CONNECT down.example:443 0B 0ms - error="no such host"`,
		},
		{
			"newlines and spaces cannot add lines or columns",
			store.Session{
				ID: 15, Status: 200, Method: "GET", URL: "http://a/b c\nd",
				ResponseHeader: header("text/ht ml"), Error: "one\ntwo",
			},
			`15 200 GET a/b_c_d 0B 0ms ht_ml error="one\ntwo"`,
		},
		{
			"answered by a rule",
			store.Session{ID: 15, Status: 500, Method: "GET", URL: "http://a/", Rules: []store.RuleUse{{Name: "x"}}, Answer: "mock"},
			"15 500 GET a/ 0B 0ms - rule=mock",
		},
		{
			"a replay that a rule changed, and that failed",
			store.Session{ID: 16, Method: "GET", URL: "http://a/", Rules: []store.RuleUse{{Name: "x"}}, Replay: &store.Replay{Of: 12}, Error: "reset"},
			`16 - GET a/ 0B 0ms - rule replay=12 error="reset"`,
		},
		{
			"an imported replay",
			store.Session{ID: 17, Status: 200, Method: "GET", URL: "http://a/", Imported: true, Replay: &store.Replay{}},
			"17 200 GET a/ 0B 0ms imported replay",
		},
		{
			"sent by the user",
			store.Session{ID: 18, Status: 200, Method: "GET", URL: "http://a/", Replay: &store.Replay{Of: 12, ByUser: true}},
			"18 200 GET a/ 0B 0ms - sent=12",
		},
		{
			"waits at a breakpoint",
			store.Session{ID: 19, Method: "GET", URL: "http://a/", Breakpoint: &store.Breakpoint{Waits: "request", Open: true}},
			"19 - GET a/ 0B 0ms - waiting=request",
		},
		{
			"goes on after an edit",
			store.Session{ID: 19, Method: "GET", URL: "http://a/", Breakpoint: &store.Breakpoint{Open: true, Edited: "request"}},
			"19 - GET a/ 0B 0ms - edited=request unfinished",
		},
		{
			"long URL is cut",
			store.Session{ID: 16, Status: 200, Method: "GET", URL: "http://" + strings.Repeat("é", 121)},
			"16 200 GET " + strings.Repeat("é", 117) + "... 0B 0ms -",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Line(tt.session); got != tt.want {
				t.Errorf("\n got %s\nwant %s", got, tt.want)
			}
		})
	}
}

func TestSize(t *testing.T) {
	tests := []struct {
		bytes int64
		want  string
	}{
		{0, "0B"},
		{999, "999B"},
		{1000, "1.0KB"},
		{999_949, "999.9KB"},
		{999_950, "1.0MB"},
		{3_400_000, "3.4MB"},
		{5_000_000_000_000, "5000.0GB"},
	}
	for _, tt := range tests {
		if got := Size(tt.bytes); got != tt.want {
			t.Errorf("Size(%d) = %q, want %q", tt.bytes, got, tt.want)
		}
	}
}

func TestDuration(t *testing.T) {
	tests := []struct {
		d    time.Duration
		want string
	}{
		{400 * time.Microsecond, "0ms"},
		{999*time.Millisecond + 900*time.Microsecond, "999ms"},
		{time.Second, "1.0s"},
		{90 * time.Second, "90.0s"},
	}
	for _, tt := range tests {
		if got := duration(tt.d); got != tt.want {
			t.Errorf("duration(%v) = %q, want %q", tt.d, got, tt.want)
		}
	}
}

func TestContentType(t *testing.T) {
	tests := []struct{ header, want string }{
		{"", ""},
		{"garbage", ""},
		{"text/html; charset=utf-8", "html"},
		{"text/plain", "text"},
		{"Application/JSON", "json"},
		{"application/problem+json", "json"},
		{"image/svg+xml", "svg"},
		{"application/x-www-form-urlencoded", "www-form-urlencoded"},
		{"text/event-stream", "event-stream"},
	}
	for _, tt := range tests {
		if got := Type(tt.header); got != tt.want {
			t.Errorf("Type(%q) = %q, want %q", tt.header, got, tt.want)
		}
	}
}
