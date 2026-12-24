package workspace

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcli"
	"gotta/internal/i18n"
)

func TestAgentsHubRendersEnvironmentsAndVersions(t *testing.T) {
	testStore(t)
	w := newWS(t)
	dm := w.daemonMgrFor()
	dm.envProbes["local"] = agentcli.EnvProbeResult{
		TargetID: "local",
		Kind:     agentcli.EnvLocal,
		HomeDir:  `C:\Users\dev`,
		OS:       "windows",
		Arch:     "amd64",
		Agents: []agentcli.DetectedAgent{
			{
				Preset:       agentcli.Catalog()[0],
				Installed:    true,
				Path:         `C:\bin\claude.exe`,
				Version:      "1.0.52",
				SkillCurrent: true,
			},
		},
	}
	dm.hosts = []string{"local", "prod"}
	dm.snaps["prod"] = daemonHostSnap{Host: "prod", Connected: true}
	dm.envProbes["ssh:prod"] = agentcli.EnvProbeResult{
		TargetID: "ssh:prod",
		Kind:     agentcli.EnvSSH,
		HomeDir:  "/home/deploy",
		OS:       "Linux",
		Arch:     "x86_64",
		Agents: []agentcli.DetectedAgent{
			{
				Preset:    agentcli.Catalog()[1],
				Installed: true,
				Path:      "/usr/local/bin/codex",
				Version:   "0.2.1",
			},
		},
	}

	w.OpenAgentsPage("local")
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 800)
	tt.Frame()

	// AgentsPane omits the terminal/editor 28px paneHeader drag bar.
	if tt.HasText(i18n.T("gotta.pane.drag")) {
		t.Fatalf("agents hub should omit paneHeader drag bar: %v", tt.Texts())
	}
	if !tt.HasText("v1.0.52") {
		t.Fatalf("agents hub missing local probed version v1.0.52: %v", tt.Texts())
	}
	if !tt.HasText("prod") {
		t.Fatalf("agents hub missing remote SSH target prod: %v", tt.Texts())
	}

	// Switch to remote SSH target prod -> renders remote version v0.2.1.
	w.OpenAgentsPage("ssh:prod")
	tt.Frame()
	if !tt.HasText("v0.2.1") {
		t.Fatalf("agents hub missing remote SSH version v0.2.1: %v", tt.Texts())
	}
}

func TestRedesignedLaunchModalShowsMachineAgentDirectory(t *testing.T) {
	testStore(t)
	w := newWS(t)
	dm := w.daemonMgrFor()
	dm.envProbes["local"] = agentcli.EnvProbeResult{
		TargetID: "local",
		Kind:     agentcli.EnvLocal,
		HomeDir:  `C:\Users\dev`,
		Agents: []agentcli.DetectedAgent{
			{
				Preset:    agentcli.Catalog()[0],
				Installed: true,
				Path:      `C:\bin\claude.exe`,
				Version:   "2.3.4",
			},
		},
	}

	w.OpenAgentLaunchDialog()
	if w.quickLaunch == nil || !w.quickLaunch.open {
		t.Fatal("expected Quick Launch modal to be open")
	}
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 800)
	tt.Frame()

	for _, want := range []string{
		i18n.T("gotta.quicklaunch.terminal"),
		"Claude Code",
		"Stream JSON",
		"CLI",
		i18n.T("gotta.env.sidebar_hub"),
	} {
		if !tt.HasText(want) {
			t.Fatalf("Quick Launch modal missing %q: %v", want, tt.Texts())
		}
	}
}

