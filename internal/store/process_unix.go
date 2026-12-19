//go:build unix

package store

import (
	"errors"
	"syscall"
)

func processGone(pid int) bool {
	return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}
