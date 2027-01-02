package api

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"unicode"
	"unicode/utf8"

	"github.com/Prateeks16/sentreq/internal/codegen"
	"github.com/Prateeks16/sentreq/internal/curl"
	"github.com/Prateeks16/sentreq/internal/shell"
	"github.com/Prateeks16/sentreq/internal/store"
	"github.com/Prateeks16/sentreq/internal/summary"
)

// This file returns sessions in forms that other programs can use: the exact
// bytes of a body, and a curl command.

func (u *ui) serveRawBody(w http.ResponseWriter, r *http.Request) {
	part := r.PathValue("part")
	if part != "request" && part != "response" {
		http.Error(w, "the last part of the path must be request or response", http.StatusNotFound)
		return
	}
	if r.URL.Query().Get("raw") != "1" {
		http.Error(w, "add ?raw=1 to get the bytes as captured; the decoded text is in /api/sessions/{id}", http.StatusBadRequest)
		return
	}
	s, ok := findSession(w, r, u.store)
	if !ok {
		return
	}

	body, size, err := s.OpenBody(part == "request")
	if err != nil {
		http.Error(w, "captured body is no longer available", http.StatusNotFound)
		return
	}
	defer body.Close()
	header := s.BodyHeaders(part == "request")
	// Never send the original type. A captured page would otherwise open as a
	// page of ours, and its scripts could read everything else.
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", fileName(s.ID, part, header)))
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	io.Copy(w, body)
}

// serveCode returns a program that repeats the request, with all its secrets.
func (u *ui) serveCode(w http.ResponseWriter, r *http.Request) {
	s, ok := findSession(w, r, u.store)
	if !ok {
		return
	}
	if s.Method == http.MethodConnect {
		http.Error(w, errNothingSent.Error(), http.StatusConflict)
		return
	}
	request := codegen.Request{Method: s.Method, URL: s.URL}
	for _, h := range sortedHeaders(s.RequestHeader) {
		request.Headers = append(request.Headers, h.Name+": "+h.Value)
	}
	if s.RequestSize > 0 {
		encodings := s.BodyHeaders(true).Values("Content-Encoding")
		data, err := s.ReadBody(true, maxInlineBody+1)
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		if len(encodings) == 0 && fitsInCommand(data) && (s.RequestDecoded || int64(len(data)) >= s.RequestSize) {
			request.Body = string(data)
		} else {
			request.Encodings = encodings
			request.BodyFile = fileName(s.ID, "request", s.BodyHeaders(true))
			request.BodyFrom = fmt.Sprintf("http://%s/api/sessions/%d/body/request?raw=1", r.Host, s.ID)
		}
	}
	code, err := codegen.Write(r.PathValue("language"), request)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprint(w, code)
}

var errNothingSent = errors.New("the connection failed before the request was sent, so there is nothing to repeat")

var simpleWord = regexp.MustCompile(`^[a-z0-9]{1,8}$`)

// fileName returns a name like "12-response.json", or "12-response.json.gzip"
// for a compressed body. The server chose both endings, so check them.
func fileName(id uint64, part string, header http.Header) string {
	name := fmt.Sprintf("%d-%s", id, part)
	if kind := summary.Type(header.Get("Content-Type")); simpleWord.MatchString(kind) {
		name += "." + kind
	} else {
		name += ".bin"
	}
	if encoding := header.Get("Content-Encoding"); simpleWord.MatchString(encoding) {
		name += "." + encoding
	}
	return name
}

func (u *ui) serveCurl(w http.ResponseWriter, r *http.Request) {
	s, ok := findSession(w, r, u.store)
	if !ok {
		return
	}
	command, err := curlCommand(s, "http://"+r.Host)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprintln(w, command)
}

// maxInlineBody is the longest body that becomes part of the command, in bytes.
// Windows allows 32,767 characters for a whole command.
const maxInlineBody = 20_000

// curlCommand returns a command that repeats the request, with all its secrets.
// A body that does not fit into a command comes from this API, through a pipe.
func curlCommand(s store.Session, apiURL string) (string, error) {
	if s.Method == http.MethodConnect {
		return "", errNothingSent
	}
	request := curl.Request{Method: s.Method, URL: s.URL, HasBody: s.RequestSize > 0}
	for _, h := range sortedHeaders(s.RequestHeader) {
		request.Headers = append(request.Headers, h.Name+": "+h.Value)
	}
	words := curl.Words(request)
	if !request.HasBody {
		return curl.Join(words), nil
	}

	encodings := s.BodyHeaders(true).Values("Content-Encoding")
	data, err := s.ReadBody(true, maxInlineBody+1)
	if err != nil {
		return "", err
	}
	if len(encodings) == 0 && fitsInCommand(data) && (s.RequestDecoded || int64(len(data)) >= s.RequestSize) {
		// Not --data-binary here: with that, a body that starts with "@" would
		// make curl send a file of the user instead.
		words = append(words, "--data-raw "+shell.Quote(string(data)))
		return curl.Join(words), nil
	}
	for _, encoding := range encodings {
		words = append(words, "-H "+shell.Quote("Content-Encoding: "+encoding))
	}
	words = append(words, "--data-binary @-")
	source := fmt.Sprintf("%s/api/sessions/%d/body/request?raw=1", apiURL, s.ID)
	return "curl -sS " + shell.Quote(source) + " |\n" + curl.Join(words), nil
}

// fitsInCommand reports whether a body can be pasted into a terminal. Control
// characters cannot: a terminal acts on them, even inside quotes. With the
// right ones, a body could end the paste and type a command of its own.
func fitsInCommand(data []byte) bool {
	return len(data) <= maxInlineBody && utf8.Valid(data) &&
		!bytes.ContainsFunc(data, func(r rune) bool {
			return unicode.IsControl(r) && r != '\n' && r != '\t'
		})
}
