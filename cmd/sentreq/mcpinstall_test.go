package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// newFakeSetup has an empty home folder, and no agents. Each command that runs
// is noted in calls, and answered by answer.
func newFakeSetup(t *testing.T, programs ...string) (s *agentSetup, out *bytes.Buffer, calls *[]string, answer map[string]string) {
	t.Helper()
	out, calls, answer = &bytes.Buffer{}, &[]string{}, map[string]string{}
	home := t.TempDir()
	s = &agentSetup{
		command: []string{"/opt/my tools/sentreq"}, home: home, codexHome: home, copilotHome: filepath.Join(home, ".copilot"), out: out,
		lookPath: func(name string) (string, error) {
			if slices.Contains(programs, name) {
				return name, nil
			}
			return "", exec.ErrNotFound
		},
		run: func(path string, args ...string) (string, error) {
			call := path + " " + strings.Join(args, " ")
			*calls = append(*calls, call)
			for part, output := range answer {
				if strings.Contains(call, part) {
					return output, errors.New("exit status 1")
				}
			}
			return "", nil
		},
	}
	return s, out, calls, answer
}

func TestInstallClaude(t *testing.T) {
	s, out, calls, answer := newFakeSetup(t, "claude")
	if err := s.setUp("install", nil); err != nil {
		t.Fatal(err)
	}
	want := []string{"claude mcp add --scope user sentreq -- /opt/my tools/sentreq mcp"}
	if !slices.Equal(*calls, want) {
		t.Errorf("calls = %q, want %q", *calls, want)
	}
	if !strings.Contains(out.String(), "Claude Code: added.") || !strings.Contains(out.String(), "Restart") {
		t.Errorf("output = %q", out)
	}

	out.Reset()
	answer["mcp add"] = "MCP server sentreq already exists in user config"
	if err := s.setUp("install", nil); err != nil || !strings.Contains(out.String(), "nothing changed") || strings.Contains(out.String(), "Restart") {
		t.Errorf("again: %v, %q", err, out)
	}

	answer["mcp add"] = "the disk is full"
	if err := s.setUp("install", nil); err == nil || !strings.Contains(err.Error(), "the disk is full") {
		t.Errorf("error = %v, want the text of the command", err)
	}
}

func TestInstallCodex(t *testing.T) {
	s, out, calls, answer := newFakeSetup(t, "codex")
	answer["mcp get"] = "Error: No MCP server named 'sentreq' found."
	config := filepath.Join(s.codexHome, "config.toml")
	// What "codex mcp add" leaves behind.
	before := "# mine\r\n[mcp_servers.sentreq]\r\ncommand = 'x'\r\n[mcp_servers.other]\r\n"
	write(t, config, before)
	if err := s.setUp("install", nil); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 2 || (*calls)[1] != "codex mcp add sentreq -- /opt/my tools/sentreq mcp" {
		t.Errorf("calls = %q", *calls)
	}
	want := "# mine\r\n[mcp_servers.sentreq]\r\ntool_timeout_sec = 130\ncommand = 'x'\r\n[mcp_servers.other]\r\n"
	if got := read(t, config); got != want {
		t.Errorf("config = %q, want %q", got, want)
	}

	// An entry that is there stays, as "codex mcp add" would replace it.
	delete(answer, "mcp get")
	*calls = nil
	out.Reset()
	if err := s.setUp("install", nil); err != nil || len(*calls) != 1 || !strings.Contains(out.String(), "nothing changed") {
		t.Errorf("again: %v, calls %q, output %q", err, *calls, out)
	}

	// A Codex that cannot say whether there is one gets no new entry either.
	answer["mcp get"] = "config.toml is broken"
	*calls = nil
	if err := s.setUp("install", nil); err == nil || !strings.Contains(err.Error(), "is broken") || len(*calls) != 1 {
		t.Errorf("broken: %v, calls %q", err, *calls)
	}
}

