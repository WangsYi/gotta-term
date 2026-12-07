package hc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// DefaultBin returns the local hc binary selected by CurrentConfig, falling
// back through PATH, herdr-core's default install dir, Gotta-managed core, and
// the app-bundled core before "hc.exe"/"hc".
func DefaultBin() string {
	cfg := CurrentConfig()
	switch NormalizeMode(cfg.Mode) {
	case ModeCustom:
		if p := cleanBinaryPath(cfg.CustomPath); p != "" {
			return p
		}
	case ModeSystem:
		if p := lookPath(); p != "" {
			return p
		}
	case ModeManaged:
		if p := ManagedBin(); p != "" {
			return p
		}
		if p := BundledBin(); p != "" {
			return p
		}
	default:
		if p := lookPath(); p != "" {
			return p
		}
		if p := installDirBin(); p != "" {
			return p
		}
		if p := ManagedBin(); p != "" {
			return p
		}
		if p := BundledBin(); p != "" {
			return p
		}
	}
	return binName()
}

// ErrServerStopped reports that a NoAutoStart connection found the target
// herdr-core server stopped and refused to start it.
var ErrServerStopped = errors.New("hc server is not running")

// IsServerStopped reports whether err indicates the target hc server is stopped.
func IsServerStopped(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, ErrServerStopped) || strings.Contains(strings.ToLower(err.Error()), "hc server is not running")
}

// Options describe how to reach a core.
type Options struct {
	// Bin is the local hc; "" means DefaultBin.
	Bin string
	// Machine runs the core on another machine: the value is the hc
	// `machine add` name, which the local core reaches through its own
	// connection plumbing.
	Machine string
	// Via reaches a core directly over ssh ("user@host"), without the
	// local core: ssh runs hc on that machine and we talk to it over
	// the pipe. Machine is not used then.
	Via string
	// Wsl reaches a core in a WSL distro: wsl.exe runs hc there. The
	// name is the distro; "" is the default one. Machine and Via are
	// not used then.
	Wsl string
	// Session picks a named hc session ("" is the default one).
	Session string
	// NoAutoStart refuses to start a stopped target server when connecting
	// (returning ErrServerStopped instead). Background auto-reconnect uses
	// this so stopping hc externally stays stopped.
	NoAutoStart bool
}

// Conn is one live connection to a core: the `hc connect` child, its
// framed channels, and the requests in flight on channel 0.
type Conn struct {
	opts Options
	cmd  *exec.Cmd
	in   io.WriteCloser
	wmu  sync.Mutex // one frame at a time on the wire

	mu      sync.Mutex
	nextID  int64
	pending map[int64]chan response
	streams map[uint32]*Stream
	closed  bool
	err     error

	hello HelloResult

	// home is the account's folder where the core runs: the folder a
	// new terminal starts in when nothing names another. Asked once at
	// connect, since a hop's shell starts in the app's own directory.
	home string

	// OnEvent sees every events.subscribe notification.
	OnEvent func(Event)
	onClose func(error)

	// RunFunc and RmFunc stand in for socket calls when there is no
	// core behind the connection: a test drives the pane layout this way
	// without a herdr-core of its own. Nil means the real call.
	RunFunc    func(context.Context, RunParams) (RunResult, error)
	RmFunc     func(context.Context, string) error
	KillFunc   func(context.Context, string) error
	KeepFunc   func(context.Context, string, bool) error
	DocGetFunc func(ctx context.Context, name, on string) (Doc, error)
	DocSetFunc func(ctx context.Context, name, on string, value any, version uint64) (uint64, error)
}

type response struct {
	result json.RawMessage
	err    error
}

// shellQuote quotes one word for the far side's shell, when it needs
// it: ssh joins its arguments into one command line, so a session name
// with a space has to travel quoted.
func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	if strings.IndexFunc(s, func(r rune) bool {
		return r <= ' ' || r == '\'' || r == '"' || r == '\\' || r == '$' || r == '`'
	}) >= 0 {
		return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
	}
	return s
}

