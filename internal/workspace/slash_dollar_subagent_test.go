package workspace

import (
	"bufio"
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
	"gotta/internal/i18n"
	"gotta/internal/settings"
)

func TestSlashPopupScrollableAll25AgyCommands(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()
	names := []string{
		"goal", "compact", "schedule", "browser", "plan", "grill-me",
		"teamwork", "learn", "boost", "swarm", "usage",
		"agy-customizations", "antigravity-guide", "cloudbase", "ego-browser",
		"gdrive", "gemini-api-cli", "gemini-api-dev", "gemini-live-api-dev",
		"gemini-omni-flash-api", "genie-4-live-world", "mygo-maintenance",
		"opengame", "run-workflow", "zspace-nas-agent-toolkit",
	}
	var cmds []agentproto.SlashCommand
	for _, n := range names {
		cmds = append(cmds, agentproto.SlashCommand{Name: n, Description: "desc " + n, Kind: "agent"})
	}
	snap := agentproto.Snapshot{
		AgentID:           "agy",
		AgentName:         "Antigravity",
		Protocol:          "acp",
		State:             agentproto.StateIdle,
		AvailableCommands: cmds,
	}
	sess := agentproto.NewDemoSession(snap)
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{AgentID: "agy", TargetID: "local", Cwd: "."})

	hits := pane.slashHits(snap, "")
	if len(hits) < 25 {
		t.Fatalf("expected all 25 agy commands (no 7-item cap), got %d", len(hits))
	}
	seen := map[string]bool{}
	for _, h := range hits {
		seen[h.Name] = true
	}
	for _, want := range []string{"swarm", "teamwork", "boost", "goal", "grill-me", "usage"} {
		if !seen[want] {
			t.Fatalf("missing expected agy command /%s", want)
		}
	}

	// Arg commands should prefill composer rather than sending empty
	pane.executeSlashCommand("swarm")
	if pane.Prompt != "/swarm " {
		t.Fatalf("expected '/swarm ' prefill, got %q", pane.Prompt)
	}
	pane.executeSlashCommand("teamwork")
	if pane.Prompt != "/teamwork " {
		t.Fatalf("expected '/teamwork ' prefill, got %q", pane.Prompt)
	}

	// Render the scrollable popup via ui.Tester
	pane.Prompt = "/"
	tt := ui.NewTester(func(c *ui.Context) {
		u := c.Theme()
		ui.Column(c).Fill().Children(func() {
			pane.renderComposer(c, u, snap, u.Accent)
		})
	}, 1200, 800)
	tt.Frame()
	tt.Frame()
	if !tt.HasText("/compact") && !tt.HasText("/swarm") {
		t.Fatalf("expected slash popup rows to render in ui.Tester")
	}
	// Filter to /swarm to confirm it renders directly too
	pane.Prompt = "/swarm"
	tt.Frame()
	if !tt.HasText("/swarm") {
		t.Fatalf("expected /swarm row when filtered")
	}
}

func TestDollarMentionAutocompleteAndReplacement(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()
	snap := agentproto.Snapshot{
		AgentID:   "codex",
		AgentName: "Codex",
		Protocol:  "codex-rpc",
		State:     agentproto.StateIdle,
		Capabilities: agentproto.Capabilities{
			Skills: true, Plugins: true, SideQuestion: true, Review: true, Goal: true, Revert: true, ShellCmd: true, Fork: true,
		},
		AvailableMentions: []agentproto.SlashCommand{
			{Name: "mygo-maintenance", Description: "Maintain MyGo UI", Kind: "skill", Prefix: "$", Path: "/skills/mygo/SKILL.md"},
			{Name: "linear", Description: "Linear issues", Kind: "plugin", Prefix: "$", Path: "plugin://linear"},
			{Name: "github", Description: "GitHub app", Kind: "app", Prefix: "$", Path: "app://github"},
		},
	}
	sess := agentproto.NewDemoSession(snap)
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{AgentID: "codex", TargetID: "local", Cwd: "."})

	if _, _, ok := dollarTokenAtEnd("/btw hello"); ok {
		t.Fatalf("leading slash command with no $ should not trigger mention popup")
	}
	if _, _, ok := dollarTokenAtEnd("/sk$foo"); ok {
		t.Fatalf("slash token without space should not trigger mention popup")
	}
	start, q, ok := dollarTokenAtEnd("please use $mygo")
	if !ok || q != "mygo" || start != len("please use ") {
		t.Fatalf("unexpected dollarTokenAtEnd: start=%d q=%q ok=%v", start, q, ok)
	}
	pane.Prompt = "please use $mygo"
	hits := pane.mentionHits(snap, q)
	if len(hits) != 1 || hits[0].Name != "mygo-maintenance" {
		t.Fatalf("expected mygo-maintenance hit, got %+v", hits)
	}
	pane.applyMention(start, hits[0].Name)
	if pane.Prompt != "please use $mygo-maintenance " {
		t.Fatalf("expected trailing replacement only, got %q", pane.Prompt)
	}

	pane.Prompt = "run $"
	tt := ui.NewTester(func(c *ui.Context) {
		u := c.Theme()
		ui.Column(c).Fill().Children(func() {
			pane.renderComposer(c, u, snap, u.Accent)
		})
	}, 1200, 800)
	tt.Frame()
	tt.Frame()
	for _, want := range []string{"$mygo-maintenance", "$linear", "$github"} {
		if !tt.HasText(want) {
			t.Fatalf("expected %s in mention popup", want)
		}
	}
}

