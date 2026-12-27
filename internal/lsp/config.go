package lsp

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gotta/internal/config"
)

// ConfigFileName is the optional user LSP configuration file stored under
// Gotta's config directory (%APPDATA%\gotta\lsp.toml on Windows).
const ConfigFileName = "lsp.toml"

// UserConfig represents parsed user LSP overrides and custom server definitions.
type UserConfig struct {
	Servers map[string]UserServerConfig
}

// UserServerConfig configures a new language server or overrides a built-in one.
type UserServerConfig struct {
	Name        string
	Disabled    *bool
	Command     string
	Args        []string
	ArgsSet     bool
	LanguageIDs []string
	Extensions  []string
	RootMarkers []string
	InstallHint string
	InstallCmd  string
	Env         map[string]string
	InitOptions map[string]any
	Settings    map[string]any
}

// ConfigPath returns the path to Gotta's user lsp.toml file.
func ConfigPath() (string, error) {
	dir, err := config.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, ConfigFileName), nil
}

// LoadUserConfig loads %APPDATA%\gotta\lsp.toml (or $GOTTA_CONFIG_DIR/lsp.toml).
// Returns (nil, nil) if the file does not exist.
func LoadUserConfig() (*UserConfig, error) {
	p, err := ConfigPath()
	if err != nil {
		return nil, err
	}
	return LoadUserConfigFile(p)
}

// LoadUserConfigFile loads an lsp.toml file from path. Returns (nil, nil) when
// the file does not exist.
func LoadUserConfigFile(path string) (*UserConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("lsp: read %s: %w", path, err)
	}
	return ParseUserConfigTOML(string(data))
}

// ParseUserConfigTOML parses an lsp.toml configuration document.
//
// Example format:
//
//	[servers.python]
//	disabled = true
//
//	[servers.typescript]
//	name = "TypeScript"
//	language_ids = ["typescript", "javascript"]
//	extensions = [".ts", ".tsx", ".js", ".jsx"]
//	root_markers = ["tsconfig.json", "package.json"]
//	command = "typescript-language-server"
//	args = ["--stdio"]
//	install_hint = "npm i -g typescript-language-server typescript"
//
//	[servers.typescript.env]
//	NODE_OPTIONS = "--max-old-space-size=4096"
//
//	[servers.typescript.settings.typescript.inlayHints]
//	includeInlayParameterNameHints = "all"
func ParseUserConfigTOML(text string) (*UserConfig, error) {
	root, err := parseTOMLDocument(text)
	if err != nil {
		return nil, err
	}
	cfg := &UserConfig{
		Servers: make(map[string]UserServerConfig),
	}
	rawServers, ok := root["servers"].(map[string]any)
	if !ok {
		return cfg, nil
	}

	for id, val := range rawServers {
		tbl, ok := val.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("lsp.toml: [servers.%s] must be a table", id)
		}
		sc, err := decodeUserServerConfig(id, tbl)
		if err != nil {
			return nil, err
		}
		cfg.Servers[id] = sc
	}
	return cfg, nil
}

