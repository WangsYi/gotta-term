package agentcfg

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

func stripUTF8BOM(s string) string {
	return strings.TrimPrefix(s, "\xef\xbb\xbf")
}

// ParseDoc parses raw config/settings/auth file bytes into a unified editable Doc,
// preserving raw contents so untouched fields remain intact on write.
func ParseDoc(spec AgentConfigSpec, raw, settingsRaw, authRaw string) *Doc {
	raw = stripUTF8BOM(raw)
	settingsRaw = stripUTF8BOM(settingsRaw)
	authRaw = stripUTF8BOM(authRaw)
	d := &Doc{
		Spec:        spec,
		Exists:      strings.TrimSpace(raw) != "",
		RawText:     raw,
		SettingsRaw: settingsRaw,
		AuthRaw:     authRaw,
		RoleModels:  map[string]string{},
		RoleEfforts: map[string]string{},
		EnvVars:     map[string]string{},
	}
	if strings.TrimSpace(authRaw) != "" {
		d.AuthEntries = ParseAuthEntries(spec, authRaw, time.Now())
		if len(d.AuthEntries) > 0 {
			d.AuthConfigured = true
			d.AuthSummary = fmt.Sprintf("%d auth provider(s)", len(d.AuthEntries))
		}
	}

	switch spec.Format {
	case FormatPiModelsJSON:
		parsePi(d, raw, settingsRaw)
	case FormatClaudeSettings:
		parseClaude(d, raw)
	case FormatCodexTOML:
		parseCodexTOML(d, raw, authRaw)
	case FormatOpenCodeJSON:
		parseOpenCode(d, raw)
	case FormatGeminiSettings:
		parseGemini(d, raw)
	case FormatAgySettings:
		parseAgySettings(d, raw)
	case FormatMiniMaxYAML:
		parseMiniMaxYAML(d, raw)
	case FormatKimiTOML:
		parseKimiTOML(d, raw)
	case FormatOMPYAML:
		parseOMPYAML(d, raw, settingsRaw)
	case FormatContinueYAML:
		parseContinueYAML(d, raw)
	case FormatVibeTOML:
		parseVibeTOML(d, raw)
	case FormatGenericJSON:
		parseGenericJSON(d, raw)
	default:
		// Generic YAML/TOML text file: preserve as-is, expose auth status.
		if d.Exists {
			d.AuthSummary = "config file present"
		}
	}
	if !d.AuthConfigured {
		for _, p := range d.Providers {
			if strings.TrimSpace(p.APIKey) != "" {
				d.AuthConfigured = true
				d.AuthSummary = "API key configured"
				break
			}
		}
	}
	return d
}

// RenderDoc serializes changes in d back into its native config format while
// preserving unknown fields/comments. Returns updated (mainConfig, settingsJSON, authJSON).
func RenderDoc(d *Doc) (mainText, settingsText, authText string, err error) {
	if d == nil {
		return "", "", "", fmt.Errorf("agentcfg: nil doc")
	}
	settingsText = d.SettingsRaw
	authText = d.AuthRaw
	switch d.Spec.Format {
	case FormatPiModelsJSON:
		mainText, err = renderPiModels(d)
		if err != nil {
			return "", "", "", err
		}
		if d.Spec.SettingsRelPath != "" && strings.TrimSpace(d.DefaultModel) != "" {
			settingsText, err = renderPiSettings(d.SettingsRaw, d.DefaultModel)
			if err != nil {
				return "", "", "", err
			}
		}
		return mainText, settingsText, authText, nil
	case FormatClaudeSettings:
		mainText, err = renderClaude(d)
		return mainText, settingsText, authText, err
	case FormatCodexTOML:
		mainText = renderCodexTOML(d)
		if strings.TrimSpace(d.AuthRaw) != "" || findAPIKey(d, "openai") != "" {
			if next, aerr := renderCodexAuth(d); aerr == nil {
				authText = next
			}
		}
		return mainText, settingsText, authText, nil
	case FormatOpenCodeJSON:
		mainText, err = renderOpenCode(d)
		return mainText, settingsText, authText, err
	case FormatGeminiSettings:
		mainText, err = renderGemini(d)
		return mainText, settingsText, authText, err
	case FormatAgySettings:
		mainText, err = renderAgySettings(d)
		return mainText, settingsText, authText, err
	case FormatMiniMaxYAML:
		mainText = renderMiniMaxYAML(d)
		return mainText, settingsText, authText, nil
	case FormatKimiTOML:
		mainText = renderKimiTOML(d)
		return mainText, settingsText, authText, nil
	case FormatOMPYAML:
		mainText = renderOMPYAML(d)
		if d.Spec.SettingsRelPath != "" && (ompHasRoleConfig(d.DefaultModel, d.RoleModels) || strings.Contains(d.SettingsRaw, "modelRoles:")) {
			settingsText = renderOMPConfigYAML(d.SettingsRaw, d.DefaultModel, d.RoleModels, d.RoleEfforts)
		}
		return mainText, settingsText, authText, nil
	case FormatContinueYAML:
		mainText = renderContinueYAML(d)
		return mainText, settingsText, authText, nil
	case FormatVibeTOML:
		mainText = renderVibeTOML(d)
		return mainText, settingsText, authText, nil
	case FormatGenericJSON:
		mainText, err = renderGenericJSON(d)
		return mainText, settingsText, authText, err
	default:
		return d.RawText, settingsText, authText, nil
	}
}