func TestSubagentBTWReviewHookAndGoalCardsRender(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()
	snap := agentproto.Snapshot{
		AgentID:   "codex",
		AgentName: "Codex",
		Protocol:  "codex-rpc",
		State:     agentproto.StateIdle,
		Goal:      "Finish all slash & skill commands",
		Entries: []agentproto.Entry{
			{
				ID:   "e-sub",
				Kind: agentproto.EntryActivity,
				Activity: &agentproto.ActivityCard{
					ID:        "sub-1",
					Kind:      "subagent",
					Title:     "Audit driver_codex.go",
					Role:      "spawnAgent",
					Model:     "glm-5.3-flash",
					Effort:    "high",
					Prompt:    "Verify RPC schema coverage",
					Output:    "Found 2 edge cases and fixed both.",
					Status:    "done",
					ThreadIDs: []string{"thr-abcdef123456"},
					Steps: []agentproto.WidgetStep{
						{Title: "Inspect ClientRequest.json", Status: "done"},
						{Title: "Run unit tests", Status: "done"},
					},
				},
			},
			{
				ID:   "e-btw",
				Kind: agentproto.EntryActivity,
				Activity: &agentproto.ActivityCard{
					ID:     "btw-1",
					Kind:   "btw",
					Title:  "BTW",
					Prompt: "Is thread/compact/start experimental?",
					Output: "Yes, enabled via experimentalApi: true.",
					Status: "done",
				},
			},
			{
				ID:   "e-rev",
				Kind: agentproto.EntryActivity,
				Activity: &agentproto.ActivityCard{
					ID:     "rev-1",
					Kind:   "review",
					Title:  "Reviewing branch main",
					Status: "running",
				},
			},
			{
				ID:   "e-hk",
				Kind: agentproto.EntryActivity,
				Activity: &agentproto.ActivityCard{
					ID:     "hk-1",
					Kind:   "hook",
					Title:  "PreToolUse · repo",
					Status: "done",
					Detail: "12ms · passed",
				},
			},
		},
	}
	sess := agentproto.NewDemoSession(snap)
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{AgentID: "codex", TargetID: "local", Cwd: "."})

	tt := ui.NewTester(func(c *ui.Context) {
		u := c.Theme()
		ui.Column(c).Fill().Children(func() {
			for _, ent := range snap.Entries {
				pane.renderEntry(c, u, ent, u.Accent)
			}
			pane.renderComposer(c, u, snap, u.Accent)
		})
	}, 1200, 900)
	tt.Frame()
	tt.Frame()
	for _, want := range []string{
		"Audit driver_codex.go",
		"spawnAgent",
		"glm-5.3-flash · high",
		"2/2",
		"Is thread/compact/start experimental?",
		"Reviewing branch main",
		"PreToolUse · repo",
		"Finish all slash & skill commands",
	} {
		if !tt.HasText(want) {
			t.Fatalf("expected compact inline text %q not found: %v", want, tt.Texts())
		}
	}
	// Full subagent/BTW transcripts must NOT bloat the main inline timeline.
	if tt.HasText("Verify RPC schema coverage") || tt.HasText("Yes, enabled via experimentalApi: true.") {
		t.Fatalf("subagent/BTW details should live in detached pane, not embedded inline: %v", tt.Texts())
	}
	// Open detached SideThreadPane for the subagent -> full prompt, steps & output render.
	ts := sess.OpenSubagentView(*snap.Entries[0].Activity, "thr-abcdef123456")
	w.OpenSideThreadPane(pane, ts.ID, true)
	tt2 := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt2.Frame()
	for _, want := range []string{
		"Verify RPC schema coverage",
		"Inspect ClientRequest.json",
		"Found 2 edge cases and fixed both.",
	} {
		if !tt2.HasText(want) {
			t.Fatalf("detached SideThreadPane missing %q: %v", want, tt2.Texts())
		}
	}
	// Open detached SideThreadPane for the BTW activity card -> prompt & answer render.
	btw := sess.OpenBTWView(*snap.Entries[1].Activity)
	w.OpenSideThreadPane(pane, btw.ID, true)
	tt2.Frame()
	if !tt2.HasText("Yes, enabled via experimentalApi: true.") {
		t.Fatalf("detached BTW SideThreadPane missing answer: %v", tt2.Texts())
	}
	// Open Multi-Subagent Board -> shows subagent card cleanly.
	w.OpenSubagentsBoardPane(pane, false)
	tt2.Frame()
	if !tt2.HasText(i18n.T("gotta.activity.board_title")) || !tt2.HasText("Audit driver_codex.go") {
		t.Fatalf("SubagentsBoardPane missing content: %v", tt2.Texts())
	}
}