// SSHBin prefers Windows' native OpenSSH client when present: Git's MSYS ssh
// exits under ConPTY and breaks attach panes.
func SSHBin() string {
	if runtime.GOOS == "windows" {
		if root := os.Getenv("SystemRoot"); root != "" {
			p := filepath.Join(root, "System32", "OpenSSH", "ssh.exe")
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				return p
			}
		}
	}
	return "ssh"
}

// SSHShCommand wraps a POSIX sh snippet for execution over ssh, escaping any
// embedded single quotes so arguments such as `--session 'my work'` survive
// the remote login shell intact.
func SSHShCommand(line string) string {
	return "sh -c " + shellQuote(line)
}

func farPathExport() string {
	return `export PATH="$HOME/.local/bin:$HOME/.cargo/bin:/usr/local/bin:$PATH"`
}

func sessionArg(args []string) string {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "--session" && args[i+1] != "" {
			return args[i+1]
		}
	}
	return ""
}

// FarHCLine is the far side's line for an hc subcommand. The PATH
// prefix puts ~/.local/bin first — where DeployLinux installs — since
// the non-interactive shells ssh and wsl run rarely have it. The server
// guard starts the core when none is up (redirecting stdin from /dev/null
// so daemon startup never steals bytes like the hello request queued on
// ssh stdin, falling back to `server restart` when a crashed core left a
// stale socket, and waiting briefly until `server status` reports ready).
func FarHCLine(args []string) string {
	return farHCLine(args, true)
}

func farHCLine(args []string, autoStart bool) string {
	parts := []string{"hc"}
	for _, a := range args {
		parts = append(parts, shellQuote(a))
	}
	sessEnv := ""
	sessFlag := ""
	if s := sessionArg(args); s != "" {
		qs := shellQuote(s)
		sessEnv = `export HC_SESSION=` + qs + `; `
		sessFlag = ` --session ` + qs
	}
	statusCmd := `hc server status` + sessFlag + ` </dev/null >/dev/null 2>&1`
	startOrFail := `if command -v hc >/dev/null 2>&1 && ! ` + statusCmd + `; then ` +
		`echo "hc server is not running" >&2; exit 1; fi; `
	if autoStart {
		startCmd := `(hc server start` + sessFlag + ` </dev/null >/dev/null 2>&1 || hc server restart` + sessFlag + ` </dev/null >/dev/null 2>&1)`
		startOrFail = `if command -v hc >/dev/null 2>&1 && ! ` + statusCmd + `; then ` +
			startCmd + `; ` +
			`_i=0; while [ "$_i" -lt 25 ] && ! ` + statusCmd + `; do _i=$((_i+1)); sleep 0.2 2>/dev/null || sleep 1; done; ` +
			`fi; `
	}
	// cd first: a shell we start over wsl.exe inherits this app's folder,
	// and a core started there opens every new terminal in it.
	return `cd "$HOME" 2>/dev/null; ` +
		farPathExport() + `; ` +
		sessEnv +
		// The core hands this to the shells it runs; a shell whose update
		// banner crashes it at startup (a 7.6.x zh-Hans layout bug) would
		// die before its prompt in every terminal the core opens.
		`export POWERSHELL_UPDATECHECK=Off; ` +
		startOrFail +
		`exec ` + strings.Join(parts, " ")
}

