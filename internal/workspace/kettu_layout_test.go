package workspace

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcli"
	"gotta/internal/agentproto"
	"gotta/internal/i18n"
	"gotta/internal/session"
	"gotta/internal/termview"
	"gotta/internal/theme"
)

func TestKettuNewSessionInPlaceMorphAndProjectRegistration(t *testing.T) {
	testStore(t)
	w := newWS(t)
	projDir := t.TempDir()
	dm := w.daemonMgrFor()
	dm.envProbes["local"] = agentcli.EnvProbeResult{
		TargetID: "local",
		Kind:     agentcli.EnvLocal,
		HomeDir:  projDir,
		OS:       "windows",
		Arch:     "amd64",
		Agents: []agentcli.DetectedAgent{
			{
				Preset:    agentcli.Catalog()[4], // pi
				Installed: true,
				Path:      filepath.Join(projDir, "pi.exe"),
				Version:   "1.10.0",
			},
		},
	}

	w.OpenNewSessionReplacingEmpty()
	if len(w.Tabs) != 1 {
		t.Fatalf("tabs=%d, want 1 after OpenNewSessionReplacingEmpty", len(w.Tabs))
	}
	if w.quickLaunch == nil || !w.quickLaunch.open {
		t.Fatal("expected quickLaunch modal open after OpenNewSessionReplacingEmpty")
	}
	if !isScratchProject(w.quickLaunch.targetID, w.quickLaunch.cwd) {
		t.Fatalf("default quickLaunch project = (%q, %q), want local scratch", w.quickLaunch.targetID, w.quickLaunch.cwd)
	}

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 800)
	tt.Frame()
	for _, want := range []string{
		i18n.T("gotta.project.scratch"),
		i18n.T("gotta.quicklaunch.terminal"),
		"~/gotta-scratch",
	} {
		if !tt.HasText(want) {
			t.Fatalf("Quick Launch modal missing %q in %v", want, tt.Texts())
		}
	}

	w.quickLaunch.targetID = "local"
	w.quickLaunch.cwd = projDir
	w.quickLaunchCommit(w.quickLaunch, "", false)
	tt.Frame()
	if w.quickLaunch != nil && w.quickLaunch.open {
		t.Fatal("expected quickLaunch modal closed after launching terminal")
	}
	_, projects := w.sidebarProjects("")
	foundProj := false
	for _, p := range projects {
		if p.targetID == "local" && strings.EqualFold(filepath.Clean(p.dir), filepath.Clean(projDir)) {
			foundProj = true
			break
		}
	}
	if !foundProj {
		t.Fatalf("launched project was not registered in sidebarProjects: %+v", projects)
	}
}

func TestKettuOverviewDashboardShowsBlockedAndJumps(t *testing.T) {
	testStore(t)
	w := newWS(t)
	t1 := w.pushTabIn(&fakePane{title: "fix auth", cwd: `d:\repo`}, "fix auth", w.curSpaceKey())
	w.paneTold = map[*PaneNode]session.ProgramStatus{
		t1.Leaves()[0]: {State: "blocked", App: "claude", Msg: "Allow edit auth.go?"},
	}
	w.OpenOverviewPage()
	w.OutlineOpen()
	w.explorerFor().frac = 1

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 800)
	tt.Frame()
	for _, want := range []string{
		i18n.T("gotta.overview.title"),
		i18n.T("gotta.overview.attention"),
		"Allow edit auth.go?",
		i18n.T("gotta.overview.jump"),
		i18n.T("gotta.sidebar.projects"),
	} {
		if !tt.HasText(want) {
			t.Fatalf("OverviewPane missing %q in %v", want, tt.Texts())
		}
	}

	btn, ok := tt.Find(i18n.T("gotta.overview.jump"))
	if !ok {
		t.Fatal("jump button missing on OverviewPane")
	}
	tt.ClickAt(btn.X+btn.W/2, btn.Y+btn.H/2)
	tt.Frame()
	if w.ActiveTab() != t1 {
		t.Fatalf("clicking jump activated %v, want %v", w.ActiveTab(), t1)
	}
}

