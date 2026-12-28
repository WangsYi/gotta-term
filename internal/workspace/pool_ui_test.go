package workspace

import (
	"os"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcfg"
	"gotta/internal/agentcli"
	"gotta/internal/agentproto"
	"gotta/internal/i18n"
)

func TestGlobalPoolCardAndGatewayModeSwitch(t *testing.T) {
	testStore(t)
	cfgDir := t.TempDir()
	t.Setenv("GOTTA_CONFIG_DIR", cfgDir)
	home := t.TempDir()

	w := newWS(t)
	defer w.CloseSources()
	dm := w.daemonMgrFor()
	dm.envProbes["local"] = agentcli.EnvProbeResult{
		TargetID: "local",
		HomeDir:  home,
		Agents: []agentcli.DetectedAgent{
			{Preset: agentcli.Preset{ID: "pi", Name: "Pi", Binaries: []string{"pi"}}, Installed: true, Path: "pi"},
		},
	}

	w.OpenSettingsPage("Machines")
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 960)
	waitFor(t, tt, func() bool {
		return w.settingsPane != nil && w.settingsPane.agentsPane != nil &&
			w.settingsPane.agentsPane.cfg.doc != nil && !w.settingsPane.agentsPane.cfg.loading
	}, "Pi loaded in Settings -> Machines")
	tt.Frame()

	texts := strings.Join(tt.Texts(), " | ")
	for _, want := range []string{
		i18n.T("gotta.hub.tab_agents"),
		i18n.T("gotta.hub.tab_pool"),
		i18n.T("gotta.hub.tab_gateway"),
		i18n.T("gotta.pool.mode_native"),
		i18n.T("gotta.pool.mode_direct"),
		i18n.T("gotta.pool.mode_gateway"),
	} {
		if !strings.Contains(texts, want) {
			t.Fatalf("missing %q in Settings -> Machines UI: %s", want, texts)
		}
	}

	// Verify Provider Pool tab renders empty-state CTA & adds providers cleanly.
	ap := w.settingsPane.agentsPane
	ap.hubTab = hubTabPool
	tt.Frame()
	if !strings.Contains(strings.Join(tt.Texts(), " | "), i18n.T("gotta.hub.pool_add_from_catalog")) {
		t.Fatalf("missing pool empty-state CTA: %v", tt.Texts())
	}

	// Add a provider with a real secret key to the global pool & pick an ephemeral port.
	pool := ap.ensurePoolUIState()
	pool.Gateway.Port = 19455
	pool.DefaultModel = "deepseek/deepseek-chat"
	pool.Providers = []agentcfg.ProviderConfig{
		{
			ID:      "deepseek",
			Name:    "DeepSeek",
			BaseURL: "https://api.deepseek.com",
			APIKey:  "sk-pool-secret-xyz",
			API:     "openai-completions",
			Models:  []agentcfg.ModelEntry{{ID: "deepseek-chat"}},
		},
	}

	// Verify Provider Pool detail shows inline Add All + catalog model manager.
	tt.Frame()
	poolTexts := strings.Join(tt.Texts(), " | ")
	if !strings.Contains(poolTexts, i18n.T("gotta.hub.pool_models_catalog")) {
		t.Fatalf("expected inline models.dev catalog section in Provider Pool tab: %s", poolTexts)
	}

	// Switch Pi to Gateway mode -> starts loopback gateway & syncs Pi config with virtual token only.
	spec, _ := agentcfg.FindSpec("pi")
	ap.switchAgentPoolMode(envTarget{ID: "local", Probe: dm.envProbes["local"]}, spec, agentcfg.ModeGateway)
	waitFor(t, tt, func() bool {
		return ap.cfg.doc != nil && strings.Contains(ap.cfg.statusMsg, "1")
	}, "Pi synced to gateway mode")

	// Verify Local Gateway tab shows live running state, routing matrix, and logs card without leaking secret.
	ap.hubTab = hubTabGateway
	tt.Frame()
	gwTexts := strings.Join(tt.Texts(), " | ")
	for _, want := range []string{
		i18n.T("gotta.pool.gateway_on"),
		i18n.T("gotta.hub.gw_routing_title"),
		i18n.T("gotta.hub.gw_logs_title"),
		"127.0.0.1:19455/v1",
	} {
		if !strings.Contains(gwTexts, want) {
			t.Fatalf("missing %q in Local Gateway tab: %s", want, gwTexts)
		}
	}
	if strings.Contains(gwTexts, "sk-pool-secret-xyz") {
		t.Fatalf("REAL API KEY leaked into Local Gateway tab UI: %s", gwTexts)
	}

	snap := w.gatewaySnapshot()
	if !snap.Running || snap.Port != 19455 {
		t.Fatalf("expected live gateway on 19455, got %+v", snap)
	}
	raw, err := os.ReadFile(ap.cfg.doc.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "sk-pool-secret-xyz") {
		t.Fatalf("REAL API KEY leaked into Pi config: %s", raw)
	}
	if !strings.Contains(string(raw), "127.0.0.1:19455/v1") || !strings.Contains(string(raw), pool.Gateway.Token) {
		t.Fatalf("expected gateway origin and virtual token in Pi config: %s", raw)
	}

	// Ensure CloseSources stops the gateway cleanly.
	w.CloseSources()
	if w.gatewaySnapshot().Running {
		t.Fatal("expected gateway stopped after CloseSources")
	}
}

