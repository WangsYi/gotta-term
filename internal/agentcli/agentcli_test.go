package agentcli

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestCatalogAndDetectInDirs(t *testing.T) {
	binDir := t.TempDir()
	var fakeName, fakeNonExec string
	if runtime.GOOS == "windows" {
		fakeName = "codex.cmd"
		fakeNonExec = "claude.txt"
	} else {
		fakeName = "codex"
		fakeNonExec = "claude"
	}
	if err := os.WriteFile(filepath.Join(binDir, fakeName), []byte("echo codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, fakeNonExec), []byte("not bin"), 0o644); err != nil {
		t.Fatal(err)
	}

	got := DetectInDirs(context.Background(), []string{binDir})
	if len(got) != len(Catalog()) {
		t.Fatalf("detected count = %d, want %d", len(got), len(Catalog()))
	}
	var codex, claude DetectedAgent
	for _, a := range got {
		switch a.Preset.ID {
		case "codex":
			codex = a
		case "claude":
			claude = a
		}
	}
	if !codex.Installed || !strings.HasSuffix(codex.Path, fakeName) {
		t.Fatalf("expected codex detected: %+v", codex)
	}
	if claude.Installed {
		t.Fatalf("did not expect non-executable claude detected: %+v", claude)
	}
}

func TestBuildCommandAndShellLine(t *testing.T) {
	claude, ok := FindPreset("claude")
	if !ok {
		t.Fatal("missing claude preset")
	}
	argv := BuildCommand(claude, `C:\Users\me\AppData\Roaming\npm\claude.cmd`, LaunchOptions{
		Yolo:   true,
		Prompt: "fix failing tests",
	})
	want := []string{
		`C:\Users\me\AppData\Roaming\npm\claude.cmd`,
		"--dangerously-skip-permissions",
		"-p",
		"fix failing tests",
	}
	if !slices.Equal(argv, want) {
		t.Fatalf("BuildCommand = %v, want %v", argv, want)
	}

	line := BuildShellLine([]string{"codex", "fix bug"})
	if !strings.Contains(line, "codex") || !strings.Contains(line, "'fix bug'") {
		t.Fatalf("BuildShellLine = %q", line)
	}
}

func TestSetupSkillsInstallUpdateStatusUninstall(t *testing.T) {
	home := t.TempDir()

	// Dry run creates nothing.
	dry, err := SetupSkills(home, SkillSetupOptions{Agents: []string{"claude", "codex"}, DryRun: true})
	if err != nil || len(dry) != 2 || dry[0].Action != "installed" {
		t.Fatalf("DryRun = %+v err=%v", dry, err)
	}
	for _, st := range SkillStatus(home) {
		if st.Installed {
			t.Fatalf("DryRun unexpectedly created file: %+v", st)
		}
	}

	// Real install.
	res, err := SetupSkills(home, SkillSetupOptions{Agents: []string{"claude", "codex"}})
	if err != nil || len(res) != 2 {
		t.Fatalf("Install = %+v err=%v", res, err)
	}
	statuses := SkillStatus(home)
	for _, st := range statuses {
		want := st.Agent == "claude" || st.Agent == "codex"
		if st.Installed != want || st.Current != want {
			t.Fatalf("status mismatch for %s: %+v", st.Agent, st)
		}
	}

	// Idempotent re-run reports unchanged.
	res2, err := SetupSkills(home, SkillSetupOptions{Agents: []string{"claude", "codex"}})
	if err != nil || res2[0].Action != "unchanged" || res2[1].Action != "unchanged" {
		t.Fatalf("Re-run = %+v err=%v", res2, err)
	}

	// Outdated content gets updated.
	codexPath := filepath.Join(home, ".codex", "skills", "gotta", "SKILL.md")
	if err := os.WriteFile(codexPath, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	res3, err := SetupSkills(home, SkillSetupOptions{Agents: []string{"codex"}})
	if err != nil || len(res3) != 1 || res3[0].Action != "updated" {
		t.Fatalf("Update = %+v err=%v", res3, err)
	}

	// Uninstall removes cleanly.
	rem, err := SetupSkills(home, SkillSetupOptions{Agents: []string{"claude", "codex"}, Uninstall: true})
	if err != nil || len(rem) != 2 || rem[0].Action != "removed" {
		t.Fatalf("Uninstall = %+v err=%v", rem, err)
	}
	if _, err := os.Stat(codexPath); !os.IsNotExist(err) {
		t.Fatalf("expected skill removed, err=%v", err)
	}
}

func TestParseVersionAndPosixProbeOutput(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"claude 1.0.52 (Claude Code)\n", "1.0.52"},
		{"v0.12.3-beta.1", "0.12.3-beta.1"},
		{"codex-cli 0.1.25", "0.1.25"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := ParseVersionOutput(tc.in); got != tc.want {
			t.Errorf("ParseVersionOutput(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	raw := strings.Join([]string{
		"META\t/home/dev\tLinux\tx86_64",
		"AGENT\tclaude\t/usr/local/bin/claude\tok\t1.0.52 (Claude Code)",
		"AGENT\tcodex\t/home/dev/.npm-global/bin/codex\told\tcodex v0.2.0",
		"AGENT\tpi\t\tnone\t",
	}, "\n")
	res := ParsePosixProbeOutput(raw)
	if res.HomeDir != "/home/dev" || res.OS != "Linux" || res.Arch != "x86_64" {
		t.Fatalf("meta mismatch: %+v", res)
	}
	byID := map[string]DetectedAgent{}
	for _, a := range res.Agents {
		byID[a.Preset.ID] = a
	}
	if !byID["claude"].Installed || byID["claude"].Version != "1.0.52" || !byID["claude"].SkillCurrent {
		t.Fatalf("claude mismatch: %+v", byID["claude"])
	}
	if !byID["codex"].Installed || byID["codex"].Version != "0.2.0" || !byID["codex"].SkillInstalled || byID["codex"].SkillCurrent {
		t.Fatalf("codex mismatch: %+v", byID["codex"])
	}
	if byID["pi"].Installed {
		t.Fatalf("pi should not be installed: %+v", byID["pi"])
	}

	posLine := BuildPosixShellLine([]string{"codex", "--dangerously-bypass-approvals-and-sandbox", "hello world"})
	if posLine != "codex --dangerously-bypass-approvals-and-sandbox 'hello world'" {
		t.Fatalf("BuildPosixShellLine = %q", posLine)
	}

	scr := SetupPosixSkillsScript([]string{"claude"})
	if !strings.Contains(scr, `.claude/skills/gotta/SKILL.md`) || !strings.Contains(scr, skillVersionMarker) {
		t.Fatalf("SetupPosixSkillsScript missing claude skill: %q", scr)
	}
}

func TestAgyPresetAndSkillSetup(t *testing.T) {
	agy, ok := FindPreset("agy")
	if !ok {
		t.Fatal("missing agy preset")
	}
	alias, ok := FindPreset("Antigravity")
	if !ok || alias.ID != "agy" {
		t.Fatalf("antigravity alias = %+v ok=%v", alias, ok)
	}
	argv := BuildCommand(agy, `C:\Users\me\AppData\Local\agy\bin\agy.exe`, LaunchOptions{
		Yolo:   true,
		Prompt: "run tests",
	})
	want := []string{
		`C:\Users\me\AppData\Local\agy\bin\agy.exe`,
		"--dangerously-skip-permissions",
		"-i",
		"run tests",
	}
	if !slices.Equal(argv, want) {
		t.Fatalf("BuildCommand(agy) = %v, want %v", argv, want)
	}
	resArgv := BuildCommand(agy, `C:\Users\me\AppData\Local\agy\bin\agy.exe`, LaunchOptions{
		ResumeSessionID: "conv-123",
	})
	wantRes := []string{`C:\Users\me\AppData\Local\agy\bin\agy.exe`, "--resume", "conv-123"}
	if !slices.Equal(resArgv, wantRes) {
		t.Fatalf("BuildCommand(agy resume) = %v, want %v", resArgv, wantRes)
	}
	contArgv := BuildCommand(agy, `C:\Users\me\AppData\Local\agy\bin\agy.exe`, LaunchOptions{
		ContinueLatest: true,
	})
	wantCont := []string{`C:\Users\me\AppData\Local\agy\bin\agy.exe`, "--continue"}
	if !slices.Equal(contArgv, wantCont) {
		t.Fatalf("BuildCommand(agy continue) = %v, want %v", contArgv, wantCont)
	}
	if len(agy.StructuredFlags.ResumeFlag) != 0 || len(agy.StructuredFlags.ContinueArgs) != 0 {
		t.Fatalf("agy StructuredFlags must not pass CLI resume/continue to acp: %+v", agy.StructuredFlags)
	}
	if got := ParseVersionOutput("1.5.31\n"); got != "1.5.31" {
		t.Fatalf("ParseVersionOutput(1.5.31) = %q", got)
	}

	home := t.TempDir()
	res, err := SetupSkills(home, SkillSetupOptions{Agents: []string{"agy"}})
	if err != nil || len(res) != 1 || res[0].Action != "installed" {
		t.Fatalf("SetupSkills(agy) = %+v err=%v", res, err)
	}
	wantPath := filepath.Join(home, ".gemini", "config", "skills", "gotta", "SKILL.md")
	if _, err := os.Stat(wantPath); err != nil {
		t.Fatalf("expected agy skill at %s: %v", wantPath, err)
	}
}

func TestExpandedCatalogAndProbeHardening(t *testing.T) {
	cat := Catalog()
	if len(cat) < 30 {
		t.Fatalf("Catalog len = %d, want >= 30", len(cat))
	}
	seen := map[string]bool{}
	for _, p := range cat {
		if p.ID == "" || len(p.Binaries) == 0 {
			t.Fatalf("invalid preset: %+v", p)
		}
		if seen[p.ID] {
			t.Fatalf("duplicate preset id: %q", p.ID)
		}
		seen[p.ID] = true
	}
	for _, id := range []string{
		"aider", "cursor", "copilot", "goose", "cline",
		"amp", "roo", "openhands", "auggie", "factory-droid",
		"crush", "amazon-q", "continue", "plandex", "mentat",
		"swe-agent", "forge", "vibe", "mistral-vibe", "junie",
		"kilo-code", "zed-acp", "blackbox", "codebuddy", "qoder", "trae", "cody",
	} {
		p, ok := FindPreset(id)
		if !ok {
			t.Fatalf("missing preset/alias %q", id)
		}
		if p.SkillRelPath == "" {
			t.Fatalf("preset %q missing SkillRelPath", p.ID)
		}
	}
	for _, id := range []string{"aider", "cursor", "copilot", "goose", "cline"} {
		p, _ := FindPreset(id)
		if p.Flags.ModelFlag == "" {
			t.Fatalf("preset %q missing Flags.ModelFlag", id)
		}
	}
	scr := PosixProbeScript()
	if !strings.Contains(scr, "DISABLE_AUTO_UPDATE=true ZSH_DISABLE_COMPFIX=true") {
		t.Fatalf("PosixProbeScript missing oh-my-zsh prompt guard")
	}
}

func TestFindPresetCacheAndZeroAllocs(t *testing.T) {
	// Warm builtin map.
	if p, ok := FindPreset("Codex"); !ok || p.ID != "codex" {
		t.Fatalf("FindPreset(Codex) = (%+v, %v)", p, ok)
	}
	if p, ok := FindPreset("antigravity"); !ok || p.ID != "agy" {
		t.Fatalf("FindPreset(antigravity) = (%+v, %v)", p, ok)
	}
	allocs := testing.AllocsPerRun(100, func() {
		if _, ok := FindPreset("codex"); !ok {
			t.Fatal("missing codex")
		}
		if _, ok := FindPreset("antigravity"); !ok {
			t.Fatal("missing antigravity")
		}
	})
	if allocs != 0 {
		t.Fatalf("FindPreset allocs/run = %v, want 0", allocs)
	}

	// Custom override must take precedence over built-in preset.
	customMu.Lock()
	prev := slices.Clone(customPresets)
	customMu.Unlock()
	t.Cleanup(func() {
		customMu.Lock()
		customPresets = prev
		customMu.Unlock()
	})
	RegisterPreset(Preset{
		ID:       "codex",
		Name:     "Custom Codex",
		Aliases:  []string{"my-codex"},
		Binaries: []string{"my-codex"},
	})
	if p, ok := FindPreset("codex"); !ok || p.Name != "Custom Codex" {
		t.Fatalf("expected custom override for codex, got (%+v, %v)", p, ok)
	}
	if p, ok := FindPreset("my-codex"); !ok || p.Name != "Custom Codex" {
		t.Fatalf("expected custom alias lookup, got (%+v, %v)", p, ok)
	}
}
