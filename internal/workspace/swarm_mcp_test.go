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
		"backend",
		i18n.T("gotta.swarm.diff"),
		i18n.T("gotta.swarm.merge"),
		i18n.T("gotta.swarm.cleanup"),
		i18n.T("gotta.swarm.delete"),
		i18n.T("gotta.swarm.board"),
	} {
		if !tt.HasText(want) {
			t.Fatalf("SwarmPane missing %q: %v", want, tt.Texts())
		}
	}
	if got := shortSwarmBranch("sw-1", "gotta/swarm-sw-1-backend"); got != "backend" {
		t.Fatalf("shortSwarmBranch = %q, want %q", got, "backend")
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
		i18n.T("gotta.mcp.tab_overview"),
		i18n.T("gotta.mcp.tab_tools"),
		i18n.T("gotta.mcp.tab_calls"),
		i18n.T("gotta.mcp.tab_logs"),
		i18n.T("gotta.mcp.tab_settings"),
		i18n.T("gotta.mcp.presets"),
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
	if err := tt.Click(i18n.T("gotta.mcp.on")); err != nil {
		t.Fatalf("toggle server click failed: %v", err)
	}
	tt.Frame()
	if got := w.ensureMCPStore().List(); len(got) != 1 || got[0].Enabled {
		t.Fatalf("expected context7 disabled after toggle, got %+v", got)
	}
}

func TestWorkflowAndArtifactsPanes(t *testing.T) {
	testStore(t)
	t.Setenv("GOTTA_CONFIG_DIR", t.TempDir())
	w := newWS(t)
	defer w.CloseSources()

	w.OpenWorkflowDemo()
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.workflow.title")) || !tt.HasText(i18n.T("gotta.workflow.run")) {
		t.Fatalf("WorkflowPane missing title/run: %v", tt.Texts())
	}

	w.OpenArtifactsDemo()
	tt.Frame()
	for _, want := range []string{
		i18n.T("gotta.artifact.title"),
		"v1",
		"v2",
		i18n.T("gotta.artifact.send_feedback"),
		i18n.T("gotta.artifact.export"),
	} {
		if !tt.HasText(want) {
			t.Fatalf("ArtifactsPane missing %q: %v", want, tt.Texts())
		}
	}
	w.OpenArtifactsDrawer()
	tt.Advance(250 * time.Millisecond)
	if !tt.HasText("Session Reconnect Plan") {
		t.Fatalf("Artifacts drawer missing seeded artifact: %v", tt.Texts())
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
