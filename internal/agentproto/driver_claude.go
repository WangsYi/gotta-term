package agentproto

import (
	"context"
	"encoding/json"
	"sync"
)

type claudeDriver struct {
	tr     Transport
	wr     *lineWriter
	opts   SessionOpts
	emit   func(Event)
	mu     sync.Mutex
	closed bool
}

func (d *claudeDriver) Name() string { return "Stream JSON" }

func (d *claudeDriver) Start(ctx context.Context, tr Transport, opts SessionOpts, emit func(Event)) error {
	d.tr = tr
	d.wr = &lineWriter{w: tr.Writer()}
	d.opts = opts
	d.emit = emit
	go d.readLoop()
	if opts.ResumeSessionID != "" || opts.ContinueLatest {
		if hist := LoadLocalHistoryEntries("claude", opts.ResumeSessionID, opts.Cwd); len(hist) > 0 {
			emit(Event{Kind: "history", Entries: hist})
		}
	}
	emit(Event{Kind: "state", State: StateIdle})
	return nil
}

func (d *claudeDriver) SendPrompt(ctx context.Context, text string) error {
	d.emit(Event{Kind: "state", State: StateWorking})
	return d.wr.writeJSON(map[string]any{
		"type": "user",
		"message": map[string]any{
			"role":    "user",
			"content": text,
		},
	})
}

func (d *claudeDriver) RespondApproval(ctx context.Context, approvalID, optionID string, allow bool) error {
	behavior := "deny"
	if allow {
		behavior = "allow"
	}
	return d.wr.writeJSON(map[string]any{
		"type": "control_response",
		"response": map[string]any{
			"subtype":    "success",
			"request_id": approvalID,
			"response":   map[string]any{"behavior": behavior},
		},
	})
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
}

func (d *claudeDriver) SetModel(ctx context.Context, model string) error {
	if model == "" {
		return nil
	}
	return d.SendPrompt(ctx, "/model "+model)
}

func (d *claudeDriver) SetThinking(context.Context, string) error { return nil }
func (d *claudeDriver) Compact(ctx context.Context) error          { return d.SendPrompt(ctx, "/compact") }
func (d *claudeDriver) ClearSession(ctx context.Context) error     { return d.SendPrompt(ctx, "/clear") }

func (d *claudeDriver) Close() error {
	d.mu.Lock()
	d.closed = true
	d.mu.Unlock()
	return d.tr.Close()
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
			if sid := strVal(m, "session_id"); sid != "" {
				d.emit(Event{Kind: "session_id", SessionID: sid})
			}
			mdl := strVal(m, "model")
			if mdl != "" {
				d.emit(Event{Kind: "model", Model: mdl})
			}
			if rawCmds := sliceVal(m, "slash_commands"); len(rawCmds) > 0 {
				var cmds []SlashCommand
				for _, item := range rawCmds {
					if s, ok := item.(string); ok && s != "" {
						cmds = append(cmds, SlashCommand{Name: s})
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
			if mdl := strVal(msg, "model"); mdl != "" {
				d.emit(Event{Kind: "model", Model: mdl})
			}
			for _, blk := range sliceVal(msg, "content") {
				bm, ok := blk.(map[string]any)
				if !ok {
					continue
				}
				switch strVal(bm, "type") {
				case "image":
					if ib := imageFromMap(bm); ib != nil {
						d.emit(Event{Kind: "image", Image: ib})
					}
				case "tool_use":
					d.emit(Event{
						Kind:       "tool_start",
						ToolID:     strVal(bm, "id"),
						ToolName:   strVal(bm, "name"),
						ToolStatus: "running",
						ToolDetail: formatPiArgs(bm["input"]),
					})
				}
			}

		case "user":
			msg := mapVal(m, "message")
			if msg == nil {
				return
			}
			for _, blk := range sliceVal(msg, "content") {
				bm, ok := blk.(map[string]any)
				if !ok {
					continue
				}
				if strVal(bm, "type") == "tool_result" {
					st := "completed"
					if isErr, _ := bm["is_error"].(bool); isErr {
						st = "failed"
					}
					d.emit(Event{
						Kind:       "tool_end",
						ToolID:     strVal(bm, "tool_use_id"),
						ToolStatus: st,
						ToolDetail: formatPiArgs(bm["content"]),
					})
				}
			}

		case "control_request":
			reqID := strVal(m, "request_id")
			req := mapVal(m, "request")
			tool := strVal(req, "tool_name", "subtype")
			detail := formatPiArgs(req["input"])
			d.mu.Lock()
			yolo := d.opts.Yolo
			d.mu.Unlock()
			if yolo {
				_ = d.RespondApproval(context.Background(), reqID, "allow", true)
				return
			}
			d.emit(Event{
				Kind:       "approval_request",
				ApprovalID: reqID,
				Text:       tool,
				ToolDetail: detail,
				Options: []ApprovalOption{
					{ID: "allow", Label: "Allow", Kind: "allow_once"},
					{ID: "deny", Label: "Deny", Kind: "reject"},
				},
			})

		case "result":
			if u := mapVal(m, "usage"); u != nil {
				d.emit(Event{
					Kind: "usage",
					Usage: &Usage{
						InputTokens:  intVal(u, "input_tokens"),
						OutputTokens: intVal(u, "output_tokens"),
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
