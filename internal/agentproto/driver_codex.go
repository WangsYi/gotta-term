package agentproto

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"gotta/internal/config"
)

type codexSideStream struct {
	onDelta func(string)
	buf     strings.Builder
	done    chan struct{}
	once    sync.Once
}

func (ss *codexSideStream) finish() {
	ss.once.Do(func() { close(ss.done) })
}

type codexPendingUserInput struct {
	rawID     json.RawMessage
	questions []codexUserQuestion
}

type codexUserQuestion struct {
	ID      string
	Options []ApprovalOption
}

type codexPendingPerm struct {
	rawID       json.RawMessage
	permissions any
}

type codexDriver struct {
	tr         Transport
	wr         *lineWriter
	opts       SessionOpts
	emit       func(Event)
	nextID     atomic.Int64
	threadID   string
	turnID     string
	lastTurnID string

	mu             sync.Mutex
	pending        map[int64]chan rpcEnvelope
	approvals      map[string]json.RawMessage
	userInputs     map[string]codexPendingUserInput
	permApprovals  map[string]codexPendingPerm
	sideStreams    map[string]*codexSideStream
	mentionsByName map[string]SlashCommand
	subagents       map[string]*ActivityCard
	subagentPrompts map[string]string
	mainTurnIDs     map[string]bool
	toolBuf         map[string]*strings.Builder
	activeTools     map[string]bool
	completedTools  map[string]bool
	closed          bool
	mode            string
	fastMode        bool
	serverModel     string
	inPlanCollab    bool
	pendingCancel   bool
	activeGoal      string
	lastCwd         string
	turnCompacted   bool
	hasAuthTitle    atomic.Bool
}

var defaultCodexModes = []ModeOption{
	{ID: "default", Name: "Default", Description: "Ask before untrusted commands & writes"},
	{ID: "plan", Name: "Plan", Description: "Read-only sandbox & planning mode"},
	{ID: "auto", Name: "Auto Edit", Description: "Workspace-write sandbox, approve on failure"},
	{ID: "yolo", Name: "Full Access", Description: "Never ask, full disk access"},
}