func decodeJSONMap(raw string) (map[string]any, error) {
	raw = strings.TrimSpace(stripUTF8BOM(raw))
	if raw == "" {
		return map[string]any{}, nil
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil, err
	}
	if m == nil {
		m = map[string]any{}
	}
	return m, nil
}

func encodeJSONMap(m map[string]any) (string, error) {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return "", err
	}
	return string(b) + "\n", nil
}

func strField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func intField(m map[string]any, keys ...string) int {
	for _, k := range keys {
		switch x := m[k].(type) {
		case float64:
			return int(x)
		case int:
			return x
		}
	}
	return 0
}

func boolField(m map[string]any, key string) bool {
	b, _ := m[key].(bool)
	return b
}

func mapField(m map[string]any, key string) map[string]any {
	if v, ok := m[key].(map[string]any); ok {
		return v
	}
	return nil
}

func ensureMap(m map[string]any, key string) map[string]any {
	if v, ok := m[key].(map[string]any); ok && v != nil {
		return v
	}
	sub := map[string]any{}
	m[key] = sub
	return sub
}

func sortedKeys(m map[string]any) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

func findAPIKey(d *Doc, providerID string) string {
	for _, p := range d.Providers {
		if strings.EqualFold(p.ID, providerID) && strings.TrimSpace(p.APIKey) != "" {
			return strings.TrimSpace(p.APIKey)
		}
	}
	return ""
}

// --- Pi (`~/.pi/agent/models.json` + `settings.json`) ---

func parsePi(d *Doc, raw, settingsRaw string) {
	if strings.TrimSpace(settingsRaw) != "" {
		if sm, err := decodeJSONMap(settingsRaw); err == nil {
			prov := strField(sm, "defaultProvider")
			mod := strField(sm, "defaultModel")
			if prov != "" && mod != "" && !strings.Contains(mod, "/") {
				d.DefaultModel = prov + "/" + mod
				d.ActiveProvider = prov
			} else if mod != "" {
				d.DefaultModel = mod
			}
		}
	}
	if strings.TrimSpace(raw) == "" {
		return
	}
	m, err := decodeJSONMap(raw)
	if err != nil {
		d.ParseErr = err.Error()
		return
	}
	provs := mapField(m, "providers")
	for _, pid := range sortedKeys(provs) {
		pm := mapField(provs, pid)
		if pm == nil {
			continue
		}
		pc := ProviderConfig{
			ID:      pid,
			Name:    pid,
			BaseURL: strField(pm, "baseUrl", "baseURL"),
			APIKey:  strField(pm, "apiKey"),
			API:     strField(pm, "api"),
		}
		if rawModels, ok := pm["models"].([]any); ok {
			for _, it := range rawModels {
				mm, ok := it.(map[string]any)
				if !ok {
					continue
				}
				me := ModelEntry{
					ID:            strField(mm, "id"),
					Name:          strField(mm, "name"),
					ContextWindow: intField(mm, "contextWindow"),
					MaxTokens:     intField(mm, "maxTokens"),
					Reasoning:     boolField(mm, "reasoning"),
				}
				if inputs, ok := mm["input"].([]any); ok {
					for _, iv := range inputs {
						if s, ok := iv.(string); ok && strings.EqualFold(s, "image") {
							me.Images = true
						}
					}
				}
				if me.ID != "" {
					pc.Models = append(pc.Models, me)
				}
			}
		}
		d.Providers = append(d.Providers, pc)
	}
}

