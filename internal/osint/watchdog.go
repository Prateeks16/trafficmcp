package osint

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
)

// The watchdog is a second trafficmcp process that does nothing but wait for
// the end of the first one, the parent. If the parent was killed, it could not
// put the system proxy back, and the user's browser would have no internet. The
// watchdog then does it instead.
//
// It notices the end through a pipe. The parent keeps one end of the pipe open
// and never writes to it. However a process ends, the system closes its files,
// and the watchdog then reads the end of the pipe. Waiting for a process ID
// would need different code for each system, and an ID can be given to a new
// process at any time.

// StartWatchdog starts the watchdog for this process. The parent has to keep
// the returned pipe, and close it after it has restored the settings itself.
func StartWatchdog(stateFile string) (io.Closer, error) {
	program, err := os.Executable()
	if err != nil {
		return nil, err
	}
	// Windows can refuse the first way, see detached.
	for _, attributes := range detached() {
		command := exec.Command(program, "watchdog", "-pid", strconv.Itoa(os.Getpid()), "-state", stateFile)
		command.Dir = filepath.Dir(stateFile) // do not block the folder that the user is in
		command.SysProcAttr = attributes
		pipe, pipeErr := command.StdinPipe()
		if pipeErr != nil {
			return nil, pipeErr
		}
		if err = command.Start(); err == nil {
			return pipe, command.Process.Release()
		}
		pipe.Close()
	}
	return nil, err
}

// Watch is the work of the watchdog. It returns what Restore returns.
func Watch(parent io.Reader, p *Switch, parentID int) (string, error) {
	// An error also means that the parent is gone.
	_, _ = io.Copy(io.Discard, parent)
	return p.Restore(parentID)
}
