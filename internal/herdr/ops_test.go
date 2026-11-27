package herdr

import (
	"errors"
	"strings"
	"testing"
)

// Every action the client offers has to reach the server as a command
// line it documents, and every id has to survive the shell.
func TestOpsRunTheDocumentedCommands(t *testing.T) {
	old := execSSH
	t.Cleanup(func() { execSSH = old })

	c := &Client{Host: "ubuntu-vm", Session: "lab", Bin: "/home/dev/.local/bin/herdr"}
	var ran []string
	reply := `{"result":{"type":"workspace_info","workspace":{"workspace_id":"w9"},"pane":{"pane_id":"w9:p7"}}}`
	execSSH = func(host, cmd string) (string, error) {
		ran = append(ran, cmd)
		if strings.Contains(cmd, "create") || strings.Contains(cmd, "split") {
			return reply, nil
		}
		return "{}", nil
	}

	if _, err := c.CreateWorkspace("api", "/repo"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.CreateTab("w1", "logs"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SplitPane("w1:p1", "down"); err != nil {
		t.Fatal(err)
	}
	if err := c.ClosePane("w1:p1"); err != nil {
		t.Fatal(err)
	}
	if err := c.CloseTab("w1:t2"); err != nil {
		t.Fatal(err)
	}
	if err := c.CloseWorkspace("w2"); err != nil {
		t.Fatal(err)
	}
	if err := c.FocusWorkspace("w1"); err != nil {
		t.Fatal(err)
	}
	if err := c.FocusTab("w1:t1"); err != nil {
		t.Fatal(err)
	}
	if err := c.RenameWorkspace("w1", "front"); err != nil {
		t.Fatal(err)
	}
	if err := c.RenameTab("w1:t1", "api"); err != nil {
		t.Fatal(err)
	}
	if err := c.SendText("w1:p1", "make test"); err != nil {
		t.Fatal(err)
	}
	if err := c.FocusPane("w1:p1", "right"); err != nil {
		t.Fatal(err)
	}

	want := []string{
		`workspace create --cwd /repo --label api`,
		`tab create --workspace w1 --label logs`,
		`pane split w1:p1 --direction down --no-focus`,
		`pane close w1:p1`,
		`tab close w1:t2`,
		`workspace close w2`,
		`workspace focus w1`,
		`tab focus w1:t1`,
		`workspace rename w1 front`,
		`tab rename w1:t1 api`,
		`pane send-text w1:p1 make test`,
		`pane focus --direction right --pane w1:p1`,
	}
	if len(ran) != len(want) {
		t.Fatalf("%d commands, want %d: %v", len(ran), len(want), ran)
	}
	for i := range want {
		// The binary and the session selector come first; the rest has
		// to match what the CLI documents.
		if !strings.HasPrefix(ran[i], `'/home/dev/.local/bin/herdr' --session 'lab' `) {
			t.Fatalf("command %d does not address the session: %q", i, ran[i])
		}
		body := strings.ReplaceAll(ran[i], `'`, "")
		body = strings.TrimPrefix(body, "/home/dev/.local/bin/herdr --session lab ")
		if body != want[i] {
			t.Fatalf("command %d = %q, want %q", i, body, want[i])
		}
	}
}

// A server refusal is worth its own words: the CLI's message says why
// (confirmation_required, agent_blocked, …) and a generic error would
// throw that away.
func TestOpsSurfaceServerRefusals(t *testing.T) {
	old := execSSH
	t.Cleanup(func() { execSSH = old })
	execSSH = func(host, cmd string) (string, error) {
		return `{"error":{"code":"workspace_group_close_required","message":"close the group first"}}` + "\n", errors.New("exit status 1")
	}
	c := &Client{Host: "ubuntu-vm"}
	err := c.CloseWorkspace("w1")
	if err == nil {
		t.Fatal("a refusal read as success")
	}
	if !strings.Contains(err.Error(), "workspace_group_close_required") {
		t.Fatalf("error = %v", err)
	}
}

// Creating without a readable id is still a success: the next snapshot
// knows where the new thing landed.
func TestOpsTolerateUnreadableIds(t *testing.T) {
	old := execSSH
	t.Cleanup(func() { execSSH = old })
	execSSH = func(host, cmd string) (string, error) { return "created", nil }
	c := &Client{Host: "ubuntu-vm"}
	id, err := c.CreateWorkspace("", "")
	if err != nil || id != "" {
		t.Fatalf("id=%q err=%v", id, err)
	}
}

func TestScanID(t *testing.T) {
	got := scanID(`{"result":{"tab_id":"w1:t3","pane_id":"w1:p9"}}`, "tab_id")
	if got != "w1:t3" {
		t.Fatalf("scanID = %q", got)
	}
	if scanID(`{"result":{}}`, "tab_id") != "" {
		t.Fatal("scanID invented an id")
	}
}
