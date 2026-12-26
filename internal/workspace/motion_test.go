package workspace

import (
	"image"
	"image/color"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
	"gotta/internal/i18n"
	"gotta/internal/settings"
)

func motionTestWorkspace(t *testing.T, snap agentproto.Snapshot) (*Workspace, *AgentSessionPane) {
	t.Helper()
	testStore(t)
	w := newWS(t)
	sess := agentproto.NewDemoSession(snap)
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{
		TargetID: snap.TargetID,
		AgentID:  snap.AgentID,
		Cwd:      snap.Cwd,
		Label:    snap.AgentName,
	})
	w.pushTabIn(pane, snap.AgentName, w.curSpaceKey())
	return w, pane
}

func makeMotionDemoSnapshot(dir string) agentproto.Snapshot {
	now := time.Now()
	return agentproto.Snapshot{
		AgentID:       "claude",
		AgentName:     "Claude Code",
		Protocol:      "claude-stream",
		TargetID:      "local",
		Cwd:           dir,
		SessionID:     "motion-sess-1",
		State:         agentproto.StateIdle,
		ThinkingLevel: "high",
		Goal:          "Polish workspace animations",
		DiffSummary:   "--- a/motion.go\n+++ b/motion.go\n@@ -1,2 +1,4 @@\n package workspace\n+// smooth\n+// crisp\n",
		AvailableModels: []agentproto.ModelOption{
			{ID: "claude-sonnet-4", Name: "Claude Sonnet 4", ContextWindow: 200000, ThinkingLevels: []string{"low", "medium", "high"}},
			{ID: "claude-opus-4", Name: "Claude Opus 4", ContextWindow: 200000, ThinkingLevels: []string{"low", "medium", "high"}},
		},
		AvailableCommands: []agentproto.SlashCommand{
			{Name: "compact", Description: "Compact conversation"},
			{Name: "clear", Description: "Clear conversation"},
		},
		AvailableMentions: []agentproto.SlashCommand{
			{Name: "refactor", Kind: "skill", Description: "Refactor helper"},
		},
		ContextWindow: 200000,
		Usage: agentproto.Usage{
			Model:        "claude-sonnet-4",
			InputTokens:  18400,
			OutputTokens: 4200,
			ContextPct:   11,
		},
		Entries: []agentproto.Entry{
			{ID: "u-1", Kind: agentproto.EntryUser, Timestamp: now.Add(-18 * time.Second), Text: "Add smooth animations"},
			{ID: "th-1", Kind: agentproto.EntryThought, Timestamp: now.Add(-15 * time.Second), Text: "Inspecting motion helpers and transitions."},
			{
				ID:         "tc-1",
				Kind:       agentproto.EntryToolCall,
				Timestamp:  now.Add(-12 * time.Second),
				ToolName:   "edit_file",
				ToolStatus: "completed",
				ToolDetail: "internal/workspace/motion.go",
				DiffText:   "--- a/motion.go\n+++ b/motion.go\n@@ -1 +1,2 @@\n package workspace\n+// motion\n",
			},
			{
				ID:        "pl-1",
				Kind:      agentproto.EntryPlan,
				Timestamp: now.Add(-10 * time.Second),
				PlanSteps: []agentproto.PlanStep{
					{Title: "Add motion tokens", Status: "completed"},
					{Title: "Wire transitions", Status: "in_progress"},
				},
			},
			{
				ID:        "a-1",
				Kind:      agentproto.EntryAssistant,
				Timestamp: now.Add(-5 * time.Second),
				Text:      "Done! Added smooth transitions across the workspace. Findable keyword: SPARKLE_MOTION.\n\n" + strings.Repeat("Line of response content for scrolling.\n\n", 18),
			},
		},
		Artifacts: []agentproto.Artifact{
			{
				ID:      "art-1",
				Title:   "Motion Spec",
				Kind:    agentproto.ArtifactMarkdown,
				Version: 2,
				Content: "# Motion Spec v2",
				Versions: []agentproto.ArtifactVersion{
					{Version: 1, Content: "# Motion Spec v1", Summary: "Initial"},
					{Version: 2, Content: "# Motion Spec v2", Summary: "Refined"},
				},
			},
			{
				ID:      "art-2",
				Title:   "Timing Table",
				Kind:    agentproto.ArtifactMarkdown,
				Version: 1,
				Content: "| Token | ms |",
			},
		},
	}
}

