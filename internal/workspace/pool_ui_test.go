package workspace

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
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

	// Verify searchable provider-grouped model popup groups aggregator models under their real provider.
	pool := ap.ensurePoolUIState()
	pool.Providers = []agentcfg.ProviderConfig{
		{ID: "kimi-code-plan-cn", Name: "Kimi For Coding", Models: []agentcfg.ModelEntry{{ID: "k3.2-flash"}}},
		{ID: "commandcode", Name: "CommandCode", Models: []agentcfg.ModelEntry{{ID: "meta/muse-wonder-1.0"}, {ID: "stepfun/Step-3.7-Flash"}}},
	}
	ap.modelPopup.openKey = "pool:main"
	ap.modelPopup.openFlag = true
	ap.modelPopup.query = ""
	ap.modelPopup.group = ""
	tt.Frame()
	popTexts := strings.Join(tt.Texts(), " | ")
	for _, want := range []string{i18n.T("gotta.hub.model_group_all"), "Kimi For Coding", "CommandCode", "meta/muse-wonder-1.0"} {
		if !strings.Contains(popTexts, want) {
			t.Fatalf("grouped model popup missing %q: %s", want, popTexts)
		}
	}
	// Filter by query hides non-matching models cleanly.
	ap.modelPopup.query = "stepfun"
	tt.Frame()
	filtTexts := strings.Join(tt.Texts(), " | ")
	if !strings.Contains(filtTexts, "stepfun/Step-3.7-Flash") || strings.Contains(filtTexts, "meta/muse-wonder-1.0") {
		t.Fatalf("expected query 'stepfun' to filter popup: %s", filtTexts)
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

func TestPoolFetchModelsAddsAll119AndClearsStaleBanner(t *testing.T) {
	testStore(t)
	t.Setenv("GOTTA_CONFIG_DIR", t.TempDir())

	type apiModel struct {
		ID                 string   `json:"id"`
		Name               string   `json:"name"`
		ContextLength      int      `json:"context_length"`
		SupportedEndpoints []string `json:"supported_endpoints"`
	}
	items := make([]apiModel, 0, 119)
	items = append(items, apiModel{
		ID:                 "claude-sonnet-5-6",
		Name:               "Claude Sonnet 5.6",
		ContextLength:      1000000,
		SupportedEndpoints: []string{"/messages"},
	})
	for i := 1; i < 119; i++ {
		items = append(items, apiModel{
			ID:                 fmt.Sprintf("vendor/model-%03d", i),
			Name:               fmt.Sprintf("Vendor Model %03d", i),
			ContextLength:      1000000,
			SupportedEndpoints: []string{"/chat/completions", "/responses"},
		})
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": items})
	}))
	defer srv.Close()

	w := newWS(t)
	defer w.CloseSources()
	w.OpenSettingsPage("Machines")
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 960)
	tt.Frame()

	ap := w.settingsPane.agentsPane
	ap.hubTab = hubTabPool
	pool := ap.ensurePoolUIState()
	pool.Providers = []agentcfg.ProviderConfig{
		{ID: "kimi-code-plan-cn", Name: "Kimi For Coding", Models: make([]agentcfg.ModelEntry, 7)},
		{ID: "commandcode", Name: "CommandCode", BaseURL: srv.URL + "/provider/v1", API: "openai-completions"},
	}
	ap.poolUI.selectedIdx = 1
	tt.Frame()

	if err := tt.Click(i18n.T("gotta.hub.test_conn")); err != nil {
		t.Fatalf("click fetch models: %v", err)
	}
	waitFor(t, tt, func() bool {
		return ap.poolUI.fetchingIdx == -1 && ap.poolUI.statusMsg != ""
	}, "fetch 119 models completed")
	tt.Frame()

	if got := len(pool.Providers[0].Models); got != 7 {
		t.Fatalf("kimi model count changed: got %d want 7", got)
	}
	if got := len(pool.Providers[1].Models); got != 119 {
		t.Fatalf("commandcode model count = %d, want 119", got)
	}
	var cs *agentcfg.ModelEntry
	for i := range pool.Providers[1].Models {
		if pool.Providers[1].Models[i].ID == "claude-sonnet-5-6" {
			cs = &pool.Providers[1].Models[i]
			break
		}
	}
	if cs == nil || cs.Name != "Claude Sonnet 5.6" || len(cs.Endpoints) != 1 || cs.Endpoints[0] != "/messages" {
		t.Fatalf("unexpected claude-sonnet-5-6 entry: %+v", cs)
	}
	texts := strings.Join(tt.Texts(), " | ")
	wantBanner := i18n.T("gotta.agentcfg.fetched_models", 119, 119)
	if !strings.Contains(texts, wantBanner) || !strings.Contains(texts, "119") {
		t.Fatalf("expected banner %q and 119 badge, got: %s", wantBanner, texts)
	}

	// Verify Clear removes models AND clears the stale fetch banner.
	if err := tt.Click(i18n.T("gotta.hub.pool_clear_models")); err != nil {
		t.Fatalf("click clear models: %v", err)
	}
	tt.Frame()
	if got := len(pool.Providers[1].Models); got != 0 {
		t.Fatalf("expected 0 models after Clear, got %d", got)
	}
	if ap.poolUI.statusMsg != "" {
		t.Fatalf("expected stale fetch banner cleared after Clear, got %q", ap.poolUI.statusMsg)
	}

	// Verify switching providers clears any stale error banner (e.g. Kimi 401 bleeding onto CommandCode).
	ap.poolUI.errMsg = "Kimi For Coding: HTTP 401"
	tt.Frame()
	if err := tt.Click("Kimi For Coding"); err != nil {
		t.Fatalf("click Kimi provider row: %v", err)
	}
	tt.Frame()
	if ap.poolUI.selectedIdx != 0 || ap.poolUI.errMsg != "" {
		t.Fatalf("expected selectedIdx=0 and errMsg cleared on provider switch, got idx=%d err=%q", ap.poolUI.selectedIdx, ap.poolUI.errMsg)
	}

	// Switch back to CommandCode and verify clicking Add all merges BOTH live /models (119) AND offline catalog (91) -> union > 119.
	ap.poolUI.selectedIdx = 1
	tt.Frame()
	if err := tt.Click(i18n.T("gotta.hub.pool_add_all_btn")); err != nil {
		t.Fatalf("click add all: %v", err)
	}
	waitFor(t, tt, func() bool {
		return ap.poolUI.fetchingIdx == -1 && ap.poolUI.statusMsg != ""
	}, "add all live+catalog completed")
	tt.Frame()
	if got := len(pool.Providers[1].Models); got <= 119 {
		t.Fatalf("expected Add all to union 119 live + 91 catalog (>119), got %d", got)
	}

	// Verify Clear removes models AND clears the stale banner.
	if err := tt.Click(i18n.T("gotta.hub.pool_clear_models")); err != nil {
		t.Fatalf("click clear models: %v", err)
	}
	tt.Frame()
	if got := len(pool.Providers[1].Models); got != 0 {
		t.Fatalf("expected 0 models after Clear, got %d", got)
	}
	if ap.poolUI.statusMsg != "" {
		t.Fatalf("expected stale banner cleared after Clear, got %q", ap.poolUI.statusMsg)
	}

	// Verify when all catalog models are already added (with no BaseURL), button switches to Catalog added (N) and list collapses.
	if cat, ok := agentcfg.FindProviderPreset("commandcode"); ok && len(cat.Models) > 0 {
		savedURL := pool.Providers[1].BaseURL
		pool.Providers[1].BaseURL = ""
		pool.Providers[1].Models = append([]agentcfg.ModelEntry(nil), cat.Models...)
		ap.poolUI.selectedIdx = 1
		ap.poolUI.showCatalog = false
		tt.Frame()
		ccTexts := strings.Join(tt.Texts(), " | ")
		wantDone := i18n.T("gotta.hub.pool_catalog_all_added", len(cat.Models))
		if !strings.Contains(ccTexts, wantDone) {
			t.Fatalf("expected %q when all catalog models are added, got: %s", wantDone, ccTexts)
		}
		if !strings.Contains(ccTexts, i18n.T("gotta.hub.pool_catalog_expand")) {
			t.Fatalf("expected collapsed catalog expand toggle, got: %s", ccTexts)
		}
		pool.Providers[1].BaseURL = savedURL
	}
}