func decodeUserServerConfig(id string, tbl map[string]any) (UserServerConfig, error) {
	var sc UserServerConfig
	for k, v := range tbl {
		switch k {
		case "name":
			s, ok := v.(string)
			if !ok {
				return sc, fmt.Errorf("lsp.toml: servers.%s.name must be a string", id)
			}
			sc.Name = s
		case "disabled":
			b, ok := v.(bool)
			if !ok {
				return sc, fmt.Errorf("lsp.toml: servers.%s.disabled must be a bool", id)
			}
			sc.Disabled = &b
		case "command":
			s, ok := v.(string)
			if !ok {
				return sc, fmt.Errorf("lsp.toml: servers.%s.command must be a string", id)
			}
			sc.Command = s
		case "args":
			arr, err := toStringSlice(v)
			if err != nil {
				return sc, fmt.Errorf("lsp.toml: servers.%s.args: %w", id, err)
			}
			sc.Args = arr
			sc.ArgsSet = true
		case "language_ids", "languages":
			arr, err := toStringSlice(v)
			if err != nil {
				return sc, fmt.Errorf("lsp.toml: servers.%s.%s: %w", id, k, err)
			}
			sc.LanguageIDs = arr
		case "extensions":
			arr, err := toStringSlice(v)
			if err != nil {
				return sc, fmt.Errorf("lsp.toml: servers.%s.extensions: %w", id, err)
			}
			sc.Extensions = arr
		case "root_markers":
			arr, err := toStringSlice(v)
			if err != nil {
				return sc, fmt.Errorf("lsp.toml: servers.%s.root_markers: %w", id, err)
			}
			sc.RootMarkers = arr
		case "install_hint":
			s, ok := v.(string)
			if !ok {
				return sc, fmt.Errorf("lsp.toml: servers.%s.install_hint must be a string", id)
			}
			sc.InstallHint = s
		case "install_cmd":
			s, ok := v.(string)
			if !ok {
				return sc, fmt.Errorf("lsp.toml: servers.%s.install_cmd must be a string", id)
			}
			sc.InstallCmd = s
		case "env":
			m, ok := v.(map[string]any)
			if !ok {
				return sc, fmt.Errorf("lsp.toml: servers.%s.env must be a table", id)
			}
			sc.Env = make(map[string]string, len(m))
			for ek, ev := range m {
				sc.Env[ek] = fmt.Sprint(ev)
			}
		case "init_options":
			m, ok := v.(map[string]any)
			if !ok {
				return sc, fmt.Errorf("lsp.toml: servers.%s.init_options must be a table", id)
			}
			sc.InitOptions = cloneMapAny(m)
		case "settings":
			m, ok := v.(map[string]any)
			if !ok {
				return sc, fmt.Errorf("lsp.toml: servers.%s.settings must be a table", id)
			}
			sc.Settings = cloneMapAny(m)
		}
	}
	return sc, nil
}

// ApplyToRegistry merges user server overrides and brand-new custom servers
// into reg.
func (c *UserConfig) ApplyToRegistry(reg *Registry) {
	if c == nil || reg == nil {
		return
	}
	for _, id := range sortedMapKeys(c.Servers) {
		uc := c.Servers[id]
		existing, found := reg.Get(id)
		if !found {
			spec := ServerSpec{
				ID:          id,
				Name:        uc.Name,
				LanguageIDs: append([]string(nil), uc.LanguageIDs...),
				Extensions:  append([]string(nil), uc.Extensions...),
				RootMarkers: append([]string(nil), uc.RootMarkers...),
				Env:         uc.Env,
				InitOptions: cloneMapAny(uc.InitOptions),
				Settings:    cloneMapAny(uc.Settings),
				InstallHint: uc.InstallHint,
			}
			if spec.Name == "" {
				spec.Name = id
			}
			if len(spec.LanguageIDs) == 0 {
				spec.LanguageIDs = []string{id}
			}
			if uc.Disabled != nil {
				spec.Disabled = *uc.Disabled
			}
			if uc.Command != "" {
				spec.Commands = []CommandCandidate{{
					Command: uc.Command,
					Args:    append([]string(nil), uc.Args...),
				}}
			}
			if cmdLine := strings.TrimSpace(uc.InstallCmd); cmdLine != "" {
				if strat, ok := customCommandInstallStrategy(id, cmdLine); ok {
					spec.Installers = []InstallStrategy{strat}
				}
				if spec.InstallHint == "" {
					spec.InstallHint = cmdLine
				}
			}
			reg.Register(spec)
			continue
		}

		// Overlay onto existing built-in server spec.
		if uc.Name != "" {
			existing.Name = uc.Name
		}
		if uc.Disabled != nil {
			existing.Disabled = *uc.Disabled
		}
		if uc.Command != "" {
			args := append([]string(nil), uc.Args...)
			if !uc.ArgsSet && len(existing.Commands) > 0 {
				args = append([]string(nil), existing.Commands[0].Args...)
			}
			existing.Commands = []CommandCandidate{{Command: uc.Command, Args: args}}
		} else if uc.ArgsSet && len(existing.Commands) > 0 {
			existing.Commands[0].Args = append([]string(nil), uc.Args...)
		}
		if len(uc.LanguageIDs) > 0 {
			existing.LanguageIDs = append([]string(nil), uc.LanguageIDs...)
		}
		if len(uc.Extensions) > 0 {
			existing.Extensions = append([]string(nil), uc.Extensions...)
		}
		if len(uc.RootMarkers) > 0 {
			existing.RootMarkers = append([]string(nil), uc.RootMarkers...)
		}
		if uc.InstallHint != "" {
			existing.InstallHint = uc.InstallHint
		}
		if cmdLine := strings.TrimSpace(uc.InstallCmd); cmdLine != "" {
			if strat, ok := customCommandInstallStrategy(id, cmdLine); ok {
				existing.Installers = append([]InstallStrategy{strat}, existing.Installers...)
			}
			if uc.InstallHint == "" {
				existing.InstallHint = cmdLine
			}
		}
		if len(uc.Env) > 0 {
			if existing.Env == nil {
				existing.Env = make(map[string]string, len(uc.Env))
			}
			for k, v := range uc.Env {
				existing.Env[k] = v
			}
		}
		if len(uc.InitOptions) > 0 {
			existing.InitOptions = deepMergeMap(existing.InitOptions, uc.InitOptions)
		}
		if len(uc.Settings) > 0 {
			existing.Settings = deepMergeMap(existing.Settings, uc.Settings)
		}
		reg.Register(existing)
	}
}

