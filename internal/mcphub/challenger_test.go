package mcphub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestChallenger_ProbeTimeoutAndCancelHungServers(t *testing.T) {
	// 1. Hung HTTP server (never responds until request ctx cancels or test finishes).
	stopHTTP := make(chan struct{})
	hungHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-stopHTTP:
		}
	}))
	defer func() {
		close(stopHTTP)
		hungHTTP.CloseClientConnections()
		hungHTTP.Close()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	res := ProbeServer(ctx, MCPServer{
		Name:      "hung-http",
		Transport: "http",
		URL:       hungHTTP.URL,
	})
	elapsed := time.Since(start)
	if res.OK {
		t.Fatalf("expected hung HTTP probe to fail, got OK")
	}
	if elapsed > 2*time.Second {
		t.Fatalf("hung HTTP probe took %v, expected prompt cancellation around 200ms", elapsed)
	}

	// 2. Hung stdio server (sleeps without replying to initialize).
	var cmdName string
	var cmdArgs []string
	if runtime.GOOS == "windows" {
		cmdName = "powershell.exe"
		cmdArgs = []string{"-NoProfile", "-Command", "Start-Sleep -Seconds 30"}
	} else {
		cmdName = "sh"
		cmdArgs = []string{"-c", "sleep 30"}
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel2()
	done := make(chan ProbeResult, 1)
	start2 := time.Now()
	go func() {
		done <- ProbeServer(ctx2, MCPServer{
			Name:      "hung-stdio",
			Transport: "stdio",
			Command:   cmdName,
			Args:      cmdArgs,
		})
	}()
	select {
	case res2 := <-done:
		if res2.OK {
			t.Fatalf("expected hung stdio probe to fail")
		}
		if time.Since(start2) > 3*time.Second {
			t.Fatalf("hung stdio probe took too long: %v", time.Since(start2))
		}
	case <-time.After(4 * time.Second):
		t.Fatalf("hung stdio ProbeServer deadlocked past context deadline")
	}

	// 3. Stdio server wrapped via cmd.exe /c spawning a short-lived child (2s) that inherits stdout.
	if runtime.GOOS == "windows" {
		ctx3, cancel3 := context.WithTimeout(context.Background(), 150*time.Millisecond)
		defer cancel3()
		start3 := time.Now()
		res3 := ProbeServer(ctx3, MCPServer{
			Name:      "hung-stdio-grandchild",
			Transport: "stdio",
			Command:   "cmd.exe",
			Args:      []string{"/d", "/c", "powershell.exe -NoProfile -Command \"Start-Sleep -Seconds 2\""},
		})
		elapsed3 := time.Since(start3)
		if res3.OK {
			t.Fatalf("expected wrapped hung stdio probe to fail")
		}
		if elapsed3 > 1200*time.Millisecond {
			t.Errorf("wrapped stdio ProbeServer blocked %v past 150ms ctx timeout waiting on child stdout handle", elapsed3)
		}
	}
}

func TestChallenger_ProbeInvalidJSONRPCPayloads(t *testing.T) {
	cases := []struct {
		name        string
		contentType string
		initBody    string
		listBody    string
		wantOK      bool
	}{
		{
			name:        "non_json_html",
			contentType: "text/html",
			initBody:    "<html>502 Bad Gateway</html>",
			wantOK:      false,
		},
		{
			name:        "empty_body",
			contentType: "application/json",
			initBody:    "",
			wantOK:      false,
		},
		{
			name:        "json_null_initialize",
			contentType: "application/json",
			initBody:    "null",
			listBody:    `{"jsonrpc":"2.0","id":2,"result":{"tools":[]}}`,
			wantOK:      false,
		},
		{
			name:        "empty_object_initialize",
			contentType: "application/json",
			initBody:    `{}`,
			listBody:    `{"jsonrpc":"2.0","id":2,"result":{"tools":[]}}`,
			wantOK:      false,
		},
		{
			name:        "rpc_error_initialize",
			contentType: "application/json",
			initBody:    `{"jsonrpc":"2.0","id":1,"error":{"code":-32600,"message":"bad init"}}`,
			wantOK:      false,
		},
		{
			name:        "invalid_tools_list_shape",
			contentType: "application/json",
			initBody:    `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2024-11-05"}}`,
			listBody:    `{"jsonrpc":"2.0","id":2,"result":"not-an-object"}`,
			wantOK:      false,
		},
		{
			name:        "sse_without_data_json",
			contentType: "text/event-stream",
			initBody:    "event: message\ndata: not-json\n\n",
			wantOK:      false,
		},
		{
			name:        "sse_valid_json",
			contentType: "text/event-stream",
			initBody:    "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"protocolVersion\":\"2024-11-05\"}}\n\n",
			listBody:    "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{\"tools\":[{\"name\":\"ok_tool\"}]}}\n\n",
			wantOK:      true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req map[string]any
				_ = jsonDecodeBody(r, &req)
				method, _ := req["method"].(string)
				w.Header().Set("Content-Type", tc.contentType)
				switch method {
				case "initialize":
					_, _ = w.Write([]byte(tc.initBody))
				case "tools/list":
					_, _ = w.Write([]byte(tc.listBody))
				default:
					w.WriteHeader(http.StatusAccepted)
				}
			}))
			defer srv.Close()

			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			res := ProbeServer(ctx, MCPServer{Name: tc.name, Transport: "http", URL: srv.URL})
			if res.OK != tc.wantOK {
				t.Errorf("%s: ProbeServer.OK = %v (err=%q), want %v", tc.name, res.OK, res.Err, tc.wantOK)
			}
		})
	}
}