func TestKettuPinnedSectionAndProjectPersistence(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.AddProject("local", `d:\pinned-proj`)
	w.Tabs[0].Rename = "long-run"
	w.PinTab(0)
	w.OutlineOpen()

	tt := frameOutline(w)
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.sidebar.pinned")) {
		t.Fatalf("missing Pinned section when a tab is pinned: %v", tt.Texts())
	}
	if !tt.HasText("pinned-proj") {
		t.Fatalf("missing explicit project pinned-proj: %v", tt.Texts())
	}

	// Utility tabs (NewSessionPane) are omitted on SaveWindows while explicit Projects survive.
	w.OpenNewSession("", "")
	if err := SaveWindows(nil, []*Workspace{w}); err != nil {
		t.Fatal(err)
	}
	st := Load()
	if st == nil || len(st.Tabs) != 1 || len(st.Projects) != 1 {
		t.Fatalf("unexpected saved WinState: %+v", st)
	}
	if st.Projects[0].Dir != `d:\pinned-proj` {
		t.Fatalf("saved project mismatch: %+v", st.Projects[0])
	}
}

func TestDaemonPaneWithoutOSC7PreservesSelectedProjectAndWSLTarget(t *testing.T) {
	testStore(t)
	w := newWS(t)

	sess := &session.Session{}
	sess.SetInitialCWD(`D:\code\yun`)
	tp, err := termview.NewOn(sess, theme.Dark)
	if err != nil {
		t.Fatal(err)
	}
	defer tp.Close()

	w.mountLaunchedPane(tp, "local", "p-yun", launchMountOpts{
		targetID:   "local",
		projectDir: `D:\code\yun`,
		label:      "pi",
	})

	if got := w.FocusedCWD(); got != `D:\code\yun` {
		t.Fatalf("FocusedCWD = %q, want D:\\code\\yun", got)
	}
	_, projects := w.sidebarProjects("")
	var foundLocalYun bool
	for _, p := range projects {
		if p.name == "yun" && p.targetID == "local" && len(p.sessions) == 1 && p.sessions[0].title == "pi" {
			foundLocalYun = true
		}
	}
	if !foundLocalYun {
		t.Fatalf("expected pi under project yun (not Local): %+v", projects)
	}

	// WSL daemon pane without OSC 7 keeps wsl:<distro> TargetID and launched dir.
	wslSess := &session.Session{}
	wslSess.SetInitialCWD("/home/wangs/proj")
	wslTP, err := termview.NewOn(wslSess, theme.Dark)
	if err != nil {
		t.Fatal(err)
	}
	defer wslTP.Close()
	w.mountLaunchedPane(wslTP, "local", "p-wsl", launchMountOpts{
		targetID:   "wsl:archlinux",
		projectDir: "/home/wangs/proj",
		label:      "pi",
	})
	_, projects = w.sidebarProjects("")
	var foundWSL bool
	for _, p := range projects {
		if p.targetID == "wsl:archlinux" && p.dir == "/home/wangs/proj" && p.envLabel == "WSL:archlinux" {
			foundWSL = true
		}
	}
	if !foundWSL {
		t.Fatalf("expected WSL project preserved: %+v", projects)
	}
}

func TestExtractPiToolActivityFromWorkingScreen(t *testing.T) {
	screen := strings.Join([]string{
		"  read ×5",
		"  #2",
		"  bash",
		"  read ×3",
		"  #3",
		"  bash ×2",
		"── ⠙ Working ──",
		"> ",
	}, "\n")
	if got := extractAgentTask(screen, screen, "pi", "working"); got != "bash ×2" {
		t.Fatalf("extractAgentTask(pi) = %q, want %q", got, "bash ×2")
	}
}

