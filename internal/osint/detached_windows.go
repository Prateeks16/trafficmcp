package osint

import (
	"syscall"

	"golang.org/x/sys/windows"
)

// detached returns ways to start a process that outlives us, best one first.
//
// Without a console of its own, it does not end when the user closes the
// window. Some terminals and agents also put everything that they start into a
// "job", to end all of it at once. The first way leaves the job. Where the job
// does not allow that, the process cannot be started at all, so there is a
// second way.
func detached() []*syscall.SysProcAttr {
	const flags = windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP
	return []*syscall.SysProcAttr{
		{CreationFlags: flags | windows.CREATE_BREAKAWAY_FROM_JOB},
		{CreationFlags: flags},
	}
}
