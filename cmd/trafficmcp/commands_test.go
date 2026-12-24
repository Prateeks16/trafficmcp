package main

import (
	"bytes"
	"crypto/x509"
	"errors"
	"io"
	"maps"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/ca"
	"github.com/Prateeks16/trafficmcp/internal/osint"
)

// The tests of the commands use these fakes instead of the real system.

type fakeTrust struct {
	trusted []*x509.Certificate
	err     error // of Add and Remove
	changes int
}

func (f *fakeTrust) Contains(cert *x509.Certificate) (bool, error) {
	for _, other := range f.trusted {
		if other.Equal(cert) {
			return true, nil
		}
	}
	return false, nil
}

func (f *fakeTrust) Add(cert *x509.Certificate, _ string) error {
	f.changes++
	if f.err == nil {
		f.trusted = append(f.trusted, cert)
	}
	return f.err
}

func (f *fakeTrust) Remove(cert *x509.Certificate) error {
	f.changes++
	if f.err == nil {
		f.trusted = f.trusted[:len(f.trusted)-1]
	}
	return f.err
}

func newFakeTruster(t *testing.T, system string) (*truster, *fakeTrust, *bytes.Buffer) {
	t.Helper()
	authority, err := ca.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store, out := &fakeTrust{}, &bytes.Buffer{}
	return &truster{store: store, ca: authority, system: system, out: out}, store, out
}

// contains checks the output of a command, and empties it for the next one.
func contains(t *testing.T, out *bytes.Buffer, wanted ...string) {
	t.Helper()
	for _, want := range wanted {
		if !strings.Contains(out.String(), want) {
			t.Errorf("%q is missing in:\n%s", want, out)
		}
	}
	out.Reset()
}

func TestTrustCommands(t *testing.T) {
	truster, store, out := newFakeTruster(t, "windows")
	thumbprint := osint.Thumbprint(truster.ca.GetRootCA())
	steps := []struct {
		name    string
		run     func() error
		want    []string
		changes int // of the store, since the beginning
	}{
		{"status before", truster.status, []string{"not trusted by", truster.ca.CertPath(), thumbprint}, 0},
		{"untrust too early", truster.remove, []string{"nothing to remove"}, 0},
		{"trust", truster.add, []string{"Windows now asks", thumbprint, "Done", "security.enterprise_roots.enabled", "trafficmcp-ca.key"}, 1},
		{"trust again", truster.add, []string{"already"}, 1},
		{"status after", truster.status, []string{"trusted by this system"}, 1},
		{"untrust", truster.remove, []string{"Windows now asks whether to remove", "Done"}, 2},
		{"status at the end", truster.status, []string{"not trusted"}, 2},
	}
	for _, step := range steps {
		if err := step.run(); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		contains(t, out, step.want...)
		if store.changes != step.changes {
			t.Errorf("%s: %d changes of the store, want %d", step.name, store.changes, step.changes)
		}
	}
}

func TestTrustByHand(t *testing.T) {
	truster, store, out := newFakeTruster(t, "linux")
	store.err = &osint.ManualError{Steps: "sudo do-it\n"}
	for name, run := range map[string]func() error{"trust": truster.add, "untrust": truster.remove} {
		if err := run(); err != nil {
			t.Errorf("%s: %v, but steps for the user are no error", name, err)
		}
		if strings.Contains(out.String(), "Done") {
			t.Errorf("%s claims to be done", name)
		}
		contains(t, out, "sudo do-it", "Firefox")
	}
}

func TestTrustIsRefused(t *testing.T) {
	truster, store, out := newFakeTruster(t, "windows")
	store.err = errors.New("you answered No")
	if err := truster.add(); !errors.Is(err, store.err) {
		t.Errorf("add = %v", err)
	}
	if strings.Contains(out.String(), "Done") {
		t.Error("trust claims to be done")
	}
}

type blockingTrust struct {
	osint.TrustStore
	started chan struct{}
	answer  chan error
}

func (f blockingTrust) Add(*x509.Certificate, string) error {
	close(f.started)
	return <-f.answer
}

type trustOutput struct {
	mu  sync.Mutex
	out bytes.Buffer
}

