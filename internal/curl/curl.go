// Package curl writes a captured request as a curl command for a POSIX shell,
// such as bash. All parts of a request come from outside, so every one of them
// is quoted, and none can run a command of its own.
package curl

import (
	"net/http"
	"regexp"
	"strings"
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

var compression = regexp.MustCompile(`(?i)\b(gzip|deflate|br|zstd)\b`)

// Words returns the command in pieces: "curl <URL>", and then one option each.
func Words(r Request) []string {
	words := []string{"curl " + Quote(r.URL)}
	if strings.ContainsAny(r.URL, "[]{}") {
		words = append(words, "--globoff") // curl gives these characters a meaning
	}
	switch {
	case r.Method == http.MethodHead:
		words = append(words, "--head") // "-X HEAD" would wait for a body
	case r.Method != http.MethodGet || r.HasBody:
		words = append(words, "-X "+Quote(r.Method))
	}

	hasType := false
	for _, line := range r.Headers {
		name, value, _ := strings.Cut(line, ": ")
		if curlSetsThese[name] {
			continue
		}
		if name == "Accept-Encoding" && compression.MatchString(value) {
			words = append(words, "--compressed")
			continue
		}
		if value == "" {
			line = name + ";" // how curl wants an empty header
		}
		words = append(words, "-H "+Quote(line))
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

var harmlessWord = regexp.MustCompile(`^[A-Za-z0-9_./:@%+=,-]+$`)

// Quote makes text one word for a POSIX shell. Nothing has a meaning inside
// single quotes, except for the quote that ends them.
func Quote(text string) string {
	if harmlessWord.MatchString(text) {
		return text
	}
	return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'"
}
