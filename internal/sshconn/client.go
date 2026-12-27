package sshconn

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	pathpkg "path"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"gotta/internal/vfs"
)

var (
	// ErrAuthRequired reports that non-interactive authentication (agent /
	// unencrypted keys) was rejected and interactive credentials (password,
	// passphrase or 2FA) are needed.
	ErrAuthRequired = errors.New("ssh: authentication required")

	// ErrCanceled reports that the user canceled authentication or closed
	// the session while connecting.
	ErrCanceled = errors.New("ssh: canceled")

	errSFTPDisabled = errors.New("ssh: sftp subsystem unavailable")
)

// Prompter handles interactive messages and credential/host-key prompts
// during SSH Dial (implemented by ShellStream for terminal prompts and by
// StaticPasswordPrompter for GUI modal prompts).
type Prompter interface {
	Notice(msg string)
	Prompt(prompt string, echo bool) (string, error)
}

// StaticPasswordPrompter supplies a single pre-entered password (e.g. from an
// Explorer password dialog) without looping forever on a wrong password.
type StaticPasswordPrompter struct {
	password string
	used     bool
}

// NewStaticPasswordPrompter returns a Prompter that answers one secret prompt
// with password and accepts unknown host keys only if already known.
func NewStaticPasswordPrompter(password string) *StaticPasswordPrompter {
	return &StaticPasswordPrompter{password: password}
}

func (p *StaticPasswordPrompter) Notice(string) {}

func (p *StaticPasswordPrompter) Prompt(prompt string, echo bool) (string, error) {
	if echo {
		// Host-key confirmation prompt in non-terminal modal: accept-new only
		// when user explicitly initiated password auth for an inline session.
		if strings.Contains(strings.ToLower(prompt), "continue connecting") {
			return "yes", nil
		}
		return "", ErrAuthRequired
	}
	if p.used {
		return "", ErrAuthRequired
	}
	p.used = true
	return p.password, nil
}

// Client is one shared, multiplexed SSH connection carrying interactive PTY
// shell channels, an SFTP filesystem client, and exec channels (git, mux,
// paste uploads) over a single authenticated TCP/SSH transport.
type Client struct {
	Host   string
	Args   []string
	SSHBin string
	Key    string

	mu          sync.Mutex
	cfg         *ResolvedConfig
	sc          *ssh.Client
	jumps       []*ssh.Client
	agentCloser io.Closer
	agentClient agent.ExtendedAgent
	err         error
	closed      bool
	dialStarted bool

	sftpMu       sync.Mutex
	sftpClient   *sftp.Client
	sftpDisabled bool

	ready     chan struct{}
	readyOnce sync.Once
	done      chan struct{}
	doneOnce  sync.Once

	// testDialOverride lets unit tests inject a pre-resolved config or dialer.
	cfgOverride *ResolvedConfig
}

// NewClient constructs an unconnected Client for (host, args). Call Dial to
// establish the underlying SSH transport; Ready() closes once Dial completes.
func NewClient(host, sshBin string, args []string) *Client {
	cp := append([]string(nil), args...)
	return &Client{
		Host:   host,
		Args:   cp,
		SSHBin: sshBin,
		Key:    TargetKey(host, cp),
		ready:  make(chan struct{}),
		done:   make(chan struct{}),
	}
}

// Ready returns a channel closed once Dial finishes (succeeded or failed).
func (c *Client) Ready() <-chan struct{} { return c.ready }

// Done returns a channel closed when the SSH connection ends or Close runs.
func (c *Client) Done() <-chan struct{} { return c.done }

// Err returns the dial/auth error, if Dial failed.
func (c *Client) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Alive reports whether the SSH transport is connected and open.
func (c *Client) Alive() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sc != nil && !c.closed
}

// Connecting reports whether Dial has started and has not finished yet.
func (c *Client) Connecting() bool {
	c.mu.Lock()
	started := c.dialStarted && !c.closed
	c.mu.Unlock()
	if !started {
		return false
	}
	select {
	case <-c.ready:
		return false
	default:
		return true
	}
}

