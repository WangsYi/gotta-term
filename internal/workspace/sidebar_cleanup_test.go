package workspace

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
	"gotta/internal/i18n"
)

func TestSidebarCleanupActiveFilterAndIconStatusBar(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	idleDir := t.TempDir()
	workDir := t.TempDir()
	idleSess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID: "pi", AgentName: "IdleAgent", Protocol: "pi-rpc", TargetID: "local", Cwd: idleDir, State: agentproto.StateIdle,
	})
	workSess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID: "codex", AgentName: "BusyCodex", Protocol: "codex-rpc", TargetID: "local", Cwd: workDir, State: agentproto.StateWorking,
	})
	w.pushTabIn(NewAgentSessionPane(w, idleSess, LaunchAgentRequest{AgentID: "pi", TargetID: "local", Cwd: idleDir, Label: "IdleAgent"}), "IdleAgent", w.curSpaceKey())
	w.pushTabIn(NewAgentSessionPane(w, workSess, LaunchAgentRequest{AgentID: "codex", TargetID: "local", Cwd: workDir, Label: "BusyCodex"}), "BusyCodex", w.curSpaceKey())
	w.OutlineOpen()
	w.explorerFor().frac = 1

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()
	tt.Frame()

	// 1. Bottom Agents section and Artifacts nav item are gone.
	for _, txt := range tt.Texts() {
		if txt == i18n.T("gotta.outline.agents") {
			t.Fatalf("sidebar should not contain removed bottom Agents section: %v", tt.Texts())
		}
	}
	if tt.HasText(i18n.T("gotta.sidebar.artifacts")) || tt.HasText(i18n.T("gotta.inspector.tab_artifacts")) {
		t.Fatalf("Artifacts UI should be removed: %v", tt.Texts())
	}
	// 2. Removed primary nav rows do not sit in the sidebar body; Overview lives as a header icon.
	for _, txt := range tt.Texts() {
		if txt == i18n.T("gotta.mcp.title") || txt == i18n.T("gotta.env.sidebar_hub") || txt == "Ctrl+N" {
			t.Fatalf("removed nav row %q should not sit in sidebar body: %v", txt, tt.Texts())
		}
	}
	ovBtn, ok := tt.Find(i18n.T("gotta.overview.title"))
	if !ok || ovBtn.W > 32 {
		t.Fatalf("expected Overview icon button in sidebar header (w<=32), got ok=%v rect=%+v", ok, ovBtn)
	}
	// Clicking the Overview icon opens OverviewPane.
	tt.ClickAt(ovBtn.X+ovBtn.W/2, ovBtn.Y+ovBtn.H/2)
	tt.Frame()
	if at := w.ActiveTab(); at == nil || at.Focused == nil {
		t.Fatal("missing active tab after clicking Overview icon")
	} else if _, isOv := at.Focused.Leaf.(*OverviewPane); !isOv {
		t.Fatalf("expected *OverviewPane after clicking Overview icon, got %T", at.Focused.Leaf)
	}
	// Settings exposes both MCP Hub and Agents & Machines pages.
	w.OpenSettingsPage("MCP")
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.mcp.presets")) {
		t.Fatalf("Settings → MCP missing embedded MCP Hub content: %v", tt.Texts())
	}
	w.OpenSettingsPage("Machines")
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.env.agents_section")) {
		t.Fatalf("Settings → Machines missing embedded Agents & Machines content: %v", tt.Texts())
	}
	w.CloseSettings()
	tt.Frame()
	// 3. Status bar omits verbose "Local" label text (only icon + dot, small hit width)
	// and uses icon+count instead of verbose "agents working" prose.
	if b, ok := tt.Find(i18n.T("gotta.status.local")); ok && b.W > 42 {
		t.Fatalf("status bar local env should be icon-only, got width %.1f", b.W)
	}
	if b, ok := tt.Find(i18n.T("gotta.status.agents_working", 1)); ok && b.W > 46 {
		t.Fatalf("status bar working agent chip should be icon+count only, got width %.1f", b.W)
	}
	// 4. Both sessions visible before active-only filter.
	if !tt.HasText("IdleAgent") || !tt.HasText("BusyCodex") {
		t.Fatalf("expected both IdleAgent and BusyCodex before filter: %v", tt.Texts())
	}
	// 5. Toggle active-only filter in Projects header.
	btn, ok := tt.Find(i18n.T("gotta.sidebar.active_only"))
	if !ok {
		t.Fatalf("missing active-only filter button in Projects header: %v", tt.Texts())
	}
	tt.ClickAt(btn.X+btn.W/2, btn.Y+btn.H/2)
	tt.Frame()
	if !w.projectsActiveOnly {
		t.Fatal("expected projectsActiveOnly=true after clicking filter button")
	}
	// IdleAgent should no longer appear in the sidebar (before "Divider");
	// BusyCodex stays visible in Projects (count drops from 3 to 1).
	texts := tt.Texts()
	sidebarTexts := texts
	for i, txt := range texts {
		if txt == "Divider" {
			sidebarTexts = texts[:i]
			break
		}
	}
	for _, txt := range sidebarTexts {
		if txt == "IdleAgent" {
			t.Fatalf("IdleAgent should be filtered out of sidebar when projectsActiveOnly=true: %v", sidebarTexts)
		}
	}
	foundBusy := false
	for _, txt := range sidebarTexts {
		if txt == "BusyCodex" {
			foundBusy = true
			break
		}
	}
	if !foundBusy {
		t.Fatalf("BusyCodex should stay visible in sidebar when projectsActiveOnly=true: %v", sidebarTexts)
	}
}
