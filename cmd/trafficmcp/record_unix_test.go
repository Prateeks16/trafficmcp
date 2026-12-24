//go:build !windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func killMyself() {
	syscall.Kill(os.Getpid(), syscall.SIGKILL)
	select {}
}

func TestRecordCommandKilled(t *testing.T) {
	if code, _, _ := runRecord(t, nil, "kill", ""); code != 128+9 {
		t.Errorf("exit code = %d, want 137", code)
	}
}

// A signal for record goes on to the command, and the HAR is still saved.
func TestRecordPassesSignalsOn(t *testing.T) {
	folder := t.TempDir()
	ready, har := filepath.Join(folder, "ready"), filepath.Join(folder, "out.har")
	t.Setenv(recordedVariable, "1")
	command := exec.Command(os.Args[0], "record", "-har", har, "--", "sh", "-c",
		`trap 'echo stopping; exit 7' TERM; : > "$0"; while :; do sleep 0.05; done`, ready)
	var out strings.Builder
	command.Stdout, command.Stderr = &out, &out
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	for start := time.Now(); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Since(start) > 20*time.Second {
			command.Process.Kill()
			t.Fatalf("the command never started: %s", out.String())
		}
	}
	command.Process.Signal(syscall.SIGTERM)
	command.Wait()
	if code := command.ProcessState.ExitCode(); code != 7 || !strings.Contains(out.String(), "stopping") {
		t.Errorf("exit code %d, output %q", code, out.String())
	}
	if _, err := os.Stat(har); err != nil {
		t.Error(err)
	}
}