var codexBuiltinCommands = []SlashCommand{
	{Name: "btw", Description: "Ask an ephemeral side question without altering this turn", Kind: "agent", ArgsHint: "<question>"},
	{Name: "fork", Description: "Branch this Codex thread into a new tab", Kind: "agent"},
	{Name: "review", Description: "Run native code review (uncommitted, branch, commit, or custom)", Kind: "agent", ArgsHint: "[branch|commit <sha>|instructions]"},
	{Name: "goal", Description: "View, set, or clear the active thread goal", Kind: "agent", ArgsHint: "[objective|clear]"},
	{Name: "revert", Description: "Revert the most recent turn in this thread", Kind: "agent"},
	{Name: "undo", Description: "Alias for /revert", Kind: "agent"},
	{Name: "rename", Description: "Rename the active Codex thread", Kind: "agent", ArgsHint: "<title>"},
	{Name: "shell", Description: "Run a shell command directly in this thread's context", Kind: "agent", ArgsHint: "<command>"},
	{Name: "skills", Description: "List discovered Codex skills ($name to invoke)", Kind: "agent"},
	{Name: "plugins", Description: "List installed Codex plugins & apps ($name to mention)", Kind: "agent"},
	{Name: "plan", Description: "Switch to read-only Plan collaboration mode", Kind: "agent"},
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
			Steer:               true,
			Subagents:           true,
			SubagentInspect:     true,
			SubagentChat:        true,
			Fork:                true,
			Review:              true,
			Goal:                true,
			Revert:              true,
			ShellCmd:            true,
			SideQuestion:        true,
			SideChat:            true,
			Rename:              true,
			Skills:              true,
			Plugins:             true,
		},
		NewDriver: func() Driver { return &codexDriver{} },
	})
	RegisterSessionScanner("codex", func(home string) []SavedSession {
		return scanCodexSessions(filepath.Join(home, ".codex", "sessions"), 200)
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
	d.userInputs = map[string]codexPendingUserInput{}
	d.permApprovals = map[string]codexPendingPerm{}
	d.sideStreams = map[string]*codexSideStream{}
	d.mentionsByName = map[string]SlashCommand{}
	d.subagents = map[string]*ActivityCard{}
	d.subagentPrompts = map[string]string{}
	d.mainTurnIDs = map[string]bool{}
	d.toolBuf = map[string]*strings.Builder{}
	d.activeTools = map[string]bool{}
	d.completedTools = map[string]bool{}
	d.lastCwd = strings.TrimSpace(opts.Cwd)

	go d.readLoop()

	if _, err := d.call(ctx, "initialize", map[string]any{
		"clientInfo": map[string]any{
			"name":    "gotta",
			"title":   "Gotta",
			"version": config.CurrentVersion(),
		},
		"capabilities": map[string]any{
			"experimentalApi": true,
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
	var initTitle string
	var initTitleAuth bool
	var initCwd string
	var resumedHistory []Entry
	var resumeErr error
	if rid := strings.TrimSpace(opts.ResumeSessionID); rid != "" {
		var rres json.RawMessage
		var rerr error
		for attempt := 0; attempt < 2; attempt++ {
			rres, rerr = d.call(ctx, "thread/resume", map[string]any{"threadId": rid})
			if rerr == nil {
				break
			}
			if attempt == 0 {
				select {
				case <-time.After(300 * time.Millisecond):
				case <-ctx.Done():
					return ctx.Err()
				}
			}
		}
		if rerr == nil {
			var rp struct {
				Model  string `json:"model"`
				Thread struct {
					ID         string `json:"id"`
					Cwd        string `json:"cwd"`
					Name       string `json:"name"`
					ThreadName string `json:"threadName"`
					Title      string `json:"title"`
					Preview    string `json:"preview"`
					Turns      []any  `json:"turns"`
				} `json:"thread"`
			}
			_ = json.Unmarshal(rres, &rp)
			if sm := strings.TrimSpace(rp.Model); sm != "" {
				d.mu.Lock()
				d.serverModel = sm
				d.mu.Unlock()
			}
			threadID = rp.Thread.ID
			if threadID == "" {
				threadID = rid
			}
			initCwd = strings.TrimSpace(rp.Thread.Cwd)
			if nm := firstNonEmpty(rp.Thread.Name, rp.Thread.ThreadName, rp.Thread.Title); nm != "" {
				initTitle = nm
				initTitleAuth = true
			} else if pv := SanitizeSessionTitle(rp.Thread.Preview, 64); pv != "" {
				initTitle = pv
			}
			if !initTitleAuth && (opts.TargetID == "" || opts.TargetID == "local") {
				if idxTitle := lookupCodexSessionIndexTitle(threadID); idxTitle != "" {
					initTitle = idxTitle
					initTitleAuth = true
				}
			}
			resumedHistory = parseCodexTurns(rp.Thread.Turns)
			d.mu.Lock()
			for _, rawTurn := range rp.Thread.Turns {
				if tm, ok := rawTurn.(map[string]any); ok {
					if tid := strVal(tm, "id"); tid != "" {
						d.mainTurnIDs[tid] = true
					}
				}
			}
			d.mu.Unlock()
		} else {
			resumeErr = rerr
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
			Model  string `json:"model"`
			Thread struct {
				ID         string `json:"id"`
				Cwd        string `json:"cwd"`
				Name       string `json:"name"`
				ThreadName string `json:"threadName"`
				Title      string `json:"title"`
				Preview    string `json:"preview"`
			} `json:"thread"`
		}
		if err := json.Unmarshal(res, &parsed); err != nil || parsed.Thread.ID == "" {
			return fmt.Errorf("codex thread/start invalid result: %s", string(res))
		}
		if sm := strings.TrimSpace(parsed.Model); sm != "" {
			d.mu.Lock()
			d.serverModel = sm
			d.mu.Unlock()
		}
		threadID = parsed.Thread.ID
		initCwd = strings.TrimSpace(parsed.Thread.Cwd)
		if nm := firstNonEmpty(parsed.Thread.Name, parsed.Thread.ThreadName, parsed.Thread.Title); nm != "" {
			initTitle = nm
			initTitleAuth = true
		} else if pv := SanitizeSessionTitle(parsed.Thread.Preview, 64); pv != "" {
			initTitle = pv
		}
	}
	d.mu.Lock()
	d.threadID = threadID
	initMode := "default"
	if opts.Yolo {
		initMode = "yolo"
	}
	d.mode = initMode
	d.mu.Unlock()
	if initTitleAuth {
		d.hasAuthTitle.Store(true)
	}
	emit(Event{Kind: "session_id", SessionID: threadID})
	if resumeErr != nil {
		emit(Event{
			Kind: "resume_fallback",
			Text: fmt.Sprintf("未能恢复原 Codex 会话 (%s): %v — 已开启新会话，下一条消息将自动附带历史上下文摘要。", strings.TrimSpace(opts.ResumeSessionID), resumeErr),
		})
	}
	if initCwd != "" {
		d.emitCwdIfChanged(initCwd)
	}
	if initTitle != "" {
		emit(Event{Kind: "session_title", Title: initTitle, TitleAuthoritative: initTitleAuth})
	}
	supFast := true
	fastOff := false
	emit(Event{Kind: "mode", Mode: initMode, Modes: defaultCodexModes})
	emit(Event{Kind: "fast_mode", FastMode: &fastOff, SupportsFastMode: &supFast})
	emit(Event{Kind: "thinking", ThinkingLevels: []string{"low", "medium", "high", "xhigh"}})
	emit(Event{Kind: "commands", Commands: append([]SlashCommand(nil), codexBuiltinCommands...)})
	if len(resumedHistory) == 0 && resumeErr == nil && strings.TrimSpace(opts.ResumeSessionID) != "" {
		resumedHistory = LoadLocalHistoryEntries("codex", threadID, cwd)
	}
	if len(resumedHistory) > 0 {
		emit(Event{Kind: "history", Entries: resumedHistory})
	}
	emit(Event{Kind: "state", State: StateIdle})
	go d.fetchModels()
	go d.fetchCollaborationModes()
	go d.fetchCatalog()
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

func (d *codexDriver) buildInputs(text string, images []ImageBlock) []map[string]any {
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
	d.mu.Lock()
	refs := extractCodexDollarRefs(text, d.mentionsByName)
	d.mu.Unlock()
	for _, ref := range refs {
		if ref.Kind == "skill" && ref.Path != "" {
			inputs = append(inputs, map[string]any{
				"type": "skill",
				"name": ref.Name,
				"path": ref.Path,
			})
		} else if ref.Path != "" {
			inputs = append(inputs, map[string]any{
				"type": "mention",
				"name": ref.Name,
				"path": ref.Path,
			})
		}
	}
	if text != "" || len(inputs) == 0 {
		inputs = append(inputs, map[string]any{"type": "text", "text": text})
	}
	return inputs
}

func extractCodexDollarRefs(text string, catalog map[string]SlashCommand) []SlashCommand {
	if text == "" || len(catalog) == 0 || !strings.Contains(text, "$") {
		return nil
	}
	var out []SlashCommand
	seen := map[string]bool{}
	runes := []rune(text)
	for i := 0; i < len(runes); i++ {
		if runes[i] != '$' {
			continue
		}
		if i > 0 {
			prev := runes[i-1]
			if unicode.IsLetter(prev) || unicode.IsDigit(prev) || prev == '_' {
				continue
			}
		}
		j := i + 1
		for j < len(runes) {
			r := runes[j]
			if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' || r == '.' || r == ':' || r == '/' {
				j++
			} else {
				break
			}
		}
		tok := strings.TrimRight(string(runes[i+1:j]), ".,:;!?")
		if tok == "" {
			continue
		}
		key := strings.ToLower(tok)
		if seen[key] {
			continue
		}
		if ref, ok := catalog[key]; ok {
			seen[key] = true
			out = append(out, ref)
		}
	}
	return out
}

func (d *codexDriver) SendPrompt(ctx context.Context, text string) error {
	return d.SendPromptWithImages(ctx, text, nil)
}

func (d *codexDriver) SendPromptWithImages(ctx context.Context, text string, images []ImageBlock) error {
	d.mu.Lock()
	tid := d.threadID
	mdl := strings.TrimSpace(d.opts.Model)
	effModel := firstNonEmpty(mdl, d.serverModel)
	effort := strings.TrimSpace(d.opts.ThinkingLevel)
	mode := d.mode
	inPlan := d.inPlanCollab
	fast := d.fastMode
	d.turnID = ""
	d.pendingCancel = false
	d.mu.Unlock()
	d.emit(Event{Kind: "state", State: StateWorking})
	params := map[string]any{
		"threadId": tid,
		"input":    d.buildInputs(text, images),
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
	var effortOrNil any
	if effort != "" && effort != "off" {
		effortOrNil = effort
	}
	cmSettings := map[string]any{
		"model":                  effModel,
		"developer_instructions": nil,
		"reasoning_effort":       effortOrNil,
	}
	switch mode {
	case "plan":
		params["approvalPolicy"] = "on-request"
		params["sandboxPolicy"] = map[string]any{"type": "readOnly"}
		if effModel != "" {
			params["collaborationMode"] = map[string]any{
				"mode":     "plan",
				"settings": cmSettings,
			}
			d.mu.Lock()
			d.inPlanCollab = true
			d.mu.Unlock()
		}
	case "auto":
		params["approvalPolicy"] = "on-failure"
		params["sandboxPolicy"] = map[string]any{"type": "workspaceWrite"}
	case "yolo":
		params["approvalPolicy"] = "never"
		params["sandboxPolicy"] = map[string]any{"type": "dangerFullAccess"}
	}
	if mode != "plan" && inPlan && effModel != "" {
		params["collaborationMode"] = map[string]any{
			"mode":     "default",
			"settings": cmSettings,
		}
		d.mu.Lock()
		d.inPlanCollab = false
		d.mu.Unlock()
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
		d.lastTurnID = parsed.Turn.ID
		cancelNow := d.pendingCancel
		d.pendingCancel = false
		d.mu.Unlock()
		d.emit(Event{Kind: "turn_start", TurnID: parsed.Turn.ID})
		if cancelNow {
			_, _ = d.call(context.Background(), "turn/interrupt", map[string]any{
				"threadId": tid,
				"turnId":   parsed.Turn.ID,
			})
		}
	}
	return nil
}

func (d *codexDriver) SendSteer(ctx context.Context, text string, images []ImageBlock) error {
	d.mu.Lock()
	tid := d.threadID
	turnID := d.turnID
	d.mu.Unlock()
	if tid == "" || turnID == "" {
		return d.SendPromptWithImages(ctx, text, images)
	}
	_, err := d.call(ctx, "turn/steer", map[string]any{
		"threadId":       tid,
		"expectedTurnId": turnID,
		"input":          d.buildInputs(text, images),
	})
	return err
}

func (d *codexDriver) ForkSession(ctx context.Context, lastTurnID string, ephemeral bool) (string, error) {
	d.mu.Lock()
	tid := d.threadID
	d.mu.Unlock()
	if tid == "" {
		return "", fmt.Errorf("codex thread not initialized")
	}
	params := map[string]any{
		"threadId":  tid,
		"ephemeral": ephemeral,
	}
	if ephemeral {
		params["excludeTurns"] = true
	}
	if cwd := strings.TrimSpace(d.opts.Cwd); cwd != "" {
		params["cwd"] = cwd
	}
	if strings.TrimSpace(lastTurnID) != "" {
		params["lastTurnId"] = strings.TrimSpace(lastTurnID)
	}
	res, err := d.call(ctx, "thread/fork", params)
	if err != nil {
		return "", err
	}
	var parsed struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	if err := json.Unmarshal(res, &parsed); err != nil || parsed.Thread.ID == "" {
		return "", fmt.Errorf("codex thread/fork invalid result: %s", string(res))
	}
	return parsed.Thread.ID, nil
}

func (d *codexDriver) AskSideQuestion(ctx context.Context, question string, onDelta func(string)) (string, error) {
	sideTID, err := d.ForkSession(ctx, "", true)
	if err != nil {
		return "", fmt.Errorf("codex /btw fork: %w", err)
	}
	ss := &codexSideStream{
		onDelta: onDelta,
		done:    make(chan struct{}),
	}
	d.mu.Lock()
	d.sideStreams[sideTID] = ss
	mdl := strings.TrimSpace(d.opts.Model)
	effort := strings.TrimSpace(d.opts.ThinkingLevel)
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		delete(d.sideStreams, sideTID)
		d.mu.Unlock()
	}()

	params := map[string]any{
		"threadId":       sideTID,
		"input":          d.buildInputs(question, nil),
		"approvalPolicy": "never",
		"sandboxPolicy":  map[string]any{"type": "readOnly"},
	}
	if mdl != "" {
		params["model"] = mdl
	}
	if effort != "" && effort != "off" {
		params["effort"] = effort
	}
	if _, err := d.call(ctx, "turn/start", params); err != nil {
		return "", fmt.Errorf("codex /btw turn/start: %w", err)
	}
	select {
	case <-ss.done:
		return strings.TrimSpace(ss.buf.String()), nil
	case <-ctx.Done():
		return strings.TrimSpace(ss.buf.String()), ctx.Err()
	}
}

func (d *codexDriver) OpenSideThread(ctx context.Context) (string, error) {
	return d.ForkSession(ctx, "", true)
}

func (d *codexDriver) SendSideTurn(ctx context.Context, threadID, text string, onDelta func(string)) (string, error) {
	return d.runStreamedThreadTurn(ctx, threadID, text, true, onDelta)
}

func (d *codexDriver) CloseSideThread(_ context.Context, threadID string) {
	d.mu.Lock()
	if ss, ok := d.sideStreams[threadID]; ok {
		ss.finish()
		delete(d.sideStreams, threadID)
	}
	d.mu.Unlock()
}

func (d *codexDriver) SendSubagentTurn(ctx context.Context, threadID, text string, onDelta func(string)) (string, error) {
	return d.runStreamedThreadTurn(ctx, threadID, text, false, onDelta)
}

func (d *codexDriver) runStreamedThreadTurn(ctx context.Context, threadID, text string, readOnly bool, onDelta func(string)) (string, error) {
	threadID = strings.TrimSpace(threadID)
	if threadID == "" {
		return "", fmt.Errorf("missing codex thread id")
	}
	ss := &codexSideStream{
		onDelta: onDelta,
		done:    make(chan struct{}),
	}
	d.mu.Lock()
	d.sideStreams[threadID] = ss
	mdl := strings.TrimSpace(d.opts.Model)
	effort := strings.TrimSpace(d.opts.ThinkingLevel)
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		delete(d.sideStreams, threadID)
		d.mu.Unlock()
	}()
	params := map[string]any{
		"threadId": threadID,
		"input":    d.buildInputs(text, nil),
	}
	if readOnly {
		params["approvalPolicy"] = "never"
		params["sandboxPolicy"] = map[string]any{"type": "readOnly"}
	}
	if mdl != "" {
		params["model"] = mdl
	}
	if effort != "" && effort != "off" {
		params["effort"] = effort
	}
	if _, err := d.call(ctx, "turn/start", params); err != nil {
		return "", err
	}
	select {
	case <-ss.done:
		return strings.TrimSpace(ss.buf.String()), nil
	case <-ctx.Done():
		return strings.TrimSpace(ss.buf.String()), ctx.Err()
	}
}

func (d *codexDriver) ReadSubagentThread(ctx context.Context, threadID string) ([]SideMessage, error) {
	threadID = strings.TrimSpace(threadID)
	if threadID == "" {
		return nil, nil
	}
	if mainTID := d.currentThreadID(); mainTID != "" && threadID == mainTID {
		return nil, nil
	}
	res, err := d.call(ctx, "thread/read", map[string]any{
		"threadId":     threadID,
		"includeTurns": true,
	})
	if err != nil {
		return nil, err
	}
	var root map[string]any
	if err := json.Unmarshal(res, &root); err != nil {
		return nil, err
	}
	thread := mapVal(root, "thread")
	if thread == nil {
		thread = root
	}
	type parsedTurn struct {
		id       string
		userText string
		msgs     []SideMessage
	}
	var turns []parsedTurn
	for _, rawTurn := range sliceVal(thread, "turns") {
		tm, ok := rawTurn.(map[string]any)
		if !ok {
			continue
		}
		pt := parsedTurn{id: strVal(tm, "id")}
		for _, rawItem := range sliceVal(tm, "items") {
			im, ok := rawItem.(map[string]any)
			if !ok {
				continue
			}
			typ := strVal(im, "type")
			id := "srv-" + strVal(im, "id")
			switch typ {
			case "userMessage":
				var parts []string
				for _, c := range sliceVal(im, "content") {
					if cm, ok := c.(map[string]any); ok {
						if t := strVal(cm, "text"); t != "" {
							parts = append(parts, t)
						}
					}
				}
				if txt := strings.TrimSpace(strings.Join(parts, "\n")); txt != "" {
					if pt.userText == "" {
						pt.userText = txt
					}
					pt.msgs = append(pt.msgs, SideMessage{ID: id, Role: "user", Text: txt})
				}
			case "agentMessage":
				if txt := strings.TrimSpace(strVal(im, "text")); txt != "" {
					pt.msgs = append(pt.msgs, SideMessage{ID: id, Role: "assistant", Text: txt})
				}
			case "commandExecution":
				cmd := codexCommandString(im["command"])
				toolName := codexSingleLineToolName(cmd, 80)
				if toolName == "" {
					toolName = "shell"
				}
				out := strVal(im, "aggregatedOutput", "output", "result")
				txt := cmd
				if out != "" {
					if txt != "" {
						txt += "\n" + out
					} else {
						txt = out
					}
				}
				if rs := []rune(txt); len(rs) > 400 {
					txt = string(rs[:400]) + "…"
				}
				if strings.TrimSpace(txt) != "" {
					pt.msgs = append(pt.msgs, SideMessage{
						ID:       id,
						Role:     "tool",
						ToolName: toolName,
						Text:     txt,
						Status:   normalizeCodexToolStatus(strVal(im, "status"), true),
					})
				}
			case "fileChange":
				name, det, _ := codexFileChangeSummary(im)
				if name == "" {
					name = "fileChange"
				}
				txt := det
				if txt == "" {
					txt = strVal(im, "path", "summary")
				}
				if rs := []rune(txt); len(rs) > 400 {
					txt = string(rs[:400]) + "…"
				}
				pt.msgs = append(pt.msgs, SideMessage{
					ID:       id,
					Role:     "tool",
					ToolName: name,
					Text:     txt,
					Status:   normalizeCodexToolStatus(strVal(im, "status"), true),
				})
			}
		}
		if len(pt.msgs) > 0 {
			turns = append(turns, pt)
		}
	}
	d.mu.Lock()
	subPrompt := strings.TrimSpace(d.subagentPrompts[threadID])
	mainTurns := d.mainTurnIDs
	matchedPromptIdx := -1
	if subPrompt != "" && len(turns) > 1 {
		promptLen := len([]rune(subPrompt))
		for k := 1; k < len(turns); k++ {
			ut := strings.TrimSpace(turns[k].userText)
			if ut == "" {
				continue
			}
			if ut == subPrompt || (promptLen >= 24 && strings.HasPrefix(ut, subPrompt)) {
				matchedPromptIdx = k
				break
			}
		}
	}
	if matchedPromptIdx > 0 {
		turns = turns[matchedPromptIdx:]
	} else {
		for len(turns) > 1 && turns[0].id != "" && mainTurns[turns[0].id] {
			turns = turns[1:]
		}
	}
	d.mu.Unlock()
	var msgs []SideMessage
	for _, pt := range turns {
		msgs = append(msgs, pt.msgs...)
	}
	return msgs, nil
}

func (d *codexDriver) StartReview(ctx context.Context, target string) error {
	d.mu.Lock()
	tid := d.threadID
	d.mu.Unlock()
	if tid == "" {
		return fmt.Errorf("codex thread not initialized")
	}
	tgt := map[string]any{"type": "uncommittedChanges"}
	trimmed := strings.TrimSpace(target)
	if trimmed != "" && !strings.EqualFold(trimmed, "uncommitted") {
		fields := strings.Fields(trimmed)
		switch strings.ToLower(fields[0]) {
		case "commit":
			if len(fields) >= 2 {
				tgt = map[string]any{"type": "commit", "sha": fields[1]}
			} else {
				tgt = map[string]any{"type": "custom", "instructions": trimmed}
			}
		case "branch", "base":
			if len(fields) >= 2 {
				tgt = map[string]any{"type": "baseBranch", "branch": fields[1]}
			} else {
				tgt = map[string]any{"type": "custom", "instructions": trimmed}
			}
		default:
			tgt = map[string]any{"type": "custom", "instructions": trimmed}
		}
	}
	d.emit(Event{Kind: "state", State: StateWorking})
	d.emit(Event{Kind: "activity", Text: "__reviewing__"})
	_, err := d.call(ctx, "review/start", map[string]any{
		"threadId": tid,
		"target":   tgt,
		"delivery": "inline",
	})
	return err
}

func (d *codexDriver) SetGoal(ctx context.Context, objective string) error {
	d.mu.Lock()
	tid := d.threadID
	d.mu.Unlock()
	if tid == "" {
		return fmt.Errorf("codex thread not initialized")
	}
	_, err := d.call(ctx, "thread/goal/set", map[string]any{
		"threadId":  tid,
		"objective": strings.TrimSpace(objective),
	})
	if err == nil {
		d.mu.Lock()
		d.activeGoal = strings.TrimSpace(objective)
		d.mu.Unlock()
		d.emit(Event{Kind: "goal", Goal: strings.TrimSpace(objective), HasGoal: true})
		d.emit(Event{Kind: "system", Text: "Goal set: " + strings.TrimSpace(objective)})
	}
	return err
}

func (d *codexDriver) ClearGoal(ctx context.Context) error {
	d.mu.Lock()
	tid := d.threadID
	d.mu.Unlock()
	if tid == "" {
		return nil
	}
	_, err := d.call(ctx, "thread/goal/clear", map[string]any{"threadId": tid})
	if err == nil {
		d.mu.Lock()
		d.activeGoal = ""
		d.mu.Unlock()
		d.emit(Event{Kind: "goal", Goal: "", HasGoal: true})
		d.emit(Event{Kind: "system", Text: "Goal cleared"})
	}
	return err
}

func (d *codexDriver) GetGoal(ctx context.Context) (string, error) {
	d.mu.Lock()
	tid := d.threadID
	d.mu.Unlock()
	if tid == "" {
		return "", nil
	}
	res, err := d.call(ctx, "thread/goal/get", map[string]any{"threadId": tid})
	if err != nil {
		return "", err
	}
	var m map[string]any
	if json.Unmarshal(res, &m) == nil {
		obj := strVal(m, "objective")
		if g := mapVal(m, "goal"); g != nil && obj == "" {
			obj = strVal(g, "objective")
		}
		d.mu.Lock()
		d.activeGoal = obj
		d.mu.Unlock()
		d.emit(Event{Kind: "goal", Goal: obj, HasGoal: true})
		return obj, nil
	}
	return "", nil
}

func (d *codexDriver) RevertTurn(ctx context.Context, beforeTurnID string) error {
	d.mu.Lock()
	tid := d.threadID
	targetTurn := strings.TrimSpace(beforeTurnID)
	if targetTurn == "" {
		targetTurn = d.lastTurnID
	}
	d.mu.Unlock()
	if tid == "" || targetTurn == "" {
		return fmt.Errorf("no turn available to revert")
	}
	_, err := d.call(ctx, "thread/revert", map[string]any{
		"threadId":     tid,
		"beforeTurnId": targetTurn,
	})
	if err == nil {
		d.emit(Event{Kind: "system", Text: "Reverted turn " + shortThreadID(targetTurn)})
	}
	return err
}

func (d *codexDriver) RunShellCommand(ctx context.Context, command string) (string, error) {
	d.mu.Lock()
	tid := d.threadID
	d.mu.Unlock()
	if tid == "" {
		return "", fmt.Errorf("codex thread not initialized")
	}
	_, err := d.call(ctx, "thread/shellCommand", map[string]any{
		"threadId": tid,
		"command":  command,
	})
	if err != nil {
		return "", err
	}
	d.emit(Event{Kind: "system", Text: "Executed shell command: " + command})
	return "", nil
}

func (d *codexDriver) RenameSession(ctx context.Context, title string) error {
	d.mu.Lock()
	tid := d.threadID
	d.mu.Unlock()
	if tid == "" {
		return fmt.Errorf("codex thread not initialized")
	}
	title = strings.TrimSpace(title)
	_, err := d.call(ctx, "thread/name/set", map[string]any{
		"threadId": tid,
		"name":     title,
	})
	if err == nil {
		d.hasAuthTitle.Store(true)
		d.emit(Event{Kind: "session_title", Title: title, TitleAuthoritative: true})
		d.emit(Event{Kind: "system", Text: "Thread renamed to " + title})
	}
	return err
}

func (d *codexDriver) currentThreadID() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.threadID
}

func (d *codexDriver) currentCwd() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.lastCwd
}

func (d *codexDriver) emitCwdIfChanged(cwd string) {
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

func (d *codexDriver) refreshThreadTitle() {
	tid := d.currentThreadID()
	if tid == "" || d.hasAuthTitle.Load() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	res, err := d.call(ctx, "thread/read", map[string]any{
		"threadId":     tid,
		"includeTurns": false,
	})
	if err != nil || len(res) == 0 {
		return
	}
	var root map[string]any
	if json.Unmarshal(res, &root) != nil {
		return
	}
	tm := mapVal(root, "thread")
	if tm == nil {
		tm = root
	}
	if name := strVal(tm, "name", "threadName", "title"); name != "" {
		d.hasAuthTitle.Store(true)
		d.emit(Event{Kind: "session_title", Title: name, TitleAuthoritative: true})
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func (d *codexDriver) RefreshCatalog(_ context.Context) error {
	d.fetchCatalog()
	return nil
}

func (d *codexDriver) RespondQuestions(_ context.Context, approvalID string, answers map[string][]string, submitted bool) error {
	d.mu.Lock()
	uiReq, ok := d.userInputs[approvalID]
	delete(d.userInputs, approvalID)
	d.mu.Unlock()
	if !ok {
		return fmt.Errorf("unknown question id %q", approvalID)
	}
	wireAnswers := map[string]any{}
	if submitted {
		for _, q := range uiReq.questions {
			var vals []string
			for _, raw := range answers[q.ID] {
				chosen := strings.TrimSpace(raw)
				if chosen == "" {
					continue
				}
				for _, opt := range q.Options {
					if opt.ID == chosen && opt.Label != "" {
						chosen = opt.Label
						break
					}
				}
				vals = append(vals, chosen)
			}
			if len(vals) > 0 {
				wireAnswers[q.ID] = map[string]any{"answers": vals}
			}
		}
	}
	return d.wr.writeJSON(map[string]any{
		"id":     uiReq.rawID,
		"result": map[string]any{"answers": wireAnswers},
	})
}

func (d *codexDriver) RespondApproval(ctx context.Context, approvalID, optionID string, allow bool) error {
	d.mu.Lock()
	if uiReq, ok := d.userInputs[approvalID]; ok {
		delete(d.userInputs, approvalID)
		d.mu.Unlock()
		answers := map[string]any{}
		if allow {
			for _, q := range uiReq.questions {
				chosen := strings.TrimSpace(optionID)
				if chosen == "" && len(q.Options) > 0 {
					chosen = q.Options[0].ID
				}
				for _, opt := range q.Options {
					if opt.ID == chosen && opt.Label != "" {
						chosen = opt.Label
						break
					}
				}
				if chosen != "" {
					answers[q.ID] = map[string]any{"answers": []string{chosen}}
				}
			}
		}
		return d.wr.writeJSON(map[string]any{
			"id":     uiReq.rawID,
			"result": map[string]any{"answers": answers},
		})
	}
	if permReq, ok := d.permApprovals[approvalID]; ok {
		delete(d.permApprovals, approvalID)
		d.mu.Unlock()
		granted := any(map[string]any{})
		scope := "turn"
		if allow {
			if permReq.permissions != nil {
				granted = permReq.permissions
			}
			if strings.EqualFold(optionID, "allow_always") || strings.EqualFold(optionID, "session") {
				scope = "session"
			}
		}
		return d.wr.writeJSON(map[string]any{
			"id": permReq.rawID,
			"result": map[string]any{
				"permissions": granted,
				"scope":       scope,
			},
		})
	}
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
	d.emit(Event{Kind: "activity", Text: "__compacting__"})
	_, err := d.call(ctx, "thread/compact/start", map[string]any{"threadId": tid})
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
		d.hasAuthTitle.Store(false)
		d.mu.Lock()
		d.threadID = parsed.Thread.ID
		d.turnID = ""
		d.lastTurnID = ""
		d.activeGoal = ""
		d.subagents = map[string]*ActivityCard{}
		d.subagentPrompts = map[string]string{}
		d.mainTurnIDs = map[string]bool{}
		d.toolBuf = map[string]*strings.Builder{}
		d.activeTools = map[string]bool{}
		d.completedTools = map[string]bool{}
		d.mu.Unlock()
		d.emit(Event{Kind: "session_id", SessionID: parsed.Thread.ID})
		d.emit(Event{Kind: "session_title", Title: "", TitleAuthoritative: true})
		d.emit(Event{Kind: "goal", Goal: "", HasGoal: true})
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
		for sid, ss := range d.sideStreams {
			ss.finish()
			delete(d.sideStreams, sid)
		}
	}
	d.mu.Unlock()
	return d.tr.Close()
}

func (d *codexDriver) sideStreamFor(threadID string) *codexSideStream {
	if threadID == "" {
		return nil
	}
	d.mu.Lock()
	ss := d.sideStreams[threadID]
	d.mu.Unlock()
	return ss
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
		evTID := strVal(params, "threadId")

		switch env.Method {
		case "item/agentMessage/delta":
			delta := strVal(params, "delta")
			if ss := d.sideStreamFor(evTID); ss != nil {
				if delta != "" {
					ss.buf.WriteString(delta)
					if ss.onDelta != nil {
						ss.onDelta(delta)
					}
				}
				return
			}
			if delta != "" {
				d.emit(Event{Kind: "text_delta", Text: delta})
			}

		case "item/reasoning/summaryTextDelta":
			if d.sideStreamFor(evTID) != nil {
				return
			}
			if delta := strVal(params, "delta"); delta != "" {
				d.emit(Event{Kind: "thought_delta", Text: delta})
			}

		case "turn/started":
			if d.sideStreamFor(evTID) != nil {
				return
			}
			d.mu.Lock()
			d.turnCompacted = false
			d.mu.Unlock()
			if turn := mapVal(params, "turn"); turn != nil {
				if tid := strVal(turn, "id"); tid != "" {
					d.mu.Lock()
					d.turnID = tid
					d.lastTurnID = tid
					if evTID == "" || evTID == d.threadID {
						if d.mainTurnIDs == nil {
							d.mainTurnIDs = map[string]bool{}
						}
						d.mainTurnIDs[tid] = true
					}
					d.mu.Unlock()
					d.emit(Event{Kind: "turn_start", TurnID: tid})
				}
			}

		case "item/started":
			if d.sideStreamFor(evTID) != nil {
				return
			}
			if item := mapVal(params, "item"); item != nil {
				d.handleItemEvent(item, false)
			}

		case "item/completed":
			if ss := d.sideStreamFor(evTID); ss != nil {
				if ss.buf.Len() == 0 {
					if item := mapVal(params, "item"); item != nil && strVal(item, "type") == "agentMessage" {
						if txt := strings.TrimSpace(strVal(item, "text")); txt != "" {
							ss.buf.WriteString(txt)
							if ss.onDelta != nil {
								ss.onDelta(txt)
							}
						}
					}
				}
				return
			}
			if item := mapVal(params, "item"); item != nil {
				d.handleItemEvent(item, true)
			}

		case "item/commandExecution/outputDelta", "item/fileChange/outputDelta":
			if d.sideStreamFor(evTID) != nil {
				return
			}
			itemID := strVal(params, "itemId")
			delta := strVal(params, "delta")
			if itemID != "" && delta != "" {
				d.mu.Lock()
				if d.completedTools[itemID] {
					d.mu.Unlock()
					return
				}
				b, ok := d.toolBuf[itemID]
				if !ok {
					b = &strings.Builder{}
					d.toolBuf[itemID] = b
				}
				if b.Len() < 16384 {
					b.WriteString(delta)
				}
				full := b.String()
				d.mu.Unlock()
				d.emit(Event{
					Kind:       "tool_update",
					ToolID:     itemID,
					ToolDetail: full,
				})
			}

		case "item/mcpToolCall/progress":
			if d.sideStreamFor(evTID) != nil {
				return
			}
			itemID := strVal(params, "itemId")
			msg := strVal(params, "message")
			if itemID != "" && msg != "" {
				d.mu.Lock()
				done := d.completedTools[itemID]
				d.mu.Unlock()
				if done {
					return
				}
				d.emit(Event{
					Kind:       "tool_update",
					ToolID:     itemID,
					ToolDetail: msg,
				})
			}

		case "turn/plan/updated":
			if d.sideStreamFor(evTID) != nil {
				return
			}
			var steps []PlanStep
			for _, raw := range sliceVal(params, "plan") {
				if pm, ok := raw.(map[string]any); ok {
					title := strVal(pm, "step", "title", "content")
					if title != "" {
						st := strVal(pm, "status")
						if st == "" {
							st = "pending"
						}
						steps = append(steps, PlanStep{Title: title, Status: st})
					}
				}
			}
			if len(steps) > 0 {
				d.emit(Event{Kind: "plan", PlanSteps: steps})
			}

		case "turn/diff/updated":
			if d.sideStreamFor(evTID) != nil {
				return
			}
			if diff := strVal(params, "diff"); diff != "" {
				d.emit(Event{Kind: "diff", DiffText: diff})
			}

		case "hook/started":
			// Routine hook starts (PreToolUse/PostToolUse/etc.) fire constantly per turn;
			// keep the chat timeline quiet and only surface hook failures on completion.
			return

		case "hook/completed":
			if d.sideStreamFor(evTID) != nil {
				return
			}
			if run := mapVal(params, "run"); run != nil {
				rawSt := strings.ToLower(strings.TrimSpace(strVal(run, "status")))
				st := normalizeActivityStatus(rawSt)
				if st != "error" && st != "failed" && !strings.Contains(rawSt, "block") && !strings.Contains(rawSt, "deny") {
					return
				}
				if st == "running" {
					st = "error"
				}
				hid := "hook-" + strVal(run, "id")
				title := strVal(run, "eventName")
				if src := strVal(run, "source"); src != "" {
					if title != "" {
						title += " · " + src
					} else {
						title = src
					}
				}
				if title == "" {
					title = "Hook"
				}
				detail := strVal(run, "statusMessage")
				if ms := intVal(run, "durationMs"); ms > 0 {
					durStr := fmt.Sprintf("%dms", ms)
					if detail != "" {
						detail = durStr + " · " + detail
					} else {
						detail = durStr
					}
				}
				d.emit(Event{
					Kind: "activity_upsert",
					Activity: &ActivityCard{
						ID:     hid,
						Kind:   "hook",
						Title:  title,
						Status: st,
						Detail: detail,
					},
				})
			}

		case "skills/changed", "app/list/updated":
			go d.fetchCatalog()

		case "thread/compacted":
			d.mu.Lock()
			already := d.turnCompacted
			d.turnCompacted = false
			d.mu.Unlock()
			if !already {
				d.emit(Event{Kind: "compacted", Text: "Context compacted"})
			}

		case "thread/goal/updated":
			obj := strVal(params, "objective")
			if g := mapVal(params, "goal"); g != nil && obj == "" {
				obj = strVal(g, "objective")
			}
			d.mu.Lock()
			d.activeGoal = obj
			d.mu.Unlock()
			d.emit(Event{Kind: "goal", Goal: obj, HasGoal: true})

		case "thread/goal/cleared":
			d.mu.Lock()
			d.activeGoal = ""
			d.mu.Unlock()
			d.emit(Event{Kind: "goal", Goal: "", HasGoal: true})

		case "thread/name/updated":
			if evTID != "" && evTID != d.currentThreadID() {
				return
			}
			name := strVal(params, "name", "threadName", "title")
			if name == "" {
				if th := mapVal(params, "thread"); th != nil {
					name = strVal(th, "name", "threadName", "title")
				}
			}
			if name != "" {
				d.hasAuthTitle.Store(true)
				d.emit(Event{Kind: "session_title", Title: name, TitleAuthoritative: true})
				d.emit(Event{Kind: "system", Text: "Thread renamed to " + name})
			}

		case "thread/reverted":
			d.emit(Event{Kind: "system", Text: "Thread reverted"})

		case "thread/settings/updated":
			if evTID != "" && evTID != d.currentThreadID() {
				return
			}
			if ts := mapVal(params, "threadSettings"); ts != nil {
				if sm := strings.TrimSpace(strVal(ts, "model")); sm != "" {
					d.mu.Lock()
					d.serverModel = sm
					d.mu.Unlock()
				}
			}

		case "turn/completed":
			if ss := d.sideStreamFor(evTID); ss != nil {
				ss.finish()
				return
			}
			d.mu.Lock()
			d.turnID = ""
			d.pendingCancel = false
			d.turnCompacted = false
			d.completedTools = map[string]bool{}
			d.mu.Unlock()
			d.emit(Event{Kind: "turn_done"})
			if !d.hasAuthTitle.Load() {
				go d.refreshThreadTitle()
			}

		case "thread/tokenUsage/updated":
			if d.sideStreamFor(evTID) != nil {
				return
			}
			if tu := mapVal(params, "tokenUsage"); tu != nil {
				tot := mapVal(tu, "total")
				last := mapVal(tu, "last")
				ctxWin := intVal(tu, "modelContextWindow")
				ctxTok := intVal(last, "totalTokens")
				if ctxTok <= 0 {
					ctxTok = intVal(last, "inputTokens") + intVal(last, "outputTokens")
				}
				d.emit(Event{
					Kind:              "usage",
					ContextWindow:     ctxWin,
					UsageCacheInInput: true,
					Usage: &Usage{
						InputTokens:     intVal(tot, "inputTokens"),
						OutputTokens:    intVal(tot, "outputTokens"),
						ContextTokens:   ctxTok,
						CacheReadTokens: intVal(tot, "cachedInputTokens"),
					},
				})
			}

		case "item/tool/requestUserInput":
			d.handleRequestUserInput(env.ID, params)

		case "item/permissions/requestApproval":
			d.handlePermissionsApproval(env.ID, params)

		case "item/commandExecution/requestApproval", "item/fileChange/requestApproval":
			d.handleExecOrFileApproval(env.ID, env.Method, params)
		}
	})
	_ = d.tr.Wait()
	d.mu.Lock()
	closed := d.closed
	for id, ch := range d.pending {
		close(ch)
		delete(d.pending, id)
	}
	for sid, ss := range d.sideStreams {
		ss.finish()
		delete(d.sideStreams, sid)
	}
	d.mu.Unlock()
	if !closed {
		d.emit(Event{Kind: "exited"})
	}
}

func normalizeCodexToolStatus(raw string, completed bool) string {
	if !completed {
		return "running"
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "failed", "error", "declined", "cancelled", "canceled":
		return "failed"
	default:
		return "completed"
	}
}

func codexCommandString(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case []string:
		var parts []string
		for _, p := range x {
			if p = strings.TrimSpace(p); p != "" {
				parts = append(parts, p)
			}
		}
		return strings.Join(parts, " ")
	case []any:
		var parts []string
		for _, raw := range x {
			if s, ok := raw.(string); ok {
				if s = strings.TrimSpace(s); s != "" {
					parts = append(parts, s)
				}
			}
		}
		return strings.Join(parts, " ")
	default:
		return ""
	}
}

