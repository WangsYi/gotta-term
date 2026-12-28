package agentcfg

import (
	"fmt"
	"strconv"
	"strings"
)

// --- Continue CLI (`~/.continue/config.yaml`) ---

func parseContinueYAML(d *Doc, raw string) {
	if strings.TrimSpace(raw) == "" {
		return
	}
	provs, _ := extractContinueYAML(raw)
	d.Providers = provs
	if d.DefaultModel == "" && len(provs) > 0 && len(provs[0].Models) > 0 {
		d.DefaultModel = provs[0].ID + "/" + provs[0].Models[0].ID
	}
}

func extractContinueYAML(raw string) ([]ProviderConfig, []string) {
	norm := strings.ReplaceAll(stripUTF8BOM(raw), "\r\n", "\n")
	lines := strings.Split(norm, "\n")
	var remaining []string
	var modelBlock []string
	i := 0
	for i < len(lines) {
		ln := lines[i]
		t := strings.TrimSpace(ln)
		if yamlIndent(ln) == 0 && t != "" && !strings.HasPrefix(t, "#") {
			if k, _, ok := yamlSplitKV(t); ok && k == "models" {
				i++
				for i < len(lines) {
					nt := strings.TrimSpace(lines[i])
					if nt != "" && !strings.HasPrefix(nt, "#") && yamlIndent(lines[i]) == 0 {
						break
					}
					modelBlock = append(modelBlock, lines[i])
					i++
				}
				continue
			}
		}
		remaining = append(remaining, ln)
		i++
	}

	type cm struct {
		name, provider, model, apiBase, apiKey string
	}
	var items []cm
	var cur *cm
	flush := func() {
		if cur != nil && strings.TrimSpace(cur.model) != "" {
			items = append(items, *cur)
		}
		cur = nil
	}
	apply := func(k, v string) {
		if cur == nil {
			return
		}
		switch k {
		case "name":
			cur.name = yamlUnquote(v)
		case "provider":
			cur.provider = yamlUnquote(v)
		case "model":
			cur.model = yamlUnquote(v)
		case "apiBase":
			cur.apiBase = yamlUnquote(v)
		case "apiKey":
			cur.apiKey = yamlUnquote(v)
		}
	}
	for _, l := range modelBlock {
		t := strings.TrimSpace(l)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if strings.HasPrefix(t, "- ") {
			rest := strings.TrimSpace(t[2:])
			if k, v, ok := yamlSplitKV(rest); ok {
				flush()
				cur = &cm{}
				apply(k, v)
			}
			continue
		}
		if k, v, ok := yamlSplitKV(t); ok {
			apply(k, v)
		}
	}
	flush()

	byID := map[string]*ProviderConfig{}
	var order []string
	for _, it := range items {
		pid := strings.TrimSpace(it.provider)
		if pid == "" {
			pid = "openai"
		}
		p, ok := byID[pid]
		if !ok {
			api := "openai-completions"
			if strings.EqualFold(pid, "anthropic") {
				api = "anthropic-messages"
			} else if strings.EqualFold(pid, "gemini") || strings.EqualFold(pid, "google") {
				api = "google-generative-ai"
			}
			p = &ProviderConfig{ID: pid, Name: pid, BaseURL: it.apiBase, APIKey: it.apiKey, API: api}
			byID[pid] = p
			order = append(order, pid)
		}
		if p.BaseURL == "" {
			p.BaseURL = it.apiBase
		}
		if p.APIKey == "" {
			p.APIKey = it.apiKey
		}
		name := it.name
		if name == "" {
			name = it.model
		}
		p.Models = append(p.Models, ModelEntry{ID: it.model, Name: name})
	}
	out := make([]ProviderConfig, 0, len(order))
	for _, id := range order {
		out = append(out, *byID[id])
	}
	return out, remaining
}

func renderContinueYAML(d *Doc) string {
	_, remaining := extractContinueYAML(d.RawText)
	for len(remaining) > 0 && strings.TrimSpace(remaining[len(remaining)-1]) == "" {
		remaining = remaining[:len(remaining)-1]
	}
	var b strings.Builder
	if len(remaining) == 0 {
		b.WriteString("name: Gotta Config\nversion: 1.0.0\nschema: v1\n")
	} else {
		for _, l := range remaining {
			b.WriteString(l)
			b.WriteByte('\n')
		}
	}
	b.WriteByte('\n')
	b.WriteString("models:\n")
	for _, pc := range d.Providers {
		pid := strings.TrimSpace(pc.ID)
		if pid == "" {
			continue
		}
		for _, m := range pc.Models {
			mid := strings.TrimSpace(m.ID)
			if mid == "" {
				continue
			}
			name := strings.TrimSpace(m.Name)
			if name == "" {
				name = mid
			}
			fmt.Fprintf(&b, "  - name: %s\n", yamlQuote(name))
			contProv := pid
			if pc.API == "anthropic-messages" && !strings.EqualFold(pid, "anthropic") {
				contProv = "anthropic"
			} else if pc.API == "openai-completions" && pid != "ollama" && pid != "lmstudio" && pid != "openrouter" {
				contProv = "openai"
			}
			fmt.Fprintf(&b, "    provider: %s\n", yamlQuote(contProv))
			fmt.Fprintf(&b, "    model: %s\n", yamlQuote(mid))
			if u := strings.TrimSpace(pc.BaseURL); u != "" {
				fmt.Fprintf(&b, "    apiBase: %s\n", yamlQuote(u))
			}
			if k := strings.TrimSpace(pc.APIKey); k != "" {
				fmt.Fprintf(&b, "    apiKey: %s\n", yamlQuote(k))
			}
			b.WriteString("    roles: [chat, edit, apply]\n")
		}
	}
	return b.String()
}