func TestInstallCursor(t *testing.T) {
	s, _, _, _ := newFakeSetup(t)
	s.command = []string{`C:\my tools\sentreq.exe`}
	path := filepath.Join(s.home, ".cursor", "mcp.json")
	if err := s.setUp("install", []string{"cursor"}); err == nil {
		t.Error("no error without the folder of Cursor")
	}
	os.Mkdir(filepath.Dir(path), 0o755)

	for _, before := range []string{"", "{}", `{"mcpServers":{}}`} {
		write(t, path, before)
		if err := s.setUp("install", nil); err != nil {
			t.Fatal(err)
		}
		var got struct{ McpServers map[string]mcpEntry }
		if err := json.Unmarshal([]byte(read(t, path)), &got); err != nil {
			t.Fatal(err)
		}
		if entry := got.McpServers["sentreq"]; entry.Command != s.command[0] || !slices.Equal(entry.Args, []string{"mcp"}) {
			t.Errorf("from %q: %+v", before, got)
		}
	}

	// All the rest stays: order, numbers and characters. So installing and
	// uninstalling gives the same file again.
	before := `{
  "z\u0026<": 1.0,
  "mcpServers": {
    "web": {
      "url": "https://example.com/?a=1&b=<2>"
    },
    "a": {}
  },
  "b": [
    12345678901234567890
  ]
}
`
	write(t, path, before)
	if err := s.setUp("install", nil); err != nil {
		t.Fatal(err)
	}
	added := read(t, path)
	if !strings.Contains(added, `"sentreq"`) || !strings.Contains(added, "a=1&b=<2>") {
		t.Errorf("after install:\n%s", added)
	}
	if err := s.setUp("install", nil); err != nil || read(t, path) != added {
		t.Errorf("the second install changed the file (%v)", err)
	}
	for range 2 { // the second one has nothing to do
		if err := s.setUp("uninstall", nil); err != nil || read(t, path) != before {
			t.Errorf("after uninstall (%v):\n%s", err, read(t, path))
		}
	}

	for _, broken := range []string{"{ // a comment\n}", "[]", `{"mcpServers": []}`, `{"mcpServers": null}`, "{} {}", `{"mcpServers": {}, "mcpServers": {}}`} {
		write(t, path, broken)
		err := s.setUp("install", nil)
		if err == nil || !strings.Contains(err.Error(), `"command"`) || read(t, path) != broken {
			t.Errorf("%q: %v, want the entry to add by hand, and the file as it was", broken, err)
		}
	}
}

func TestInstallCopilot(t *testing.T) {
	s, out, _, _ := newFakeSetup(t)
	path := filepath.Join(s.home, ".copilot", "mcp-config.json")
	if err := s.setUp("install", []string{"vscode"}); err == nil {
		t.Error("no error without the folder of Copilot")
	}
	os.Mkdir(filepath.Dir(path), 0o755)
	if err := s.setUp("install", nil); err != nil || !strings.Contains(out.String(), "VS Code (GitHub Copilot): added.") {
		t.Fatalf("%v, %q", err, out)
	}
	want := `{
  "mcpServers": {
    "sentreq": {
      "type": "stdio",
      "command": "/opt/my tools/sentreq",
      "args": [
        "mcp"
      ],
      "tools": [
        "*"
      ]
    }
  }
}
`
	if got := read(t, path); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if err := s.setUp("uninstall", []string{"vscode"}); err != nil || strings.Contains(read(t, path), "sentreq") {
		t.Errorf("after uninstall (%v):\n%s", err, read(t, path))
	}
}

func TestCursorLinkStays(t *testing.T) {
	s, _, _, _ := newFakeSetup(t)
	real := filepath.Join(s.home, "dotfiles.json")
	write(t, real, "{}")
	os.Mkdir(filepath.Join(s.home, ".cursor"), 0o755)
	link := filepath.Join(s.home, ".cursor", "mcp.json")
	if err := os.Symlink(real, link); err != nil {
		t.Skip("cannot make links here:", err)
	}
	if err := s.setUp("install", nil); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 || !strings.Contains(read(t, real), "sentreq") {
		t.Errorf("the link was replaced, or its file not changed (%v)", err)
	}
}

