package agentcfg

import (
	"strings"
	"testing"
)

func TestEmbeddedProviderCatalog(t *testing.T) {
	src, fetched, count := CatalogMeta()
	if count < 100 {
		t.Fatalf("expected >= 100 bundled providers from models.dev, got %d (src=%q)", count, src)
	}
	if src == "" || fetched == "" {
		t.Fatalf("missing catalog metadata: src=%q fetched=%q", src, fetched)
	}

	// Popular global, China, and local providers must all resolve with usable endpoints.
	want := map[string]string{
		"openai":         "https://api.openai.com/v1",
		"anthropic":      "https://api.anthropic.com",
		"google":         "https://generativelanguage.googleapis.com/v1beta",
		"deepseek":       "https://api.deepseek.com",
		"openrouter":     "https://openrouter.ai/api/v1",
		"zhipuai":        "https://open.bigmodel.cn/api/paas/v4",
		"moonshotai-cn":  "https://api.moonshot.cn/v1",
		"minimax-cn":     "https://api.minimax.cn/anthropic/v1",
		"alibaba-cn":     "https://dashscope.aliyuncs.com/compatible-mode/v1",
		"siliconflow-cn": "https://api.siliconflow.cn/v1",
		"ollama":         "http://127.0.0.1:11434/v1",
		"lmstudio":       "http://127.0.0.1:1234/v1",
		"vllm":           "http://127.0.0.1:8000/v1",
		"litellm":        "http://127.0.0.1:4000/v1",
	}
	for id, wantPrefix := range want {
		p, ok := FindProviderPreset(id)
		if !ok {
			t.Errorf("missing expected provider %q", id)
			continue
		}
		if !strings.HasPrefix(p.BaseURL, wantPrefix) {
			t.Errorf("provider %q base_url = %q, want prefix %q", id, p.BaseURL, wantPrefix)
		}
		if p.API == "" {
			t.Errorf("provider %q has empty API protocol", id)
		}
	}

	// Legacy short aliases must continue working.
	for alias, canonical := range map[string]string{"glm": "zhipuai", "kimi": "moonshotai-cn", "qwen": "alibaba-cn"} {
		p, ok := FindProviderPreset(alias)
		if !ok || p.ID != canonical {
			t.Errorf("alias %q resolved to (%+v, %v), want %q", alias, p, ok, canonical)
		}
	}

	// Multi-term search across name/id/env/url.
	hits := FilterProviderPresets("siliconflow")
	if len(hits) < 2 {
		t.Fatalf("expected siliconflow and siliconflow-cn matches, got %d", len(hits))
	}
	if got := FilterProviderPresets("nonexistent-provider-xyz-12345"); len(got) != 0 {
		t.Fatalf("expected 0 hits for nonsense query, got %d", len(got))
	}

	// Verify featured ordering and model metadata.
	all := ProviderPresets()
	if len(all) != count || !all[0].Featured {
		t.Fatalf("expected featured-first full catalog (%d), got len=%d first=%+v", count, len(all), all[0])
	}
	ds, ok := FindProviderPreset("deepseek")
	if !ok || len(ds.Models) == 0 {
		t.Fatalf("expected deepseek models bundled, got ok=%v len=%d", ok, len(ds.Models))
	}
}
