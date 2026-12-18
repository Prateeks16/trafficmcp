package osint

import (
	"encoding/json"
	"errors"
	"maps"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// fakeProxy is a system whose proxy settings are in a file. So a second process
// can change them too, as in the test of the watchdog.
type fakeProxy struct {
	path      string
	writes    *int   // counts the calls of Write
	failOn    string // Write fails for this connection
	isManaged bool   // Write has no effect, as in some companies
}

const address = "127.0.0.1:8888"

// before are the settings that the user has at the start.
func before() map[string]Settings {
	return map[string]Settings{
		"Wi-Fi": {"on": "no", "server": "", "bypass": "*.corp.example"},
		"VPN":   {"on": "yes", "server": "proxy.corp.example:3128", "bypass": ""},
	}
}

func (f fakeProxy) Read() (map[string]Settings, error) {
	data, err := os.ReadFile(f.path)
	if err != nil {
		return nil, err
	}
	var all map[string]Settings
	return all, json.Unmarshal(data, &all)
}

func (f fakeProxy) set(all map[string]Settings) error {
	data, err := json.Marshal(all)
	if err != nil {
		return err
	}
	return os.WriteFile(f.path, data, 0o600)
}

func (f fakeProxy) Write(connection string, s Settings) error {
	*f.writes++
	if f.failOn == connection && s["server"] == address {
		return errors.New("access denied")
	}
	if f.isManaged {
		return nil
	}
	all, err := f.Read()
	if err != nil {
		return err
	}
	all[connection] = s
	return f.set(all)
}

func (fakeProxy) Point(s Settings, address string) (Settings, error) {
	if s["server"] == "unreadable" {
		return nil, errors.New("a proxy with a password")
	}
	out := maps.Clone(s)
	out["on"], out["server"], out["bypass"] = "yes", address, "localhost"
	return out, nil
}

func (fakeProxy) Uses(s Settings, address string) bool {
	return s["on"] == "yes" && s["server"] == address
}

func newFake(t *testing.T) (*Switch, *fakeProxy) {
	t.Helper()
	dir := t.TempDir()
	fake := &fakeProxy{path: filepath.Join(dir, "fake-system.json"), writes: new(int)}
	if err := fake.set(before()); err != nil {
		t.Fatal(err)
	}
	return &Switch{System: fake, File: StateFile(dir)}, fake
}

func turnOn(t *testing.T, p *Switch) {
	t.Helper()
	if err := p.On(address, 100); err != nil {
		t.Fatal(err)
	}
}

// change lets the user change one connection.
func change(t *testing.T, fake *fakeProxy, connection, key, value string) {
	t.Helper()
	all := read(t, fake)
	all[connection][key] = value
	if err := fake.set(all); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, fake *fakeProxy) map[string]Settings {
	t.Helper()
	all, err := fake.Read()
	if err != nil {
		t.Fatal(err)
	}
	return all
}

// expect checks the settings of the system, and that the state file is gone.
func expect(t *testing.T, p *Switch, fake *fakeProxy, want map[string]Settings) {
	t.Helper()
	if got := read(t, fake); !reflect.DeepEqual(got, want) {
		t.Errorf("settings =\n%v, want\n%v", got, want)
	}
	if _, err := os.Stat(p.File); err == nil {
		t.Error("the state file is still there")
	}
}

func TestOnAndRestore(t *testing.T) {
	p, fake := newFake(t)
	turnOn(t, p)
	for name, settings := range read(t, fake) {
		if !fake.Uses(settings, address) {
			t.Errorf("%s does not use our proxy: %v", name, settings)
		}
	}
	old, err := p.load()
	if err != nil || !reflect.DeepEqual(old, &state{Address: address, Owner: 100, Saved: before()}) {
		t.Errorf("state file = %+v, %v", old, err)
	}

	if got, err := p.Restore(100); got != Restored || err != nil {
		t.Errorf("Restore = %q, %v", got, err)
	}
	expect(t, p, fake, before())

	// A second time, for example by the watchdog, it does nothing at all.
	writes := *fake.writes
	if got, err := p.Restore(100); got != NothingToDo || err != nil || *fake.writes != writes {
		t.Errorf("second Restore = %q, %v, with %d writes", got, err, *fake.writes-writes)
	}
}

// The settings must be safe in the file before the first change.
func TestStateFileComesFirst(t *testing.T) {
	p, fake := newFake(t)
	p.File = filepath.Join(filepath.Dir(p.File), "no such folder", "state.json")
	if err := p.On(address, 100); err == nil {
		t.Error("no error, although the state cannot be saved")
	}
	if *fake.writes != 0 {
		t.Error("On has changed the settings without saving them")
	}
}

func TestOnFails(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(*fakeProxy)
		want    string
	}{
		{"halfway", func(f *fakeProxy) { f.failOn = "Wi-Fi" }, "access denied"}, // after VPN
		{"without an effect", func(f *fakeProxy) { f.isManaged = true }, "did not accept"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, fake := newFake(t)
			tt.prepare(fake)
			if err := p.On(address, 100); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("On = %v, want an error with %q", err, tt.want)
			}
			expect(t, p, fake, before())
		})
	}
}

