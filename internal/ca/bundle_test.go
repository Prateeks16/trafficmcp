package ca

import (
	"encoding/pem"
	"errors"
	"os"
	"testing"
	"time"
)

// countRoots returns how many certificates a PEM file has.
func countRoots(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for block, rest := pem.Decode(data); block != nil; block, rest = pem.Decode(rest) {
		count++
	}
	return count
}

func TestBundle(t *testing.T) {
	dir := t.TempDir()
	authority := open(t, dir)
	other := open(t, t.TempDir()).root.Raw
	another := open(t, t.TempDir()).root.Raw

	calls := 0
	roots := [][]byte{other}
	system := func() ([][]byte, error) { calls++; return roots, nil }
	check := func(when string, authority *CA, wantCalls, wantCount int) string {
		t.Helper()
		path, err := authority.Bundle(system)
		if err != nil {
			t.Fatalf("%s: %v", when, err)
		}
		if got := countRoots(t, path); calls != wantCalls || got != wantCount {
			t.Errorf("%s: read the system %d times, %d certificates; want %d and %d", when, calls, got, wantCalls, wantCount)
		}
		return path
	}

	path := check("first time", authority, 1, 2)
	// One copy of each is enough, also of ours, which the system may trust too.
	roots = [][]byte{other, another, other, authority.root.Raw}
	check("still fresh", authority, 1, 2)
	old := time.Now().Add(-bundleAge - time.Minute)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	check("too old", authority, 2, 3)

	for _, name := range []string{authority.CertPath(), dir + "/" + keyFile} {
		if err := os.Remove(name); err != nil {
			t.Fatal(err)
		}
	}
	// The old one is still in there, because this system trusts it.
	check("after the CA has changed", open(t, dir), 3, 4)
}

func TestBundleNeedsSystemRoots(t *testing.T) {
	authority := open(t, t.TempDir())
	for name, system := range map[string]func() ([][]byte, error){
		"error":    func() ([][]byte, error) { return nil, errors.New("no access") },
		"no roots": func() ([][]byte, error) { return nil, nil },
	} {
		if _, err := authority.Bundle(system); err == nil {
			t.Errorf("%s: no error", name)
		}
		if _, err := os.Stat(authority.dir + "/" + bundleFile); err == nil {
			t.Errorf("%s: there is a bundle now", name)
		}
	}
}
