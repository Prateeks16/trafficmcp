package engine

import (
	"encoding/binary"

	"github.com/Prateeks16/trafficmcp/internal/store"
)

// messageReader finds the messages in one direction of a WebSocket connection.
// It only reads along: the bytes go on to the other side as they are.
//
// A message is sent as one or more frames. A frame starts with 2 to 14 bytes
// that say what is in it and how long it is (RFC 6455, section 5.2). Between the
// frames of one message there can be control frames: close, ping and pong.
type messageReader struct {
	onMessage func(binary bool, data []byte, size int64)
	onClose   func(code int, reason string)

	head     []byte // of the current frame, as far as it has arrived
	left     uint64 // bytes of the current frame that are still to come
	mask     [4]byte
	position int // in the frame, to know which byte of the mask is next

	binary  bool
	data    []byte // of the current message; only its first store.MaxMessage bytes
	size    int64
	control []byte // the content of the current control frame
}

// The kinds of frames. The first one goes on with the message before it.
const (
	frameContinue = 0
	frameBinary   = 2
	frameClose    = 8 // from here on, all are control frames
)

// maxControl is the longest content that a control frame may have.
const maxControl = 125

func (r *messageReader) read(p []byte) {
	for len(p) > 0 {
		if r.left == 0 { // in the head of a frame
			r.head = append(r.head, p[0])
			p = p[1:]
			if len(r.head) >= 2 && len(r.head) == headLength(r.head[1]) {
				r.startFrame()
			}
			continue
		}
		part := p[:min(uint64(len(p)), r.left)]
		p = p[len(part):]
		r.keep(part)
		r.left -= uint64(len(part))
		if r.left == 0 {
			r.endFrame()
		}
	}
}

// headLength goes by the second byte of a frame: one bit says whether there is
// a mask of 4 bytes, and the rest is the length, or how long the length is.
func headLength(second byte) int {
	length := 2
	switch second & 0x7f {
	case 126:
		length += 2
	case 127:
		length += 8
	}
	if second&0x80 != 0 {
		length += 4
	}
	return length
}

func (r *messageReader) frameKind() byte { return r.head[0] & 0x0f }

func (r *messageReader) startFrame() {
	rest := r.head[2:]
	switch length := r.head[1] & 0x7f; length {
	case 126:
		r.left, rest = uint64(binary.BigEndian.Uint16(rest)), rest[2:]
	case 127:
		r.left, rest = binary.BigEndian.Uint64(rest), rest[8:]
	default:
		r.left = uint64(length)
	}
	// Clients hide what they send with a mask. An empty one changes nothing.
	r.mask, r.position = [4]byte{}, 0
	copy(r.mask[:], rest)

	if kind := r.frameKind(); kind != frameContinue && kind < frameClose {
		r.binary, r.data, r.size = kind == frameBinary, r.data[:0], 0
	}
	if r.left == 0 {
		r.endFrame()
	}
}

// keep adds a part of a frame to its message, up to the limit.
func (r *messageReader) keep(part []byte) {
	kept, limit := &r.data, store.MaxMessage
	if r.frameKind() >= frameClose {
		kept, limit = &r.control, maxControl
	} else {
		r.size += int64(len(part))
	}
	for i, b := range part[:min(len(part), limit-len(*kept))] {
		*kept = append(*kept, b^r.mask[(r.position+i)%4])
	}
	r.position = (r.position + len(part)) % 4
}

func (r *messageReader) endFrame() {
	last := r.head[0]&0x80 != 0
	kind := r.frameKind()
	r.head = r.head[:0]
	switch {
	case kind < frameClose && last:
		r.onMessage(r.binary, r.data, r.size)
		r.data, r.size = r.data[:0], 0
	case kind == frameClose:
		code := closeWithoutCode
		if len(r.control) >= 2 {
			code = int(binary.BigEndian.Uint16(r.control))
			r.control = r.control[2:]
		}
		r.onClose(code, string(r.control))
	}
	r.control = nil
}

// These codes are never sent. RFC 6455 has them for the cases without a code.
const (
	closeWithoutCode = 1005
	closeBroken      = 1006 // the connection ended without a close frame
)
