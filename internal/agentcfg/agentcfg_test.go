package agentcfg

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gotta/internal/vfs"
)

func TestPiRoundTripPreservesUnknownFields(t *testing.T) {
	spec, ok := FindSpec("pi")
	if !ok {
		t.Fatal("missing pi spec")
	}
	raw := `{
  "extraTop": 42,
  "providers": {
    "deepseek": {
      "baseUrl": "https://api.deepseek.com/v1",
      "apiKey": "sk-test",
      "api": "openai-completions",
      "customProvField": true,
      "models": [
        {
          "id": "deepseek-chat",
          "name": "DeepSeek Chat",
          "contextWindow": 128000,
          "reasoning": false,
          "input": ["text"],
          "cost": {"input": 0.1}
        }
      ]
    }
  }
}`
	settingsRaw := `{"theme":"dark","defaultProvider":"deepseek","defaultModel":"deepseek-chat"}`
	doc := ParseDoc(spec, raw, settingsRaw, "")
	if doc.DefaultModel != "deepseek/deepseek-chat" {
		t.Fatalf("DefaultModel = %q, want deepseek/deepseek-chat", doc.DefaultModel)
	}
	if len(doc.Providers) != 1 || len(doc.Providers[0].Models) != 1 {
		t.Fatalf("unexpected providers: %+v", doc.Providers)
	}
	doc.Providers[0].Models = append(doc.Providers[0].Models, ModelEntry{
		ID:            "deepseek-reasoner",
		Name:          "DeepSeek R1",
		ContextWindow: 128000,
		Reasoning:     true,
	})
	doc.DefaultModel = "deepseek/deepseek-reasoner"

	outMain, outSet, _, err := RenderDoc(doc)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"extraTop": 42`, `"customProvField": true`, `"cost"`, `"deepseek-reasoner"`} {
		if !strings.Contains(outMain, want) {
			t.Fatalf("rendered Pi models.json missing %s:\n%s", want, outMain)
		}
	}
	if !strings.Contains(outSet, `"theme": "dark"`) || !strings.Contains(outSet, `"defaultModel": "deepseek-reasoner"`) {
		t.Fatalf("rendered Pi settings.json unexpected:\n%s", outSet)
	}
}

func TestClaudePreservesHooksAndUpdatesEnv(t *testing.T) {
	spec, _ := FindSpec("claude")
	raw := `{"hooks":{"PostToolUse":[]},"model":"sonnet","env":{"FOO":"bar"}}`
	doc := ParseDoc(spec, raw, "", "")
	doc.DefaultModel = "claude-opus-4-6"
	doc.Providers = []ProviderConfig{{
		ID:      "anthropic",
		BaseURL: "https://relay.example.com",
		APIKey:  "sk-relay-123",
	}}
	out, _, _, err := RenderDoc(doc)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"hooks"`, `"FOO": "bar"`, `"ANTHROPIC_BASE_URL": "https://relay.example.com"`, `"ANTHROPIC_AUTH_TOKEN": "sk-relay-123"`, `"model": "claude-opus-4-6"`} {
		if !strings.Contains(out, want) {
			t.Fatalf("claude settings missing %s:\n%s", want, out)
		}
	}
}

func TestCodexTOMLPreservesCommentsAndUnrelatedTables(t *testing.T) {
	spec, _ := FindSpec("codex")
	raw := `# User comment
model = "gpt-5"
approval_policy = "on-request"

[features]
unified_exec = true

[model_providers.old]
name = "Old"
base_url = "https://old.example/v1"
wire_api = "responses"
`
	doc := ParseDoc(spec, raw, "", `{"OPENAI_API_KEY":"sk-codex"}`)
	if !doc.AuthConfigured {
		t.Fatal("expected AuthConfigured from auth.json")
	}
	doc.DefaultModel = "deepseek-v4"
	doc.ActiveProvider = "deepseek"
	doc.Providers = []ProviderConfig{{
		ID:      "deepseek",
		Name:    "DeepSeek",
		BaseURL: "https://api.deepseek.com/v1",
		EnvKey:  "DEEPSEEK_API_KEY",
		API:     "openai-completions",
	}}
	out, _, _, err := RenderDoc(doc)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`# User comment`,
		`approval_policy = "on-request"`,
		`[features]`,
		`unified_exec = true`,
		`model = "deepseek-v4"`,
		`model_provider = "deepseek"`,
		`[model_providers.deepseek]`,
		`wire_api = "chat"`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("codex config.toml missing %s:\n%s", want, out)
		}
	}
	if strings.Contains(out, `[model_providers.old]`) {
		t.Fatalf("expected replaced old provider section removed:\n%s", out)
	}
}

func TestOpenCodeRoundTripAndGemini(t *testing.T) {
	ocSpec, _ := FindSpec("opencode")
	ocRaw := `{"$schema":"https://opencode.ai/config.json","model":"demo/m1","provider":{"demo":{"npm":"@ai-sdk/openai-compatible","options":{"baseURL":"http://127.0.0.1:4000/v1","apiKey":"k1"},"models":{"m1":{"name":"Model 1","limit":{"context":128000,"output":8192}}}}}}`
	oc := ParseDoc(ocSpec, ocRaw, "", "")
	if len(oc.Providers) != 1 || oc.Providers[0].Models[0].ContextWindow != 128000 {
		t.Fatalf("unexpected opencode parse: %+v", oc)
	}
	oc.Providers[0].Models = append(oc.Providers[0].Models, ModelEntry{ID: "m2", Name: "Model 2"})
	outOC, _, _, err := RenderDoc(oc)
	if err != nil || !strings.Contains(outOC, `"$schema"`) || !strings.Contains(outOC, `"m2"`) {
		t.Fatalf("unexpected opencode render: err=%v\n%s", err, outOC)
	}

	gSpec, _ := FindSpec("gemini")
	g := ParseDoc(gSpec, `{"theme":"dark","model":{"name":"gemini-2.5-pro"}}`, "", "")
	g.DefaultModel = "gemini-2.5-flash"
	outG, _, _, err := RenderDoc(g)
	if err != nil || !strings.Contains(outG, `"theme": "dark"`) || !strings.Contains(outG, `"gemini-2.5-flash"`) {
		t.Fatalf("unexpected gemini render: err=%v\n%s", err, outG)
	}
}

func TestLoadSaveBackupAndFetchModels(t *testing.T) {
	home := t.TempDir()
	spec, _ := FindSpec("pi")
	cfgPath := filepath.Join(home, filepath.FromSlash(spec.ConfigRelPath))
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte(`{"providers":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	doc, err := Load(vfs.Local, "local", home, spec)
	if err != nil {
		t.Fatal(err)
	}
	doc.Providers = []ProviderConfig{{ID: "local", BaseURL: "http://127.0.0.1:11434/v1", API: "openai-completions", Models: []ModelEntry{{ID: "qwen3"}}}}
	doc.DefaultModel = "local/qwen3"
	if err := Save(vfs.Local, doc); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cfgPath + ".bak"); err != nil {
		t.Fatalf("expected .bak backup created: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer tok-1" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"m-b","context_window":64000},{"id":"m-a","context_length":128000}]}`))
	}))
	defer srv.Close()

	models, err := FetchRemoteModels(context.Background(), srv.URL+"/v1", "tok-1", "openai-completions")
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 || models[0].ID != "m-a" || models[0].ContextWindow != 128000 {
		t.Fatalf("unexpected fetched models: %+v", models)
	}
}
