package herdr

import (
	"fmt"
	"strings"
)

// The mutating side of the client: everything a full client does to a
// server rather than to its own view of one. All of it goes through
// the CLI wrappers, so the wire contract stays herdr's business —
// whatever the socket API renames, the command line keeps working.

// CreateWorkspace opens a workspace on the server and returns its id.
func (c *Client) CreateWorkspace(label, cwd string) (string, error) {
	args := []string{"workspace", "create"}
	if cwd != "" {
		args = append(args, "--cwd", cwd)
	}
	if label != "" {
		args = append(args, "--label", label)
	}
	return c.idOf(args, "workspace_id", "workspace")
}

// CreateTab opens a tab in wsID ("" = the server's active workspace).
func (c *Client) CreateTab(wsID, label string) (string, error) {
	args := []string{"tab", "create"}
	if wsID != "" {
		args = append(args, "--workspace", wsID)
	}
	if label != "" {
		args = append(args, "--label", label)
	}
	return c.idOf(args, "tab_id", "tab")
}

// SplitPane splits paneID in direction "right" or "down" and returns
// the new pane's id. Focus stays where it was: this client is the one
// showing the user where they are, and stealing it would move the
// server's focus away from the pane the user clicked.
func (c *Client) SplitPane(paneID, direction string) (string, error) {
	if direction != "down" {
		direction = "right"
	}
	args := []string{"pane", "split"}
	if paneID != "" {
		args = append(args, paneID)
	}
	args = append(args, "--direction", direction, "--no-focus")
	return c.idOf(args, "pane_id", "pane")
}

// ClosePane, CloseTab and CloseWorkspace tear server state down. The
// client refreshes afterwards: closing a workspace's last tab closes
// the workspace too, which is the server's rule to state, not ours.
func (c *Client) ClosePane(paneID string) error {
	return c.must("pane", "close", paneID)
}

func (c *Client) CloseTab(tabID string) error { return c.must("tab", "close", tabID) }

func (c *Client) CloseWorkspace(wsID string) error {
	return c.must("workspace", "close", wsID)
}

// FocusWorkspace / FocusTab move the server's own focus, which is what
// marks an agent's finished work as seen on the host and in herdr's UI.
func (c *Client) FocusWorkspace(wsID string) error { return c.must("workspace", "focus", wsID) }

func (c *Client) FocusTab(tabID string) error { return c.must("tab", "focus", tabID) }

// FocusPane moves the server's focus off paneID by direction — the
// client's own focus is local, this mirrors it for everyone else.
func (c *Client) FocusPane(paneID, direction string) error {
	if direction == "" {
		return nil
	}
	return c.must("pane", "focus", "--direction", direction, "--pane", paneID)
}

// SendText types into a pane through the server, for prompts the
// client composes itself rather than for the user's own keystrokes.
func (c *Client) SendText(paneID, text string) error {
	return c.must("pane", "send-text", paneID, text)
}

// RenameWorkspace and RenameTab label server state; an empty label
// clears it.
func (c *Client) RenameWorkspace(wsID, label string) error {
	return c.must("workspace", "rename", wsID, label)
}

func (c *Client) RenameTab(tabID, label string) error {
	return c.must("tab", "rename", tabID, label)
}

// must runs a command and turns a non-zero exit into an error carrying
// the server's own message, which is diagnostic gold (permission
// denied, workspace_group_close_required, agent_blocked, …).
func (c *Client) must(args ...string) error {
	out, err := c.Exec(args...)
	if err != nil {
		msg := strings.TrimSpace(firstLine(out))
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("herdr %s: %s", args[0], msg)
	}
	return nil
}

// idOf runs a creating command and digs the new id out of its JSON
// answer. Both key names are tried: the CLI answers with
// {"result":{"type":"…","workspace":{…}}} for one command and
// {"result":{…_id…}} for another, and neither is worth a version gate.
func (c *Client) idOf(args []string, keys ...string) (string, error) {
	out, err := c.Exec(args...)
	if err != nil {
		return "", fmt.Errorf("herdr %s: %s", args[0], strings.TrimSpace(firstLine(out)))
	}
	if id := scanID(out, keys...); id != "" {
		return id, nil
	}
	return "", nil // created; the next snapshot says where it landed
}

// scanID finds `"key":"value"` in a JSON blob without a schema for it.
func scanID(s string, keys ...string) string {
	for _, k := range keys {
		needle := `"` + k + `":"`
		if i := strings.Index(s, needle); i >= 0 {
			rest := s[i+len(needle):]
			if j := strings.IndexByte(rest, '"'); j > 0 {
				return rest[:j]
			}
		}
	}
	return ""
}
