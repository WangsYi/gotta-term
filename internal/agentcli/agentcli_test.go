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