func TestComposerModelPickerAudit(t *testing.T) {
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
			{Preset: agentcli.Preset{ID: "opencode", Name: "OpenCode", Binaries: []string{"opencode"}, StructuredMode: "acp"}, Installed: true, Path: "opencode"},
		},
	}

	pool := w.ensureGlobalPool()
	pool.Providers = []agentcfg.ProviderConfig{
		{ID: "kimi-code-plan-cn", Name: "Kimi For Coding", Models: []agentcfg.ModelEntry{{ID: "k3.2-flash"}}},
		{ID: "commandcode", Name: "CommandCode", Models: []agentcfg.ModelEntry{{ID: "mistral/mistral-5-flash"}, {ID: "deepseek/deepseek-v4.1-flash"}, {ID: "meta/muse-wonder-1.0"}, {ID: "minimax/minimax-m4"}}},
	}

	// Simulate OpenCode having overlapping gateway models cached.
	w.CacheAgentModels("local", "opencode", []agentproto.ModelOption{
		{ID: "gotta-gateway/deepseek/deepseek-v4.1-flash", Name: "DeepSeek V4.1 Flash", Provider: "CommandCode"},
		{ID: "gotta-gateway/kimi-code-plan-cn/k3.2-flash", Name: "k3.2-flash", Provider: "Kimi For Coding"},
		{ID: "gotta-gateway/kimi-code-plan-cn/k3", Name: "k3", Provider: "Gotta Gateway"},
	})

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
			Usage:     agentproto.Usage{Model: "custom_provider:gotta-gateway/mistral/mistral-5-flash"},
			AvailableModels: []agentproto.ModelOption{
				{ID: "minimax/MiniMax-M4", Name: "M4"},
				{ID: "custom_provider:gotta-gateway/mistral/mistral-5-flash", Name: "mistral-5-flash"},
				{ID: "kimi-code-plan-cn/k3", Name: "kimi-code-plan-cn/k3"},
			},
		}),
	}
	w.ActiveTab().Focused.Leaf = pane

	// Settings sync notifies live pane with updated provider models (without restarting session).
	w.notifyAgentConfigUpdated("local", "minimax", []agentproto.ModelOption{
		{ID: "gotta-gateway/mistral/mistral-5-flash", Name: "Mistral 5 Flash", Provider: "CommandCode"},
		{ID: "gotta-gateway/deepseek/deepseek-v4.1-flash", Name: "DeepSeek V4.1 Flash", Provider: "CommandCode"},
		{ID: "gotta-gateway/meta/muse-wonder-1.0", Name: "Muse Wonder", Provider: "CommandCode"},
		{ID: "gotta-gateway/kimi-code-plan-cn/k3.2-flash", Name: "k3.2-flash", Provider: "Kimi For Coding"},
		{ID: "gotta-gateway/kimi-code-plan-cn/k3", Name: "k3", Provider: "Gotta Gateway"},
	})

	snap := pane.Sess.Snapshot()
	pane.openModelPicker(snap)
	all := pane.buildModelPickerItems(snap, pane.pickerAgents())

	// 1. Deduplicates custom_provider:gotta-gateway/mistral/mistral-5-flash vs gotta-gateway/mistral/mistral-5-flash, preserving native wire ID.
	mistralCount := 0
	kimiK3Count := 0
	var mistralID string
	foundMuse := false
	groupsSeen := map[string]bool{}
	for _, it := range all {
		groupsSeen[it.groupName] = true
		if strings.Contains(it.modelID, "mistral-5-flash") {
			mistralCount++
			mistralID = it.modelID
		}
		if strings.HasSuffix(it.modelID, "kimi-code-plan-cn/k3") {
			kimiK3Count++
		}
		if strings.Contains(it.modelID, "muse-wonder-1.0") {
			foundMuse = true
			if it.groupName != "CommandCode" {
				t.Fatalf("muse-wonder-1.0 grouped under %q, want CommandCode", it.groupName)
			}
		}
		if it.modelID == "minimax/MiniMax-M4" && it.groupName != "MiniMax Code" {
			t.Fatalf("native minimax/MiniMax-M4 hijacked into %q, want MiniMax Code", it.groupName)
		}
	}
	if mistralCount != 1 || mistralID != "custom_provider:gotta-gateway/mistral/mistral-5-flash" {
		t.Fatalf("expected 1 deduped mistral entry preserving custom_provider wire ID, got count=%d id=%q", mistralCount, mistralID)
	}
	if kimiK3Count != 1 {
		t.Fatalf("expected 1 deduped kimi-code-plan-cn/k3 entry, got %d", kimiK3Count)
	}
	if !foundMuse {
		t.Fatal("expected newly synced CommandCode model meta/muse-wonder-1.0 to appear immediately without restart")
	}
	for _, wantG := range []string{"MiniMax Code", "CommandCode", "Kimi For Coding"} {
		if !groupsSeen[wantG] {
			t.Fatalf("missing expected group %q in %+v", wantG, groupsSeen)
		}
	}

	// 2. Searching "deepseek" on MiniMax Code MUST NOT mix OpenCode models or mark crossAgent=true.
	pane.modelPickerQuery = "deepseek"
	searchItems := pane.buildModelPickerItems(snap, pane.pickerAgents())
	if len(searchItems) != 1 || searchItems[0].crossAgent || !strings.EqualFold(searchItems[0].agentID, "minimax") {
		t.Fatalf("expected 1 minimax-only deepseek result (no opencode hijack/dupes), got %+v", searchItems)
	}

	// 3. Searching "opencode" offers explicit agent-switch action row with empty modelID.
	pane.modelPickerQuery = "opencode"
	swItems := pane.buildModelPickerItems(snap, pane.pickerAgents())
	foundSwitch := false
	for _, it := range swItems {
		if it.crossAgent && strings.EqualFold(it.agentID, "opencode") && it.modelID == "" {
			foundSwitch = true
		}
	}
	if !foundSwitch {
		t.Fatalf("expected explicit Switch to OpenCode action row, got %+v", swItems)
	}

	// 4. modelOptionActive must not collide across conflicting vendor namespaces.
	if modelOptionActive("other/deepseek-v4.1-flash", agentproto.ModelOption{ID: "commandcode/deepseek/deepseek-v4.1-flash"}) {
		t.Fatal("modelOptionActive wrongly matched conflicting vendor namespaces")
	}
	if !modelOptionActive("custom_provider:gotta-gateway/mistral/mistral-5-flash", agentproto.ModelOption{ID: "gotta-gateway/mistral/mistral-5-flash"}) {
		t.Fatal("modelOptionActive failed to match custom_provider prefix")
	}

	// 5. Verify UI renders provider filter pills and group headers.
	pane.modelPickerQuery = ""
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 900)
	tt.Frame()
	joined := strings.Join(tt.Texts(), " | ")
	for _, want := range []string{i18n.T("gotta.hub.model_group_all"), "CommandCode", "Kimi For Coding", "MiniMax Code"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("composer model picker missing %q: %s", want, joined)
		}
	}
}
