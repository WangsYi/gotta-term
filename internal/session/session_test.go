package session

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"gotta/internal/pty"
)

func newParser() *Session {
	return &Session{shifter: newCupShifter(80)}
}

func TestOSC133Marks(t *testing.T) {
	s := newParser()
	s.feed([]byte("\x1b]7;file://HOST/home/u\x07\x1b]133;A\x07prompt> \x1b]133;B\x07"))
	if s.CWD() != "/home/u" {
		t.Fatalf("cwd %q", s.CWD())
	}
	s.feed([]byte("echo\x1b]133;C\x07hello\n\x1b]133;D;0\x07\x1b]133;A\x07"))
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.region != regionPrompt {
		t.Fatalf("region %d, want prompt", s.region)
	}
}

func TestSplitSequence(t *testing.T) {
	s := newParser()
	// OSC 7 split mid-sequence across reads.
	s.feed([]byte("\x1b]7;file://HOST/D:/wor"))
	s.feed([]byte("k\x07\x1b]133;A\x07"))
	if got := s.CWD(); got != "D:/work" {
		t.Fatalf("cwd %q", got)
	}
	// CSI split. Alt-on only counts while a block runs (stray ?1049h
	// before a block is ignored).
	r := newRunBlock(t, s)
	s.mu.Lock()
	s.running = r
	s.mu.Unlock()
	s.feed([]byte("x\x1b[?10"))
	s.feed([]byte("49h"))
	s.mu.Lock()
	alt := s.alt
	s.mu.Unlock()
	if !alt {
		t.Fatal("alt screen not detected")
	}
	s.feed([]byte("\x1b[?1049l"))
	if s.Alt() {
		t.Fatal("alt screen not left")
	}
}

func TestSTTerminator(t *testing.T) {
	s := newParser()
	s.feed([]byte("\x1b]133;D;42\x1b\\"))
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.region != regionNone {
		t.Fatalf("D with ST terminator not parsed, region %d", s.region)
	}
}

// TestAltResize: on the alternate screen the block's view fills the
// pane, so the size its view fits is the console's — and becomes the
// session's. Off it, the session's rows win over the block's grid, which
// is only as tall as its output.
func TestAltResize(t *testing.T) {
	s := &Session{shifter: newCupShifter(80), cols: 80, rows: 30, pty: &pty.PTY{}, alt: true}
	conn := &blockConn{sess: s}
	conn.running.Store(true)
	conn.Resize(132, 40)
	if s.cols != 132 || s.rows != 40 || s.shifter.cols != 132 {
		t.Fatalf("alt resize: session %dx%d, shifter cols %d", s.cols, s.rows, s.shifter.cols)
	}
	s.mu.Lock()
	s.alt = false
	s.mu.Unlock()
	conn.Resize(90, 7)
	if s.cols != 132 || s.rows != 40 {
		t.Fatalf("non-alt resize changed session to %dx%d", s.cols, s.rows)
	}
}

// TestAltViewResize mounts a running block's terminal the way the pane
// does on the alternate screen — Fill — and resizes the window: the
// size the view fits must reach the console through Conn.Resize, or the
// program never hears the resize and cannot relayout.
func TestAltViewResize(t *testing.T) {
	s := &Session{shifter: newCupShifter(80), cols: 80, rows: 30, pty: &pty.PTY{}, alt: true}
	conn := &blockConn{sess: s}
	conn.running.Store(true)
	conn.pr, conn.pw = io.Pipe()
	term, err := terminal.New(terminal.Options{Conn: conn})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	tt := ui.NewTester(func(c *ui.Context) {
		terminal.View(c, term).Fill()
	}, 500, 300)
	tt.Frame()
	size := func() (int, int) {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.cols, s.rows
	}
	wait := func(different func(c, r int) bool) (int, int) {
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
			if c, r := size(); different(c, r) {
				return c, r
			}
			time.Sleep(10 * time.Millisecond)
			tt.Frame()
		}
		c, r := size()
		return c, r
	}
	c1, r1 := wait(func(c, r int) bool { return c != 80 || r != 30 })
	if r1 <= 0 {
		t.Fatalf("fitted size never reached the session: %dx%d", c1, r1)
	}
	tt.SetSize(700, 500)
	tt.Frame()
	c2, r2 := wait(func(c, r int) bool { return c != c1 || r != r1 })
	if c2 == c1 && r2 == r1 {
		t.Fatalf("window resize did not reach the session: still %dx%d", c1, r1)
	}
	ec, er := term.Size()
	if c2 != ec || r2 != er {
		t.Fatalf("session %dx%d does not match the emulator's %dx%d", c2, r2, ec, er)
	}
}

