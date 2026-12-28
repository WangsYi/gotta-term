// Package agentcfg provides a centralized, Magpie-style auth, provider, model,
// and profile manager for external coding-agent CLIs (Pi, Claude Code, Codex,
// OpenCode, Gemini CLI, and more) across local, WSL, and remote SSH targets.
package agentcfg

import (
	"slices"
	"strings"
)

// ConfigFormat identifies the parser/writer codec used for an agent's native
// configuration file.
type ConfigFormat string

const (
	FormatPiModelsJSON     ConfigFormat = "pi_models_json"
	FormatClaudeSettings   ConfigFormat = "claude_settings_json"
	FormatCodexTOML        ConfigFormat = "codex_toml"
	FormatOpenCodeJSON     ConfigFormat = "opencode_json"
	FormatGeminiSettings   ConfigFormat = "gemini_settings_json"
	FormatMiniMaxYAML      ConfigFormat = "minimax_yaml"
	FormatGenericJSON      ConfigFormat = "generic_json"
	FormatGenericText      ConfigFormat = "generic_text"
)

// LoginMethod declares one GUI-selectable authentication flow for an agent.
type LoginMethod struct {
	ID       string   `json:"id"`
	LabelKey string   `json:"label_key,omitempty"`
	Label    string   `json:"label,omitempty"`
	Args     []string `json:"args,omitempty"`
	Kind     string   `json:"kind,omitempty"` // "" = cli_login, "api_key" = inline GUI key entry, "logout" = cli logout, "source" = switch source
	Provider string   `json:"provider,omitempty"`
}

// AgentConfigSpec declares where a coding-agent CLI stores its configuration,
// auth file, how to launch interactive login, and which API schema it speaks.
type AgentConfigSpec struct {
	AgentID         string        `json:"agent_id"`
	DisplayName     string        `json:"display_name"`
	ConfigRelPath   string        `json:"config_rel_path"`             // relative to user home dir (POSIX slashes)
	SettingsRelPath string        `json:"settings_rel_path,omitempty"` // optional secondary settings file (e.g. Pi settings.json)
	AuthRelPath     string        `json:"auth_rel_path,omitempty"`     // optional separate auth file (e.g. Codex auth.json)
	Format          ConfigFormat  `json:"format"`
	LoginArgs       []string      `json:"login_args,omitempty"` // args passed to the agent binary for default login
	LoginHint       string        `json:"login_hint,omitempty"` // e.g. "/login" when login is inside interactive TUI
	LoginMethods    []LoginMethod `json:"login_methods,omitempty"`
	SupportsMulti   bool          `json:"supports_multi"` // multiple named providers & model lists
	DefaultAPI      string        `json:"default_api,omitempty"`
}

// SupportsStructuredEditor reports whether Gotta provides a rich Provider/Model
// form editor for this agent (beyond opening the raw config file).
func (s AgentConfigSpec) SupportsStructuredEditor() bool {
	switch s.Format {
	case FormatPiModelsJSON, FormatClaudeSettings, FormatCodexTOML, FormatOpenCodeJSON, FormatGeminiSettings, FormatMiniMaxYAML, FormatGenericJSON:
		return true
	default:
		return false
	}
}

