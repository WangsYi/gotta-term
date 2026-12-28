package workspace

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"gotta/internal/browserpane"
	"gotta/internal/mcphub"
)

// sessionBrowserBridge exposes a lightweight, cache-safe per-session MCP server
// ("gotta-browser") on Gotta's loopback HTTP listener with 7 compact static tools:
//   - browser_open: lazy-opens or navigates the session's browser pane
//   - browser_snapshot: returns compact numbered-ref interactive DOM snapshot
//   - browser_act: runs one action and returns an updated compact snapshot
//   - browser_batch: executes multiple steps in ONE round-trip (Skydive-style)
//   - browser_eval: evaluates JavaScript inside the active page
//   - browser_screenshot: captures a PNG screenshot via WebView.CapturePage
//   - browser_request_takeover: pauses automation and asks the user to take over
//
// Cache-safety contract:
//   - Opt-in at session launch ONLY (never mutated mid-conversation).
//   - Tool names, descriptions, and schemas are 100% static and sorted by name
//     so LLM prompt prefix caches stay warm across turns and sessions.
type sessionBrowserBridge struct {
	sessionKey string
	w          *Workspace
	hub        *mcphub.Server

	mu     sync.Mutex
	pane   *browserpane.Pane
	closed bool
}

func newSessionBrowserBridge(w *Workspace, hub *mcphub.Server) *sessionBrowserBridge {
	buf := make([]byte, 8)
	_, _ = rand.Read(buf)
	b := &sessionBrowserBridge{
		sessionKey: "br-" + hex.EncodeToString(buf),
		w:          w,
		hub:        hub,
	}
	b.registerTools()
	return b
}

// Close unregisters the session's MCP tools and detaches the browser pane marker.
// Note: it leaves any user-opened browser tab alive so the user can inspect it;
// closing the tab destroys WebView2 immediately.
func (b *sessionBrowserBridge) Close() {
	if b == nil {
		return
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	p := b.pane
	b.pane = nil
	b.mu.Unlock()
	if b.hub != nil {
		b.hub.UnregisterSession(b.sessionKey)
	}
	if p != nil && !p.Exited() {
		p.SetAgentAttached(false)
	}
}

func wrapBrowserTool(fn func(context.Context, json.RawMessage) (any, error)) mcphub.ToolHandler {
	return func(ctx context.Context, args map[string]any) (string, error) {
		raw, err := json.Marshal(args)
		if err != nil {
			return "", err
		}
		res, err := fn(ctx, raw)
		if err != nil {
			return "", err
		}
		b, err := json.Marshal(res)
		if err != nil {
			return "", err
		}
		return string(b), nil
	}
}

func (b *sessionBrowserBridge) registerTools() {
	if b.hub == nil {
		return
	}
	b.hub.RegisterSessionTool(b.sessionKey, mcphub.ToolDef{
		Name:        "browser_act",
		Description: "Perform one browser action (click, type, scroll, wait, back, forward, reload) and return a compact updated snapshot in the same call.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action":     map[string]any{"type": "string", "enum": []string{"click", "type", "scroll", "wait", "back", "forward", "reload"}},
				"ref":        map[string]any{"type": "string"},
				"selector":   map[string]any{"type": "string"},
				"text":       map[string]any{"type": "string"},
				"clear":      map[string]any{"type": "boolean"},
				"submit":     map[string]any{"type": "boolean"},
				"dir":        map[string]any{"type": "string", "enum": []string{"up", "down", "top", "bottom"}},
				"amount":     map[string]any{"type": "integer"},
				"timeout_ms": map[string]any{"type": "integer"},
				"snapshot":   map[string]any{"type": "boolean"},
			},
			"required": []string{"action"},
		},
	}, wrapBrowserTool(b.handleAct))

	b.hub.RegisterSessionTool(b.sessionKey, mcphub.ToolDef{
		Name:        "browser_batch",
		Description: "Execute an ordered array of browser steps (open, click, type, scroll, wait, eval, back, forward, reload) in a single round-trip, stopping immediately on error or user takeover, then return a compact snapshot.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"steps": map[string]any{
					"type":  "array",
					"items": map[string]any{"type": "object"},
				},
				"snapshot": map[string]any{"type": "boolean"},
			},
			"required": []string{"steps"},
		},
	}, wrapBrowserTool(b.handleBatch))

	b.hub.RegisterSessionTool(b.sessionKey, mcphub.ToolDef{
		Name:        "browser_eval",
		Description: "Evaluate JavaScript in the active built-in browser page and return its JSON result.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"js": map[string]any{"type": "string"},
			},
			"required": []string{"js"},
		},
	}, wrapBrowserTool(b.handleEval))

	b.hub.RegisterSessionTool(b.sessionKey, mcphub.ToolDef{
		Name:        "browser_open",
		Description: "Open or navigate the built-in browser pane (lazy-started, split right by default) and optionally return a compact ref snapshot.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"url":      map[string]any{"type": "string"},
				"split":    map[string]any{"type": "boolean"},
				"snapshot": map[string]any{"type": "boolean"},
			},
			"required": []string{"url"},
		},
	}, wrapBrowserTool(b.handleOpen))

	b.hub.RegisterSessionTool(b.sessionKey, mcphub.ToolDef{
		Name:        "browser_request_takeover",
		Description: "Pause agent browser control and ask the user to take over (e.g. login, 2FA, CAPTCHA).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"reason": map[string]any{"type": "string"},
			},
			"required": []string{"reason"},
		},
	}, wrapBrowserTool(b.handleRequestTakeover))

	b.hub.RegisterSessionTool(b.sessionKey, mcphub.ToolDef{
		Name:        "browser_screenshot",
		Description: "Capture a PNG screenshot (base64) of the active built-in browser page.",
		InputSchema: map[string]any{
			"type":       "object",
			"properties": map[string]any{},
		},
	}, wrapBrowserTool(b.handleScreenshot))

	b.hub.RegisterSessionTool(b.sessionKey, mcphub.ToolDef{
		Name:        "browser_snapshot",
		Description: "Return a compact numbered-ref interactive DOM snapshot (url, title, refs, visible text excerpt).",
		InputSchema: map[string]any{
			"type":       "object",
			"properties": map[string]any{},
		},
	}, wrapBrowserTool(b.handleSnapshot))
}

