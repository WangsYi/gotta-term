package sshconn

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"
)

// ShellStream implements session.Stream over one interactive PTY shell
// channel of a shared *Client. When dial is true, ShellStream drives
// client.Dial using the terminal itself as the interactive Prompter (for
// host-key confirmation, key passphrases, keyboard-interactive 2FA, and
// password prompts) before attaching the remote shell PTY.
type ShellStream struct {
	client *Client

	outR *io.PipeReader
	outW *io.PipeWriter

	mu        sync.Mutex
	cols      int
	rows      int
	stdin     io.WriteCloser
	sshSess   *ssh.Session
	closed    bool
	cancel    context.CancelFunc
	exited    chan struct{}
	exitOnce  sync.Once
	onClose   func()
	promptIn  chan byte
	prompting bool
}

// NewShellStream starts a shell stream on client. If dial is true, it dials
// client interactively in the terminal; if dial is false, it waits for client
// to become ready (if still connecting) and immediately opens a new shell
// channel on the shared connection.
func NewShellStream(client *Client, cols, rows int, dial bool, onClose func()) *ShellStream {
	if cols <= 0 || rows <= 0 {
		cols, rows = 80, 24
	}
	pr, pw := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	s := &ShellStream{
		client:   client,
		outR:     pr,
		outW:     pw,
		cols:     cols,
		rows:     rows,
		cancel:   cancel,
		exited:   make(chan struct{}),
		onClose:  onClose,
		promptIn: make(chan byte, 4096),
	}
	go s.run(ctx, dial)
	return s
}

// Client returns the shared SSH client behind this shell stream.
func (s *ShellStream) Client() *Client { return s.client }

func (s *ShellStream) writeTerm(msg string) {
	msg = strings.ReplaceAll(msg, "\r\n", "\n")
	msg = strings.ReplaceAll(msg, "\n", "\r\n")
	_, _ = io.WriteString(s.outW, msg)
}

func (s *ShellStream) run(ctx context.Context, dial bool) {
	defer func() {
		s.mu.Lock()
		sess := s.sshSess
		s.sshSess = nil
		s.stdin = nil
		s.prompting = false
		onClose := s.onClose
		s.onClose = nil
		s.mu.Unlock()
		if sess != nil {
			_ = sess.Close()
		}
		_ = s.outW.Close()
		s.exitOnce.Do(func() { close(s.exited) })
		if onClose != nil {
			onClose()
		}
	}()

	if dial {
		s.writeTerm(fmt.Sprintf("Connecting to %s...\n", s.client.Host))
		s.mu.Lock()
		s.prompting = true
		s.mu.Unlock()
		err := s.client.Dial(ctx, &termPrompter{stream: s, ctx: ctx})
		s.mu.Lock()
		s.prompting = false
		s.mu.Unlock()
		if err != nil {
			if !errors.Is(err, ErrCanceled) {
				s.writeTerm(fmt.Sprintf("ssh: %v\n", err))
			}
			return
		}
	} else {
		// Reusing an existing or in-flight pooled connection.
		select {
		case <-s.client.Ready():
			if err := s.client.Err(); err != nil {
				s.writeTerm(fmt.Sprintf("ssh: %v\n", err))
				return
			}
		case <-ctx.Done():
			return
		}
	}

	s.mu.Lock()
	cols, rows := s.cols, s.rows
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()

	sess, stdin, stdout, stderr, err := s.client.OpenShell(cols, rows)
	if err != nil {
		s.writeTerm(fmt.Sprintf("ssh: shell failed: %v\n", err))
		return
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = sess.Close()
		return
	}
	s.sshSess = sess
	s.stdin = stdin
	// Apply any resize that arrived while OpenShell was in flight.
	curCols, curRows := s.cols, s.rows
	s.mu.Unlock()
	if curCols != cols || curRows != rows {
		_ = sess.WindowChange(curRows, curCols)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(s.outW, stdout)
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(s.outW, stderr)
	}()

	waitErr := sess.Wait()
	wg.Wait()
	if waitErr != nil {
		var exitErr *ssh.ExitError
		if !errors.As(waitErr, &exitErr) && !s.isClosed() {
			s.writeTerm(fmt.Sprintf("\nConnection to %s closed: %v\n", s.client.Host, waitErr))
		}
	}
}