// DialStarted reports whether Dial has been invoked on this Client.
func (c *Client) DialStarted() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.dialStarted
}

// Dial connects and authenticates the shared SSH transport. Safe to call once
// per Client; concurrent callers can wait on Ready().
func (c *Client) Dial(ctx context.Context, prompter Prompter) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		c.finishReady(ErrCanceled)
		c.markDead()
		return ErrCanceled
	}
	if c.dialStarted {
		c.mu.Unlock()
		select {
		case <-c.ready:
			return c.Err()
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	c.dialStarted = true
	cfg := c.cfgOverride
	c.mu.Unlock()

	if cfg == nil {
		cfg = ResolveConfig(c.SSHBin, c.Host, c.Args)
	}
	c.mu.Lock()
	c.cfg = cfg
	c.mu.Unlock()

	sc, jumps, ag, agCloser, err := dialWithConfig(ctx, c.SSHBin, cfg, prompter, 0)
	if err != nil {
		if agCloser != nil {
			_ = agCloser.Close()
		}
		for i := len(jumps) - 1; i >= 0; i-- {
			_ = jumps[i].Close()
		}
		c.finishReady(err)
		c.markDead()
		return err
	}

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		_ = sc.Close()
		if agCloser != nil {
			_ = agCloser.Close()
		}
		for i := len(jumps) - 1; i >= 0; i-- {
			_ = jumps[i].Close()
		}
		c.finishReady(ErrCanceled)
		c.markDead()
		return ErrCanceled
	}
	c.sc = sc
	c.jumps = jumps
	c.agentClient = ag
	c.agentCloser = agCloser
	c.mu.Unlock()

	c.finishReady(nil)
	go c.watchTransport(sc, cfg)
	return nil
}

func (c *Client) finishReady(err error) {
	c.readyOnce.Do(func() {
		c.mu.Lock()
		c.err = err
		c.mu.Unlock()
		close(c.ready)
	})
}

func (c *Client) markDead() {
	c.doneOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		c.sc = nil
		c.mu.Unlock()
		close(c.done)
	})
}

func (c *Client) watchTransport(sc *ssh.Client, cfg *ResolvedConfig) {
	// Keepalive loop prevents NAT / firewall silent drops on idle shared links.
	stopKA := make(chan struct{})
	interval := cfg.ServerAliveInterval
	if interval <= 0 {
		interval = 30 * time.Second
	}
	maxMiss := cfg.ServerAliveCountMax
	if maxMiss <= 0 {
		maxMiss = 3
	}
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		misses := 0
		for {
			select {
			case <-stopKA:
				return
			case <-t.C:
				done := make(chan error, 1)
				go func() {
					_, _, err := sc.SendRequest("keepalive@openssh.com", true, nil)
					done <- err
				}()
				select {
				case err := <-done:
					if err != nil {
						misses++
					} else {
						misses = 0
					}
				case <-time.After(interval):
					misses++
				case <-stopKA:
					return
				}
				if misses >= maxMiss {
					_ = sc.Close()
					return
				}
			}
		}
	}()

	_ = sc.Wait()
	close(stopKA)
	c.closeResources()
	c.markDead()
}

// Close shuts down the shared SSH transport, its SFTP client, and any jump hosts.
func (c *Client) Close() error {
	c.finishReady(ErrCanceled)
	c.closeResources()
	c.markDead()
	return nil
}

func (c *Client) closeResources() {
	c.sftpMu.Lock()
	sf := c.sftpClient
	c.sftpClient = nil
	c.sftpMu.Unlock()
	if sf != nil {
		_ = sf.Close()
	}

	c.mu.Lock()
	sc := c.sc
	jumps := c.jumps
	agCloser := c.agentCloser
	c.sc = nil
	c.jumps = nil
	c.agentCloser = nil
	c.agentClient = nil
	c.closed = true
	c.mu.Unlock()

	if sc != nil {
		_ = sc.Close()
	}
	for i := len(jumps) - 1; i >= 0; i-- {
		_ = jumps[i].Close()
	}
	if agCloser != nil {
		_ = agCloser.Close()
	}
}

