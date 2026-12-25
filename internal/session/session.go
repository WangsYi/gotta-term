// Package session runs one shell in a pseudo-terminal and splits its
// output into blocks: OSC 133 marks from the shell integration delimit
// prompt, input echo and command output; OSC 7 reports the directory.
// Blocks own the terminal emulators their output renders in.
package session

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"gotta/internal/config"
	"gotta/internal/pty"
	"gotta/internal/shell"
	"gotta/internal/vfs"
)

// Stream is the byte stream backing a Session: a local pseudo-terminal
// (*pty.PTY) or an in-process remote channel (e.g. an SSH PTY channel).
type Stream interface {
	Read([]byte) (int, error)
	Write([]byte) (int, error)
	Resize(cols, rows, width, height int) error
	Close() error
	Exited() <-chan struct{}
	Pid() int
}

// Session is one shell running in a PTY.
type Session struct {
	pty  Stream
	cols int
	rows int

	mu       sync.Mutex
	blocks   []*Block
	nextID   int
	running  *Block
	cwd      string
	git      string
	alt      bool
	exited   bool
	onChange func()
	onDone   []func(*Block)
	onExit   func()
	exitOnce sync.Once
	pending  bool // no block output text forwarded yet for this command
	// pipe carries commands to PowerShell's host reader instead of typing
	// them into the console — nothing echoes, nothing repaints.
	pipe      io.Closer
	pipeErr   error
	pipeReady chan struct{}
	// cmdCh queues commands until the shell connects to the pipe, so
	// Submit never blocks the UI thread on profile load; done closes on
	// Close so queued sends and the pipe writer can leave.
	cmdCh  chan string
	done   chan struct{}
	closed bool

	shellID string // the NewAt shell name, for path translation on paste
	// raw marks a dedicated-pty session (NewRaw — ssh): no shell
	// integration. bare marks a block-free session: the init terminal
	// is the whole pane — its input and resize reach the PTY and no
	// blocks or input editor ever mount. Raw sessions are bare too.
	raw  bool
	bare bool

	// PasteHook sees a paste's data before the program (set by the pane;
	// nil lets everything through as text): return true to take it —
	// paste(text) sends text as a paste, now or later from a goroutine.
	// PasteDest is where pasted files materialize for this session's
	// shell — nil is the local temp dir, a WSL/SSH dest writes under the
	// remote's /tmp.
	PasteHook func(d transfer.Data, paste func(string)) bool
	PasteDest *PasteDest
	// SSHHost is the alias a raw session's ssh connects to ("" for
	// local/WSL panes): the explorer follows it to the remote host.
	// SSHArgs are the extra ssh flags ahead of it ("-p", "2222") so a
	// split reconnect and the explorer use the same endpoint.
	// SSHFS, when non-nil, shares the terminal's underlying SSH connection
	// with the explorer, editor, git panel, paste uploader and mux probes.
	SSHHost string
	SSHArgs []string
	SSHFS   *vfs.SSHFS

	// init collects the console's output before the first command block —
	// profile banners, the first prompt — so startup is visible instead
	// of a dead pane (Warp's initialization blocks).
	init    *initBlock
	started bool // the first prompt arrived: startup is over

	region        int
	pend          []byte
	outBuf        []byte
	shifter       *cupShifter
	lastInterrupt time.Time

	theme    *terminal.Theme
	font     terminal.Font
	bellOn   bool
	noBlink  bool
	copySel  terminal.CopyOnSelect
	openLink func(string) bool
	clipAsk  func(req terminal.ClipboardRequest)
	nonce    string
	// inlineSSH marks a nested ssh inside this local session: set and
	// read cross-thread (the watcher goroutine vs classify's reader).
	inlineSSH atomic.Pointer[InlineSSH]
	lastErr   error

	feedMu   sync.Mutex
	statusMu sync.Mutex
	status   *statusTrack

	// KeyHook intercepts key presses on session terminals before default handling.
	KeyHook func(mods ui.Modifiers, key ui.Key) bool
	// OnCopyHook runs after the terminal copies text to the clipboard.
	OnCopyHook func(terminal.CopySource)
	// OnNotify runs when the session receives a terminal desktop notification
	// via OSC 9, OSC 777, or OSC 99 (urgency: 0=low, 1=normal, 2=critical).
	// Prefer SetOnNotify when updating concurrently with an active session.
	OnNotify func(title, body string, urgency int)
	onNotify func(title, body string, urgency int)
}

// PasteDest is where clipboard files materialize for a session's shell:
// a remote filesystem (WSL's //wsl UNC root via PosixFS, or SSHFS) plus
// the directory and the path prefix the program actually sees.
type PasteDest struct {
	FS     vfs.FS // writes go here; nil means the local temp dir
	Dir    string // materialize dir in FS syntax ("/tmp" or "//wsl…/tmp")
	Show   string // the path prefix the shell pastes ("/tmp")
	Upload bool   // local file paths read+Put too (ssh can't read them)
	Async  bool   // puts run off the UI thread (an ssh call each)
}

const (
	regionNone = iota
	regionPrompt
	regionInput
	regionOutput
)

// New starts the user's shell (see shell.Command) in a PTY of cols×rows
// cells. onChange, set with SetOnChange, runs after state changes, from a
// PTY goroutine; the UI should turn it into an Invalidate.
func New(cols, rows int) (*Session, error) {
	return NewAt(cols, rows, "", "")
}

