package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func killMyself() {}

// npm on Windows is npm.cmd, a batch file that passes its arguments on to node.
// This does the same with a folder that has a space in its name, as in
// "C:\Program Files\nodejs\npm.cmd".
func TestRecordBatchFile(t *testing.T) {
	t.Setenv(recordedVariable, "1")
	folder := filepath.Join(t.TempDir(), "Program Files")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	batch, out := filepath.Join(folder, "tool.cmd"), filepath.Join(folder, "arguments.txt")
	script := "@echo off\r\n\"" + os.Args[0] + "\" arguments \"" + out + "\" %*\r\nexit /b 3\r\n"
	if err := os.WriteFile(batch, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	path := os.Getenv("PATH")
	t.Setenv("PATH", folder+";"+path)

	want := []string{"run", "two words", `C:\dir with space\`, `say "hi"`, "%PATH%", "100%", "a&b|c>d<e^f", "(x)", "!PATH!", "x=1,2;3", ""}
	args := slices.Concat([]string{"-har", filepath.Join(folder, "out.har"), "--", "tool"}, want)
	if code := record(t.Context(), args); code != 3 {
		t.Errorf("exit code = %d, want the 3 of the batch file", code)
	}
	got, err := os.ReadFile(out)
	if err != nil || string(got) != strings.Join(want, "\n") {
		t.Errorf("the program got\n%q, %v; want\n%q", got, err, want)
	}

	if code := record(t.Context(), []string{"--", "tool", "two\nlines"}); code != exitNotRun {
		t.Errorf("an argument with a line break: exit code %d, want %d", code, exitNotRun)
	}

	// Without the folder in PATH, so that nothing but this path leads there.
	t.Setenv("PATH", path)
	t.Chdir(filepath.Dir(folder))
	if err := os.Rename(folder, "sub"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("sub/tool.cmd", []byte("@exit /b 4\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := record(t.Context(), []string{"-har", "out.har", "--", "sub/tool.cmd", "x"}); code != 4 {
		t.Errorf("a path with a slash: exit code %d, want 4", code)
	}
}
