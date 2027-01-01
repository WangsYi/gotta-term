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
	"time"
)

type piPendingUI struct {
	method string
}

type piDriver struct {
	tr     Transport
	wr     *lineWriter
	opts   SessionOpts
	emit   func(Event)
	nextID atomic.Int64

	mu              sync.Mutex
	ready           chan struct{}
	readyOnce       sync.Once
	initOK          bool
	startErr        error
	closed          bool
	availableModels []ModelOption
	currentProvider string
	pendingHint     map[string]string
	pendingToolCmd  map[string]string
	pendingUI       map[string]piPendingUI
	pendingRPC      map[string]chan map[string]any
	sessionID       string
	lastCwd         string
	sawAgentEnd     bool
	lastTurnErr     string
}

var (
	_ ForkDriver  = (*piDriver)(nil)
	_ ShellDriver = (*piDriver)(nil)
)

func init() {
	RegisterProtocol(ProtocolSpec{
		ID:    "pi-rpc",
		Badge: "Pi RPC",
		Capabilities: Capabilities{
			Permission:          PermissionNone,
			Models:              true,
			Thinking:            true,
			Modes:               true,
			MultimodalImage:     true,
			Compact:             true,
			Clear:               true,
			ListSessions:        true,
			Resume:              true,
			Fork:                true,
			ShellCmd:            true,
			Rename:              true,
			ModelsTrackThinking: true,
			Steer:               true,
			Subagents:           true,
			SubagentInspect:     true,
		},
		NewDriver: func() Driver { return &piDriver{} },
	})
	RegisterSessionScanner("pi", func(home string) []SavedSession {
		return scanPiSessions(filepath.Join(home, ".pi", "agent", "sessions"), 80)
	})
}

func (d *piDriver) Name() string { return "Pi RPC" }

