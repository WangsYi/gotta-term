package workspace

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"gotta/internal/agentproto"
	"gotta/internal/daemon"
)

func TestTopProjectsTitleMatchesBottomAgentsPanel(t *testing.T) {
	testStore(t)
	w := realWS(t)
	defer w.CloseSources()

	projDir := filepath.Join(t.TempDir(), "demo-proj")
	_ = os.MkdirAll(projDir, 0o755)

	// 1. Open AgentSessionPane with generic tab rename ("Pi") and real session title.
	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:   "pi",
		AgentName: "Pi",
		TargetID:  "local",
		Cwd:       projDir,
		SessionID: "sess-1",
		Title:     "Fix auth token refresh",
		State:     agentproto.StateIdle,
		StartedAt: time.Now().Add(-5 * time.Minute),
	})
	ap := NewAgentSessionPane(w, sess, LaunchAgentRequest{
		AgentID:  "pi",
		TargetID: "local",
		Cwd:      projDir,
		Label:    "Pi",
	})
	w.Tabs = nil
	w.Active = -1
	w.pushTabIn(ap, "Pi", w.curSpaceKey())

	// 2. Detached background daemon agent with stale Label vs real Title.
	// 3. Detached background daemon pane reporting Status.State + Status.Msg.
	dm := w.daemonMgrFor()
	dm.hosts = []string{"local"}
	dm.snaps = map[string]daemonHostSnap{
		"local": {
			Connected: true,
			Agents: []daemon.AgentInfo{
				{
					ID:        "bg-ag-1",
					AgentID:   "codex",
					AgentName: "Codex CLI",
					Label:     "old-label",
					Title:     "Refactor YAML parser",
					TargetID:  "local",
					Cwd:       projDir,
					State:     agentproto.StateIdle,
				},
			},
			Panes: []daemon.PaneInfo{
				{
					ID:    "bg-pane-1",
					Label: "mcode",
					Title: "mcode",
					Cwd:   projDir,
					Status: daemon.ProgramStatus{
						App:   "minimax",
						State: "working",
						Msg:   "Running unit tests",
					},
				},
			},
		},
	}

	bottom := w.allAgentEntries("")
	bottomByKey := map[string]string{}
	for _, r := range bottom {
		title := navAgentRowTitle(r)
		switch {
		case r.node != nil:
			bottomByKey["open"] = title
		case r.daemonAgentID == "bg-ag-1":
			bottomByKey["bg-agent"] = title
		case r.daemonPaneID == "bg-pane-1":
			bottomByKey["bg-pane"] = title
		}
	}

	if got := w.Tabs[0].Title(); got != "Fix auth token refresh" {
		t.Fatalf("tab title = %q, want %q", got, "Fix auth token refresh")
	}

	_, projects := w.sidebarProjects("")
	if len(projects) != 1 {
		t.Fatalf("expected 1 project, got %d: %+v", len(projects), projects)
	}
	p := projects[0]
	if len(p.sessions) != 1 {
		t.Fatalf("expected 1 open session, got %d", len(p.sessions))
	}
	if p.sessions[0].title != bottomByKey["open"] || p.sessions[0].title != "Fix auth token refresh" {
		t.Fatalf("open session title mismatch: top=%q bottom=%q", p.sessions[0].title, bottomByKey["open"])
	}

	topBG := map[string]string{}
	for _, b := range p.background {
		if b.daemonAgent != nil {
			topBG["bg-agent"] = b.title
		}
		if b.daemonPane != nil {
			topBG["bg-pane"] = b.title
		}
	}
	if topBG["bg-agent"] != bottomByKey["bg-agent"] || topBG["bg-agent"] != "Refactor YAML parser" {
		t.Fatalf("bg agent title mismatch: top=%q bottom=%q", topBG["bg-agent"], bottomByKey["bg-agent"])
	}
	if topBG["bg-pane"] != bottomByKey["bg-pane"] || topBG["bg-pane"] != "Running unit tests" {
		t.Fatalf("bg pane title mismatch: top=%q bottom=%q", topBG["bg-pane"], bottomByKey["bg-pane"])
	}
}

