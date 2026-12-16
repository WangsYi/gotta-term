package workspace

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/i18n"
	"gotta/internal/mcphub"
)

func TestSwarmPaneAndRightInspectorDrawer(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	w.OpenSwarmDemo()
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()

	for _, want := range []string{
		i18n.T("gotta.swarm.title"),
		"@architect",
		"@backend",
		"@verifier",
		"gotta/swarm-sw-1-backend",
		i18n.T("gotta.swarm.board"),
	} {
		if !tt.HasText(want) {
			t.Fatalf("SwarmPane missing %q: %v", want, tt.Texts())
		}
	}

	at := w.ActiveTab()
	sp, ok := at.Focused.Leaf.(*SwarmPane)
	if !ok {
		t.Fatalf("expected *SwarmPane, got %T", at.Focused.Leaf)
	}
	sp.postInput = "ping @backend check status"
	sp.postBoardSubmit(sp.activeID)
	tt.Frame()
	if !tt.HasText("ping @backend check status") {
		t.Fatalf("posted board message missing from UI: %v", tt.Texts())
	}

	// Open right inspector drawer directly to the new Swarm tab.
	w.OpenSwarmDrawer()
	tt.Advance(250 * time.Millisecond)
	if !w.rightOpen || w.rightPage != rightSwarm {
		t.Fatalf("OpenSwarmDrawer: open=%v page=%d", w.rightOpen, w.rightPage)
	}
	if !tt.HasText(i18n.T("gotta.inspector.files")) || !tt.HasText(i18n.T("gotta.inspector.git")) || !tt.HasText(i18n.T("gotta.inspector.swarm")) {
		t.Fatalf("right drawer missing Files/Git/Swarm tabs: %v", tt.Texts())
	}
}

func TestMCPHubPaneLoopbackAndExternalServers(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()
	w.mcpStore = mcphub.NewStore(t.TempDir() + "/mcp.json")

	w.OpenMCPHubPage()
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()

	for _, want := range []string{
		i18n.T("gotta.mcp.title"),
		"swarm_create",
		"swarm_spawn",
		"swarm_post",
	} {
		if !tt.HasText(want) {
			t.Fatalf("MCPHubPane missing %q: %v", want, tt.Texts())
		}
	}

	mp, ok := w.ActiveTab().Focused.Leaf.(*MCPHubPane)
	if !ok {
		t.Fatalf("expected *MCPHubPane")
	}
	mp.newName = "context7"
	mp.newCmd = "npx -y @upstash/context7-mcp"
	mp.addServerSubmit()
	tt.Frame()

	if !tt.HasText("context7") {
		t.Fatalf("added external MCP server missing from UI: %v", tt.Texts())
	}
	if err := tt.Click("ON"); err != nil {
		t.Fatalf("toggle server click failed: %v", err)
	}
	tt.Frame()
	if got := w.ensureMCPStore().List(); len(got) != 1 || got[0].Enabled {
		t.Fatalf("expected context7 disabled after toggle, got %+v", got)
	}
}

func TestDeltaMultiTabTopBarSwitchAndClose(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	w.Tabs[0].Rename = "Shell-Main"
	w.OpenAgentDemo()
	w.OpenMCPHubPage()

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 800)
	tt.Frame()

	// All 3 tabs are visible simultaneously in the Delta architectural top bar.
	if !tt.HasText("Shell-Main") || !tt.HasText("Antigravity (agy)") || !tt.HasText(i18n.T("gotta.mcp.title")) {
		t.Fatalf("Delta multi-tab top bar missing tabs: %v", tt.Texts())
	}
	if err := tt.Click("Shell-Main"); err != nil {
		t.Fatalf("clicking tab Shell-Main failed: %v", err)
	}
	tt.Frame()
	if w.Active != 0 {
		t.Fatalf("active tab = %d, want 0 after click", w.Active)
	}
}