func TestMultiBTWSwitcherAndPopout(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()
	snap := agentproto.Snapshot{
		AgentID:   "codex",
		AgentName: "Codex",
		Protocol:  "codex-rpc",
		Capabilities: agentproto.Capabilities{
			SideChat:     true,
			SideQuestion: true,
		},
	}
	sess := agentproto.NewDemoSession(snap)
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{AgentID: "codex", TargetID: "local", Cwd: "."})
	w.pushTabIn(pane, "Codex", w.curSpaceKey())

	b1 := sess.OpenBTWView(agentproto.ActivityCard{
		ID: "btw-m1", Kind: "btw", Title: "First BTW", Prompt: "Q1", Output: "A1", Status: "done", ThreadIDs: []string{"thr-1"},
	})
	b2 := sess.OpenBTWView(agentproto.ActivityCard{
		ID: "btw-m2", Kind: "btw", Title: "Second BTW", Prompt: "Q2", Output: "A2", Status: "done", ThreadIDs: []string{"thr-2"},
	})
	if sess.BTWCount() != 2 {
		t.Fatalf("expected BTWCount=2, got %d", sess.BTWCount())
	}

	// Opening b1 then b2 reuses the single BTW SideThreadPane and switches active key.
	w.OpenSideThreadPane(pane, b1.ID, true)
	w.OpenSideThreadPane(pane, b2.ID, true)
	tb := w.ActiveTab()
	btwPanes := 0
	var sp *SideThreadPane
	for _, n := range tb.Leaves() {
		if p, ok := n.Leaf.(*SideThreadPane); ok {
			btwPanes++
			sp = p
		}
	}
	if btwPanes != 1 || sp == nil || sp.ThreadKey != b2.ID {
		t.Fatalf("expected 1 reused BTW pane on b2, got %d active=%v", btwPanes, sp)
	}
	*sp.draftPtr(b2.ID) = "draft-for-b2"
	*sp.draftPtr(b1.ID) = "draft-for-b1"
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()
	if !tt.HasText("First BTW") || !tt.HasText("Second BTW") || !tt.HasText("A2") {
		t.Fatalf("expected both BTW chips and active answer A2: %v", tt.Texts())
	}
	if *sp.draftPtr(b1.ID) != "draft-for-b1" || *sp.draftPtr(b2.ID) != "draft-for-b2" {
		t.Fatalf("expected independent drafts preserved")
	}

	// Pop-out opens a 2nd independent BTW pane side-by-side simultaneously.
	w.OpenSideThreadPaneSplit(pane, b1.ID)
	tt.Frame()
	btwPanes = 0
	for _, n := range tb.Leaves() {
		if _, ok := n.Leaf.(*SideThreadPane); ok {
			btwPanes++
		}
	}
	if btwPanes != 2 {
		t.Fatalf("expected 2 side-by-side BTW panes after pop-out, got %d", btwPanes)
	}
	if !tt.HasText("A1") || !tt.HasText("A2") {
		t.Fatalf("expected both A1 and A2 visible simultaneously: %v", tt.Texts())
	}

	// Closing one BTW pane removes its thread cleanly while keeping the other thread intact.
	sp.Close()
	if sess.BTWCount() != 1 {
		t.Fatalf("expected BTWCount=1 after closing b2 pane, got %d", sess.BTWCount())
	}
	if _, ok := sess.SideThread(b1.ID); !ok {
		t.Fatalf("expected b1 to remain open in the popped-out pane")
	}
}