func TestRedesignedSidebarOmitsDuplicateSearchAndCompactsIdleAgents(t *testing.T) {
	testStore(t)
	w := newWS(t)
	tt := frameOutline(w)
	tt.Frame()

	// Kettu sidebar keeps Projects directly below the header icons (Overview / Search / New Session).
	// Agents & Machines moved into Settings.
	if !tt.HasText(i18n.T("gotta.newsession.title")) ||
		!tt.HasText(i18n.T("gotta.overview.title")) ||
		!tt.HasText(i18n.T("gotta.sidebar.projects")) {
		t.Fatalf("redesigned sidebar missing core controls: %v", tt.Texts())
	}
	for _, txt := range tt.Texts() {
		if txt == i18n.T("gotta.env.sidebar_hub") {
			t.Fatalf("sidebar should not show Agents & Machines row (moved to Settings): %v", tt.Texts())
		}
	}
	// Legacy duplicate outline filter input is hidden at rest, and idle Agents
	// rests as a compact header bar without reserving an empty 25% panel.
	if tt.HasText(i18n.T("gotta.outline.filter")) {
		t.Fatalf("redesigned sidebar still rendered legacy outline filter box: %v", tt.Texts())
	}
	if tt.HasText(i18n.T("gotta.outline.no_agents")) {
		t.Fatalf("idle Agents list should be compact instead of rendering empty body: %v", tt.Texts())
	}
}

func TestAgentsHubHeaderHostFilterSkillBadgeAndLaunchMode(t *testing.T) {
	testStore(t)
	w := newWS(t)
	dm := w.daemonMgrFor()
	claudePre, _ := agentcli.FindPreset("claude")
	codexPre, _ := agentcli.FindPreset("codex")
	dm.envProbes["local"] = agentcli.EnvProbeResult{
		TargetID: "local",
		Kind:     agentcli.EnvLocal,
		HomeDir:  `C:\Users\dev`,
		OS:       "windows",
		Arch:     "amd64",
		Agents: []agentcli.DetectedAgent{
			{Preset: claudePre, Installed: true, Path: `C:\bin\claude.exe`, Version: "1.2.3"},
			{Preset: codexPre, Installed: true, Path: `C:\bin\codex.exe`, Version: "0.9.0"},
		},
	}
	dm.hosts = []string{"local", "alpha-host", "beta-box"}

	w.OpenAgentsPage("local")
	ap := w.ActiveTab().Focused.Leaf.(*AgentsPane)
	ap.AgentID = "claude"
	ap.agentPickedManually = true

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 900)
	tt.Frame()

	for _, want := range []string{
		"This PC (Local)",
		"LOCAL",
		"windows amd64",
		i18n.T("gotta.agents.skill_missing"),
		i18n.T("gotta.agents.launch_chat"),
		i18n.T("gotta.agents.launch_cli"),
		"alpha-host",
		"beta-box",
	} {
		if !tt.HasText(want) {
			t.Fatalf("agents hub missing %q: %v", want, tt.Texts())
		}
	}

	// Host filter hides non-matching SSH hosts.
	ap.hostQuery = "alpha"
	tt.Frame()
	if !tt.HasText("alpha-host") || tt.HasText("beta-box") {
		t.Fatalf("host filter failed: alpha=%v beta=%v", tt.HasText("alpha-host"), tt.HasText("beta-box"))
	}

	// Switching between chat and CLI launch mode updates ap.useCLI.
	if err := tt.Click(i18n.T("gotta.agents.launch_cli")); err != nil {
		t.Fatalf("click launch_cli: %v", err)
	}
	tt.Frame()
	if !ap.useCLI {
		t.Fatal("expected ap.useCLI = true after clicking launch_cli")
	}

	// Clicking cards updates auto label without sticking on the first card.
	if err := tt.Click("Claude Code"); err != nil {
		t.Fatalf("click Claude Code card: %v", err)
	}
	tt.Frame()
	if ap.Label != "claude" || !ap.labelAuto {
		t.Fatalf("expected auto label claude, got %q (auto=%v)", ap.Label, ap.labelAuto)
	}
	if err := tt.Click("Codex CLI"); err != nil {
		t.Fatalf("click Codex CLI card: %v", err)
	}
	tt.Frame()
	if ap.Label != "codex" {
		t.Fatalf("expected auto label to update to codex, got %q", ap.Label)
	}
	// User-typed label stops auto overwrite.
	ap.Label = "my-custom"
	ap.labelAuto = false
	if err := tt.Click("Claude Code"); err != nil {
		t.Fatalf("click Claude Code card again: %v", err)
	}
	tt.Frame()
	if ap.Label != "my-custom" {
		t.Fatalf("custom label was overwritten: %q", ap.Label)
	}
}