func TestProjectDeduplicationTildeAndAbsolutePath(t *testing.T) {
	testStore(t)
	w := newWS(t)

	// 1. Without a probed HomeDir, ~/llm and /home/wangs/llm must NOT collapse
	// (strict samePosixTildeAlias refuses to guess another user's home).
	w.AddProject("ssh:dgx-head", "~/llm")
	w.AddProject("ssh:dgx-head", "/home/wangs/llm")
	if len(w.projects) != 2 {
		t.Fatalf("without probed home: w.projects = %+v, want 2 distinct entries", w.projects)
	}

	// 2. Once envProbes reports HomeDir="/home/wangs", ~/llm and /home/wangs/llm
	// collapse into a single project row (preferring the expanded absolute path),
	// while a different user's /home/other/llm stays distinct.
	dm := w.daemonMgrFor()
	dm.envProbes["ssh:dgx-head"] = agentcli.EnvProbeResult{
		TargetID: "ssh:dgx-head",
		Kind:     agentcli.EnvSSH,
		HomeDir:  "/home/wangs",
	}
	w.dedupeProjects()
	if len(w.projects) != 1 {
		t.Fatalf("with probed home: w.projects = %+v, want 1 deduplicated entry", w.projects)
	}
	if w.projects[0].Dir != "/home/wangs/llm" {
		t.Fatalf("deduplicated Dir = %q, want /home/wangs/llm", w.projects[0].Dir)
	}
	w.AddProject("ssh:dgx-head", "/home/other/llm")
	if len(w.projects) != 2 {
		t.Fatalf("different home wrongly collapsed: w.projects = %+v", w.projects)
	}

	// 3. Restore from a legacy workspace.json containing both entries must also
	// deduplicate once the target's HomeDir is known.
	w2 := newWS(t)
	w2.daemonMgrFor().envProbes["ssh:dgx-head"] = agentcli.EnvProbeResult{
		TargetID: "ssh:dgx-head",
		Kind:     agentcli.EnvSSH,
		HomeDir:  "/home/wangs",
	}
	w2.Apply(&WinState{
		Projects: []ProjectRef{
			{TargetID: "ssh:dgx-head", Dir: "~/llm", Name: "llm"},
			{TargetID: "ssh:dgx-head", Dir: "/home/wangs/llm", Name: "llm"},
		},
	})
	_, projects := w2.sidebarProjects("")
	llmCount := 0
	for _, p := range projects {
		if p.targetID == "ssh:dgx-head" && p.name == "llm" {
			llmCount++
		}
	}
	if llmCount != 1 {
		t.Fatalf("sidebarProjects ssh:dgx-head llm count = %d, want 1: %+v", llmCount, projects)
	}
}

func TestNewSessionModelThinkingWorktreeAndNoViewMutation(t *testing.T) {
	testStore(t)
	w := newWS(t)
	dm := w.daemonMgrFor()
	claudePre, _ := agentcli.FindPreset("claude")
	dm.envProbes["local"] = agentcli.EnvProbeResult{
		TargetID: "local",
		Kind:     agentcli.EnvLocal,
		HomeDir:  `C:\Users\dev`,
		Agents: []agentcli.DetectedAgent{
			{Preset: claudePre, Installed: true, Path: `C:\bin\claude.exe`, Version: "1.0.0"},
		},
	}

	ns := openNewSessionTabForTest(w, "local", `C:\repo`)
	ns.TargetID = "ssh:missing"
	ns.AgentID = "nonexistent-agent"
	ns.agentPickedManually = false

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 800)
	tt.Frame()

	// View must NOT mutate ns.TargetID or ns.AgentID.
	if ns.TargetID != "ssh:missing" || ns.AgentID != "nonexistent-agent" {
		t.Fatalf("View mutated NewSessionPane state: target=%q agent=%q", ns.TargetID, ns.AgentID)
	}

	if !tt.HasText(i18n.T("gotta.newsession.worktree")) {
		t.Fatalf("NewSessionPane missing %q: %v", i18n.T("gotta.newsession.worktree"), tt.Texts())
	}
	defCount := 0
	for _, tx := range tt.Texts() {
		if tx == i18n.T("gotta.newsession.default") {
			defCount++
		}
	}
	if defCount < 2 {
		t.Fatalf("expected Model and Thinking default dropdowns (>=2), got %d in %v", defCount, tt.Texts())
	}

	// Toggle worktree on and verify Esc closes NewSessionPane back to prior tab.
	if err := tt.Click(i18n.T("gotta.newsession.worktree")); err != nil {
		t.Fatalf("click worktree: %v", err)
	}
	tt.Frame()
	if !ns.Worktree {
		t.Fatal("expected ns.Worktree = true after click")
	}
	tabCount := len(w.Tabs)
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if len(w.Tabs) != tabCount-1 {
		t.Fatalf("Escape did not close NewSessionPane: tabs=%d, want %d", len(w.Tabs), tabCount-1)
	}
}