func TestOnRefusesWhatItCannotRestore(t *testing.T) {
	p, fake := newFake(t)
	change(t, fake, "Wi-Fi", "server", "unreadable")
	if err := p.On(address, 100); err == nil || *fake.writes != 0 {
		t.Errorf("On = %v, with %d writes", err, *fake.writes)
	}
}

func TestOnlyOneCanBeOn(t *testing.T) {
	p, fake := newFake(t)
	turnOn(t, p)
	if err := p.On("127.0.0.1:9999", 200); err == nil || !strings.Contains(err.Error(), address) {
		t.Errorf("second On = %v, want an error that names %s", err, address)
	}
	if _, err := p.Restore(100); err != nil {
		t.Fatal(err)
	}
	expect(t, p, fake, before())
}

func TestUserHasChangedSettings(t *testing.T) {
	t.Run("everywhere", func(t *testing.T) {
		p, fake := newFake(t)
		turnOn(t, p)
		change(t, fake, "Wi-Fi", "server", "new.example:1")
		change(t, fake, "VPN", "on", "no")
		want := read(t, fake)
		if got, err := p.Restore(100); got != LeftAlone || err != nil {
			t.Errorf("Restore = %q, %v", got, err)
		}
		expect(t, p, fake, want)
	})
	t.Run("one connection", func(t *testing.T) {
		p, fake := newFake(t)
		turnOn(t, p)
		change(t, fake, "Wi-Fi", "server", "new.example:1")
		want := map[string]Settings{"Wi-Fi": read(t, fake)["Wi-Fi"], "VPN": before()["VPN"]}
		if got, err := p.Restore(100); !strings.Contains(got, "except for Wi-Fi") || err != nil {
			t.Errorf("Restore = %q, %v", got, err)
		}
		expect(t, p, fake, want)
	})
	t.Run("connection is gone", func(t *testing.T) {
		p, fake := newFake(t)
		turnOn(t, p)
		all := read(t, fake)
		delete(all, "VPN")
		if err := fake.set(all); err != nil {
			t.Fatal(err)
		}
		if got, err := p.Restore(100); got != Restored || err != nil {
			t.Errorf("Restore = %q, %v", got, err)
		}
		expect(t, p, fake, map[string]Settings{"Wi-Fi": before()["Wi-Fi"]})
	})
	// A small change, while the system still uses our proxy. Leaving that alone
	// would leave the user without internet, so the old settings come back.
	t.Run("but not the proxy itself", func(t *testing.T) {
		p, fake := newFake(t)
		turnOn(t, p)
		change(t, fake, "Wi-Fi", "bypass", "localhost;a.example")
		if got, err := p.Restore(100); got != Restored || err != nil {
			t.Errorf("Restore = %q, %v", got, err)
		}
		expect(t, p, fake, before())
	})
}

// A new Switch stands for a new process, after the old one has crashed.
func TestRestoreLeftover(t *testing.T) {
	p, fake := newFake(t)
	turnOn(t, p) // nothing listens at the address, as after a crash
	next := &Switch{System: fake, File: p.File}
	if got, err := next.RestoreLeftover(); got != Restored || err != nil {
		t.Errorf("RestoreLeftover = %q, %v", got, err)
	}
	expect(t, p, fake, before())
	if got, err := next.RestoreLeftover(); got != NothingToDo || err != nil {
		t.Errorf("second RestoreLeftover = %q, %v", got, err)
	}
}

func TestRunningProxyIsNoLeftover(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	p, fake := newFake(t)
	if err := p.On(listener.Addr().String(), 100); err != nil {
		t.Fatal(err)
	}
	want := read(t, fake)
	if got, err := p.RestoreLeftover(); got != NothingToDo || err != nil {
		t.Errorf("RestoreLeftover = %q, %v", got, err)
	}
	if got := read(t, fake); !reflect.DeepEqual(got, want) {
		t.Errorf("settings of the running proxy are gone: %v", got)
	}
}

func TestDamagedStateFile(t *testing.T) {
	p, fake := newFake(t)
	if err := os.WriteFile(p.File, []byte(`{"address":`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Restore(AnyOwner); err == nil || !strings.Contains(err.Error(), p.File) {
		t.Errorf("Restore = %v, want an error that names the file", err)
	}
	if *fake.writes != 0 {
		t.Error("the settings have changed")
	}
}
