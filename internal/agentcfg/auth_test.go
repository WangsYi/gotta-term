package agentcfg

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gotta/internal/vfs"
)

func TestParseAndRemoveMultiProviderAuth_Pi(t *testing.T) {
	now := time.Unix(1_760_000_000, 0)
	futureMs := now.Add(2 * time.Hour).UnixMilli()
	pastSec := now.Add(-1 * time.Hour).Unix()

	authRaw := `{
  "anthropic": {"type": "oauth", "access": "secret-ant", "refresh": "ref-ant", "expires": ` + formatInt64(futureMs) + `},
  "openai-codex": {"type": "oauth", "access": "secret-oa", "expires": ` + formatInt64(pastSec) + `},
  "deepseek": {"type": "api_key", "key": "sk-secret-ds"}
}`
	spec, _ := FindSpec("pi")
	entries := ParseAuthEntries(spec, authRaw, now)
	if len(entries) != 3 {
		t.Fatalf("expected 3 auth entries, got %+v", entries)
	}
	byProv := map[string]AuthEntry{}
	for _, e := range entries {
		byProv[e.Provider] = e
		// Ensure secrets never leak into metadata.
		if strings.Contains(e.Account, "secret") || strings.Contains(e.Provider, "secret") {
			t.Fatalf("secret leaked into AuthEntry: %+v", e)
		}
	}
	if byProv["anthropic"].Type != "oauth" || byProv["anthropic"].Expired {
		t.Fatalf("anthropic entry unexpected: %+v", byProv["anthropic"])
	}
	if byProv["openai-codex"].Type != "oauth" || !byProv["openai-codex"].Expired {
		t.Fatalf("openai-codex entry should be expired oauth: %+v", byProv["openai-codex"])
	}
	if byProv["deepseek"].Type != "api_key" {
		t.Fatalf("deepseek entry should be api_key: %+v", byProv["deepseek"])
	}

	// Verify single-provider removal keeps the other 2 entries intact with .bak backup.
	home := t.TempDir()
	authPath := filepath.Join(home, filepath.FromSlash(spec.AuthRelPath))
	if err := os.MkdirAll(filepath.Dir(authPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(authPath, []byte(authRaw), 0o600); err != nil {
		t.Fatal(err)
	}
	doc := ParseDoc(spec, "", "", authRaw)
	doc.AuthPath = authPath
	if err := RemoveAuthProvider(vfs.Local, doc, "openai-codex"); err != nil {
		t.Fatal(err)
	}
	if len(doc.AuthEntries) != 2 {
		t.Fatalf("expected 2 remaining entries, got %+v", doc.AuthEntries)
	}
	if _, err := os.Stat(authPath + ".bak"); err != nil {
		t.Fatalf("expected .bak backup: %v", err)
	}
	after, _ := os.ReadFile(authPath)
	if strings.Contains(string(after), "openai-codex") || !strings.Contains(string(after), "anthropic") || !strings.Contains(string(after), "deepseek") {
		t.Fatalf("unexpected auth.json after removal:\n%s", string(after))
	}
}

func TestParseAuth_ClaudeCodexGeminiOpenCodeKimi(t *testing.T) {
	now := time.Unix(1_760_000_000, 0)

	// Claude Code
	clSpec, _ := FindSpec("claude")
	cl := ParseAuthEntries(clSpec, `{"claudeAiOauth":{"accessToken":"tok","expiresAt":`+formatInt64(now.Add(time.Hour).UnixMilli())+`}}`, now)
	if len(cl) != 1 || cl[0].Provider != "anthropic" || cl[0].Type != "oauth" || cl[0].Expired {
		t.Fatalf("unexpected claude auth: %+v", cl)
	}

	// Codex CLI
	cxSpec, _ := FindSpec("codex")
	cx := ParseAuthEntries(cxSpec, `{"OPENAI_API_KEY":"sk-cx","tokens":{"id_token":"id","access_token":"at"}}`, now)
	if len(cx) != 2 {
		t.Fatalf("expected 2 codex auth entries, got %+v", cx)
	}

	// Gemini CLI
	gmSpec, _ := FindSpec("gemini")
	gm := ParseAuthEntries(gmSpec, `{"access_token":"at","expiry_date":`+formatInt64(now.Add(-time.Minute).UnixMilli())+`}`, now)
	if len(gm) != 1 || gm[0].Provider != "google" || !gm[0].Expired {
		t.Fatalf("unexpected gemini auth: %+v", gm)
	}

	// OpenCode multi-provider auth
	ocSpec, _ := FindSpec("opencode")
	oc := ParseAuthEntries(ocSpec, `{"anthropic":{"type":"oauth","access":"a"},"openrouter":{"type":"api","key":"k"}}`, now)
	if len(oc) != 2 {
		t.Fatalf("expected 2 opencode auth entries, got %+v", oc)
	}

	// Kimi / generic third-party OAuth
	kmSpec, _ := FindSpec("kimi")
	km := ParseAuthEntries(kmSpec, `{"moonshot":{"type":"oauth","access_token":"sec","email":"u@example.com"}}`, now)
	if len(km) != 1 || km[0].Provider != "moonshot" || km[0].Type != "oauth" || km[0].Account != "u@example.com" {
		t.Fatalf("unexpected kimi auth: %+v", km)
	}
	// UTF-8 BOM (PowerShell 5.1 / Notepad) must parse cleanly for both TOML and auth JSON.
	bomDoc := ParseDoc(cxSpec, "\xef\xbb\xbfmodel = \"gpt-5\"\n", "", "\xef\xbb\xbf{\"OPENAI_API_KEY\":\"sk-bom\",\"moonshot\":{\"type\":\"oauth\",\"access\":\"tok\"}}")
	if bomDoc.DefaultModel != "gpt-5" || len(bomDoc.AuthEntries) != 2 {
		t.Fatalf("UTF-8 BOM parse failed: model=%q auth=%+v", bomDoc.DefaultModel, bomDoc.AuthEntries)
	}
}

func formatInt64(v int64) string {
	const digits = "0123456789"
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = digits[v%10]
		v /= 10
	}
	return string(buf[i:])
}
