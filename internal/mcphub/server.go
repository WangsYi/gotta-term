package mcphub

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gotta/internal/config"
)

// ToolDef describes one MCP tool exposed by Gotta's Loopback MCP server.
type ToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

// ToolHandler executes a registered Loopback MCP tool and returns plain text output.
type ToolHandler func(ctx context.Context, args map[string]any) (string, error)

type registeredTool struct {
	def ToolDef
	fn  ToolHandler
}

const (
	maxCallRecords = 200
	maxLogEntries  = 200
	staleTempAge   = 24 * time.Hour
)

// CallRecord captures one loopback MCP `tools/call` invocation for live inspection.
type CallRecord struct {
	ID         string    `json:"id"`
	Tool       string    `json:"tool"`
	Args       string    `json:"args,omitempty"`
	OK         bool      `json:"ok"`
	Error      string    `json:"error,omitempty"`
	DurationMs int64     `json:"duration_ms"`
	Timestamp  time.Time `json:"timestamp"`
}

// LogEntry records a hub lifecycle, tool call, or probe event.
type LogEntry struct {
	Timestamp time.Time `json:"timestamp"`
	Level     string    `json:"level"` // "info" | "warn" | "error"
	Source    string    `json:"source"`
	Message   string    `json:"message"`
}

// Server is Gotta's authenticated local loopback HTTP MCP server (`127.0.0.1:0`).
type Server struct {
	store *Store

	mu           sync.RWMutex
	tools        map[string]registeredTool
	sessionTools map[string]map[string]registeredTool
	ln           net.Listener
	httpSrv *http.Server
	url     string
	token   string
	closed  bool

	obsMu   sync.RWMutex
	calls   []CallRecord
	logs    []LogEntry
	callSeq atomic.Uint64
}

// NewServer constructs a Loopback MCP Server backed by store (optional).
func NewServer(store *Store) *Server {
	buf := make([]byte, 24)
	_, _ = rand.Read(buf)
	return &Server{
		store:        store,
		tools:        map[string]registeredTool{},
		sessionTools: map[string]map[string]registeredTool{},
		token:        hex.EncodeToString(buf),
	}
}

// RegisterTool registers or replaces a named host tool served over `/mcp`.
func (s *Server) RegisterTool(def ToolDef, fn ToolHandler) {
	if s == nil || def.Name == "" || fn == nil {
		return
	}
	if def.InputSchema == nil {
		def.InputSchema = map[string]any{"type": "object", "properties": map[string]any{}}
	}
	s.mu.Lock()
	s.tools[def.Name] = registeredTool{def: def, fn: fn}
	s.mu.Unlock()
}

// RegisterSessionTool registers a tool isolated to one session route
// (`/mcp/session/<sessionKey>`).
func (s *Server) RegisterSessionTool(sessionKey string, def ToolDef, fn ToolHandler) {
	sessionKey = strings.TrimSpace(sessionKey)
	if s == nil || sessionKey == "" || def.Name == "" || fn == nil {
		return
	}
	if def.InputSchema == nil {
		def.InputSchema = map[string]any{"type": "object", "properties": map[string]any{}}
	}
	s.mu.Lock()
	if s.sessionTools == nil {
		s.sessionTools = map[string]map[string]registeredTool{}
	}
	if s.sessionTools[sessionKey] == nil {
		s.sessionTools[sessionKey] = map[string]registeredTool{}
	}
	s.sessionTools[sessionKey][def.Name] = registeredTool{def: def, fn: fn}
	s.mu.Unlock()
}

// UnregisterSession removes all tools registered for sessionKey.
func (s *Server) UnregisterSession(sessionKey string) {
	if s == nil || sessionKey == "" {
		return
	}
	s.mu.Lock()
	delete(s.sessionTools, sessionKey)
	s.mu.Unlock()
}

// SessionURL returns the loopback `/mcp/session/<sessionKey>` URL, or "" if not started.
func (s *Server) SessionURL(sessionKey string) string {
	u := s.URL()
	sessionKey = strings.TrimSpace(sessionKey)
	if u == "" || sessionKey == "" {
		return ""
	}
	return strings.TrimSuffix(u, "/mcp") + "/mcp/session/" + sessionKey
}

