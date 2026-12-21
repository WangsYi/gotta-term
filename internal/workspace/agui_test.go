package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
	"gotta/internal/i18n"
	"gotta/internal/mcphub"
	"gotta/internal/settings"
)

func callSessionMCP(t *testing.T, hub *mcphub.Server, key, tool string, args map[string]any) (string, bool) {
	t.Helper()
	payload := map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      tool,
			"arguments": args,
		},
	}
	b, _ := json.Marshal(payload)
	req, _ := http.NewRequest(http.MethodPost, hub.SessionURL(key), bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+hub.Token())
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("callSessionMCP %s: %v", tool, err)
	}
	defer resp.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode %s: %v", tool, err)
	}
	res, _ := out["result"].(map[string]any)
	isErr, _ := res["isError"].(bool)
	content, _ := res["content"].([]any)
	if len(content) > 0 {
		first, _ := content[0].(map[string]any)
		txt, _ := first["text"].(string)
		return txt, isErr
	}
	return "", isErr || out["error"] != nil
}

func TestAGUIBridgeWidgetsFormStateAndInspector(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()
	w.mcpStore = mcphub.NewStore(filepath.Join(t.TempDir(), "mcp.json"))
	hub := w.ensureMCPHub()

	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:   "agy",
		AgentName: "Antigravity (agy)",
		Protocol:  "ACP",
		TargetID:  "local",
		Cwd:       t.TempDir(),
		State:     agentproto.StateIdle,
	})
	bridge := newSessionUIBridge(w, hub)
	defer bridge.Close()
	bridge.BindSession(sess)

	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{
		TargetID: "local",
		AgentID:  "agy",
		Cwd:      sess.Snapshot().Cwd,
		Label:    "AG-UI",
	})
	pane.uiBridge = bridge
	w.pushTabIn(pane, "AG-UI", w.curSpaceKey())

	// 1. ui_render_widget over loopback HTTP.
	out, isErr := callSessionMCP(t, hub, bridge.sessionKey, "ui_render_widget", map[string]any{
		"id":    "m-card",
		"title": "Build Metrics",
		"tone":  "success",
		"nodes": []any{
			map[string]any{
				"type": "metric_row",
				"metrics": []any{
					map[string]any{"label": "Tests", "value": "30/30", "tone": "success"},
				},
			},
		},
	})
	if isErr || !strings.Contains(out, "m-card") {
		t.Fatalf("ui_render_widget = %q err=%v", out, isErr)
	}

	// 2. ui_patch_state (snapshot + ops) over loopback HTTP.
	_, isErr = callSessionMCP(t, hub, bridge.sessionKey, "ui_patch_state", map[string]any{
		"snapshot": map[string]any{
			"channel": "stable",
			"tasks": []any{
				map[string]any{"title": "Ship beta", "done": false},
			},
		},
	})
	if isErr {
		t.Fatalf("ui_patch_state snapshot failed")
	}
	_, isErr = callSessionMCP(t, hub, bridge.sessionKey, "ui_patch_state", map[string]any{
		"ops": []any{
			map[string]any{"op": "replace", "path": "/channel", "value": "beta"},
		},
	})
	if isErr {
		t.Fatalf("ui_patch_state ops failed")
	}

	// 3. ui_ask_form blocks until user submits in UI.
	formResCh := make(chan string, 1)
	go func() {
		res, ferr := callSessionMCP(t, hub, bridge.sessionKey, "ui_ask_form", map[string]any{
			"id":           "f-rel",
			"title":        "Confirm Target",
			"submit_label": "Go Ship",
			"fields": []any{
				map[string]any{"name": "tag", "label": "Tag", "kind": "text", "default": "v0.2.0-beta.2", "required": true},
			},
		})
		if ferr {
			formResCh <- "ERR:" + res
			return
		}
		formResCh <- res
	}()

	// Wait for form entry to appear.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		found := false
		for _, e := range sess.Snapshot().Entries {
			if e.Widget != nil && e.Widget.ID == "f-rel" {
				found = true
				break
			}
		}
		if found {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	w.OpenStateDrawer()
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()
	tt.Advance(250 * time.Millisecond)

	for _, want := range []string{"Build Metrics", "30/30", "Confirm Target", "Go Ship", i18n.T("gotta.inspector.tab_state"), "Ship beta"} {
		if !tt.HasText(want) {
			t.Fatalf("UI missing %q: %v", want, tt.Texts())
		}
	}

	// Click Submit on the blocking form widget.
	if err := tt.Click("Go Ship"); err != nil {
		t.Fatalf("click Go Ship: %v", err)
	}
	select {
	case fres := <-formResCh:
		if !strings.Contains(fres, `"submitted":true`) || !strings.Contains(fres, "v0.2.0-beta.2") {
			t.Fatalf("ui_ask_form result = %q", fres)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for ui_ask_form response")
	}

	// 4. Toggle checklist item in State drawer -> pending sync pill + undo.
	if err := tt.Click("Ship beta"); err != nil {
		t.Fatalf("click task checkbox in state drawer: %v", err)
	}
	tt.Frame()
	if len(sess.Snapshot().ClientStatePatch) != 1 {
		t.Fatalf("expected 1 client state patch op, got %+v", sess.Snapshot().ClientStatePatch)
	}
	if !tt.HasText(i18n.T("gotta.state.pending_sync", 1)) {
		t.Fatalf("expected pending sync badge in UI: %v", tt.Texts())
	}
	if !sess.UndoClientState() || len(sess.Snapshot().ClientStatePatch) != 0 {
		t.Fatalf("UndoClientState failed to clear patch")
	}

	// Re-apply and test JSON view switch.
	_, _ = sess.PatchSharedState([]agentproto.JSONPatchOp{{Op: "replace", Path: "/tasks/0/done", Value: true}}, true)
	if err := tt.Click(i18n.T("gotta.state.view_json")); err != nil {
		t.Fatalf("click JSON view: %v", err)
	}
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.state.recent_changes")) {
		t.Fatalf("JSON view missing recent changes: %v", tt.Texts())
	}

	// 5. Settings -> Features exposes agent_expose_ui_mcp checked by default.
	if !settings.Current().Values().AgentExposeUIMCP {
		t.Fatalf("expected AgentExposeUIMCP default true")
	}
	w.OpenSettingsPage("features")
	tt.Frame()
	uiLbl := i18n.T("gotta.features.agent_expose_ui_mcp")
	if !tt.HasText(uiLbl) {
		t.Fatalf("Features missing %q: %v", uiLbl, tt.Texts())
	}
	if err := tt.Click(uiLbl); err != nil {
		t.Fatalf("click expose_ui_mcp: %v", err)
	}
	tt.Frame()
	if settings.Current().Values().AgentExposeUIMCP {
		t.Fatalf("expected AgentExposeUIMCP toggled to false")
	}
	// Restore default true for cleanliness.
	settings.Current().Set(func(v *settings.Values) { v.AgentExposeUIMCP = true })

	// Verify context consumption clears pending patch.
	consumed := sess.ConsumeClientStateContext()
	if !strings.Contains(consumed, "<shared-state-update>") {
		t.Fatalf("ConsumeClientStateContext = %q", consumed)
	}
	_ = context.Background()
}

func TestAGUIEditableApprovalCommandAndDemoScene(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	w.OpenAGUIDemo()
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()
	tt.Advance(250 * time.Millisecond)

	for _, want := range []string{
		"发布检查矩阵",
		"确认发布参数",
		"子代理: verifier",
		i18n.T("gotta.approval.edit_cmd"),
		i18n.T("gotta.inspector.tab_state"),
	} {
		if !tt.HasText(want) {
			t.Fatalf("AG-UI demo missing %q: %v", want, tt.Texts())
		}
	}

	// Open editable command editor on approval card.
	if err := tt.Click(i18n.T("gotta.approval.edit_cmd")); err != nil {
		t.Fatalf("click edit_cmd: %v", err)
	}
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.approval.apply_edit")) {
		t.Fatalf("expected apply_edit button after clicking edit_cmd: %v", tt.Texts())
	}
}
