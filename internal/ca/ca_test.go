package ca

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lqqyt2423/go-mitmproxy/cert"
)

// The proxy needs this interface, so a change that breaks it should fail here.
var _ cert.CA = (*CA)(nil)

func open(t *testing.T, dir string) *CA {
	t.Helper()
	authority, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return authority
}

func getCert(t *testing.T, authority *CA, host string) *tls.Certificate {
	t.Helper()
	leaf, err := authority.GetCert(host)
	if err != nil {
		t.Fatal(err)
	}
	return leaf
}

// trust returns what a client has that loaded the file at CertPath.
func trust(t *testing.T, authority *CA) *x509.CertPool {
	t.Helper()
	pem, err := os.ReadFile(authority.CertPath())
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		t.Fatalf("no certificate in %s", authority.CertPath())
	}
	return roots
}

func isP256(key any) bool {
	public, ok := key.(*ecdsa.PublicKey)
	return ok && public.Curve == elliptic.P256()
}

func TestRoot(t *testing.T) {
	root := open(t, t.TempDir()).GetRootCA()
	now := time.Now()

	if root.Subject.CommonName != "trafficmcp CA" || root.Subject.Organization[0] != "trafficmcp" {
		t.Errorf("subject = %s", root.Subject)
	}
	// Nothing personal may be in there, so the whole text has to fit this pattern.
	pattern := regexp.MustCompile(`^install [0-9a-f]{8} \d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ$`)
	if unit := root.Subject.OrganizationalUnit; len(unit) != 1 || !pattern.MatchString(unit[0]) {
		t.Errorf("organizational unit = %q, want an install ID and a date", unit)
	}
	if !root.IsCA || !root.BasicConstraintsValid || root.MaxPathLen != 0 || !root.MaxPathLenZero {
		t.Errorf("IsCA = %v, MaxPathLen = %d (zero is meant: %v); want a CA with path length 0",
			root.IsCA, root.MaxPathLen, root.MaxPathLenZero)
	}
	if want := x509.KeyUsageCertSign | x509.KeyUsageCRLSign; root.KeyUsage != want {
		t.Errorf("KeyUsage = %b, want %b", root.KeyUsage, want)
	}
	if !isP256(root.PublicKey) {
		t.Errorf("public key is %T, want ECDSA P-256", root.PublicKey)
	}
	if age := now.Sub(root.NotBefore); age < time.Hour || age > time.Hour+time.Minute {
		t.Errorf("NotBefore is %v ago, want one hour", age)
	}
	if want := root.NotBefore.AddDate(2, 0, 0); !root.NotAfter.Equal(want) {
		t.Errorf("NotAfter = %v, want %v", root.NotAfter, want)
	}
}

func TestInstallNamesDiffer(t *testing.T) {
	now := time.Now()
	if installName(now) == installName(now) {
		t.Error("two installs in the same second have the same name")
	}
}

func TestLeafEndsWithRoot(t *testing.T) {
	dir := t.TempDir()
	// A root that has only about a month left, which is less than a leaf gets.
	almostTwoYearsAgo := time.Now().AddDate(-2, 1, 0)
	if err := createRoot(filepath.Join(dir, keyFile), filepath.Join(dir, certFile), almostTwoYearsAgo); err != nil {
		t.Fatal(err)
	}
	authority := open(t, dir)
	leaf := getCert(t, authority, "example.com").Leaf
	if !leaf.NotAfter.Equal(authority.GetRootCA().NotAfter) {
		t.Errorf("leaf ends on %v, root on %v; want the same", leaf.NotAfter, authority.GetRootCA().NotAfter)
	}
}

func TestLeafIsTrusted(t *testing.T) {
	authority := open(t, t.TempDir())
	roots := trust(t, authority)

	longName := strings.Repeat("a", 60) + "." + strings.Repeat("b", 60) + ".example"
	for _, host := range []string{"example.com", "Example.COM", "localhost", longName, "127.0.0.1", "::1"} {
		t.Run(host, func(t *testing.T) {
			leaf := getCert(t, authority, host).Leaf
			// Verify wants ExtKeyUsageServerAuth by default, as clients do. It
			// compares an IP address with the IP addresses of the certificate.
			if _, err := leaf.Verify(x509.VerifyOptions{DNSName: host, Roots: roots}); err != nil {
				t.Error(err)
			}
			if err := leaf.VerifyHostname("other.example"); err == nil {
				t.Error("the certificate is also valid for other.example")
			}
			if !isP256(leaf.PublicKey) || leaf.IsCA {
				t.Errorf("key is %T, IsCA = %v; want ECDSA P-256 and no CA", leaf.PublicKey, leaf.IsCA)
			}
			if days := leaf.NotAfter.Sub(leaf.NotBefore).Hours() / 24; days > 397 {
				t.Errorf("valid for %v days, want at most 397", days)
			}
		})
	}
}

