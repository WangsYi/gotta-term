package session

import (
	"io"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
)

// Block is one submitted command and the terminal its output renders in.
// ID, Command and Term are immutable after Submit; the rest are guarded
// by mu — read them through the accessors, which are safe from any
// goroutine.
type Block struct {
	ID      int
	Command string
	Start   time.Time
	Term    *terminal.Terminal
	conn    *blockConn

	mu          sync.RWMutex
	running     bool
	exitCode    int
	end         time.Time
	cwd         string
	gitBranch   string
	rows        int // rows the view shows
	contentRows int // deepest row the output stream wrote
}

// Running reports whether the command is still running.
func (b *Block) Running() bool {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.running
}

// ExitCode is the command's exit code, valid once !Running.
func (b *Block) ExitCode() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.exitCode
}

// Cwd is the directory the command ran in.
func (b *Block) Cwd() string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.cwd
}

// GitBranch is the cwd's branch at finish, "" outside a repository.
func (b *Block) GitBranch() string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.gitBranch
}

// StartedAt is the block's start time; EndedAt its finish (zero while
// running).
func (b *Block) StartedAt() time.Time { return b.Start }
func (b *Block) EndedAt() time.Time {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.end
}

// Duration the command took, or is taking.
func (b *Block) Duration() time.Duration {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.end.IsZero() {
		return time.Since(b.Start)
	}
	return b.end.Sub(b.Start)
}

// Output is the text of the block's screen and scrollback.
func (b *Block) Output() string { return b.Term.Text() }

// DisplayRows is how many terminal rows the block's view should show.
func (b *Block) DisplayRows() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.rows
}

func (b *Block) setCwd(d string) {
	b.mu.Lock()
	b.cwd = d
	b.mu.Unlock()
}

func (b *Block) finish(code int) {
	b.mu.Lock()
	b.running = false
	b.exitCode = code
	b.end = time.Now()
	b.gitBranch = gitBranch(b.cwd)
	b.mu.Unlock()
	// Finished blocks show no cursor. Home it first: shrinking the view
	// to the content height keeps the cursor's row on screen, and the
	// cursor sits below the output, so an unhomed cursor would push the
	// content into scrollback and leave a blank row painted.
	b.Term.Feed([]byte("\x1b[H\x1b[?25l"))
	// The pipe stays open: closing it would end the terminal's read loop
	// and take the WritePTY replies (DSR probes) with it.
}

// Settle grows the terminal until its scrollback is exhausted so all
// output is on screen, then reports the content's height. Text() is
// invariant under the resize pull-back — it counts scrollback too — so
// exhaustion is read off the cursor: a DSR (ESC[6n) after each growth
// reports the cursor's row, which follows its line as rows return from
// scrollback and stabilizes when it is empty. Call it after a block
// finishes; safe on the UI thread.
func (b *Block) Settle() {
	t := b.Term
	cols, rows := t.Size()
	prev := 0
	for rows < 16384 {
		t.Resize(cols, rows+512)
		_, rows = t.Size()
		row := b.cursorRow()
		if row <= prev {
			break
		}
		prev = row
	}
	// Trailing empty rows show nothing: the displayed height is the last
	// line with content.
	text := t.Text()
	lines := 0
	for i, l := range strings.Split(text, "\n") {
		if strings.TrimSpace(l) != "" {
			lines = i + 1
		}
	}
	b.mu.Lock()
	// The text height is authoritative: repaint erases can leave the cursor
	// far below the last line with content.
	b.rows = lines
	b.mu.Unlock()
}

// cursorRow feeds a DSR (ESC[6n) and returns the row the emulator reports,
// or -1 when none comes.
func (b *Block) cursorRow() int {
	b.conn.respMu.Lock()
	b.conn.resp = b.conn.resp[:0]
	b.conn.respMu.Unlock()
	b.Term.Feed([]byte("\x1b[6n"))
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		b.conn.respMu.Lock()
		resp := string(b.conn.resp)
		b.conn.respMu.Unlock()
		var last []string
		for _, m := range dsrRe.FindAllStringSubmatch(resp, -1) {
			last = m
		}
		if last != nil {
			row, _ := strconv.Atoi(last[1])
			return row
		}
		time.Sleep(10 * time.Millisecond)
	}
	return -1
}

var dsrRe = regexp.MustCompile(`\x1b\[(\d+);(\d+)R`)

// blockConn connects one block's terminal to the session: the router
// pushes the block's output through a pipe the terminal reads; keystrokes
// go to the PTY while the block runs; emulator reports (DSR) are captured
// once it finished.
type blockConn struct {
	pr      *io.PipeReader
	pw      *io.PipeWriter
	sess    *Session
	running atomic.Bool

	respMu sync.Mutex
	resp   []byte
}

func (c *blockConn) Read(b []byte) (int, error) { return c.pr.Read(b) }
func (c *blockConn) Write(b []byte) (int, error) {
	if c.running.Load() {
		return c.sess.pty.Write(b)
	}
	c.respMu.Lock()
	c.resp = append(c.resp, b...)
	c.respMu.Unlock()
	return len(b), nil
}
func (c *blockConn) Close() error { return nil }

// Resize keeps ConPTY at pane geometry. Off the alternate screen that is
// the session's size, the block's grid being only as tall as its output;
// on it the block's view fills the pane, so the size the view fitted is
// the console's — and it becomes the session's for when the program
// leaves, the pane's handles reporting no bounds while unmounted.
func (c *blockConn) Resize(cols, rows int) error {
	if !c.running.Load() {
		return nil
	}
	c.sess.mu.Lock()
	if c.sess.alt {
		c.sess.cols, c.sess.rows = cols, rows
		c.sess.shifter.cols = cols
	} else {
		rows = c.sess.rows
	}
	c.sess.mu.Unlock()
	return c.sess.pty.Resize(cols, rows, 0, 0)
}
