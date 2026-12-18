//go:build unix

package osint

import "syscall"

// detached returns the way to start a process that outlives us. In a session of
// its own, it gets neither the Ctrl-C of the terminal nor the signal that is
// sent when the terminal closes.
func detached() []*syscall.SysProcAttr {
	return []*syscall.SysProcAttr{{Setsid: true}}
}
