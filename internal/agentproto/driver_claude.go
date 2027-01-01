package agentproto

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	claudeMaxSubagentTailB    = 256 * 1024
	claudeMaxSubagentLineB    = 1024 * 1024
	claudeMaxSubagentMessages = 200
)

type claudePendingQuestion struct {
	rawInput  map[string]any
	questions []UserQuestion
}

type claudeDriver struct {
	tr               Transport
	wr               *lineWriter
	opts             SessionOpts
	emit             func(Event)
	mu               sync.Mutex
	closed           bool
	mode             string
	fastMode         bool
	reqSeq           atomic.Int64
	initReqID        string
	modelReqIDs      map[string]string
	ctrlReqIDs       map[string]string
	streamedText     bool
	pendingInputs    map[string]any
	pendingTools     map[string]string
	pendingToolCmd   map[string]string
	pendingQuestions map[string]claudePendingQuestion
	subagents        map[string]*ActivityCard
	childToolParent    map[string]string
	lastCwd            string
	curTurnID          string
	sessionID          string
	claudeProjectsRoot string
	forkSpawn          func(ctx context.Context, opts SessionOpts) (Transport, error)
}

var (
	_ ForkDriver     = (*claudeDriver)(nil)
	_ SubagentDriver = (*claudeDriver)(nil)
)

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
			Fork:            true,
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
	d.pendingQuestions = map[string]claudePendingQuestion{}
	d.modelReqIDs = map[string]string{}
	d.ctrlReqIDs = map[string]string{}
	d.subagents = map[string]*ActivityCard{}
	d.childToolParent = map[string]string{}
	d.lastCwd = strings.TrimSpace(opts.Cwd)
	if rid := strings.TrimSpace(opts.ResumeSessionID); rid != "" {
		d.sessionID = rid
	}
	d.initReqID = fmt.Sprintf("cl-init-%d", d.reqSeq.Add(1))
	go d.readLoop()
	go d.sendInitialize(d.initReqID)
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

func (d *claudeDriver) sendInitialize(reqID string) {
	d.mu.Lock()
	closed := d.closed
	d.mu.Unlock()
	if closed || d.wr == nil {
		return
	}
	_ = d.wr.writeJSON(map[string]any{
		"type":       "control_request",
		"request_id": reqID,
		"request": map[string]any{
			"subtype": "initialize",
		},
	})
}

func (d *claudeDriver) SendPrompt(ctx context.Context, text string) error {
	return d.SendPromptWithImages(ctx, text, nil)
}

