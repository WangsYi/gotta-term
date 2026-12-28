package agentcfg

import (
	"strings"
	"testing"
	"time"
)

func TestMiniMaxYAMLRoundTripPreservesUnknownFields(t *testing.T) {
	spec, ok := FindSpec("minimax")
	if !ok {
		t.Fatal("missing minimax spec")
	}
	if !spec.SupportsStructuredEditor() || !spec.SupportsMulti {
		t.Fatalf("unexpected minimax spec flags: %+v", spec)
	}
	if spec.ConfigRelPath != ".minimax/config.yaml" || spec.AuthRelPath != ".minimax/auth/auth.json" {
		t.Fatalf("unexpected minimax paths: %+v", spec)
	}

	raw := `# MiniMax user config
defaultModel: "my-relay/MiniMax-M3"
defaultModelVariant: standard
permissionMode: auto
minimaxModelSource: token_plan
telemetry:
  enabled: false

custom_provider:
  my-relay:
    baseURL: "https://relay.example.com/v1"
    apiKey: "sk-relay-123"
    apiFormat: "openai-completions"
    headers:
      X-Custom: "keep-me"
    models:
      MiniMax-M3: {}
      MiniMax-M3.1-Flash:
        capabilities:
          support_image: true
  opt-relay:
    options:
      baseURL: "https://opt.example.com/v1"
      apiKey: "sk-opt-456"
    models:
      MiniMax-M4: {}
`
	authRaw := `{"access_token":"secret-tok-xyz","refresh_token":"secret-ref","email":"dev@example.com","expiresAt":4102444800000}`
	doc := ParseDoc(spec, raw, "", authRaw)
	if doc.DefaultModel != "my-relay/MiniMax-M3" {
		t.Fatalf("DefaultModel = %q", doc.DefaultModel)
	}
	if doc.ActiveProvider != "my-relay" {
		t.Fatalf("ActiveProvider = %q", doc.ActiveProvider)
	}
	if len(doc.Providers) != 2 {
		t.Fatalf("expected 2 providers, got %d: %+v", len(doc.Providers), doc.Providers)
	}
	if doc.Providers[0].BaseURL != "https://relay.example.com/v1" || doc.Providers[0].APIKey != "sk-relay-123" {
		t.Fatalf("unexpected provider[0]: %+v", doc.Providers[0])
	}
	if len(doc.Providers[0].Models) != 2 || !doc.Providers[0].Models[1].Images {
		t.Fatalf("unexpected provider[0].Models: %+v", doc.Providers[0].Models)
	}
	if doc.Providers[1].BaseURL != "https://opt.example.com/v1" || doc.Providers[1].APIKey != "sk-opt-456" {
		t.Fatalf("unexpected options-based provider[1]: %+v", doc.Providers[1])
	}
	if !doc.AuthConfigured || len(doc.AuthEntries) != 1 || doc.AuthEntries[0].Type != "oauth" || doc.AuthEntries[0].Account != "dev@example.com" {
		t.Fatalf("unexpected auth entries: %+v", doc.AuthEntries)
	}

	// Secret tokens must never leak into AuthEntry metadata.
	entries := ParseAuthEntries(spec, authRaw, time.UnixMilli(1700000000000))
	if entries[0].Expired || strings.Contains(entries[0].Account, "secret-tok") {
		t.Fatalf("unexpected auth entry: %+v", entries[0])
	}

	// Mutate default model and add a model, verify unknown fields & canonical native schema survive.
	doc.DefaultModel = "my-relay/MiniMax-M4"
	doc.Providers[0].Models = append(doc.Providers[0].Models, ModelEntry{
		ID:            "MiniMax-M4",
		ContextWindow: 1000000,
		MaxTokens:     16384,
		Images:        true,
		Reasoning:     true,
	})
	out, _, _, err := RenderDoc(doc)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`defaultModel: my-relay/MiniMax-M4`,
		`# MiniMax user config`,
		`defaultModelVariant: standard`,
		`permissionMode: auto`,
		`minimaxModelSource: token_plan`,
		`telemetry:`,
		`enabled: false`,
		`X-Custom: "keep-me"`,
		`support_image: true`,
		`context: 1000000`,
		`output: 16384`,
		`reasoning: true`,
		`kind: custom`,
		`MiniMax-M4:`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("rendered config.yaml missing %q:\n%s", want, out)
		}
	}
	// Ensure no duplicate `options:` block emitted when round-tripping an options-based provider.
	if strings.Count(out, "    options:\n") != 2 {
		t.Fatalf("expected exactly 2 options: blocks (one per provider), got:\n%s", out)
	}

	// Re-parse the rendered output to confirm round-trip consistency.
	reparsed := ParseDoc(spec, out, "", "")
	if reparsed.DefaultModel != "my-relay/MiniMax-M4" || len(reparsed.Providers) != 2 || len(reparsed.Providers[0].Models) != 3 {
		t.Fatalf("round-trip parse mismatch: default=%q providers=%+v", reparsed.DefaultModel, reparsed.Providers)
	}
	if reparsed.Providers[0].Models[2].ContextWindow != 1000000 || reparsed.Providers[0].Models[2].MaxTokens != 16384 {
		t.Fatalf("round-trip nested limit mismatch: %+v", reparsed.Providers[0].Models[2])
	}
}
