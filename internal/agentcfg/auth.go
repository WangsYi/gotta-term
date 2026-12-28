package agentcfg

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"gotta/internal/vfs"
)

// AuthEntry describes one authenticated provider record inside an agent's auth
// store (e.g. ~/.pi/agent/auth.json, ~/.local/share/opencode/auth.json,
// ~/.claude/.credentials.json, ~/.codex/auth.json, ~/.gemini/oauth_creds.json,
// ~/.kimi/credentials.json, or any generic multi-provider auth JSON).
// Secret values (tokens, refresh keys, API keys) are never copied into AuthEntry.
type AuthEntry struct {
	Provider  string `json:"provider"`
	Type      string `json:"type"` // "oauth", "api_key", "token"
	Account   string `json:"account,omitempty"`
	ExpiresAt int64  `json:"expires_at,omitempty"` // unix milliseconds
	Expired   bool   `json:"expired,omitempty"`
	Source    string `json:"source,omitempty"` // "auth_file", "config_key"
	Removable bool   `json:"removable,omitempty"`
}

// ParseAuthEntries extracts safe, per-provider auth metadata from authRaw
// without ever exposing raw tokens or API keys.
func ParseAuthEntries(spec AgentConfigSpec, authRaw string, now time.Time) []AuthEntry {
	raw := strings.TrimSpace(authRaw)
	if raw == "" {
		return nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	m, err := decodeJSONMap(raw)
	if err != nil || len(m) == 0 {
		// Non-JSON or unreadable auth file: report presence without leaking contents.
		return []AuthEntry{{
			Provider: spec.AgentID,
			Type:     "token",
			Source:   "auth_file",
		}}
	}

	nowMs := now.UnixMilli()
	var out []AuthEntry

	switch spec.AgentID {
	case "claude":
		if oa := mapField(m, "claudeAiOauth"); oa != nil {
			exp := normalizeExpiryMs(oa, "expiresAt", "expires", "expiry_date", "expires_at")
			out = append(out, AuthEntry{
				Provider:  "anthropic",
				Type:      "oauth",
				Account:   safeAccountLabel(oa),
				ExpiresAt: exp,
				Expired:   exp > 0 && exp <= nowMs,
				Source:    "auth_file",
				Removable: true,
			})
		}
		for _, k := range sortedKeys(m) {
			if k == "claudeAiOauth" {
				continue
			}
			if e, ok := parseGenericAuthField(k, m[k], nowMs); ok {
				out = append(out, e)
			}
		}

	case "codex":
		if tok := mapField(m, "tokens"); tok != nil {
			exp := normalizeExpiryMs(tok, "expiresAt", "expires", "expiry_date", "expires_at")
			out = append(out, AuthEntry{
				Provider:  "openai-chatgpt",
				Type:      "oauth",
				Account:   safeAccountLabel(tok),
				ExpiresAt: exp,
				Expired:   exp > 0 && exp <= nowMs,
				Source:    "auth_file",
				Removable: true,
			})
		}
		if k := strField(m, "OPENAI_API_KEY"); k != "" {
			out = append(out, AuthEntry{
				Provider:  "openai",
				Type:      "api_key",
				Source:    "auth_file",
				Removable: true,
			})
		}
		for _, k := range sortedKeys(m) {
			if k == "tokens" || k == "OPENAI_API_KEY" || k == "last_refresh" || k == "auth_mode" {
				continue
			}
			if e, ok := parseGenericAuthField(k, m[k], nowMs); ok {
				out = append(out, e)
			}
		}

	case "gemini":
		if strField(m, "access_token", "refresh_token", "id_token") != "" {
			exp := normalizeExpiryMs(m, "expiry_date", "expiresAt", "expires", "expires_at")
			out = append(out, AuthEntry{
				Provider:  "google",
				Type:      "oauth",
				Account:   safeAccountLabel(m),
				ExpiresAt: exp,
				Expired:   exp > 0 && exp <= nowMs,
				Source:    "auth_file",
				Removable: true,
			})
		} else {
			out = append(out, parseGenericAuthMap(m, nowMs)...)
		}

	default:
		// Handles Pi, OpenCode, Kimi, Qwen, Cursor, Copilot, Amp, Crush, Cline, etc.
		// Detect flat single-OAuth credential files first.
		if isFlatOAuthObject(m) {
			exp := normalizeExpiryMs(m, "expiresAt", "expires", "expiry_date", "expires_at")
			typ := "oauth"
			if strField(m, "access_token", "accessToken", "refresh_token", "refreshToken", "access", "refresh") == "" {
				typ = "token"
			}
			out = append(out, AuthEntry{
				Provider:  spec.AgentID,
				Type:      typ,
				Account:   safeAccountLabel(m),
				ExpiresAt: exp,
				Expired:   exp > 0 && exp <= nowMs,
				Source:    "auth_file",
				Removable: true,
			})
		} else {
			out = append(out, parseGenericAuthMap(m, nowMs)...)
		}
	}

	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Provider) < strings.ToLower(out[j].Provider)
	})
	return out
}

func isFlatOAuthObject(m map[string]any) bool {
	if strField(m, "access_token", "accessToken", "refresh_token", "refreshToken", "id_token", "access", "refresh") != "" {
		return true
	}
	return false
}

func parseGenericAuthMap(m map[string]any, nowMs int64) []AuthEntry {
	var out []AuthEntry
	for _, k := range sortedKeys(m) {
		if e, ok := parseGenericAuthField(k, m[k], nowMs); ok {
			out = append(out, e)
		}
	}
	return out
}

