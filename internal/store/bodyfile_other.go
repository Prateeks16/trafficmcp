//go:build !windows

package store

import "os"

func openBodyFile(path string) (*os.File, error) {
	return os.Open(path)
}
