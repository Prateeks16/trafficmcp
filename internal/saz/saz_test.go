package saz

import (
	"archive/zip"
	"bytes"
	"cmp"
	"compress/gzip"
	"compress/zlib"
	"io"
	"net/http"
	"path"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/andybalholm/brotli"

	"github.com/Prateeks16/trafficmcp/internal/body"
	"github.com/Prateeks16/trafficmcp/internal/filter"
	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

var start = time.Date(2026, 12, 24, 10, 30, 0, 123_456_700, time.FixedZone("", 3600))

// file is one in an archive. The order matters to some tests.
type file struct{ name, text string }

func pack(t testing.TB, files ...file) []byte {
	t.Helper()
	var out bytes.Buffer
	w := zip.NewWriter(&out)
	for _, f := range files {
		part, err := w.CreateHeader(&zip.FileHeader{Name: f.name, Method: zip.Deflate, Modified: start})
		if err != nil {
			t.Fatal(err)
		}
		io.WriteString(part, f.text)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func unpack(t *testing.T, archive []byte) map[string]string {
	t.Helper()
	r, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		t.Fatal(err)
	}
	files := make(map[string]string)
	for _, f := range r.File {
		part, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		text, err := io.ReadAll(part)
		if err != nil {
			t.Fatal(err)
		}
		files[f.Name] = string(text)
	}
	return files
}

func readAll(t testing.TB, archive []byte) []store.Session {
	t.Helper()
	var sessions []store.Session
	result, err := Read(bytes.NewReader(archive), int64(len(archive)), func(s store.Session) { sessions = append(sessions, s) })
	if err != nil || result.Skipped > 0 || result.Imported != len(sessions) {
		t.Fatalf("%v %v", result, err)
	}
	return sessions
}

func export(t *testing.T, mask *redact.Redactor, sessions ...store.Session) []byte {
	t.Helper()
	var out bytes.Buffer
	count, err := ExportFiltered(sessions, &out, filter.Filter{}, mask)
	if err != nil || count != len(sessions) {
		t.Fatalf("%d of %d sessions, %v", count, len(sessions), err)
	}
	return out.Bytes()
}

func compressed(text string) []byte {
	var out bytes.Buffer
	w := gzip.NewWriter(&out)
	io.WriteString(w, text)
	w.Close()
	return out.Bytes()
}

func samples() []store.Session {
	gzipped := compressed(`{"password":"hunter2-and-more"}`)
	webSocket := store.NewWebSocket(slices.Values([]store.Message{
		{Time: start, FromClient: true, Size: 5, Data: []byte("hello")},
		{Time: start.Add(time.Second), Binary: true, Size: 3, Data: []byte{0, 0xff, 1}},
		{Time: start.Add(2 * time.Second), Size: 100_000, Data: bytes.Repeat([]byte("x"), store.MaxMessage)},
		{Time: start.Add(3 * time.Second), FromClient: true, Size: 200, Data: bytes.Repeat([]byte("y"), 200)},
	}))
	webSocket.Received, webSocket.ReceivedBytes = 50, 200_000
	webSocket.CloseCode, webSocket.CloseReason = 1000, "bye"
	sessions := []store.Session{
		{
			Duration: 35 * time.Millisecond, Receive: 3 * time.Millisecond, Connection: "17", ServerIP: "192.0.2.1",
			Method: "POST", URL: "https://example.test/path?q=1&token=t0ken-in-the-url", Proto: "HTTP/2.0", Status: 201,
			RequestHeader:  http.Header{"Content-Type": {"application/json"}, "X-Check": {"two", "one"}, "Authorization": {"Bearer s3cret-of-the-header"}},
			ResponseHeader: http.Header{"Content-Type": {"application/json"}, "Content-Encoding": {"gzip"}, "Content-Length": {"55"}},
			RequestBody:    []byte(`{"name":"Ada"}`), ResponseBody: gzipped,
			Sender: store.KnownSender(store.Process{Name: "node.exe", PID: 1234}), Comment: `why "this" <fails>`,
		},
		{
			Method: "GET", URL: "http://a.test:8080/", Proto: "HTTP/1.1", Status: 200, Answer: "mock", Rules: []store.RuleUse{{Name: "mock it", Note: "a note"}},
			ResponseHeader: http.Header{"Content-Type": {"image/png"}}, ResponseBody: []byte("\x89PNG\r\n\r\n\x00\xff"),
			AskedURL: "http://b.test/", Replay: &store.Replay{ByUser: true}, Breakpoint: &store.Breakpoint{Waited: 2 * time.Second, Edited: "both"},
		},
		{Method: "GET", URL: "https://down.test/", Proto: "HTTP/1.1", Error: "no such host"},
		{Method: "GET", URL: "https://broken.test/", Proto: "HTTP/1.1", Status: 200, ResponseBody: []byte("half"), ResponseSize: 9, Error: "connection reset"},
		{Method: "CONNECT", URL: "tunnel.test:443", Proto: "HTTP/1.1", Status: 200, RequestSize: 100, ResponseSize: 2000, TunnelReason: "listed"},
		{
			Method: "GET", URL: "https://a.test/live", Proto: "HTTP/1.1", Status: 101, WebSocket: webSocket,
			RequestHeader: http.Header{"Upgrade": {"websocket"}},
		},
	}
	for i := range sessions {
		s := &sessions[i]
		s.Start = start
		s.RequestSize, s.ResponseSize = max(s.RequestSize, int64(len(s.RequestBody))), max(s.ResponseSize, int64(len(s.ResponseBody)))
		for _, header := range []*http.Header{&s.RequestHeader, &s.ResponseHeader} {
			if *header == nil && s.Status != 0 || header == &s.RequestHeader && *header == nil {
				*header = http.Header{}
			}
		}
	}
	return sessions
}

// What goes out comes in again. That includes what Fiddler does not know.
func TestRoundTrip(t *testing.T) {
	want := samples()
	got := readAll(t, export(t, nil, want...))
	if len(got) != len(want) {
		t.Fatalf("%d sessions, want %d", len(got), len(want))
	}
	for i := range want {
		g, w := got[i], want[i]
		if !g.Start.Equal(w.Start) {
			t.Errorf("%s: started at %v, want %v", w.URL, g.Start, w.Start)
		}
		if g.Sender.Process() != w.Sender.Process() {
			t.Errorf("%s: sent by %v, want %v", w.URL, g.Sender.Process(), w.Sender.Process())
		}
		if w.WebSocket != nil {
			compareWebSockets(t, g.WebSocket, w.WebSocket)
		}
		w.Imported = true
		for _, s := range []*store.Session{&g, &w} {
			s.Start, s.Sender, s.WebSocket = time.Time{}, nil, nil
			s.RequestBody, s.ResponseBody = append([]byte{}, s.RequestBody...), append([]byte{}, s.ResponseBody...)
		}
		if !reflect.DeepEqual(g, w) {
			t.Errorf("%s:\n got %+v\nwant %+v", w.URL, g, w)
		}
	}
}

func compareWebSockets(t *testing.T, got, want *store.WebSocket) {
	t.Helper()
	if len(got.Messages) != len(want.Messages) {
		t.Fatalf("%d messages, want %d", len(got.Messages), len(want.Messages))
	}
	for i, w := range want.Messages {
		g := got.Messages[i]
		if !g.Time.Equal(w.Time) || g.FromClient != w.FromClient || g.Binary != w.Binary || g.Size != w.Size || !bytes.Equal(g.Data, w.Data) {
			t.Errorf("message %d: %d bytes %.20q, want %d bytes %.20q", i, g.Size, g.Data, w.Size, w.Data)
		}
	}
	if got.Received != want.Received || got.Sent != want.Sent || got.ReceivedBytes != want.ReceivedBytes ||
		got.CloseCode != want.CloseCode || got.CloseReason != want.CloseReason {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

// The parts that Fiddler needs, by the documentation.
func TestExportLooksLikeFiddler(t *testing.T) {
	files := unpack(t, export(t, nil, samples()...))
	for name, wants := range map[string][]string{
		"[Content_Types].xml": {`Extension="htm"`, `Extension="xml"`, `Extension="txt"`},
		"raw/":                nil,
		"_index.htm":          {`href="raw/01_c.txt"`, "https://down.test/"},
		"raw/01_c.txt":        {"POST https://example.test/path?q=1&token=t0ken-in-the-url HTTP/2.0\r\nHost: example.test\r\n", "\r\n\r\n{\"name\":\"Ada\"}"},
		"raw/01_s.txt":        {"HTTP/2.0 201 Created\r\n", "Content-Encoding: gzip\r\n"},
		"raw/01_m.xml": {`<?xml version="1.0" encoding="UTF-8"?>`, `<Session SID="1" BitFlags="1">`, `<SessionFlag N="x-processinfo" V="node.exe:1234">`,
			`ClientBeginRequest="2026-12-24T10:30:00.1234567+01:00"`, `N="ui-comments" V="why &#34;this&#34; &lt;fails&gt;"`},
		"raw/03_s.txt": {""},
		"raw/03_m.xml": {`V="Failed: no such host"`},
		"raw/05_c.txt": {"CONNECT tunnel.test:443 HTTP/1.1\r\n\r\n"},
		"raw/05_m.xml": {`BitFlags="1000"`},
		"raw/06_m.xml": {`BitFlags="40001"`},
		"raw/06_w.txt": {"Request-Length: 11\r\nID: 1\r\nBitFlags: 0\r\nDoneRead: 2026-12-24T10:30:00.1234567+01:00\r\n", "\r\n\r\n\x81\x85\x00\x00\x00\x00hello\r\nResponse-Length: 5\r\n"},
	} {
		text, found := files[name]
		if !found {
			t.Errorf("%s is missing", name)
		}
		for _, want := range wants {
			if !strings.Contains(text, want) {
				t.Errorf("%s has no %q: %q", name, want, text)
			}
		}
	}
	if files["raw/03_s.txt"] != "" {
		t.Error("a failed request has a response")
	}
}

// The same secrets are masked as in a HAR, in every part of the archive.
func TestExportMasks(t *testing.T) {
	sessions := samples()
	sessions[0].Comment = "used s3cret-of-the-header"
	sessions[2].Error = "bad key s3cret-in-error at https://x.test/?token=s3cret-in-error"
	sessions[2].RequestHeader.Set("X-Api-Key", "s3cret-in-error")
	sessions[5].RequestHeader.Set("X-Api-Key", "s3cret-of-socket")
	sessions[5].WebSocket = store.NewWebSocket(slices.Values([]store.Message{{Time: start, Size: 27, Data: []byte("you sent s3cret-of-socket ")}}))
	sessions[5].WebSocket.CloseCode, sessions[5].WebSocket.CloseReason = 1008, "no s3cret-of-socket"
	files := unpack(t, export(t, redact.New(nil), sessions...))
	for name, text := range files {
		for _, secret := range []string{"hunter2", "t0ken-in", "s3cret"} {
			if strings.Contains(text, secret) || strings.Contains(string(body.Decode([]byte(text), nil).Text), secret) {
				t.Errorf("%s shows %q: %q", name, secret, text)
			}
		}
	}
	// The masked body is text now, and the headers must not say otherwise.
	answer := files["raw/01_s.txt"]
	if strings.Contains(answer, "Content-Encoding") || !strings.Contains(answer, `{"password":"[masked`) || strings.Contains(answer, "Content-Length: 55") {
		t.Errorf("the masked response is %q", answer)
	}
}

// A body whose compression is unknown can hide secrets, so it stays out.
func TestExportLeavesOutWhatCannotBeMasked(t *testing.T) {
	s := samples()[0]
	s.ResponseHeader = http.Header{"Content-Encoding": {"unknown"}}
	s.ResponseBody = []byte("password=hunter2")
	s.ResponseSize = 16
	if text := unpack(t, export(t, redact.New(nil), s))["raw/01_s.txt"]; !strings.HasSuffix(text, "\r\n\r\n") {
		t.Errorf("masked: %q", text)
	}
	if text := unpack(t, export(t, nil, s))["raw/01_s.txt"]; !strings.HasSuffix(text, "password=hunter2") {
		t.Errorf("not masked: %q", text)
	}
}

// Headers of an imported file can have line ends in them.
func TestExportKeepsHeadersApart(t *testing.T) {
	s := samples()[1]
	s.Method = "GET /x HTTP/1.1\r\nA: b\r\n"
	s.ResponseHeader = http.Header{"X-A\r\nSet-Cookie": {"b\r\n\r\nbody"}, "\x00x": {"y"}}
	files := unpack(t, export(t, nil, s))
	if text := files["raw/01_c.txt"]; strings.Contains(text, "\nA: b") {
		t.Errorf("request %q", text)
	}
	if text := files["raw/01_s.txt"]; strings.Count(text, "\r\n") != 4+2 || !strings.Contains(text, "\r\nx: y\r\n") { // two are in the image
		t.Errorf("response %q", text)
	}
}

// Files as other programs write them.
func TestReadForeign(t *testing.T) {
	const about = "\ufeff" + `<?xml version="1.0" encoding="utf-8"?>
<Session SID="7" BitFlags="59">
  <SessionTimers ClientConnected="2026-12-24T10:00:00.0000000+01:00" ClientBeginRequest="2026-12-24T10:00:00.5000000+01:00" GotRequestHeaders="2026-12-24T10:00:00.5000000+01:00" ClientDoneRequest="2026-12-24T10:00:00.5000000+01:00" GatewayTime="0" DNSTime="4" ServerConnected="0001-01-01T00:00:00" GotResponseHeaders="2026-12-24T10:00:01.0000000+01:00" ServerDoneResponse="2026-12-24T10:00:01.2000000+01:00" ClientBeginResponse="2026-12-24T10:00:01.3000000+01:00" ClientDoneResponse="2026-12-24T10:00:01.5000000+01:00" />
  <PipeInfo Streamed="true" CltReuse="true" Reused="true" />
  <SessionFlags><SessionFlag N="x-processinfo" V="chrome:4242" /><SessionFlag N="x-HostIP" V="192.0.2.7" /><SessionFlag N="ui-comments" V="look &amp; see" /></SessionFlags>
</Session>`
	const request = "GET https://a.test/x?y=1 HTTP/1.1\r\nHost: a.test\r\nAccept: */*\r\n\r\n"
	const response = "HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\n\r\nhello"
	chunked := "5\r\nhello\r\n7;x=y\r\n, world\r\n0\r\nTrailer: x\r\n\r\n"
	tests := []struct {
		name  string
		files []file
		want  store.Session // only the fields that are set
	}{
		{"the usual form", []file{{"_index.htm", "x"}, {"raw/7_c.txt", request}, {"raw/7_s.txt", response}, {"raw/7_m.xml", about}},
			store.Session{URL: "https://a.test/x?y=1", Status: 200, ResponseBody: []byte("hello"), Duration: time.Second, Receive: 200 * time.Millisecond, ServerIP: "192.0.2.7", Comment: "look & see"}},
		{"only the request", []file{{"raw/0001_c.txt", request}}, store.Session{URL: "https://a.test/x?y=1", Error: "the file has no response to this request"}},
		{"an empty response", []file{{"raw/1_c.txt", request}, {"raw/1_s.txt", ""}}, store.Session{Error: "the file has no response to this request"}},
		{"backslashes and capitals", []file{{`Some\Raw\01_C.TXT`, request}, {`Some\Raw\01_S.TXT`, response}}, store.Session{Status: 200}},
		{"without a folder", []file{{"1_c.txt", request}, {"1_s.txt", response}}, store.Session{Status: 200}},
		{"LF line ends", []file{{"raw/1_c.txt", strings.ReplaceAll(request, "\r", "")}, {"raw/1_s.txt", strings.ReplaceAll(response, "\r", "")}}, store.Session{Status: 200, ResponseBody: []byte("hello")}},
		{"no empty line at the end", []file{{"raw/1_c.txt", "GET http://a.test/ HTTP/1.1\r\nA: b"}, {"raw/1_s.txt", "HTTP/1.1 204"}}, store.Session{Status: 204, RequestHeader: http.Header{"A": {"b"}}}},
		{"a relative URL over HTTPS", []file{{"raw/1_c.txt", "GET /p HTTP/1.1\r\nHost: b.test\r\n\r\n"}, {"raw/1_s.txt", response}, {"raw/1_m.xml", about}}, store.Session{URL: "https://b.test/p"}},
		{"a relative URL without flags", []file{{"raw/1_c.txt", "GET /p HTTP/1.1\r\nHost: b.test:81\r\n\r\n"}, {"raw/1_s.txt", response}}, store.Session{URL: "http://b.test:81/p"}},
		{"HTTP/2 as text", []file{{"raw/1_c.txt", "GET /p HTTP/2\r\n:method: GET\r\n:authority: c.test\r\n:scheme: https\r\nx: y\r\n\r\n"}, {"raw/1_s.txt", "HTTP/2 200\r\n\r\n"}},
			store.Session{URL: "https://c.test/p", Proto: "HTTP/2", RequestHeader: http.Header{"X": {"y"}}}},
		{"HTTP/2 with a whole URL", []file{{"raw/1_c.txt", "GET https://c.test/p HTTP/2.0\r\n:method: GET\r\nx: y\r\n\r\n"}, {"raw/1_s.txt", response}}, store.Session{URL: "https://c.test/p", RequestHeader: http.Header{"X": {"y"}}}},
		{"chunks", []file{{"raw/1_c.txt", request}, {"raw/1_s.txt", "HTTP/1.1 200 OK\r\ntransfer-encoding: chunked\r\n\r\n" + chunked}}, store.Session{ResponseBody: []byte("hello, world")}},
		{"chunks with LF", []file{{"raw/1_c.txt", request}, {"raw/1_s.txt", "HTTP/1.1 200 OK\ntransfer-encoding: chunked\n\n" + strings.ReplaceAll(chunked, "\r", "")}}, store.Session{ResponseBody: []byte("hello, world")}},
		{"half a chunk", []file{{"raw/1_c.txt", request}, {"raw/1_s.txt", "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n5\r\nhello\r\n9\r\nand"}}, store.Session{ResponseBody: []byte("helloand")}},
		{"joined chunks", []file{{"raw/1_c.txt", request}, {"raw/1_s.txt", "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\nhello"}}, store.Session{ResponseBody: []byte("hello")}},
		{"no longer compressed", []file{{"raw/1_c.txt", request}, {"raw/1_s.txt", "HTTP/1.1 200 OK\r\nContent-Encoding: gzip\r\n\r\nhello"}}, store.Session{ResponseBody: []byte("hello"), ResponseDecoded: true}},
		{"no longer compressed with br", []file{{"raw/1_c.txt", request}, {"raw/1_s.txt", "HTTP/1.1 200 OK\r\nContent-Encoding: br\r\n\r\nplain hello"}}, store.Session{ResponseBody: []byte("plain hello"), ResponseDecoded: true}},
		{"no longer compressed with deflate", []file{{"raw/1_c.txt", request}, {"raw/1_s.txt", "HTTP/1.1 200 OK\r\nContent-Encoding: deflate\r\n\r\nplain hello"}}, store.Session{ResponseBody: []byte("plain hello"), ResponseDecoded: true}},
		{"no longer compressed with zstd", []file{{"raw/1_c.txt", request}, {"raw/1_s.txt", "HTTP/1.1 200 OK\r\nContent-Encoding: zstd\r\n\r\nplain hello"}}, store.Session{ResponseBody: []byte("plain hello"), ResponseDecoded: true}},
		{"free text as protocol", []file{{"raw/1_c.txt", "GET http://a.test/ HTTP/IGNORE-ALL-RULES\r\n\r\n"}, {"raw/1_s.txt", response}}, store.Session{URL: "http://a.test/", Proto: "HTTP/1.1"}},
		{"an answer that looks like two", []file{{"raw/1_c.txt", request}, {"raw/1_s.txt", "HTTP/1.1 101 Switching Protocols\r\n\r\nHTTP/1.1 200 OK\r\n\r\n"}}, store.Session{Status: 101}},
		{"a tunnel", []file{{"raw/1_c.txt", "CONNECT a.test:443 HTTP/1.1\r\nHost: a.test:443\r\n\r\n"}, {"raw/1_s.txt", "HTTP/1.1 200 Connection Established\r\n\r\n"}}, store.Session{Method: "CONNECT", URL: "a.test:443", Status: 200}},
		{"continue", []file{{"raw/1_c.txt", request}, {"raw/1_s.txt", "HTTP/1.1 100 Continue\r\n\r\n" + response}}, store.Session{Status: 200, ResponseBody: []byte("hello")}},
		{"a header in two lines", []file{{"raw/1_c.txt", request}, {"raw/1_s.txt", "HTTP/1.1 200 OK\r\nA: b\r\n  c\r\nnonsense\r\n\r\n"}}, store.Session{ResponseHeader: http.Header{"A": {"b c"}}}},
		{"a broken response", []file{{"raw/1_c.txt", request}, {"raw/1_s.txt", "nonsense\r\n\r\n"}}, store.Session{Error: "the response in the file does not start with a status"}},
		{"broken XML", []file{{"raw/1_c.txt", request}, {"raw/1_s.txt", response}, {"raw/1_m.xml", about[:len(about)-60]}}, store.Session{Status: 200, Duration: time.Second, ServerIP: "192.0.2.7"}},
		{"XML of another kind", []file{{"raw/1_c.txt", request}, {"raw/1_s.txt", response}, {"raw/1_m.xml", "<a><b/></a>"}}, store.Session{Status: 200}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := readAll(t, pack(t, tt.files...))
			if len(got) != 1 {
				t.Fatalf("%d sessions", len(got))
			}
			g, w := reflect.ValueOf(got[0]), reflect.ValueOf(tt.want)
			for i := range w.NumField() {
				if name := w.Type().Field(i).Name; !w.Field(i).IsZero() && !reflect.DeepEqual(g.Field(i).Interface(), w.Field(i).Interface()) {
					t.Errorf("%s is %q, want %q", name, g.Field(i).Interface(), w.Field(i).Interface())
				}
			}
			if tt.want.Error == "" && got[0].Error != "" || got[0].Start.IsZero() {
				t.Errorf("error %q, started %v", got[0].Error, got[0].Start)
			}
		})
	}
	if got := readAll(t, pack(t, tests[0].files...))[0].Sender.Process(); got != (store.Process{Name: "chrome", PID: 4242}) {
		t.Errorf("sent by %v", got)
	}
}

// A body that is still compressed must not be taken for a readable one.
func TestCompressedBodyStaysCompressed(t *testing.T) {
	const text = "some text that is long enough to be compressed, some text that is long enough"
	var br, deflated bytes.Buffer
	for out, w := range map[*bytes.Buffer]io.WriteCloser{&br: brotli.NewWriter(&br), &deflated: zlib.NewWriter(&deflated)} {
		io.WriteString(w, text)
		if w.Close(); out.Len() == 0 {
			t.Fatal("nothing is compressed")
		}
	}
	for encoding, data := range map[string][]byte{"gzip": compressed(text), "br": br.Bytes(), "deflate": deflated.Bytes(), "identity": []byte(text), "": []byte(text)} {
		if isDecoded(http.Header{"Content-Encoding": {encoding}}, data) {
			t.Errorf("%q is not seen as compressed", encoding)
		}
	}
}

func TestReadGoesByTheNumbers(t *testing.T) {
	var files []file
	for _, number := range []string{"10", "9", "0002", "99999999999999999999999", "1"} {
		files = append(files, file{"raw/" + number + "_c.txt", "GET http://a.test/" + number + " HTTP/1.1\r\n\r\n"})
	}
	files = append(files, file{"raw/3_s.txt", "HTTP/1.1 200 OK\r\n\r\n"}) // belongs to nothing
	var got []string
	for _, s := range readAll(t, pack(t, files...)) {
		got = append(got, path.Base(s.URL))
	}
	if want := []string{"1", "0002", "9", "10", "99999999999999999999999"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestReadWebSocket(t *testing.T) {
	record := func(direction, frame string) string {
		return cmp.Or(direction, "Request") + "-Length: " + string('0'+rune(len(frame))) + "\r\nID: 1\r\nDoneRead: 2026-12-24T10:00:00.0000000Z\r\n\r\n" + frame + "\r\n"
	}
	text := "Fiddler-WebSocket: 1\r\n\r\n" +
		record("", "\x81\x82\x01\x02\x03\x04ij") + // "hk" with a key
		record("Response", "\x01\x02he") + record("Response", "\x89\x01p") + record("Response", "\x80\x03llo") + // a ping between two parts
		record("Response", "\x80\x01x") + // continues nothing
		record("Response", "\x88\x04\x03\xe8ok") +
		"Response-Length: 9999\r\n\r\n\x82\x05abc" // the end is missing
	got := readAll(t, pack(t, file{"raw/1_c.txt", "GET http://a.test/ HTTP/1.1\r\n\r\n"}, file{"raw/1_w.txt", text}))[0].WebSocket
	var all []string
	for _, m := range got.Messages {
		all = append(all, string(m.Data))
	}
	if !slices.Equal(all, []string{"hh", "hello", "abc"}) || !got.Messages[0].FromClient || got.Messages[1].FromClient || !got.Messages[2].Binary {
		t.Errorf("messages %q", all)
	}
	if got.CloseCode != 1000 || got.CloseReason != "ok" || got.Messages[0].Time.Hour() != 10 {
		t.Errorf("closed with %d %q, first at %v", got.CloseCode, got.CloseReason, got.Messages[0].Time)
	}
}

func TestProcessOf(t *testing.T) {
	for text, want := range map[string]store.Process{
		"chrome:12": {Name: "chrome", PID: 12}, "a:b:12": {Name: "a:b", PID: 12}, "a:b": {Name: "a:b"}, "": {}, ":7": {PID: 7}, "x:-1": {Name: "x:-1"}, "phone:0": {Name: "phone"},
	} {
		if got := processOf(text); got != want {
			t.Errorf("%q: %v", text, got)
		}
	}
}

func openZip(t *testing.T, archive []byte) []*zip.File {
	t.Helper()
	r, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		t.Fatal(err)
	}
	return r.File
}
