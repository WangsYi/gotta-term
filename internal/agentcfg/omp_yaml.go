package agentcfg

import (
	"fmt"
	"strconv"
	"strings"
)

// --- Oh My Pi (`~/.omp/agent/models.yml`, fallback read `models.json`, settings `config.yml`) ---

func parseOMPYAML(d *Doc, raw, settingsRaw string) {
	if strings.TrimSpace(settingsRaw) != "" {
		dm, roles, efforts := parseOMPModelRoles(settingsRaw)
		if dm != "" {
			d.DefaultModel = dm
		}
		if d.RoleModels == nil {
			d.RoleModels = map[string]string{}
		}
		if d.RoleEfforts == nil {
			d.RoleEfforts = map[string]string{}
		}
		for k, v := range roles {
			if v != "" {
				d.RoleModels[k] = v
			}
		}
		for k, v := range efforts {
			if v != "" {
				d.RoleEfforts[k] = v
			}
		}
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return
	}
	// Legacy ~/.omp/agent/models.json shares Pi's exact JSON format.
	if strings.HasPrefix(trimmed, "{") {
		parsePi(d, raw, "")
		return
	}
	provs, _ := extractOMPYAML(raw)
	d.Providers = provs
	if d.ActiveProvider == "" && d.DefaultModel != "" {
		if pid, _, ok := strings.Cut(d.DefaultModel, "/"); ok {
			d.ActiveProvider = pid
		}
	}
}

var ompRoleOrder = []string{"default", "smol", "tiny", "task", "slow", "plan", "advisor", "commit", "vision"}

func isKnownOMPEffort(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "auto", "minimal", "low", "medium", "high", "xhigh", "max", "off", "none":
		return true
	default:
		return false
	}
}

func splitOMPModelEffort(val string) (model, effort string) {
	val = strings.TrimSpace(val)
	if idx := strings.LastIndexByte(val, ':'); idx > 0 {
		suf := strings.TrimSpace(val[idx+1:])
		if isKnownOMPEffort(suf) {
			return strings.TrimSpace(val[:idx]), strings.ToLower(suf)
		}
	}
	return val, ""
}

func joinOMPModelEffort(model, effort string) string {
	m := strings.TrimSpace(model)
	if m == "" {
		return ""
	}
	e := strings.ToLower(strings.TrimSpace(effort))
	if e != "" && e != "default" && e != "auto" && isKnownOMPEffort(e) {
		return m + ":" + e
	}
	return m
}

func parseOMPModelRoles(raw string) (defaultModel string, roles map[string]string, efforts map[string]string) {
	roles = map[string]string{}
	efforts = map[string]string{}
	norm := strings.ReplaceAll(stripUTF8BOM(raw), "\r\n", "\n")
	inRoles := false
	rolesIndent := -1
	for _, ln := range strings.Split(norm, "\n") {
		t := strings.TrimSpace(ln)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		ind := yamlIndent(ln)
		k, v, ok := yamlSplitKV(t)
		if !ok {
			continue
		}
		if ind == 0 {
			if k == "defaultModel" && defaultModel == "" {
				defaultModel = yamlUnquote(v)
			}
			inRoles = (k == "modelRoles")
			rolesIndent = ind
			continue
		}
		if inRoles && ind > rolesIndent {
			val := yamlUnquote(v)
			switch k {
			case "default":
				if val != "" {
					defaultModel = val
				}
			case "smol", "tiny", "task", "slow", "plan", "advisor", "commit", "vision":
				if val != "" {
					m, e := splitOMPModelEffort(val)
					roles[k] = m
					if e != "" {
						efforts[k] = e
					}
				}
			}
		}
	}
	return defaultModel, roles, efforts
}

func ompHasRoleConfig(defaultModel string, roles map[string]string) bool {
	if strings.TrimSpace(defaultModel) != "" {
		return true
	}
	for _, k := range ompRoleOrder[1:] {
		if strings.TrimSpace(roles[k]) != "" {
			return true
		}
	}
	return false
}