func renderPiModels(d *Doc) (string, error) {
	root, err := decodeJSONMap(d.RawText)
	if err != nil {
		root = map[string]any{}
	}
	provs := ensureMap(root, "providers")
	keep := map[string]bool{}
	for _, pc := range d.Providers {
		pid := strings.TrimSpace(pc.ID)
		if pid == "" {
			continue
		}
		keep[pid] = true
		pm := ensureMap(provs, pid)
		if pc.BaseURL != "" {
			pm["baseUrl"] = pc.BaseURL
		} else {
			delete(pm, "baseUrl")
		}
		if pc.APIKey != "" {
			pm["apiKey"] = pc.APIKey
		} else {
			delete(pm, "apiKey")
		}
		if pc.API != "" {
			pm["api"] = pc.API
		}
		existingByID := map[string]map[string]any{}
		if oldList, ok := pm["models"].([]any); ok {
			for _, it := range oldList {
				if mm, ok := it.(map[string]any); ok {
					if id := strField(mm, "id"); id != "" {
						existingByID[id] = mm
					}
				}
			}
		}
		models := make([]any, 0, len(pc.Models))
		for _, me := range pc.Models {
			id := strings.TrimSpace(me.ID)
			if id == "" {
				continue
			}
			mm := existingByID[id]
			if mm == nil {
				mm = map[string]any{}
			}
			mm["id"] = id
			if me.Name != "" {
				mm["name"] = me.Name
			} else if _, has := mm["name"]; !has {
				mm["name"] = id
			}
			if me.ContextWindow > 0 {
				mm["contextWindow"] = me.ContextWindow
			}
			if me.MaxTokens > 0 {
				mm["maxTokens"] = me.MaxTokens
			}
			mm["reasoning"] = me.Reasoning
			if me.Images {
				mm["input"] = []string{"text", "image"}
			} else if _, has := mm["input"]; !has {
				mm["input"] = []string{"text"}
			}
			models = append(models, mm)
		}
		pm["models"] = models
	}
	for pid := range provs {
		if !keep[pid] {
			delete(provs, pid)
		}
	}
	return encodeJSONMap(root)
}

func renderPiSettings(raw, defaultModel string) (string, error) {
	sm, err := decodeJSONMap(raw)
	if err != nil {
		sm = map[string]any{}
	}
	if prov, mod, ok := strings.Cut(defaultModel, "/"); ok && prov != "" && mod != "" {
		sm["defaultProvider"] = prov
		sm["defaultModel"] = mod
	} else {
		sm["defaultModel"] = defaultModel
	}
	return encodeJSONMap(sm)
}

// --- Claude Code (`~/.claude/settings.json`) ---

func parseClaude(d *Doc, raw string) {
	if strings.TrimSpace(raw) == "" {
		return
	}
	m, err := decodeJSONMap(raw)
	if err != nil {
		d.ParseErr = err.Error()
		return
	}
	d.DefaultModel = strField(m, "model")
	env := mapField(m, "env")
	for k, v := range env {
		if sv, ok := v.(string); ok {
			d.EnvVars[k] = sv
		}
	}
	if d.RoleModels == nil {
		d.RoleModels = map[string]string{}
	}
	if s := strings.TrimSpace(d.EnvVars["CLAUDE_CODE_SUBAGENT_MODEL"]); s != "" {
		d.RoleModels["subagent"] = s
	}
	if s := strings.TrimSpace(d.EnvVars["ANTHROPIC_DEFAULT_HAIKU_MODEL"]); s != "" {
		d.RoleModels["haiku"] = s
	}
	if s := strings.TrimSpace(d.EnvVars["ANTHROPIC_DEFAULT_SONNET_MODEL"]); s != "" {
		d.RoleModels["sonnet"] = s
	}
	if s := strings.TrimSpace(d.EnvVars["ANTHROPIC_DEFAULT_OPUS_MODEL"]); s != "" {
		d.RoleModels["opus"] = s
	}
	baseURL := d.EnvVars["ANTHROPIC_BASE_URL"]
	apiKey := d.EnvVars["ANTHROPIC_AUTH_TOKEN"]
	if apiKey == "" {
		apiKey = d.EnvVars["ANTHROPIC_API_KEY"]
	}
	if baseURL != "" || apiKey != "" || d.DefaultModel != "" {
		pc := ProviderConfig{
			ID:      "anthropic",
			Name:    "Anthropic",
			BaseURL: baseURL,
			APIKey:  apiKey,
			API:     "anthropic-messages",
		}
		if d.DefaultModel != "" {
			pc.Models = []ModelEntry{{ID: d.DefaultModel, Name: d.DefaultModel}}
		}
		d.Providers = []ProviderConfig{pc}
		if apiKey != "" {
			d.AuthConfigured = true
			d.AuthSummary = "API key configured"
		}
	}
}