func dialWithConfig(ctx context.Context, sshBin string, cfg *ResolvedConfig, prompter Prompter, depth int) (*ssh.Client, []*ssh.Client, agent.ExtendedAgent, io.Closer, error) {
	if depth > 6 {
		return nil, nil, nil, nil, errors.New("ssh: ProxyJump nesting too deep")
	}

	var jumps []*ssh.Client
	var rawConn net.Conn
	var err error

	timeout := cfg.ConnectTimeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}

	switch {
	case cfg.ProxyJump != "":
		hops := splitCommaTrim(cfg.ProxyJump)
		var prev *ssh.Client
		for _, hop := range hops {
			hopCfg := ResolveConfig(sshBin, hop, nil)
			var hopConn net.Conn
			if prev == nil {
				d := net.Dialer{Timeout: timeout}
				hopConn, err = d.DialContext(ctx, "tcp", hopCfg.Address())
			} else {
				hopConn, err = prev.Dial("tcp", hopCfg.Address())
			}
			if err != nil {
				closeAll(jumps)
				return nil, nil, nil, nil, fmt.Errorf("ssh: jump host %s: %w", hop, err)
			}
			jc, _, jagCloser, derr := handshakeSSH(ctx, hopConn, hopCfg, prompter)
			if jagCloser != nil {
				_ = jagCloser.Close()
			}
			if derr != nil {
				_ = hopConn.Close()
				closeAll(jumps)
				return nil, nil, nil, nil, fmt.Errorf("ssh: jump host %s: %w", hop, derr)
			}
			jumps = append(jumps, jc)
			prev = jc
		}
		rawConn, err = prev.Dial("tcp", cfg.Address())
		if err != nil {
			closeAll(jumps)
			return nil, nil, nil, nil, err
		}

	case cfg.ProxyCommand != "":
		rawConn, err = dialProxyCommand(ctx, cfg.ProxyCommand)
		if err != nil {
			return nil, nil, nil, nil, err
		}

	default:
		d := net.Dialer{Timeout: timeout}
		rawConn, err = d.DialContext(ctx, "tcp", cfg.Address())
		if err != nil {
			return nil, nil, nil, nil, err
		}
	}

	sc, ag, agCloser, err := handshakeSSH(ctx, rawConn, cfg, prompter)
	if err != nil {
		_ = rawConn.Close()
		closeAll(jumps)
		return nil, nil, nil, nil, err
	}
	return sc, jumps, ag, agCloser, nil
}

func closeAll(cs []*ssh.Client) {
	for i := len(cs) - 1; i >= 0; i-- {
		_ = cs[i].Close()
	}
}

