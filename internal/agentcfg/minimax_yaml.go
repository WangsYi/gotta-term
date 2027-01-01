package agentcfg

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"gotta/internal/vfs"
)

// --- MiniMax Code (`~/.minimax/config.yaml`) ---

type minimaxYAMLModelExtras struct {
	lines []string
}

type minimaxYAMLProviderExtras struct {
	lines    []string // unrecognized lines (e.g. headers:) at provider indent
	optLines []string // unrecognized lines under options:
	models   map[string]minimaxYAMLModelExtras
}

func yamlIndent(line string) int {
	n := 0
	for i := 0; i < len(line); i++ {
		if line[i] == ' ' {
			n++
		} else if line[i] == '\t' {
			n += 2
		} else {
			break
		}
	}
	return n
}

func yamlSplitKV(trimmed string) (key, val string, ok bool) {
	if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "-") {
		return "", "", false
	}
	idx := strings.IndexByte(trimmed, ':')
	if idx <= 0 {
		return "", "", false
	}
	if idx+1 < len(trimmed) && trimmed[idx+1] != ' ' && trimmed[idx+1] != '\t' {
		return "", "", false
	}
	key = yamlUnquote(strings.TrimSpace(trimmed[:idx]))
	val = strings.TrimSpace(trimmed[idx+1:])
	if i := yamlInlineCommentIdx(val); i >= 0 {
		val = strings.TrimSpace(val[:i])
	}
	return key, val, key != ""
}

func yamlInlineCommentIdx(s string) int {
	inSingle, inDouble, esc := false, false, false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if esc {
			esc = false
			continue
		}
		if inDouble && ch == '\\' {
			esc = true
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
			continue
		}
		if ch == '#' && !inSingle && !inDouble && (i == 0 || s[i-1] == ' ' || s[i-1] == '\t') {
			return i
		}
	}
	return -1
}

func yamlUnquote(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		if u, err := strconv.Unquote(s); err == nil {
			return u
		}
		return s[1 : len(s)-1]
	}
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return strings.ReplaceAll(s[1:len(s)-1], "''", "'")
	}
	return s
}

func yamlQuote(s string) string {
	if s == "" {
		return `""`
	}
	needQuote := strings.TrimSpace(s) != s ||
		strings.ContainsAny(s, ":#{}[]&*!|>'\"%@`\n\r\t") ||
		s == "true" || s == "false" || s == "null" || s == "~"
	if !needQuote {
		if _, err := strconv.ParseFloat(s, 64); err == nil {
			needQuote = true
		}
	}
	if !needQuote {
		return s
	}
	return strconv.Quote(s)
}

func parseMiniMaxYAML(d *Doc, raw string) {
	if strings.TrimSpace(raw) == "" {
		return
	}
	providers, _, _, _, _ := extractMiniMaxYAML(d, raw)
	d.Providers = providers
	if d.ActiveProvider == "" && d.DefaultModel != "" {
		if prov, _, ok := strings.Cut(d.DefaultModel, "/"); ok && prov != "" {
			d.ActiveProvider = prov
		}
	}
}

