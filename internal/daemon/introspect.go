package daemon

import (
	"fmt"
	"sort"
	"strings"
)

// rpcCatalog holds self-documenting schemas for all daemon RPC methods.
var rpcCatalog = []RPCMethodDoc{
	{
		Name:       "ping",
		Category:   "server",
		Summary:    "Verify daemon reachability and return basic server identity.",
		ResultType: "object",
		ResultFields: []RPCParamField{
			{Name: "pong", Type: "bool", Description: "Always true"},
			{Name: "host", Type: "string", Description: "Daemon host label"},
			{Name: "pid", Type: "int", Description: "Daemon process ID"},
		},
	},
	{
		Name:       "server.info",
		Category:   "server",
		Summary:    "Return server metadata, fencing epoch/revision, web API address, and resource counts.",
		ResultType: "ServerInfo",
		ResultFields: []RPCParamField{
			{Name: "version", Type: "string", Description: "Daemon version"},
			{Name: "host", Type: "string", Description: "Configured host label"},
			{Name: "addr", Type: "string", Description: "Bound RPC TCP address"},
			{Name: "web_api_addr", Type: "string", Description: "Bound Companion HTTP/SSE address when enabled"},
			{Name: "pid", Type: "int", Description: "Process ID"},
			{Name: "sessions", Type: "int", Description: "Active session count"},
			{Name: "panes", Type: "int", Description: "Active pane count"},
			{Name: "agent_sessions", Type: "int", Description: "Active structured agent count"},
			{Name: "resumes", Type: "int", Description: "Persisted OSC 7577 resume record count"},
		},
	},
	{
		Name:       "server.shutdown",
		Category:   "server",
		Summary:    "Gracefully shut down the daemon server and terminate owned panes/agents.",
		ResultType: "object",
		ResultFields: []RPCParamField{
			{Name: "ok", Type: "bool", Description: "True if shutdown was scheduled"},
		},
	},
	{
		Name:       "session.list",
		Category:   "session",
		Summary:    "List active daemon sessions in creation order.",
		ResultType: "[]SessionInfo",
	},
	{
		Name:     "session.create",
		Category: "session",
		Summary:  "Create a new session (or return existing session matching label).",
		Params: []RPCParamField{
			{Name: "label", Type: "string", Description: "Optional human-friendly session label"},
			{Name: "cwd", Type: "string", Description: "Optional default working directory"},
		},
		ResultType: "SessionInfo",
	},
	{
		Name:     "session.rename",
		Category: "session",
		Summary:  "Rename an existing session by ID, label, or unique prefix.",
		Params: []RPCParamField{
			{Name: "target", Type: "string", Required: true, Description: "Session ID, label, or unique prefix"},
			{Name: "label", Type: "string", Required: true, Description: "New session label"},
		},
		ResultType: "SessionInfo",
	},
	{
		Name:     "session.kill",
		Category: "session",
		Summary:  "Terminate all panes in a session and remove the session.",
		Params: []RPCParamField{
			{Name: "target", Type: "string", Required: true, Description: "Session ID, label, or unique prefix"},
		},
		ResultType: "null",
	},
	{
		Name:     "pane.list",
		Category: "pane",
		Summary:  "List daemon-owned terminal panes, optionally filtered by session.",
		Params: []RPCParamField{
			{Name: "session", Type: "string", Description: "Optional session ID, label, or prefix filter"},
		},
		ResultType: "[]PaneInfo",
	},
	{
		Name:     "pane.create",
		Category: "pane",
		Summary:  "Spawn a new persistent shell or command pane inside the daemon.",
		Params: []RPCParamField{
			{Name: "session", Type: "string", Description: "Target session ID or label (default: default)"},
			{Name: "label", Type: "string", Description: "Optional pane label"},
			{Name: "shell", Type: "string", Description: "Shell override (e.g. pwsh, gitbash, wsl:<distro>, none)"},
			{Name: "command", Type: "[]string", Description: "Explicit argv to execute instead of interactive shell"},
			{Name: "cwd", Type: "string", Description: "Working directory"},
			{Name: "cols", Type: "int", Description: "Initial terminal columns (default 120)"},
			{Name: "rows", Type: "int", Description: "Initial terminal rows (default 32)"},
			{Name: "keep_open", Type: "bool", Description: "Retain pane metadata & output after exit"},
			{Name: "env", Type: "[]string", Description: "Extra KEY=VALUE environment variables"},
		},
		ResultType: "PaneInfo",
	},
	{
		Name:     "pane.inspect",
		Category: "pane",
		Summary:  "Inspect a pane's metadata, OSC 7501 status/sub-statuses, OSC 9;4 progress, and OSC 7577 resume.",
		Params: []RPCParamField{
			{Name: "target", Type: "string", Description: "Pane ID, label, or unique prefix (defaults to newest pane)"},
		},
		ResultType: "PaneInfo",
	},
	{
		Name:     "pane.rename",
		Category: "pane",
		Summary:  "Assign or update a pane's label.",
		Params: []RPCParamField{
			{Name: "target", Type: "string", Required: true, Description: "Pane ID, label, or unique prefix"},
			{Name: "label", Type: "string", Required: true, Description: "New label"},
		},
		ResultType: "PaneInfo",
	},
	{
		Name:     "pane.capture",
		Category: "pane",
		Summary:  "Capture plain-text VT screen/scrollback or raw ANSI replay from a pane.",
		Params: []RPCParamField{
			{Name: "target", Type: "string", Description: "Pane ID, label, or unique prefix"},
			{Name: "lines", Type: "int", Description: "Maximum trailing lines to return (0 = all)"},
			{Name: "trim", Type: "bool", Description: "Trim trailing blank lines"},
			{Name: "format", Type: "string", Description: "Capture format: text (default) or vt"},
			{Name: "unwrap", Type: "bool", Description: "Join soft-wrapped lines back into logical lines"},
		},
		ResultType: "CaptureResult",
		ResultFields: []RPCParamField{
			{Name: "pane_id", Type: "string", Description: "Resolved pane ID"},
			{Name: "text", Type: "string", Description: "Captured output"},
		},
	},
	{
		Name:     "pane.send",
		Category: "pane",
		Summary:  "Write literal text to a pane's PTY input, optionally pressing Enter or submitting.",
		Params: []RPCParamField{
			{Name: "target", Type: "string", Required: true, Description: "Pane ID, label, or unique prefix"},
			{Name: "text", Type: "string", Description: "Text payload to write"},
			{Name: "enter", Type: "bool", Description: "Append CR after text"},
			{Name: "submit", Type: "bool", Description: "Unified paste + CR submit for coding agents"},
		},
		ResultType: "object",
	},
	{
		Name:     "pane.send_key",
		Category: "pane",
		Summary:  "Send one or more named terminal keys (Enter, Esc, Tab, Ctrl+C, Up, ...) to a pane.",
		Params: []RPCParamField{
			{Name: "target", Type: "string", Required: true, Description: "Pane ID, label, or unique prefix"},
			{Name: "keys", Type: "[]string", Required: true, Description: "Key names to translate and send"},
		},
		ResultType: "object",
	},
	{
		Name:     "pane.wait",
		Category: "pane",
		Summary:  "Block until the target pane process exits (or optional timeout expires).",
		Params: []RPCParamField{
			{Name: "target", Type: "string", Required: true, Description: "Pane ID, label, or unique prefix"},
			{Name: "timeout_ms", Type: "int64", Description: "Optional timeout in milliseconds"},
		},
		ResultType: "WaitResult",
		ResultFields: []RPCParamField{
			{Name: "pane_id", Type: "string", Description: "Resolved pane ID"},
			{Name: "exit_code", Type: "int", Description: "Child process exit status"},
		},
	},
	{
		Name:     "pane.resize",
		Category: "pane",
		Summary:  "Resize a pane's PTY and headless screen grid.",
		Params: []RPCParamField{
			{Name: "target", Type: "string", Required: true, Description: "Pane ID, label, or unique prefix"},
			{Name: "cols", Type: "int", Required: true, Description: "Terminal columns"},
			{Name: "rows", Type: "int", Required: true, Description: "Terminal rows"},
			{Name: "width", Type: "int", Description: "Optional pixel width"},
			{Name: "height", Type: "int", Description: "Optional pixel height"},
		},
		ResultType: "null",
	},
	{
		Name:     "pane.kill",
		Category: "pane",
		Summary:  "Terminate a pane process and remove the pane from the daemon.",
		Params: []RPCParamField{
			{Name: "target", Type: "string", Required: true, Description: "Pane ID, label, or unique prefix"},
		},
		ResultType: "null",
	},
	{
		Name:     "pane.close",
		Category: "pane",
		Summary:  "Alias for pane.kill; closes and removes a pane.",
		Params: []RPCParamField{
			{Name: "target", Type: "string", Required: true, Description: "Pane ID, label, or unique prefix"},
		},
		ResultType: "null",
	},
	{
		Name:       "resume.list",
		Category:   "resume",
		Summary:    "List verified OSC 7577 Program Resume records persisted on disk.",
		ResultType: "[]ResumeInfo",
	},
	{
		Name:     "resume.restore",
		Category: "resume",
		Summary:  "Restore one or all saved OSC 7577 programs gated by the ResumePolicy.",
		Params: []RPCParamField{
			{Name: "id", Type: "string", Description: "Specific resume record ID (omit with all=true)"},
			{Name: "all", Type: "bool", Description: "Restore all policy-allowed saved records"},
			{Name: "session", Type: "string", Description: "Optional destination session override"},
		},
		ResultType: "[]PaneInfo",
	},
	{
		Name:     "resume.clear",
		Category: "resume",
		Summary:  "Clear one (or all when target is empty) saved OSC 7577 resume records.",
		Params: []RPCParamField{
			{Name: "target", Type: "string", Description: "Record ID to clear, or empty to clear all"},
		},
		ResultType: "object",
	},
	{
		Name:     "agent.create",
		Category: "agent",
		Summary:  "Start a persistent daemon-hosted structured coding agent session.",
		Params: []RPCParamField{
			{Name: "agent_id", Type: "string", Required: true, Description: "Preset ID (claude, codex, pi, opencode, agy, ...)"},
			{Name: "label", Type: "string", Description: "Optional display label"},
			{Name: "cwd", Type: "string", Description: "Working directory"},
			{Name: "model", Type: "string", Description: "Optional initial model"},
			{Name: "yolo", Type: "bool", Description: "Enable unattended/YOLO mode"},
			{Name: "initial_prompt", Type: "string", Description: "Optional prompt sent on start"},
			{Name: "claude_mcp_config", Type: "string", Description: "Optional path passed to claude --mcp-config"},
			{Name: "extra_env", Type: "[]string", Description: "Additional KEY=VALUE environment pairs"},
		},
		ResultType: "CreateAgentResult",
	},
	{
		Name:       "agent.list",
		Category:   "agent",
		Summary:    "List all active daemon-hosted structured agent sessions.",
		ResultType: "[]AgentInfo",
	},
	{
		Name:     "agent.inspect",
		Category: "agent",
		Summary:  "Return metadata and full structured snapshot (entries, approvals, usage) of one daemon agent.",
		Params: []RPCParamField{
			{Name: "target", Type: "string", Required: true, Description: "Agent ID, label, or unique prefix"},
		},
		ResultType: "InspectAgentResult",
	},
	{
		Name:     "agent.action",
		Category: "agent",
		Summary:  "Dispatch a structured action (send_prompt, respond_approval, cancel, set_model, ...) to a daemon agent.",
		Params: []RPCParamField{
			{Name: "target", Type: "string", Required: true, Description: "Agent ID, label, or unique prefix"},
			{Name: "req", Type: "ProxyActionRequest", Required: true, Description: "Structured action payload"},
		},
		ResultType: "AgentActionResult",
	},
	{
		Name:     "agent.rename",
		Category: "agent",
		Summary:  "Update the display label of a daemon-hosted structured agent.",
		Params: []RPCParamField{
			{Name: "target", Type: "string", Required: true, Description: "Agent ID, label, or unique prefix"},
			{Name: "label", Type: "string", Required: true, Description: "New agent label"},
		},
		ResultType: "AgentInfo",
	},
	{
		Name:     "agent.kill",
		Category: "agent",
		Summary:  "Terminate and remove a daemon-hosted structured agent session.",
		Params: []RPCParamField{
			{Name: "target", Type: "string", Required: true, Description: "Agent ID, label, or unique prefix"},
		},
		ResultType: "null",
	},
	{
		Name:     "agent.close",
		Category: "agent",
		Summary:  "Alias for agent.kill; terminates and removes a daemon agent.",
		Params: []RPCParamField{
			{Name: "target", Type: "string", Required: true, Description: "Agent ID, label, or unique prefix"},
		},
		ResultType: "null",
	},
	{
		Name:     "ui.action",
		Category: "ui",
		Summary:  "Broadcast an advisory GUI action (split, tab, focus, zoom, swap, notify, open) to attached clients.",
		Params: []RPCParamField{
			{Name: "kind", Type: "string", Required: true, Description: "Action kind: split|tab|focus|zoom|swap|notify|open"},
			{Name: "session_id", Type: "string", Description: "Optional session ID"},
			{Name: "pane_id", Type: "string", Description: "Primary pane ID"},
			{Name: "source_pane_id", Type: "string", Description: "Anchor/source pane ID for split or swap"},
			{Name: "target_pane_id", Type: "string", Description: "Target pane ID or direction for focus/swap"},
			{Name: "split_dir", Type: "string", Description: "Split direction: left|right|above|below"},
			{Name: "ratio", Type: "float64", Description: "Optional split ratio in [0.1, 0.9]"},
			{Name: "focus", Type: "bool", Description: "Whether to focus the target pane"},
			{Name: "zoom_mode", Type: "string", Description: "Zoom mode: \"\" (toggle), \"on\", or \"off\""},
			{Name: "title", Type: "string", Description: "Notification title (kind=notify)"},
			{Name: "body", Type: "string", Description: "Notification body (kind=notify)"},
			{Name: "url", Type: "string", Description: "URL or file path to open (kind=open)"},
		},
		ResultType: "object",
	},
	{
		Name:       "api.list",
		Category:   "api",
		Summary:    "List all documented daemon RPC methods with summaries and schemas.",
		ResultType: "[]RPCMethodDoc",
	},
	{
		Name:     "api.describe",
		Category: "api",
		Summary:  "Return detailed parameter and result documentation for a single RPC method.",
		Params: []RPCParamField{
			{Name: "method", Type: "string", Required: true, Description: "RPC method name to describe"},
		},
		ResultType: "RPCMethodDoc",
	},
}

func listAPIMethods() []RPCMethodDoc {
	out := make([]RPCMethodDoc, len(rpcCatalog))
	copy(out, rpcCatalog)
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func describeAPIMethod(method string) (*RPCMethodDoc, error) {
	m := strings.TrimSpace(method)
	if m == "" {
		return nil, fmt.Errorf("method name is required")
	}
	for i := range rpcCatalog {
		if rpcCatalog[i].Name == m {
			cp := rpcCatalog[i]
			cp.Params = append([]RPCParamField(nil), cp.Params...)
			cp.ResultFields = append([]RPCParamField(nil), cp.ResultFields...)
			return &cp, nil
		}
	}
	return nil, fmt.Errorf("rpc method %q not found", m)
}
