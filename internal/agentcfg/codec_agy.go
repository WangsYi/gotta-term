package agentcfg

import (
	"fmt"
	"strings"
)

// AgyToolPermissionOptions returns the valid toolPermission values supported
// by Antigravity (agy) settings.json.
func AgyToolPermissionOptions() []string {
	return []string{"request-review", "auto", "always-proceed"}
}

func normalizeAgyToolPermission(v string) (string, bool) {
	s := strings.ToLower(strings.TrimSpace(v))
	if s == "" {
		return "", true
	}
	for _, opt := range AgyToolPermissionOptions() {
		if s == opt {
			return opt, true
		}
	}
	return "", false
}

// --- Antigravity CLI (`~/.gemini/antigravity-cli/settings.json`) ---

func parseAgySettings(d *Doc, raw string) {
	if strings.TrimSpace(raw) == "" {
		return
	}
	m, err := decodeJSONMap(raw)
	if err != nil {
		d.ParseErr = err.Error()
		return
	}
	d.DefaultModel = strField(m, "model")
	d.ToolPermission = strField(m, "toolPermission")
	d.AgentMode = strField(m, "agentMode")
	if d.DefaultModel != "" {
		d.Providers = []ProviderConfig{{
			ID:     "agy",
			Name:   "Antigravity",
			API:    "google-generative-ai",
			Models: []ModelEntry{{ID: d.DefaultModel, Name: d.DefaultModel}},
		}}
	}
}

func renderAgySettings(d *Doc) (string, error) {
	m, err := decodeJSONMap(d.RawText)
	if err != nil {
		m = map[string]any{}
	}
	if model := strings.TrimSpace(d.DefaultModel); model != "" {
		m["model"] = model
	} else {
		delete(m, "model")
	}
	if tpRaw := strings.TrimSpace(d.ToolPermission); tpRaw != "" {
		tp, ok := normalizeAgyToolPermission(tpRaw)
		if !ok {
			return "", fmt.Errorf("agentcfg: invalid agy toolPermission %q (want request-review, auto, or always-proceed)", tpRaw)
		}
		m["toolPermission"] = tp
	} else {
		delete(m, "toolPermission")
	}
	if mode := strings.TrimSpace(d.AgentMode); mode != "" {
		m["agentMode"] = mode
	} else {
		delete(m, "agentMode")
	}
	return encodeJSONMap(m)
}