func renderClaude(d *Doc) (string, error) {
	m, err := decodeJSONMap(d.RawText)
	if err != nil {
		m = map[string]any{}
	}
	if strings.TrimSpace(d.DefaultModel) != "" {
		m["model"] = strings.TrimSpace(d.DefaultModel)
	} else {
		delete(m, "model")
	}
	env := ensureMap(m, "env")
	if len(d.Providers) > 0 {
		pc := d.Providers[0]
		if strings.TrimSpace(pc.BaseURL) != "" {
			env["ANTHROPIC_BASE_URL"] = strings.TrimSpace(pc.BaseURL)
		} else {
			delete(env, "ANTHROPIC_BASE_URL")
		}
		if strings.TrimSpace(pc.APIKey) != "" {
			if _, hasTok := env["ANTHROPIC_AUTH_TOKEN"]; hasTok || !strings.HasPrefix(strings.TrimSpace(pc.APIKey), "sk-ant-") {
				env["ANTHROPIC_AUTH_TOKEN"] = strings.TrimSpace(pc.APIKey)
			} else {
				env["ANTHROPIC_API_KEY"] = strings.TrimSpace(pc.APIKey)
			}
		}
	}
	if s := strings.TrimSpace(d.RoleModels["subagent"]); s != "" {
		env["CLAUDE_CODE_SUBAGENT_MODEL"] = s
	} else {
		delete(env, "CLAUDE_CODE_SUBAGENT_MODEL")
	}
	if s := strings.TrimSpace(d.RoleModels["haiku"]); s != "" {
		env["ANTHROPIC_DEFAULT_HAIKU_MODEL"] = s
	} else {
		delete(env, "ANTHROPIC_DEFAULT_HAIKU_MODEL")
	}
	if s := strings.TrimSpace(d.RoleModels["sonnet"]); s != "" {
		env["ANTHROPIC_DEFAULT_SONNET_MODEL"] = s
	} else {
		delete(env, "ANTHROPIC_DEFAULT_SONNET_MODEL")
	}
	if s := strings.TrimSpace(d.RoleModels["opus"]); s != "" {
		env["ANTHROPIC_DEFAULT_OPUS_MODEL"] = s
	} else {
		delete(env, "ANTHROPIC_DEFAULT_OPUS_MODEL")
	}
	if len(env) == 0 {
		delete(m, "env")
	}
	return encodeJSONMap(m)
}

// --- OpenCode (`~/.config/opencode/opencode.json`) ---

