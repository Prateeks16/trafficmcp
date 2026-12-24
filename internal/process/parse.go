package process

import (
	"encoding/hex"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// This file reads what Linux and macOS write about connections. It is there on
// every system, so that its tests are too.

// socketInode finds the connection from client to server in /proc/net/tcp or
// tcp6, and returns the number of its socket. A line looks like this:
//
//	1: 0100007F:C350 0100007F:22B8 01 00000000:00000000 00:00000000 00000000 1000 0 43210 ...
func socketInode(table string, client, server netip.AddrPort) string {
	for line := range strings.Lines(table) {
		columns := strings.Fields(line)
		if len(columns) < 10 {
			continue
		}
		local, ok1 := parseHexAddress(columns[1])
		remote, ok2 := parseHexAddress(columns[2])
		// 0 stands for a socket that its program has closed.
		if ok1 && ok2 && local == client && remote == server && columns[9] != "0" {
			return columns[9]
		}
	}
	return ""
}

// parseHexAddress reads "0100007F:22B8", which is 127.0.0.1:8888. Each group of
// four bytes is in the order of the processor, which has the last one first on
// nearly every machine.
func parseHexAddress(text string) (netip.AddrPort, bool) {
	addressPart, portPart, _ := strings.Cut(text, ":")
	bytes, err := hex.DecodeString(addressPart)
	port, err2 := strconv.ParseUint(portPart, 16, 16)
	if err != nil || err2 != nil || len(bytes)%4 != 0 {
		return netip.AddrPort{}, false
	}
	for group := range slices.Chunk(bytes, 4) {
		slices.Reverse(group)
	}
	address, ok := netip.AddrFromSlice(bytes)
	return netip.AddrPortFrom(address.Unmap(), uint16(port)), ok
}

// fromLsof finds the connection in the output of lsof. Each line has one value,
// and its first letter says which. The lines of a program come after its PID.
func fromLsof(output string, client, server netip.AddrPort) Program {
	wanted := client.String() + "->" + server.String()
	var now Program
	for line := range strings.Lines(output) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		switch value := line[1:]; line[0] {
		case 'p':
			pid, _ := strconv.Atoi(value)
			now = Program{PID: pid}
		case 'c':
			now.Name = unescapeLsof(value)
		case 'n':
			if value == wanted && now.PID != 0 && now.Name != "" {
				return now
			}
		}
	}
	return Program{}
}

var lsofEscape = regexp.MustCompile(`\\x[0-9a-f]{2}`)

// unescapeLsof turns "Google\x20Chrome" into "Google Chrome".
func unescapeLsof(name string) string {
	return lsofEscape.ReplaceAllStringFunc(name, func(code string) string {
		value, _ := strconv.ParseUint(code[2:], 16, 8)
		return string([]byte{byte(value)})
	})
}
