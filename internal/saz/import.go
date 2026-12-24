package saz

import (
	"archive/zip"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/har"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// A small archive can unpack to any size, and can list millions of files. These
// limits are far above what a real one has.
const (
	maxList     = 32 << 20 // bytes of the list of files at the end of the archive
	maxPart     = 128 << 20
	maxMetadata = 1 << 20
	maxHead     = 1 << 20 // the first line and the headers of a message
	maxUnpacked = 4 << 30 // of everything together, see read
)

// Read reads the exchanges in an archive of this size, in the order of their
// numbers. It skips those that make no sense. Nothing is ever written to a file,
// so the names in the archive cannot lead anywhere.
func Read(r io.ReaderAt, size int64, visit func(store.Session)) (har.ImportResult, error) {
	return ReadProtected(context.Background(), r, size, "", visit)
}

// ReadProtected is Read for an archive that can have a password. It stops when ctx ends.
func ReadProtected(ctx context.Context, r io.ReaderAt, size int64, password string, visit func(store.Session)) (har.ImportResult, error) {
	var none har.ImportResult
	limited := &limitedReader{from: r, left: maxList}
	files, err := zip.NewReader(limited, size)
	switch {
	case limited.left < 0:
		return none, errors.New("there are too many files in this archive")
	case err != nil:
		return none, fmt.Errorf("this is not a SAZ file: %w", err)
	}
	limited.off = true // reading the files has limits of its own

	exchanges := group(files.File)
	if len(exchanges) == 0 {
		return none, errors.New("this archive has no requests, such as raw/1_c.txt")
	}
	return readExchanges(ctx, exchanges, maxUnpacked, password, visit)
}

// readExchanges reads no more than left bytes in all.
func readExchanges(ctx context.Context, exchanges []*exchange, left int64, password string, visit func(store.Session)) (har.ImportResult, error) {
	var result har.ImportResult
	for _, e := range exchanges {
		if err := ctx.Err(); err != nil {
			return result, err // nobody wants it any more
		}
		e.left, e.password = &left, password
		s, err := e.session()
		if isProtected(err) || errors.Is(err, errUnpacked) {
			return result, err // it is the same for all that follow
		}
		if err != nil {
			result.Skipped++
			if result.FirstSkipReason == "" {
				result.FirstSkipReason = fmt.Sprintf("request %.40s: %v", e.number, err)
			}
			continue
		}
		visit(s)
		result.Imported++
	}
	return result, nil
}

var (
	errUnpacked = errors.New("this archive has more than 4 GB of data")
	errPart     = errors.New("a file unpacks to more than 128 MB")
)

// limitedReader fails when it has read too much, until it is switched off.
type limitedReader struct {
	from io.ReaderAt
	left int64
	off  bool
}

func (l *limitedReader) ReadAt(data []byte, at int64) (int, error) {
	if l.off {
		return l.from.ReadAt(data, at)
	}
	l.left -= int64(len(data))
	if l.left < 0 {
		return 0, errors.New("too much")
	}
	return l.from.ReadAt(data, at)
}

// exchange is what the archive has about one request.
type exchange struct {
	folder string
	number string
	parts  map[string]*zip.File // by the letter in their names: c, s, m or w
	left   *int64               // how much may still be read, for all exchanges together

	password string
}

var partName = regexp.MustCompile(`^(?:(.*)/)?([0-9]+)_([csmw])\.(?:txt|xml)$`)

// group finds what belongs together. The names differ a bit between programs, so
// it takes any folder, any number of digits, and capital letters.
func group(files []*zip.File) []*exchange {
	found := make(map[string]*exchange)
	for _, file := range files {
		name := strings.ToLower(strings.ReplaceAll(file.Name, `\`, "/"))
		match := partName.FindStringSubmatch(name)
		if match == nil {
			continue
		}
		key := match[1] + "/" + match[2]
		if found[key] == nil {
			found[key] = &exchange{folder: match[1], number: match[2], parts: make(map[string]*zip.File)}
		}
		if found[key].parts[match[3]] == nil {
			found[key].parts[match[3]] = file
		}
	}
	// Without the request, there is nothing to go by.
	maps.DeleteFunc(found, func(_ string, e *exchange) bool { return e.parts["c"] == nil })
	return slices.SortedFunc(maps.Values(found), func(a, b *exchange) int {
		return cmp.Or(cmp.Compare(a.folder, b.folder), compareNumbers(a.number, b.number), cmp.Compare(a.number, b.number))
	})
}

// compareNumbers works for any number of digits.
func compareNumbers(a, b string) int {
	a, b = strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0")
	return cmp.Or(cmp.Compare(len(a), len(b)), cmp.Compare(a, b))
}

// read unpacks a part, or returns nothing if the archive does not have it.
func (e *exchange) read(part string, limit int64) ([]byte, error) {
	file := e.parts[part]
	if file == nil {
		return nil, nil
	}
	// What goes in counts as well as what comes out. A megabyte can unpack to nothing,
	// and any number of files can share it.
	*e.left -= int64(min(file.CompressedSize64, maxUnpacked))
	if *e.left < 0 {
		return nil, errUnpacked
	}
	reader, err := e.open(file)
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	// The archive also says how large the file is, but that can be a lie.
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	*e.left -= int64(len(data))
	switch {
	case *e.left < 0:
		return nil, errUnpacked
	case int64(len(data)) > limit:
		return nil, errPart
	}
	return data, err
}

func (e *exchange) open(file *zip.File) (io.ReadCloser, error) {
	if file.Flags&1 == 0 {
		return file.Open()
	}
	reader, err := decrypt(file, e.password, maxPart)
	return io.NopCloser(reader), err
}

func (e *exchange) session() (store.Session, error) {
	var none store.Session
	about, extra, err := e.metadata()
	if err != nil {
		return none, err
	}
	// The messages come first, because little of them is kept. So the three large
	// parts are never in memory together.
	connection, err := e.webSocket(extra)
	if err != nil {
		return none, err
	}
	asked, err := e.read("c", maxPart)
	if err != nil {
		return none, err
	}
	answered, err := e.read("s", maxPart)
	if err != nil {
		return none, err
	}

	s := store.Session{Imported: true, Connection: extra.Connection, WebSocket: connection}
	extra.Extras.Restore(&s)
	e.addTimes(&s, about.Timers)
	if s.Breakpoint != nil {
		s.Breakpoint.Waited = time.Duration(min(max(extra.WaitedMS, 0), 1e9) * float64(time.Millisecond))
	}
	if err := readRequest(&s, asked, about.bits()&bitHTTPS != 0); err != nil {
		return none, err
	}
	if err := readResponse(&s, answered); err != nil {
		s.Error = cmp.Or(s.Error, err.Error())
	}
	s.RequestBody, s.ResponseBody = ownCopy(s.RequestBody, len(asked)), ownCopy(s.ResponseBody, len(answered))
	s.RequestSize = max(int64(len(s.RequestBody)), min(extra.RequestSize, 1<<60))
	s.ResponseSize = max(int64(len(s.ResponseBody)), min(extra.ResponseSize, 1<<60))

	s.ServerIP = har.Address(about.flag(flagServer))
	if process := processOf(about.flag(flagProcess)); process.Name != "" && len(process.Name) <= har.MaxProcessName {
		s.Sender = store.KnownSender(process)
	}
	if comment := about.flag(flagComment); comment != failedComment+extra.Error {
		s.Comment = comment
	}
	return s, nil
}

func (e *exchange) webSocket(extra notes) (*store.WebSocket, error) {
	if e.parts["w"] == nil {
		return nil, nil
	}
	file, err := e.read("w", maxPart)
	if err != nil {
		return nil, err
	}
	return readWebSocket(file, extra), nil
}

// metadata reads the times and the flags. An exchange is useful without them, so
// it takes what it can read. XML can define short names for long texts, but the
// package for it does not know that, so nothing here can grow.
func (e *exchange) metadata() (metadata, notes, error) {
	var about metadata
	var extra notes
	text, err := e.read("m", maxMetadata)
	if isProtected(err) || errors.Is(err, errUnpacked) {
		return about, extra, err
	}
	decoder := xml.NewDecoder(bytes.NewReader(text))
	decoder.Strict = false
	decoder.CharsetReader = func(_ string, in io.Reader) (io.Reader, error) { return in, nil }
	decoder.Decode(&about) // whatever came before an error is in about
	if json.Unmarshal([]byte(about.flag(flagOurs)), &extra) != nil {
		extra = notes{}
	}
	return about, extra, nil
}

func (e *exchange) addTimes(s *store.Session, t timers) {
	s.Start = firstTime(t.ClientBeginRequest, t.FiddlerBeginRequest, t.ClientDoneRequest)
	if s.Start.IsZero() {
		s.Start = e.parts["c"].Modified // better than the year 1
		return
	}
	end := firstTime(t.ClientDoneResponse, t.ServerDoneResponse)
	s.Duration = max(0, between(s.Start, end))
	s.Receive = min(s.Duration, max(0, between(firstTime(t.GotResponseHeaders, t.ServerBeginResponse), firstTime(t.ServerDoneResponse, t.ClientDoneResponse))))
}

// between is 0 if one of the times is not known.
func between(start, end time.Time) time.Duration {
	if start.IsZero() || end.IsZero() {
		return 0
	}
	return end.Sub(start)
}

func readRequest(s *store.Session, raw []byte, isHTTPS bool) error {
	line, header, body, err := readMessage(raw)
	if err != nil {
		return err
	}
	method, rest, _ := strings.Cut(line, " ")
	address := strings.TrimSpace(rest)
	s.Proto = "HTTP/1.1"
	if at := strings.LastIndex(address, " "); at >= 0 && strings.HasPrefix(strings.ToUpper(address[at+1:]), "HTTP/") {
		if proto := strings.ToUpper(address[at+1:]); protocolPattern.MatchString(proto) {
			s.Proto = strings.Clone(proto)
		}
		address = strings.TrimSpace(address[:at])
	}
	if !methodPattern.MatchString(method) || address == "" {
		return errors.New("its first line is not that of a request")
	}
	// These are copies for the same reason as in readMessage: there can be a megabyte of
	// spaces between them.
	s.Method, s.RequestHeader = strings.Clone(method), header
	s.RequestBody, s.RequestDecoded = plainBody(header, body)
	if method == http.MethodConnect {
		s.URL = strings.Clone(tunnelTarget(address))
		return nil
	}
	// Fiddler writes whole URLs, but others write only what the server got. Then
	// the rest is in the headers, and in those of HTTP/2 that start with ":".
	if strings.HasPrefix(address, "/") || address == "*" {
		scheme := "http"
		if isHTTPS || header.Get(":scheme") == "https" {
			scheme = "https"
		}
		host := cmp.Or(header.Get("Host"), header.Get(":authority"))
		if strings.ContainsAny(host, "/?#@") {
			return errors.New("its Host header has more than a host")
		}
		address = scheme + "://" + host + "/" + strings.TrimPrefix(address, "/")
	}
	target, err := har.CheckURL(address)
	if err != nil {
		return err
	}
	s.URL = strings.Clone(address)
	maps.DeleteFunc(header, func(name string, _ []string) bool { return strings.HasPrefix(name, ":") })
	if hosts := header.Values("Host"); len(hosts) == 1 && strings.EqualFold(hosts[0], target.Host) {
		header.Del("Host") // captured exchanges have it only in the URL as well
	}
	return nil
}

var methodPattern = regexp.MustCompile("^[A-Za-z0-9!#$%&'*+.^_`|~-]{1,100}$")

// protocolPattern keeps free text out of the lists that show the protocol.
var protocolPattern = regexp.MustCompile(`^HTTP/[0-9](\.[0-9])?$`)

// tunnelTarget returns "host:port".
func tunnelTarget(address string) string {
	if u, err := url.Parse(address); err == nil && u.Host != "" {
		return u.Host
	}
	return address
}

func readResponse(s *store.Session, raw []byte) error {
	if len(raw) == 0 {
		return errors.New("the file has no response to this request")
	}
	for {
		line, header, body, err := readMessage(raw)
		if err != nil {
			return fmt.Errorf("the response in the file is not readable: %w", err)
		}
		fields := strings.Fields(line)
		if len(fields) < 2 || !strings.HasPrefix(strings.ToUpper(fields[0]), "HTTP/") {
			return errors.New("the response in the file does not start with a status")
		}
		status, err := strconv.Atoi(fields[1])
		if err != nil || status < 100 || status > 999 {
			return errors.New("the response in the file has no valid status")
		}
		// "100 Continue" comes before the real answer.
		if status < 200 && status != http.StatusSwitchingProtocols && bytes.HasPrefix(body, []byte("HTTP/")) {
			raw = body
			continue
		}
		s.Status, s.ResponseHeader = status, header
		s.ResponseBody, s.ResponseDecoded = plainBody(header, body)
		return nil
	}
}
