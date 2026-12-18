package ca

import (
	"bytes"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/atomicfile"
)

const bundleFile = "trafficmcp-bundle.pem"

// bundleAge is when a bundle is made again, to follow the updates of the system.
const bundleAge = 7 * 24 * time.Hour

// Bundle returns the path of a PEM file that has the root certificates of the
// system and our own. It makes the file if there is none, if it is too old, or
// if it has another CA of ours.
//
// Many programs can be told to use a file of certificates (SSL_CERT_FILE,
// REQUESTS_CA_BUNDLE and so on), but then they use that file instead of their
// own list. With only our CA in it, they could not reach any HTTPS server
// without the proxy, such as the hosts in NO_PROXY. So the file needs both.
func (c *CA) Bundle(systemRoots func() ([][]byte, error)) (string, error) {
	path := filepath.Join(c.dir, bundleFile)
	ours := encodePEM(c.root.Raw)
	fresh, err := isFresh(path, ours, time.Now())
	if fresh || err != nil {
		return path, err
	}

	roots, err := systemRoots()
	if err != nil {
		return "", fmt.Errorf("read the root certificates of the system: %w", err)
	}
	if len(roots) == 0 {
		return "", errors.New("the system has no root certificates, and a bundle without them would break HTTPS")
	}
	// Ours comes first, where isFresh looks for it.
	content := bytes.Clone(ours)
	seen := map[string]bool{string(c.root.Raw): true}
	for _, root := range roots {
		if !seen[string(root)] {
			seen[string(root)] = true
			content = append(content, encodePEM(root)...)
		}
	}
	return path, atomicfile.Write(path, content)
}

func isFresh(path string, ours []byte, now time.Time) (bool, error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if now.Sub(info.ModTime()) > bundleAge {
		return false, nil
	}
	content, err := os.ReadFile(path)
	return bytes.HasPrefix(content, ours), err
}

func encodePEM(der []byte) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}
