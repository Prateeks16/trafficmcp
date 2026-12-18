// Package atomicfile writes files that are never seen half-written.
package atomicfile

import (
	"errors"
	"os"
	"path/filepath"
)

// Write replaces the file at path in one step. Other programs see the old
// content or the new one, but never a part of it, and that is still true if the
// machine loses power meanwhile. Only the current user can read the file.
func Write(path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name()) // has no effect after the Rename
	_, err = file.Write(data)
	if err := errors.Join(err, file.Sync(), file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
