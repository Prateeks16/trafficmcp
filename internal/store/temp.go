package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const runPrefix = "trafficmcp-"

// Open makes a private directory for the files of this process.
func Open(maxMemory, maxDisk int64) (*Store, error) {
	root := os.TempDir()
	currentPID := os.Getpid()
	if err := cleanStale(root, func(pid int) bool { return pid == currentPID || processGone(pid) }); err != nil {
		return nil, err
	}
	dir := filepath.Join(root, runPrefix+strconv.Itoa(currentPID))
	if err := os.Mkdir(dir, 0700); err != nil {
		return nil, fmt.Errorf("create body directory: %w", err)
	}
	return NewWithDisk(dir, maxMemory, maxDisk), nil
}

// NewWithDisk uses an existing private directory, which Close removes.
func NewWithDisk(dir string, maxMemory, maxDisk int64) *Store {
	st := New(maxMemory)
	st.dir, st.maxDisk = dir, maxDisk
	st.writing = make(map[*os.File]struct{})
	return st
}

// TempFile makes a file for something that is needed only for a moment. The caller
// closes and removes it. If the program ends before that, it goes with the others.
func (st *Store) TempFile() (*os.File, error) {
	return os.CreateTemp(st.dir, "temp-")
}

// Close releases retained files and removes the per-run directory.
func (st *Store) Close() error {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.closed = true
	for file := range st.writing {
		file.Close()
	}
	clear(st.writing)
	for len(st.sessions) > 0 {
		st.dropFirst()
	}
	if st.dir == "" {
		return nil
	}
	return os.RemoveAll(st.dir)
}

func cleanStale(root string, gone func(int) bool) error {
	dirs, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, dir := range dirs {
		suffix, ok := strings.CutPrefix(dir.Name(), runPrefix)
		pid, err := strconv.Atoi(suffix)
		if !ok || !dir.IsDir() || err != nil || pid <= 0 || strconv.Itoa(pid) != suffix || !gone(pid) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(root, dir.Name())); err != nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, os.ErrPermission) {
			return fmt.Errorf("remove stale body directory: %w", err)
		}
	}
	return nil
}