// hcConnectCmd builds the process behind a connection: the local hc,
// or one on another machine reached over ssh or wsl. The remote hcs
// are whatever those machines have; ours is not involved there.
func hcConnectCmd(opts Options, args []string) *exec.Cmd {
	line := farHCLine(args, !opts.NoAutoStart)
	switch {
	case opts.Wsl != "":
		cmd := exec.Command("wsl.exe", "-d", opts.Wsl, "sh", "-c", line)
		hideWindow(cmd)
		return cmd
	case opts.Via != "":
		cmd := exec.Command(SSHBin(),
			"-o", "ServerAliveInterval=15",
			"-o", "ServerAliveCountMax=3",
			opts.Via, SSHShCommand(line))
		hideWindow(cmd)
		return cmd
	}
	bin := opts.Bin
	if bin == "" {
		bin = DefaultBin()
	}
	ensureLocalConPTY(bin)
	cmd := exec.Command(bin, args...)
	hideWindow(cmd)
	// A core this connection has to start inherits our folder; starting
	// it in the account's own folder is what makes a new terminal open
	// at ~ rather than at the app's install directory.
	if home, err := os.UserHomeDir(); err == nil {
		cmd.Dir = home
	}
	// The core hands its environment to every shell it runs, and a
	// pwsh 7.6.6 banner crash there is the same crash as in a pane:
	// the update-check switch is off for the shells it will spawn.
	env := append(os.Environ(), "POWERSHELL_UPDATECHECK=Off")
	if opts.Machine != "" {
		env = append(env, "HC_MACHINE="+opts.Machine)
	}
	if opts.Session != "" {
		env = append(env, "HC_SESSION="+opts.Session)
	}
	cmd.Env = env
	return cmd
}

// farHome asks the machine a hop reaches where its account lives: the
// core's own folder is the answer for this machine, but a shell run by
// wsl.exe gets Windows' working directory, which lands the terminal in
// /mnt/c/.../Programs/gotta. "" when the machine does not answer.
func farHome(opts Options) string {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	switch {
	case opts.Wsl != "":
		cmd = exec.CommandContext(ctx, "wsl.exe", "-d", opts.Wsl, "sh", "-c", `printf %s "$HOME"`)
	case opts.Via != "":
		cmd = exec.CommandContext(ctx, SSHBin(), opts.Via, `printf %s "$HOME"`)
	default:
		return ""
	}
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// tailWriter keeps the last max bytes written while optionally forwarding to dst.
type tailWriter struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
	dst io.Writer
}

func (t *tailWriter) Write(p []byte) (int, error) {
	t.mu.Lock()
	if len(p) >= t.max {
		t.buf.Reset()
		t.buf.Write(p[len(p)-t.max:])
	} else {
		if over := t.buf.Len() + len(p) - t.max; over > 0 {
			t.buf.Next(over)
		}
		t.buf.Write(p)
	}
	t.mu.Unlock()
	if t.dst != nil {
		_, _ = t.dst.Write(p)
	}
	return len(p), nil
}

func (t *tailWriter) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(t.buf.String())
}

func runLocalHCSub(ctx context.Context, opts Options, bin string, timeout time.Duration, sub ...string) error {
	if opts.Session != "" {
		sub = append(sub, "--session", opts.Session)
	}
	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(rctx, bin, sub...)
	hideWindow(cmd)
	if home, err := os.UserHomeDir(); err == nil {
		cmd.Dir = home
	}
	env := append(os.Environ(), "POWERSHELL_UPDATECHECK=Off")
	if opts.Session != "" {
		env = append(env, "HC_SESSION="+opts.Session)
	}
	cmd.Env = env
	return cmd.Run()
}

func localServerRunning(ctx context.Context, opts Options, bin string) bool {
	return runLocalHCSub(ctx, opts, bin, 5*time.Second, "server", "status") == nil
}

// ensureLocalServer starts a stopped local hc server when a direct local
// handshake fails, mirroring FarHCLine's guard for remote/WSL hops.
func ensureLocalServer(ctx context.Context, opts Options) bool {
	if opts.Wsl != "" || opts.Via != "" || ctx.Err() != nil {
		return false
	}
	bin := opts.Bin
	if bin == "" {
		bin = DefaultBin()
	}
	ensureLocalConPTY(bin)
	run := func(sub ...string) error {
		return runLocalHCSub(ctx, opts, bin, 8*time.Second, sub...)
	}
	if run("server", "status") == nil {
		return false // already running — the failure was elsewhere
	}
	if run("server", "start") != nil {
		_ = run("server", "restart")
	}
	for i := 0; i < 15 && ctx.Err() == nil; i++ {
		if run("server", "status") == nil {
			return true
		}
		time.Sleep(200 * time.Millisecond)
	}
	return true
}

