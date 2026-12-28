package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	pele "github.com/Broderick-Westrope/pele-go"
	_ "github.com/Broderick-Westrope/pele-go/all"
	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/theme"
)

var (
	peleCSSVarDeclRe = regexp.MustCompile(`--([a-zA-Z0-9_-]+)\s*:\s*([^;"]+)`)
	peleVarFuncRe    = regexp.MustCompile(`var\(--([a-zA-Z0-9_-]+)(?:\s*,\s*([^)]+))?\)`)

	diagramRawFallbackMu sync.Mutex
	diagramRawFallback   = map[string]bool{}
)

func diagramCacheKey(src string) string {
	sum := sha256.Sum256([]byte(src))
	return hex.EncodeToString(sum[:10])
}

func isDiagramRawShown(cache *mdImageCache, src string) bool {
	key := diagramCacheKey(src)
	if cache != nil {
		cache.mu.Lock()
		v := cache.diagramShowRaw[key]
		cache.mu.Unlock()
		return v
	}
	diagramRawFallbackMu.Lock()
	v := diagramRawFallback[key]
	diagramRawFallbackMu.Unlock()
	return v
}

func toggleDiagramRaw(cache *mdImageCache, src string, w *Workspace) {
	key := diagramCacheKey(src)
	if cache != nil {
		cache.mu.Lock()
		if cache.diagramShowRaw == nil {
			cache.diagramShowRaw = map[string]bool{}
		}
		cache.diagramShowRaw[key] = !cache.diagramShowRaw[key]
		cache.mu.Unlock()
	} else {
		diagramRawFallbackMu.Lock()
		diagramRawFallback[key] = !diagramRawFallback[key]
		diagramRawFallbackMu.Unlock()
	}
	if w != nil {
		w.changed()
	}
}

func resolveDiagramSVGTheme(svg string, u *ui.Theme) string {
	bg := "#182030"
	bgAlt := "#141a26"
	nodeBg := "#1e293b"
	nodeBorder := "#475569"
	fg := "#e2e8f0"
	sub := "#94a3b8"
	line := "#94a3b8"
	accent := "#38bdf8"
	if u != nil {
		bg = theme.HexOf(theme.DiagramBg(u))
		bgAlt = theme.HexOf(u.Background.Mix(theme.DiagramBg(u), 0.5))
		nodeBg = theme.HexOf(theme.DiagramNodeBg(u))
		nodeBorder = theme.HexOf(theme.DiagramNodeBorder(u))
		fg = theme.HexOf(theme.DiagramText(u))
		sub = theme.HexOf(theme.DiagramSubtext(u))
		line = theme.HexOf(theme.DiagramLine(u))
		accent = theme.HexOf(u.Accent)
	}

	vars := map[string]string{
		"pele-bg":          bg,
		"pele-fg":          fg,
		"pele-muted":       sub,
		"pele-line":        line,
		"pele-surface":     nodeBg,
		"pele-surface-alt": bgAlt,
		"pele-border":      nodeBorder,
		"pele-accent":      accent,
		"pele-radius":      "6px",
		"pele-font":        "sans-serif",
		"pele-font-mono":   "monospace",
		"_bg":              bg,
		"_fg":              fg,
		"_m":               sub,
		"_l":               line,
		"_s":               nodeBg,
		"_a":               bgAlt,
		"_b":               nodeBorder,
		"_c":               accent,
		"_r":               "6px",
		"_fm":              "monospace",
		"_hw":              "600",
		"_tw":              "600",
	}

	// Collect any internal --_* default declarations emitted on the root <svg>.
	for _, m := range peleCSSVarDeclRe.FindAllStringSubmatch(svg, -1) {
		k, v := m[1], strings.TrimSpace(m[2])
		if _, preset := vars[k]; !preset && v != "" && !strings.Contains(v, "var(") {
			vars[k] = v
		}
	}

	// Iteratively expand var(...) references (up to 3 passes for nested vars).
	out := svg
	for range 3 {
		prev := out
		out = peleVarFuncRe.ReplaceAllStringFunc(out, func(tok string) string {
			sm := peleVarFuncRe.FindStringSubmatch(tok)
			if len(sm) < 2 {
				return tok
			}
			if val, ok := vars[sm[1]]; ok {
				return val
			}
			if len(sm) >= 3 && strings.TrimSpace(sm[2]) != "" {
				return strings.TrimSpace(sm[2])
			}
			return tok
		})
		if out == prev {
			break
		}
	}
	out = strings.ReplaceAll(out, "currentColor", fg)
	return out
}

