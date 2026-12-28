package agentcfg

import (
	"fmt"
	"strconv"
	"strings"
)

// --- Kimi Code CLI (`~/.kimi-code/config.toml`) ---

type kimiProviderExtras struct {
	origType  string
	lines     []string // unrecognized key=val lines inside [providers.<id>]
	subTables []string // raw sub-tables such as [providers."managed:kimi-code".oauth]
}

type kimiModelExtras struct {
	alias string
	lines []string // unrecognized lines inside [models."<alias>"]
}

func kimiUnquoteTOMLKey(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		if u, err := strconv.Unquote(s); err == nil {
			return u
		}
		return s[1 : len(s)-1]
	}
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return s[1 : len(s)-1]
	}
	return s
}

func kimiQuoteTOMLKey(id string) string {
	safe := len(id) > 0
	for i := 0; i < len(id); i++ {
		ch := id[i]
		if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' || ch == '-') {
			safe = false
			break
		}
	}
	if safe {
		return id
	}
	return strconv.Quote(id)
}

func kimiTypeToAPI(typ string) string {
	switch strings.ToLower(strings.TrimSpace(typ)) {
	case "anthropic":
		return "anthropic-messages"
	case "openai_responses":
		return "openai-responses"
	case "gemini":
		return "google-generative-ai"
	default:
		return "openai-completions"
	}
}

func apiToKimiType(api, origType string) string {
	api = strings.ToLower(strings.TrimSpace(api))
	origType = strings.TrimSpace(origType)
	switch api {
	case "anthropic-messages":
		return "anthropic"
	case "openai-responses":
		return "openai_responses"
	case "google-generative-ai":
		return "gemini"
	default:
		if origType == "kimi" || origType == "openai" || origType == "openai_legacy" {
			return origType
		}
		return "openai"
	}
}

// splitTOMLHeader extracts the root section ("providers" / "models"), the
// provider/model ID (handling quoted keys with colons/slashes), and any
// trailing subtable suffix (e.g. ".oauth").
func parseKimiSectionHeader(hdr string) (kind, id, sub string, ok bool) {
	for _, prefix := range []string{"providers.", "models."} {
		if !strings.HasPrefix(hdr, prefix) {
			continue
		}
		kind = strings.TrimSuffix(prefix, ".")
		rest := strings.TrimSpace(hdr[len(prefix):])
		if rest == "" {
			return "", "", "", false
		}
		if rest[0] == '"' {
			esc := false
			end := -1
			for i := 1; i < len(rest); i++ {
				if esc {
					esc = false
					continue
				}
				if rest[i] == '\\' {
					esc = true
					continue
				}
				if rest[i] == '"' {
					end = i
					break
				}
			}
			if end < 0 {
				return "", "", "", false
			}
			id = kimiUnquoteTOMLKey(rest[:end+1])
			sub = strings.TrimPrefix(strings.TrimSpace(rest[end+1:]), ".")
			return kind, id, sub, id != ""
		}
		if dot := strings.IndexByte(rest, '.'); dot >= 0 {
			id = strings.TrimSpace(rest[:dot])
			sub = strings.TrimSpace(rest[dot+1:])
			return kind, id, sub, id != ""
		}
		return kind, strings.TrimSpace(rest), "", true
	}
	return "", "", "", false
}

func parseKimiTOML(d *Doc, raw string) {
	if strings.TrimSpace(raw) == "" {
		return
	}
	provs, _, _, _, _ := extractKimiTOML(d, raw)
	d.Providers = provs
	if d.ActiveProvider == "" && d.DefaultModel != "" {
		if pid, _, ok := strings.Cut(d.DefaultModel, "/"); ok {
			d.ActiveProvider = pid
		}
	}
}

