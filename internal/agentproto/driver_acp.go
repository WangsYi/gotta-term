package agentproto

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"

	"gotta/internal/config"
)

type rpcEnvelope struct {
	JSONRPC string          `json:"jsonrpc,omitempty"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type acpDriver struct {
	tr        Transport
	wr        *lineWriter
	opts      SessionOpts
	emit      func(Event)
	nextID    atomic.Int64
	sessionID string

	mu        sync.Mutex
	pending   map[int64]chan rpcEnvelope
	approvals map[string]json.RawMessage
	closed    bool
}

func (d *acpDriver) Name() string { return "ACP" }

func (d *acpDriver) Start(ctx context.Context, tr Transport, opts SessionOpts, emit func(Event)) error {
	d.tr = tr
	d.wr = &lineWriter{w: tr.Writer()}
	d.opts = opts
	d.emit = emit
	d.pending = map[int64]chan rpcEnvelope{}
	d.approvals = map[string]json.RawMessage{}

	go d.readLoop()

	initRes, err := d.call(ctx, "initialize", map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": map[string]any{},
		"clientInfo": map[string]any{
			"name":    "gotta",
			"version": config.CurrentVersion(),
		},
	})
	if err != nil {
		return fmt.Errorf("acp initialize: %w", err)
	}
	_ = initRes

	cwd := strings.TrimSpace(opts.Cwd)
	if cwd == "" {
		cwd = "."
	}
	mcpServers := any([]any{})
	if len(opts.MCPServers) > 0 {
		mcpServers = opts.MCPServers
	}
	var sessionID string
	if rid := strings.TrimSpace(opts.ResumeSessionID); rid != "" {
		if loadRes, lerr := d.call(ctx, "session/load", map[string]any{
			"sessionId":  rid,
			"cwd":        cwd,
			"mcpServers": mcpServers,
		}); lerr == nil {
			var sParsed struct {
				SessionID string `json:"sessionId"`
			}
			_ = json.Unmarshal(loadRes, &sParsed)
			sessionID = sParsed.SessionID
			if sessionID == "" {
				sessionID = rid
			}
		}
	}
	if sessionID == "" {
		sessRes, err := d.call(ctx, "session/new", map[string]any{
			"cwd":        cwd,
			"mcpServers": mcpServers,
		})
		if err != nil {
			return fmt.Errorf("acp session/new: %w", err)
		}
		var sParsed struct {
			SessionID string `json:"sessionId"`
		}
		if err := json.Unmarshal(sessRes, &sParsed); err != nil || sParsed.SessionID == "" {
			return fmt.Errorf("acp session/new invalid result: %s", string(sessRes))
		}
		sessionID = sParsed.SessionID
	}
	d.mu.Lock()
	d.sessionID = sessionID
	d.mu.Unlock()
	emit(Event{Kind: "session_id", SessionID: sessionID})
	if mdl := strings.TrimSpace(opts.Model); mdl != "" {
		_ = d.SetModel(ctx, mdl)
	}
	emit(Event{Kind: "state", State: StateIdle})
	return nil
}

func (d *acpDriver) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := d.nextID.Add(1)
	ch := make(chan rpcEnvelope, 1)
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil, fmt.Errorf("closed")
	}
	d.pending[id] = ch
	d.mu.Unlock()

	err := d.wr.writeJSON(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	})
	if err != nil {
		d.mu.Lock()
		delete(d.pending, id)
		d.mu.Unlock()
		return nil, err
	}

	select {
	case env, ok := <-ch:
		if !ok {
			return nil, fmt.Errorf("transport closed")
		}
		if env.Error != nil {
			return nil, fmt.Errorf("%s (%d)", env.Error.Message, env.Error.Code)
		}
		return env.Result, nil
	case <-ctx.Done():
		d.mu.Lock()
		delete(d.pending, id)
		d.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (d *acpDriver) SendPrompt(ctx context.Context, text string) error {
	d.mu.Lock()
	sid := d.sessionID
	d.mu.Unlock()
	d.emit(Event{Kind: "state", State: StateWorking})

	go func() {
		_, err := d.call(ctx, "session/prompt", map[string]any{
			"sessionId": sid,
			"prompt": []map[string]any{
				{"type": "text", "text": text},
			},
		})
		if err != nil {
			d.emit(Event{Kind: "error", Err: err.Error()})
			return
		}
		d.emit(Event{Kind: "turn_done"})
	}()
	return nil
}

func (d *acpDriver) RespondApproval(ctx context.Context, approvalID, optionID string, allow bool) error {
	d.mu.Lock()
	rawID, ok := d.approvals[approvalID]
	delete(d.approvals, approvalID)
	d.mu.Unlock()
	if !ok {
		return fmt.Errorf("unknown approval id %q", approvalID)
	}
	outcome := map[string]any{"outcome": "cancelled"}
	if optionID != "" {
		outcome = map[string]any{
			"outcome":  "selected",
			"optionId": optionID,
		}
	} else if allow {
		outcome = map[string]any{"outcome": "selected"}
	}
	return d.wr.writeJSON(map[string]any{
		"jsonrpc": "2.0",
		"id":      rawID,
		"result": map[string]any{
			"outcome": outcome,
		},
	})
}

func (d *acpDriver) Cancel(ctx context.Context) error {
	d.mu.Lock()
	sid := d.sessionID
	d.mu.Unlock()
	if sid == "" {
		return nil
	}
	return d.wr.writeJSON(map[string]any{
		"jsonrpc": "2.0",
		"method":  "session/cancel",
		"params":  map[string]any{"sessionId": sid},
	})
}

func (d *acpDriver) SetYolo(enabled bool) {
	d.mu.Lock()
	d.opts.Yolo = enabled
	d.mu.Unlock()
}

func (d *acpDriver) SetModel(ctx context.Context, model string) error {
	model = strings.TrimSpace(model)
	if model == "" {
		return nil
	}
	d.mu.Lock()
	sid := d.sessionID
	d.mu.Unlock()
	if sid == "" {
		return nil
	}
	_, err := d.call(ctx, "session/set_model", map[string]any{
		"sessionId": sid,
		"modelId":   model,
	})
	if err == nil {
		d.emit(Event{Kind: "model", Model: model})
	}
	return err
}

func (d *acpDriver) SetThinking(ctx context.Context, level string) error {
	d.mu.Lock()
	sid := d.sessionID
	d.mu.Unlock()
	if sid == "" || strings.TrimSpace(level) == "" {
		return nil
	}
	_, err := d.call(ctx, "session/set_mode", map[string]any{
		"sessionId": sid,
		"modeId":    level,
	})
	return err
}

func (d *acpDriver) Compact(ctx context.Context) error {
	return d.SendPrompt(ctx, "/compact")
}

func (d *acpDriver) ClearSession(ctx context.Context) error {
	cwd := strings.TrimSpace(d.opts.Cwd)
	if cwd == "" {
		cwd = "."
	}
	mcpServers := any([]any{})
	if len(d.opts.MCPServers) > 0 {
		mcpServers = d.opts.MCPServers
	}
	res, err := d.call(ctx, "session/new", map[string]any{
		"cwd":        cwd,
		"mcpServers": mcpServers,
	})
	if err != nil {
		return err
	}
	var sp struct {
		SessionID string `json:"sessionId"`
	}
	if json.Unmarshal(res, &sp) == nil && sp.SessionID != "" {
		d.mu.Lock()
		d.sessionID = sp.SessionID
		d.mu.Unlock()
		d.emit(Event{Kind: "session_id", SessionID: sp.SessionID})
	}
	return nil
}

func (d *acpDriver) Close() error {
	d.mu.Lock()
	if !d.closed {
		d.closed = true
		for id, ch := range d.pending {
			close(ch)
			delete(d.pending, id)
		}
	}
	d.mu.Unlock()
	return d.tr.Close()
}

func (d *acpDriver) readLoop() {
	scanJSONLines(d.tr.Reader(), func(line []byte) {
		var env rpcEnvelope
		if err := json.Unmarshal(line, &env); err != nil {
			return
		}
		if env.Method == "" && len(env.ID) > 0 {
			var numID int64
			if err := json.Unmarshal(env.ID, &numID); err == nil {
				d.mu.Lock()
				ch, ok := d.pending[numID]
				if ok {
					delete(d.pending, numID)
				}
				d.mu.Unlock()
				if ok {
					ch <- env
				}
			}
			return
		}
		switch env.Method {
		case "session/update":
			d.handleUpdate(env.Params)
		case "session/request_permission":
			d.handlePermission(env.ID, env.Params)
		}
	})
	_ = d.tr.Wait()
	d.mu.Lock()
	closed := d.closed
	for id, ch := range d.pending {
		close(ch)
		delete(d.pending, id)
	}
	d.mu.Unlock()
	if !closed {
		d.emit(Event{Kind: "exited"})
	}
}

func (d *acpDriver) handleUpdate(raw json.RawMessage) {
	var params map[string]any
	if err := json.Unmarshal(raw, &params); err != nil {
		return
	}
	upd := mapVal(params, "update")
	if upd == nil {
		upd = params
	}
	kind := strVal(upd, "sessionUpdate", "type")
	switch kind {
	case "agent_message_chunk":
		if content := mapVal(upd, "content"); content != nil {
			switch strVal(content, "type") {
			case "image":
				if ib := imageFromMap(content); ib != nil {
					d.emit(Event{Kind: "image", Image: ib})
				}
			default:
				if txt := strVal(content, "text"); txt != "" {
					d.emit(Event{Kind: "text_delta", Text: txt})
				}
			}
		} else if txt := strVal(upd, "text"); txt != "" {
			d.emit(Event{Kind: "text_delta", Text: txt})
		}
	case "agent_thought_chunk":
		if content := mapVal(upd, "content"); content != nil {
			if txt := strVal(content, "text"); txt != "" {
				d.emit(Event{Kind: "thought_delta", Text: txt})
			}
		} else if txt := strVal(upd, "text"); txt != "" {
			d.emit(Event{Kind: "thought_delta", Text: txt})
		}
	case "tool_call":
		tid := strVal(upd, "toolCallId", "id")
		title := strVal(upd, "title", "name")
		tk := strVal(upd, "kind")
		st := strVal(upd, "status")
		if st == "" {
			st = "running"
		}
		d.emit(Event{
			Kind:       "tool_start",
			ToolID:     tid,
			ToolName:   title,
			ToolKind:   tk,
			ToolStatus: st,
			ToolDetail: extractACPToolDetail(upd),
		})
	case "tool_call_update":
		tid := strVal(upd, "toolCallId", "id")
		st := strVal(upd, "status")
		evKind := "tool_update"
		if st == "completed" || st == "failed" {
			evKind = "tool_end"
		}
		d.emit(Event{
			Kind:       evKind,
			ToolID:     tid,
			ToolName:   strVal(upd, "title", "name"),
			ToolStatus: st,
			ToolDetail: extractACPToolDetail(upd),
		})
	case "plan":
		entries := sliceVal(upd, "entries", "steps")
		var steps []PlanStep
		for _, item := range entries {
			if m, ok := item.(map[string]any); ok {
				steps = append(steps, PlanStep{
					Title:  strVal(m, "content", "title"),
					Status: strVal(m, "status"),
				})
			}
		}
		if len(steps) > 0 {
			d.emit(Event{Kind: "plan", PlanSteps: steps})
		}
	case "usage_update":
		inTok := intVal(upd, "inputTokens", "input_tokens")
		outTok := intVal(upd, "outputTokens", "output_tokens")
		ctxPct := intVal(upd, "contextPercentage", "contextPct")
		model := strVal(upd, "model")
		d.emit(Event{
			Kind:  "usage",
			Usage: &Usage{InputTokens: inTok, OutputTokens: outTok, ContextPct: ctxPct, Model: model},
		})
	case "available_commands_update":
		var cmds []SlashCommand
		for _, item := range sliceVal(upd, "availableCommands") {
			if m, ok := item.(map[string]any); ok {
				name := strings.TrimPrefix(strVal(m, "name"), "/")
				if name != "" {
					cmds = append(cmds, SlashCommand{
						Name:        name,
						Description: strVal(m, "description"),
					})
				}
			}
		}
		if len(cmds) > 0 {
			d.emit(Event{Kind: "commands", Commands: cmds})
		}
	}
}

func (d *acpDriver) handlePermission(rawID json.RawMessage, rawParams json.RawMessage) {
	var params map[string]any
	if err := json.Unmarshal(rawParams, &params); err != nil {
		return
	}
	tc := mapVal(params, "toolCall")
	title := strVal(tc, "title", "name")
	if title == "" {
		title = strVal(params, "title")
	}
	detail := extractACPToolDetail(tc)
	if detail == "" {
		detail = strVal(tc, "details")
	}

	var opts []ApprovalOption
	var autoAllowID string
	for _, item := range sliceVal(params, "options") {
		if m, ok := item.(map[string]any); ok {
			oid := strVal(m, "optionId", "id")
			name := strVal(m, "name", "label")
			kind := strVal(m, "kind")
			opts = append(opts, ApprovalOption{ID: oid, Label: name, Kind: kind})
			if autoAllowID == "" && (kind == "allow_once" || kind == "allow_always") {
				autoAllowID = oid
			}
		}
	}
	d.mu.Lock()
	yolo := d.opts.Yolo
	d.mu.Unlock()
	if yolo && autoAllowID != "" {
		_ = d.wr.writeJSON(map[string]any{
			"jsonrpc": "2.0",
			"id":      rawID,
			"result": map[string]any{
				"outcome": map[string]any{
					"outcome":  "selected",
					"optionId": autoAllowID,
				},
			},
		})
		return
	}

	appID := fmt.Sprintf("acp-perm-%d", d.nextID.Add(1))
	d.mu.Lock()
	d.approvals[appID] = rawID
	d.mu.Unlock()
	d.emit(Event{
		Kind:       "approval_request",
		ApprovalID: appID,
		Text:       title,
		ToolDetail: detail,
		Options:    opts,
	})
}

func extractACPToolDetail(m map[string]any) string {
	if m == nil {
		return ""
	}
	if raw := m["rawOutput"]; raw != nil {
		switch v := raw.(type) {
		case string:
			return v
		default:
			if b, err := json.MarshalIndent(v, "", "  "); err == nil {
				return string(b)
			}
		}
	}
	for _, item := range sliceVal(m, "content") {
		if cm, ok := item.(map[string]any); ok {
			if inner := mapVal(cm, "content"); inner != nil {
				if t := strVal(inner, "text"); t != "" {
					return t
				}
			}
			if t := strVal(cm, "text"); t != "" {
				return t
			}
			if p := strVal(cm, "path"); p != "" {
				return p
			}
		}
	}
	return ""
}
