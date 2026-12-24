package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Prateeks16/trafficmcp/internal/har"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// The tests of "record" run this test program itself as the command. With this
// variable set, TestMain calls recordedCommand instead of the tests.
const recordedVariable = "TRAFFICMCP_TEST_RECORDED"

// recordedCommand does what its arguments say, in order.
func recordedCommand(args []string) {
	if len(args) > 0 && args[0] == "record" {
		os.Exit(record(context.Background(), args[1:]))
	}
	for len(args) > 1 {
		action, value := args[0], args[1]
		args = args[2:]
		switch action {
		case "get", "leave":
			request, err := http.NewRequest(http.MethodGet, value, nil)
			if err != nil {
				panic(err)
			}
			request.Header.Set("Authorization", "Bearer not-a-real-token")
			// Go never uses the proxy of the environment for localhost, so
			// this takes the address by itself.
			address, err := url.Parse(os.Getenv("HTTP_PROXY"))
			if err != nil {
				panic(err)
			}
			client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(address)}}
			response, err := client.Do(request)
			if err != nil {
				panic(err)
			}
			if action == "get" { // "leave" ends the program in the middle of the body
				io.Copy(io.Discard, response.Body)
			}
		case "expect": // name=value of a variable
			name, want, _ := strings.Cut(value, "=")
			if got := os.Getenv(name); got != want {
				fmt.Fprintf(os.Stderr, "%s = %q, want %q\n", name, got, want)
				os.Exit(99)
			}
		case "arguments": // writes what it got to a file
			os.WriteFile(value, []byte(strings.Join(args, "\n")), 0o600)
			return
		case "folder":
			os.Mkdir(value, 0o700)
		case "exit":
			code, _ := strconv.Atoi(value)
			os.Exit(code)
		case "kill":
			killMyself()
		}
	}
}

// runRecord runs this program under "record". It returns the exit code, the
// messages of record, and what is in the HAR.
func runRecord(t *testing.T, flags []string, actions ...string) (int, string, []store.Session) {
	t.Helper()
	t.Setenv(recordedVariable, "1")
	path := filepath.Join(t.TempDir(), "out.har")
	args := append([]string{"-har", path}, flags...)
	options, err := parseRecord(append(append(args, "--", os.Args[0]), actions...))
	if err != nil {
		t.Fatal(err)
	}
	var messages bytes.Buffer
	code, err := options.run(t.Context(), &messages)
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	sessions, err := har.Import(file)
	if err != nil {
		t.Fatal(err)
	}
	return code, messages.String(), sessions
}

func TestRecord(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/missing" {
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	code, messages, sessions := runRecord(t, nil,
		"get", server.URL+"/orders?token=sesame", "get", server.URL+"/missing",
		"expect", "NO_PROXY=localhost,127.0.0.1,::1", "exit", "3")
	if code != 3 {
		t.Errorf("exit code = %d, want the 3 of the command", code)
	}
	if !strings.HasPrefix(messages, "trafficmcp: 2 requests, 1 failed, saved to ") || strings.Count(messages, "\n") != 1 {
		t.Errorf("messages = %q", messages)
	}
	if len(sessions) != 2 {
		t.Fatalf("the HAR has %d requests, want 2", len(sessions))
	}
	if got := sessions[0].RequestHeader.Get("Authorization"); strings.Contains(got, "not-a-real-token") || strings.Contains(sessions[0].URL, "sesame") {
		t.Errorf("secrets are not masked: %q, %s", got, sessions[0].URL)
	}

	_, messages, sessions = runRecord(t, []string{"-local", "-unmask-all"},
		"expect", "NO_PROXY=", "expect", "no_proxy=", "get", server.URL)
	if len(sessions) != 1 || sessions[0].RequestHeader.Get("Authorization") != "Bearer not-a-real-token" {
		t.Errorf("with -unmask-all: %+v", sessions)
	}
	if !strings.Contains(messages, "not masked") {
		t.Errorf("messages = %q", messages)
	}
}

// The command ends while a body is still on its way. What has arrived until
// then must be in the HAR.
func TestRecordKeepsWhatEndsWithTheCommand(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: one\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer server.Close()
	code, _, sessions := runRecord(t, nil, "leave", server.URL)
	if code != 0 || len(sessions) != 1 || string(sessions[0].ResponseBody) != "data: one\n\n" {
		t.Errorf("code %d, sessions %+v", code, sessions)
	}
}

