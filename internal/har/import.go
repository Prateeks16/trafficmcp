package har

import (
	"bufio"
	"cmp"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/store"
)

// Import reads the exchanges in a HAR.
func Import(r io.Reader) ([]store.Session, error) {
	var sessions []store.Session
	_, err := ReadEntries(r, func(s store.Session) { sessions = append(sessions, s) })
	return sessions, err
}

// ImportResult counts accepted and skipped entries, including in a partial import.
type ImportResult struct {
	Imported        int    `json:"imported"`
	Skipped         int    `json:"skipped"`
	FirstSkipReason string `json:"first_skip_reason,omitempty"`
}

func (r ImportResult) String() string {
	message := fmt.Sprintf("Imported %d entries, skipped %d", r.Imported, r.Skipped)
	if r.FirstSkipReason != "" {
		message += " (" + r.FirstSkipReason + ")"
	}
	return message + "."
}

// ReadEntries skips malformed entries in a valid JSON array. A broken stream
// leaves any entries already visited available to the caller.
func ReadEntries(r io.Reader, visit func(store.Session)) (ImportResult, error) {
	buffered := bufio.NewReader(r)
	if start, _ := buffered.Peek(3); string(start) == "\xef\xbb\xbf" {
		buffered.Discard(3)
	}
	decoder := json.NewDecoder(buffered)
	var result ImportResult
	found := false
	err := objectFields(decoder, func(key string) error {
		if key != "log" {
			return skipValue(decoder)
		}
		return objectFields(decoder, func(key string) error {
			if key != "entries" {
				return skipValue(decoder)
			}
			if found {
				return errors.New("multiple HAR entries arrays")
			}
			found = true
			return readArray(decoder, &result, visit)
		})
	})
	if err != nil {
		return result, err
	}
	if !found {
		return result, errors.New("HAR log.entries is missing")
	}
	if _, err := decoder.Token(); err != io.EOF {
		if err != nil {
			return result, err
		}
		return result, errors.New("unexpected data after HAR log")
	}
	return result, nil
}

func objectFields(d *json.Decoder, field func(string) error) error {
	if err := expect(d, '{'); err != nil {
		return err
	}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return err
		}
		if err := field(key.(string)); err != nil {
			return err
		}
	}
	return expect(d, '}')
}

func readArray(d *json.Decoder, result *ImportResult, visit func(store.Session)) error {
	if err := expect(d, '['); err != nil {
		return err
	}
	for d.More() {
		// Decode the JSON value first so an invalid field cannot stop the array.
		var raw json.RawMessage
		if err := d.Decode(&raw); err != nil {
			return err
		}
		s, err := decodeEntry(raw)
		if err != nil {
			result.Skipped++
			if result.FirstSkipReason == "" {
				result.FirstSkipReason = fmt.Sprintf("entry %d: %v", result.Imported+result.Skipped, err)
			}
			continue
		}
		visit(s)
		result.Imported++
	}
	return expect(d, ']')
}

func expect(d *json.Decoder, want json.Delim) error {
	token, err := d.Token()
	if err != nil {
		return err
	}
	if token != want {
		return fmt.Errorf("expected %q in HAR", want)
	}
	return nil
}

func skipValue(d *json.Decoder) error {
	var ignored json.RawMessage
	return d.Decode(&ignored)
}

func decodeEntry(raw json.RawMessage) (store.Session, error) {
	var e Entry
	if err := json.Unmarshal(raw, &e); err != nil {
		return store.Session{}, errors.New("invalid HAR entry fields")
	}
	return newSession(e)
}

// Restore writes the extras into a session, except for the totals of a WebSocket
// connection. They come from a file, so it takes only what makes sense.
func (x Extras) Restore(s *store.Session) {
	s.Error, s.Rules = x.Error, x.Rules
	s.AskedURL, s.Server = x.AskedURL, x.Server
	switch x.TunnelReason {
	case "":
	case "listed", "auto":
		s.TunnelReason = x.TunnelReason
	default: // agents read this one as our own words
		s.TunnelReason = "imported"
	}
	switch x.Answer {
	case "mock", "file", "block", "manual":
		s.Answer = x.Answer
	}
	if x.Paused {
		s.Breakpoint = new(store.Breakpoint)
		switch x.Edited {
		case "request", "response", "both":
			s.Breakpoint.Edited = x.Edited
		}
	}
	if x.Replay || x.Sent {
		s.Replay = &store.Replay{ByUser: x.Sent} // the IDs in the file mean nothing here
	}
	if x.Slowed != nil && len(x.Slowed.Network) <= maxNetworkName {
		s.Slowed = &store.Slowdown{Network: x.Slowed.Network, Added: duration(x.Slowed.AddedMS)}
	}
	if x.Process != "" && len(x.Process) <= MaxProcessName {
		s.Sender = store.KnownSender(store.Process{Name: x.Process})
	}
}