func parseGenericAuthField(key string, val any, nowMs int64) (AuthEntry, bool) {
	if key == "" || strings.HasPrefix(key, "$") || key == "version" || key == "schema" {
		return AuthEntry{}, false
	}
	switch x := val.(type) {
	case string:
		if strings.TrimSpace(x) == "" {
			return AuthEntry{}, false
		}
		typ := "token"
		lk := strings.ToLower(key)
		if strings.Contains(lk, "key") {
			typ = "api_key"
		}
		return AuthEntry{
			Provider:  key,
			Type:      typ,
			Source:    "auth_file",
			Removable: true,
		}, true
	case map[string]any:
		rawType := strings.ToLower(strField(x, "type", "authType", "mode"))
		hasOAuth := strings.Contains(rawType, "oauth") ||
			strField(x, "access", "access_token", "accessToken", "refresh", "refresh_token", "refreshToken") != ""
		hasKey := strings.Contains(rawType, "api") ||
			strField(x, "key", "apiKey", "api_key") != ""
		if !hasOAuth && !hasKey && len(x) == 0 {
			return AuthEntry{}, false
		}
		typ := "token"
		if hasOAuth {
			typ = "oauth"
		} else if hasKey {
			typ = "api_key"
		}
		exp := normalizeExpiryMs(x, "expires", "expiresAt", "expires_at", "expiry_date")
		return AuthEntry{
			Provider:  key,
			Type:      typ,
			Account:   safeAccountLabel(x),
			ExpiresAt: exp,
			Expired:   exp > 0 && exp <= nowMs,
			Source:    "auth_file",
			Removable: true,
		}, true
	default:
		return AuthEntry{}, false
	}
}

func normalizeExpiryMs(m map[string]any, keys ...string) int64 {
	for _, k := range keys {
		v, ok := m[k]
		if !ok || v == nil {
			continue
		}
		switch x := v.(type) {
		case float64:
			if x <= 0 {
				continue
			}
			// Seconds (< 1e12) -> milliseconds
			if x < 1e12 {
				return int64(x * 1000)
			}
			return int64(x)
		case int64:
			if x <= 0 {
				continue
			}
			if x < 1e12 {
				return x * 1000
			}
			return x
		case string:
			s := strings.TrimSpace(x)
			if s == "" {
				continue
			}
			if t, err := time.Parse(time.RFC3339, s); err == nil {
				return t.UnixMilli()
			}
		}
	}
	return 0
}

func safeAccountLabel(m map[string]any) string {
	for _, k := range []string{"email", "account", "user", "username", "label", "accountId"} {
		if s := strField(m, k); s != "" && len(s) <= 64 {
			return s
		}
	}
	return ""
}

// authKeyForProvider maps logical AuthEntry.Provider back to the raw JSON key
// inside agent-specific credential files when removing one entry.
func authKeyForProvider(spec AgentConfigSpec, m map[string]any, provider string) string {
	if _, ok := m[provider]; ok {
		return provider
	}
	switch spec.AgentID {
	case "claude":
		if provider == "anthropic" {
			if _, ok := m["claudeAiOauth"]; ok {
				return "claudeAiOauth"
			}
		}
	case "codex":
		if provider == "openai-chatgpt" {
			if _, ok := m["tokens"]; ok {
				return "tokens"
			}
		}
		if provider == "openai" {
			if _, ok := m["OPENAI_API_KEY"]; ok {
				return "OPENAI_API_KEY"
			}
		}
	}
	return ""
}

// RemoveAuthProvider removes a single provider's entry from an agent's JSON auth
// file atomically (with .bak backup and 0600 perms locally), leaving every other
// provider's auth untouched.
func RemoveAuthProvider(fsys vfs.FS, d *Doc, provider string) error {
	if d == nil || d.AuthPath == "" {
		return fmt.Errorf("agentcfg: no auth file for %s", provider)
	}
	if strings.TrimSpace(d.AuthRaw) == "" {
		return nil
	}
	m, err := decodeJSONMap(d.AuthRaw)
	if err != nil {
		return err
	}
	// Flat single-OAuth file (e.g. Gemini oauth_creds.json): clear whole object cleanly.
	if isFlatOAuthObject(m) && strings.EqualFold(provider, d.Spec.AgentID) || (d.Spec.AgentID == "gemini" && provider == "google" && isFlatOAuthObject(m)) {
		if err := writeSafe(fsys, d.AuthPath, "{}\n"); err != nil {
			return err
		}
		d.AuthRaw = "{}\n"
		d.AuthEntries = nil
		d.AuthConfigured = false
		return nil
	}
	key := authKeyForProvider(d.Spec, m, provider)
	if key == "" {
		return fmt.Errorf("agentcfg: auth entry %q not found", provider)
	}
	delete(m, key)
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	next := string(b) + "\n"
	if err := writeSafe(fsys, d.AuthPath, next); err != nil {
		return err
	}
	d.AuthRaw = next
	d.AuthEntries = ParseAuthEntries(d.Spec, next, time.Now())
	d.AuthConfigured = len(d.AuthEntries) > 0
	return nil
}

// HasOAuthFor reports whether d has an auth-file entry matching providerID.
func (d *Doc) HasOAuthFor(providerID string) (AuthEntry, bool) {
	if d == nil || providerID == "" {
		return AuthEntry{}, false
	}
	want := strings.ToLower(strings.TrimSpace(providerID))
	for _, e := range d.AuthEntries {
		ep := strings.ToLower(strings.TrimSpace(e.Provider))
		if ep == want || strings.HasPrefix(ep, want+"-") || strings.HasPrefix(want, ep+"-") {
			return e, true
		}
	}
	return AuthEntry{}, false
}