// BuiltinSpecs returns all supported agent configuration specifications.
func BuiltinSpecs() []AgentConfigSpec {
	return []AgentConfigSpec{
		{
			AgentID:         "pi",
			DisplayName:     "Pi",
			ConfigRelPath:   ".pi/agent/models.json",
			SettingsRelPath: ".pi/agent/settings.json",
			AuthRelPath:     ".pi/agent/auth.json",
			Format:          FormatPiModelsJSON,
			LoginHint:       "/login",
			LoginMethods: []LoginMethod{
				{ID: "oauth-tui", LabelKey: "gotta.agentcfg.login_tui"},
				{ID: "api-key", LabelKey: "gotta.agentcfg.login_add_key", Kind: "api_key"},
			},
			SupportsMulti: true,
			DefaultAPI:    "openai-completions",
		},
		{
			AgentID:       "claude",
			DisplayName:   "Claude Code",
			ConfigRelPath: ".claude/settings.json",
			AuthRelPath:   ".claude/.credentials.json",
			Format:        FormatClaudeSettings,
			LoginHint:     "/login",
			LoginMethods: []LoginMethod{
				{ID: "oauth-tui", LabelKey: "gotta.agentcfg.login_tui"},
				{ID: "api-key", LabelKey: "gotta.agentcfg.login_add_key", Kind: "api_key", Provider: "anthropic"},
			},
			DefaultAPI: "anthropic-messages",
		},
		{
			AgentID:       "codex",
			DisplayName:   "Codex CLI",
			ConfigRelPath: ".codex/config.toml",
			AuthRelPath:   ".codex/auth.json",
			Format:        FormatCodexTOML,
			LoginArgs:     []string{"login"},
			LoginMethods: []LoginMethod{
				{ID: "oauth", LabelKey: "gotta.agentcfg.login_oauth", Args: []string{"login"}},
				{ID: "device-auth", LabelKey: "gotta.agentcfg.login_device", Args: []string{"login", "--device-auth"}},
				{ID: "api-key", LabelKey: "gotta.agentcfg.login_add_key", Kind: "api_key", Provider: "openai"},
			},
			SupportsMulti: true,
			DefaultAPI:    "openai-responses",
		},
		{
			AgentID:       "opencode",
			DisplayName:   "OpenCode",
			ConfigRelPath: ".config/opencode/opencode.json",
			AuthRelPath:   ".local/share/opencode/auth.json",
			Format:        FormatOpenCodeJSON,
			LoginArgs:     []string{"auth", "login"},
			LoginMethods: []LoginMethod{
				{ID: "oauth", LabelKey: "gotta.agentcfg.login_oauth", Args: []string{"auth", "login"}},
				{ID: "api-key", LabelKey: "gotta.agentcfg.login_add_key", Kind: "api_key"},
			},
			SupportsMulti: true,
			DefaultAPI:    "openai-completions",
		},
		{
			AgentID:       "gemini",
			DisplayName:   "Gemini CLI",
			ConfigRelPath: ".gemini/settings.json",
			AuthRelPath:   ".gemini/oauth_creds.json",
			Format:        FormatGeminiSettings,
			DefaultAPI:    "google-generative-ai",
		},
		{
			AgentID:       "qwen",
			DisplayName:   "Qwen Code",
			ConfigRelPath: ".qwen/settings.json",
			AuthRelPath:   ".qwen/oauth_creds.json",
			Format:        FormatGenericJSON,
			DefaultAPI:    "openai-completions",
		},
		{
			AgentID:       "cursor",
			DisplayName:   "Cursor Agent",
			ConfigRelPath: ".cursor/cli-config.json",
			Format:        FormatGenericJSON,
			LoginArgs:     []string{"login"},
		},
		{
			AgentID:       "copilot",
			DisplayName:   "GitHub Copilot",
			ConfigRelPath: ".copilot/config.json",
			Format:        FormatGenericJSON,
			LoginHint:     "/login",
		},
		{
			AgentID:       "amp",
			DisplayName:   "Amp",
			ConfigRelPath: ".config/amp/settings.json",
			Format:        FormatGenericJSON,
			LoginArgs:     []string{"login"},
		},
		{
			AgentID:       "cline",
			DisplayName:   "Cline",
			ConfigRelPath: ".cline/data/globalState.json",
			Format:        FormatGenericJSON,
			LoginArgs:     []string{"auth"},
		},
		{
			AgentID:       "crush",
			DisplayName:   "Crush",
			ConfigRelPath: ".config/crush/crush.json",
			Format:        FormatGenericJSON,
			SupportsMulti: true,
			DefaultAPI:    "openai-completions",
		},
		{
			AgentID:       "kimi",
			DisplayName:   "Kimi Code CLI",
			ConfigRelPath: ".kimi/config.toml",
			AuthRelPath:   ".kimi/credentials.json",
			Format:        FormatGenericText,
			LoginArgs:     []string{"login"},
		},
		{
			AgentID:       "minimax",
			DisplayName:   "MiniMax Code",
			ConfigRelPath: ".minimax/config.yaml",
			AuthRelPath:   ".minimax/auth/auth.json",
			Format:        FormatMiniMaxYAML,
			LoginArgs:     []string{"login"},
			LoginMethods: []LoginMethod{
				{ID: "oauth-cn", LabelKey: "gotta.agentcfg.login_oauth_cn", Args: []string{"login", "--region", "cn"}},
				{ID: "oauth-global", LabelKey: "gotta.agentcfg.login_oauth_global", Args: []string{"login", "--region", "global"}},
				{ID: "oauth-nobrowser", LabelKey: "gotta.agentcfg.login_nobrowser", Args: []string{"login", "--no-browser"}},
				{ID: "official-key", LabelKey: "gotta.agentcfg.login_official_key", Kind: "api_key", Provider: "minimax"},
				{ID: "use-token-plan", LabelKey: "gotta.agentcfg.login_use_token_plan", Args: []string{"provider", "use", "token-plan"}, Kind: "source"},
				{ID: "use-api-key", LabelKey: "gotta.agentcfg.login_use_api_key", Args: []string{"provider", "use", "api-key"}, Kind: "source"},
				{ID: "logout", LabelKey: "gotta.agentcfg.logout", Args: []string{"logout"}, Kind: "logout"},
			},
			SupportsMulti: true,
			DefaultAPI:    "openai-completions",
		},
		{
			AgentID:       "aider",
			DisplayName:   "Aider",
			ConfigRelPath: ".aider.conf.yml",
			Format:        FormatGenericText,
		},
		{
			AgentID:       "goose",
			DisplayName:   "Goose",
			ConfigRelPath: ".config/goose/config.yaml",
			Format:        FormatGenericText,
			LoginArgs:     []string{"configure"},
		},
		{
			AgentID:       "continue",
			DisplayName:   "Continue CLI",
			ConfigRelPath: ".continue/config.yaml",
			Format:        FormatGenericText,
			LoginArgs:     []string{"login"},
		},
		{
			AgentID:       "amazon-q",
			DisplayName:   "Amazon Q Developer",
			ConfigRelPath: ".aws/amazonq/settings.json",
			Format:        FormatGenericJSON,
			LoginArgs:     []string{"login"},
		},
		{
			AgentID:       "vibe",
			DisplayName:   "Mistral Vibe",
			ConfigRelPath: ".vibe/config.toml",
			Format:        FormatGenericText,
		},
		{
			AgentID:       "forge",
			DisplayName:   "Forge Code",
			ConfigRelPath: ".forge/config.yaml",
			Format:        FormatGenericText,
		},
		{
			AgentID:       "factory-droid",
			DisplayName:   "Factory Droid",
			ConfigRelPath: ".factory/settings.json",
			Format:        FormatGenericJSON,
		},
		{
			AgentID:       "kilo-code",
			DisplayName:   "Kilo Code",
			ConfigRelPath: ".kilocode/settings.json",
			Format:        FormatGenericJSON,
		},
		{
			AgentID:       "codebuddy",
			DisplayName:   "CodeBuddy",
			ConfigRelPath: ".codebuddy/settings.json",
			Format:        FormatGenericJSON,
		},
		{
			AgentID:       "qoder",
			DisplayName:   "Qoder",
			ConfigRelPath: ".qoder/settings.json",
			Format:        FormatGenericJSON,
		},
		{
			AgentID:       "trae",
			DisplayName:   "Trae CLI",
			ConfigRelPath: ".trae/settings.json",
			Format:        FormatGenericJSON,
		},
	}
}