func (d *piDriver) Start(ctx context.Context, tr Transport, opts SessionOpts, emit func(Event)) error {
	d.tr = tr
	d.wr = &lineWriter{w: tr.Writer()}
	d.opts = opts
	d.emit = emit
	readyCh := make(chan struct{})
	d.ready = readyCh
	d.pendingHint = map[string]string{}
	d.pendingToolCmd = map[string]string{}
	d.pendingUI = map[string]piPendingUI{}
	d.pendingRPC = map[string]chan map[string]any{}
	d.lastCwd = strings.TrimSpace(opts.Cwd)

	go d.readLoop()

	if err := d.wr.writeJSON(map[string]any{
		"id":   "init-state",
		"type": "get_state",
	}); err != nil {
		return err
	}
	_ = d.wr.writeJSON(map[string]any{"id": "init-models", "type": "get_available_models"})
	_ = d.wr.writeJSON(map[string]any{"id": "init-commands", "type": "get_commands"})
	_ = d.wr.writeJSON(map[string]any{"id": "init-messages", "type": "get_messages"})
	_ = d.wr.writeJSON(map[string]any{"id": "init-stats", "type": "get_session_stats"})

	select {
	case <-readyCh:
		d.mu.Lock()
		serr := d.startErr
		ok := d.initOK
		d.mu.Unlock()
		if serr != nil {
			return serr
		}
		if !ok {
			return fmt.Errorf("pi rpc exited before completing initialization")
		}
		emit(Event{Kind: "state", State: StateIdle})
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (d *piDriver) SendPrompt(ctx context.Context, text string) error {
	return d.SendPromptWithImages(ctx, text, nil)
}

func (d *piDriver) SendPromptWithImages(ctx context.Context, text string, images []ImageBlock) error {
	return d.sendPromptKind("prompt", text, images)
}

func (d *piDriver) SendSteer(ctx context.Context, text string, images []ImageBlock) error {
	return d.sendPromptKind("steer", text, images)
}

func (d *piDriver) sendPromptKind(kind, text string, images []ImageBlock) error {
	id := fmt.Sprintf("p-%d", d.nextID.Add(1))
	d.emit(Event{Kind: "state", State: StateWorking})
	payload := map[string]any{
		"id":      id,
		"type":    kind,
		"message": text,
	}
	if len(images) > 0 {
		var imgs []map[string]any
		var refs []string
		for _, ib := range images {
			if ib.DataBase64 != "" {
				mime := strings.TrimSpace(ib.MIMEType)
				if mime == "" {
					mime = "image/png"
				}
				imgs = append(imgs, map[string]any{
					"type":     "image",
					"data":     ib.DataBase64,
					"mimeType": mime,
				})
			} else if p := strings.TrimSpace(ib.Path); p != "" {
				refs = append(refs, "@"+p)
			}
		}
		if len(imgs) > 0 {
			payload["images"] = imgs
		}
		if len(refs) > 0 {
			payload["message"] = strings.Join(refs, " ") + "\n" + text
		}
	}
	return d.wr.writeJSON(payload)
}

func (d *piDriver) RespondQuestions(_ context.Context, approvalID string, answers map[string][]string, submitted bool) error {
	d.mu.Lock()
	pu := d.pendingUI[approvalID]
	delete(d.pendingUI, approvalID)
	d.mu.Unlock()
	if !submitted {
		return d.wr.writeJSON(map[string]any{
			"type":      "extension_ui_response",
			"id":        approvalID,
			"cancelled": true,
		})
	}
	var rawVals []string
	if vs := answers["value"]; len(vs) > 0 {
		rawVals = vs
	} else {
		for _, vs := range answers {
			if len(vs) > 0 {
				rawVals = vs
				break
			}
		}
	}
	var clean []string
	for _, v := range rawVals {
		if tv := strings.TrimSpace(v); tv != "" {
			clean = append(clean, tv)
		}
	}
	sep := ", "
	if pu.method == "editor" {
		sep = "\n"
	}
	val := strings.Join(clean, sep)
	if pu.method == "confirm" {
		lv := strings.ToLower(val)
		return d.wr.writeJSON(map[string]any{
			"type":      "extension_ui_response",
			"id":        approvalID,
			"confirmed": lv != "deny" && lv != "false" && lv != "no",
		})
	}
	return d.wr.writeJSON(map[string]any{
		"type":  "extension_ui_response",
		"id":    approvalID,
		"value": val,
	})
}

func (d *piDriver) RespondApproval(ctx context.Context, approvalID, optionID string, allow bool) error {
	d.mu.Lock()
	delete(d.pendingUI, approvalID)
	d.mu.Unlock()
	resp := map[string]any{
		"type":      "extension_ui_response",
		"id":        approvalID,
		"confirmed": allow,
	}
	if optionID != "" {
		resp["value"] = optionID
	}
	return d.wr.writeJSON(resp)
}

func (d *piDriver) Cancel(ctx context.Context) error {
	id := fmt.Sprintf("c-%d", d.nextID.Add(1))
	return d.wr.writeJSON(map[string]any{
		"id":   id,
		"type": "abort",
	})
}

func (d *piDriver) SetYolo(enabled bool) {
	d.mu.Lock()
	d.opts.Yolo = enabled
	d.mu.Unlock()
}

func (d *piDriver) SetModel(_ context.Context, model string) error {
	model = strings.TrimSpace(model)
	if model == "" {
		return nil
	}
	d.mu.Lock()
	models := cloneModelOptions(d.availableModels)
	curProv := d.currentProvider
	d.mu.Unlock()

	prov, mid := "", model
	if opt, ok := findModelOption(models, model); ok {
		prov = opt.Provider
		if p, after, has := strings.Cut(opt.ID, "/"); has {
			if prov == "" {
				prov = p
			}
			mid = after
		} else {
			mid = opt.ID
		}
	} else if p, after, has := strings.Cut(model, "/"); has {
		prov, mid = p, after
	} else {
		prov = curProv
	}

	payload := map[string]any{
		"id":      fmt.Sprintf("m-%d", d.nextID.Add(1)),
		"type":    "set_model",
		"modelId": mid,
	}
	if prov != "" {
		payload["provider"] = prov
	}
	return d.wr.writeJSON(payload)
}

func (d *piDriver) SetThinking(_ context.Context, level string) error {
	level = strings.TrimSpace(level)
	if level == "" {
		return nil
	}
	id := fmt.Sprintf("t-%d", d.nextID.Add(1))
	d.mu.Lock()
	d.pendingHint[id] = level
	d.mu.Unlock()
	return d.wr.writeJSON(map[string]any{
		"id":    id,
		"type":  "set_thinking_level",
		"level": level,
	})
}

func (d *piDriver) SetMode(_ context.Context, mode string) error {
	mode = strings.TrimSpace(mode)
	if mode == "" {
		return nil
	}
	id := fmt.Sprintf("sm-%d", d.nextID.Add(1))
	d.mu.Lock()
	d.pendingHint[id] = mode
	d.mu.Unlock()
	return d.wr.writeJSON(map[string]any{
		"id":   id,
		"type": "set_steering_mode",
		"mode": mode,
	})
}

func (d *piDriver) SetFastMode(context.Context, bool) error { return nil }

func (d *piDriver) Compact(_ context.Context) error {
	return d.wr.writeJSON(map[string]any{
		"id":   fmt.Sprintf("cmp-%d", d.nextID.Add(1)),
		"type": "compact",
	})
}

func (d *piDriver) ClearSession(_ context.Context) error {
	return d.wr.writeJSON(map[string]any{
		"id":   fmt.Sprintf("ns-%d", d.nextID.Add(1)),
		"type": "new_session",
	})
}

func (d *piDriver) ListSessions(_ context.Context) ([]SavedSession, error) {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return nil, err
	}
	sessions := scanPiSessions(filepath.Join(home, ".pi", "agent", "sessions"), 150)
	if d.opts.TargetID != "" {
		for i := range sessions {
			sessions[i].TargetID = d.opts.TargetID
		}
	}
	return sessions, nil
}

func (d *piDriver) RenameSession(_ context.Context, title string) error {
	title = strings.TrimSpace(title)
	if title == "" {
		return nil
	}
	err := d.wr.writeJSON(map[string]any{
		"id":   fmt.Sprintf("rn-%d", d.nextID.Add(1)),
		"type": "set_session_name",
		"name": title,
	})
	if err == nil {
		d.emit(Event{Kind: "session_title", Title: title, TitleAuthoritative: true})
	}
	return err
}

func (d *piDriver) Close() error {
	d.mu.Lock()
	d.closed = true
	for id, ch := range d.pendingRPC {
		close(ch)
		delete(d.pendingRPC, id)
	}
	d.mu.Unlock()
	return d.tr.Close()
}

func (d *piDriver) callRPC(ctx context.Context, typ string, params map[string]any) (map[string]any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	id := fmt.Sprintf("%s-%d", typ, d.nextID.Add(1))
	payload := make(map[string]any, len(params)+2)
	for k, v := range params {
		payload[k] = v
	}
	payload["id"] = id
	payload["type"] = typ

	ch := make(chan map[string]any, 1)
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil, fmt.Errorf("closed")
	}
	if d.pendingRPC == nil {
		d.pendingRPC = map[string]chan map[string]any{}
	}
	d.pendingRPC[id] = ch
	d.mu.Unlock()

	if err := d.wr.writeJSON(payload); err != nil {
		d.mu.Lock()
		delete(d.pendingRPC, id)
		d.mu.Unlock()
		return nil, err
	}

	select {
	case resp, ok := <-ch:
		if !ok {
			return nil, transportClosedErr(d.tr, "pi rpc closed")
		}
		return resp, nil
	case <-ctx.Done():
		d.mu.Lock()
		delete(d.pendingRPC, id)
		d.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (d *piDriver) ForkSession(ctx context.Context, lastTurnID string, _ bool) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	entryID := strings.TrimSpace(lastTurnID)
	if entryID == "" {
		resp, err := d.callRPC(ctx, "get_fork_messages", nil)
		if err != nil {
			return "", fmt.Errorf("pi get_fork_messages: %w", err)
		}
		if ok, has := resp["success"].(bool); has && !ok {
			return "", fmt.Errorf("pi get_fork_messages: %s", firstNonEmpty(strVal(resp, "error"), "command failed"))
		}
		if data := mapVal(resp, "data"); data != nil {
			msgs := sliceVal(data, "messages")
			for i := len(msgs) - 1; i >= 0; i-- {
				if mm, ok := msgs[i].(map[string]any); ok {
					if eid := strings.TrimSpace(strVal(mm, "entryId", "entry_id", "id")); eid != "" {
						entryID = eid
						break
					}
				}
			}
		}
	}
	var resp map[string]any
	var err error
	if entryID != "" {
		resp, err = d.callRPC(ctx, "fork", map[string]any{"entryId": entryID})
	} else {
		resp, err = d.callRPC(ctx, "clone", nil)
	}
	if err != nil {
		return "", fmt.Errorf("pi fork: %w", err)
	}
	if ok, has := resp["success"].(bool); has && !ok {
		return "", fmt.Errorf("pi fork: %s", firstNonEmpty(strVal(resp, "error"), "command failed"))
	}
	if data := mapVal(resp, "data"); data != nil {
		if cancelled, _ := data["cancelled"].(bool); cancelled {
			return "", fmt.Errorf("pi fork cancelled")
		}
		if sid := strings.TrimSpace(strVal(data, "sessionId", "session_id")); sid != "" {
			d.mu.Lock()
			d.sessionID = sid
			d.mu.Unlock()
			return sid, nil
		}
	}
	stateCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if stResp, serr := d.callRPC(stateCtx, "get_state", nil); serr == nil {
		if data := mapVal(stResp, "data"); data != nil {
			if sid := strings.TrimSpace(strVal(data, "sessionId")); sid != "" {
				return sid, nil
			}
		}
	}
	d.mu.Lock()
	sid := d.sessionID
	d.mu.Unlock()
	if sid != "" {
		return sid, nil
	}
	return entryID, nil
}

func (d *piDriver) RunShellCommand(ctx context.Context, command string) (string, error) {
	command = strings.TrimSpace(command)
	if command == "" {
		return "", nil
	}
	resp, err := d.callRPC(ctx, "bash", map[string]any{"command": command})
	if err != nil {
		return "", fmt.Errorf("pi bash: %w", err)
	}
	if ok, has := resp["success"].(bool); has && !ok {
		return "", fmt.Errorf("pi bash: %s", firstNonEmpty(strVal(resp, "error"), "command failed"))
	}
	data := mapVal(resp, "data")
	output := strVal(data, "output")
	exitCode := intVal(data, "exitCode")
	cancelled, _ := data["cancelled"].(bool)
	truncated, _ := data["truncated"].(bool)
	fullPath := strVal(data, "fullOutputPath")
	if truncated && fullPath != "" {
		output += fmt.Sprintf("\n[truncated; full output: %s]", fullPath)
	}
	note := "Executed shell command: " + command
	if cancelled {
		note += " (cancelled)"
	} else if exitCode != 0 {
		note += fmt.Sprintf(" (exit %d)", exitCode)
	}
	d.emit(Event{Kind: "system", Text: note})
	if cancelled {
		return output, fmt.Errorf("pi bash command cancelled")
	}
	return output, nil
}

func (d *piDriver) currentCwd() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.lastCwd
}