func connectOnce(ctx context.Context, opts Options, args []string) (*Conn, bool, error) {
	cmd := hcConnectCmd(opts, args)
	hideWindow(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, false, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	stderr := &tailWriter{max: 1024, dst: os.Stderr}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return nil, false, fmt.Errorf("hc: start %s: %w", cmd.Path, err)
	}
	c := &Conn{opts: opts, cmd: cmd, in: stdin, pending: map[int64]chan response{}, streams: map[uint32]*Stream{}}

	// Plain mode first: the handshake is a line of JSON and a line back.
	br := bufio.NewReaderSize(stdout, 256<<10)
	if err := c.helloPlain(ctx, br); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if detail := compactStderr(stderr.String()); detail != "" {
			return nil, true, fmt.Errorf("%w (%s)", err, detail)
		}
		return nil, true, err
	}
	go c.readFrames(br)
	return c, true, nil
}

func compactStderr(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	lines := strings.Split(s, "\n")
	var out []string
	for i := len(lines) - 1; i >= 0 && len(out) < 2; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			out = append([]string{l}, out...)
		}
	}
	joined := strings.Join(out, " | ")
	if len(joined) > 220 {
		return joined[len(joined)-220:]
	}
	return joined
}

// Connect starts a core connection and completes the handshake: plain
// JSON-RPC until hello says framed, framed from then on.
func Connect(ctx context.Context, opts Options) (*Conn, error) {
	directLocal := opts.Wsl == "" && opts.Via == ""
	if directLocal && ctx.Err() == nil {
		bin := opts.Bin
		if bin == "" {
			bin = DefaultBin()
		}
		if opts.NoAutoStart {
			if !localServerRunning(ctx, opts, bin) {
				return nil, ErrServerStopped
			}
		} else {
			ensureLocalConPTY(bin)
			healLocalServerIfRedirectionTrust(ctx, opts, bin)
		}
	}
	args := []string{"connect"}
	if opts.Session != "" {
		args = append(args, "--session", opts.Session)
	}
	c, started, err := connectOnce(ctx, opts, args)
	if err != nil && started && directLocal && !opts.NoAutoStart && ctx.Err() == nil {
		if ensureLocalServer(ctx, opts) {
			if c2, _, err2 := connectOnce(ctx, opts, args); err2 == nil {
				c, err = c2, nil
			} else {
				err = err2
			}
		}
	}
	if err != nil {
		return nil, err
	}
	if opts.Wsl != "" || opts.Via != "" {
		c.home = farHome(opts)
	} else if home, err := os.UserHomeDir(); err == nil {
		c.home = home
	}
	return c, nil
}