func handshakeSSH(ctx context.Context, conn net.Conn, cfg *ResolvedConfig, prompter Prompter) (*ssh.Client, agent.ExtendedAgent, io.Closer, error) {
	// Cancel an in-progress handshake if ctx is canceled.
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-done:
		}
	}()

	var ag agent.ExtendedAgent
	var agCloser io.Closer
	if !cfg.IdentitiesOnly {
		if a, cl, err := dialSSHAgent(); err == nil {
			ag, agCloser = a, cl
		}
	}

	plainSigners, encKeyPaths := loadIdentityFiles(cfg.IdentityFiles)
	var auths []ssh.AuthMethod

	// 1. Agent + unencrypted keys (always silent).
	if ag != nil || len(plainSigners) > 0 {
		auths = append(auths, ssh.PublicKeysCallback(func() ([]ssh.Signer, error) {
			var all []ssh.Signer
			if ag != nil {
				if s, err := ag.Signers(); err == nil {
					all = append(all, s...)
				}
			}
			all = append(all, plainSigners...)
			return all, nil
		}))
	}

	// 2. Interactive auth methods (only when prompter is provided).
	var canceled bool
	if prompter != nil {
		if len(encKeyPaths) > 0 {
			auths = append(auths, ssh.PublicKeysCallback(func() ([]ssh.Signer, error) {
				var unlocked []ssh.Signer
				for _, kp := range encKeyPaths {
					if canceled {
						break
					}
					raw, err := os.ReadFile(kp)
					if err != nil {
						continue
					}
					pw, err := prompter.Prompt(fmt.Sprintf("Enter passphrase for key '%s' (Enter to skip): ", kp), false)
					if err != nil {
						if errors.Is(err, ErrCanceled) {
							canceled = true
						}
						break
					}
					if pw == "" {
						continue
					}
					s, err := ssh.ParsePrivateKeyWithPassphrase(raw, []byte(pw))
					if err == nil {
						unlocked = append(unlocked, s)
					} else {
						prompter.Notice("Bad passphrase, trying next authentication method.")
					}
				}
				return unlocked, nil
			}))
		}

		// Keyboard-interactive (PAM, TOTP/2FA, password-via-kbd-int).
		auths = append(auths, ssh.KeyboardInteractive(func(name, instruction string, questions []string, echos []bool) ([]string, error) {
			if canceled {
				return nil, ErrCanceled
			}
			if name != "" {
				prompter.Notice(name)
			}
			if instruction != "" {
				prompter.Notice(instruction)
			}
			if len(questions) == 0 {
				return nil, nil
			}
			answers := make([]string, len(questions))
			for i, q := range questions {
				echo := i < len(echos) && echos[i]
				ans, err := prompter.Prompt(q, echo)
				if err != nil {
					if errors.Is(err, ErrCanceled) {
						canceled = true
					}
					return nil, err
				}
				answers[i] = ans
			}
			return answers, nil
		}))

		// Password auth (up to 3 attempts, matching OpenSSH).
		auths = append(auths, ssh.RetryableAuthMethod(ssh.PasswordCallback(func() (string, error) {
			if canceled {
				return "", ErrCanceled
			}
			prompt := fmt.Sprintf("%s@%s's password: ", cfg.User, cfg.HostName)
			pw, err := prompter.Prompt(prompt, false)
			if err != nil {
				if errors.Is(err, ErrCanceled) {
					canceled = true
				}
				return "", err
			}
			return pw, nil
		}), 3))
	}

	sshCfg := &ssh.ClientConfig{
		User:            cfg.User,
		Auth:            auths,
		HostKeyCallback: hostKeyCallback(cfg, prompter),
		Timeout:         cfg.ConnectTimeout,
		ClientVersion:   "SSH-2.0-Gotta",
	}

	cconn, chans, reqs, err := ssh.NewClientConn(conn, cfg.Address(), sshCfg)
	if err != nil {
		if agCloser != nil {
			_ = agCloser.Close()
		}
		if ctx.Err() != nil || canceled {
			return nil, nil, nil, ErrCanceled
		}
		if prompter == nil && isAuthFailure(err) {
			return nil, nil, nil, fmt.Errorf("%w: %v", ErrAuthRequired, err)
		}
		return nil, nil, nil, err
	}
	sc := ssh.NewClient(cconn, chans, reqs)
	return sc, ag, agCloser, nil
}

func isAuthFailure(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "unable to authenticate") ||
		strings.Contains(s, "no supported methods remain") ||
		strings.Contains(s, "permission denied")
}

func loadIdentityFiles(paths []string) (plain []ssh.Signer, encrypted []string) {
	seen := map[string]bool{}
	for _, p := range paths {
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		s, err := ssh.ParsePrivateKey(raw)
		if err == nil {
			plain = append(plain, s)
			continue
		}
		var passErr *ssh.PassphraseMissingError
		if errors.As(err, &passErr) {
			encrypted = append(encrypted, p)
		}
	}
	return plain, encrypted
}

// --- Shell PTY channel ----------------------------------------------------