func toStringSlice(v any) ([]string, error) {
	arr, ok := v.([]any)
	if !ok {
		return nil, errors.New("expected string array")
	}
	out := make([]string, len(arr))
	for i, elem := range arr {
		s, ok := elem.(string)
		if !ok {
			return nil, fmt.Errorf("element %d must be a string", i)
		}
		out[i] = s
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// Self-contained TOML parser (zero third-party dependencies)
// ---------------------------------------------------------------------------

func parseTOMLDocument(text string) (map[string]any, error) {
	root := make(map[string]any)
	curTable := root

	// Normalize CRLF and strip UTF-8 BOM if present.
	text = strings.TrimPrefix(text, "\uFEFF")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	lines := strings.Split(text, "\n")

	for i := 0; i < len(lines); i++ {
		lineNo := i + 1
		line := strings.TrimSpace(stripTOMLComment(lines[i]))
		if line == "" {
			continue
		}

		// Table header: [a.b.c]
		if strings.HasPrefix(line, "[") && !strings.HasPrefix(line, "[[") {
			if !strings.HasSuffix(line, "]") {
				return nil, fmt.Errorf("lsp.toml:%d: unclosed table header", lineNo)
			}
			inner := strings.TrimSpace(line[1 : len(line)-1])
			keys, err := parseTOMLDottedKey(inner)
			if err != nil || len(keys) == 0 {
				return nil, fmt.Errorf("lsp.toml:%d: invalid table header [%s]", lineNo, inner)
			}
			tbl, err := ensureTablePath(root, keys)
			if err != nil {
				return nil, fmt.Errorf("lsp.toml:%d: %w", lineNo, err)
			}
			curTable = tbl
			continue
		}

		// Key = value (join continuation lines for multi-line arrays / inline tables).
		keyPart, valPart, ok := splitTOMLKeyValue(line)
		if !ok {
			return nil, fmt.Errorf("lsp.toml:%d: expected key = value", lineNo)
		}
		for needsTOMLContinuation(valPart) && i+1 < len(lines) {
			i++
			nextLine := strings.TrimSpace(stripTOMLComment(lines[i]))
			if nextLine != "" {
				valPart += " " + nextLine
			}
		}

		keys, err := parseTOMLDottedKey(strings.TrimSpace(keyPart))
		if err != nil || len(keys) == 0 {
			return nil, fmt.Errorf("lsp.toml:%d: invalid key %q", lineNo, keyPart)
		}
		val, err := parseTOMLValue(strings.TrimSpace(valPart))
		if err != nil {
			return nil, fmt.Errorf("lsp.toml:%d: %w", lineNo, err)
		}

		target := curTable
		if len(keys) > 1 {
			target, err = ensureTablePath(curTable, keys[:len(keys)-1])
			if err != nil {
				return nil, fmt.Errorf("lsp.toml:%d: %w", lineNo, err)
			}
		}
		target[keys[len(keys)-1]] = val
	}

	return root, nil
}

func stripTOMLComment(line string) string {
	inDouble := false
	inSingle := false
	escaped := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if inDouble {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		switch c {
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		case '#':
			return line[:i]
		}
	}
	return line
}

func splitTOMLKeyValue(line string) (string, string, bool) {
	inDouble := false
	inSingle := false
	escaped := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if inDouble {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		switch c {
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		case '=':
			return line[:i], line[i+1:], true
		}
	}
	return "", "", false
}

func needsTOMLContinuation(val string) bool {
	inDouble := false
	inSingle := false
	escaped := false
	brackets := 0
	braces := 0
	for i := 0; i < len(val); i++ {
		c := val[i]
		if inDouble {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		switch c {
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		case '[':
			brackets++
		case ']':
			brackets--
		case '{':
			braces++
		case '}':
			braces--
		}
	}
	return brackets > 0 || braces > 0
}

func parseTOMLDottedKey(s string) ([]string, error) {
	var keys []string
	i := 0
	for i < len(s) {
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= len(s) {
			break
		}
		var seg string
		if s[i] == '"' || s[i] == '\'' {
			quote := s[i]
			end, unquoted, err := scanTOMLQuoted(s, i, quote)
			if err != nil {
				return nil, err
			}
			seg = unquoted
			i = end
		} else {
			start := i
			for i < len(s) && s[i] != '.' && s[i] != ' ' && s[i] != '\t' {
				i++
			}
			seg = s[start:i]
		}
		if seg == "" {
			return nil, errors.New("empty key segment")
		}
		keys = append(keys, seg)
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i < len(s) {
			if s[i] != '.' {
				return nil, fmt.Errorf("unexpected character %q in key", s[i])
			}
			i++
		}
	}
	return keys, nil
}

func ensureTablePath(root map[string]any, keys []string) (map[string]any, error) {
	cur := root
	for _, k := range keys {
		next, exists := cur[k]
		if !exists {
			m := make(map[string]any)
			cur[k] = m
			cur = m
			continue
		}
		m, ok := next.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("key %q already defined as non-table", k)
		}
		cur = m
	}
	return cur, nil
}

func parseTOMLValue(s string) (any, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, errors.New("empty value")
	}
	switch s[0] {
	case '"':
		end, val, err := scanTOMLQuoted(s, 0, '"')
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(s[end:]) != "" {
			return nil, fmt.Errorf("trailing tokens after string: %q", s[end:])
		}
		return val, nil
	case '\'':
		end, val, err := scanTOMLQuoted(s, 0, '\'')
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(s[end:]) != "" {
			return nil, fmt.Errorf("trailing tokens after literal string: %q", s[end:])
		}
		return val, nil
	case '[':
		if !strings.HasSuffix(s, "]") {
			return nil, errors.New("unclosed array")
		}
		return parseTOMLArray(strings.TrimSpace(s[1 : len(s)-1]))
	case '{':
		if !strings.HasSuffix(s, "}") {
			return nil, errors.New("unclosed inline table")
		}
		return parseTOMLInlineTable(strings.TrimSpace(s[1 : len(s)-1]))
	}
	if s == "true" {
		return true, nil
	}
	if s == "false" {
		return false, nil
	}
	cleaned := strings.ReplaceAll(s, "_", "")
	if n, err := strconv.ParseInt(cleaned, 0, 64); err == nil {
		return n, nil
	}
	if f, err := strconv.ParseFloat(cleaned, 64); err == nil {
		return f, nil
	}
	return nil, fmt.Errorf("unsupported value %q", s)
}

func parseTOMLArray(inner string) ([]any, error) {
	if inner == "" {
		return []any{}, nil
	}
	parts, err := splitTOMLTopLevel(inner, ',')
	if err != nil {
		return nil, err
	}
	out := make([]any, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue // allow trailing comma
		}
		val, err := parseTOMLValue(p)
		if err != nil {
			return nil, err
		}
		out = append(out, val)
	}
	return out, nil
}