// SessionTools returns all tools registered for sessionKey sorted by name.
func (s *Server) SessionTools(sessionKey string) []ToolDef {
	if s == nil || sessionKey == "" {
		return nil
	}
	s.mu.RLock()
	tbl := s.sessionTools[sessionKey]
	out := make([]ToolDef, 0, len(tbl))
	for _, rt := range tbl {
		out = append(out, rt.def)
	}
	s.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// SessionMCPDescriptor returns an ACP HTTP `mcpServers` descriptor targeting
// sessionKey with the server's Bearer Authorization header.
func (s *Server) SessionMCPDescriptor(name, sessionKey string) (map[string]any, bool) {
	u := s.SessionURL(sessionKey)
	if u == "" {
		return nil, false
	}
	if strings.TrimSpace(name) == "" {
		name = "gotta-ui"
	}
	return map[string]any{
		"name": name,
		"type": "http",
		"url":  u,
		"headers": []map[string]string{
			{"name": "Authorization", "value": "Bearer " + s.Token()},
		},
	}, true
}

// SessionClaudeMCPConfig returns a Claude `--mcp-config` server map entry for sessionKey.
func (s *Server) SessionClaudeMCPConfig(sessionKey string) (map[string]any, bool) {
	u := s.SessionURL(sessionKey)
	if u == "" {
		return nil, false
	}
	return map[string]any{
		"type": "http",
		"url":  u,
		"headers": map[string]string{
			"Authorization": "Bearer " + s.Token(),
		},
	}, true
}

// Tools returns all registered built-in Loopback tools sorted by name.
func (s *Server) Tools() []ToolDef {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	out := make([]ToolDef, 0, len(s.tools))
	for _, rt := range s.tools {
		out = append(out, rt.def)
	}
	s.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Start binds 127.0.0.1:0 and begins serving MCP JSON-RPC 2.0 over POST /mcp.
func (s *Server) Start() error {
	s.mu.Lock()
	if s.ln != nil {
		s.mu.Unlock()
		return nil
	}
	if s.closed {
		s.mu.Unlock()
		return fmt.Errorf("mcphub: server closed")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		s.mu.Unlock()
		return err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", s.handleMCP)
	mux.HandleFunc("/mcp/session/", s.handleSessionMCP)
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	s.ln = ln
	s.httpSrv = srv
	s.url = "http://" + ln.Addr().String() + "/mcp"
	s.mu.Unlock()

	if n := CleanupStaleTempConfigs(); n > 0 {
		s.addLog("info", "hub", fmt.Sprintf("cleaned up %d stale temp MCP config(s)", n))
	}
	s.addLog("info", "hub", "loopback MCP server listening on "+s.url)

	go func() { _ = srv.Serve(ln) }()
	return nil
}

// LiveCalls returns a chronological snapshot of recent loopback tool calls.
func (s *Server) LiveCalls() []CallRecord {
	if s == nil {
		return nil
	}
	s.obsMu.RLock()
	defer s.obsMu.RUnlock()
	out := make([]CallRecord, len(s.calls))
	copy(out, s.calls)
	return out
}

// Logs returns a chronological snapshot of recent hub and probe log entries.
func (s *Server) Logs() []LogEntry {
	if s == nil {
		return nil
	}
	s.obsMu.RLock()
	defer s.obsMu.RUnlock()
	out := make([]LogEntry, len(s.logs))
	copy(out, s.logs)
	return out
}

// Probe runs ProbeServer for srv and appends the outcome to the hub's log ring buffer.
func (s *Server) Probe(ctx context.Context, srv MCPServer) ProbeResult {
	res := ProbeServer(ctx, srv)
	if s != nil {
		if res.OK {
			s.addLog("info", "probe", fmt.Sprintf("%s OK (%d tool(s), %dms)", srv.Name, len(res.Tools), res.LatencyMs))
		} else {
			s.addLog("error", "probe", fmt.Sprintf("%s failed (%dms): %s", srv.Name, res.LatencyMs, res.Err))
		}
	}
	return res
}

func (s *Server) addCall(rec CallRecord) {
	if s == nil {
		return
	}
	s.obsMu.Lock()
	s.calls = append(s.calls, rec)
	if len(s.calls) > maxCallRecords {
		drop := len(s.calls) - maxCallRecords
		s.calls = append([]CallRecord(nil), s.calls[drop:]...)
	}
	s.obsMu.Unlock()
}

func (s *Server) addLog(level, source, msg string) {
	if s == nil {
		return
	}
	s.obsMu.Lock()
	s.logs = append(s.logs, LogEntry{
		Timestamp: time.Now(),
		Level:     level,
		Source:    source,
		Message:   msg,
	})
	if len(s.logs) > maxLogEntries {
		drop := len(s.logs) - maxLogEntries
		s.logs = append([]LogEntry(nil), s.logs[drop:]...)
	}
	s.obsMu.Unlock()
}

// Close shuts down the Loopback HTTP listener.
func (s *Server) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	s.closed = true
	srv := s.httpSrv
	ln := s.ln
	s.httpSrv = nil
	s.ln = nil
	s.mu.Unlock()
	s.addLog("info", "hub", "loopback MCP server closed")
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		return srv.Shutdown(ctx)
	}
	if ln != nil {
		return ln.Close()
	}
	return nil
}

// URL returns the active loopback `/mcp` URL, or "" if not started.
func (s *Server) URL() string {
	if s == nil {
		return ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.url
}

// Token returns the per-session Bearer secret protecting `/mcp`.
func (s *Server) Token() string {
	if s == nil {
		return ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.token
}

// EnvVars returns `KEY=VALUE` pairs exposing Gotta's Loopback MCP endpoint to child agents.
func (s *Server) EnvVars() []string {
	u := s.URL()
	if u == "" {
		return nil
	}
	return []string{
		"GOTTA_MCP_URL=" + u,
		"GOTTA_MCP_TOKEN=" + s.Token(),
	}
}

// ACPMCPServers returns the `mcpServers` array payload expected by ACP `session/new`.
func (s *Server) ACPMCPServers() []map[string]any {
	return s.ACPMCPServersFor("", "")
}

// ACPMCPServersFor returns the `mcpServers` array payload expected by ACP
// `session/new`, filtering external servers by agentID and project cwd when
// non-empty and including Gotta's loopback `gotta-hub` server.
func (s *Server) ACPMCPServersFor(agentID, cwd string) []map[string]any {
	return s.ACPMCPServersForWithHub(agentID, cwd, true)
}

// ACPMCPServersForWithHub returns the `mcpServers` array payload expected by
// ACP `session/new`, filtering external servers by agentID and project cwd when
// non-empty, and including `gotta-hub` only when includeHub is true.
func (s *Server) ACPMCPServersForWithHub(agentID, cwd string, includeHub bool) []map[string]any {
	var out []map[string]any
	if includeHub {
		if u := s.URL(); u != "" {
			out = append(out, map[string]any{
				"name": "gotta-hub",
				"type": "http",
				"url":  u,
				"headers": []map[string]string{
					{"name": "Authorization", "value": "Bearer " + s.Token()},
				},
			})
		}
	}
	if s != nil && s.store != nil {
		for _, sc := range s.store.List() {
			if !sc.Enabled {
				continue
			}
			if agentID != "" && !sc.EnabledForAgent(agentID) {
				continue
			}
			if cwd != "" && !sc.EnabledForProject(cwd) {
				continue
			}
			if sc.Transport == "http" && sc.URL != "" {
				var hdrs []map[string]string
				for k, v := range sc.Headers {
					hdrs = append(hdrs, map[string]string{"name": k, "value": v})
				}
				entry := map[string]any{
					"name": sc.Name,
					"type": "http",
					"url":  sc.URL,
				}
				if len(hdrs) > 0 {
					entry["headers"] = hdrs
				}
				out = append(out, entry)
			} else if sc.Command != "" {
				var envArr []map[string]string
				for k, v := range sc.Env {
					envArr = append(envArr, map[string]string{"name": k, "value": v})
				}
				entry := map[string]any{
					"name":    sc.Name,
					"command": sc.Command,
					"args":    sc.Args,
				}
				if len(envArr) > 0 {
					entry["env"] = envArr
				}
				out = append(out, entry)
			}
		}
	}
	if out == nil {
		return []map[string]any{}
	}
	return out
}

// WriteClaudeMCPConfig writes a temporary JSON file compatible with
// `claude --mcp-config <path>` including Gotta's Loopback MCP server and
// all enabled external servers.
func (s *Server) WriteClaudeMCPConfig() (string, error) {
	return s.WriteClaudeMCPConfigFor("", "")
}

// WriteClaudeMCPConfigFor writes a temporary JSON file compatible with
// `claude --mcp-config <path>` filtering external servers by agentID and
// project cwd when non-empty and including Gotta's loopback `gotta-hub` server.
func (s *Server) WriteClaudeMCPConfigFor(agentID, cwd string) (string, error) {
	return s.WriteClaudeMCPConfigForWithHub(agentID, cwd, true)
}

// WriteClaudeMCPConfigForWithHub writes a temporary JSON file compatible with
// `claude --mcp-config <path>` filtering external servers by agentID and
// project cwd when non-empty, and including `gotta-hub` only when includeHub is true.
func (s *Server) WriteClaudeMCPConfigForWithHub(agentID, cwd string, includeHub bool) (string, error) {
	return s.WriteClaudeMCPConfigWithExtra(agentID, cwd, includeHub, nil)
}

// WriteClaudeMCPConfigWithExtra writes a temporary JSON file compatible with
// `claude --mcp-config <path>`, optionally merging extra named servers (such as
// the per-session `gotta-ui` bridge).
func (s *Server) WriteClaudeMCPConfigWithExtra(agentID, cwd string, includeHub bool, extra map[string]any) (string, error) {
	servers := map[string]any{}
	if includeHub {
		if u := s.URL(); u != "" {
			servers["gotta-hub"] = map[string]any{
				"type": "http",
				"url":  u,
				"headers": map[string]string{
					"Authorization": "Bearer " + s.Token(),
				},
			}
		}
	}
	for name, entry := range extra {
		if strings.TrimSpace(name) != "" && entry != nil {
			servers[name] = entry
		}
	}
	if s != nil && s.store != nil {
		for _, sc := range s.store.List() {
			if !sc.Enabled {
				continue
			}
			if agentID != "" && !sc.EnabledForAgent(agentID) {
				continue
			}
			if cwd != "" && !sc.EnabledForProject(cwd) {
				continue
			}
			if sc.Transport == "http" && sc.URL != "" {
				entry := map[string]any{"type": "http", "url": sc.URL}
				if len(sc.Headers) > 0 {
					entry["headers"] = sc.Headers
				}
				servers[sc.Name] = entry
			} else if sc.Command != "" {
				entry := map[string]any{"command": sc.Command, "args": sc.Args}
				if len(sc.Env) > 0 {
					entry["env"] = sc.Env
				}
				servers[sc.Name] = entry
			}
		}
	}
	if len(servers) == 0 {
		return "", nil
	}
	dir := filepath.Join(os.TempDir(), "gotta-mcp")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	b, err := json.MarshalIndent(map[string]any{"mcpServers": servers}, "", "  ")
	if err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, "mcp-*.json")
	if err != nil {
		return "", err
	}
	path := f.Name()
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return "", err
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}

// CleanupClaudeMCPConfig safely removes a temporary MCP config file created by
// WriteClaudeMCPConfig. Missing or empty paths are ignored.
func CleanupClaudeMCPConfig(path string) {
	path = strings.TrimSpace(path)
	if path == "" {
		return
	}
	_ = os.Remove(path)
}

// CleanupStaleTempConfigs removes `mcp-*.json` files older than 24 hours from
// `%TEMP%/gotta-mcp` and returns the number of files removed.
func CleanupStaleTempConfigs() int {
	return cleanupStaleTempConfigsIn(filepath.Join(os.TempDir(), "gotta-mcp"), staleTempAge)
}

func cleanupStaleTempConfigsIn(dir string, maxAge time.Duration) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	cutoff := time.Now().Add(-maxAge)
	removed := 0
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		if !strings.HasPrefix(name, "mcp-") || !strings.HasSuffix(name, ".json") {
			continue
		}
		info, err := ent.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			if os.Remove(filepath.Join(dir, name)) == nil {
				removed++
			}
		}
	}
	return removed
}