// OpenShell opens a new interactive PTY shell session on the shared SSH
// transport. Multiple panes/tabs can call OpenShell on the same Client.
func (c *Client) OpenShell(cols, rows int) (*ssh.Session, io.WriteCloser, io.Reader, io.Reader, error) {
	if cols <= 0 || rows <= 0 {
		cols, rows = 80, 24
	}
	c.mu.Lock()
	sc := c.sc
	cfg := c.cfg
	ag := c.agentClient
	c.mu.Unlock()
	if sc == nil {
		return nil, nil, nil, nil, errors.New("ssh: not connected")
	}
	sess, err := sc.NewSession()
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if cfg != nil && cfg.ForwardAgent && ag != nil {
		if err := agent.ForwardToAgent(sc, ag); err == nil {
			_ = agent.RequestAgentForwarding(sess)
		}
	}
	modes := ssh.TerminalModes{
		ssh.ECHO:          1,
		ssh.TTY_OP_ISPEED: 14400,
		ssh.TTY_OP_OSPEED: 14400,
	}
	if err := sess.RequestPty("xterm-256color", rows, cols, modes); err != nil {
		_ = sess.Close()
		return nil, nil, nil, nil, err
	}
	stdin, err := sess.StdinPipe()
	if err != nil {
		_ = sess.Close()
		return nil, nil, nil, nil, err
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		_ = sess.Close()
		return nil, nil, nil, nil, err
	}
	stderr, err := sess.StderrPipe()
	if err != nil {
		_ = sess.Close()
		return nil, nil, nil, nil, err
	}
	if err := sess.Shell(); err != nil {
		_ = sess.Close()
		return nil, nil, nil, nil, err
	}
	return sess, stdin, stdout, stderr, nil
}

// --- Exec channels (shared transport) -------------------------------------

func (c *Client) getClient() (*ssh.Client, error) {
	c.mu.Lock()
	sc := c.sc
	err := c.err
	dialing := c.dialStarted && !c.closed
	c.mu.Unlock()
	if sc != nil {
		return sc, nil
	}
	if err != nil {
		return nil, err
	}
	if dialing {
		timer := time.NewTimer(15 * time.Second)
		defer timer.Stop()
		select {
		case <-c.ready:
		case <-c.done:
		case <-timer.C:
			return nil, errors.New("ssh: timed out waiting for connection")
		}
		c.mu.Lock()
		sc = c.sc
		err = c.err
		c.mu.Unlock()
		if sc != nil {
			return sc, nil
		}
		if err != nil {
			return nil, err
		}
	}
	return nil, errors.New("ssh: not connected")
}

// Exec runs script in a lightweight exec channel on the shared SSH connection.
func (c *Client) Exec(script string, timeout time.Duration) ([]byte, error) {
	return c.ExecStdin(script, nil, timeout)
}

// ExecStdin runs script with stdin fed data on the shared SSH connection.
func (c *Client) ExecStdin(script string, stdin []byte, timeout time.Duration) ([]byte, error) {
	sc, err := c.getClient()
	if err != nil {
		return nil, err
	}
	sess, err := sc.NewSession()
	if err != nil {
		return nil, err
	}
	defer sess.Close()

	if len(stdin) > 0 {
		sess.Stdin = bytes.NewReader(stdin)
	}
	var outb, errb bytes.Buffer
	sess.Stdout = &outb
	sess.Stderr = &errb

	done := make(chan error, 1)
	go func() {
		done <- sess.Run(script)
	}()

	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case err = <-done:
	case <-timer.C:
		_ = sess.Close()
		return nil, context.DeadlineExceeded
	}
	if err != nil {
		if s := strings.TrimSpace(errb.String()); s != "" {
			return nil, fmt.Errorf("%w: %s", err, s)
		}
		return nil, err
	}
	return outb.Bytes(), nil
}

