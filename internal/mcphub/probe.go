package mcphub

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

const defaultProbeTimeout = 10 * time.Second

// ToolInfo summarizes a single tool discovered via MCP `tools/list`.
type ToolInfo struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// ProbeResult captures the outcome of probing an MCP server (`initialize` + `tools/list`).
type ProbeResult struct {
	OK        bool       `json:"ok"`
	Err       string     `json:"err,omitempty"`
	Tools     []ToolInfo `json:"tools,omitempty"`
	LatencyMs int64      `json:"latency_ms"`
}

type probeRPCResp struct {
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

type toolsListPayload struct {
	Tools []struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	} `json:"tools"`
}

// ProbeServer tests connectivity to srv over stdio or HTTP by sending MCP
// `initialize` followed by `tools/list` within ctx (default 10s timeout).
func ProbeServer(ctx context.Context, srv MCPServer) ProbeResult {
	start := time.Now()
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultProbeTimeout)
		defer cancel()
	}

	var (
		tools []ToolInfo
		err   error
	)
	tr := strings.ToLower(strings.TrimSpace(srv.Transport))
	if tr == "http" || (tr == "" && strings.TrimSpace(srv.URL) != "") {
		tools, err = probeHTTP(ctx, srv)
	} else {
		tools, err = probeStdio(ctx, srv)
	}
	lat := time.Since(start).Milliseconds()
	if err != nil {
		return ProbeResult{OK: false, Err: err.Error(), LatencyMs: lat}
	}
	return ProbeResult{OK: true, Tools: tools, LatencyMs: lat}
}

func probeHTTP(ctx context.Context, srv MCPServer) ([]ToolInfo, error) {
	url := strings.TrimSpace(srv.URL)
	if url == "" {
		return nil, fmt.Errorf("missing server URL")
	}
	client := &http.Client{}
	sessionID := ""

	post := func(payload any, expectBody bool) ([]byte, error) {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		for k, v := range srv.Headers {
			req.Header.Set(k, v)
		}
		if sessionID != "" {
			req.Header.Set("Mcp-Session-Id", sessionID)
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if sid := strings.TrimSpace(resp.Header.Get("Mcp-Session-Id")); sid != "" {
			sessionID = sid
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			msg := strings.TrimSpace(string(body))
			if msg == "" {
				msg = resp.Status
			}
			return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, msg)
		}
		if !expectBody {
			return nil, nil
		}
		return extractJSONRPCBody(resp.Header.Get("Content-Type"), body), nil
	}

	initBody, err := post(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "gotta-probe", "version": "1.0"},
		},
	}, true)
	if err != nil {
		return nil, fmt.Errorf("initialize: %w", err)
	}
	if err := checkProbeRPCError(initBody); err != nil {
		return nil, fmt.Errorf("initialize: %w", err)
	}

	// Notification is best-effort; servers vary on accepting it over HTTP.
	_, _ = post(map[string]any{
		"jsonrpc": "2.0",
		"method":  "notifications/initialized",
	}, false)

	listBody, err := post(map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/list",
	}, true)
	if err != nil {
		return nil, fmt.Errorf("tools/list: %w", err)
	}
	return parseProbeTools(listBody)
}