func codexSingleLineToolName(raw string, maxRunes int) string {
	s := strings.Join(strings.Fields(raw), " ")
	if s == "" {
		return ""
	}
	if maxRunes <= 0 {
		return s
	}
	rs := []rune(s)
	if len(rs) <= maxRunes {
		return s
	}
	return string(rs[:maxRunes]) + "…"
}

func codexFileChangeSummary(item map[string]any) (name, detail, targetPath string) {
	var paths []string
	var diffs []string
	addPath := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		if targetPath == "" {
			targetPath = p
		}
		paths = append(paths, p)
	}
	if chSlice := sliceVal(item, "changes"); len(chSlice) > 0 {
		for _, raw := range chSlice {
			if cm, ok := raw.(map[string]any); ok {
				p := strVal(cm, "path", "filePath")
				addPath(p)
				if dStr := strVal(cm, "diff", "patch", "unifiedDiff"); dStr != "" {
					diffs = append(diffs, dStr)
				}
			}
		}
	} else if chMap := mapVal(item, "changes"); len(chMap) > 0 {
		keys := make([]string, 0, len(chMap))
		for k := range chMap {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, p := range keys {
			addPath(p)
			if cm, ok := chMap[p].(map[string]any); ok {
				if dStr := strVal(cm, "diff", "patch", "unifiedDiff"); dStr != "" {
					diffs = append(diffs, dStr)
				}
			}
		}
	}
	if len(paths) == 0 {
		addPath(strVal(item, "path", "filePath"))
	}
	if len(diffs) == 0 {
		if dStr := strVal(item, "diff", "patch", "unifiedDiff"); dStr != "" {
			diffs = append(diffs, dStr)
		}
	}
	switch len(paths) {
	case 0:
		name = "fileChange"
	case 1:
		name = "fileChange · " + filepath.Base(paths[0])
	default:
		name = fmt.Sprintf("fileChange (%d files)", len(paths))
	}
	if len(diffs) > 0 {
		detail = strings.Join(diffs, "\n")
	} else if len(paths) > 0 {
		detail = strings.Join(paths, "\n")
	}
	return codexSingleLineToolName(name, 80), detail, targetPath
}

