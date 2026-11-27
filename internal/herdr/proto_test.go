package herdr

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

// waitTick gives the bridge's key pump a scheduling slice.
func waitTick() { time.Sleep(time.Millisecond) }

func TestParseFrameDecodesBase64(t *testing.T) {
	payload := "\x1b[2J\x1b[Hhi"
	// herdr 0.9.5 shape: base64 under "bytes", the surface size as
	// width/height, and "full" marking a whole-surface repaint.
	line := `{"type":"terminal.frame","bytes":"` + base64.StdEncoding.EncodeToString([]byte(payload)) +
		`","width":120,"height":32,"full":true,"seq":7}`

	f, known, err := ParseLine([]byte(line))
	if err != nil || !known {
		t.Fatalf("parse: known=%v err=%v", known, err)
	}
	if string(f.Data) != payload {
		t.Fatalf("data = %q, want %q", f.Data, payload)
	}
	if f.Cols != 120 || f.Rows != 32 || f.Seq != 7 || !f.Full {
		t.Fatalf("size/seq/full = %dx%d #%d %v", f.Cols, f.Rows, f.Seq, f.Full)
	}
}

// A payload that is not base64 is still terminal output: render it
// rather than dropping the frame.
func TestParseFrameFallsBackToPlainText(t *testing.T) {
	f, known, err := ParseLine([]byte(`{"type":"terminal.frame","data":"plain\ttab"}`))
	if err != nil || !known {
		t.Fatalf("parse: known=%v err=%v", known, err)
	}
	if string(f.Data) != "plain\ttab" {
		t.Fatalf("data = %q", f.Data)
	}
}

// herdr adds record types over releases; an old client must ignore
// what it does not know instead of failing the stream.
func TestParseUnknownTypeIsNotAnError(t *testing.T) {
	if _, known, err := ParseLine([]byte(`{"type":"terminal.bell"}`)); err != nil || known {
		t.Fatalf("known=%v err=%v, want ignored", known, err)
	}
	if _, known, err := ParseLine(nil); err != nil || known {
		t.Fatalf("blank line: known=%v err=%v", known, err)
	}
}

func TestParseClosedAndError(t *testing.T) {
	f, known, err := ParseLine([]byte(`{"type":"terminal.closed","reason":"server shutdown"}`))
	if err != nil || !known || f.Err != "server shutdown" {
		t.Fatalf("closed: %+v known=%v err=%v", f, known, err)
	}
	f, known, err = ParseLine([]byte(`{"type":"terminal.error","message":"pane gone"}`))
	if err != nil || !known || f.Err != "pane gone" {
		t.Fatalf("error: %+v known=%v err=%v", f, known, err)
	}
}

// One frame can exceed bufio.Scanner's ceiling, so the reader grows
// instead of truncating a full-screen redraw.
func TestReadFramesHandlesLongLines(t *testing.T) {
	big := strings.Repeat("x", 200*1024)
	line, _ := json.Marshal(map[string]any{
		"type": "terminal.frame",
		"data": base64.StdEncoding.EncodeToString([]byte(big)),
	})
	in := bytes.NewReader(append(append(line, '\n'), []byte(`{"type":"terminal.closed"}`+"\n")...))

	var got int
	if err := ReadFrames(in, func(f Frame) error {
		got += len(f.Data)
		return nil
	}); err != nil {
		t.Fatalf("read: %v", err)
	}
	if got != len(big) {
		t.Fatalf("decoded %d bytes, want %d", got, len(big))
	}
}

func TestControllerWritesCommands(t *testing.T) {
	var buf syncBuffer
	c := NewController(&buf)
	if err := c.Input([]byte("hi")); err != nil {
		t.Fatal(err)
	}
	if err := c.Text("pasted"); err != nil {
		t.Fatal(err)
	}
	if err := c.Resize(100, 40); err != nil {
		t.Fatal(err)
	}
	if err := c.Scroll("down", 3); err != nil {
		t.Fatal(err)
	}
	if err := c.Mouse("up", "left", 5, 2, 2); err != nil {
		t.Fatal(err)
	}
	if err := c.Release(); err != nil {
		t.Fatal(err)
	}

	// The exact shapes herdr's control reader parses
	// (src/client/terminal_sessions.rs): input takes `bytes` or `text`,
	// scroll takes direction/lines, mouse takes column/row/modifiers.
	want := []map[string]any{
		{"type": "terminal.input", "bytes": base64.StdEncoding.EncodeToString([]byte("hi"))},
		{"type": "terminal.input", "text": "pasted"},
		{"type": "terminal.resize", "cols": 100.0, "rows": 40.0},
		{"type": "terminal.scroll", "direction": "down", "lines": 3.0, "source": "wheel"},
		{"type": "terminal.mouse", "action": "up", "button": "left", "column": 5.0, "row": 2.0, "modifiers": 2.0},
		{"type": "terminal.release"},
	}
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != len(want) {
		t.Fatalf("%d commands, want %d: %q", len(lines), len(want), buf.String())
	}
	for i, line := range lines {
		var got map[string]any
		if err := json.Unmarshal([]byte(line), &got); err != nil {
			t.Fatalf("line %d: %v", i, err)
		}
		wb, _ := json.Marshal(want[i])
		gb, _ := json.Marshal(got)
		if string(gb) != string(wb) {
			t.Fatalf("command %d = %s, want %s", i, gb, wb)
		}
	}
}

