package process

import (
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const patience = 10 * time.Millisecond // At takes about 1 ms

func find(client, server netip.AddrPort, _ time.Time) Program {
	table := "/proc/net/tcp"
	if client.Addr().Is6() {
		table = "/proc/net/tcp6"
	}
	text, err := os.ReadFile(table)
	if err != nil {
		return Program{}
	}
	inode := socketInode(string(text), client, server)
	if inode == "" && client.Addr().Is4() {
		// A program with an IPv6 socket can use it for IPv4 too.
		text, _ = os.ReadFile("/proc/net/tcp6")
		inode = socketInode(string(text), client, server)
	}
	if inode == "" {
		return Program{}
	}
	return owner("socket:[" + inode + "]")
}

// owner looks for a program with this socket among its open files. The system
// shows us only those of the same user.
func owner(socket string) Program {
	folders, err := os.ReadDir("/proc")
	if err != nil {
		return Program{}
	}
	// New programs are at the end, and most of those that do something are new.
	for i := len(folders) - 1; i >= 0; i-- {
		pid, err := strconv.Atoi(folders[i].Name())
		if err != nil {
			continue
		}
		files := filepath.Join("/proc", folders[i].Name(), "fd")
		open, _ := os.ReadDir(files)
		for _, file := range open {
			link := filepath.Join(files, file.Name())
			if target, _ := os.Readlink(link); target != socket {
				continue
			}
			name := programName(pid)
			// If it still has the socket, the name is not that of another program
			// that got the same PID in between.
			if target, _ := os.Readlink(link); target != socket || name == "" {
				return Program{}
			}
			return Program{Name: name, PID: pid}
		}
	}
	return Program{}
}

func programName(pid int) string {
	path, err := os.Readlink(filepath.Join("/proc", strconv.Itoa(pid), "exe"))
	if err != nil {
		return ""
	}
	return filepath.Base(strings.TrimSuffix(path, " (deleted)")) // after an update, for example
}
