package store

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func recordedBody(st *Store, size int) Session {
	var s Session
	writer := st.Record()
	for offset := 0; offset < size; offset += 32 << 10 {
		writer.Write(bytes.Repeat([]byte{13}, min(32<<10, size-offset)))
	}
	writer.Finish(&s, true)
	s.RequestSize = int64(size)
	return s
}

func TestBodyCaps(t *testing.T) {
	for _, disk := range []bool{false, true} {
		dir := t.TempDir()
		memoryLimit, diskLimit := int64(1<<20), int64(8<<20)
		if disk {
			diskLimit = 4 << 20
		}
		st := NewWithDisk(dir, memoryLimit, diskLimit)
		first := recordedBody(st, 3<<20)
		id := st.Add(first)
		if first.requestFile.path == "" || len(first.RequestBody) != 0 {
			t.Fatal("3 MiB body did not spill")
		}
		keep := recordedBody(st, 500<<10)
		st.Add(keep)
		if keep.requestFile.path != "" || len(keep.RequestBody) != 500<<10 {
			t.Fatal("500 KiB body did not stay in memory")
		}
		if data, err := first.ReadBody(true, -1); err != nil || !bytes.Equal(data, bytes.Repeat([]byte{13}, 3<<20)) {
			t.Fatalf("spilled body: %d bytes, %v", len(data), err)
		}
		n := 500 << 10
		if disk {
			n = 3 << 20
		}
		st.Add(recordedBody(st, n))
		if _, ok := st.Get(id); ok {
			t.Fatalf("oldest session survived: disk cap test = %v", disk)
		}
		if _, err := os.Stat(first.requestFile.path); !os.IsNotExist(err) {
			t.Fatalf("eviction left the body file: %v", err)
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("close left the run directory: %v", err)
		}
	}
}

func TestOpenReplacesStaleDirectoryForCurrentPID(t *testing.T) {
	root := t.TempDir()
	t.Setenv("TMPDIR", root)
	t.Setenv("TMP", root)
	t.Setenv("TEMP", root)
	dir := filepath.Join(root, runPrefix+strconv.Itoa(os.Getpid()))
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	leftover := filepath.Join(dir, "old-body")
	if err := os.WriteFile(leftover, []byte("capture from an earlier run"), 0600); err != nil {
		t.Fatal(err)
	}
	st, err := Open(DefaultMaxBodyBytes, DefaultMaxDisk)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if st.dir != dir {
		t.Fatalf("opened %s, want %s", st.dir, dir)
	}
	if _, err := os.Stat(leftover); !os.IsNotExist(err) {
		t.Fatalf("old body file still exists: %v", err)
	}
}

func TestCleanStaleBodyDirectories(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"trafficmcp-12", "trafficmcp-13", "trafficmcp-not-a-pid", "other-12"} {
		if err := os.Mkdir(filepath.Join(root, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := cleanStale(root, func(pid int) bool { return pid == 12 }); err != nil {
		t.Fatal(err)
	}
	dirs, err := os.ReadDir(root)
	if err != nil || len(dirs) != 3 {
		t.Fatalf("left %v: %v", dirs, err)
	}
	if _, err := os.Stat(filepath.Join(root, "trafficmcp-12")); !os.IsNotExist(err) {
		t.Fatalf("stale directory remains: %v", err)
	}
}