func extractMiniMaxYAML(d *Doc, raw string) (providers []ProviderConfig, extras map[string]minimaxYAMLProviderExtras, advisorExtras []string, advPolicyExtras []string, remaining []string) {
	norm := strings.ReplaceAll(stripUTF8BOM(raw), "\r\n", "\n")
	lines := strings.Split(norm, "\n")
	extras = map[string]minimaxYAMLProviderExtras{}

	i := 0
	for i < len(lines) {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		ind := yamlIndent(line)

		if ind == 0 && trimmed != "" && !strings.HasPrefix(trimmed, "#") {
			if k, v, ok := yamlSplitKV(trimmed); ok {
				switch k {
				case "defaultModel":
					if d != nil {
						d.DefaultModel = yamlUnquote(v)
					}
					i++
					continue
				case "defaultAdvisor":
					i++
					start := i
					for i < len(lines) {
						t := strings.TrimSpace(lines[i])
						if t != "" && !strings.HasPrefix(t, "#") && yamlIndent(lines[i]) == 0 {
							break
						}
						i++
					}
					var advIndent = -1
					for _, al := range lines[start:i] {
						at := strings.TrimSpace(al)
						if at != "" && !strings.HasPrefix(at, "#") {
							if ind := yamlIndent(al); ind > 0 {
								advIndent = ind
								break
							}
						}
					}
					inThinking := false
					thinkingIndent := -1
					for _, al := range lines[start:i] {
						at := strings.TrimSpace(al)
						if at == "" || strings.HasPrefix(at, "#") {
							continue
						}
						ind := yamlIndent(al)
						if inThinking {
							if ind > thinkingIndent {
								if tk, tv, tok := yamlSplitKV(at); tok && tk == "effort" {
									if d != nil {
										if d.RoleEfforts == nil {
											d.RoleEfforts = map[string]string{}
										}
										if ev := yamlUnquote(tv); ev != "" {
											d.RoleEfforts["advisor"] = ev
										}
									}
									continue
								}
								continue
							}
							inThinking = false
						}
						if advIndent > 0 && ind == advIndent {
							if ak, av, aok := yamlSplitKV(at); aok {
								if ak == "model" {
									if d != nil {
										if d.RoleModels == nil {
											d.RoleModels = map[string]string{}
										}
										if mv := yamlUnquote(av); mv != "" {
											d.RoleModels["advisor"] = mv
										}
									}
									continue
								}
								if ak == "contextWindow" {
									if d != nil {
										if d.EnvVars == nil {
											d.EnvVars = map[string]string{}
										}
										if cv := yamlUnquote(av); cv != "" {
											d.EnvVars["minimax.defaultAdvisor.contextWindow"] = cv
										}
									}
									continue
								}
								if ak == "enabled" {
									continue
								}
								if ak == "thinking" {
									inThinking = true
									thinkingIndent = ind
									continue
								}
							}
						}
						advisorExtras = append(advisorExtras, al)
					}
					continue
				case "advisor":
					i++
					start := i
					for i < len(lines) {
						t := strings.TrimSpace(lines[i])
						if t != "" && !strings.HasPrefix(t, "#") && yamlIndent(lines[i]) == 0 {
							break
						}
						i++
					}
					polIndent := -1
					for _, al := range lines[start:i] {
						at := strings.TrimSpace(al)
						if at != "" && !strings.HasPrefix(at, "#") {
							if ind := yamlIndent(al); ind > 0 {
								polIndent = ind
								break
							}
						}
					}
					for _, al := range lines[start:i] {
						at := strings.TrimSpace(al)
						if at == "" || strings.HasPrefix(at, "#") {
							continue
						}
						if polIndent > 0 && yamlIndent(al) == polIndent {
							if ak, av, aok := yamlSplitKV(at); aok {
								switch ak {
								case "enabled", "mode", "reviewSchedule", "reviewEverySteps", "reviewIntervalMs", "timeoutMs":
									if d != nil {
										if d.EnvVars == nil {
											d.EnvVars = map[string]string{}
										}
										if val := yamlUnquote(av); val != "" {
											d.EnvVars["minimax.advisor."+ak] = val
										}
									}
									continue
								}
							}
						}
						advPolicyExtras = append(advPolicyExtras, al)
					}
					continue
				case "minimaxModelSource":
					if d != nil {
						if d.EnvVars == nil {
							d.EnvVars = map[string]string{}
						}
						d.EnvVars["minimaxModelSource"] = yamlUnquote(v)
					}
					// Keep line in remaining so renderMiniMaxYAML preserves it verbatim.
					remaining = append(remaining, line)
					i++
					continue
				case "custom_provider":
					i++
					start := i
					for i < len(lines) {
						t := strings.TrimSpace(lines[i])
						if t != "" && !strings.HasPrefix(t, "#") && yamlIndent(lines[i]) == 0 {
							break
						}
						i++
					}
					provs, ex := parseMiniMaxProvidersBlock(lines[start:i])
					providers = append(providers, provs...)
					for pk, pv := range ex {
						extras[pk] = pv
					}
					continue
				}
			}
		}
		remaining = append(remaining, line)
		i++
	}
	return providers, extras, advisorExtras, advPolicyExtras, remaining
}

