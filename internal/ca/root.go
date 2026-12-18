package ca

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"os"
	"time"
)

const rootYears = 2

// clockSkew is how far certificates are dated back, so that a client whose
// clock is a little behind ours does not see them as "not yet valid".
const clockSkew = time.Hour

// createRoot makes a new root and writes its two files.
func createRoot(keyPath, certPath string, now time.Time) error {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	serial, err := newSerial()
	if err != nil {
		return err
	}
	start := now.Add(-clockSkew)
	template := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:         "trafficmcp CA",
			Organization:       []string{"trafficmcp"},
			OrganizationalUnit: []string{installName(now)},
		},
		NotBefore:             start,
		NotAfter:              start.AddDate(rootYears, 0, 0),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		// The root may sign sites, but no further CAs. Go reads a MaxPathLen
		// of 0 as "not set", unless MaxPathLenZero says that 0 is meant.
		MaxPathLen:     0,
		MaxPathLenZero: true,
	}
	// A root signs itself, so it is both the template and the parent.
	cert, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return err
	}
	keyBytes, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	if err := writeNewPEM(keyPath, "PRIVATE KEY", keyBytes, 0o600); err != nil {
		return err
	}
	return writeNewPEM(certPath, "CERTIFICATE", cert, 0o644)
}

// installName tells the roots of different installs apart, for example
// "install 3f9a1c2e 2026-12-19T10:20:30Z". Two roots with the same subject look
// the same in a trust store, and some clients mix them up. The ID is random
// and not a user or host name, because people share pictures of certificates.
func installName(now time.Time) string {
	id := make([]byte, 4)
	rand.Read(id) // never fails: the program stops if the OS has no randomness
	return fmt.Sprintf("install %x %s", id, now.UTC().Format(time.RFC3339))
}

// newSerial returns a random 128-bit number. Clients such as Firefox refuse two
// certificates from one CA with the same serial, so a clock or a counter that
// starts again would not be safe.
func newSerial() (*big.Int, error) {
	limit := new(big.Int).Lsh(big.NewInt(1), 128)
	return rand.Int(rand.Reader, limit)
}

// writeNewPEM writes a PEM file, and fails if the file already exists.
func writeNewPEM(path, blockType string, data []byte, mode os.FileMode) error {
	// O_EXCL means that two proxies that start at the same time cannot
	// overwrite each other's CA.
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if err := pem.Encode(file, &pem.Block{Type: blockType, Bytes: data}); err != nil {
		file.Close()
		return err
	}
	return file.Close() // can report that the disk is full, so do not ignore it
}
