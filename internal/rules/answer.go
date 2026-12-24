package rules

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Answer is what a client gets instead of an answer from the server.
type Answer struct {
	Kind   string // mock, file or block
	Status int
	Header http.Header
	Body   []byte
	Note   string // what went wrong, if anything
}

const blockText = "Blocked by a rule of trafficmcp.\n"

// Answer makes the response of a rule that answers requests itself. A blocked
// request gets a 403 and not a broken connection: programs often try again after
// one, and nobody could tell it from a real problem with the network.
func (a *Active) Answer(method string) Answer {
	var out Answer
	switch {
	case a.Actions.Mock != nil:
		m := a.Actions.Mock
		out = Answer{Kind: "mock", Status: m.Status, Header: newHeader(m.Headers), Body: m.content()}
	case a.Actions.MapLocal != nil:
		out = a.Actions.MapLocal.answer()
	default:
		out = Answer{Kind: "block", Status: http.StatusForbidden, Header: newHeader(nil), Body: []byte(blockText)}
	}
	if a.By == Agent {
		// Whatever is in it, a browser must not run it as a part of the website.
		out.Header.Set("Content-Security-Policy", "sandbox; default-src 'none'")
		out.Header.Set("X-Content-Type-Options", "nosniff")
	}
	if out.Header.Get("Date") == "" {
		out.Header.Set("Date", time.Now().UTC().Format(http.TimeFormat))
	}
	if out.Status == http.StatusNoContent || out.Status == http.StatusNotModified {
		out.Body = nil
		return out
	}
	if len(out.Body) > 0 && out.Header.Get("Content-Type") == "" {
		out.Header.Set("Content-Type", TypeOf(out.Body))
	}
	out.Header.Set("Content-Length", strconv.Itoa(len(out.Body)))
	if method == http.MethodHead {
		out.Body = nil // only its length is sent
	}
	return out
}

func newHeader(headers []Header) http.Header {
	out := make(http.Header)
	SetHeaders(out, headers)
	return out
}

// SetHeaders replaces headers. Those that have the same name in the list stay
// next to each other, such as several Set-Cookie.
func SetHeaders(header http.Header, list []Header) {
	for _, h := range list {
		header.Del(h.Name)
	}
	for _, h := range list {
		header.Add(h.Name, h.Value)
	}
}

func (m *MapLocal) answer() Answer {
	data, err := readLocal(m.File)
	if err != nil {
		return Answer{
			Kind: "file", Status: http.StatusBadGateway, Header: newHeader(nil),
			Body: []byte("trafficmcp could not read the file of a rule.\n"),
			Note: fmt.Sprintf("the file %s could not be read: %v", m.File, err),
		}
	}
	out := Answer{Kind: "file", Status: m.Status, Header: newHeader(m.Headers), Body: data}
	if out.Header.Get("Content-Type") == "" {
		if known := fileTypes[strings.ToLower(filepath.Ext(m.File))]; known != "" {
			out.Header.Set("Content-Type", known)
		}
	}
	return out
}

func readLocal(name string) ([]byte, error) {
	if err := checkFile(name); err != nil {
		return nil, err
	}
	file, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(io.LimitReader(file, maxFile)) // it can have grown since
}

// fileTypes are set by hand, because on Windows any program can change what the
// system says about them.
var fileTypes = map[string]string{
	".css": "text/css; charset=utf-8", ".csv": "text/csv; charset=utf-8", ".gif": "image/gif",
	".htm": "text/html; charset=utf-8", ".html": "text/html; charset=utf-8", ".jpeg": "image/jpeg", ".jpg": "image/jpeg",
	".js": "text/javascript; charset=utf-8", ".json": "application/json", ".mjs": "text/javascript; charset=utf-8",
	".pdf": "application/pdf", ".png": "image/png", ".svg": "image/svg+xml", ".txt": "text/plain; charset=utf-8",
	".wasm": "application/wasm", ".webp": "image/webp", ".woff2": "font/woff2", ".xml": "application/xml",
}

// TypeOf guesses the Content-Type of a body.
func TypeOf(data []byte) string {
	if json.Valid(data) {
		return "application/json"
	}
	return http.DetectContentType(data)
}