func extractKimiTOML(d *Doc, raw string) (
	provs []ProviderConfig,
	pExtras map[string]*kimiProviderExtras,
	mExtras map[string]kimiModelExtras, // key: providerID + "\x00" + modelID
	secExtras []string, // unrecognized lines inside [secondary_model]
	remaining []string,
) {
	norm := strings.ReplaceAll(stripUTF8BOM(raw), "\r\n", "\n")
	lines := strings.Split(norm, "\n")

	pExtras = map[string]*kimiProviderExtras{}
	mExtras = map[string]kimiModelExtras{}
	provByID := map[string]*ProviderConfig{}
	var provOrder []string
	ensureProv := func(id string) *ProviderConfig {
		if p, ok := provByID[id]; ok {
			return p
		}
		p := &ProviderConfig{ID: id, Name: id, API: "openai-completions"}
		provByID[id] = p
		provOrder = append(provOrder, id)
		pExtras[id] = &kimiProviderExtras{}
		return p
	}

	type rawModel struct {
		alias  string
		prov   string
		model  string
		name   string
		ctx    int
		maxOut int
		img    bool
		reason bool
		extras []string
	}
	var models []rawModel

	curKind := "" // "", "provider", "provider_sub", "model", "other"
	curID := ""
	var curModel *rawModel
	flushModel := func() {
		if curModel != nil {
			models = append(models, *curModel)
			curModel = nil
		}
	}

	for _, ln := range lines {
		trim := strings.TrimSpace(ln)
		if strings.HasPrefix(trim, "[") && strings.HasSuffix(trim, "]") && !strings.HasPrefix(trim, "[[") {
			flushModel()
			hdr := strings.TrimSpace(trim[1 : len(trim)-1])
			if hdr == "secondary_model" {
				curKind = "secondary_model"
				curID = ""
				continue
			}
			if kind, id, sub, ok := parseKimiSectionHeader(hdr); ok {
				if kind == "providers" {
					ensureProv(id)
					curID = id
					if sub != "" {
						curKind = "provider_sub"
						pExtras[id].subTables = append(pExtras[id].subTables, ln)
						if sub == "oauth" && d != nil {
							d.AuthConfigured = true
							d.AuthEntries = append(d.AuthEntries, AuthEntry{
								Provider: id,
								Type:     "oauth",
							})
						}
					} else {
						curKind = "provider"
					}
					continue
				}
				if kind == "models" {
					curKind = "model"
					curID = id
					curModel = &rawModel{alias: id, model: id}
					continue
				}
			}
			curKind = "other"
			curID = ""
			remaining = append(remaining, ln)
			continue
		}

		switch curKind {
		case "":
			if k, v, ok := strings.Cut(trim, "="); ok && !strings.HasPrefix(trim, "#") {
				if strings.TrimSpace(k) == "default_model" {
					if d != nil {
						d.DefaultModel = unquoteTOMLValue(strings.TrimSpace(v))
					}
					continue
				}
			}
			remaining = append(remaining, ln)

		case "provider":
			if trim == "" || strings.HasPrefix(trim, "#") {
				continue
			}
			p := ensureProv(curID)
			k, v, ok := strings.Cut(trim, "=")
			if !ok {
				pExtras[curID].lines = append(pExtras[curID].lines, ln)
				continue
			}
			key := strings.TrimSpace(k)
			val := unquoteTOMLValue(strings.TrimSpace(v))
			switch key {
			case "base_url":
				p.BaseURL = val
			case "api_key":
				p.APIKey = val
			case "api_key_env":
				p.EnvKey = val
			case "type":
				pExtras[curID].origType = val
				p.API = kimiTypeToAPI(val)
			default:
				pExtras[curID].lines = append(pExtras[curID].lines, ln)
			}

		case "provider_sub":
			pExtras[curID].subTables = append(pExtras[curID].subTables, ln)

		case "model":
			if trim == "" || strings.HasPrefix(trim, "#") {
				continue
			}
			k, v, ok := strings.Cut(trim, "=")
			if !ok {
				curModel.extras = append(curModel.extras, ln)
				continue
			}
			key := strings.TrimSpace(k)
			rawVal := strings.TrimSpace(v)
			val := unquoteTOMLValue(rawVal)
			switch key {
			case "provider":
				curModel.prov = val
			case "model":
				curModel.model = val
			case "display_name":
				curModel.name = val
			case "max_context_size":
				if n, err := strconv.Atoi(val); err == nil && n > 0 {
					curModel.ctx = n
				}
			case "max_output_size":
				if n, err := strconv.Atoi(val); err == nil && n > 0 {
					curModel.maxOut = n
				}
			case "capabilities":
				low := strings.ToLower(rawVal)
				if strings.Contains(low, "image") {
					curModel.img = true
				}
				if strings.Contains(low, "thinking") {
					curModel.reason = true
				}
				curModel.extras = append(curModel.extras, ln)
			default:
				curModel.extras = append(curModel.extras, ln)
			}

		case "secondary_model":
			if trim == "" || strings.HasPrefix(trim, "#") {
				if trim != "" {
					secExtras = append(secExtras, ln)
				}
				continue
			}
			if k, v, ok := strings.Cut(trim, "="); ok {
				key := strings.TrimSpace(k)
				val := unquoteTOMLValue(strings.TrimSpace(v))
				if key == "default_model" {
					if d != nil {
						if d.RoleModels == nil {
							d.RoleModels = map[string]string{}
						}
						if val != "" {
							d.RoleModels["secondary"] = val
						}
					}
					continue
				}
				if key == "default_effort" {
					if d != nil {
						if d.RoleEfforts == nil {
							d.RoleEfforts = map[string]string{}
						}
						if val != "" {
							d.RoleEfforts["secondary"] = val
						}
					}
					continue
				}
			}
			secExtras = append(secExtras, ln)

		default:
			remaining = append(remaining, ln)
		}
	}
	flushModel()

	for _, rm := range models {
		pid := strings.TrimSpace(rm.prov)
		if pid == "" {
			if p, _, ok := strings.Cut(rm.alias, "/"); ok {
				pid = p
			}
		}
		if pid == "" {
			continue
		}
		p := ensureProv(pid)
		name := rm.name
		if name == "" {
			name = rm.model
		}
		p.Models = append(p.Models, ModelEntry{
			ID:            rm.model,
			Name:          name,
			ContextWindow: rm.ctx,
			MaxTokens:     rm.maxOut,
			Reasoning:     rm.reason,
			Images:        rm.img,
		})
		mExtras[pid+"\x00"+rm.model] = kimiModelExtras{alias: rm.alias, lines: rm.extras}
	}

	provs = make([]ProviderConfig, 0, len(provOrder))
	for _, id := range provOrder {
		provs = append(provs, *provByID[id])
	}
	return provs, pExtras, mExtras, secExtras, remaining
}

