package herdr

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// streamSSH opens a long-running command on the server; a test replaces
// it with a pipe, having no host to talk to.
var streamSSH = func(ctx context.Context, host, remote string) (io.ReadCloser, error) {
	cmd := exec.CommandContext(ctx, sshBinary(),
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=8",
		"-o", "ServerAliveInterval=15",
		host, remote)
	hideWindow(cmd)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = io.Discard // a broken loop is retried, not printed
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &cmdReader{ReadCloser: out, cmd: cmd}, nil
}

// cmdReader reaps the ssh process once its pipe closes, so a server
// that went away does not leave a zombie per reconnect.
type cmdReader struct {
	io.ReadCloser
	cmd *exec.Cmd
}

func (c *cmdReader) Close() error {
	err := c.ReadCloser.Close()
	_ = c.cmd.Process.Kill()
	_ = c.cmd.Wait()
	return err
}

// Watch streams the server's shape. One ssh runs a snapshot loop on
// the far side, so a change arrives as a line on an open connection
// instead of a round trip of its own: herdr has no subscription this
// client can read through the CLI, and a fresh ssh per poll would cost
// more than the snapshots.
//
// It returns when ctx ends or the connection drops; the caller decides
// whether to reconnect.
func (c *Client) Watch(ctx context.Context, every time.Duration, fn func(*Snapshot)) error {
	if every < time.Second {
		every = time.Second
	}
	secs := strconv.Itoa(int(every / time.Second))
	// tr strips the CLI's pretty-printing so one snapshot is one line;
	// a failed poll prints nothing and the loop simply tries again.
	loop := "while :; do " + c.command("api", "snapshot") + " 2>/dev/null | tr -d '\\n'; echo; sleep " + secs + "; done"
	rc, err := streamSSH(ctx, c.Host, loop)
	if err != nil {
		return err
	}
	defer rc.Close()

	lr := newLineReader(rc)
	for {
		line, err := lr.next()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if len(strings.TrimSpace(string(line))) == 0 {
			continue
		}
		snap, perr := ParseSnapshot(line)
		if perr != nil {
			continue // a truncated or empty poll is not a reason to stop
		}
		fn(snap)
	}
}
