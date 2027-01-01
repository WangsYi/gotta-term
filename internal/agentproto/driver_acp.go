package agentproto

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gotta/internal/config"
)

// acpCancelGrace is how long acpDriver waits after sending a session/cancel
// notification before force-cancelling the local session/prompt waiter so a
// hung ACP subprocess or stuck tool call cannot lock a session in StateWorking.
var acpCancelGrace = 5 * time.Second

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

type acpSideStream struct {
	onDelta func(string)
	buf     strings.Builder
}

type acpDriver struct {
	tr              Transport
	wr              *lineWriter
	opts            SessionOpts
	emit            func(Event)
	nextID          atomic.Int64
	sessionID            string
	canListSessions      bool
	canForkSessions      bool
	supportsSideQuestion bool
	supportsPromptQueue  bool
	extMethods           map[string]bool
	authMethods          []string

	mu                  sync.Mutex
	pending             map[int64]chan rpcEnvelope
	approvals           map[string]json.RawMessage
	approvalOpts        map[string][]ApprovalOption
	sideStreams         map[string]*acpSideStream
	subagents           map[string]*ActivityCard
	pendingToolCmd      map[string]string
	lastCwd             string
	closed              bool
	stopCh              chan struct{}
	agyWG               sync.WaitGroup
	agyBrainRoot        string
	agyLastFP           string
	agySubSigs          map[string]string
	activePromptGen     uint64
	activePromptCancel  context.CancelFunc
	activeCancelTimer   *time.Timer
	cancelForcedGen     uint64
	cancelRequestedGen  uint64
	supportsImagePrompt bool
	availableModels     []ModelOption
	currentModel        string
	modelConfigID       string
	thoughtConfigID     string
	sawConfigOptions    bool
	modeConfigID        string
	permConfigID        string
	fastConfigID        string
}

func init() {
	RegisterProtocol(ProtocolSpec{
		ID:    "acp",
		Badge: "ACP",
		Capabilities: Capabilities{
			Permission:      PermissionToggle,
			Models:          true,
			Thinking:        true,
			Modes:           true,
			MultimodalImage: true,
			Compact:         true,
			Clear:           true,
			Resume:          true,
		},
		NewDriver: func() Driver { return &acpDriver{} },
		BuildArgv: buildACPArgv,
	})
}

func buildACPArgv(opts SessionOpts) []string {
	exe := strings.TrimSpace(opts.BinaryPath)
	if exe == "" && len(opts.Agent.Binaries) > 0 {
		exe = opts.Agent.Binaries[0]
	}
	sf := opts.Agent.StructuredFlags
	isMinimax := strings.EqualFold(opts.Agent.ID, "minimax")
	modeFlag := firstNonEmpty(sf.ModeFlag, opts.Agent.Flags.ModeFlag)
	argv := []string{exe}

	// Copy StructuredArgs cleanly: deduplicate conflicting --ptc / --no-ptc flags
	// (last wins) and omit --mode on MiniMax `mcode acp`, which only accepts
	// --mode on the top-level interactive TUI command.
	ptcIdx := -1
	for i := 0; i < len(opts.Agent.StructuredArgs); i++ {
		arg := opts.Agent.StructuredArgs[i]
		if isMinimax && modeFlag != "" {
			if arg == modeFlag {
				if i+1 < len(opts.Agent.StructuredArgs) {
					i++
				}
				continue
			}
			if strings.HasPrefix(arg, modeFlag+"=") {
				continue
			}
		}
		if (sf.PTCFlag != "" && arg == sf.PTCFlag) || (sf.NoPTCFlag != "" && arg == sf.NoPTCFlag) {
			if ptcIdx >= 0 {
				argv[ptcIdx] = arg
			} else {
				ptcIdx = len(argv)
				argv = append(argv, arg)
			}
			continue
		}
		argv = append(argv, arg)
	}
	if opts.Agent.StructuredYolo && opts.Yolo && len(opts.Agent.YoloArgs) > 0 {
		argv = append(argv, opts.Agent.YoloArgs...)
	}
	if rid := strings.TrimSpace(opts.ResumeSessionID); rid != "" && len(sf.ResumeFlag) > 0 {
		argv = append(argv, sf.ResumeFlag...)
		argv = append(argv, rid)
	} else if opts.ContinueLatest && len(sf.ContinueArgs) > 0 {
		argv = append(argv, sf.ContinueArgs...)
	}
	if mdl := strings.TrimSpace(opts.Model); mdl != "" && sf.ModelFlag != "" {
		argv = append(argv, sf.ModelFlag, mdl)
	}
	if th := strings.TrimSpace(opts.ThinkingLevel); th != "" && sf.ThinkingFlag != "" {
		argv = append(argv, sf.ThinkingFlag, th)
	}
	if cfg := strings.TrimSpace(opts.ClaudeMCPConfig); cfg != "" && sf.MCPConfigFlag != "" {
		argv = append(argv, sf.MCPConfigFlag, cfg)
	}
	return argv
}

func (d *acpDriver) Name() string { return "ACP" }

