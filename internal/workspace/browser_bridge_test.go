package workspace

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"gotta/internal/mcphub"
	"gotta/internal/settings"
)

func TestBrowserMCPDefaultOffAndCacheSafeSchema(t *testing.T) {
	testStore(t)
	if settings.Current().Values().AgentExposeBrowserMCP {
		t.Fatal("expected AgentExposeBrowserMCP default false for prompt-cache safety")
	}

	w := newWS(t)
	defer w.CloseSources()
	hub := w.ensureMCPHub()
	if hub == nil {
		t.Fatal("expected MCP hub")
	}

	b1 := newSessionBrowserBridge(w, hub)
	defer b1.Close()
	b2 := newSessionBrowserBridge(w, hub)
	defer b2.Close()

	tools1 := hub.SessionTools(b1.sessionKey)
	tools2 := hub.SessionTools(b2.sessionKey)
	if len(tools1) != 7 {
		t.Fatalf("expected 7 compact browser tools, got %d", len(tools1))
	}

	// Tool names, order, descriptions, and schemas must be 100% identical across
	// sessions so LLM prompt prefix caches remain valid.
	raw1, _ := json.Marshal(tools1)
	raw2, _ := json.Marshal(tools2)
	if !reflect.DeepEqual(raw1, raw2) {
		t.Fatalf("browser MCP tool schemas are not deterministic across sessions:\n%s\n!=\n%s", raw1, raw2)
	}
	wantNames := []string{
		"browser_act",
		"browser_batch",
		"browser_eval",
		"browser_open",
		"browser_request_takeover",
		"browser_screenshot",
		"browser_snapshot",
	}
	for i, want := range wantNames {
		if tools1[i].Name != want {
			t.Fatalf("tool[%d] = %q, want %q", i, tools1[i].Name, want)
		}
	}

	// Verify descriptor shape and clean unregister on Close.
	desc, ok := hub.SessionMCPDescriptor("gotta-browser", b1.sessionKey)
	if !ok || desc["name"] != "gotta-browser" {
		t.Fatalf("unexpected browser MCP descriptor: %+v ok=%v", desc, ok)
	}
	b1.Close()
	if got := hub.SessionTools(b1.sessionKey); len(got) != 0 {
		t.Fatalf("expected 0 tools after Close, got %d", len(got))
	}

	// Verify takeover returns paused payload cleanly.
	p := w.OpenBrowser("")
	b2.mu.Lock()
	b2.pane = p
	b2.mu.Unlock()
	p.SetAgentAttached(true)

	raw, err := b2.handleRequestTakeover(context.Background(), json.RawMessage(`{"reason":"2FA required"}`))
	if err != nil {
		t.Fatalf("handleRequestTakeover: %v", err)
	}
	m, _ := raw.(map[string]any)
	if m["paused"] != true || m["reason"] != "user_took_over" {
		t.Fatalf("expected paused user_took_over payload, got %+v", raw)
	}
	actRes, err := b2.handleAct(context.Background(), json.RawMessage(`{"action":"click","ref":"e1"}`))
	if err != nil {
		t.Fatalf("handleAct while paused: %v", err)
	}
	am, _ := actRes.(map[string]any)
	if am["paused"] != true || am["reason"] != "user_took_over" {
		t.Fatalf("expected act blocked while user controls browser, got %+v", actRes)
	}

	var _ *mcphub.Server = hub
}
