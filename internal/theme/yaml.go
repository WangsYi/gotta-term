package theme

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
)

// ParseYAML parses a Warp-compatible custom-theme YAML file. It handles the
// subset those files use: top-level scalars and two-level nested maps for
// terminal_colors, background_image and gradient fills.
func ParseYAML(data []byte) (*ThemeDef, error) {
	root := yamlMap(data)
	if root == nil {
		return nil, fmt.Errorf("theme: empty document")
	}
	w := &ThemeDef{DarkDetails: true}
	if v := mapStr(root, "name"); v != "" {
		w.Name = v
	}
	if v := mapStr(root, "foreground"); v != "" {
		if c, ok := hex(v); ok {
			w.Foreground = c
		}
	}
	if f, ok := fillOf(root["background"]); ok {
		w.Background = f
	}
	if f, ok := fillOf(root["accent"]); ok {
		w.Accent = f
	}
	switch strings.ToLower(mapStr(root, "details")) {
	case "lighter":
		w.DarkDetails = false
	case "darker":
		w.DarkDetails = true
	default:
		// Missing or custom details map: infer polarity from foreground
		// luminance.
		if w.Foreground != (ui.Color{}) {
			w.DarkDetails = luminance(w.Foreground) > 0.5
		}
	}
	if m, ok := root["terminal_colors"].(map[string]any); ok {
		w.Normal = ansiFromMap(m["normal"], w.Normal)
		w.Bright = ansiFromMap(m["bright"], w.Bright)
	}
	if m, ok := root["background_image"].(map[string]any); ok {
		w.ImageOpacity = 100
		if o, ok := m["opacity"].(string); ok {
			if n, err := strconv.Atoi(o); err == nil {
				w.ImageOpacity = n
			}
		}
		// Custom YAML images accept a file path under the themes dir;
		// missing files fall back cleanly to the background fill.
		if s, ok := m["path"].(string); ok && s != "" {
			w.Image = s
		} else if s, ok := m["source"].(string); ok && s != "" &&
			!strings.HasPrefix(s, "resource:") && !strings.HasPrefix(s, "asset:") {
			w.Image = s
		}
	}
	return w, nil
}

func luminance(c ui.Color) float32 {
	return (0.2126*float32(c.R) + 0.7152*float32(c.G) + 0.0722*float32(c.B)) / 255
}

func hex(s string) (ui.Color, bool) {
	s = strings.TrimSpace(strings.Trim(s, `"'`))
	if !strings.HasPrefix(s, "#") {
		return ui.Color{}, false
	}
	return ui.Hex(s), true
}

func ansiFromMap(v any, dst [8]ui.Color) [8]ui.Color {
	m, ok := v.(map[string]any)
	if !ok {
		return dst
	}
	names := []string{"black", "red", "green", "yellow", "blue", "magenta", "cyan", "white"}
	for i, n := range names {
		if s, ok := m[n].(string); ok {
			if c, ok := hex(s); ok {
				dst[i] = c
			}
		}
	}
	return dst
}

// fillOf resolves a YAML value to a Fill: a hex string = Solid, a map with
// vertical_gradient/horizontal_gradient = the gradient.
func fillOf(v any) (Fill, bool) {
	switch t := v.(type) {
	case string:
		if c, ok := hex(t); ok {
			return solid(c), true
		}
	case map[string]any:
		for key, hv := range map[string]bool{"vertical_gradient": false, "VerticalGradient": false, "horizontal_gradient": true, "HorizontalGradient": true} {
			if g, ok := t[key].(map[string]any); ok {
				a, aok := hex(mapStr(g, "top"))
				b, bok := hex(mapStr(g, "bottom"))
				if hv {
					a, aok = hex(mapStr(g, "left"))
					b, bok = hex(mapStr(g, "right"))
				}
				if aok && bok {
					return Fill{From: a, To: b, IsGradient: true, Horizontal: hv}, true
				}
			}
		}
	}
	return Fill{}, false
}

// yamlMap parses the subset of YAML Warp theme files use: `key: value`
// pairs, nested maps by two-space indentation, quoted strings.
func yamlMap(data []byte) map[string]any {
	root := map[string]any{}
	stack := []map[string]any{root}
	indent := []int{-1}
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimRight(raw, " \t\r")
		trim := strings.TrimSpace(line)
		if trim == "" || trim == "---" || strings.HasPrefix(trim, "#") {
			continue
		}
		n := len(line) - len(strings.TrimLeft(line, " "))
		key, val, ok := strings.Cut(trim, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		for len(indent) > 1 && n <= indent[len(indent)-1] {
			stack = stack[:len(stack)-1]
			indent = indent[:len(indent)-1]
		}
		cur := stack[len(stack)-1]
		if val == "" {
			m := map[string]any{}
			cur[key] = m
			stack = append(stack, m)
			indent = append(indent, n)
			continue
		}
		if strings.HasPrefix(val, "{") {
			cur[key] = yamlInlineMap(val)
			continue
		}
		cur[key] = unquote(val)
	}
	return root
}

// yamlInlineMap parses `{top: "#fff", bottom: "#000"}` style maps.
func yamlInlineMap(s string) map[string]any {
	m := map[string]any{}
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "{") {
		return m
	}
	s = strings.Trim(s, "{}")
	for _, kv := range strings.Split(s, ",") {
		k, v, ok := strings.Cut(kv, ":")
		if !ok {
			continue
		}
		m[strings.TrimSpace(k)] = unquote(strings.TrimSpace(v))
	}
	return m
}

func unquote(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && (s[0] == '"' || s[0] == '\'') && s[len(s)-1] == s[0] {
		return s[1 : len(s)-1]
	}
	return s
}

func mapStr(m map[string]any, k string) string {
	if m == nil {
		return ""
	}
	if s, ok := m[k].(string); ok {
		return s
	}
	return ""
}
