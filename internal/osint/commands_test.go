package osint

import (
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// This file checks the programs that macOS and Linux need, without running them.

// fakeRunner answers commands from a list, and remembers all of them.
type fakeRunner struct {
	answers map[string]string // by the command, as one text
	ran     []string
}

func (f *fakeRunner) run(name string, args ...string) (string, error) {
	command := name
	for _, arg := range args {
		if strings.Contains(arg, " ") || arg == "" {
			arg = fmt.Sprintf("%q", arg)
		}
		command += " " + arg
	}
	f.ran = append(f.ran, command)
	answer, known := f.answers[command]
	if !known && !strings.Contains(command, "set") && !strings.Contains(command, "-cert") {
		return "", errors.New("unexpected command: " + command)
	}
	return answer, nil
}

// changes returns the commands since the last call.
func (f *fakeRunner) changes() []string {
	ran := f.ran
	f.ran = nil
	return ran
}

func equal(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s =\n%q, want\n%q", what, got, want)
	}
}

func TestMacTrust(t *testing.T) {
	cert := &x509.Certificate{Raw: []byte("a certificate")}
	const (
		hash     = "SHA-1 hash: D8A3EC8E3F0D6E7BFD6E1AE5A9D2FC3A8B0D7D50"
		keychain = "/Users/ann/Library/Keychains/login.keychain-db"
		list     = "security find-certificate -a -Z " + keychain
	)
	fake := &fakeRunner{answers: map[string]string{
		"security login-keychain": "    \"" + keychain + "\"\n",
		list:                      hash + "\nkeychain: ...\n",
	}}
	store := macTrust{run: fake.run}

	trusted, err := store.Contains(cert)
	if trusted || err != nil {
		t.Errorf("Contains = %v, %v, but there is only another certificate", trusted, err)
	}
	if err := store.Remove(cert); err != nil {
		t.Errorf("Remove without the certificate: %v", err)
	}
	fake.changes()

	if err := store.Add(cert, "/a b/ca.pem"); err != nil {
		t.Fatal(err)
	}
	equal(t, "Add", fake.changes(), []string{
		"security login-keychain",
		"security add-trusted-cert -r trustRoot -k " + keychain + ` "/a b/ca.pem"`,
	})

	fake.answers[list] += "SHA-1 hash: " + Thumbprint(cert) + "\n"
	if trusted, err := store.Contains(cert); !trusted || err != nil {
		t.Errorf("Contains = %v, %v after Add", trusted, err)
	}
	fake.changes()
	if err := store.Remove(cert); err != nil {
		t.Fatal(err)
	}
	ran := fake.changes()
	equal(t, "last command of Remove", ran[len(ran)-1], "security delete-certificate -Z "+Thumbprint(cert)+" -t "+keychain)
}

func TestMacProxy(t *testing.T) {
	proxy := func(enabled, server, port string) string {
		return "Enabled: " + enabled + "\nServer: " + server + "\nPort: " + port + "\nAuthenticated Proxy Enabled: 0\n"
	}
	fake := &fakeRunner{answers: map[string]string{
		"networksetup -listallnetworkservices":             "An asterisk (*) denotes that a network service is disabled.\nWi-Fi\n*Bluetooth PAN\nUSB 10/100 LAN\n",
		"networksetup -getwebproxy Wi-Fi":                  proxy("No", "", "0"),
		"networksetup -getsecurewebproxy Wi-Fi":            proxy("No", "old.example", "3128"),
		`networksetup -getwebproxy "USB 10/100 LAN"`:       proxy("Yes", "corp.example", "80"),
		`networksetup -getsecurewebproxy "USB 10/100 LAN"`: proxy("Yes", "corp.example", "80"),
	}}
	system := macProxy{run: fake.run}
	all, err := system.Read()
	if err != nil || len(all) != 2 {
		t.Fatalf("Read = %v, %v", all, err)
	}
	fake.changes()

	saved := all["Wi-Fi"]
	ours, err := system.Point(saved, address)
	if err != nil {
		t.Fatal(err)
	}
	if !system.Uses(ours, address) || system.Uses(saved, address) || system.Uses(all["USB 10/100 LAN"], address) {
		t.Error("Uses is wrong")
	}
	if err := system.Write("Wi-Fi", ours); err != nil {
		t.Fatal(err)
	}
	equal(t, "switch on", fake.changes(), []string{
		"networksetup -setwebproxy Wi-Fi 127.0.0.1 8888",
		"networksetup -setwebproxystate Wi-Fi on",
		"networksetup -setsecurewebproxy Wi-Fi 127.0.0.1 8888",
		"networksetup -setsecurewebproxystate Wi-Fi on",
	})
	if err := system.Write("Wi-Fi", saved); err != nil {
		t.Fatal(err)
	}
	equal(t, "restore", fake.changes(), []string{
		"networksetup -setwebproxystate Wi-Fi off",
		"networksetup -setsecurewebproxy Wi-Fi old.example 3128",
		"networksetup -setsecurewebproxystate Wi-Fi off",
	})

	saved["webproxy Authenticated Proxy Enabled"] = "1"
	if _, err := system.Point(saved, address); err == nil {
		t.Error("no error for a proxy with a password")
	}
}