func (d *codexDriver) markToolStarted(itemID string) {
	if itemID == "" {
		return
	}
	d.mu.Lock()
	if d.activeTools == nil {
		d.activeTools = map[string]bool{}
	}
	if d.completedTools != nil {
		delete(d.completedTools, itemID)
	}
	d.activeTools[itemID] = true
	d.mu.Unlock()
}

func (d *codexDriver) markToolCompleted(itemID string) {
	if itemID == "" {
		return
	}
	d.mu.Lock()
	delete(d.toolBuf, itemID)
	delete(d.activeTools, itemID)
	if d.completedTools == nil {
		d.completedTools = map[string]bool{}
	}
	d.completedTools[itemID] = true
	d.mu.Unlock()
}

func (d *codexDriver) handleItemEvent(item map[string]any, completed bool) {
	typ := strVal(item, "type")
	itemID := strVal(item, "id")
	st := normalizeCodexToolStatus(strVal(item, "status"), completed)
	switch typ {
	case "userMessage", "agentMessage", "reasoning", "plan":
		return

	case "commandExecution":
		cmd := codexCommandString(item["command"])
		itemCwd := strVal(item, "cwd", "workdir", "workingDirectory")
		if itemCwd != "" {
			d.emitCwdIfChanged(itemCwd)
		} else if completed && st == "completed" {
			if nextCwd := extractShellCdTarget(cmd, d.currentCwd(), false); nextCwd != "" {
				d.emitCwdIfChanged(nextCwd)
				itemCwd = nextCwd
			}
		}
		name := codexSingleLineToolName(cmd, 80)
		if name == "" {
			name = "commandExecution"
		}
		if completed {
			d.markToolCompleted(itemID)
			det := strVal(item, "aggregatedOutput", "output", "result")
			if strings.TrimSpace(det) == "" {
				det = cmd
			}
			d.emit(Event{
				Kind:       "tool_end",
				ToolID:     itemID,
				ToolName:   name,
				ToolKind:   typ,
				ToolStatus: st,
				Command:    cmd,
				ToolDetail: det,
				Cwd:        itemCwd,
			})
		} else {
			d.markToolStarted(itemID)
			d.emit(Event{
				Kind:       "tool_start",
				ToolID:     itemID,
				ToolName:   name,
				ToolKind:   typ,
				ToolStatus: "running",
				Command:    cmd,
				ToolDetail: cmd,
				Cwd:        itemCwd,
			})
		}

	case "fileChange":
		name, det, targetPath := codexFileChangeSummary(item)
		if strings.TrimSpace(det) == "" {
			det = strVal(item, "aggregatedOutput", "output", "result")
		}
		if completed {
			d.markToolCompleted(itemID)
			d.emit(Event{
				Kind:       "tool_end",
				ToolID:     itemID,
				ToolName:   name,
				ToolKind:   typ,
				ToolStatus: st,
				TargetPath: targetPath,
				ToolDetail: det,
			})
		} else {
			d.markToolStarted(itemID)
			d.emit(Event{
				Kind:       "tool_start",
				ToolID:     itemID,
				ToolName:   name,
				ToolKind:   typ,
				ToolStatus: "running",
				TargetPath: targetPath,
				ToolDetail: det,
			})
		}

	case "mcpToolCall", "dynamicToolCall":
		name := typ
		if t := strVal(item, "tool", "name"); t != "" {
			name = t
		}
		name = codexSingleLineToolName(name, 80)
		if name == "" {
			name = typ
		}
		if completed {
			d.markToolCompleted(itemID)
			d.emit(Event{
				Kind:       "tool_end",
				ToolID:     itemID,
				ToolName:   name,
				ToolKind:   typ,
				ToolStatus: st,
				ToolDetail: strVal(item, "aggregatedOutput", "output", "result"),
			})
		} else {
			d.markToolStarted(itemID)
			d.emit(Event{
				Kind:       "tool_start",
				ToolID:     itemID,
				ToolName:   name,
				ToolKind:   typ,
				ToolStatus: "running",
			})
		}

	case "webSearch":
		q := strVal(item, "query")
		name := "webSearch"
		if q != "" {
			name = codexSingleLineToolName("Search: "+q, 80)
		}
		if completed {
			d.markToolCompleted(itemID)
			d.emit(Event{Kind: "tool_end", ToolID: itemID, ToolName: name, ToolKind: "search", ToolStatus: st, ToolDetail: q})
		} else {
			d.markToolStarted(itemID)
			d.emit(Event{Kind: "tool_start", ToolID: itemID, ToolName: name, ToolKind: "search", ToolStatus: "running", ToolDetail: q})
		}

	case "imageView":
		p := strVal(item, "path")
		if completed {
			d.markToolCompleted(itemID)
			d.emit(Event{Kind: "tool_end", ToolID: itemID, ToolName: "imageView", ToolKind: "read", ToolStatus: st, TargetPath: p, ToolDetail: p})
		} else {
			d.markToolStarted(itemID)
			d.emit(Event{Kind: "tool_start", ToolID: itemID, ToolName: "imageView", ToolKind: "read", ToolStatus: "running", TargetPath: p, ToolDetail: p})
		}

	case "imageGeneration":
		sp := strVal(item, "savedPath", "revisedPrompt", "failure")
		if completed {
			d.markToolCompleted(itemID)
			d.emit(Event{Kind: "tool_end", ToolID: itemID, ToolName: "imageGeneration", ToolKind: "generate", ToolStatus: st, ToolDetail: sp})
		} else {
			d.markToolStarted(itemID)
			d.emit(Event{Kind: "tool_start", ToolID: itemID, ToolName: "imageGeneration", ToolKind: "generate", ToolStatus: "running", ToolDetail: strVal(item, "revisedPrompt")})
		}

	case "collabAgentToolCall":
		card := codexCollabCard(item, completed)
		mainTID := d.currentThreadID()
		if mainTID != "" && len(card.ThreadIDs) > 0 {
			filtered := card.ThreadIDs[:0]
			for _, tid := range card.ThreadIDs {
				if tid != mainTID {
					filtered = append(filtered, tid)
				}
			}
			card.ThreadIDs = filtered
		}
		d.mu.Lock()
		d.subagents[card.ID] = &card
		if p := strings.TrimSpace(card.Prompt); p != "" {
			if d.subagentPrompts == nil {
				d.subagentPrompts = map[string]string{}
			}
			for _, tid := range card.ThreadIDs {
				d.subagentPrompts[tid] = p
			}
		}
		d.mu.Unlock()
		d.emit(Event{Kind: "activity_upsert", Activity: &card})

	case "subAgentActivity":
		if agentTID := strings.TrimSpace(strVal(item, "agentThreadId")); agentTID != "" && agentTID == d.currentThreadID() {
			return
		}
		card := d.mergeCodexSubAgentActivity(item, completed)
		d.emit(Event{Kind: "activity_upsert", Activity: &card})

	case "enteredReviewMode":
		rev := strVal(item, "review")
		if rev == "" {
			rev = "Code review"
		}
		d.emit(Event{
			Kind: "activity_upsert",
			Activity: &ActivityCard{
				ID:     "review-" + itemID,
				Kind:   "review",
				Title:  rev,
				Status: "running",
			},
		})

	case "exitedReviewMode":
		rev := strVal(item, "review")
		if rev == "" {
			rev = "Code review completed"
		}
		d.emit(Event{
			Kind: "activity_upsert",
			Activity: &ActivityCard{
				ID:     "review-" + itemID,
				Kind:   "review",
				Title:  rev,
				Status: "done",
			},
		})

	case "contextCompaction":
		if completed {
			d.mu.Lock()
			d.turnCompacted = true
			d.mu.Unlock()
			d.emit(Event{Kind: "compacted", Text: "Context compacted"})
		}

	default:
		if completed && itemID != "" {
			d.mu.Lock()
			wasActive := d.activeTools[itemID]
			if wasActive {
				delete(d.activeTools, itemID)
				delete(d.toolBuf, itemID)
				if d.completedTools == nil {
					d.completedTools = map[string]bool{}
				}
				d.completedTools[itemID] = true
			}
			d.mu.Unlock()
			if wasActive {
				d.emit(Event{
					Kind:       "tool_end",
					ToolID:     itemID,
					ToolStatus: st,
					ToolDetail: strVal(item, "aggregatedOutput", "output"),
				})
			}
		}
	}
}

