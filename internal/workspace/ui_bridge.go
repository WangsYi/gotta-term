package workspace

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"gotta/internal/agentproto"
	"gotta/internal/mcphub"
)

type formWaitResult struct {
	submitted bool
	values    map[string]any
}

// sessionUIBridge exposes a lightweight per-session MCP server ("gotta-ui")
// on Gotta's loopback HTTP listener with 5 compact tools:
//   - ui_render_widget: renders a whitelisted native MyGo Generative UI card
//   - ui_ask_form: renders a blocking interactive form and returns submitted values
//   - ui_patch_state: updates the session's independent Shared State drawer
//   - ui_create_artifact: creates a versioned, annotatable deliverable in Artifacts
//   - ui_update_artifact: appends a new version to an existing deliverable artifact
type sessionUIBridge struct {
	sessionKey string
	w          *Workspace
	hub        *mcphub.Server

	mu       sync.Mutex
	sess     *agentproto.Session
	waiters  map[string]chan formWaitResult
	closed   bool
	closedCh chan struct{}
}

func newSessionUIBridge(w *Workspace, hub *mcphub.Server) *sessionUIBridge {
	buf := make([]byte, 8)
	_, _ = rand.Read(buf)
	b := &sessionUIBridge{
		sessionKey: "ui-" + hex.EncodeToString(buf),
		w:          w,
		hub:        hub,
		waiters:    map[string]chan formWaitResult{},
		closedCh:   make(chan struct{}),
	}
	b.registerTools()
	return b
}

func (b *sessionUIBridge) BindSession(sess *agentproto.Session) {
	if b == nil || sess == nil {
		return
	}
	b.mu.Lock()
	b.sess = sess
	b.mu.Unlock()
	sess.SetCapabilities(func(c *agentproto.Capabilities) {
		c.GenerativeUI = true
		c.SharedState = true
		c.FrontendTools = true
	})
}

func (b *sessionUIBridge) session() *agentproto.Session {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sess
}

func (b *sessionUIBridge) notifyUI() {
	if b.w != nil {
		b.w.post(func() { b.w.changed() })
	}
}

func (b *sessionUIBridge) registerTools() {
	if b.hub == nil {
		return
	}
	b.hub.RegisterSessionTool(b.sessionKey, mcphub.ToolDef{
		Name:        "ui_render_widget",
		Description: "Render a native interactive UI card (metric_row, kv_grid, table, checklist, form, progress_steps, action_bar, card) in this chat timeline.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":          map[string]any{"type": "string"},
				"title":       map[string]any{"type": "string"},
				"subtitle":    map[string]any{"type": "string"},
				"tone":        map[string]any{"type": "string", "enum": []string{"info", "success", "warn", "error"}},
				"collapsible": map[string]any{"type": "boolean"},
				"nodes":       map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
			},
			"required": []string{"nodes"},
		},
	}, b.handleRenderWidget)

	b.hub.RegisterSessionTool(b.sessionKey, mcphub.ToolDef{
		Name:        "ui_ask_form",
		Description: "Show a blocking interactive form in this chat timeline and wait for the user to submit or cancel.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":           map[string]any{"type": "string"},
				"title":        map[string]any{"type": "string"},
				"subtitle":     map[string]any{"type": "string"},
				"submit_label": map[string]any{"type": "string"},
				"cancel_label": map[string]any{"type": "string"},
				"fields":       map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
			},
			"required": []string{"fields"},
		},
	}, b.handleAskForm)

	b.hub.RegisterSessionTool(b.sessionKey, mcphub.ToolDef{
		Name:        "ui_patch_state",
		Description: "Replace or RFC 6902 patch this session's Shared State drawer.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"snapshot": map[string]any{"type": "object"},
				"ops":      map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
			},
		},
	}, b.handlePatchState)

	b.hub.RegisterSessionTool(b.sessionKey, mcphub.ToolDef{
		Name:        "ui_create_artifact",
		Description: "Create a versioned deliverable artifact (markdown, html, svg, diagram, or code) viewable and annotatable in the Artifacts inspector tab.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":      map[string]any{"type": "string"},
				"title":   map[string]any{"type": "string"},
				"kind":    map[string]any{"type": "string", "enum": []string{"markdown", "html", "svg", "diagram", "code"}},
				"lang":    map[string]any{"type": "string"},
				"content": map[string]any{"type": "string"},
				"summary": map[string]any{"type": "string"},
			},
			"required": []string{"title", "content"},
		},
	}, b.handleCreateArtifact)

	b.hub.RegisterSessionTool(b.sessionKey, mcphub.ToolDef{
		Name:        "ui_update_artifact",
		Description: "Publish a new revision (vN+1) of an existing session artifact.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":      map[string]any{"type": "string"},
				"title":   map[string]any{"type": "string"},
				"kind":    map[string]any{"type": "string", "enum": []string{"markdown", "html", "svg", "diagram", "code"}},
				"lang":    map[string]any{"type": "string"},
				"content": map[string]any{"type": "string"},
				"summary": map[string]any{"type": "string"},
			},
			"required": []string{"id", "content"},
		},
	}, b.handleUpdateArtifact)
}

