// Package body turns the captured bytes of a body into something to read. It
// undoes compression, converts text to UTF-8, and tells text from binary data,
// which is only ever described and never shown.
package body

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
	"golang.org/x/text/encoding/htmlindex"
)

// maxDecoded limits how far a body may grow. A few kilobytes of compressed data
// can unpack to gigabytes, by accident or on purpose.
const maxDecoded = 32 << 20 // 32 MB

// Body is a decoded body.
type Body struct {
	IsText    bool
	Text      string // in UTF-8, and empty if the body is not text
	MediaType string // such as "application/json", or "unknown type"
	Size      int    // in bytes, after decompression
}

// Describe says what a binary body is, such as "binary, image/png".
func (b Body) Describe() string {
	return "binary, " + b.MediaType
}

// Decode reads a body with the help of the headers that came with it. A body
// that is damaged or was captured only in part is decoded as far as possible.
func Decode(raw []byte, header http.Header) Body {
	_, result, _ := decodeData(raw, header, maxDecoded, false)
	return result
}

// DecodeData also returns the decoded bytes, for archives that keep binary data.
func DecodeData(raw []byte, header http.Header) ([]byte, Body, error) {
	return decodeData(raw, header, 512<<20, true)
}

// DecodeAll is for a program that goes on with the decoded bytes. Other than
// Decode, it fails if the body is damaged, or too long to be sent on.
func DecodeAll(raw []byte, header http.Header) ([]byte, Body, error) {
	return decodeData(raw, header, maxDecoded, true)
}

func decodeData(raw []byte, header http.Header, limit int64, complete bool) ([]byte, Body, error) {
	mediaType, charset := parseContentType(header.Get("Content-Type"))
	data, err := decompress(raw, header.Values("Content-Encoding"), limit, complete)
	if err != nil {
		return nil, Body{MediaType: mediaType + ", " + err.Error(), Size: len(raw)}, err
	}
	out := Body{MediaType: mediaType, Size: len(data)}
	out.Text, out.IsText = toText(data, mediaType, charset)
	return data, out, nil
}

// mediaTypePattern keeps free text out of our descriptions. The server chooses
// the Content-Type, and could write sentences in it.
var mediaTypePattern = regexp.MustCompile(`^[a-z0-9.+_-]{1,40}/[a-z0-9.+_-]{1,80}$`)

func parseContentType(header string) (mediaType, charset string) {
	// On a faulty parameter, this returns an error but still the media type.
	mediaType, params, _ := mime.ParseMediaType(header)
	if !mediaTypePattern.MatchString(mediaType) {
		mediaType = "unknown type"
	}
	return mediaType, params["charset"]
}

// decompress undoes the encodings, which are listed in the order in which the
// server applied them.
func decompress(data []byte, encodings []string, limit int64, complete bool) ([]byte, error) {
	names := strings.Split(strings.ToLower(strings.Join(encodings, ",")), ",")
	for i := len(names) - 1; i >= 0; i-- {
		name := strings.TrimSpace(names[i])
		if name == "" || name == "identity" || len(data) == 0 {
			continue
		}
		reader, err := newDecompressor(name, data)
		if err != nil {
			return nil, err
		}
		unpacked, err := io.ReadAll(io.LimitReader(reader, limit+1))
		reader.Close()
		// Large bodies are captured only in part, so an error at the end is
		// normal. What came out before it is still good.
		if complete && int64(len(unpacked)) > limit {
			return nil, errors.New("too long after decompression")
		}
		if err != nil && (complete || len(unpacked) == 0) {
			return nil, fmt.Errorf("damaged %s data", name)
		}
		data = unpacked[:min(int64(len(unpacked)), limit)]
	}
	return data, nil
}

func newDecompressor(name string, data []byte) (io.ReadCloser, error) {
	source := bytes.NewReader(data)
	var reader io.ReadCloser
	var err error
	switch name {
	case "gzip", "x-gzip":
		reader, err = gzip.NewReader(source)
	case "deflate":
		// The standard asks for a zlib header, but some servers leave it out.
		reader, err = zlib.NewReader(source)
		if err != nil {
			reader, err = flate.NewReader(bytes.NewReader(data)), nil
		}
	case "br":
		reader = io.NopCloser(brotli.NewReader(source))
	case "zstd":
		// One thread, and a limit on memory, since the data says how much it wants.
		var decoder *zstd.Decoder
		decoder, err = zstd.NewReader(source, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(maxDecoded))
		if err == nil {
			reader = decoder.IOReadCloser()
		}
	default:
		return nil, errors.New("unknown compression")
	}
	if err != nil {
		return nil, fmt.Errorf("damaged %s data", name)
	}
	return reader, nil
}

// toText returns the data as UTF-8 text, or reports false if it is not text.
func toText(data []byte, mediaType, charset string) (string, bool) {
	if isMedia(mediaType) {
		return "", false
	}
	if charset != "" {
		// Bytes that are wrong in this charset become the character U+FFFD.
		if encoding, err := htmlindex.Get(charset); err == nil {
			if text, err := encoding.NewDecoder().Bytes(data); err == nil {
				return strings.ToValidUTF8(string(text), "\uFFFD"), true
			}
		}
	}
	if strings.HasPrefix(mediaType, "text/") {
		return strings.ToValidUTF8(string(data), "\uFFFD"), true
	}
	// Here the headers do not settle it, so look at the data itself.
	data = trimPartialRune(data)
	if !utf8.Valid(data) || hasControlCharacters(data) {
		return "", false
	}
	return string(data), true
}

// isMedia reports types that are never text. SVG is the exception: an image
// that is written in XML.
func isMedia(mediaType string) bool {
	if mediaType == "image/svg+xml" {
		return false
	}
	kind, _, _ := strings.Cut(mediaType, "/")
	return kind == "image" || kind == "audio" || kind == "video" || kind == "font"
}

// trimPartialRune drops a character at the end that is not complete, which
// happens when only the first part of a body was captured.
func trimPartialRune(data []byte) []byte {
	for size := 1; size < utf8.UTFMax && size <= len(data); size++ {
		last := data[len(data)-size:]
		if !utf8.RuneStart(last[0]) {
			continue // inside a character, so look further back for its start
		}
		if !utf8.FullRune(last) {
			return data[:len(data)-size]
		}
		break
	}
	return data
}

// hasControlCharacters finds characters that text does not use. Short binary
// messages, such as those of gRPC, are often valid UTF-8 otherwise.
func hasControlCharacters(data []byte) bool {
	return bytes.ContainsFunc(data, func(r rune) bool {
		return r < ' ' && !strings.ContainsRune("\t\n\r\f\x1b", r)
	})
}