// NewAt is New on a named shell (see shell.CommandFor) starting in dir
// ("" inherits the process's directory); new tabs and splits take the
// focused pane's cwd.
func NewAt(cols, rows int, sh, dir string) (*Session, error) {
	return newAt(cols, rows, sh, dir, false)
}

// NewBare is NewAt without the command channel or blocks: the pane is a
// plain terminal — the shell's own readline handles input — while the
// integration still reports cwd and prompt marks for the window chrome.
func NewBare(cols, rows int, sh, dir string) (*Session, error) {
	return newAt(cols, rows, sh, dir, true)
}

func newAt(cols, rows int, sh, dir string, bare bool) (*Session, error) {
	if cols <= 0 {
		cols = 120
	}
	if rows <= 0 {
		rows = 30
	}
	path, args, env, err := shell.CommandFor(sh)
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(sh, "wsl:") {
		// wsl.exe hands the distro the Windows folder the app was
		// started in — /mnt/c/.../Programs/gotta for an installed
		// window. "~" is the distro's own home, where a shell should
		// open; wsl.exe expands it itself.
		if dir == "" {
			dir = "~"
		}
		args = wslDirArg(args, dir)
		dir = ""
	} else {
		dir = startDir(dir)
	}
	nonce := make([]byte, 8)
	_, _ = rand.Read(nonce)
	s := &Session{nonce: hex.EncodeToString(nonce), shellID: sh, bare: bare, done: make(chan struct{})}
	// Override, don't duplicate: env names CommandFor sets (WSLENV...)
	// replace the inherited ones, as CreateProcess takes the first of a
	// duplicated name.
	//
	// freshEnv, not os.Environ: this process's copy was made when Gotta
	// started, so a variable edited in the system or user environment
	// since then — a PATH entry, a new API key — would stay invisible to
	// every shell this window opens.
	base := freshEnv()
	// A session spawned inside a gotta pane inherits its markers; a stale
	// GOTTA_NONCE would put the parent session's nonce on this session's
	// prompt marks, so they must not leak into the child. The same goes
	// for the host terminal's identity (an outer WT/Warp pane's values
	// would misreport what these tools are really running in).
	base = slices.DeleteFunc(base, func(e string) bool {
		return dropEnvName(e[:strings.IndexByte(e, '=')])
	})
	for _, kv := range env {
		name := kv[:strings.IndexByte(kv, '=')]
		kept := base[:0]
		for _, e := range base {
			if !strings.EqualFold(e[:strings.IndexByte(e, '=')], name) {
				kept = append(kept, e)
			}
		}
		base = kept
	}
	env = append(base, env...)
	env = append(env, "GOTTA_NONCE="+s.nonce)
	// Terminal identity for host-terminal probes: TERM_PROGRAM as Warp
	// sets it, WT_SESSION so Windows capability checks take the Windows
	// Terminal path rather than falling back to the conhost parent.
	env = append(env,
		"TERM_PROGRAM=Gotta",
		"TERM_PROGRAM_VERSION="+config.CurrentVersion(),
		"WT_SESSION="+sessionGUID(),
	)
	if bare {
		env = append(env, "GOTTA_BARE=1")
	} else if sh == "" || strings.HasPrefix(sh, "pwsh") || strings.HasPrefix(sh, "powershell") {
		// Only PowerShell reads the named-pipe command channel; bash and
		// zsh take commands through the PTY like typed input.
		s.startPipe()
	}
	sess, err := startSession(s, pty.Options{Path: path, Args: args, Env: env, Dir: dir, Cols: cols, Rows: rows})
	if err != nil {
		s.Close()
		return nil, err
	}
	if bare {
		sess.makeInit()
	}
	return sess, nil
}

// startDir is the folder a shell without a named one starts in: the
// account's own. An empty pty.Options.Dir means this process's folder,
// and a window launched from the Start menu or a shortcut runs in its
// install directory — every shell it opened used to start there.
func startDir(dir string) string {
	if dir != "" {
		return dir
	}
	if home, err := os.UserHomeDir(); err == nil {
		return home
	}
	return dir
}

// wslDirArg injects --cd <dir> ahead of --exec so a distro shell lands
// in the POSIX cwd — pty.Options.Dir is a Windows path and could never
// resolve one.
func wslDirArg(args []string, dir string) []string {
	out := make([]string, 0, len(args)+2)
	for _, a := range args {
		if a == "--exec" {
			out = append(out, "--cd", dir)
		}
		out = append(out, a)
	}
	return out
}

// dropEnvName reports an env name a child session must not inherit:
// our own markers (a stale nonce would own the wrong session's prompt
// marks) and the host terminal's identity, which the child overrides
// with ours.
func dropEnvName(name string) bool {
	if strings.HasPrefix(name, "GOTTA_") || strings.HasPrefix(name, "WARP_GO_") {
		return true
	}
	switch name {
	case "TERM_PROGRAM", "TERM_PROGRAM_VERSION", "WT_SESSION", "WT_PROFILE_ID", "VTE_VERSION":
		return true
	}
	return false
}

