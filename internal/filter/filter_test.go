package filter

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/Prateeks16/trafficmcp/internal/store"
)

func session(method, url string, status int, contentType, err string) store.Session {
	return store.Session{
		Method: method, URL: url, Status: status, Error: err,
		ResponseHeader: http.Header{"Content-Type": {contentType}},
	}
}

func TestMatch(t *testing.T) {
	sessions := []store.Session{
		0: session("GET", "https://api.example.com/v1/Users?page=2", 200, "application/json", ""),
		1: session("POST", "http://example.com:8080/login", 404, "text/html", ""),
		2: session("GET", "https://badexample.com/", 500, "text/html", ""),
		3: session("CONNECT", "down.example.com:443", 0, "", "no such host"),
		4: session("GET", "https://cdn.google.com/example.com.js", 304, "", ""),
		5: session("GET", "http://example.com/big", 200, "application/problem+json", "connection reset"),
	}
	sessions[1].Answer = "mock"
	sessions[4].Rules = []store.RuleUse{{Name: "Headers"}}
	tests := []struct {
		filter string
		want   []int
	}{
		{"", []int{0, 1, 2, 3, 4, 5}},
		{"users", []int{0}},
		{"USERS page=2", []int{0}},
		{"host:example.com", []int{0, 1, 3, 5}},
		{"host:.Example.com", []int{0, 1, 3, 5}},
		{"host:api.example.com", []int{0}},
		{"status:404", []int{1}},
		{"status:4xx", []int{1}},
		{"status:2XX", []int{0, 5}},
		{"status:>=400", []int{1, 2}},
		{"status:>404", []int{2}},
		{"status:<304", []int{0, 5}},
		{"status:<=304", []int{0, 4, 5}},
		{"method:post", []int{1}},
		{"type:json", []int{0, 5}},
		{"error", []int{3, 5}},
		{"-error", []int{0, 1, 2, 4}},
		{"rule", []int{1, 4}},
		{"-rule status:200", []int{0, 5}},
		{"-status:200", []int{1, 2, 3, 4}}, // including the one without a status
		{"-host:google.com -host:badexample.com method:GET", []int{0, 5}},
		{"-js", []int{0, 1, 2, 3, 5}},
		{"status:200 type:json -error", []int{0}},
	}
	for _, tt := range tests {
		t.Run(tt.filter, func(t *testing.T) {
			f, err := Parse(tt.filter)
			if err != nil {
				t.Fatal(err)
			}
			var got []int
			for i, s := range sessions {
				if f.Match(s) {
					got = append(got, i)
				}
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("matched %v, want %v", got, tt.want)
			}
		})
	}
}

func TestMatchWebSocket(t *testing.T) {
	f, err := Parse("type:websocket")
	if err != nil {
		t.Fatal(err)
	}
	live := session("GET", "wss://live.test/", 101, "", "")
	if f.Match(live) {
		t.Error("a request without messages matches")
	}
	live.WebSocket = &store.WebSocket{Open: true}
	if !f.Match(live) {
		t.Error("a WebSocket connection does not match")
	}
}

func TestMatchProcess(t *testing.T) {
	node, unknown := session("GET", "http://a.test/node", 200, "", ""), session("GET", "http://a.test/node", 200, "", "")
	node.Sender = store.KnownSender(store.Process{Name: "Node.exe", PID: 5})
	for text, want := range map[string][2]bool{
		"process:node": {true, false}, "process:node.exe": {true, false}, "process:chrome": {}, "-process:node": {false, true},
	} {
		f, err := Parse(text)
		if err != nil {
			t.Fatal(err)
		}
		if got := [2]bool{f.Match(node), f.Match(unknown)}; got != want {
			t.Errorf("%s: %v, want %v", text, got, want)
		}
	}
}

func TestMatchModel(t *testing.T) {
	call := session("POST", "https://api.openai.com/v1/chat/completions", 200, "application/json", "")
	call.RequestBody = []byte(`{"model":"m","messages":[]}`)
	other := session("POST", "https://a.test/messages", 200, "application/json", "")
	f, err := Parse("type:Model")
	if err != nil {
		t.Fatal(err)
	}
	if !f.Match(call) || f.Match(other) {
		t.Errorf("got %v and %v, want true and false", f.Match(call), f.Match(other))
	}
}

func TestParseErrors(t *testing.T) {
	tests := []struct{ filter, want string }{
		{"hots:example.com", `unknown key "hots"`},
		{"-size:5", `unknown key "size"`},
		{"localhost:3000", `unknown key "localhost"`},
		{"host:", `filter term "host:": it is incomplete`},
		{"-", `filter term "-": it is incomplete`},
		{"status:abc", `"abc" is not a status`},
		{"status:>=4xx", `"4xx" is not a status`},
		{"status:9xx", `"9xx" is not a status`},
		{"status:99", `"99" is not a status`},
		{"fine status:", `filter term "status:"`},
	}
	for _, tt := range tests {
		if _, err := Parse(tt.filter); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("Parse(%q) error = %v, want one that contains %q", tt.filter, err, tt.want)
		}
	}
}

func TestHostOf(t *testing.T) {
	tests := []struct{ url, want string }{
		{"https://example.com", "example.com"},
		{"http://user:pw@example.com:80/a@b", "example.com"},
		{"http://[::1]:3000/x", "::1"},
		{"example.com:443", "example.com"},
		{"https://example.com?next=http://other.example/", "example.com"},
	}
	for _, tt := range tests {
		if got := hostOf(tt.url); got != tt.want {
			t.Errorf("hostOf(%q) = %q, want %q", tt.url, got, tt.want)
		}
	}
}
