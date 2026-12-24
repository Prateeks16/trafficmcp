//go:build !windows

package main

import (
	"os"
	"os/exec"

	"golang.org/x/sys/unix"
)

func newCommand(program string, args []string) (*exec.Cmd, error) {
	return exec.Command(program, args...), nil
}

// passOn sends a signal to the command. Ctrl-C has already reached it, because
// the terminal sends that to every program in the foreground. Some programs, such
// as npm, take a second one for "stop at once".
func passOn(command *os.Process, s os.Signal) {
	if s == os.Interrupt && inForeground() {
		return
	}
	command.Signal(s)
}

// inForeground reports whether Ctrl-C in our terminal is for us. It is not if
// there is no terminal, or if we run in the background, as after "&" in a shell
// or under "timeout". An interrupt then came from another program, such as kill,
// and only to us.
func inForeground() bool {
	terminal, err := os.Open("/dev/tty")
	if err != nil {
		return false
	}
	defer terminal.Close()
	group, err := unix.IoctlGetInt(int(terminal.Fd()), unix.TIOCGPGRP)
	return err == nil && group == unix.Getpgrp()
}
