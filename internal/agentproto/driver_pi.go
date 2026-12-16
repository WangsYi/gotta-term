package agentproto

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
)

type piDriver struct {
	tr     Transport
	wr     *lineWriter
	opts   SessionOpts
	emit   func(Event)
	nextID atomic.Int64

	mu     sync.Mutex
	ready  chan struct{}
	closed bool
}

func (d *piDriver) Name() string { return "Pi RPC" }

func (d *piDriver) Start(ctx context.Context, tr Transport, opts SessionOpts, emit func(Event)) error {
	d.tr = tr
	d.wr = &lineWriter{w: tr.Writer()}
	d.opts = opts
	d.emit = emit
	d.ready = make(chan struct{})

	go d.readLoop()

	if err := d.wr.writeJSON(map[string]any{
		"id":   "init-state",
		"type": "get_state",
	}); err != nil {
		return err
	}
	select {
	case <-d.ready:
		emit(Event{Kind: "state", State: StateIdle})
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (d *piDriver) SendPrompt(ctx context.Context, text string) error {
	id := fmt.Sprintf("p-%d", d.nextID.Add(1))
	d.emit(Event{Kind: "state", State: StateWorking})
	return d.wr.writeJSON(map[string]any{
		"id":      id,
		"type":    "prompt",
		"message": text,
	})
}

func (d *piDriver) RespondApproval(ctx context.Context, approvalID, optionID string, allow bool) error {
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
	prov, mid, hasSlash := strings.Cut(model, "/")
	if !hasSlash {
		mid = model
		prov = ""
	}
	payload := map[string]any{
		"id":      fmt.Sprintf("m-%d", d.nextID.Add(1)),
		"type":    "set_model",
		"modelId": mid,
	}
	if prov != "" {
		payload["provider"] = prov
	}
	if err := d.wr.writeJSON(payload); err != nil {
		return err
	}
	d.emit(Event{Kind: "model", Model: model})
	return nil
}

func (d *piDriver) SetThinking(_ context.Context, level string) error {
	level = strings.TrimSpace(level)
	if level == "" {
		return nil
	}
	return d.wr.writeJSON(map[string]any{
		"id":    fmt.Sprintf("t-%d", d.nextID.Add(1)),
		"type":  "set_thinking_level",
		"level": level,
	})
}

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

func (d *piDriver) Close() error {
	d.mu.Lock()
	d.closed = true
	d.mu.Unlock()
	return d.tr.Close()
}

func (d *piDriver) signalReady() {
	d.mu.Lock()
	if d.ready != nil {
		close(d.ready)
		d.ready = nil
	}
	d.mu.Unlock()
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
			if strVal(m, "id") == "init-state" {
				if data := mapVal(m, "data"); data != nil {
					if sid := strVal(data, "sessionId"); sid != "" {
						d.emit(Event{Kind: "session_id", SessionID: sid})
					}
					if mdl := strVal(data, "model"); mdl != "" {
						d.emit(Event{Kind: "model", Model: mdl})
					} else if mo := mapVal(data, "model"); mo != nil {
						if mid := strVal(mo, "id", "name"); mid != "" {
							d.emit(Event{Kind: "model", Model: mid})
						}
					}
				}
				d.signalReady()
				return
			}
			if ok, has := m["success"].(bool); has && !ok {
				errMsg := strVal(m, "error")
				if errMsg == "" {
					errMsg = "command failed"
				}
				d.emit(Event{Kind: "error", Err: errMsg})
			}

		case "agent_start", "turn_start":
			d.signalReady()
			d.emit(Event{Kind: "state", State: StateWorking})

		case "message_update":
			ame := mapVal(m, "assistantMessageEvent")
			if ame == nil {
				return
			}
			switch strVal(ame, "type") {
			case "text_delta":
				if delta := strVal(ame, "delta"); delta != "" {
					d.emit(Event{Kind: "text_delta", Text: delta})
				}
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
			name := strVal(m, "toolName")
			d.emit(Event{
				Kind:       "tool_start",
				ToolID:     strVal(m, "toolCallId"),
				ToolName:   name,
				ToolStatus: "running",
				ToolDetail: formatPiArgs(m["args"]),
			})

		case "tool_execution_update":
			d.emit(Event{
				Kind:       "tool_update",
				ToolID:     strVal(m, "toolCallId"),
				ToolName:   strVal(m, "toolName"),
				ToolStatus: "running",
				ToolDetail: formatPiArgs(m["partialResult"]),
			})

		case "tool_execution_end":
			st := "completed"
			if isErr, _ := m["isError"].(bool); isErr {
				st = "failed"
			}
			d.emit(Event{
				Kind:       "tool_end",
				ToolID:     strVal(m, "toolCallId"),
				ToolName:   strVal(m, "toolName"),
				ToolStatus: st,
				ToolDetail: formatPiArgs(m["result"]),
			})

		case "turn_end":
			if msg := mapVal(m, "message"); msg != nil {
				if u := mapVal(msg, "usage"); u != nil {
					d.emit(Event{
						Kind: "usage",
						Usage: &Usage{
							InputTokens:  intVal(u, "input"),
							OutputTokens: intVal(u, "output"),
						},
					})
				}
			}

		case "agent_end", "agent_settled":
			d.emit(Event{Kind: "turn_done"})

		case "extension_ui_request":
			method := strVal(m, "method")
			reqID := strVal(m, "id")
			title := strVal(m, "title", "message")
			if method == "confirm" || method == "select" {
				d.mu.Lock()
				yolo := d.opts.Yolo
				d.mu.Unlock()
				if yolo {
					_ = d.wr.writeJSON(map[string]any{
						"type":      "extension_ui_response",
						"id":        reqID,
						"confirmed": true,
					})
					return
				}
				opts := []ApprovalOption{
					{ID: "allow", Label: "Allow", Kind: "allow_once"},
					{ID: "deny", Label: "Deny", Kind: "reject"},
				}
				if rawOpts := sliceVal(m, "options"); len(rawOpts) > 0 {
					opts = nil
					for _, o := range rawOpts {
						if s, ok := o.(string); ok {
							opts = append(opts, ApprovalOption{ID: s, Label: s, Kind: "allow_once"})
						}
					}
				}
				d.emit(Event{
					Kind:       "approval_request",
					ApprovalID: reqID,
					Text:       title,
					ToolDetail: strVal(m, "message"),
					Options:    opts,
				})
			}
		}
	})
	_ = d.tr.Wait()
	d.signalReady()
	d.mu.Lock()
	closed := d.closed
	d.mu.Unlock()
	if !closed {
		d.emit(Event{Kind: "exited"})
	}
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
