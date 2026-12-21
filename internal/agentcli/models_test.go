package agentcli

import (
	"testing"
)

func TestSupportsModelProbe(t *testing.T) {
	for _, id := range []string{"pi", "PI", "opencode", " OpenCode "} {
		if !SupportsModelProbe(id) {
			t.Errorf("SupportsModelProbe(%q) = false, want true", id)
		}
	}
	for _, id := range []string{"", "claude", "codex", "agy", "gemini", "aider"} {
		if SupportsModelProbe(id) {
			t.Errorf("SupportsModelProbe(%q) = true, want false", id)
		}
	}
}

func TestParsePiListModels(t *testing.T) {
	raw := "\x1b[1mprovider         model                      context  max-out  thinking  images\x1b[0m\r\n" +
		"------------------------------------------------------------------------------\r\n" +
		"litellm          glm-5.3-flash              524.3K   32.8K    yes       yes   \r\n" +
		"google-ai-ultra  gemini-4-neon              1.0M     65.5K    yes       yes   \r\n" +
		"deepseek         deepseek-v4-pro            1M       384K     yes       no    \r\n" +
		"vllm             qwen3-coder-480b           262.1K   16.4K    no        no    \r\n" +
		"litellm          glm-5.3-flash              524.3K   32.8K    yes       yes   \r\n" +
		"Error: ignoring transient warning\r\n" +
		"No other models\r\n"

	got := ParsePiListModels(raw)
	if len(got) != 4 {
		t.Fatalf("len(got) = %d, want 4: %+v", len(got), got)
	}

	checks := []struct {
		idx      int
		id       string
		name     string
		provider string
		ctx      int
		thinking bool
	}{
		{0, "litellm/glm-5.3-flash", "glm-5.3-flash", "litellm", 524300, true},
		{1, "google-ai-ultra/gemini-4-neon", "gemini-4-neon", "google-ai-ultra", 1000000, true},
		{2, "deepseek/deepseek-v4-pro", "deepseek-v4-pro", "deepseek", 1000000, true},
		{3, "vllm/qwen3-coder-480b", "qwen3-coder-480b", "vllm", 262100, false},
	}
	for _, ch := range checks {
		m := got[ch.idx]
		if m.ID != ch.id || m.Name != ch.name || m.Provider != ch.provider || m.ContextWindow != ch.ctx || m.SupportsThinking != ch.thinking {
			t.Errorf("got[%d] = %+v, want {ID:%s Name:%s Provider:%s ContextWindow:%d SupportsThinking:%v}",
				ch.idx, m, ch.id, ch.name, ch.provider, ch.ctx, ch.thinking)
		}
	}
}

func TestParseOpenCodeModels(t *testing.T) {
	raw := "\x1b[32mgoogle-ai-plan/gemini-4-neon\x1b[0m\n" +
		"kimi-code-plan-cn/k3.1-pro\r\n" +
		"opencode/big-pickle\n" +
		"opencode/big-pickle\n" +
		"Loading models from cache...\n" +
		"invalid-no-slash\n" +
		"/leading-slash\n" +
		"trailing-slash/\n"

	got := ParseOpenCodeModels(raw)
	if len(got) != 3 {
		t.Fatalf("len(got) = %d, want 3: %+v", len(got), got)
	}
	if got[0].ID != "google-ai-plan/gemini-4-neon" || got[0].Provider != "google-ai-plan" || got[0].Name != "gemini-4-neon" {
		t.Errorf("got[0] = %+v", got[0])
	}
	if got[1].ID != "kimi-code-plan-cn/k3.1-pro" || got[1].Provider != "kimi-code-plan-cn" || got[1].Name != "k3.1-pro" {
		t.Errorf("got[1] = %+v", got[1])
	}
	if got[2].ID != "opencode/big-pickle" || got[2].Provider != "opencode" || got[2].Name != "big-pickle" {
		t.Errorf("got[2] = %+v", got[2])
	}
}
