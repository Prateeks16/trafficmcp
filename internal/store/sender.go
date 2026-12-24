package store

import "time"

// Process is what sent a request to the proxy: a program on this machine, or one
// of the names below. The zero value means that it is not known.
type Process struct {
	Name string // of its file, such as node.exe
	PID  int    // 0 for the names below, and mostly for imported exchanges
}

// These names stand for what is behind a request when it is no program of this
// machine. A connection says only which program passes it on.
const (
	ProcessReplay   = "replay"   // an agent has sent it, see Replay
	ProcessComposer = "composer" // the user has sent it from the web UI
	ProcessPhone    = "phone"    // it came from an Android device, through adb
)

// Sender knows which Process sent a request, or will know it in a moment.
type Sender struct {
	found   chan struct{} // closed when process is there
	process Process
}

// FindSender calls find in the background. That must not take long.
func FindSender(find func() Process) *Sender {
	s := &Sender{found: make(chan struct{})}
	go func() {
		defer close(s.found)
		s.process = find()
	}()
	return s
}

// KnownSender is for a Process that is there already.
func KnownSender(process Process) *Sender {
	s := &Sender{found: make(chan struct{}), process: process}
	close(s.found)
	return s
}

// Process returns what sent the request.
func (s *Sender) Process() Process {
	if s == nil {
		return Process{}
	}
	<-s.found
	return s.process
}

// WaitFor waits until the process is known, but not longer than limit.
func (s *Sender) WaitFor(limit time.Duration) {
	if s == nil {
		return
	}
	select {
	case <-s.found:
	case <-time.After(limit):
	}
}