// sessionGUID formats a random GUID, the shape WT_SESSION takes under
// Windows Terminal (a per-window value — anything non-empty works for
// terminal detection).
func sessionGUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return fmt.Sprintf("{%X-%X-%X-%X-%X}", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// NewWith starts an explicit command instead of the shell (tests).
func NewWith(path string, args []string, cols, rows int) (*Session, error) {
	return startSession(&Session{}, pty.Options{Path: path, Args: args, Cols: cols, Rows: rows})
}

// NewRaw starts path as the pane's process with no shell at all — a
// dedicated session (ssh) where the pane is a direct terminal: no
// blocks, no input editor, exit ends the session.
func NewRaw(path string, args []string, cols, rows int) (*Session, error) {
	return NewRawEnv(path, args, nil, cols, rows)
}

// NewRawEnv is NewRaw with extra environment for the process: a core
// reached through the local one names its machine this way.
func NewRawEnv(path string, args []string, env []string, cols, rows int) (*Session, error) {
	nonce := make([]byte, 8)
	_, _ = rand.Read(nonce)
	s := &Session{nonce: hex.EncodeToString(nonce), raw: true, bare: true, started: true}
	s, err := startSession(s, pty.Options{Path: path, Args: args, Env: env, Cols: cols, Rows: rows})
	if err != nil {
		return nil, err
	}
	s.makeInit()
	return s, nil
}

// NewStream starts a raw/bare session over an already-constructed Stream
// (for example a native Go SSH PTY channel sharing a multiplexed connection).
func NewStream(st Stream, cols, rows int) (*Session, error) {
	if cols <= 0 || rows <= 0 {
		cols, rows = 80, 24
	}
	nonce := make([]byte, 8)
	_, _ = rand.Read(nonce)
	s := &Session{
		nonce:   hex.EncodeToString(nonce),
		raw:     true,
		bare:    true,
		started: true,
		pty:     st,
		cols:    cols,
		rows:    rows,
		shifter: newCupShifter(cols),
		done:    make(chan struct{}),
	}
	s.makeInit()
	go s.route()
	go s.watchExit(st)
	return s, nil
}

// Raw reports a dedicated-pty session (NewRaw).
func (s *Session) Raw() bool { return s.raw }

// Bare reports a block-free session: the pane is a plain terminal (raw
// sessions are bare too).
func (s *Session) Bare() bool { return s.bare }

// IsBare is an alias for Bare.
func (s *Session) IsBare() bool { return s.bare }

// makeInit creates the init terminal (NewRaw needs it live before the
// first output byte).
func (s *Session) makeInit() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.makeInitLocked()
}

// makeInitLocked creates the init terminal. Input and resize reach the PTY
// via initConn when bare, while output bytes are fed synchronously through
// Term.Feed in toBlock so Text() and prompt anchors never lag behind the parser.
func (s *Session) makeInitLocked() bool {
	if s.init != nil {
		return true
	}
	c := &initConn{sess: s, closed: make(chan struct{})}
	var t *terminal.Terminal
	t, err := terminal.New(terminal.Options{
		Conn:          c,
		Scrollback:    4 << 20,
		Theme:         s.theme,
		Font:          s.font,
		Transparent:   true,
		NoBlink:       s.noBlink,
		NoExitMessage: true,
		OnBell:        s.beep,
		OnNotify: func(title, body string) {
			s.emitNotify(title, body, NotifyUrgencyNormal)
		},
		OnSearch: func(_ terminal.SearchStatus) {
			s.changed()
		},
		CopyOnSelect:  s.copySel,
		OpenLink:      s.openLink,
		OnKey: func(mods ui.Modifiers, key ui.Key) bool {
			return s.KeyHook != nil && s.KeyHook(mods, key)
		},
		OnCopy: func(_ string, by terminal.CopySource) {
			if s.OnCopyHook != nil {
				s.OnCopyHook(by)
			}
		},
		ClipboardRead: terminal.ClipboardAsk,
		OnClipboardRequest: func(req terminal.ClipboardRequest) {
			if s.clipAsk != nil {
				s.clipAsk(req)
			} else {
				req.Deny()
			}
		},
		OnPaste: func(d transfer.Data) bool {
			return s.PasteHook != nil && s.PasteHook(d, t.Paste)
		},
	})
	if err != nil {
		_ = c.Close()
		return false
	}
	s.init = &initBlock{conn: c, Term: t}
	return true
}

func startSession(s *Session, opts pty.Options) (*Session, error) {
	var p *pty.PTY
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		p, err = spawnPTY(opts)
		if err == nil {
			break
		}
	}
	if err != nil {
		return nil, err
	}
	s.pty = p
	s.cols, s.rows = opts.Cols, opts.Rows
	s.shifter = newCupShifter(opts.Cols)
	if s.done == nil {
		s.done = make(chan struct{})
	}
	go s.route()
	go s.watchExit(p)
	return s, nil
}

// spawnPTY bounds the wait on pty.Start: a wedged ConPTY CreateProcess
// (conhost activation) can block for minutes in-kernel, so a stuck spawn
// fails and startSession retries on a fresh pseudo-console. The abandoned
// goroutine is harmless: it either never returns or returns to a session
// nobody keeps.
func spawnPTY(opts pty.Options) (*pty.PTY, error) {
	done := make(chan struct{})
	var p *pty.PTY
	var err error
	go func() {
		p, err = pty.Start(opts)
		close(done)
	}()
	select {
	case <-done:
		return p, err
	case <-time.After(20 * time.Second):
		return nil, fmt.Errorf("session: PTY spawn timed out")
	}
}

// SetTheme applies theme to terminals created from now on.
func (s *Session) SetTheme(th *terminal.Theme) {
	s.mu.Lock()
	s.theme = th
	s.mu.Unlock()
}

