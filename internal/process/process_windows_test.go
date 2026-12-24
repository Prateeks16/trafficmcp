package process

import (
	"encoding/binary"
	"testing"

	"golang.org/x/sys/windows"
)

// After the first lookup, one try must be enough, or lookups take twice as long
// when there are thousands of connections.
func TestTableSizeIsRemembered(t *testing.T) {
	listener, client := connected(t)
	defer listener.Close()
	defer client.Close()
	var shared tables
	table := shared.fresh(rows4)
	if len(table) < 4 {
		t.Fatal("no table")
	}
	if want := int(binary.NativeEndian.Uint32(table)) * rows4.size; shared.size != want || want == 0 {
		t.Errorf("remembered %d bytes, want %d", shared.size, want)
	}
	shared.size = 1 << 20
	if table := shared.fresh(rows4); len(table) < 1<<20 {
		t.Errorf("the next table had room for %d bytes", len(table))
	}

	// Too little room is still no problem.
	if table := readTable(windows.AF_INET, 8); len(table) < 4 {
		t.Error("no table without enough room at first")
	}
}
