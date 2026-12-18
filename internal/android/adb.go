// Package android connects an Android device to the local proxy through adb
// and saves the settings needed to undo the connection.
package android

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// ADB runs one command. An empty serial runs a command for the adb server.
type ADB interface {
	Run(ctx context.Context, serial string, args ...string) (stdout, stderr string, err error)
}

// Executable is an absolute path to adb. The watchdog uses the same executable
// as the parent, even when started from a different working directory.
type Executable string

const installADB = `Install Android SDK Platform-Tools from https://developer.android.com/tools/releases/platform-tools
or use one of these commands:
  Windows: winget install Google.PlatformTools
  macOS:   brew install android-platform-tools
  Linux:   sudo apt install android-tools-adb
Then add adb to PATH or pass -adb with its path.`

// FindADB checks an explicit path, then the SDK folders, then PATH.
func FindADB(override string) (Executable, error) {
	if override != "" {
		adb, err := findExecutable(override)
		if err == nil {
			return adb, nil
		}
		return "", fmt.Errorf("-adb %q: %w\n%s", override, err, installADB)
	}
	name := "adb"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	for _, variable := range []string{"ANDROID_HOME", "ANDROID_SDK_ROOT"} {
		if dir := os.Getenv(variable); dir != "" {
			if adb, err := findExecutable(filepath.Join(dir, "platform-tools", name)); err == nil {
				return adb, nil
			}
		}
	}
	if adb, err := findExecutable(name); err == nil {
		return adb, nil
	}
	return "", fmt.Errorf("adb was not found\n%s", installADB)
}

func findExecutable(name string) (Executable, error) {
	path, err := exec.LookPath(name)
	if err != nil {
		return "", err
	}
	path, err = filepath.Abs(path)
	return Executable(path), err
}

func (adb Executable) Run(ctx context.Context, serial string, args ...string) (string, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if serial != "" {
		args = append([]string{"-s", serial}, args...)
	}
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, string(adb), args...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.WaitDelay = time.Second // a new adb server can inherit the output pipes
	err := cmd.Run()
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	return stdout.String(), stderr.String(), err
}

func run(ctx context.Context, adb ADB, serial string, args ...string) (string, error) {
	stdout, stderr, err := adb.Run(ctx, serial, args...)
	if err != nil {
		detail := strings.TrimSpace(stderr + "\n" + stdout)
		if detail != "" {
			err = fmt.Errorf("%w: %s", err, detail)
		}
		return "", fmt.Errorf("adb %s: %w", strings.Join(args, " "), err)
	}
	return stdout, nil
}
