package herdr

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// BridgeArgs is the flag set of `gotta --herdr-bridge`, the process a
// herdr pane runs: it carries one remote terminal's frames in and the
// local keyboard out.
type BridgeArgs struct {
	Host     string // ssh host or alias of the herdr server
	Session  string // herdr --session name; "" is its default session
	Pane     string // the server-side pane id, "w1:p1"
	Takeover bool   // start as the writable controller, not an observer
	Cols     int
	Rows     int
	// Bin is the remote herdr path resolveBin found. A non-interactive
	// ssh gets no ~/.local/bin on PATH — herdr's own installer puts it
	// there — so the absolute path is what actually runs.
	Bin string
}

// ParseBridgeArgs reads the pane's argv.
func ParseBridgeArgs(argv []string) (BridgeArgs, error) {
	var a BridgeArgs
	fs := flag.NewFlagSet("herdr-bridge", flag.ContinueOnError)
	fs.StringVar(&a.Host, "host", "", "ssh host running herdr")
	fs.StringVar(&a.Session, "session", "", "herdr session name")
	fs.StringVar(&a.Pane, "pane", "", "herdr pane id")
	fs.BoolVar(&a.Takeover, "takeover", false, "own input and resize")
	fs.IntVar(&a.Cols, "cols", 0, "initial columns")
	fs.IntVar(&a.Rows, "rows", 0, "initial rows")
	fs.StringVar(&a.Bin, "bin", "", "herdr binary on the remote host (skips the PATH probe)")
	if err := fs.Parse(argv); err != nil {
		return a, err
	}
	if a.Host == "" || a.Pane == "" {
		return a, errors.New("herdr-bridge: --host and --pane are required")
	}
	return a, nil
}

// remoteCmd is the herdr command the ssh session runs: an observer by
// default, a controller with --takeover. A controller owns the
// terminal's input and resize, so it is the deliberate choice.
func (a BridgeArgs) remoteCmd() string {
	bin := "herdr"
	if a.Bin != "" {
		bin = quote(a.Bin)
	}
	parts := []string{bin}
	if a.Session != "" {
		parts = append(parts, "--session", quote(a.Session))
	}
	if a.Takeover {
		parts = append(parts, "terminal", "session", "control", quote(a.Pane), "--takeover")
	} else {
		parts = append(parts, "terminal", "session", "observe", quote(a.Pane))
	}
	if a.Cols > 0 && a.Rows > 0 {
		parts = append(parts, "--cols", fmt.Sprint(a.Cols), "--rows", fmt.Sprint(a.Rows))
	}
	return strings.Join(parts, " ")
}

// quote wraps a remote argument for the remote shell; the pane id and
// session name are ids, but ssh hands the command to sh either way.
func quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// RunBridgeCLI is the whole life of a herdr pane: check the endpoint,
// take the keyboard raw, pump the session, restore the console.
func RunBridgeCLI(argv []string) int {
	a, err := ParseBridgeArgs(argv)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	cols, rows := a.Cols, a.Rows
	if c, r, ok := consoleSize(); ok {
		cols, rows = c, r // the pane's real size beats the stored one
	}
	if cols <= 0 || rows <= 0 {
		cols, rows = 120, 32
	}
	a.Cols, a.Rows = cols, rows

	if err := runBridge(a, cols, rows); err != nil {
		fmt.Fprintf(os.Stderr, "\r\nherdr: %v\r\n", err)
		return 1
	}
	return 0
}

// runBridge is the daemonless part: resolve the server binary, take the
// keyboard raw, pump the session, restore the console.
func runBridge(a BridgeArgs, cols, rows int) error {
	if a.Bin == "" {
		bin, _, err := ResolveBin(a.Host)
		if err != nil {
			return err
		}
		a.Bin = bin
	}

	cmd := exec.Command(sshBinary(), a.Host, a.remoteCmd())
	hideWindow(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start ssh: %w", err)
	}

	restore := makeRaw()
	b := &Bridge{Frames: stdout, Out: os.Stdout, Keys: os.Stdin}
	// A session that closes without ever painting looks exactly like a
	// working one until you notice the silence: count frames so the
	// pane can say why instead.
	frames, reason := 0, ""
	b.OnFrame = func(f Frame) {
		switch f.Type {
		case FrameTerminal:
			frames++
		default:
			reason = f.Err
		}
	}
	if a.Takeover {
		b.Ctrl = NewController(stdin)
		_ = b.Ctrl.Resize(cols, rows)
	}
	stopResize := make(chan struct{})
	go watchSize(b.Ctrl, cols, rows, stopResize)

	err = b.Run(context.Background())
	close(stopResize)
	restore()
	_ = stdin.Close()
	_ = cmd.Wait()
	if err == nil && frames == 0 {
		msg := "no frames arrived — is pane " + a.Pane + " alive? (`herdr api snapshot` lists them)"
		if reason != "" {
			msg += ": " + reason
		}
		return errors.New(msg)
	}
	return err
}

