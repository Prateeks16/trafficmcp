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
// restore the proxy settings. The watchdog then does it instead.
//
// It notices the end through a pipe. The parent keeps one end of the pipe open
// and never writes to it. However a process ends, the system closes its files,
// and the watchdog then reads the end of the pipe. Waiting for a process ID
// would need different code for each system, and an ID can be given to a new
// process at any time.

// StartWatchdog starts the watchdog for this process. The parent has to keep
// the returned pipe, and close it after it has restored the settings itself.
func StartWatchdog(stateFile string) (io.Closer, error) {
	return startWatchdog(stateFile)
}

// StartPhoneWatchdog uses the same watcher for an Android device.
func StartPhoneWatchdog(stateFile, adb, serial string) (io.Closer, error) {
	return startWatchdog(stateFile, "-adb", adb, "-serial", serial)
}

func startWatchdog(stateFile string, args ...string) (io.Closer, error) {
	program, err := os.Executable()
	if err != nil {
		return nil, err
	}
	// Windows can refuse the first way, see detached.
	for _, attributes := range detached() {
		command := exec.Command(program, append([]string{"watchdog", "-pid", strconv.Itoa(os.Getpid()), "-state", stateFile}, args...)...)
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
	return WatchRestore(parent, func() (string, error) { return p.Restore(parentID) })
}

// WatchRestore waits for the parent's pipe to close, then runs the restore.
func WatchRestore(parent io.Reader, restore func() (string, error)) (string, error) {
	// An error also means that the parent is gone.
	_, _ = io.Copy(io.Discard, parent)
	return restore()
}
