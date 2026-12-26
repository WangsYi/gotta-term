package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcli"
	"gotta/internal/agentproto"
	"gotta/internal/daemon"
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
	if w.quickLaunch == nil || !w.quickLaunch.open || w.quickLaunch.mode != quickLaunchModeLaunch {
		t.Fatalf("expected quickLaunch modal open in launch mode, got %+v", w.quickLaunch)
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
		i18n.T("gotta.quicklaunch.browse_folder"),
		"Claude Code",
		"Pi",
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

	// Verify clicking CLI icon button on a dual-mode agent closes modal cleanly.
	w.OpenNewSession("local", projDir)
	tt.Frame()
	if err := tt.Click("Pi CLI"); err != nil {
		t.Fatalf("click Pi CLI icon button: %v (texts=%v)", err, tt.Texts())
	}
	tt.Frame()
	if w.quickLaunch != nil && w.quickLaunch.open {
		t.Fatal("expected modal closed after clicking Pi CLI button")
	}
}

func TestQuickLaunchProjectFirstSearchAndInlineBrowse(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	dm := w.daemonMgrFor()
	dm.mu.Lock()
	dm.hosts = append(dm.hosts, "dgx-head", "archlinux", "oracle-1")
	dm.mu.Unlock()
	w.AddProject("ssh:dgx-head", "/home/wangs/llm")
	w.AddProject("local", t.TempDir())

	w.OpenNewSession("ssh:dgx-head", "/home/wangs/llm")
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 800)
	tt.Frame()

	// Default launch mode shows registered project, Scratch, and Launch actions (not raw folder browser).
	for _, want := range []string{"llm", i18n.T("gotta.project.scratch"), i18n.T("gotta.quicklaunch.terminal")} {
		if !tt.HasText(want) {
			t.Fatalf("expected %q visible in 2-panel Quick Launch: %v", want, tt.Texts())
		}
	}

	// Searching by machine name filters project list in place.
	w.quickLaunch.projectQuery = "dgx"
	tt.Frame()
	if !tt.HasText("llm") {
		t.Fatalf("expected llm visible when filtering by dgx: %v", tt.Texts())
	}
	if tt.HasText(i18n.T("gotta.project.scratch")) {
		t.Fatalf("expected Scratch filtered out when searching dgx: %v", tt.Texts())
	}

	// Switching into browse mode shows machines & directory picker, and
	// quickLaunchActiveDir tracks folder selection accurately (A -> B selects B).
	w.quickLaunch.projectQuery = ""
	w.quickLaunchEnterBrowse(w.quickLaunch)
	ql := w.quickLaunch
	ql.picker.OpenDirPickerForScene("/home/wangs/workspace", []string{"alpha", "beta"}, "")
	sel := w.quickLaunchTarget("ssh:dgx-head")
	ql.picker.dirSelected = "alpha"
	if got := w.quickLaunchActiveDir(ql, sel); got != "/home/wangs/workspace/alpha" {
		t.Fatalf("active dir after selecting alpha = %q", got)
	}
	// Simulate another frame where previously ql.cwd got clobbered.
	tt.Frame()
	ql.picker.dirSelected = "beta"
	if got := w.quickLaunchActiveDir(ql, sel); got != "/home/wangs/workspace/beta" {
		t.Fatalf("active dir after selecting beta = %q, want /home/wangs/workspace/beta", got)
	}

	// Commit browse registers the project and returns to launch mode.
	w.quickLaunchCommitBrowse(ql, sel)
	if ql.mode != quickLaunchModeLaunch {
		t.Fatalf("mode after commit browse = %q, want launch", ql.mode)
	}
	if ql.cwd != "/home/wangs/workspace/beta" {
		t.Fatalf("cwd after commit browse = %q, want /home/wangs/workspace/beta", ql.cwd)
	}

	// Escape in browse mode (when opened from launch) steps back to launch mode instead of closing.
	w.quickLaunchEnterBrowse(ql)
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if !ql.open || ql.mode != quickLaunchModeLaunch {
		t.Fatalf("expected Escape from browse to return to launch mode; open=%v mode=%q", ql.open, ql.mode)
	}

	// Single-clicking a folder row inside Quick Launch browse mode immediately navigates into it.
	rootDir := t.TempDir()
	childDir := filepath.Join(rootDir, "subproj")
	if err := os.MkdirAll(filepath.Join(childDir, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	w.OpenNewSessionBrowse("local")
	ql = w.quickLaunch
	ql.picker.OpenDirPickerForScene(rootDir, []string{"subproj"}, "")
	tt.Frame()
	if err := tt.Click("subproj"); err != nil {
		t.Fatalf("single-click folder 'subproj' in browse mode: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		w.drainWork()
		tt.Frame()
		if strings.EqualFold(filepath.Clean(ql.picker.browseDir), filepath.Clean(childDir)) && !ql.picker.browseLoading && tt.HasText("nested") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.EqualFold(filepath.Clean(ql.picker.browseDir), filepath.Clean(childDir)) || !tt.HasText("nested") {
		t.Fatalf("expected single-click to enter %q and show 'nested', got dir=%q texts=%v", childDir, ql.picker.browseDir, tt.Texts())
	}
}

func TestWorkspaceUsesActualAgentSessionTitle(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:   "codex",
		AgentName: "Codex CLI",
		Title:     "Fix Markdown Table Clipping",
		Protocol:  "codex-rpc",
		TargetID:  "local",
		Cwd:       t.TempDir(),
		State:     agentproto.StateIdle,
	})
	ap := NewAgentSessionPane(w, sess, LaunchAgentRequest{
		TargetID: "local",
		AgentID:  "codex",
		Cwd:      sess.Meta().Cwd,
		Label:    "Codex CLI", // generic label must NOT mask real session title
	})
	tab := w.pushTabIn(ap, "", w.curSpaceKey())
	node := tab.Focused
	node.DaemonLabel = "Codex CLI"

	if got := ap.Title(); got != "Fix Markdown Table Clipping" {
		t.Fatalf("ap.Title() = %q, want real session title", got)
	}
	if got := tab.Title(); got != "Fix Markdown Table Clipping" {
		t.Fatalf("tab.Title() = %q, want real session title", got)
	}
	if hdr, _, _, _ := w.paneHeaderMeta(node); hdr != "Fix Markdown Table Clipping" {
		t.Fatalf("paneHeaderMeta title = %q, want real session title", hdr)
	}

	// Explicit user rename takes precedence over session title.
	ap.CustomLabel = "My Pinned Review"
	node.DaemonLabel = "My Pinned Review"
	if got := ap.Title(); got != "My Pinned Review" {
		t.Fatalf("explicit CustomLabel title = %q, want %q", got, "My Pinned Review")
	}

	// Background daemon agent shows ai.Title over generic ai.Label.
	dm := w.daemonMgrFor()
	dm.mu.Lock()
	dm.hosts = []string{"local"}
	dm.snaps["local"] = daemonHostSnap{
		Connected: true,
		Agents: []daemon.AgentInfo{
			{
				ID:        "ag-bg1",
				Label:     "Codex CLI",
				Title:     "Refactor New Session Modal",
				AgentID:   "codex",
				AgentName: "Codex CLI",
				Cwd:       sess.Meta().Cwd,
				State:     agentproto.StateIdle,
				Running:   true,
				CreatedAt: time.Now(),
			},
		},
	}
	dm.mu.Unlock()
	_, projs := w.sidebarProjects("")
	foundBg := false
	for _, p := range projs {
		for _, bg := range p.background {
			if bg.daemonAgent != nil && bg.daemonAgent.ID == "ag-bg1" {
				foundBg = true
				if bg.title != "Refactor New Session Modal" {
					t.Fatalf("bg agent title = %q, want %q", bg.title, "Refactor New Session Modal")
				}
			}
		}
	}
	if !foundBg {
		t.Fatalf("expected background daemon agent in sidebarProjects: %+v", projs)
	}
}

func TestAgentPaneResumeDoesNotDropCurrentDirBehindOtherDirs(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:   "codex",
		AgentName: "Codex CLI",
		Protocol:  "codex-rpc",
		TargetID:  "local",
		Cwd:       `E:\work\warp-go`,
		SessionID: "t-current",
		State:     agentproto.StateIdle,
	})
	ap := NewAgentSessionPane(w, sess, LaunchAgentRequest{
		TargetID: "local",
		AgentID:  "codex",
		Cwd:      `~/tilde-placeholder`, // exercises effectiveCWD falling back to snap.Cwd
	})

	// 30 newer sessions in other dirs + 5 sessions in current dir with varied casing/prefix.
	var remotes []agentproto.SavedSession
	base := time.Now()
	for i := 0; i < 30; i++ {
		remotes = append(remotes, agentproto.SavedSession{
			AgentID:   "codex",
			SessionID: "other-" + string(rune('a'+(i%26))) + "-" + time.Duration(i).String(),
			Cwd:       `D:\other\repo`,
			Title:     "Other Dir Session",
			UpdatedAt: base.Add(-time.Duration(i) * time.Minute),
		})
	}
	cwds := []string{
		`E:\work\warp-go`,
		`e:\work\warp-go`,
		`\\?\E:\work\warp-go`,
		`e:/work/warp-go/`,
		`E:\work\warp-go\`,
	}
	for i, c := range cwds {
		remotes = append(remotes, agentproto.SavedSession{
			AgentID:   "codex",
			SessionID: "cur-" + time.Duration(i).String(),
			Cwd:       c,
			Title:     "Current Dir Session",
			UpdatedAt: base.Add(-time.Duration(60+i) * time.Minute),
		})
	}
	ap.remoteSessions = remotes

	got := ap.mergedResumableSessions(sess.Snapshot(), false)
	foundCur := 0
	for _, ss := range got {
		if strings.HasPrefix(ss.SessionID, "other-") {
			t.Fatalf("unexpected other-dir session leaked into onlyCwd result: %+v", ss)
		}
		if strings.HasPrefix(ss.SessionID, "cur-") {
			foundCur++
		}
	}
	if foundCur != 5 {
		t.Fatalf("mergedResumableSessions(onlyCwd) found %d/5 current-dir sessions: %+v", foundCur, got)
	}
}
