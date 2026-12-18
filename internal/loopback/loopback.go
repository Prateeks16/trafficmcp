// Package loopback keeps the proxy and the API private to this machine. A
// loopback address, such as 127.0.0.1, can only be reached by programs that
// run on the same machine.
package loopback

import (
	"fmt"
	"net"
	"net/netip"
	"strings"
)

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