func parseMiniMaxProvidersBlock(lines []string) ([]ProviderConfig, map[string]minimaxYAMLProviderExtras) {
	var out []ProviderConfig
	extras := map[string]minimaxYAMLProviderExtras{}

	provIndent := -1
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		ind := yamlIndent(l)
		if ind > 0 {
			provIndent = ind
			break
		}
	}
	if provIndent < 0 {
		return nil, extras
	}

	i := 0
	for i < len(lines) {
		line := lines[i]
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			i++
			continue
		}
		if yamlIndent(line) != provIndent {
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
		pc, ex := parseOneMiniMaxProvider(pid, lines[start:i], provIndent)
		out = append(out, pc)
		extras[pid] = ex
	}
	return out, extras
}

func parseOneMiniMaxProvider(id string, lines []string, provIndent int) (ProviderConfig, minimaxYAMLProviderExtras) {
	pc := ProviderConfig{
		ID:   id,
		Name: id,
		API:  "openai-completions",
	}
	ex := minimaxYAMLProviderExtras{models: map[string]minimaxYAMLModelExtras{}}

	fieldIndent := -1
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		ind := yamlIndent(l)
		if ind > provIndent {
			fieldIndent = ind
			break
		}
	}
	if fieldIndent < 0 {
		return pc, ex
	}

	i := 0
	for i < len(lines) {
		line := lines[i]
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			i++
			continue
		}
		ind := yamlIndent(line)
		if ind != fieldIndent {
			ex.lines = append(ex.lines, line)
			i++
			continue
		}
		k, v, ok := yamlSplitKV(t)
		if !ok {
			ex.lines = append(ex.lines, line)
			i++
			continue
		}
		switch k {
		case "name":
			pc.Name = yamlUnquote(v)
			i++
		case "baseURL", "baseUrl", "base_url":
			pc.BaseURL = yamlUnquote(v)
			i++
		case "apiKey", "api_key":
			pc.APIKey = yamlUnquote(v)
			i++
		case "apiFormat", "api_format", "api":
			if api := yamlUnquote(v); api != "" {
				pc.API = api
			}
			i++
		case "options":
			i++
			start := i
			for i < len(lines) {
				nt := strings.TrimSpace(lines[i])
				if nt != "" && !strings.HasPrefix(nt, "#") && yamlIndent(lines[i]) <= fieldIndent {
					break
				}
				i++
			}
			var optExtras []string
			for _, ol := range lines[start:i] {
				ot := strings.TrimSpace(ol)
				if ot == "" || strings.HasPrefix(ot, "#") {
					continue
				}
				ok2, ov, isKV := yamlSplitKV(ot)
				if !isKV {
					optExtras = append(optExtras, ol)
					continue
				}
				switch ok2 {
				case "baseURL", "baseUrl", "base_url":
					if pc.BaseURL == "" {
						pc.BaseURL = yamlUnquote(ov)
					}
				case "apiKey", "api_key":
					if pc.APIKey == "" {
						pc.APIKey = yamlUnquote(ov)
					}
				case "apiFormat", "api_format", "api":
					if ov != "" {
						pc.API = yamlUnquote(ov)
					}
				default:
					optExtras = append(optExtras, ol)
				}
			}
			if len(optExtras) > 0 {
				ex.optLines = append(ex.optLines, optExtras...)
			}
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
			models, mEx := parseMiniMaxModelsBlock(lines[start:i], fieldIndent)
			pc.Models = append(pc.Models, models...)
			for mk, mv := range mEx {
				ex.models[mk] = mv
			}
		default:
			ex.lines = append(ex.lines, line)
			i++
			for i < len(lines) {
				nt := strings.TrimSpace(lines[i])
				if nt != "" && !strings.HasPrefix(nt, "#") && yamlIndent(lines[i]) <= fieldIndent {
					break
				}
				ex.lines = append(ex.lines, lines[i])
				i++
			}
		}
	}
	return pc, ex
}

