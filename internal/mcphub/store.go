// Package mcphub provides Gotta's built-in Loopback MCP (Model Context Protocol)
// server and unified external MCP server configuration store, allowing every
// coding agent (ACP, Claude Code, Codex, Pi, agy, Gemini, etc.) to share
// Gotta's host-side tools and user MCP integrations.
package mcphub

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"gotta/internal/config"
)

// ServerConfig describes one external MCP server configured or imported by the user.
type ServerConfig struct {
	Name      string            `json:"name"`
	Transport string            `json:"transport"` // "stdio" | "http"
	Command   string            `json:"command,omitempty"`
	Args      []string          `json:"args,omitempty"`
	URL       string            `json:"url,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
	Enabled   bool              `json:"enabled"`
	Source    string            `json:"source,omitempty"` // "gotta" | "claude" | "cursor"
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
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(ConfigFile{Servers: s.servers}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(s.path, b, 0o600)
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

// DiscoverExternal scans standard Claude Code, Cursor, and Claude Desktop MCP
// configs on disk and returns non-empty discovered servers (without mutating Store).
func DiscoverExternal() []ServerConfig {
	home, _ := os.UserHomeDir()
	appData, _ := os.UserConfigDir()
	type candidate struct {
		path   string
		source string
	}
	var paths []candidate
	if home != "" {
		paths = append(paths,
			candidate{filepath.Join(home, ".claude.json"), "claude"},
			candidate{filepath.Join(home, ".cursor", "mcp.json"), "cursor"},
		)
	}
	if appData != "" {
		paths = append(paths, candidate{filepath.Join(appData, "Claude", "claude_desktop_config.json"), "claude"})
	}

	seen := map[string]bool{}
	var out []ServerConfig
	for _, c := range paths {
		b, err := os.ReadFile(c.path)
		if err != nil {
			continue
		}
		var doc struct {
			MCPServers map[string]struct {
				Command string            `json:"command"`
				Args    []string          `json:"args"`
				URL     string            `json:"url"`
				Env     map[string]string `json:"env"`
				Headers map[string]string `json:"headers"`
				Type    string            `json:"type"`
			} `json:"mcpServers"`
		}
		if json.Unmarshal(b, &doc) != nil || len(doc.MCPServers) == 0 {
			continue
		}
		names := make([]string, 0, len(doc.MCPServers))
		for k := range doc.MCPServers {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, k := range names {
			v := doc.MCPServers[k]
			key := strings.ToLower(k)
			if seen[key] {
				continue
			}
			if v.Command == "" && v.URL == "" {
				continue
			}
			seen[key] = true
			tr := "stdio"
			if v.URL != "" || strings.EqualFold(v.Type, "http") || strings.EqualFold(v.Type, "sse") {
				tr = "http"
			}
			out = append(out, ServerConfig{
				Name:      k,
				Transport: tr,
				Command:   v.Command,
				Args:      v.Args,
				URL:       v.URL,
				Env:       v.Env,
				Headers:   v.Headers,
				Enabled:   true,
				Source:    c.source,
			})
		}
	}
	return out
}
