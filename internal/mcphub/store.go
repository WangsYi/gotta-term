package mcphub

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"gotta/internal/config"
)

// ServerConfig describes one external MCP server configured or imported by the user.
type ServerConfig struct {
	Name             string            `json:"name"`
	Transport        string            `json:"transport"` // "stdio" | "http"
	Command          string            `json:"command,omitempty"`
	Args             []string          `json:"args,omitempty"`
	URL              string            `json:"url,omitempty"`
	Env              map[string]string `json:"env,omitempty"`
	Headers          map[string]string `json:"headers,omitempty"`
	AuthType         string            `json:"auth_type,omitempty"`         // "none" | "bearer" | "oauth"
	OAuthStatus      string            `json:"oauth_status,omitempty"`
	DisabledAgents   []string          `json:"disabled_agents,omitempty"`
	DisabledProjects []string          `json:"disabled_projects,omitempty"`
	PresetID         string            `json:"preset_id,omitempty"`
	Enabled          bool              `json:"enabled"`
	Source           string            `json:"source,omitempty"` // "gotta" | "claude" | "cursor" | "codex" | "gemini" | "opencode" | "pi"
}

// MCPServer is an alias for ServerConfig.
type MCPServer = ServerConfig

// EnabledForAgent reports whether the server is enabled globally and not excluded for agentID.
func (sc ServerConfig) EnabledForAgent(agentID string) bool {
	if !sc.Enabled {
		return false
	}
	id := strings.ToLower(strings.TrimSpace(agentID))
	if id == "" {
		return true
	}
	for _, d := range sc.DisabledAgents {
		if strings.EqualFold(strings.TrimSpace(d), id) {
			return false
		}
	}
	return true
}

// EnabledForProject reports whether the server is enabled globally and not excluded for projectDir.
func (sc ServerConfig) EnabledForProject(projectDir string) bool {
	if !sc.Enabled {
		return false
	}
	norm := strings.ToLower(filepath.Clean(strings.TrimSpace(projectDir)))
	if norm == "" || norm == "." {
		return true
	}
	for _, d := range sc.DisabledProjects {
		if strings.ToLower(filepath.Clean(strings.TrimSpace(d))) == norm {
			return false
		}
	}
	return true
}