func TestChatWidthLevelsAndFullPane(t *testing.T) {
	testStore(t)
	want := []struct {
		id    string
		maxW  float32
		label string
	}{
		{"narrow", 680, "680"},
		{"normal", 780, "780"},
		{"wide", 960, "960"},
		{"wider", 1200, "1200"},
		{"full", 0, "100%"},
	}
	cur := "narrow"
	for _, tc := range want {
		if cur != tc.id {
			t.Fatalf("cycle got %q, want %q", cur, tc.id)
		}
		settings.Current().Set(func(v *settings.Values) { v.ChatWidth = tc.id })
		if got := chatMaxWidth(); got != tc.maxW {
			t.Fatalf("chatMaxWidth(%q) = %v, want %v", tc.id, got, tc.maxW)
		}
		if lbl, id := chatWidthLabel(); lbl != tc.label || id != tc.id {
			t.Fatalf("chatWidthLabel(%q) = (%q,%q), want (%q,%q)", tc.id, lbl, id, tc.label, tc.id)
		}
		cur = nextChatWidth(cur)
	}
	if cur != "narrow" {
		t.Fatalf("expected full to wrap back to narrow, got %q", cur)
	}
}

func TestSubagentsBoardViewModesAndAutoRefresh(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	origPoll := subagentPollInterval
	subagentPollInterval = 40 * time.Millisecond
	defer func() { subagentPollInterval = origPoll }()

	pp := agentproto.NewPipePair()
	var reads atomic.Int32
	go func() {
		br := bufio.NewReaderSize(pp.ServerReader, 64*1024)
		var wmu sync.Mutex
		send := func(v any) {
			b, _ := json.Marshal(v)
			wmu.Lock()
			_, _ = pp.ServerWriter.Write(append(b, '\n'))
			wmu.Unlock()
		}
		for {
			ln, err := br.ReadString('\n')
			if err != nil {
				return
			}
			var req map[string]any
			if json.Unmarshal([]byte(strings.TrimSpace(ln)), &req) != nil {
				continue
			}
			id := req["id"]
			method, _ := req["method"].(string)
			switch method {
			case "initialize":
				send(map[string]any{"id": id, "result": map[string]any{}})
			case "thread/start":
				send(map[string]any{"id": id, "result": map[string]any{"thread": map[string]any{"id": "th-main"}}})
			case "model/list", "collaborationMode/list", "permissionProfile/list", "skills/list":
				send(map[string]any{"id": id, "result": map[string]any{"data": []any{}}})
			case "plugin/installed":
				send(map[string]any{"id": id, "result": map[string]any{"marketplaces": []any{}}})
			case "app/installed":
				send(map[string]any{"id": id, "result": map[string]any{"apps": []any{}}})
			case "thread/read":
				params, _ := req["params"].(map[string]any)
				tid, _ := params["threadId"].(string)
				if tid == "th-live-1" {
					n := reads.Add(1)
					items := []any{
						map[string]any{"id": "m1", "type": "agentMessage", "text": "live-initial"},
					}
					if n >= 2 {
						items = append(items, map[string]any{"id": "m2", "type": "agentMessage", "text": "live-auto-refreshed"})
					}
					send(map[string]any{
						"id": id,
						"result": map[string]any{
							"thread": map[string]any{"id": tid, "turns": []any{map[string]any{"id": "t1", "items": items}}},
						},
					})
				} else {
					send(map[string]any{
						"id": id,
						"result": map[string]any{
							"thread": map[string]any{"id": tid, "turns": []any{map[string]any{"id": "t2", "items": []any{
								map[string]any{"id": "b1", "type": "agentMessage", "text": "second-sub-output"},
							}}}},
						},
					})
				}
			default:
				if id != nil {
					send(map[string]any{"id": id, "result": map[string]any{}})
				}
			}
		}
	}()

	opts := agentproto.SessionOpts{Cwd: "."}
	opts.Agent.ID = "codex"
	opts.Agent.StructuredMode = "codex-rpc"
	sess, err := agentproto.NewSessionWithTransport(context.Background(), pp.Client, opts)
	if err != nil {
		t.Fatalf("codex session start failed: %v", err)
	}
	defer sess.Close()

	base := time.Now().Add(-5 * time.Second)
	s1 := sess.OpenSubagentView(agentproto.ActivityCard{
		ID: "sub-live-1", Kind: "subagent", Title: "Alpha Agent", Role: "Worker",
		Status: "running", ThreadIDs: []string{"th-live-1"}, StartedAt: base, UpdatedAt: base,
	}, "th-live-1")
	s2 := sess.OpenSubagentView(agentproto.ActivityCard{
		ID: "sub-done-2", Kind: "subagent", Title: "Beta Agent", Role: "Reviewer",
		Status: "done", ThreadIDs: []string{"th-done-2"}, Output: "second-sub-output", StartedAt: base.Add(time.Second), UpdatedAt: base.Add(time.Second),
	}, "th-done-2")

	parent := NewAgentSessionPane(w, sess, LaunchAgentRequest{AgentID: "codex", TargetID: "local", Cwd: "."})
	w.pushTabIn(parent, "Codex", w.curSpaceKey())
	w.OpenSubagentsBoardPane(parent, false)

	var bp *SubagentsBoardPane
	for _, n := range w.ActiveTab().Leaves() {
		if p, ok := n.Leaf.(*SubagentsBoardPane); ok {
			bp = p
		}
	}
	if bp == nil {
		t.Fatal("SubagentsBoardPane not opened")
	}
	defer bp.Close()

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()

	// Default mode is sub-tabs ("tabs"): both tab titles show, active subagent transcript renders.
	if bp.viewMode != "tabs" {
		t.Fatalf("default viewMode = %q, want tabs", bp.viewMode)
	}
	if !tt.HasText("Alpha Agent") || !tt.HasText("Beta Agent") {
		t.Fatalf("expected both sub-tab chips visible: %v", tt.Texts())
	}

	// Wait for auto-refresh polling to fetch the updated transcript without any manual click.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if tt.HasText("live-auto-refreshed") {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !tt.HasText("live-auto-refreshed") {
		t.Fatalf("expected auto-refresh to show live-auto-refreshed (reads=%d): %v", reads.Load(), tt.Texts())
	}

	// Switch to second sub-tab via click.
	if err := tt.Click("Beta Agent"); err != nil {
		t.Fatalf("click Beta Agent sub-tab: %v", err)
	}
	tt.Frame()
	if bp.activeID != s2.ID || !tt.HasText("second-sub-output") {
		t.Fatalf("expected activeID=%s with second-sub-output, got %s", s2.ID, bp.activeID)
	}

	// Switch to tiled grid mode via icon button.
	if err := tt.Click("subagents-view-grid"); err != nil {
		t.Fatalf("click subagents-view-grid: %v", err)
	}
	tt.Frame()
	if bp.viewMode != "grid" || w.subagentsViewMode != "grid" {
		t.Fatalf("expected grid mode saved on pane and workspace, got %q / %q", bp.viewMode, w.subagentsViewMode)
	}
	if !tt.HasText("live-auto-refreshed") || !tt.HasText("second-sub-output") {
		t.Fatalf("expected both subagents visible simultaneously in grid mode: %v", tt.Texts())
	}

	// Switch back to sub-tabs mode.
	if err := tt.Click("subagents-view-tabs"); err != nil {
		t.Fatalf("click subagents-view-tabs: %v", err)
	}
	tt.Frame()
	if bp.viewMode != "tabs" || w.subagentsViewMode != "tabs" {
		t.Fatalf("expected tabs mode restored, got %q / %q", bp.viewMode, w.subagentsViewMode)
	}

	// Closing stops auto-refresh polling.
	bp.Close()
	afterClose := reads.Load()
	time.Sleep(120 * time.Millisecond)
	if got := reads.Load(); got != afterClose {
		t.Fatalf("expected polling stopped after Close(), reads %d -> %d", afterClose, got)
	}
	_ = s1
}