func probeStdio(ctx context.Context, srv MCPServer) ([]ToolInfo, error) {
	cmdName := strings.TrimSpace(srv.Command)
	if cmdName == "" {
		return nil, fmt.Errorf("missing command for stdio server")
	}
	cmd := exec.CommandContext(ctx, cmdName, srv.Args...)
	cmd.WaitDelay = 250 * time.Millisecond
	hideCmdWindow(cmd)
	if len(srv.Env) > 0 {
		env := os.Environ()
		for k, v := range srv.Env {
			env = append(env, k+"="+v)
		}
		cmd.Env = env
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var stderrBuf syncBuffer
	cmd.Stderr = &stderrBuf
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	stopWatch := context.AfterFunc(ctx, func() {
		_ = stdout.Close()
		_ = stdin.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	})
	defer func() {
		stopWatch()
		_ = stdout.Close()
		_ = stdin.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()

	writeMsg := func(v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		b = append(b, '\n')
		_, err = stdin.Write(b)
		return err
	}

	br := bufio.NewReaderSize(stdout, 256*1024)
	readResp := func(wantID int) ([]byte, error) {
		for {
			line, err := br.ReadBytes('\n')
			if len(line) > 0 {
				trimmed := bytes.TrimSpace(line)
				if len(trimmed) > 0 && trimmed[0] == '{' {
					var env struct {
						ID json.RawMessage `json:"id"`
					}
					if json.Unmarshal(trimmed, &env) == nil && len(env.ID) > 0 {
						var idNum int
						if json.Unmarshal(env.ID, &idNum) == nil && idNum == wantID {
							return trimmed, nil
						}
					}
				}
			}
			if err != nil {
				if se := strings.TrimSpace(stderrBuf.String()); se != "" {
					return nil, fmt.Errorf("%w: %s", err, se)
				}
				return nil, err
			}
		}
	}

	if err := writeMsg(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "gotta-probe", "version": "1.0"},
		},
	}); err != nil {
		return nil, fmt.Errorf("initialize write: %w", err)
	}
	initResp, err := readResp(1)
	if err != nil {
		return nil, fmt.Errorf("initialize read: %w", err)
	}
	if err := checkProbeRPCError(initResp); err != nil {
		return nil, fmt.Errorf("initialize: %w", err)
	}

	_ = writeMsg(map[string]any{
		"jsonrpc": "2.0",
		"method":  "notifications/initialized",
	})

	if err := writeMsg(map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/list",
	}); err != nil {
		return nil, fmt.Errorf("tools/list write: %w", err)
	}
	listResp, err := readResp(2)
	if err != nil {
		return nil, fmt.Errorf("tools/list read: %w", err)
	}
	return parseProbeTools(listResp)
}

func extractJSONRPCBody(contentType string, body []byte) []byte {
	if !strings.Contains(strings.ToLower(contentType), "text/event-stream") {
		return bytes.TrimSpace(body)
	}
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "data:") {
			data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if strings.HasPrefix(data, "{") {
				return []byte(data)
			}
		}
	}
	return bytes.TrimSpace(body)
}

func checkProbeRPCError(body []byte) error {
	var resp probeRPCResp
	if err := json.Unmarshal(body, &resp); err != nil {
		return fmt.Errorf("invalid json-rpc response: %w", err)
	}
	if resp.Error != nil {
		return fmt.Errorf("rpc error %d: %s", resp.Error.Code, resp.Error.Message)
	}
	res := bytes.TrimSpace(resp.Result)
	if len(res) == 0 || bytes.Equal(res, []byte("null")) {
		return fmt.Errorf("invalid json-rpc response: missing result object")
	}
	var obj map[string]any
	if err := json.Unmarshal(res, &obj); err != nil || obj == nil {
		return fmt.Errorf("invalid json-rpc response: result is not an object")
	}
	return nil
}

func parseProbeTools(body []byte) ([]ToolInfo, error) {
	var resp probeRPCResp
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("invalid tools/list response: %w", err)
	}
	if resp.Error != nil {
		return nil, fmt.Errorf("rpc error %d: %s", resp.Error.Code, resp.Error.Message)
	}
	res := bytes.TrimSpace(resp.Result)
	if len(res) == 0 || bytes.Equal(res, []byte("null")) {
		return nil, fmt.Errorf("invalid tools/list response: missing result object")
	}
	var obj map[string]any
	if err := json.Unmarshal(res, &obj); err != nil || obj == nil {
		return nil, fmt.Errorf("invalid tools list payload: result is not an object")
	}
	var payload toolsListPayload
	if err := json.Unmarshal(res, &payload); err != nil {
		return nil, fmt.Errorf("invalid tools list payload: %w", err)
	}
	out := make([]ToolInfo, 0, len(payload.Tools))
	for _, t := range payload.Tools {
		out = append(out, ToolInfo{Name: t.Name, Description: t.Description})
	}
	return out, nil
}