func (b *sessionBrowserBridge) livePane() *browserpane.Pane {
	b.mu.Lock()
	p := b.pane
	b.mu.Unlock()
	if p != nil && !p.Exited() {
		return p
	}
	return nil
}

func (b *sessionBrowserBridge) ensurePane(rawURL string, split bool) (*browserpane.Pane, error) {
	if p := b.livePane(); p != nil {
		if err := p.CheckAgentAllowed(); err != nil {
			return p, err
		}
		p.SetAgentAttached(true)
		if strings.TrimSpace(rawURL) != "" {
			p.Navigate(rawURL)
		}
		return p, nil
	}
	if b.w == nil {
		return nil, errors.New("workspace unavailable")
	}
	ch := make(chan *browserpane.Pane, 1)
	b.w.post(func() {
		var p *browserpane.Pane
		if split {
			p = b.w.OpenBrowserSplit(rawURL)
		} else {
			p = b.w.OpenBrowser(rawURL)
		}
		if p != nil {
			p.SetAgentAttached(true)
		}
		ch <- p
	})
	select {
	case p := <-ch:
		b.mu.Lock()
		b.pane = p
		b.mu.Unlock()
		return p, nil
	case <-time.After(3 * time.Second):
		return nil, errors.New("timed out opening browser pane")
	}
}

func pausedPayload(p *browserpane.Pane) map[string]any {
	out := map[string]any{
		"ok":     false,
		"paused": true,
		"reason": "user_took_over",
	}
	if p != nil {
		out["url"] = p.URL()
		out["title"] = p.Title()
	}
	return out
}

func (b *sessionBrowserBridge) handleOpen(ctx context.Context, args json.RawMessage) (any, error) {
	var in struct {
		URL      string `json:"url"`
		Split    *bool  `json:"split"`
		Snapshot *bool  `json:"snapshot"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return nil, err
	}
	split := true
	if in.Split != nil {
		split = *in.Split
	}
	p, err := b.ensurePane(in.URL, split)
	if err != nil {
		if errors.Is(err, browserpane.ErrUserTookOver) {
			return pausedPayload(p), nil
		}
		return nil, err
	}
	if werr := p.WaitReady(ctx, 6*time.Second); werr != nil {
		return map[string]any{"ok": false, "url": p.URL(), "error": werr.Error()}, nil
	}
	out := map[string]any{"ok": true, "url": p.URL(), "title": p.Title()}
	wantSnap := in.Snapshot == nil || *in.Snapshot
	if wantSnap {
		if snap, serr := p.Snapshot(ctx); serr == nil {
			out["snapshot"] = snap
		}
	}
	return out, nil
}

func (b *sessionBrowserBridge) handleSnapshot(ctx context.Context, _ json.RawMessage) (any, error) {
	p := b.livePane()
	if p == nil {
		return map[string]any{"ok": false, "error": "no browser pane open; call browser_open first"}, nil
	}
	snap, err := p.Snapshot(ctx)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	return map[string]any{
		"ok":       true,
		"paused":   p.IsUserControlling(),
		"snapshot": snap,
	}, nil
}

func (b *sessionBrowserBridge) handleAct(ctx context.Context, args json.RawMessage) (any, error) {
	p := b.livePane()
	if p == nil {
		return map[string]any{"ok": false, "error": "no browser pane open; call browser_open first"}, nil
	}
	if p.IsUserControlling() {
		return pausedPayload(p), nil
	}
	var in struct {
		browserpane.BatchStep
		Snapshot *bool `json:"snapshot"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return nil, err
	}
	res, err := p.RunBatch(ctx, []browserpane.BatchStep{in.BatchStep})
	if errors.Is(err, browserpane.ErrUserTookOver) {
		return pausedPayload(p), nil
	}
	out := map[string]any{"ok": err == nil, "url": p.URL(), "title": p.Title()}
	if len(res) > 0 {
		out["step"] = res[0]
	}
	if err != nil {
		out["error"] = err.Error()
		return out, nil
	}
	wantSnap := in.Snapshot == nil || *in.Snapshot
	if wantSnap {
		if snap, serr := p.Snapshot(ctx); serr == nil {
			out["snapshot"] = snap
		}
	}
	return out, nil
}