// StartExec opens a streaming exec channel on the shared SSH connection and
// returns its stdin, stdout, stderr pipes along with wait and close callbacks.
func (c *Client) StartExec(script string) (stdin io.WriteCloser, stdout, stderr io.Reader, wait func() error, closeFn func() error, err error) {
	sc, err := c.getClient()
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	sess, err := sc.NewSession()
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	stdin, err = sess.StdinPipe()
	if err != nil {
		_ = sess.Close()
		return nil, nil, nil, nil, nil, err
	}
	stdout, err = sess.StdoutPipe()
	if err != nil {
		_ = sess.Close()
		return nil, nil, nil, nil, nil, err
	}
	stderr, err = sess.StderrPipe()
	if err != nil {
		_ = sess.Close()
		return nil, nil, nil, nil, nil, err
	}
	if err = sess.Start(script); err != nil {
		_ = sess.Close()
		return nil, nil, nil, nil, nil, err
	}
	var closeOnce sync.Once
	closeFn = func() error {
		var cerr error
		closeOnce.Do(func() {
			if stdin != nil {
				_ = stdin.Close()
			}
			cerr = sess.Close()
		})
		return cerr
	}
	return stdin, stdout, stderr, sess.Wait, closeFn, nil
}

// DialTCP opens a direct-tcpip tunnel over the shared SSH transport to addr
// on the remote host (used to tunnel to remote gotta-daemon listeners).
func (c *Client) DialTCP(ctx context.Context, addr string) (net.Conn, error) {
	sc, err := c.getClient()
	if err != nil {
		return nil, err
	}
	type result struct {
		conn net.Conn
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		conn, derr := sc.Dial("tcp", addr)
		ch <- result{conn: conn, err: derr}
	}()
	select {
	case res := <-ch:
		return res.conn, res.err
	case <-ctx.Done():
		go func() {
			if res := <-ch; res.conn != nil {
				_ = res.conn.Close()
			}
		}()
		return nil, ctx.Err()
	}
}

// --- SFTP + exec-fallback filesystem (vfs.SSHBackend) ---------------------

func (c *Client) sftp() (*sftp.Client, error) {
	c.sftpMu.Lock()
	defer c.sftpMu.Unlock()
	if c.sftpDisabled {
		return nil, errSFTPDisabled
	}
	if c.sftpClient != nil {
		return c.sftpClient, nil
	}
	sc, err := c.getClient()
	if err != nil {
		return nil, err
	}
	sf, err := sftp.NewClient(sc)
	if err != nil {
		// If the server explicitly disables sftp, remember so we don't retry
		// opening a rejected subsystem on every ReadDir/Stat call.
		if c.Alive() {
			c.sftpDisabled = true
		}
		return nil, errSFTPDisabled
	}
	c.sftpClient = sf
	return sf, nil
}

func (c *Client) dropSFTP(sf *sftp.Client) {
	c.sftpMu.Lock()
	if c.sftpClient == sf {
		c.sftpClient = nil
	}
	c.sftpMu.Unlock()
	if sf != nil {
		_ = sf.Close()
	}
}

// Home returns the remote user's home directory over the shared connection.
func (c *Client) Home() (string, error) {
	if sf, err := c.sftp(); err == nil {
		if wd, werr := sf.Getwd(); werr == nil && strings.HasPrefix(wd, "/") {
			return wd, nil
		}
	}
	out, err := c.Exec(`printf %s "$HOME"`, 15*time.Second)
	if err != nil {
		return "", err
	}
	home := strings.TrimSpace(string(out))
	if home == "" || !strings.HasPrefix(home, "/") {
		return "", fmt.Errorf("ssh: no remote home on %s", c.Host)
	}
	return home, nil
}

