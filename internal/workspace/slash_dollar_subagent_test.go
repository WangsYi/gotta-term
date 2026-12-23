package workspace

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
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
		"Verify RPC schema coverage",
		"Found 2 edge cases and fixed both.",
		"123456",
		"Is thread/compact/start experimental?",
		"Yes, enabled via experimentalApi: true.",
		"Reviewing branch main",
		"PreToolUse · repo",
		"Finish all slash & skill commands",
	} {
		if !tt.HasText(want) {
			t.Fatalf("expected rendered text %q not found", want)
		}
	}
}