// Style is the settings-driven terminal appearance and behavior; the
// pane passes it on every change.
type Style struct {
	Theme        *terminal.Theme
	Font         terminal.Font
	Bell         bool
	NoBlink      bool
	CopyOnSelect terminal.CopyOnSelect
}

// ApplyStyle rethemes, refonts and restyles every live terminal plus the
// ones created later.
func (s *Session) ApplyStyle(st Style) {
	s.mu.Lock()
	s.theme, s.font = st.Theme, st.Font
	s.bellOn, s.noBlink, s.copySel = st.Bell, st.NoBlink, st.CopyOnSelect
	terms := make([]*terminal.Terminal, 0, len(s.blocks)+2)
	for _, b := range s.blocks {
		terms = append(terms, b.Term)
	}
	if s.init != nil {
		terms = append(terms, s.init.Term)
	}
	if s.running != nil {
		terms = append(terms, s.running.Term)
	}
	s.mu.Unlock()
	for _, t := range terms {
		t.UseTheme(st.Theme)
		t.SetFont(st.Font)
		t.SetCopyOnSelect(st.CopyOnSelect)
	}
}

// beep rings the audible bell when the setting allows it.
func (s *Session) beep() {
	s.mu.Lock()
	on := s.bellOn
	s.mu.Unlock()
	if on {
		systemBeep()
	}
}

// SetOnExit registers a callback fired once when the shell process ends.
func (s *Session) SetOnExit(fn func()) { s.onExit = fn }

// LastError is the spawn error when the shell could not start.
func (s *Session) LastError() string {
	if s.lastErr != nil {
		return s.lastErr.Error()
	}
	return ""
}

// SetOnDone registers a callback that runs once per finished block.
// It runs from a PTY goroutine.
func (s *Session) SetOnDone(f func(*Block)) {
	s.mu.Lock()
	s.onDone = append(s.onDone, f)
	s.mu.Unlock()
}

func (s *Session) blockDone(b *Block) {
	// Finished blocks shrink to their content height: until settled, a
	// block renders the whole PTY height.
	b.Settle()
	s.mu.Lock()
	fs := make([]func(*Block), len(s.onDone))
	copy(fs, s.onDone)
	s.mu.Unlock()
	for _, f := range fs {
		f(b)
	}
}

// GitBranch is the cached branch of the current directory, recomputed
// when the cwd changes and when each command finishes.
func (s *Session) GitBranch() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.git
}

// SetOnChange sets the invalidation callback (one per session).
// SetOnOpenLink registers the file/URL open callback: Ctrl+click a
// printed path opens it (captured when each block terminal is created).
func (s *Session) SetOnOpenLink(fn func(link string) bool) { s.openLink = fn }

// SetOnClipboardRequest approves OSC 52 clipboard reads (Warp's
// clipboard-access banner).
func (s *Session) SetOnClipboardRequest(fn func(req terminal.ClipboardRequest)) {
	s.clipAsk = fn
}

func (s *Session) SetOnChange(f func()) {
	s.mu.Lock()
	s.onChange = f
	s.mu.Unlock()
}

// Resize changes the PTY's size in cells.
func (s *Session) Resize(cols, rows int) {
	if cols <= 0 || rows <= 0 {
		return
	}
	s.mu.Lock()
	s.cols, s.rows = cols, rows
	if s.shifter != nil {
		s.shifter.cols = cols
	}
	s.mu.Unlock()
	if s.pty != nil {
		s.pty.Resize(cols, rows, 0, 0)
	}
}

// Submit queues a command: it creates a block, then writes the command to
// the PTY, where the pre-exec hook marks it with OSC 133;C.
func (s *Session) Submit(cmd string) *Block {
	s.mu.Lock()
	if s.exited || s.running != nil || s.bare {
		s.mu.Unlock()
		log.Printf("session: submit %q ignored: shell %s", cmd,
			map[bool]string{true: "exited", false: "busy"}[s.exited])
		return nil
	}
	s.nextID++
	b := &Block{ID: s.nextID, Command: cmd, Start: time.Now()}
	b.mu.Lock()
	b.cwd, b.running, b.rows = s.cwd, true, s.rows
	b.mu.Unlock()
	conn := &blockConn{sess: s}
	conn.pr, conn.pw = io.Pipe()
	conn.running.Store(true)
	b.conn = conn
	var t *terminal.Terminal
	t, err := terminal.New(terminal.Options{
		Conn:          conn,
		Scrollback:    8 << 20,
		Theme:         s.theme,
		Font:          s.font,
		Transparent:   true, // the pane paints the theme's fill behind
		NoBlink:       s.noBlink,
		Dir:           b.cwd,
		OnBell:        s.beep,
		OnNotify: func(title, body string) {
			s.emitNotify(title, body, NotifyUrgencyNormal)
		},
		OnSearch: func(_ terminal.SearchStatus) {
			s.changed()
		},
		CopyOnSelect:  s.copySel,
		OpenLink:      s.openLink,
		OnKey: func(mods ui.Modifiers, key ui.Key) bool {
			return s.KeyHook != nil && s.KeyHook(mods, key)
		},
		OnCopy: func(_ string, by terminal.CopySource) {
			if s.OnCopyHook != nil {
				s.OnCopyHook(by)
			}
		},
		ClipboardRead: terminal.ClipboardAsk,
		OnClipboardRequest: func(req terminal.ClipboardRequest) {
			if s.clipAsk != nil {
				s.clipAsk(req)
			} else {
				req.Deny()
			}
		},
		OnPaste: func(d transfer.Data) bool {
			return s.PasteHook != nil && s.PasteHook(d, t.Paste)
		},
	})
	if err != nil {
		s.mu.Unlock()
		return nil
	}
	b.Term = t
	s.blocks = append(s.blocks, b)
	s.running = b
	s.shifter.Reset()
	s.mu.Unlock()
	if err := s.writeCommand(cmd); err != nil {
		s.mu.Lock()
		s.running = nil
		s.alt = false
		s.shifter.alt = false
		s.blocks = s.blocks[:len(s.blocks)-1]
		s.mu.Unlock()
		log.Printf("session: submit %q failed: %v", cmd, err)
		return nil
	}
	return b
}

