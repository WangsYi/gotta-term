package workspace

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcli"
	"gotta/internal/i18n"
)

func TestAgentsPaneShowsInstallMethodUpdateBadgeAndUpgradeStates(t *testing.T) {
	testStore(t)
	w := newWS(t)
	dm := w.daemonMgrFor()

	opencode, _ := agentcli.FindPreset("opencode")
	pi, _ := agentcli.FindPreset("pi")
	agy, _ := agentcli.FindPreset("agy")

	agOC := agentcli.DetectedAgent{
		Preset:         opencode,
		Installed:      true,
		Path:           `C:\Users\u\scoop\apps\nodejs\current\bin\opencode.cmd`,
		Version:        "1.10.0",
		InstallMethod:  agentcli.InstallNPM,
		InstallPackage: "@opencode/cli",
	}
	agPi := agentcli.DetectedAgent{
		Preset:         pi,
		Installed:      true,
		Path:           `C:\Users\u\.pi\agent\bin\pi.cmd`,
		Version:        "0.40.0",
		InstallMethod:  agentcli.InstallNative,
		InstallPackage: "@earendil-works/pi-coding-agent",
	}
	agAgy := agentcli.DetectedAgent{
		Preset:        agy,
		Installed:     true,
		Path:          `C:\Users\u\AppData\Local\agy\bin\agy.exe`,
		Version:       "1.2.3",
		InstallMethod: agentcli.InstallNative,
	}

	dm.envProbes["local"] = agentcli.EnvProbeResult{
		TargetID: "local",
		Kind:     agentcli.EnvLocal,
		OS:       "windows",
		Arch:     "amd64",
		ProbedAt: time.Now(),
		Agents:   []agentcli.DetectedAgent{agOC, agPi, agAgy},
	}
	dm.latestVersions[agentcli.LatestCacheKey(agOC)] = agentcli.LatestInfo{
		Version:   "1.11.0",
		Source:    "npm",
		Package:   "@opencode/cli",
		CheckedAt: time.Now(),
	}
	dm.agentUpgrades[agentUpgradeKey("local", "pi")] = &agentUpgradeState{
		Running:  true,
		Command:  "pi update self",
		LastLine: "Downloading v0.41.0...",
	}
	dm.agentUpgrades[agentUpgradeKey("local", "agy")] = &agentUpgradeState{
		Done:     true,
		Command:  "agy update",
		Err:      "access denied",
		LastLine: "file in use",
	}

	ap := NewAgentsPane(w, "local")
	tt := ui.NewTester(func(c *ui.Context) { ap.View(c) }, 1100, 820)
	tt.Frame()

	for _, want := range []string{
		"npm",
		"native",
		"v1.10.0 → v1.11.0",
		i18n.T("gotta.env.upgrade_all", 1),
		i18n.T("gotta.env.check_updates"),
		i18n.T("gotta.env.upgrading"),
		"Downloading v0.41.0...",
		i18n.T("gotta.env.upgrade_retry"),
		i18n.T("gotta.env.upgrade_in_terminal"),
		i18n.T("gotta.env.upgrade_dismiss"),
	} {
		if !tt.HasText(want) {
			t.Fatalf("expected AgentsPane to show %q", want)
		}
	}

	// Dismissing the failed upgrade strip removes it cleanly.
	w.DismissAgentUpgrade("local", "agy")
	tt.Frame()
	if tt.HasText(i18n.T("gotta.env.upgrade_retry")) {
		t.Fatal("expected retry action to disappear after DismissAgentUpgrade")
	}
}
