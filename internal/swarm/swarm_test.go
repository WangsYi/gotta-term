package swarm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gotta/internal/agentproto"
	"gotta/internal/mcphub"
)

func TestSwarmSpawnMentionForwardAndMCPTools(t *testing.T) {
	hub := mcphub.NewServer(nil)
	if err := hub.Start(); err != nil {
		t.Fatalf("hub.Start: %v", err)
	}
	defer hub.Close()

	mgr := NewManager(hub)
	mgr.RegisterMCPTools(hub)

	// Verify swarm_create via Loopback MCP HTTP call.
	callTool := func(name string, args map[string]any) string {
		b, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "tools/call",
			"params":  map[string]any{"name": name, "arguments": args},
		})
		req, _ := http.NewRequest(http.MethodPost, hub.URL(), bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer "+hub.Token())
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("MCP tool %s HTTP error: %v", name, err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		res, _ := out["result"].(map[string]any)
		content, _ := res["content"].([]any)
		first, _ := content[0].(map[string]any)
		txt, _ := first["text"].(string)
		return txt
	}

	createdJSON := callTool("swarm_create", map[string]any{
		"goal":          "Build & Verify Loopback MCP",
		"repo_dir":      t.TempDir(),
		"use_worktrees": false,
	})
	var created SwarmSnapshot
	if err := json.Unmarshal([]byte(createdJSON), &created); err != nil || created.ID == "" {
		t.Fatalf("swarm_create returned %q err=%v", createdJSON, err)
	}

	// Spawn a deterministic mock ACP worker over PipePair.
	pp := agentproto.NewPipePair()
	sawPrompts := make(chan string, 4)
	sawMCPCount := make(chan int, 1)
	go func() {
		sc := bufio.NewScanner(pp.ServerReader)
		enc := json.NewEncoder(pp.ServerWriter)
		for sc.Scan() {
			var req struct {
				ID     int64           `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			if json.Unmarshal(sc.Bytes(), &req) != nil {
				continue
			}
			switch req.Method {
			case "initialize":
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]any{"protocolVersion": 1},
				})
			case "session/new":
				var p struct {
					MCPServers []any `json:"mcpServers"`
				}
				_ = json.Unmarshal(req.Params, &p)
				sawMCPCount <- len(p.MCPServers)
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]any{"sessionId": "sw-acp-1"},
				})
			case "session/prompt":
				var p struct {
					Prompt []struct {
						Text string `json:"text"`
					} `json:"prompt"`
				}
				_ = json.Unmarshal(req.Params, &p)
				if len(p.Prompt) > 0 {
					sawPrompts <- p.Prompt[0].Text
				}
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": "sw-acp-1",
						"update": map[string]any{
							"sessionUpdate": "agent_message_chunk",
							"content":       map[string]any{"type": "text", "text": "Worker slice done"},
						},
					},
				})
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]any{"stopReason": "end_turn"},
				})
			}
		}
	}()

	ms, err := mgr.SpawnMemberWithTransport(context.Background(), created.ID, SpawnReq{
		Name:    "backend",
		Role:    "API Developer",
		AgentID: "agy",
		Brief:   "Implement /mcp endpoint",
	}, pp.Client)
	if err != nil {
		t.Fatalf("SpawnMemberWithTransport: %v", err)
	}
	if ms.Name != "backend" {
		t.Fatalf("member name = %q, want backend", ms.Name)
	}

	select {
	case nMCP := <-sawMCPCount:
		if nMCP == 0 {
			t.Fatalf("expected ACP session/new to receive Gotta Loopback MCP server entry")
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for session/new mcpServers")
	}

	select {
	case p := <-sawPrompts:
		if !strings.Contains(p, "Implement /mcp endpoint") {
			t.Fatalf("initial brief prompt = %q", p)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for initial brief prompt")
	}

	// Posting with @backend on the board via MCP swarm_post forwards to backend's session.
	if res := callTool("swarm_post", map[string]any{
		"swarm_id": created.ID,
		"from":     "architect",
		"body":     "@backend please double check 401 header handling",
	}); res != "ok" {
		t.Fatalf("swarm_post = %q, want ok", res)
	}

	select {
	case p2 := <-sawPrompts:
		if !strings.Contains(p2, "401 header handling") {
			t.Fatalf("forwarded board prompt = %q", p2)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for @backend mention forwarding")
	}

	if stopRes := callTool("swarm_stop", map[string]any{
		"swarm_id": created.ID,
		"name":     "backend",
	}); stopRes != "stopped" {
		t.Fatalf("swarm_stop = %q, want stopped", stopRes)
	}
}

func TestWorktreeLifecycle(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not installed")
	}
	repo := t.TempDir()
	runGitMust := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		hideCmdWindow(cmd)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	runGitMust("init")
	runGitMust("config", "user.email", "test@gotta.dev")
	runGitMust("config", "user.name", "Gotta Test")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("# repo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitMust("add", "README.md")
	runGitMust("commit", "-m", "init")

	if !IsGitRepo(repo) {
		t.Fatalf("expected IsGitRepo(%q) == true", repo)
	}
	wt, br, err := CreateWorktree(repo, "sw-1", "worker-a")
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	if br != "gotta/swarm-sw-1-worker-a" {
		t.Fatalf("branch = %q", br)
	}
	if _, err := os.Stat(filepath.Join(wt, "README.md")); err != nil {
		t.Fatalf("worktree missing README.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wt, "note.txt"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	diff, err := DiffSummary(wt)
	if err != nil || !strings.Contains(diff, "note.txt") {
		t.Fatalf("DiffSummary = %q err=%v", diff, err)
	}
	if err := RemoveWorktree(repo, wt); err != nil {
		t.Fatalf("RemoveWorktree: %v", err)
	}
}
