package workspace

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcli"
	"gotta/internal/i18n"
	"gotta/internal/session"
	"gotta/internal/termview"
	"gotta/internal/theme"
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
