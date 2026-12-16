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
	StructuredMode  string   `json:"structured_mode,omitempty"` // "acp", "pi-rpc", "claude-stream", "codex-rpc", ""
	StructuredArgs  []string `json:"structured_args,omitempty"`
}

// SupportsStructured reports whether the agent exposes a native structured
// session protocol (ACP, Pi RPC, Claude Stream-JSON, or Codex App-Server).
func (p Preset) SupportsStructured() bool {
	return p.StructuredMode != ""
}

// ProtocolBadge returns the short badge naming p's structured wire protocol.
func (p Preset) ProtocolBadge() string {
	switch p.StructuredMode {
	case "acp":
		return "ACP"
	case "pi-rpc":
		return "Pi RPC"
	case "claude-stream":
		return "Stream JSON"
	case "codex-rpc":
		return "Codex RPC"
	}
	return ""
}

// Catalog returns all built-in coding-agent CLI presets in display order.
// Keep indices 0..6 stable for callers and tests.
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
			StructuredMode:  "claude-stream",
			StructuredArgs:  []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose", "--include-partial-messages"},
		},
		{
			ID:              "codex",
			Name:            "Codex CLI",
			Binaries:        []string{"codex"},
			YoloArgs:        []string{"--dangerously-bypass-approvals-and-sandbox"},
			PromptFlag:      "",
			SkillRelPath:    ".codex/skills/gotta/SKILL.md",
			SupportsOSC7501: true,
			StructuredMode:  "codex-rpc",
			StructuredArgs:  []string{"app-server"},
		},
		{
			ID:              "gemini",
			Name:            "Gemini CLI",
			Binaries:        []string{"gemini"},
			YoloArgs:        []string{"--yolo"},
			PromptFlag:      "-p",
			SkillRelPath:    ".agents/skills/gotta/SKILL.md",
			SupportsOSC7501: true,
			StructuredMode:  "acp",
			StructuredArgs:  []string{"--experimental-acp"},
		},
		{
			ID:              "opencode",
			Name:            "OpenCode",
			Binaries:        []string{"opencode"},
			PromptFlag:      "--prompt",
			SkillRelPath:    ".config/opencode/skills/gotta/SKILL.md",
			SupportsOSC7501: true,
			StructuredMode:  "acp",
			StructuredArgs:  []string{"acp"},
		},
		{
			ID:              "pi",
			Name:            "Pi",
			Binaries:        []string{"pi"},
			SkillRelPath:    ".pi/agent/skills/gotta/SKILL.md",
			SupportsOSC7501: true,
			StructuredMode:  "pi-rpc",
			StructuredArgs:  []string{"--mode", "rpc"},
		},
		{
			ID:              "agy",
			Name:            "Antigravity (agy)",
			Binaries:        []string{"agy"},
			YoloArgs:        []string{"--dangerously-skip-permissions"},
			PromptFlag:      "-i",
			SkillRelPath:    ".gemini/config/skills/gotta/SKILL.md",
			SupportsOSC7501: true,
			StructuredMode:  "acp",
			StructuredArgs:  []string{"acp"},
		},
		{
			ID:         "aider",
			Name:       "Aider",
			Binaries:   []string{"aider"},
			YoloArgs:   []string{"--yes"},
			PromptFlag: "--message",
		},
		{
			ID:              "kimi",
			Name:            "Kimi Code CLI",
			Binaries:        []string{"kimi"},
			PromptFlag:      "--prompt",
			SkillRelPath:    ".kimi/skills/gotta/SKILL.md",
			SupportsOSC7501: true,
			StructuredMode:  "acp",
			StructuredArgs:  []string{"acp"},
		},
		{
			ID:              "qwen",
			Name:            "Qwen Code",
			Binaries:        []string{"qwen"},
			PromptFlag:      "-p",
			SkillRelPath:    ".qwen/skills/gotta/SKILL.md",
			SupportsOSC7501: true,
			StructuredMode:  "acp",
			StructuredArgs:  []string{"--acp"},
		},
		{
			ID:              "cursor",
			Name:            "Cursor Agent",
			Binaries:        []string{"cursor-agent"},
			SupportsOSC7501: true,
			StructuredMode:  "acp",
			StructuredArgs:  []string{"acp"},
		},
		{
			ID:              "copilot",
			Name:            "GitHub Copilot",
			Binaries:        []string{"copilot"},
			SupportsOSC7501: true,
			StructuredMode:  "acp",
			StructuredArgs:  []string{"--acp"},
		},
		{
			ID:             "goose",
			Name:           "Goose",
			Binaries:       []string{"goose"},
			StructuredMode: "acp",
			StructuredArgs: []string{"acp"},
		},
		{
			ID:              "cline",
			Name:            "Cline",
			Binaries:        []string{"cline"},
			SupportsOSC7501: true,
			StructuredMode:  "acp",
			StructuredArgs:  []string{"--acp"},
		},
	}
}

// FindPreset returns the built-in Preset matching id (case-insensitive,
// accepting common aliases such as "antigravity" -> "agy").
func FindPreset(id string) (Preset, bool) {
	norm := strings.ToLower(strings.TrimSpace(id))
	switch norm {
	case "antigravity", "antigravity-cli":
		norm = "agy"
	case "kimi-code", "kimi-cli":
		norm = "kimi"
	case "qwen-code":
		norm = "qwen"
	case "cursor-agent":
		norm = "cursor"
	case "github-copilot":
		norm = "copilot"
	}
	for _, p := range Catalog() {
		if p.ID == norm {
			return p, true
		}
	}
	return Preset{}, false
}
