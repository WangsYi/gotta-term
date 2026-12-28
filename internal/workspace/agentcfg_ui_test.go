package workspace

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcfg"
	"gotta/internal/agentcli"
	"gotta/internal/i18n"
	"gotta/internal/vfs"
)

func TestAgentCfgUI_MultiProviderAuthRemoveSaveAndFetch(t *testing.T) {
	testStore(t)
	home := t.TempDir()
	spec, ok := agentcfg.FindSpec("pi")
	if !ok {
		t.Fatal("missing pi spec")
	}
	now := time.Now()
	futureMs := now.Add(3 * time.Hour).UnixMilli()
	pastMs := now.Add(-2 * time.Hour).UnixMilli()

	// Seed isolated Pi models.json, settings.json, and multi-provider auth.json.
	modelsPath := filepath.Join(home, filepath.FromSlash(spec.ConfigRelPath))
	settingsPath := filepath.Join(home, filepath.FromSlash(spec.SettingsRelPath))
	authPath := filepath.Join(home, filepath.FromSlash(spec.AuthRelPath))
	if err := os.MkdirAll(filepath.Dir(modelsPath), 0o700); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"qwen-3.5-coder","context_window":131072},{"id":"deepseek-r1"}]}`))
	}))
	defer srv.Close()

	modelsJSON := fmt.Sprintf(`{"providers":{"anthropic":{"api":"anthropic-messages","models":[{"id":"claude-sonnet-4","name":"Claude Sonnet 4"}]},"litellm":{"baseUrl":"%s/v1","api":"openai-completions","models":[{"id":"deepseek-r1","name":"DeepSeek R1"}]}}}`, srv.URL)
	settingsJSON := `{"defaultProvider":"litellm","defaultModel":"deepseek-r1"}`
	authJSON := fmt.Sprintf(`{
  "anthropic": {"type": "oauth", "access": "tok-secret-a", "expires": %d, "email": "dev@example.com"},
  "openai-codex": {"type": "oauth", "access": "tok-secret-b", "expires": %d},
  "deepseek": {"type": "api_key", "key": "sk-secret-c"}
}`, futureMs, pastMs)

	if err := os.WriteFile(modelsPath, []byte(modelsJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settingsPath, []byte(settingsJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(authPath, []byte(authJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	w := newWS(t)
	defer w.CloseSources()
	// Seed a probed local environment pointing to our isolated home dir.
	dm := w.daemonMgrFor()
	dm.envProbes["local"] = agentcli.EnvProbeResult{
		TargetID: "local",
		HomeDir:  home,
		Agents: []agentcli.DetectedAgent{
			{Preset: agentcli.Preset{ID: "pi", Name: "Pi", Binaries: []string{"pi"}}, Installed: true, Path: "pi"},
		},
	}

	ap := NewAgentsPane(w, "local")
	ap.AgentID = "pi"
	ap.agentPickedManually = true
	w.pushTabIn(ap, "Agents", w.curSpaceKey())

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 960)
	waitFor(t, tt, func() bool {
		return ap.cfg.doc != nil && !ap.cfg.loading
	}, "Pi config & auth loaded")
	tt.Frame()

	// 1. Verify all 3 auth pills render without leaking raw secrets.
	texts := strings.Join(tt.Texts(), " | ")
	for _, want := range []string{"anthropic · OAuth", "openai-codex · OAuth", "deepseek · Key"} {
		if !strings.Contains(texts, want) {
			t.Fatalf("missing auth pill %q in UI texts: %s", want, texts)
		}
	}
	for _, secret := range []string{"tok-secret-a", "tok-secret-b", "sk-secret-c"} {
		if strings.Contains(texts, secret) {
			t.Fatalf("SECRET LEAKED into UI texts: %s", secret)
		}
	}

	// 2. Verify Fetch /v1/models adds only the new model (deduping deepseek-r1).
	litellmIdx := -1
	for i, p := range ap.cfg.doc.Providers {
		if p.ID == "litellm" {
			litellmIdx = i
		}
	}
	if litellmIdx < 0 {
		t.Fatalf("expected litellm provider loaded, got %+v", ap.cfg.doc.Providers)
	}
	ap.fetchProviderModels(litellmIdx)
	waitFor(t, tt, func() bool {
		return ap.cfg.fetchingIdx == -1 && len(ap.cfg.doc.Providers[litellmIdx].Models) == 2
	}, "fetched models merged without duplicate")

	// 3. Verify single-provider auth removal keeps the other 2 entries and writes .bak.
	sel := envTarget{ID: "local", Probe: dm.envProbes["local"]}
	ap.removeAuthEntry(sel, "openai-codex")
	waitFor(t, tt, func() bool {
		return len(ap.cfg.doc.AuthEntries) == 2
	}, "openai-codex removed")
	afterAuth, err := os.ReadFile(authPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(afterAuth), "openai-codex") || !strings.Contains(string(afterAuth), "anthropic") || !strings.Contains(string(afterAuth), "deepseek") {
		t.Fatalf("unexpected auth.json after remove: %s", string(afterAuth))
	}
	if _, err := os.Stat(authPath + ".bak"); err != nil {
		t.Fatalf("expected auth.json.bak created: %v", err)
	}

	// 4. Verify Save persists default model to settings.json + .bak.
	ap.cfg.doc.DefaultModel = "litellm/qwen-3.5-coder"
	ap.saveAgentCfg(sel)
	waitFor(t, tt, func() bool {
		return !ap.cfg.saving && ap.cfg.showSavedHint
	}, "config saved")
	afterSet, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(afterSet), "qwen-3.5-coder") {
		t.Fatalf("settings.json missing updated defaultModel: %s", string(afterSet))
	}
	if _, err := os.Stat(settingsPath + ".bak"); err != nil {
		t.Fatalf("expected settings.json.bak created: %v", err)
	}

	// 5. Verify reloading from disk matches saved state cleanly.
	reloaded, err := agentcfg.Load(vfs.Local, "local", home, spec)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.DefaultModel != "litellm/qwen-3.5-coder" || len(reloaded.AuthEntries) != 2 {
		t.Fatalf("reloaded doc mismatch: %+v", reloaded)
	}
}

func TestSettingsMachinesPageRendersModelConfigCard(t *testing.T) {
	testStore(t)
	home := t.TempDir()
	piDir := filepath.Join(home, ".pi", "agent")
	if err := os.MkdirAll(piDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(piDir, "models.json"), []byte(`{"providers":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}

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
	}, "embedded Settings Machines model config loaded")
	tt.Frame()

	texts := strings.Join(tt.Texts(), " | ")
	for _, want := range []string{
		i18n.T("gotta.hub.tab_agents"),
		i18n.T("gotta.hub.tab_pool"),
		i18n.T("gotta.hub.tab_gateway"),
		"Pi",
		i18n.T("gotta.agentcfg.providers"),
		i18n.T("gotta.agentcfg.add_provider"),
		i18n.T("gotta.pool.mode_native"),
		i18n.T("gotta.pool.mode_direct"),
		i18n.T("gotta.pool.mode_gateway"),
	} {
		if !strings.Contains(texts, want) {
			t.Fatalf("Settings -> Machines missing %q in UI: %s", want, texts)
		}
	}
}

