package process

import (
	"encoding/binary"
	"net/netip"
	"path/filepath"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const patience = 10 * time.Millisecond // At takes about 1 ms, and more after thousands of connections

var getExtendedTCPTable = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")

// tcpTableOwnerPIDConnections asks for all connections with the PIDs of their
// programs, but not for sockets that only listen.
const tcpTableOwnerPIDConnections = 4

// layout says where a row of the table has its parts, in bytes. All of them are
// in network byte order, except the PID.
type layout struct {
	family                                    uint32
	tables                                    *tables
	size                                      int
	addressLength                             int
	local, localPort, remote, remotePort, pid int
}

var (
	// MIB_TCPROW_OWNER_PID and MIB_TCP6ROW_OWNER_PID
	rows4 = layout{family: windows.AF_INET, tables: new(tables), size: 24, addressLength: 4, local: 4, localPort: 8, remote: 12, remotePort: 16, pid: 20}
	rows6 = layout{family: windows.AF_INET6, tables: new(tables), size: 56, addressLength: 16, local: 0, localPort: 20, remote: 24, remotePort: 44, pid: 52}
)

func find(client, server netip.AddrPort, since time.Time) Program {
	rows := rows4
	if client.Addr().Is6() {
		rows = rows6
	}
	table := rows.tables.fresh(rows)
	if len(table) < 4 {
		return Program{}
	}
	count := int(binary.NativeEndian.Uint32(table))
	for table = table[4:]; count > 0 && len(table) >= rows.size; count, table = count-1, table[rows.size:] {
		if rows.address(table, rows.local, rows.localPort) == client && rows.address(table, rows.remote, rows.remotePort) == server {
			return program(binary.NativeEndian.Uint32(table[rows.pid:]), since)
		}
	}
	return Program{}
}

func (l layout) address(row []byte, at, port int) netip.AddrPort {
	address, _ := netip.AddrFromSlice(row[at : at+l.addressLength])
	return netip.AddrPortFrom(address, binary.BigEndian.Uint16(row[port:]))
}

// tables shares one table between all lookups that wait for one. Reading it takes
// 50 ms if there have been thousands of connections in the last minutes.
type tables struct {
	reading sync.Mutex
	size    int // of the last table, in bytes; only for who has reading

	mu   sync.Mutex
	next *table // for those who come before its reading starts
}

type table struct {
	once sync.Once
	rows []byte
}

// fresh returns a table that was read after this call.
func (t *tables) fresh(rows layout) []byte {
	t.mu.Lock()
	if t.next == nil {
		t.next = new(table)
	}
	mine := t.next
	t.mu.Unlock()

	mine.once.Do(func() {
		t.reading.Lock() // until then, more can come
		defer t.reading.Unlock()
		t.mu.Lock()
		t.next = nil
		t.mu.Unlock()
		// With too little room, the system goes through all connections for nothing,
		// and we have to ask again.
		mine.rows = readTable(rows.family, t.size+(32<<10))
		if len(mine.rows) >= 4 {
			t.size = int(binary.NativeEndian.Uint32(mine.rows)) * rows.size
		}
	})
	return mine.rows
}

// readTable returns the table of connections, or nil. room is how large it may be,
// in bytes, before a second try is needed.
func readTable(family uint32, room int) []byte {
	size := uint32(room)
	for range 5 { // it can grow while we ask
		table := make([]byte, size)
		result, _, _ := getExtendedTCPTable.Call(
			uintptr(unsafe.Pointer(&table[0])), uintptr(unsafe.Pointer(&size)), 0, uintptr(family), tcpTableOwnerPIDConnections, 0)
		switch windows.Errno(result) {
		case windows.ERROR_SUCCESS:
			return table
		case windows.ERROR_INSUFFICIENT_BUFFER:
			size += 4 << 10
		default:
			return nil
		}
	}
	return nil
}

func program(pid uint32, since time.Time) Program {
	if pid == 0 {
		return Program{} // its program has closed the connection already
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return Program{}
	}
	defer windows.CloseHandle(handle) // until then, nobody else gets this PID

	// A program that is younger than the connection did not open it. It has the
	// PID of the one that did.
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(handle, &created, &exited, &kernel, &user); err != nil || time.Unix(0, created.Nanoseconds()).After(since) {
		return Program{}
	}
	path := make([]uint16, windows.MAX_LONG_PATH)
	length := uint32(len(path))
	if err := windows.QueryFullProcessImageName(handle, 0, &path[0], &length); err != nil {
		return Program{}
	}
	return Program{Name: filepath.Base(windows.UTF16ToString(path[:length])), PID: int(pid)}
}