func (d *acpDriver) Start(ctx context.Context, tr Transport, opts SessionOpts, emit func(Event)) error {
	d.tr = tr
	d.wr = &lineWriter{w: tr.Writer()}
	d.opts = opts
	d.emit = emit
	d.pending = map[int64]chan rpcEnvelope{}
	d.approvals = map[string]json.RawMessage{}
	d.approvalOpts = map[string][]ApprovalOption{}
	d.sideStreams = map[string]*acpSideStream{}
	d.subagents = map[string]*ActivityCard{}
	d.pendingToolCmd = map[string]string{}
	d.stopCh = make(chan struct{})
	d.agySubSigs = map[string]string{}
	d.lastCwd = strings.TrimSpace(opts.Cwd)
	d.supportsImagePrompt = true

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
	d.parseInitResult(initRes)

	cwd := strings.TrimSpace(opts.Cwd)
	if cwd == "" {
		cwd = "."
	}
	mcpServers := any([]any{})
	if len(opts.MCPServers) > 0 {
		mcpServers = opts.MCPServers
	}
	var sessionID string
	var sessionMetaRaw json.RawMessage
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
			sessionMetaRaw = loadRes
		}
	}
	if sessionID == "" {
		sessRes, err := d.call(ctx, "session/new", map[string]any{
			"cwd":        cwd,
			"mcpServers": mcpServers,
		})
		if err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "auth") && len(d.authMethods) > 0 {
				return fmt.Errorf("acp session/new: %w (sign in to %s first; auth methods: %s)", err, opts.Agent.Name, strings.Join(d.authMethods, ", "))
			}
			return fmt.Errorf("acp session/new: %w", err)
		}
		var sParsed struct {
			SessionID string `json:"sessionId"`
		}
		if err := json.Unmarshal(sessRes, &sParsed); err != nil || sParsed.SessionID == "" {
			return fmt.Errorf("acp session/new invalid result: %s", string(sessRes))
		}
		sessionID = sParsed.SessionID
		sessionMetaRaw = sessRes
	}
	d.mu.Lock()
	d.sessionID = sessionID
	d.mu.Unlock()
	if strings.EqualFold(opts.Agent.ID, "agy") {
		d.startAgySwarmWatcher(sessionID)
	}
	emit(Event{Kind: "session_id", SessionID: sessionID})
	d.emitCapabilities()
	d.parseACPSessionMeta(sessionMetaRaw)
	if mdl := strings.TrimSpace(opts.Model); mdl != "" {
		_ = d.SetModel(ctx, mdl)
	} else if strings.EqualFold(opts.Agent.ID, "minimax") {
		d.mu.Lock()
		noThought := d.thoughtConfigID == ""
		curModel := d.currentModel
		var curHasEfforts bool
		if noThought && curModel != "" {
			for _, m := range d.availableModels {
				if strings.EqualFold(m.ID, curModel) && len(m.ThinkingLevels) > 0 {
					curHasEfforts = true
					break
				}
			}
		}
		d.mu.Unlock()
		if noThought && curHasEfforts {
			_ = d.SetModel(ctx, curModel)
		}
	}
	if th := strings.TrimSpace(opts.ThinkingLevel); th != "" {
		d.mu.Lock()
		hasThought := d.thoughtConfigID != ""
		d.mu.Unlock()
		if hasThought {
			_ = d.SetThinking(ctx, th)
		}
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

func (d *acpDriver) SendPrompt(ctx context.Context, text string) error {
	return d.SendPromptWithImages(ctx, text, nil)
}

func (d *acpDriver) SendPromptWithImages(ctx context.Context, text string, images []ImageBlock) error {
	d.mu.Lock()
	sid := d.sessionID
	canImg := d.supportsImagePrompt
	d.mu.Unlock()
	d.emit(Event{Kind: "state", State: StateWorking})

	var blocks []map[string]any
	var fallbackRefs []string
	for _, ib := range images {
		if canImg && ib.DataBase64 != "" {
			mime := strings.TrimSpace(ib.MIMEType)
			if mime == "" {
				mime = "image/png"
			}
			blocks = append(blocks, map[string]any{
				"type":     "image",
				"data":     ib.DataBase64,
				"mimeType": mime,
			})
		} else if p := strings.TrimSpace(ib.Path); p != "" {
			fallbackRefs = append(fallbackRefs, "@"+p)
		}
	}
	promptText := text
	if len(fallbackRefs) > 0 {
		if promptText != "" {
			promptText = strings.Join(fallbackRefs, " ") + "\n" + promptText
		} else {
			promptText = strings.Join(fallbackRefs, " ")
		}
	}
	if promptText != "" || len(blocks) == 0 {
		blocks = append(blocks, map[string]any{"type": "text", "text": promptText})
	}

	turnCtx, turnCancel := context.WithCancel(ctx)
	d.mu.Lock()
	if prev := d.activeCancelTimer; prev != nil {
		prev.Stop()
		d.activeCancelTimer = nil
	}
	if d.activePromptCancel != nil {
		d.activePromptCancel()
	}
	d.activePromptGen++
	gen := d.activePromptGen
	d.activePromptCancel = turnCancel
	d.mu.Unlock()

	go func() {
		defer turnCancel()
		_, err := d.call(turnCtx, "session/prompt", map[string]any{
			"sessionId": sid,
			"prompt":    blocks,
		})
		d.mu.Lock()
		forced := d.cancelForcedGen == gen
		cancelReq := d.cancelRequestedGen == gen
		if d.activePromptGen == gen {
			d.activePromptCancel = nil
			if d.activeCancelTimer != nil {
				d.activeCancelTimer.Stop()
				d.activeCancelTimer = nil
			}
		}
		d.mu.Unlock()
		if err != nil {
			if (forced && errors.Is(err, context.Canceled)) || (cancelReq && isACPCancelledErr(err)) {
				d.emit(Event{Kind: "turn_done"})
				return
			}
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
	opts := d.approvalOpts[approvalID]
	delete(d.approvals, approvalID)
	delete(d.approvalOpts, approvalID)
	d.mu.Unlock()
	if !ok {
		return fmt.Errorf("unknown approval id %q", approvalID)
	}
	outcome := map[string]any{"outcome": "cancelled"}
	if optionID == "" && allow {
		optionID = pickAllowOptionID(opts)
	}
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

func isACPCancelledErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return true
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "cancel") || strings.Contains(low, "-32800")
}

func (d *acpDriver) Cancel(ctx context.Context) error {
	d.mu.Lock()
	sid := d.sessionID
	gen := d.activePromptGen
	cancelFn := d.activePromptCancel
	if sid != "" {
		d.cancelRequestedGen = gen
	}
	d.mu.Unlock()
	if sid == "" {
		if cancelFn != nil {
			d.mu.Lock()
			d.cancelForcedGen = gen
			d.mu.Unlock()
			cancelFn()
		}
		return nil
	}
	err := d.wr.writeJSON(map[string]any{
		"jsonrpc": "2.0",
		"method":  "session/cancel",
		"params":  map[string]any{"sessionId": sid},
	})
	if err != nil {
		// Dead pipe: abort the local session/prompt waiter immediately.
		d.mu.Lock()
		if d.activePromptGen == gen && d.activePromptCancel != nil {
			d.cancelForcedGen = gen
			fn := d.activePromptCancel
			d.activePromptCancel = nil
			d.mu.Unlock()
			fn()
		} else {
			d.mu.Unlock()
		}
		return err
	}
	if cancelFn != nil && acpCancelGrace > 0 {
		d.mu.Lock()
		if d.activePromptGen == gen && d.activePromptCancel != nil {
			if d.activeCancelTimer != nil {
				d.activeCancelTimer.Stop()
			}
			d.activeCancelTimer = time.AfterFunc(acpCancelGrace, func() {
				d.mu.Lock()
				if d.activePromptGen != gen || d.activePromptCancel == nil {
					d.mu.Unlock()
					return
				}
				d.cancelForcedGen = gen
				fn := d.activePromptCancel
				d.activePromptCancel = nil
				d.activeCancelTimer = nil
				d.mu.Unlock()
				fn()
			})
		}
		d.mu.Unlock()
	}
	return nil
}

func isAgyYoloMode(mode string) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "yolo", "turbo", "always-proceed":
		return true
	}
	return false
}

