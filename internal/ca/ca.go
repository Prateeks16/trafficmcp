// Package ca is the certificate authority (CA) of this machine. The proxy
// signs a certificate for every HTTPS site with it, and a client that trusts
// the CA lets the proxy read its traffic. The first run creates the CA, later
// runs reuse it, and nothing here touches the OS trust store.
//
// Anyone who has the private key can impersonate any site to a client that
// trusts this CA, so the folder and the key file are only open to the current
// user. Windows ignores those file modes. There, the key is protected by the
// permissions of the user's AppData folder, and is not encrypted with DPAPI.
package ca

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	keyFile  = "trafficmcp-ca.key"
	certFile = "trafficmcp-ca.pem"
)

// CA signs certificates with the root of this machine. It implements the
// cert.CA interface of go-mitmproxy, and is safe for concurrent use.
type CA struct {
	dir     string
	root    *x509.Certificate
	rootKey crypto.Signer

	// All leaves share one key. It lives only in memory, and a new key per
	// site would cost time without protecting anything: whoever can read it
	// can read the root key too.
	leafKey *ecdsa.PrivateKey

	mu     sync.Mutex // guards leaves
	leaves map[string]*tls.Certificate
}

// DefaultDir returns the folder for the CA in the user's own config folder,
// such as ~/.config/trafficmcp or %AppData%\trafficmcp.
func DefaultDir() (string, error) {
	config, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("find the config folder: %w", err)
	}
	return filepath.Join(config, "trafficmcp"), nil
}

// Open loads the CA from dir, or creates it if dir has neither of its files.
//
// It never replaces a CA that is damaged or incomplete, and returns an error
// instead. Clients may already trust the old root, and a new one would break
// all of them without saying why.
func Open(dir string) (*CA, error) {
	if err := makePrivateDir(dir); err != nil {
		return nil, fmt.Errorf("prepare the CA folder: %w", err)
	}
	keyPath, certPath := filepath.Join(dir, keyFile), filepath.Join(dir, certFile)

	// The key is written first. So whoever finds a certificate also finds a key.
	haveCert, err := exists(certPath)
	if err != nil {
		return nil, err
	}
	haveKey, err := exists(keyPath)
	if err != nil {
		return nil, err
	}

	switch {
	case haveKey && !haveCert:
		if made, err := loadSoon(dir, keyPath, certPath); err == nil {
			return made, nil
		}
		return nil, incomplete(certPath, keyPath)
	case haveCert && !haveKey:
		return nil, incomplete(keyPath, certPath)
	case !haveKey && !haveCert:
		err := createRoot(keyPath, certPath, time.Now())
		if errors.Is(err, fs.ErrExist) {
			return loadSoon(dir, keyPath, certPath)
		}
		if err != nil {
			return nil, fmt.Errorf("create the CA: %w", err)
		}
	}
	// Both files can be there while the certificate is only half written.
	return loadSoon(dir, keyPath, certPath)
}

// loadSoon is for a second trafficmcp that starts in the same moment as the first
// one ever: that one is still writing its CA, and both have to use the same.
func loadSoon(dir, keyPath, certPath string) (made *CA, err error) {
	for range 50 {
		if made, err = load(dir, keyPath, certPath); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	return made, err
}

func incomplete(missing, present string) error {
	return fmt.Errorf("the CA is incomplete: %s is missing. Put it back, or delete %s as well to get a new CA (clients then have to trust the new one)", missing, present)
}

func load(dir, keyPath, certPath string) (*CA, error) {
	// This also checks that the key belongs to the certificate.
	pair, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		return nil, fmt.Errorf("load the CA from %s: %w", dir, err)
	}
	if time.Now().After(pair.Leaf.NotAfter) {
		return nil, fmt.Errorf("the CA expired on %s. Delete %s and %s to get a new one (clients then have to trust it)",
			pair.Leaf.NotAfter.Format(time.DateOnly), keyPath, certPath)
	}
	signer, ok := pair.PrivateKey.(crypto.Signer)
	if !ok {
		return nil, fmt.Errorf("the key in %s cannot sign certificates", keyPath)
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	return &CA{
		dir:     dir,
		root:    pair.Leaf, // the only certificate in the file, despite the name
		rootKey: signer,
		leafKey: leafKey,
		leaves:  make(map[string]*tls.Certificate),
	}, nil
}

// CertPath returns the path of the root certificate in PEM format. It holds no
// secret, and is the file to give to clients, as in curl --cacert.
func (c *CA) CertPath() string {
	return filepath.Join(c.dir, certFile)
}

// GetRootCA returns the root certificate.
func (c *CA) GetRootCA() *x509.Certificate {
	return c.root
}

func makePrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	// MkdirAll leaves a folder that already exists as it is, so set the mode too.
	return os.Chmod(dir, 0o700)
}

func exists(path string) (bool, error) {
	_, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}
