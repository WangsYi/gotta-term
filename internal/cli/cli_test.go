package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"runtime"
	"strings"
	"testing"
	"time"

	"gotta/internal/config"
	"gotta/internal/daemon"
)

func echoExitArgs(msg string, code int) []string {
	if runtime.GOOS == "windows" {
		return []string{"cmd.exe", "/d", "/c", "echo", msg}
	}
	return []string{"sh", "-c", "printf '%s\\n' '" + msg + "'; exit 0"}
}

func TestIsCLICommand(t *testing.T) {
	for _, arg := range []string{"ls", "run", "split", "capture", "wait", "send", "skill", "agent", "--json", "-S"} {
		if !IsCLICommand(arg) {
			t.Fatalf("expected IsCLICommand(%q) = true", arg)
		}
	}
	for _, arg := range []string{"--daemon", `D:\work`, ""} {
		if IsCLICommand(arg) {
			t.Fatalf("expected IsCLICommand(%q) = false", arg)
		}
	}
}

func TestCLIWorkflowAgainstDaemon(t *testing.T) {
	dir := t.TempDir()
	srv, err := daemon.NewServer(daemon.Options{StateDir: dir, Host: "local", Version: config.CurrentVersion()})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	runCLI := func(args ...string) (int, string, string) {
		var out, errBuf bytes.Buffer
		full := append([]string{"--state-dir", dir}, args...)
		code := Run(context.Background(), full, strings.NewReader(""), &out, &errBuf)
		return code, out.String(), errBuf.String()
	}

	// 1. status --json
	code, out, errOut := runCLI("--json", "status")
	if code != 0 {
		t.Fatalf("status failed (%d): %s", code, errOut)
	}
	var st struct {
		Running bool              `json:"running"`
		Server  daemon.ServerInfo `json:"server"`
	}
	if err := json.Unmarshal([]byte(out), &st); err != nil || !st.Running || st.Server.Host != "local" {
		t.Fatalf("status json = %q err=%v", out, err)
	}

	// 2. run --label job1 --keep-open --wait
	cmdArgs := append([]string{"run", "--label", "job1", "--keep-open", "--wait", "--"}, echoExitArgs("CLI_RUN_OK", 0)...)
	code, out, errOut = runCLI(cmdArgs...)
	if code != 0 {
		t.Fatalf("run --wait failed (%d): out=%q err=%q", code, out, errOut)
	}

	// 3. capture job1 --trim --json
	code, out, errOut = runCLI("--json", "capture", "job1", "--trim")
	if code != 0 {
		t.Fatalf("capture failed (%d): %s", code, errOut)
	}
	var capRes daemon.CaptureResult
	if err := json.Unmarshal([]byte(out), &capRes); err != nil || !strings.Contains(capRes.Text, "CLI_RUN_OK") {
		t.Fatalf("capture json = %q err=%v", out, err)
	}

	// 4. ls --json + inspect + rename
	code, out, errOut = runCLI("--json", "ls")
	if code != 0 {
		t.Fatalf("ls failed (%d): %s", code, errOut)
	}
	var panes []daemon.PaneInfo
	if err := json.Unmarshal([]byte(out), &panes); err != nil || len(panes) != 1 || panes[0].Label != "job1" {
		t.Fatalf("ls json = %q err=%v", out, err)
	}

	code, _, errOut = runCLI("rename", "job1", "job1-renamed")
	if code != 0 {
		t.Fatalf("rename failed: %s", errOut)
	}
	code, out, errOut = runCLI("--json", "inspect", "job1-renamed")
	if code != 0 || !strings.Contains(out, `"label": "job1-renamed"`) {
		t.Fatalf("inspect after rename failed (%d): out=%q err=%q", code, out, errOut)
	}

	// 5. split emits ui.action live to event subscribers
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cli, err := daemon.DialStateDir(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	evCh, err := cli.SubscribeEvents(ctx)
	if err != nil {
		t.Fatal(err)
	}
	splitArgs := append([]string{"split", "--split", "below", "--label", "worker", "--pane", panes[0].ID, "--"}, echoExitArgs("SPLIT_OK", 0)...)
	code, _, errOut = runCLI(splitArgs...)
	if code != 0 {
		t.Fatalf("split failed: %s", errOut)
	}
	deadline := time.After(3 * time.Second)
	gotSplitAction := false
	for !gotSplitAction {
		select {
		case ev := <-evCh:
			if ev.Type == "ui.action" && ev.Action != nil && ev.Action.SplitDir == "below" && ev.Action.SourcePaneID == panes[0].ID {
				gotSplitAction = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for split ui.action event")
		}
	}

	// 6. interactive send / send-key / kill
	var stayCmd []string
	if runtime.GOOS == "windows" {
		stayCmd = []string{"cmd.exe", "/d", "/k"}
	} else {
		stayCmd = []string{"cat"}
	}
	code, _, errOut = runCLI(append([]string{"run", "--label", "repl", "--"}, stayCmd...)...)
	if code != 0 {
		t.Fatalf("repl run failed: %s", errOut)
	}
	code, _, errOut = runCLI("send", "repl", "echo PING_SEND", "--enter")
	if code != 0 {
		t.Fatalf("send failed: %s", errOut)
	}
	code, _, errOut = runCLI("send-key", "repl", "Ctrl+C")
	if code != 0 {
		t.Fatalf("send-key failed: %s", errOut)
	}
	code, _, errOut = runCLI("kill", "repl")
	if code != 0 {
		t.Fatalf("kill failed: %s", errOut)
	}

	// 7. skill status + dry-run setup + agent list
	code, out, errOut = runCLI("--json", "skill", "setup", "--dry-run")
	if code != 0 || !strings.Contains(out, `"agent": "claude"`) {
		t.Fatalf("skill setup dry-run failed (%d): out=%q err=%q", code, out, errOut)
	}
	code, out, errOut = runCLI("--json", "agent", "list")
	if code != 0 || !strings.Contains(out, `"id": "codex"`) {
		t.Fatalf("agent list failed (%d): out=%q err=%q", code, out, errOut)
	}
}