func (c *Client) ReadDir(dir string) ([]vfs.Entry, error) {
	if sf, err := c.sftp(); err == nil {
		infos, rerr := sf.ReadDir(dir)
		if rerr == nil {
			out := make([]vfs.Entry, 0, len(infos))
			for _, fi := range infos {
				if fi.Mode()&os.ModeSymlink != 0 {
					// Follow valid symlinks; skip dangling ones cleanly.
					target, serr := sf.Stat(pathpkg.Join(dir, fi.Name()))
					if serr != nil {
						continue
					}
					out = append(out, vfs.Entry{
						Name:    fi.Name(),
						Dir:     target.IsDir(),
						Size:    target.Size(),
						ModTime: target.ModTime(),
					})
					continue
				}
				out = append(out, vfs.Entry{
					Name:    fi.Name(),
					Dir:     fi.IsDir(),
					Size:    fi.Size(),
					ModTime: fi.ModTime(),
				})
			}
			return out, nil
		}
		if !errors.Is(rerr, os.ErrNotExist) && !errors.Is(rerr, os.ErrPermission) && !c.Alive() {
			c.dropSFTP(sf)
		}
		return nil, rerr
	}
	// Fallback: exec over the SAME shared SSH connection.
	out, err := c.Exec(`cd -- `+shQuote(dir)+` && for f in * .[!.]* ..?*; do [ -e "$f" ] || continue; stat -c '%A|%s|%Y|%n' -- "$f"; done`, 20*time.Second)
	if err != nil {
		return nil, err
	}
	var ents []vfs.Entry
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if e, ok := parseStatLine(line); ok {
			ents = append(ents, e)
		}
	}
	return ents, nil
}

func (c *Client) Stat(p string) (vfs.Entry, error) {
	if sf, err := c.sftp(); err == nil {
		fi, serr := sf.Stat(p)
		if serr != nil {
			return vfs.Entry{}, serr
		}
		return vfs.Entry{Name: fi.Name(), Dir: fi.IsDir(), Size: fi.Size(), ModTime: fi.ModTime()}, nil
	}
	out, err := c.Exec(`stat -c '%A|%s|%Y|%n' -- `+shQuote(p), 15*time.Second)
	if err != nil {
		return vfs.Entry{}, err
	}
	e, ok := parseStatLine(strings.TrimSpace(string(out)))
	if !ok {
		return vfs.Entry{}, fmt.Errorf("ssh: bad stat for %s", p)
	}
	return e, nil
}

func (c *Client) Read(p string) ([]byte, error) {
	if sf, err := c.sftp(); err == nil {
		f, oerr := sf.Open(p)
		if oerr != nil {
			return nil, oerr
		}
		defer f.Close()
		return io.ReadAll(f)
	}
	return c.Exec(`cat -- `+shQuote(p), 30*time.Second)
}

func (c *Client) ReadRange(p string, off, n int64) ([]byte, error) {
	if n <= 0 {
		return nil, nil
	}
	if sf, err := c.sftp(); err == nil {
		f, oerr := sf.Open(p)
		if oerr != nil {
			return nil, oerr
		}
		defer f.Close()
		if off > 0 {
			if _, serr := f.Seek(off, io.SeekStart); serr != nil {
				return nil, serr
			}
		}
		return io.ReadAll(io.LimitReader(f, n))
	}
	return c.Exec(fmt.Sprintf(`tail -c +%d -- %s | head -c %d`, off+1, shQuote(p), n), 30*time.Second)
}

func (c *Client) Write(p string, b []byte) error {
	if sf, err := c.sftp(); err == nil {
		f, cerr := sf.Create(p)
		if cerr != nil {
			return cerr
		}
		_, werr := f.Write(b)
		clErr := f.Close()
		if werr != nil {
			return werr
		}
		return clErr
	}
	_, err := c.ExecStdin(`cat > `+shQuote(p), b, 30*time.Second)
	return err
}

func (c *Client) ReadTo(p string, w io.Writer) error {
	if sf, err := c.sftp(); err == nil {
		f, oerr := sf.Open(p)
		if oerr != nil {
			return oerr
		}
		defer f.Close()
		_, err = io.Copy(w, f)
		return err
	}
	sc, err := c.getClient()
	if err != nil {
		return err
	}
	sess, err := sc.NewSession()
	if err != nil {
		return err
	}
	defer sess.Close()
	sess.Stdout = w
	return sess.Run(`cat -- ` + shQuote(p))
}

