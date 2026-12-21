package mcphub

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoopbackServerAuthToolsCallAndConfigStore(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "mcp.json")
	st := NewStore(cfgPath)
	if err := st.AddOrUpdate(ServerConfig{
		Name:      "github",
		Transport: "stdio",
		Command:   "npx",
		Args:      []string{"-y", "@modelcontextprotocol/server-github"},
		Enabled:   true,
	}); err != nil {
		t.Fatalf("AddOrUpdate: %v", err)
	}
	st2 := NewStore(cfgPath)
	if got := st2.List(); len(got) != 1 || got[0].Name != "github" {
		t.Fatalf("reloaded store = %+v, want github", got)
	}

	srv := NewServer(st2)
	srv.RegisterTool(ToolDef{
		Name:        "echo_tool",
		Description: "echo test input",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"msg": map[string]any{"type": "string"},
			},
		},
	}, func(ctx context.Context, args map[string]any) (string, error) {
		v, _ := args["msg"].(string)
		return "echo:" + v, nil
	})
	if err := srv.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer srv.Close()

	// Unauthorized POST must fail with 401.
	respUnauth, err := http.Post(srv.URL(), "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if err != nil {
		t.Fatalf("unauth request: %v", err)
	}
	respUnauth.Body.Close()
	if respUnauth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth status = %d, want 401", respUnauth.StatusCode)
	}

	callRPC := func(payload any) map[string]any {
		b, _ := json.Marshal(payload)
		req, _ := http.NewRequest(http.MethodPost, srv.URL(), bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer "+srv.Token())
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("rpc call: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("rpc status = %d, want 200", resp.StatusCode)
		}
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode rpc: %v", err)
		}
		return out
	}

	// initialize + tools/list + tools/call
	initOut := callRPC(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize"})
	if initOut["result"] == nil {
		t.Fatalf("initialize missing result: %+v", initOut)
	}
	listOut := callRPC(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list"})
	resMap, _ := listOut["result"].(map[string]any)
	toolsSlice, _ := resMap["tools"].([]any)
	if len(toolsSlice) != 1 {
		t.Fatalf("tools/list count = %d, want 1", len(toolsSlice))
	}
	callOut := callRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "echo_tool",
			"arguments": map[string]any{"msg": "hello-gotta"},
		},
	})
	callRes, _ := callOut["result"].(map[string]any)
	content, _ := callRes["content"].([]any)
	first, _ := content[0].(map[string]any)
	if first["text"] != "echo:hello-gotta" {
		t.Fatalf("tools/call text = %v, want echo:hello-gotta", first["text"])
	}

	// ACP descriptor should carry gotta-hub HTTP + enabled external github server.
	acpList := srv.ACPMCPServers()
	if len(acpList) != 2 || acpList[0]["name"] != "gotta-hub" || acpList[1]["name"] != "github" {
		t.Fatalf("ACPMCPServers = %+v", acpList)
	}
	// Opting out of gotta-hub keeps only enabled external servers.
	noHubACP := srv.ACPMCPServersForWithHub("agy", "", false)
	if len(noHubACP) != 1 || noHubACP[0]["name"] != "github" {
		t.Fatalf("ACPMCPServersForWithHub(false) = %+v, want [github]", noHubACP)
	}

	// Claude MCP config file writes valid JSON and cleans up cleanly.
	claudePath, err := srv.WriteClaudeMCPConfig()
	if err != nil || claudePath == "" {
		t.Fatalf("WriteClaudeMCPConfig err=%v path=%q", err, claudePath)
	}
	if _, err := os.Stat(claudePath); err != nil {
		t.Fatalf("expected temp config %q to exist: %v", claudePath, err)
	}
	CleanupClaudeMCPConfig(claudePath)
	if _, err := os.Stat(claudePath); !os.IsNotExist(err) {
		t.Fatalf("expected temp config %q to be deleted", claudePath)
	}
	noHubCfg, err := srv.WriteClaudeMCPConfigForWithHub("claude", "", false)
	if err != nil || noHubCfg == "" {
		t.Fatalf("WriteClaudeMCPConfigForWithHub(false) with github err=%v path=%q", err, noHubCfg)
	}
	rawNoHub, err := os.ReadFile(noHubCfg)
	CleanupClaudeMCPConfig(noHubCfg)
	if err != nil {
		t.Fatalf("read noHubCfg: %v", err)
	}
	if strings.Contains(string(rawNoHub), "gotta-hub") || !strings.Contains(string(rawNoHub), "github") {
		t.Fatalf("noHubCfg unexpected contents: %s", rawNoHub)
	}
	// With no enabled external servers and includeHub=false, no temp config file is written.
	emptySrv := NewServer(NewStore(filepath.Join(t.TempDir(), "empty-mcp.json")))
	if emptyCfg, err := emptySrv.WriteClaudeMCPConfigForWithHub("claude", "", false); err != nil || emptyCfg != "" {
		t.Fatalf("WriteClaudeMCPConfigForWithHub(false) empty = %q err=%v, want \"\", nil", emptyCfg, err)
	}

	// Ring buffers captured the tools/call and lifecycle logs.
	if calls := srv.LiveCalls(); len(calls) == 0 || calls[0].Tool != "echo_tool" || !calls[0].OK {
		t.Fatalf("LiveCalls = %+v, want echo_tool OK", calls)
	}
	if logs := srv.Logs(); len(logs) == 0 {
		t.Fatalf("expected hub Logs to be populated")
	}

	// ProbeServer over HTTP against our own loopback server.
	res := srv.Probe(context.Background(), MCPServer{
		Name:      "gotta-hub",
		Transport: "http",
		URL:       srv.URL(),
		Headers:   map[string]string{"Authorization": "Bearer " + srv.Token()},
	})
	if !res.OK || len(res.Tools) != 1 || res.Tools[0].Name != "echo_tool" {
		t.Fatalf("ProbeServer = %+v, want OK with echo_tool", res)
	}
}

