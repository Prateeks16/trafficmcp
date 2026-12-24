package har

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/body"
	"github.com/Prateeks16/trafficmcp/internal/filter"
	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/secrets"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// Export writes a HAR with secrets masked.
func Export(sessions []store.Session, w io.Writer) error {
	_, err := ExportFiltered(sessions, w, filter.Filter{}, redact.New(nil))
	return err
}

// ExportFiltered writes one entry at a time. A nil redactor requests raw
// values. Match the same URL and error the caller may see in the export.
func ExportFiltered(sessions []store.Session, w io.Writer, f filter.Filter, mask *redact.Redactor) (int, error) {
	const prefix = `{"log":{"version":"1.2","creator":{"name":"trafficmcp","version":"1"},"entries":[` + "\n"
	if _, err := io.WriteString(w, prefix); err != nil {
		return 0, err
	}
	encoder := json.NewEncoder(w)
	count := 0
	for _, s := range sessions {
		mask := mask
		if mask != nil {
			mask = secrets.Mask(s, mask)
			s = secrets.Hide(s, mask)
		}
		if !f.Match(s) {
			continue
		}
		entry, err := newEntry(s, mask)
		if err != nil {
			return count, err
		}
		if count > 0 {
			if _, err := io.WriteString(w, ","); err != nil {
				return count, err
			}
		}
		if err := encoder.Encode(entry); err != nil {
			return count, err
		}
		count++
	}
	_, err := io.WriteString(w, "]}}\n")
	return count, err
}

func newEntry(s store.Session, mask *redact.Redactor) (Entry, error) {
	answered, err := ReadBody(s, false, mask)
	if err != nil {
		return Entry{}, err
	}
	asked, err := ReadBody(s, true, mask)
	if err != nil {
		return Entry{}, err
	}
	content, requestBody := newContent(answered), newContent(asked)

	address := strings.ReplaceAll(s.URL, " ", "%20")
	if s.Method == http.MethodConnect {
		address = "https://" + address + "/"
	}
	requestHeaders := Headers(s.RequestHeader, mask)
	responseHeaders := Headers(s.ResponseHeader, mask)
	request := Request{
		Method: s.Method, URL: address, HTTPVersion: s.Proto,
		Headers: requestHeaders, Cookies: cookies(requestHeaders, true), QueryString: query(address),
		HeadersSize: -1, BodySize: bodySize(s, true),
	}
	if requestBody.Size != 0 {
		request.PostData = &PostData{
			MimeType: requestBody.MimeType, Text: requestBody.Text,
			Encoding: requestBody.Encoding, WireBytes: requestBody.WireBytes,
		}
	}
	status := s.Status
	if s.Error != "" {
		status = 0
	}
	response := Response{
		Status: status, StatusText: http.StatusText(status), HTTPVersion: s.Proto,
		Headers: responseHeaders, Cookies: cookies(responseHeaders, false),
		Content: content, HeadersSize: -1, BodySize: bodySize(s, false),
		RedirectURL: s.ResponseHeader.Get("Location"), Error: s.Error,
	}
	if mask != nil {
		response.RedirectURL = mask.URL(response.RedirectURL)
	}
	duration, receive := milliseconds(s.Duration), milliseconds(s.Receive)
	// HAR requires nonnegative send, wait and receive times. The proxy
	// measures total time and time after the response headers. Wait includes
	// any request setup and upload time that we cannot measure separately.
	timings := Timings{Blocked: -1, DNS: -1, Connect: -1, SSL: -1, Wait: duration - receive, Receive: receive}
	entry := Entry{
		Started: s.Start.UTC(), Time: duration, Request: request, Response: response, Timings: timings,
		ServerIP: s.ServerIP, Connection: s.Connection, Comment: Text(s.Comment, mask), Extras: NewExtras(s, mask),
	}
	if at := s.Breakpoint; at != nil {
		// To wait in a queue is the nearest that the format has to a breakpoint.
		entry.Timings.Blocked = milliseconds(at.Waited)
		entry.Time += entry.Timings.Blocked
	}
	if s.WebSocket != nil {
		addMessages(&entry, s.WebSocket, mask)
	}
	return entry, nil
}

// NewExtras expects a session that secrets.Hide has seen, if there is a mask.
func NewExtras(s store.Session, mask *redact.Redactor) Extras {
	extras := Extras{
		Error: s.Error, TunnelReason: s.TunnelReason,
		Answer: s.Answer, AskedURL: s.AskedURL, Server: s.Server,
		Process: s.Sender.Process().Name,
		Replay:  s.Replay != nil && !s.Replay.ByUser,
		Sent:    s.Replay != nil && s.Replay.ByUser,
	}
	if at := s.Breakpoint; at != nil {
		extras.Paused, extras.Edited = true, at.Edited
		if at.Open {
			extras.Error = "not finished when this file was made"
		}
	}
	for _, use := range s.Rules {
		extras.Rules = append(extras.Rules, store.RuleUse{Name: Text(use.Name, mask), Note: Text(use.Note, mask)})
	}
	if s.Slowed != nil {
		extras.Slowed = &Slowed{Network: Text(s.Slowed.Network, mask), AddedMS: milliseconds(s.Slowed.Added)}
	}
	if w := s.WebSocket; w != nil {
		extras.WebSocket = &WebSocketTotals{
			Sent: w.Sent, Received: w.Received, SentBytes: w.SentBytes, ReceivedBytes: w.ReceivedBytes,
			CloseCode: w.CloseCode, CloseReason: Text(w.CloseReason, mask),
		}
	}
	return extras
}

