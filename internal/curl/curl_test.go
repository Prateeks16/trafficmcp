package curl

import "testing"

func TestWords(t *testing.T) {
	tests := []struct {
		name string
		req  Request
		want string
	}{
		{"simple", Request{Method: "GET", URL: "http://a.example/"}, "curl http://a.example/"},
		{"dots", Request{Method: "GET", URL: "http://a.example/a/../b?c=/./"}, "curl 'http://a.example/a/../b?c=/./' \\\n  --path-as-is"},
		{"dots in the query", Request{Method: "GET", URL: "http://a.example/a..b/.c?c=/../"}, "curl 'http://a.example/a..b/.c?c=/../'"},
		{"HEAD", Request{Method: "HEAD", URL: "http://a.example/"}, "curl http://a.example/ \\\n  --head"},
		{
			"headers",
			Request{Method: "GET", URL: "http://a.example/?x=[1]&y=2", Headers: []string{
				"Accept: */*", "Accept-Encoding: gzip, br", "Connection: close", "Host: a.example", "X-Empty: "}},
			"curl 'http://a.example/?x=[1]&y=2' \\\n  --globoff \\\n  -H 'Accept: */*' \\\n  --compressed \\\n  -H 'X-Empty;'",
		},
		{
			"body with a type",
			Request{Method: "POST", URL: "http://a.example/", HasBody: true, Headers: []string{"Content-Type: text/plain"}},
			"curl http://a.example/ \\\n  -X POST \\\n  -H 'Content-Type: text/plain'",
		},
		{
			"body without a type", Request{Method: "GET", URL: "http://a.example/", HasBody: true},
			"curl http://a.example/ \\\n  -X GET \\\n  -H 'Content-Type:'",
		},
		{
			"WebSocket, where curl does the handshake",
			Request{Method: "GET", URL: "wss://a.example/", Headers: []string{
				"Authorization: Bearer x", "Connection: Upgrade", "Sec-Websocket-Key: abc", "Sec-Websocket-Protocol: chat",
				"Sec-Websocket-Version: 13", "Upgrade: websocket"}},
			"curl wss://a.example/ \\\n  -H 'Authorization: Bearer x' \\\n  -H 'Sec-Websocket-Protocol: chat'",
		},
		{
			"attack on the shell",
			Request{Method: "GET;reboot", URL: "http://a.example/$(reboot)", Headers: []string{"X-Evil: '; reboot; '"}},
			"curl 'http://a.example/$(reboot)' \\\n  -X 'GET;reboot' \\\n  -H 'X-Evil: '\\''; reboot; '\\'''",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Join(Words(tt.req)); got != tt.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, tt.want)
			}
		})
	}
}
