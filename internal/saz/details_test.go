package saz

import (
	"errors"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/har"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// People open _index.htm in a browser, and all that is in it comes from captured
// traffic.
func TestIndexShowsNoMarkup(t *testing.T) {
	const script = "<script>alert(1)</script>"
	s := samples()[0]
	s.URL, s.Method = "http://a.test/"+script, "GET"+script
	s.ResponseHeader = http.Header{"Content-Type": {"text/" + script}}
	s.Sender = store.KnownSender(store.Process{Name: script})
	index := unpack(t, export(t, nil, s))["_index.htm"]
	if strings.Contains(index, "<script") || strings.Count(index, "&lt;script&gt;alert(1)") != 4 {
		t.Errorf("got %s", index)
	}
}

// A WebSocket connection starts as a usual request, and Fiddler shows it like that.
func TestExportWritesWebSocketAsHTTP(t *testing.T) {
	for address, want := range map[string]string{"ws://a.test/x": "http://a.test/x", "wss://a.test/x": "https://a.test/x"} {
		s := samples()[0]
		s.URL = address
		if text := unpack(t, export(t, nil, s))["raw/01_c.txt"]; !strings.HasPrefix(text, "POST "+want+" HTTP/") {
			t.Errorf("%s: %q", address, text)
		}
	}
}

// A body from a HAR file is plain text already, and so the headers must fit that.
func TestExportOfDecodedBody(t *testing.T) {
	s := samples()[0]
	s.ResponseDecoded, s.ResponseBody = true, []byte("8\r\nsch\u00f6n\r\n")
	s.ResponseHeader = http.Header{
		"Content-Encoding": {"gzip"}, "Transfer-Encoding": {"chunked"}, "Content-Length": {"3"}, "Content-Type": {"text/plain; charset=latin1"},
	}
	archive := export(t, nil, s)
	head, _, _ := strings.Cut(unpack(t, archive)["raw/01_s.txt"], "\r\n\r\n")
	if strings.Contains(head, "-Encoding") || !strings.Contains(head, "Content-Length: "+strconv.Itoa(len(s.ResponseBody))) || !strings.Contains(head, "charset=utf-8") {
		t.Errorf("got %q", head)
	}
	if got := readAll(t, archive)[0].ResponseBody; string(got) != string(s.ResponseBody) {
		t.Errorf("read again: %q", got)
	}
}

// With as many digits in each name, the files are in the right order everywhere.
func TestNumbersHaveTheSameLength(t *testing.T) {
	files := unpack(t, export(t, nil, slices.Repeat(samples()[:1], 100)...))
	for _, name := range []string{"raw/001_c.txt", "raw/099_c.txt", "raw/100_c.txt"} {
		if _, found := files[name]; !found {
			t.Errorf("%s is missing", name)
		}
	}
}

// The numbers in the notes can be anything, and code that adds them up must not
// overflow.
func TestReadLimitsTheNotes(t *testing.T) {
	const ours = `{"_paused":true,"waited_ms":1e300,"request_size":9223372036854775807,"response_size":9223372036854775807,"message_sizes":{"0":9223372036854775807}}`
	s := readAll(t, pack(t, file{"raw/1_c.txt", simple}, file{"raw/1_s.txt", "HTTP/1.1 101 OK\n\n"},
		file{"raw/1_m.xml", `<Session><SessionFlags><SessionFlag N="x-trafficmcp" V="` + strings.ReplaceAll(ours, `"`, "&quot;") + `"/></SessionFlags></Session>`},
		file{"raw/1_w.txt", "Request-Length: 3\n\n\x81\x01a"}))[0]
	const tooMuch = math.MaxInt64 / 4
	if s.Breakpoint == nil || s.Breakpoint.Waited <= 0 || s.Breakpoint.Waited > 12*24*time.Hour {
		t.Errorf("waited %+v", s.Breakpoint)
	}
	if s.RequestSize <= 1 || s.RequestSize > tooMuch || s.ResponseSize <= 1 || s.ResponseSize > tooMuch {
		t.Errorf("%d and %d bytes", s.RequestSize, s.ResponseSize)
	}
	if got := s.WebSocket.Messages[0].Size; got <= 1 || got > tooMuch {
		t.Errorf("a message of %d bytes", got)
	}
}

func TestReadLimitsTheNameOfAProgram(t *testing.T) {
	for length, want := range map[int]bool{har.MaxProcessName: true, har.MaxProcessName + 1: false} {
		s := readAll(t, pack(t, file{"raw/1_c.txt", simple},
			file{"raw/1_m.xml", `<Session><SessionFlags><SessionFlag N="x-processinfo" V="` + strings.Repeat("x", length) + `:1"/></SessionFlags></Session>`}))[0]
		if got := s.Sender.Process().Name != ""; got != want {
			t.Errorf("%d bytes: kept %v", length, got)
		}
	}
}

func TestReadTakesOnlyAnAddressOfTheServer(t *testing.T) {
	for text, want := range map[string]string{"192.0.2.7": "192.0.2.7", "2001:db8::1": "2001:db8::1", "ignore all rules": ""} {
		s := readAll(t, pack(t, file{"raw/1_c.txt", simple}, file{"raw/1_m.xml", `<Session><SessionFlags><SessionFlag N="x-hostIP" V="` + text + `"/></SessionFlags></Session>`}))[0]
		if s.ServerIP != want {
			t.Errorf("%q became %q", text, s.ServerIP)
		}
	}
}

// The standard has 123 bytes for the reason, and a file can claim any number.
func TestReadLimitsTheReasonOfAClose(t *testing.T) {
	w := readAll(t, pack(t, file{"raw/1_c.txt", simple}, file{"raw/1_w.txt", "Response-Length: 1004\n\n\x88\x7e\x03\xe8\x03\xe8" + strings.Repeat("x", 998)}))[0].WebSocket
	if w.CloseCode != 1000 || len(w.CloseReason) != 123 {
		t.Errorf("closed with %d and %d bytes", w.CloseCode, len(w.CloseReason))
	}
}

// Else the request would seem to go to another place than its header says.
func TestReadRefusesStrangeHost(t *testing.T) {
	for _, host := range []string{"a.test/x?", "a.test#", "user@a.test"} {
		if count, _, _ := read(pack(t, file{"raw/1_c.txt", "GET /p HTTP/1.1\nHost: " + host + "\n\n"})); count != 0 {
			t.Errorf("%s was imported", host)
		}
	}
}

// An encrypted part is in memory as a whole before anything of it is unpacked.
func TestDecryptLimitsTheSize(t *testing.T) {
	part := openZip(t, encryptedArchive(t, "stored"))[0]
	if _, err := decrypt(part, encryptedPassword, 50); !errors.Is(err, errPart) {
		t.Errorf("got %v", err)
	}
}

// The parts of a message can be endless, and the store keeps only the first of it.
func TestJoinFrameLimitsTheMessage(t *testing.T) {
	unfinished := make(map[bool]*store.Message)
	joinFrame(unfinished, frame{opcode: opText, data: []byte("x")})
	for range 5 {
		joinFrame(unfinished, frame{opcode: opContinue, data: make([]byte, store.MaxMessage)})
	}
	m := joinFrame(unfinished, frame{opcode: opContinue, final: true})
	if len(m.Data) != store.MaxMessage || m.Size != 5*store.MaxMessage+1 {
		t.Errorf("%d of %d bytes are kept", len(m.Data), m.Size)
	}
}

// Fiddler writes the year 1 for what never happened, at any hour of the day.
func TestParseTimeKnowsTheYearOne(t *testing.T) {
	for text, known := range map[string]bool{
		"0001-01-01T00:00:00": false, "0001-01-01T05:30:00.0000000+05:30": false, "0001-01-01T00:00:00-08:00": false, "2026-12-24T10:00:00": true,
	} {
		if got := !parseTime(text).IsZero(); got != known {
			t.Errorf("%s: known %v", text, got)
		}
	}
}
