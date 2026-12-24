// Package saz reads and writes the session archives of Fiddler.
//
// A .saz file is a zip archive. Its folder raw/ has some files for each exchange,
// which start with the same number:
//
//	raw/01_c.txt   what the client sent, as text: request line, headers, body
//	raw/01_s.txt   what the server sent
//	raw/01_m.xml   times and "session flags", such as the name of the program
//	raw/01_w.txt   the messages, if it became a WebSocket connection
//
// _index.htm shows a list to people, and [Content_Types].xml is there because the
// files are "packages" for Windows. Readers ignore both. The format is described in
// https://www.telerik.com/fiddler/fiddler-everywhere/documentation/knowledge-base/fiddler-archives
package saz

import (
	"encoding/xml"
	"strconv"
	"strings"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/har"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// metadata is a file raw/01_m.xml.
type metadata struct {
	XMLName  xml.Name `xml:"Session"`
	SID      string   `xml:"SID,attr"`
	BitFlags string   `xml:"BitFlags,attr"` // a hexadecimal number
	Timers   timers   `xml:"SessionTimers"`
	Flags    []flag   `xml:"SessionFlags>SessionFlag"`
}

// timers are only the ones that we know. They are texts here, because a time that
// cannot be read should not make the others useless.
type timers struct {
	ClientBeginRequest  string `xml:"ClientBeginRequest,attr"`
	ClientDoneRequest   string `xml:"ClientDoneRequest,attr"`
	FiddlerBeginRequest string `xml:"FiddlerBeginRequest,attr"`
	ServerBeginResponse string `xml:"ServerBeginResponse,attr"`
	GotResponseHeaders  string `xml:"GotResponseHeaders,attr"`
	ServerDoneResponse  string `xml:"ServerDoneResponse,attr"`
	ClientDoneResponse  string `xml:"ClientDoneResponse,attr"`
}

type flag struct {
	Name  string `xml:"N,attr"`
	Value string `xml:"V,attr"`
}

// The bits of BitFlags that matter here, as documented for FiddlerCore.
const (
	bitHTTPS     = 0x1
	bitTunnel    = 0x1000 // a CONNECT that was not decrypted
	bitWebSocket = 0x40000
)

// The names of session flags. The first ones belong to Fiddler, which ignores the
// last one.
const (
	flagProcess = "x-processinfo" // name:pid
	flagServer  = "x-hostip"
	flagComment = "ui-comments"
	flagOurs    = "x-trafficmcp" // notes as JSON
)

// notes are what we know and Fiddler has no place for.
type notes struct {
	har.Extras
	Connection string  `json:"connection,omitempty"`
	WaitedMS   float64 `json:"waited_ms,omitempty"` // at a breakpoint

	// The full sizes, if the bodies in the file are shorter.
	RequestSize  int64 `json:"request_size,omitempty"`
	ResponseSize int64 `json:"response_size,omitempty"`
	// MessageSizes does the same for WebSocket messages, by their index.
	MessageSizes map[int]int64 `json:"message_sizes,omitempty"`
}

// timeFormat has seven digits after the point, like all times of .NET.
const timeFormat = "2006-01-02T15:04:05.0000000Z07:00"

func formatTime(t time.Time) string { return t.Format(timeFormat) }

// parseTime returns the zero time for what is no time. Fiddler writes the year 1
// for something that never happened, which is the zero time as well.
func parseTime(text string) time.Time {
	// The zone can be missing. Go accepts any number of digits after the point.
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05"} {
		if t, err := time.Parse(layout, strings.TrimSpace(text)); err == nil {
			if t.Year() <= 1 {
				return time.Time{} // it can be some hours away from zero
			}
			return t
		}
	}
	return time.Time{}
}

// firstTime returns the first time that is known.
func firstTime(texts ...string) time.Time {
	for _, text := range texts {
		if t := parseTime(text); !t.IsZero() {
			return t
		}
	}
	return time.Time{}
}

func (m metadata) flag(name string) string {
	for _, f := range m.Flags {
		if strings.EqualFold(f.Name, name) {
			return f.Value
		}
	}
	return ""
}

func (m metadata) bits() uint64 {
	bits, _ := strconv.ParseUint(m.BitFlags, 16, 64) // 0 if it is no number
	return bits
}

// processOf reads "chrome:1234". The name can have a colon in it, and the number
// can be missing.
func processOf(text string) store.Process {
	name := text
	pid := 0
	if at := strings.LastIndex(text, ":"); at >= 0 {
		if number, err := strconv.ParseUint(text[at+1:], 10, 31); err == nil {
			name, pid = text[:at], int(number)
		}
	}
	return store.Process{Name: strings.Clone(name), PID: pid} // the number can have a million zeros
}
