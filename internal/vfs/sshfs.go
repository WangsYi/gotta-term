package vfs

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	pathpkg "path"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// SSHBackend is a multiplexed SSH connection backing an SSHFS (see
// internal/sshconn). When present on SSHFS, filesystem and command
// operations reuse the shared SSH connection instead of spawning a new
// ssh subprocess per call.
type SSHBackend interface {
	Ready() <-chan struct{}
	Err() error
	Alive() bool
	Home() (string, error)
	Exec(script string, timeout time.Duration) ([]byte, error)
	ExecStdin(script string, stdin []byte, timeout time.Duration) ([]byte, error)
	ReadDir(dir string) ([]Entry, error)
	Stat(path string) (Entry, error)
	Read(path string) ([]byte, error)
	ReadRange(path string, off, n int64) ([]byte, error)
	Write(path string, b []byte) error
	ReadTo(path string, w io.Writer) error
	WriteFrom(path string, r io.Reader) error
	Remove(path string) error
	Rename(old, new string) error
	MkdirAll(path string) error
}

// SSHFS is a remote filesystem: when Backend is set, operations multiplex
// over the shared SSH connection (SFTP + exec channels); otherwise each
// operation runs one `ssh host` invocation with BatchMode=yes.
type SSHFS struct {
	Host    string
	Bin     string     // ssh binary; "" resolves like exec.LookPath("ssh")
	Args    []string   // extra ssh flags ahead of the host ("-p", "2222")
	Backend SSHBackend // optional shared SSH connection
}

func NewSSH(host, bin string) *SSHFS {
	if bin == "" {
		bin = "ssh"
	}
	return &SSHFS{Host: host, Bin: bin}
}

// NewSSHWithBackend creates an SSHFS backed by an existing shared SSH
// connection (terminal + explorer + editor + git share one connection).
func NewSSHWithBackend(host string, args []string, b SSHBackend) *SSHFS {
	return &SSHFS{Host: host, Args: append([]string(nil), args...), Backend: b}
}

// argv is the ssh command line for one remote script.
func (f *SSHFS) argv(script string) []string {
	a := []string{"-o", "BatchMode=yes", "-o", "LogLevel=ERROR"}
	a = append(a, f.Args...)
	return append(a, f.Host, script)
}

// Home probes the remote home directory — the SSH explorer's root.
func (f *SSHFS) Home() (string, error) {
	if f.Backend != nil {
		return f.Backend.Home()
	}
	out, err := f.run(`printf %s "$HOME"`, nil, 15*time.Second)
	if err != nil {
		return "", err
	}
	home := strings.TrimSpace(string(out))
	if home == "" || !strings.HasPrefix(home, "/") {
		return "", fmt.Errorf("ssh: no remote home on %s", f.Host)
	}
	return home, nil
}

// Exec runs script on the host like run, for callers that only need
// stdout — the outline's multiplexer probes, for example.
func (f *SSHFS) Exec(script string, timeout time.Duration) ([]byte, error) {
	if f.Backend != nil {
		return f.Backend.Exec(script, timeout)
	}
	return f.run(script, nil, timeout)
}

// ExecStdin is Exec with stdin fed data — the git panel's `commit -F -`.
func (f *SSHFS) ExecStdin(script string, stdin []byte, timeout time.Duration) ([]byte, error) {
	if f.Backend != nil {
		return f.Backend.ExecStdin(script, stdin, timeout)
	}
	return f.run(script, stdin, timeout)
}

// run executes script on the host with stdin fed data. A failure folds
// the remote's stderr into the error so git's own wording reaches the
// UI ("not a git repository", "command not found").
func (f *SSHFS) run(script string, stdin []byte, timeout time.Duration) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, f.Bin, f.argv(script)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	cmd.Stdin = bytes.NewReader(stdin)
	var errb bytes.Buffer
	cmd.Stderr = &errb
	out, err := cmd.Output()
	if err != nil {
		if s := strings.TrimSpace(errb.String()); s != "" {
			return nil, fmt.Errorf("%w: %s", err, s)
		}
	}
	return out, err
}

// quote shell-quotes a remote path.
func quote(p string) string {
	return "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
}

func (f *SSHFS) ReadDir(dir string) ([]Entry, error) {
	if f.Backend != nil {
		return f.Backend.ReadDir(dir)
	}
	// One command lists every entry with its type/size/mtime — a second
	// roundtrip per file would make big directories crawl.
	out, err := f.run(`cd -- `+quote(dir)+` && for f in * .[!.]* ..?*; do [ -e "$f" ] || continue; stat -c '%A|%s|%Y|%n' -- "$f"; done`, nil, 20*time.Second)
	if err != nil {
		return nil, err
	}
	var ents []Entry
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if e, ok := statEntry(line); ok {
			ents = append(ents, e)
		}
	}
	return ents, nil
}