// ResolveBin finds herdr on the remote host and reports its version.
// A non-interactive ssh sees none of the login shell's PATH additions,
// and herdr installs into ~/.local/bin, so PATH alone is not enough:
// the documented install directories are probed too.
func ResolveBin(host string) (bin, version string, err error) {
	const find = `B=$(command -v herdr || ls -1 $HOME/.local/bin/herdr /usr/local/bin/herdr` +
		` /opt/homebrew/bin/herdr $HOME/.nix-profile/bin/herdr 2>/dev/null | head -1); ` +
		`if [ -z "$B" ]; then echo HERDR_MISSING; exit 127; fi; ` +
		`echo "HERDR_BIN=$B"; "$B" --version 2>&1 | head -1`
	out, err := runSSH(host, find)
	if strings.Contains(out, "HERDR_MISSING") {
		return "", "", errors.New("herdr is not installed (looked on PATH and in ~/.local/bin)")
	}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		switch {
		case strings.HasPrefix(line, "HERDR_BIN="):
			bin = strings.TrimSpace(strings.TrimPrefix(line, "HERDR_BIN="))
		case bin != "" && version == "":
			version = strings.TrimSpace(line)
		}
	}
	if bin == "" {
		if err != nil {
			return "", "", fmt.Errorf("%v: %s", err, firstLine(out))
		}
		return "", "", errors.New("herdr was not found by the remote shell")
	}
	return bin, version, nil
}

// RunInfoCLI prints what the client sees on a host — binary, version,
// snapshot — so an endpoint that will not render can be diagnosed
// without a window.
func RunInfoCLI(argv []string) int {
	var host, session string
	fs := flag.NewFlagSet("herdr-info", flag.ContinueOnError)
	fs.StringVar(&host, "host", "", "ssh host running herdr")
	fs.StringVar(&session, "session", "", "herdr session name")
	if err := fs.Parse(argv); err != nil {
		return 2
	}
	if host == "" {
		fmt.Fprintln(os.Stderr, "herdr-info: --host is required")
		return 2
	}
	bin, version, err := ResolveBin(host)
	if err != nil {
		fmt.Fprintf(os.Stderr, "herdr: %s: %v\n", host, err)
		return 1
	}
	fmt.Printf("host:    %s\nbin:     %s\nversion: %s\n\n", host, bin, version)

	snap := quote(bin) + " api snapshot"
	if session != "" {
		snap = quote(bin) + " --session " + quote(session) + " api snapshot"
	}
	out, err := runSSH(host, snap+" 2>&1 | head -c 4000")
	fmt.Println(out)
	if strings.Contains(out, `"workspaces":[]`) {
		fmt.Fprintln(os.Stderr, "hint: the server has no workspaces — run `herdr` once on the host, "+
			"or `herdr workspace create --cwd ~`, then look again")
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "snapshot: %v\n", err)
		return 1
	}
	return 0
}

func runSSH(host, remoteCmd string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, sshBinary(), "-o", "BatchMode=yes",
		"-o", "ConnectTimeout=8", host, remoteCmd)
	hideWindow(cmd)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// watchSize keeps the server's viewport equal to the pane's: herdr
// renders to the size the client claims, so a stale one wraps wrongly.
func watchSize(ctrl *Controller, cols, rows int, stop <-chan struct{}) {
	if ctrl == nil {
		return
	}
	t := time.NewTicker(300 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			c, r, ok := consoleSize()
			if !ok || (c == cols && r == rows) {
				continue
			}
			cols, rows = c, r
			_ = ctrl.Resize(cols, rows)
		}
	}
}