func (s *ShellStream) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// Read returns bytes destined for the terminal emulator (prompts during auth,
// remote shell PTY output afterwards).
func (s *ShellStream) Read(b []byte) (int, error) {
	return s.outR.Read(b)
}

// Write routes terminal keystrokes to the active auth prompt or remote shell.
func (s *ShellStream) Write(b []byte) (int, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return 0, io.ErrClosedPipe
	}
	stdin := s.stdin
	prompting := s.prompting
	s.mu.Unlock()

	if stdin != nil {
		return stdin.Write(b)
	}
	if prompting {
		for _, ch := range b {
			select {
			case s.promptIn <- ch:
			default:
			}
		}
		return len(b), nil
	}
	return len(b), nil
}

// Resize forwards terminal dimension changes to the remote SSH PTY.
func (s *ShellStream) Resize(cols, rows, width, height int) error {
	if cols <= 0 || rows <= 0 {
		return nil
	}
	s.mu.Lock()
	s.cols, s.rows = cols, rows
	sess := s.sshSess
	s.mu.Unlock()
	if sess != nil {
		return sess.WindowChange(rows, cols)
	}
	return nil
}

// Close ends this shell stream (and cancels dial if still authenticating).
func (s *ShellStream) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	cancel := s.cancel
	sess := s.sshSess
	stdin := s.stdin
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if stdin != nil {
		_ = stdin.Close()
	}
	if sess != nil {
		_ = sess.Close()
	}
	_ = s.outW.Close()
	return nil
}

// Exited closes once the shell channel (or failed dial) terminates.
func (s *ShellStream) Exited() <-chan struct{} { return s.exited }

// Pid returns 0 because there is no local child process behind a native SSH
// channel (tells session.Interrupt to send plain ETX instead of ConPTY keys).
func (s *ShellStream) Pid() int { return 0 }

// --- Terminal prompter (in-pane host key / passphrase / 2FA / password) ---

type termPrompter struct {
	stream *ShellStream
	ctx    context.Context
}

func (p *termPrompter) Notice(msg string) {
	if msg == "" {
		return
	}
	if !strings.HasSuffix(msg, "\n") {
		msg += "\n"
	}
	p.stream.writeTerm(msg)
}

func (p *termPrompter) Prompt(prompt string, echo bool) (string, error) {
	p.stream.writeTerm(prompt)
	var buf []byte
	// Track bracketed-paste markers (\x1b[200~ / \x1b[201~) so pasting a
	// password into the terminal strips the escape wrappers cleanly.
	var esc []byte
	inEsc := false
	for {
		select {
		case <-p.ctx.Done():
			p.stream.writeTerm("\n")
			return "", ErrCanceled
		case ch := <-p.stream.promptIn:
			if inEsc {
				esc = append(esc, ch)
				if ch == '~' || (len(esc) >= 2 && ((ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z'))) || len(esc) > 12 {
					inEsc = false
					esc = esc[:0]
				}
				continue
			}
			switch ch {
			case 0x1b: // ESC sequence (arrows, bracketed paste, etc.)
				inEsc = true
				esc = append(esc[:0], ch)
			case 0x03: // Ctrl+C
				p.stream.writeTerm("^C\n")
				return "", ErrCanceled
			case '\r', '\n':
				p.stream.writeTerm("\n")
				return string(buf), nil
			case 0x7f, 0x08: // Backspace
				if len(buf) > 0 {
					// Pop one UTF-8 rune cleanly.
					i := len(buf) - 1
					for i > 0 && (buf[i]&0xc0) == 0x80 {
						i--
					}
					buf = buf[:i]
					if echo {
						_, _ = io.WriteString(p.stream.outW, "\b \b")
					}
				}
			default:
				if ch >= 0x20 || ch >= 0x80 {
					buf = append(buf, ch)
					if echo {
						_, _ = p.stream.outW.Write([]byte{ch})
					}
				}
			}
		}
	}
}
