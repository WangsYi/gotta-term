package agentcfg

import (
	"strings"
	"sync"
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

func TestCatalogReleaseAndReload(t *testing.T) {
	// Reset meta so this test can verify both cold load and post-release scalar cache.
	catalogMu.Lock()
	catalogMetaLoaded = false
	catalogMu.Unlock()
	ReleaseCatalogCache()
	if CatalogLoaded() {
		t.Fatal("expected catalog unloaded after ReleaseCatalogCache")
	}
	src, fetched, count := CatalogMeta()
	if count <= 0 || src == "" || fetched == "" {
		t.Fatalf("unexpected catalog metadata: src=%q fetched=%q count=%d", src, fetched, count)
	}
	if !CatalogLoaded() {
		t.Fatal("expected catalog loaded after initial CatalogMeta")
	}

	ReleaseCatalogCache()
	if CatalogLoaded() {
		t.Fatal("expected catalog unloaded after second ReleaseCatalogCache")
	}
	// CatalogMeta must still answer from cached scalars without reloading.
	_, _, count2 := CatalogMeta()
	if count2 != count {
		t.Fatalf("CatalogMeta count after release = %d, want %d", count2, count)
	}
	if CatalogLoaded() {
		t.Fatal("expected CatalogMeta after release not to reload full catalog")
	}

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if i%2 == 0 {
				_ = FilterProviderPresets("openai")
			} else {
				_, _ = FindProviderPreset("deepseek")
			}
		}(i)
	}
	wg.Wait()
	if !CatalogLoaded() {
		t.Fatal("expected catalog transparently reloaded on lookup")
	}
	list := FilterProviderPresets("")
	if len(list) != count {
		t.Fatalf("FilterProviderPresets len = %d, want %d", len(list), count)
	}
}
