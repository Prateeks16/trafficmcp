package saz

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"iter"
	"strconv"
	"strings"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/har"
	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// The messages of a WebSocket connection are one after the other in raw/01_w.txt.
// Each has some lines of text, an empty line, and a whole frame as in RFC 6455:
//
//	Request-Length: 11           (Response-Length if the server sent it)
//	ID: 1
//	BitFlags: 0
//	DoneRead: 2026-01-02T03:04:05.0000000+01:00
//	BeginSend: ...
//	DoneSend: ...
//
//	(11 bytes)

// The opcodes of frames.
const (
	opContinue = 0
	opText     = 1
	opBinary   = 2
	opClose    = 8
)

const (
	bitFinal  = 0x80 // in the first byte: the last frame of a message
	bitMasked = 0x80 // in the second byte: a key comes before the data
	maxClose  = 125  // bytes in a close frame, by the standard
	closeLost = 1006 // means that no close frame was sent
)

// messages writes the connection as a file. The reason for its end comes from the
// totals, where it is masked already.
func messages(w *store.WebSocket, totals *har.WebSocketTotals, mask *redact.Redactor) []byte {
	var out bytes.Buffer
	number := 0
	write := func(fromClient bool, at time.Time, opcode byte, data []byte) {
		number++
		frame := newFrame(fromClient, opcode, data)
		length := "Response-Length"
		if fromClient {
			length = "Request-Length"
		}
		when := formatTime(at)
		fmt.Fprintf(&out, "%s: %d\r\nID: %d\r\nBitFlags: 0\r\nDoneRead: %s\r\nBeginSend: %s\r\nDoneSend: %s\r\n\r\n",
			length, len(frame), number, when, when, when)
		out.Write(frame)
		out.WriteString("\r\n")
	}
	last := time.Time{}
	for _, m := range w.Messages {
		opcode := byte(opText)
		if m.Binary {
			opcode = opBinary
		}
		write(m.FromClient, m.Time, opcode, har.Message(m, mask))
		last = m.Time
	}
	if !w.Open && w.CloseCode > 0 && w.CloseCode < 1<<16 && w.CloseCode != closeLost {
		data := binary.BigEndian.AppendUint16(nil, uint16(w.CloseCode))
		write(false, last, opClose, append(data, totals.CloseReason...))
	}
	return out.Bytes()
}

// newFrame makes a frame. Those of a client must have a key. This one is all
// zeros, and does not change the data.
func newFrame(fromClient bool, opcode byte, data []byte) []byte {
	frame := []byte{bitFinal | opcode}
	masked := byte(0)
	if fromClient {
		masked = bitMasked
	}
	switch {
	case len(data) < 126:
		frame = append(frame, masked|byte(len(data)))
	case len(data) < 1<<16:
		frame = binary.BigEndian.AppendUint16(append(frame, masked|126), uint16(len(data)))
	default:
		frame = binary.BigEndian.AppendUint64(append(frame, masked|127), uint64(len(data)))
	}
	if fromClient {
		frame = append(frame, 0, 0, 0, 0)
	}
	return append(frame, data...)
}

// frame is one of a file that is being read.
type frame struct {
	fromClient bool
	time       time.Time
	final      bool
	opcode     byte
	data       []byte
}

// readWebSocket reads such a file as far as it makes sense.
func readWebSocket(file []byte, extra notes) *store.WebSocket {
	var closeCode int
	var closeReason string
	w := store.NewWebSocket(func(yield func(store.Message) bool) {
		// A long message can be in several frames. Each side has its own.
		unfinished := make(map[bool]*store.Message)
		index := 0
		for f := range frames(file) {
			if f.opcode == opClose && len(f.data) >= 2 && closeCode == 0 {
				closeCode, closeReason = int(binary.BigEndian.Uint16(f.data)), strings.ToValidUTF8(string(f.data[2:min(len(f.data), maxClose)]), "\uFFFD")
			}
			m := joinFrame(unfinished, f)
			if m == nil {
				continue
			}
			m.Size = max(m.Size, min(extra.MessageSizes[index], 1<<40))
			index++
			if !yield(*m) {
				return
			}
		}
	})
	extra.WebSocket.Restore(w)
	if closeCode != 0 {
		w.CloseCode, w.CloseReason = closeCode, closeReason
	}
	return w
}

// joinFrame returns a message when its last frame is there.
func joinFrame(unfinished map[bool]*store.Message, f frame) *store.Message {
	m := unfinished[f.fromClient]
	switch f.opcode {
	case opText, opBinary:
		m = &store.Message{FromClient: f.fromClient, Binary: f.opcode == opBinary}
	case opContinue:
		if m == nil {
			return nil // its start is not in the file
		}
	default:
		return nil // such as a ping, which can come between the frames of a message
	}
	m.Time = f.time
	m.Size += int64(len(f.data))
	// The store keeps no more of a message, so do not collect more.
	room := store.MaxMessage - len(m.Data)
	m.Data = append(m.Data, f.data[:min(room, len(f.data))]...)
	if !f.final {
		unfinished[f.fromClient] = m
		return nil
	}
	delete(unfinished, f.fromClient)
	return m
}

// frames goes through the file. Every step takes at least one line of it.
func frames(file []byte) iter.Seq[frame] {
	return func(yield func(frame) bool) {
		for len(file) > 0 {
			var f frame
			length := -1
			for len(file) > 0 {
				var line string
				line, file = cutLine(file)
				if line == "" {
					break
				}
				name, value, _ := strings.Cut(line, ":")
				value = strings.TrimSpace(value)
				switch strings.ToLower(name) {
				case "request-length", "response-length":
					f.fromClient = strings.EqualFold(name, "request-length")
					if n, err := strconv.ParseUint(value, 10, 31); err == nil {
						length = int(n)
					}
				case "doneread":
					f.time = parseTime(value)
				}
			}
			if length < 0 {
				continue // the file can start with some other headers
			}
			length = min(length, len(file))
			if f.parse(file[:length]) && !yield(f) {
				return
			}
			file = file[length:]
		}
	}
}

// parse reads the bytes of a frame, and reports false if they are none.
func (f *frame) parse(raw []byte) bool {
	if len(raw) < 2 {
		return false
	}
	f.final, f.opcode = raw[0]&bitFinal != 0, raw[0]&0x0f
	masked, size := raw[1]&bitMasked != 0, uint64(raw[1]&0x7f)
	raw = raw[2:]
	switch {
	case size == 126 && len(raw) >= 2:
		size, raw = uint64(binary.BigEndian.Uint16(raw)), raw[2:]
	case size == 127 && len(raw) >= 8:
		size, raw = binary.BigEndian.Uint64(raw), raw[8:]
	case size >= 126:
		return false
	}
	var key [4]byte
	if masked {
		if len(raw) < len(key) {
			return false
		}
		raw = raw[copy(key[:], raw):]
	}
	f.data = raw[:min(size, uint64(len(raw)))]
	if masked && key != [4]byte{} {
		f.data = bytes.Clone(f.data)
		for i := range f.data {
			f.data[i] ^= key[i%4]
		}
	}
	return true
}