func codexCollabCard(item map[string]any, completed bool) ActivityCard {
	id := "sub-" + strVal(item, "id")
	tool := strVal(item, "tool")
	if tool == "" {
		tool = "collabAgent"
	}
	prompt := strVal(item, "prompt")
	title := tool
	if prompt != "" {
		first := strings.SplitN(strings.TrimSpace(prompt), "\n", 2)[0]
		if len([]rune(first)) > 56 {
			first = string([]rune(first)[:56]) + "…"
		}
		title = tool + ": " + first
	}
	var threadIDs []string
	for _, raw := range sliceVal(item, "receiverThreadIds") {
		if s, ok := raw.(string); ok && strings.TrimSpace(s) != "" {
			threadIDs = append(threadIDs, s)
		}
	}
	var steps []WidgetStep
	if states := mapVal(item, "agentsStates"); states != nil {
		for tid, raw := range states {
			sm, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			sst := normalizeActivityStatus(strVal(sm, "status"))
			msg := strVal(sm, "message")
			stTitle := shortThreadID(tid)
			if msg != "" {
				stTitle += " · " + msg
			}
			steps = append(steps, WidgetStep{
				Title:  stTitle,
				Status: sst,
				Detail: strVal(sm, "status"),
			})
		}
	}
	st := normalizeActivityStatus(strVal(item, "status"))
	if completed && st == "running" {
		st = "done"
	}
	return ActivityCard{
		ID:        id,
		Kind:      "subagent",
		Title:     title,
		Role:      tool,
		Model:     strVal(item, "model"),
		Effort:    strVal(item, "reasoningEffort"),
		Prompt:    prompt,
		Status:    st,
		ThreadIDs: threadIDs,
		Steps:     steps,
	}
}