func renderOMPConfigYAML(raw, defaultModel string, roles, efforts map[string]string) string {
	want := map[string]string{
		"default": strings.TrimSpace(defaultModel),
	}
	for _, k := range ompRoleOrder[1:] {
		want[k] = joinOMPModelEffort(roles[k], efforts[k])
	}
	norm := strings.ReplaceAll(stripUTF8BOM(raw), "\r\n", "\n")
	if strings.TrimSpace(norm) == "" {
		if !ompHasRoleConfig(defaultModel, roles) {
			return raw
		}
		var b strings.Builder
		b.WriteString("modelRoles:\n")
		for _, k := range ompRoleOrder {
			if v := want[k]; v != "" {
				fmt.Fprintf(&b, "  %s: %s\n", k, yamlQuote(v))
			}
		}
		return b.String()
	}

	lines := strings.Split(norm, "\n")
	var out []string
	var keptRoles []string
	seen := map[string]bool{}
	hadRolesBlock := false
	inRoles := false
	rolesIndent := -1
	rolesChildIndent := "  "
	insertedAt := -1

	flushRoles := func() {
		for _, k := range ompRoleOrder {
			if !seen[k] && want[k] != "" {
				keptRoles = append(keptRoles, rolesChildIndent+k+": "+yamlQuote(want[k]))
				seen[k] = true
			}
		}
		if len(keptRoles) == 0 {
			out = append(out, "modelRoles: {}")
		} else {
			out = append(out, "modelRoles:")
			out = append(out, keptRoles...)
		}
		keptRoles = nil
	}

	for _, ln := range lines {
		t := strings.TrimSpace(ln)
		ind := yamlIndent(ln)
		if inRoles {
			if t == "" || strings.HasPrefix(t, "#") {
				keptRoles = append(keptRoles, ln)
				continue
			}
			if ind > rolesIndent {
				if rolesChildIndent == "  " && ind > 0 {
					rolesChildIndent = strings.Repeat(" ", ind)
				}
				if k, _, ok := yamlSplitKV(t); ok {
					if _, managed := want[k]; managed {
						seen[k] = true
						if want[k] != "" {
							keptRoles = append(keptRoles, strings.Repeat(" ", ind)+k+": "+yamlQuote(want[k]))
						}
						continue
					}
				}
				keptRoles = append(keptRoles, ln)
				continue
			}
			// Leaving modelRoles block.
			flushRoles()
			inRoles = false
		}
		if ind == 0 && t != "" && !strings.HasPrefix(t, "#") {
			if k, _, ok := yamlSplitKV(t); ok && k == "modelRoles" {
				hadRolesBlock = true
				inRoles = true
				rolesIndent = ind
				insertedAt = len(out)
				continue
			}
		}
		out = append(out, ln)
	}
	if inRoles {
		flushRoles()
	}
	_ = insertedAt
	if !hadRolesBlock && ompHasRoleConfig(defaultModel, roles) {
		for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
			out = out[:len(out)-1]
		}
		out = append(out, "modelRoles:")
		for _, k := range ompRoleOrder {
			if v := want[k]; v != "" {
				out = append(out, "  "+k+": "+yamlQuote(v))
			}
		}
	}
	res := strings.TrimRight(strings.Join(out, "\n"), "\n")
	if res == "" {
		return ""
	}
	return res + "\n"
}

func extractOMPYAML(raw string) (provs []ProviderConfig, remaining []string) {
	norm := strings.ReplaceAll(stripUTF8BOM(raw), "\r\n", "\n")
	lines := strings.Split(norm, "\n")
	i := 0
	for i < len(lines) {
		ln := lines[i]
		t := strings.TrimSpace(ln)
		if yamlIndent(ln) == 0 && t != "" && !strings.HasPrefix(t, "#") {
			if k, _, ok := yamlSplitKV(t); ok && k == "providers" {
				i++
				start := i
				for i < len(lines) {
					nt := strings.TrimSpace(lines[i])
					if nt != "" && !strings.HasPrefix(nt, "#") && yamlIndent(lines[i]) == 0 {
						break
					}
					i++
				}
				provs = append(provs, parseOMPProvidersBlock(lines[start:i])...)
				continue
			}
		}
		remaining = append(remaining, ln)
		i++
	}
	return provs, remaining
}

func parseOMPProvidersBlock(lines []string) []ProviderConfig {
	var out []ProviderConfig
	provIndent := -1
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if ind := yamlIndent(l); ind > 0 {
			provIndent = ind
			break
		}
	}
	if provIndent < 0 {
		return nil
	}
	i := 0
	for i < len(lines) {
		l := lines[i]
		t := strings.TrimSpace(l)
		if t == "" || strings.HasPrefix(t, "#") || yamlIndent(l) != provIndent {
			i++
			continue
		}
		pid, _, ok := yamlSplitKV(t)
		if !ok {
			i++
			continue
		}
		i++
		start := i
		for i < len(lines) {
			nt := strings.TrimSpace(lines[i])
			if nt != "" && !strings.HasPrefix(nt, "#") && yamlIndent(lines[i]) <= provIndent {
				break
			}
			i++
		}
		out = append(out, parseOneOMPProvider(pid, lines[start:i], provIndent))
	}
	return out
}

func parseOneOMPProvider(id string, lines []string, provIndent int) ProviderConfig {
	pc := ProviderConfig{ID: id, Name: id, API: "openai-completions"}
	fieldIndent := -1
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if t != "" && !strings.HasPrefix(t, "#") {
			if ind := yamlIndent(l); ind > provIndent {
				fieldIndent = ind
				break
			}
		}
	}
	if fieldIndent < 0 {
		return pc
	}
	i := 0
	for i < len(lines) {
		l := lines[i]
		t := strings.TrimSpace(l)
		if t == "" || strings.HasPrefix(t, "#") || yamlIndent(l) != fieldIndent {
			i++
			continue
		}
		k, v, ok := yamlSplitKV(t)
		if !ok {
			i++
			continue
		}
		switch k {
		case "name":
			pc.Name = yamlUnquote(v)
			i++
		case "baseUrl", "baseURL", "base_url":
			pc.BaseURL = yamlUnquote(v)
			i++
		case "apiKey", "api_key":
			pc.APIKey = yamlUnquote(v)
			i++
		case "api":
			if s := yamlUnquote(v); s != "" {
				pc.API = s
			}
			i++
		case "models":
			i++
			start := i
			for i < len(lines) {
				nt := strings.TrimSpace(lines[i])
				if nt != "" && !strings.HasPrefix(nt, "#") && yamlIndent(lines[i]) <= fieldIndent {
					break
				}
				i++
			}
			pc.Models = parseOMPModelsList(lines[start:i])
		default:
			i++
		}
	}
	return pc
}

