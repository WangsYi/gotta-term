package mcphub

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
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

	// Claude MCP config file writes valid JSON.
	claudePath, err := srv.WriteClaudeMCPConfig()
	if err != nil || claudePath == "" {
		t.Fatalf("WriteClaudeMCPConfig err=%v path=%q", err, claudePath)
	}
}
