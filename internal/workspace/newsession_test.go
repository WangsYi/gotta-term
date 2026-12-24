package workspace

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcli"
	"gotta/internal/agentproto"
	"gotta/internal/i18n"
)

func openNewSessionTabForTest(w *Workspace, targetID, cwd string) *NewSessionPane {
	ns := NewNewSessionPane(w, targetID, cwd)
	w.pushTabIn(ns, i18n.T("gotta.newsession.title"), w.curSpaceKey())
	return ns
}

func TestNewSessionStructuredDropdownSelection(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	claudePre, ok := agentcli.FindPreset("claude")
	if !ok {
		t.Fatal("missing claude preset")
	}
	piPre, ok := agentcli.FindPreset("pi")
	if !ok {
		t.Fatal("missing pi preset")
	}
	agyPre, ok := agentcli.FindPreset("agy")
	if !ok {
		t.Fatal("missing agy preset")
	}
	codexPre, ok := agentcli.FindPreset("codex")
	if !ok {
		t.Fatal("missing codex preset")
	}

	dm := w.daemonMgrFor()
	dm.envProbes["local"] = agentcli.EnvProbeResult{
		TargetID: "local",
		Kind:     agentcli.EnvLocal,
		HomeDir:  `C:\Users\dev`,
		Agents: []agentcli.DetectedAgent{
			{Preset: claudePre, Installed: true, Path: `C:\bin\claude.exe`, Version: "2.3.4"},
			{Preset: piPre, Installed: true, Path: `C:\bin\pi.cmd`, Version: "1.2.0"},
			{Preset: agyPre, Installed: true, Path: `C:\bin\agy.cmd`, Version: "1.6.1"},
		},
	}

	var altTarget *envTarget
	for _, tgt := range w.ListEnvTargets() {
		if tgt.ID != "local" {
			tCopy := tgt
			altTarget = &tCopy
			dm.envProbes[tgt.ID] = agentcli.EnvProbeResult{
				TargetID: tgt.ID,
				Kind:     tgt.Kind,
				HomeDir:  "/home/dev",
				Agents: []agentcli.DetectedAgent{
					{Preset: codexPre, Installed: true, Path: "/usr/bin/codex", Version: "0.5.0"},
				},
			}
			break
		}
	}

	dirA := t.TempDir()
	w.AddProject("local", dirA)

	// Open a live terminal tab first so the Placement dropdown appears.
	w.AddTab("")
	ns := openNewSessionTabForTest(w, "local", dirA)

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 860)
	tt.Frame()

	countText := func(texts []string, want string) int {
		n := 0
		for _, tx := range texts {
			if tx == want {
				n++
			}
		}
		return n
	}
	defLbl := i18n.T("gotta.newsession.default")

	// Claude (Native): Mode, Permission, Model, and Thinking are all supported & visible.
	for _, want := range []string{
		i18n.T("gotta.newsession.worktree"),
		"This PC (Local)",
		"Claude Code",
		"v2.3.4",
		i18n.T("gotta.newsession.ask_mode"),
		i18n.T("gotta.proto.mode_cli"),
	} {
		if !tt.HasText(want) {
			t.Fatalf("expected %q for Claude Native, got texts: %v", want, tt.Texts())
		}
	}
	if got := countText(tt.Texts(), defLbl); got != 2 {
		t.Fatalf("Claude Native default dropdown count = %d, want 2 (Model + Thinking): %v", got, tt.Texts())
	}
	if tt.HasText(i18n.T("gotta.newsession.model")) || tt.HasText(i18n.T("gotta.newsession.thinking")) {
		t.Fatalf("Model/Thinking text labels should be replaced by icons, got texts: %v", tt.Texts())
	}

	// Open Permission dropdown and select YOLO mode on Claude.
	if err := tt.Click(i18n.T("gotta.newsession.ask_mode")); err != nil {
		t.Fatalf("open permission dropdown: %v", err)
	}
	tt.Frame()
	if err := tt.Click(i18n.T("gotta.newsession.yolo_mode")); err != nil {
		t.Fatalf("select YOLO mode: %v", err)
	}
	tt.Frame()
	if !ns.Yolo {
		t.Fatal("expected ns.Yolo = true after selecting yolo_mode")
	}

	// Toggle Worktree checkbox.
	if err := tt.Click(i18n.T("gotta.newsession.worktree")); err != nil {
		t.Fatalf("click worktree checkbox: %v", err)
	}
	tt.Frame()
	if !ns.Worktree {
		t.Fatal("expected ns.Worktree = true after clicking worktree checkbox")
	}

	// Open Placement dropdown and select Split Right.
	placeBtnLabel := i18n.T("gotta.newsession.open_here")
	if err := tt.Click(placeBtnLabel); err != nil {
		t.Fatalf("open placement dropdown %q: %v", placeBtnLabel, err)
	}
	tt.Frame()
	if err := tt.Click(i18n.T("gotta.env.place_right")); err != nil {
		t.Fatalf("select Split Right: %v", err)
	}
	tt.Frame()
	if ns.Placement != "split-right" {
		t.Fatalf("ns.Placement = %q, want %q", ns.Placement, "split-right")
	}

	// Switch to Pi (Native Pi RPC): Permission is hidden (PermissionNone), Mode/Model/Thinking stay visible.
	if err := tt.Click("Claude Code"); err != nil {
		t.Fatalf("open agent dropdown: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Pi  ·  v1.2.0"); err != nil {
		t.Fatalf("select Pi from dropdown: %v", err)
	}
	tt.Frame()
	if ns.AgentID != "pi" {
		t.Fatalf("ns.AgentID = %q, want %q", ns.AgentID, "pi")
	}
	if tt.HasText(i18n.T("gotta.newsession.ask_mode")) || tt.HasText(i18n.T("gotta.newsession.yolo_mode")) {
		t.Fatalf("Pi Native must hide Permission field, got texts: %v", tt.Texts())
	}
	if !tt.HasText(i18n.T("gotta.proto.mode_cli")) {
		t.Fatalf("expected mode toggle for Pi Native, got texts: %v", tt.Texts())
	}
	if got := countText(tt.Texts(), defLbl); got != 2 {
		t.Fatalf("Pi Native default dropdown count = %d, want 2 (Model + Thinking): %v", got, tt.Texts())
	}

	// Switch Pi to CLI mode: Permission and Thinking hide, Model stays visible.
	if err := tt.Click(i18n.T("gotta.proto.mode_cli")); err != nil {
		t.Fatalf("switch Pi to CLI mode: %v", err)
	}
	tt.Frame()
	if tt.HasText(i18n.T("gotta.newsession.ask_mode")) || tt.HasText(i18n.T("gotta.newsession.yolo_mode")) {
		t.Fatalf("Pi CLI must hide Permission, got texts: %v", tt.Texts())
	}
	if got := countText(tt.Texts(), defLbl); got != 1 {
		t.Fatalf("Pi CLI default dropdown count = %d, want 1 (Model only): %v", got, tt.Texts())
	}

	// Switch to Antigravity (agy): Native ACP shows Mode + Permission, hides Model + Thinking.
	if err := tt.Click("Pi"); err != nil {
		t.Fatalf("open agent dropdown on Pi: %v", err)
	}
	tt.Frame()
	if err := tt.Click(agyPre.Name + "  ·  v1.6.1"); err != nil {
		t.Fatalf("select agy from dropdown: %v", err)
	}
	tt.Frame()
	ns.UseCLI = false
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.proto.mode_cli")) || !(tt.HasText(i18n.T("gotta.newsession.ask_mode")) || tt.HasText(i18n.T("gotta.newsession.yolo_mode"))) {
		t.Fatalf("agy Native ACP must show Mode and Permission, got texts: %v", tt.Texts())
	}
	if got := countText(tt.Texts(), defLbl); got != 0 {
		t.Fatalf("agy Native ACP default dropdown count = %d, want 0 (Model & Thinking hidden): %v", got, tt.Texts())
	}

	// Switch agy to CLI mode: Permission (YoloArgs) and Model (ModelFlag) show, Thinking stays hidden.
	if err := tt.Click(i18n.T("gotta.proto.mode_cli")); err != nil {
		t.Fatalf("switch agy to CLI mode: %v", err)
	}
	tt.Frame()
	if !(tt.HasText(i18n.T("gotta.newsession.ask_mode")) || tt.HasText(i18n.T("gotta.newsession.yolo_mode"))) {
		t.Fatalf("agy CLI must show Permission, got texts: %v", tt.Texts())
	}
	if got := countText(tt.Texts(), defLbl); got != 1 {
		t.Fatalf("agy CLI default dropdown count = %d, want 1 (Model only): %v", got, tt.Texts())
	}

	// Switch environment if an alternate target exists.
	if altTarget != nil {
		if err := tt.Click("This PC (Local)"); err != nil {
			t.Fatalf("open environment dropdown: %v", err)
		}
		tt.Frame()
		itemLbl := altTarget.Name + "  (1)"
		if err := tt.Click(itemLbl); err != nil {
			t.Fatalf("select alternate target %q: %v", itemLbl, err)
		}
		tt.Frame()
		if ns.TargetID != altTarget.ID {
			t.Fatalf("ns.TargetID = %q, want %q", ns.TargetID, altTarget.ID)
		}
	}

	// Switch to Plain Shell via Agent dropdown: all agent-only rows hide cleanly.
	if err := tt.Click(agyPre.Name); err != nil {
		t.Fatalf("open agent dropdown on agy: %v (texts: %v)", err, tt.Texts())
	}
	tt.Frame()
	if err := tt.Click(i18n.T("gotta.env.plain_shell")); err != nil {
		t.Fatalf("select Plain Shell: %v", err)
	}
	tt.Frame()
	if ns.AgentID != "" {
		t.Fatalf("ns.AgentID = %q, want empty for Plain Shell", ns.AgentID)
	}
	if tt.HasText(i18n.T("gotta.proto.mode_cli")) || tt.HasText(i18n.T("gotta.newsession.ask_mode")) || tt.HasText(i18n.T("gotta.newsession.yolo_mode")) {
		t.Fatalf("Plain Shell must hide Mode and Permission fields, got texts: %v", tt.Texts())
	}
}