func (s *Server) authorized(r *http.Request) bool {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(auth, "Bearer ") {
		return false
	}
	tok := strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
	want := s.Token()
	return len(tok) == len(want) && subtle.ConstantTimeCompare([]byte(tok), []byte(want)) == 1
}

type rpcReq struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

func (s *Server) handleMCP(w http.ResponseWriter, r *http.Request) {
	s.serveMCP(w, r, "")
}

func (s *Server) handleSessionMCP(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(strings.TrimPrefix(r.URL.Path, "/mcp/session/"))
	if key == "" || strings.Contains(key, "/") {
		http.NotFound(w, r)
		return
	}
	s.mu.RLock()
	_, exists := s.sessionTools[key]
	s.mu.RUnlock()
	if !exists {
		http.NotFound(w, r)
		return
	}
	s.serveMCP(w, r, key)
}

func (s *Server) serveMCP(w http.ResponseWriter, r *http.Request, sessionKey string) {
	if !s.authorized(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req rpcReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeRPCError(w, req.ID, -32700, "invalid json")
		return
	}

	serverName := "gotta-hub"
	if sessionKey != "" {
		serverName = "gotta-ui"
	}

	switch req.Method {
	case "initialize":
		writeRPCResult(w, req.ID, map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities": map[string]any{
				"tools": map[string]any{},
			},
			"serverInfo": map[string]any{
				"name":    serverName,
				"version": config.CurrentVersion(),
			},
		})
	case "notifications/initialized":
		w.WriteHeader(http.StatusAccepted)
	case "ping":
		writeRPCResult(w, req.ID, map[string]any{})
	case "tools/list":
		if sessionKey != "" {
			writeRPCResult(w, req.ID, map[string]any{"tools": s.SessionTools(sessionKey)})
		} else {
			writeRPCResult(w, req.ID, map[string]any{"tools": s.Tools()})
		}
	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
			s.addCall(CallRecord{
				ID:        fmt.Sprintf("call-%d", s.callSeq.Add(1)),
				Tool:      p.Name,
				OK:        false,
				Error:     "invalid tools/call params",
				Timestamp: time.Now(),
			})
			s.addLog("warn", "call", "invalid tools/call params")
			writeRPCError(w, req.ID, -32602, "invalid tools/call params")
			return
		}
		argsStr := ""
		if len(p.Arguments) > 0 {
			if ab, merr := json.Marshal(p.Arguments); merr == nil {
				argsStr = string(ab)
				if len(argsStr) > 512 {
					argsStr = argsStr[:509] + "..."
				}
			}
		}
		start := time.Now()
		s.mu.RLock()
		var rt registeredTool
		var ok bool
		if sessionKey != "" {
			if tbl := s.sessionTools[sessionKey]; tbl != nil {
				rt, ok = tbl[p.Name]
			}
		} else {
			rt, ok = s.tools[p.Name]
		}
		s.mu.RUnlock()
		if !ok {
			errMsg := "unknown tool: " + p.Name
			s.addCall(CallRecord{
				ID:         fmt.Sprintf("call-%d", s.callSeq.Add(1)),
				Tool:       p.Name,
				Args:       argsStr,
				OK:         false,
				Error:      errMsg,
				DurationMs: time.Since(start).Milliseconds(),
				Timestamp:  start,
			})
			s.addLog("warn", "call", errMsg)
			writeRPCError(w, req.ID, -32601, errMsg)
			return
		}
		out, err := rt.fn(r.Context(), p.Arguments)
		dur := time.Since(start).Milliseconds()
		if err != nil {
			s.addCall(CallRecord{
				ID:         fmt.Sprintf("call-%d", s.callSeq.Add(1)),
				Tool:       p.Name,
				Args:       argsStr,
				OK:         false,
				Error:      err.Error(),
				DurationMs: dur,
				Timestamp:  start,
			})
			s.addLog("error", "call", fmt.Sprintf("%s failed (%dms): %s", p.Name, dur, err.Error()))
			writeRPCResult(w, req.ID, map[string]any{
				"isError": true,
				"content": []map[string]any{{"type": "text", "text": err.Error()}},
			})
			return
		}
		s.addCall(CallRecord{
			ID:         fmt.Sprintf("call-%d", s.callSeq.Add(1)),
			Tool:       p.Name,
			Args:       argsStr,
			OK:         true,
			DurationMs: dur,
			Timestamp:  start,
		})
		s.addLog("info", "call", fmt.Sprintf("%s OK (%dms)", p.Name, dur))
		writeRPCResult(w, req.ID, map[string]any{
			"content": []map[string]any{{"type": "text", "text": out}},
		})
	default:
		if len(req.ID) == 0 || string(req.ID) == "null" {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		writeRPCError(w, req.ID, -32601, "method not found: "+req.Method)
	}
}

func writeRPCResult(w http.ResponseWriter, id json.RawMessage, res any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"result":  res,
	})
}

func writeRPCError(w http.ResponseWriter, id json.RawMessage, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error":   map[string]any{"code": code, "message": msg},
	})
}