func (b *sessionBrowserBridge) handleBatch(ctx context.Context, args json.RawMessage) (any, error) {
	p := b.livePane()
	if p == nil {
		// Allow batch starting with open to lazily create the browser pane.
		var peek struct {
			Steps []browserpane.BatchStep `json:"steps"`
		}
		if err := json.Unmarshal(args, &peek); err != nil {
			return nil, err
		}
		if len(peek.Steps) == 0 || (strings.ToLower(peek.Steps[0].Action) != "open" && strings.ToLower(peek.Steps[0].Action) != "navigate") {
			return map[string]any{"ok": false, "error": "no browser pane open; call browser_open first"}, nil
		}
		var err error
		p, err = b.ensurePane(peek.Steps[0].URL, true)
		if err != nil {
			if errors.Is(err, browserpane.ErrUserTookOver) {
				return pausedPayload(p), nil
			}
			return nil, err
		}
	}
	if p.IsUserControlling() {
		return pausedPayload(p), nil
	}
	var in struct {
		Steps    []browserpane.BatchStep `json:"steps"`
		Snapshot *bool                   `json:"snapshot"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return nil, err
	}
	stepsRes, err := p.RunBatch(ctx, in.Steps)
	if errors.Is(err, browserpane.ErrUserTookOver) {
		out := pausedPayload(p)
		out["steps"] = stepsRes
		return out, nil
	}
	out := map[string]any{
		"ok":    err == nil,
		"url":   p.URL(),
		"title": p.Title(),
		"steps": stepsRes,
	}
	if err != nil {
		out["error"] = err.Error()
	}
	wantSnap := in.Snapshot == nil || *in.Snapshot
	if wantSnap {
		if snap, serr := p.Snapshot(ctx); serr == nil {
			out["snapshot"] = snap
		}
	}
	return out, nil
}

func (b *sessionBrowserBridge) handleEval(ctx context.Context, args json.RawMessage) (any, error) {
	p := b.livePane()
	if p == nil {
		return map[string]any{"ok": false, "error": "no browser pane open; call browser_open first"}, nil
	}
	if p.IsUserControlling() {
		return pausedPayload(p), nil
	}
	var in struct {
		JS string `json:"js"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return nil, err
	}
	res, err := p.Eval(ctx, in.JS)
	if errors.Is(err, browserpane.ErrUserTookOver) {
		return pausedPayload(p), nil
	}
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	return map[string]any{"ok": true, "result": res}, nil
}

func (b *sessionBrowserBridge) handleScreenshot(_ context.Context, _ json.RawMessage) (any, error) {
	p := b.livePane()
	if p == nil {
		return map[string]any{"ok": false, "error": "no browser pane open; call browser_open first"}, nil
	}
	png, err := p.CapturePNG()
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, nil
	}
	return map[string]any{
		"ok":        true,
		"mime_type": "image/png",
		"data_b64":  base64.StdEncoding.EncodeToString(png),
		"url":       p.URL(),
		"title":     p.Title(),
	}, nil
}

func (b *sessionBrowserBridge) handleRequestTakeover(_ context.Context, args json.RawMessage) (any, error) {
	var in struct {
		Reason string `json:"reason"`
	}
	_ = json.Unmarshal(args, &in)
	p := b.livePane()
	if p == nil {
		return map[string]any{"ok": false, "error": "no browser pane open"}, nil
	}
	p.TakeOver(in.Reason)
	return pausedPayload(p), nil
}