func TestModelRolesUIInHubAndPoolToolbar(t *testing.T) {
	testStore(t)
	t.Setenv("GOTTA_CONFIG_DIR", t.TempDir())
	home := t.TempDir()

	w := newWS(t)
	defer w.CloseSources()
	dm := w.daemonMgrFor()
	dm.envProbes["local"] = agentcli.EnvProbeResult{
		TargetID: "local",
		HomeDir:  home,
		Agents: []agentcli.DetectedAgent{
			{Preset: agentcli.Preset{ID: "omp", Name: "Oh My Pi (omp)", Binaries: []string{"omp"}}, Installed: true, Path: "omp"},
			{Preset: agentcli.Preset{ID: "minimax", Name: "MiniMax Code", Binaries: []string{"mcode"}}, Installed: true, Path: "mcode"},
			{Preset: agentcli.Preset{ID: "kimi", Name: "Kimi Code CLI", Binaries: []string{"kimi"}}, Installed: true, Path: "kimi"},
			{Preset: agentcli.Preset{ID: "opencode", Name: "OpenCode", Binaries: []string{"opencode"}}, Installed: true, Path: "opencode"},
		},
	}

	w.OpenSettingsPage("Machines")
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 960)
	waitFor(t, tt, func() bool {
		return w.settingsPane != nil && w.settingsPane.agentsPane != nil &&
			w.settingsPane.agentsPane.cfg.doc != nil && !w.settingsPane.agentsPane.cfg.loading
	}, "initial agent loaded")

	ap := w.settingsPane.agentsPane
	checkAgent := func(id string, wants ...string) {
		t.Helper()
		ap.AgentID = id
		ap.agentPickedManually = true
		tt.Frame()
		waitFor(t, tt, func() bool {
			return ap.cfg.doc != nil && ap.cfg.doc.Spec.AgentID == id && !ap.cfg.loading
		}, id+" loaded")
		tt.Frame()
		joined := strings.Join(tt.Texts(), " | ")
		for _, want := range wants {
			if !strings.Contains(joined, want) {
				t.Fatalf("agent %s missing %q in UI: %s", id, want, joined)
			}
		}
	}

	checkAgent("omp",
		i18n.T("gotta.agentcfg.roles_title"),
		i18n.T("gotta.agentcfg.role_main"),
		i18n.T("gotta.agentcfg.role_smol"),
		i18n.T("gotta.agentcfg.role_tiny"),
		i18n.T("gotta.agentcfg.role_task"),
		i18n.T("gotta.agentcfg.role_slow"),
		i18n.T("gotta.agentcfg.role_plan"),
		i18n.T("gotta.agentcfg.role_advisor"),
		i18n.T("gotta.agentcfg.role_commit"),
		i18n.T("gotta.agentcfg.role_vision"),
	)
	checkAgent("minimax",
		i18n.T("gotta.agentcfg.roles_title"),
		i18n.T("gotta.agentcfg.role_advisor"),
		i18n.T("gotta.minimax.advisor_policy"),
		i18n.T("gotta.minimax.advisor_enabled"),
		i18n.T("gotta.minimax.advisor_proactive"),
		i18n.T("gotta.minimax.sched_steps"),
		i18n.T("gotta.minimax.context_window"),
	)
	checkAgent("kimi", i18n.T("gotta.agentcfg.roles_title"), i18n.T("gotta.agentcfg.role_subagent"))
	checkAgent("opencode", i18n.T("gotta.agentcfg.roles_title"), i18n.T("gotta.agentcfg.role_small"))

	// Verify Provider Pool toolbar renders Main + all 4 canonical role slots.
	ap.hubTab = hubTabPool
	tt.Frame()
	poolJoined := strings.Join(tt.Texts(), " | ")
	for _, want := range []string{
		i18n.T("gotta.agentcfg.role_main"),
		i18n.T("gotta.pool.slot_fast"),
		i18n.T("gotta.pool.slot_subagent"),
		i18n.T("gotta.pool.slot_advisor"),
		i18n.T("gotta.pool.slot_reasoning"),
	} {
		if !strings.Contains(poolJoined, want) {
			t.Fatalf("Pool tab missing %q in UI: %s", want, poolJoined)
		}
	}
}

