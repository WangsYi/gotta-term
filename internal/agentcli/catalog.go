// Package agentcli catalogs external coding-agent CLIs (Claude Code, Codex,
// Antigravity, Gemini CLI, OpenCode, Pi, Aider, Amp, Roo, OpenHands, and more),
// detects installed binaries, builds launch commands, and installs Gotta's
// Rex-style terminal control SKILL.md files.
package agentcli

import (
	"slices"
	"strings"
	"sync"
)

// CLIFlags declares how a CLI agent accepts common session, model, thinking,
// and MCP flags in interactive CLI mode or structured protocol mode.
type CLIFlags struct {
	ResumeFlag    []string `json:"resume_flag,omitempty"`
	ContinueArgs  []string `json:"continue_args,omitempty"`
	ModelFlag     string   `json:"model_flag,omitempty"`
	ThinkingFlag  string   `json:"thinking_flag,omitempty"`
	MCPConfigFlag string   `json:"mcp_config_flag,omitempty"`
	AdvisorFlag   string   `json:"advisor_flag,omitempty"`
	ModeFlag      string   `json:"mode_flag,omitempty"`
	PTCFlag       string   `json:"ptc_flag,omitempty"`
	NoPTCFlag     string   `json:"no_ptc_flag,omitempty"`
	ProfileFlag   string   `json:"profile_flag,omitempty"`
}

// InstallSpec declares package identifiers and native self-update arguments
// used to detect how an agent CLI was installed, check the latest version, and
// run one-click upgrades.
type InstallSpec struct {
	NpmPkg           string   `json:"npm_pkg,omitempty"`
	PyPIPkg          string   `json:"pypi_pkg,omitempty"`
	BrewFormula      string   `json:"brew_formula,omitempty"`
	ScoopApp         string   `json:"scoop_app,omitempty"`
	CargoCrate       string   `json:"cargo_crate,omitempty"`
	GitHubRepo       string   `json:"github_repo,omitempty"`
	NativeUpdateArgs []string `json:"native_update_args,omitempty"`
}

// Preset describes one supported external coding-agent CLI.
type Preset struct {
	ID              string      `json:"id"`
	Name            string      `json:"name"`
	Aliases         []string    `json:"aliases,omitempty"`
	Binaries        []string    `json:"binaries"`
	DefaultArgs     []string    `json:"default_args,omitempty"`
	YoloArgs        []string    `json:"yolo_args,omitempty"`
	PromptFlag      string      `json:"prompt_flag,omitempty"` // "" means positional prompt arg
	SkillRelPath    string      `json:"skill_rel_path,omitempty"`
	SupportsOSC7501 bool        `json:"supports_osc7501"`
	Flags           CLIFlags    `json:"flags,omitempty"`
	StructuredMode  string      `json:"structured_mode,omitempty"` // registered protocol ID (e.g. "acp", "pi-rpc", "claude-stream", "codex-rpc")
	StructuredArgs  []string    `json:"structured_args,omitempty"`
	StructuredFlags CLIFlags    `json:"structured_flags,omitempty"`
	StructuredYolo  bool        `json:"structured_yolo,omitempty"`
	ResumeByFile    bool        `json:"resume_by_file,omitempty"`
	Install         InstallSpec `json:"install,omitempty"`
}

var (
	customMu      sync.RWMutex
	customPresets []Preset
)

// RegisterPreset registers or replaces a custom coding-agent CLI preset at
// runtime without modifying built-in catalog entries.
func RegisterPreset(p Preset) {
	p.ID = strings.ToLower(strings.TrimSpace(p.ID))
	if p.ID == "" {
		return
	}
	customMu.Lock()
	defer customMu.Unlock()
	for i := range customPresets {
		if strings.EqualFold(customPresets[i].ID, p.ID) {
			customPresets[i] = p
			return
		}
	}
	customPresets = append(customPresets, p)
}

// SupportsStructured reports whether the agent exposes a native structured
// session protocol.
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
	return p.StructuredMode
}