func TestCursorBrokenLink(t *testing.T) {
	s, _, _, _ := newFakeSetup(t)
	os.Mkdir(filepath.Join(s.home, ".cursor"), 0o755)
	link := filepath.Join(s.home, ".cursor", "mcp.json")
	if err := os.Symlink(filepath.Join(s.home, "missing.json"), link); err != nil {
		t.Skip("cannot make links here:", err)
	}
	err := s.setUp("install", nil)
	if info, statErr := os.Lstat(link); err == nil || statErr != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("%v, want an error and the link as it was", err)
	}
}

// A program that the command leaves behind must not hold us up.
func TestRunAgentReturns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs sh")
	}
	start := time.Now()
	output, err := runAgent(t.Context(), t.TempDir(), "/bin/sh", "-c", "echo done; sleep 30 & exit 0")
	if took := time.Since(start); took > 15*time.Second || output != "done\n" || err != nil {
		t.Errorf("%q, %v after %v", output, err, took)
	}
}

func TestInstallDryRun(t *testing.T) {
	s, out, calls, answer := newFakeSetup(t, "claude", "codex")
	answer["mcp get"] = "No MCP server named"
	s.dryRun = true
	path := filepath.Join(s.home, ".cursor", "mcp.json")
	os.Mkdir(filepath.Dir(path), 0o755)
	if err := s.setUp("install", nil); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(*calls, []string{"codex mcp get sentreq"}) {
		t.Errorf("calls = %q, want only the question to Codex", *calls)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Error("the file of Cursor was written")
	}
	if strings.Count(out.String(), "Would ") != 4 || strings.Contains(out.String(), "added") {
		t.Errorf("output = %q", out)
	}
}

func TestSetUpChoosesAgents(t *testing.T) {
	s, out, calls, answer := newFakeSetup(t, "claude", "codex")
	answer["claude"] = "broken"
	if err := s.setUp("uninstall", nil); err == nil || len(*calls) != 3 {
		t.Errorf("%v, calls %q; want the error of Claude Code, and Codex done nevertheless", err, *calls)
	}
	*calls = nil
	if err := s.setUp("uninstall", []string{"codex"}); err != nil || len(*calls) != 2 {
		t.Errorf("only Codex: %v, calls %q", err, *calls)
	}
	*calls = nil
	for _, name := range []string{"emacs", "-dry-run"} {
		if err := s.setUp("install", []string{"codex", name}); err == nil || len(*calls) != 0 {
			t.Errorf("%s: %v, calls %q; want an error before anything happens", name, err, *calls)
		}
	}

	s, out, _, _ = newFakeSetup(t)
	if err := s.setUp("install", nil); err != nil || !strings.Contains(out.String(), `"mcpServers"`) {
		t.Errorf("no agent: %v, %q; want the entry to add by hand", err, out)
	}
	if err := s.setUp("install", []string{"claude"}); err == nil {
		t.Error("no error for a named agent that is not there")
	}
}

func TestStablePath(t *testing.T) {
	dir := t.TempDir()
	exe, same, other := filepath.Join(dir, "1.0"), filepath.Join(dir, "link"), filepath.Join(dir, "other")
	write(t, exe, "program")
	write(t, other, "program")
	if err := os.Link(exe, same); err != nil {
		t.Skip("cannot make links here:", err)
	}
	for _, test := range []struct{ found, want string }{{same, same}, {other, exe}, {"", exe}, {"sentreq", exe}} {
		got := stablePath(exe, func(string) (string, error) {
			if test.found == "" {
				return "", exec.ErrNotFound
			}
			return test.found, nil
		})
		if got != test.want {
			t.Errorf("PATH has %q: got %q, want %q", test.found, got, test.want)
		}
	}
}