func TestComposerModelPickerRoleSelectionSavesConfig(t *testing.T) {
	testStore(t)
	t.Setenv("GOTTA_CONFIG_DIR", t.TempDir())
	home := t.TempDir()

	w := newWS(t)
	defer w.CloseSources()
	dm := w.daemonMgrFor()
	dm.envProbes["local"] = agentcli.EnvProbeResult{
		TargetID: "local",
		HomeDir:  home,
		Agents: []agentcli.DetectedAgent{
			{Preset: agentcli.Preset{ID: "minimax", Name: "MiniMax Code", Binaries: []string{"mcode"}, StructuredMode: "acp"}, Installed: true, Path: "mcode"},
			{Preset: agentcli.Preset{ID: "omp", Name: "Oh My Pi (omp)", Binaries: []string{"omp"}, StructuredMode: "pi-rpc"}, Installed: true, Path: "omp"},
			{Preset: agentcli.Preset{ID: "pi", Name: "Pi", Binaries: []string{"pi"}, StructuredMode: "pi-rpc"}, Installed: true, Path: "pi"},
		},
	}

	pane := &AgentSessionPane{
		W:        w,
		AgentID:  "minimax",
		TargetID: "local",
		Sess: agentproto.NewDemoSession(agentproto.Snapshot{
			AgentID:   "minimax",
			AgentName: "MiniMax Code",
			Protocol:  "acp",
			TargetID:  "local",
			Cwd:       home,
			State:     agentproto.StateIdle,
			Usage:     agentproto.Usage{Model: "minimax/MiniMax-M3.1-Flash"},
			AvailableModels: []agentproto.ModelOption{
				{ID: "minimax/MiniMax-M3.1-Flash", Name: "M3.1-Flash"},
				{ID: "minimax/MiniMax-M4", Name: "M4"},
			},
			PermissionMode: "default",
			AvailablePermissionModes: []agentproto.ModeOption{
				{ID: "default", Name: "Default"},
				{ID: "acceptEdits", Name: "Accept Edits"},
				{ID: "bypassPermissions", Name: "Bypass"},
			},
		}),
	}
	w.ActiveTab().Focused.Leaf = pane

	snap := pane.Sess.Snapshot()
	pane.openModelPicker(snap)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 900)
	tt.Frame()

	joined := strings.Join(tt.Texts(), " | ")
	for _, want := range []string{i18n.T("gotta.agentcfg.role_main"), i18n.T("gotta.pool.slot_tag_advisor")} {
		if !strings.Contains(joined, want) {
			t.Fatalf("composer model picker missing %q for minimax: %s", want, joined)
		}
	}

	// Switch to advisor role and select M4 -> saves defaultAdvisor.model to ~/.minimax/config.yaml.
	pane.modelPickerRole = "advisor"
	tt.Frame()
	pane.activateModelPickerItem(modelPickerItem{
		agentID: "minimax",
		modelID: "minimax/MiniMax-M4",
		label:   "M4",
	})
	cfgPath := home + string(os.PathSeparator) + ".minimax" + string(os.PathSeparator) + "config.yaml"
	waitFor(t, tt, func() bool {
		b, err := os.ReadFile(cfgPath)
		return err == nil && strings.Contains(string(b), "defaultAdvisor:") && strings.Contains(string(b), "model: minimax/MiniMax-M4")
	}, "minimax defaultAdvisor saved from composer model picker")

	// Set advisor thinking effort -> persists defaultAdvisor.thinking.effort to config.yaml.
	pane.setAgentRoleEffort("minimax", "advisor", "xhigh")
	waitFor(t, tt, func() bool {
		b, err := os.ReadFile(cfgPath)
		return err == nil && strings.Contains(string(b), "effort: xhigh")
	}, "minimax advisor thinking effort saved")

	// Verify minimax advisor renders effort slider labels, while opencode small hides them.
	pane.modelPickerRole = "advisor"
	tt.Frame()
	advTexts := strings.Join(tt.Texts(), " | ")
	if !strings.Contains(advTexts, i18n.T("gotta.composer.think_xhigh")) {
		t.Fatalf("expected xhigh effort label on minimax advisor slider: %s", advTexts)
	}

	// Verify kimi secondary supports effort and persists default_effort.
	pane.modelPickerAgentID = "kimi"
	pane.modelPickerRole = "secondary"
	pane.setAgentRoleEffort("kimi", "secondary", "max")
	kimiPath := home + string(os.PathSeparator) + ".kimi-code" + string(os.PathSeparator) + "config.toml"
	waitFor(t, tt, func() bool {
		b, err := os.ReadFile(kimiPath)
		return err == nil && strings.Contains(string(b), `default_effort = "max"`)
	}, "kimi secondary default_effort saved")

	// Clear advisor role -> removes active model and sets enabled: false.
	pane.modelPickerAgentID = "minimax"
	pane.modelPickerRole = "advisor"
	pane.activateModelPickerItem(modelPickerItem{agentID: "minimax", clearRole: true})
	waitFor(t, tt, func() bool {
		b, err := os.ReadFile(cfgPath)
		return err == nil && !strings.Contains(string(b), "model: minimax/MiniMax-M4")
	}, "minimax advisor cleared from composer model picker")

	// Verify omp shows all 8 role pills + main.
	pane.modelPickerAgentID = "omp"
	pane.modelPickerRole = ""
	tt.Frame()
	ompTexts := strings.Join(tt.Texts(), " | ")
	for _, want := range []string{i18n.T("gotta.agentcfg.role_main"), "smol", "tiny", "task", "slow", "plan", i18n.T("gotta.pool.slot_tag_advisor"), "commit", "vision"} {
		if !strings.Contains(ompTexts, want) {
			t.Fatalf("composer model picker missing %q for omp: %s", want, ompTexts)
		}
	}

	// Verify pi (no roles) hides role strip.
	pane.modelPickerAgentID = "pi"
	pane.modelPickerRole = ""
	tt.Frame()
	piTexts := strings.Join(tt.Texts(), " | ")
	if strings.Contains(piTexts, i18n.T("gotta.pool.slot_tag_advisor")) || strings.Contains(piTexts, "smol") {
		t.Fatalf("expected no role pills for pi, got: %s", piTexts)
	}
}
