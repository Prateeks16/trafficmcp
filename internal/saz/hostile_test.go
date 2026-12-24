package saz

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/filter"
	"github.com/Prateeks16/trafficmcp/internal/har"
	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

func read(archive []byte) (int, har.ImportResult, error) {
	count := 0
	result, err := Read(bytes.NewReader(archive), int64(len(archive)), func(store.Session) { count++ })
	return count, result, err
}

const simple = "GET http://a.test/ HTTP/1.1\r\n\r\n"

func TestReadRefuses(t *testing.T) {
	encrypted := pack(t, file{"raw/1_c.txt", simple})
	at := bytes.Index(encrypted, []byte("PK\x01\x02"))
	encrypted[at+8] |= 1 // the flag in the list of files
	for name, tt := range map[string]struct {
		archive []byte
		want    string
	}{
		"text":      {[]byte(`{"log":{}}`), "not a SAZ file"},
		"nothing":   {nil, "not a SAZ file"},
		"half":      {encrypted[:len(encrypted)/2], "not a SAZ file"},
		"another":   {pack(t, file{"word/document.xml", "x"}), "has no requests"},
		"encrypted": {encrypted, "password"},
	} {
		if _, _, err := read(tt.archive); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %v, want %q", name, err, tt.want)
		}
	}
}

// One bad exchange does not keep the others out.
func TestReadSkips(t *testing.T) {
	bomb := file{"raw/2_s.txt", strings.Repeat("\x00", maxPart+1)}
	count, result, err := read(pack(t, file{"raw/1_c.txt", simple}, file{"raw/2_c.txt", simple}, bomb,
		file{"raw/3_c.txt", "\x00\x01"}, file{"raw/4_c.txt", "GET ftp://a.test/ HTTP/1.1\r\n\r\n"}, file{"raw/5_c.txt", "GET / HTTP/1.1\r\n\r\n"},
		file{"raw/6_c.txt", ""}, file{"raw/7_c.txt", "GET http://a.test/" + strings.Repeat("x", maxHead) + " HTTP/1.1\r\n\r\n"}, file{"raw/8_c.txt", simple}))
	if err != nil || count != 2 || result.Skipped != 6 || !strings.Contains(result.FirstSkipReason, "request 2: a file unpacks to more than 128 MB") {
		t.Errorf("%d sessions, %v, %v", count, result, err)
	}
}

