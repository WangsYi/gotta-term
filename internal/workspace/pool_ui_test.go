package workspace

import (
	"os"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcfg"
	"gotta/internal/agentcli"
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
		i18n.T("gotta.pool.title"),
		i18n.T("gotta.pool.sync_all"),
		i18n.T("gotta.pool.mode_native"),
		i18n.T("gotta.pool.mode_direct"),
		i18n.T("gotta.pool.mode_gateway"),
	} {
		if !strings.Contains(texts, want) {
			t.Fatalf("missing %q in Settings -> Machines UI: %s", want, texts)
		}
	}

	// Add a provider with a real secret key to the global pool & pick an ephemeral port.
	ap := w.settingsPane.agentsPane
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

	// Switch Pi to Gateway mode -> starts loopback gateway & syncs Pi config with virtual token only.
	spec, _ := agentcfg.FindSpec("pi")
	ap.switchAgentPoolMode(envTarget{ID: "local", Probe: dm.envProbes["local"]}, spec, agentcfg.ModeGateway)
	waitFor(t, tt, func() bool {
		return ap.cfg.doc != nil && strings.Contains(ap.cfg.statusMsg, "1")
	}, "Pi synced to gateway mode")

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