// newRunBlock gives tests a running block with a live conn+terminal,
// the parts the D event touches.
// A Conn capturing writes, so a test sees what the view sends the
// program (mouse reports etc.).
type capConn struct {
	pr  *io.PipeReader
	pw  *io.PipeWriter
	mu  sync.Mutex
	got []byte
}

func (c *capConn) Read(b []byte) (int, error) { return c.pr.Read(b) }
func (c *capConn) Write(b []byte) (int, error) {
	c.mu.Lock()
	c.got = append(c.got, b...)
	c.mu.Unlock()
	return len(b), nil
}
func (c *capConn) Close() error                { return nil }
func (c *capConn) Resize(cols, rows int) error { return nil }

func (c *capConn) written(s string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.Contains(string(c.got), s)
}

// The wheel reports to a program taking the mouse (SGR ?1006h).
func TestWheelMouseReport(t *testing.T) {
	cap := &capConn{}
	cap.pr, cap.pw = io.Pipe()
	term, err := terminal.New(terminal.Options{Conn: cap})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { term.Close() })
	tt := ui.NewTester(func(c *ui.Context) {
		terminal.View(c, term).Fill()
	}, 400, 200)
	tt.Frame()
	_, _ = cap.pw.Write([]byte("\x1b[?1000h\x1b[?1002h\x1b[?1003h\x1b[?1006h\x1b[?9001h"))
	time.Sleep(100 * time.Millisecond) // the emulator reads asynchronously
	tt.Scroll(200, 100, 0, -120)
	for deadline := time.Now().Add(3 * time.Second); !cap.written("\x1b[<64") && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	if !cap.written("\x1b[<64") {
		cap.mu.Lock()
		t.Fatalf("no wheel report; got %q", cap.got)
	}
}

// The pending-residue filter drops a running block's first control-only
// chunk, but DEC private modes inside it must still reach the block's
// terminal (a TUI's first frame is all sequences: alt screen, mouse,
// bracketed paste).
func TestPendingModes(t *testing.T) {
	s := newParser()
	b := &Block{}
	conn := &blockConn{sess: s}
	conn.pr, conn.pw = io.Pipe()
	b.conn = conn
	s.blocks = []*Block{b}
	s.running = b
	s.region = regionOutput
	s.pending = true

	go s.toBlock([]byte("\x1b[?1049h\x1b[?1000h\x1b[?1003h\x1b[?1006h\x1b[?2004h\x1b[?25l\x1b[1;1H\x1b[2K"))
	buf := make([]byte, 256)
	n, err := conn.pr.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	got := string(buf[:n])
	for _, m := range []string{"\x1b[?1049h", "\x1b[?1000h", "\x1b[?1003h", "\x1b[?1006h", "\x1b[?2004h", "\x1b[?25l"} {
		if !strings.Contains(got, m) {
			t.Errorf("mode %q dropped; got %q", m, got)
		}
	}
	if strings.Contains(got, "\x1b[1;1H") || strings.Contains(got, "\x1b[2K") {
		t.Errorf("residue sequence forwarded; got %q", got)
	}
	if !s.pending {
		t.Error("pending cleared by a control-only chunk")
	}
	// The first text chunk clears pending and forwards untouched.
	go s.toBlock([]byte("hi"))
	buf = make([]byte, 256)
	n, err = conn.pr.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	if s.pending {
		t.Error("pending still set after text")
	}
	if string(buf[:n]) != "hi" {
		t.Fatalf("text chunk = %q", buf[:n])
	}
}