func (d *piDriver) emitCwdIfChanged(cwd string) {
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

func parsePiCostUSD(v any) float64 {
	if v == nil {
		return 0
	}
	switch x := v.(type) {
	case float64:
		return x
	case float32:
		return float64(x)
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case json.Number:
		if f, err := x.Float64(); err == nil {
			return f
		}
	case map[string]any:
		if tot := floatVal(x, "total", "totalCost", "usd", "amount"); tot > 0 {
			return tot
		}
		return floatVal(x, "input") + floatVal(x, "output") + floatVal(x, "cacheRead") + floatVal(x, "cacheWrite")
	}
	return 0
}

func (d *piDriver) signalReady() {
	d.readyOnce.Do(func() {
		if d.ready != nil {
			close(d.ready)
		}
	})
}

func (d *piDriver) handleResponse(m map[string]any) {
	reqID := strVal(m, "id")
	cmd := strVal(m, "command")
	d.mu.Lock()
	hint := d.pendingHint[reqID]
	delete(d.pendingHint, reqID)
	rpcCh, isRPC := d.pendingRPC[reqID]
	if isRPC {
		delete(d.pendingRPC, reqID)
	}
	d.mu.Unlock()
	if isRPC {
		rpcCh <- m
		switch cmd {
		case "fork", "get_fork_messages", "clone", "bash":
			return
		}
	}

	if ok, has := m["success"].(bool); has && !ok {
		errMsg := strVal(m, "error")
		if errMsg == "" {
			errMsg = "command failed"
		}
		if cmd != "" {
			errMsg = cmd + ": " + errMsg
		}
		if reqID == "init-state" {
			d.mu.Lock()
			d.initOK = true
			d.mu.Unlock()
			d.signalReady()
		}
		if cmd == "set_model" || cmd == "set_thinking_level" || cmd == "set_steering_mode" {
			d.writeAsync(map[string]any{"id": "refresh-state", "type": "get_state"})
		}
		switch cmd {
		case "prompt":
			d.emit(Event{Kind: "error", State: StateError, Err: errMsg})
		case "steer":
			d.emit(Event{Kind: "system", Text: errMsg})
		default:
			d.emit(Event{Kind: "error", State: StateIdle, Err: errMsg})
		}
		return
	}

	switch {
	case cmd == "get_state" || reqID == "init-state" || reqID == "refresh-state":
		if data := mapVal(m, "data"); data != nil {
			if cwd := strVal(data, "cwd"); cwd != "" {
				d.emitCwdIfChanged(cwd)
			}
			if sf := strVal(data, "sessionFile"); sf != "" {
				d.emit(Event{Kind: "session_file", SessionFile: sf})
			}
			if sid := strVal(data, "sessionId"); sid != "" {
				d.mu.Lock()
				d.sessionID = sid
				d.mu.Unlock()
				d.emit(Event{Kind: "session_id", SessionID: sid})
			}
			if name := strVal(data, "sessionName", "name", "title"); name != "" {
				d.emit(Event{Kind: "session_title", Title: name, TitleAuthoritative: true})
			}
			var levels []string
			if mdl := strVal(data, "model"); mdl != "" {
				d.emit(Event{Kind: "model", Model: mdl})
			} else if mo := mapVal(data, "model"); mo != nil {
				opt := parsePiModelOption(mo)
				if opt.Provider != "" {
					d.mu.Lock()
					d.currentProvider = opt.Provider
					d.mu.Unlock()
				}
				levels = opt.ThinkingLevels
				if opt.ID != "" {
					d.emit(Event{Kind: "model", Model: opt.ID})
				}
				if opt.ContextWindow > 0 {
					d.emit(Event{Kind: "usage", ContextWindow: opt.ContextWindow})
				}
			}
			th := strVal(data, "thinkingLevel")
			if th != "" || len(levels) > 0 {
				d.emit(Event{Kind: "thinking", ThinkingLevel: th, ThinkingLevels: levels})
			}
			sm := strVal(data, "steeringMode")
			piModes := []ModeOption{
				{ID: "all", Name: "Steer: All", Description: "Deliver all queued steering messages"},
				{ID: "one-at-a-time", Name: "Steer: Sequential", Description: "Deliver one steering message per turn"},
			}
			d.emit(Event{Kind: "mode", Mode: sm, Modes: piModes})
		}
		if reqID == "init-state" {
			d.mu.Lock()
			d.initOK = true
			d.mu.Unlock()
			d.signalReady()
		}

	case cmd == "get_available_models" || reqID == "init-models":
		if data := mapVal(m, "data"); data != nil {
			var list []ModelOption
			for _, raw := range sliceVal(data, "models") {
				if mo, ok := raw.(map[string]any); ok {
					opt := parsePiModelOption(mo)
					if opt.ID != "" {
						list = append(list, opt)
					}
				}
			}
			if len(list) > 0 {
				d.mu.Lock()
				d.availableModels = cloneModelOptions(list)
				d.mu.Unlock()
				d.emit(Event{Kind: "models", Models: list})
			}
		}

	case cmd == "get_commands" || reqID == "init-commands":
		if data := mapVal(m, "data"); data != nil {
			var cmds []SlashCommand
			for _, raw := range sliceVal(data, "commands") {
				if cm, ok := raw.(map[string]any); ok {
					n := strings.TrimPrefix(strVal(cm, "name"), "/")
					if n != "" {
						src := strings.TrimSpace(strVal(cm, "source"))
						if src == "" {
							src = "agent"
						}
						cmds = append(cmds, SlashCommand{
							Name:        n,
							Description: strVal(cm, "description"),
							Kind:        src,
							ArgsHint:    strVal(cm, "argsHint", "hint"),
						})
					}
				}
			}
			if len(cmds) > 0 {
				d.emit(Event{Kind: "commands", Commands: cmds})
			}
		}

	case cmd == "get_messages" || reqID == "init-messages":
		if data := mapVal(m, "data"); data != nil {
			if entries := parsePiHistoryMessages(sliceVal(data, "messages")); len(entries) > 0 {
				d.emit(Event{Kind: "history", Entries: entries})
			}
		}

	case cmd == "get_session_stats" || reqID == "init-stats" || reqID == "turn-stats":
		if data := mapVal(m, "data"); data != nil {
			tok := mapVal(data, "tokens")
			cu := mapVal(data, "contextUsage")
			costUSD := parsePiCostUSD(data["cost"])
			if costUSD <= 0 && tok != nil {
				costUSD = parsePiCostUSD(tok["cost"])
			}
			d.emit(Event{
				Kind:          "usage",
				ContextWindow: intVal(cu, "contextWindow"),
				Usage: &Usage{
					InputTokens:      intVal(tok, "input"),
					OutputTokens:     intVal(tok, "output"),
					ContextTokens:    intVal(cu, "tokens"),
					CacheReadTokens:  intVal(tok, "cacheRead"),
					CacheWriteTokens: intVal(tok, "cacheWrite"),
					ContextPct:       intVal(cu, "percent"),
					CostUSD:          costUSD,
				},
			})
		}

	case cmd == "set_model":
		if mo := mapVal(m, "data"); mo != nil {
			opt := parsePiModelOption(mo)
			if opt.Provider != "" {
				d.mu.Lock()
				d.currentProvider = opt.Provider
				d.mu.Unlock()
			}
			if opt.ID != "" {
				d.emit(Event{Kind: "model", Model: opt.ID})
			}
			if len(opt.ThinkingLevels) > 0 {
				d.emit(Event{Kind: "thinking", ThinkingLevels: opt.ThinkingLevels})
			}
			if opt.ContextWindow > 0 {
				d.emit(Event{Kind: "usage", ContextWindow: opt.ContextWindow})
			}
			if disp := opt.DisplayName(); disp != "" {
				d.emit(Event{Kind: "system", Text: "Model switched to " + disp})
			}
		}

	case cmd == "set_thinking_level":
		if hint != "" {
			d.emit(Event{Kind: "thinking", ThinkingLevel: hint})
			d.emit(Event{Kind: "system", Text: "Thinking level: " + hint})
		}
		d.writeAsync(map[string]any{"id": "refresh-state", "type": "get_state"})

	case cmd == "set_steering_mode":
		if hint != "" {
			d.emit(Event{Kind: "mode", Mode: hint})
			d.emit(Event{Kind: "system", Text: "Steering mode: " + hint})
		}
		d.writeAsync(map[string]any{"id": "refresh-state", "type": "get_state"})

	case cmd == "compact":
		d.emit(Event{Kind: "compacted", Text: "Context compacted"})
		d.writeAsync(map[string]any{"id": "turn-stats", "type": "get_session_stats"})

	case cmd == "new_session":
		d.emit(Event{Kind: "session_title", Title: "", TitleAuthoritative: true})
		d.writeAsync(map[string]any{"id": "refresh-state", "type": "get_state"})
	}
}

func (d *piDriver) writeAsync(v any) {
	go func() {
		_ = d.wr.writeJSON(v)
	}()
}

func (d *piDriver) readLoop() {
	scanJSONLines(d.tr.Reader(), func(line []byte) {
		var m map[string]any
		if err := json.Unmarshal(line, &m); err != nil {
			return
		}
		typ := strVal(m, "type")
		switch typ {
		case "response":
			d.handleResponse(m)

		case "agent_start", "turn_start":
			d.mu.Lock()
			d.initOK = true
			d.sawAgentEnd = false
			d.lastTurnErr = ""
			d.mu.Unlock()
			d.signalReady()
			if tid := strVal(m, "turnId", "id"); tid != "" {
				d.emit(Event{Kind: "turn_start", TurnID: tid})
			}
			d.emit(Event{Kind: "state", State: StateWorking})

		case "message_update":
			ame := mapVal(m, "assistantMessageEvent")
			if ame == nil {
				return
			}
			switch strVal(ame, "type") {
			case "text_start":
				d.emit(Event{Kind: "activity", Text: "__responding__"})
			case "text_delta":
				if delta := strVal(ame, "delta"); delta != "" {
					d.emit(Event{Kind: "text_delta", Text: delta})
				}
			case "thinking_start":
				d.emit(Event{Kind: "activity", Text: "__thinking__"})
			case "thinking_delta":
				if delta := strVal(ame, "delta"); delta != "" {
					d.emit(Event{Kind: "thought_delta", Text: delta})
				}
			case "image":
				if ib := imageFromMap(ame); ib != nil {
					d.emit(Event{Kind: "image", Image: ib})
				}
			}

		case "tool_execution_start":
			tid := strVal(m, "toolCallId")
			name := strVal(m, "toolName")
			det := formatPiArgs(m["args"])
			toolCwd := strVal(m, "cwd")
			var cmdText string
			if am, ok := m["args"].(map[string]any); ok {
				if toolCwd == "" {
					toolCwd = strVal(am, "cwd", "workdir", "workingDirectory")
				}
				cmdText = strVal(am, "command", "cmd")
				if tid != "" && cmdText != "" && isShellCommandTool(strings.ToLower(name)) {
					d.mu.Lock()
					d.pendingToolCmd[tid] = cmdText
					d.mu.Unlock()
				}
			}
			if toolCwd != "" {
				d.emitCwdIfChanged(toolCwd)
			}
			if isSubagentToolName(name) {
				rawMap, _ := m["args"].(map[string]any)
				card := buildSubagentCardFromTool(tid, name, "running", det, rawMap)
				d.emit(Event{Kind: "activity_upsert", Activity: &card})
				return
			}
			d.emit(Event{
				Kind:       "tool_start",
				ToolID:     tid,
				ToolName:   name,
				ToolStatus: "running",
				ToolDetail: det,
				Command:    cmdText,
				Cwd:        toolCwd,
			})

		case "tool_execution_update":
			tid := strVal(m, "toolCallId")
			name := strVal(m, "toolName")
			det := formatPiArgs(m["partialResult"])
			if isSubagentToolName(name) {
				card := ActivityCard{ID: "sub-" + tid, Kind: "subagent", Title: name, Status: "running", Detail: det}
				d.emit(Event{Kind: "activity_upsert", Activity: &card})
				return
			}
			d.emit(Event{
				Kind:       "tool_update",
				ToolID:     tid,
				ToolName:   name,
				ToolStatus: "running",
				ToolDetail: det,
			})

		case "tool_execution_end":
			tid := strVal(m, "toolCallId")
			name := strVal(m, "toolName")
			st := "completed"
			if isErr, _ := m["isError"].(bool); isErr {
				st = "failed"
			}
			det := formatPiArgs(m["result"])
			d.mu.Lock()
			toolCmd := d.pendingToolCmd[tid]
			delete(d.pendingToolCmd, tid)
			d.mu.Unlock()
			toolCwd := strVal(m, "cwd")
			if toolCwd != "" {
				d.emitCwdIfChanged(toolCwd)
			} else if st == "completed" && toolCmd != "" {
				if nextCwd := extractShellCdTarget(toolCmd, d.currentCwd(), false); nextCwd != "" {
					d.emitCwdIfChanged(nextCwd)
					toolCwd = nextCwd
				}
			}
			if isSubagentToolName(name) {
				card := ActivityCard{ID: "sub-" + tid, Kind: "subagent", Title: name, Status: normalizeActivityStatus(st), Output: det}
				d.emit(Event{Kind: "activity_upsert", Activity: &card})
				return
			}
			d.emit(Event{
				Kind:       "tool_end",
				ToolID:     tid,
				ToolName:   name,
				ToolStatus: st,
				ToolDetail: det,
				Cwd:        toolCwd,
			})

		case "turn_end":
			if msg := mapVal(m, "message"); msg != nil {
				if u := mapVal(msg, "usage"); u != nil {
					costUSD := parsePiCostUSD(u["cost"])
					if costUSD <= 0 {
						costUSD = floatVal(u, "costUSD", "total_cost_usd", "cost_usd")
					}
					if costUSD <= 0 {
						costUSD = parsePiCostUSD(msg["cost"])
					}
					d.emit(Event{
						Kind:         "usage",
						UsagePerTurn: true,
						Usage: &Usage{
							InputTokens:      intVal(u, "input"),
							OutputTokens:     intVal(u, "output"),
							CacheReadTokens:  intVal(u, "cacheRead"),
							CacheWriteTokens: intVal(u, "cacheWrite"),
							CostUSD:          costUSD,
						},
					})
				}
				if strings.EqualFold(strVal(msg, "stopReason"), "error") {
					if em := strVal(msg, "errorMessage"); em != "" {
						d.mu.Lock()
						d.lastTurnErr = em
						d.mu.Unlock()
					}
				} else {
					d.mu.Lock()
					d.lastTurnErr = ""
					d.mu.Unlock()
				}
			}

		case "auto_compaction_end":
			aborted, _ := m["aborted"].(bool)
			if !aborted && strVal(m, "error") == "" {
				d.emit(Event{Kind: "compacted", Text: "Context compacted"})
			}

		case "agent_end":
			d.mu.Lock()
			d.sawAgentEnd = true
			turnErr := d.lastTurnErr
			d.lastTurnErr = ""
			d.mu.Unlock()
			if turnErr == "" {
				for _, raw := range sliceVal(m, "messages") {
					if mm, ok := raw.(map[string]any); ok &&
						strings.EqualFold(strVal(mm, "role"), "assistant") &&
						strings.EqualFold(strVal(mm, "stopReason"), "error") {
						if em := strVal(mm, "errorMessage"); em != "" {
							turnErr = em
						}
					}
				}
			}
			if turnErr != "" {
				d.emit(Event{Kind: "error", State: StateError, Err: turnErr})
			} else {
				d.emit(Event{Kind: "turn_done"})
			}
			d.writeAsync(map[string]any{"id": "turn-stats", "type": "get_session_stats"})
			d.writeAsync(map[string]any{"id": "refresh-state", "type": "get_state"})

		case "agent_settled":
			d.mu.Lock()
			alreadyEnded := d.sawAgentEnd
			d.sawAgentEnd = false
			d.mu.Unlock()
			if !alreadyEnded {
				d.emit(Event{Kind: "turn_done"})
				d.writeAsync(map[string]any{"id": "turn-stats", "type": "get_session_stats"})
			d.writeAsync(map[string]any{"id": "refresh-state", "type": "get_state"})
			}

		case "auto_retry_start":
			d.mu.Lock()
			d.sawAgentEnd = false
			d.lastTurnErr = ""
			d.mu.Unlock()
			att, maxAtt := intVal(m, "attempt"), intVal(m, "maxAttempts")
			d.emit(Event{Kind: "state", State: StateWorking})
			if maxAtt > 0 {
				d.emit(Event{Kind: "activity", Text: fmt.Sprintf("Retrying (%d/%d)…", att, maxAtt)})
			}

		case "auto_retry_end":
			if ok, has := m["success"].(bool); has && !ok {
				if fe := strVal(m, "finalError"); fe != "" {
					d.emit(Event{Kind: "error", State: StateError, Err: fe})
				}
			}

		case "extension_ui_request":
			method := strVal(m, "method")
			reqID := strVal(m, "id")
			title := strVal(m, "title", "message")
			reqCwd := strVal(m, "cwd")
			if reqCwd != "" {
				d.emitCwdIfChanged(reqCwd)
			}
			switch method {
			case "select":
				var qOpts []QuestionOption
				for _, o := range sliceVal(m, "options") {
					switch ov := o.(type) {
					case string:
						if strings.TrimSpace(ov) != "" {
							qOpts = append(qOpts, QuestionOption{ID: ov, Label: ov})
						}
					case map[string]any:
						lbl := strVal(ov, "label", "title", "value", "id")
						oid := firstNonEmpty(strVal(ov, "value", "id"), lbl)
						if lbl != "" {
							qOpts = append(qOpts, QuestionOption{
								ID:          oid,
								Label:       lbl,
								Description: strVal(ov, "description"),
							})
						}
					}
				}
				d.mu.Lock()
				if d.pendingUI == nil {
					d.pendingUI = map[string]piPendingUI{}
				}
				d.pendingUI[reqID] = piPendingUI{method: "select"}
				d.mu.Unlock()
				d.emit(Event{
					Kind:       "approval_request",
					ApprovalID: reqID,
					ToolName:   "select",
					Text:       title,
					ToolDetail: strVal(m, "message"),
					Cwd:        reqCwd,
					RiskLevel:  RiskLow,
					Questions: []UserQuestion{{
						ID:       "value",
						Header:   title,
						Question: firstNonEmpty(strVal(m, "message"), title),
						Options:  qOpts,
					}},
				})

			case "input", "editor":
				d.mu.Lock()
				if d.pendingUI == nil {
					d.pendingUI = map[string]piPendingUI{}
				}
				d.pendingUI[reqID] = piPendingUI{method: method}
				d.mu.Unlock()
				d.emit(Event{
					Kind:       "approval_request",
					ApprovalID: reqID,
					ToolName:   method,
					Text:       title,
					ToolDetail: strVal(m, "message"),
					Cwd:        reqCwd,
					RiskLevel:  RiskLow,
					Questions: []UserQuestion{{
						ID:           "value",
						Header:       title,
						Question:     firstNonEmpty(strVal(m, "message"), title),
						Placeholder:  strVal(m, "placeholder"),
						DefaultValue: strVal(m, "prefill", "defaultValue"),
						AllowOther:   true,
						Multiline:    method == "editor",
					}},
				})

			case "confirm":
				d.mu.Lock()
				yolo := d.opts.Yolo
				d.mu.Unlock()
				if yolo {
					d.writeAsync(map[string]any{
						"type":      "extension_ui_response",
						"id":        reqID,
						"confirmed": true,
					})
					return
				}
				d.mu.Lock()
				if d.pendingUI == nil {
					d.pendingUI = map[string]piPendingUI{}
				}
				d.pendingUI[reqID] = piPendingUI{method: "confirm"}
				d.mu.Unlock()
				d.emit(Event{
					Kind:       "approval_request",
					ApprovalID: reqID,
					Text:       title,
					ToolDetail: strVal(m, "message"),
					Cwd:        reqCwd,
					Options: []ApprovalOption{
						{ID: "allow", Label: "Allow", Kind: "allow_once"},
						{ID: "deny", Label: "Deny", Kind: "reject"},
					},
				})
			}
		}
	})
	waitErr := d.tr.Wait()
	d.mu.Lock()
	closed := d.closed
	for id, ch := range d.pendingRPC {
		close(ch)
		delete(d.pendingRPC, id)
	}
	initOK := d.initOK
	if !closed && !initOK && d.startErr == nil {
		tail := ""
		if st, ok := d.tr.(stderrTailer); ok {
			tail = st.StderrTail()
		}
		switch {
		case tail != "":
			d.startErr = fmt.Errorf("pi rpc exited during startup: %s", tail)
		case waitErr != nil:
			d.startErr = fmt.Errorf("pi rpc exited during startup: %w", waitErr)
		default:
			d.startErr = fmt.Errorf("pi rpc exited before completing initialization")
		}
	}
	d.mu.Unlock()
	d.signalReady()
	if !closed && initOK {
		d.emit(Event{Kind: "exited"})
	}
}

func parsePiModelOption(mo map[string]any) ModelOption {
	if mo == nil {
		return ModelOption{}
	}
	id := strVal(mo, "id")
	prov := strVal(mo, "provider")
	name := strVal(mo, "name")
	fullID := id
	if prov != "" && id != "" && !strings.Contains(id, "/") {
		fullID = prov + "/" + id
	}
	var levels []string
	if tmap := mapVal(mo, "thinkingLevelMap"); tmap != nil {
		for _, k := range []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"} {
			if v, exists := tmap[k]; exists && v != nil {
				levels = append(levels, k)
			}
		}
	}
	if len(levels) == 0 {
		if r, _ := mo["reasoning"].(bool); r {
			levels = []string{"off", "low", "medium", "high", "xhigh"}
		}
	}
	return ModelOption{
		ID:             fullID,
		Name:           name,
		Provider:       prov,
		ThinkingLevels: levels,
		ContextWindow:  intVal(mo, "contextWindow"),
	}
}