func TestNewSessionRemoteTargetCwdAndFolderBrowser(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	localDir := t.TempDir()
	w.AddProject("local", localDir)

	dm := w.daemonMgrFor()
	dm.envProbes["local"] = agentcli.EnvProbeResult{
		TargetID: "local",
		Kind:     agentcli.EnvLocal,
		HomeDir:  `C:\Users\dev`,
	}
	dm.envProbes["ssh:dgx-head"] = agentcli.EnvProbeResult{
		TargetID: "ssh:dgx-head",
		Kind:     agentcli.EnvSSH,
		HomeDir:  "/home/wangs",
	}
	dm.snaps["dgx-head"] = daemonHostSnap{
		Connected: true,
	}
	dm.hosts = append(dm.hosts, "dgx-head")

	// Ensure switching to SSH never leaks a Windows drive path even if one sits in recentDirs.
	dm.recentDirs["ssh:dgx-head"] = []string{localDir}

	ns := openNewSessionTabForTest(w, "local", localDir)

	// Verify suggestedCwdForTarget strips Windows/WSL paths for SSH targets.
	quick, def := w.suggestedCwdForTarget("ssh:dgx-head")
	for _, q := range quick {
		if isWindowsDrivePath(q) || strings.HasPrefix(strings.ToLower(q), "//wsl") {
			t.Fatalf("suggestedCwdForTarget(ssh:dgx-head) leaked non-SSH path %q in %v", q, quick)
		}
	}
	if def != "/home/wangs" {
		t.Fatalf("default cwd for ssh:dgx-head = %q, want /home/wangs (quick=%v)", def, quick)
	}

	// Switch from local to remote SSH target via applyTargetAndDir.
	ns.applyTargetAndDir("ssh:dgx-head", "")
	if ns.Cwd != "/home/wangs" {
		t.Fatalf("after switching to ssh:dgx-head, ns.Cwd = %q, want /home/wangs", ns.Cwd)
	}

	// Stub remote directory listing and test inline browser navigation + selection.
	ns.browseReadDir = func(targetID, dir string) (string, []string, error) {
		switch dir {
		case "/home/wangs", "~", "":
			return "/home/wangs", []string{"llm", "work"}, nil
		case "/home/wangs/work":
			return "/home/wangs/work", []string{"gotta"}, nil
		default:
			return dir, nil, nil
		}
	}

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 860)
	tt.Frame()

	sel, _ := ns.resolveEffectiveTargetAndAgent(w.ListEnvTargets())
	if sel.ID != "ssh:dgx-head" {
		// Still proceed with synthetic SSH target so unit test stays hermetic even without ~/.ssh/config entry.
		sel = envTarget{ID: "ssh:dgx-head", Kind: agentcli.EnvSSH, Name: "dgx-head", Probed: true, Probe: dm.envProbes["ssh:dgx-head"]}
	}
	ns.openDirPicker(sel)
	waitFor(t, tt, func() bool {
		w.drainWork()
		return !ns.browseLoading && tt.HasText("llm") && tt.HasText("work")
	}, "remote folder browser did not load llm and work")

	// Navigate into "work".
	// Enter remote folder 'work' via the standard right-click Open action (single-click selects).
	if err := tt.Click("work"); err != nil {
		t.Fatalf("click remote folder 'work': %v", err)
	}
	tt.Frame()
	if ns.dirSelected != "work" || ns.browseDir != "/home/wangs" {
		t.Fatalf("single-click should select 'work' without entering: sel=%q dir=%q", ns.dirSelected, ns.browseDir)
	}
	if err := tt.RightClick("work"); err != nil {
		t.Fatalf("right-click remote folder 'work': %v", err)
	}
	tt.Frame()
	if err := tt.Click(i18n.T("gotta.newsession.browse_open_dir")); err != nil {
		t.Fatalf("click open folder: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		w.drainWork()
		tt.Frame()
		if ns.browseDir == "/home/wangs/work" && !ns.browseLoading && tt.HasText("gotta") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if ns.browseDir != "/home/wangs/work" || !tt.HasText("gotta") {
		t.Fatalf("expected browseDir=/home/wangs/work with 'gotta', got dir=%q texts=%v", ns.browseDir, tt.Texts())
	}

	// No redundant "Use this folder" button competes with the primary Launch button.
	if tt.HasText(i18n.T("gotta.newsession.browse_select")) {
		t.Fatal("expected redundant browse_select button to be removed from folder picker header")
	}
	// Right-clicking a folder or empty area provides "Use as working directory" and file-manager actions.
	if err := tt.RightClick("gotta"); err != nil {
		t.Fatalf("right-click folder row: %v", err)
	}
	tt.Frame()
	for _, want := range []string{
		i18n.T("gotta.newsession.browse_open_dir"),
		i18n.T("gotta.newsession.browse_launch_here"),
		i18n.T("gotta.newsession.browse_set_cwd"),
		i18n.T("gotta.newsession.browse_mkdir_sub"),
		i18n.T("gotta.newsession.browse_rename"),
		i18n.T("gotta.newsession.browse_delete"),
		i18n.T("gotta.newsession.browse_copy_path"),
	} {
		if !tt.HasText(want) {
			t.Fatalf("folder context menu missing %q, texts=%v", want, tt.Texts())
		}
	}
	// Clicking Launch directly commits browseDir in one step (no separate select step required).
	if err := tt.Click(i18n.T("gotta.newsession.browse_set_cwd")); err != nil {
		t.Fatalf("click browse_set_cwd: %v", err)
	}
	tt.Frame()
	if ns.Cwd != "/home/wangs/work/gotta" {
		t.Fatalf("ns.Cwd = %q, want /home/wangs/work/gotta", ns.Cwd)
	}
	if ns.browsingDir {
		t.Fatal("expected ns.browsingDir = false after setting working directory")
	}
}

func TestNewSessionUsesRealCachedModelsPerTarget(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	piPre, ok := agentcli.FindPreset("pi")
	if !ok {
		t.Fatal("missing pi preset")
	}

	dm := w.daemonMgrFor()
	dm.envProbes["local"] = agentcli.EnvProbeResult{
		TargetID: "local",
		Kind:     agentcli.EnvLocal,
		HomeDir:  `C:\Users\dev`,
		Agents: []agentcli.DetectedAgent{
			{Preset: piPre, Installed: true, Path: `C:\nonexistent\pi.cmd`, Version: "1.10.0"},
		},
	}
	dm.envProbes["ssh:dgx-head"] = agentcli.EnvProbeResult{
		TargetID: "ssh:dgx-head",
		Kind:     agentcli.EnvSSH,
		HomeDir:  "/home/wangs",
		Agents: []agentcli.DetectedAgent{
			{Preset: piPre, Installed: true, Path: "/nonexistent/pi", Version: "1.10.0"},
		},
	}
	dm.snaps["dgx-head"] = daemonHostSnap{Connected: true}
	dm.hosts = append(dm.hosts, "dgx-head")
	// Pre-mark both keys as probed so the test never spawns external CLIs or SSH dials.
	dm.modelProbed[agentModelCacheKey("local", "pi")] = true
	dm.modelProbed[agentModelCacheKey("ssh:dgx-head", "pi")] = true

	ns := openNewSessionTabForTest(w, "local", t.TempDir())
	ns.AgentID = "pi"
	ns.agentPickedManually = true

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 860)
	tt.Frame()

	// 1. Uncached state must never show hardcoded fake model presets.
	if err := tt.Click(i18n.T("gotta.newsession.default")); err != nil {
		t.Fatalf("open uncached model dropdown: %v (texts: %v)", err, tt.Texts())
	}
	tt.Frame()
	for _, fake := range []string{"claude-sonnet-4-5", "gpt-5", "gemini-2.5-pro"} {
		if tt.HasText(fake) {
			t.Fatalf("uncached model dropdown leaked fake preset %q: %v", fake, tt.Texts())
		}
	}
	if !tt.HasText(i18n.T("gotta.newsession.models_on_launch")) {
		t.Fatalf("expected models_on_launch hint when uncached, got texts: %v", tt.Texts())
	}
	// Close menu by pressing Escape.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// 2. Cache distinct real models per machine.
	w.CacheAgentModels("local", "pi", []agentproto.ModelOption{
		{ID: "litellm/glm-5.3-flash", Name: "glm-5.3-flash", Provider: "litellm", ContextWindow: 524300, ThinkingLevels: []string{"low", "medium", "high", "max"}},
	})
	w.CacheAgentModels("ssh:dgx-head", "pi", []agentproto.ModelOption{
		{ID: "vllm/qwen3-coder-480b", Name: "qwen3-coder-480b", Provider: "vllm", ContextWindow: 262100},
	})

	tt.Frame()
	if err := tt.Click(i18n.T("gotta.newsession.default")); err != nil {
		t.Fatalf("open local model dropdown: %v (texts: %v)", err, tt.Texts())
	}
	tt.Frame()
	if !tt.HasText("glm-5.3-flash") {
		t.Fatalf("local model dropdown missing cached real model glm-5.3-flash: %v", tt.Texts())
	}
	if tt.HasText("qwen3-coder-480b") {
		t.Fatalf("local model dropdown leaked remote model qwen3-coder-480b: %v", tt.Texts())
	}
	if err := tt.Click("glm-5.3-flash"); err != nil {
		t.Fatalf("select glm-5.3-flash: %v", err)
	}
	tt.Frame()
	if ns.Model != "litellm/glm-5.3-flash" {
		t.Fatalf("ns.Model = %q, want litellm/glm-5.3-flash", ns.Model)
	}

	// 3. Switching target clears stale model and shows only the remote host's real models.
	ns.applyTargetAndDir("ssh:dgx-head", "/home/wangs")
	if ns.Model != "" {
		t.Fatalf("after target switch, ns.Model = %q, want empty", ns.Model)
	}
	tt.Frame()
	if err := tt.Click(i18n.T("gotta.newsession.default")); err != nil {
		t.Fatalf("open remote model dropdown: %v (texts: %v)", err, tt.Texts())
	}
	tt.Frame()
	if !tt.HasText("qwen3-coder-480b") {
		t.Fatalf("remote model dropdown missing cached real model qwen3-coder-480b: %v", tt.Texts())
	}
	if tt.HasText("glm-5.3-flash") {
		t.Fatalf("remote model dropdown leaked local model glm-5.3-flash: %v", tt.Texts())
	}
	if err := tt.Click("qwen3-coder-480b"); err != nil {
		t.Fatalf("select qwen3-coder-480b: %v", err)
	}
	tt.Frame()
	if ns.Model != "vllm/qwen3-coder-480b" {
		t.Fatalf("ns.Model = %q, want vllm/qwen3-coder-480b", ns.Model)
	}
}