func (d *acpDriver) normalizeModesForAgent(modes []ModeOption, cur string) ([]ModeOption, string) {
	if !strings.EqualFold(d.opts.Agent.ID, "agy") || len(modes) == 0 {
		return modes, cur
	}
	hasYolo := false
	autoIdx := -1
	planIdx := -1
	for i, m := range modes {
		id := strings.ToLower(strings.TrimSpace(m.ID))
		if isAgyYoloMode(id) || id == "bypasspermissions" || id == "bypass_permissions" {
			hasYolo = true
		}
		if id == "auto" {
			autoIdx = i
		}
		if id == "plan" && planIdx == -1 {
			planIdx = i
		}
	}
	if !hasYolo {
		turbo := ModeOption{
			ID:          "yolo",
			Name:        "Turbo",
			Description: "Run all commands without restriction",
		}
		insertAt := len(modes)
		if autoIdx >= 0 {
			insertAt = autoIdx + 1
		} else if planIdx >= 0 {
			insertAt = planIdx
		}
		out := make([]ModeOption, 0, len(modes)+1)
		out = append(out, modes[:insertAt]...)
		out = append(out, turbo)
		out = append(out, modes[insertAt:]...)
		modes = out
	}
	d.mu.Lock()
	yolo := d.opts.Yolo
	d.mu.Unlock()
	if yolo && (cur == "" || strings.EqualFold(cur, "auto") || strings.EqualFold(cur, "default")) {
		cur = "yolo"
	}
	return modes, cur
}

func (d *acpDriver) SetYolo(enabled bool) {
	d.mu.Lock()
	d.opts.Yolo = enabled
	isAgy := strings.EqualFold(d.opts.Agent.ID, "agy")
	emit := d.emit
	d.mu.Unlock()
	if isAgy && emit != nil {
		if enabled {
			emit(Event{Kind: "mode", Mode: "yolo"})
		} else {
			emit(Event{Kind: "mode", Mode: "auto"})
		}
	}
}

func (d *acpDriver) resolveAdvertisedModel(model string) string {
	d.mu.Lock()
	models := cloneModelOptions(d.availableModels)
	d.mu.Unlock()
	if opt, ok := findModelOption(models, model); ok && opt.ID != "" {
		return opt.ID
	}
	return model
}

func (d *acpDriver) SetModel(ctx context.Context, model string) error {
	model = strings.TrimSpace(model)
	if model == "" {
		return nil
	}
	wireModel := d.resolveAdvertisedModel(model)
	d.mu.Lock()
	sid := d.sessionID
	cfgID := d.modelConfigID
	d.mu.Unlock()
	if sid == "" {
		return nil
	}
	if cfgID != "" {
		if res, err := d.call(ctx, "session/set_config_option", map[string]any{
			"sessionId": sid,
			"configId":  cfgID,
			"value":     wireModel,
		}); err == nil {
			d.parseACPSessionMeta(res)
			d.emit(Event{Kind: "model", Model: wireModel})
			return nil
		}
	}
	res, err := d.call(ctx, "session/set_model", map[string]any{
		"sessionId": sid,
		"modelId":   wireModel,
	})
	if err == nil {
		d.parseACPSessionMeta(res)
		d.emit(Event{Kind: "model", Model: wireModel})
	}
	return err
}

func (d *acpDriver) SetThinking(ctx context.Context, level string) error {
	d.mu.Lock()
	sid := d.sessionID
	cfgID := d.thoughtConfigID
	sawCfg := d.sawConfigOptions
	d.mu.Unlock()
	if sid == "" || strings.TrimSpace(level) == "" {
		return nil
	}
	if cfgID == "" {
		if sawCfg {
			return fmt.Errorf("thinking effort is not supported by the current model")
		}
		cfgID = "thought_level"
	}
	res, err := d.call(ctx, "session/set_config_option", map[string]any{
		"sessionId": sid,
		"configId":  cfgID,
		"value":     level,
	})
	if err == nil {
		d.parseACPSessionMeta(res)
		d.emit(Event{Kind: "thinking", ThinkingLevel: level})
	}
	return err
}

func (d *acpDriver) SetMode(ctx context.Context, mode string) error {
	mode = strings.TrimSpace(mode)
	if mode == "" {
		return nil
	}
	if strings.EqualFold(d.opts.Agent.ID, "agy") {
		if isAgyYoloMode(mode) {
			d.mu.Lock()
			d.opts.Yolo = true
			sid := d.sessionID
			cfgID := d.modeConfigID
			d.mu.Unlock()
			if sid != "" {
				if cfgID != "" {
					if res, err := d.call(ctx, "session/set_config_option", map[string]any{
						"sessionId": sid,
						"configId":  cfgID,
						"value":     "auto",
					}); err == nil {
						d.parseACPSessionMeta(res)
					} else {
						_, _ = d.call(ctx, "session/set_mode", map[string]any{
							"sessionId": sid,
							"modeId":    "auto",
						})
					}
				} else if res, err := d.call(ctx, "session/set_mode", map[string]any{
					"sessionId": sid,
					"modeId":    "auto",
				}); err == nil {
					d.parseACPSessionMeta(res)
				}
			}
			d.emit(Event{Kind: "mode", Mode: "yolo"})
			return nil
		}
		d.mu.Lock()
		d.opts.Yolo = false
		d.mu.Unlock()
	}
	d.mu.Lock()
	sid := d.sessionID
	cfgID := d.modeConfigID
	d.mu.Unlock()
	if sid == "" {
		return nil
	}
	if cfgID != "" {
		if res, err := d.call(ctx, "session/set_config_option", map[string]any{
			"sessionId": sid,
			"configId":  cfgID,
			"value":     mode,
		}); err == nil {
			d.parseACPSessionMeta(res)
			d.emit(Event{Kind: "mode", Mode: mode})
			return nil
		}
	}
	res, err := d.call(ctx, "session/set_mode", map[string]any{
		"sessionId": sid,
		"modeId":    mode,
	})
	if err == nil {
		d.parseACPSessionMeta(res)
		d.emit(Event{Kind: "mode", Mode: mode})
	}
	return err
}

func (d *acpDriver) SetPermissionMode(ctx context.Context, mode string) error {
	mode = strings.TrimSpace(mode)
	if mode == "" {
		return nil
	}
	d.mu.Lock()
	sid := d.sessionID
	cfgID := d.permConfigID
	d.mu.Unlock()
	if sid == "" || cfgID == "" {
		return nil
	}
	res, err := d.call(ctx, "session/set_config_option", map[string]any{
		"sessionId": sid,
		"configId":  cfgID,
		"value":     mode,
	})
	if err == nil {
		d.parseACPSessionMeta(res)
		d.emit(Event{Kind: "permission_mode", PermissionMode: mode})
	}
	return err
}

func (d *acpDriver) SetFastMode(ctx context.Context, enabled bool) error {
	d.mu.Lock()
	sid := d.sessionID
	cfgID := d.fastConfigID
	d.mu.Unlock()
	if sid == "" || cfgID == "" {
		return nil
	}
	val := "default"
	if enabled {
		val = "fast"
	}
	res, err := d.call(ctx, "session/set_config_option", map[string]any{
		"sessionId": sid,
		"configId":  cfgID,
		"value":     val,
	})
	if err == nil {
		d.parseACPSessionMeta(res)
		d.emit(Event{Kind: "fast_mode", FastMode: &enabled})
	}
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
		d.emit(Event{Kind: "session_title", Title: "", TitleAuthoritative: true})
		d.parseACPSessionMeta(res)
	}
	return nil
}

