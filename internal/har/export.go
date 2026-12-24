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
		mask := maskFor(s, mask)
		if mask != nil {
			s.URL, s.AskedURL, s.Error = mask.URL(s.URL), mask.URL(s.AskedURL), mask.Text(s.Error)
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

// maskFor also masks what the answer to a replay repeats, see store.Replay.
func maskFor(s store.Session, mask *redact.Redactor) *redact.Redactor {
	if mask == nil || s.Replay == nil {
		return mask
	}
	return mask.With(s.Replay.Secrets)
}

func newEntry(s store.Session, mask *redact.Redactor) (Entry, error) {
	content, err := archiveBody(s, false, mask)
	if err != nil {
		return Entry{}, err
	}
	requestBody, err := archiveBody(s, true, mask)
	if err != nil {
		return Entry{}, err
	}

	address := strings.ReplaceAll(s.URL, " ", "%20")
	if s.Method == http.MethodConnect {
		address = "https://" + address + "/"
	}
	requestHeaders := headers(s.RequestHeader, mask)
	responseHeaders := headers(s.ResponseHeader, mask)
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
		ServerIP: s.ServerIP, Connection: s.Connection, Error: s.Error, TunnelReason: s.TunnelReason,
	}
	if at := s.Breakpoint; at != nil {
		// To wait in a queue is the nearest that the format has to a breakpoint.
		entry.Paused = true
		entry.Edited, entry.Timings.Blocked = at.Edited, milliseconds(at.Waited)
		entry.Time += entry.Timings.Blocked
		if at.Open {
			entry.Error = "not finished when this file was made"
		}
	}
	entry.Answer, entry.AskedURL, entry.Server = s.Answer, s.AskedURL, s.Server
	entry.Replay = s.Replay != nil && !s.Replay.ByUser
	entry.Sent = s.Replay != nil && s.Replay.ByUser
	for _, use := range s.Rules {
		if mask != nil {
			use = store.RuleUse{Name: mask.Text(use.Name), Note: mask.Text(use.Note)}
		}
		entry.Rules = append(entry.Rules, use)
	}
	if s.WebSocket != nil {
		addMessages(&entry, s.WebSocket, mask)
	}
	return entry, nil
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

func archiveBody(s store.Session, request bool, mask *redact.Redactor) (Content, error) {
	raw, err := s.ReadBody(request, -1)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return Content{}, err
	}
	header := s.BodyHeaders(request)
	contentType := cmp.Or(header.Get("Content-Type"), "application/octet-stream")
	data, decoded, decodeErr := body.DecodeData(raw, header)
	out := Content{Size: int64(len(data)), MimeType: contentType}
	if decodeErr != nil {
		data = raw
		out.Size = int64(len(raw))
		out.WireBytes = true
		if mask != nil {
			// An unknown encoding could conceal text that needs masking.
			return out, nil
		}
	}
	if header.Get("Content-Encoding") != "" && decodeErr == nil {
		saved := int64(len(data) - len(raw))
		out.Compression = &saved
	}
	if decoded.IsText {
		out.Text = decoded.Text
		if mask != nil {
			out.Text = mask.Body(out.Text, decoded.MediaType)
		}
	} else if len(data) > 0 {
		out.Text = base64.StdEncoding.EncodeToString(data)
		out.Encoding = "base64"
	}
	return out, nil
}

func headers(header http.Header, mask *redact.Redactor) []Header {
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