// MCPPreset describes a curated one-click MCP server template.
type MCPPreset struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Category    string            `json:"category,omitempty"`
	Transport   string            `json:"transport"` // "stdio" | "http"
	Command     string            `json:"command,omitempty"`
	Args        []string          `json:"args,omitempty"`
	URL         string            `json:"url,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	AuthType    string            `json:"auth_type,omitempty"`
}

// ToServerConfig converts a preset into an enabled ServerConfig linked via PresetID.
func (p MCPPreset) ToServerConfig() ServerConfig {
	var envCopy map[string]string
	if len(p.Env) > 0 {
		envCopy = make(map[string]string, len(p.Env))
		for k, v := range p.Env {
			envCopy[k] = v
		}
	}
	var hdrCopy map[string]string
	if len(p.Headers) > 0 {
		hdrCopy = make(map[string]string, len(p.Headers))
		for k, v := range p.Headers {
			hdrCopy[k] = v
		}
	}
	return ServerConfig{
		Name:      p.ID,
		Transport: p.Transport,
		Command:   p.Command,
		Args:      append([]string(nil), p.Args...),
		URL:       p.URL,
		Env:       envCopy,
		Headers:   hdrCopy,
		AuthType:  p.AuthType,
		PresetID:  p.ID,
		Enabled:   true,
		Source:    "gotta",
	}
}

// Presets returns the built-in catalog of popular MCP server presets.
func Presets() []MCPPreset {
	return []MCPPreset{
		{
			ID:          "filesystem",
			Name:        "Filesystem",
			Description: "Secure read/write access to allowed local directories.",
			Category:    "core",
			Transport:   "stdio",
			Command:     "npx",
			Args:        []string{"-y", "@modelcontextprotocol/server-filesystem", "."},
			AuthType:    "none",
		},
		{
			ID:          "github",
			Name:        "GitHub",
			Description: "Issues, PRs, repositories, and code search via GitHub API.",
			Category:    "vcs",
			Transport:   "stdio",
			Command:     "npx",
			Args:        []string{"-y", "@modelcontextprotocol/server-github"},
			Env:         map[string]string{"GITHUB_PERSONAL_ACCESS_TOKEN": ""},
			AuthType:    "bearer",
		},
		{
			ID:          "fetch",
			Name:        "Fetch",
			Description: "Fetch web pages and convert HTML content to clean Markdown.",
			Category:    "web",
			Transport:   "stdio",
			Command:     "uvx",
			Args:        []string{"mcp-server-fetch"},
			AuthType:    "none",
		},
		{
			ID:          "memory",
			Name:        "Memory",
			Description: "Persistent knowledge graph memory shared across agent sessions.",
			Category:    "core",
			Transport:   "stdio",
			Command:     "npx",
			Args:        []string{"-y", "@modelcontextprotocol/server-memory"},
			AuthType:    "none",
		},
		{
			ID:          "playwright",
			Name:        "Playwright",
			Description: "Browser automation, DOM inspection, and visual testing.",
			Category:    "web",
			Transport:   "stdio",
			Command:     "npx",
			Args:        []string{"-y", "@playwright/mcp@latest"},
			AuthType:    "none",
		},
		{
			ID:          "context7",
			Name:        "Context7",
			Description: "Up-to-date library documentation and code examples.",
			Category:    "docs",
			Transport:   "stdio",
			Command:     "npx",
			Args:        []string{"-y", "@upstash/context7-mcp"},
			AuthType:    "none",
		},
		{
			ID:          "postgres",
			Name:        "Postgres",
			Description: "Schema inspection and read-only SQL queries on PostgreSQL.",
			Category:    "data",
			Transport:   "stdio",
			Command:     "npx",
			Args:        []string{"-y", "@modelcontextprotocol/server-postgres", "postgresql://localhost/postgres"},
			AuthType:    "bearer",
		},
		{
			ID:          "sequential-thinking",
			Name:        "Sequential Thinking",
			Description: "Dynamic multi-step reasoning and problem decomposition tool.",
			Category:    "core",
			Transport:   "stdio",
			Command:     "npx",
			Args:        []string{"-y", "@modelcontextprotocol/server-sequential-thinking"},
			AuthType:    "none",
		},
	}
}

// ConfigFile is the persisted JSON structure under %APPDATA%\gotta\mcp.json.
type ConfigFile struct {
	Servers []ServerConfig `json:"servers"`
}

// Store manages persisted external MCP server configurations.
type Store struct {
	mu      sync.Mutex
	path    string
	servers []ServerConfig
}

// NewStore opens or creates the MCP configuration store at path (defaults to
// <config.Dir()>/mcp.json).
func NewStore(path string) *Store {
	if strings.TrimSpace(path) == "" {
		if dir, err := config.Dir(); err == nil {
			path = filepath.Join(dir, "mcp.json")
		}
	}
	st := &Store{path: path}
	st.Load()
	return st
}

// Load reads mcp.json from disk if present.
func (s *Store) Load() {
	if s == nil || s.path == "" {
		return
	}
	b, err := os.ReadFile(s.path)
	if err != nil {
		return
	}
	var cf ConfigFile
	if json.Unmarshal(b, &cf) != nil {
		return
	}
	s.mu.Lock()
	s.servers = append([]ServerConfig(nil), cf.Servers...)
	s.mu.Unlock()
}

func (s *Store) saveLocked() error {
	if s.path == "" {
		return nil
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(ConfigFile{Servers: s.servers}, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".mcp-*.tmp")
	if err != nil {
		return os.WriteFile(s.path, b, 0o600)
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		// Best-effort on platforms where Chmod is limited.
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, s.path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// List returns a copy of all configured external MCP servers.
func (s *Store) List() []ServerConfig {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ServerConfig, len(s.servers))
	copy(out, s.servers)
	return out
}

// AddOrUpdate inserts or updates a ServerConfig keyed case-insensitively by Name.
func (s *Store) AddOrUpdate(cfg ServerConfig) error {
	cfg.Name = strings.TrimSpace(cfg.Name)
	if cfg.Name == "" {
		return nil
	}
	if cfg.Transport == "" {
		if strings.TrimSpace(cfg.URL) != "" {
			cfg.Transport = "http"
		} else {
			cfg.Transport = "stdio"
		}
	}
	if cfg.AuthType == "" {
		cfg.AuthType = "none"
	}
	if cfg.Source == "" {
		cfg.Source = "gotta"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	found := false
	for i := range s.servers {
		if strings.EqualFold(s.servers[i].Name, cfg.Name) {
			s.servers[i] = cfg
			found = true
			break
		}
	}
	if !found {
		s.servers = append(s.servers, cfg)
	}
	return s.saveLocked()
}

// SetEnabled toggles a configured server's enabled flag.
func (s *Store) SetEnabled(name string, enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.servers {
		if strings.EqualFold(s.servers[i].Name, name) {
			s.servers[i].Enabled = enabled
			break
		}
	}
	return s.saveLocked()
}

// Remove deletes a configured server by name.
func (s *Store) Remove(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.servers[:0]
	for _, sc := range s.servers {
		if !strings.EqualFold(sc.Name, name) {
			out = append(out, sc)
		}
	}
	s.servers = out
	return s.saveLocked()
}

// DiscoverExternal scans standard Claude Code, Cursor, Claude Desktop, Codex,
// Gemini, OpenCode, and Pi MCP configs on disk and returns non-empty discovered
// servers (without mutating Store).
func DiscoverExternal() []ServerConfig {
	home, _ := os.UserHomeDir()
	appData, _ := os.UserConfigDir()
	return DiscoverExternalFrom(home, appData)
}

// DiscoverExternalFrom scans external MCP config files relative to home and appData.
func DiscoverExternalFrom(home, appData string) []ServerConfig {
	type candidate struct {
		path   string
		source string
		format string // "json_standard" | "json_opencode" | "toml_codex"
	}
	var paths []candidate
	if home != "" {
		paths = append(paths,
			candidate{filepath.Join(home, ".claude.json"), "claude", "json_standard"},
			candidate{filepath.Join(home, ".cursor", "mcp.json"), "cursor", "json_standard"},
			candidate{filepath.Join(home, ".codex", "config.toml"), "codex", "toml_codex"},
			candidate{filepath.Join(home, ".gemini", "settings.json"), "gemini", "json_standard"},
			candidate{filepath.Join(home, ".config", "opencode", "opencode.json"), "opencode", "json_opencode"},
			candidate{filepath.Join(home, ".pi", "agent", "mcp.json"), "pi", "json_standard"},
		)
	}
	if appData != "" {
		paths = append(paths, candidate{filepath.Join(appData, "Claude", "claude_desktop_config.json"), "claude", "json_standard"})
	}

	seen := map[string]bool{}
	var out []ServerConfig
	addUnique := func(sc ServerConfig) {
		key := strings.ToLower(strings.TrimSpace(sc.Name))
		if key == "" || seen[key] {
			return
		}
		if sc.Command == "" && sc.URL == "" {
			return
		}
		seen[key] = true
		out = append(out, sc)
	}

	for _, c := range paths {
		b, err := os.ReadFile(c.path)
		if err != nil {
			continue
		}
		switch c.format {
		case "toml_codex":
			for _, sc := range parseCodexTOML(b, c.source) {
				addUnique(sc)
			}
		case "json_opencode":
			for _, sc := range parseOpenCodeJSON(b, c.source) {
				addUnique(sc)
			}
		default:
			for _, sc := range parseStandardMCPJSON(b, c.source) {
				addUnique(sc)
			}
		}
	}
	return out
}

func parseStandardMCPJSON(b []byte, source string) []ServerConfig {
	var doc struct {
		MCPServers map[string]struct {
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			URL     string            `json:"url"`
			HTTPURL string            `json:"httpUrl"`
			Env     map[string]string `json:"env"`
			Headers map[string]string `json:"headers"`
			Type    string            `json:"type"`
		} `json:"mcpServers"`
	}
	if json.Unmarshal(b, &doc) != nil || len(doc.MCPServers) == 0 {
		return nil
	}
	names := make([]string, 0, len(doc.MCPServers))
	for k := range doc.MCPServers {
		names = append(names, k)
	}
	sort.Strings(names)
	var out []ServerConfig
	for _, k := range names {
		v := doc.MCPServers[k]
		url := strings.TrimSpace(v.URL)
		if url == "" {
			url = strings.TrimSpace(v.HTTPURL)
		}
		if v.Command == "" && url == "" {
			continue
		}
		tr := "stdio"
		if url != "" || strings.EqualFold(v.Type, "http") || strings.EqualFold(v.Type, "sse") {
			tr = "http"
		}
		out = append(out, ServerConfig{
			Name:      k,
			Transport: tr,
			Command:   v.Command,
			Args:      v.Args,
			URL:       url,
			Env:       v.Env,
			Headers:   v.Headers,
			AuthType:  "none",
			Enabled:   true,
			Source:    source,
		})
	}
	return out
}

func parseOpenCodeJSON(b []byte, source string) []ServerConfig {
	var doc struct {
		MCP map[string]struct {
			Type        string            `json:"type"`
			Command     json.RawMessage   `json:"command"`
			Args        []string          `json:"args"`
			URL         string            `json:"url"`
			Environment map[string]string `json:"environment"`
			Env         map[string]string `json:"env"`
			Headers     map[string]string `json:"headers"`
			Enabled     *bool             `json:"enabled"`
		} `json:"mcp"`
	}
	if json.Unmarshal(b, &doc) != nil {
		return nil
	}
	if len(doc.MCP) == 0 {
		return parseStandardMCPJSON(b, source)
	}
	names := make([]string, 0, len(doc.MCP))
	for k := range doc.MCP {
		names = append(names, k)
	}
	sort.Strings(names)
	var out []ServerConfig
	for _, k := range names {
		v := doc.MCP[k]
		cmd := ""
		args := append([]string(nil), v.Args...)
		if len(v.Command) > 0 {
			var arr []string
			var s string
			if json.Unmarshal(v.Command, &arr) == nil && len(arr) > 0 {
				cmd = arr[0]
				args = append(arr[1:], args...)
			} else if json.Unmarshal(v.Command, &s) == nil {
				cmd = s
			}
		}
		env := v.Environment
		if len(env) == 0 {
			env = v.Env
		}
		enabled := true
		if v.Enabled != nil {
			enabled = *v.Enabled
		}
		tr := "stdio"
		if strings.TrimSpace(v.URL) != "" || strings.EqualFold(v.Type, "remote") || strings.EqualFold(v.Type, "http") {
			tr = "http"
		}
		if cmd == "" && strings.TrimSpace(v.URL) == "" {
			continue
		}
		out = append(out, ServerConfig{
			Name:      k,
			Transport: tr,
			Command:   cmd,
			Args:      args,
			URL:       strings.TrimSpace(v.URL),
			Env:       env,
			Headers:   v.Headers,
			AuthType:  "none",
			Enabled:   enabled,
			Source:    source,
		})
	}
	return out
}

// parseCodexTOML extracts [mcp_servers.<name>] tables (and optional .env / .http_headers / .headers subtables)
// from a Codex config.toml without external TOML dependencies.
func parseCodexTOML(b []byte, source string) []ServerConfig {
	servers := map[string]*ServerConfig{}
	ensure := func(name string) *ServerConfig {
		sc, ok := servers[name]
		if !ok {
			sc = &ServerConfig{
				Name:      name,
				Transport: "stdio",
				AuthType:  "none",
				Enabled:   true,
				Source:    source,
			}
			servers[name] = sc
		}
		return sc
	}

	section := ""
	sub := "" // "", "env", "headers"
	for _, rawLine := range strings.Split(string(b), "\n") {
		line := strings.TrimSpace(stripTOMLComment(rawLine))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			hdr := strings.TrimSpace(line[1 : len(line)-1])
			section, sub = "", ""
			if rest, ok := strings.CutPrefix(hdr, "mcp_servers."); ok {
				parts := splitTOMLKeyPath(rest)
				if len(parts) >= 1 && parts[0] != "" {
					section = parts[0]
					ensure(section)
					if len(parts) >= 2 {
						switch parts[1] {
						case "env":
							sub = "env"
						case "headers", "http_headers":
							sub = "headers"
						}
					}
				}
			}
			continue
		}
		if section == "" {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = unquoteTOMLKey(strings.TrimSpace(key))
		val = strings.TrimSpace(val)
		sc := ensure(section)
		switch sub {
		case "env":
			if sc.Env == nil {
				sc.Env = map[string]string{}
			}
			sc.Env[key] = parseTOMLString(val)
			continue
		case "headers":
			if sc.Headers == nil {
				sc.Headers = map[string]string{}
			}
			sc.Headers[key] = parseTOMLString(val)
			continue
		}
		switch key {
		case "command":
			sc.Command = parseTOMLString(val)
		case "args":
			sc.Args = parseTOMLStringArray(val)
		case "url":
			sc.URL = parseTOMLString(val)
			if sc.URL != "" {
				sc.Transport = "http"
			}
		case "enabled":
			sc.Enabled = !strings.EqualFold(val, "false")
		case "bearer_token_env_var":
			if sc.AuthType == "none" || sc.AuthType == "" {
				sc.AuthType = "bearer"
			}
		case "env":
			if m := parseTOMLInlineTable(val); len(m) > 0 {
				if sc.Env == nil {
					sc.Env = map[string]string{}
				}
				for k, v := range m {
					sc.Env[k] = v
				}
			}
		case "headers", "http_headers":
			if m := parseTOMLInlineTable(val); len(m) > 0 {
				if sc.Headers == nil {
					sc.Headers = map[string]string{}
				}
				for k, v := range m {
					sc.Headers[k] = v
				}
			}
		}
	}

	names := make([]string, 0, len(servers))
	for k, sc := range servers {
		if sc.Command != "" || sc.URL != "" {
			names = append(names, k)
		}
	}
	sort.Strings(names)
	out := make([]ServerConfig, 0, len(names))
	for _, k := range names {
		out = append(out, *servers[k])
	}
	return out
}

func stripTOMLComment(line string) string {
	var quote byte
	escaped := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if quote != 0 {
			if quote == '"' && ch == '\\' && !escaped {
				escaped = true
				continue
			}
			if ch == quote && !escaped {
				quote = 0
			}
			escaped = false
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			continue
		}
		if ch == '#' {
			return line[:i]
		}
	}
	return line
}

func splitTOMLKeyPath(s string) []string {
	var parts []string
	var cur strings.Builder
	var quote byte
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
			} else {
				cur.WriteByte(ch)
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			continue
		}
		if ch == '.' {
			parts = append(parts, strings.TrimSpace(cur.String()))
			cur.Reset()
			continue
		}
		cur.WriteByte(ch)
	}
	if cur.Len() > 0 {
		parts = append(parts, strings.TrimSpace(cur.String()))
	}
	return parts
}

func unquoteTOMLKey(k string) string {
	if len(k) >= 2 && ((k[0] == '"' && k[len(k)-1] == '"') || (k[0] == '\'' && k[len(k)-1] == '\'')) {
		return k[1 : len(k)-1]
	}
	return k
}

func parseTOMLString(val string) string {
	val = strings.TrimSpace(val)
	if val == "" {
		return ""
	}
	if val[0] == '"' {
		if len(val) < 2 || val[len(val)-1] != '"' {
			return ""
		}
		if uq, err := strconv.Unquote(val); err == nil {
			return uq
		}
		return ""
	}
	if val[0] == '\'' {
		if len(val) < 2 || val[len(val)-1] != '\'' {
			return ""
		}
		return val[1 : len(val)-1]
	}
	return val
}

func parseTOMLStringArray(val string) []string {
	val = strings.TrimSpace(val)
	if !strings.HasPrefix(val, "[") || !strings.HasSuffix(val, "]") {
		return nil
	}
	inner := strings.TrimSpace(val[1 : len(val)-1])
	if inner == "" {
		return nil
	}
	var out []string
	for _, tok := range splitTOMLTopLevel(inner, ',') {
		tok = strings.TrimSpace(tok)
		if tok != "" {
			if parsed := parseTOMLString(tok); parsed != "" || tok == `""` || tok == `''` {
				out = append(out, parsed)
			}
		}
	}
	return out
}

func parseTOMLInlineTable(val string) map[string]string {
	val = strings.TrimSpace(val)
	if !strings.HasPrefix(val, "{") || !strings.HasSuffix(val, "}") {
		return nil
	}
	inner := strings.TrimSpace(val[1 : len(val)-1])
	if inner == "" {
		return nil
	}
	out := map[string]string{}
	for _, pair := range splitTOMLTopLevel(inner, ',') {
		k, v, ok := strings.Cut(pair, "=")
		if !ok {
			continue
		}
		out[unquoteTOMLKey(strings.TrimSpace(k))] = parseTOMLString(v)
	}
	return out
}

func splitTOMLTopLevel(s string, sep byte) []string {
	var parts []string
	var cur strings.Builder
	var quote byte
	escaped := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			cur.WriteByte(ch)
			if quote == '"' && ch == '\\' && !escaped {
				escaped = true
				continue
			}
			if ch == quote && !escaped {
				quote = 0
			}
			escaped = false
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			cur.WriteByte(ch)
			continue
		}
		if ch == sep {
			parts = append(parts, cur.String())
			cur.Reset()
			continue
		}
		cur.WriteByte(ch)
	}
	if cur.Len() > 0 {
		parts = append(parts, cur.String())
	}
	return parts
}
