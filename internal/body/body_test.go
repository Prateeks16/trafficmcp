package body

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
)

// pack compresses text with the writer that newWriter makes.
func pack(t *testing.T, text string, newWriter func(io.Writer) io.WriteCloser) []byte {
	t.Helper()
	var out bytes.Buffer
	writer := newWriter(&out)
	if _, err := io.WriteString(writer, text); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func gzipWriter(w io.Writer) io.WriteCloser   { return gzip.NewWriter(w) }
func zlibWriter(w io.Writer) io.WriteCloser   { return zlib.NewWriter(w) }
func brotliWriter(w io.Writer) io.WriteCloser { return brotli.NewWriter(w) }
func flateWriter(w io.Writer) io.WriteCloser {
	writer, _ := flate.NewWriter(w, flate.DefaultCompression)
	return writer
}
func zstdWriter(w io.Writer) io.WriteCloser {
	writer, _ := zstd.NewWriter(w)
	return writer
}

func TestDecodeCompressed(t *testing.T) {
	const text = `{"hello":"wörld"}`
	tests := []struct {
		encoding string
		raw      []byte
	}{
		{"", []byte(text)},
		{"identity", []byte(text)},
		{"gzip", pack(t, text, gzipWriter)},
		{"GZIP", pack(t, text, gzipWriter)},
		{"deflate", pack(t, text, zlibWriter)},
		{"deflate", pack(t, text, flateWriter)}, // without the zlib header
		{"br", pack(t, text, brotliWriter)},
		{"zstd", pack(t, text, zstdWriter)},
		{"gzip, br", pack(t, string(pack(t, text, gzipWriter)), brotliWriter)},
	}
	for _, tt := range tests {
		t.Run(tt.encoding, func(t *testing.T) {
			got := Decode(tt.raw, http.Header{"Content-Encoding": {tt.encoding}, "Content-Type": {"application/json"}})
			if !got.IsText || got.Text != text || got.Size != len(text) || got.MediaType != "application/json" {
				t.Errorf("got %+v", got)
			}
		})
	}
}

func TestDecodePartOfGzip(t *testing.T) {
	var long strings.Builder
	for i := range 20_000 {
		fmt.Fprintln(&long, "line", i)
	}
	raw := pack(t, long.String(), gzipWriter)
	got := Decode(raw[:len(raw)/2], http.Header{"Content-Encoding": {"gzip"}})
	if !got.IsText || got.Size == 0 || !strings.HasPrefix(long.String(), got.Text) {
		t.Errorf("got %d bytes, text: %v; want the beginning of the text", got.Size, got.IsText)
	}
}

func TestDecodeLimitsSize(t *testing.T) {
	raw := pack(t, strings.Repeat("a", maxDecoded+1000), gzipWriter)
	if got := Decode(raw, http.Header{"Content-Encoding": {"gzip"}}); got.Size != maxDecoded {
		t.Errorf("unpacked %d bytes, want the limit of %d", got.Size, maxDecoded)
	}
}

func TestTextOrBinary(t *testing.T) {
	tests := []struct {
		name, contentType, encoding, raw string
		wantText                         bool
		want                             string // the text, or the description
	}{
		{"empty", "", "", "", true, ""},
		{"text without a type", "", "", "hello\n", true, "hello\n"},
		{"latin1", "text/html; charset=iso-8859-1", "", "caf\xe9", true, "café"},
		{"text type with a wrong byte", "text/plain", "", "a\xffb", true, "a\uFFFDb"},
		{"JSON cut inside a character", "application/json", "", "\"caf\xc3", true, "\"caf"},
		{"SVG is text", "image/svg+xml", "", "<svg/>", true, "<svg/>"},
		{"image", "image/png", "", "\x89PNG", false, "binary, image/png"},
		{"image that looks like text", "image/gif", "", "GIF89a", false, "binary, image/gif"},
		{"unknown bytes", "application/octet-stream", "", "\xff\x00", false, "binary, application/octet-stream"},
		{"valid UTF-8 with control characters", "application/grpc", "", "\x00\x01abc", false, "binary, application/grpc"},
		{"sentence as a type", "obey me now", "", "\x00", false, "binary, unknown type"},
		{"damaged", "text/html", "gzip", "oops", false, "binary, text/html, damaged gzip data"},
		{"unknown compression", "text/html", "snappy", "oops", false, "binary, text/html, unknown compression"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Decode([]byte(tt.raw), http.Header{"Content-Type": {tt.contentType}, "Content-Encoding": {tt.encoding}})
			shown := got.Text
			if !got.IsText {
				shown = got.Describe()
			}
			if got.IsText != tt.wantText || shown != tt.want {
				t.Errorf("got %q, text: %v; want %q, text: %v", shown, got.IsText, tt.want, tt.wantText)
			}
		})
	}
}
