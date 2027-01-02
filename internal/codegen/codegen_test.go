package codegen

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Each program runs for real, and the server has to get the same request. The
// values try to end their string, and to become code.
func TestProgramsSendTheSame(t *testing.T) {
	const evil = "\"'`${1}\\ \\n {x} # // \u202e\u2028\U000e0041 é 😀 \x01\x7f\r\n\tend"
	type got struct {
		method, uri, body string
		header            http.Header
	}
	received := make(chan got, 10)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		received <- got{r.Method, r.RequestURI, string(data), r.Header}
		w.Header().Set("Location", "/elsewhere") // which no program may follow
		w.WriteHeader(302)
		io.WriteString(w, "the answer")
	}))
	defer server.Close()
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "body.bin"), []byte("\x00\xff\x1f"), 0o600)
	programs := map[string][]string{
		"python": {"python", "x.py"}, "javascript": {"node", "x.mjs"}, "go": {"go", "run", "x.go"},
	}
	requests := map[string]Request{
		"get": {Method: "GET", URL: server.URL + `/a%20b/"x"?q=%22&r=1`, Headers: []string{"Accept: */*", "Accept-Encoding: br", "Content-Length: 99",
			"Cookie: a=1", "Cookie: b=2", "Expect: 100-continue", "Host: evil.example", "Keep-Alive: timeout=5", `X-Evil: "'${1}\ #`}},
		"text":    {Method: "POST", URL: server.URL + "/", Headers: []string{"Content-Type: text/plain"}, Body: evil},
		"file":    {Method: "PUT", URL: server.URL + "/", BodyFile: "body.bin", BodyFrom: "http://127.0.0.1/x", Encodings: []string{"gzip"}},
		"no type": {Method: "PATCH", URL: server.URL + "/", Body: "{}"},
	}
	for language, command := range programs {
		if _, err := exec.LookPath(command[0]); err != nil {
			t.Log("not installed:", command[0])
			continue
		}
		if language == "python" && exec.Command("python", "-c", "import requests").Run() != nil {
			t.Log("Python has no requests")
			continue
		}
		for name, r := range requests {
			code, err := Write(language, r)
			if err != nil {
				t.Fatal(err)
			}
			if strings.ContainsAny(code, "\u202e\u2028\x01\x7f\r") {
				t.Errorf("%s, %s: the code has characters that nobody can see:\n%q", language, name, code)
			}
			os.WriteFile(filepath.Join(dir, command[len(command)-1]), []byte(code), 0o600)
			cmd := exec.Command(command[0], command[1:]...)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "HTTP_PROXY=", "http_proxy=", "PYTHONIOENCODING=utf-8")
			out, err := cmd.CombinedOutput()
			if err != nil || !strings.Contains(string(out), "302") || !strings.Contains(string(out), "the answer") {
				t.Fatalf("%s, %s: %v\n%s\n%s", language, name, err, out, code)
			}
			last := <-received
			if len(received) > 0 {
				t.Errorf("%s, %s: sent more than one request", language, name)
			}
			want := r.Body
			if r.BodyFile != "" {
				want = "\x00\xff\x1f"
			}
			if last.method != r.Method || last.body != want {
				t.Errorf("%s, %s: got %s %q", language, name, last.method, last.body)
			}
			switch name {
			case "get":
				if last.header.Get("Cookie") != "a=1; b=2" || last.header.Get("X-Evil") != `"'${1}\ #` || !strings.Contains(last.uri, "q=%22&r=1") {
					t.Errorf("%s: got %s %v", language, last.uri, last.header)
				}
			case "no type":
				if kind := last.header.Get("Content-Type"); kind != "" {
					t.Errorf("%s: made up the type %q", language, kind)
				}
			case "file":
				if last.header.Get("Content-Encoding") != "gzip" {
					t.Errorf("%s: %v", language, last.header)
				}
			}
		}
	}
}

func TestNotPossible(t *testing.T) {
	for _, tt := range []struct {
		language string
		r        Request
	}{
		{"ruby", Request{Method: "GET", URL: "http://a.example/"}},
		{"python", Request{Method: "GET", URL: "wss://a.example/"}},
		{"javascript", Request{Method: "GET", URL: "http://a.example/", Body: "x"}},
		{"javascript", Request{Method: "TRACE", URL: "http://a.example/"}},
		{"python", Request{Method: "GET", URL: "http://a.example/a/%2E./b"}},
	} {
		if code, err := Write(tt.language, tt.r); err == nil {
			t.Errorf("%s: %s", tt.language, code)
		}
	}
}