func parsePiHistoryMessages(msgs []any) []Entry {
	const maxHistoryMessages = 200
	var out []Entry
	if len(msgs) > maxHistoryMessages {
		out = append(out, Entry{
			ID:   "pi-hist-note",
			Kind: EntrySystem,
			Text: fmt.Sprintf("Showing latest %d of %d messages from resumed session", maxHistoryMessages, len(msgs)),
		})
		msgs = msgs[len(msgs)-maxHistoryMessages:]
	}
	toolIdx := map[string]int{}
	seq := 0
	nextID := func(pfx string) string {
		seq++
		return fmt.Sprintf("%s-%d", pfx, seq)
	}
	truncRunes := func(s string, max int) string {
		r := []rune(s)
		if len(r) <= max {
			return s
		}
		return string(r[:max]) + "\n…"
	}
	for _, raw := range msgs {
		msg, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		role := strVal(msg, "role")
		ts := parseEntryTimestamp(msg["timestamp"])
		switch role {
		case "user":
			txt := extractPiContentText(msg["content"])
			if txt != "" {
				out = append(out, Entry{ID: nextID("pi-u"), Kind: EntryUser, Timestamp: ts, Text: txt})
			}
		case "assistant":
			if s, ok := msg["content"].(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, Entry{ID: nextID("pi-a"), Kind: EntryAssistant, Timestamp: ts, Text: s})
				continue
			}
			var txtBuf strings.Builder
			var imgs []ImageBlock
			for _, rawBlk := range sliceVal(msg, "content") {
				bm, ok := rawBlk.(map[string]any)
				if !ok {
					continue
				}
				switch strVal(bm, "type") {
				case "thinking":
					if th := strVal(bm, "thinking", "text"); th != "" {
						out = append(out, Entry{ID: nextID("pi-th"), Kind: EntryThought, Timestamp: ts, Text: truncRunes(th, 4000)})
					}
				case "text":
					txtBuf.WriteString(strVal(bm, "text"))
				case "image":
					if ib := imageFromMap(bm); ib != nil {
						imgs = append(imgs, *ib)
					}
				case "toolCall", "tool_use":
					tid := strVal(bm, "id", "toolCallId")
					args := bm["arguments"]
					if args == nil {
						args = bm["input"]
					}
					idx := len(out)
					out = append(out, Entry{
						ID:         tid,
						Kind:       EntryToolCall,
						Timestamp:  ts,
						ToolName:   strVal(bm, "name", "toolName"),
						ToolStatus: "completed",
						ToolDetail: truncRunes(formatPiArgs(args), 2000),
					})
					if tid != "" {
						toolIdx[tid] = idx
					}
				}
			}
			if t := strings.TrimSpace(txtBuf.String()); t != "" || len(imgs) > 0 {
				out = append(out, Entry{ID: nextID("pi-a"), Kind: EntryAssistant, Timestamp: ts, Text: t, Images: imgs})
			}
		case "toolResult":
			tid := strVal(msg, "toolCallId")
			isErr, _ := msg["isError"].(bool)
			if idx, ok := toolIdx[tid]; ok && idx >= 0 && idx < len(out) {
				if isErr {
					out[idx].ToolStatus = "failed"
				}
				if out[idx].ToolDetail == "" {
					out[idx].ToolDetail = truncRunes(extractPiContentText(msg["content"]), 2000)
				}
			}
		}
	}
	return out
}

func extractPiContentText(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case []any:
		var b strings.Builder
		for _, item := range x {
			if m, ok := item.(map[string]any); ok {
				if t := strVal(m, "text"); t != "" {
					if b.Len() > 0 {
						b.WriteByte('\n')
					}
					b.WriteString(t)
				}
			}
		}
		return strings.TrimSpace(b.String())
	}
	return ""
}

func formatPiMCPEnv(servers []map[string]any) (string, bool) {
	if len(servers) == 0 {
		return "", false
	}
	b, err := json.Marshal(map[string]any{"mcpServers": servers})
	if err != nil {
		return "", false
	}
	return "GOTTA_MCP_SERVERS=" + string(b), true
}

func formatPiArgs(v any) string {
	if v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return t
	default:
		if m, ok := v.(map[string]any); ok {
			for _, k := range []string{"command", "path", "pattern"} {
				if s := strVal(m, k); s != "" {
					return s
				}
			}
		}
		if b, err := json.MarshalIndent(v, "", "  "); err == nil {
			s := strings.TrimSpace(string(b))
			if s != "{}" && s != "null" {
				return s
			}
		}
	}
	return ""
}
