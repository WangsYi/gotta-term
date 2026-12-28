package agentcfg

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gotta/internal/vfs"
)

func TestAllMultiModelAgentsStructuredAndMulti(t *testing.T) {
	wantMulti := []string{"pi", "omp", "codex", "opencode", "minimax", "kimi", "continue", "vibe", "crush"}
	for _, id := range wantMulti {
		sp, ok := FindSpec(id)
		if !ok {
			t.Errorf("missing spec for multi-model agent %q", id)
			continue
		}
		if !sp.SupportsMulti {
			t.Errorf("agent %q SupportsMulti = false, want true", id)
		}
		if !sp.SupportsStructuredEditor() {
			t.Errorf("agent %q format %q does not support structured editor", id, sp.Format)
		}
	}
}

func TestKimiTOMLRoundTripPreservesOAuthAndExtras(t *testing.T) {
	raw := `default_model = "kimi-code/k3.2-flash"

[providers."managed:kimi-code"]
base_url = "https://api.kimi.com/coding/v1"
type = "kimi"
api_key = ""

[providers."managed:kimi-code".oauth]
storage = "file"
key = "oauth/kimi-code"

[providers.litellm-dgx]
base_url = "http://10.1.1.6:4000/v1"
type = "openai"
api_key = "sk-test-kimi"
registry = "10-1-1-6"

[models."kimi-code/k3"]
provider = "managed:kimi-code"
model = "k3"
max_context_size = 1048576
capabilities = [ "thinking", "image_in", "tool_use" ]
display_name = "K3"
support_efforts = [ "low", "high", "max" ]

[models."litellm-dgx/glm-5.3-flash"]
provider = "litellm-dgx"
model = "glm-5.3-flash"
max_context_size = 524288
max_output_size = 32768
display_name = "glm-5.3-flash"

[ui]
theme = "dark"
`
	spec, _ := FindSpec("kimi")
	if spec.ConfigRelPath != ".kimi-code/config.toml" {
		t.Fatalf("unexpected kimi ConfigRelPath: %q", spec.ConfigRelPath)
	}
	doc := ParseDoc(spec, raw, "", "")
	if !doc.AuthConfigured {
		t.Fatal("expected kimi oauth subtable to mark AuthConfigured=true")
	}
	if doc.DefaultModel != "kimi-code/k3.2-flash" {
		t.Fatalf("DefaultModel = %q", doc.DefaultModel)
	}
	if len(doc.Providers) != 2 {
		t.Fatalf("expected 2 providers, got %d: %+v", len(doc.Providers), doc.Providers)
	}
	if doc.Providers[0].ID != "managed:kimi-code" || len(doc.Providers[0].Models) != 1 || !doc.Providers[0].Models[0].Images || !doc.Providers[0].Models[0].Reasoning {
		t.Fatalf("unexpected kimi managed provider: %+v", doc.Providers[0])
	}
	if doc.Providers[1].ID != "litellm-dgx" || doc.Providers[1].Models[0].ContextWindow != 524288 {
		t.Fatalf("unexpected litellm-dgx provider: %+v", doc.Providers[1])
	}

	// Add a new provider + model and round-trip.
	doc.Providers = append(doc.Providers, ProviderConfig{
		ID:      "deepseek",
		BaseURL: "https://api.deepseek.com",
		APIKey:  "sk-ds",
		API:     "openai-completions",
		Models:  []ModelEntry{{ID: "deepseek-chat", ContextWindow: 128000, Reasoning: true}},
	})
	out, _, _, err := RenderDoc(doc)
	if err != nil {
		t.Fatalf("RenderDoc kimi: %v", err)
	}
	for _, want := range []string{
		`[providers."managed:kimi-code".oauth]`,
		`key = "oauth/kimi-code"`,
		`registry = "10-1-1-6"`,
		`support_efforts = [ "low", "high", "max" ]`,
		`[providers.deepseek]`,
		`[models."deepseek/deepseek-chat"]`,
		`[ui]`,
		`theme = "dark"`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("kimi round-trip missing %q:\n%s", want, out)
		}
	}
}

