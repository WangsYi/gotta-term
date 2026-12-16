package workspace

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcli"
	"gotta/internal/i18n"
	"gotta/internal/session"
)

func TestKettuNewSessionInPlaceMorphAndProjectRegistration(t *testing.T) {
	testStore(t)
	w := newWS(t)
	dm := w.daemonMgrFor()
	dm.envProbes["wsl:archlinux"] = agentcli.EnvProbeResult{
		TargetID: "wsl:archlinux",
		Kind:     agentcli.EnvWSL,
		HomeDir:  "/home/wangs",
		OS:       "Linux",
		Arch:     "x86_64",
		Agents: []agentcli.DetectedAgent{
			{
				Preset:    agentcli.Catalog()[4], // pi
				Installed: true,
				Path:      "/home/wangs/.pi/agent/bin/pi",
				Version:   "1.10.0",
			},
		},
	}

	w.OpenNewSessionReplacingEmpty()
	if len(w.Tabs) != 1 {
		t.Fatalf("tabs=%d, want 1 after OpenNewSessionReplacingEmpty", len(w.Tabs))
	}
	ns, ok := w.Tabs[0].Focused.Leaf.(*NewSessionPane)
	if !ok {
		t.Fatalf("focused leaf = %T, want *NewSessionPane", w.Tabs[0].Focused.Leaf)
	}
	ns.applyTargetAndDir("wsl:archlinux", "/home/wangs/proj")
	ns.AgentID = "" // plain shell launch replaces leaf cleanly in tests
	ns.Placement = "replace"

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 800)
	tt.Frame()
	for _, want := range []string{
		i18n.T("gotta.newsession.title"),
		"archlinux",
		"…/wangs/proj",
		i18n.T("gotta.newsession.start"),
	} {
		if !tt.HasText(want) {
			t.Fatalf("NewSessionPane missing %q in %v", want, tt.Texts())
		}
	}

	w.LaunchAgent(LaunchAgentRequest{
		TargetID:    "wsl:archlinux",
		AgentID:     "",
		Cwd:         "/home/wangs/proj",
		Placement:   "replace",
		ReplaceTab:  w.Tabs[0],
		ReplaceNode: w.Tabs[0].Focused,
	})
	tt.Frame()
	if len(w.Tabs) != 1 {
		t.Fatalf("tabs=%d, want 1 after replace launch", len(w.Tabs))
	}
	if _, stillNew := w.Tabs[0].Focused.Leaf.(*NewSessionPane); stillNew {
		t.Fatal("replace launch did not morph NewSessionPane into live session")
	}
	_, projects := w.sidebarProjects("")
	foundProj := false
	for _, p := range projects {
		if p.targetID == "wsl:archlinux" && p.dir == "/home/wangs/proj" {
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