func parseOMPModelsList(lines []string) []ModelEntry {
	var out []ModelEntry
	var cur *ModelEntry
	flush := func() {
		if cur != nil && strings.TrimSpace(cur.ID) != "" {
			if cur.Name == "" {
				cur.Name = cur.ID
			}
			out = append(out, *cur)
		}
		cur = nil
	}
	inInput := false
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if strings.HasPrefix(t, "- ") {
			rest := strings.TrimSpace(t[2:])
			if inInput {
				if strings.EqualFold(yamlUnquote(rest), "image") && cur != nil {
					cur.Images = true
				}
				continue
			}
			flush()
			cur = &ModelEntry{}
			if k, v, ok := yamlSplitKV(rest); ok {
				applyOMPModelKV(cur, k, v, &inInput)
			} else {
				cur.ID = yamlUnquote(rest)
			}
			continue
		}
		if k, v, ok := yamlSplitKV(t); ok && cur != nil {
			if k != "input" {
				inInput = false
			}
			applyOMPModelKV(cur, k, v, &inInput)
		}
	}
	flush()
	return out
}

func applyOMPModelKV(m *ModelEntry, k, v string, inInput *bool) {
	switch k {
	case "id":
		m.ID = yamlUnquote(v)
	case "name":
		m.Name = yamlUnquote(v)
	case "contextWindow", "context_window":
		if n, err := strconv.Atoi(yamlUnquote(v)); err == nil && n > 0 {
			m.ContextWindow = n
		}
	case "maxTokens", "max_tokens":
		if n, err := strconv.Atoi(yamlUnquote(v)); err == nil && n > 0 {
			m.MaxTokens = n
		}
	case "reasoning":
		m.Reasoning = strings.EqualFold(yamlUnquote(v), "true")
	case "input":
		if strings.Contains(strings.ToLower(v), "image") {
			m.Images = true
		}
		*inInput = (strings.TrimSpace(v) == "")
	}
}

func renderOMPYAML(d *Doc) string {
	var remaining []string
	if trimmed := strings.TrimSpace(d.RawText); trimmed != "" && !strings.HasPrefix(trimmed, "{") {
		_, remaining = extractOMPYAML(d.RawText)
	}
	for len(remaining) > 0 && strings.TrimSpace(remaining[len(remaining)-1]) == "" {
		remaining = remaining[:len(remaining)-1]
	}
	var b strings.Builder
	for _, l := range remaining {
		b.WriteString(l)
		b.WriteByte('\n')
	}
	if len(d.Providers) > 0 {
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString("providers:\n")
		for _, pc := range d.Providers {
			id := strings.TrimSpace(pc.ID)
			if id == "" {
				continue
			}
			b.WriteString("  ")
			b.WriteString(yamlQuote(id))
			b.WriteString(":\n")
			if u := strings.TrimSpace(pc.BaseURL); u != "" {
				fmt.Fprintf(&b, "    baseUrl: %s\n", yamlQuote(u))
			}
			if api := strings.TrimSpace(pc.API); api != "" {
				fmt.Fprintf(&b, "    api: %s\n", yamlQuote(api))
			}
			if k := strings.TrimSpace(pc.APIKey); k != "" {
				fmt.Fprintf(&b, "    apiKey: %s\n", yamlQuote(k))
			}
			if len(pc.Models) > 0 {
				b.WriteString("    models:\n")
				for _, m := range pc.Models {
					mid := strings.TrimSpace(m.ID)
					if mid == "" {
						continue
					}
					fmt.Fprintf(&b, "      - id: %s\n", yamlQuote(mid))
					if name := strings.TrimSpace(m.Name); name != "" && name != mid {
						fmt.Fprintf(&b, "        name: %s\n", yamlQuote(name))
					}
					if m.ContextWindow > 0 {
						fmt.Fprintf(&b, "        contextWindow: %d\n", m.ContextWindow)
					}
					if m.MaxTokens > 0 {
						fmt.Fprintf(&b, "        maxTokens: %d\n", m.MaxTokens)
					}
					if m.Reasoning {
						b.WriteString("        reasoning: true\n")
					}
					if m.Images {
						b.WriteString("        input: [text, image]\n")
					}
				}
			}
		}
	}
	return b.String()
}