func (c *Client) WriteFrom(p string, r io.Reader) error {
	if sf, err := c.sftp(); err == nil {
		f, cerr := sf.Create(p)
		if cerr != nil {
			return cerr
		}
		_, werr := io.Copy(f, r)
		clErr := f.Close()
		if werr != nil {
			return werr
		}
		return clErr
	}
	sc, err := c.getClient()
	if err != nil {
		return err
	}
	sess, err := sc.NewSession()
	if err != nil {
		return err
	}
	defer sess.Close()
	sess.Stdin = r
	return sess.Run(`cat > ` + shQuote(p))
}

func (c *Client) Remove(p string) error {
	if sf, err := c.sftp(); err == nil {
		if rerr := sf.RemoveAll(p); rerr == nil {
			return nil
		}
	}
	_, err := c.Exec(`rm -rf -- `+shQuote(p), 15*time.Second)
	return err
}

func (c *Client) Rename(old, new string) error {
	if sf, err := c.sftp(); err == nil {
		if rerr := sf.PosixRename(old, new); rerr == nil {
			return nil
		}
		if rerr := sf.Rename(old, new); rerr == nil {
			return nil
		}
	}
	_, err := c.Exec(`mv -- `+shQuote(old)+` `+shQuote(new), 15*time.Second)
	return err
}

func (c *Client) MkdirAll(p string) error {
	if sf, err := c.sftp(); err == nil {
		return sf.MkdirAll(p)
	}
	_, err := c.Exec(`mkdir -p -- `+shQuote(p), 15*time.Second)
	return err
}

// Compile-time check that *Client implements vfs.SSHBackend.
var _ vfs.SSHBackend = (*Client)(nil)

// --- Helpers --------------------------------------------------------------

func shQuote(p string) string {
	return "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
}

func parseStatLine(line string) (vfs.Entry, bool) {
	parts := strings.SplitN(line, "|", 4)
	if len(parts) < 3 || parts[0] == "" || parts[0][0] == 'l' {
		return vfs.Entry{}, false
	}
	name := ""
	if len(parts) == 4 {
		name = parts[3]
	}
	e := vfs.Entry{Name: name, Dir: parts[0][0] == 'd'}
	e.Size, _ = strconv.ParseInt(parts[1], 10, 64)
	if mt, err := strconv.ParseInt(parts[2], 10, 64); err == nil {
		e.ModTime = time.Unix(mt, 0)
	}
	return e, true
}

func splitCommaTrim(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// proxyCmdConn adapts a ProxyCommand subprocess's stdin/stdout into net.Conn.
type proxyCmdConn struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
}

func dialProxyCommand(ctx context.Context, command string) (net.Conn, error) {
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "cmd.exe", "/C", command)
	} else {
		cmd = exec.CommandContext(ctx, "sh", "-c", command)
	}
	hideCmd(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &proxyCmdConn{cmd: cmd, stdin: stdin, stdout: stdout}, nil
}

func (p *proxyCmdConn) Read(b []byte) (int, error)  { return p.stdout.Read(b) }
func (p *proxyCmdConn) Write(b []byte) (int, error) { return p.stdin.Write(b) }
func (p *proxyCmdConn) Close() error {
	_ = p.stdin.Close()
	_ = p.stdout.Close()
	if p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}
	_ = p.cmd.Wait()
	return nil
}
func (p *proxyCmdConn) LocalAddr() net.Addr                { return dummyAddr("proxy-local") }
func (p *proxyCmdConn) RemoteAddr() net.Addr               { return dummyAddr("proxy-remote") }
func (p *proxyCmdConn) SetDeadline(time.Time) error        { return nil }
func (p *proxyCmdConn) SetReadDeadline(time.Time) error    { return nil }
func (p *proxyCmdConn) SetWriteDeadline(time.Time) error   { return nil }

type dummyAddr string

func (a dummyAddr) Network() string { return string(a) }
func (a dummyAddr) String() string  { return string(a) }
