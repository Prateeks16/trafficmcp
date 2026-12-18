//go:build !darwin && !linux && !windows

package android

import (
	"errors"
	"os"
)

func lockFile(*os.File) error {
	return errors.New("phone proxy settings are supported on Windows, macOS and Linux")
}