// Many small bombs are as bad as a large one. The list of files can also name the
// same data again and again.
func TestReadLimitsEverythingTogether(t *testing.T) {
	archive := pack(t, file{"raw/1_c.txt", strings.Repeat("x", 1000)})
	for name, tt := range map[string]struct {
		left int64
		want error
	}{
		"enough":          {1100, nil},
		"too much inside": {900, errUnpacked},
	} {
		e := group(openZip(t, archive))[0]
		e.left = &tt.left
		if _, err := e.read("c", maxPart); !errors.Is(err, tt.want) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

// overlapping returns an archive whose list names the same data many times. The data
// is large and unpacks to nothing.
func overlapping(t *testing.T, size, entries int) []byte {
	t.Helper()
	// These are blocks of no bytes, and one that says that it is the last.
	data := append(bytes.Repeat([]byte{0, 0, 0, 0xff, 0xff}, size/5), 1, 0, 0, 0xff, 0xff)
	archive := make([]byte, 30)
	binary.LittleEndian.PutUint32(archive, 0x04034b50)
	binary.LittleEndian.PutUint16(archive[8:], zip.Deflate)
	archive = append(archive, data...)
	listAt := len(archive)
	for i := range entries {
		name := fmt.Sprintf("%d_c.txt", i)
		entry := make([]byte, 46)
		binary.LittleEndian.PutUint32(entry, 0x02014b50)
		binary.LittleEndian.PutUint16(entry[10:], zip.Deflate)
		binary.LittleEndian.PutUint32(entry[20:], uint32(len(data)))
		binary.LittleEndian.PutUint16(entry[28:], uint16(len(name)))
		archive = append(append(archive, entry...), name...)
	}
	end := make([]byte, 22)
	binary.LittleEndian.PutUint32(end, 0x06054b50)
	binary.LittleEndian.PutUint16(end[8:], uint16(entries))
	binary.LittleEndian.PutUint16(end[10:], uint16(entries))
	binary.LittleEndian.PutUint32(end[12:], uint32(len(archive)-listAt))
	binary.LittleEndian.PutUint32(end[16:], uint32(listAt))
	return append(archive, end...)
}

// Unpacking takes time even if nothing comes out.
func TestReadCountsWhatGoesIn(t *testing.T) {
	e := group(openZip(t, overlapping(t, 1000, 3)))[0]
	left := int64(2500) // enough for two
	e.left = &left
	for i := range 3 {
		if _, err := e.read("c", maxPart); errors.Is(err, errUnpacked) != (i == 2) {
			t.Errorf("time %d: got %v", i+1, err)
		}
	}
}

// 5 MB can stand for 4 GB of work. Nobody needs it any more when the client has left.
func TestReadStops(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	count := 0
	archive := pack(t, file{"1_c.txt", simple}, file{"2_c.txt", simple}, file{"3_c.txt", simple})
	_, err := ReadProtected(ctx, bytes.NewReader(archive), int64(len(archive)), "", func(store.Session) {
		count++
		cancel()
	})
	if count != 1 || !errors.Is(err, context.Canceled) {
		t.Errorf("read %d exchanges, %v", count, err)
	}
}

// When the limit is reached, all that follows would only fail as well, slowly.
func TestReadStopsAtTheLimit(t *testing.T) {
	exchanges := group(openZip(t, overlapping(t, 1000, 10)))
	result, err := readExchanges(t.Context(), exchanges, 5500, "", func(store.Session) {})
	if !errors.Is(err, errUnpacked) || result.Skipped != 5 {
		t.Errorf("%v, %v", result, err)
	}
}

// A few short texts must not keep the large files alive that they came from. The store
// counts only what it knows of.
func TestImportFitsTheStore(t *testing.T) {
	const large = 256 << 10 // bytes in each file, of which nearly nothing is of use
	about := func(name, value string) string {
		return `<Session><SessionFlags><SessionFlag N="` + name + `" V="` + value + `"/></SessionFlags></Session>`
	}
	for name, parts := range map[string]map[string]string{
		"lines without a name": {"c.txt": "GET http://a.test/ HTTP/1.1\nA: b\n" + strings.Repeat("junk\n", large/6)},
		"spaces before URL":    {"c.txt": "GET " + strings.Repeat(" ", large-100) + "http://a.test/ HTTP/1.1\n\n"},
		"spaces after URL":     {"c.txt": "GET / " + strings.Repeat(" ", large-100) + "HTTP/1.1\nHost: a.test\n\n"},
		"path of a tunnel":     {"c.txt": "CONNECT http://a.test:1/" + strings.Repeat("x", large-100) + " HTTP/1.1\n\n"},
		"long protocol":        {"c.txt": "GET / HTTP/1" + strings.Repeat("1", large-100) + "\nHost: a.test\n\n"},
		"many answers":         {"c.txt": simple, "s.txt": strings.Repeat("HTTP/1.1 100 C\n\n", large/16) + "HTTP/1.1 200 OK\n\nx"},
		"address of a server":  {"c.txt": simple, "m.xml": about(flagServer, strings.Repeat("1", large-200))},
		"number of a program":  {"c.txt": simple, "m.xml": about(flagProcess, "node:"+strings.Repeat("0", large-200)+"7")},
		"reason of a tunnel":   {"c.txt": simple, "m.xml": about(flagOurs, `{&quot;_tunnelReason&quot;:&quot;`+strings.Repeat("x", large-300)+`&quot;}`)},
		"name of a connection": {"c.txt": simple, "m.xml": about(flagOurs, `{&quot;connection&quot;:&quot;`+strings.Repeat("x", large-300)+`&quot;}`)},
		"reason of a close":    {"c.txt": simple, "w.txt": "Response-Length: 262144\n\n\x88\x7f\x00\x00\x00\x00\x00\x03\x00\x00\x03\xe8" + strings.Repeat("x", large)},
	} {
		var files []file
		for i := range 50 {
			for part, text := range parts {
				files = append(files, file{fmt.Sprintf("raw/%d_%s", i, part), text})
			}
		}
		archive := pack(t, files...)
		files = nil
		const limit = 2 << 20
		st := store.NewWithDisk(t.TempDir(), limit, 1<<30)
		before := inUse()
		_, err := Read(bytes.NewReader(archive), int64(len(archive)), func(s store.Session) { st.AddImported(s) })
		if grown := int64(inUse()) - int64(before); err != nil || st.LastID() != 50 || grown > 2*limit {
			t.Errorf("%s: %d sessions use %d MB, %v", name, st.LastID(), grown>>20, err)
		}
		st.Close()
	}
}

// inUse returns how much memory is in use after a clean-up.
func inUse() uint64 {
	runtime.GC()
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	return stats.HeapAlloc
}

// Go reads the whole list of files into memory, whatever the end of the archive
// says about its length.
func TestReadLimitsTheList(t *testing.T) {
	entry := make([]byte, 46)
	binary.LittleEndian.PutUint32(entry, 0x02014b50)
	list := bytes.Repeat(entry, maxList/len(entry)+100)
	end := make([]byte, 22)
	binary.LittleEndian.PutUint32(end, 0x06054b50)
	binary.LittleEndian.PutUint16(end[10:], uint16(len(list)/len(entry)))
	binary.LittleEndian.PutUint32(end[12:], uint32(len(list)))
	if _, _, err := read(append(list, end...)); err == nil || !strings.Contains(err.Error(), "too many files") {
		t.Errorf("got %v", err)
	}
}

// Headers in the archive can say any size. What counts is what is really there.
func TestReadIgnoresFalseSizes(t *testing.T) {
	archive := pack(t, file{"raw/1_c.txt", simple})
	at := bytes.Index(archive, []byte("PK\x01\x02"))
	binary.LittleEndian.PutUint32(archive[at+24:], 0xfffffff0) // the unpacked size
	before := allocated()
	read(archive)
	if used := allocated() - before; used > 10<<20 {
		t.Errorf("%d bytes for a tiny archive", used)
	}
}

func allocated() uint64 {
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	return stats.TotalAlloc
}

func TestReadIgnoresEntities(t *testing.T) {
	text := `<?xml version="1.0"?><!DOCTYPE s [<!ENTITY a "aaaaaaaaaa"><!ENTITY b "&a;&a;&a;&a;"><!ENTITY f SYSTEM "file:///etc/passwd">]>` +
		`<Session SID="1" BitFlags="1"><SessionFlags><SessionFlag N="ui-comments" V="&b;&f;"/></SessionFlags></Session>`
	var got store.Session
	archive := pack(t, file{"raw/1_c.txt", simple}, file{"raw/1_m.xml", text})
	Read(bytes.NewReader(archive), int64(len(archive)), func(s store.Session) { got = s })
	if got.Comment != "&b;&f;" {
		t.Errorf("got %q", got.Comment)
	}
}

// Every one of these is a text on which a careless reader takes much longer when
// it is twice as long.
func TestReadOfHostileFilesIsFast(t *testing.T) {
	const size = 1 << 19
	inputs := map[string]file{
		"continued lines": {"raw/1_s.txt", "HTTP/1.1 200 OK\r\nA: b" + strings.Repeat("\n c", size/3)},
		"same header":     {"raw/1_s.txt", "HTTP/1.1 200 OK\r\n" + strings.Repeat("a:\n", size/3)},
		"small chunks":    {"raw/1_s.txt", "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n" + strings.Repeat("1\na\n", size*4)},
		"many continues":  {"raw/1_s.txt", strings.Repeat("HTTP/1.1 100 C\n\n", size/2)},
		"empty frames":    {"raw/1_w.txt", strings.Repeat("Request-Length: 2\n\n\x01\x00", size/2)},
		"one long part":   {"raw/1_w.txt", strings.Repeat("Request-Length: 3\n\n\x00\x01x", size/2)},
		"deep XML":        {"raw/1_m.xml", strings.Repeat("<a>", maxMetadata/3)},
		"many flags":      {"raw/1_m.xml", "<Session><SessionFlags>" + strings.Repeat(`<SessionFlag N="a"/>`, maxMetadata/20-10)},
	}
	for name, input := range inputs {
		archive := pack(t, file{"raw/1_c.txt", simple}, input)
		// Once more if it was slow: another program can be in the way.
		var took time.Duration
		for range 3 {
			begin := time.Now()
			read(archive)
			if took = time.Since(begin); took < 3*time.Second {
				break
			}
		}
		if took >= 3*time.Second {
			t.Errorf("%s took %v", name, took)
		}
	}
}

func FuzzRead(f *testing.F) {
	request := []byte("POST /a?token=1 HTTP/1.1\r\nHost: a.test\r\n:scheme: https\r\n\r\nx=1")
	f.Add(request, []byte("HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\nA: b\r\n c\r\n\r\n3\r\nabc\r\n0\r\n\r\n"), []byte(`<Session BitFlags="1"><SessionTimers ClientBeginRequest="2026-12-24T10:00:00Z" ClientDoneResponse="2026-12-24T10:00:01Z"/><SessionFlags><SessionFlag N="x-trafficmcp" V="{&quot;_paused&quot;:true}"/></SessionFlags></Session>`),
		[]byte("Request-Length: 7\r\nDoneRead: 2026-12-24T10:00:00Z\r\n\r\n\x81\x81\x00\x00\x00\x01x\r\nResponse-Length: 4\r\n\r\n\x88\x02\x03\xe8"))
	f.Add([]byte("CONNECT a:1 HTTP/1.1\n\n"), []byte("HTTP/2 204\nContent-Encoding: gzip\n\nx"), []byte("<"), []byte{})
	f.Fuzz(func(t *testing.T, c, s, m, w []byte) {
		archive := pack(t, file{"raw/1_c.txt", string(c)}, file{"raw/1_s.txt", string(s)}, file{"raw/1_m.xml", string(m)}, file{"raw/1_w.txt", string(w)})
		var sessions []store.Session
		if _, err := Read(bytes.NewReader(archive), int64(len(archive)), func(s store.Session) { sessions = append(sessions, s) }); err != nil {
			t.Fatal(err)
		}
		for _, mask := range []*redact.Redactor{nil, redact.New(nil)} {
			// Whatever came in must go out, and in again.
			var out bytes.Buffer
			if _, err := ExportFiltered(sessions, &out, filter.Filter{}, mask); err != nil {
				t.Fatal(err)
			}
			again, result, err := read(out.Bytes())
			// A mask can make a strange host name invalid.
			if mask == nil && (again != len(sessions) || err != nil && len(sessions) > 0) {
				t.Fatalf("%d sessions became %d: %v %v\n%q", len(sessions), again, result, err, sessions[0].URL)
			}
		}
	})
}

// The archive itself can be anything too.
func FuzzArchive(f *testing.F) {
	f.Add(pack(f, file{"raw/1_c.txt", simple}, file{"raw/1_s.txt", "HTTP/1.1 200 OK\r\n\r\nhi"}))
	f.Add([]byte("PK\x05\x06"))
	f.Fuzz(func(t *testing.T, archive []byte) { read(archive) })
}

// TestFolder tries real files, and says what does not work and why:
//
//	TRAFFICMCP_SAZ_FOLDER=C:\my\files go test ./internal/saz -run TestFolder -v
//
// It reads everything in the folder that ends in .saz.
func TestFolder(t *testing.T) {
	folder := os.Getenv("TRAFFICMCP_SAZ_FOLDER")
	if folder == "" {
		t.Skip("TRAFFICMCP_SAZ_FOLDER is not set")
	}
	names, err := filepath.Glob(filepath.Join(folder, "*.saz"))
	if err != nil || len(names) == 0 {
		t.Fatalf("no .saz files in %s: %v", folder, err)
	}
	good := 0
	for _, name := range names {
		message, ok := tryFile(name)
		if ok {
			good++
		}
		t.Logf("%s: %s", filepath.Base(name), message)
	}
	t.Logf("%d of %d files are fine (%d%%)", good, len(names), 100*good/len(names))
	if good < len(names) {
		t.Fail()
	}
}

func tryFile(name string) (string, bool) {
	file, err := os.Open(name)
	if err != nil {
		return err.Error(), false
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err.Error(), false
	}
	noAnswer := 0
	result, err := Read(file, info.Size(), func(s store.Session) {
		if s.Status == 0 {
			noAnswer++
		}
	})
	if err != nil {
		return "FAILED: " + err.Error(), false
	}
	return fmt.Sprintf("%v %d of them have no response.", result, noAnswer), result.Skipped == 0
}