func TestPresetsDiscoverExternalAndStaleCleanup(t *testing.T) {
	// Presets catalog has all 8 curated servers.
	presets := Presets()
	if len(presets) != 8 {
		t.Fatalf("Presets() len = %d, want 8", len(presets))
	}
	cfg := presets[0].ToServerConfig()
	if cfg.PresetID != presets[0].ID || !cfg.Enabled {
		t.Fatalf("ToServerConfig = %+v", cfg)
	}

	// Extended fields persist and filter properly.
	st := NewStore(filepath.Join(t.TempDir(), "mcp.json"))
	srv := MCPServer{
		Name:             "ctx",
		Transport:        "http",
		URL:              "https://example.com/mcp",
		AuthType:         "oauth",
		OAuthStatus:      "connected",
		DisabledAgents:   []string{"codex"},
		DisabledProjects: []string{`/repo/skip`},
		PresetID:         "context7",
		Enabled:          true,
	}
	if err := st.AddOrUpdate(srv); err != nil {
		t.Fatalf("AddOrUpdate: %v", err)
	}
	if srv.EnabledForAgent("codex") || !srv.EnabledForAgent("claude") {
		t.Fatalf("EnabledForAgent mismatch")
	}
	if srv.EnabledForProject(`/repo/skip`) || !srv.EnabledForProject(`/repo/keep`) {
		t.Fatalf("EnabledForProject mismatch")
	}

	// DiscoverExternalFrom covers Codex TOML, Gemini JSON, OpenCode JSON, Pi JSON.
	home := t.TempDir()
	mustWrite := func(rel, data string) {
		p := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite(filepath.Join(".codex", "config.toml"), `
[mcp_servers.codex_fs]
command = "npx"
args = ["-y", "@modelcontextprotocol/server-filesystem", "."]
env = { MODE = "ro" }

[mcp_servers.codex_http]
url = "https://codex.local/mcp"
bearer_token_env_var = "CODEX_TOKEN"
`)
	mustWrite(filepath.Join(".gemini", "settings.json"), `{"mcpServers":{"gem_srv":{"command":"uvx","args":["mcp-server-fetch"]}}}`)
	mustWrite(filepath.Join(".config", "opencode", "opencode.json"), `{"mcp":{"oc_local":{"type":"local","command":["npx","-y","@upstash/context7-mcp"],"environment":{"FOO":"bar"}},"oc_remote":{"type":"remote","url":"https://oc.local/mcp"}}}`)
	mustWrite(filepath.Join(".pi", "agent", "mcp.json"), `{"mcpServers":{"pi_mem":{"command":"npx","args":["-y","@modelcontextprotocol/server-memory"]}}}`)

	found := DiscoverExternalFrom(home, "")
	byName := map[string]ServerConfig{}
	for _, sc := range found {
		byName[sc.Name] = sc
	}
	for _, want := range []struct {
		name   string
		source string
		tr     string
	}{
		{"codex_fs", "codex", "stdio"},
		{"codex_http", "codex", "http"},
		{"gem_srv", "gemini", "stdio"},
		{"oc_local", "opencode", "stdio"},
		{"oc_remote", "opencode", "http"},
		{"pi_mem", "pi", "stdio"},
	} {
		sc, ok := byName[want.name]
		if !ok || sc.Source != want.source || sc.Transport != want.tr {
			t.Fatalf("discovered %q = ok:%v %+v (all=%+v)", want.name, ok, sc, found)
		}
	}
	if byName["codex_fs"].Env["MODE"] != "ro" || byName["codex_http"].AuthType != "bearer" {
		t.Fatalf("codex details mismatch: fs=%+v http=%+v", byName["codex_fs"], byName["codex_http"])
	}
	if byName["oc_local"].Env["FOO"] != "bar" {
		t.Fatalf("opencode env mismatch: %+v", byName["oc_local"])
	}

	// Stale temp config cleanup removes only files older than maxAge.
	tmpDir := t.TempDir()
	oldFile := filepath.Join(tmpDir, "mcp-100.json")
	newFile := filepath.Join(tmpDir, "mcp-200.json")
	_ = os.WriteFile(oldFile, []byte("{}"), 0o600)
	_ = os.WriteFile(newFile, []byte("{}"), 0o600)
	oldTime := time.Now().Add(-48 * time.Hour)
	_ = os.Chtimes(oldFile, oldTime, oldTime)
	if n := cleanupStaleTempConfigsIn(tmpDir, 24*time.Hour); n != 1 {
		t.Fatalf("cleanupStaleTempConfigsIn removed %d, want 1", n)
	}
	if _, err := os.Stat(oldFile); !os.IsNotExist(err) {
		t.Fatalf("expected old temp config removed")
	}
	if _, err := os.Stat(newFile); err != nil {
		t.Fatalf("expected fresh temp config retained: %v", err)
	}
}

func TestPerSessionMCPIsolationAndExtraConfig(t *testing.T) {
	srv := NewServer(NewStore(filepath.Join(t.TempDir(), "mcp.json")))
	if err := srv.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer srv.Close()

	srv.RegisterSessionTool("sess-a", ToolDef{Name: "tool_a", Description: "only A"}, func(ctx context.Context, args map[string]any) (string, error) {
		return "from-a", nil
	})
	srv.RegisterSessionTool("sess-b", ToolDef{Name: "tool_b", Description: "only B"}, func(ctx context.Context, args map[string]any) (string, error) {
		return "from-b", nil
	})

	call := func(key string, payload map[string]any) (int, map[string]any) {
		t.Helper()
		b, _ := json.Marshal(payload)
		req, _ := http.NewRequest(http.MethodPost, srv.SessionURL(key), bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer "+srv.Token())
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST session %s: %v", key, err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	st, listA := call("sess-a", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
	if st != http.StatusOK {
		t.Fatalf("sess-a tools/list status = %d", st)
	}
	resA := listA["result"].(map[string]any)
	toolsA := resA["tools"].([]any)
	if len(toolsA) != 1 || toolsA[0].(map[string]any)["name"] != "tool_a" {
		t.Fatalf("sess-a tools = %+v, want [tool_a]", toolsA)
	}

	// Cross-session call must fail with unknown tool.
	_, callErr := call("sess-a", map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{"name": "tool_b"},
	})
	if callErr["error"] == nil {
		t.Fatalf("expected error calling tool_b on sess-a: %+v", callErr)
	}

	// Valid call succeeds.
	_, callOK := call("sess-b", map[string]any{
		"jsonrpc": "2.0", "id": 3, "method": "tools/call",
		"params": map[string]any{"name": "tool_b"},
	})
	if callOK["result"] == nil {
		t.Fatalf("expected result calling tool_b on sess-b: %+v", callOK)
	}

	// Extra Claude config merges gotta-ui without gotta-hub when includeHub=false.
	extraEntry, ok := srv.SessionClaudeMCPConfig("sess-a")
	if !ok {
		t.Fatalf("SessionClaudeMCPConfig returned false")
	}
	cfgPath, err := srv.WriteClaudeMCPConfigWithExtra("claude", "", false, map[string]any{"gotta-ui": extraEntry})
	if err != nil || cfgPath == "" {
		t.Fatalf("WriteClaudeMCPConfigWithExtra err=%v path=%q", err, cfgPath)
	}
	raw, _ := os.ReadFile(cfgPath)
	CleanupClaudeMCPConfig(cfgPath)
	if strings.Contains(string(raw), "gotta-hub") || !strings.Contains(string(raw), "gotta-ui") {
		t.Fatalf("unexpected claude extra config: %s", raw)
	}

	// Unregistering returns 404.
	srv.UnregisterSession("sess-a")
	stGone, _ := call("sess-a", map[string]any{"jsonrpc": "2.0", "id": 4, "method": "tools/list"})
	if stGone != http.StatusNotFound {
		t.Fatalf("expected 404 after UnregisterSession, got %d", stGone)
	}
}
