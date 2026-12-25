package agentcli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGottaSkillMarkdownV2Content(t *testing.T) {
	md := GottaSkillMarkdown()
	for _, want := range []string{
		"<!-- gotta-skill-v2 -->",
		"gotta-cli",
		"gotta events",
		"--submit",
		"--pattern",
		"--status",
		"--format",
		"gotta agent",
		"gotta focus",
		"gotta zoom",
		"gotta swap",
		"gotta notify",
		"gotta open",
		"gotta whoami",
		"gotta api",
		"gotta forward",
		"gotta hosts",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("GottaSkillMarkdown missing %q", want)
		}
	}
}

func TestClaudeSessionStartHookNonDestructiveMergeAndRemove(t *testing.T) {
	home := t.TempDir()
	settingsPath := filepath.Join(home, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(settingsPath), 0o755); err != nil {
		t.Fatal(err)
	}

	// Pre-populate ~/.claude/settings.json with user settings and existing hooks.
	existing := `{
  "theme": "dark",
  "permissions": { "allow": ["Bash(go test:*)"] },
  "hooks": {
    "PreToolUse": [
      { "matcher": "Bash", "hooks": [{ "type": "command", "command": "echo pre" }] }
    ],
    "SessionStart": [
      { "matcher": "", "hooks": [{ "type": "command", "command": "echo user-session-hook" }] }
    ]
  }
}`
	if err := os.WriteFile(settingsPath, []byte(existing), 0o644); err != nil {
		t.Fatal(err)
	}

	// Dry-run must NOT modify settings.json.
	dry, err := SetupSkills(home, SkillSetupOptions{Agents: []string{"claude"}, DryRun: true})
	if err != nil || len(dry) != 1 || dry[0].HookAction != "installed" {
		t.Fatalf("dry-run = %+v err=%v", dry, err)
	}
	if inst, _, _ := ClaudeSessionHookStatus(home); inst {
		t.Fatal("dry-run unexpectedly installed Claude hook")
	}

	// Install merges Gotta hook alongside user settings and user hooks.
	res, err := SetupSkills(home, SkillSetupOptions{Agents: []string{"claude"}})
	if err != nil || len(res) != 1 || res[0].Action != "installed" || res[0].HookAction != "installed" {
		t.Fatalf("install = %+v err=%v", res, err)
	}
	inst, cur, gotPath := ClaudeSessionHookStatus(home)
	if !inst || !cur || gotPath != settingsPath {
		t.Fatalf("ClaudeSessionHookStatus = inst=%v cur=%v path=%q", inst, cur, gotPath)
	}

	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("merged settings.json invalid JSON: %v\n%s", err, raw)
	}
	if parsed["theme"] != "dark" {
		t.Fatalf("existing theme key lost: %+v", parsed)
	}
	if !strings.Contains(string(raw), "echo user-session-hook") || !strings.Contains(string(raw), "echo pre") {
		t.Fatalf("existing user hooks lost:\n%s", raw)
	}

	// Re-run is idempotent.
	res2, err := SetupSkills(home, SkillSetupOptions{Agents: []string{"claude"}})
	if err != nil || len(res2) != 1 || res2[0].Action != "unchanged" || res2[0].HookAction != "unchanged" {
		t.Fatalf("re-run = %+v err=%v", res2, err)
	}

	// Uninstall removes ONLY Gotta's hook and preserves user hooks + settings.
	rem, err := SetupSkills(home, SkillSetupOptions{Agents: []string{"claude"}, Uninstall: true})
	if err != nil || len(rem) != 1 || rem[0].Action != "removed" || rem[0].HookAction != "removed" {
		t.Fatalf("uninstall = %+v err=%v", rem, err)
	}
	if inst, _, _ := ClaudeSessionHookStatus(home); inst {
		t.Fatal("Claude hook still present after uninstall")
	}
	rawAfter, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawAfter), "echo user-session-hook") || !strings.Contains(string(rawAfter), `"theme": "dark"`) {
		t.Fatalf("uninstall destroyed user settings/hooks:\n%s", rawAfter)
	}
	if strings.Contains(string(rawAfter), claudeSessionHookMarker) {
		t.Fatalf("gotta hook marker still in settings.json:\n%s", rawAfter)
	}
}

func TestClaudeHookSkipOption(t *testing.T) {
	home := t.TempDir()
	res, err := SetupSkills(home, SkillSetupOptions{Agents: []string{"claude"}, SkipClaudeHook: true})
	if err != nil || len(res) != 1 || res[0].HookAction != "" {
		t.Fatalf("SkipClaudeHook = %+v err=%v", res, err)
	}
	if inst, _, _ := ClaudeSessionHookStatus(home); inst {
		t.Fatal("SkipClaudeHook unexpectedly created hook")
	}
}
