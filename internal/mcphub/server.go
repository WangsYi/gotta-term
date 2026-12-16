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

// Server is Gotta's authenticated local loopback HTTP MCP server (`127.0.0.1:0`).
type Server struct {
	store *Store

	mu      sync.RWMutex
	tools   map[string]registeredTool
	ln      net.Listener
	httpSrv *http.Server
	url     string
	token   string
	closed  bool
}

// NewServer constructs a Loopback MCP Server backed by store (optional).
func NewServer(store *Store) *Server {
	buf := make([]byte, 24)
	_, _ = rand.Read(buf)
	return &Server{
		store: store,
		tools: map[string]registeredTool{},
		token: hex.EncodeToString(buf),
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

	go func() { _ = srv.Serve(ln) }()
	return nil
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
	var out []map[string]any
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
	if s != nil && s.store != nil {
		for _, sc := range s.store.List() {
			if !sc.Enabled {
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
	servers := map[string]any{}
	if u := s.URL(); u != "" {
		servers["gotta-hub"] = map[string]any{
			"type": "http",
			"url":  u,
			"headers": map[string]string{
				"Authorization": "Bearer " + s.Token(),
			},
		}
	}
	if s != nil && s.store != nil {
		for _, sc := range s.store.List() {
			if !sc.Enabled {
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
	path := filepath.Join(dir, fmt.Sprintf("mcp-%d.json", time.Now().UnixNano()))
	b, err := json.MarshalIndent(map[string]any{"mcpServers": servers}, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		return "", err
	}
	return path, nil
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

	switch req.Method {
	case "initialize":
		writeRPCResult(w, req.ID, map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities": map[string]any{
				"tools": map[string]any{},
			},
			"serverInfo": map[string]any{
				"name":    "gotta-hub",
				"version": config.CurrentVersion(),
			},
		})
	case "notifications/initialized":
		w.WriteHeader(http.StatusAccepted)
	case "ping":
		writeRPCResult(w, req.ID, map[string]any{})
	case "tools/list":
		writeRPCResult(w, req.ID, map[string]any{"tools": s.Tools()})
	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
			writeRPCError(w, req.ID, -32602, "invalid tools/call params")
			return
		}
		s.mu.RLock()
		rt, ok := s.tools[p.Name]
		s.mu.RUnlock()
		if !ok {
			writeRPCError(w, req.ID, -32601, "unknown tool: "+p.Name)
			return
		}
		out, err := rt.fn(r.Context(), p.Arguments)
		if err != nil {
			writeRPCResult(w, req.ID, map[string]any{
				"isError": true,
				"content": []map[string]any{{"type": "text", "text": err.Error()}},
			})
			return
		}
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