func parseMiniMaxModelsBlock(lines []string, modelsKeyIndent int) ([]ModelEntry, map[string]minimaxYAMLModelExtras) {
	var out []ModelEntry
	extras := map[string]minimaxYAMLModelExtras{}

	mIndent := -1
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		ind := yamlIndent(l)
		if ind > modelsKeyIndent {
			mIndent = ind
			break
		}
	}
	if mIndent < 0 {
		return nil, extras
	}

	i := 0
	for i < len(lines) {
		line := lines[i]
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			i++
			continue
		}
		if yamlIndent(line) != mIndent {
			i++
			continue
		}
		mid, mv, ok := yamlSplitKV(t)
		if !ok {
			i++
			continue
		}
		i++
		start := i
		for i < len(lines) {
			nt := strings.TrimSpace(lines[i])
			if nt != "" && !strings.HasPrefix(nt, "#") && yamlIndent(lines[i]) <= mIndent {
				break
			}
			i++
		}
		subLines := lines[start:i]
		me := ModelEntry{ID: mid, Name: mid}
		if mv != "" && mv != "{}" {
			// Preserve inline value if unusual
			extras[mid] = minimaxYAMLModelExtras{lines: nil}
		}
		var kept []string
		inLimit := false
		limitIndent := -1
		for _, sl := range subLines {
			st := strings.TrimSpace(sl)
			if st == "" || strings.HasPrefix(st, "#") {
				continue
			}
			sind := yamlIndent(sl)
			kept = append(kept, sl)
			if sk, sv, isKV := yamlSplitKV(st); isKV {
				if inLimit && sind <= limitIndent {
					inLimit = false
				}
				if inLimit {
					switch sk {
					case "context":
						if n, err := strconv.Atoi(yamlUnquote(sv)); err == nil && n > 0 {
							me.ContextWindow = n
						}
					case "output":
						if n, err := strconv.Atoi(yamlUnquote(sv)); err == nil && n > 0 {
							me.MaxTokens = n
						}
					}
					continue
				}
				switch sk {
				case "limit":
					inLimit = true
					limitIndent = sind
				case "name":
					me.Name = yamlUnquote(sv)
				case "support_image":
					if strings.EqualFold(yamlUnquote(sv), "true") {
						me.Images = true
					}
				case "contextLimit", "context_window":
					if n, err := strconv.Atoi(yamlUnquote(sv)); err == nil && n > 0 {
						me.ContextWindow = n
					}
				case "maxOutputTokens", "max_tokens":
					if n, err := strconv.Atoi(yamlUnquote(sv)); err == nil && n > 0 {
						me.MaxTokens = n
					}
				case "reasoning":
					if strings.EqualFold(yamlUnquote(sv), "true") {
						me.Reasoning = true
					}
				}
			}
		}
		if len(kept) > 0 {
			extras[mid] = minimaxYAMLModelExtras{lines: kept}
		}
		out = append(out, me)
	}
	return out, extras
}

