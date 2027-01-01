package agentcfg

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAgySpecAndGeminiLoginMethods(t *testing.T) {
	agy, ok := FindSpec("agy")
	if !ok {
		t.Fatal("missing agy spec")
	}
	if agy.Format != FormatAgySettings {
		t.Fatalf("agy.Format = %q, want %q", agy.Format, FormatAgySettings)
	}
	if agy.ConfigRelPath != ".gemini/antigravity-cli/settings.json" {
		t.Fatalf("agy.ConfigRelPath = %q", agy.ConfigRelPath)
	}
	if !agy.SupportsStructuredEditor() {
		t.Fatal("expected agy to support structured editor")
	}
	if len(agy.LoginMethods) == 0 {
		t.Fatal("expected agy LoginMethods to be populated")
	}

	gem, ok := FindSpec("gemini")
	if !ok {
		t.Fatal("missing gemini spec")
	}
	if len(gem.LoginMethods) == 0 {
		t.Fatal("expected gemini LoginMethods to be populated")
	}
}

func TestAgyRoundTripPreservesUnknownKeys(t *testing.T) {
	spec, _ := FindSpec("agy")
	raw := `{
  "model": "Orchestrator (Neon)",
  "toolPermission": "always-proceed",
  "agentMode": "plan",
  "trustedWorkspaces": ["E:\\work\\warp-go", "D:\\code\\yun"],
  "title": {"type": "command", "command": "echo hi"},
  "extraFlag": true
}`
	doc := ParseDoc(spec, raw, "", "")
	if doc.ParseErr != "" {
		t.Fatalf("unexpected ParseErr: %s", doc.ParseErr)
	}
	if doc.DefaultModel != "Orchestrator (Neon)" {
		t.Fatalf("DefaultModel = %q", doc.DefaultModel)
	}
	if doc.ToolPermission != "always-proceed" {
		t.Fatalf("ToolPermission = %q", doc.ToolPermission)
	}
	if doc.AgentMode != "plan" {
		t.Fatalf("AgentMode = %q", doc.AgentMode)
	}
	if len(doc.Providers) != 1 || len(doc.Providers[0].Models) != 1 || doc.Providers[0].Models[0].ID != "Orchestrator (Neon)" {
		t.Fatalf("unexpected Providers: %+v", doc.Providers)
	}

	cloned := doc.Clone()
	if cloned.ToolPermission != "always-proceed" || cloned.AgentMode != "plan" {
		t.Fatalf("Clone dropped agy fields: %+v", cloned)
	}

	for _, tp := range AgyToolPermissionOptions() {
		doc.DefaultModel = "gemini-4-neon-high"
		doc.ToolPermission = tp
		doc.AgentMode = "edit"
		out, _, _, err := RenderDoc(doc)
		if err != nil {
			t.Fatalf("RenderDoc(%q) failed: %v", tp, err)
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(out), &m); err != nil {
			t.Fatalf("rendered invalid JSON: %v\n%s", err, out)
		}
		if m["model"] != "gemini-4-neon-high" || m["toolPermission"] != tp || m["agentMode"] != "edit" {
			t.Fatalf("rendered fields mismatch for %q: %+v", tp, m)
		}
		if m["extraFlag"] != true {
			t.Fatalf("lost extraFlag: %+v", m)
		}
		ws, ok := m["trustedWorkspaces"].([]any)
		if !ok || len(ws) != 2 {
			t.Fatalf("lost trustedWorkspaces: %+v", m["trustedWorkspaces"])
		}
		titleMap, ok := m["title"].(map[string]any)
		if !ok || titleMap["type"] != "command" || titleMap["command"] != "echo hi" {
			t.Fatalf("lost title object: %+v", m["title"])
		}
	}

	// Clearing agentMode removes it while preserving unknown keys.
	doc.AgentMode = ""
	out, _, _, err := RenderDoc(doc)
	if err != nil {
		t.Fatalf("RenderDoc clear agentMode failed: %v", err)
	}
	if strings.Contains(out, `"agentMode"`) || !strings.Contains(out, `"trustedWorkspaces"`) {
		t.Fatalf("unexpected cleared output:\n%s", out)
	}
}

func TestAgyRejectsInvalidToolPermissionAndHandlesEmptyAndBadJSON(t *testing.T) {
	spec, _ := FindSpec("agy")

	emptyDoc := ParseDoc(spec, "", "", "")
	emptyDoc.DefaultModel = "gemini-4-neon-high"
	emptyDoc.ToolPermission = "auto"
	out, _, _, err := RenderDoc(emptyDoc)
	if err != nil {
		t.Fatalf("RenderDoc empty failed: %v", err)
	}
	if !strings.Contains(out, `"toolPermission": "auto"`) {
		t.Fatalf("unexpected empty render:\n%s", out)
	}

	badTP := ParseDoc(spec, `{"model":"m1"}`, "", "")
	badTP.ToolPermission = "yolo-forever"
	if _, _, _, err := RenderDoc(badTP); err == nil {
		t.Fatal("expected error for invalid toolPermission")
	}

	badJSON := ParseDoc(spec, `{broken`, "", "")
	if badJSON.ParseErr == "" {
		t.Fatal("expected ParseErr for malformed JSON")
	}
}