func (d *codexDriver) mergeCodexSubAgentActivity(item map[string]any, completed bool) ActivityCard {
	agentTID := strVal(item, "agentThreadId")
	if agentTID == "" {
		agentTID = strVal(item, "id")
	}
	id := "sub-" + agentTID
	path := strVal(item, "agentPath")
	if path == "" {
		path = "subagent " + shortThreadID(agentTID)
	}
	kind := strVal(item, "kind")
	st := normalizeActivityStatus(kind)
	if completed && kind == "completed" {
		st = "done"
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	prev := d.subagents[id]
	var card ActivityCard
	if prev != nil {
		card = *cloneActivityCard(prev)
	} else {
		card = ActivityCard{
			ID:        id,
			Kind:      "subagent",
			Title:     path,
			Role:      "subAgent",
			ThreadIDs: []string{agentTID},
		}
	}
	if m := strVal(item, "model"); m != "" {
		card.Model = m
	}
	if e := strVal(item, "reasoningEffort"); e != "" {
		card.Effort = e
	}
	if path != "" {
		card.Title = path
	}
	card.Status = st
	if kind != "" {
		card.Steps = append(card.Steps, WidgetStep{
			Title:  kind,
			Status: st,
		})
	}
	cp := *cloneActivityCard(&card)
	d.subagents[id] = &cp
	return card
}

func (d *codexDriver) handleRequestUserInput(rawID json.RawMessage, params map[string]any) {
	var qs []codexUserQuestion
	var userQs []UserQuestion
	var opts []ApprovalOption
	title := "Input requested"
	var detailParts []string
	for idx, raw := range sliceVal(params, "questions") {
		qm, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		qid := firstNonEmpty(strVal(qm, "id"), fmt.Sprintf("q%d", idx+1))
		hdr := strVal(qm, "header")
		qText := strVal(qm, "question")
		isOther, _ := qm["isOther"].(bool)
		isSecret, _ := qm["isSecret"].(bool)
		if hdr != "" && title == "Input requested" {
			title = hdr
		}
		if qText != "" {
			detailParts = append(detailParts, qText)
		}
		cq := codexUserQuestion{ID: qid}
		var qOpts []QuestionOption
		for _, ro := range sliceVal(qm, "options") {
			if om, ok := ro.(map[string]any); ok {
				lbl := strVal(om, "label", "title")
				desc := strVal(om, "description")
				if lbl != "" {
					qOpts = append(qOpts, QuestionOption{
						ID:          lbl,
						Label:       lbl,
						Description: desc,
					})
					ao := ApprovalOption{ID: lbl, Label: lbl, Kind: "choice"}
					cq.Options = append(cq.Options, ao)
					if len(qs) == 0 {
						opts = append(opts, ao)
					}
				}
			}
		}
		userQs = append(userQs, UserQuestion{
			ID:         qid,
			Header:     hdr,
			Question:   qText,
			Options:    qOpts,
			AllowOther: isOther || len(qOpts) == 0,
			IsSecret:   isSecret,
		})
		qs = append(qs, cq)
	}
	if len(opts) == 0 {
		opts = []ApprovalOption{
			{ID: "accept", Label: "Continue", Kind: "choice"},
			{ID: "cancel", Label: "Cancel", Kind: "reject"},
		}
	}
	appID := fmt.Sprintf("codex-ui-%d", d.nextID.Add(1))
	d.mu.Lock()
	d.userInputs[appID] = codexPendingUserInput{rawID: rawID, questions: qs}
	d.mu.Unlock()
	d.emit(Event{
		Kind:       "approval_request",
		ApprovalID: appID,
		ToolName:   "requestUserInput",
		Text:       title,
		ToolDetail: strings.Join(detailParts, "\n"),
		RiskLevel:  RiskLow,
		Options:    opts,
		Questions:  userQs,
	})
}

func (d *codexDriver) handlePermissionsApproval(rawID json.RawMessage, params map[string]any) {
	perms := params["permissions"]
	d.mu.Lock()
	yolo := d.opts.Yolo
	d.mu.Unlock()
	if yolo {
		granted := any(map[string]any{})
		if perms != nil {
			granted = perms
		}
		_ = d.wr.writeJSON(map[string]any{
			"id":     rawID,
			"result": map[string]any{"permissions": granted, "scope": "turn"},
		})
		return
	}
	appID := fmt.Sprintf("codex-perm-%d", d.nextID.Add(1))
	d.mu.Lock()
	d.permApprovals[appID] = codexPendingPerm{rawID: rawID, permissions: perms}
	d.mu.Unlock()
	reason := strVal(params, "reason")
	if reason == "" {
		reason = "Permission profile expansion requested"
	}
	det := reason
	if b, err := json.MarshalIndent(perms, "", "  "); err == nil && string(b) != "null" {
		det = reason + "\n" + string(b)
	}
	d.emit(Event{
		Kind:       "approval_request",
		ApprovalID: appID,
		ToolName:   "permissions",
		Text:       reason,
		ToolDetail: det,
		RiskLevel:  RiskHigh,
		Options: []ApprovalOption{
			{ID: "turn", Label: "Approve (turn)", Kind: "allow_once"},
			{ID: "session", Label: "Allow (session)", Kind: "allow_always"},
			{ID: "deny", Label: "Deny", Kind: "reject"},
		},
	})
}

func (d *codexDriver) handleExecOrFileApproval(rawID json.RawMessage, method string, params map[string]any) {
	d.mu.Lock()
	yolo := d.opts.Yolo
	d.mu.Unlock()
	if yolo {
		_ = d.wr.writeJSON(map[string]any{
			"id":     rawID,
			"result": map[string]any{"decision": "accept"},
		})
		return
	}
	appID := fmt.Sprintf("codex-app-%d", d.nextID.Add(1))
	d.mu.Lock()
	d.approvals[appID] = rawID
	d.mu.Unlock()
	toolName := "commandExecution"
	if method == "item/fileChange/requestApproval" {
		toolName = "fileChange"
	}
	cmdText := strVal(params, "command")
	grantRoot := strVal(params, "grantRoot")
	targetPath := grantRoot
	diffText := strVal(params, "diff")
	var detailParts []string
	reqCwd := strVal(params, "cwd", "workdir", "workingDirectory")
	if reqCwd != "" {
		d.emitCwdIfChanged(reqCwd)
		detailParts = append(detailParts, "cwd: "+reqCwd)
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
		title = method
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
		Cwd:         reqCwd,
		RiskLevel:   risk,
		Destructive: destructive,
		Options: []ApprovalOption{
			{ID: "accept", Label: "Approve", Kind: "allow_once"},
			{ID: "acceptForSession", Label: "Allow Always", Kind: "allow_always"},
			{ID: "decline", Label: "Deny", Kind: "reject"},
		},
	})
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
	var defaultModelID string
	for _, item := range sliceVal(m, "data", "models") {
		mm, ok := item.(map[string]any)
		if !ok {
			continue
		}
		id := strVal(mm, "id", "model")
		if id == "" {
			continue
		}
		if isDef, _ := mm["isDefault"].(bool); isDef && defaultModelID == "" {
			defaultModelID = id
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
		if defaultModelID == "" {
			defaultModelID = list[0].ID
		}
		d.mu.Lock()
		if d.serverModel == "" {
			d.serverModel = defaultModelID
		}
		d.mu.Unlock()
		d.emit(Event{Kind: "models", Models: list})
	}
}

func (d *codexDriver) fetchCollaborationModes() {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	seen := map[string]bool{}
	var modes []ModeOption
	for _, base := range defaultCodexModes {
		seen[base.ID] = true
		modes = append(modes, base)
	}
	if res, err := d.call(ctx, "collaborationMode/list", map[string]any{}); err == nil && len(res) > 0 {
		var m map[string]any
		if json.Unmarshal(res, &m) == nil {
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
		}
		if len(modes) > len(defaultCodexModes) {
			d.emit(Event{Kind: "mode", Modes: append([]ModeOption(nil), modes...)})
		}
	}
	prevLen := len(modes)
	if res, err := d.call(ctx, "permissionProfile/list", map[string]any{}); err == nil && len(res) > 0 {
		var m map[string]any
		if json.Unmarshal(res, &m) == nil {
			for _, item := range sliceVal(m, "data", "profiles") {
				if s, ok := item.(string); ok && s != "" && !seen[s] {
					seen[s] = true
					modes = append(modes, ModeOption{ID: s, Name: strings.TrimPrefix(s, ":")})
				} else if pm, ok := item.(map[string]any); ok {
					id := strVal(pm, "id", "name")
					if id != "" && !seen[id] {
						seen[id] = true
						modes = append(modes, ModeOption{ID: id, Name: strVal(pm, "displayName", "name"), Description: strVal(pm, "description")})
					}
				}
			}
		}
	}
	if len(modes) > prevLen {
		d.emit(Event{Kind: "mode", Modes: modes})
	}
}

func (d *codexDriver) fetchCatalog() {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	cwd := strings.TrimSpace(d.opts.Cwd)
	if cwd == "" {
		cwd = "."
	}
	var mentions []SlashCommand
	byName := map[string]SlashCommand{}
	addMention := func(sc SlashCommand) {
		n := strings.TrimPrefix(strings.TrimSpace(sc.Name), "$")
		if n == "" {
			return
		}
		sc.Name = n
		sc.Prefix = "$"
		key := strings.ToLower(n)
		if _, exists := byName[key]; exists {
			return
		}
		byName[key] = sc
		mentions = append(mentions, sc)
	}

	// 1. skills/list
	if res, err := d.call(ctx, "skills/list", map[string]any{"cwds": []string{cwd}}); err == nil && len(res) > 0 {
		var m map[string]any
		if json.Unmarshal(res, &m) == nil {
			for _, bucket := range sliceVal(m, "data") {
				bm, ok := bucket.(map[string]any)
				if !ok {
					continue
				}
				for _, raw := range sliceVal(bm, "skills") {
					sm, ok := raw.(map[string]any)
					if !ok {
						continue
					}
					if en, exists := sm["enabled"].(bool); exists && !en {
						continue
					}
					iface := mapVal(sm, "interface")
					desc := strVal(sm, "shortDescription", "description")
					if desc == "" && iface != nil {
						desc = strVal(iface, "shortDescription")
					}
					disp := ""
					if iface != nil {
						disp = strVal(iface, "displayName")
					}
					addMention(SlashCommand{
						Name:        strVal(sm, "name"),
						DisplayName: disp,
						Description: desc,
						Kind:        "skill",
						Prefix:      "$",
						Path:        strVal(sm, "path"),
					})
				}
			}
		}
	}

	// 2. plugin/installed
	if res, err := d.call(ctx, "plugin/installed", map[string]any{}); err == nil && len(res) > 0 {
		var m map[string]any
		if json.Unmarshal(res, &m) == nil {
			for _, mp := range sliceVal(m, "marketplaces") {
				mpm, ok := mp.(map[string]any)
				if !ok {
					continue
				}
				for _, raw := range sliceVal(mpm, "plugins") {
					pm, ok := raw.(map[string]any)
					if !ok {
						continue
					}
					if en, exists := pm["enabled"].(bool); exists && !en {
						continue
					}
					pid := strVal(pm, "id", "name")
					name := strVal(pm, "name", "id")
					iface := mapVal(pm, "interface")
					desc := strVal(pm, "description")
					disp := ""
					if iface != nil {
						disp = strVal(iface, "displayName")
						if desc == "" {
							desc = strVal(iface, "shortDescription", "description")
						}
					}
					p := strVal(pm, "path")
					if p == "" && pid != "" {
						p = "plugin://" + pid
					}
					addMention(SlashCommand{
						Name:        name,
						DisplayName: disp,
						Description: desc,
						Kind:        "plugin",
						Prefix:      "$",
						Path:        p,
					})
				}
			}
		}
	}

	// 3. app/installed
	if res, err := d.call(ctx, "app/installed", map[string]any{}); err == nil && len(res) > 0 {
		var m map[string]any
		if json.Unmarshal(res, &m) == nil {
			for _, raw := range sliceVal(m, "apps") {
				am, ok := raw.(map[string]any)
				if !ok {
					continue
				}
				if en, exists := am["enabled"].(bool); exists && !en {
					continue
				}
				aid := strVal(am, "id")
				name := strVal(am, "runtimeName", "name", "id")
				p := ""
				if aid != "" {
					p = "app://" + aid
				}
				addMention(SlashCommand{
					Name:        name,
					Description: "Installed Codex app",
					Kind:        "app",
					Prefix:      "$",
					Path:        p,
				})
			}
		}
	}

	d.mu.Lock()
	d.mentionsByName = byName
	d.mu.Unlock()
	d.emit(Event{Kind: "mentions", Mentions: mentions})
}

func codexCwdFilter(cwd string) any {
	c := strings.TrimSpace(cwd)
	if c == "" || c == "." {
		return nil
	}
	if len(c) >= 3 && ((c[0] >= 'a' && c[0] <= 'z') || (c[0] >= 'A' && c[0] <= 'Z')) && c[1] == ':' && (c[2] == '\\' || c[2] == '/') {
		up := strings.ToUpper(c[:1]) + c[1:]
		lo := strings.ToLower(c[:1]) + c[1:]
		if up != lo {
			return []string{up, lo}
		}
	}
	return c
}

func (d *codexDriver) listThreadPage(ctx context.Context, params map[string]any) ([]SavedSession, string, error) {
	res, err := d.call(ctx, "thread/list", params)
	if err != nil {
		return nil, "", err
	}
	var m map[string]any
	if json.Unmarshal(res, &m) != nil {
		return nil, "", nil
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
		title := strVal(tm, "name", "threadName", "title")
		if title == "" {
			title = SanitizeSessionTitle(strVal(tm, "preview"), 64)
		}
		updatedAt := parseFlexibleTime(tm["updatedAt"])
		if updatedAt.IsZero() {
			updatedAt = parseFlexibleTime(tm["updated_at"])
		}
		if updatedAt.IsZero() {
			updatedAt = parseFlexibleTime(tm["createdAt"])
		}
		if updatedAt.IsZero() {
			updatedAt = parseFlexibleTime(tm["created_at"])
		}
		out = append(out, SavedSession{
			AgentID:   "codex",
			SessionID: tid,
			TargetID:  d.opts.TargetID,
			Cwd:       strVal(tm, "cwd"),
			Title:     title,
			UpdatedAt: updatedAt,
			Source:    "codex",
		})
	}
	return out, strVal(m, "nextCursor"), nil
}

func (d *codexDriver) ListSessions(ctx context.Context) ([]SavedSession, error) {
	allSources := []string{"cli", "vscode", "exec", "appServer"}
	byID := map[string]SavedSession{}
	merge := func(items []SavedSession) {
		for _, ss := range items {
			if ss.SessionID == "" {
				continue
			}
			if prev, ok := byID[ss.SessionID]; ok {
				if prev.Title == "" {
					prev.Title = ss.Title
				}
				if ss.UpdatedAt.After(prev.UpdatedAt) {
					prev.UpdatedAt = ss.UpdatedAt
				}
				byID[ss.SessionID] = prev
				continue
			}
			byID[ss.SessionID] = ss
		}
	}

	var firstErr error
	// Pass 1: current directory (up to 2 pages = 200 sessions) across all providers & interactive sources.
	if cwdFilter := codexCwdFilter(d.opts.Cwd); cwdFilter != nil {
		cursor := ""
		for page := 0; page < 2; page++ {
			params := map[string]any{
				"limit":          100,
				"cwd":            cwdFilter,
				"modelProviders": []string{},
				"sourceKinds":    allSources,
				"sortKey":        "updated_at",
			}
			if cursor != "" {
				params["cursor"] = cursor
			}
			items, next, err := d.listThreadPage(ctx, params)
			if err != nil {
				if page == 0 {
					// Graceful fallback for older Codex servers that reject extended filter params.
					fbParams := map[string]any{"limit": 100}
					if single := strings.TrimSpace(d.opts.Cwd); single != "" && single != "." {
						fbParams["cwd"] = single
					}
					if fbItems, _, fbErr := d.listThreadPage(ctx, fbParams); fbErr == nil {
						merge(fbItems)
					} else {
						firstErr = err
					}
				}
				break
			}
			merge(items)
			if next == "" || len(items) == 0 {
				break
			}
			cursor = next
		}
	}

	// Pass 2: global recent sessions so "All directories" & symlinked paths also appear.
	globalParams := map[string]any{
		"limit":          50,
		"modelProviders": []string{},
		"sourceKinds":    allSources,
		"sortKey":        "updated_at",
	}
	if items, _, err := d.listThreadPage(ctx, globalParams); err == nil {
		merge(items)
	} else {
		if fbItems, _, fbErr := d.listThreadPage(ctx, map[string]any{"limit": 50}); fbErr == nil {
			merge(fbItems)
		} else if len(byID) == 0 {
			if firstErr != nil {
				return nil, firstErr
			}
			return nil, err
		}
	}

	out := make([]SavedSession, 0, len(byID))
	for _, ss := range byID {
		out = append(out, ss)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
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
		turnID := strVal(tm, "id")
		turnTS := parseEntryTimestamp(tm["timestamp"])
		if turnTS.IsZero() {
			turnTS = parseEntryTimestamp(tm["createdAt"])
		}
		if turnTS.IsZero() {
			turnTS = parseEntryTimestamp(tm["created_at"])
		}
		for _, rawItem := range sliceVal(tm, "items") {
			im, ok := rawItem.(map[string]any)
			if !ok {
				continue
			}
			itemTS := parseEntryTimestamp(im["timestamp"])
			if itemTS.IsZero() {
				itemTS = parseEntryTimestamp(im["createdAt"])
			}
			if itemTS.IsZero() {
				itemTS = parseEntryTimestamp(im["created_at"])
			}
			if itemTS.IsZero() {
				itemTS = turnTS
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
					out = append(out, Entry{ID: nextID("cx-u"), Kind: EntryUser, Timestamp: itemTS, Text: t, TurnID: turnID})
				}
			case "agentMessage":
				if t := strVal(im, "text"); t != "" {
					out = append(out, Entry{ID: nextID("cx-a"), Kind: EntryAssistant, Timestamp: itemTS, Text: t, TurnID: turnID})
				}
			case "reasoning":
				if t := strVal(im, "summary", "text"); t != "" {
					out = append(out, Entry{ID: nextID("cx-r"), Kind: EntryThought, Text: t, TurnID: turnID})
				}
			case "commandExecution":
				cmd := codexCommandString(im["command"])
				name := codexSingleLineToolName(cmd, 80)
				if name == "" {
					name = "commandExecution"
				}
				det := strVal(im, "aggregatedOutput", "output", "result")
				if strings.TrimSpace(det) == "" {
					det = cmd
				}
				out = append(out, Entry{
					ID:         nextID("cx-t"),
					Kind:       EntryToolCall,
					ToolName:   name,
					ToolKind:   "commandExecution",
					ToolStatus: normalizeCodexToolStatus(strVal(im, "status"), true),
					Command:    cmd,
					ToolDetail: det,
					TurnID:     turnID,
				})
			case "fileChange":
				name, det, targetPath := codexFileChangeSummary(im)
				if strings.TrimSpace(det) == "" {
					det = strVal(im, "aggregatedOutput", "output", "result")
				}
				out = append(out, Entry{
					ID:         nextID("cx-t"),
					Kind:       EntryToolCall,
					ToolName:   name,
					ToolKind:   "fileChange",
					ToolStatus: normalizeCodexToolStatus(strVal(im, "status"), true),
					TargetPath: targetPath,
					ToolDetail: det,
					TurnID:     turnID,
				})
			case "mcpToolCall", "dynamicToolCall":
				typ := strVal(im, "type")
				name := codexSingleLineToolName(strVal(im, "tool", "name", "type"), 80)
				if name == "" {
					name = typ
				}
				out = append(out, Entry{
					ID:         nextID("cx-t"),
					Kind:       EntryToolCall,
					ToolName:   name,
					ToolKind:   typ,
					ToolStatus: normalizeCodexToolStatus(strVal(im, "status"), true),
					ToolDetail: strVal(im, "aggregatedOutput", "output", "result"),
					TurnID:     turnID,
				})
			case "collabAgentToolCall":
				card := codexCollabCard(im, true)
				out = append(out, Entry{
					ID:            nextID("cx-sub"),
					Kind:          EntryActivity,
					Activity:      &card,
					SubagentRunID: card.ID,
					TurnID:        turnID,
				})
			}
		}
	}
	return out
}
