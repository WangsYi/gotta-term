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
		fallback := ""
		if r.tab != nil {
			fallback = r.tab.Title()
		}
		title := navAgentTitle(r.msg, fallback, r.name)
		switch {
		case r.node != nil:
			bottomByKey["open"] = title
		case r.daemonAgentID == "bg-ag-1":
			bottomByKey["bg-agent"] = title
		case r.daemonPaneID == "bg-pane-1":
			bottomByKey["bg-pane"] = title
		}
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
