package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Prateeks16/trafficmcp/internal/api"
	"github.com/Prateeks16/trafficmcp/internal/archive"
	"github.com/Prateeks16/trafficmcp/internal/saz"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// A file goes out in one format, comes in, and goes out in the other one.
func TestArchiveCommands(t *testing.T) {
	st := store.New(store.DefaultMaxBodyBytes)
	st.Add(store.Session{Method: "GET", URL: "https://a.test/?token=hunter2", Status: 200, ResponseBody: []byte("hello"), ResponseSize: 5})
	server := httptest.NewServer(api.NewServer(api.Options{Store: st, MCP: http.NotFoundHandler()}).Handler)
	defer server.Close()
	address := strings.TrimPrefix(server.URL, "http://")
	folder := t.TempDir()
	har, saz := filepath.Join(folder, "a.har"), filepath.Join(folder, "b.SAZ")

	for _, step := range []struct {
		format archive.Format
		args   []string
	}{
		{archive.SAZ, []string{"export", "-api", address, "-unmask", "-o", saz}},
		{archive.HAR, []string{"import", "-api", address, saz}}, // goes by the name of the file
		{archive.SAZ, []string{"export", "-api", address, "-unmask", "-o", har}},
		{archive.HAR, []string{"import", "-api", address, har}},
	} {
		if err := archiveCommand(t.Context(), step.format, step.args); err != nil {
			t.Fatalf("%s %q: %v", step.format.Name, step.args, err)
		}
	}
	if data, _ := os.ReadFile(saz); !strings.HasPrefix(string(data), "PK") {
		t.Errorf("the SAZ starts with %.20q", data)
	}
	if data, _ := os.ReadFile(har); !strings.HasPrefix(string(data), "{") {
		t.Errorf("the HAR starts with %.20q", data)
	}
	sessions := st.Since(0)
	if len(sessions) != 4 { // the second file has two
		t.Fatalf("%d sessions", len(sessions))
	}
	for _, s := range sessions {
		if s.URL != "https://a.test/?token=hunter2" || string(s.ResponseBody) != "hello" {
			t.Errorf("%d: %s %q", s.ID, s.URL, s.ResponseBody)
		}
	}
	if err := archiveCommand(t.Context(), archive.SAZ, []string{"nonsense"}); err == nil {
		t.Error("an unknown command worked")
	}
}

func TestRecordSAZ(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("hi")) }))
	defer origin.Close()
	t.Setenv(recordedVariable, "1") // else the command would run all tests again
	path := filepath.Join(t.TempDir(), "out.saz")
	if code := record(t.Context(), []string{"-local", "-har", path, "--", os.Args[0], "get", origin.URL}); code != 0 {
		t.Fatalf("exit code %d", code)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	info, _ := file.Stat()
	var got []store.Session
	if _, err := saz.Read(file, info.Size(), func(s store.Session) { got = append(got, s) }); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].URL != origin.URL+"/" || string(got[0].ResponseBody) != "hi" {
		t.Errorf("got %+v", got)
	}
}

// The password is in the environment, and must not get into the address.
func TestImportSendsPassword(t *testing.T) {
	var got, address string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, address = r.Header.Get(archive.PasswordHeader), r.URL.String()
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte("{}"))
	}))
	defer server.Close()
	file := filepath.Join(t.TempDir(), "a.saz")
	if err := os.WriteFile(file, []byte("PK"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(sazPasswordVariable, "pässword")
	if err := archiveCommand(t.Context(), archive.SAZ, []string{"import", "-api", strings.TrimPrefix(server.URL, "http://"), file}); err != nil {
		t.Fatal(err)
	}
	if got != "cMOkc3N3b3Jk" || address != "/api/saz" {
		t.Errorf("got %q at %s", got, address)
	}
}