// SendInput writes bytes to the PTY — answers to a running program's
// prompts, or Ctrl+C as \x03 (see Interrupt).
func (s *Session) SendInput(b []byte) {
	if s.pty != nil {
		s.pty.Write(b)
	}
}

// Pid is the spawned shell's process id — the base of the descendant
// scan that detects a nested ssh client.
func (s *Session) Pid() int {
	if s == nil || s.pty == nil {
		return 0
	}
	return s.pty.Pid()
}

// InlineSSH describes an ssh client detected inside a local shell: its
// target and connection flags, for mounting the remote filesystem.
type InlineSSH struct {
	Host string
	Args []string
}

// SetInlineSSH marks the pane as inside (or back out of) a nested ssh.
// While set, OSC 7 reports without our nonce count as the remote cwd.
func (s *Session) SetInlineSSH(i *InlineSSH) { s.inlineSSH.Store(i) }

// InlineSSH returns the nested-ssh context, nil while local.
func (s *Session) InlineSSH() *InlineSSH { return s.inlineSSH.Load() }

// Blocks returns a snapshot of the block list.
func (s *Session) Blocks() []*Block {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*Block(nil), s.blocks...)
}

// Running returns the block whose command runs, if any.
func (s *Session) Running() *Block {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

// Alt reports whether the running block's program uses the alternate
// screen — the pane shows it full-size while it does.
func (s *Session) Alt() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.alt
}

// Exited reports whether the shell process ended.
func (s *Session) Exited() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.exited
}

// initConn is the input/resize channel of the init block's terminal:
// reads block until Close (output enters synchronously via Term.Feed in
// toBlock); when the session is bare, writes and resizes reach the PTY.
type initConn struct {
	sess      *Session
	closed    chan struct{}
	closeOnce sync.Once
}

func (c *initConn) Read(b []byte) (int, error) {
	<-c.closed
	return 0, io.EOF
}
func (c *initConn) Write(b []byte) (int, error) {
	if c.sess != nil && c.sess.bare && c.sess.pty != nil {
		return c.sess.pty.Write(b)
	}
	return len(b), nil
}
func (c *initConn) Close() error {
	c.closeOnce.Do(func() { close(c.closed) })
	return nil
}
func (c *initConn) Resize(cols, rows int) error {
	if c.sess != nil && c.sess.bare && c.sess.pty != nil {
		return c.sess.pty.Resize(cols, rows, 0, 0)
	}
	return nil
}

type initBlock struct {
	conn *initConn
	Term *terminal.Terminal
}

// InitTerm is the startup-output terminal, nil until the shell writes.
func (s *Session) InitTerm() *terminal.Terminal {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.init == nil {
		return nil
	}
	return s.init.Term
}

// Started reports whether the shell reached its first prompt (any
// prompt mark or a block's existence) — the slow-start banner only
// makes sense while it is false.
func (s *Session) Started() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.started || len(s.blocks) > 0
}

// InitRows is how many non-empty rows the init block shows, capped.
func (s *Session) InitRows() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.init == nil {
		return 0
	}
	n := 0
	for _, l := range strings.Split(s.init.Term.Text(), "\n") {
		if strings.TrimSpace(l) != "" {
			n++
		}
	}
	return min(n, 40)
}

// ShellID is the shell name the session started with ("pwsh",
// "gitbash", "wsl:<distro>"; "" is the default shell).
func (s *Session) ShellID() string { return s.shellID }

// Nonce is the session's unique marker: WSL shells carry it in their
// environment (WSLENV), remote shells get it from the OSC 7 bootstrap —
// process-env probes use it to tell this pane's tree from a host's.
func (s *Session) Nonce() string { return s.nonce }

// CWD is the last directory the shell reported (OSC 7).
func (s *Session) CWD() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cwd
}

// SetInitialCWD seeds the session's initial working directory when created
// from a persisted daemon stream (where TUI agents like Pi/Claude/Codex do
// not emit OSC 7). Any later OSC 7 update overwrites it cleanly.
func (s *Session) SetInitialCWD(dir string) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return
	}
	s.mu.Lock()
	if s.cwd == "" {
		s.cwd = dir
	}
	s.mu.Unlock()
}

// Clear drops all finished blocks and their terminals.
func (s *Session) Clear() {
	s.mu.Lock()
	keep := s.blocks[:0]
	for _, b := range s.blocks {
		if b.Running() {
			keep = append(keep, b)
		} else {
			b.Term.Close()
		}
	}
	s.blocks = keep
	s.mu.Unlock()
	s.changed()
}

