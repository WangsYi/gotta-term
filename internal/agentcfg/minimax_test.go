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

func TestMiniMaxYAMLCustomModelThinkingEffortAndIdempotence(t *testing.T) {
	spec, ok := FindSpec("minimax")
	if !ok {
		t.Fatal("missing minimax spec")
	}
	raw := `defaultModel: gotta-gateway/deepseek/deepseek-v4.1-flash

custom_provider:
  gotta-gateway:
    name: Gotta Gateway
    kind: custom
    enabled: true
    api: openai-completions
    options:
      apiKey: "sk-test"
      baseURL: "http://127.0.0.1:18790/v1"
      authMode: api-key
    models:
      "deepseek/deepseek-v4.1-flash":
        limit:
          context: 1000000
      "plain-empty": {}
      "no-think":
        reasoning: false
      "custom-think":
        reasoning: true
        thinking:
          effortOptions:
            - low
            - high
          defaultEffort: high
`
	doc := ParseDoc(spec, raw, "", "")
	out, _, _, err := RenderDoc(doc)
	if err != nil {
		t.Fatal(err)
	}
	// Models lacking reasoning: false / thinking / thinking_config get effortOptions + reasoning: true.
	if got := strings.Count(out, "effortOptions:"); got != 3 {
		t.Fatalf("expected 3 effortOptions blocks (deepseek, plain-empty, custom-think), got %d:\n%s", got, out)
	}
	if !strings.Contains(out, "defaultEffort: default") {
		t.Fatalf("expected defaultEffort: default in rendered YAML:\n%s", out)
	}
	// Explicit reasoning: false must remain untouched without injected thinking.
	noThinkIdx := strings.Index(out, "no-think:")
	customThinkIdx := strings.Index(out, "custom-think:")
	if noThinkIdx < 0 || customThinkIdx < 0 || customThinkIdx <= noThinkIdx {
		t.Fatalf("missing expected model sections:\n%s", out)
	}
	noThinkSec := out[noThinkIdx:customThinkIdx]
	if !strings.Contains(noThinkSec, "reasoning: false") || strings.Contains(noThinkSec, "effortOptions:") {
		t.Fatalf("no-think model should preserve reasoning: false without effortOptions:\n%s", noThinkSec)
	}
	// Custom thinking block must not be duplicated.
	customSec := out[customThinkIdx:]
	if strings.Count(customSec, "thinking:") != 1 || strings.Count(customSec, "reasoning:") != 1 {
		t.Fatalf("custom-think block duplicated fields:\n%s", customSec)
	}

	// Second round-trip must be completely idempotent.
	doc2 := ParseDoc(spec, out, "", "")
	out2, _, _, err := RenderDoc(doc2)
	if err != nil {
		t.Fatal(err)
	}
	if out2 != out {
		t.Fatalf("second render not idempotent:\n--- first ---\n%s\n--- second ---\n%s", out, out2)
	}
}
