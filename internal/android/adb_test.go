package android

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type command struct {
	args   string
	stdout string
	stderr string
}

// script fails on any extra, missing or out-of-order command.
type script struct {
	t      *testing.T
	serial string
	steps  []command
	seen   []string
	check  func(string)
}

func (s *script) Run(_ context.Context, serial string, args ...string) (string, string, error) {
	s.t.Helper()
	call := strings.Join(args, " ")
	if serial != s.serial || len(s.steps) == 0 || s.steps[0].args != call {
		s.t.Fatalf("unexpected command for %q: %s (remaining script: %v)", serial, call, s.steps)
	}
	step := s.steps[0]
	s.steps = s.steps[1:]
	s.seen = append(s.seen, call)
	if s.check != nil {
		s.check(call)
	}
	if step.stderr != "" {
		return step.stdout, step.stderr, errors.New("adb failed")
	}
	return step.stdout, "", nil
}

func (s *script) done() {
	s.t.Helper()
	if len(s.steps) != 0 {
		s.t.Fatalf("commands still expected: %v", s.steps)
	}
}

func TestSelectDevice(t *testing.T) {
	for _, tt := range []struct {
		name, devices, serial, want, problem string
	}{
		{name: "one ready", devices: "USB\tdevice product:phone\r\nB offline\r\n", want: "USB"},
		{name: "specified", devices: "A device\n192.0.2.1:123 device\n", serial: "192.0.2.1:123", want: "192.0.2.1:123"},
		{name: "several", devices: "A device\nB device\nC offline\n", problem: "A, B. Choose one with -serial"},
		{name: "unauthorized", devices: "A unauthorized\nB device\n", serial: "A", problem: "accept its debugging prompt"},
		{name: "offline", devices: "A offline\n", problem: "offline (wait for Android"},
		{name: "no devices", problem: "no Android device is connected"},
		{name: "missing serial", devices: "A device\n", serial: "B", problem: "B is not connected"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			adb := script{t: t, steps: []command{{"devices -l", "List of devices attached\n" + tt.devices, ""}}}
			got, err := SelectDevice(t.Context(), &adb, tt.serial)
			if got != tt.want || (tt.problem == "" && err != nil) ||
				(tt.problem != "" && (err == nil || !strings.Contains(err.Error(), tt.problem))) {
				t.Errorf("SelectDevice = %q, %v, want %q and %q", got, err, tt.want, tt.problem)
			}
			adb.done()
		})
	}
}

func TestIsEmulator(t *testing.T) {
	for _, tt := range []struct {
		serial, qemu string
		want         bool
	}{
		{"emulator-5554", "", true}, {"localhost:5554", "1\r\n", true}, {"USB", "0\n", false}, {"emulator-phone", "0\n", false},
	} {
		adb := script{t: t, serial: tt.serial}
		if tt.qemu != "" {
			adb.steps = []command{{"shell getprop ro.kernel.qemu", tt.qemu, ""}}
		}
		if got := IsEmulator(t.Context(), &adb, tt.serial); got != tt.want {
			t.Errorf("IsEmulator(%q) = %t", tt.serial, got)
		}
		adb.done()
	}
}

func TestFindADB(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("ANDROID_HOME", "")
	t.Setenv("ANDROID_SDK_ROOT", "")
	t.Chdir(dir) // Windows can also search the working directory
	if _, err := FindADB(""); err == nil || !strings.Contains(err.Error(), installADB) {
		t.Fatalf("missing adb: %v", err)
	}
	name := "adb"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	makeADB := func(folder string) Executable {
		t.Helper()
		if err := os.MkdirAll(folder, 0o700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(folder, name)
		if err := os.WriteFile(path, nil, 0o700); err != nil {
			t.Fatal(err)
		}
		return Executable(path)
	}
	pathADB := makeADB(filepath.Join(dir, "bin"))
	t.Setenv("PATH", filepath.Dir(string(pathADB)))
	sdk := filepath.Join(dir, "sdk")
	sdkADB := makeADB(filepath.Join(sdk, "platform-tools"))
	t.Setenv("ANDROID_SDK_ROOT", sdk)
	home := filepath.Join(dir, "home")
	homeADB := makeADB(filepath.Join(home, "platform-tools"))
	t.Setenv("ANDROID_HOME", home)
	for _, tt := range []struct {
		override string
		want     Executable
	}{{string(pathADB), pathADB}, {"", homeADB}} {
		if got, err := FindADB(tt.override); err != nil || got != tt.want {
			t.Errorf("FindADB(%q) = %q, %v, want %q", tt.override, got, err, tt.want)
		}
	}
	t.Setenv("ANDROID_HOME", "")
	if got, err := FindADB(""); err != nil || got != sdkADB {
		t.Errorf("FindADB from SDK root = %q, %v", got, err)
	}
	t.Setenv("ANDROID_SDK_ROOT", "")
	if got, err := FindADB(""); err != nil || got != pathADB {
		t.Errorf("FindADB from PATH = %q, %v", got, err)
	}
}
