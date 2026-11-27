// Package herdr speaks herdr's bridge protocol: the newline-delimited
// JSON frames a `herdr terminal session observe|control` stream emits
// and the JSON lines that drive it back.
//
// The protocol is the one herdr documents for third-party clients, not
// its internal binary attach: frames carry rendered ANSI bytes, so a
// terminal emulator consumes them directly. Field names are read
// tolerantly — herdr is young (0.7 → 0.9 inside a few months), and a
// renamed key should cost a fallback, not a broken client.
package herdr

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
)

// Frame kinds a session stream can carry.
const (
	FrameTerminal = "terminal.frame"
	FrameClosed   = "terminal.closed"
	FrameError    = "terminal.error"
)

// Frame is one record from the stream. Data is the decoded ANSI bytes
// of a terminal.frame — the screen delta to write into the pane.
type Frame struct {
	Type string
	Data []byte
	Cols int
	Rows int
	// Full marks a frame that repaints the whole surface rather than a
	// delta, so a client that lost frames can trust it as a baseline.
	Full bool
	Seq  uint64
	// Err carries terminal.error's message and terminal.closed's
	// optional reason.
	Err string
}

// ParseLine reads one NDJSON record. known is false for a type this
// client does not act on, which is not an error: herdr adds records
// over time and an old client should ignore what it cannot use.
func ParseLine(line []byte) (f Frame, known bool, err error) {
	line = []byte(strings.TrimSpace(string(line)))
	if len(line) == 0 {
		return Frame{}, false, nil
	}
	var raw map[string]any
	if err := json.Unmarshal(line, &raw); err != nil {
		// Not a record at all: herdr prints plain-text diagnostics to
		// the same stream, and those are worth showing verbatim.
		return Frame{}, false, fmt.Errorf("herdr: not a record: %s", excerpt(line))
	}
	typ, _ := raw["type"].(string)
	switch typ {
	case FrameTerminal:
		data, err := frameBytes(raw)
		if err != nil {
			return Frame{}, false, err
		}
		return Frame{
			Type: typ,
			Data: data,
			Cols: intOf(raw, "width", "cols", "columns"),
			Rows: intOf(raw, "height", "rows"),
			Full: boolOf(raw, "full"),
			Seq:  uint64(intOf(raw, "seq", "sequence")),
		}, true, nil
	case FrameClosed:
		reason, _ := raw["reason"].(string)
		return Frame{Type: typ, Err: reason}, true, nil
	case FrameError:
		msg, _ := raw["message"].(string)
		if msg == "" {
			msg, _ = raw["error"].(string)
		}
		return Frame{Type: typ, Err: msg}, true, nil
	}
	return Frame{}, false, nil
}

// frameBytes pulls the payload out of a frame record: base64 under one
// of the names herdr has used, else the plain string it was given.
func frameBytes(raw map[string]any) ([]byte, error) {
	for _, key := range []string{"data", "data_base64", "ansi", "ansi_base64", "bytes"} {
		s, ok := raw[key].(string)
		if !ok || s == "" {
			continue
		}
		if b, err := base64.StdEncoding.DecodeString(s); err == nil {
			return b, nil
		}
		return []byte(s), nil // an unencoded payload still renders
	}
	return nil, errors.New("herdr: frame carries no data")
}

func intOf(m map[string]any, keys ...string) int {
	for _, k := range keys {
		switch v := m[k].(type) {
		case float64:
			return int(v)
		case int:
			return v
		case string:
			var n int
			if _, err := fmt.Sscanf(v, "%d", &n); err == nil {
				return n
			}
		}
	}
	return 0
}

func boolOf(m map[string]any, keys ...string) bool {
	for _, k := range keys {
		if b, ok := m[k].(bool); ok {
			return b
		}
	}
	return false
}

// excerpt shortens a line for an error message.
func excerpt(b []byte) string {
	const max = 160
	s := strings.TrimSpace(string(b))
	if len(s) <= max {
		return s
	}
	return s[:max] + "…"
}

// ReadFrames streams records until the reader ends or a record asks to
// stop, handing each to fn. A closed stream without terminal.closed is
// an error: the bridge died rather than the session ending.
func ReadFrames(r io.Reader, fn func(Frame) error) error {
	br := newLineReader(r)
	for {
		line, err := br.next()
		if err == io.EOF {
			return io.ErrUnexpectedEOF
		}
		if err != nil {
			return err
		}
		f, known, err := ParseLine(line)
		if err != nil {
			return err
		}
		if !known {
			continue
		}
		if err := fn(f); err != nil {
			return err
		}
		if f.Type == FrameClosed || f.Type == FrameError {
			return nil
		}
	}
}

