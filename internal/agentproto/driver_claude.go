package agentproto

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
)

type claudeDriver struct {
	tr            Transport
	wr            *lineWriter
	opts          SessionOpts
	emit          func(Event)
	mu            sync.Mutex
	closed        bool
	mode          string
	fastMode      bool
	reqSeq          atomic.Int64
	pendingInputs   map[string]any
	pendingTools    map[string]string
	pendingToolCmd  map[string]string
	subagents       map[string]*ActivityCard
	childToolParent map[string]string
	lastCwd         string
	curTurnID       string
}

func init() {
	RegisterProtocol(ProtocolSpec{
		ID:    "claude-stream",
		Badge: "Stream JSON",
		Capabilities: Capabilities{
			Permission:      PermissionUnifiedMode,
			Models:          true,
			Thinking:        true,
			Modes:           true,
			FastMode:        true,
			MultimodalImage: true,
			Compact:         true,
			Clear:           true,
			ListSessions:    true,
			Resume:          true,
			Subagents:       true,
			SubagentInspect: true,
		},
		NewDriver: func() Driver { return &claudeDriver{} },
	})
	RegisterSessionScanner("claude", func(home string) []SavedSession {
		return scanClaudeSessions(filepath.Join(home, ".claude", "projects"), 100)
	})
}

func (d *claudeDriver) Name() string { return "Stream JSON" }

func (d *claudeDriver) Start(ctx context.Context, tr Transport, opts SessionOpts, emit func(Event)) error {
	d.tr = tr
	d.wr = &lineWriter{w: tr.Writer()}
	d.opts = opts
	d.emit = emit
	d.pendingInputs = map[string]any{}
	d.pendingTools = map[string]string{}
	d.pendingToolCmd = map[string]string{}
	d.subagents = map[string]*ActivityCard{}
	d.childToolParent = map[string]string{}
	d.lastCwd = strings.TrimSpace(opts.Cwd)
	go d.readLoop()
	if opts.ResumeSessionID != "" || opts.ContinueLatest {
		if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
			root := filepath.Join(home, ".claude", "projects")
			if tok := strings.TrimSpace(opts.ResumeSessionID); tok != "" {
				for _, ss := range scanClaudeSessions(root, 40) {
					if strings.EqualFold(ss.SessionID, tok) || strings.EqualFold(ss.SessionFile, tok) {
						if ss.Title != "" {
							emit(Event{Kind: "session_title", Title: ss.Title, TitleAuthoritative: false})
						}
						break
					}
				}
			}
		}
		if hist := LoadLocalHistoryEntries("claude", opts.ResumeSessionID, opts.Cwd); len(hist) > 0 {
			emit(Event{Kind: "history", Entries: hist})
		}
	}
	emit(Event{Kind: "state", State: StateIdle})
	return nil
}

func (d *claudeDriver) SendPrompt(ctx context.Context, text string) error {
	return d.SendPromptWithImages(ctx, text, nil)
}

func (d *claudeDriver) SendPromptWithImages(ctx context.Context, text string, images []ImageBlock) error {
	d.emit(Event{Kind: "state", State: StateWorking})
	var content any = text
	if len(images) > 0 {
		var blocks []map[string]any
		var refs []string
		for _, ib := range images {
			if ib.DataBase64 != "" {
				mime := strings.TrimSpace(ib.MIMEType)
				if mime == "" {
					mime = "image/png"
				}
				blocks = append(blocks, map[string]any{
					"type": "image",
					"source": map[string]any{
						"type":       "base64",
						"media_type": mime,
						"data":       ib.DataBase64,
					},
				})
			} else if p := strings.TrimSpace(ib.Path); p != "" {
				refs = append(refs, "@"+p)
			}
		}
		msgText := text
		if len(refs) > 0 {
			msgText = strings.Join(refs, " ") + "\n" + msgText
		}
		if msgText != "" {
			blocks = append(blocks, map[string]any{"type": "text", "text": msgText})
		}
		if len(blocks) > 0 {
			content = blocks
		}
	}
	return d.wr.writeJSON(map[string]any{
		"type": "user",
		"message": map[string]any{
			"role":    "user",
			"content": content,
		},
	})
}