// A zero-sized viewport is rejected by the server, so it is never sent.
func TestControllerSkipsEmptyCommands(t *testing.T) {
	var buf syncBuffer
	c := NewController(&buf)
	if err := c.Input(nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Text(""); err != nil {
		t.Fatal(err)
	}
	if err := c.Resize(0, 40); err != nil {
		t.Fatal(err)
	}
	if buf.String() != "" {
		t.Fatalf("sent %q", buf.String())
	}
}

// The bridge's whole job: frames in, rendered bytes out.
func TestBridgeRendersFramesIntoTheTerminal(t *testing.T) {
	var out syncBuffer
	b := &Bridge{
		Frames: strings.NewReader(
			`{"type":"terminal.frame","data":"` + base64.StdEncoding.EncodeToString([]byte("one")) + `"}` + "\n" +
				`{"type":"terminal.frame","data":"` + base64.StdEncoding.EncodeToString([]byte("two")) + `"}` + "\n" +
				`{"type":"terminal.closed"}` + "\n"),
		Out: &out,
	}
	if err := b.Run(t.Context()); err != nil {
		t.Fatalf("run: %v", err)
	}
	if out.String() != "onetwo" {
		t.Fatalf("rendered %q", out.String())
	}
}

// An observer gets no controller: keystrokes are drained so they do not
// echo locally, and nothing is sent anywhere.
func TestBridgeObserverIgnoresKeys(t *testing.T) {
	var out syncBuffer
	b := &Bridge{
		Frames: strings.NewReader(`{"type":"terminal.closed"}` + "\n"),
		Out:    &out,
		Keys:   strings.NewReader("typed"),
	}
	if err := b.Run(t.Context()); err != nil {
		t.Fatalf("run: %v", err)
	}
}

// Keys reach the server as input commands. Driven directly rather than
// through Run: a real terminal read blocks until a key arrives, so Run
// does not wait for the pump — and a test should not race it.
func TestBridgeForwardsKeys(t *testing.T) {
	var sent syncBuffer
	b := &Bridge{Out: io.Discard, Keys: strings.NewReader("ls\r"), Ctrl: NewController(&sent)}
	b.pumpKeys()

	if !strings.Contains(sent.String(), "terminal.input") {
		t.Fatalf("no input sent: %q", sent.String())
	}
	var line map[string]any
	if err := json.Unmarshal([]byte(strings.Split(strings.TrimSpace(sent.String()), "\n")[0]), &line); err != nil {
		t.Fatal(err)
	}
	if line["type"] != "terminal.input" {
		t.Fatalf("sent %v", line)
	}
	// `bytes`, not `data`: herdr ignores fields it does not know, so
	// the wrong name is a client that renders but cannot be typed in.
	want := base64.StdEncoding.EncodeToString([]byte("ls\r"))
	if line["bytes"] != want {
		t.Fatalf("bytes = %v, want %s", line["bytes"], want)
	}
	if _, ok := line["data"]; ok {
		t.Fatalf("sent the ignored data field: %v", line)
	}
}

// A stream that dies without saying so is a failure, not a clean end:
// the pane should show why instead of going quiet.
func TestBridgeReportsTruncatedStream(t *testing.T) {
	b := &Bridge{Frames: strings.NewReader(`{"type":"terminal.frame","data":"eA=="}`), Out: io.Discard}
	err := b.Run(t.Context())
	if err == nil || !strings.Contains(err.Error(), "without closing") {
		t.Fatalf("err = %v", err)
	}
}

func TestRemoteCmdBuildsObserveAndControl(t *testing.T) {
	obs := BridgeArgs{Host: "ubuntu-vm", Pane: "w1:p1", Cols: 120, Rows: 32}
	if got := obs.remoteCmd(); got != "herdr terminal session observe 'w1:p1' --cols 120 --rows 32" {
		t.Fatalf("observe: %q", got)
	}
	ctl := BridgeArgs{Host: "ubuntu-vm", Session: "lab", Pane: "w1:p1", Takeover: true, Cols: 100, Rows: 40}
	if got := ctl.remoteCmd(); got != "herdr --session 'lab' terminal session control 'w1:p1' --takeover --cols 100 --rows 40" {
		t.Fatalf("control: %q", got)
	}
}

// syncBuffer is a bytes.Buffer that the bridge's key pump may write
// while the test reads.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}