// statEntry parses one 'stat -c %A|%s|%Y|%n' line. %A is the mode
// string ("drwxr-xr-x") — locale-independent, where %F's type words
// are localized on non-English remotes and "directory" never matches.
// Symlinks ('l') are skipped: resolving them would take a roundtrip.
func statEntry(line string) (Entry, bool) {
	parts := strings.SplitN(line, "|", 4)
	if len(parts) != 4 || parts[0] == "" || parts[0][0] == 'l' {
		return Entry{}, false
	}
	e := Entry{Name: parts[3], Dir: parts[0][0] == 'd'}
	e.Size, _ = strconv.ParseInt(parts[1], 10, 64)
	if mt, err := strconv.ParseInt(parts[2], 10, 64); err == nil {
		e.ModTime = time.Unix(mt, 0)
	}
	return e, true
}

func (f *SSHFS) Read(path string) ([]byte, error) {
	if f.Backend != nil {
		return f.Backend.Read(path)
	}
	return f.run(`cat -- `+quote(path), nil, 30*time.Second)
}

// ReadRange streams a byte window: tail -c +N skips to off (1-based)
// and head caps it — a log page never pulls the whole remote file.
func (f *SSHFS) ReadRange(path string, off, n int64) ([]byte, error) {
	if n <= 0 {
		return nil, nil
	}
	if f.Backend != nil {
		return f.Backend.ReadRange(path, off, n)
	}
	return f.run(fmt.Sprintf(`tail -c +%d -- %s | head -c %d`, off+1, quote(path), n), nil, 30*time.Second)
}

func (f *SSHFS) Write(path string, b []byte) error {
	if f.Backend != nil {
		return f.Backend.Write(path, b)
	}
	_, err := f.run(`cat > `+quote(path), b, 30*time.Second)
	return err
}

// ReadTo streams remote cat's stdout into w — a download.
func (f *SSHFS) ReadTo(path string, w io.Writer) error {
	if f.Backend != nil {
		return f.Backend.ReadTo(path, w)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, f.Bin, f.argv(`cat -- `+quote(path))...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	cmd.Stdout = w
	return cmd.Run()
}

// WriteFrom streams r into remote cat's stdin — an upload.
func (f *SSHFS) WriteFrom(path string, r io.Reader) error {
	if f.Backend != nil {
		return f.Backend.WriteFrom(path, r)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, f.Bin, f.argv(`cat > `+quote(path))...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	cmd.Stdin = r
	return cmd.Run()
}

func (f *SSHFS) Remove(path string) error {
	if f.Backend != nil {
		return f.Backend.Remove(path)
	}
	_, err := f.run(`rm -rf -- `+quote(path), nil, 15*time.Second)
	return err
}

func (f *SSHFS) Rename(old, new string) error {
	if f.Backend != nil {
		return f.Backend.Rename(old, new)
	}
	_, err := f.run(`mv -- `+quote(old)+` `+quote(new), nil, 15*time.Second)
	return err
}

func (f *SSHFS) MkdirAll(path string) error {
	if f.Backend != nil {
		return f.Backend.MkdirAll(path)
	}
	_, err := f.run(`mkdir -p -- `+quote(path), nil, 15*time.Second)
	return err
}

func (f *SSHFS) Stat(p string) (Entry, error) {
	if f.Backend != nil {
		return f.Backend.Stat(p)
	}
	out, err := f.run(`stat -c '%A|%s|%Y|%n' -- `+quote(p), nil, 15*time.Second)
	if err != nil {
		return Entry{}, err
	}
	parts := strings.SplitN(strings.TrimSpace(string(out)), "|", 4)
	if len(parts) < 3 || parts[0] == "" {
		return Entry{}, fmt.Errorf("ssh: bad stat for %s", p)
	}
	e := Entry{Dir: parts[0][0] == 'd'}
	e.Size, _ = strconv.ParseInt(parts[1], 10, 64)
	if mt, err := strconv.ParseInt(parts[2], 10, 64); err == nil {
		e.ModTime = time.Unix(mt, 0)
	}
	return e, nil
}

// Remote paths are POSIX — use the path package, not filepath.
func (f *SSHFS) Abs(p string) (string, error) { return pathpkg.Clean(p), nil }
func (f *SSHFS) Clean(p string) string        { return pathpkg.Clean(p) }
func (f *SSHFS) Join(e ...string) string      { return pathpkg.Join(e...) }
func (f *SSHFS) Base(p string) string         { return pathpkg.Base(p) }
func (f *SSHFS) Dir(p string) string          { return pathpkg.Dir(p) }
func (f *SSHFS) IsAbs(p string) bool          { return strings.HasPrefix(p, "/") }
func (f *SSHFS) Local() bool                  { return false }
func (f *SSHFS) Rel(root, p string) (string, error) {
	root = pathpkg.Clean(root)
	p = pathpkg.Clean(p)
	if p == root {
		return ".", nil
	}
	if root == "/" {
		if strings.HasPrefix(p, "/") && p != "/" {
			return strings.TrimPrefix(p, "/"), nil
		}
		return "", fmt.Errorf("vfs: %s not under %s", p, root)
	}
	prefix := root + "/"
	if strings.HasPrefix(p, prefix) {
		return p[len(prefix):], nil
	}
	return "", fmt.Errorf("vfs: %s not under %s", p, root)
}