func parseOpenCode(d *Doc, raw string) {
	if strings.TrimSpace(raw) == "" {
		return
	}
	m, err := decodeJSONMap(raw)
	if err != nil {
		d.ParseErr = err.Error()
		return
	}
	d.DefaultModel = strField(m, "model")
	if sm := strField(m, "small_model"); sm != "" {
		if d.RoleModels == nil {
			d.RoleModels = map[string]string{}
		}
		d.RoleModels["small"] = sm
	}
	provs := mapField(m, "provider")
	for _, pid := range sortedKeys(provs) {
		pm := mapField(provs, pid)
		if pm == nil {
			continue
		}
		opts := mapField(pm, "options")
		pc := ProviderConfig{
			ID:      pid,
			Name:    strField(pm, "name"),
			BaseURL: strField(opts, "baseURL", "baseUrl"),
			APIKey:  strField(opts, "apiKey"),
			API:     "openai-completions",
		}
		if pc.Name == "" {
			pc.Name = pid
		}
		models := mapField(pm, "models")
		for _, mid := range sortedKeys(models) {
			mm := mapField(models, mid)
			me := ModelEntry{ID: mid, Name: mid}
			if mm != nil {
				if n := strField(mm, "name"); n != "" {
					me.Name = n
				}
				if lim := mapField(mm, "limit"); lim != nil {
					me.ContextWindow = intField(lim, "context")
					me.MaxTokens = intField(lim, "output")
				}
			}
			pc.Models = append(pc.Models, me)
		}
		d.Providers = append(d.Providers, pc)
	}
}

func renderOpenCode(d *Doc) (string, error) {
	root, err := decodeJSONMap(d.RawText)
	if err != nil {
		root = map[string]any{}
	}
	if strings.TrimSpace(d.DefaultModel) != "" {
		root["model"] = strings.TrimSpace(d.DefaultModel)
	}
	if sm := strings.TrimSpace(d.RoleModels["small"]); sm != "" {
		root["small_model"] = sm
	} else {
		delete(root, "small_model")
	}
	provs := ensureMap(root, "provider")
	keep := map[string]bool{}
	for _, pc := range d.Providers {
		pid := strings.TrimSpace(pc.ID)
		if pid == "" {
			continue
		}
		keep[pid] = true
		pm := ensureMap(provs, pid)
		if _, has := pm["npm"]; !has {
			pm["npm"] = "@ai-sdk/openai-compatible"
		}
		if pc.Name != "" {
			pm["name"] = pc.Name
		}
		opts := ensureMap(pm, "options")
		if pc.BaseURL != "" {
			opts["baseURL"] = pc.BaseURL
		} else {
			delete(opts, "baseURL")
		}
		if pc.APIKey != "" {
			opts["apiKey"] = pc.APIKey
		} else {
			delete(opts, "apiKey")
		}
		models := ensureMap(pm, "models")
		keepM := map[string]bool{}
		for _, me := range pc.Models {
			mid := strings.TrimSpace(me.ID)
			if mid == "" {
				continue
			}
			keepM[mid] = true
			mm := ensureMap(models, mid)
			if me.Name != "" {
				mm["name"] = me.Name
			} else if _, has := mm["name"]; !has {
				mm["name"] = mid
			}
			if me.ContextWindow > 0 || me.MaxTokens > 0 {
				lim := ensureMap(mm, "limit")
				if me.ContextWindow > 0 {
					lim["context"] = me.ContextWindow
				}
				if me.MaxTokens > 0 {
					lim["output"] = me.MaxTokens
				}
			}
		}
		for mid := range models {
			if !keepM[mid] {
				delete(models, mid)
			}
		}
	}
	for pid := range provs {
		if !keep[pid] {
			delete(provs, pid)
		}
	}
	return encodeJSONMap(root)
}

// --- Gemini CLI (`~/.gemini/settings.json`) ---

func parseGemini(d *Doc, raw string) {
	if strings.TrimSpace(raw) == "" {
		return
	}
	m, err := decodeJSONMap(raw)
	if err != nil {
		d.ParseErr = err.Error()
		return
	}
	if mm := mapField(m, "model"); mm != nil {
		d.DefaultModel = strField(mm, "name")
	} else {
		d.DefaultModel = strField(m, "model")
	}
	if env := mapField(m, "env"); env != nil {
		for k, v := range env {
			if sv, ok := v.(string); ok {
				d.EnvVars[k] = sv
			}
		}
	}
	baseURL := d.EnvVars["GOOGLE_GEMINI_BASE_URL"]
	apiKey := d.EnvVars["GEMINI_API_KEY"]
	if baseURL != "" || apiKey != "" || d.DefaultModel != "" {
		pc := ProviderConfig{
			ID:      "gemini",
			Name:    "Gemini",
			BaseURL: baseURL,
			APIKey:  apiKey,
			API:     "google-generative-ai",
		}
		if d.DefaultModel != "" {
			pc.Models = []ModelEntry{{ID: d.DefaultModel, Name: d.DefaultModel}}
		}
		d.Providers = []ProviderConfig{pc}
	}
}