// Catalog returns all built-in coding-agent CLI presets (indices 0..6 kept
// stable) followed by any custom presets registered via RegisterPreset.
func Catalog() []Preset {
	builtins := []Preset{
		{
			ID:              "claude",
			Name:            "Claude Code",
			Binaries:        []string{"claude"},
			YoloArgs:        []string{"--dangerously-skip-permissions"},
			PromptFlag:      "-p",
			SkillRelPath:    ".claude/skills/gotta/SKILL.md",
			SupportsOSC7501: true,
			Flags: CLIFlags{
				ResumeFlag:   []string{"--resume"},
				ContinueArgs: []string{"--continue"},
				ModelFlag:    "--model",
			},
			StructuredMode: "claude-stream",
			StructuredArgs: []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose", "--include-partial-messages"},
			StructuredFlags: CLIFlags{
				ResumeFlag:    []string{"--resume"},
				ContinueArgs:  []string{"--continue"},
				ModelFlag:     "--model",
				MCPConfigFlag: "--mcp-config",
			},
			StructuredYolo: true,
			Install: InstallSpec{
				NpmPkg:           "@anthropic-ai/claude-code",
				BrewFormula:      "claude-code",
				NativeUpdateArgs: []string{"update"},
			},
		},
		{
			ID:              "codex",
			Name:            "Codex CLI",
			Binaries:        []string{"codex"},
			YoloArgs:        []string{"--dangerously-bypass-approvals-and-sandbox"},
			PromptFlag:      "",
			SkillRelPath:    ".codex/skills/gotta/SKILL.md",
			SupportsOSC7501: true,
			Flags: CLIFlags{
				ResumeFlag:   []string{"resume"},
				ContinueArgs: []string{"resume", "--last"},
				ModelFlag:    "--model",
			},
			StructuredMode: "codex-rpc",
			StructuredArgs: []string{"app-server"},
			Install: InstallSpec{
				NpmPkg:      "@openai/codex",
				BrewFormula: "codex",
				GitHubRepo:  "openai/codex",
			},
		},
		{
			ID:              "gemini",
			Name:            "Gemini CLI",
			Binaries:        []string{"gemini"},
			YoloArgs:        []string{"--yolo"},
			PromptFlag:      "-p",
			SkillRelPath:    ".agents/skills/gotta/SKILL.md",
			SupportsOSC7501: true,
			Flags: CLIFlags{
				ResumeFlag: []string{"--resume"},
				ModelFlag:  "--model",
			},
			StructuredMode: "acp",
			StructuredArgs: []string{"--experimental-acp"},
			Install: InstallSpec{
				NpmPkg:      "@google/gemini-cli",
				BrewFormula: "gemini-cli",
				GitHubRepo:  "google-gemini/gemini-cli",
			},
		},
		{
			ID:              "opencode",
			Name:            "OpenCode",
			Binaries:        []string{"opencode"},
			PromptFlag:      "--prompt",
			SkillRelPath:    ".config/opencode/skills/gotta/SKILL.md",
			SupportsOSC7501: true,
			Flags: CLIFlags{
				ContinueArgs: []string{"--continue"},
				ModelFlag:    "--model",
			},
			StructuredMode: "acp",
			StructuredArgs: []string{"acp"},
			Install: InstallSpec{
				NpmPkg:           "@opencode/cli",
				BrewFormula:      "opencode",
				ScoopApp:         "opencode",
				GitHubRepo:       "anomalyco/opencode",
				NativeUpdateArgs: []string{"upgrade"},
			},
		},
		{
			ID:              "pi",
			Name:            "Pi",
			Binaries:        []string{"pi"},
			SkillRelPath:    ".pi/agent/skills/gotta/SKILL.md",
			SupportsOSC7501: true,
			Flags: CLIFlags{
				ResumeFlag:   []string{"--session"},
				ContinueArgs: []string{"--continue"},
				ModelFlag:    "--model",
			},
			StructuredMode: "pi-rpc",
			StructuredArgs: []string{"--mode", "rpc"},
			StructuredFlags: CLIFlags{
				ResumeFlag:   []string{"--session"},
				ContinueArgs: []string{"--continue"},
				ModelFlag:    "--model",
				ThinkingFlag: "--thinking",
			},
			ResumeByFile: true,
			Install: InstallSpec{
				NpmPkg:           "@earendil-works/pi-coding-agent",
				NativeUpdateArgs: []string{"update", "self"},
			},
		},
		{
			ID:              "agy",
			Name:            "Antigravity (agy)",
			Aliases:         []string{"antigravity", "antigravity-cli"},
			Binaries:        []string{"agy"},
			YoloArgs:        []string{"--dangerously-skip-permissions"},
			PromptFlag:      "-i",
			SkillRelPath:    ".gemini/config/skills/gotta/SKILL.md",
			SupportsOSC7501: true,
			Flags: CLIFlags{
				ResumeFlag:   []string{"--resume"},
				ContinueArgs: []string{"--continue"},
				ModelFlag:    "--model",
			},
			StructuredMode: "acp",
			StructuredArgs: []string{"acp"},
			Install: InstallSpec{
				NativeUpdateArgs: []string{"update"},
			},
		},
		{
			ID:           "aider",
			Name:         "Aider",
			Binaries:     []string{"aider"},
			YoloArgs:     []string{"--yes"},
			PromptFlag:   "--message",
			SkillRelPath: ".aider/skills/gotta/SKILL.md",
			Flags: CLIFlags{
				ContinueArgs: []string{"--restore-chat-history"},
				ModelFlag:    "--model",
			},
			Install: InstallSpec{
				PyPIPkg:     "aider-chat",
				BrewFormula: "aider",
			},
		},
		{
			ID:              "kimi",
			Name:            "Kimi Code CLI",
			Aliases:         []string{"kimi-code", "kimi-cli"},
			Binaries:        []string{"kimi"},
			PromptFlag:      "--prompt",
			SkillRelPath:    ".kimi/skills/gotta/SKILL.md",
			SupportsOSC7501: true,
			StructuredMode:  "acp",
			StructuredArgs:  []string{"acp"},
			Install: InstallSpec{
				NpmPkg:           "@moonshot-ai/kimi-code",
				PyPIPkg:          "kimi-cli",
				NativeUpdateArgs: []string{"upgrade", "--yes"},
			},
		},
		{
			ID:              "qwen",
			Name:            "Qwen Code",
			Aliases:         []string{"qwen-code"},
			Binaries:        []string{"qwen"},
			PromptFlag:      "-p",
			SkillRelPath:    ".qwen/skills/gotta/SKILL.md",
			SupportsOSC7501: true,
			StructuredMode:  "acp",
			StructuredArgs:  []string{"--acp"},
			Install: InstallSpec{
				NpmPkg: "@qwen-code/qwen-code",
			},
		},
		{
			ID:              "cursor",
			Name:            "Cursor Agent",
			Aliases:         []string{"cursor-agent"},
			Binaries:        []string{"cursor-agent"},
			SkillRelPath:    ".cursor/skills/gotta/SKILL.md",
			SupportsOSC7501: true,
			Flags: CLIFlags{
				ResumeFlag: []string{"--resume"},
				ModelFlag:  "--model",
			},
			StructuredMode: "acp",
			StructuredArgs: []string{"acp"},
			Install: InstallSpec{
				NativeUpdateArgs: []string{"update"},
			},
		},
		{
			ID:              "copilot",
			Name:            "GitHub Copilot",
			Aliases:         []string{"github-copilot"},
			Binaries:        []string{"copilot"},
			SkillRelPath:    ".copilot/skills/gotta/SKILL.md",
			SupportsOSC7501: true,
			Flags: CLIFlags{
				ModelFlag: "--model",
			},
			StructuredMode: "acp",
			StructuredArgs: []string{"--acp"},
			Install: InstallSpec{
				NpmPkg: "@github/copilot",
			},
		},
		{
			ID:           "goose",
			Name:         "Goose",
			Binaries:     []string{"goose"},
			SkillRelPath: ".config/goose/skills/gotta/SKILL.md",
			Flags: CLIFlags{
				ResumeFlag: []string{"--resume"},
				ModelFlag:  "--model",
			},
			StructuredMode: "acp",
			StructuredArgs: []string{"acp"},
			Install: InstallSpec{
				BrewFormula:      "goose",
				GitHubRepo:       "block/goose",
				NativeUpdateArgs: []string{"update"},
			},
		},
		{
			ID:              "cline",
			Name:            "Cline",
			Binaries:        []string{"cline"},
			SkillRelPath:    ".cline/skills/gotta/SKILL.md",
			SupportsOSC7501: true,
			Flags: CLIFlags{
				ModelFlag: "--model",
			},
			StructuredMode: "acp",
			StructuredArgs: []string{"--acp"},
			Install: InstallSpec{
				NpmPkg: "cline",
			},
		},
		{
			ID:           "amp",
			Name:         "Amp",
			Aliases:      []string{"sourcegraph-amp"},
			Binaries:     []string{"amp"},
			PromptFlag:   "-x",
			SkillRelPath: ".config/amp/skills/gotta/SKILL.md",
			Flags: CLIFlags{
				ContinueArgs: []string{"threads", "continue"},
				ModelFlag:    "--model",
			},
			StructuredMode: "acp",
			StructuredArgs: []string{"acp"},
			Install: InstallSpec{
				NpmPkg: "@sourcegraph/amp",
			},
		},
		{
			ID:           "roo",
			Name:         "Roo Code",
			Aliases:      []string{"roo-code"},
			Binaries:     []string{"roo", "roo-code"},
			SkillRelPath: ".roo/skills/gotta/SKILL.md",
			Flags: CLIFlags{
				ModelFlag: "--model",
			},
			StructuredMode: "acp",
			StructuredArgs: []string{"--acp"},
		},
		{
			ID:           "openhands",
			Name:         "OpenHands",
			Aliases:      []string{"open-hands"},
			Binaries:     []string{"openhands"},
			SkillRelPath: ".openhands/skills/gotta/SKILL.md",
			Flags: CLIFlags{
				ModelFlag: "--model",
			},
			StructuredMode: "acp",
			StructuredArgs: []string{"acp"},
			Install: InstallSpec{
				PyPIPkg: "openhands-ai",
			},
		},
		{
			ID:           "auggie",
			Name:         "Auggie (Augment)",
			Aliases:      []string{"augment"},
			Binaries:     []string{"auggie"},
			PromptFlag:   "-p",
			SkillRelPath: ".augment/skills/gotta/SKILL.md",
			Flags: CLIFlags{
				ResumeFlag:   []string{"--resume"},
				ContinueArgs: []string{"--continue"},
				ModelFlag:    "--model",
			},
			StructuredMode: "acp",
			StructuredArgs: []string{"--acp"},
			Install: InstallSpec{
				NpmPkg: "@augmentcode/auggie",
			},
		},
		{
			ID:           "factory-droid",
			Name:         "Factory Droid",
			Aliases:      []string{"droid", "factory"},
			Binaries:     []string{"droid"},
			SkillRelPath: ".factory/skills/gotta/SKILL.md",
			Flags: CLIFlags{
				ResumeFlag: []string{"--resume"},
				ModelFlag:  "--model",
			},
			StructuredMode: "acp",
			StructuredArgs: []string{"exec", "--acp"},
			Install: InstallSpec{
				NpmPkg:           "@factory/cli",
				NativeUpdateArgs: []string{"update"},
			},
		},
		{
			ID:           "crush",
			Name:         "Crush",
			Binaries:     []string{"crush"},
			YoloArgs:     []string{"--yolo"},
			PromptFlag:   "run",
			SkillRelPath: ".config/crush/skills/gotta/SKILL.md",
			Flags: CLIFlags{
				ContinueArgs: []string{"--continue"},
				ModelFlag:    "--model",
			},
			StructuredMode: "acp",
			StructuredArgs: []string{"acp"},
			Install: InstallSpec{
				BrewFormula: "charmbracelet/tap/crush",
				GitHubRepo:  "charmbracelet/crush",
			},
		},
		{
			ID:           "amazon-q",
			Name:         "Amazon Q Developer",
			Aliases:      []string{"q-cli", "kiro", "kiro-cli"},
			Binaries:     []string{"amazon-q", "kiro-cli"},
			SkillRelPath: ".aws/amazonq/skills/gotta/SKILL.md",
			Flags: CLIFlags{
				ResumeFlag: []string{"chat", "--resume"},
				ModelFlag:  "--model",
			},
		},
		{
			ID:           "continue",
			Name:         "Continue CLI",
			Aliases:      []string{"continue-dev", "cn"},
			Binaries:     []string{"cn", "continue"},
			PromptFlag:   "-p",
			SkillRelPath: ".continue/skills/gotta/SKILL.md",
			Flags: CLIFlags{
				ContinueArgs: []string{"--continue"},
				ModelFlag:    "--model",
			},
			StructuredMode: "acp",
			StructuredArgs: []string{"--acp"},
			Install: InstallSpec{
				NpmPkg: "@continuedev/cli",
			},
		},
		{
			ID:           "plandex",
			Name:         "Plandex",
			Binaries:     []string{"plandex"},
			PromptFlag:   "tell",
			SkillRelPath: ".plandex/skills/gotta/SKILL.md",
			Flags: CLIFlags{
				ModelFlag: "--model",
			},
			Install: InstallSpec{
				GitHubRepo: "plandex-ai/plandex",
			},
		},
		{
			ID:           "mentat",
			Name:         "Mentat",
			Binaries:     []string{"mentat"},
			SkillRelPath: ".mentat/skills/gotta/SKILL.md",
			Flags: CLIFlags{
				ModelFlag: "--model",
			},
		},
		{
			ID:           "swe-agent",
			Name:         "SWE-agent",
			Aliases:      []string{"sweagent"},
			Binaries:     []string{"sweagent", "swe-agent"},
			SkillRelPath: ".sweagent/skills/gotta/SKILL.md",
			Flags: CLIFlags{
				ModelFlag: "--model",
			},
		},
		{
			ID:           "forge",
			Name:         "Forge Code",
			Aliases:      []string{"forgecode"},
			Binaries:     []string{"forge"},
			PromptFlag:   "-p",
			SkillRelPath: ".forge/skills/gotta/SKILL.md",
			Flags: CLIFlags{
				ModelFlag: "--model",
			},
			StructuredMode: "acp",
			StructuredArgs: []string{"acp"},
			Install: InstallSpec{
				NpmPkg: "forgecode",
			},
		},
		{
			ID:           "vibe",
			Name:         "Mistral Vibe",
			Aliases:      []string{"mistral-vibe"},
			Binaries:     []string{"vibe", "mistral-vibe"},
			PromptFlag:   "-p",
			SkillRelPath: ".vibe/skills/gotta/SKILL.md",
			Flags: CLIFlags{
				ContinueArgs: []string{"--continue"},
				ModelFlag:    "--model",
			},
			StructuredMode: "acp",
			StructuredArgs: []string{"--acp"},
			Install: InstallSpec{
				PyPIPkg: "mistral-vibe",
			},
		},
		{
			ID:           "junie",
			Name:         "Junie (JetBrains)",
			Aliases:      []string{"jetbrains-junie"},
			Binaries:     []string{"junie"},
			SkillRelPath: ".junie/skills/gotta/SKILL.md",
			Flags: CLIFlags{
				ModelFlag: "--model",
			},
			StructuredMode: "acp",
			StructuredArgs: []string{"--acp"},
			Install: InstallSpec{
				NpmPkg: "@jetbrains/junie-cli",
			},
		},
		{
			ID:           "kilo-code",
			Name:         "Kilo Code",
			Aliases:      []string{"kilo", "kilocode"},
			Binaries:     []string{"kilo", "kilocode"},
			SkillRelPath: ".kilocode/skills/gotta/SKILL.md",
			Flags: CLIFlags{
				ModelFlag: "--model",
			},
			StructuredMode: "acp",
			StructuredArgs: []string{"acp"},
			Install: InstallSpec{
				NpmPkg: "@kilocode/cli",
			},
		},
		{
			ID:             "zed-acp",
			Name:           "Zed ACP",
			Aliases:        []string{"zed-agent"},
			Binaries:       []string{"zed-acp"},
			SkillRelPath:   ".config/zed/skills/gotta/SKILL.md",
			StructuredMode: "acp",
			StructuredArgs: []string{"acp"},
		},
		{
			ID:           "blackbox",
			Name:         "Blackbox AI",
			Aliases:      []string{"blackbox-cli"},
			Binaries:     []string{"blackbox"},
			SkillRelPath: ".blackbox/skills/gotta/SKILL.md",
			Flags: CLIFlags{
				ModelFlag: "--model",
			},
			Install: InstallSpec{
				NpmPkg: "blackbox-cli",
			},
		},
		{
			ID:           "codebuddy",
			Name:         "CodeBuddy",
			Aliases:      []string{"codebuddy-cli"},
			Binaries:     []string{"codebuddy"},
			PromptFlag:   "-p",
			SkillRelPath: ".codebuddy/skills/gotta/SKILL.md",
			Flags: CLIFlags{
				ResumeFlag:   []string{"--resume"},
				ContinueArgs: []string{"--continue"},
				ModelFlag:    "--model",
			},
			StructuredMode: "acp",
			StructuredArgs: []string{"--acp"},
			Install: InstallSpec{
				NpmPkg: "@tencent-ai/codebuddy-code",
			},
		},
		{
			ID:           "qoder",
			Name:         "Qoder",
			Aliases:      []string{"qodercli"},
			Binaries:     []string{"qodercli", "qoder"},
			PromptFlag:   "-p",
			SkillRelPath: ".qoder/skills/gotta/SKILL.md",
			Flags: CLIFlags{
				ModelFlag: "--model",
			},
			StructuredMode: "acp",
			StructuredArgs: []string{"--acp"},
			Install: InstallSpec{
				NpmPkg: "@qoder-ai/qodercli",
			},
		},
		{
			ID:           "trae",
			Name:         "Trae CLI",
			Aliases:      []string{"trae-cli"},
			Binaries:     []string{"trae-cli", "trae"},
			SkillRelPath: ".trae/skills/gotta/SKILL.md",
			Flags: CLIFlags{
				ModelFlag: "--model",
			},
			StructuredMode: "acp",
			StructuredArgs: []string{"acp"},
		},
		{
			ID:           "cody",
			Name:         "Sourcegraph Cody",
			Aliases:      []string{"sourcegraph-cody"},
			Binaries:     []string{"cody"},
			SkillRelPath: ".sourcegraph/skills/gotta/SKILL.md",
			Flags: CLIFlags{
				ModelFlag: "--model",
			},
			Install: InstallSpec{
				NpmPkg: "@sourcegraph/cody",
			},
		},
		{
			ID:              "minimax",
			Name:            "MiniMax Code",
			Aliases:         []string{"minimax-code", "mcode"},
			Binaries:        []string{"mcode", "minimax-code"},
			PromptFlag:      "",
			SkillRelPath:    ".minimax/skills/gotta/SKILL.md",
			SupportsOSC7501: true,
			Flags: CLIFlags{
				ResumeFlag:   []string{"--session"},
				ContinueArgs: []string{"--continue"},
				ModelFlag:    "--model",
				AdvisorFlag:  "--advisor",
				ModeFlag:     "--mode",
				PTCFlag:      "--ptc",
				NoPTCFlag:    "--no-ptc",
				ProfileFlag:  "--profile",
			},
			StructuredMode: "acp",
			StructuredArgs: []string{"acp"},
			StructuredFlags: CLIFlags{
				PTCFlag:     "--ptc",
				NoPTCFlag:   "--no-ptc",
				ProfileFlag: "--profile",
			},
			Install: InstallSpec{
				NpmPkg:           "@minimax-ai/code",
				GitHubRepo:       "MiniMax-AI/minimax-code",
				NativeUpdateArgs: []string{"update"},
			},
		},
		{
			ID:              "omp",
			Name:            "Oh My Pi (omp)",
			Aliases:         []string{"oh-my-pi", "omp-cli"},
			Binaries:        []string{"omp"},
			PromptFlag:      "-p",
			SkillRelPath:    ".omp/agent/skills/gotta/SKILL.md",
			SupportsOSC7501: true,
			Flags: CLIFlags{
				ResumeFlag:   []string{"--resume"},
				ContinueArgs: []string{"--continue"},
				ModelFlag:    "--model",
			},
			Install: InstallSpec{
				NpmPkg: "@oh-my-pi/pi-coding-agent",
			},
		},
	}

	customMu.RLock()
	extra := slices.Clone(customPresets)
	customMu.RUnlock()
	for _, cp := range extra {
		replaced := false
		for i := range builtins {
			if strings.EqualFold(builtins[i].ID, cp.ID) {
				builtins[i] = cp
				replaced = true
				break
			}
		}
		if !replaced {
			builtins = append(builtins, cp)
		}
	}
	return builtins
}

// FindPreset returns the registered Preset matching id or any of its Aliases
// (case-insensitive).
func FindPreset(id string) (Preset, bool) {
	norm := strings.ToLower(strings.TrimSpace(id))
	if norm == "" {
		return Preset{}, false
	}
	all := Catalog()
	for _, p := range all {
		if strings.EqualFold(p.ID, norm) {
			return p, true
		}
	}
	for _, p := range all {
		for _, al := range p.Aliases {
			if strings.EqualFold(al, norm) {
				return p, true
			}
		}
	}
	return Preset{}, false
}