func TestGNOMEProxy(t *testing.T) {
	fake := &fakeRunner{answers: map[string]string{
		"gsettings get org.gnome.system.proxy.http host":    "''\n",
		"gsettings get org.gnome.system.proxy.http port":    "8080\n",
		"gsettings get org.gnome.system.proxy.https host":   "''\n",
		"gsettings get org.gnome.system.proxy.https port":   "0\n",
		"gsettings get org.gnome.system.proxy ignore-hosts": "['localhost']\n",
		"gsettings get org.gnome.system.proxy mode":         "'none'\n",
	}}
	system := gnomeProxy{run: fake.run}
	all, err := system.Read()
	if err != nil {
		t.Fatal(err)
	}
	fake.changes()

	saved := all[gnomeConnection]
	ours, err := system.Point(saved, address)
	if err != nil {
		t.Fatal(err)
	}
	if !system.Uses(ours, address) || system.Uses(saved, address) || system.Uses(ours, "127.0.0.1:9999") {
		t.Error("Uses is wrong")
	}
	if err := system.Write(gnomeConnection, ours); err != nil {
		t.Fatal(err)
	}
	equal(t, "switch on", fake.changes(), []string{
		"gsettings set org.gnome.system.proxy.http host '127.0.0.1'",
		"gsettings set org.gnome.system.proxy.http port 8888",
		"gsettings set org.gnome.system.proxy.https host '127.0.0.1'",
		"gsettings set org.gnome.system.proxy.https port 8888",
		`gsettings set org.gnome.system.proxy ignore-hosts "['localhost', '127.0.0.0/8', '::1']"`,
		"gsettings set org.gnome.system.proxy mode 'manual'",
	})
	if err := system.Write(gnomeConnection, saved); err != nil {
		t.Fatal(err)
	}
	equal(t, "restore", fake.changes(), []string{
		"gsettings set org.gnome.system.proxy.http host ''",
		"gsettings set org.gnome.system.proxy.http port 8080",
		"gsettings set org.gnome.system.proxy.https host ''",
		"gsettings set org.gnome.system.proxy.https port 0",
		"gsettings set org.gnome.system.proxy ignore-hosts ['localhost']",
		"gsettings set org.gnome.system.proxy mode 'none'",
	})

	for desktop, want := range map[string]bool{"ubuntu:GNOME": true, "X-Cinnamon": true, "KDE": false, "": false} {
		if got := usesGNOMESettings(desktop); got != want {
			t.Errorf("usesGNOMESettings(%q) = %v", desktop, got)
		}
	}
}

func TestLinuxTrust(t *testing.T) {
	cert := &x509.Certificate{Raw: []byte("ours")}
	store := linuxTrust{roots: func() ([][]byte, error) { return [][]byte{[]byte("other")}, nil }}
	if trusted, err := store.Contains(cert); trusted || err != nil {
		t.Errorf("Contains = %v, %v", trusted, err)
	}
	store.roots = func() ([][]byte, error) { return [][]byte{[]byte("other"), []byte("ours")}, nil }
	if trusted, err := store.Contains(cert); !trusted || err != nil {
		t.Errorf("Contains = %v, %v", trusted, err)
	}

	var manual *ManualError
	if err := store.Add(cert, "/home/ann b/ca.pem"); !errors.As(err, &manual) {
		t.Fatalf("Add = %v, want a ManualError", err)
	}
	for _, want := range []string{
		"sudo cp '/home/ann b/ca.pem' /usr/local/share/ca-certificates/trafficmcp-ca.crt\n  sudo update-ca-certificates\n",
		"sudo update-ca-trust\n",
		"sudo trust anchor --store '/home/ann b/ca.pem'\n",
		`certutil -d sql:$HOME/.pki/nssdb -A -t "C,," -n "trafficmcp CA" -i '/home/ann b/ca.pem'`,
	} {
		if !strings.Contains(manual.Steps, want) {
			t.Errorf("%q is missing in:\n%s", want, manual.Steps)
		}
	}
	if err := store.Remove(cert); !errors.As(err, &manual) || !strings.Contains(manual.Steps, "update-ca-certificates --fresh") {
		t.Errorf("Remove = %v", err)
	}
}

func TestRootsFromFiles(t *testing.T) {
	dir := t.TempDir()
	empty, full := filepath.Join(dir, "empty.pem"), filepath.Join(dir, "full.pem")
	const pem = "# a comment\n-----BEGIN CERTIFICATE-----\nb25l\n-----END CERTIFICATE-----\n" +
		"-----BEGIN PRIVATE KEY-----\nbm8=\n-----END PRIVATE KEY-----\n" +
		"-----BEGIN CERTIFICATE-----\ndHdv\n-----END CERTIFICATE-----\n"
	for path, content := range map[string]string{empty: "", full: pem} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := rootsFromFiles([]string{filepath.Join(dir, "missing.pem"), empty, full})
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "roots", got, [][]byte{[]byte("one"), []byte("two")})
	if _, err := rootsFromFiles([]string{empty}); err == nil {
		t.Error("no error without any root")
	}
}
