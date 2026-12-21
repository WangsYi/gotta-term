package agentproto

import (
	"strings"
	"testing"
)

func TestApplyJSONPatchAndWidgetNormalization(t *testing.T) {
	doc := map[string]any{
		"channel": "stable",
		"tasks": []any{
			map[string]any{"title": "Bump version", "done": false},
		},
		"nested": map[string]any{"a/b": "v1"},
	}
	next, changes, err := ApplyJSONPatch(doc, []JSONPatchOp{
		{Op: "replace", Path: "/channel", Value: "beta"},
		{Op: "replace", Path: "/tasks/0/done", Value: true},
		{Op: "add", Path: "/tasks/-", Value: map[string]any{"title": "Build NSIS", "done": false}},
		{Op: "replace", Path: "/nested/a~1b", Value: "v2"},
		{Op: "add", Path: "/extra", Value: 42},
	})
	if err != nil {
		t.Fatalf("ApplyJSONPatch: %v", err)
	}
	if len(changes) != 5 {
		t.Fatalf("changes len = %d, want 5", len(changes))
	}
	if doc["channel"] != "stable" {
		t.Fatalf("original doc mutated: %+v", doc)
	}
	if next["channel"] != "beta" {
		t.Fatalf("next channel = %v, want beta", next["channel"])
	}
	if got, ok := JSONPointerGet(next, "/tasks/0/done"); !ok || got != true {
		t.Fatalf("/tasks/0/done = %v ok=%v", got, ok)
	}
	if got, ok := JSONPointerGet(next, "/tasks/1/title"); !ok || got != "Build NSIS" {
		t.Fatalf("/tasks/1/title = %v ok=%v", got, ok)
	}
	if got, ok := JSONPointerGet(next, "/nested/a~1b"); !ok || got != "v2" {
		t.Fatalf("/nested/a~1b = %v ok=%v", got, ok)
	}

	// Remove op.
	removed, _, err := ApplyJSONPatch(next, []JSONPatchOp{{Op: "remove", Path: "/extra"}})
	if err != nil {
		t.Fatalf("remove patch: %v", err)
	}
	if _, ok := removed["extra"]; ok {
		t.Fatalf("expected /extra removed: %+v", removed)
	}

	// Widget normalization filters unknown node types and fills fallback IDs/status.
	norm := NormalizeWidgetSpec(WidgetSpec{
		Title: "Release",
		Tone:  "warning",
		Nodes: []WidgetNode{
			{Type: "unknown_script_eval", Title: "blocked"},
			{Type: "metric_row", Metrics: []WidgetMetric{{Label: "Tests", Value: "30/30", Tone: "success"}}},
			{Type: "form", Fields: []WidgetField{{Name: "channel", Kind: "select", Options: []string{"stable", "beta"}}}},
		},
	})
	if norm.Tone != "warn" || norm.Status != "active" || len(norm.Nodes) != 2 {
		t.Fatalf("NormalizeWidgetSpec unexpected: %+v", norm)
	}
	if norm.Nodes[0].ID == "" || norm.Nodes[1].Fields[0].Label != "channel" {
		t.Fatalf("NormalizeWidgetSpec missing fallback ids/labels: %+v", norm.Nodes)
	}
}

func TestSessionWidgetsActivityAndSharedState(t *testing.T) {
	sess := NewDemoSession(Snapshot{AgentID: "agy", State: StateIdle})
	sess.SetCapabilities(func(c *Capabilities) {
		c.GenerativeUI = true
		c.SharedState = true
		c.FrontendTools = true
	})

	wid := sess.UpsertWidget(WidgetSpec{
		ID:    "w-form",
		Title: "Confirm Release",
		Nodes: []WidgetNode{{Type: WidgetForm, Fields: []WidgetField{{Name: "tag", Label: "Tag"}}}},
	})
	if wid != "w-form" {
		t.Fatalf("UpsertWidget id = %q", wid)
	}
	// Upserting same ID updates in place without duplicating entries.
	sess.UpsertWidget(WidgetSpec{
		ID:    "w-form",
		Title: "Confirm Beta Release",
		Nodes: []WidgetNode{{Type: WidgetForm, Fields: []WidgetField{{Name: "tag", Label: "Tag"}}}},
	})
	if len(sess.Snapshot().Entries) != 1 || sess.Snapshot().Entries[0].Widget.Title != "Confirm Beta Release" {
		t.Fatalf("widget upsert did not update in place: %+v", sess.Snapshot().Entries)
	}
	if !sess.ResolveWidget("w-form", "submitted", map[string]any{"tag": "v0.2.0-beta.2"}) {
		t.Fatalf("ResolveWidget returned false")
	}
	if sess.Snapshot().Entries[0].Widget.Status != "submitted" {
		t.Fatalf("widget status = %q", sess.Snapshot().Entries[0].Widget.Status)
	}

	aid := sess.UpsertActivity(ActivityCard{ID: "sub-1", Kind: "subagent", Title: "Verifier", Status: "running"})
	sess.UpsertActivity(ActivityCard{ID: aid, Kind: "subagent", Title: "Verifier", Status: "done", Detail: "all green"})
	if len(sess.Snapshot().Entries) != 2 || sess.Snapshot().Entries[1].Activity.Status != "done" {
		t.Fatalf("activity upsert unexpected: %+v", sess.Snapshot().Entries)
	}

	sess.SetSharedStateSnapshot(map[string]any{"channel": "stable", "ready": false})
	if _, err := sess.PatchSharedState([]JSONPatchOp{{Op: "replace", Path: "/channel", Value: "beta"}}, true); err != nil {
		t.Fatalf("PatchSharedState(user): %v", err)
	}
	if snap := sess.Snapshot(); snap.SharedState["channel"] != "beta" || len(snap.ClientStatePatch) != 1 {
		t.Fatalf("unexpected state after user patch: %+v", snap.SharedState)
	}
	if !sess.UndoClientState() {
		t.Fatalf("UndoClientState returned false")
	}
	if snap := sess.Snapshot(); snap.SharedState["channel"] != "stable" || len(snap.ClientStatePatch) != 0 {
		t.Fatalf("unexpected state after undo: %+v", snap)
	}

	// Re-apply and consume into prompt context.
	_, _ = sess.PatchSharedState([]JSONPatchOp{{Op: "replace", Path: "/ready", Value: true}}, true)
	ctxBlock := sess.ConsumeClientStateContext()
	if !strings.Contains(ctxBlock, "<shared-state-update>") || !strings.Contains(ctxBlock, "/ready") {
		t.Fatalf("ConsumeClientStateContext = %q", ctxBlock)
	}
	if len(sess.Snapshot().ClientStatePatch) != 0 {
		t.Fatalf("expected ClientStatePatch cleared after consume")
	}
}