func TestMotionInspectorTabGlideAndPageSwitch(t *testing.T) {
	dir := t.TempDir()
	w, _ := motionTestWorkspace(t, makeMotionDemoSnapshot(dir))
	w.rightOpen = true
	w.rightPage = rightFiles
	w.rightFrac = 1
	w.rightSeen = true

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 760)
	tt.Advance(350 * time.Millisecond)

	for _, page := range []int{rightGit, rightPerf, rightArtifacts, rightInfo, rightFiles} {
		w.rightPage = page
		tt.Frame()
		// Mid-flight animation frame + settled frame must never panic or duplicate keys.
		tt.Advance(60 * time.Millisecond)
		tt.Advance(300 * time.Millisecond)
	}

	// Switch theme pack style (underline vs pill) and verify inspector active indicator transitions cleanly.
	for _, thName := range []string{"Fluent Dark", "Dark"} {
		settings.Current().Set(func(v *settings.Values) { v.Theme = thName })
		w.rightPage = rightGit
		tt.Frame()
		tt.Advance(50 * time.Millisecond)
		w.rightPage = rightFiles
		tt.Frame()
		tt.Advance(300 * time.Millisecond)
	}
}

func TestMotionChatDisclosuresPopupsFindJumpAndLightbox(t *testing.T) {
	dir := t.TempDir()
	w, pane := motionTestWorkspace(t, makeMotionDemoSnapshot(dir))
	pane.pendingLabel = "Applying motion…"
	pane.pendingSince = time.Now().Add(-2 * time.Second)
	pane.remoteSessions = []agentproto.SavedSession{
		{AgentID: "claude", SessionID: "s-cur", TargetID: "local", Cwd: dir, Title: "Current Dir Session", UpdatedAt: time.Now()},
		{AgentID: "claude", SessionID: "s-all", TargetID: "local", Cwd: `D:\other`, Title: "Other Dir Session", UpdatedAt: time.Now()},
	}

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 780)
	tt.Advance(300 * time.Millisecond)

	// 1. Expand work cycle -> immediately click nested Reasoning on frame 0 (no 0-height dead zone)
	pane.stickyBottom = false
	pane.scroll.Y = 0
	tt.Frame()
	prefix := strings.Split(i18n.T("gotta.proto.worked_for", "XX"), "XX")[0]
	cycleLbl := ""
	for _, txt := range tt.Texts() {
		if strings.HasPrefix(txt, prefix) {
			cycleLbl = txt
			break
		}
	}
	if cycleLbl == "" {
		t.Fatalf("expected work cycle label with prefix %q: %v", prefix, tt.Texts())
	}
	if err := tt.Click(cycleLbl); err != nil {
		t.Fatalf("click work cycle header: %v", err)
	}
	tt.Frame()
	if err := tt.Click(i18n.T("gotta.proto.reasoning")); err != nil {
		t.Fatalf("click nested reasoning immediately after cycle expand failed: %v", err)
	}
	tt.Advance(250 * time.Millisecond)
	if !pane.expanded["th-1"] {
		t.Fatalf("expected reasoning th-1 expanded")
	}

	// Expand diff summary chip
	pane.diffSummaryOpen = true
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	pane.diffSummaryOpen = false
	tt.Frame()
	tt.Advance(250 * time.Millisecond)

	// 2. Find bar slide-in, match count roll, and dismiss
	pane.OpenFind()
	pane.findQuery = "SPARKLE_MOTION"
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	if !tt.HasText(i18n.T("gotta.find.of", 1, 1)) {
		t.Fatalf("expected find match count 1/1 in %v", tt.Texts())
	}
	pane.CloseFind()
	tt.Frame()
	tt.Advance(250 * time.Millisecond)

	// 3. Inline slash, mention, resume (with gliding scope plate), and model picker popovers
	pane.Prompt = "/co"
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	pane.Prompt = "$ref"
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	pane.Prompt = ""
	pane.showResumePicker = true
	tt.Frame()
	tt.Advance(80 * time.Millisecond)
	pane.resumeAllDirs = true
	tt.Frame()
	tt.Advance(260 * time.Millisecond)
	pane.showResumePicker = false
	tt.Frame()
	tt.Advance(200 * time.Millisecond)

	pane.showModelPicker = true
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	pane.showModelPicker = false
	tt.Frame()
	tt.Advance(200 * time.Millisecond)

	// 4. Jump-to-bottom floating pill appears when scrolled up and hides smoothly on click
	if pane.scroll.MaxY > 24 {
		pane.stickyBottom = false
		pane.scroll.Y = 0
		tt.Frame()
		tt.Advance(200 * time.Millisecond)
		if err := tt.Click(i18n.T("gotta.agent.jump_bottom")); err != nil {
			t.Fatalf("click jump-to-bottom pill failed: %v", err)
		}
		tt.Advance(250 * time.Millisecond)
		if !pane.stickyBottom {
			t.Fatalf("expected jump-to-bottom click to restore stickyBottom")
		}
	}

	// 5. Lightbox overlay entrance and dismiss
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	img.Set(0, 0, color.RGBA{R: 100, G: 180, B: 255, A: 255})
	pane.lightboxImg = &lightboxState{
		img: agentproto.ImageBlock{Alt: "Preview Diagram"},
		src: ui.NewBitmap(img),
	}
	tt.Frame()
	tt.Advance(260 * time.Millisecond)
	if !tt.HasText("Preview Diagram") {
		t.Fatalf("expected lightbox title rendered")
	}
	pane.closeLightbox()
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
}

