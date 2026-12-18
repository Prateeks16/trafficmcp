package osint

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"reflect"
	"runtime"
	"testing"
	"time"
)

// The tests of the watchdog need processes to kill. For that, this test program
// starts itself again, and then does something else instead of testing.
const (
	roleVariable = "TRAFFICMCP_TEST_ROLE" // "parent" in the process to kill
	fakeVariable = "TRAFFICMCP_TEST_FAKE" // path of the fake system; empty means the real one
	fileVariable = "TRAFFICMCP_TEST_FILE" // path of the state file
)

func TestMain(m *testing.M) {
	switch {
	case len(os.Args) == 6 && os.Args[1] == "watchdog": // started by StartWatchdog
		if _, err := Watch(os.Stdin, testSwitch(os.Args[5]), atoi(os.Args[3])); err != nil {
			os.Exit(1)
		}
	case os.Getenv(roleVariable) == "parent":
		parent()
	default:
		os.Exit(m.Run())
	}
}

func atoi(text string) (number int) {
	fmt.Sscan(text, &number)
	return number
}

func testSwitch(file string) *Switch {
	if path := os.Getenv(fakeVariable); path != "" {
		return &Switch{System: fakeProxy{path: path, writes: new(int)}, File: file}
	}
	if os.Getenv("TRAFFICMCP_SYSTEM_TESTS") != "1" {
		panic("no fake system, and no permission to use the real one")
	}
	system, err := SystemProxy()
	if err != nil {
		panic(err)
	}
	return &Switch{System: system, File: file}
}

// parent does what "trafficmcp start -system-proxy" does, and waits for its end.
func parent() {
	file := os.Getenv(fileVariable)
	pipe, err := StartWatchdog(file)
	if err == nil {
		err = testSwitch(file).On(address, os.Getpid())
	}
	if err != nil {
		fmt.Println("error:", err)
		return
	}
	runtime.GC() // must not close the pipe
	fmt.Println("ready")
	time.Sleep(time.Minute)
	pipe.Close()
}

// startParent returns a running parent that has set the system proxy.
func startParent(t *testing.T, fake, file string) *exec.Cmd {
	t.Helper()
	command := exec.Command(os.Args[0])
	command.Env = append(os.Environ(), roleVariable+"=parent", fakeVariable+"="+fake, fileVariable+"="+file)
	out, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { command.Process.Kill(); command.Wait() })
	line, _ := bufio.NewReader(out).ReadString('\n')
	if line != "ready\n" {
		t.Fatalf("the parent says %q", line)
	}
	return command
}

// waitUntilGone waits until the watchdog has deleted the state file.
func waitUntilGone(t *testing.T, file string) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(file); os.IsNotExist(err) {
			return
		}
	}
	t.Fatal("the state file is still there after 10 seconds")
}

// The promise to the user: kill the process, and the old settings come back.
func TestWatchdogAfterKill(t *testing.T) {
	p, fake := newFake(t)
	command := startParent(t, fake.path, p.File)

	time.Sleep(300 * time.Millisecond) // the watchdog must not be too early
	for name, settings := range read(t, fake) {
		if !fake.Uses(settings, address) {
			t.Errorf("%s no longer uses our proxy, although the parent is alive", name)
		}
	}
	if err := command.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	waitUntilGone(t, p.File)
	if got := read(t, fake); !reflect.DeepEqual(got, before()) {
		t.Errorf("settings = %v, want the old ones", got)
	}
}

func TestWatch(t *testing.T) {
	const parentID = 100
	tests := []struct {
		name    string
		prepare func(t *testing.T, p *Switch) // what happens before the parent ends
		want    string
		wantOld bool // the old settings are back
	}{
		{"parent was killed", func(t *testing.T, p *Switch) {}, Restored, true},
		{"parent has restored", func(t *testing.T, p *Switch) {
			if _, err := p.Restore(parentID); err != nil {
				t.Fatal(err)
			}
		}, NothingToDo, true},
		{"a new trafficmcp is on", func(t *testing.T, p *Switch) {
			if _, err := p.RestoreLeftover(); err != nil {
				t.Fatal(err)
			}
			if err := p.On(address, parentID+1); err != nil {
				t.Fatal(err)
			}
		}, NothingToDo, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, fake := newFake(t)
			turnOn(t, p)
			input, parentEnd := io.Pipe()
			result := make(chan string)
			go func() {
				message, err := Watch(input, p, parentID)
				if err != nil {
					t.Error(err)
				}
				result <- message
			}()

			tt.prepare(t, p)
			select {
			case message := <-result:
				t.Fatalf("Watch returned %q while the parent was alive", message)
			case <-time.After(20 * time.Millisecond):
			}
			parentEnd.Close()
			if got := <-result; got != tt.want {
				t.Errorf("Watch = %q, want %q", got, tt.want)
			}
			if got := reflect.DeepEqual(read(t, fake), before()); got != tt.wantOld {
				t.Errorf("old settings are back: %v, want %v", got, tt.wantOld)
			}
		})
	}
}