func TestRecordSaysWhatIsMissing(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(make([]byte, 200<<10))
	}))
	defer server.Close()
	_, messages, sessions := runRecord(t, []string{"-max-memory", "300KB"}, "get", server.URL, "get", server.URL, "get", server.URL)
	if len(sessions) != 1 || !strings.Contains(messages, "missing: the oldest 2 requests.") {
		t.Errorf("%d sessions, messages = %q", len(sessions), messages)
	}
}

func TestRecordProblems(t *testing.T) {
	t.Setenv(recordedVariable, "1")
	folder := t.TempDir()
	marker := filepath.Join(folder, "it-ran")
	text := filepath.Join(folder, "text.exe") // .exe, or Windows would not even try
	if err := os.WriteFile(text, []byte("not a program"), 0o700); err != nil {
		t.Fatal(err)
	}
	har := filepath.Join(folder, "out.har")
	tests := []struct {
		name string
		args []string
		want int
	}{
		{"no command", []string{"-har", har}, exitOurs},
		{"unknown flag", []string{"-nothing", "--", os.Args[0]}, exitOurs},
		{"bad size", []string{"-max-memory", "lots", "--", os.Args[0], "arguments", marker}, exitOurs},
		{"no folder for the HAR", []string{"-har", filepath.Join(folder, "none", "out.har"), "--", os.Args[0], "arguments", marker}, exitOurs},
		{"the HAR is a folder", []string{"-har", folder, "--", os.Args[0], "arguments", marker}, exitOurs},
		{"command not found", []string{"-har", har, "--", "trafficmcp-no-such-command"}, exitNotFound},
		{"path not found", []string{"-har", har, "--", filepath.Join(folder, "none.exe")}, exitNotFound},
		{"not a program", []string{"-har", har, "--", text}, exitNotRun},
	}
	for _, tt := range tests {
		if got := record(t.Context(), tt.args); got != tt.want {
			t.Errorf("%s: exit code %d, want %d", tt.name, got, tt.want)
		}
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("the command ran although its HAR could not be saved")
	}

	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if got := record(ended, []string{"-har", har, "--", os.Args[0], "arguments", marker}); got != exitOurs {
		t.Errorf("interrupted early: exit code %d, want %d", got, exitOurs)
	}
}

// If the file cannot get its name at the end, the requests must not be lost.
func TestRecordKeepsWhatItCannotRename(t *testing.T) {
	t.Setenv(recordedVariable, "1")
	file := filepath.Join(t.TempDir(), "out.har")
	options, err := parseRecord([]string{"-har", file, "--", os.Args[0], "folder", file})
	if err != nil {
		t.Fatal(err)
	}
	code, err := options.run(t.Context(), io.Discard)
	kept, _ := filepath.Glob(filepath.Join(filepath.Dir(file), ".trafficmcp-*.har"))
	if code != exitOurs || err == nil || len(kept) != 1 || !strings.Contains(err.Error(), kept[0]) {
		t.Fatalf("exit code %d, error %v, files %q", code, err, kept)
	}
	if data, err := os.ReadFile(kept[0]); err != nil || !strings.Contains(string(data), `"entries"`) {
		t.Errorf("the file has %q, %v", data, err)
	}
}

// The command gets our proxy, so the login of the upstream proxy is not for it.
func TestRecordHidesUpstreamPassword(t *testing.T) {
	for _, name := range []string{upstreamVariable, "TrafficMCP_Upstream"} { // the same one on Windows
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, "http://ada:"+upstreamPassword+"@127.0.0.1:1")
			if code, _, _ := runRecord(t, nil, "expect", name+"="); code != 0 {
				t.Errorf("the command can read %s", name)
			}
		})
	}
}

func TestRecordPassesArgumentsOn(t *testing.T) {
	out := filepath.Join(t.TempDir(), "arguments.txt")
	want := []string{"two words", "", `a "quote"`, `C:\dir with space\`, "-har", "%PATH%", "a&b"}
	runRecord(t, nil, append([]string{"arguments", out}, want...)...)
	got, err := os.ReadFile(out)
	if err != nil || string(got) != strings.Join(want, "\n") {
		t.Errorf("the command got %q, %v; want %q", got, err, want)
	}
}