func TestLeafIsCached(t *testing.T) {
	authority := open(t, t.TempDir())
	first := getCert(t, authority, "example.com")
	for _, same := range []string{"example.com", "EXAMPLE.com", "example.com."} {
		if getCert(t, authority, same) != first {
			t.Errorf("GetCert(%q) made a new certificate", same)
		}
	}
	if getCert(t, authority, "other.example") == first {
		t.Error("two hosts got the same certificate")
	}
}

// Asks for more hosts than the cache holds, from many goroutines at once.
func TestSerialsDifferAndCacheIsBounded(t *testing.T) {
	const workers, each = 10, 150
	authority := open(t, t.TempDir())

	var mu sync.Mutex
	serials := make(map[string]bool)
	var wg sync.WaitGroup
	for worker := range workers {
		wg.Go(func() {
			for i := range each {
				leaf, err := authority.GetCert(fmt.Sprintf("host%d-%d.example", worker, i))
				if err != nil {
					t.Error(err)
					return
				}
				mu.Lock()
				serials[leaf.Leaf.SerialNumber.String()] = true
				mu.Unlock()
			}
		})
	}
	wg.Wait()

	if len(serials) != workers*each {
		t.Errorf("%d different serials for %d certificates", len(serials), workers*each)
	}
	if len(authority.leaves) > maxLeaves {
		t.Errorf("the cache holds %d certificates, want at most %d", len(authority.leaves), maxLeaves)
	}
}

func TestOpenAgainLoadsSameRoot(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "new", "folder")
	first := open(t, dir)
	second := open(t, dir)
	if !first.GetRootCA().Equal(second.GetRootCA()) {
		t.Fatal("the second Open made a new root")
	}
	// A client that trusted the root before the restart must still be happy.
	leaf := getCert(t, second, "example.com").Leaf
	if _, err := leaf.Verify(x509.VerifyOptions{DNSName: "example.com", Roots: trust(t, first)}); err != nil {
		t.Error(err)
	}
}

// Two trafficmcp that start together, before there is a CA, must share one.
func TestOpenAtTheSameTime(t *testing.T) {
	for range 20 {
		dir := t.TempDir()
		var made [4]*CA
		var failed [4]error
		var wait sync.WaitGroup
		for i := range made {
			wait.Go(func() { made[i], failed[i] = Open(dir) })
		}
		wait.Wait()
		for i := range made {
			if failed[i] != nil {
				t.Fatal(failed[i])
			}
			if !made[i].GetRootCA().Equal(made[0].GetRootCA()) {
				t.Fatal("they have different roots")
			}
		}
	}
}

func TestOpenRefusesBrokenCA(t *testing.T) {
	write := func(t *testing.T, path, text string) {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	remove := func(t *testing.T, path string) {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct {
		name      string
		breakIt   func(t *testing.T, keyPath, certPath string)
		wantError string
	}{
		{"damaged key", func(t *testing.T, keyPath, _ string) { write(t, keyPath, "not a key") }, "load the CA"},
		{"damaged certificate", func(t *testing.T, _, certPath string) { write(t, certPath, "not a certificate") }, "load the CA"},
		{"missing certificate", func(t *testing.T, _, certPath string) { remove(t, certPath) }, certFile + " is missing"},
		{"missing key", func(t *testing.T, keyPath, _ string) { remove(t, keyPath) }, keyFile + " is missing"},
		{"key of another CA", func(t *testing.T, keyPath, _ string) {
			other := t.TempDir()
			open(t, other)
			key, err := os.ReadFile(filepath.Join(other, keyFile))
			if err != nil {
				t.Fatal(err)
			}
			write(t, keyPath, string(key))
		}, "load the CA"},
		{"expired", func(t *testing.T, keyPath, certPath string) {
			remove(t, keyPath)
			remove(t, certPath)
			if err := createRoot(keyPath, certPath, time.Now().AddDate(-3, 0, 0)); err != nil {
				t.Fatal(err)
			}
		}, "expired"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			open(t, dir)
			keyPath, certPath := filepath.Join(dir, keyFile), filepath.Join(dir, certFile)
			tt.breakIt(t, keyPath, certPath)

			// A missing file reads as nil, so this also notices new files.
			keyBefore, _ := os.ReadFile(keyPath)
			certBefore, _ := os.ReadFile(certPath)
			_, err := Open(dir)
			if err == nil || !strings.Contains(err.Error(), tt.wantError) {
				t.Errorf("error = %v, want one that contains %q", err, tt.wantError)
			}
			keyAfter, _ := os.ReadFile(keyPath)
			certAfter, _ := os.ReadFile(certPath)
			if !bytes.Equal(keyBefore, keyAfter) || !bytes.Equal(certBefore, certAfter) {
				t.Error("Open changed the files of a broken CA")
			}
		})
	}
}

func TestPrivatePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no Unix file modes")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	open(t, dir)

	for path, want := range map[string]os.FileMode{
		dir:                         0o700,
		filepath.Join(dir, keyFile): 0o600,
	} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("mode of %s = %o, want %o", path, got, want)
		}
	}
}