func renderGemini(d *Doc) (string, error) {
	m, err := decodeJSONMap(d.RawText)
	if err != nil {
		m = map[string]any{}
	}
	if strings.TrimSpace(d.DefaultModel) != "" {
		mm := ensureMap(m, "model")
		mm["name"] = strings.TrimSpace(d.DefaultModel)
	}
	if len(d.Providers) > 0 {
		pc := d.Providers[0]
		env := ensureMap(m, "env")
		if strings.TrimSpace(pc.BaseURL) != "" {
			env["GOOGLE_GEMINI_BASE_URL"] = strings.TrimSpace(pc.BaseURL)
		} else {
			delete(env, "GOOGLE_GEMINI_BASE_URL")
		}
		if strings.TrimSpace(pc.APIKey) != "" {
			env["GEMINI_API_KEY"] = strings.TrimSpace(pc.APIKey)
		}
		if len(env) == 0 {
			delete(m, "env")
		}
	}
	return encodeJSONMap(m)
}

// --- Generic JSON agent settings ---

func parseGenericJSON(d *Doc, raw string) {
	if strings.TrimSpace(raw) == "" {
		return
	}
	m, err := decodeJSONMap(raw)
	if err != nil {
		d.ParseErr = err.Error()
		return
	}
	if ms := strField(m, "model", "defaultModel"); ms != "" {
		d.DefaultModel = ms
	} else if mm := mapField(m, "model"); mm != nil {
		d.DefaultModel = strField(mm, "name", "id")
	}
	if env := mapField(m, "env"); env != nil {
		for k, v := range env {
			if sv, ok := v.(string); ok {
				d.EnvVars[k] = sv
			}
		}
	}
	baseURL := firstNonEmptyStr(strField(m, "baseUrl", "baseURL", "apiBase"), d.EnvVars["OPENAI_BASE_URL"])
	apiKey := firstNonEmptyStr(strField(m, "apiKey"), d.EnvVars["OPENAI_API_KEY"])
	if baseURL != "" || apiKey != "" || d.DefaultModel != "" {
		pc := ProviderConfig{
			ID:      d.Spec.AgentID,
			Name:    d.Spec.DisplayName,
			BaseURL: baseURL,
			APIKey:  apiKey,
			API:     d.Spec.DefaultAPI,
		}
		if d.DefaultModel != "" {
			pc.Models = []ModelEntry{{ID: d.DefaultModel, Name: d.DefaultModel}}
		}
		d.Providers = []ProviderConfig{pc}
	}
}

func renderGenericJSON(d *Doc) (string, error) {
	m, err := decodeJSONMap(d.RawText)
	if err != nil {
		m = map[string]any{}
	}
	if strings.TrimSpace(d.DefaultModel) != "" {
		if _, isMap := m["model"].(map[string]any); isMap {
			ensureMap(m, "model")["name"] = strings.TrimSpace(d.DefaultModel)
		} else {
			m["model"] = strings.TrimSpace(d.DefaultModel)
		}
	}
	if len(d.Providers) > 0 {
		pc := d.Providers[0]
		env := ensureMap(m, "env")
		if strings.TrimSpace(pc.BaseURL) != "" {
			env["OPENAI_BASE_URL"] = strings.TrimSpace(pc.BaseURL)
		}
		if strings.TrimSpace(pc.APIKey) != "" {
			env["OPENAI_API_KEY"] = strings.TrimSpace(pc.APIKey)
		}
		if len(env) == 0 {
			delete(m, "env")
		}
	}
	return encodeJSONMap(m)
}

// --- Codex CLI (`~/.codex/config.toml` + `auth.json`) ---

