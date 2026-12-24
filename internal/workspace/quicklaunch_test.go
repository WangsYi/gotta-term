package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcli"
	"gotta/internal/i18n"
)

func TestQuickLaunchModalScratchDefaultAndOneClickLaunch(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	dm := w.daemonMgrFor()
	claudePre, ok := agentcli.FindPreset("claude")
	if !ok {
		t.Fatal("missing claude preset")
	}
	piPre, ok := agentcli.FindPreset("pi")
	if !ok {
		t.Fatal("missing pi preset")
	}
	dm.envProbes["local"] = agentcli.EnvProbeResult{
		TargetID: "local",
		Kind:     agentcli.EnvLocal,
		HomeDir:  `C:\Users\dev`,
		Agents: []agentcli.DetectedAgent{
			{Preset: claudePre, Installed: true, Path: `C:\bin\claude.exe`, Version: "2.3.4"},
			{Preset: piPre, Installed: true, Path: `C:\bin\pi.cmd`, Version: "1.11.0"},
		},
	}

	// Opening Quick Launch with no tabs creates NO extra "New Session" tab
	// and anchors to local ~/gotta-scratch.
	w.Tabs = nil
	w.Active = -1
	w.OpenNewSession("", "")
	if len(w.Tabs) != 0 {
		t.Fatalf("OpenNewSession created %d tab(s), want 0", len(w.Tabs))
	}
	if w.quickLaunch == nil || !w.quickLaunch.open {
		t.Fatal("expected quickLaunch modal to be open")
	}
	if !isScratchProject(w.quickLaunch.targetID, w.quickLaunch.cwd) {
		t.Fatalf("expected scratch project default, got (%q, %q)", w.quickLaunch.targetID, w.quickLaunch.cwd)
	}
	if fi, err := os.Stat(scratchProjectDir()); err != nil || !fi.IsDir() {
		t.Fatalf("expected scratch dir %q to exist: err=%v", scratchProjectDir(), err)
	}

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 800)
	tt.Frame()

	for _, want := range []string{
		i18n.T("gotta.project.scratch"),
		"~/gotta-scratch",
		i18n.T("gotta.quicklaunch.terminal"),
		"Claude Code",
		"Pi",
		"CLI",
	} {
		if !tt.HasText(want) {
			t.Fatalf("Quick Launch modal missing %q in %v", want, tt.Texts())
		}
	}

	// Verify 1-click Terminal launch closes modal and opens a tab in ~/gotta-scratch.
	if err := tt.Click(i18n.T("gotta.quicklaunch.terminal")); err != nil {
		t.Fatalf("click Terminal: %v", err)
	}
	tt.Frame()
	if w.quickLaunch != nil && w.quickLaunch.open {
		t.Fatal("expected modal closed after Terminal launch")
	}
	if len(w.Tabs) != 1 {
		t.Fatalf("tabs = %d, want 1 after Terminal launch", len(w.Tabs))
	}
	if got := w.Tabs[0].FocusedCWD(); !strings.EqualFold(filepath.Clean(got), filepath.Clean(scratchProjectDir())) {
		t.Fatalf("Terminal cwd = %q, want %q", got, scratchProjectDir())
	}

	// Verify Escape closes modal cleanly without creating a tab.
	projDir := t.TempDir()
	w.AddProject("local", projDir)
	w.OpenNewSession("local", projDir)
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if w.quickLaunch != nil && w.quickLaunch.open {
		t.Fatal("expected Escape to close Quick Launch modal")
	}
	if len(w.Tabs) != 1 {
		t.Fatalf("Escape should not create a tab; tabs=%d", len(w.Tabs))
	}

	// Verify clicking CLI chip on a dual-mode agent calls raw CLI launch (not bubbling default launch).
	w.OpenNewSession("local", projDir)
	tt.Frame()
	if err := tt.Click("Pi CLI"); err != nil {
		t.Fatalf("click Pi CLI chip: %v (texts=%v)", err, tt.Texts())
	}
	tt.Frame()
	if w.quickLaunch != nil && w.quickLaunch.open {
		t.Fatal("expected modal closed after clicking Pi CLI chip")
	}
}

func TestQuickLaunchProjectDropdownCleanAndMachineSearch(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	// Seed several remote hosts to ensure all 3 columns stay mounted simultaneously
	// with zero "Browse folder (host)" clutter and instant live machine filtering.
	dm := w.daemonMgrFor()
	dm.mu.Lock()
	dm.hosts = append(dm.hosts, "dgx-head", "archlinux", "oracle-1")
	dm.mu.Unlock()
	w.AddProject("ssh:dgx-head", "/home/wangs/llm")

	w.OpenNewSession("ssh:dgx-head", "/home/wangs/llm")
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 800)
	tt.Frame()

	// Machine, directory/project, and launch columns are all visible at once.
	for _, want := range []string{"dgx-head", "archlinux", "llm", i18n.T("gotta.quicklaunch.terminal")} {
		if !tt.HasText(want) {
			t.Fatalf("expected %q visible in 3-column Quick Launch: %v", want, tt.Texts())
		}
	}
	browseLbl := i18n.T("gotta.quicklaunch.other_folder")
	for _, txt := range tt.Texts() {
		if strings.Contains(txt, browseLbl+"  (") {
			t.Fatalf("unexpected per-host browse row %q in %v", txt, tt.Texts())
		}
	}

	// Filtering machines narrows Column 1 in place while keeping Launch column visible.
	w.quickLaunch.machineQuery = "dgx"
	tt.Frame()
	if !tt.HasText("dgx-head") || !tt.HasText(i18n.T("gotta.quicklaunch.terminal")) {
		t.Fatalf("expected dgx-head and launch column visible while filtering: %v", tt.Texts())
	}
	if tt.HasText("archlinux") || tt.HasText("oracle-1") {
		t.Fatalf("expected non-matching hosts filtered out: %v", tt.Texts())
	}
}