func (b *sessionUIBridge) handleRenderWidget(ctx context.Context, args map[string]any) (string, error) {
	sess := b.session()
	if sess == nil {
		return "", fmt.Errorf("session not bound")
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return "", err
	}
	var spec agentproto.WidgetSpec
	if err := json.Unmarshal(raw, &spec); err != nil {
		return "", fmt.Errorf("invalid widget schema: %w", err)
	}
	spec.Status = "active"
	id := sess.UpsertWidget(spec)
	b.notifyUI()
	out, _ := json.Marshal(map[string]any{"widget_id": id, "status": "rendered"})
	return string(out), nil
}

func (b *sessionUIBridge) handleAskForm(ctx context.Context, args map[string]any) (string, error) {
	sess := b.session()
	if sess == nil {
		return "", fmt.Errorf("session not bound")
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return "", err
	}
	var req struct {
		ID          string                   `json:"id"`
		Title       string                   `json:"title"`
		Subtitle    string                   `json:"subtitle"`
		SubmitLabel string                   `json:"submit_label"`
		CancelLabel string                   `json:"cancel_label"`
		Fields      []agentproto.WidgetField `json:"fields"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return "", fmt.Errorf("invalid form args: %w", err)
	}
	if len(req.Fields) == 0 {
		return "", fmt.Errorf("ui_ask_form requires at least one field")
	}
	spec := agentproto.WidgetSpec{
		ID:       strings.TrimSpace(req.ID),
		Title:    req.Title,
		Subtitle: req.Subtitle,
		Tone:     "info",
		Status:   "active",
		Blocking: true,
		Nodes: []agentproto.WidgetNode{
			{
				ID:          "form",
				Type:        agentproto.WidgetForm,
				SubmitLabel: req.SubmitLabel,
				CancelLabel: req.CancelLabel,
				Fields:      req.Fields,
			},
		},
	}
	id := sess.UpsertWidget(spec)
	waitCh := make(chan formWaitResult, 1)
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return "", fmt.Errorf("ui bridge closed")
	}
	b.waiters[id] = waitCh
	b.mu.Unlock()
	b.notifyUI()

	cleanup := func() {
		b.mu.Lock()
		delete(b.waiters, id)
		b.mu.Unlock()
	}

	select {
	case res := <-waitCh:
		cleanup()
		out, _ := json.Marshal(map[string]any{
			"widget_id": id,
			"submitted": res.submitted,
			"cancelled": !res.submitted,
			"values":    res.values,
		})
		return string(out), nil
	case <-ctx.Done():
		cleanup()
		sess.ResolveWidget(id, "dismissed", nil)
		b.notifyUI()
		return "", ctx.Err()
	case <-b.closedCh:
		cleanup()
		return "", fmt.Errorf("session closed before form response")
	}
}

func (b *sessionUIBridge) handlePatchState(ctx context.Context, args map[string]any) (string, error) {
	sess := b.session()
	if sess == nil {
		return "", fmt.Errorf("session not bound")
	}
	if snapRaw, ok := args["snapshot"]; ok && snapRaw != nil {
		if snapMap, ok := snapRaw.(map[string]any); ok {
			sess.SetSharedStateSnapshot(snapMap)
			b.notifyUI()
			v := sess.Snapshot().StateVersion
			out, _ := json.Marshal(map[string]any{"ok": true, "version": v})
			return string(out), nil
		}
		return "", fmt.Errorf("snapshot must be an object")
	}
	if opsRaw, ok := args["ops"]; ok && opsRaw != nil {
		raw, err := json.Marshal(opsRaw)
		if err != nil {
			return "", err
		}
		var ops []agentproto.JSONPatchOp
		if err := json.Unmarshal(raw, &ops); err != nil {
			return "", fmt.Errorf("invalid ops array: %w", err)
		}
		ver, err := sess.PatchSharedState(ops, false)
		if err != nil {
			return "", err
		}
		b.notifyUI()
		out, _ := json.Marshal(map[string]any{"ok": true, "version": ver})
		return string(out), nil
	}
	return "", fmt.Errorf("ui_patch_state requires snapshot or ops")
}

func (b *sessionUIBridge) handleCreateArtifact(ctx context.Context, args map[string]any) (string, error) {
	return b.upsertArtifactTool(args, false)
}

func (b *sessionUIBridge) handleUpdateArtifact(ctx context.Context, args map[string]any) (string, error) {
	return b.upsertArtifactTool(args, true)
}

func (b *sessionUIBridge) upsertArtifactTool(args map[string]any, requireID bool) (string, error) {
	sess := b.session()
	if sess == nil {
		return "", fmt.Errorf("session not bound")
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return "", err
	}
	var req struct {
		ID      string `json:"id"`
		Title   string `json:"title"`
		Kind    string `json:"kind"`
		Lang    string `json:"lang"`
		Content string `json:"content"`
		Summary string `json:"summary"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return "", fmt.Errorf("invalid artifact args: %w", err)
	}
	if requireID && strings.TrimSpace(req.ID) == "" {
		return "", fmt.Errorf("ui_update_artifact requires id")
	}
	if strings.TrimSpace(req.Content) == "" {
		return "", fmt.Errorf("artifact content must not be empty")
	}
	art := sess.UpsertArtifact(req.ID, req.Title, req.Kind, req.Lang, req.Content, req.Summary)
	// Emit a compact deliverable activity card in the timeline so the user
	// can click straight into the Artifacts inspector tab.
	detail := art.Summary
	if detail == "" {
		detail = fmt.Sprintf("%s · v%d", art.Kind, art.Version)
	}
	sess.UpsertActivity(agentproto.ActivityCard{
		ID:     "artifact:" + art.ID,
		Kind:   "artifact",
		Title:  art.Title,
		Role:   art.Kind,
		Model:  fmt.Sprintf("v%d", art.Version),
		Detail: detail,
		Status: "done",
	})
	b.notifyUI()
	out, _ := json.Marshal(map[string]any{
		"artifact_id": art.ID,
		"title":       art.Title,
		"kind":        art.Kind,
		"version":     art.Version,
		"status":      "saved",
	})
	return string(out), nil
}

// ResolveForm records the user's submission or dismissal on a widget and wakes
// any blocking ui_ask_form MCP call waiting for that widgetID.
func (b *sessionUIBridge) ResolveForm(widgetID string, submitted bool, values map[string]any) {
	if b == nil {
		return
	}
	b.mu.Lock()
	sess := b.sess
	ch := b.waiters[widgetID]
	delete(b.waiters, widgetID)
	b.mu.Unlock()

	status := "dismissed"
	if submitted {
		status = "submitted"
	}
	if sess != nil {
		sess.ResolveWidget(widgetID, status, values)
	}
	if ch != nil {
		select {
		case ch <- formWaitResult{submitted: submitted, values: values}:
		default:
		}
	}
	b.notifyUI()
}

func (b *sessionUIBridge) Close() {
	if b == nil {
		return
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	close(b.closedCh)
	b.waiters = nil
	b.mu.Unlock()
	if b.hub != nil {
		b.hub.UnregisterSession(b.sessionKey)
	}
}