func parseTOMLInlineTable(inner string) (map[string]any, error) {
	out := make(map[string]any)
	if inner == "" {
		return out, nil
	}
	parts, err := splitTOMLTopLevel(inner, ',')
	if err != nil {
		return nil, err
	}
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		kStr, vStr, ok := splitTOMLKeyValue(p)
		if !ok {
			return nil, fmt.Errorf("invalid inline table entry %q", p)
		}
		keys, err := parseTOMLDottedKey(strings.TrimSpace(kStr))
		if err != nil || len(keys) == 0 {
			return nil, fmt.Errorf("invalid inline table key %q", kStr)
		}
		val, err := parseTOMLValue(strings.TrimSpace(vStr))
		if err != nil {
			return nil, err
		}
		target := out
		if len(keys) > 1 {
			target, err = ensureTablePath(out, keys[:len(keys)-1])
			if err != nil {
				return nil, err
			}
		}
		target[keys[len(keys)-1]] = val
	}
	return out, nil
}

func splitTOMLTopLevel(s string, sep byte) ([]string, error) {
	var parts []string
	start := 0
	inDouble := false
	inSingle := false
	escaped := false
	brackets := 0
	braces := 0

	for i := 0; i < len(s); i++ {
		c := s[i]
		if inDouble {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		switch c {
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		case '[':
			brackets++
		case ']':
			brackets--
		case '{':
			braces++
		case '}':
			braces--
		default:
			if c == sep && brackets == 0 && braces == 0 {
				parts = append(parts, s[start:i])
				start = i + 1
			}
		}
	}
	if inDouble || inSingle || brackets != 0 || braces != 0 {
		return nil, errors.New("unbalanced delimiters in TOML value")
	}
	parts = append(parts, s[start:])
	return parts, nil
}

func scanTOMLQuoted(s string, start int, quote byte) (int, string, error) {
	if quote == '\'' {
		// Literal string: no escapes.
		for i := start + 1; i < len(s); i++ {
			if s[i] == '\'' {
				return i + 1, s[start+1 : i], nil
			}
		}
		return 0, "", errors.New("unterminated literal string")
	}
	var b strings.Builder
	for i := start + 1; i < len(s); i++ {
		c := s[i]
		if c == '"' {
			return i + 1, b.String(), nil
		}
		if c != '\\' {
			b.WriteByte(c)
			continue
		}
		if i+1 >= len(s) {
			return 0, "", errors.New("unterminated escape sequence")
		}
		i++
		switch s[i] {
		case '"':
			b.WriteByte('"')
		case '\\':
			b.WriteByte('\\')
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 't':
			b.WriteByte('\t')
		case 'b':
			b.WriteByte('\b')
		case 'f':
			b.WriteByte('\f')
		case 'u':
			if i+4 >= len(s) {
				return 0, "", errors.New("short \\u escape")
			}
			code, err := strconv.ParseUint(s[i+1:i+5], 16, 32)
			if err != nil {
				return 0, "", err
			}
			b.WriteRune(rune(code))
			i += 4
		default:
			return 0, "", fmt.Errorf("unknown escape \\%c", s[i])
		}
	}
	return 0, "", errors.New("unterminated string")
}
