// Package agentcli catalogs external coding-agent CLIs (Claude Code, Codex,
// Antigravity, Gemini CLI, OpenCode, Pi, Aider), detects installed binaries,
// builds launch commands, and installs Gotta's Rex-style terminal control
// SKILL.md files.
package agentcli

import "strings"

// Preset describes one supported external coding-agent CLI.
type Preset struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Binaries        []string `json:"binaries"`
	DefaultArgs     []string `json:"default_args,omitempty"`
	YoloArgs        []string `json:"yolo_args,omitempty"`
	PromptFlag      string   `json:"prompt_flag,omitempty"` // "" means positional prompt arg
	SkillRelPath    string   `json:"skill_rel_path,omitempty"`
	SupportsOSC7501 bool     `json:"supports_osc7501"`
}

// Catalog returns all built-in coding-agent CLI presets in display order.
func Catalog() []Preset {
	return []Preset{
		{
			ID:              "claude",
			Name:            "Claude Code",
			Binaries:        []string{"claude"},
			YoloArgs:        []string{"--dangerously-skip-permissions"},
			PromptFlag:      "-p",
			SkillRelPath:    ".claude/skills/gotta/SKILL.md",
			SupportsOSC7501: true,
		},
		{
			ID:              "codex",
			Name:            "Codex CLI",
			Binaries:        []string{"codex"},
			YoloArgs:        []string{"--dangerously-bypass-approvals-and-sandbox"},
			PromptFlag:      "",
			SkillRelPath:    ".codex/skills/gotta/SKILL.md",
			SupportsOSC7501: true,
		},
		{
			ID:              "gemini",
			Name:            "Gemini CLI",
			Binaries:        []string{"gemini"},
			YoloArgs:        []string{"--yolo"},
			PromptFlag:      "-p",
			SkillRelPath:    ".agents/skills/gotta/SKILL.md",
			SupportsOSC7501: true,
		},
		{
			ID:              "opencode",
			Name:            "OpenCode",
			Binaries:        []string{"opencode"},
			PromptFlag:      "--prompt",
			SkillRelPath:    ".config/opencode/skills/gotta/SKILL.md",
			SupportsOSC7501: true,
		},
		{
			ID:              "pi",
			Name:            "Pi",
			Binaries:        []string{"pi"},
			SkillRelPath:    ".pi/agent/skills/gotta/SKILL.md",
			SupportsOSC7501: true,
		},
		{
			ID:              "agy",
			Name:            "Antigravity (agy)",
			Binaries:        []string{"agy"},
			YoloArgs:        []string{"--dangerously-skip-permissions"},
			PromptFlag:      "-i",
			SkillRelPath:    ".gemini/config/skills/gotta/SKILL.md",
			SupportsOSC7501: true,
		},
		{
			ID:         "aider",
			Name:       "Aider",
			Binaries:   []string{"aider"},
			YoloArgs:   []string{"--yes"},
			PromptFlag: "--message",
		},
	}
}

// FindPreset returns the built-in Preset matching id (case-insensitive,
// accepting common aliases such as "antigravity" -> "agy").
func FindPreset(id string) (Preset, bool) {
	norm := strings.ToLower(strings.TrimSpace(id))
	if norm == "antigravity" || norm == "antigravity-cli" {
		norm = "agy"
	}
	for _, p := range Catalog() {
		if p.ID == norm {
			return p, true
		}
	}
	return Preset{}, false
}
