// Package hosts compares host names with the patterns that the user writes:
// "example.com" for one host, and "*.example.com" for all its subdomains.
package hosts

import (
	"net"
	"strings"
)

// Name returns the host of "host:port" in the form that Match expects: without
// the port, in lower case, and without the dot that may end a full name.
func Name(authority string) string {
	host, _, err := net.SplitHostPort(authority)
	if err != nil {
		host = authority
	}
	return strings.TrimSuffix(strings.ToLower(strings.Trim(host, "[]")), ".")
}

// Match reports whether a host, as Name returns it, fits a pattern. An empty
// pattern fits no host.
func Match(host, pattern string) bool {
	pattern = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(pattern)), ".")
	if suffix, ok := strings.CutPrefix(pattern, "*."); ok {
		return suffix != "" && strings.HasSuffix(host, "."+suffix)
	}
	return pattern != "" && pattern == host
}
