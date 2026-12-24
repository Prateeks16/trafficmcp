// Package loopback keeps the proxy and the API private to this machine. A
// loopback address, such as 127.0.0.1, can only be reached by programs that
// run on the same machine.
package loopback

import (
	"fmt"
	"net"
	"net/netip"
	"strings"

	"github.com/Prateeks16/trafficmcp/internal/hosts"
)

// AgentHeader marks a request to this machine that an agent has caused. The API
// takes every program on this machine for the user, who can do everything. It
// refuses requests with this header, even if they come from another trafficmcp
// that runs here.
const AgentHeader = "Trafficmcp-Agent"

// Listen opens a TCP port at addr, and refuses any address that other machines
// could reach.
func Listen(addr string) (net.Listener, error) {
	if !IsLoopback(addr) {
		return nil, fmt.Errorf("%q is not a loopback address such as 127.0.0.1:8888, so other machines could connect to it", addr)
	}
	return net.Listen("tcp", addr)
}

// IsLoopback reports whether a host, with or without a port, is this machine.
// It never asks DNS, because an attacker can make any name point to 127.0.0.1.
func IsLoopback(hostport string) bool {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil { // no port
		host = strings.TrimSuffix(strings.TrimPrefix(hostport, "["), "]")
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback()
}

// LeadsHere reports whether connecting to a host, with or without a port, ends at
// this machine. It knows more forms than IsLoopback, which decides what may
// listen: connecting to 0.0.0.0 or [::] also leads here, and so does every name
// that ends in .localhost (RFC 6761).
func LeadsHere(hostport string) bool {
	host := hosts.Name(hostport)
	if IsLoopback(host) || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && IsLocal(ip)
}

// IsLocal is LeadsHere for an address without a name.
func IsLocal(ip netip.Addr) bool {
	ip = ip.Unmap() // Go also writes IPv4 addresses in the form of IPv6
	return ip.IsLoopback() || ip.IsUnspecified()
}
