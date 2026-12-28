package agentcfg

import (
	"os"
	"strings"
	"testing"

	"gotta/internal/vfs"
)

func TestGlobalPoolLoadSaveSyncAndModes(t *testing.T) {
	t.Setenv("GOTTA_CONFIG_DIR", t.TempDir())
	home := t.TempDir()

	pool, err := LoadPool()
	if err != nil {
		t.Fatalf("LoadPool empty: %v", err)
	}
	if !strings.HasPrefix(pool.Gateway.Token, "gt-") || pool.Gateway.Port != DefaultGatewayPort {
		t.Fatalf("unexpected defaults: %+v", pool.Gateway)
	}

	pool.DefaultModel = "deepseek/deepseek-chat"
	pool.Gateway.Enabled = true
	pool.Gateway.Port = 19123
	pool.Providers = []ProviderConfig{
		{
			ID:      "deepseek",
			Name:    "DeepSeek",
			BaseURL: "https://api.deepseek.com",
			APIKey:  "sk-real-secret-123",
			API:     "openai-completions",
			Models: []ModelEntry{
				{ID: "deepseek-chat", Name: "DeepSeek Chat", ContextWindow: 128000},
			},
		},
	}
	pool.SetMode("pi", ModeGateway)
	pool.SetMode("claude", ModeGateway)
	pool.SetMode("opencode", ModeDirect)
	if err := SavePool(pool); err != nil {
		t.Fatalf("SavePool: %v", err)
	}

	// Reload and verify persistence.
	loaded, err := LoadPool()
	if err != nil {
		t.Fatalf("LoadPool reload: %v", err)
	}
	if loaded.ModeFor("pi") != ModeGateway || loaded.ModeFor("opencode") != ModeDirect || loaded.ModeFor("codex") != ModeNative {
		t.Fatalf("unexpected modes: %+v", loaded.AgentModes)
	}

	// Sync Pi in gateway mode: must write virtual token & loopback URL, NEVER the real secret key!
	piSpec, _ := FindSpec("pi")
	piDoc, err := SyncAgentToPool(vfs.Local, "local", home, piSpec, loaded, "")
	if err != nil {
		t.Fatalf("SyncAgentToPool pi: %v", err)
	}
	piBytes, err := os.ReadFile(piDoc.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	piText := string(piBytes)
	if strings.Contains(piText, "sk-real-secret-123") {
		t.Fatalf("REAL API KEY leaked into Pi config in gateway mode: %s", piText)
	}
	if !strings.Contains(piText, "http://127.0.0.1:19123/v1") || !strings.Contains(piText, loaded.Gateway.Token) {
		t.Fatalf("expected gateway endpoint and virtual token in Pi config: %s", piText)
	}

	// Sync Claude in gateway mode: anthropic-messages base URL omits trailing /v1.
	claudeSpec, _ := FindSpec("claude")
	claudeDoc, err := SyncAgentToPool(vfs.Local, "local", home, claudeSpec, loaded, "")
	if err != nil {
		t.Fatalf("SyncAgentToPool claude: %v", err)
	}
	if len(claudeDoc.Providers) != 1 || claudeDoc.Providers[0].BaseURL != "http://127.0.0.1:19123" {
		t.Fatalf("unexpected claude gateway provider: %+v", claudeDoc.Providers)
	}

	// Sync OpenCode in direct mode: contains real upstream URL & key.
	ocSpec, _ := FindSpec("opencode")
	ocDoc, err := SyncAgentToPool(vfs.Local, "local", home, ocSpec, loaded, "")
	if err != nil {
		t.Fatalf("SyncAgentToPool opencode: %v", err)
	}
	if len(ocDoc.Providers) != 1 || ocDoc.Providers[0].BaseURL != "https://api.deepseek.com" {
		t.Fatalf("unexpected opencode direct provider: %+v", ocDoc.Providers)
	}

	// ImportProvidersFromDoc ignores gotta-gateway and deduplicates existing IDs.
	dst := &PoolConfig{}
	if n := ImportProvidersFromDoc(dst, piDoc); n != 0 {
		t.Fatalf("expected 0 imported from gateway-only pi doc, got %d", n)
	}
	if n := ImportProvidersFromDoc(dst, ocDoc); n != 1 {
		t.Fatalf("expected 1 imported from direct opencode doc, got %d", n)
	}
}