func parseCodexTOML(d *Doc, raw, authRaw string) {
	if strings.TrimSpace(authRaw) != "" {
		if am, err := decodeJSONMap(authRaw); err == nil {
			if k := strField(am, "OPENAI_API_KEY"); k != "" {
				d.EnvVars["OPENAI_API_KEY"] = k
				d.AuthConfigured = true
				d.AuthSummary = "OPENAI_API_KEY configured"
			}
		}
	}
	if strings.TrimSpace(raw) == "" {
		return
	}
	var curSection string
	byID := map[string]*ProviderConfig{}
	var order []string
	for _, ln := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		trim := strings.TrimSpace(ln)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		if strings.HasPrefix(trim, "[") && strings.HasSuffix(trim, "]") {
			curSection = strings.TrimSpace(trim[1 : len(trim)-1])
			continue
		}
		k, v, ok := strings.Cut(trim, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = unquoteTOMLValue(strings.TrimSpace(v))
		if curSection == "" {
			switch k {
			case "model":
				d.DefaultModel = v
			case "review_model":
				if v != "" {
					if d.RoleModels == nil {
						d.RoleModels = map[string]string{}
					}
					d.RoleModels["review"] = v
				}
			case "model_provider":
				d.ActiveProvider = v
			}
			continue
		}
		if strings.HasPrefix(curSection, "model_providers.") {
			pid := strings.Trim(strings.TrimPrefix(curSection, "model_providers."), `"`)
			if pid == "" {
				continue
			}
			pc := byID[pid]
			if pc == nil {
				pc = &ProviderConfig{ID: pid, Name: pid, API: "openai-responses"}
				byID[pid] = pc
				order = append(order, pid)
			}
			switch k {
			case "name":
				pc.Name = v
			case "base_url":
				pc.BaseURL = v
			case "env_key":
				pc.EnvKey = v
			case "wire_api":
				if v == "chat" {
					pc.API = "openai-completions"
				} else {
					pc.API = "openai-responses"
				}
			}
		}
	}
	for _, pid := range order {
		d.Providers = append(d.Providers, *byID[pid])
	}
	if len(d.Providers) == 0 && (d.DefaultModel != "" || d.EnvVars["OPENAI_API_KEY"] != "") {
		pc := ProviderConfig{
			ID:     "openai",
			Name:   "OpenAI",
			APIKey: d.EnvVars["OPENAI_API_KEY"],
			API:    "openai-responses",
		}
		if d.DefaultModel != "" {
			pc.Models = []ModelEntry{{ID: d.DefaultModel, Name: d.DefaultModel}}
		}
		d.Providers = []ProviderConfig{pc}
	}
}

func renderCodexTOML(d *Doc) string {
	lines := strings.Split(strings.ReplaceAll(d.RawText, "\r\n", "\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		lines = nil
	}
	// Strip existing managed [model_providers.*] sections and top-level model/model_provider keys.
	var kept []string
	skipSec := false
	for _, ln := range lines {
		trim := strings.TrimSpace(ln)
		if strings.HasPrefix(trim, "[") && strings.HasSuffix(trim, "]") {
			sec := strings.TrimSpace(trim[1 : len(trim)-1])
			skipSec = strings.HasPrefix(sec, "model_providers.")
			if skipSec {
				continue
			}
		}
		if skipSec {
			continue
		}
		if !hasSection(kept) && strings.Contains(trim, "=") {
			k := strings.TrimSpace(strings.SplitN(trim, "=", 2)[0])
			if k == "model" || k == "model_provider" || k == "review_model" {
				continue
			}
		}
		kept = append(kept, ln)
	}
	for len(kept) > 0 && strings.TrimSpace(kept[len(kept)-1]) == "" {
		kept = kept[:len(kept)-1]
	}

	var head []string
	if strings.TrimSpace(d.DefaultModel) != "" {
		head = append(head, "model = "+strconv.Quote(strings.TrimSpace(d.DefaultModel)))
	}
	if rm := strings.TrimSpace(d.RoleModels["review"]); rm != "" {
		head = append(head, "review_model = "+strconv.Quote(rm))
	}
	activeProv := strings.TrimSpace(d.ActiveProvider)
	if activeProv == "" && len(d.Providers) > 0 && d.Providers[0].ID != "openai" {
		activeProv = d.Providers[0].ID
	}
	if activeProv != "" {
		head = append(head, "model_provider = "+strconv.Quote(activeProv))
	}
	var out []string
	out = append(out, head...)
	if len(out) > 0 && len(kept) > 0 {
		out = append(out, "")
	}
	out = append(out, kept...)
	for _, pc := range d.Providers {
		pid := strings.TrimSpace(pc.ID)
		if pid == "" || (pid == "openai" && strings.TrimSpace(pc.BaseURL) == "") {
			continue
		}
		if len(out) > 0 && out[len(out)-1] != "" {
			out = append(out, "")
		}
		out = append(out, fmt.Sprintf("[model_providers.%s]", pid))
		name := pc.Name
		if name == "" {
			name = pid
		}
		out = append(out, "name = "+strconv.Quote(name))
		if strings.TrimSpace(pc.BaseURL) != "" {
			out = append(out, "base_url = "+strconv.Quote(strings.TrimSpace(pc.BaseURL)))
		}
		if strings.TrimSpace(pc.EnvKey) != "" {
			out = append(out, "env_key = "+strconv.Quote(strings.TrimSpace(pc.EnvKey)))
		}
		wire := "responses"
		if pc.API == "openai-completions" {
			wire = "chat"
		}
		out = append(out, "wire_api = "+strconv.Quote(wire))
	}
	if len(out) == 0 {
		return ""
	}
	return strings.Join(out, "\n") + "\n"
}

func renderCodexAuth(d *Doc) (string, error) {
	am, err := decodeJSONMap(d.AuthRaw)
	if err != nil {
		am = map[string]any{}
	}
	if key := findAPIKey(d, "openai"); key != "" {
		am["OPENAI_API_KEY"] = key
	}
	return encodeJSONMap(am)
}

func hasSection(lines []string) bool {
	for _, ln := range lines {
		t := strings.TrimSpace(ln)
		if strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]") {
			return true
		}
	}
	return false
}

