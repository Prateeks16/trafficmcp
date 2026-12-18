package osint

import (
	"crypto/sha1"
	"crypto/x509"
	"fmt"
	"maps"
	"net"
	"strings"
)

// This file is for macOS, but it has no build tag: everything goes through the
// runner, so the tests can check the commands on every system.

// macTrust uses the login keychain. macOS asks for the password of the user
// when the trust changes.
type macTrust struct {
	run runner
}

// loginKeychain returns the path of the keychain. The program prints it with
// spaces and quotes around it.
func (t macTrust) loginKeychain() (string, error) {
	out, err := t.run("security", "login-keychain")
	return strings.Trim(out, " \t\r\n\""), err
}

// Contains looks for the fingerprint of the certificate. That does not tell
// whether the user has changed its trust in Keychain Access later.
func (t macTrust) Contains(cert *x509.Certificate) (bool, error) {
	keychain, err := t.loginKeychain()
	if err != nil {
		return false, err
	}
	// -a lists all certificates, and -Z adds lines like "SHA-1 hash: 1A2B...".
	out, err := t.run("security", "find-certificate", "-a", "-Z", keychain)
	if err != nil {
		return false, err
	}
	return strings.Contains(out, "SHA-1 hash: "+Thumbprint(cert)), nil
}

func (t macTrust) Add(_ *x509.Certificate, path string) error {
	keychain, err := t.loginKeychain()
	if err != nil {
		return err
	}
	_, err = t.run("security", "add-trusted-cert", "-r", "trustRoot", "-k", keychain, path)
	return err
}

func (t macTrust) Remove(cert *x509.Certificate) error {
	// Without the certificate, delete-certificate reports an error.
	trusted, err := t.Contains(cert)
	if err != nil || !trusted {
		return err
	}
	keychain, err := t.loginKeychain()
	if err != nil {
		return err
	}
	// -t also removes the trust setting that belongs to the certificate.
	_, err = t.run("security", "delete-certificate", "-Z", Thumbprint(cert), "-t", keychain)
	return err
}

// Thumbprint returns the SHA-1 hash of a certificate, such as "1A2B...", which
// is how Windows and macOS name certificates.
func Thumbprint(cert *x509.Certificate) string {
	return fmt.Sprintf("%X", sha1.Sum(cert.Raw))
}

// macRoots returns the root certificates that come with macOS.
func macRoots(run runner) ([][]byte, error) {
	out, err := run("security", "find-certificate", "-a", "-p", "/System/Library/Keychains/SystemRootCertificates.keychain")
	if err != nil {
		return nil, err
	}
	return certificatesInPEM([]byte(out)), nil
}

// macProxy uses networksetup. Each network service, such as Wi-Fi, has its own
// settings, with one proxy for HTTP and one for HTTPS.
type macProxy struct {
	run runner
}

// macKinds are the two proxies of a service. networksetup has one command for
// each, such as -getwebproxy, and the names in Settings begin with the same
// words.
var macKinds = []string{"webproxy", "securewebproxy"}

func (p macProxy) Read() (map[string]Settings, error) {
	services, err := p.services()
	if err != nil {
		return nil, err
	}
	all := make(map[string]Settings)
	for _, service := range services {
		settings := make(Settings)
		for _, kind := range macKinds {
			out, err := p.run("networksetup", "-get"+kind, service)
			if err != nil {
				return nil, err
			}
			// The lines are like "Enabled: Yes", "Server: a.example", "Port: 80"
			// and "Authenticated Proxy Enabled: 0".
			for line := range strings.Lines(out) {
				if name, value, found := strings.Cut(line, ":"); found {
					settings[kind+" "+name] = strings.TrimSpace(value)
				}
			}
		}
		all[service] = settings
	}
	return all, nil
}

// services returns the names of all network services that are switched on.
func (p macProxy) services() ([]string, error) {
	out, err := p.run("networksetup", "-listallnetworkservices")
	if err != nil {
		return nil, err
	}
	var services []string
	for i, line := range strings.Split(strings.TrimSpace(out), "\n") {
		// The first line explains that a "*" marks a service that is off.
		if i > 0 && line != "" && !strings.HasPrefix(line, "*") {
			services = append(services, line)
		}
	}
	return services, nil
}

func (p macProxy) Point(s Settings, address string) (Settings, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	out := maps.Clone(s)
	for _, kind := range macKinds {
		if s[kind+" Authenticated Proxy Enabled"] == "1" {
			return nil, fmt.Errorf("the system uses the proxy %s with a password. trafficmcp cannot read the password, and so could not restore this proxy later", s[kind+" Server"])
		}
		out[kind+" Enabled"], out[kind+" Server"], out[kind+" Port"] = "Yes", host, port
	}
	return out, nil
}

func (p macProxy) Uses(s Settings, address string) bool {
	for _, kind := range macKinds {
		if s[kind+" Enabled"] == "Yes" && net.JoinHostPort(s[kind+" Server"], s[kind+" Port"]) == address {
			return true
		}
	}
	return false
}

func (p macProxy) Write(service string, s Settings) error {
	for _, kind := range macKinds {
		// networksetup has no way to make the server empty again. If it was
		// empty before, our address stays there, but switched off.
		if server := s[kind+" Server"]; server != "" {
			if _, err := p.run("networksetup", "-set"+kind, service, server, s[kind+" Port"]); err != nil {
				return err
			}
		}
		// This comes second, because the command above also switches it on.
		onOff := "off"
		if s[kind+" Enabled"] == "Yes" {
			onOff = "on"
		}
		if _, err := p.run("networksetup", "-set"+kind+"state", service, onOff); err != nil {
			return err
		}
	}
	return nil
}