func (d *claudeDriver) RespondApproval(ctx context.Context, approvalID, optionID string, allow bool) error {
	d.mu.Lock()
	origInput := d.pendingInputs[approvalID]
	toolName := d.pendingTools[approvalID]
	delete(d.pendingInputs, approvalID)
	delete(d.pendingTools, approvalID)
	d.mu.Unlock()

	respBody := map[string]any{"behavior": "deny", "message": "User denied permission"}
	if allow {
		respBody = map[string]any{"behavior": "allow"}
		if origInput != nil {
			respBody["updatedInput"] = origInput
		}
		if strings.EqualFold(optionID, "allow_always") && toolName != "" {
			respBody["updatedPermissions"] = []map[string]any{
				{
					"type":        "addRules",
					"behavior":    "allow",
					"destination": "session",
					"rules": []map[string]any{
						{"toolName": toolName},
					},
				},
			}
		}
	}
	return d.wr.writeJSON(map[string]any{
		"type": "control_response",
		"response": map[string]any{
			"subtype":    "success",
			"request_id": approvalID,
			"response":   respBody,
		},
	})
}

func (d *claudeDriver) ListSessions(_ context.Context) ([]SavedSession, error) {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return nil, err
	}
	sessions := scanClaudeSessions(filepath.Join(home, ".claude", "projects"), 100)
	if d.opts.TargetID != "" {
		for i := range sessions {
			sessions[i].TargetID = d.opts.TargetID
		}
	}
	return sessions, nil
}

func (d *claudeDriver) Cancel(ctx context.Context) error {
	return d.wr.writeJSON(map[string]any{
		"type": "control_request",
		"request": map[string]any{
			"subtype": "interrupt",
		},
	})
}

func (d *claudeDriver) SetYolo(enabled bool) {
	d.mu.Lock()
	d.opts.Yolo = enabled
	d.mu.Unlock()
	if enabled {
		_ = d.SetMode(context.Background(), "bypassPermissions")
	} else {
		_ = d.SetMode(context.Background(), "default")
	}
}

func (d *claudeDriver) SetModel(ctx context.Context, model string) error {
	if model == "" {
		return nil
	}
	d.emit(Event{Kind: "model", Model: model})
	return d.SendPrompt(ctx, "/model "+model)
}

func (d *claudeDriver) SetThinking(ctx context.Context, level string) error {
	level = strings.TrimSpace(level)
	if level == "" {
		return nil
	}
	d.emit(Event{Kind: "thinking", ThinkingLevel: level})
	return d.SendPrompt(ctx, "/effort "+level)
}

func (d *claudeDriver) SetMode(_ context.Context, mode string) error {
	mode = strings.TrimSpace(mode)
	if mode == "" {
		return nil
	}
	d.mu.Lock()
	d.mode = mode
	d.opts.Yolo = (mode == "bypassPermissions")
	d.mu.Unlock()
	d.emit(Event{Kind: "mode", Mode: mode})
	return d.wr.writeJSON(map[string]any{
		"type":       "control_request",
		"request_id": fmt.Sprintf("cl-mode-%d", d.reqSeq.Add(1)),
		"request": map[string]any{
			"subtype": "set_permission_mode",
			"mode":    mode,
		},
	})
}

func (d *claudeDriver) SetFastMode(ctx context.Context, enabled bool) error {
	d.mu.Lock()
	changed := d.fastMode != enabled
	d.fastMode = enabled
	d.mu.Unlock()
	d.emit(Event{Kind: "fast_mode", FastMode: &enabled})
	if changed {
		return d.SendPrompt(ctx, "/fast")
	}
	return nil
}

func (d *claudeDriver) Compact(ctx context.Context) error      { return d.SendPrompt(ctx, "/compact") }
func (d *claudeDriver) ClearSession(ctx context.Context) error { return d.SendPrompt(ctx, "/clear") }

func (d *claudeDriver) Close() error {
	d.mu.Lock()
	d.closed = true
	d.mu.Unlock()
	return d.tr.Close()
}