func renderMiniMaxYAML(d *Doc) string {
	_, extras, advisorExtras, advPolicyExtras, remaining := extractMiniMaxYAML(nil, d.RawText)

	// Trim trailing blank lines from remaining so output stays neat.
	for len(remaining) > 0 && strings.TrimSpace(remaining[len(remaining)-1]) == "" {
		remaining = remaining[:len(remaining)-1]
	}

	var b strings.Builder
	if dm := strings.TrimSpace(d.DefaultModel); dm != "" {
		b.WriteString("defaultModel: ")
		b.WriteString(yamlQuote(dm))
		b.WriteByte('\n')
	}
	adv := strings.TrimSpace(d.RoleModels["advisor"])
	advEff := strings.TrimSpace(d.RoleEfforts["advisor"])
	hasEff := advEff != "" && !strings.EqualFold(advEff, "default")
	advCtx := strings.TrimSpace(d.EnvVars["minimax.defaultAdvisor.contextWindow"])
	if adv != "" || hasEff || advCtx != "" || len(advisorExtras) > 0 {
		b.WriteString("defaultAdvisor:\n")
		if adv != "" {
			b.WriteString("  enabled: true\n")
			b.WriteString("  model: ")
			b.WriteString(yamlQuote(adv))
			b.WriteByte('\n')
		} else {
			b.WriteString("  enabled: false\n")
		}
		if hasEff {
			b.WriteString("  thinking:\n    effort: ")
			b.WriteString(yamlQuote(advEff))
			b.WriteByte('\n')
		}
		if advCtx != "" {
			if n, err := strconv.Atoi(advCtx); err == nil && n > 0 {
				fmt.Fprintf(&b, "  contextWindow: %d\n", n)
			}
		}
		for _, al := range advisorExtras {
			b.WriteString(al)
			b.WriteByte('\n')
		}
	}
	var polLines []string
	for _, k := range []string{"enabled", "mode", "reviewSchedule", "reviewEverySteps", "reviewIntervalMs", "timeoutMs"} {
		v := strings.TrimSpace(d.EnvVars["minimax.advisor."+k])
		if v == "" {
			continue
		}
		switch k {
		case "enabled":
			polLines = append(polLines, "  enabled: "+v)
		case "reviewEverySteps", "reviewIntervalMs", "timeoutMs":
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				polLines = append(polLines, fmt.Sprintf("  %s: %d", k, n))
			}
		default:
			polLines = append(polLines, "  "+k+": "+yamlQuote(v))
		}
	}
	if len(polLines) > 0 || len(advPolicyExtras) > 0 {
		b.WriteString("advisor:\n")
		for _, pl := range polLines {
			b.WriteString(pl)
			b.WriteByte('\n')
		}
		for _, al := range advPolicyExtras {
			b.WriteString(al)
			b.WriteByte('\n')
		}
	}
	for _, l := range remaining {
		b.WriteString(l)
		b.WriteByte('\n')
	}
	if len(d.Providers) > 0 {
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString("custom_provider:\n")
		for _, pc := range d.Providers {
			id := strings.TrimSpace(pc.ID)
			if id == "" {
				continue
			}
			ex := extras[id]
			b.WriteString("  ")
			b.WriteString(yamlQuote(id))
			b.WriteString(":\n")
			if name := strings.TrimSpace(pc.Name); name != "" && name != id {
				b.WriteString("    name: ")
				b.WriteString(yamlQuote(name))
				b.WriteByte('\n')
			}
			hasKind := false
			hasEnabled := false
			for _, el := range ex.lines {
				et := strings.TrimSpace(el)
				if strings.HasPrefix(et, "kind:") {
					hasKind = true
				}
				if strings.HasPrefix(et, "enabled:") {
					hasEnabled = true
				}
			}
			if !hasKind {
				b.WriteString("    kind: custom\n")
			}
			if !hasEnabled {
				b.WriteString("    enabled: true\n")
			}
			if api := strings.TrimSpace(pc.API); api != "" {
				b.WriteString("    api: ")
				b.WriteString(yamlQuote(api))
				b.WriteByte('\n')
			}
			if strings.TrimSpace(pc.BaseURL) != "" || strings.TrimSpace(pc.APIKey) != "" || len(ex.optLines) > 0 {
				b.WriteString("    options:\n")
				if k := strings.TrimSpace(pc.APIKey); k != "" {
					b.WriteString("      apiKey: ")
					b.WriteString(yamlQuote(k))
					b.WriteByte('\n')
				}
				if u := strings.TrimSpace(pc.BaseURL); u != "" {
					b.WriteString("      baseURL: ")
					b.WriteString(yamlQuote(u))
					b.WriteByte('\n')
				}
				hasAuthMode := false
				for _, ol := range ex.optLines {
					if strings.HasPrefix(strings.TrimSpace(ol), "authMode:") {
						hasAuthMode = true
					}
					if strings.TrimSpace(ol) != "" {
						b.WriteString(ol)
						b.WriteByte('\n')
					}
				}
				if strings.TrimSpace(pc.APIKey) != "" && !hasAuthMode {
					b.WriteString("      authMode: api-key\n")
				}
			}
			for _, el := range ex.lines {
				if strings.TrimSpace(el) != "" {
					b.WriteString(el)
					b.WriteByte('\n')
				}
			}
			if len(pc.Models) > 0 {
				b.WriteString("    models:\n")
				for _, m := range pc.Models {
					mid := strings.TrimSpace(m.ID)
					if mid == "" {
						continue
					}
					mex := ex.models[mid]
					if len(mex.lines) > 0 {
						b.WriteString("      ")
						b.WriteString(yamlQuote(mid))
						b.WriteString(":\n")
						for _, ml := range mex.lines {
							b.WriteString(ml)
							b.WriteByte('\n')
						}
						hasReasoning, reasoningFalse, hasThinking, hasThinkingConfig := minimaxModelLinesInfo(mex.lines)
						if !reasoningFalse && !hasThinking && !hasThinkingConfig {
							if !hasReasoning {
								b.WriteString("        reasoning: true\n")
							}
							writeMiniMaxDefaultThinking(&b)
						}
					} else {
						b.WriteString("      ")
						b.WriteString(yamlQuote(mid))
						b.WriteString(":\n")
						if m.ContextWindow > 0 || m.MaxTokens > 0 {
							b.WriteString("        limit:\n")
							if m.ContextWindow > 0 {
								fmt.Fprintf(&b, "          context: %d\n", m.ContextWindow)
							}
							if m.MaxTokens > 0 {
								fmt.Fprintf(&b, "          output: %d\n", m.MaxTokens)
							}
						}
						if m.Images {
							b.WriteString("        capabilities:\n          support_image: true\n")
						}
						b.WriteString("        reasoning: true\n")
						writeMiniMaxDefaultThinking(&b)
					}
				}
			}
		}
	}
	return b.String()
}