func TestValidateNewDirName(t *testing.T) {
	valid := []struct {
		in   string
		want string
	}{
		{"new-app", "new-app"},
		{"  my_proj  ", "my_proj"},
		{"team/sub-app", "team/sub-app"},
		{"trailing/", "trailing"},
	}
	for _, tc := range valid {
		got, errMsg := validateNewDirName(tc.in)
		if errMsg != "" || got != tc.want {
			t.Fatalf("validateNewDirName(%q) = (%q, %q), want (%q, \"\")", tc.in, got, errMsg, tc.want)
		}
	}
	invalid := []string{"", "   ", ".", "..", "a/../b", "/abs/path", "~/home", `a\b`, "a//b", "/"}
	for _, raw := range invalid {
		if got, errMsg := validateNewDirName(raw); errMsg == "" {
			t.Fatalf("validateNewDirName(%q) unexpectedly succeeded with %q", raw, got)
		}
	}
}

func TestDirBreadcrumbs(t *testing.T) {
	posix := dirBreadcrumbs("/home/wangs/workspace", agentcli.EnvSSH)
	if len(posix) != 4 || posix[0].label != "/" || posix[1].path != "/home" || posix[3].path != "/home/wangs/workspace" {
		t.Fatalf("unexpected posix breadcrumbs: %+v", posix)
	}
	deep := dirBreadcrumbs("/a/b/c/d/e/f", agentcli.EnvSSH)
	if len(deep) != 6 || deep[0].label != "/" || deep[1].label != "…" || deep[1].clickable || deep[5].label != "f" {
		t.Fatalf("unexpected collapsed breadcrumbs: %+v", deep)
	}
	win := dirBreadcrumbs(`E:\work\warp-go`, agentcli.EnvLocal)
	if len(win) != 3 || win[0].label != `E:\` || win[1].path != `E:\work` || win[2].path != `E:\work\warp-go` {
		t.Fatalf("unexpected windows breadcrumbs: %+v", win)
	}
}

func TestNewSessionUnifiedDirPickerFlow(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	dm := w.daemonMgrFor()
	dm.hosts = append(dm.hosts, "dgx-head")
	dm.envProbes["ssh:dgx-head"] = agentcli.EnvProbeResult{
		TargetID: "ssh:dgx-head",
		Kind:     agentcli.EnvSSH,
		HomeDir:  "/home/wangs",
		OS:       "Linux",
		Arch:     "x86_64",
		ProbedAt: time.Now(),
	}

	ns := openNewSessionTabForTest(w, "ssh:dgx-head", "/home/wangs/workspace/sub")

	known := map[string][]string{
		"/home/wangs":               {"workspace"},
		"/home/wangs/workspace":     {"hg", "llm"},
		"/home/wangs/workspace/sub": {"deep"},
	}
	var created []string
	var failNext bool
	ns.browseReadDir = func(targetID, dir string) (string, []string, error) {
		return dir, known[dir], nil
	}
	ns.browseMkdir = func(targetID, fullPath string) error {
		if failNext {
			failNext = false
			return errors.New("permission denied")
		}
		created = append(created, fullPath)
		known[fullPath] = nil
		return nil
	}

	sel := envTarget{ID: "ssh:dgx-head", Kind: agentcli.EnvSSH, Name: "dgx-head", Probed: true, Probe: dm.envProbes["ssh:dgx-head"]}
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 860)
	tt.Frame()

	ns.openDirPicker(sel)
	waitFor(t, tt, func() bool {
		w.drainWork()
		return !ns.browseLoading && tt.HasText("deep")
	}, "unified picker did not load deep")
	tt.Advance(350 * time.Millisecond)

	// Breadcrumb jump: click "workspace" directly from /home/wangs/workspace/sub.
	if err := tt.Click("workspace"); err != nil {
		t.Fatalf("click breadcrumb 'workspace': %v", err)
	}
	waitFor(t, tt, func() bool {
		w.drainWork()
		return !ns.browseLoading && ns.browseDir == "/home/wangs/workspace" && tt.HasText("hg") && tt.HasText("llm")
	}, "breadcrumb jump did not load /home/wangs/workspace")

	// Filter input strictly filters list and clears first on closeOrBack.
	ns.dirQuery = "hg"
	tt.Frame()
	if !tt.HasText("hg") || tt.HasText("llm") {
		t.Fatalf("expected filter 'hg' to hide 'llm': texts=%v", tt.Texts())
	}
	ns.closeOrBack()
	tt.Frame()
	if ns.dirQuery != "" || !ns.browsingDir {
		t.Fatalf("closeOrBack should clear dirQuery only: dirQuery=%q browsingDir=%v", ns.dirQuery, ns.browsingDir)
	}

	// History Back / Forward works after breadcrumb jump.
	ns.dirGoBack(sel)
	waitFor(t, tt, func() bool {
		w.drainWork()
		return !ns.browseLoading && ns.browseDir == "/home/wangs/workspace/sub"
	}, "dirGoBack did not return to /home/wangs/workspace/sub")
	ns.dirGoForward(sel)
	waitFor(t, tt, func() bool {
		w.drainWork()
		return !ns.browseLoading && ns.browseDir == "/home/wangs/workspace"
	}, "dirGoForward did not return to /home/wangs/workspace")

	// Hidden dotfiles are hidden by default and shown when toggled.
	ns.browseEntries = append(ns.browseEntries, ".hidden")
	tt.Frame()
	if tt.HasText(".hidden") {
		t.Fatalf("expected dotfiles hidden by default: %v", tt.Texts())
	}
	ns.dirShowHidden = true
	tt.Frame()
	if !tt.HasText(".hidden") {
		t.Fatalf("expected .hidden shown when dirShowHidden=true: %v", tt.Texts())
	}

	// Validation error on invalid folder name via explicit createDirIn.
	ns.createDirIn(sel, ns.browseDir, "../escape", true)
	tt.Frame()
	if !ns.browsingDir || ns.dirErr != i18n.T("gotta.newsession.browse_mkdir_invalid") {
		t.Fatalf("expected invalid error, got browsingDir=%v err=%q", ns.browsingDir, ns.dirErr)
	}

	// Remote mkdir failure keeps picker open and surfaces error.
	failNext = true
	ns.createDirIn(sel, ns.browseDir, "blocked-dir", true)
	waitFor(t, tt, func() bool {
		w.drainWork()
		return !ns.browseBusy && ns.dirErr == "permission denied"
	}, "expected permission denied error on mkdir failure")
	if !ns.browsingDir || !tt.HasText("permission denied") {
		t.Fatalf("expected picker open with error, browsingDir=%v texts=%v", ns.browsingDir, tt.Texts())
	}

	// Explicit createDirIn succeeds and navigates into the new folder.
	ns.createDirIn(sel, ns.browseDir, "new-app", true)
	waitFor(t, tt, func() bool {
		w.drainWork()
		return !ns.browseBusy && !ns.browseLoading && ns.browseDir == "/home/wangs/workspace/new-app"
	}, "expected explicit createDirIn to enter new-app")
	if len(created) != 1 || created[0] != "/home/wangs/workspace/new-app" {
		t.Fatalf("created = %v, want [/home/wangs/workspace/new-app]", created)
	}
}