func (d *claudeDriver) currentCwd() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.lastCwd
}

func (d *claudeDriver) emitCwdIfChanged(cwd string) {
	c := strings.TrimSpace(cwd)
	if c == "" {
		return
	}
	d.mu.Lock()
	changed := normalizeRuleCwd(c) != normalizeRuleCwd(d.lastCwd)
	if changed {
		d.lastCwd = c
	}
	d.mu.Unlock()
	if changed {
		d.emit(Event{Kind: "cwd", Cwd: c})
	}
}

func (d *claudeDriver) readLoop() {
	scanJSONLines(d.tr.Reader(), func(line []byte) {
		var m map[string]any
		if err := json.Unmarshal(line, &m); err != nil {
			return
		}
		typ := strVal(m, "type")
		switch typ {
		case "system":
			if sub := strings.ToLower(strVal(m, "subtype")); sub == "compact_boundary" || sub == "compacted" {
				d.emit(Event{Kind: "compacted", Text: "Context compacted"})
				return
			}
			if cwd := strVal(m, "cwd"); cwd != "" {
				d.emitCwdIfChanged(cwd)
			}
			if sid := strVal(m, "session_id"); sid != "" {
				d.emit(Event{Kind: "session_id", SessionID: sid})
			}
			if title := strVal(m, "customTitle", "title", "session_name", "name"); title != "" {
				d.emit(Event{Kind: "session_title", Title: title, TitleAuthoritative: true})
			}
			mdl := strVal(m, "model")
			if mdl != "" {
				d.emit(Event{Kind: "model", Model: mdl})
			}
			if rawCmds := sliceVal(m, "slash_commands"); len(rawCmds) > 0 {
				var cmds []SlashCommand
				for _, item := range rawCmds {
					if s, ok := item.(string); ok && s != "" {
						cmds = append(cmds, SlashCommand{Name: strings.TrimPrefix(s, "/"), Kind: "agent"})
					}
				}
				if len(cmds) > 0 {
					d.emit(Event{Kind: "commands", Commands: cmds})
				}
			}
			clModels := []ModelOption{
				{ID: "default", Name: "Default (Claude)"},
				{ID: "sonnet", Name: "Sonnet"},
				{ID: "opus", Name: "Opus"},
				{ID: "haiku", Name: "Haiku"},
			}
			if mdl != "" {
				if _, found := findModelOption(clModels, mdl); !found {
					clModels = append([]ModelOption{{ID: mdl, Name: mdl}}, clModels...)
				}
			}
			d.emit(Event{Kind: "models", Models: clModels})
			clModes := []ModeOption{
				{ID: "default", Name: "Default", Description: "Ask before edits and commands"},
				{ID: "acceptEdits", Name: "Accept Edits", Description: "Auto-approve file edits"},
				{ID: "plan", Name: "Plan", Description: "Read-only planning mode"},
				{ID: "bypassPermissions", Name: "Bypass", Description: "Skip all permission prompts"},
			}
			curMode := strVal(m, "permissionMode")
			if curMode == "" {
				if d.opts.Yolo {
					curMode = "bypassPermissions"
				} else {
					curMode = "default"
				}
			}
			d.mu.Lock()
			d.mode = curMode
			d.mu.Unlock()
			d.emit(Event{Kind: "mode", Mode: curMode, Modes: clModes})
			d.emit(Event{Kind: "thinking", ThinkingLevels: []string{"low", "medium", "high", "max"}})
			supFast := true
			fastOff := false
			d.emit(Event{Kind: "fast_mode", FastMode: &fastOff, SupportsFastMode: &supFast})

		case "custom-title":
			if title := strVal(m, "customTitle", "title"); title != "" {
				d.emit(Event{Kind: "session_title", Title: title, TitleAuthoritative: true})
			}

		case "summary":
			if title := strVal(m, "summary", "title"); title != "" {
				d.emit(Event{Kind: "session_title", Title: title, TitleAuthoritative: true})
			}

		case "stream_event":
			ev := mapVal(m, "event")
			if ev == nil {
				return
			}
			switch strVal(ev, "type") {
			case "content_block_delta":
				delta := mapVal(ev, "delta")
				if delta == nil {
					return
				}
				switch strVal(delta, "type") {
				case "text_delta":
					if t := strVal(delta, "text"); t != "" {
						d.emit(Event{Kind: "text_delta", Text: t})
					}
				case "thinking_delta":
					if t := strVal(delta, "thinking"); t != "" {
						d.emit(Event{Kind: "thought_delta", Text: t})
					}
				}
			}

		case "assistant":
			msg := mapVal(m, "message")
			if msg == nil {
				return
			}
			parentID := strVal(m, "parent_tool_use_id")
			if parentID == "" {
				if turnID := firstNonEmpty(strVal(m, "uuid"), strVal(msg, "id")); turnID != "" {
					d.mu.Lock()
					changed := d.curTurnID != turnID
					if changed {
						d.curTurnID = turnID
					}
					d.mu.Unlock()
					if changed {
						d.emit(Event{Kind: "turn_start", TurnID: turnID})
					}
				}
				if mdl := strVal(msg, "model"); mdl != "" {
					d.emit(Event{Kind: "model", Model: mdl})
				}
			}
			for _, blk := range sliceVal(msg, "content") {
				bm, ok := blk.(map[string]any)
				if !ok {
					continue
				}
				switch strVal(bm, "type") {
				case "text":
					if parentID != "" {
						if t := strVal(bm, "text"); t != "" {
							d.appendSubagentOutput(parentID, t)
						}
					}
				case "image":
					if parentID == "" {
						if ib := imageFromMap(bm); ib != nil {
							d.emit(Event{Kind: "image", Image: ib})
						}
					}
				case "tool_use":
					tid := strVal(bm, "id")
					name := strVal(bm, "name")
					det := formatPiArgs(bm["input"])
					if parentID != "" {
						d.upsertSubagentChildStep(parentID, tid, name, "running", det)
						continue
					}
					var cmdText, targetPath, toolCwd string
					if im, ok := bm["input"].(map[string]any); ok {
						cmdText = strVal(im, "command", "cmd")
						targetPath = strVal(im, "file_path", "path", "filePath")
						toolCwd = strVal(im, "cwd", "workdir", "working_directory")
						if toolCwd != "" {
							d.emitCwdIfChanged(toolCwd)
						}
						if tid != "" && cmdText != "" && isShellCommandTool(strings.ToLower(name)) {
							d.mu.Lock()
							d.pendingToolCmd[tid] = cmdText
							d.mu.Unlock()
						}
					}
					if isSubagentToolName(name) {
						rawMap, _ := bm["input"].(map[string]any)
						card := buildSubagentCardFromTool(tid, name, "running", det, rawMap)
						d.mu.Lock()
						d.subagents[tid] = &card
						d.mu.Unlock()
						d.emit(Event{Kind: "activity_upsert", Activity: &card})
						continue
					}
					d.emit(Event{
						Kind:       "tool_start",
						ToolID:     tid,
						ToolName:   name,
						ToolStatus: "running",
						ToolDetail: det,
						Command:    cmdText,
						TargetPath: targetPath,
						Cwd:        toolCwd,
					})
				}
			}

		case "user":
			msg := mapVal(m, "message")
			if msg == nil {
				return
			}
			parentID := strVal(m, "parent_tool_use_id")
			for _, blk := range sliceVal(msg, "content") {
				bm, ok := blk.(map[string]any)
				if !ok {
					continue
				}
				if strVal(bm, "type") == "tool_result" {
					tid := strVal(bm, "tool_use_id")
					st := "completed"
					if isErr, _ := bm["is_error"].(bool); isErr {
						st = "failed"
					}
					det := formatPiArgs(bm["content"])
					if parentID != "" {
						d.upsertSubagentChildStep(parentID, tid, "", normalizeActivityStatus(st), det)
						continue
					}
					d.mu.Lock()
					toolCmd := d.pendingToolCmd[tid]
					delete(d.pendingToolCmd, tid)
					prev, isSub := d.subagents[tid]
					if isSub {
						card := *cloneActivityCard(prev)
						card.Status = normalizeActivityStatus(st)
						if det != "" {
							card.Output = det
						}
						cp := *cloneActivityCard(&card)
						d.subagents[tid] = &cp
						d.mu.Unlock()
						d.emit(Event{Kind: "activity_upsert", Activity: &card})
						continue
					}
					d.mu.Unlock()
					var toolCwd string
					if st == "completed" && toolCmd != "" {
						if nextCwd := extractShellCdTarget(toolCmd, d.currentCwd(), true); nextCwd != "" {
							d.emitCwdIfChanged(nextCwd)
							toolCwd = nextCwd
						}
					}
					d.emit(Event{
						Kind:       "tool_end",
						ToolID:     tid,
						ToolStatus: st,
						ToolDetail: det,
						Cwd:        toolCwd,
					})
				}
			}

		case "control_request":
			reqID := strVal(m, "request_id")
			req := mapVal(m, "request")
			tool := strVal(req, "tool_name", "subtype")
			rawInput := req["input"]
			detail := formatPiArgs(rawInput)
			var cmdText, targetPath, diffText string
			reqCwd := strVal(req, "cwd", "workdir", "working_directory")
			if im, ok := rawInput.(map[string]any); ok {
				cmdText = strVal(im, "command", "cmd")
				targetPath = strVal(im, "file_path", "path", "filePath")
				if reqCwd == "" {
					reqCwd = strVal(im, "cwd", "workdir", "working_directory")
				}
				oldStr := strVal(im, "old_string", "oldText")
				newStr := strVal(im, "new_string", "newText")
				if oldStr != "" || newStr != "" {
					diffText = formatInlineDiff(targetPath, oldStr, newStr)
				}
			}
			if reqCwd != "" {
				d.emitCwdIfChanged(reqCwd)
			}
			d.mu.Lock()
			if d.pendingInputs != nil && rawInput != nil {
				d.pendingInputs[reqID] = rawInput
			}
			if d.pendingTools != nil && tool != "" {
				d.pendingTools[reqID] = tool
			}
			yolo := d.opts.Yolo
			d.mu.Unlock()
			if yolo {
				_ = d.RespondApproval(context.Background(), reqID, "allow", true)
				return
			}
			risk, destructive := ClassifyApprovalRisk(tool, tool, strings.Join([]string{cmdText, targetPath, detail}, " "))
			d.emit(Event{
				Kind:        "approval_request",
				ApprovalID:  reqID,
				ToolName:    tool,
				Text:        tool,
				ToolDetail:  detail,
				Command:     cmdText,
				TargetPath:  targetPath,
				DiffText:    diffText,
				Cwd:         reqCwd,
				RiskLevel:   risk,
				Destructive: destructive,
				Options: []ApprovalOption{
					{ID: "allow", Label: "Allow", Kind: "allow_once"},
					{ID: "allow_always", Label: "Allow Always", Kind: "allow_always"},
					{ID: "deny", Label: "Deny", Kind: "reject"},
				},
			})

		case "prompt_suggestion":
			if sug := strings.TrimSpace(strVal(m, "suggestion", "text", "prompt")); sug != "" {
				d.emit(Event{Kind: "prompt_suggestion", PromptSuggestion: sug})
			}

		case "result":
			d.mu.Lock()
			d.curTurnID = ""
			d.mu.Unlock()
			ctxWin := 0
			modelUsageCost := 0.0
			if mu := mapVal(m, "modelUsage"); mu != nil {
				for _, raw := range mu {
					if mm, ok := raw.(map[string]any); ok {
						if cw := intVal(mm, "contextWindow"); cw > ctxWin {
							ctxWin = cw
						}
						if c := floatVal(mm, "costUSD", "cost_usd", "totalCostUsd"); c > 0 {
							modelUsageCost += c
						}
					}
				}
			}
			if ctxWin == 0 {
				ctxWin = 200000
			}
			costUSD := floatVal(m, "total_cost_usd", "cost_usd", "costUSD", "totalCostUsd")
			if costUSD <= 0 {
				costUSD = modelUsageCost
			}
			u := mapVal(m, "usage")
			if u != nil || costUSD > 0 {
				inTok := intVal(u, "input_tokens")
				outTok := intVal(u, "output_tokens")
				cacheRead := intVal(u, "cache_read_input_tokens")
				cacheCreate := intVal(u, "cache_creation_input_tokens")
				ctxTok := inTok + cacheRead + cacheCreate
				cacheTTL := 0
				if cc := mapVal(u, "cache_creation"); cc != nil {
					if intVal(cc, "ephemeral_1h_input_tokens") > 0 {
						cacheTTL = 3600
					} else if intVal(cc, "ephemeral_5m_input_tokens") > 0 {
						cacheTTL = 300
					}
				}
				if cacheTTL == 0 {
					if intVal(u, "ephemeral_1h_input_tokens") > 0 {
						cacheTTL = 3600
					} else if intVal(u, "ephemeral_5m_input_tokens") > 0 {
						cacheTTL = 300
					}
				}
				d.emit(Event{
					Kind:            "usage",
					ContextWindow:   ctxWin,
					UsagePerTurn:    true,
					CacheTTLSeconds: cacheTTL,
					APIDurationMs:   int64(intVal(m, "duration_api_ms")),
					TurnDurationMs:  int64(intVal(m, "duration_ms")),
					Usage: &Usage{
						InputTokens:      inTok,
						OutputTokens:     outTok,
						ContextTokens:    ctxTok,
						CacheReadTokens:  cacheRead,
						CacheWriteTokens: cacheCreate,
						CostUSD:          costUSD,
					},
				})
			}
			if isErr, _ := m["is_error"].(bool); isErr {
				d.emit(Event{Kind: "error", Err: strVal(m, "result", "error")})
				return
			}
			d.emit(Event{Kind: "turn_done"})
		}
	})
	_ = d.tr.Wait()
	d.mu.Lock()
	closed := d.closed
	d.mu.Unlock()
	if !closed {
		d.emit(Event{Kind: "exited"})
	}
}