// npm installs Claude Code and Codex as .cmd files on Windows, which get their
// arguments in another way than programs.
func TestInstallThroughCmdFile(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only Windows has .cmd files")
	}
	dir := filepath.Join(t.TempDir(), "my programs")
	os.Mkdir(dir, 0o755)
	write(t, filepath.Join(dir, "claude.cmd"), "@echo off\r\n:next\r\nif \"%~1\"==\"\" exit /b 0\r\necho [%~1]>>\"%~dp0args.txt\"\r\nshift /1\r\ngoto next\r\n")
	s, _, _, _ := newFakeSetup(t)
	s.command = []string{`C:\Program Files (x86)\a b\sentreq.exe`}
	t.Setenv("PATH", dir+";"+os.Getenv("PATH"))
	// Some terminals have this variable already, which would hide a problem. The
	// first line lets the test restore it.
	t.Setenv("NoDefaultCurrentDirectoryInExePath", "")
	os.Unsetenv("NoDefaultCurrentDirectoryInExePath")
	s.lookPath = findProgram
	s.run = func(path string, args ...string) (string, error) {
		return runAgent(t.Context(), s.home, path, args...)
	}
	// One with the same name in the current folder must not run instead.
	t.Chdir(t.TempDir())
	write(t, "claude.cmd", "@exit /b 1\r\n")
	if err := s.setUp("install", []string{"claude"}); err != nil {
		t.Fatal(err)
	}
	want := "[mcp]\r\n[add]\r\n[--scope]\r\n[user]\r\n[sentreq]\r\n[--]\r\n[" + s.command[0] + "]\r\n[mcp]\r\n"
	if got := read(t, filepath.Join(dir, "args.txt")); got != want {
		t.Errorf("the file got %q, want %q", got, want)
	}

	// cmd.exe would change these paths, or run a part of them.
	os.Remove(filepath.Join(dir, "args.txt"))
	for _, exe := range []string{`C:\R&D\sentreq.exe`, `C:\a^b\sentreq.exe`, `C:\%OS%\sentreq.exe`} {
		s.command = []string{exe}
		if err := s.setUp("install", []string{"claude"}); err == nil || !strings.Contains(err.Error(), `"command"`) {
			t.Errorf("%s: %v, want the entry to add by hand", exe, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "args.txt")); err == nil {
		t.Error("the file ran with a path that cmd.exe changes")
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

// npx keeps the program in a cache, so agents get the command instead.
func TestPackageCache(t *testing.T) {
	for path, want := range map[string]bool{
		"/home/me/.npm/_npx/1a2b/node_modules/@prateeks16/sentreq-linux-x64/bin/sentreq":       true,
		"/home/me/.cache/pnpm/dlx-123/node_modules/@prateeks16/sentreq-linux-x64/bin/sentreq":  true,
		"/tmp/bunx-1000-sentreq@latest/node_modules/@prateeks16/sentreq-linux-x64/bin/traffic": true,
		"/usr/lib/node_modules/sentreq/node_modules/@prateeks16/sentreq-linux-x64/bin/traffic": false,
		"/home/dlxfan/bin/sentreq": false,
	} {
		if got := fromPackageCache(path); got != want {
			t.Errorf("%s: %v, want %v", path, got, want)
		}
	}
	s := agentSetup{command: npxCommand("windows")}
	if got := s.entry(); got.Command != "cmd" || !slices.Equal(got.Args, []string{"/c", "npx", "-y", "sentreq", "mcp"}) {
		t.Errorf("entry = %+v", got)
	}
	if got := s.entry(); len(got.Args) != 5 || len(s.command) != 5 {
		t.Errorf("the entry changed the command: %q", s.command)
	}
	s.command = npxCommand("linux")
	if got, want := strings.Join(s.addArgs("mcp", "add"), " "), "mcp add sentreq -- npx -y sentreq mcp"; got != want {
		t.Errorf("arguments = %q, want %q", got, want)
	}
}
