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
	"time"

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

type streamTransport struct {
	stdout     io.Reader
	stdin      io.WriteCloser
	waitFn     func() error
	closeFn    func() error
	closeOnce  sync.Once
	waitOnce   sync.Once
	waitErr    error
	stderrMu   sync.Mutex
	stderrBuf  []byte
	stderrDone chan struct{}
}

func newStreamTransport(stdin io.WriteCloser, stdout, stderr io.Reader, waitFn func() error, closeFn func() error) *streamTransport {
	tr := &streamTransport{
		stdout:     stdout,
		stdin:      stdin,
		waitFn:     waitFn,
		closeFn:    closeFn,
		stderrDone: make(chan struct{}),
	}
	if stderr != nil {
		go func() {
			defer close(tr.stderrDone)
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
	} else {
		close(tr.stderrDone)
	}
	return tr
}

func (t *streamTransport) StderrTail() string {
	if t.stderrDone != nil {
		select {
		case <-t.stderrDone:
		case <-time.After(150 * time.Millisecond):
		}
	}
	t.stderrMu.Lock()
	defer t.stderrMu.Unlock()
	return strings.TrimSpace(string(t.stderrBuf))
}

func (t *streamTransport) Reader() io.Reader { return t.stdout }
func (t *streamTransport) Writer() io.Writer { return t.stdin }

func (t *streamTransport) Close() error {
	t.closeOnce.Do(func() {
		if t.closeFn != nil {
			_ = t.closeFn()
			return
		}
		if t.stdin != nil {
			_ = t.stdin.Close()
		}
	})
	return nil
}

func (t *streamTransport) Wait() error {
	t.waitOnce.Do(func() {
		if t.waitFn != nil {
			t.waitErr = t.waitFn()
		}
	})
	return t.waitErr
}

func transportClosedErr(tr Transport, fallback string) error {
	if tr == nil {
		return fmt.Errorf("%s", fallback)
	}
	var tail string
	if st, ok := tr.(stderrTailer); ok {
		tail = strings.TrimSpace(st.StderrTail())
	}
	waitErr := tr.Wait()
	if tail != "" {
		r := []rune(tail)
		if len(r) > 360 {
			tail = "…" + string(r[len(r)-359:])
		}
		return fmt.Errorf("%s: %s", fallback, strings.Join(strings.Fields(tail), " "))
	}
	if waitErr != nil {
		return fmt.Errorf("%s (%w)", fallback, waitErr)
	}
	return fmt.Errorf("%s", fallback)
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

	if strings.HasPrefix(targetID, "ssh:") {
		extraEnv := sessionExtraEnv(opts)
		script := buildPosixAgentExecScriptWithEnv(argv, opts.Cwd, extraEnv)
		remoteLine := "sh -c " + posixSingleQuote(script)
		if opts.SSHStarter != nil {
			stdin, stdout, stderr, waitFn, closeFn, err := opts.SSHStarter.StartExec(remoteLine)
			if err != nil {
				return nil, err
			}
			_ = ctx
			return newStreamTransport(stdin, stdout, stderr, waitFn, closeFn), nil
		}
		host := strings.TrimPrefix(targetID, "ssh:")
		sshExe := resolveSSHExecutable()
		cmd := exec.Command(sshExe, "-T", "-o", "BatchMode=yes", host, remoteLine)
		return startExecCmd(cmd, extraEnv)
	}

	extraEnv := sessionExtraEnv(opts)
	var cmd *exec.Cmd
	switch {
	case targetID == "local":
		bin := argv[0]
		args := argv[1:]
		lower := strings.ToLower(bin)
		if runtime.GOOS == "windows" && (strings.HasSuffix(lower, ".cmd") || strings.HasSuffix(lower, ".bat")) {
			if exe, rargs, ok := ResolveWindowsShim(bin, args); ok {
				cmd = exec.Command(exe, rargs...)
			} else {
				comspec := os.Getenv("COMSPEC")
				if comspec == "" {
					comspec = "cmd.exe"
				}
				cargs := append([]string{"/d", "/c", bin}, args...)
				cmd = exec.Command(comspec, cargs...)
			}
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
		script := buildPosixAgentExecScriptWithEnv(argv, wslCwd, extraEnv)
		cmd = exec.Command("wsl.exe", "-d", distro, "--", "sh", "-c", script)

	default:
		return nil, fmt.Errorf("agentproto: unsupported target %q", targetID)
	}

	_ = ctx // process lifetime is governed explicitly by Transport.Close()
	if targetID == "local" && runtime.GOOS != "windows" && strings.ContainsRune(argv[0], filepath.Separator) {
		if binDir := filepath.Dir(argv[0]); binDir != "" && binDir != "." {
			extraEnv = prependPathEnv(extraEnv, binDir)
		}
	}
	return startExecCmd(cmd, extraEnv)
}

func prependPathEnv(extraEnv []string, dir string) []string {
	sep := string(os.PathListSeparator)
	for i, kv := range extraEnv {
		if strings.HasPrefix(kv, "PATH=") {
			cur := strings.TrimPrefix(kv, "PATH=")
			extraEnv[i] = "PATH=" + dir + sep + cur
			return extraEnv
		}
	}
	base := os.Getenv("PATH")
	if base == "" {
		return append(extraEnv, "PATH="+dir)
	}
	return append(extraEnv, "PATH="+dir+sep+base)
}

func sessionExtraEnv(opts SessionOpts) []string {
	env := append([]string(nil), opts.ExtraEnv...)
	if strings.EqualFold(opts.Agent.StructuredMode, "pi-rpc") && len(opts.MCPServers) > 0 {
		has := false
		for _, kv := range env {
			if strings.HasPrefix(kv, "GOTTA_MCP_SERVERS=") {
				has = true
				break
			}
		}
		if !has {
			if kv, ok := formatPiMCPEnv(opts.MCPServers); ok {
				env = append(env, kv)
			}
		}
	}
	if runtime.GOOS == "windows" && (strings.EqualFold(opts.Agent.StructuredMode, "claude-stream") || strings.EqualFold(opts.Agent.ID, "claude")) {
		hasBash := strings.TrimSpace(os.Getenv("CLAUDE_CODE_GIT_BASH_PATH")) != ""
		for _, kv := range env {
			if k, _, ok := strings.Cut(kv, "="); ok && strings.EqualFold(strings.TrimSpace(k), "CLAUDE_CODE_GIT_BASH_PATH") {
				hasBash = true
				break
			}
		}
		if !hasBash {
			if p := detectGitBashPath(); p != "" {
				env = append(env, "CLAUDE_CODE_GIT_BASH_PATH="+p)
			}
		}
	}
	return env
}

func mergeEnv(base, extra []string) []string {
	if len(extra) == 0 {
		return base
	}
	out := append([]string(nil), base...)
	idxByKey := make(map[string]int, len(out))
	normKey := func(k string) string {
		if runtime.GOOS == "windows" {
			return strings.ToUpper(k)
		}
		return k
	}
	for i, kv := range out {
		if k, _, ok := strings.Cut(kv, "="); ok && k != "" {
			idxByKey[normKey(k)] = i
		}
	}
	for _, kv := range extra {
		k, _, ok := strings.Cut(kv, "=")
		if !ok || strings.TrimSpace(k) == "" {
			continue
		}
		nk := normKey(k)
		if idx, exists := idxByKey[nk]; exists {
			out[idx] = kv
		} else {
			idxByKey[nk] = len(out)
			out = append(out, kv)
		}
	}
	return out
}

func startExecCmd(cmd *exec.Cmd, extraEnv []string) (Transport, error) {
	if len(extraEnv) > 0 {
		cmd.Env = mergeEnv(os.Environ(), extraEnv)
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
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	closeFn := func() error {
		if stdin != nil {
			_ = stdin.Close()
		}
		if stdout != nil {
			_ = stdout.Close()
		}
		if cmd.Process != nil {
			killProcessTree(cmd.Process)
		}
		return nil
	}
	return newStreamTransport(stdin, stdout, stderr, cmd.Wait, closeFn), nil
}

// ExpandPosixTilde resolves leading "~" or "~/sub" using home on POSIX hosts
// (e.g. "~/llm" with home "/home/wangs" -> "/home/wangs/llm"), preserving
// absolute paths untouched.
func ExpandPosixTilde(dir, home string) string {
	d := strings.TrimSpace(dir)
	h := strings.TrimRight(strings.TrimSpace(home), "/")
	if h == "" {
		return d
	}
	if d == "" || d == "~" {
		return h
	}
	if strings.HasPrefix(d, "~/") {
		sub := strings.TrimLeft(d[2:], "/")
		if sub == "" {
			return h
		}
		return h + "/" + sub
	}
	return d
}

// posixCdExpr formats dir for a POSIX `cd` argument so "~" / "~/sub" expand
// against $HOME while special characters inside sub remain single-quoted.
func posixCdExpr(dir string) string {
	d := strings.TrimSpace(dir)
	if d == "" || d == "~" {
		return `"$HOME"`
	}
	if strings.HasPrefix(d, "~/") {
		sub := strings.TrimLeft(d[2:], "/")
		if sub == "" {
			return `"$HOME"`
		}
		return `"$HOME/"` + posixSingleQuote(sub)
	}
	return posixSingleQuote(d)
}

// buildPosixAgentExecScript constructs a non-interactive POSIX shell script that
// quietly captures login-shell PATH, appends common user CLI tool paths, changes
// directory safely (supporting "~" and "~/..."), and execs argv directly over stdio.
func buildPosixAgentExecScript(argv []string, cwd string) string {
	return buildPosixAgentExecScriptWithEnv(argv, cwd, nil)
}

func isValidPosixEnvKey(k string) bool {
	if k == "" {
		return false
	}
	for i := 0; i < len(k); i++ {
		c := k[i]
		ok := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_' || (i > 0 && c >= '0' && c <= '9')
		if !ok {
			return false
		}
	}
	return true
}

func buildPosixAgentExecScriptWithEnv(argv []string, cwd string, extraEnv []string) string {
	var b strings.Builder
	// Probe the user's interactive login shell PATH quietly with sentinels and
	// </dev/null 2>/dev/null. Interactive mode matters for custom node installs
	// configured from .bashrc/.zshrc; sentinels discard any profile banner text.
	b.WriteString(`if [ -n "$SHELL" ] && [ -x "$SHELL" ]; then `)
	b.WriteString(`if command -v timeout >/dev/null 2>&1; then _sp=$(DISABLE_AUTO_UPDATE=true ZSH_DISABLE_COMPFIX=true timeout 2 "$SHELL" -lic 'printf "__GOTTA_P0__%s__GOTTA_P1__" "$PATH"' </dev/null 2>/dev/null || true); `)
	b.WriteString(`else _sp=$(DISABLE_AUTO_UPDATE=true ZSH_DISABLE_COMPFIX=true "$SHELL" -lic 'printf "__GOTTA_P0__%s__GOTTA_P1__" "$PATH"' </dev/null 2>/dev/null || true); fi; `)
	b.WriteString(`case "$_sp" in *__GOTTA_P0__*__GOTTA_P1__*) _sp="${_sp#*__GOTTA_P0__}"; _sp="${_sp%%__GOTTA_P1__*}"; [ -n "$_sp" ] && PATH="$_sp:$PATH";; esac; `)
	b.WriteString(`fi; `)
	b.WriteString(`PATH="$PATH:$HOME/.pi/agent/bin:$HOME/.agy/bin:$HOME/.opencode/bin:$HOME/.claude/local:$HOME/.kimi-code/bin:$HOME/.bun/bin:$HOME/.volta/bin:$HOME/.local/share/pnpm:$HOME/.local/share/mise/shims:$HOME/.local/share/fnm/aliases/default/bin:$HOME/.asdf/shims:$HOME/.local/bin:$HOME/.npm-global/bin:$HOME/.cargo/bin:/opt/homebrew/bin:/usr/local/bin"; `)
	b.WriteString(`for d in "$HOME"/.nvm/versions/node/*/bin /usr/share/nvm/versions/node/*/bin "$HOME"/.local/share/fnm/node-versions/*/installation/bin "$HOME"/.local/share/pi-node/*/bin; do [ -d "$d" ] && PATH="$PATH:$d"; done; `)
	b.WriteString(`export PATH; `)
	for _, kv := range extraEnv {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || !isValidPosixEnvKey(k) || k == "PATH" {
			continue
		}
		b.WriteString("export ")
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(posixSingleQuote(v))
		b.WriteString("; ")
	}
	if strings.TrimSpace(cwd) != "" {
		b.WriteString("cd ")
		b.WriteString(posixCdExpr(cwd))
		b.WriteString(" && ")
	}
	b.WriteString("exec ")
	b.WriteString(agentcli.BuildPosixShellLine(argv))
	return b.String()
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