// FindSpec looks up a declarative config specification by agent preset ID.
func FindSpec(agentID string) (AgentConfigSpec, bool) {
	id := strings.ToLower(strings.TrimSpace(agentID))
	for _, s := range BuiltinSpecs() {
		if s.AgentID == id {
			return s, true
		}
	}
	return AgentConfigSpec{}, false
}

// ProviderPreset defines a one-click provider template backed by the embedded
// models.dev catalog plus local inference server presets.
type ProviderPreset struct {
	ID       string       `json:"id"`
	Name     string       `json:"name"`
	BaseURL  string       `json:"base_url,omitempty"`
	API      string       `json:"api"`
	EnvKey   string       `json:"env_key,omitempty"`
	Doc      string       `json:"doc,omitempty"`
	Featured bool         `json:"featured,omitempty"`
	Models   []ModelEntry `json:"models,omitempty"`
}

// ProviderPresets lists all bundled LLM providers and local inference servers
// (featured providers first, then alphabetical by name).
func ProviderPresets() []ProviderPreset {
	loadCatalog()
	return slices.Clone(catalogLoaded)
}

// KnownAPIs returns the supported wire API protocols.
func KnownAPIs() []string {
	return []string{
		"openai-completions",
		"openai-responses",
		"anthropic-messages",
		"google-generative-ai",
	}
}