func TestModeSeqs(t *testing.T) {
	in := "\x1b[2K\x1b[?1003htext\x1b[?1006h\x1b]0;t\x07more"
	got := string(modeSeqs([]byte(in)))
	if got != "\x1b[?1003h\x1b[?1006h" {
		t.Fatalf("modeSeqs = %q", got)
	}
	if modeSeqs([]byte("\x1b[?100")) != nil {
		t.Error("unterminated sequence kept")
	}
}

func newRunBlock(t *testing.T, s *Session) *Block {
	t.Helper()
	conn := &blockConn{sess: s}
	conn.pr, conn.pw = io.Pipe()
	conn.running.Store(true)
	term, err := terminal.New(terminal.Options{Conn: conn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { term.Close(); conn.pw.Close() })
	b := &Block{ID: 1, Command: "t", Start: time.Now(), conn: conn, Term: term}
	b.mu.Lock()
	b.running = true
	b.mu.Unlock()
	return b
}

// TestStarted: no prompt mark → not started (slow banner may show);
// once "A" lands the shell is ready even with no blocks.
func TestStarted(t *testing.T) {
	s := newParser()
	if s.Started() {
		t.Fatal("started before any mark")
	}
	s.feed([]byte("\x1b]133;A\x07"))
	if !s.Started() {
		t.Fatal("not started after A")
	}
}

// TestInitBlock: output before the first command block goes to the
// init terminal, sequences included; the prompt line (133;A onward) and
// anything after the first block does not.
func TestInitBlock(t *testing.T) {
	s := newParser()
	s.feed([]byte("PowerShell 7.5.0\r\n"))
	s.feed([]byte("\x1b[36mloading plugin\x1b[0m\r\n"))
	// The first prompt mark ends collection: the prompt render and the
	// PSReadLine repaint are the editor's job, not startup output.
	s.feed([]byte("\x1b]133;A\x07PS D:\\work> \x1b]133;B\x07\x1b[38;5;204mre\x1b[0m"))
	for deadline := time.Now().Add(3 * time.Second); s.InitRows() < 2 && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	if rows := s.InitRows(); rows < 2 {
		t.Fatalf("init rows %d", rows)
	}
	text := s.InitTerm().Text()
	if !strings.Contains(text, "PowerShell 7.5.0") || !strings.Contains(text, "loading plugin") {
		t.Fatalf("init text %q", text)
	}
	for _, bad := range []string{"PS D:", "re"} {
		if strings.Contains(text, bad) {
			t.Fatalf("init collected prompt-region text %q: %q", bad, text)
		}
	}
	s.mu.Lock()
	s.blocks = append(s.blocks, &Block{})
	s.mu.Unlock()
	s.feed([]byte("later-text"))
	time.Sleep(150 * time.Millisecond)
	if strings.Contains(s.InitTerm().Text(), "later-text") {
		t.Fatal("init kept collecting after the first block")
	}
}

func TestAltModes(t *testing.T) {
	s := newParser()
	// Alt only engages while a block runs: stray sequences are ignored.
	s.feed([]byte("\x1b[?1049h"))
	if s.Alt() {
		t.Fatal("alt-on without a running block")
	}
	s.mu.Lock()
	s.running = newRunBlock(t, s)
	s.mu.Unlock()
	for _, seq := range []string{"\x1b[?47h", "\x1b[?1047h", "\x1b[?1049h"} {
		s.feed([]byte(seq))
		if !s.Alt() {
			t.Fatalf("%q did not enter alt", seq)
		}
		s.feed([]byte(strings.Replace(seq, "h", "l", 1)))
		if s.Alt() {
			t.Fatalf("%q did not leave alt", seq)
		}
	}
	// A dead runner clears alt even without the exit sequence.
	s.feed([]byte("\x1b[?1049h"))
	if !s.Alt() {
		t.Fatal("alt-on dropped")
	}
	s.event(event{kind: "D", arg: "0"})
	if s.Alt() {
		t.Fatal("alt stuck after the runner finished")
	}
}

func TestFileURLPath(t *testing.T) {
	for in, want := range map[string]string{
		"file://H/D:/work":      "D:/work",
		"file://H/home/u/a%20b": "/home/u/a b",
		"file:///usr/local/bin": "/usr/local/bin",
		"plain":                 "plain",
	} {
		if got := fileURLPath(in); got != want {
			t.Errorf("fileURLPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestShifter(t *testing.T) {
	s := newCupShifter(80)
	// First absolute row seen is the console row at C: base = 4.
	out := string(s.Feed([]byte("top\n\x1b[5;3Hmid\n\x1b[7;1Hbot")))
	if !strings.Contains(out, "\x1b[1;3H") || !strings.Contains(out, "\x1b[3;1H") {
		t.Fatalf("rows not shifted: %q", out)
	}
	if s.MaxRow() != 3 {
		t.Fatalf("maxRow %d, want 3", s.MaxRow())
	}
}

func TestGitBranch(t *testing.T) {
	d := t.TempDir()
	writeFile(t, d+"/.git/HEAD", "ref: refs/heads/feature/x\n")
	if got := gitBranch(d + "/sub/dir"); got != "feature/x" {
		t.Fatalf("branch %q", got)
	}
	writeFile(t, t.TempDir()+"/.git/HEAD", "0123456789abcdef\n")
	if got := gitBranch(t.TempDir()); got != "" {
		t.Fatalf("detached or missing repo: %q", got)
	}
}

func writeFile(t *testing.T, path, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestForeignMarks(t *testing.T) {
	s := newParser()
	s.nonce = "deadbeef"
	mark := ";gotta=deadbeef"
	// Foreign marks from another integration: ignored for state, stripped.
	s.feed([]byte("\x1b]9;9;\"C:/foreign\"\x07\x1b]633;P;Cwd=C:/x\x07"))
	if s.CWD() != "" {
		t.Fatalf("foreign cwd accepted: %q", s.CWD())
	}
	s.feed([]byte("\x1b]133;A" + mark + "\x07prompt> \x1b]133;B" + mark + "\x07"))
	s.mu.Lock()
	if s.region != regionInput {
		t.Fatalf("region %d, want input", s.region)
	}
	s.mu.Unlock()
	// A foreign C must not open output.
	s.feed([]byte("\x1b]133;C\x07"))
	s.mu.Lock()
	if s.region != regionInput {
		t.Fatalf("foreign C moved region to %d", s.region)
	}
	s.mu.Unlock()
	// Ours does, and foreign OSC inside output is stripped.
	conn := &blockConn{sess: s}
	conn.pr, conn.pw = io.Pipe()
	got := make(chan string, 1)
	go func() {
		buf, _ := io.ReadAll(conn.pr)
		got <- string(buf)
	}()
	b := &Block{conn: conn}
	b.mu.Lock()
	b.running = true
	b.mu.Unlock()
	term, err := terminal.New(terminal.Options{Conn: conn})
	if err != nil {
		t.Fatal(err)
	}
	b.Term = term
	s.blocks = append(s.blocks, b)
	s.running = b
	s.feed([]byte("\x1b]133;C" + mark + "\x07out1\x1b]133;A\x07\x1b]9;9;\"x\"\x07out2\r\n"))
	s.mu.Lock()
	if s.region != regionOutput {
		t.Fatalf("foreign A inside output moved region to %d", s.region)
	}
	s.mu.Unlock()
	// A foreign D does not finish the block; ours does.
	s.feed([]byte("\x1b]133;D;9\x07"))
	if !b.Running() {
		t.Fatal("foreign D finished block")
	}
	s.feed([]byte("\x1b]133;D;9" + mark + "\x07"))
	if b.Running() || b.ExitCode() != 9 {
		t.Fatalf("our D: running=%v exit=%d", b.Running(), b.ExitCode())
	}
	conn.pw.Close()
	out := <-got
	if strings.Contains(out, "133") || strings.Contains(out, "9;9") {
		t.Fatalf("foreign OSC reached block: %q", out)
	}
	if !strings.Contains(out, "out1") || !strings.Contains(out, "out2") {
		t.Fatalf("block output %q", out)
	}
}

// A nested session must not inherit the outer terminal's identity or
// our session markers.
func TestDropEnvName(t *testing.T) {
	for _, name := range []string{
		"GOTTA_NONCE", "GOTTA_BARE", "GOTTA_RAW", "GOTTA_SHELL",
		"WARP_GO_NONCE",
		"TERM_PROGRAM", "TERM_PROGRAM_VERSION", "WT_SESSION", "WT_PROFILE_ID", "VTE_VERSION",
	} {
		if !dropEnvName(name) {
			t.Errorf("%s should not reach a child session", name)
		}
	}
	for _, name := range []string{"PATH", "HOME", "WSLENV", "TERM"} {
		if dropEnvName(name) {
			t.Errorf("%s should reach a child session", name)
		}
	}
}

// A nested ssh session accepts OSC 7 reports that carry no nonce —
// while the flag is set they are the remote cwd; foreign reports stay
// stripped when it's clear.
func TestInlineSSHOSC7(t *testing.T) {
	s := &Session{nonce: "mine", shifter: newCupShifter(80)}
	s.feed([]byte("\x1b]7;file://REMOTE/home/u\x07"))
	if s.CWD() != "" {
		t.Fatalf("foreign report accepted without inline ssh: %q", s.CWD())
	}
	s.inlineSSH.Store(&InlineSSH{Host: "box"})
	s.feed([]byte("\x1b]7;file://REMOTE/home/u\x07"))
	if s.CWD() != "/home/u" {
		t.Fatalf("nested report dropped: %q", s.CWD())
	}
	// A report from another gotta session (remote shell) counts too —
	// the suffix is stripped from the path.
	s.feed([]byte("\x1b]7;file://REMOTE/var/log;gotta=other\x07"))
	if s.CWD() != "/var/log" {
		t.Fatalf("foreign-nonce report: %q", s.CWD())
	}
	s.inlineSSH.Store(nil)
	s.feed([]byte("\x1b]7;file://REMOTE/tmp\x07"))
	if s.CWD() != "/var/log" {
		t.Fatalf("cleared flag still accepts: %q", s.CWD())
	}
}

// When a TUI inside a bare shell dies mid-alt-screen without emitting ?1049l,
// the outer shell's authenticated 133;D returns the terminal to the primary
// screen so plugins/terminal clears leaked mouse and focus modes too.
func TestBareCrashedTUIPromptExitClearsAltAndModes(t *testing.T) {
	s := newParser()
	s.bare = true
	s.nonce = "deadbeef"
	mark := ";gotta=deadbeef"
	s.feed([]byte("\x1b]133;A" + mark + "\x07PS> \x1b]133;B" + mark + "\x07\x1b]133;C" + mark + "\x07"))
	s.feed([]byte("\x1b[?1049h\x1b[?1003h\x1b[?1006h\x1b[?1004hcrashed TUI"))
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if s.Alt() {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !s.Alt() {
		t.Fatalf("expected bare session on alt screen before crash return: s.Alt=%v", s.Alt())
	}

	s.feed([]byte("\x1b]133;D;1" + mark + "\x07\x1b]133;A" + mark + "\x07PS> "))
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !s.Alt() {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if s.Alt() {
		t.Fatalf("stuck alt screen survived 133;D: s.Alt=%v", s.Alt())
	}
	snap := s.PromptSnapshot(24)
	if !snap.HasMarks || snap.InCommand {
		t.Fatalf("expected prompt marks reset after 133;D/A, got %+v", snap)
	}
}

// Raw sessions (ssh, hc attach) have no local shell integration nonce, so
// remote OSC 133 marks from the peer shell still reach terminal.Terminal.
func TestRawForwardsRemoteOSC133PromptMarks(t *testing.T) {
	s := newParser()
	s.bare = true
	s.raw = true
	s.nonce = "localonly"
	s.feed([]byte("\x1b]133;A\x07$ \x1b]133;B\x07\x1b]133;C\x07working\r\n"))
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if s.PromptSnapshot(24).HasMarks {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if snap := s.PromptSnapshot(24); !snap.HasMarks || !snap.InCommand {
		t.Fatalf("raw remote 133;C dropped: %+v", snap)
	}
	s.feed([]byte("\x1b]133;D;0\x07\x1b]133;A\x07$ "))
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !s.PromptSnapshot(24).InCommand {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if snap := s.PromptSnapshot(24); snap.InCommand {
		t.Fatalf("raw remote 133;D/A dropped: %+v", snap)
	}
}