func (d *claudeDriver) upsertSubagentChildStep(parentID, childToolID, toolName, status, detail string) {
	d.mu.Lock()
	prev, ok := d.subagents[parentID]
	if !ok {
		prev = &ActivityCard{ID: "sub-" + parentID, Kind: "subagent", Title: "Subagent", Status: "running"}
		d.subagents[parentID] = prev
	}
	card := *cloneActivityCard(prev)
	label := toolName
	if label == "" {
		label = d.childToolParent[childToolID]
	} else if childToolID != "" {
		d.childToolParent[childToolID] = toolName
	}
	if label == "" {
		label = "step"
	}
	if detail != "" && len([]rune(detail)) > 80 {
		detail = string([]rune(detail)[:80]) + "…"
	}
	updated := false
	for i := range card.Steps {
		if childToolID != "" && strings.HasPrefix(card.Steps[i].Title, label) && card.Steps[i].Status == "running" {
			card.Steps[i].Status = status
			if detail != "" {
				card.Steps[i].Detail = detail
			}
			updated = true
			break
		}
	}
	if !updated {
		stTitle := label
		if detail != "" && status == "running" {
			stTitle = label + ": " + detail
		}
		card.Steps = append(card.Steps, WidgetStep{Title: stTitle, Status: status, Detail: detail})
	}
	cp := *cloneActivityCard(&card)
	d.subagents[parentID] = &cp
	d.mu.Unlock()
	d.emit(Event{Kind: "activity_upsert", Activity: &card})
}

func (d *claudeDriver) appendSubagentOutput(parentID, text string) {
	d.mu.Lock()
	prev, ok := d.subagents[parentID]
	if !ok {
		d.mu.Unlock()
		return
	}
	card := *cloneActivityCard(prev)
	if card.Output != "" {
		card.Output += "\n"
	}
	card.Output += text
	cp := *cloneActivityCard(&card)
	d.subagents[parentID] = &cp
	d.mu.Unlock()
	d.emit(Event{Kind: "activity_upsert", Activity: &card})
}
