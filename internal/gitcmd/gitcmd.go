// Package gitcmd is the git panel's backend: a git executable driven
// with argv on the machine holding the repository — the host's git for
// local dirs, `wsl --exec git` inside a distro, or `ssh host git` for
// remote sessions. Paths in parsed results are repo-root relative
// forward-slash posix, as porcelain formats emit them.
package gitcmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"gotta/internal/vfs"
)

// RunFunc runs git with args inside a repo directory and returns its
// stdout; stderr rides inside the returned *Error.
type RunFunc func(ctx context.Context, args []string, stdin []byte) ([]byte, error)

// Client is a git CLI bound to a directory on some machine. Dir is the
// repository root in the runner's own syntax (Windows path locally,
// posix inside a WSL distro or remote host) once Root resolves — until
// then it is the directory the resolution started from.
type Client struct {
	Dir    string
	Label  string // "", "wsl:<distro>" or "ssh:<host>"
	Remote bool   // ssh: every run is a network roundtrip
	run    RunFunc
	writeFile func(ctx context.Context, name string, b []byte) (string, error)
}

// New builds a client on a custom runner — tests inject fakes with it.
func New(dir, label string, remote bool, run RunFunc) *Client {
	return &Client{Dir: dir, Label: label, Remote: remote, run: run}
}

// Error carries a failed run: Err the process failure, Stderr what git
// said, Args what was asked.
type Error struct {
	Args   []string
	Err    error
	Stderr string
}

func (e *Error) Error() string {
	if e.Stderr != "" {
		return e.Stderr
	}
	return e.Err.Error()
}
func (e *Error) Unwrap() error { return e.Err }

// NotRepo reports the run failed because Dir isn't a work tree.
func (e *Error) NotRepo() bool {
	return strings.Contains(e.Stderr, "not a git repository") ||
		strings.Contains(e.Stderr, "not in a git directory")
}

// Missing reports git itself isn't on the machine's PATH — a local
// exec.ErrNotFound, or a remote shell's 127/"command not found".
func (e *Error) Missing() bool {
	if errors.Is(e.Err, exec.ErrNotFound) {
		return true
	}
	if ee, ok := e.Err.(*exec.ExitError); ok && ee.ExitCode() == 127 {
		return true
	}
	return strings.Contains(e.Stderr, "command not found") ||
		strings.Contains(e.Stderr, "is not recognized") ||
		strings.Contains(e.Stderr, "'git' is not installed")
}

// Unborn reports HEAD has no commits yet — log and show of HEAD fail
// on it while status works.
func (e *Error) Unborn() bool {
	return strings.Contains(e.Stderr, "does not have any commits") ||
		strings.Contains(e.Stderr, "bad default revision") ||
		strings.Contains(e.Stderr, "ambiguous argument 'HEAD'") ||
		strings.Contains(e.Stderr, "your current branch")
}

// WriteFile drops b at a scratch path on the client's side — the
// rebase todo GIT_SEQUENCE_EDITOR copies over git's own file.
func (c *Client) WriteFile(ctx context.Context, name string, b []byte) (string, error) {
	return c.writeFile(ctx, name, b)
}

// Query runs a read-only command (30 s budget); stdout is returned.
func (c *Client) Query(ctx context.Context, args ...string) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return c.run(cctx, args, nil)
}