func TestOMPYAMLAndLegacyJSONFallback(t *testing.T) {
	home := t.TempDir()
	spec, _ := FindSpec("omp")
	ymlDir := filepath.Join(home, ".omp", "agent")
	if err := os.MkdirAll(ymlDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Seed legacy models.json only -> Load must fall back to reading it.
	legacyJSON := `{"providers":{"litellm":{"baseUrl":"http://127.0.0.1:4000/v1","api":"openai-completions","apiKey":"sk-omp","models":[{"id":"qwen-coder","name":"Qwen Coder","contextWindow":131072}]}}}`
	if err := os.WriteFile(filepath.Join(ymlDir, "models.json"), []byte(legacyJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	doc, err := Load(vfs.Local, "local", home, spec)
	if err != nil {
		t.Fatalf("Load omp legacy json: %v", err)
	}
	if len(doc.Providers) != 1 || doc.Providers[0].Models[0].ID != "qwen-coder" {
		t.Fatalf("unexpected omp legacy providers: %+v", doc.Providers)
	}

	// Render to models.yml + config.yml modelRoles.default and re-parse.
	doc.DefaultModel = "litellm/qwen-coder"
	ymlOut, cfgOut, _, err := RenderDoc(doc)
	if err != nil {
		t.Fatalf("RenderDoc omp: %v", err)
	}
	if !strings.Contains(ymlOut, "providers:") || !strings.Contains(ymlOut, "- id: qwen-coder") {
		t.Fatalf("unexpected omp models.yml:\n%s", ymlOut)
	}
	if !strings.Contains(cfgOut, "modelRoles:") || !strings.Contains(cfgOut, "default: litellm/qwen-coder") {
		t.Fatalf("unexpected omp config.yml:\n%s", cfgOut)
	}
	reloaded := ParseDoc(spec, ymlOut, cfgOut, "")
	if reloaded.DefaultModel != "litellm/qwen-coder" || len(reloaded.Providers) != 1 || reloaded.Providers[0].Models[0].ContextWindow != 131072 {
		t.Fatalf("omp reload mismatch: %+v", reloaded)
	}
}

func TestContinueYAMLAndVibeTOMLRoundTrip(t *testing.T) {
	cSpec, _ := FindSpec("continue")
	cRaw := "name: Dev\nversion: 1.0.0\nschema: v1\n\nmodels:\n  - name: DeepSeek\n    provider: openai\n    model: deepseek-chat\n    apiBase: https://api.deepseek.com/v1\n    apiKey: sk-1\n    roles: [chat, edit]\n"
	cDoc := ParseDoc(cSpec, cRaw, "", "")
	if len(cDoc.Providers) != 1 || cDoc.Providers[0].Models[0].ID != "deepseek-chat" {
		t.Fatalf("unexpected continue doc: %+v", cDoc.Providers)
	}
	cOut, _, _, err := RenderDoc(cDoc)
	if err != nil || !strings.Contains(cOut, "name: Dev") || !strings.Contains(cOut, "model: deepseek-chat") {
		t.Fatalf("continue render failed err=%v out=%s", err, cOut)
	}

	vSpec, _ := FindSpec("vibe")
	vRaw := "active_model = \"devstral\"\n\n[[providers]]\nname = \"mistral\"\napi_base = \"https://api.mistral.ai/v1\"\napi_key_env_var = \"MISTRAL_API_KEY\"\napi_style = \"openai\"\n\n[[models]]\nname = \"devstral-small-2\"\nprovider = \"mistral\"\nalias = \"devstral\"\n"
	vDoc := ParseDoc(vSpec, vRaw, "", "")
	if vDoc.DefaultModel != "devstral" || len(vDoc.Providers) != 1 || vDoc.Providers[0].Models[0].ID != "devstral-small-2" {
		t.Fatalf("unexpected vibe doc: def=%q provs=%+v", vDoc.DefaultModel, vDoc.Providers)
	}
	vOut, _, _, err := RenderDoc(vDoc)
	if err != nil || !strings.Contains(vOut, "[[providers]]") || !strings.Contains(vOut, "[[models]]") {
		t.Fatalf("vibe render failed err=%v out=%s", err, vOut)
	}
}