func TestCodexSessionTitleMatchesTabAcrossStatesAndRenames(t *testing.T) {
	testStore(t)
	w := realWS(t)
	defer w.CloseSources()

	projDir := filepath.Join(t.TempDir(), "codex-proj")
	_ = os.MkdirAll(projDir, 0o755)

	assertParity := func(label, wantTitle, wantLiveMsg string, checkLive bool) {
		t.Helper()
		tabTitle := w.Tabs[0].Title()
		_, projects := w.sidebarProjects("")
		if len(projects) != 1 || len(projects[0].sessions) != 1 {
			t.Fatalf("%s: unexpected sidebar projects: %+v", label, projects)
		}
		topTitle := projects[0].sessions[0].title
		bottom := w.allAgentEntries("")
		var bottomRow *navAgentEntry
		for i := range bottom {
			if bottom[i].node != nil {
				bottomRow = &bottom[i]
				break
			}
		}
		if bottomRow == nil {
			t.Fatalf("%s: missing bottom agent row: %+v", label, bottom)
		}
		bottomTitle := navAgentRowTitle(*bottomRow)
		if tabTitle != wantTitle || topTitle != wantTitle || bottomTitle != wantTitle {
			t.Fatalf("%s: title mismatch want=%q tab=%q top=%q bottom=%q", label, wantTitle, tabTitle, topTitle, bottomTitle)
		}
		if checkLive && bottomRow.msg != wantLiveMsg {
			t.Fatalf("%s: bottom live msg = %q, want %q", label, bottomRow.msg, wantLiveMsg)
		}
	}

	mountCodex := func(snap agentproto.Snapshot, rename string, named bool) *Tab {
		snap.AgentID = "codex"
		snap.AgentName = "Codex CLI"
		snap.TargetID = "local"
		snap.Cwd = projDir
		sess := agentproto.NewDemoSession(snap)
		ap := NewAgentSessionPane(w, sess, LaunchAgentRequest{
			AgentID:  "codex",
			TargetID: "local",
			Cwd:      projDir,
			Label:    rename,
		})
		w.Tabs = nil
		w.Active = -1
		tb := w.pushTabIn(ap, rename, w.curSpaceKey())
		tb.named = named
		return tb
	}

	// 1a. Working with internal __thinking__ activity.
	mountCodex(agentproto.Snapshot{
		SessionID: "cx-1",
		Title:     "Fix login timeout",
		State:     agentproto.StateWorking,
		Activity:  "__thinking__",
	}, "Codex", false)
	assertParity("working-thinking", "Fix login timeout", formatLiveActivity("__thinking__", agentproto.StateWorking), true)

	// 1b. Working with tool activity.
	mountCodex(agentproto.Snapshot{
		SessionID: "cx-2",
		Title:     "Fix login timeout",
		State:     agentproto.StateWorking,
		Activity:  "shell",
	}, "", false)
	assertParity("working-tool", "Fix login timeout", "shell", true)

	// 2a. Blocked with unresolved PendingApproval.
	mountCodex(agentproto.Snapshot{
		SessionID: "cx-3",
		Title:     "Fix login timeout",
		State:     agentproto.StateBlocked,
		PendingApproval: &agentproto.Entry{
			ID:       "ap-1",
			Kind:     agentproto.EntryApproval,
			ToolName: "shell",
			Text:     "Approve rm -rf?",
		},
	}, "", false)
	assertParity("blocked", "Fix login timeout", "Approve rm -rf?", true)

	// 2b. Error state.
	mountCodex(agentproto.Snapshot{
		SessionID: "cx-4",
		Title:     "Fix login timeout",
		State:     agentproto.StateError,
		Err:       "rate limit",
	}, "", false)
	assertParity("error", "Fix login timeout", "rate limit", true)

	// 3. Explicit user tab rename wins everywhere.
	tb := mountCodex(agentproto.Snapshot{
		SessionID: "cx-5",
		Title:     "Fix login timeout",
		State:     agentproto.StateWorking,
		Activity:  "shell",
	}, "", false)
	tb.editBuf = "Payment Refactor"
	tb.editOrig = ""
	w.commitTabName(tb)
	assertParity("user-rename", "Payment Refactor", "shell", true)

	// 4. Slash inside conversation title is not path-shortened.
	mountCodex(agentproto.Snapshot{
		SessionID: "cx-6",
		Title:     "fix/auth-bug",
		State:     agentproto.StateIdle,
	}, "", false)
	assertParity("slash-title", "fix/auth-bug", "", false)

	// 5. Background daemon agent with empty Title and internal __thinking__ activity.
	dm := w.daemonMgrFor()
	dm.hosts = []string{"local"}
	dm.snaps = map[string]daemonHostSnap{
		"local": {
			Connected: true,
			Agents: []daemon.AgentInfo{
				{
					ID:        "bg-mm-1",
					AgentID:   "minimax",
					AgentName: "MiniMax Code",
					TargetID:  "local",
					Cwd:       projDir,
					State:     agentproto.StateWorking,
					Activity:  "__thinking__",
				},
			},
		},
	}
	bottom := w.allAgentEntries("")
	var bgBottom string
	for _, r := range bottom {
		if r.daemonAgentID == "bg-mm-1" {
			bgBottom = navAgentRowTitle(r)
		}
	}
	_, projects := w.sidebarProjects("")
	var bgTop string
	for _, p := range projects {
		for _, bg := range p.background {
			if bg.daemonAgent != nil && bg.daemonAgent.ID == "bg-mm-1" {
				bgTop = bg.title
			}
		}
	}
	if bgTop != "MiniMax Code" || bgBottom != "MiniMax Code" {
		t.Fatalf("background agent title want %q, top=%q bottom=%q", "MiniMax Code", bgTop, bgBottom)
	}
}