// Close ends the session and its terminals.
func (s *Session) Close() {
	s.mu.Lock()
	pipe := s.pipe
	s.pipe = nil
	if s.done != nil && !s.closed {
		s.closed = true
		close(s.done)
	}
	s.mu.Unlock()
	if s.pty != nil {
		s.pty.Close()
	}
	if pipe != nil {
		_ = pipe.Close()
	}
	s.mu.Lock()
	init := s.init
	s.init = nil
	s.mu.Unlock()
	if init != nil {
		_ = init.conn.Close()
		_ = init.Term.Close()
	}
	for _, b := range s.Blocks() {
		b.Term.Close()
	}
}

func (s *Session) changed() {
	s.mu.Lock()
	f := s.onChange
	s.mu.Unlock()
	if f != nil {
		f()
	}
}

// watchExit marks the session exited when the shell process ends: ConPTY
// keeps the output pipe open past the client's death, so Read alone never
// sees it. A short grace lets the last bytes flush first.
func (s *Session) watchExit(p Stream) {
	<-p.Exited()
	time.Sleep(200 * time.Millisecond)
	s.mu.Lock()
	if !s.exited {
		s.exited = true
		// Alt screen died with the program: no ?1049l is coming, and a
		// stuck flag would fall back to the plain layout with the dead
		// TUI frame frozen in its block.
		s.alt = false
		s.shifter.alt = false
		if r := s.running; r != nil {
			r.conn.running.Store(false)
			r.finish(-1)
			s.running = nil
			go s.blockDone(r)
		}
	}
	s.mu.Unlock()
	s.clearStatus()
	s.changed()
	s.exit()
}

// exit fires the onExit callback once.
func (s *Session) exit() {
	s.exitOnce.Do(func() {
		if s.onExit != nil {
			go s.onExit()
		}
	})
}

// route reads the PTY, parses control sequences and feeds block terminals.
func (s *Session) route() {
	buf := make([]byte, 64*1024)
	rawPath := os.Getenv("GOTTA_RAW")
	var raw *os.File
	if rawPath != "" {
		raw, _ = os.Create(rawPath)
		defer raw.Close()
	}
	for {
		n, err := s.pty.Read(buf)
		if n > 0 {
			if raw != nil {
				fmt.Fprintf(raw, "%d %q\n", n, string(buf[:n]))
			}
			s.feed(append([]byte(nil), buf[:n]...))
		}
		if err != nil {
			s.mu.Lock()
			s.exited = true
			s.alt = false
			s.shifter.alt = false
			if r := s.running; r != nil {
				r.conn.running.Store(false)
				r.finish(-1)
				s.running = nil
				go s.blockDone(r)
			}
			s.mu.Unlock()
			s.clearStatus()
			s.changed()
			s.exit()
			return
		}
	}
}

// event is a control sequence the router consumes.
type event struct {
	kind string // "A", "B", "C", "D", "cwd", "alt-on", "alt-off"
	arg  string
}

// feed parses one PTY chunk, dispatching events and block bytes.
func (s *Session) feed(chunk []byte) {
	s.feedMu.Lock()
	defer s.feedMu.Unlock()
	// out accumulates bytes for the current block terminal; it rides on
	// s.outBuf so a redraw flood doesn't reallocate per read.
	out := s.outBuf[:0]
	defer func() { s.outBuf = out }()
	flush := func() {
		if len(out) > 0 {
			s.toBlock(out)
			out = out[:0]
		}
	}
	data := chunk
	if len(s.pend) > 0 {
		// Only copy when a partial sequence carries over.
		data = make([]byte, 0, len(s.pend)+len(chunk))
		data = append(append(data, s.pend...), chunk...)
		s.pend = nil
	}
	i := 0
	for i < len(data) {
		if data[i] != 0x1b {
			j := bytes.IndexByte(data[i:], 0x1b)
			if j < 0 {
				out = append(out, data[i:]...)
				i = len(data)
			} else {
				out = append(out, data[i:i+j]...)
				i += j
			}
			continue
		}
		if i+1 >= len(data) {
			s.pend = append(s.pend, data[i:]...)
			break
		}
		var seqEnd int
		kind := byte(0)
		switch data[i+1] {
		case ']': // OSC: until BEL or ESC\
			kind = 'O'
			for k := i + 2; k < len(data); k++ {
				if data[k] == 0x07 {
					seqEnd = k + 1
					break
				}
				if data[k] == 0x1b && k+1 < len(data) && data[k+1] == '\\' {
					seqEnd = k + 2
					break
				}
			}
			if seqEnd == 0 && len(data)-i < 8192 {
				s.pend = append(s.pend, data[i:]...)
				flush()
				return
			}
		case '[': // CSI: until final byte
			kind = 'C'
			for k := i + 2; k < len(data); k++ {
				if data[k] >= 0x40 && data[k] <= 0x7e {
					seqEnd = k + 1
					break
				}
			}
			if seqEnd == 0 {
				s.pend = append(s.pend, data[i:]...)
				flush()
				return
			}
		default:
			seqEnd = i + 2
		}
		if seqEnd == 0 {
			i = len(data)
			continue
		}
		seq := data[i:seqEnd]
		i = seqEnd
		if kind == 'O' {
			s.scanOSC(seq)
		}
		ev, has, forward := s.classify(seq, kind)
		if has {
			flush()
			altBefore := s.Alt()
			if ev.kind != "remote-133" {
				s.event(ev)
			}
			switch ev.kind {
			case "A", "B", "C", "D":
				arg := ev.kind
				if ev.kind == "D" && ev.arg != "" {
					arg = "D;" + ev.arg
				}
				if s.bare {
					if ev.kind == "D" && altBefore {
						// Top-level shell's foreground command exited (authenticated
						// by GOTTA_NONCE) while the alternate screen remained active:
						// exit alt-screen and clear leaked TUI modes.
						out = append(out, leaveAltSeq...)
						out = append(out, resetLeakedSeq...)
					} else if (ev.kind == "A" || ev.kind == "D") && !s.Alt() {
						out = append(out, resetLeakedSeq...)
					}
					out = append(out, "\x1b]133;"+ev.kind+"\a"...)
					flush()
				}
				if s.bare || ev.kind != "B" {
					s.markPrompt(arg)
				}
			case "remote-133":
				if forward {
					out = append(out, seq...)
					if !s.Alt() && (ev.arg == "A" || ev.arg == "D" || strings.HasPrefix(ev.arg, "D;")) {
						out = append(out, resetLeakedSeq...)
					}
					flush()
				}
				s.markPrompt(ev.arg)
			case "alt-off":
				if forward {
					out = append(out, seq...)
					out = append(out, resetLeakedSeq...)
					flush()
				}
			default:
				if forward {
					out = append(out, seq...)
				}
			}
			continue
		}
		if forward {
			out = append(out, seq...)
		}
	}
	flush()
}

