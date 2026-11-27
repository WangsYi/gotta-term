package herdr

import (
	"errors"
	"strings"
)

// Client is one herdr server reached over ssh: where it lives, what
// its binary is called there, and which named session to talk to.
type Client struct {
	Host    string
	Session string // "" is the server's default session
	Bin     string // absolute path on the remote, from ResolveBin

	// ExecFunc replaces the ssh transport for this client — a test
	// drives the commands a click should produce without a host.
	ExecFunc func(host, remote string) (string, error)
}

// Connect resolves the server's binary and hands back a client. The
// probe is the expensive part (one ssh round trip), so a caller keeps
// the client for as long as it stays connected.
func Connect(host, session string) (*Client, error) {
	if host == "" {
		return nil, errors.New("herdr: no host")
	}
	bin, _, err := ResolveBin(host)
	if err != nil {
		return nil, err
	}
	return &Client{Host: host, Session: session, Bin: bin}, nil
}

// Snapshot reads the server's whole shape: workspaces, tabs, panes,
// layouts and agents.
func (c *Client) Snapshot() (*Snapshot, error) {
	out, err := c.Exec("api", "snapshot")
	if err != nil {
		return nil, err
	}
	return ParseSnapshot([]byte(out))
}

// execSSH runs one command on the host; a test replaces it, having no
// host to talk to.
var execSSH = runSSH

// Exec runs one herdr command on the server and returns its output.
func (c *Client) Exec(args ...string) (string, error) {
	if c.ExecFunc != nil {
		return c.ExecFunc(c.Host, c.command(args...))
	}
	return execSSH(c.Host, c.command(args...))
}

// command builds the remote command line: the binary, the session
// selector, then the subcommand. Ids are opaque, but they still cross
// a shell, so every argument is quoted.
func (c *Client) command(args ...string) string {
	parts := []string{quote(c.bin())}
	if c.Session != "" {
		parts = append(parts, "--session", quote(c.Session))
	}
	for _, a := range args {
		parts = append(parts, quote(a))
	}
	return strings.Join(parts, " ")
}

func (c *Client) bin() string {
	if c.Bin == "" {
		return "herdr"
	}
	return c.Bin
}

// BridgeCmd is the command a herdr pane's bridge process runs, in the
// same shape `gotta --herdr-bridge` builds for itself.
func (c *Client) BridgeCmd(paneID string, cols, rows int, takeover bool) string {
	return BridgeArgs{
		Host:     c.Host,
		Session:  c.Session,
		Pane:     paneID,
		Takeover: takeover,
		Cols:     cols,
		Rows:     rows,
		Bin:      c.bin(),
	}.remoteCmd()
}