// Text masks a text, if there is a mask.
func Text(text string, mask *redact.Redactor) string {
	if mask == nil {
		return text
	}
	return mask.Text(text)
}

func milliseconds(d time.Duration) float64 {
	return float64(d) / float64(time.Millisecond)
}

func bodySize(s store.Session, request bool) int64 {
	if request {
		return s.RequestSize
	}
	if s.Status == 0 && !s.Imported {
		return -1
	}
	return s.ResponseSize
}

// Body is a request or response body on its way into a file.
type Body struct {
	Raw     []byte      // as captured
	Data    []byte      // without the compression
	Text    string      // masked and in UTF-8, if this is a text
	IsText  bool        // else only Data counts
	Masked  bool        // Text is not what was captured
	Damaged bool        // the compression cannot be undone, so Data is empty
	Hidden  bool        // Damaged, and nobody may see it: it could be a text with secrets
	Header  http.Header // of the request or response, as it fits Raw
}

// ReadBody reads a body, and masks it if there is a mask.
func ReadBody(s store.Session, request bool, mask *redact.Redactor) (Body, error) {
	raw, err := s.ReadBody(request, -1)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return Body{}, err
	}
	out := Body{Raw: raw, Header: s.BodyHeaders(request)}
	data, decoded, err := body.DecodeData(raw, out.Header)
	if err != nil {
		out.Damaged, out.Hidden = true, mask != nil
		return out, nil
	}
	out.Data, out.Text, out.IsText = data, decoded.Text, decoded.IsText
	if decoded.IsText && mask != nil {
		out.Text = secrets.ForBody(s, request, len(raw), mask).Body(decoded.Text, decoded.MediaType)
		out.Masked = out.Text != decoded.Text
	}
	return out, nil
}

func newContent(b Body) Content {
	data := b.Data
	if b.Damaged {
		data = b.Raw
	}
	out := Content{
		Size: int64(len(data)), WireBytes: b.Damaged,
		MimeType: cmp.Or(b.Header.Get("Content-Type"), "application/octet-stream"),
	}
	if b.Header.Get("Content-Encoding") != "" && !b.Damaged {
		saved := int64(len(data) - len(b.Raw))
		out.Compression = &saved
	}
	switch {
	case b.Hidden:
	case b.IsText:
		out.Text = b.Text
	case len(data) > 0:
		out.Text, out.Encoding = base64.StdEncoding.EncodeToString(data), "base64"
	}
	return out
}

// Headers returns headers by their names, masked if there is a mask.
func Headers(header http.Header, mask *redact.Redactor) []Header {
	out := []Header{}
	for name, values := range header {
		for _, value := range values {
			if mask != nil {
				switch strings.ToLower(name) {
				case "location", "referer", "content-location":
					value = mask.URL(value)
				default:
					value = mask.Header(name, value)
				}
			}
			out = append(out, Header{Name: name, Value: value})
		}
	}
	slices.SortStableFunc(out, func(a, b Header) int { return cmp.Compare(a.Name, b.Name) })
	return out
}

func query(address string) []Parameter {
	out := []Parameter{}
	u, err := url.Parse(address)
	if err != nil {
		return out
	}
	for pair := range strings.SplitSeq(u.RawQuery, "&") {
		if pair == "" {
			continue
		}
		name, value, _ := strings.Cut(pair, "=")
		out = append(out, Parameter{unescape(name), unescape(value)})
	}
	return out
}

func unescape(value string) string {
	if text, err := url.QueryUnescape(value); err == nil {
		return text
	}
	return value
}

func cookies(headers []Header, request bool) []Cookie {
	out := []Cookie{}
	for _, h := range headers {
		switch {
		case request && strings.EqualFold(h.Name, "Cookie"):
			r := &http.Request{Header: http.Header{"Cookie": {h.Value}}}
			for _, cookie := range r.Cookies() {
				out = append(out, Cookie{Name: cookie.Name, Value: cookie.Value})
			}
		case !request && strings.EqualFold(h.Name, "Set-Cookie"):
			c, err := http.ParseSetCookie(h.Value)
			if err == nil {
				cookie := Cookie{Name: c.Name, Value: c.Value, Path: c.Path, Domain: c.Domain, HTTPOnly: c.HttpOnly, Secure: c.Secure}
				if !c.Expires.IsZero() {
					cookie.Expires = &c.Expires
				}
				out = append(out, cookie)
			}
		}
	}
	return out
}