func TestOverviewFiltersSearchAndEmptyCTA(t *testing.T) {
	testStore(t)
	w := newWS(t)
	t1 := w.pushTabIn(&fakePane{title: "deploy job", cwd: `d:\alpha`}, "deploy job", w.curSpaceKey())
	t2 := w.pushTabIn(&fakePane{title: "lint check", cwd: `d:\beta`}, "lint check", w.curSpaceKey())
	w.paneTold = map[*PaneNode]session.ProgramStatus{
		t1.Leaves()[0]: {State: "done", App: "claude", Msg: "Finished deploy"},
		t2.Leaves()[0]: {State: "error", App: "codex", Msg: "Exit status 1"},
	}

	w.OpenOverviewPage()
	op := w.ActiveTab().Focused.Leaf.(*OverviewPane)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 800)
	tt.Frame()

	for _, want := range []string{
		i18n.T("gotta.overview.filter_all"),
		i18n.T("gotta.overview.filter_done"),
		i18n.T("gotta.overview.filter_errors"),
	} {
		if !tt.HasText(want) {
			t.Fatalf("OverviewPane missing %q: %v", want, tt.Texts())
		}
	}

	// Filter to attention -> no active blocked sessions -> empty CTA appears.
	if err := tt.Click(i18n.T("gotta.overview.blocked")); err != nil {
		t.Fatalf("click blocked KPI filter: %v", err)
	}
	tt.Frame()
	if op.filter != ovFilterAttention {
		t.Fatalf("op.filter=%q, want %q", op.filter, ovFilterAttention)
	}
	if !tt.HasText(i18n.T("gotta.overview.empty_cta")) {
		t.Fatalf("expected empty CTA when filtered list empty: %v", tt.Texts())
	}

	// Search query narrows visible list.
	op.filter = ovFilterAll
	op.query = "deploy"
	tt.Frame()
	if !tt.HasText("deploy job") {
		t.Fatalf("search missing matching session: %v", tt.Texts())
	}
}

func TestOverviewHistoryCacheTTL(t *testing.T) {
	testStore(t)
	w := newWS(t)
	op := NewOverviewPane(w)

	t0 := time.Now()
	sentinel := []agentproto.SavedSession{{
		AgentID:      "claude",
		SessionID:    "cached-sentinel",
		InputTokens:  500,
		OutputTokens: 200,
		CostUSD:      0.07,
		UpdatedAt:    t0,
	}}
	op.histCache = sentinel
	op.histCacheAt = t0

	// Within TTL, cachedHistory returns the cached snapshot without re-querying DefaultHistory.
	gotWarm := op.cachedHistory(t0.Add(overviewHistoryCacheTTL - time.Millisecond))
	if len(gotWarm) != 1 || gotWarm[0].SessionID != "cached-sentinel" {
		t.Fatalf("expected warm history cache hit, got %+v", gotWarm)
	}

	// Live workspace session counters remain real-time even while history cache is warm.
	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:   "codex",
		AgentName: "Codex",
		SessionID: "live-realtime-1",
		Usage: agentproto.Usage{
			InputTokens:  1000,
			OutputTokens: 400,
			CostUSD:      0.12,
		},
	})
	ap := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "codex"})
	w.pushTabIn(ap, "LiveCodex", w.curSpaceKey())

	sum := op.computeUsage()
	if sum.inputTokens < 1500 || sum.outputTokens < 600 {
		t.Fatalf("expected live + cached tokens combined immediately, got %+v", sum)
	}

	// Once TTL elapses, cachedHistory refreshes from DefaultHistory.
	gotExpired := op.cachedHistory(t0.Add(overviewHistoryCacheTTL))
	for _, s := range gotExpired {
		if s.SessionID == "cached-sentinel" {
			t.Fatalf("expected history cache refresh after TTL, sentinel still present")
		}
	}
}