// renderMermaidSVG compiles Mermaid diagram source into a theme-resolved SVG
// using the pure-Go pele-go engine.
func renderMermaidSVG(src string, u *ui.Theme) (rawSVG []byte, width, height float32, diagramType string, err error) {
	trimmed := strings.TrimSpace(src)
	if trimmed == "" {
		return nil, 0, 0, "", fmt.Errorf("empty diagram")
	}
	if dt, ok := pele.DetectType(trimmed); ok {
		diagramType = string(dt)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	res, rerr := pele.Render(ctx, trimmed, pele.Options{
		FontSize:   pele.Ptr(13.5),
		Padding:    pele.Ptr(16.0),
		Responsive: pele.Ptr(false),
	})
	if rerr != nil {
		return nil, 0, 0, diagramType, rerr
	}
	resolved := resolveDiagramSVGTheme(res.SVG, u)
	return []byte(resolved), float32(res.Width), float32(res.Height), diagramType, nil
}

func (mc *mdImageCache) resolveDiagram(src string, u *ui.Theme) *cachedImageEntry {
	themeKey := "dark"
	if u != nil && !u.Dark {
		themeKey = "light"
	}
	key := "mmd:" + diagramCacheKey(src) + "|" + themeKey
	if mc != nil {
		mc.mu.Lock()
		if ent, ok := mc.entries[key]; ok {
			cp := *ent
			mc.mu.Unlock()
			return &cp
		}
		mc.mu.Unlock()
	}

	raw, w, h, dt, err := renderMermaidSVG(src, u)
	ent := &cachedImageEntry{isSVG: true, width: w, height: h, label: dt}
	if err != nil {
		ent.err = err.Error()
	} else {
		img, derr := ui.DecodeImage(raw)
		if derr != nil {
			ent.err = derr.Error()
		} else {
			ent.src = img
			ent.raw = raw
		}
	}
	if mc != nil {
		mc.mu.Lock()
		mc.entries[key] = ent
		mc.mu.Unlock()
	}
	cp := *ent
	return &cp
}

func renderDiagramCard(c *ui.Context, u *ui.Theme, cache *mdImageCache, cb mdCallbacks, lang, src string) {
	showRaw := isDiagramRawShown(cache, src)
	ent := (*cachedImageEntry)(nil)
	if !showRaw {
		ent = cache.resolveDiagram(src, u)
	}
	canRenderDiagram := ent != nil && ent.err == "" && ent.src != nil
	headerLang := strings.TrimSpace(lang)
	if headerLang == "" {
		headerLang = "mermaid"
	}
	if ent != nil && ent.label != "" {
		headerLang = ent.label
	} else if dt, ok := pele.DetectType(strings.TrimSpace(src)); ok && string(dt) != "" {
		headerLang = string(dt)
	}

	ui.Column(c).FillWidth().Radius(8).Background(theme.DiagramBg(u)).
		Border(1, theme.DiagramBorder(u)).Children(func() {
		// Header: diagram type label + View Source / Diagram toggle + Copy button
		ui.Row(c).FillWidth().Height(26).Padding(0, 10).Gap(4).
			Background(u.Text.Alpha(0.03)).AlignItems(ui.Center).Unselectable().Children(func() {
			ui.Text(c, headerLang).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
				TextColor(u.TextMuted).SingleLine()
			if !showRaw && ent != nil && ent.err != "" {
				ui.Text(c, "· "+i18n.T("gotta.diagram.raw_fallback")).
					FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).SingleLine()
			} else {
				ui.Box(c).Size(0, 0)
			}
			ui.Spacer(c)

			// View Source / View Diagram toggle
			togLbl := i18n.T("gotta.diagram.view_source")
			togIcon := icons.File
			togCol := u.TextMuted
			if showRaw {
				togLbl = i18n.T("gotta.diagram.view_diagram")
				togIcon = icons.Sparkles
				togCol = u.Accent
			}
			togBtn := ui.Row(c).Height(22).Padding(0, 6).Gap(4).Radius(theme.CurrentStyle().ControlRadius).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
				Tooltip(togLbl).Label(togLbl)
			if togBtn.Hovered() {
				togBtn = togBtn.Background(theme.PillHover(u))
				if !showRaw {
					togCol = u.Text
				}
			}
			togBtn.OnClick(func() {
				toggleDiagramRaw(cache, src, cb.w)
			}).Children(func() {
				ui.Icon(c, togIcon).Size(12, 12).TextColor(togCol)
				ui.Text(c, togLbl).FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(togCol).SingleLine()
			})

			// Copy source button
			recentlyCopied := isCodeBlockRecentlyCopied(cache, src)
			cpLbl := i18n.T("gotta.proto.copy")
			cpTip := cpLbl
			cpIcon := icons.Copy
			cpCol := u.TextMuted
			if recentlyCopied {
				cpTip = i18n.T("gotta.proto.copied")
				cpIcon = icons.Check
				cpCol = theme.StatusDone(u)
			}
			cpBtn := ui.Row(c).Size(22, 22).Radius(theme.CurrentStyle().ControlRadius).
				Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
				Tooltip(cpTip).Label(cpLbl)
			if cpBtn.Hovered() {
				cpBtn = cpBtn.Background(theme.PillHover(u))
				if !recentlyCopied {
					cpCol = u.Text
				}
			}
			cpBtn.OnClick(func() {
				if cb.copyText != nil {
					cb.copyText(src)
				}
				markCodeBlockCopied(cache, src, cb.w)
			}).Children(func() {
				ui.Icon(c, cpIcon).Size(12, 12).TextColor(cpCol)
			})
		})

		// Body: rendered SVG diagram (click to zoom) OR raw highlighted source
		if showRaw || !canRenderDiagram {
			codeBody := ui.Column(c).FillWidth().Padding(8, 12, 10, 12).
				Background(theme.InputBg(u)).Selectable().SelectionColor(u.Accent.Alpha(0.32))
			codeBody.ContextMenu(func(m *ui.Menu) {
				if m.Item(i18n.T("gotta.chat.copy_code")).Chosen() && cb.copyText != nil {
					cb.copyText(src)
				}
				if cb.quoteText != nil && m.Item(i18n.T("gotta.chat.quote")).Chosen() {
					cb.quoteText("```" + headerLang + "\n" + src + "\n```")
				}
				m.Separator()
				m.EditItems()
			}).Children(func() {
				renderHighlightedCode(c, u, src, headerLang)
			})
			return
		}

		ui.Box(c).FillWidth().Padding(12, 14).Children(func() {
			ui.ScrollHorizontal(c).FillWidth().Children(func() {
				dw := ent.width
				dh := ent.height
				if dw <= 0 {
					dw = 320
				}
				if dh <= 0 {
					dh = 180
				}
				const maxH float32 = 520
				if dh > maxH {
					scale := maxH / dh
					dw *= scale
					dh = maxH
				}
				imgBox := ui.Box(c).Width(dw).Height(dh).Cursor(ui.CursorPointer).Shrink(0)
				imgBox.OnClick(func() {
					if cb.openImage != nil {
						cb.openImage(agentproto.ImageBlock{
							Alt:      headerLang,
							MIMEType: "image/svg+xml",
						}, ent.src)
					}
				}).Children(func() {
					ui.Image(c, ent.src).Size(dw, dh).Radius(5)
				})
			})
		})
	})
}