func TestMotionSidebarOverviewArtifactsAndReduceMotion(t *testing.T) {
	dir := t.TempDir()
	w, _ := motionTestWorkspace(t, makeMotionDemoSnapshot(dir))
	w.explorerOpen = true
	w.rightOpen = true
	w.rightPage = rightArtifacts
	w.rightFrac = 1
	w.rightSeen = true

	// Add a second tab so sidebar active plate glides between tabs
	s2 := makeMotionDemoSnapshot(dir)
	s2.SessionID = "motion-sess-2"
	s2.AgentName = "Codex"
	s2.AgentID = "codex"
	p2 := NewAgentSessionPane(w, agentproto.NewDemoSession(s2), LaunchAgentRequest{
		TargetID: "local",
		AgentID:  "codex",
		Cwd:      dir,
		Label:    "Codex",
	})
	w.pushTabIn(p2, "Codex", w.curSpaceKey())
	w.Activate(0)

	// Trigger notice footer toast
	w.say("Saved animation preset")

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 760)
	tt.Advance(250 * time.Millisecond)

	// Switch active tab in sidebar (glides navActiveMatchKey)
	w.Activate(1)
	tt.Frame()
	tt.Advance(80 * time.Millisecond)
	w.Activate(0)
	tt.Frame()
	tt.Advance(260 * time.Millisecond)

	// Switch artifact chip & version pill (glides artifactChipMatchKey & artifactVerMatchKey)
	if ap := w.focusedAgentPane(); ap != nil {
		ap.selectedArtifactID = "art-2"
		tt.Frame()
		tt.Advance(200 * time.Millisecond)
		ap.selectedArtifactID = "art-1"
		ap.selectedArtifactVer = 1
		tt.Frame()
		tt.Advance(260 * time.Millisecond)
	}

	// Open Overview dashboard and switch KPI filter cards (glides overviewFilterMatchKey)
	w.OpenOverviewPage()
	tt.Frame()
	tt.Advance(260 * time.Millisecond)
	if at := w.ActiveTab(); at != nil && at.Focused != nil {
		if ov, ok := at.Focused.Leaf.(*OverviewPane); ok {
			for _, f := range []string{ovFilterAttention, ovFilterRunning, ovFilterDone, ovFilterAll} {
				ov.filter = f
				tt.Frame()
				tt.Advance(80 * time.Millisecond)
			}
			tt.Advance(260 * time.Millisecond)
		}
	}

	// Confirm dialog modal entrance & dismiss
	w.ask = &confirmAsk{
		open:    true,
		title:   "Confirm Motion",
		message: "Verify modal card transition",
		confirm: "OK",
		danger:  true,
		onYes:   func() {},
	}
	tt.Frame()
	tt.Advance(260 * time.Millisecond)
	w.ask = nil
	tt.Frame()
	tt.Advance(200 * time.Millisecond)

	// Verify ReduceMotion mode runs smoothly without panics and settles cleanly.
	wRM, pRM := motionTestWorkspace(t, makeMotionDemoSnapshot(dir))
	wRM.rightOpen = true
	wRM.rightPage = rightFiles
	wRM.rightFrac = 1
	wRM.rightSeen = true
	ttRM := ui.NewTesterWith(func(c *ui.Context) { wRM.View(c) }, 1280, 760, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true},
	})
	pRM.OpenFind()
	wRM.rightPage = rightGit
	ttRM.Frame()
	ttRM.Advance(50 * time.Millisecond)
	pRM.CloseFind()
	wRM.rightPage = rightFiles
	ttRM.Frame()
	ttRM.Advance(50 * time.Millisecond)
}
