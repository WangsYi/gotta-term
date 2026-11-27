// Package hc talks to herdr-core (`hc`), the terminal runtime behind
// herdr: JSON-RPC 2.0 over `hc connect`'s stdio, switched to framed
// mode so terminal streams and events ride their own channels.
//
// The protocol is documented as OpenRPC (`hc schema`) plus the framing
// in schema/README.md. A connection starts in plain mode — one JSON
// message per line — and `hello {framed:true}` switches it: from then
// on every frame is a 9-byte header and a payload.
package hc

import (
	"encoding/binary"
	"fmt"
	"io"
)

// Frame kinds on a channel.
const (
	kindData            = 0 // channel 0: JSON-RPC; others: stream bytes
	kindCredit          = 1 // u32 LE: bytes the receiver consumed
	kindClose           = 2 // the channel is over; payload may be a JSON reason
	kindResize          = 3 // u16 LE cols, u16 LE rows
	kindFocus           = 4 // one byte: 1 gained focus, 0 lost it
	kindFacts           = 5 // JSON display facts
	kindAutomaticInput  = 6 // terminal-generated reply bytes, not human input
	frameHeaderSize     = 9
	maxFramePayloadSize = 16 << 20
)

// header is a frame's fixed prefix.
type header struct {
	channel uint32
	kind    byte
	length  uint32
}

func readHeader(r io.Reader) (header, error) {
	var b [frameHeaderSize]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return header{}, err
	}
	h := header{
		channel: binary.LittleEndian.Uint32(b[0:4]),
		kind:    b[4],
		length:  binary.LittleEndian.Uint32(b[5:9]),
	}
	if h.length > maxFramePayloadSize {
		return header{}, fmt.Errorf("hc: frame payload %d bytes, over the %d limit", h.length, maxFramePayloadSize)
	}
	return h, nil
}

// writeFrame writes one frame: the header, then the payload.
func writeFrame(w io.Writer, channel uint32, kind byte, payload []byte) error {
	if len(payload) > maxFramePayloadSize {
		return fmt.Errorf("hc: frame payload %d bytes, over the %d limit", len(payload), maxFramePayloadSize)
	}
	buf := make([]byte, frameHeaderSize+len(payload))
	binary.LittleEndian.PutUint32(buf[0:4], channel)
	buf[4] = kind
	binary.LittleEndian.PutUint32(buf[5:9], uint32(len(payload)))
	copy(buf[frameHeaderSize:], payload)
	_, err := w.Write(buf)
	return err
}

// resizePayload is a RESIZE frame's body.
func resizePayload(cols, rows int) []byte {
	if cols < 1 {
		cols = 1
	}
	if rows < 1 {
		rows = 1
	}
	b := make([]byte, 4)
	binary.LittleEndian.PutUint16(b[0:2], uint16(cols))
	binary.LittleEndian.PutUint16(b[2:4], uint16(rows))
	return b
}

// creditPayload is a CREDIT frame's body: the bytes consumed.
func creditPayload(n int) []byte {
	b := make([]byte, 4)
	binary.LittleEndian.PutUint32(b, uint32(n))
	return b
}