// lineReader reads NDJSON without Scanner's 64 KiB ceiling: one frame
// of a full-screen redraw can exceed it.
type lineReader struct {
	r   io.Reader
	buf []byte
}

func newLineReader(r io.Reader) *lineReader { return &lineReader{r: r} }

func (l *lineReader) next() ([]byte, error) {
	for {
		if i := indexByte(l.buf, '\n'); i >= 0 {
			line := l.buf[:i]
			l.buf = l.buf[i+1:]
			return line, nil
		}
		chunk := make([]byte, 64*1024)
		n, err := l.r.Read(chunk)
		if n > 0 {
			l.buf = append(l.buf, chunk[:n]...)
			continue
		}
		if err != nil {
			if err == io.EOF && len(l.buf) > 0 {
				line := l.buf
				l.buf = nil
				return line, nil
			}
			return nil, err
		}
	}
}

func indexByte(b []byte, c byte) int {
	for i := range b {
		if b[i] == c {
			return i
		}
	}
	return -1
}

// Controller writes the commands a control session reads on stdin.
// Only one controller owns a terminal's input and resize at a time.
type Controller struct {
	mu sync.Mutex
	w  io.Writer
}

// NewController drives a control session whose stdin is w.
func NewController(w io.Writer) *Controller { return &Controller{w: w} }

func (c *Controller) send(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err := c.w.Write(append(b, '\n')); err != nil {
		return fmt.Errorf("herdr: send %T: %w", v, err)
	}
	return nil
}

// Input sends raw bytes — keys, paste, mouse reports — to the terminal.
//
// The field is `bytes`, base64: herdr's control reader takes terminal
// input as either `text` (a string it encodes itself) or `bytes` (an
// already-encoded key sequence). An unknown field is ignored rather
// than rejected, so getting this name wrong costs silent input loss —
// which is exactly what a client that stays "working" but types
// nothing looks like.
func (c *Controller) Input(p []byte) error {
	if len(p) == 0 {
		return nil
	}
	return c.send(map[string]any{
		"type":  "terminal.input",
		"bytes": base64.StdEncoding.EncodeToString(p),
	})
}

// Text sends text without the base64 detour: for pastes, which a
// program receives as a bracketed-paste body rather than as keys.
func (c *Controller) Text(s string) error {
	if s == "" {
		return nil
	}
	return c.send(map[string]any{"type": "terminal.input", "text": s})
}

// Resize tells the server the client viewport changed.
func (c *Controller) Resize(cols, rows int) error {
	if cols < 1 || rows < 1 {
		return nil // the server rejects zero-sized viewports
	}
	return c.send(map[string]any{"type": "terminal.resize", "cols": cols, "rows": rows})
}

// Scroll moves the attached viewport by lines in direction ("up" or
// "down"). The server encodes it for the pane, so an application
// without mouse reporting still sees the keys it expects.
func (c *Controller) Scroll(direction string, lines int) error {
	if direction != "down" {
		direction = "up"
	}
	if lines < 1 {
		lines = 1
	}
	return c.send(map[string]any{
		"type":      "terminal.scroll",
		"direction": direction,
		"lines":     lines,
		"source":    "wheel",
	})
}

// Mouse forwards one mouse event at a zero-based cell of the
// controller's viewport. action is down, up, drag or move; button is
// left, right or middle; modifiers is a bitmask (Shift 1, Ctrl 2,
// Alt 4). herdr drops the event for applications that never asked for
// mouse reporting, so a plain shell cannot receive stray clicks.
func (c *Controller) Mouse(action, button string, col, row int, modifiers uint8) error {
	switch action {
	case "up", "drag", "move":
	default:
		action = "down"
	}
	switch button {
	case "right", "middle":
	default:
		button = "left"
	}
	if col < 0 {
		col = 0
	}
	if row < 0 {
		row = 0
	}
	return c.send(map[string]any{
		"type":      "terminal.mouse",
		"action":    action,
		"button":    button,
		"column":    col,
		"row":       row,
		"modifiers": modifiers,
	})
}

// Release gives the terminal back: the server's next controller can
// take input, and this session stops owning resize.
func (c *Controller) Release() error {
	return c.send(map[string]any{"type": "terminal.release"})
}
