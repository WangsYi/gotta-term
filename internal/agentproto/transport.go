package agentproto

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"gotta/internal/agentcli"
)

// Transport is a bidirectional byte stream connecting a Driver to an external
// coding agent process (or an in-memory PipePair for unit tests).
type Transport interface {
	Reader() io.Reader
	Writer() io.Writer
	Close() error
	Wait() error
}

// PipePair connects an in-memory driver Transport to a simulated server peer
// for deterministic protocol tests.
type PipePair struct {
	Client       Transport
	ServerReader io.ReadCloser
	ServerWriter io.WriteCloser
}

// NewPipePair creates a synchronous in-memory bidirectional pipe transport.
func NewPipePair() *PipePair {
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	return &PipePair{
		Client: &pipeTransport{
			r: s2cR,
			w: c2sW,
			closeFn: func() error {
				_ = c2sW.Close()
				_ = s2cR.Close()
				return nil
			},
		},
		ServerReader: c2sR,
		ServerWriter: s2cW,
	}
}

type pipeTransport struct {
	r       io.ReadCloser
	w       io.WriteCloser
	closeFn func() error
	once    sync.Once
}

func (p *pipeTransport) Reader() io.Reader { return p.r }
func (p *pipeTransport) Writer() io.Writer { return p.w }
func (p *pipeTransport) Close() error {
	var err error
	p.once.Do(func() {
		if p.closeFn != nil {
			err = p.closeFn()
		}
	})
	return err
}
func (p *pipeTransport) Wait() error { return nil }

type stderrTailer interface {
	StderrTail() string
}

type execTransport struct {
	cmd       *exec.Cmd
	stdout    io.ReadCloser
	stdin     io.WriteCloser
	closeOnce sync.Once
	waitOnce  sync.Once
	waitErr   error
	stderrMu  sync.Mutex
	stderrBuf []byte
}

func (t *execTransport) StderrTail() string {
	t.stderrMu.Lock()
	defer t.stderrMu.Unlock()
	return strings.TrimSpace(string(t.stderrBuf))
}

func (t *execTransport) Reader() io.Reader { return t.stdout }
func (t *execTransport) Writer() io.Writer { return t.stdin }

func (t *execTransport) Close() error {
	t.closeOnce.Do(func() {
		if t.stdin != nil {
			_ = t.stdin.Close()
		}
		if t.stdout != nil {
			_ = t.stdout.Close()
		}
		if t.cmd != nil && t.cmd.Process != nil {
			killProcessTree(t.cmd.Process)
		}
	})
	return nil
}

func (t *execTransport) Wait() error {
	t.waitOnce.Do(func() {
		if t.cmd != nil {
			t.waitErr = t.cmd.Wait()
		}
	})
	return t.waitErr
}

// SpawnTransport starts opts.Agent in structured stdio mode locally, inside a
// WSL distro, or over SSH.
func SpawnTransport(ctx context.Context, opts SessionOpts) (Transport, error) {
	argv := BuildStructuredCommand(opts)
	if len(argv) == 0 || argv[0] == "" {
		return nil, fmt.Errorf("agentproto: empty command for %s", opts.Agent.ID)
	}
	targetID := strings.TrimSpace(opts.TargetID)
	if targetID == "" {
		targetID = "local"
	}

	var cmd *exec.Cmd
	switch {
	case targetID == "local":
		bin := argv[0]
		args := argv[1:]
		lower := strings.ToLower(bin)
		if runtime.GOOS == "windows" && (strings.HasSuffix(lower, ".cmd") || strings.HasSuffix(lower, ".bat")) {
			comspec := os.Getenv("COMSPEC")
			if comspec == "" {
				comspec = "cmd.exe"
			}
			cargs := append([]string{"/d", "/c", bin}, args...)
			cmd = exec.Command(comspec, cargs...)
		} else {
			cmd = exec.Command(bin, args...)
		}
		if dir := strings.TrimSpace(opts.Cwd); dir != "" {
			if st, err := os.Stat(dir); err == nil && st.IsDir() {
				cmd.Dir = dir
			}
		}

	case strings.HasPrefix(targetID, "wsl:"):
		distro := strings.TrimPrefix(targetID, "wsl:")
		if runtime.GOOS != "windows" {
			return nil, fmt.Errorf("agentproto: wsl transport requires windows")
		}
		wslCwd := strings.TrimSpace(opts.Cwd)
		if wslCwd == "" {
			wslCwd = "~"
		}
		wargs := []string{"-d", distro, "--cd", wslCwd, "--"}
		wargs = append(wargs, agentcli.WrapPosixLoginShell(argv)...)
		cmd = exec.Command("wsl.exe", wargs...)

	case strings.HasPrefix(targetID, "ssh:"):
		host := strings.TrimPrefix(targetID, "ssh:")
		sshExe := resolveSSHExecutable()
		remoteCmd := agentcli.BuildPosixShellLine(argv)
		if dir := strings.TrimSpace(opts.Cwd); dir != "" && dir != "~" {
			remoteCmd = "cd " + posixSingleQuote(dir) + " && " + remoteCmd
		}
		wrapped := agentcli.WrapPosixLoginShell([]string{"sh", "-c", remoteCmd})
		cmd = exec.Command(sshExe, "-T", "-o", "BatchMode=yes", host, agentcli.BuildPosixShellLine(wrapped))

	default:
		return nil, fmt.Errorf("agentproto: unsupported target %q", targetID)
	}

	if len(opts.ExtraEnv) > 0 {
		cmd.Env = append(os.Environ(), opts.ExtraEnv...)
	}
	hideWindow(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	// Discard stderr asynchronously so full buffers never stall the stdio protocol.
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	tr := &execTransport{cmd: cmd, stdout: stdout, stdin: stdin}
	go func() {
		buf := make([]byte, 2048)
		for {
			n, rerr := stderr.Read(buf)
			if n > 0 {
				tr.stderrMu.Lock()
				tr.stderrBuf = append(tr.stderrBuf, buf[:n]...)
				if len(tr.stderrBuf) > 2048 {
					tr.stderrBuf = append([]byte(nil), tr.stderrBuf[len(tr.stderrBuf)-2048:]...)
				}
				tr.stderrMu.Unlock()
			}
			if rerr != nil {
				break
			}
		}
	}()
	_ = ctx // process lifetime is governed explicitly by Transport.Close()
	return tr, nil
}

func resolveSSHExecutable() string {
	if runtime.GOOS == "windows" {
		if root := os.Getenv("SystemRoot"); root != "" {
			sysSSH := filepath.Join(root, "System32", "OpenSSH", "ssh.exe")
			if st, err := os.Stat(sysSSH); err == nil && !st.IsDir() {
				return sysSSH
			}
		}
		sysSSH := `C:\Windows\System32\OpenSSH\ssh.exe`
		if st, err := os.Stat(sysSSH); err == nil && !st.IsDir() {
			return sysSSH
		}
	}
	return "ssh"
}

func posixSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
