package agentproto

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gotta/internal/config"
)

type codexDriver struct {
	tr       Transport
	wr       *lineWriter
	opts     SessionOpts
	emit     func(Event)
	nextID   atomic.Int64
	threadID string
	turnID   string

	mu            sync.Mutex
	pending       map[int64]chan rpcEnvelope
	approvals     map[string]json.RawMessage
	closed        bool
	mode          string
	fastMode      bool
	pendingCancel bool
}

var defaultCodexModes = []ModeOption{
	{ID: "default", Name: "Default", Description: "Ask before untrusted commands & writes"},
	{ID: "plan", Name: "Plan", Description: "Read-only sandbox & planning mode"},
	{ID: "auto", Name: "Auto Edit", Description: "Workspace-write sandbox, approve on failure"},
	{ID: "yolo", Name: "Full Access", Description: "Never ask, full disk access"},
}

func init() {
	RegisterProtocol(ProtocolSpec{
		ID:    "codex-rpc",
		Badge: "Codex RPC",
		Capabilities: Capabilities{
			Permission:          PermissionUnifiedMode,
			Models:              true,
			Thinking:            true,
			Modes:               true,
			FastMode:            true,
			MultimodalImage:     true,
			Compact:             true,
			Clear:               true,
			ListSessions:        true,
			Resume:              true,
			ModelsTrackThinking: true,
		},
		NewDriver: func() Driver { return &codexDriver{} },
	})
	RegisterSessionScanner("codex", func(home string) []SavedSession {
		return scanCodexSessions(filepath.Join(home, ".codex", "sessions"), 30)
	})
}

func (d *codexDriver) Name() string { return "Codex RPC" }

func (d *codexDriver) Start(ctx context.Context, tr Transport, opts SessionOpts, emit func(Event)) error {
	d.tr = tr
	d.wr = &lineWriter{w: tr.Writer()}
	d.opts = opts
	d.emit = emit
	d.pending = map[int64]chan rpcEnvelope{}
	d.approvals = map[string]json.RawMessage{}

	go d.readLoop()

	if _, err := d.call(ctx, "initialize", map[string]any{
		"clientInfo": map[string]any{
			"name":    "gotta",
			"title":   "Gotta",
			"version": config.CurrentVersion(),
		},
	}); err != nil {
		return fmt.Errorf("codex initialize: %w", err)
	}
	_ = d.wr.writeJSON(map[string]any{
		"method": "initialized",
		"params": map[string]any{},
	})

	cwd := strings.TrimSpace(opts.Cwd)
	if cwd == "" {
		cwd = "."
	}
	var threadID string
	var resumedHistory []Entry
	if rid := strings.TrimSpace(opts.ResumeSessionID); rid != "" {
		if rres, rerr := d.call(ctx, "thread/resume", map[string]any{"threadId": rid}); rerr == nil {
			var rp struct {
				Thread struct {
					ID    string `json:"id"`
					Turns []any  `json:"turns"`
				} `json:"thread"`
			}
			_ = json.Unmarshal(rres, &rp)
			threadID = rp.Thread.ID
			if threadID == "" {
				threadID = rid
			}
			resumedHistory = parseCodexTurns(rp.Thread.Turns)
		}
	}
	if threadID == "" {
		startParams := map[string]any{
			"cwd": cwd,
		}
		if mcpCfg := codexMCPServersConfig(opts.MCPServers); len(mcpCfg) > 0 {
			startParams["config"] = map[string]any{"mcp_servers": mcpCfg}
		}
		res, err := d.call(ctx, "thread/start", startParams)
		if err != nil {
			return fmt.Errorf("codex thread/start: %w", err)
		}
		var parsed struct {
			Thread struct {
				ID string `json:"id"`
			} `json:"thread"`
		}
		if err := json.Unmarshal(res, &parsed); err != nil || parsed.Thread.ID == "" {
			return fmt.Errorf("codex thread/start invalid result: %s", string(res))
		}
		threadID = parsed.Thread.ID
	}
	d.mu.Lock()
	d.threadID = threadID
	initMode := "default"
	if opts.Yolo {
		initMode = "yolo"
	}
	d.mode = initMode
	d.mu.Unlock()
	emit(Event{Kind: "session_id", SessionID: threadID})
	supFast := true
	fastOff := false
	emit(Event{Kind: "mode", Mode: initMode, Modes: defaultCodexModes})
	emit(Event{Kind: "fast_mode", FastMode: &fastOff, SupportsFastMode: &supFast})
	emit(Event{Kind: "thinking", ThinkingLevels: []string{"low", "medium", "high", "xhigh"}})
	if len(resumedHistory) == 0 && strings.TrimSpace(opts.ResumeSessionID) != "" {
		resumedHistory = LoadLocalHistoryEntries("codex", threadID, cwd)
	}
	if len(resumedHistory) > 0 {
		emit(Event{Kind: "history", Entries: resumedHistory})
	}
	emit(Event{Kind: "state", State: StateIdle})
	go d.fetchModels()
	go d.fetchCollaborationModes()
	return nil
}

