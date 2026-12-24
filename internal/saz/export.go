package saz

import (
	"archive/zip"
	"bytes"
	"cmp"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/filter"
	"github.com/Prateeks16/trafficmcp/internal/har"
	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/secrets"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

const (
	contentTypes = `<?xml version="1.0" encoding="utf-8" ?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
		`<Default Extension="htm" ContentType="text/html" />` +
		`<Default Extension="xml" ContentType="application/xml" />` +
		`<Default Extension="txt" ContentType="text/plain" /></Types>`

	indexStart = `<!DOCTYPE html>
<html><head><meta charset="utf-8"><title>Requests</title></head><body>
<table border="1" cellpadding="3">
<tr><th></th><th>#</th><th>Result</th><th>Method</th><th>URL</th><th>Body</th><th>Type</th><th>Program</th></tr>
`
	indexEnd = "</table>\n</body></html>\n"
)

// ExportFiltered writes the sessions that match, like the function of the same name
// in package har: one after the other, and with secrets masked unless mask is nil.
// It returns how many there were.
func ExportFiltered(sessions []store.Session, w io.Writer, f filter.Filter, mask *redact.Redactor) (int, error) {
	archive := &archive{zip: zip.NewWriter(w), digits: max(2, len(strconv.Itoa(len(sessions))))}
	archive.zip.SetComment("Session archive, written by trafficmcp")
	archive.add("[Content_Types].xml", []byte(contentTypes))
	archive.add("raw/", nil) // some readers look for the folder itself
	archive.index.WriteString(indexStart)
	for _, s := range sessions {
		mask := mask
		if mask != nil {
			mask = secrets.Mask(s, mask)
			s = secrets.Hide(s, mask)
		}
		if !f.Match(s) {
			continue
		}
		if err := archive.addSession(s, mask); err != nil {
			return archive.count, err
		}
	}
	archive.index.WriteString(indexEnd)
	archive.add("_index.htm", []byte(archive.index.String()))
	return archive.count, cmp.Or(archive.err, archive.zip.Close())
}

// archive is a file that is being written.
type archive struct {
	zip    *zip.Writer
	digits int // of the numbers, so that the files sort well
	count  int
	index  strings.Builder
	err    error // the first one; add does nothing after it
}

func (a *archive) add(name string, data []byte) {
	if a.err != nil {
		return
	}
	file, err := a.zip.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: time.Now()})
	if err == nil && len(data) > 0 {
		_, err = file.Write(data)
	}
	a.err = err
}

func (a *archive) addSession(s store.Session, mask *redact.Redactor) error {
	request, err := har.ReadBody(s, true, mask)
	if err != nil {
		return err
	}
	response, err := har.ReadBody(s, false, mask)
	if err != nil {
		return err
	}
	a.count++
	number := fmt.Sprintf("raw/%0*d", a.digits, a.count)
	address := addressOf(s)

	asked, askedSize := message(requestLine(s, address), s.RequestHeader, request, s.RequestDecoded, mask)
	if s.Method != http.MethodConnect && s.RequestHeader.Get("Host") == "" {
		// Go keeps this header apart. For Fiddler it has to be there.
		line, rest, _ := bytes.Cut(asked, []byte("\r\n"))
		asked = fmt.Appendf(nil, "%s\r\nHost: %s\r\n%s", line, hostOf(address), rest)
	}
	a.add(number+"_c.txt", asked)

	var answered []byte // stays empty if there was no answer
	answeredSize := 0
	if s.Status != 0 {
		line := fmt.Sprintf("%s %d %s", version(s.Proto), s.Status, http.StatusText(s.Status))
		answered, answeredSize = message(line, s.ResponseHeader, response, s.ResponseDecoded, mask)
	}
	a.add(number+"_s.txt", answered)

	extra := newNotes(s, mask)
	if s.RequestSize != int64(askedSize) {
		extra.RequestSize = s.RequestSize
	}
	if s.ResponseSize != int64(answeredSize) {
		extra.ResponseSize = s.ResponseSize
	}
	about, err := newMetadata(a.count, s, address, extra, har.Text(s.Comment, mask))
	if err != nil {
		return err
	}
	a.add(number+"_m.xml", about)
	if s.WebSocket != nil {
		a.add(number+"_w.txt", messages(s.WebSocket, extra.WebSocket, mask))
	}
	a.addToIndex(number, address, s)
	return a.err
}

// message returns a request or a response as text, and the size of its body. If that
// came decoded from another file, the headers say more than is true.
func message(firstLine string, header http.Header, b har.Body, decoded bool, mask *redact.Redactor) ([]byte, int) {
	data := b.Raw
	switch {
	case b.Hidden:
		data = nil
	case b.Masked:
		data = []byte(b.Text)
		header = headerForText(header, len(data))
	case decoded:
		header = headerForText(header, len(data))
	}
	var out bytes.Buffer
	out.WriteString(firstLine + "\r\n")
	for _, h := range har.Headers(header, mask) {
		// A space in front would make it a part of the line before.
		if name := strings.TrimSpace(oneLine(h.Name)); name != "" {
			fmt.Fprintf(&out, "%s: %s\r\n", name, oneLine(h.Value))
		}
	}
	out.WriteString("\r\n")
	out.Write(data)
	return out.Bytes(), len(data)
}

// headerForText returns headers that fit a body which is no longer compressed, and
// has another length than the captured one.
func headerForText(header http.Header, length int) http.Header {
	header = header.Clone()
	header.Del("Content-Encoding")
	header.Del("Transfer-Encoding")
	if header.Get("Content-Length") != "" && length > 0 {
		header.Set("Content-Length", strconv.Itoa(length))
	}
	if media, params, err := mime.ParseMediaType(header.Get("Content-Type")); err == nil && params["charset"] != "" {
		params["charset"] = "utf-8"
		header.Set("Content-Type", mime.FormatMediaType(media, params))
	}
	return header
}

// oneLine keeps a text from an imported file from looking like several headers.
func oneLine(text string) string { return lineEnds.Replace(text) }

var lineEnds = strings.NewReplacer("\r", " ", "\n", " ", "\x00", " ")

// addressOf returns the URL as Fiddler writes it: a WebSocket connection starts as
// a usual request, and a tunnel has only a host and a port.
func addressOf(s store.Session) string {
	address := strings.ReplaceAll(oneLine(s.URL), " ", "%20")
	if rest, found := strings.CutPrefix(address, "ws"); found && (strings.HasPrefix(rest, "://") || strings.HasPrefix(rest, "s://")) {
		return "http" + rest
	}
	return address
}

func requestLine(s store.Session, address string) string {
	method := strings.Join(strings.Fields(oneLine(s.Method)), "")
	return method + " " + address + " " + version(s.Proto)
}

func hostOf(address string) string {
	if u, err := url.Parse(address); err == nil {
		return u.Host
	}
	return ""
}

// version returns a protocol as it is written in the first line. Browsers have
// names of their own for some in HAR files, such as "h2".
func version(proto string) string {
	proto = strings.Join(strings.Fields(strings.ToUpper(proto)), "")
	switch {
	case proto == "H2":
		return "HTTP/2.0"
	case proto == "H3":
		return "HTTP/3.0"
	case strings.HasPrefix(proto, "HTTP/"):
		return proto
	}
	return "HTTP/1.1"
}

func newNotes(s store.Session, mask *redact.Redactor) notes {
	extra := notes{Extras: har.NewExtras(s, mask), Connection: s.Connection}
	if s.Breakpoint != nil {
		extra.WaitedMS = float64(s.Breakpoint.Waited) / float64(time.Millisecond)
	}
	if s.WebSocket != nil {
		extra.MessageSizes = make(map[int]int64)
		for i, m := range s.WebSocket.Messages {
			if int64(len(m.Data)) < m.Size {
				extra.MessageSizes[i] = m.Size
			}
		}
	}
	return extra
}

func newMetadata(number int, s store.Session, address string, extra notes, comment string) ([]byte, error) {
	bits := 0
	if strings.HasPrefix(address, "https:") {
		bits |= bitHTTPS
	}
	if s.Method == http.MethodConnect {
		bits |= bitTunnel
	}
	if s.WebSocket != nil {
		bits |= bitWebSocket
	}
	end := s.Start.Add(s.Duration)
	about := metadata{SID: strconv.Itoa(number), BitFlags: strconv.FormatInt(int64(bits), 16), Timers: timers{
		ClientBeginRequest: formatTime(s.Start), ClientDoneRequest: formatTime(s.Start), FiddlerBeginRequest: formatTime(s.Start),
		ServerBeginResponse: formatTime(end.Add(-s.Receive)), GotResponseHeaders: formatTime(end.Add(-s.Receive)),
		ServerDoneResponse: formatTime(end), ClientDoneResponse: formatTime(end),
	}}
	if process := s.Sender.Process(); process.Name != "" {
		about.Flags = append(about.Flags, flag{flagProcess, fmt.Sprintf("%s:%d", process.Name, process.PID)})
	}
	if s.ServerIP != "" {
		about.Flags = append(about.Flags, flag{flagServer, s.ServerIP})
	}
	if comment == "" && extra.Error != "" {
		comment = failedComment + extra.Error // so that people see it in Fiddler too
	}
	if comment != "" {
		about.Flags = append(about.Flags, flag{flagComment, comment})
	}
	ours, err := json.Marshal(extra)
	if err != nil {
		return nil, err
	}
	about.Flags = append(about.Flags, flag{flagOurs, string(ours)})
	text, err := xml.MarshalIndent(about, "", "  ")
	return append([]byte(xml.Header), text...), err
}

// failedComment is in front of an error in the place of a comment.
const failedComment = "Failed: "

func (a *archive) addToIndex(number, address string, s store.Session) {
	media, _, _ := strings.Cut(s.ResponseHeader.Get("Content-Type"), ";")
	fmt.Fprintf(&a.index, `<tr><td><a href="%[1]s_c.txt">C</a> <a href="%[1]s_s.txt">S</a> <a href="%[1]s_m.xml">M</a></td>`, number)
	cells := []string{
		strconv.Itoa(a.count), strconv.Itoa(s.Status), s.Method, address,
		strconv.FormatInt(s.ResponseSize, 10), media, s.Sender.Process().Name,
	}
	for _, cell := range cells {
		a.index.WriteString("<td>" + html.EscapeString(cell) + "</td>")
	}
	a.index.WriteString("</tr>\n")
}
