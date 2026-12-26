package lsp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Transport is an active bidirectional byte stream to an LSP server (local
// stdio subprocess, pipe, or future SSH/WSL bridge).
type Transport interface {
	io.ReadWriteCloser
	// Stderr returns an optional reader for server diagnostic logs (may be nil).
	Stderr() io.Reader
	// Wait blocks until the underlying transport exits.
	Wait() error
}

// LaunchConfig describes how to spawn or connect to an LSP server transport.
type LaunchConfig struct {
	Command string
	Args    []string
	Dir     string
	Env     map[string]string
}

// TransportFactory launches a Transport for an LSP client. Swapping the factory
// lets remote SSH/WSL or in-process mock servers plug into Client and Manager
// without modifying any LSP client logic.
type TransportFactory interface {
	Start(ctx context.Context, cfg LaunchConfig) (Transport, error)
}

// TransportFactoryFunc adapts a plain function into a TransportFactory.
type TransportFactoryFunc func(ctx context.Context, cfg LaunchConfig) (Transport, error)

// Start implements TransportFactory.
func (f TransportFactoryFunc) Start(ctx context.Context, cfg LaunchConfig) (Transport, error) {
	return f(ctx, cfg)
}

// LocalTransportFactory starts local stdio LSP server processes with hidden
// console windows on Windows.
type LocalTransportFactory struct{}

// Start spawns cfg.Command as a stdio child process.
func (LocalTransportFactory) Start(ctx context.Context, cfg LaunchConfig) (Transport, error) {
	if strings.TrimSpace(cfg.Command) == "" {
		return nil, errors.New("lsp: empty server command")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	cmd := exec.Command(cfg.Command, cfg.Args...)
	if cfg.Dir != "" {
		cmd.Dir = cfg.Dir
	}
	if len(cfg.Env) > 0 {
		cmd.Env = mergeEnv(os.Environ(), cfg.Env)
	}
	hideWindow(cmd)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("lsp: stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("lsp: stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("lsp: stderr pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		_ = stderr.Close()
		return nil, fmt.Errorf("lsp: start %q: %w", cfg.Command, err)
	}

	pt := &processTransport{
		cmd:      cmd,
		stdin:    stdin,
		stdout:   stdout,
		stderr:   stderr,
		waitDone: make(chan struct{}),
	}
	go func() {
		pt.waitErr = cmd.Wait()
		close(pt.waitDone)
	}()
	return pt, nil
}

type processTransport struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	stderr io.ReadCloser

	waitDone chan struct{}
	waitErr  error

	closeOnce sync.Once
	closeErr  error
}

func (p *processTransport) Read(b []byte) (int, error)  { return p.stdout.Read(b) }
func (p *processTransport) Write(b []byte) (int, error) { return p.stdin.Write(b) }
func (p *processTransport) Stderr() io.Reader           { return p.stderr }

func (p *processTransport) Wait() error {
	<-p.waitDone
	return p.waitErr
}

func (p *processTransport) Close() error {
	p.closeOnce.Do(func() {
		_ = p.stdin.Close()
		// Give the child process a short window to exit cleanly after stdin EOF
		// / exit notification before forcibly terminating it.
		select {
		case <-p.waitDone:
		case <-time.After(1500 * time.Millisecond):
			if p.cmd.Process != nil {
				_ = p.cmd.Process.Kill()
			}
			select {
			case <-p.waitDone:
			case <-time.After(1500 * time.Millisecond):
			}
		}
		_ = p.stdout.Close()
		_ = p.stderr.Close()
	})
	return p.closeErr
}

// StreamTransport wraps an arbitrary io.ReadWriteCloser (such as io.Pipe or an
// SSH channel) as a Transport.
type StreamTransport struct {
	rwc    io.ReadWriteCloser
	stderr io.Reader

	closeOnce sync.Once
	closed    chan struct{}
	closeErr  error
}

// NewStreamTransport wraps rwc as a Transport with an optional stderr reader.
func NewStreamTransport(rwc io.ReadWriteCloser, stderr io.Reader) *StreamTransport {
	return &StreamTransport{
		rwc:    rwc,
		stderr: stderr,
		closed: make(chan struct{}),
	}
}

func (s *StreamTransport) Read(p []byte) (int, error)  { return s.rwc.Read(p) }
func (s *StreamTransport) Write(p []byte) (int, error) { return s.rwc.Write(p) }
func (s *StreamTransport) Stderr() io.Reader           { return s.stderr }

func (s *StreamTransport) Close() error {
	s.closeOnce.Do(func() {
		s.closeErr = s.rwc.Close()
		close(s.closed)
	})
	return s.closeErr
}

func (s *StreamTransport) Wait() error {
	<-s.closed
	return nil
}

// PipeRWC combines separate io.ReadCloser and io.WriteCloser endpoints into a
// single io.ReadWriteCloser (handy with io.Pipe pairs).
type PipeRWC struct {
	R io.ReadCloser
	W io.WriteCloser
}

func (p PipeRWC) Read(b []byte) (int, error)  { return p.R.Read(b) }
func (p PipeRWC) Write(b []byte) (int, error) { return p.W.Write(b) }
func (p PipeRWC) Close() error {
	errW := p.W.Close()
	errR := p.R.Close()
	if errW != nil {
		return errW
	}
	return errR
}

// NewPipePair creates a pair of connected in-process io.ReadWriteClosers.
func NewPipePair() (clientEnd, serverEnd io.ReadWriteCloser) {
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	return PipeRWC{R: s2cR, W: c2sW}, PipeRWC{R: c2sR, W: s2cW}
}

func mergeEnv(base []string, overrides map[string]string) []string {
	caseInsensitive := runtime.GOOS == "windows"
	normKey := func(k string) string {
		if caseInsensitive {
			return strings.ToUpper(k)
		}
		return k
	}

	over := make(map[string]string, len(overrides))
	origCase := make(map[string]string, len(overrides))
	for k, v := range overrides {
		nk := normKey(k)
		over[nk] = v
		origCase[nk] = k
	}

	out := make([]string, 0, len(base)+len(overrides))
	seen := make(map[string]bool, len(overrides))
	for _, entry := range base {
		k, _, ok := strings.Cut(entry, "=")
		if !ok {
			out = append(out, entry)
			continue
		}
		nk := normKey(k)
		if val, replaced := over[nk]; replaced {
			if !seen[nk] {
				out = append(out, k+"="+val)
				seen[nk] = true
			}
			continue
		}
		out = append(out, entry)
	}
	for nk, val := range over {
		if !seen[nk] {
			out = append(out, origCase[nk]+"="+val)
		}
	}
	return out
}
