package workspace

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/i18n"
	"gotta/internal/session"
)

func TestRightInspectorDrawerSwitchesFilesAndGit(t *testing.T) {
	testStore(t)
	w := newWS(t)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1200, 760)
	tt.Frame()

	if w.rightOpen {
		t.Fatal("right inspector drawer should start closed")
	}
	w.OpenFilesDrawer()
	tt.Advance(250 * time.Millisecond)
	if !w.rightOpen || w.rightPage != rightFiles {
		t.Fatalf("OpenFilesDrawer: open=%v page=%d", w.rightOpen, w.rightPage)
	}
	if !tt.HasText(i18n.T("gotta.inspector.files")) || !tt.HasText(i18n.T("gotta.inspector.git")) {
		t.Fatalf("right drawer missing Files/Git tabs: %v", tt.Texts())
	}

	w.ToggleGit()
	tt.Frame()
	if !w.rightOpen || w.rightPage != rightGit {
		t.Fatalf("ToggleGit: open=%v page=%d", w.rightOpen, w.rightPage)
	}

	w.ToggleGit()
	tt.Advance(250 * time.Millisecond)
	if w.rightOpen {
		t.Fatal("second ToggleGit should collapse right drawer")
	}
}

func TestPaneHeaderRendersLabelAndOmitsSettings(t *testing.T) {
	testStore(t)
	w := newWS(t)
	tb := w.ActiveTab()
	n := tb.Focused
	n.DaemonPaneID = "p-1"
	n.DaemonHost = "prod"
	n.DaemonLabel = "rex-worker"

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1200, 760)
	tt.Frame()

	// Panes have no permanent title bar; hover controls expand only over the top-center grip cue.
	if tt.HasText(i18n.T("terminal.menu.close_pane")) {
		t.Fatalf("pane should not show permanent header actions when idle: %v", tt.Texts())
	}

	// Hover the pane, then move onto its top-center grip cue to expand actions.
	r := tb.bounds[n]
	tt.Move(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	grip, ok := tt.Find(i18n.T("gotta.pane.drag"))
	if !ok {
		t.Fatalf("hovering pane should expose top-center drag cue: %v", tt.Texts())
	}
	tt.Move(grip.X+grip.W/2, grip.Y+grip.H/2)
	tt.Frame()
	if !tt.HasText(i18n.T("terminal.menu.close_pane")) {
		t.Fatalf("hovering drag cue should expand pane actions: %v", tt.Texts())
	}

	// Settings opens as a floating modal overlay without replacing or adding tabs.
	w.OpenSettingsPage("Appearance")
	tt.Frame()
	if !w.settingsOpen || len(w.Tabs) != 1 {
		t.Fatalf("expected floating settings modal over 1 tab, got open=%v tabs=%d", w.settingsOpen, len(w.Tabs))
	}
}

func TestUnifiedSearchFilterTabsCycle(t *testing.T) {
	testStore(t)
	w := newWS(t)
	tb := w.ActiveTab()
	w.paneTold = map[*PaneNode]session.ProgramStatus{
		tb.Focused: {State: "blocked", App: "claude", Msg: "confirm edit"},
	}

	w.OpenPalette()
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1200, 760)
	tt.Frame()

	for _, tabKey := range []string{
		"gotta.palette.tab_all",
		"gotta.palette.tab_agents",
		"gotta.palette.tab_workspaces",
		"gotta.palette.tab_actions",
		"gotta.palette.tab_files",
	} {
		if !tt.HasText(i18n.T(tabKey)) {
			t.Fatalf("unified search missing filter tab %q: %v", tabKey, tt.Texts())
		}
	}
	if !tt.HasText(i18n.T("gotta.palette.top_hit")) {
		t.Fatalf("unified search missing Top hit section for blocked agent: %v", tt.Texts())
	}

	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if w.pal.tab != palTabAgents {
		t.Fatalf("Tab did not advance to Agents filter: got %d", w.pal.tab)
	}
	if !tt.HasText("confirm edit") {
		t.Fatalf("Agents tab missing live agent hit: %v", tt.Texts())
	}
}