// classify returns the session event a sequence encodes (has) and whether
// to forward it to the current block's terminal (forward). Before the
// first block exists, pre-prompt sequences forward too — the init
// terminal renders the shell's startup output raw. Prompt/input regions
// never forward: our input editor replaces them.
func (s *Session) classify(seq []byte, kind byte) (ev event, has, forward bool) {
	s.mu.Lock()
	forward = s.bare || s.region == regionOutput ||
		(s.region == regionNone && s.running == nil && len(s.blocks) == 0)
	s.mu.Unlock()
	if kind == 'O' {
		b := seq[2:]
		if n := len(b); n > 0 && b[n-1] == 0x07 {
			b = b[:n-1]
		} else if n > 1 && b[n-2] == 0x1b && b[n-1] == '\\' {
			b = b[:n-2]
		}
		// The prefix checks stay on bytes — OSC 8 hyperlinks flood TUI
		// output and a string copy per sequence is measurable churn.
		if bytes.HasPrefix(b, []byte("133;")) {
			rest, mine := s.markArg(string(b[4:]))
			if !mine {
				if (s.raw || s.inlineSSH.Load() != nil) && forward {
					// Forward remote shell OSC 133 marks (e.g. Starship/Oh-My-Posh/Fish
					// over SSH or hc attach) to terminal.Terminal without driving local blocks.
					return event{kind: "remote-133", arg: string(b[4:])}, true, true
				}
				return event{}, false, false // foreign 133: stripped
			}
			switch {
			case rest == "A":
				return event{kind: "A"}, true, false
			case rest == "B":
				return event{kind: "B"}, true, false
			case rest == "C":
				return event{kind: "C"}, true, false
			case strings.HasPrefix(rest, "D"):
				arg := ""
				if p, ok2 := strings.CutPrefix(rest, "D;"); ok2 {
					arg = p
				}
				return event{kind: "D", arg: arg}, true, false
			}
			return event{}, false, false // other 133 marks consumed
		}
		if bytes.HasPrefix(b, []byte("7;")) {
			rest, mine := s.markArg(string(b[2:]))
			if !mine {
				if s.inlineSSH.Load() == nil {
					return event{}, false, false // foreign cwd report: stripped
				}
				// Nested ssh: the remote's report carries no nonce —
				// or another session's — and it IS the cwd now.
				rest = string(b[2:])
				if i := strings.Index(rest, ";gotta="); i >= 0 {
					rest = rest[:i]
				}
			}
			return event{kind: "cwd", arg: rest}, true, false
		}
		if bytes.HasPrefix(b, []byte("633;")) || bytes.HasPrefix(b, []byte("9;9;")) || bytes.Equal(b, []byte("9279")) {
			return event{}, false, false // other tools' marks, reset-grid: stripped
		}
		// Notification OSCs (99, 777;notify, and standalone 9; excluding 9;4;
		// progress) are already parsed by scanOSC; strip them here so forwarding
		// into terminal.Terminal cannot double-fire terminal.Options.OnNotify.
		if bytes.HasPrefix(b, []byte("99;")) ||
			bytes.HasPrefix(b, []byte("777;notify;")) ||
			(bytes.HasPrefix(b, []byte("9;")) && !bytes.HasPrefix(b, []byte("9;4;"))) {
			return event{}, false, false
		}
		return event{}, false, forward
	}
	if kind == 'C' {
		if altEv, ok := csiAltEvent(seq[2:]); ok {
			return altEv, true, forward
		}
		return event{}, false, forward
	}
	return event{}, false, forward
}

func csiAltEvent(body []byte) (event, bool) {
	if len(body) < 4 || body[0] != '?' {
		return event{}, false
	}
	last := body[len(body)-1]
	if last != 'h' && last != 'l' {
		return event{}, false
	}
	params := body[1 : len(body)-1]
	for len(params) > 0 {
		tok := params
		if idx := bytes.IndexByte(params, ';'); idx >= 0 {
			tok = params[:idx]
			params = params[idx+1:]
		} else {
			params = nil
		}
		if bytes.Equal(tok, []byte("1049")) || bytes.Equal(tok, []byte("1047")) || bytes.Equal(tok, []byte("47")) {
			if last == 'h' {
				return event{kind: "alt-on"}, true
			}
			return event{kind: "alt-off"}, true
		}
	}
	return event{}, false
}