func TestSortDetectedAgentsInstalledFirstThenAlphabetical(t *testing.T) {
	in := []agentcli.DetectedAgent{
		{Preset: agentcli.Preset{ID: "zed", Name: "Zed ACP"}, Installed: false},
		{Preset: agentcli.Preset{ID: "pi", Name: "Pi"}, Installed: true},
		{Preset: agentcli.Preset{ID: "aider", Name: "Aider"}, Installed: false},
		{Preset: agentcli.Preset{ID: "codex", Name: "Codex CLI"}, Installed: true},
		{Preset: agentcli.Preset{ID: "agy", Name: "Antigravity (agy)"}, Installed: true},
		{Preset: agentcli.Preset{ID: "claude", Name: "Claude Code"}, Installed: false},
	}
	got := sortDetectedAgents(in)
	want := []string{"agy", "codex", "pi", "aider", "claude", "zed"}
	if len(got) != len(want) {
		t.Fatalf("len = %d, want %d", len(got), len(want))
	}
	for i, w := range want {
		if got[i].Preset.ID != w {
			t.Fatalf("index %d = %s (%s), want %s (full=%+v)", i, got[i].Preset.ID, got[i].Preset.Name, w, got)
		}
	}
}

func TestLaunchAgentLoginBuildsLoginArgvAndClosesSettings(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()
	w.settingsOpen = true

	spec, ok := agentcfg.FindSpec("minimax")
	if !ok || len(spec.LoginArgs) == 0 {
		t.Fatalf("expected minimax login args, got %+v", spec)
	}
	preset, ok := agentcli.FindPreset("minimax")
	if !ok {
		t.Fatal("missing minimax preset")
	}
	argv := agentcli.BuildCommand(preset, `C:\Users\me\.minimax-code\mcode.cmd`, agentcli.LaunchOptions{
		ExtraArgs: spec.LoginArgs,
	})
	if len(argv) != 2 || argv[1] != "login" {
		t.Fatalf("unexpected login argv: %v", argv)
	}

	ap := NewAgentsPane(w, "local")
	ap.Cwd = t.TempDir()
	ap.launchAgentLogin(envTarget{ID: "local"}, agentcli.DetectedAgent{
		Preset:    preset,
		Installed: true,
		Path:      "cmd.exe",
	})
	if w.settingsOpen {
		t.Fatal("expected settings modal closed after clicking Login")
	}
}

