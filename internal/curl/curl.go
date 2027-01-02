// Package curl writes a captured request as a curl command for a POSIX shell,
// such as bash. All parts of a request come from outside, so every one of them
// is quoted, and none can run a command of its own.
package curl

import (
	"net/http"
	"regexp"
	"strings"

	"github.com/Prateeks16/sentreq/internal/shell"
)

// Request is a request without its body. The caller adds the body, because
// there are several ways to pass one to curl.
type Request struct {
	Method  string
	URL     string
	Headers []string // lines like "Accept: */*"
	HasBody bool
}

// curlSetsThese are headers that curl works out by itself. Repeating the old
// values could contradict the new request.
var curlSetsThese = map[string]bool{
	"Connection": true, "Content-Length": true, "Host": true,
	"Proxy-Connection": true, "Transfer-Encoding": true,
	// Callers export the body without compression, or add this header back.
	"Content-Encoding": true,
}

// handshake are the headers that open a WebSocket connection. curl sends its own
// for an address with ws:// or wss://, if it can do that (from version 8.11 on).
var handshake = map[string]bool{
	"Upgrade": true, "Sec-Websocket-Key": true, "Sec-Websocket-Version": true, "Sec-Websocket-Extensions": true,
}

// Skips says that a program which sends the request again makes this header
// itself.
func Skips(name string) bool { return curlSetsThese[name] }

// dots are parts of a path that many programs remove, also with %2e for a dot.
var dots = regexp.MustCompile(`(?i)/(\.|%2e){1,2}(/|$)`)

// HasDots says that a path has "." or ".." in it.
func HasDots(address string) bool {
	address, _, _ = strings.Cut(address, "?")
	return dots.MatchString(address)
}

var compression = regexp.MustCompile(`(?i)\b(gzip|deflate|br|zstd)\b`)

// Words returns the command in pieces: "curl <URL>", and then one option each.
func Words(r Request) []string {
	words := []string{"curl " + shell.Quote(r.URL)}
	if strings.ContainsAny(r.URL, "[]{}") {
		words = append(words, "--globoff") // curl gives these characters a meaning
	}
	if HasDots(r.URL) {
		words = append(words, "--path-as-is") // or it would make /b out of /a/../b
	}
	switch {
	case r.Method == http.MethodHead:
		words = append(words, "--head") // "-X HEAD" would wait for a body
	case r.Method != http.MethodGet || r.HasBody:
		words = append(words, "-X "+shell.Quote(r.Method))
	}

	webSocket := strings.HasPrefix(r.URL, "ws://") || strings.HasPrefix(r.URL, "wss://")
	hasType := false
	for _, line := range r.Headers {
		name, value, _ := strings.Cut(line, ": ")
		if curlSetsThese[name] || (webSocket && handshake[name]) {
			continue
		}
		if name == "Accept-Encoding" && compression.MatchString(value) {
			words = append(words, "--compressed")
			continue
		}
		if value == "" {
			line = name + ";" // how curl wants an empty header
		}
		words = append(words, "-H "+shell.Quote(line))
		hasType = hasType || name == "Content-Type"
	}
	if r.HasBody && !hasType {
		// Without this, curl would claim that the body is a form.
		words = append(words, "-H 'Content-Type:'")
	}
	return words
}

// Join makes one command out of the pieces, with each on a line of its own.
func Join(words []string) string {
	return strings.Join(words, " \\\n  ")
}
