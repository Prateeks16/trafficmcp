package osint

import (
	"crypto/x509"
	"errors"
	"net"
	"os"
	"reflect"
	"testing"

	"github.com/Prateeks16/trafficmcp/internal/ca"
)

// This file uses the real system. This first test only reads.
func TestReadSystem(t *testing.T) {
	roots, err := SystemRoots()
	if err != nil || len(roots) == 0 {
		t.Skipf("this system has no root certificates to read: %v", err)
	}
	root, err := x509.ParseCertificate(roots[0])
	if err != nil {
		t.Fatal(err)
	}
	authority, _ := testCA(t)
	if trusted, err := SystemTrust().Contains(authority); trusted || err != nil {
		t.Errorf("Contains = %v, %v for a certificate that is brand-new", trusted, err)
	}
	t.Logf("%d roots, the first one is %s", len(roots), root.Subject)

	system, err := SystemProxy()
	if err != nil {
		t.Skip("the proxy settings of this system are not supported")
	}
	settings, err := system.Read()
	if err != nil || len(settings) == 0 {
		t.Errorf("proxy settings = %v, %v", settings, err)
	}
	t.Logf("proxy settings: %v", settings)
}

// testCA returns a new CA that nobody uses, and the path of its file.
func testCA(t *testing.T) (*x509.Certificate, string) {
	t.Helper()
	authority, err := ca.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return authority.GetRootCA(), authority.CertPath()
}

// changesSystem skips a test, unless the user allows it to change the system:
//
//	TRAFFICMCP_SYSTEM_TESTS=1 go test -v -run System ./internal/osint
//
// Each test restores the settings it changed. The trust test can show a
// dialog that somebody has to answer.
func changesSystem(t *testing.T) {
	t.Helper()
	if os.Getenv("TRAFFICMCP_SYSTEM_TESTS") != "1" {
		t.Skip("changes the real system, so it needs TRAFFICMCP_SYSTEM_TESTS=1")
	}
}

func TestSystemTrustRoundTrip(t *testing.T) {
	changesSystem(t)
	cert, path := testCA(t)
	store := SystemTrust()
	countRoots := func() int {
		roots, err := SystemRoots()
		if err != nil {
			t.Fatal(err)
		}
		return len(roots)
	}
	count := countRoots()

	var manual *ManualError
	if err := store.Add(cert, path); errors.As(err, &manual) {
		t.Skip("the user has to do this by hand on this system")
	} else if err != nil {
		t.Fatal(err)
	}
	if trusted, err := store.Contains(cert); !trusted || err != nil {
		t.Errorf("after Add: Contains = %v, %v", trusted, err)
	}
	if err := store.Remove(cert); err != nil {
		t.Fatal(err)
	}
	if trusted, err := store.Contains(cert); trusted || err != nil {
		t.Errorf("after Remove: Contains = %v, %v", trusted, err)
	}
	if got := countRoots(); got != count {
		t.Errorf("%d roots afterwards, want %d as before", got, count)
	}
}

// realSwitch returns the switch of the real system and its settings, which it
// writes back at the end, whatever happens in the test.
func realSwitch(t *testing.T) (*Switch, map[string]Settings) {
	t.Helper()
	changesSystem(t)
	system, err := SystemProxy()
	if err != nil {
		t.Skip(err)
	}
	saved, err := system.Read()
	if err != nil {
		t.Fatal(err)
	}
	if len(saved) == 0 {
		t.Fatal("no enabled network service to test")
	}
	t.Cleanup(func() {
		now, err := system.Read()
		if _, mac := system.(macProxy); mac {
			// networksetup can disable a proxy but cannot clear its server.
			// Allow only our address to remain on a previously empty,
			// disabled proxy. Compare every other field as before.
			for name, settings := range saved {
				for _, kind := range macKinds {
					server, port, enabled := kind+" Server", kind+" Port", kind+" Enabled"
					current := now[name]
					if settings[server] == "" && settings[enabled] == "No" &&
						current[enabled] == "No" && net.JoinHostPort(current[server], current[port]) == address {
						current[server], current[port] = settings[server], settings[port]
					}
				}
			}
		}
		if err == nil && reflect.DeepEqual(now, saved) {
			return
		}
		t.Errorf("the settings were not restored, but are %v, %v. Writing them back", now, err)
		for name, settings := range saved {
			if err := system.Write(name, settings); err != nil {
				t.Errorf("%s: %v. The old settings were %v", name, err, settings)
			}
		}
	})
	return &Switch{System: system, File: StateFile(t.TempDir())}, saved
}

func TestSystemProxyRoundTrip(t *testing.T) {
	p, saved := realSwitch(t)
	turnOn(t, p)
	now, err := p.System.Read()
	if err != nil {
		t.Fatal(err)
	}
	for name := range saved {
		if !p.System.Uses(now[name], address) {
			t.Errorf("%s does not use our proxy: %v", name, now[name])
		}
	}
	if got, err := p.Restore(100); got != Restored || err != nil {
		t.Errorf("Restore = %q, %v", got, err)
	}
}

func TestSystemWatchdogAfterKill(t *testing.T) {
	p, _ := realSwitch(t)
	command := startParent(t, "", p.File)
	if err := command.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	waitUntilGone(t, p.File)
}
