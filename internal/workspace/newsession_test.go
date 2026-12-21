package workspace

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcli"
	"gotta/internal/agentproto"
	"gotta/internal/i18n"
)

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
	w.OpenNewSession("local", dirA)

	ns, ok := w.ActiveTab().Focused.Leaf.(*NewSessionPane)
	if !ok {
		t.Fatalf("expected *NewSessionPane, got %T", w.ActiveTab().Focused.Leaf)
	}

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

	w.OpenNewSession("local", localDir)
	ns, ok := w.ActiveTab().Focused.Leaf.(*NewSessionPane)
	if !ok {
		t.Fatalf("expected *NewSessionPane, got %T", w.ActiveTab().Focused.Leaf)
	}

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
	ns.openRemoteFolderBrowser(sel)
	waitFor(t, tt, func() bool {
		w.drainWork()
		return !ns.browseLoading && tt.HasText("llm") && tt.HasText("work")
	}, "remote folder browser did not load llm and work")

	// Navigate into "work".
	if err := tt.Click("work"); err != nil {
		t.Fatalf("click remote folder 'work': %v", err)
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

	// Confirm "Use this folder".
	if err := tt.Click(i18n.T("gotta.newsession.browse_select")); err != nil {
		t.Fatalf("click browse_select: %v", err)
	}
	tt.Frame()
	if ns.Cwd != "/home/wangs/work" {
		t.Fatalf("ns.Cwd = %q, want /home/wangs/work", ns.Cwd)
	}
	if ns.browsingDir {
		t.Fatal("expected ns.browsingDir = false after selecting folder")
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

	w.OpenNewSession("local", t.TempDir())
	ns, ok := w.ActiveTab().Focused.Leaf.(*NewSessionPane)
	if !ok {
		t.Fatalf("expected *NewSessionPane, got %T", w.ActiveTab().Focused.Leaf)
	}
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