// helloPlain runs the handshake before framing is on. One goroutine
// owns br and reads lines until the answer; it returns the moment the
// answer is parsed, so not one byte of the framed stream that follows
// can be eaten by a lingering line read. The timeout and the context
// abandon the read; Connect kills the child on error, unblocking the
// reader with EOF.
func (c *Conn) helloPlain(ctx context.Context, br *bufio.Reader) error {
	msg := map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "hello",
		"params":  map[string]any{"framed": true, "generation": 1},
	}
	b, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	c.wmu.Lock()
	_, werr := c.in.Write(append(b, '\n'))
	c.wmu.Unlock()
	if werr != nil {
		return fmt.Errorf("hc: hello: %w", werr)
	}

	type line struct {
		ID     int64           `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  *rpcError       `json:"error"`
	}
	// Buffered so the reader never blocks after its final answer and
	// never loops back into ReadBytes: the framed bytes that follow the
	// reply stay in br for readFrames.
	result := make(chan error, 1)
	go func() {
		for {
			text, err := br.ReadBytes('\n')
			if err != nil && len(text) == 0 {
				result <- fmt.Errorf("hc: hello: %w", err)
				return
			}
			var l line
			if uerr := json.Unmarshal(text, &l); uerr != nil {
				if err != nil {
					result <- fmt.Errorf("hc: hello: %w", err)
					return
				}
				continue // a diagnostic line, not the answer
			}
			if l.Error != nil {
				result <- fmt.Errorf("hc: hello: %w", l.Error)
				return
			}
			if len(l.Result) == 0 {
				if err != nil {
					result <- fmt.Errorf("hc: hello: %w", err)
					return
				}
				continue
			}
			if uerr := json.Unmarshal(l.Result, &c.hello); uerr != nil {
				result <- fmt.Errorf("hc: hello result: %w", uerr)
				return
			}
			if !c.hello.Framed {
				result <- errors.New("hc: the core would not switch to framed mode (needed for terminal streams)")
				return
			}
			result <- nil
			return
		}
	}()
	var timerCh <-chan time.Time
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		timer := time.NewTimer(20 * time.Second)
		defer timer.Stop()
		timerCh = timer.C
	}
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-timerCh:
		return errors.New("hc: no answer to hello")
	}
}

// Hello is the handshake's answer: version, methods, features.
func (c *Conn) Hello() HelloResult { return c.hello }

// Home is the account's folder on the machine the core runs on, or ""
// when it could not be asked. A terminal started without a folder lands
// wherever the core itself was started, which for a hop is this app's
// install directory.
func (c *Conn) Home() string { return c.home }

// Close drops the connection: the child exits and pending calls fail.
func (c *Conn) Close() error {
	err := errors.New("hc: connection closed")
	if !c.terminate(err) {
		return nil
	}
	if c.in != nil {
		_ = c.in.Close()
	}
	if c.cmd == nil {
		// A connection with no process behind it — a fixture that
		// answers the calls itself. There is nothing to hang up.
		return nil
	}
	if c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
	}
	return c.cmd.Wait()
}

// readFrames is the one reader of the child's stdout: it routes JSON
// replies, stream bytes, closes and resize notices.
func (c *Conn) readFrames(br *bufio.Reader) {
	for {
		hdr, err := readHeader(br)
		if err != nil {
			c.fail(fmt.Errorf("hc: connection ended: %w", err))
			return
		}
		payload := make([]byte, hdr.length)
		if _, err := io.ReadFull(br, payload); err != nil {
			c.fail(fmt.Errorf("hc: truncated frame: %w", err))
			return
		}
		switch hdr.kind {
		case kindData:
			if hdr.channel == 0 {
				c.deliverJSON(payload)
			} else {
				c.deliverStream(hdr.channel, payload)
			}
		case kindCredit:
			// The core consumed frames of ours; nothing to track: we
			// credit as we write, so its window never runs dry.
		case kindClose:
			c.closeStream(hdr.channel, string(payload))
		case kindResize:
			if hdr.channel != 0 && len(payload) >= 4 {
				cols := int(uint16(payload[0]) | uint16(payload[1])<<8)
				rows := int(uint16(payload[2]) | uint16(payload[3])<<8)
				c.deliverResize(hdr.channel, cols, rows)
			}
		}
	}
}

func (c *Conn) deliverJSON(payload []byte) {
	var msg struct {
		ID     json.RawMessage `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  *rpcError       `json:"error"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(payload, &msg); err != nil {
		return
	}
	if msg.Method == "event" {
		var ev Event
		if err := json.Unmarshal(msg.Params, &ev); err == nil && c.OnEvent != nil {
			c.OnEvent(ev)
		}
		return
	}
	if len(msg.ID) == 0 {
		return
	}
	var id int64
	if err := json.Unmarshal(msg.ID, &id); err != nil {
		return
	}
	c.mu.Lock()
	ch, ok := c.pending[id]
	delete(c.pending, id)
	c.mu.Unlock()
	if !ok {
		return
	}
	if msg.Error != nil {
		ch <- response{err: msg.Error}
		return
	}
	ch <- response{result: msg.Result}
}

func (c *Conn) deliverStream(channel uint32, b []byte) {
	c.mu.Lock()
	s := c.streams[channel]
	c.mu.Unlock()
	if s == nil {
		return
	}
	s.data(b)
	// Credit what we took, so the core keeps sending.
	_ = c.writeFrame(channel, kindCredit, creditPayload(len(b)))
}

func (c *Conn) deliverResize(channel uint32, cols, rows int) {
	c.mu.Lock()
	s := c.streams[channel]
	c.mu.Unlock()
	if s != nil && s.onResize != nil {
		s.onResize(cols, rows)
	}
}

func (c *Conn) closeStream(channel uint32, reason string) {
	c.mu.Lock()
	s := c.streams[channel]
	delete(c.streams, channel)
	c.mu.Unlock()
	if s != nil && s.onClose != nil {
		s.onClose(reason)
	}
}

// fail ends every wait and stream after the child went away.
func (c *Conn) fail(err error) {
	c.terminate(err)
}

// SetOnClose registers a callback invoked once when the connection ends
// (whether from an unexpected EOF or Close). If the connection has already
// ended, fn runs immediately on its own goroutine.
func (c *Conn) SetOnClose(fn func(error)) {
	if c == nil {
		return
	}
	c.mu.Lock()
	closed, err := c.closed, c.err
	if !closed {
		c.onClose = fn
	}
	c.mu.Unlock()
	if closed && fn != nil {
		go fn(err)
	}
}

func (c *Conn) terminate(err error) bool {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return false
	}
	c.closed, c.err = true, err
	pending := c.pending
	c.pending = map[int64]chan response{}
	streams := c.streams
	c.streams = map[uint32]*Stream{}
	onClose := c.onClose
	c.onClose = nil
	c.mu.Unlock()

	for _, ch := range pending {
		ch <- response{err: err}
	}
	for _, s := range streams {
		if s.onClose != nil {
			s.onClose(err.Error())
		}
	}
	if onClose != nil {
		go onClose(err)
	}
	return true
}

// Err is why the connection ended, nil while it is alive.
func (c *Conn) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Call runs one request and decodes its result into out (which may be
// nil when the answer is uninteresting).
func (c *Conn) Call(ctx context.Context, method string, params any, out any) error {
	if params == nil {
		params = map[string]any{}
	}
	c.mu.Lock()
	if c.closed {
		err := c.err
		c.mu.Unlock()
		if err == nil {
			err = errors.New("hc: connection closed")
		}
		return err
	}
	// A Conn with no writer is not connected: a fixture, or a value the
	// dial never filled. Answering is better than panicking on a nil map.
	if c.in == nil || c.pending == nil {
		c.mu.Unlock()
		return errors.New("hc: not connected")
	}
	c.nextID++
	id := c.nextID
	ch := make(chan response, 1)
	c.pending[id] = ch
	c.mu.Unlock()

	msg := map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}
	b, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	if err := c.writeFrame(0, kindData, b); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return err
	}

	select {
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return ctx.Err()
	case r := <-ch:
		if r.err != nil {
			return r.err
		}
		if out == nil || len(r.result) == 0 {
			return nil
		}
		if err := json.Unmarshal(r.result, out); err != nil {
			return fmt.Errorf("hc: %s: %w", method, err)
		}
		return nil
	}
}

// writeFrame serialises one frame onto the child's stdin.
func (c *Conn) writeFrame(channel uint32, kind byte, payload []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	c.mu.Lock()
	closed, in := c.closed, c.in
	c.mu.Unlock()
	if closed {
		return errors.New("hc: connection closed")
	}
	return writeFrame(in, channel, kind, payload)
}

// register adds a stream channel's handlers.
func (c *Conn) register(channel uint32, s *Stream) {
	c.mu.Lock()
	c.streams[channel] = s
	c.mu.Unlock()
}

func (c *Conn) unregister(channel uint32) {
	c.mu.Lock()
	delete(c.streams, channel)
	c.mu.Unlock()
}