// --- Mistral Vibe (`~/.vibe/config.toml`) ---

func parseVibeTOML(d *Doc, raw string) {
	if strings.TrimSpace(raw) == "" {
		return
	}
	provs, _ := extractVibeTOML(d, raw)
	d.Providers = provs
}

func extractVibeTOML(d *Doc, raw string) ([]ProviderConfig, []string) {
	norm := strings.ReplaceAll(stripUTF8BOM(raw), "\r\n", "\n")
	lines := strings.Split(norm, "\n")
	byID := map[string]*ProviderConfig{}
	var order []string
	var remaining []string
	ensure := func(id string) *ProviderConfig {
		if p, ok := byID[id]; ok {
			return p
		}
		p := &ProviderConfig{ID: id, Name: id, API: "openai-completions"}
		byID[id] = p
		order = append(order, id)
		return p
	}
	type vm struct{ name, provider, alias string }
	var models []vm
	cur := "" // "", "prov", "model", "other"
	var curP map[string]string
	var curM map[string]string
	flush := func() {
		if cur == "prov" && curP != nil {
			id := strings.TrimSpace(curP["name"])
			if id != "" {
				p := ensure(id)
				p.BaseURL = curP["api_base"]
				p.EnvKey = curP["api_key_env_var"]
				if curP["api_style"] == "anthropic" {
					p.API = "anthropic-messages"
				}
			}
		}
		if cur == "model" && curM != nil {
			if strings.TrimSpace(curM["name"]) != "" {
				models = append(models, vm{name: curM["name"], provider: curM["provider"], alias: curM["alias"]})
			}
		}
		curP, curM = nil, nil
	}
	for _, ln := range lines {
		trim := strings.TrimSpace(ln)
		if trim == "[[providers]]" {
			flush()
			cur = "prov"
			curP = map[string]string{}
			continue
		}
		if trim == "[[models]]" {
			flush()
			cur = "model"
			curM = map[string]string{}
			continue
		}
		if strings.HasPrefix(trim, "[") && strings.HasSuffix(trim, "]") {
			flush()
			cur = "other"
			remaining = append(remaining, ln)
			continue
		}
		switch cur {
		case "":
			if k, v, ok := strings.Cut(trim, "="); ok && strings.TrimSpace(k) == "active_model" {
				if d != nil {
					d.DefaultModel = unquoteTOMLValue(strings.TrimSpace(v))
				}
				continue
			}
			remaining = append(remaining, ln)
		case "prov":
			if k, v, ok := strings.Cut(trim, "="); ok && !strings.HasPrefix(trim, "#") {
				curP[strings.TrimSpace(k)] = unquoteTOMLValue(strings.TrimSpace(v))
			}
		case "model":
			if k, v, ok := strings.Cut(trim, "="); ok && !strings.HasPrefix(trim, "#") {
				curM[strings.TrimSpace(k)] = unquoteTOMLValue(strings.TrimSpace(v))
			}
		default:
			remaining = append(remaining, ln)
		}
	}
	flush()
	for _, m := range models {
		pid := strings.TrimSpace(m.provider)
		if pid == "" {
			continue
		}
		p := ensure(pid)
		name := m.alias
		if name == "" {
			name = m.name
		}
		p.Models = append(p.Models, ModelEntry{ID: m.name, Name: name})
	}
	out := make([]ProviderConfig, 0, len(order))
	for _, id := range order {
		out = append(out, *byID[id])
	}
	return out, remaining
}

func renderVibeTOML(d *Doc) string {
	_, remaining := extractVibeTOML(nil, d.RawText)
	for len(remaining) > 0 && strings.TrimSpace(remaining[len(remaining)-1]) == "" {
		remaining = remaining[:len(remaining)-1]
	}
	var b strings.Builder
	if dm := strings.TrimSpace(d.DefaultModel); dm != "" {
		fmt.Fprintf(&b, "active_model = %s\n", strconv.Quote(dm))
	}
	for _, l := range remaining {
		b.WriteString(l)
		b.WriteByte('\n')
	}
	for _, pc := range d.Providers {
		pid := strings.TrimSpace(pc.ID)
		if pid == "" {
			continue
		}
		b.WriteString("\n[[providers]]\n")
		fmt.Fprintf(&b, "name = %s\n", strconv.Quote(pid))
		if u := strings.TrimSpace(pc.BaseURL); u != "" {
			fmt.Fprintf(&b, "api_base = %s\n", strconv.Quote(u))
		}
		if ek := strings.TrimSpace(pc.EnvKey); ek != "" {
			fmt.Fprintf(&b, "api_key_env_var = %s\n", strconv.Quote(ek))
		}
		style := "openai"
		if pc.API == "anthropic-messages" {
			style = "anthropic"
		}
		fmt.Fprintf(&b, "api_style = %s\n", strconv.Quote(style))
		b.WriteString(`backend = "GENERIC"` + "\n")
	}
	for _, pc := range d.Providers {
		pid := strings.TrimSpace(pc.ID)
		if pid == "" {
			continue
		}
		for _, m := range pc.Models {
			mid := strings.TrimSpace(m.ID)
			if mid == "" {
				continue
			}
			b.WriteString("\n[[models]]\n")
			fmt.Fprintf(&b, "name = %s\n", strconv.Quote(mid))
			fmt.Fprintf(&b, "provider = %s\n", strconv.Quote(pid))
			alias := strings.TrimSpace(m.Name)
			if alias == "" {
				alias = pid + "/" + mid
			}
			fmt.Fprintf(&b, "alias = %s\n", strconv.Quote(alias))
		}
	}
	return b.String()
}