func unquoteTOMLValue(v string) string {
	if i := strings.Index(v, " #"); i >= 0 && !strings.HasPrefix(v, `"`) {
		v = strings.TrimSpace(v[:i])
	}
	if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
		return v[1 : len(v)-1]
	}
	return v
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// FetchRemoteModels queries an OpenAI-compatible or Anthropic `/models` endpoint
// to populate available models for one-click selection inside the UI.
func FetchRemoteModels(ctx context.Context, baseURL, apiKey, api string) ([]ModelEntry, error) {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		return nil, fmt.Errorf("missing base URL")
	}
	modelsURL := base + "/models"
	if api == "anthropic-messages" && !strings.HasSuffix(base, "/v1") {
		modelsURL = base + "/v1/models"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, modelsURL, nil)
	if err != nil {
		return nil, err
	}
	key := strings.TrimSpace(apiKey)
	if key != "" && !strings.HasPrefix(key, "$") {
		if api == "anthropic-messages" {
			req.Header.Set("x-api-key", key)
			req.Header.Set("anthropic-version", "2023-06-01")
		} else {
			req.Header.Set("Authorization", "Bearer "+key)
		}
	}
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body[:min(len(body), 200)])))
	}
	var parsed struct {
		Data []struct {
			ID                 string   `json:"id"`
			Name               string   `json:"name"`
			DisplayName        string   `json:"display_name"`
			ContextWindow      int      `json:"context_window"`
			ContextLength      int      `json:"context_length"`
			MaxTokens          int      `json:"max_tokens"`
			SupportedEndpoints []string `json:"supported_endpoints"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, err
	}
	out := make([]ModelEntry, 0, len(parsed.Data))
	seen := map[string]bool{}
	for _, item := range parsed.Data {
		id := strings.TrimSpace(item.ID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		cw := item.ContextWindow
		if cw == 0 {
			cw = item.ContextLength
		}
		name := firstNonEmptyStr(item.DisplayName, item.Name, id)
		var eps []string
		epSeen := map[string]bool{}
		for _, ep := range item.SupportedEndpoints {
			ep = strings.TrimSpace(ep)
			if ep == "" || epSeen[ep] {
				continue
			}
			epSeen[ep] = true
			eps = append(eps, ep)
		}
		out = append(out, ModelEntry{
			ID:            id,
			Name:          name,
			ContextWindow: cw,
			MaxTokens:     item.MaxTokens,
			Endpoints:     eps,
		})
	}
	slices.SortFunc(out, func(a, b ModelEntry) int {
		return strings.Compare(a.ID, b.ID)
	})
	return out, nil
}