// MaxProcessName is far above any real name, in bytes.
const MaxProcessName = 300

// maxNetworkName is enough for a name with its numbers, in bytes.
const maxNetworkName = 200

func newSession(e Entry) (store.Session, error) {
	req, res := e.Request, e.Response
	address, err := CheckURL(req.URL)
	if err != nil {
		return store.Session{}, err
	}
	if req.Method == "" {
		return store.Session{}, errors.New("request must have a method")
	}
	s := store.Session{
		Imported: true, Start: e.Started, Duration: duration(e.Time), Receive: duration(e.Timings.Receive),
		Method: req.Method, URL: req.URL, Proto: protocol(req.HTTPVersion), Status: res.Status,
		RequestHeader: headerMap(req.Headers), ResponseHeader: headerMap(res.Headers),
		ResponseSize: res.BodySize, RequestSize: req.BodySize, ServerIP: Address(e.ServerIP), Connection: e.Connection,
		Comment: e.Comment,
	}
	e.Extras.Restore(&s)
	s.Error = cmp.Or(res.Error, e.Error)
	if s.Breakpoint != nil {
		s.Breakpoint.Waited = duration(e.Timings.Blocked)
		s.Duration = max(0, s.Duration-s.Breakpoint.Waited)
	}
	if req.Method == http.MethodConnect {
		s.URL = address.Host
	}
	if req.PostData != nil {
		post := req.PostData
		text := post.Text
		if text == "" && len(post.Params) > 0 && strings.HasPrefix(post.MimeType, "application/x-www-form-urlencoded") {
			values := url.Values{}
			for _, param := range post.Params {
				values.Add(param.Name, param.Value)
			}
			text = values.Encode()
		}
		s.RequestBody, err = payload(text, post.Encoding)
		if err != nil {
			return store.Session{}, fmt.Errorf("request body: %w", err)
		}
		s.RequestDecoded = !post.WireBytes
		setType(s.RequestHeader, post.MimeType)
	}
	s.ResponseBody, err = payload(res.Content.Text, res.Content.Encoding)
	if err != nil {
		return store.Session{}, fmt.Errorf("response body: %w", err)
	}
	s.ResponseDecoded = !res.Content.WireBytes
	setType(s.ResponseHeader, res.Content.MimeType)
	// A server can refuse to open the connection, and then this is a usual answer.
	opened := e.ResourceType == webSocketType && res.Status == http.StatusSwitchingProtocols
	if opened || len(e.Messages) > 0 {
		s.WebSocket, err = readMessages(e)
		if err != nil {
			return store.Session{}, fmt.Errorf("WebSocket message: %w", err)
		}
	}
	if s.RequestSize <= 0 {
		s.RequestSize = int64(len(s.RequestBody))
	}
	if s.ResponseSize <= 0 {
		s.ResponseSize = int64(len(s.ResponseBody))
	}
	return s, nil
}

// Address returns an IP address from a file, or "" if it is none. Chrome writes those of
// IPv6 in brackets.
func Address(text string) string {
	if ip := net.ParseIP(strings.Trim(text, "[]")); ip != nil {
		return ip.String()
	}
	return ""
}

// protocolPattern has room for names such as "h3-Q050" and "http/2+quic/46", and keeps
// free text out of the lists that show the protocol.
var protocolPattern = regexp.MustCompile(`^[A-Za-z0-9./+_-]{1,20}$`)

func protocol(text string) string {
	if protocolPattern.MatchString(text) {
		return text
	}
	return ""
}

// CheckURL reads the URL of an imported request.
func CheckURL(raw string) (*url.URL, error) {
	address, err := url.Parse(raw)
	if err != nil || address.Scheme == "" {
		return nil, errors.New("invalid request URL")
	}
	switch address.Scheme {
	case "http", "https", "ws", "wss":
	default:
		return nil, fmt.Errorf("unsupported URL scheme %q", address.Scheme)
	}
	if address.Hostname() == "" {
		return nil, errors.New("request must have a host")
	}
	return address, nil
}

func duration(ms float64) time.Duration {
	if ms < 0 || ms >= float64(1<<63-1)/float64(time.Millisecond) {
		return 0
	}
	return time.Duration(ms * float64(time.Millisecond))
}

func headerMap(headers []Header) http.Header {
	out := make(http.Header)
	for _, h := range headers {
		out.Add(h.Name, h.Value)
	}
	return out
}

func setType(header http.Header, mime string) {
	if mime != "" && header.Get("Content-Type") == "" {
		header.Set("Content-Type", mime)
	}
}

func payload(text, encoding string) ([]byte, error) {
	switch encoding {
	case "", "text":
		return []byte(text), nil
	case "base64":
		return base64.StdEncoding.DecodeString(text)
	default:
		return nil, fmt.Errorf("unsupported encoding %q", encoding)
	}
}