func (o *trustOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.out.Write(p)
}

func (o *trustOutput) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.out.String()
}

func TestWindowsTrustReminder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		truster, store, _ := newFakeTruster(t, "windows")
		out := new(trustOutput)
		truster.out = out
		fake := blockingTrust{store, make(chan struct{}), make(chan error)}
		truster.store = fake
		done := make(chan error, 1)
		go func() { done <- truster.add() }()
		<-fake.started
		synctest.Wait()
		if !strings.Contains(out.String(), windowsTrustHint) || strings.Contains(out.String(), windowsTrustReminder) {
			t.Errorf("before 30 seconds:\n%s", out)
		}
		time.Sleep(30*time.Second + time.Nanosecond)
		synctest.Wait()
		if strings.Count(out.String(), windowsTrustReminder) != 1 {
			t.Errorf("after 30 seconds:\n%s", out)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if strings.Count(out.String(), windowsTrustReminder) != 1 || len(done) != 0 {
			t.Errorf("the command should still be waiting without another reminder:\n%s", out)
		}
		want := errors.New("answer from the original dialog")
		fake.answer <- want
		if err := <-done; !errors.Is(err, want) {
			t.Errorf("trust returned %v, want %v", err, want)
		}
	})
}

// fakeProxy is a system with one connection.
type fakeProxy struct {
	settings osint.Settings
	err      error // of Write
}

func (f *fakeProxy) Read() (map[string]osint.Settings, error) {
	return map[string]osint.Settings{"LAN": maps.Clone(f.settings)}, nil
}

func (f *fakeProxy) Write(_ string, s osint.Settings) error {
	if f.err == nil {
		f.settings = maps.Clone(s)
	}
	return f.err
}

func (*fakeProxy) Point(_ osint.Settings, address string) (osint.Settings, error) {
	return osint.Settings{"server": address}, nil
}

func (*fakeProxy) Uses(s osint.Settings, address string) bool { return s["server"] == address }

// fakeWatchdog records in which state the system is when the pipe closes.
type fakeWatchdog struct {
	system *fakeProxy
	closed osint.Settings
}

func (f *fakeWatchdog) start(string) (io.Closer, error) { return f, nil }
func (f *fakeWatchdog) Close() error                    { f.closed = maps.Clone(f.system.settings); return nil }

const testAddress = "127.0.0.1:8888"

func newFakeSwitch(t *testing.T) (*osint.Switch, *fakeProxy) {
	system := &fakeProxy{settings: osint.Settings{"server": "old.example:1"}}
	return &osint.Switch{System: system, File: osint.StateFile(t.TempDir())}, system
}

func TestSystemProxyFlag(t *testing.T) {
	proxySwitch, system := newFakeSwitch(t)
	old := maps.Clone(system.settings)
	dog := &fakeWatchdog{system: system}
	var messages bytes.Buffer
	turnOff, err := turnOn(proxySwitch, testAddress, dog.start, &messages)
	if err != nil {
		t.Fatal(err)
	}
	if system.settings["server"] != testAddress || dog.closed != nil {
		t.Errorf("server = %v, watchdog has ended: %v", system.settings, dog.closed != nil)
	}
	turnOff()
	contains(t, &messages, osint.Restored)
	if !reflect.DeepEqual(system.settings, old) {
		t.Errorf("settings = %v, want %v", system.settings, old)
	}
	// If it ended earlier, there would be a moment without a watchdog.
	if !reflect.DeepEqual(dog.closed, old) {
		t.Errorf("the watchdog has ended before the settings were back: %v", dog.closed)
	}
}

func TestSystemProxyFlagFails(t *testing.T) {
	proxySwitch, system := newFakeSwitch(t)
	noWatchdog := func(string) (io.Closer, error) { return nil, errors.New("no process") }
	if _, err := turnOn(proxySwitch, testAddress, noWatchdog, io.Discard); err == nil || system.settings["server"] == testAddress {
		t.Errorf("without a watchdog: %v, settings %v", err, system.settings)
	}

	system.err = errors.New("access denied")
	dog := &fakeWatchdog{system: system}
	if _, err := turnOn(proxySwitch, testAddress, dog.start, io.Discard); !errors.Is(err, system.err) {
		t.Errorf("turnOn = %v", err)
	}
	if dog.closed == nil {
		t.Error("the watchdog still runs")
	}
}

