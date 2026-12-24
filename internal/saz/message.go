package saz

import (
	"bytes"
	"errors"
	"net/http"
	"net/textproto"
	"regexp"
	"strconv"
	"strings"

	"github.com/Prateeks16/trafficmcp/internal/body"
)

// readMessage takes a request or a response apart. It is not as strict as package
// http, which is made for connections: the files can come from any program, and
// people edit them.
func readMessage(raw []byte) (firstLine string, header http.Header, body []byte, err error) {
	head, body, err := cutHead(raw)
	if err != nil {
		return "", nil, nil, err
	}
	// A line that starts with a space continues the one before.
	first, others, _ := strings.Cut(string(continued.ReplaceAll(head, []byte(" "))), "\n")
	if firstLine = strings.TrimSpace(first); firstLine == "" {
		return "", nil, nil, errors.New("it does not start with a line of text")
	}
	// All that is kept gets copied. A part of a text keeps all of the text in memory,
	// and a file can have a megabyte of nonsense around a short header.
	header = make(http.Header)
	for line := range strings.Lines(others) {
		name, value := cutHeader(line)
		if name = textproto.CanonicalMIMEHeaderKey(name); name != "" {
			name = strings.Clone(name)
			header[name] = append(header[name], strings.Clone(strings.TrimSpace(value)))
		}
	}
	return firstLine, header, body, nil
}

var continued = regexp.MustCompile(`\r?\n[ \t]+`)

// cutHead splits a message at its first empty line.
func cutHead(raw []byte) (head, body []byte, err error) {
	rest := raw
	for len(rest) > 0 {
		var line string
		end := len(raw) - len(rest)
		if line, rest = cutLine(rest); line == "" && end <= maxHead {
			return raw[:end], rest, nil
		}
		if end > maxHead {
			break
		}
	}
	if len(raw) > maxHead {
		return nil, nil, errors.New("its headers are longer than 1 MB")
	}
	return raw, nil, nil // without a body, the empty line can be missing
}

// cutHeader splits "Name: value". The names in HTTP/2 can start with a colon.
func cutHeader(line string) (name, value string) {
	start := 0
	if strings.HasPrefix(line, ":") {
		start = 1
	}
	end := strings.IndexByte(line[start:], ':')
	if end < 0 {
		return "", "" // not a header
	}
	return strings.TrimSpace(line[:start+end]), line[start+end+1:]
}

// cutLine returns the first line, which can end with "\r\n" or only with "\n", and
// all that comes after it. A very long line is cut, because each file has limits
// for its lines that are lower.
func cutLine(text []byte) (string, []byte) {
	line, rest, _ := bytes.Cut(text, []byte("\n"))
	line = bytes.TrimSuffix(line, []byte("\r"))
	return string(line[:min(len(line), maxHead)]), rest
}

// plainBody returns a body like the store has it: without the chunks in which it
// was sent, but still compressed. With decoded, it is not compressed either,
// although the headers say so.
func plainBody(header http.Header, body []byte) (plain []byte, decoded bool) {
	if strings.Contains(strings.ToLower(header.Get("Transfer-Encoding")), "chunked") {
		if joined, ok := joinChunks(body); ok {
			body = joined
			header.Del("Transfer-Encoding")
		}
	}
	return body, isDecoded(header, body)
}

// isDecoded reports whether a body is no longer compressed although its headers say so.
func isDecoded(header http.Header, data []byte) bool {
	encodings := strings.Split(strings.ToLower(strings.Join(header.Values("Content-Encoding"), ",")), ",")
	last := strings.TrimSpace(encodings[len(encodings)-1])
	if last == "" || last == "identity" || len(data) == 0 {
		return false
	}
	// These two always start with the same bytes.
	switch last {
	case "gzip", "x-gzip":
		return !bytes.HasPrefix(data, []byte{0x1f, 0x8b})
	case "zstd":
		return !bytes.HasPrefix(data, []byte{0x28, 0xb5, 0x2f, 0xfd})
	}
	// The others do not. But compressed data does not look like text.
	return body.Decode(data, http.Header{}).IsText
}

// ownCopy returns a part of a file that does not keep much more than itself in memory.
func ownCopy(data []byte, file int) []byte {
	if len(data) > file/4*3 {
		return data // a copy would only cost more, for a moment
	}
	return bytes.Clone(data)
}

// joinChunks undoes the encoding "chunked". It reports false if the body does not
// look like that, because some programs save it joined already. If only the end
// is missing, it returns what is there.
func joinChunks(body []byte) ([]byte, bool) {
	var joined []byte
	for first := true; len(body) > 0; first = false {
		line, rest := cutLine(body)
		digits, _, _ := strings.Cut(line, ";")
		size, err := strconv.ParseUint(strings.TrimSpace(digits), 16, 31)
		if err != nil {
			return joined, !first
		}
		if size == 0 {
			break // only trailers follow
		}
		data := rest[:min(int(size), len(rest))]
		joined = append(joined, data...)
		// A line end follows the data.
		body = bytes.TrimPrefix(bytes.TrimPrefix(rest[len(data):], []byte("\r")), []byte("\n"))
	}
	return joined, true
}