// ModelEntry is a single model inside a provider configuration.
type ModelEntry struct {
	ID            string `json:"id"`
	Name          string `json:"name,omitempty"`
	ContextWindow int    `json:"context_window,omitempty"`
	MaxTokens     int    `json:"max_tokens,omitempty"`
	Reasoning     bool   `json:"reasoning,omitempty"`
	Images        bool   `json:"images,omitempty"`
}

// ProviderConfig is a unified provider record editable across Pi, Codex,
// OpenCode, Claude Code, Gemini CLI, and generic JSON agents.
type ProviderConfig struct {
	ID      string       `json:"id"`
	Name    string       `json:"name,omitempty"`
	BaseURL string       `json:"base_url,omitempty"`
	APIKey  string       `json:"api_key,omitempty"`
	EnvKey  string       `json:"env_key,omitempty"`
	API     string       `json:"api,omitempty"`
	Models  []ModelEntry `json:"models,omitempty"`
}

// Doc is the editable in-memory representation of one agent's configuration on
// a specific machine (local, WSL, or SSH).
type Doc struct {
	Spec           AgentConfigSpec
	TargetID       string
	ConfigPath     string
	SettingsPath   string
	AuthPath       string
	Exists         bool
	RawText        string
	SettingsRaw    string
	AuthRaw        string
	DefaultModel   string
	ActiveProvider string
	Providers      []ProviderConfig
	EnvVars        map[string]string
	AuthConfigured bool
	AuthSummary    string
	AuthEntries    []AuthEntry
	ParseErr       string
}

// Clone deep-copies d for safe UI editing without mutating cached snapshots.
func (d *Doc) Clone() *Doc {
	if d == nil {
		return nil
	}
	cp := *d
	cp.AuthEntries = slices.Clone(d.AuthEntries)
	cp.Providers = make([]ProviderConfig, len(d.Providers))
	for i, p := range d.Providers {
		p.Models = slices.Clone(p.Models)
		cp.Providers[i] = p
	}
	if d.EnvVars != nil {
		cp.EnvVars = make(map[string]string, len(d.EnvVars))
		for k, v := range d.EnvVars {
			cp.EnvVars[k] = v
		}
	}
	return &cp
}

// AllModelIDs returns all model IDs known from providers (formatted as
// "provider/model" for multi-provider agents, or raw model ID otherwise).
func (d *Doc) AllModelIDs() []string {
	if d == nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		out = append(out, id)
	}
	add(d.DefaultModel)
	for _, p := range d.Providers {
		for _, m := range p.Models {
			if d.Spec.SupportsMulti && p.ID != "" && !strings.Contains(m.ID, "/") {
				add(p.ID + "/" + m.ID)
			} else {
				add(m.ID)
			}
		}
	}
	return out
}
