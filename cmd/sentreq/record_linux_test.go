package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// openTerminal returns the two ends of a new terminal: what we write to screen
// is what a user would type, and programs run in the other end.
func openTerminal(t *testing.T) (screen, inside *os.File) {
	t.Helper()
	screen, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Skip("cannot make a terminal here:", err)
	}
	t.Cleanup(func() { screen.Close() })
	number, err := unix.IoctlGetInt(int(screen.Fd()), unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.IoctlSetPointerInt(int(screen.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	inside, err = os.OpenFile(fmt.Sprintf("/dev/pts/%d", number), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { inside.Close() })
	return screen, inside
}

// The command has to get every interrupt once: from us if it was sent to us
// alone, and else from the terminal.
func TestRecordInterruptInTerminal(t *testing.T) {
	const command = `n=0; trap 'n=$((n+1))' INT; : > "$0"; i=0; while [ $i -lt 20 ]; do sleep 0.05; i=$((i+1)); done; exit $n`
	tests := []struct {
		name, shell string
		typed       string
	}{
		// "set -m" gives each command after "&" a process group of its own.
		{"kill -INT in the background", `set -m; "$@" & p=$!; while [ ! -e "$READY" ]; do sleep 0.02; done; kill -INT $p; wait $p`, ""},
		{"Ctrl-C", `exec "$@"`, "\x03"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			screen, inside := openTerminal(t)
			ready := filepath.Join(t.TempDir(), "ready")
			t.Setenv(recordedVariable, "1")
			t.Setenv("READY", ready)
			shell := exec.Command("sh", "-c", tt.shell, "sh",
				os.Args[0], "record", "-har", ready+".har", "--", "sh", "-c", command, ready)
			shell.Stdin, shell.Stdout, shell.Stderr = inside, inside, inside
			shell.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
			if err := shell.Start(); err != nil {
				t.Fatal(err)
			}
			for start := time.Now(); tt.typed != ""; time.Sleep(10 * time.Millisecond) {
				if _, err := os.Stat(ready); err == nil {
					screen.WriteString(tt.typed)
					break
				}
				if time.Since(start) > 20*time.Second {
					shell.Process.Kill()
					t.Fatal("the command never started")
				}
			}
			shell.Wait()
			if got := shell.ProcessState.ExitCode(); got != 1 {
				t.Errorf("the command got %d interrupts, want 1", got)
			}
		})
	}
}