func (d *claudeDriver) SendPromptWithImages(ctx context.Context, text string, images []ImageBlock) error {
	d.mu.Lock()
	d.streamedText = false
	d.mu.Unlock()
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

func (d *claudeDriver) RespondQuestions(_ context.Context, approvalID string, answers map[string][]string, submitted bool) error {
	d.mu.Lock()
	pq, ok := d.pendingQuestions[approvalID]
	delete(d.pendingQuestions, approvalID)
	delete(d.pendingInputs, approvalID)
	delete(d.pendingTools, approvalID)
	d.mu.Unlock()
	if !ok {
		return fmt.Errorf("unknown claude question id %q", approvalID)
	}
	var respBody map[string]any
	if !submitted {
		respBody = map[string]any{"behavior": "deny", "message": "User cancelled question"}
	} else {
		updated := make(map[string]any, len(pq.rawInput)+1)
		for k, v := range pq.rawInput {
			updated[k] = v
		}
		ansMap := make(map[string]string, len(pq.questions))
		for _, q := range pq.questions {
			var cleanVals []string
			for _, v := range answers[q.ID] {
				if tv := strings.TrimSpace(v); tv != "" {
					cleanVals = append(cleanVals, tv)
				}
			}
			key := firstNonEmpty(q.Question, q.ID)
			if len(cleanVals) > 0 {
				ansMap[key] = strings.Join(cleanVals, ", ")
			}
		}
		updated["answers"] = ansMap
		respBody = map[string]any{"behavior": "allow", "updatedInput": updated}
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
	reqID := fmt.Sprintf("cl-int-%d", d.reqSeq.Add(1))
	d.mu.Lock()
	if d.ctrlReqIDs != nil {
		d.ctrlReqIDs[reqID] = "interrupt"
	}
	d.mu.Unlock()
	return d.wr.writeJSON(map[string]any{
		"type":       "control_request",
		"request_id": reqID,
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
	model = strings.TrimSpace(model)
	if model == "" {
		return nil
	}
	reqID := fmt.Sprintf("cl-model-%d", d.reqSeq.Add(1))
	d.mu.Lock()
	if d.modelReqIDs != nil {
		d.modelReqIDs[reqID] = model
	}
	d.mu.Unlock()
	d.emit(Event{Kind: "model", Model: model})
	return d.wr.writeJSON(map[string]any{
		"type":       "control_request",
		"request_id": reqID,
		"request": map[string]any{
			"subtype": "set_model",
			"model":   model,
		},
	})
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
	reqID := fmt.Sprintf("cl-mode-%d", d.reqSeq.Add(1))
	d.mu.Lock()
	d.mode = mode
	d.opts.Yolo = (mode == "bypassPermissions")
	if d.ctrlReqIDs != nil {
		d.ctrlReqIDs[reqID] = "set_permission_mode"
	}
	d.mu.Unlock()
	d.emit(Event{Kind: "mode", Mode: mode})
	return d.wr.writeJSON(map[string]any{
		"type":       "control_request",
		"request_id": reqID,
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
		case "control_response":
			resp := mapVal(m, "response")
			if resp == nil {
				return
			}
			reqID := strVal(resp, "request_id")
			sub := strings.ToLower(strVal(resp, "subtype"))
			d.mu.Lock()
			isInit := reqID != "" && reqID == d.initReqID
			_, isModelReq := d.modelReqIDs[reqID]
			if isModelReq {
				delete(d.modelReqIDs, reqID)
			}
			_, isCtrlReq := d.ctrlReqIDs[reqID]
			if isCtrlReq {
				delete(d.ctrlReqIDs, reqID)
			}
			d.mu.Unlock()
			if sub == "error" {
				if !isInit {
					if errMsg := firstNonEmpty(strVal(resp, "error", "message"), "claude control request failed"); errMsg != "" {
						d.emit(Event{Kind: "error", Err: errMsg})
					}
				}
				return
			}
			body := mapVal(resp, "response")
			if isInit && body != nil {
				if rawCmds := sliceVal(body, "commands"); len(rawCmds) > 0 {
					var cmds []SlashCommand
					for _, item := range rawCmds {
						switch cv := item.(type) {
						case string:
							if cv != "" {
								cmds = append(cmds, SlashCommand{Name: strings.TrimPrefix(cv, "/"), Kind: "agent"})
							}
						case map[string]any:
							name := strings.TrimPrefix(strVal(cv, "name"), "/")
							if name != "" {
								cmds = append(cmds, SlashCommand{
									Name:        name,
									Description: strVal(cv, "description"),
									ArgsHint:    strVal(cv, "argumentHint", "hint"),
									Kind:        "agent",
								})
							}
						}
					}
					if len(cmds) > 0 {
						d.emit(Event{Kind: "commands", Commands: cmds})
					}
				}
				var clModels []ModelOption
				var thinkingLevels []string
				supFast := false
				for _, item := range sliceVal(body, "models") {
					mm, ok := item.(map[string]any)
					if !ok {
						continue
					}
					id := firstNonEmpty(strVal(mm, "value", "id"), strVal(mm, "resolvedModel"))
					if id == "" {
						continue
					}
					name := firstNonEmpty(strVal(mm, "displayName", "name"), strVal(mm, "resolvedModel"), id)
					var effs []string
					for _, rawE := range sliceVal(mm, "supportedEffortLevels") {
						if es, ok := rawE.(string); ok && strings.TrimSpace(es) != "" {
							effs = append(effs, strings.TrimSpace(es))
						}
					}
					if len(effs) > len(thinkingLevels) {
						thinkingLevels = effs
					}
					if sf, _ := mm["supportsFastMode"].(bool); sf {
						supFast = true
					}
					clModels = append(clModels, ModelOption{
						ID:             id,
						Name:           name,
						ThinkingLevels: effs,
					})
				}
				if len(clModels) > 0 {
					d.emit(Event{Kind: "models", Models: clModels})
				}
				if len(thinkingLevels) == 0 {
					thinkingLevels = []string{"low", "medium", "high", "xhigh", "max"}
				}
				d.emit(Event{Kind: "thinking", ThinkingLevels: thinkingLevels})
				curMode := strVal(body, "current_permission_mode")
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
				d.emit(Event{Kind: "mode", Mode: curMode, Modes: defaultClaudeModes()})
				if body["fast_mode_state"] != nil || supFast {
					fastOn := strings.EqualFold(strVal(body, "fast_mode_state"), "on")
					sup := true
					d.mu.Lock()
					d.fastMode = fastOn
					d.mu.Unlock()
					d.emit(Event{Kind: "fast_mode", FastMode: &fastOn, SupportsFastMode: &sup})
				}
				return
			}
			if isModelReq && body != nil {
				if mdl := strVal(body, "model"); mdl != "" {
					d.emit(Event{Kind: "model", Model: mdl})
				}
			}

		case "system":
			sub := strings.ToLower(strVal(m, "subtype"))
			if sub == "compact_boundary" || sub == "compacted" {
				d.emit(Event{Kind: "compacted", Text: "Context compacted"})
				return
			}
			if cwd := strVal(m, "cwd"); cwd != "" {
				d.emitCwdIfChanged(cwd)
			}
			if sid := strVal(m, "session_id"); sid != "" {
				d.mu.Lock()
				d.sessionID = sid
				d.mu.Unlock()
				d.emit(Event{Kind: "session_id", SessionID: sid})
			}
			if title := strVal(m, "customTitle", "title", "session_name", "name"); title != "" {
				d.emit(Event{Kind: "session_title", Title: title, TitleAuthoritative: true})
			}
			// Status / ack frames only carry partial updates; never wipe models, commands, or fast_mode.
			if sub != "" && sub != "init" {
				if pm := strVal(m, "permissionMode"); pm != "" {
					d.mu.Lock()
					d.mode = pm
					d.mu.Unlock()
					d.emit(Event{Kind: "mode", Mode: pm})
				}
				return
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
			d.emit(Event{Kind: "mode", Mode: curMode, Modes: defaultClaudeModes()})
			d.emit(Event{Kind: "thinking", ThinkingLevels: []string{"low", "medium", "high", "xhigh", "max"}})
			supFast := true
			fastOff := strings.EqualFold(strVal(m, "fast_mode_state"), "on")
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
			case "message_start":
				d.mu.Lock()
				d.streamedText = false
				d.mu.Unlock()
			case "content_block_delta":
				delta := mapVal(ev, "delta")
				if delta == nil {
					return
				}
				switch strVal(delta, "type") {
				case "text_delta":
					if t := strVal(delta, "text"); t != "" {
						d.mu.Lock()
						d.streamedText = true
						d.mu.Unlock()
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
				if mdl := strVal(msg, "model"); mdl != "" && mdl != "<synthetic>" {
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
					} else {
						isAPIErr, _ := m["is_api_error_message"].(bool)
						d.mu.Lock()
						alreadyStreamed := d.streamedText
						d.mu.Unlock()
						if !isAPIErr && !alreadyStreamed {
							if t := strVal(bm, "text"); t != "" {
								d.emit(Event{Kind: "text_delta", Text: t})
							}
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
							if aid := extractClaudeAgentID(det); aid != "" && !slices.Contains(card.ThreadIDs, aid) {
								card.ThreadIDs = append([]string{aid}, card.ThreadIDs...)
							}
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
			sub := strings.ToLower(strVal(req, "subtype"))
			tool := strVal(req, "tool_name")
			if tool == "" {
				if sub == "" || sub == "can_use_tool" {
					return
				}
				tool = sub
			}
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
			if strings.EqualFold(tool, "AskUserQuestion") {
				if im, ok := rawInput.(map[string]any); ok {
					var qs []UserQuestion
					for idx, rq := range sliceVal(im, "questions") {
						qm, ok := rq.(map[string]any)
						if !ok {
							continue
						}
						qText := strVal(qm, "question")
						hdr := strVal(qm, "header")
						qid := firstNonEmpty(strVal(qm, "id"), qText, fmt.Sprintf("q%d", idx+1))
						multi, _ := qm["multiSelect"].(bool)
						if !multi {
							multi, _ = qm["multi_select"].(bool)
						}
						var qOpts []QuestionOption
						for _, ro := range sliceVal(qm, "options") {
							if om, ok := ro.(map[string]any); ok {
								lbl := strVal(om, "label", "title")
								if lbl != "" {
									qOpts = append(qOpts, QuestionOption{
										ID:          lbl,
										Label:       lbl,
										Description: strVal(om, "description"),
									})
								}
							}
						}
						qs = append(qs, UserQuestion{
							ID:          qid,
							Header:      hdr,
							Question:    qText,
							Options:     qOpts,
							MultiSelect: multi,
							AllowOther:  true,
						})
					}
					if len(qs) > 0 {
						d.mu.Lock()
						if d.pendingQuestions == nil {
							d.pendingQuestions = map[string]claudePendingQuestion{}
						}
						d.pendingQuestions[reqID] = claudePendingQuestion{rawInput: im, questions: qs}
						d.mu.Unlock()
						d.emit(Event{
							Kind:       "approval_request",
							ApprovalID: reqID,
							ToolName:   "AskUserQuestion",
							Text:       firstNonEmpty(qs[0].Header, qs[0].Question, "AskUserQuestion"),
							Cwd:        reqCwd,
							RiskLevel:  RiskLow,
							Questions:  qs,
						})
						return
					}
				}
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
			d.streamedText = false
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
	waitErr := d.tr.Wait()
	d.mu.Lock()
	closed := d.closed
	d.mu.Unlock()
	if !closed {
		if waitErr != nil {
			d.emit(Event{Kind: "error", Err: transportClosedErr(d.tr, "claude exited").Error()})
		}
		d.emit(Event{Kind: "exited"})
	}
}

func defaultClaudeModes() []ModeOption {
	return []ModeOption{
		{ID: "default", Name: "Default", Description: "Ask before edits and commands"},
		{ID: "acceptEdits", Name: "Accept Edits", Description: "Auto-approve file edits"},
		{ID: "plan", Name: "Plan", Description: "Read-only planning mode"},
		{ID: "bypassPermissions", Name: "Bypass", Description: "Skip all permission prompts"},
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

func buildClaudeForkOpts(base SessionOpts, baseSessionID string, ephemeral bool) SessionOpts {
	forkOpts := base
	forkOpts.ContinueLatest = false
	forkOpts.ResumeSessionID = strings.TrimSpace(baseSessionID)
	args := slices.Clone(base.Agent.StructuredArgs)
	if len(args) == 0 {
		args = []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose"}
	}
	if !slices.Contains(args, "--fork-session") {
		args = append(args, "--fork-session")
	}
	if ephemeral && !slices.Contains(args, "--no-session-persistence") {
		args = append(args, "--no-session-persistence")
	}
	forkOpts.Agent.StructuredArgs = args
	if len(forkOpts.Agent.StructuredFlags.ResumeFlag) == 0 {
		forkOpts.Agent.StructuredFlags.ResumeFlag = []string{"--resume"}
	}
	return forkOpts
}

func buildClaudeForkArgv(base SessionOpts, baseSessionID string, ephemeral bool) []string {
	return BuildStructuredCommand(buildClaudeForkOpts(base, baseSessionID, ephemeral))
}

func (d *claudeDriver) ForkSession(ctx context.Context, _ string, ephemeral bool) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	d.mu.Lock()
	baseSID := strings.TrimSpace(d.sessionID)
	if baseSID == "" {
		baseSID = strings.TrimSpace(d.opts.ResumeSessionID)
	}
	opts := d.opts
	spawnFn := d.forkSpawn
	d.mu.Unlock()
	if baseSID == "" {
		return "", fmt.Errorf("claude session id not initialized")
	}
	forkOpts := buildClaudeForkOpts(opts, baseSID, ephemeral)
	if spawnFn == nil {
		spawnFn = SpawnTransport
	}
	tr, err := spawnFn(ctx, forkOpts)
	if err != nil {
		return "", fmt.Errorf("claude fork spawn: %w", err)
	}
	defer func() { _ = tr.Close() }()

	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = tr.Close()
		case <-done:
		}
	}()
	defer close(done)

	wr := &lineWriter{w: tr.Writer()}
	_ = wr.writeJSON(map[string]any{
		"type":       "control_request",
		"request_id": fmt.Sprintf("cl-fork-init-%d", d.reqSeq.Add(1)),
		"request":    map[string]any{"subtype": "initialize"},
	})

	newSID := ""
	var forkErr string
	scanJSONLines(tr.Reader(), func(line []byte) {
		if newSID != "" {
			return
		}
		var m map[string]any
		if json.Unmarshal(line, &m) != nil {
			return
		}
		if sid := strings.TrimSpace(strVal(m, "session_id", "sessionId")); sid != "" {
			if sid != baseSID || strings.EqualFold(strVal(m, "subtype"), "init") {
				newSID = sid
				_ = tr.Close()
				return
			}
		}
		if strings.EqualFold(strVal(m, "type"), "control_response") {
			if resp := mapVal(m, "response"); resp != nil {
				if strings.EqualFold(strVal(resp, "subtype"), "error") {
					forkErr = firstNonEmpty(strVal(resp, "error", "message"), "claude fork failed")
					_ = tr.Close()
					return
				}
				if body := mapVal(resp, "response"); body != nil {
					if sid := strings.TrimSpace(strVal(body, "session_id", "sessionId")); sid != "" {
						newSID = sid
						_ = tr.Close()
						return
					}
				}
			}
		}
		if isErr, _ := m["is_error"].(bool); isErr {
			forkErr = firstNonEmpty(strVal(m, "result", "error"), "claude fork failed")
			_ = tr.Close()
		}
	})
	if newSID != "" {
		return newSID, nil
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if forkErr != "" {
		return "", fmt.Errorf("%s", forkErr)
	}
	return "", fmt.Errorf("claude fork exited without returning a new session id")
}

func (d *claudeDriver) ReadSubagentThread(_ context.Context, threadID string) ([]SideMessage, error) {
	id := strings.TrimSpace(threadID)
	if id == "" {
		return nil, fmt.Errorf("missing claude subagent thread id")
	}
	candidates := []string{id}
	d.mu.Lock()
	root := strings.TrimSpace(d.claudeProjectsRoot)
	curSID := strings.TrimSpace(d.sessionID)
	for k, card := range d.subagents {
		if card == nil {
			continue
		}
		if k == id || card.ID == id || "sub-"+k == id {
			for _, tid := range card.ThreadIDs {
				if t := strings.TrimSpace(tid); t != "" && !slices.Contains(candidates, t) {
					candidates = append(candidates, t)
				}
			}
		}
	}
	d.mu.Unlock()
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil || strings.TrimSpace(home) == "" {
			return nil, fmt.Errorf("cannot resolve user home for claude subagents")
		}
		root = filepath.Join(home, ".claude", "projects")
	}
	var validIDs []string
	for _, c := range candidates {
		if !strings.ContainsAny(c, `/\`) && !strings.Contains(c, "..") {
			validIDs = append(validIDs, c)
		}
	}
	if len(validIDs) == 0 {
		return nil, fmt.Errorf("invalid claude subagent thread id %q", id)
	}
	path := findClaudeSubagentFile(root, curSID, validIDs)
	if path == "" {
		return nil, fmt.Errorf("claude subagent transcript not found for %s", id)
	}
	return readClaudeSubagentTail(path)
}

func (d *claudeDriver) SendSubagentTurn(_ context.Context, _ string, _ string, _ func(string)) (string, error) {
	return "", fmt.Errorf("direct follow-up turns to claude subagents are not supported")
}

func extractClaudeAgentID(detail string) string {
	s := strings.TrimSpace(detail)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "{") {
		var m map[string]any
		if json.Unmarshal([]byte(s), &m) == nil {
			if id := strVal(m, "agentId", "agent_id"); id != "" {
				return id
			}
		}
	}
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimSpace(line)
		low := strings.ToLower(t)
		if strings.HasPrefix(low, "agentid:") || strings.HasPrefix(low, "agent_id:") {
			if _, after, ok := strings.Cut(t, ":"); ok {
				return strings.Trim(strings.TrimSpace(after), `"'`)
			}
		}
	}
	return ""
}

func findClaudeSubagentFile(projectsRoot, sessionID string, ids []string) string {
	if projectsRoot == "" || len(ids) == 0 {
		return ""
	}
	type match struct {
		path  string
		mod   time.Time
		exact bool
	}
	var matches []match
	matchName := func(base string) (ok, exact bool) {
		low := strings.ToLower(base)
		if !strings.HasSuffix(low, ".jsonl") {
			return false, false
		}
		stem := strings.TrimSuffix(low, ".jsonl")
		for _, id := range ids {
			idl := strings.ToLower(id)
			if stem == idl || stem == "agent-"+idl {
				return true, true
			}
			if strings.Contains(stem, idl) {
				ok = true
			}
		}
		return ok, false
	}
	scanSubDir := func(subDir string) {
		entries, err := os.ReadDir(subDir)
		if err != nil {
			return
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			ok, exact := matchName(e.Name())
			if !ok {
				continue
			}
			info, err := e.Info()
			if err != nil {
				continue
			}
			matches = append(matches, match{
				path:  filepath.Join(subDir, e.Name()),
				mod:   info.ModTime(),
				exact: exact,
			})
		}
	}
	projEntries, err := os.ReadDir(projectsRoot)
	if err != nil {
		return ""
	}
	const maxProjects = 120
	const maxSessionsPerProject = 120
	if len(projEntries) > maxProjects {
		projEntries = projEntries[:maxProjects]
	}
	if sessionID != "" {
		for _, pe := range projEntries {
			if !pe.IsDir() {
				continue
			}
			scanSubDir(filepath.Join(projectsRoot, pe.Name(), sessionID, "subagents"))
		}
	}
	if len(matches) == 0 {
		for _, pe := range projEntries {
			if !pe.IsDir() {
				continue
			}
			pdir := filepath.Join(projectsRoot, pe.Name())
			sessEntries, err := os.ReadDir(pdir)
			if err != nil {
				continue
			}
			if len(sessEntries) > maxSessionsPerProject {
				sessEntries = sessEntries[:maxSessionsPerProject]
			}
			for _, se := range sessEntries {
				if !se.IsDir() {
					continue
				}
				scanSubDir(filepath.Join(pdir, se.Name(), "subagents"))
			}
		}
	}
	if len(matches) == 0 {
		return ""
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].exact != matches[j].exact {
			return matches[i].exact
		}
		return matches[i].mod.After(matches[j].mod)
	})
	return matches[0].path
}

func readClaudeSubagentTail(path string) ([]SideMessage, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	skipFirst := false
	if fi.Size() > claudeMaxSubagentTailB {
		if _, err := f.Seek(fi.Size()-claudeMaxSubagentTailB, io.SeekStart); err == nil {
			skipFirst = true
		}
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 16*1024), claudeMaxSubagentLineB)
	var msgs []SideMessage
	toolIdx := map[string]int{}
	seq := 0
	nextID := func(pfx string) string {
		seq++
		return fmt.Sprintf("%s-%d", pfx, seq)
	}
	first := true
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if first && skipFirst {
			first = false
			continue
		}
		first = false
		if line == "" || line[0] != '{' {
			continue
		}
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) != nil {
			continue
		}
		msg := mapVal(m, "message")
		if msg == nil {
			continue
		}
		ts := parseEntryTimestamp(m["timestamp"])
		if ts.IsZero() {
			ts = parseEntryTimestamp(msg["timestamp"])
		}
		switch strVal(m, "type") {
		case "user":
			if s, ok := msg["content"].(string); ok {
				if t := strings.TrimSpace(s); t != "" {
					msgs = append(msgs, SideMessage{ID: nextID("usr"), Role: "user", Text: t, CreatedAt: ts})
				}
				continue
			}
			var userText strings.Builder
			for _, raw := range sliceVal(msg, "content") {
				bm, ok := raw.(map[string]any)
				if !ok {
					continue
				}
				switch strVal(bm, "type") {
				case "text":
					if t := strings.TrimSpace(strVal(bm, "text")); t != "" {
						if userText.Len() > 0 {
							userText.WriteByte('\n')
						}
						userText.WriteString(t)
					}
				case "tool_result":
					tid := strVal(bm, "tool_use_id")
					isErr, _ := bm["is_error"].(bool)
					st := "done"
					if isErr {
						st = "error"
					}
					if idx, ok := toolIdx[tid]; ok && idx >= 0 && idx < len(msgs) {
						msgs[idx].Status = st
					}
				}
			}
			if userText.Len() > 0 {
				msgs = append(msgs, SideMessage{ID: nextID("usr"), Role: "user", Text: userText.String(), CreatedAt: ts})
			}
		case "assistant":
			if s, ok := msg["content"].(string); ok {
				if t := strings.TrimSpace(s); t != "" {
					msgs = append(msgs, SideMessage{ID: nextID("ast"), Role: "assistant", Text: t, CreatedAt: ts})
				}
				continue
			}
			var astText strings.Builder
			for _, raw := range sliceVal(msg, "content") {
				bm, ok := raw.(map[string]any)
				if !ok {
					continue
				}
				switch strVal(bm, "type") {
				case "text":
					if t := strVal(bm, "text"); t != "" {
						astText.WriteString(t)
					}
				case "tool_use":
					tid := strVal(bm, "id")
					tname := strVal(bm, "name")
					det := extractTextPreview(bm["input"], 160)
					lbl := tname
					if det != "" {
						lbl = tname + ": " + det
					}
					idx := len(msgs)
					msgs = append(msgs, SideMessage{
						ID:        firstNonEmpty(tid, nextID("tool")),
						Role:      "tool",
						ToolName:  tname,
						Text:      lbl,
						Status:    "running",
						CreatedAt: ts,
					})
					if tid != "" {
						toolIdx[tid] = idx
					}
				}
			}
			if t := strings.TrimSpace(astText.String()); t != "" {
				msgs = append(msgs, SideMessage{ID: nextID("ast"), Role: "assistant", Text: t, CreatedAt: ts})
			}
		}
	}
	if len(msgs) > claudeMaxSubagentMessages {
		msgs = msgs[len(msgs)-claudeMaxSubagentMessages:]
	}
	return msgs, nil
}