func jsonDecodeBody(r *http.Request, dst any) error {
	defer r.Body.Close()
	buf := make([]byte, 64*1024)
	n, _ := r.Body.Read(buf)
	if n == 0 {
		return nil
	}
	return json.Unmarshal(buf[:n], dst)
}

func TestChallenger_LoopbackServerInvalidPayloadsAndAuth(t *testing.T) {
	srv := NewServer(nil)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// GET should return 405 when authorized.
	req, _ := http.NewRequest(http.MethodGet, srv.URL(), nil)
	req.Header.Set("Authorization", "Bearer "+srv.Token())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET status = %d, want 405", resp.StatusCode)
	}

	// Malformed JSON POST should return JSON-RPC -32700 error, not 500 or panic.
	req2, _ := http.NewRequest(http.MethodPost, srv.URL(), strings.NewReader("{bad json"))
	req2.Header.Set("Authorization", "Bearer "+srv.Token())
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("malformed json status = %d, want 200 JSON-RPC error", resp2.StatusCode)
	}
}

func TestChallenger_MalformedExternalConfigsAndStore(t *testing.T) {
	home := t.TempDir()
	appData := t.TempDir()
	write := func(base, rel, data string) {
		p := filepath.Join(base, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Malformed JSON in Claude/Gemini/OpenCode/Pi + malformed TOML in Codex,
	// alongside one valid server in Cursor to ensure partial failure doesn't break discovery.
	write(home, ".claude.json", `{"mcpServers": {bad json`)
	write(home, filepath.Join(".gemini", "settings.json"), `{"mcpServers": "not-a-map"}`)
	write(home, filepath.Join(".config", "opencode", "opencode.json"), `{"mcp": {"bad": {"command": 12345}}}`)
	write(home, filepath.Join(".pi", "agent", "mcp.json"), `null`)
	write(home, filepath.Join(".codex", "config.toml"), "[mcp_servers.broken]\ncommand = \"unterminated\nargs = [1, 2\n")
	write(appData, filepath.Join("Claude", "claude_desktop_config.json"), `{`)
	write(home, filepath.Join(".cursor", "mcp.json"), `{"mcpServers":{"good-cursor":{"command":"npx","args":["-y","ok"]}}}`)

	found := DiscoverExternalFrom(home, appData)
	if len(found) != 1 || found[0].Name != "good-cursor" {
		t.Fatalf("DiscoverExternalFrom with malformed siblings = %+v, want [good-cursor]", found)
	}

	// Store.Load tolerates malformed mcp.json without panicking.
	badStorePath := filepath.Join(t.TempDir(), "mcp.json")
	_ = os.WriteFile(badStorePath, []byte(`{"servers": "corrupt"`), 0o600)
	st := NewStore(badStorePath)
	if got := st.List(); len(got) != 0 {
		t.Fatalf("corrupt store loaded %+v, want empty", got)
	}
}

func TestChallenger_ConcurrentWriteClaudeMCPConfigUniquePaths(t *testing.T) {
	srv := NewServer(nil)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	const n = 20
	var wg sync.WaitGroup
	paths := make(chan string, n)
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p, err := srv.WriteClaudeMCPConfig()
			if err != nil {
				errs <- err
				return
			}
			paths <- p
		}()
	}
	wg.Wait()
	close(paths)
	close(errs)

	for err := range errs {
		t.Fatalf("WriteClaudeMCPConfig error: %v", err)
	}
	seen := map[string]int{}
	for p := range paths {
		seen[p]++
		CleanupClaudeMCPConfig(p)
	}
	for p, cnt := range seen {
		if cnt > 1 {
			t.Errorf("WriteClaudeMCPConfig collided on path %q (%d times)", p, cnt)
		}
	}
}