// markArg tells whether a 133/7 parameter list carries this session's
// nonce (";gotta=<nonce>") and returns the parameters without it. Other
// prompt tools emit the same OSC codes; only our integration's marks may
// drive the block machine. Sessions without a nonce (tests, direct
// commands) take every mark.
func (s *Session) markArg(rest string) (arg string, mine bool) {
	if s.nonce == "" {
		return rest, !strings.Contains(rest, ";gotta=")
	}
	if before, ok := strings.CutSuffix(rest, ";gotta="+s.nonce); ok {
		return before, true
	}
	return "", false
}

func (s *Session) event(ev event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch ev.kind {
	case "A":
		s.started = true
		s.region = regionPrompt
	case "B":
		s.region = regionInput
	case "C":
		s.started = true
		s.region = regionOutput
		s.shifter.Reset()
		// The reset-grid mark after C leaves a clean console: output rows
		// map 1:1 onto block rows.
		s.shifter.base = 0
		s.pending = true
		if s.running != nil {
			s.running.setCwd(s.cwd)
		}
	case "D":
		s.region = regionNone
		s.git = gitBranch(s.cwd)
		s.alt = false
		s.shifter.alt = false
		if r := s.running; r != nil {
			r.conn.running.Store(false)
			r.mu.Lock()
			r.contentRows = s.shifter.MaxRow()
			r.mu.Unlock()
			code, _ := strconv.Atoi(ev.arg)
			r.finish(code)
			s.running = nil
			go s.blockDone(r)
		}
	case "cwd":
		s.started = true
		s.cwd = fileURLPath(ev.arg)
		s.git = gitBranch(s.cwd)
		if s.running != nil {
			s.running.setCwd(s.cwd)
		}
	case "alt-on":
		if s.bare || s.running != nil {
			s.alt = true
			if !s.bare {
				s.shifter.alt = true
			}
		}
	case "alt-off":
		s.alt = false
		s.shifter.alt = false
	}
	go s.changed()
}

func (s *Session) toBlock(b []byte) {
	s.mu.Lock()
	r := s.running
	region := s.region
	if s.bare || r == nil {
		if !s.bare && (region != regionNone || len(s.blocks) > 0 || s.alt) {
			s.mu.Unlock()
			return
		}
		if s.init == nil {
			if !s.makeInitLocked() {
				s.mu.Unlock()
				return
			}
		}
		it := s.init
		bare := s.bare
		s.mu.Unlock()
		it.Term.Feed(b)
		if !bare {
			// Read-only display: the shell's prompt re-shows the cursor,
			// which reads as a live input box inside the startup block.
			it.Term.Feed([]byte("\x1b[?25l"))
		}
		s.changed()
		return
	}
	s.mu.Unlock()
	if region != regionOutput {
		return
	}
	if s.pending {
		// Before output text begins, drop the prompt-row terminator and
		// any control-only rows; nothing else needs filtering once the
		// grid was reset at the C mark. Private mode sets still forward:
		// a TUI's first frame is all sequences (alt screen, mouse,
		// bracketed paste) and the emulator needs them.
		if strings.TrimSpace(stripANSI(string(b))) == "" {
			if modes := modeSeqs(b); len(modes) > 0 {
				_, _ = r.conn.pw.Write(s.shifter.Feed(modes))
			}
			return
		}
		s.pending = false
	}
	shifted := s.shifter.Feed(b)
	if _, err := r.conn.pw.Write(shifted); err != nil {
		return
	}
	s.changed()
}

// modeSeqs extracts DEC private-mode sequences (ESC [ ? ... final) from
// a stream, the bytes the pending-residue filter must still forward.
func modeSeqs(b []byte) []byte {
	var out []byte
	for i := 0; i+2 < len(b); i++ {
		if b[i] != 0x1b || b[i+1] != '[' || b[i+2] != '?' {
			continue
		}
		for k := i + 3; k < len(b); k++ {
			if b[k] >= 0x40 && b[k] <= 0x7e {
				out = append(out, b[i:k+1]...)
				i = k
				break
			}
		}
	}
	return out
}

// fileURLPath turns the file://host/path URL of an OSC 7 report into a
// path, decoding percent escapes.
func fileURLPath(s string) string {
	rest, ok := strings.CutPrefix(s, "file://")
	if !ok {
		return s
	}
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		rest = rest[i:]
	}
	if u, err := url.PathUnescape(rest); err == nil {
		rest = u
	}
	if len(rest) > 2 && rest[0] == '/' && rest[2] == ':' {
		// Windows drive "/D:/…" → "D:/…"
		rest = rest[1:]
	}
	return rest
}

// stripANSI removes CSI/OSC/ESC sequences and control bytes.
func stripANSI(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] == 0x1b && i+1 < len(s) {
			switch s[i+1] {
			case '[':
				j := i + 2
				for j < len(s) && !(s[j] >= 0x40 && s[j] <= 0x7e) {
					j++
				}
				i = j + 1
				continue
			case ']':
				j := i + 2
				for j < len(s) && s[j] != '\x07' {
					j++
				}
				i = j + 1
				continue
			default:
				i += 2
				continue
			}
		}
		if s[i] >= 0x20 {
			b.WriteByte(s[i])
		}
		i++
	}
	return b.String()
}