func (d *acpDriver) Close() error {
	d.mu.Lock()
	if prev := d.activeCancelTimer; prev != nil {
		prev.Stop()
		d.activeCancelTimer = nil
	}
	if fn := d.activePromptCancel; fn != nil {
		d.activePromptCancel = nil
		fn()
	}
	if !d.closed {
		d.closed = true
		if d.stopCh != nil {
			close(d.stopCh)
		}
		for id, ch := range d.pending {
			close(ch)
			delete(d.pending, id)
		}
	}
	d.mu.Unlock()
	err := d.tr.Close()
	d.agyWG.Wait()
	return err
}

func (d *acpDriver) currentCwd() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.lastCwd
}

func (d *acpDriver) emitCwdIfChanged(cwd string) {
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

func extractACPToolCwd(m map[string]any) string {
	if m == nil {
		return ""
	}
	if c := strVal(m, "cwd", "workdir", "workingDirectory", "working_directory"); c != "" {
		return c
	}
	if ri, ok := m["rawInput"].(map[string]any); ok {
		if c := strVal(ri, "cwd", "workdir", "workingDirectory", "working_directory", "directory"); c != "" {
			return c
		}
	}
	return ""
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
		case "mcode/session/goal_update":
			d.handleGoalUpdate(env.Params)
		case "mcode/session/delegation_update":
			d.handleDelegationUpdate(env.Params)
		case "mcode/session/queue_update":
			// Observed cleanly; Gotta manages local prompt queueing alongside runtime updates.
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
	sid := strVal(params, "sessionId")
	if sid != "" {
		d.mu.Lock()
		ss := d.sideStreams[sid]
		d.mu.Unlock()
		if ss != nil {
			if strVal(upd, "sessionUpdate", "type") == "agent_message_chunk" {
				txt := ""
				if content := mapVal(upd, "content"); content != nil {
					txt = strVal(content, "text")
				} else {
					txt = strVal(upd, "text")
				}
				if txt != "" {
					ss.buf.WriteString(txt)
					if ss.onDelta != nil {
						ss.onDelta(txt)
					}
				}
			}
			return
		}
	}
	kind := strVal(upd, "sessionUpdate", "type")
	switch kind {
	case "session_info_update":
		if cwd := strVal(upd, "cwd"); cwd != "" {
			d.emitCwdIfChanged(cwd)
		}
		if title := strVal(upd, "title", "name"); title != "" {
			d.emit(Event{Kind: "session_title", Title: title, TitleAuthoritative: true})
		} else if si := mapVal(upd, "sessionInfo"); si != nil {
			if cwd := strVal(si, "cwd"); cwd != "" {
				d.emitCwdIfChanged(cwd)
			}
			if title := strVal(si, "title", "name"); title != "" {
				d.emit(Event{Kind: "session_title", Title: title, TitleAuthoritative: true})
			}
		}
	case "user_message_chunk":
		if content := mapVal(upd, "content"); content != nil {
			if txt := strVal(content, "text"); txt != "" {
				d.emit(Event{Kind: "user_text", Text: txt})
			}
		} else if txt := strVal(upd, "text"); txt != "" {
			d.emit(Event{Kind: "user_text", Text: txt})
		}
	case "current_mode_update":
		if mid := strVal(upd, "currentModeId", "modeId"); mid != "" {
			if strings.EqualFold(d.opts.Agent.ID, "agy") {
				d.mu.Lock()
				yolo := d.opts.Yolo
				d.mu.Unlock()
				if yolo && strings.EqualFold(mid, "auto") {
					return
				}
			}
			d.emit(Event{Kind: "mode", Mode: mid})
		}
	case "config_option_update", "config_options_update":
		if cfgs := sliceVal(upd, "configOptions", "config_options"); len(cfgs) > 0 {
			d.parseACPConfigOptions(cfgs, true)
		} else if cfg := mapVal(upd, "configOption"); cfg != nil {
			d.parseACPConfigOptions([]any{cfg}, false)
		}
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
		detail, cmd, targetPath, diffText := extractACPToolMeta(upd)
		toolCwd := extractACPToolCwd(upd)
		if toolCwd != "" {
			d.emitCwdIfChanged(toolCwd)
		}
		if tid != "" && cmd != "" && (isShellCommandTool(strings.ToLower(tk)) || isShellCommandTool(strings.ToLower(title))) {
			d.mu.Lock()
			d.pendingToolCmd[tid] = cmd
			d.mu.Unlock()
		}
		if isSubagentToolName(title) || isSubagentToolName(tk) {
			rawMap, _ := upd["rawInput"].(map[string]any)
			card := buildSubagentCardFromTool(tid, title, st, detail, rawMap)
			d.mu.Lock()
			d.subagents[tid] = &card
			d.mu.Unlock()
			d.emit(Event{Kind: "activity_upsert", Activity: &card})
			return
		}
		d.emit(Event{
			Kind:       "tool_start",
			ToolID:     tid,
			ToolName:   title,
			ToolKind:   tk,
			ToolStatus: st,
			ToolDetail: detail,
			Command:    cmd,
			TargetPath: targetPath,
			DiffText:   diffText,
			Cwd:        toolCwd,
		})
	case "tool_call_update":
		tid := strVal(upd, "toolCallId", "id")
		st := strVal(upd, "status")
		title := strVal(upd, "title", "name")
		detail, cmd, targetPath, diffText := extractACPToolMeta(upd)
		toolCwd := extractACPToolCwd(upd)
		d.mu.Lock()
		prev, isSub := d.subagents[tid]
		savedCmd := d.pendingToolCmd[tid]
		if st == "completed" || st == "failed" {
			delete(d.pendingToolCmd, tid)
		}
		d.mu.Unlock()
		if toolCwd != "" {
			d.emitCwdIfChanged(toolCwd)
		} else if st == "completed" {
			cdCmd := cmd
			if cdCmd == "" {
				cdCmd = savedCmd
			}
			if nextCwd := extractShellCdTarget(cdCmd, d.currentCwd(), false); nextCwd != "" {
				d.emitCwdIfChanged(nextCwd)
				toolCwd = nextCwd
			}
		}
		if isSub || isSubagentToolName(title) {
			card := ActivityCard{ID: "sub-" + tid, Kind: "subagent", Title: title, Status: normalizeActivityStatus(st)}
			if prev != nil {
				card = *cloneActivityCard(prev)
				if title != "" {
					card.Title = title
				}
				if st != "" {
					card.Status = normalizeActivityStatus(st)
				}
			}
			if detail != "" {
				var parsed map[string]any
				if json.Unmarshal([]byte(strings.TrimSpace(detail)), &parsed) == nil {
					if cid := strVal(parsed, "conversation_id", "conversationId"); cid != "" {
						card.ThreadIDs = []string{cid}
					}
				}
				if card.Status == "done" || card.Status == "error" {
					card.Output = detail
				} else {
					card.Detail = detail
				}
			}
			d.mu.Lock()
			cp := *cloneActivityCard(&card)
			d.subagents[tid] = &cp
			d.mu.Unlock()
			d.emit(Event{Kind: "activity_upsert", Activity: &card})
			return
		}
		evKind := "tool_update"
		if st == "completed" || st == "failed" {
			evKind = "tool_end"
		}
		d.emit(Event{
			Kind:       evKind,
			ToolID:     tid,
			ToolName:   title,
			ToolStatus: st,
			ToolDetail: detail,
			Command:    cmd,
			TargetPath: targetPath,
			DiffText:   diffText,
			Cwd:        toolCwd,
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
		ctxTok := intVal(upd, "used", "contextTokens", "context_tokens")
		ctxWin := intVal(upd, "size", "contextWindow", "context_window")
		ctxPct := intVal(upd, "contextPercentage", "contextPct")
		cacheRead := intVal(upd, "cacheReadTokens", "cache_read_tokens")
		cacheWrite := intVal(upd, "cacheWriteTokens", "cache_write_tokens")
		costUSD := floatVal(upd, "costUSD", "cost_usd", "total_cost_usd", "cost")
		model := strVal(upd, "model")
		d.emit(Event{
			Kind:          "usage",
			ContextWindow: ctxWin,
			Usage: &Usage{
				InputTokens:      inTok,
				OutputTokens:     outTok,
				ContextTokens:    ctxTok,
				CacheReadTokens:  cacheRead,
				CacheWriteTokens: cacheWrite,
				ContextPct:       ctxPct,
				CostUSD:          costUSD,
				Model:            model,
			},
		})
	case "available_commands_update":
		if cmds := parseACPCommands(sliceVal(upd, "availableCommands")); len(cmds) > 0 {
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
	toolName := strVal(tc, "kind", "name", "title")
	if toolName == "" {
		toolName = title
	}
	detail, cmd, targetPath, diffText := extractACPToolMeta(tc)
	if detail == "" {
		detail = strVal(tc, "details")
	}
	reqCwd := firstNonEmpty(strVal(params, "cwd"), extractACPToolCwd(tc))
	if reqCwd != "" {
		d.emitCwdIfChanged(reqCwd)
	}
	risk, destructive := ClassifyApprovalRisk(toolName, title, strings.Join([]string{cmd, targetPath, detail}, " "))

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
	d.approvalOpts[appID] = append([]ApprovalOption(nil), opts...)
	d.mu.Unlock()
	d.emit(Event{
		Kind:        "approval_request",
		ApprovalID:  appID,
		ToolName:    toolName,
		Text:        title,
		ToolDetail:  detail,
		Command:     cmd,
		TargetPath:  targetPath,
		DiffText:    diffText,
		Cwd:         reqCwd,
		RiskLevel:   risk,
		Destructive: destructive,
		Options:     opts,
	})
}

func extractACPToolDetail(m map[string]any) string {
	detail, _, _, _ := extractACPToolMeta(m)
	return detail
}

func extractACPToolMeta(m map[string]any) (detail, command, targetPath, diffText string) {
	if m == nil {
		return "", "", "", ""
	}
	if ri := m["rawInput"]; ri != nil {
		switch v := ri.(type) {
		case string:
			detail = v
		case map[string]any:
			command = strVal(v, "command", "cmd")
			targetPath = strVal(v, "path", "filePath", "file_path")
			diffText = strVal(v, "diff", "patch", "unifiedDiff")
			if diffText == "" {
				oldText := strVal(v, "oldText", "old_text", "old_string")
				newText := strVal(v, "newText", "new_text", "new_string")
				if oldText != "" || newText != "" {
					diffText = formatInlineDiff(targetPath, oldText, newText)
				}
			}
			switch {
			case command != "":
				detail = command
			case diffText != "":
				detail = diffText
			case targetPath != "":
				detail = targetPath
			default:
				if b, err := json.MarshalIndent(v, "", "  "); err == nil {
					if s := strings.TrimSpace(string(b)); s != "{}" && s != "null" {
						detail = s
					}
				}
			}
		}
	}
	if raw := m["rawOutput"]; raw != nil {
		switch v := raw.(type) {
		case string:
			if v != "" {
				detail = v
			}
		default:
			if b, err := json.MarshalIndent(v, "", "  "); err == nil {
				detail = string(b)
			}
		}
	}
	for _, item := range sliceVal(m, "content") {
		if cm, ok := item.(map[string]any); ok {
			if strVal(cm, "type") == "diff" {
				p := strVal(cm, "path")
				if p != "" && targetPath == "" {
					targetPath = p
				}
				oldText := strVal(cm, "oldText", "old_text")
				newText := strVal(cm, "newText", "new_text")
				if diffText == "" && (oldText != "" || newText != "") {
					diffText = formatInlineDiff(p, oldText, newText)
				}
				if detail == "" && diffText != "" {
					detail = diffText
				}
				continue
			}
			if inner := mapVal(cm, "content"); inner != nil {
				if t := strVal(inner, "text"); t != "" && detail == "" {
					detail = t
				}
			}
			if t := strVal(cm, "text"); t != "" && detail == "" {
				detail = t
			}
			if p := strVal(cm, "path"); p != "" {
				if targetPath == "" {
					targetPath = p
				}
				if detail == "" {
					detail = p
				}
			}
		}
	}
	if targetPath == "" {
		if locs := sliceVal(m, "locations"); len(locs) > 0 {
			if lm, ok := locs[0].(map[string]any); ok {
				targetPath = strVal(lm, "path")
			}
		}
	}
	return detail, command, targetPath, diffText
}

func formatInlineDiff(path, oldText, newText string) string {
	var b strings.Builder
	if path != "" {
		fmt.Fprintf(&b, "--- %s\n+++ %s\n", path, path)
	}
	if oldText != "" {
		for _, ln := range strings.Split(strings.ReplaceAll(oldText, "\r\n", "\n"), "\n") {
			b.WriteString("- " + ln + "\n")
		}
	}
	if newText != "" {
		for _, ln := range strings.Split(strings.ReplaceAll(newText, "\r\n", "\n"), "\n") {
			b.WriteString("+ " + ln + "\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func (d *acpDriver) parseInitResult(raw json.RawMessage) {
	if len(raw) == 0 {
		return
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return
	}
	caps := mapVal(m, "agentCapabilities", "agent_capabilities")
	if pc := mapVal(caps, "promptCapabilities", "prompt_capabilities"); pc != nil {
		if imgFlag, ok := pc["image"].(bool); ok {
			d.mu.Lock()
			d.supportsImagePrompt = imgFlag
			d.mu.Unlock()
		}
	}
	if sc := mapVal(caps, "sessionCapabilities", "session_capabilities"); sc != nil {
		if _, ok := sc["list"]; ok {
			d.canListSessions = true
		}
		if _, ok := sc["fork"]; ok {
			d.canForkSessions = true
		}
	}
	for _, rawAM := range sliceVal(m, "authMethods") {
		if am, ok := rawAM.(map[string]any); ok {
			name := strVal(am, "name", "id")
			if name != "" {
				d.authMethods = append(d.authMethods, name)
			}
		}
	}
	if meta := mapVal(m, "_meta"); meta != nil {
		if sq := mapVal(meta, "sideQuestion"); sq != nil {
			if sup, ok := sq["supported"].(bool); ok && sup {
				d.supportsSideQuestion = true
			}
		}
		if pq := mapVal(meta, "promptQueueing"); pq != nil {
			if sup, ok := pq["supported"].(bool); ok && sup {
				d.supportsPromptQueue = true
			}
		}
		if exts := mapVal(meta, "minimax-code/extensions"); exts != nil {
			methods := map[string]bool{}
			for _, it := range sliceVal(exts, "methods") {
				if name, ok := it.(string); ok && strings.TrimSpace(name) != "" {
					methods[strings.TrimSpace(name)] = true
				}
			}
			d.mu.Lock()
			d.extMethods = methods
			d.mu.Unlock()
		}
	}
}

func (d *acpDriver) hasExtMethod(method string) bool {
	d.mu.Lock()
	ok := d.extMethods[method]
	d.mu.Unlock()
	return ok
}

func (d *acpDriver) parseACPSessionMeta(raw json.RawMessage) {
	if len(raw) == 0 {
		return
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return
	}
	if cwd := strVal(m, "cwd"); cwd != "" {
		d.emitCwdIfChanged(cwd)
	}
	if title := strVal(m, "title", "name"); title != "" {
		d.emit(Event{Kind: "session_title", Title: title, TitleAuthoritative: true})
	} else if si := mapVal(m, "sessionInfo"); si != nil {
		if title := strVal(si, "title", "name"); title != "" {
			d.emit(Event{Kind: "session_title", Title: title, TitleAuthoritative: true})
		}
	}
	if modelsMap := mapVal(m, "models"); modelsMap != nil {
		var list []ModelOption
		for _, item := range sliceVal(modelsMap, "availableModels") {
			if mm, ok := item.(map[string]any); ok {
				id := strVal(mm, "modelId", "id")
				if id != "" {
					opt := ModelOption{
						ID:   id,
						Name: strVal(mm, "name"),
					}
					parseACPModelOptionMeta(mm, &opt)
					list = append(list, opt)
				}
			}
		}
		if len(list) > 0 {
			d.mu.Lock()
			mergeModelOptionMeta(d.availableModels, list)
			d.availableModels = cloneModelOptions(list)
			d.mu.Unlock()
			d.emit(Event{Kind: "models", Models: list})
		}
		if cur := strVal(modelsMap, "currentModelId"); cur != "" {
			d.mu.Lock()
			d.currentModel = cur
			d.mu.Unlock()
			d.emit(Event{Kind: "model", Model: cur})
		}
	}
	if modesMap := mapVal(m, "modes"); modesMap != nil {
		var modes []ModeOption
		for _, item := range sliceVal(modesMap, "availableModes") {
			if mm, ok := item.(map[string]any); ok {
				if id := strVal(mm, "id", "modeId"); id != "" {
					modes = append(modes, ModeOption{
						ID:          id,
						Name:        strVal(mm, "name"),
						Description: strVal(mm, "description"),
					})
				}
			}
		}
		cur := strVal(modesMap, "currentModeId")
		modes, cur = d.normalizeModesForAgent(modes, cur)
		if cur != "" || len(modes) > 0 {
			d.emit(Event{Kind: "mode", Mode: cur, Modes: modes})
		}
	}
	if cfgs := sliceVal(m, "configOptions"); len(cfgs) > 0 {
		d.parseACPConfigOptions(cfgs, true)
	}
	if rawCmds := sliceVal(m, "availableCommands"); len(rawCmds) > 0 {
		if cmds := parseACPCommands(rawCmds); len(cmds) > 0 {
			d.emit(Event{Kind: "commands", Commands: cmds})
		}
	}
}

func (d *acpDriver) emitCapabilities() {
	hasSteer := d.hasExtMethod("mcode/session/steer")
	hasGoal := d.hasExtMethod("mcode/session/goal/create")
	hasBTW := d.hasExtMethod("mcode/session/btw") || d.supportsSideQuestion
	caps := Capabilities{
		Permission:      PermissionToggle,
		Models:          true,
		Thinking:        true,
		Modes:           true,
		MultimodalImage: d.supportsImagePrompt,
		Compact:         true,
		Clear:           true,
		ListSessions:    d.canListSessions,
		Resume:          true,
		Steer:           hasSteer,
		Goal:            hasGoal,
		Subagents:       true,
		SubagentInspect: true,
		Fork:            d.canForkSessions,
		SideQuestion:    d.canForkSessions || hasBTW,
		SideChat:        d.canForkSessions,
	}
	d.emit(Event{Kind: "capabilities", Capabilities: &caps})
}

func parseACPCommands(raw []any) []SlashCommand {
	var cmds []SlashCommand
	for _, item := range raw {
		cm, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name := strings.TrimPrefix(strVal(cm, "name"), "/")
		if name == "" {
			continue
		}
		hint := ""
		if inp := mapVal(cm, "input"); inp != nil {
			hint = strVal(inp, "hint")
		}
		cmds = append(cmds, SlashCommand{
			Name:        name,
			Description: strVal(cm, "description"),
			Kind:        "agent",
			ArgsHint:    hint,
		})
	}
	return cmds
}

func mergeModelOptionMeta(prev, next []ModelOption) {
	if len(prev) == 0 || len(next) == 0 {
		return
	}
	byID := make(map[string]ModelOption, len(prev))
	for _, m := range prev {
		byID[strings.ToLower(m.ID)] = m
	}
	for i := range next {
		old, ok := byID[strings.ToLower(next[i].ID)]
		if !ok {
			continue
		}
		if len(next[i].ThinkingLevels) == 0 && len(old.ThinkingLevels) > 0 {
			next[i].ThinkingLevels = append([]string(nil), old.ThinkingLevels...)
		}
		if next[i].ContextWindow == 0 && old.ContextWindow > 0 {
			next[i].ContextWindow = old.ContextWindow
		}
	}
}

func parseACPModelOptionMeta(mm map[string]any, opt *ModelOption) {
	meta := mapVal(mm, "_meta")
	if meta == nil {
		return
	}
	mc := mapVal(meta, "minimax-code/model")
	if mc == nil {
		return
	}
	if th := mapVal(mc, "thinking"); th != nil {
		var levels []string
		for _, raw := range sliceVal(th, "effortOptions") {
			if s, ok := raw.(string); ok {
				if s = strings.TrimSpace(s); s != "" {
					levels = append(levels, s)
				}
			}
		}
		if len(levels) > 0 {
			opt.ThinkingLevels = levels
		}
	}
	if opt.ContextWindow == 0 {
		switch v := mc["contextLimit"].(type) {
		case float64:
			if v > 0 {
				opt.ContextWindow = int(v)
			}
		case int:
			if v > 0 {
				opt.ContextWindow = v
			}
		}
	}
}

func (d *acpDriver) parseACPConfigOptions(cfgs []any, isFullSnapshot bool) {
	if len(cfgs) == 0 {
		return
	}
	d.mu.Lock()
	d.sawConfigOptions = true
	d.mu.Unlock()

	sawThought := false
	sawFast := false
	for _, item := range cfgs {
		cm, ok := item.(map[string]any)
		if !ok {
			continue
		}
		cat := strings.ToLower(strVal(cm, "category", "id"))
		rawID := strVal(cm, "id", "category")
		curVal := strVal(cm, "currentValue")
		switch cat {
		case "model":
			if rawID != "" {
				d.mu.Lock()
				d.modelConfigID = rawID
				d.mu.Unlock()
			}
			var opts []ModelOption
			for _, rawOpt := range sliceVal(cm, "options") {
				if om, ok := rawOpt.(map[string]any); ok {
					if id := strVal(om, "value", "id"); id != "" {
						opt := ModelOption{ID: id, Name: strVal(om, "name", "label")}
						parseACPModelOptionMeta(om, &opt)
						opts = append(opts, opt)
					}
				}
			}
			if len(opts) > 0 {
				d.mu.Lock()
				mergeModelOptionMeta(d.availableModels, opts)
				d.availableModels = cloneModelOptions(opts)
				d.mu.Unlock()
				d.emit(Event{Kind: "models", Models: opts})
			}
			if curVal != "" {
				d.mu.Lock()
				d.currentModel = curVal
				d.mu.Unlock()
				d.emit(Event{Kind: "model", Model: curVal})
			}
		case "thought_level", "thinking":
			sawThought = true
			if rawID != "" {
				d.mu.Lock()
				d.thoughtConfigID = rawID
				d.mu.Unlock()
			}
			var levels []string
			for _, rawOpt := range sliceVal(cm, "options") {
				if om, ok := rawOpt.(map[string]any); ok {
					if id := strVal(om, "value", "id"); id != "" {
						levels = append(levels, id)
					}
				}
			}
			d.emit(Event{
				Kind:           "thinking",
				ThinkingLevel:  curVal,
				ThinkingLevels: levels,
				ResetThinking:  isFullSnapshot,
			})
		case "mode":
			if rawID != "" {
				d.mu.Lock()
				d.modeConfigID = rawID
				d.mu.Unlock()
			}
			var modes []ModeOption
			for _, rawOpt := range sliceVal(cm, "options") {
				if om, ok := rawOpt.(map[string]any); ok {
					if id := strVal(om, "value", "id"); id != "" {
						modes = append(modes, ModeOption{
							ID:          id,
							Name:        strVal(om, "name", "label"),
							Description: strVal(om, "description"),
						})
					}
				}
			}
			modes, curVal = d.normalizeModesForAgent(modes, curVal)
			if curVal != "" || len(modes) > 0 {
				d.emit(Event{Kind: "mode", Mode: curVal, Modes: modes})
			}
		case "_permission", "permission", "permission_mode":
			if rawID != "" {
				d.mu.Lock()
				d.permConfigID = rawID
				d.mu.Unlock()
			}
			var pmodes []ModeOption
			for _, rawOpt := range sliceVal(cm, "options") {
				if om, ok := rawOpt.(map[string]any); ok {
					if id := strVal(om, "value", "id"); id != "" {
						pmodes = append(pmodes, ModeOption{
							ID:          id,
							Name:        strVal(om, "name", "label"),
							Description: strVal(om, "description"),
						})
					}
				}
			}
			if curVal != "" || len(pmodes) > 0 {
				d.emit(Event{Kind: "permission_mode", PermissionMode: curVal, PermissionModes: pmodes})
			}
		case "service_tier", "speed", "fast":
			sawFast = true
			if rawID != "" {
				d.mu.Lock()
				d.fastConfigID = rawID
				d.mu.Unlock()
			}
			sup := true
			isFast := strings.EqualFold(curVal, "fast") || strings.EqualFold(curVal, "true")
			d.emit(Event{Kind: "fast_mode", FastMode: &isFast, SupportsFastMode: &sup})
		}
	}

	if isFullSnapshot && !sawThought {
		d.mu.Lock()
		d.thoughtConfigID = ""
		d.mu.Unlock()
		d.emit(Event{Kind: "thinking", ResetThinking: true})
	}
	if isFullSnapshot && !sawFast {
		d.mu.Lock()
		hadFast := d.fastConfigID != ""
		d.fastConfigID = ""
		d.mu.Unlock()
		if hadFast {
			f := false
			d.emit(Event{Kind: "fast_mode", FastMode: &f, SupportsFastMode: &f})
		}
	}
}

func (d *acpDriver) ListSessions(ctx context.Context) ([]SavedSession, error) {
	if !d.canListSessions {
		return nil, nil
	}
	res, err := d.call(ctx, "session/list", map[string]any{
		"cwd": strings.TrimSpace(d.opts.Cwd),
	})
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(res, &m); err != nil {
		return nil, err
	}
	var out []SavedSession
	for _, item := range sliceVal(m, "sessions") {
		sm, ok := item.(map[string]any)
		if !ok {
			continue
		}
		sid := strVal(sm, "sessionId", "id")
		if sid == "" {
			continue
		}
		out = append(out, SavedSession{
			AgentID:   d.opts.Agent.ID,
			SessionID: sid,
			TargetID:  d.opts.TargetID,
			Cwd:       strVal(sm, "cwd"),
			Title:     SanitizeSessionTitle(strVal(sm, "title", "name"), 64),
			Source:    "acp",
		})
	}
	return out, nil
}

func (d *acpDriver) ForkSession(ctx context.Context, _ string, _ bool) (string, error) {
	if !d.canForkSessions {
		return "", fmt.Errorf("acp agent does not advertise sessionCapabilities.fork")
	}
	d.mu.Lock()
	sid := d.sessionID
	d.mu.Unlock()
	if sid == "" {
		return "", fmt.Errorf("acp session not initialized")
	}
	cwd := strings.TrimSpace(d.opts.Cwd)
	if cwd == "" {
		cwd = "."
	}
	mcpServers := any([]any{})
	if len(d.opts.MCPServers) > 0 {
		mcpServers = d.opts.MCPServers
	}
	res, err := d.call(ctx, "session/fork", map[string]any{
		"sessionId":  sid,
		"cwd":        cwd,
		"mcpServers": mcpServers,
	})
	if err != nil {
		return "", err
	}
	var sp struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(res, &sp); err != nil || sp.SessionID == "" {
		return "", fmt.Errorf("acp session/fork invalid result: %s", string(res))
	}
	return sp.SessionID, nil
}

func (d *acpDriver) AskSideQuestion(ctx context.Context, question string, onDelta func(string)) (string, error) {
	if d.hasExtMethod("mcode/session/btw") || d.supportsSideQuestion {
		d.mu.Lock()
		sid := d.sessionID
		d.mu.Unlock()
		if sid != "" {
			res, err := d.call(ctx, "mcode/session/btw", map[string]any{
				"sessionId": sid,
				"question":  strings.TrimSpace(question),
			})
			if err == nil {
				ans := extractSideQuestionAnswer(res)
				if ans != "" && onDelta != nil {
					onDelta(ans)
				}
				return ans, nil
			}
			// Fall back to session/fork only when fork is advertised.
			if !d.canForkSessions {
				return "", err
			}
		}
	}
	forkID, err := d.ForkSession(ctx, "", true)
	if err != nil {
		return "", err
	}
	ss := &acpSideStream{onDelta: onDelta}
	d.mu.Lock()
	d.sideStreams[forkID] = ss
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		delete(d.sideStreams, forkID)
		d.mu.Unlock()
		_, _ = d.call(context.Background(), "session/close", map[string]any{"sessionId": forkID})
	}()
	_, err = d.call(ctx, "session/prompt", map[string]any{
		"sessionId": forkID,
		"prompt":    []map[string]any{{"type": "text", "text": question}},
	})
	return strings.TrimSpace(ss.buf.String()), err
}

func extractSideQuestionAnswer(raw json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	for _, k := range []string{"answer", "text", "content", "reply", "response"} {
		if s := strVal(m, k); s != "" {
			return s
		}
	}
	if msg := mapVal(m, "message"); msg != nil {
		if s := strVal(msg, "text", "content"); s != "" {
			return s
		}
	}
	return ""
}

func (d *acpDriver) SendSteer(ctx context.Context, text string, _ []ImageBlock) error {
	if !d.hasExtMethod("mcode/session/steer") {
		return fmt.Errorf("acp agent does not advertise mcode/session/steer")
	}
	d.mu.Lock()
	sid := d.sessionID
	d.mu.Unlock()
	if sid == "" {
		return fmt.Errorf("acp session not initialized")
	}
	_, err := d.call(ctx, "mcode/session/steer", map[string]any{
		"sessionId": sid,
		"text":      strings.TrimSpace(text),
	})
	return err
}

func (d *acpDriver) SetGoal(ctx context.Context, objective string) error {
	obj := strings.TrimSpace(objective)
	if !d.hasExtMethod("mcode/session/goal/create") {
		return fmt.Errorf("acp agent does not advertise mcode/session/goal/create")
	}
	d.mu.Lock()
	sid := d.sessionID
	d.mu.Unlock()
	if sid == "" {
		return fmt.Errorf("acp session not initialized")
	}
	_, err := d.call(ctx, "mcode/session/goal/create", map[string]any{
		"sessionId": sid,
		"objective": obj,
	})
	if err != nil && d.hasExtMethod("mcode/session/goal/patch") {
		_, err = d.call(ctx, "mcode/session/goal/patch", map[string]any{
			"sessionId": sid,
			"objective": obj,
			"status":    "active",
		})
	}
	if err == nil {
		d.emit(Event{Kind: "goal", Goal: obj})
	}
	return err
}

func (d *acpDriver) ClearGoal(ctx context.Context) error {
	if !d.hasExtMethod("mcode/session/goal/clear") {
		return fmt.Errorf("acp agent does not advertise mcode/session/goal/clear")
	}
	d.mu.Lock()
	sid := d.sessionID
	d.mu.Unlock()
	if sid == "" {
		return nil
	}
	_, err := d.call(ctx, "mcode/session/goal/clear", map[string]any{
		"sessionId": sid,
	})
	if err == nil {
		d.emit(Event{Kind: "goal", Goal: ""})
	}
	return err
}

func (d *acpDriver) GetGoal(ctx context.Context) (string, error) {
	if !d.hasExtMethod("mcode/session/goal/get") {
		return "", nil
	}
	d.mu.Lock()
	sid := d.sessionID
	d.mu.Unlock()
	if sid == "" {
		return "", nil
	}
	res, err := d.call(ctx, "mcode/session/goal/get", map[string]any{
		"sessionId": sid,
	})
	if err != nil {
		return "", err
	}
	var m map[string]any
	if json.Unmarshal(res, &m) != nil {
		return "", nil
	}
	if g := mapVal(m, "goal"); g != nil {
		return strVal(g, "objective", "title"), nil
	}
	return "", nil
}

func (d *acpDriver) handleGoalUpdate(raw json.RawMessage) {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return
	}
	obj := ""
	if g := mapVal(m, "goal"); g != nil {
		obj = strVal(g, "objective", "title")
	}
	d.emit(Event{Kind: "goal", Goal: obj})
}

func (d *acpDriver) handleDelegationUpdate(raw json.RawMessage) {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return
	}
	snap := mapVal(m, "snapshot")
	if snap == nil {
		snap = m
	}
	for _, rawMem := range sliceVal(snap, "members") {
		mm, ok := rawMem.(map[string]any)
		if !ok {
			continue
		}
		id := strVal(mm, "sessionId", "id", "memberId")
		if id == "" {
			continue
		}
		title := strVal(mm, "title", "agentName", "name", "role")
		if title == "" {
			title = id
		}
		st := strings.ToLower(strVal(mm, "status", "state"))
		cardSt := "running"
		switch st {
		case "completed", "done", "succeeded", "finished", "idle":
			cardSt = "done"
		case "failed", "error", "cancelled", "canceled", "stopped":
			cardSt = "error"
		}
		card := ActivityCard{
			ID:        id,
			Kind:      "subagent",
			Title:     title,
			Status:    cardSt,
			Role:      strVal(mm, "role", "agentName"),
			Model:     strVal(mm, "model"),
			Prompt:    strVal(mm, "prompt", "task", "description"),
			Output:    strVal(mm, "summary", "output"),
			Detail:    strVal(mm, "summary", "detail", "status"),
			UpdatedAt: time.Now(),
		}
		d.mu.Lock()
		if prev := d.subagents[id]; prev != nil && !prev.StartedAt.IsZero() {
			card.StartedAt = prev.StartedAt
		} else {
			card.StartedAt = card.UpdatedAt
		}
		cp := card
		d.subagents[id] = &cp
		d.mu.Unlock()
		d.emit(Event{Kind: "activity_upsert", Activity: &card})
	}
}

func (d *acpDriver) OpenSideThread(ctx context.Context) (string, error) {
	return d.ForkSession(ctx, "", true)
}

func (d *acpDriver) SendSideTurn(ctx context.Context, forkID, text string, onDelta func(string)) (string, error) {
	ss := &acpSideStream{onDelta: onDelta}
	d.mu.Lock()
	d.sideStreams[forkID] = ss
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		delete(d.sideStreams, forkID)
		d.mu.Unlock()
	}()
	_, err := d.call(ctx, "session/prompt", map[string]any{
		"sessionId": forkID,
		"prompt":    []map[string]any{{"type": "text", "text": text}},
	})
	return strings.TrimSpace(ss.buf.String()), err
}

func (d *acpDriver) CloseSideThread(_ context.Context, forkID string) {
	d.mu.Lock()
	delete(d.sideStreams, forkID)
	d.mu.Unlock()
	if forkID != "" {
		_, _ = d.call(context.Background(), "session/close", map[string]any{"sessionId": forkID})
	}
}
