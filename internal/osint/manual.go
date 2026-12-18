package osint

import (
	"bytes"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"strings"

	"github.com/Prateeks16/trafficmcp/internal/shell"
)

// This file is for systems where the user has to do a part by hand. It has no
// build tag, so that the tests run on every system.

// linuxBundles are the files where the distributions keep their certificates.
// The first one that exists counts.
var linuxBundles = []string{
	"/etc/ssl/certs/ca-certificates.crt",                // Debian, Ubuntu, Arch
	"/etc/pki/tls/certs/ca-bundle.crt",                  // Fedora, RHEL
	"/etc/ssl/ca-bundle.pem",                            // openSUSE
	"/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem", // CentOS
	"/etc/ssl/cert.pem",                                 // Alpine, the BSDs
}

func rootsFromFiles(paths []string) ([][]byte, error) {
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		if roots := certificatesInPEM(data); len(roots) > 0 {
			return roots, nil
		}
	}
	return nil, errors.New("found no file with the root certificates of the system")
}

// certificatesInPEM returns every certificate in a PEM file, as DER.
func certificatesInPEM(data []byte) [][]byte {
	var certs [][]byte
	for {
		var block *pem.Block
		block, data = pem.Decode(data)
		if block == nil {
			return certs
		}
		if block.Type == "CERTIFICATE" {
			certs = append(certs, block.Bytes)
		}
	}
}

// linuxTrust can look into the bundle of the system, but not change it.
type linuxTrust struct {
	roots func() ([][]byte, error)
}

func (t linuxTrust) Contains(cert *x509.Certificate) (bool, error) {
	roots, err := t.roots()
	if err != nil {
		return false, err
	}
	for _, root := range roots {
		if bytes.Equal(root, cert.Raw) {
			return true, nil
		}
	}
	return false, nil
}

// Add always returns a ManualError.
func (linuxTrust) Add(_ *x509.Certificate, path string) error {
	return &ManualError{Steps: strings.ReplaceAll(addSteps, "CERT", shell.Quote(path))}
}

// Remove always returns a ManualError.
func (linuxTrust) Remove(*x509.Certificate) error {
	return &ManualError{Steps: removeSteps}
}

const addSteps = `Debian, Ubuntu:
  sudo cp CERT /usr/local/share/ca-certificates/trafficmcp-ca.crt
  sudo update-ca-certificates

Fedora, RHEL:
  sudo cp CERT /etc/pki/ca-trust/source/anchors/trafficmcp-ca.pem
  sudo update-ca-trust

Arch:
  sudo trust anchor --store CERT

Chrome and Chromium have a list of their own. certutil is in the package
libnss3-tools (Debian, Ubuntu), nss-tools (Fedora) or nss (Arch):
  certutil -d sql:$HOME/.pki/nssdb -A -t "C,," -n "trafficmcp CA" -i CERT
`

const removeSteps = `Debian, Ubuntu:
  sudo rm /usr/local/share/ca-certificates/trafficmcp-ca.crt
  sudo update-ca-certificates --fresh

Fedora, RHEL:
  sudo rm /etc/pki/ca-trust/source/anchors/trafficmcp-ca.pem
  sudo update-ca-trust

Arch:
  trust list --filter=ca-anchors    (shows the pkcs11: address of "trafficmcp CA")
  sudo trust anchor --remove "<that address>"

Chrome and Chromium:
  certutil -d sql:$HOME/.pki/nssdb -D -n "trafficmcp CA"
`

// manualProxy returns the error for desktops that trafficmcp does not know.
func manualProxy() error {
	return &ManualError{Steps: `In the network settings of your desktop, set the address of the trafficmcp
proxy (see "Proxy:" above) as the proxy for HTTP and for HTTPS, and
"localhost, 127.0.0.0/8, ::1" as the addresses without a proxy. Remove it
again when you stop trafficmcp. For programs in a terminal, use
"trafficmcp env" instead.
`}
}