func (d *codexDriver) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := d.nextID.Add(1)
	ch := make(chan rpcEnvelope, 1)
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil, fmt.Errorf("closed")
	}
	d.pending[id] = ch
	d.mu.Unlock()

	if err := d.wr.writeJSON(map[string]any{
		"id":     id,
		"method": method,
		"params": params,
	}); err != nil {
		d.mu.Lock()
		delete(d.pending, id)
		d.mu.Unlock()
		return nil, err
	}
	select {
	case env, ok := <-ch:
		if !ok {
			return nil, transportClosedErr(d.tr, "transport closed")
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

func (d *codexDriver) SendPrompt(ctx context.Context, text string) error {
	return d.SendPromptWithImages(ctx, text, nil)
}

func (d *codexDriver) SendPromptWithImages(ctx context.Context, text string, images []ImageBlock) error {
	d.mu.Lock()
	tid := d.threadID
	mdl := strings.TrimSpace(d.opts.Model)
	effort := strings.TrimSpace(d.opts.ThinkingLevel)
	mode := d.mode
	fast := d.fastMode
	d.turnID = ""
	d.pendingCancel = false
	d.mu.Unlock()
	d.emit(Event{Kind: "state", State: StateWorking})
	var inputs []map[string]any
	for _, ib := range images {
		if p := strings.TrimSpace(ib.Path); p != "" && !strings.HasPrefix(p, "/tmp/") {
			inputs = append(inputs, map[string]any{"type": "localImage", "path": p})
		} else if ib.DataBase64 != "" {
			mime := strings.TrimSpace(ib.MIMEType)
			if mime == "" {
				mime = "image/png"
			}
			inputs = append(inputs, map[string]any{"type": "image", "url": "data:" + mime + ";base64," + ib.DataBase64})
		} else if p != "" {
			inputs = append(inputs, map[string]any{"type": "localImage", "path": p})
		}
	}
	if text != "" || len(inputs) == 0 {
		inputs = append(inputs, map[string]any{"type": "text", "text": text})
	}
	params := map[string]any{
		"threadId": tid,
		"input":    inputs,
	}
	if mdl != "" {
		params["model"] = mdl
	}
	if effort != "" && effort != "off" {
		params["effort"] = effort
	}
	if fast {
		params["serviceTier"] = "fast"
	}
	switch mode {
	case "plan":
		params["approvalPolicy"] = "on-request"
		params["sandboxPolicy"] = map[string]any{"type": "readOnly"}
	case "auto":
		params["approvalPolicy"] = "on-failure"
		params["sandboxPolicy"] = map[string]any{"type": "workspaceWrite"}
	case "yolo":
		params["approvalPolicy"] = "never"
		params["sandboxPolicy"] = map[string]any{"type": "dangerFullAccess"}
	}
	res, err := d.call(ctx, "turn/start", params)
	if err != nil {
		d.mu.Lock()
		d.pendingCancel = false
		d.mu.Unlock()
		d.emit(Event{Kind: "error", Err: err.Error()})
		return err
	}
	var parsed struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	if json.Unmarshal(res, &parsed) == nil && parsed.Turn.ID != "" {
		d.mu.Lock()
		d.turnID = parsed.Turn.ID
		cancelNow := d.pendingCancel
		d.pendingCancel = false
		d.mu.Unlock()
		if cancelNow {
			_, _ = d.call(context.Background(), "turn/interrupt", map[string]any{
				"threadId": tid,
				"turnId":   parsed.Turn.ID,
			})
		}
	}
	return nil
}

func (d *codexDriver) RespondApproval(ctx context.Context, approvalID, optionID string, allow bool) error {
	d.mu.Lock()
	rawID, ok := d.approvals[approvalID]
	delete(d.approvals, approvalID)
	d.mu.Unlock()
	if !ok {
		return fmt.Errorf("unknown approval id %q", approvalID)
	}
	decision := "decline"
	if allow {
		switch strings.TrimSpace(optionID) {
		case "acceptForSession", "allow_always":
			decision = "acceptForSession"
		case "acceptWithExecpolicyAmendment":
			decision = "acceptWithExecpolicyAmendment"
		default:
			decision = "accept"
		}
	} else if strings.TrimSpace(optionID) == "cancel" {
		decision = "cancel"
	}
	return d.wr.writeJSON(map[string]any{
		"id":     rawID,
		"result": map[string]any{"decision": decision},
	})
}

func (d *codexDriver) Cancel(ctx context.Context) error {
	d.mu.Lock()
	tid, turnID := d.threadID, d.turnID
	if tid != "" && turnID == "" {
		d.pendingCancel = true
		d.mu.Unlock()
		return nil
	}
	d.pendingCancel = false
	d.mu.Unlock()
	if tid == "" || turnID == "" {
		return nil
	}
	_, err := d.call(ctx, "turn/interrupt", map[string]any{
		"threadId": tid,
		"turnId":   turnID,
	})
	return err
}

func (d *codexDriver) SetYolo(enabled bool) {
	d.mu.Lock()
	d.opts.Yolo = enabled
	newMode := d.mode
	if enabled {
		newMode = "yolo"
	} else if d.mode == "yolo" || d.mode == "" {
		newMode = "default"
	}
	d.mode = newMode
	d.mu.Unlock()
	if newMode != "" {
		d.emit(Event{Kind: "mode", Mode: newMode})
	}
}

func (d *codexDriver) SetModel(_ context.Context, model string) error {
	d.mu.Lock()
	d.opts.Model = strings.TrimSpace(model)
	d.mu.Unlock()
	if model != "" {
		d.emit(Event{Kind: "model", Model: model})
		d.emit(Event{Kind: "system", Text: "Model switched to " + model})
	}
	return nil
}

func (d *codexDriver) SetThinking(_ context.Context, level string) error {
	d.mu.Lock()
	d.opts.ThinkingLevel = strings.TrimSpace(level)
	d.mu.Unlock()
	if level != "" {
		d.emit(Event{Kind: "thinking", ThinkingLevel: level})
		d.emit(Event{Kind: "system", Text: "Thinking effort: " + level})
	}
	return nil
}

func (d *codexDriver) SetMode(_ context.Context, mode string) error {
	mode = strings.TrimSpace(mode)
	if mode == "" {
		return nil
	}
	d.mu.Lock()
	d.mode = mode
	d.opts.Yolo = (mode == "yolo")
	d.mu.Unlock()
	d.emit(Event{Kind: "mode", Mode: mode})
	d.emit(Event{Kind: "system", Text: "Mode switched to " + mode})
	return nil
}

func (d *codexDriver) SetFastMode(_ context.Context, enabled bool) error {
	d.mu.Lock()
	d.fastMode = enabled
	d.mu.Unlock()
	d.emit(Event{Kind: "fast_mode", FastMode: &enabled})
	if enabled {
		d.emit(Event{Kind: "system", Text: "Fast tier enabled (serviceTier=fast)"})
	} else {
		d.emit(Event{Kind: "system", Text: "Fast tier disabled"})
	}
	return nil
}

func (d *codexDriver) Compact(ctx context.Context) error {
	d.mu.Lock()
	tid := d.threadID
	d.mu.Unlock()
	if tid == "" {
		return nil
	}
	_, err := d.call(ctx, "thread/compact", map[string]any{"threadId": tid})
	return err
}

func (d *codexDriver) ClearSession(ctx context.Context) error {
	cwd := strings.TrimSpace(d.opts.Cwd)
	if cwd == "" {
		cwd = "."
	}
	res, err := d.call(ctx, "thread/start", map[string]any{"cwd": cwd})
	if err != nil {
		return err
	}
	var parsed struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	if json.Unmarshal(res, &parsed) == nil && parsed.Thread.ID != "" {
		d.mu.Lock()
		d.threadID = parsed.Thread.ID
		d.mu.Unlock()
		d.emit(Event{Kind: "session_id", SessionID: parsed.Thread.ID})
	}
	return nil
}

func (d *codexDriver) Close() error {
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

func (d *codexDriver) readLoop() {
	scanJSONLines(d.tr.Reader(), func(line []byte) {
		var env rpcEnvelope
		if err := json.Unmarshal(line, &env); err != nil {
			return
		}
		if env.Method == "" && len(env.ID) > 0 {
			var numID int64
			if json.Unmarshal(env.ID, &numID) == nil {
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
		var params map[string]any
		_ = json.Unmarshal(env.Params, &params)
		switch env.Method {
		case "item/agentMessage/delta":
			if delta := strVal(params, "delta"); delta != "" {
				d.emit(Event{Kind: "text_delta", Text: delta})
			}
		case "item/reasoning/summaryTextDelta":
			if delta := strVal(params, "delta"); delta != "" {
				d.emit(Event{Kind: "thought_delta", Text: delta})
			}
		case "item/started":
			if item := mapVal(params, "item"); item != nil {
				typ := strVal(item, "type")
				if typ == "commandExecution" || typ == "fileChange" || typ == "mcpToolCall" {
					name := typ
					if cmd := strVal(item, "command"); cmd != "" {
						name = cmd
					}
					d.emit(Event{
						Kind:       "tool_start",
						ToolID:     strVal(item, "id"),
						ToolName:   name,
						ToolKind:   typ,
						ToolStatus: "running",
					})
				}
			}
		case "item/completed":
			if item := mapVal(params, "item"); item != nil {
				st := strVal(item, "status")
				if st == "" {
					st = "completed"
				}
				d.emit(Event{
					Kind:       "tool_end",
					ToolID:     strVal(item, "id"),
					ToolStatus: st,
					ToolDetail: strVal(item, "aggregatedOutput", "output"),
				})
			}
		case "turn/completed":
			d.mu.Lock()
			d.turnID = ""
			d.pendingCancel = false
			d.mu.Unlock()
			d.emit(Event{Kind: "turn_done"})
		case "thread/tokenUsage/updated":
			if tu := mapVal(params, "tokenUsage"); tu != nil {
				tot := mapVal(tu, "total")
				last := mapVal(tu, "last")
				ctxWin := intVal(tu, "modelContextWindow")
				ctxTok := intVal(last, "totalTokens")
				if ctxTok <= 0 {
					ctxTok = intVal(last, "inputTokens") + intVal(last, "outputTokens")
				}
				d.emit(Event{
					Kind:          "usage",
					ContextWindow: ctxWin,
					Usage: &Usage{
						InputTokens:     intVal(tot, "inputTokens"),
						OutputTokens:    intVal(tot, "outputTokens"),
						ContextTokens:   ctxTok,
						CacheReadTokens: intVal(tot, "cachedInputTokens"),
					},
				})
			}
		case "item/commandExecution/requestApproval", "item/fileChange/requestApproval":
			d.mu.Lock()
			yolo := d.opts.Yolo
			d.mu.Unlock()
			if yolo {
				_ = d.wr.writeJSON(map[string]any{
					"id":     env.ID,
					"result": map[string]any{"decision": "accept"},
				})
				return
			}
			appID := fmt.Sprintf("codex-app-%d", d.nextID.Add(1))
			d.mu.Lock()
			d.approvals[appID] = env.ID
			d.mu.Unlock()
			toolName := "commandExecution"
			if env.Method == "item/fileChange/requestApproval" {
				toolName = "fileChange"
			}
			cmdText := strVal(params, "command")
			grantRoot := strVal(params, "grantRoot")
			targetPath := grantRoot
			diffText := strVal(params, "diff")
			var detailParts []string
			if cwd := strVal(params, "cwd"); cwd != "" {
				detailParts = append(detailParts, "cwd: "+cwd)
			}
			if reason := strVal(params, "reason"); reason != "" {
				detailParts = append(detailParts, reason)
			}
			if grantRoot != "" {
				detailParts = append(detailParts, "grantRoot: "+grantRoot)
			}
			if netCtx := mapVal(params, "networkApprovalContext"); netCtx != nil {
				if host := strVal(netCtx, "host"); host != "" {
					detailParts = append(detailParts, "network: "+host)
				} else if b, err := json.Marshal(netCtx); err == nil {
					detailParts = append(detailParts, "network: "+string(b))
				}
			}
			if changes := sliceVal(params, "changes"); len(changes) > 0 {
				var diffBuf strings.Builder
				for _, ch := range changes {
					if cm, ok := ch.(map[string]any); ok {
						p := strVal(cm, "path", "filePath")
						if p != "" && targetPath == "" {
							targetPath = p
						}
						if dStr := strVal(cm, "diff", "patch", "unifiedDiff"); dStr != "" {
							if diffBuf.Len() > 0 {
								diffBuf.WriteByte('\n')
							}
							diffBuf.WriteString(dStr)
						} else if p != "" {
							detailParts = append(detailParts, "file: "+p)
						}
					}
				}
				if diffText == "" && diffBuf.Len() > 0 {
					diffText = diffBuf.String()
				}
			} else if changesMap := mapVal(params, "changes"); len(changesMap) > 0 {
				var diffBuf strings.Builder
				for p, raw := range changesMap {
					if targetPath == "" {
						targetPath = p
					}
					if cm, ok := raw.(map[string]any); ok {
						if dStr := strVal(cm, "diff", "patch", "unifiedDiff"); dStr != "" {
							if diffBuf.Len() > 0 {
								diffBuf.WriteByte('\n')
							}
							diffBuf.WriteString(dStr)
						} else {
							detailParts = append(detailParts, "file: "+p)
						}
					}
				}
				if diffText == "" && diffBuf.Len() > 0 {
					diffText = diffBuf.String()
				}
			}
			if diffText != "" {
				detailParts = append(detailParts, diffText)
			}
			detail := strings.Join(detailParts, "\n")
			title := cmdText
			if title == "" {
				title = strVal(params, "reason")
			}
			if title == "" && targetPath != "" {
				title = "Modify " + targetPath
			}
			if title == "" {
				title = env.Method
			}
			risk, destructive := ClassifyApprovalRisk(toolName, title, strings.Join([]string{cmdText, targetPath, detail}, " "))
			d.emit(Event{
				Kind:        "approval_request",
				ApprovalID:  appID,
				ToolName:    toolName,
				Text:        title,
				ToolDetail:  detail,
				Command:     cmdText,
				TargetPath:  targetPath,
				DiffText:    diffText,
				RiskLevel:   risk,
				Destructive: destructive,
				Options: []ApprovalOption{
					{ID: "accept", Label: "Approve", Kind: "allow_once"},
					{ID: "acceptForSession", Label: "Allow Always", Kind: "allow_always"},
					{ID: "decline", Label: "Deny", Kind: "reject"},
				},
			})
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

func (d *codexDriver) fetchModels() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := d.call(ctx, "model/list", map[string]any{})
	if err != nil || len(res) == 0 {
		return
	}
	var m map[string]any
	if json.Unmarshal(res, &m) != nil {
		return
	}
	var list []ModelOption
	for _, item := range sliceVal(m, "data", "models") {
		mm, ok := item.(map[string]any)
		if !ok {
			continue
		}
		id := strVal(mm, "id", "model")
		if id == "" {
			continue
		}
		var efforts []string
		for _, re := range sliceVal(mm, "supportedReasoningEfforts") {
			if rm, ok := re.(map[string]any); ok {
				if e := strVal(rm, "reasoningEffort", "effort"); e != "" {
					efforts = append(efforts, e)
				}
			} else if s, ok := re.(string); ok && s != "" {
				efforts = append(efforts, s)
			}
		}
		list = append(list, ModelOption{
			ID:             id,
			Name:           strVal(mm, "displayName", "name"),
			ThinkingLevels: efforts,
			ContextWindow:  intVal(mm, "contextWindow", "maxContextWindow"),
		})
	}
	if len(list) > 0 {
		d.emit(Event{Kind: "models", Models: list})
	}
}

func (d *codexDriver) fetchCollaborationModes() {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	res, err := d.call(ctx, "collaborationMode/list", map[string]any{})
	if err != nil || len(res) == 0 {
		return
	}
	var m map[string]any
	if json.Unmarshal(res, &m) != nil {
		return
	}
	seen := map[string]bool{}
	var modes []ModeOption
	for _, base := range defaultCodexModes {
		seen[base.ID] = true
		modes = append(modes, base)
	}
	for _, item := range sliceVal(m, "data", "modes") {
		mm, ok := item.(map[string]any)
		if !ok {
			continue
		}
		id := strVal(mm, "mode", "id", "name")
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		modes = append(modes, ModeOption{
			ID:          id,
			Name:        strVal(mm, "name", "displayName"),
			Description: strVal(mm, "description"),
		})
	}
	if len(modes) > len(defaultCodexModes) {
		d.emit(Event{Kind: "mode", Modes: modes})
	}
}

func (d *codexDriver) ListSessions(ctx context.Context) ([]SavedSession, error) {
	res, err := d.call(ctx, "thread/list", map[string]any{"limit": 20})
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if json.Unmarshal(res, &m) != nil {
		return nil, nil
	}
	var out []SavedSession
	for _, item := range sliceVal(m, "data", "threads") {
		tm, ok := item.(map[string]any)
		if !ok {
			continue
		}
		tid := strVal(tm, "id")
		if tid == "" {
			continue
		}
		out = append(out, SavedSession{
			AgentID:   "codex",
			SessionID: tid,
			TargetID:  d.opts.TargetID,
			Cwd:       strVal(tm, "cwd"),
			Title:     strVal(tm, "preview", "title"),
			Source:    "codex",
		})
	}
	return out, nil
}

func codexMCPServersConfig(servers []map[string]any) map[string]any {
	if len(servers) == 0 {
		return nil
	}
	out := map[string]any{}
	for _, srv := range servers {
		name := strVal(srv, "name")
		if name == "" {
			continue
		}
		entry := map[string]any{}
		if u := strVal(srv, "url"); u != "" {
			entry["url"] = u
			if hdrs := sliceVal(srv, "headers"); len(hdrs) > 0 {
				hMap := map[string]string{}
				for _, h := range hdrs {
					if hm, ok := h.(map[string]any); ok {
						if k := strVal(hm, "name"); k != "" {
							hMap[k] = strVal(hm, "value")
						}
					} else if hm, ok := h.(map[string]string); ok {
						if k := hm["name"]; k != "" {
							hMap[k] = hm["value"]
						}
					}
				}
				if len(hMap) > 0 {
					entry["http_headers"] = hMap
				}
			}
		} else if cmd := strVal(srv, "command"); cmd != "" {
			entry["command"] = cmd
			if args := srv["args"]; args != nil {
				entry["args"] = args
			}
			if envs := sliceVal(srv, "env"); len(envs) > 0 {
				eMap := map[string]string{}
				for _, e := range envs {
					if em, ok := e.(map[string]any); ok {
						if k := strVal(em, "name"); k != "" {
							eMap[k] = strVal(em, "value")
						}
					} else if em, ok := e.(map[string]string); ok {
						if k := em["name"]; k != "" {
							eMap[k] = em["value"]
						}
					}
				}
				if len(eMap) > 0 {
					entry["env"] = eMap
				}
			}
		} else {
			continue
		}
		out[name] = entry
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func parseCodexTurns(turns []any) []Entry {
	var out []Entry
	seq := 0
	nextID := func(pfx string) string {
		seq++
		return fmt.Sprintf("%s-%d", pfx, seq)
	}
	for _, rawTurn := range turns {
		tm, ok := rawTurn.(map[string]any)
		if !ok {
			continue
		}
		for _, rawItem := range sliceVal(tm, "items") {
			im, ok := rawItem.(map[string]any)
			if !ok {
				continue
			}
			switch strVal(im, "type") {
			case "userMessage":
				var b strings.Builder
				for _, c := range sliceVal(im, "content") {
					if cm, ok := c.(map[string]any); ok {
						if t := strVal(cm, "text"); t != "" {
							b.WriteString(t)
						}
					}
				}
				if t := strings.TrimSpace(b.String()); t != "" {
					out = append(out, Entry{ID: nextID("cx-u"), Kind: EntryUser, Text: t})
				}
			case "agentMessage":
				if t := strVal(im, "text"); t != "" {
					out = append(out, Entry{ID: nextID("cx-a"), Kind: EntryAssistant, Text: t})
				}
			}
		}
	}
	return out
}