func TestProxyOff(t *testing.T) {
	proxySwitch, system := newFakeSwitch(t)
	var out bytes.Buffer
	if err := proxyOff(proxySwitch, &out); err != nil {
		t.Fatal(err)
	}
	contains(t, &out, "nothing to restore")

	if err := proxySwitch.On(testAddress, 12345); err != nil { // by another process
		t.Fatal(err)
	}
	if err := proxyOff(proxySwitch, &out); err != nil {
		t.Fatal(err)
	}
	contains(t, &out, osint.Restored)
	if system.settings["server"] != "old.example:1" {
		t.Errorf("settings = %v", system.settings)
	}

	for _, args := range [][]string{nil, {"on"}, {"off", "now"}} {
		if err := proxyCommand(args); err == nil {
			t.Errorf("proxy %v: no error", args)
		}
	}
}

func TestWatchdogNeedsItsFlags(t *testing.T) {
	if err := watchdog(nil); err == nil {
		t.Error("no error without flags")
	}
}

func TestProxyVars(t *testing.T) {
	vars := make(map[string]string)
	for _, v := range proxyVars(testAddress, "ca.pem", "bundle.pem") {
		vars[v.Name] = v.Value
	}
	want := map[string]string{
		"HTTP_PROXY": "http://127.0.0.1:8888", "http_proxy": "http://127.0.0.1:8888",
		"HTTPS_PROXY": "http://127.0.0.1:8888", "https_proxy": "http://127.0.0.1:8888",
		"NO_PROXY": "localhost,127.0.0.1,::1", "no_proxy": "localhost,127.0.0.1,::1",
		"NODE_USE_ENV_PROXY": "1", "NODE_EXTRA_CA_CERTS": "ca.pem",
		"SSL_CERT_FILE": "bundle.pem", "REQUESTS_CA_BUNDLE": "bundle.pem", "CURL_CA_BUNDLE": "bundle.pem", "GIT_SSL_CAINFO": "bundle.pem",
	}
	if !maps.Equal(vars, want) {
		t.Errorf("variables = %v, want %v", vars, want)
	}
}

func TestEnvRefusesOtherMachines(t *testing.T) {
	for _, address := range []string{"192.168.1.5:8888", "example.com:80", "localhost", "127.0.0.1:"} {
		if err := env([]string{"-listen", address}); err == nil {
			t.Errorf("-listen %s: no error", address)
		}
	}
}

func TestNextSteps(t *testing.T) {
	s := settings{listen: defaultListen, api: defaultAPI}
	want := `
Next steps:
  HTTPS:         trafficmcp trust
  Terminal:      trafficmcp env | Invoke-Expression
  Browsers:      trafficmcp start -system-proxy
  MCP client:    let it run "trafficmcp mcp", or connect it to http://127.0.0.1:8889/mcp

`
	if got := nextSteps(false, s, "powershell"); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	s.listen, s.systemProxy = "127.0.0.1:9999", true
	got := nextSteps(true, s, "bash")
	if strings.Contains(got, "trafficmcp trust") || strings.Contains(got, "-system-proxy") || !strings.Contains(got, `eval "$(trafficmcp env -listen 127.0.0.1:9999)"`) {
		t.Errorf("with everything done, got:\n%s", got)
	}
}

func TestMain(m *testing.M) {
	if os.Getenv(recordedVariable) != "" {
		recordedCommand(os.Args[1:]) // see record_test.go
		return
	}
	// Keep config and captured bodies in scratch space on every system.
	dir, err := os.MkdirTemp("", "trafficmcp-test-")
	if err != nil {
		panic(err)
	}
	for _, name := range []string{"APPDATA", "XDG_CONFIG_HOME", "HOME", "TMPDIR", "TMP", "TEMP"} {
		os.Setenv(name, dir)
	}
	os.Unsetenv(upstreamVariable)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
