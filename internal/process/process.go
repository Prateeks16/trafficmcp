// Package process finds out which program on this machine opened a connection.
// It asks the operating system, without special rights. What it cannot find out
// stays empty: a missing name is better than a wrong one.
package process

import (
	"net"
	"net/netip"
	"time"
)

// Program is a running program. The zero value means that it is not known.
type Program struct {
	Name string // of its file, without the folder, such as node.exe
	PID  int
}

// Patience is how long it is worth to keep a program waiting, so that it does not
// end before we know its name. Usually it does not have to wait at all, because
// its request takes longer than At.
const Patience = patience

// At returns the program that has a connection from client to server. since is a
// time at which the connection was there already.
//
// Ask as early as possible. When the program has ended, nobody knows any more
// what it was, and another program can get its PID. The implementations take care
// that a name never belongs to such a successor.
func At(client, server net.Addr, since time.Time) Program {
	from, okFrom := addrPort(client)
	to, okTo := addrPort(server)
	if !okFrom || !okTo {
		return Program{}
	}
	return find(from, to, since)
}

func addrPort(address net.Addr) (netip.AddrPort, bool) {
	tcp, ok := address.(*net.TCPAddr)
	if !ok {
		return netip.AddrPort{}, false
	}
	// An IPv4 address can be written as an IPv6 one, such as ::ffff:127.0.0.1.
	plain := netip.AddrPortFrom(tcp.AddrPort().Addr().Unmap().WithZone(""), uint16(tcp.Port))
	return plain, plain.IsValid()
}