// Op runs a state-changing command (2 min budget — fetches and pushes
// can dawdle), returning trimmed stdout for the panel's output strip.
func (c *Client) Op(ctx context.Context, stdin []byte, args ...string) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	out, err := c.run(cctx, args, stdin)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// Root resolves the work tree's toplevel and rebinds Dir to it, so
// every later run and porcelain path share the repo root as base.
func (c *Client) Root(ctx context.Context) (string, error) {
	out, err := c.Query(ctx, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	root := strings.TrimSpace(firstLine(string(out)))
	if root == "" {
		return "", fmt.Errorf("git: empty toplevel under %s", c.Dir)
	}
	c.Dir = root
	return root, nil
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// runCmd spawns a local process capturing stderr for Error. HideWindow
// keeps console windows off the desktop — the same flag sshfs/explorer
// set on their spawned helpers.
func runCmd(ctx context.Context, dir string, stdin []byte, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	// Optional locks off: the status poll must never sit on the index
	// lock of a user's own commit; LC_ALL keeps stderr parseable.
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C")
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var errb bytes.Buffer
	cmd.Stderr = &errb
	out, err := cmd.Output()
	if err != nil {
		return nil, &Error{Args: args, Err: err, Stderr: strings.TrimSpace(errb.String())}
	}
	return out, nil
}

// Local runs the host's git inside dir.
func Local(dir string) *Client {
	c := &Client{Dir: dir}
	c.run = func(ctx context.Context, args []string, stdin []byte) ([]byte, error) {
		return runCmd(ctx, c.Dir, stdin, "git", args...)
	}
	c.writeFile = func(ctx context.Context, name string, b []byte) (string, error) {
		p := filepath.Join(os.TempDir(), name)
		if err := os.WriteFile(p, b, 0o644); err != nil {
			return "", err
		}
		return filepath.ToSlash(p), nil
	}
	return c
}

// WSL runs the distro's git through wsl --exec, which passes argv
// without a shell (no quoting layer). dir is a posix path inside the
// distro; "" runs the command in the distro login's home — used only
// for the initial rev-parse before a cwd reports in.
func WSL(distro, dir string) *Client {
	c := &Client{Dir: dir, Label: "wsl:" + distro}
	c.run = func(ctx context.Context, args []string, stdin []byte) ([]byte, error) {
		if c.Dir != "" {
			argv := append([]string{"-d", distro, "--exec", "git", "-C", c.Dir}, args...)
			out, err := runCmd(ctx, "", stdin, "wsl.exe", argv...)
			if err == nil || !strings.Contains(err.Error(), "--exec") {
				return out, err
			}
			// Old WSL without --exec: drop to a login shell.
		}
		argv := []string{"-d", distro, "sh", "-c", shScript(c.Dir, args), "sh"}
		return runCmd(ctx, "", stdin, "wsl.exe", argv...)
	}
	c.writeFile = func(ctx context.Context, name string, b []byte) (string, error) {
		p := "/tmp/" + name
		_, err := runCmd(ctx, "", b, "wsl.exe", "-d", distro, "sh", "-c", "cat > "+squote(p))
		return p, err
	}
	return c
}

// SSH runs git on the host through the explorer's ssh channel: one ssh
// invocation per command, BatchMode so auth never blocks. dir is the
// remote posix path; "" resolves to the remote home.
func SSH(f *vfs.SSHFS, dir string) *Client {
	c := &Client{Dir: dir, Label: "ssh:" + f.Host, Remote: true}
	c.run = func(ctx context.Context, args []string, stdin []byte) ([]byte, error) {
		timeout := 2 * time.Minute
		if d, ok := ctx.Deadline(); ok {
			if t := time.Until(d); t > 0 && t < timeout {
				timeout = t
			}
		}
		out, err := f.ExecStdin(shScript(c.Dir, args), stdin, timeout)
		if err != nil {
			return nil, wrapSSH(err, args)
		}
		return out, nil
	}
	c.writeFile = func(ctx context.Context, name string, b []byte) (string, error) {
		p := "/tmp/" + name
		_, err := f.ExecStdin("cat > "+squote(p), b, 20*time.Second)
		return p, err
	}
	return c
}

// wrapSSH keeps stderr detail: the ssh channel folds the remote's
// stderr into the error's text ("exit status 128: fatal: …"), so it is
// split back out here. NotRepo/Missing then read git's own words — a
// folder outside a repository gets the panel's friendly state instead of
// a raw exit line — and other failures show "fatal: …" without the
// exit-status prefix.
func wrapSSH(err error, args []string) error {
	var ee *Error
	if errors.As(err, &ee) {
		return ee
	}
	msg := strings.TrimSpace(err.Error())
	if strings.HasPrefix(msg, "exit status ") {
		if i := strings.Index(msg, ": "); i >= 0 {
			msg = strings.TrimSpace(msg[i+2:])
		}
	}
	return &Error{Args: args, Err: err, Stderr: msg}
}

// shScript builds the remote command line: a quoted cd into dir (the
// login's home when empty) then git with every arg shell-quoted —
// one layer of quoting, no eval, so filenames can't inject.
func shScript(dir string, args []string) string {
	var b strings.Builder
	if dir != "" {
		b.WriteString("cd -- " + squote(dir) + " && ")
	} else {
		b.WriteString("cd && ")
	}
	b.WriteString("GIT_OPTIONAL_LOCKS=0 git")
	for _, a := range args {
		b.WriteByte(' ')
		b.WriteString(squote(a))
	}
	return b.String()
}

func squote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
