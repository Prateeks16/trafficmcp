// Package kit holds what the reproducers of the benchmark tasks share: finding
// the task folder, building and starting the app under test, and an HTTP
// client that goes through trafficmcp when the runner asks for it.
//
// A reproducer is the black box of a task, like a phone app or a browser: the
// agent can run it and see what it prints, but its source stays out of the
// task folder.
package kit

import (
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

// ProxyVar names the variable that sends the reproducer's traffic through a
// proxy. It is not HTTP_PROXY, so that the agent's own programs (and the agent
// itself) are not sent through trafficmcp by accident.
const ProxyVar = "REPRO_PROXY"

// Dir is the task folder: the folder the reproducer sits in.
func Dir() string {
	exe, err := os.Executable()
	if err != nil {
		Fail("cannot find the task folder: %v", err)
	}
	return filepath.Dir(exe)
}

// Fail prints a message and ends the reproducer with exit code 1.
func Fail(format string, args ...any) {
	fmt.Printf("FAIL: "+format+"\n", args...)
	os.Exit(1)
}

// Client returns an HTTP client. When REPRO_PROXY is set, every request goes
// through that proxy, including requests to 127.0.0.1, which Go's usual
// ProxyFromEnvironment would send directly.
func Client(timeout time.Duration) *http.Client {
	transport := &http.Transport{Proxy: proxy, MaxIdleConns: 100}
	return &http.Client{Transport: transport, Timeout: timeout}
}

func proxy(*http.Request) (*url.URL, error) {
	value := os.Getenv(ProxyVar)
	if value == "" {
		return nil, nil
	}
	return url.Parse(value)
}

// RandomID returns a link ID like the send page makes.
func RandomID() string {
	b := make([]byte, 12)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// FreePort asks the system for a free TCP port on 127.0.0.1.
func FreePort() int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		Fail("no free port: %v", err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// Exe adds .exe on Windows.
func Exe(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

// Build compiles the Go program in the task folder (the app the agent may have
// changed) into .bin. A build error is a failure of the task, so it is shown.
func Build(dir, name string) string {
	out := filepath.Join(dir, ".bin", Exe(name))
	cmd := exec.Command("go", "build", "-o", out, ".")
	cmd.Dir = dir
	if output, err := cmd.CombinedOutput(); err != nil {
		Fail("go build failed:\n%s", output)
	}
	return out
}

// Proc is a server started by the reproducer.
type Proc struct {
	Base string // such as http://127.0.0.1:41234
	cmd  *exec.Cmd
	log  *os.File
}

// Start runs a server, logs its output to logs/<logName> in the task folder,
// and waits until health answers 200. The health check goes directly, not
// through the proxy, so it does not show up in the captured traffic.
func Start(dir, logName string, port int, health string, env []string, name string, args ...string) *Proc {
	if err := os.MkdirAll(filepath.Join(dir, "logs"), 0o755); err != nil {
		Fail("%v", err)
	}
	logFile, err := os.OpenFile(filepath.Join(dir, "logs", logName), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		Fail("%v", err)
	}
	fmt.Fprintf(logFile, "---- started %s\n", time.Now().Format(time.RFC3339))
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = logFile, logFile
	cmd.Env = append(os.Environ(), env...)
	if err := cmd.Start(); err != nil {
		Fail("cannot start %s: %v", filepath.Base(name), err)
	}
	p := &Proc{Base: fmt.Sprintf("http://127.0.0.1:%d", port), cmd: cmd, log: logFile}
	direct := &http.Client{Timeout: time.Second}
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := direct.Get(p.Base + health)
		if err == nil {
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return p
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	p.Stop()
	Fail("%s did not start; see logs/%s", filepath.Base(name), logName)
	return nil
}

// Stop ends the server.
func (p *Proc) Stop() {
	if p.cmd.Process != nil {
		p.cmd.Process.Kill()
		p.cmd.Wait()
	}
	p.log.Close()
}

// StartHopper builds Hopper from the task folder and starts it on a free port.
func StartHopper(dir string, args ...string) *Proc {
	exe := Build(dir, "hopper")
	port := FreePort()
	args = append([]string{"-addr", fmt.Sprintf("127.0.0.1:%d", port)}, args...)
	return Start(dir, "hopper.log", port, "/healthz", nil, exe, args...)
}

//go:embed mockapi/mock-api.js
var mockAPI []byte

// StartMockAPI starts the API Pulse mock API with Node on a free port. Its
// source is written outside the task folder: to the agent it is a third-party
// service.
func StartMockAPI(dir string) *Proc {
	file := filepath.Join(os.TempDir(), "trafficmcp-bench-mock-api.mjs")
	if err := os.WriteFile(file, mockAPI, 0o644); err != nil {
		Fail("%v", err)
	}
	port := FreePort()
	return Start(dir, "mock-api.log", port, "/fast", nil, "node", file, fmt.Sprint(port))
}

// Send uploads body to Hopper as the send page does, and returns the status.
// It blocks until a receiver takes the file, so callers run it in a goroutine.
func Send(ctx context.Context, client *http.Client, base, id, query string, body []byte) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, base+"/send/"+id+query, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.ContentLength = int64(len(body))
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp.StatusCode, nil
}

// WaitForSender polls /status/{id} until Hopper reports a waiting sender, the
// way the receive page does.
func WaitForSender(client *http.Client, base, id string) error {
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := client.Get(base + "/status/" + id)
		if err == nil {
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("the sender never showed up")
}
