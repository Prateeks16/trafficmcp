// Package osint connects trafficmcp with the operating system: the list of
// certificates that programs trust, the proxy settings of the system, and the
// watchdog that puts those settings back if trafficmcp gets killed.
//
// The decisions are in files that run everywhere (proxy.go, watchdog.go), and
// they reach the system through the two small interfaces below. So the tests
// can use a fake system, and never change the real one. Each osint_*.go file
// has the functions SystemTrust, SystemProxy and SystemRoots for one system:
//
//   - Windows: system calls (trust_windows.go, proxy_windows.go).
//   - macOS: the programs security and networksetup (macos.go).
//   - Linux: gsettings for the proxy of GNOME (gnome.go). There is no common
//     way for the rest, so the user gets the commands to run (manual.go).
package osint

import (
	"crypto/x509"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// TrustStore is the list of root certificates that the user's programs trust.
type TrustStore interface {
	Contains(cert *x509.Certificate) (bool, error)
	// Add trusts a certificate, which is also in the PEM file at path.
	Add(cert *x509.Certificate, path string) error
	// Remove removes this certificate and no other one. It is no error if the
	// store does not have it.
	Remove(cert *x509.Certificate) error
}

// Proxy gives access to the proxy settings of the system. Some systems have one
// set of settings for each network connection, so there can be several.
type Proxy interface {
	// Read returns all settings, by the name of the connection.
	Read() (map[string]Settings, error)
	// Write changes the settings of one connection.
	Write(connection string, s Settings) error
	// Point returns a copy of the settings that uses the proxy at address.
	Point(s Settings, address string) (Settings, error)
	// Uses reports whether the settings use the proxy at address.
	Uses(s Settings, address string) bool
}

// Settings are the proxy settings of one connection. What the names and values
// mean is different on each system. For the code that saves and restores them,
// it is enough that they are text.
type Settings map[string]string

// ManualError says that trafficmcp cannot do something on this system, but that
// the user can, with the given steps.
type ManualError struct {
	Steps string
}

func (e *ManualError) Error() string {
	return "this has to be done by hand on this system:\n" + e.Steps
}

// runner runs a program of the system and returns what it prints. The tests
// replace it, to check the commands without running them.
type runner func(name string, args ...string) (string, error)

func run(name string, args ...string) (string, error) {
	out, err := exec.Command(name, args...).Output()
	if err == nil {
		return string(out), nil
	}
	// The error itself says only "exit status 1". What the program wrote about
	// the problem is in Stderr.
	var failed *exec.ExitError
	if errors.As(err, &failed) {
		err = fmt.Errorf("%w: %s", err, strings.TrimSpace(string(failed.Stderr)))
	}
	return "", fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
}