func minimaxModelLinesInfo(lines []string) (hasReasoning, reasoningFalse, hasThinking, hasThinkingConfig bool) {
	minIndent := -1
	for _, sl := range lines {
		st := strings.TrimSpace(sl)
		if st == "" || strings.HasPrefix(st, "#") {
			continue
		}
		ind := yamlIndent(sl)
		if minIndent < 0 || ind < minIndent {
			minIndent = ind
		}
	}
	if minIndent < 0 {
		return false, false, false, false
	}
	for _, sl := range lines {
		st := strings.TrimSpace(sl)
		if st == "" || strings.HasPrefix(st, "#") || yamlIndent(sl) != minIndent {
			continue
		}
		k, v, ok := yamlSplitKV(st)
		if !ok {
			continue
		}
		switch k {
		case "reasoning":
			hasReasoning = true
			if strings.EqualFold(yamlUnquote(v), "false") {
				reasoningFalse = true
			}
		case "thinking":
			hasThinking = true
		case "thinking_config":
			hasThinkingConfig = true
		}
	}
	return hasReasoning, reasoningFalse, hasThinking, hasThinkingConfig
}

func writeMiniMaxDefaultThinking(b *strings.Builder) {
	b.WriteString("        thinking:\n")
	b.WriteString("          effortOptions:\n")
	b.WriteString("            - default\n")
	b.WriteString("            - low\n")
	b.WriteString("            - medium\n")
	b.WriteString("            - high\n")
	b.WriteString("            - xhigh\n")
	b.WriteString("            - max\n")
	b.WriteString("          defaultEffort: default\n")
}

// EnsureMiniMaxCustomThinkingEffort upgrades an existing MiniMax Code
// config.yaml so custom_provider models advertise thinking.effortOptions and
// reasoning: true (preserving explicit reasoning: false / thinking /
// thinking_config blocks). Safe and idempotent on repeated calls.
func EnsureMiniMaxCustomThinkingEffort(fsys vfs.FS) (bool, error) {
	if fsys == nil {
		fsys = vfs.Local
	}
	if !fsys.Local() {
		return false, nil
	}
	spec, ok := FindSpec("minimax")
	if !ok {
		return false, nil
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return false, err
	}
	doc, err := Load(fsys, "local", home, spec)
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(doc.RawText) == "" || len(doc.Providers) == 0 {
		return false, nil
	}
	out, _, _, err := RenderDoc(doc)
	if err != nil {
		return false, err
	}
	if out == doc.RawText {
		return false, nil
	}
	if err := Save(fsys, doc); err != nil {
		return false, err
	}
	return true, nil
}