func TestMiniMaxMultiMethodLoginCustomProviderAndWrappedModels(t *testing.T) {
	testStore(t)
	home := t.TempDir()
	mmDir := filepath.Join(home, ".minimax")
	if err := os.MkdirAll(mmDir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfgYAML := `defaultModel: relay-a/model-1
minimaxModelSource: token_plan
custom_provider:
  relay-a:
    name: Relay A
    kind: custom
    enabled: true
    api: openai-completions
    options:
      baseURL: https://relay-a.example.com/v1
      apiKey: sk-a
    models:
      model-1: {}
      model-2: {}
      model-3: {}
      model-4: {}
      model-5: {}
      model-6: {}
      model-7: {}
      model-8: {}
`
	if err := os.WriteFile(filepath.Join(mmDir, "config.yaml"), []byte(cfgYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	w := newWS(t)
	defer w.CloseSources()
	dm := w.daemonMgrFor()
	dm.envProbes["local"] = agentcli.EnvProbeResult{
		TargetID: "local",
		HomeDir:  home,
		Agents: []agentcli.DetectedAgent{
			{Preset: agentcli.Preset{ID: "minimax", Name: "MiniMax Code", Binaries: []string{"mcode"}}, Installed: true, Path: "mcode"},
		},
	}

	w.OpenSettingsPage("Machines")
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 960)
	waitFor(t, tt, func() bool {
		return w.settingsPane != nil && w.settingsPane.agentsPane != nil &&
			w.settingsPane.agentsPane.cfg.doc != nil && !w.settingsPane.agentsPane.cfg.loading
	}, "MiniMax config loaded in Settings -> Machines")
	tt.Frame()

	texts := strings.Join(tt.Texts(), " | ")
	// 1. Source badge visible.
	if !strings.Contains(texts, i18n.T("gotta.agentcfg.source_label", "token_plan")) {
		t.Fatalf("missing minimaxModelSource badge: %s", texts)
	}
	// 2. All 8 models visible (not truncated at 6 with +2!).
	for _, m := range []string{"model-1", "model-6", "model-7", "model-8"} {
		if !strings.Contains(texts, m) {
			t.Fatalf("expected wrapped model chip %q visible: %s", m, texts)
		}
	}
	if strings.Contains(texts, "+2") {
		t.Fatalf("unexpected +2 truncation badge: %s", texts)
	}

	// 3. Adding custom provider creates a second provider card with unique ID.
	ap := w.settingsPane.agentsPane
	spec, _ := agentcfg.FindSpec("minimax")
	ap.addProviderCard(ap.cfg.doc, spec, "")
	ap.addProviderCard(ap.cfg.doc, spec, "")
	if len(ap.cfg.doc.Providers) != 3 || ap.cfg.doc.Providers[1].ID != "custom" || ap.cfg.doc.Providers[2].ID != "custom-2" {
		t.Fatalf("unexpected providers after adding custom cards: %+v", ap.cfg.doc.Providers)
	}

	// 4. Choosing official API key method opens inline key editor without opening terminal.
	ap.launchAgentLoginMethod(envTarget{ID: "local"}, dm.envProbes["local"].Agents[0], agentcfg.LoginMethod{
		ID:       "official-key",
		Kind:     "api_key",
		Provider: "minimax",
	})
	tt.Frame()
	if !ap.cfg.showOfficialKey {
		t.Fatal("expected inline official API key editor open")
	}
	if !strings.Contains(strings.Join(tt.Texts(), " | "), i18n.T("gotta.agentcfg.official_key_apply")) {
		t.Fatalf("inline official API key Apply button missing: %v", tt.Texts())
	}
}

func TestSearchableProviderPickerAndCatalogModels(t *testing.T) {
	testStore(t)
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
	}, "Pi config loaded in Settings -> Machines")
	tt.Frame()

	ap := w.settingsPane.agentsPane
	ap.cfg.showProviderPicker = true
	ap.cfg.providerQuery = "siliconflow"
	tt.Frame()

	texts := strings.Join(tt.Texts(), " | ")
	if !strings.Contains(texts, "siliconflow-cn") {
		t.Fatalf("expected siliconflow-cn in filtered picker texts: %s", texts)
	}
	if !strings.Contains(texts, i18n.T("gotta.agentcfg.custom_provider")) {
		t.Fatalf("expected custom provider button in picker: %s", texts)
	}

	spec, _ := agentcfg.FindSpec("pi")
	ap.addProviderCard(ap.cfg.doc, spec, "siliconflow-cn")
	if len(ap.cfg.doc.Providers) != 1 || ap.cfg.doc.Providers[0].BaseURL == "" {
		t.Fatalf("expected siliconflow-cn card with BaseURL, got %+v", ap.cfg.doc.Providers)
	}
	cat, ok := agentcfg.FindProviderPreset("siliconflow-cn")
	if !ok || len(cat.Models) == 0 {
		t.Fatalf("expected bundled models for siliconflow-cn, got ok=%v len=%d", ok, len(cat.Models))
	}
	mergeCatalogModels(&ap.cfg.doc.Providers[0], cat.Models[:1])
	mergeCatalogModels(&ap.cfg.doc.Providers[0], cat.Models[:1])
	if len(ap.cfg.doc.Providers[0].Models) != 1 {
		t.Fatalf("expected deduped catalog model merge, got %d", len(ap.cfg.doc.Providers[0].Models))
	}
	tt.Frame()
	if !strings.Contains(strings.Join(tt.Texts(), " | "), i18n.T("gotta.agentcfg.catalog_models")) {
		t.Fatalf("expected catalog models button on provider card: %v", tt.Texts())
	}
}