func renderKimiTOML(d *Doc) string {
	_, pExtras, mExtras, secExtras, remaining := extractKimiTOML(nil, d.RawText)

	for len(remaining) > 0 && strings.TrimSpace(remaining[len(remaining)-1]) == "" {
		remaining = remaining[:len(remaining)-1]
	}

	var b strings.Builder
	if dm := strings.TrimSpace(d.DefaultModel); dm != "" {
		fmt.Fprintf(&b, "default_model = %s\n", strconv.Quote(dm))
	}
	secModel := strings.TrimSpace(d.RoleModels["secondary"])
	secEff := strings.TrimSpace(d.RoleEfforts["secondary"])
	hasSecEff := secEff != "" && !strings.EqualFold(secEff, "default")
	if secModel != "" || hasSecEff || len(secExtras) > 0 {
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString("[secondary_model]\n")
		if secModel != "" {
			fmt.Fprintf(&b, "default_model = %s\n", strconv.Quote(secModel))
		}
		if hasSecEff {
			fmt.Fprintf(&b, "default_effort = %s\n", strconv.Quote(secEff))
		}
		for _, l := range secExtras {
			if strings.TrimSpace(l) != "" {
				b.WriteString(l)
				b.WriteByte('\n')
			}
		}
	}
	for _, pc := range d.Providers {
		pid := strings.TrimSpace(pc.ID)
		if pid == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		ex := pExtras[pid]
		fmt.Fprintf(&b, "[providers.%s]\n", kimiQuoteTOMLKey(pid))
		if u := strings.TrimSpace(pc.BaseURL); u != "" {
			fmt.Fprintf(&b, "base_url = %s\n", strconv.Quote(u))
		}
		origType := ""
		if ex != nil {
			origType = ex.origType
		}
		fmt.Fprintf(&b, "type = %s\n", strconv.Quote(apiToKimiType(pc.API, origType)))
		fmt.Fprintf(&b, "api_key = %s\n", strconv.Quote(strings.TrimSpace(pc.APIKey)))
		if ek := strings.TrimSpace(pc.EnvKey); ek != "" {
			fmt.Fprintf(&b, "api_key_env = %s\n", strconv.Quote(ek))
		}
		if ex != nil {
			for _, l := range ex.lines {
				if strings.TrimSpace(l) != "" {
					b.WriteString(l)
					b.WriteByte('\n')
				}
			}
			if len(ex.subTables) > 0 {
				b.WriteByte('\n')
				for _, l := range ex.subTables {
					b.WriteString(l)
					b.WriteByte('\n')
				}
			}
		}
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
			mex := mExtras[pid+"\x00"+mid]
			alias := mex.alias
			if alias == "" {
				alias = pid + "/" + mid
				if strings.Contains(mid, "/") {
					alias = mid
				}
			}
			b.WriteByte('\n')
			fmt.Fprintf(&b, "[models.%s]\n", kimiQuoteTOMLKey(alias))
			fmt.Fprintf(&b, "provider = %s\n", strconv.Quote(pid))
			fmt.Fprintf(&b, "model = %s\n", strconv.Quote(mid))
			if m.ContextWindow > 0 {
				fmt.Fprintf(&b, "max_context_size = %d\n", m.ContextWindow)
			}
			if m.MaxTokens > 0 {
				fmt.Fprintf(&b, "max_output_size = %d\n", m.MaxTokens)
			}
			if name := strings.TrimSpace(m.Name); name != "" {
				fmt.Fprintf(&b, "display_name = %s\n", strconv.Quote(name))
			}
			hasCaps := false
			for _, l := range mex.lines {
				if strings.HasPrefix(strings.TrimSpace(l), "capabilities") {
					hasCaps = true
				}
				if strings.TrimSpace(l) != "" {
					b.WriteString(l)
					b.WriteByte('\n')
				}
			}
			if !hasCaps && (m.Reasoning || m.Images) {
				caps := []string{`"tool_use"`}
				if m.Reasoning {
					caps = append(caps, `"thinking"`)
				}
				if m.Images {
					caps = append(caps, `"image_in"`)
				}
				fmt.Fprintf(&b, "capabilities = [ %s ]\n", strings.Join(caps, ", "))
			}
		}
	}

	if len(remaining) > 0 {
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		for _, l := range remaining {
			b.WriteString(l)
			b.WriteByte('\n')
		}
	}
	return b.String()
}
