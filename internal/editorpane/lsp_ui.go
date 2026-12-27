package editorpane

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/lsp"
	"gotta/internal/theme"
)

func tr(en, zh string) string {
	if i18n.Current() == i18n.LangZH {
		return zh
	}
	return en
}

func formatMenuLabel() string {
	return i18n.T("gotta.editor.format")
}

// ---------------------------------------------------------------------------
// Rich Editor Context Menu
// ---------------------------------------------------------------------------

// buildLSPContextMenu appends LSP actions to the editor's context menu.
// Note: MyGo's editor already adds "Go to Definition" (F12) at the top of
// the menu whenever State.OnDefinition != nil.
func (p *Pane) buildLSPContextMenu(m *ui.Menu, f *File) {
	if m.Item(tr("Go to Type Definition", "转到类型定义")).Chosen() {
		p.GotoTypeDefinition()
	}
	if m.Item(tr("Go to Implementation", "转到实现")).Chosen() {
		p.GotoImplementation()
	}
	if m.Item(tr("Find References", "查找引用")).Shortcut(ui.Shift, ui.KeyF12).Chosen() {
		p.FindReferences()
	}
	m.Separator()
	if m.Item(tr("Rename Symbol", "重命名符号")).Shortcut(0, ui.KeyF2).Disabled(f.ReadOnly).Chosen() {
		p.StartRename()
	}
	if m.Item(tr("Code Actions", "代码操作")).Shortcut(ui.Cmd, ui.KeyPeriod).Disabled(f.ReadOnly).Chosen() {
		p.OpenCodeActions()
	}
	if m.Item(formatMenuLabel()).Disabled(f.ReadOnly).Chosen() {
		p.FormatDocument()
	}
	m.Separator()
	if m.Item(tr("Document Symbols", "文档符号")).Chosen() {
		p.OpenDocumentSymbols()
	}
	if m.Item(tr("Toggle Problems", "切换问题面板")).Chosen() {
		p.ToggleProblemsPanel()
	}
}

// ---------------------------------------------------------------------------
// Breadcrumb Bar (24px below file tabs)
// ---------------------------------------------------------------------------

func (p *Pane) breadcrumbBar(c *ui.Context, u *ui.Theme, f *File) {
	if f == nil || f.Kind != fileText || f.Buf == nil || f.St == nil || f.Loading || f.OpenErr != "" || f.DiffTitle != "" {
		ui.Box(c).Size(0, 0)
		return
	}

	segs := p.breadcrumbPathSegments(f)
	var symChain []lsp.DocumentSymbol
	if len(f.symbols) > 0 {
		pos := lsp.UTF8OffsetToPosition(f.Buf.String(), f.St.Cursor())
		symChain = enclosingSymbols(f.symbols, pos)
	}

	ui.Column(c).Key("editor-breadcrumb").FillWidth().Children(func() {
		ui.Row(c).FillWidth().Height(24).Padding(0, 10).Gap(4).Background(theme.ChromeBg(u)).AlignItems(ui.Center).Children(func() {
			// Path segments + enclosing LSP symbol chain inside horizontal row.
			ui.Row(c).Grow(1).MinWidth(0).Gap(3).AlignItems(ui.Center).Clip().Children(func() {
				for i, seg := range segs {
					if i > 0 {
						ui.Text(c, "›").TextColor(u.TextMuted.Alpha(0.65)).FontSize(fonts.Scale(fonts.SizeBadge)).Shrink(0)
					}
					col := u.TextMuted
					if i == len(segs)-1 && len(symChain) == 0 {
						col = u.Text
					}
					ui.Text(c, seg).TextColor(col).FontSize(fonts.Scale(fonts.SizeBadge)).SingleLine().Shrink(1).Ellipsis("…")
				}
				for i, sym := range symChain {
					sym := sym
					ui.Text(c, "›").TextColor(u.TextMuted.Alpha(0.65)).FontSize(fonts.Scale(fonts.SizeBadge)).Shrink(0)
					btn := ui.Row(c).Gap(3).Padding(1, 5).Radius(4).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
						Tooltip(tr("Open Document Symbols", "打开文档符号")).
						OnClick(func() { p.OpenDocumentSymbols() })
					if btn.Hovered() {
						btn = btn.Background(theme.PillHover(u))
					}
					btn.Children(func() {
						glyph, gCol := symbolKindBadge(u, sym.Kind)
						ui.Text(c, glyph).TextColor(gCol).Font(p.monoFamily()).FontSize(fonts.Scale(fonts.SizeBadge - 1)).Bold().Shrink(0)
						lblCol := u.TextMuted
						if i == len(symChain)-1 {
							lblCol = u.Text
						}
						ui.Text(c, sym.Name).TextColor(lblCol).FontSize(fonts.Scale(fonts.SizeBadge)).SingleLine().Shrink(0)
					})
				}
			})

			// Icon-first quick actions on right of breadcrumb bar.
			if p.fileHasLSPUI(f) {
				p.iconBtn(c, u, icons.Sparkles, tr("Code Actions", "代码操作"), false, func() {
					p.OpenCodeActions()
				})
				p.iconBtn(c, u, icons.Search, tr("Document Symbols", "文档符号"), p.symJumpOpen, func() {
					p.OpenDocumentSymbols()
				})
				p.iconBtn(c, u, icons.ListTree, tr("Toggle Outline", "切换大纲"), p.dockOpen && p.dockTab == dockOutline, func() {
					p.ToggleOutlinePanel()
				})
			} else {
				ui.Box(c).Size(0, 0)
				ui.Box(c).Size(0, 0)
				ui.Box(c).Size(0, 0)
			}
		})
		ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))
	})
}

func (p *Pane) breadcrumbPathSegments(f *File) []string {
	if f == nil || f.Path == "" {
		return nil
	}
	rel := f.Path
	if st, ok := p.activeServerStatus(); ok && st.RootPath != "" && f.fs().Local() {
		if r, err := filepath.Rel(st.RootPath, f.Path); err == nil && !strings.HasPrefix(r, "..") {
			rel = r
		}
	}
	norm := strings.ReplaceAll(rel, "\\", "/")
	parts := strings.Split(norm, "/")
	var clean []string
	for _, seg := range parts {
		if seg != "" && seg != "." {
			clean = append(clean, seg)
		}
	}
	if len(clean) > 3 {
		clean = append([]string{"…"}, clean[len(clean)-3:]...)
	}
	return clean
}

func (p *Pane) iconBtn(c *ui.Context, u *ui.Theme, svg *ui.SVG, tip string, active bool, fn func()) {
	btn := ui.Box(c).Size(20, 18).Radius(4).Center().Cursor(ui.CursorPointer).Shrink(0).
		Tooltip(tip).Label(tip).OnClick(fn)
	if active {
		btn = btn.Background(theme.PillActive(u))
	} else if btn.Hovered() {
		btn = btn.Background(theme.PillHover(u))
	}
	col := u.TextMuted
	if active || btn.Hovered() {
		col = u.Text
	}
	btn.Children(func() {
		if svg != nil {
			ui.Icon(c, svg).Size(12, 12).TextColor(col)
		}
	})
}

// ---------------------------------------------------------------------------
// Inline Rename Bar
// ---------------------------------------------------------------------------

func (p *Pane) inlineRenameBar(c *ui.Context, u *ui.Theme, f *File) {
	if !p.renameOpen || p.renameFile != f {
		ui.Box(c).Size(0, 0)
		return
	}
	ui.Column(c).Key("editor-rename-bar").FillWidth().Background(theme.ComposerBg(u)).Children(func() {
		ui.Row(c).FillWidth().Height(32).Padding(0, 10).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("Rename", "重命名")).TextColor(u.Accent).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(600).Shrink(0)
			inp := ui.TextInput(c, &p.renameText).Grow(1).MinWidth(140).MaxWidth(320).Height(22).
				Font(p.monoFamily()).FontSize(fonts.Scale(fonts.SizeCaption)).
				Placeholder(p.renameOrig).
				Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
				OnTextKey(func(k ui.TextKey) bool {
					switch k.Key {
					case ui.KeyEscape:
						p.cancelRename()
						return true
					case ui.KeyEnter:
						p.renameText = k.Text()
						p.commitRename()
						return true
					}
					return false
				})
			if p.renameWantFocus {
				inp.Focus()
				p.renameWantFocus = false
			}
			applyTip := tr("Apply rename (Enter)", "应用重命名 (Enter)")
			applyBtn := ui.Box(c).Size(22, 22).Radius(4).Center().Cursor(ui.CursorPointer).Shrink(0).
				Tooltip(applyTip).Label(applyTip).OnClick(func() { p.commitRename() })
			if applyBtn.Hovered() {
				applyBtn = applyBtn.Background(theme.PillActive(u))
			} else {
				applyBtn = applyBtn.Background(theme.PillHover(u))
			}
			applyBtn.Children(func() {
				ui.Icon(c, icons.Check).Size(12, 12).TextColor(u.Accent)
			})

			cancelTip := tr("Cancel (Esc)", "取消 (Esc)")
			cancelBtn := ui.Box(c).Size(22, 22).Radius(4).Center().Cursor(ui.CursorPointer).Shrink(0).
				Tooltip(cancelTip).Label(cancelTip).OnClick(func() { p.cancelRename() })
			if cancelBtn.Hovered() {
				cancelBtn = cancelBtn.Background(theme.PillHover(u))
			}
			cancelBtn.Children(func() {
				ui.Icon(c, icons.Close).Size(11, 11).TextColor(u.TextMuted)
			})

			if p.renameErr != "" {
				ui.Text(c, p.renameErr).TextColor(theme.StatusError(u)).FontSize(fonts.Scale(fonts.SizeBadge)).SingleLine().Ellipsis("…").Shrink(1)
			} else {
				ui.Text(c, "Enter · Esc").TextColor(u.TextMuted.Alpha(0.7)).FontSize(fonts.Scale(fonts.SizeBadge - 1)).Shrink(0)
			}
		})
		ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))
	})
}

// ---------------------------------------------------------------------------
// Signature Help Floating Strip
// ---------------------------------------------------------------------------

func (p *Pane) signatureHelpStrip(c *ui.Context, u *ui.Theme, f *File) {
	if p.sigHelp == nil || p.sigHelpFile != f || len(p.sigHelp.Signatures) == 0 {
		ui.Box(c).Size(0, 0)
		return
	}
	idx := p.sigHelp.ActiveSignature
	if idx < 0 || idx >= len(p.sigHelp.Signatures) {
		idx = 0
	}
	sig := p.sigHelp.Signatures[idx]
	activeParam := p.sigHelp.ActiveParameter
	if sig.ActiveParameter != nil {
		activeParam = *sig.ActiveParameter
	}

	ui.Column(c).Key("editor-sig-help").FillWidth().Background(theme.ComposerBg(u)).Children(func() {
		ui.Row(c).FillWidth().Padding(4, 10).Gap(8).AlignItems(ui.Center).Children(func() {
			if len(p.sigHelp.Signatures) > 1 {
				ui.Text(c, fmt.Sprintf("%d/%d", idx+1, len(p.sigHelp.Signatures))).
					TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeBadge)).Shrink(0)
			} else {
				ui.Box(c).Size(0, 0)
			}
			spans := buildSignatureSpans(u, sig, activeParam)
			ui.RichText(c, spans...).Font(p.monoFamily()).FontSize(fonts.Scale(fonts.SizeCaption)).
				TextColor(u.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			if activeParam >= 0 && activeParam < len(sig.Parameters) {
				if doc := strings.TrimSpace(sig.Parameters[activeParam].DocumentationText()); doc != "" {
					firstLine, _, _ := strings.Cut(doc, "\n")
					ui.Text(c, firstLine).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeBadge)).
						MaxWidth(260).SingleLine().Ellipsis("…").Shrink(1)
				} else {
					ui.Box(c).Size(0, 0)
				}
			} else {
				ui.Box(c).Size(0, 0)
			}
			cls := ui.Box(c).Size(18, 18).Radius(4).Center().Cursor(ui.CursorPointer).Shrink(0).
				Tooltip(tr("Dismiss signature help", "关闭签名提示")).
				OnClick(func() { p.dismissSignatureHelp() })
			if cls.Hovered() {
				cls = cls.Background(theme.PillHover(u))
			}
			cls.Children(func() {
				ui.Icon(c, icons.Close).Size(10, 10).TextColor(u.TextMuted)
			})
		})
		ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))
	})
}

func buildSignatureSpans(u *ui.Theme, sig lsp.SignatureInformation, activeParam int) []ui.Span {
	lbl := sig.Label
	if activeParam < 0 || activeParam >= len(sig.Parameters) || lbl == "" {
		return []ui.Span{{Text: lbl, Color: u.Text}}
	}
	start, end := resolveParamSpan(lbl, sig.Parameters[activeParam].Label)
	if start < 0 || end <= start || end > len(lbl) {
		return []ui.Span{{Text: lbl, Color: u.Text}}
	}
	var spans []ui.Span
	if start > 0 {
		spans = append(spans, ui.Span{Text: lbl[:start], Color: u.TextMuted})
	}
	spans = append(spans, ui.Span{Text: lbl[start:end], Color: u.Accent, Weight: 700})
	if end < len(lbl) {
		spans = append(spans, ui.Span{Text: lbl[end:], Color: u.TextMuted})
	}
	return spans
}

func resolveParamSpan(sigLabel string, paramLabel any) (int, int) {
	switch v := paramLabel.(type) {
	case string:
		if v == "" {
			return -1, -1
		}
		if i := strings.Index(sigLabel, v); i >= 0 {
			return i, i + len(v)
		}
	case []any:
		if len(v) == 2 {
			a, ok1 := toInt(v[0])
			b, ok2 := toInt(v[1])
			if ok1 && ok2 {
				sa := lsp.PositionToUTF8Offset(sigLabel, lsp.Position{Line: 0, Character: a})
				sb := lsp.PositionToUTF8Offset(sigLabel, lsp.Position{Line: 0, Character: b})
				return sa, sb
			}
		}
	case [2]int:
		sa := lsp.PositionToUTF8Offset(sigLabel, lsp.Position{Line: 0, Character: v[0]})
		sb := lsp.PositionToUTF8Offset(sigLabel, lsp.Position{Line: 0, Character: v[1]})
		return sa, sb
	case []int:
		if len(v) == 2 {
			sa := lsp.PositionToUTF8Offset(sigLabel, lsp.Position{Line: 0, Character: v[0]})
			sb := lsp.PositionToUTF8Offset(sigLabel, lsp.Position{Line: 0, Character: v[1]})
			return sa, sb
		}
	}
	return -1, -1
}

func toInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	}
	return 0, false
}

// ---------------------------------------------------------------------------
// Code Actions Quick-Fix Popover
// ---------------------------------------------------------------------------

func (p *Pane) codeActionsOverlay(c *ui.Context, u *ui.Theme) {
	if !p.codeActionsOpen {
		ui.Box(c).Size(0, 0)
		return
	}
	ui.Overlay(c, func() {
		// Backdrop dismisses popover on outside click.
		ui.Box(c).Key("code-actions-backdrop").Absolute().Top(0).Bottom(0).Left(0).Right(0).
			HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind == ui.InputPointerDown {
					p.closeCodeActions()
					return true
				}
				return false
			})
		card := ui.Column(c).Key("code-actions-popover").
			Absolute().Top(64).Right(20).Width(360).MaxHeight(260).
			Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).
			Radius(8).Shadow(0, 6, 20, 0, ui.RGBA(0, 0, 0, 0.28)).
			Padding(6).Gap(4).Focusable().
			HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind != ui.InputKeyDown {
					return false
				}
				switch ev.Key {
				case ui.KeyEscape:
					p.closeCodeActions()
					return true
				case ui.KeyUp:
					if len(p.codeActions) > 0 {
						p.codeActionsSel = (p.codeActionsSel - 1 + len(p.codeActions)) % len(p.codeActions)
						p.invalidate()
					}
					return true
				case ui.KeyDown:
					if len(p.codeActions) > 0 {
						p.codeActionsSel = (p.codeActionsSel + 1) % len(p.codeActions)
						p.invalidate()
					}
					return true
				case ui.KeyEnter:
					p.executeCodeAction(p.codeActionsSel)
					return true
				}
				return false
			})
		card.Children(func() {
			ui.Row(c).FillWidth().Padding(2, 6).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icons.Sparkles).Size(12, 12).TextColor(u.Accent).Shrink(0)
				ui.Text(c, tr("Code Actions", "代码操作")).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(600).TextColor(u.Text).Grow(1)
				cls := ui.Box(c).Size(18, 18).Radius(4).Center().Cursor(ui.CursorPointer).
					Tooltip(tr("Close (Esc)", "关闭 (Esc)")).OnClick(func() { p.closeCodeActions() })
				if cls.Hovered() {
					cls = cls.Background(theme.PillHover(u))
				}
				cls.Children(func() {
					ui.Icon(c, icons.Close).Size(10, 10).TextColor(u.TextMuted)
				})
			})
			ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))
			switch {
			case p.codeActionsLoading:
				ui.Text(c, tr("Loading code actions…", "正在加载代码操作…")).TextColor(u.TextMuted).
					FontSize(fonts.Scale(fonts.SizeCaption)).Padding(8, 6)
			case p.codeActionsErr != "":
				ui.Text(c, p.codeActionsErr).TextColor(theme.StatusError(u)).
					FontSize(fonts.Scale(fonts.SizeCaption)).Padding(8, 6).Wrap()
			case len(p.codeActions) == 0:
				ui.Text(c, tr("No code actions available", "当前位置无可用代码操作")).TextColor(u.TextMuted).
					FontSize(fonts.Scale(fonts.SizeCaption)).Padding(8, 6)
			default:
				ui.Scroll(c).MaxHeight(200).FillWidth().Children(func() {
					ui.Column(c).FillWidth().Gap(2).Children(func() {
						for i, act := range p.codeActions {
							i, act := i, act
							disabled := act.Disabled != nil
							row := ui.Row(c).FillWidth().Padding(5, 8).Gap(6).Radius(5).AlignItems(ui.Center)
							if !disabled {
								row = row.Cursor(ui.CursorPointer).OnClick(func() {
									p.executeCodeAction(i)
								})
							}
							if i == p.codeActionsSel && !disabled {
								row = row.Background(theme.PillActive(u))
							} else if row.Hovered() && !disabled {
								row = row.Background(theme.PillHover(u))
							}
							row.Children(func() {
								tag, tagCol := codeActionKindTag(u, act.Kind)
								ui.Text(c, tag).TextColor(tagCol).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
									FontWeight(600).Padding(1, 4).Radius(3).Background(tagCol.Alpha(0.14)).Shrink(0)
								title := act.Title
								if act.IsPreferred {
									title = "★ " + title
								}
								fg := u.Text
								if disabled {
									fg = u.TextMuted
								}
								ui.Text(c, title).TextColor(fg).FontSize(fonts.Scale(fonts.SizeCaption)).
									Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
							})
						}
					})
				})
			}
		})
	})
}

func codeActionKindTag(u *ui.Theme, kind string) (string, ui.Color) {
	switch {
	case strings.HasPrefix(kind, lsp.CodeActionQuickFix):
		return "fix", theme.StatusDone(u)
	case strings.HasPrefix(kind, lsp.CodeActionRefactor):
		return "refactor", u.Accent
	case strings.HasPrefix(kind, lsp.CodeActionSource):
		return "source", theme.StatusWorking(u)
	default:
		return "action", u.TextMuted
	}
}

// ---------------------------------------------------------------------------
// Document Symbols Quick-Jump Popover
// ---------------------------------------------------------------------------

type flatSymbol struct {
	Sym       lsp.DocumentSymbol
	Depth     int
	Container string
}

func flattenDocumentSymbols(syms []lsp.DocumentSymbol, depth int, container string) []flatSymbol {
	var out []flatSymbol
	for _, s := range syms {
		out = append(out, flatSymbol{Sym: s, Depth: depth, Container: container})
		nextContainer := s.Name
		if container != "" {
			nextContainer = container + "." + s.Name
		}
		if len(s.Children) > 0 {
			out = append(out, flattenDocumentSymbols(s.Children, depth+1, nextContainer)...)
		}
	}
	return out
}

func filterFlatSymbols(all []flatSymbol, query string) []flatSymbol {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return all
	}
	var out []flatSymbol
	for _, fs := range all {
		hay := strings.ToLower(fs.Sym.Name + " " + fs.Container + " " + fs.Sym.Detail)
		if strings.Contains(hay, q) {
			out = append(out, fs)
		}
	}
	return out
}

func (p *Pane) docSymbolsOverlay(c *ui.Context, u *ui.Theme, f *File) {
	if !p.symJumpOpen || f == nil || f.Buf == nil || f.St == nil {
		ui.Box(c).Size(0, 0)
		return
	}
	flat := filterFlatSymbols(flattenDocumentSymbols(f.symbols, 0, ""), p.symJumpQuery)
	if p.symJumpSel >= len(flat) {
		p.symJumpSel = max(0, len(flat)-1)
	}

	jumpToSym := func(fs flatSymbol) {
		pos := fs.Sym.SelectionRange.Start
		if pos == (lsp.Position{}) && fs.Sym.Range.Start != (lsp.Position{}) {
			pos = fs.Sym.Range.Start
		}
		off := lsp.PositionToUTF8Offset(f.Buf.String(), pos)
		f.St.GoTo(f.Buf.Pos(off))
		p.closeSymJump()
	}

	ui.Overlay(c, func() {
		ui.Box(c).Key("doc-symbols-backdrop").Absolute().Top(0).Bottom(0).Left(0).Right(0).
			HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind == ui.InputPointerDown {
					p.closeSymJump()
					return true
				}
				return false
			})
		ui.Column(c).Key("doc-symbols-popover").
			Absolute().Top(60).Left(24).Width(400).MaxHeight(300).
			Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).
			Radius(8).Shadow(0, 6, 20, 0, ui.RGBA(0, 0, 0, 0.28)).
			Padding(6).Gap(4).Children(func() {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icons.Search).Size(12, 12).TextColor(u.TextMuted).Shrink(0)
				inp := ui.TextInput(c, &p.symJumpQuery).Grow(1).MinWidth(140).Height(24).
					FontSize(fonts.Scale(fonts.SizeCaption)).
					Placeholder(tr("Go to symbol…", "跳转到符号…")).
					Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
					OnTextKey(func(k ui.TextKey) bool {
						switch k.Key {
						case ui.KeyEscape:
							p.closeSymJump()
							return true
						case ui.KeyUp:
							if len(flat) > 0 {
								p.symJumpSel = (p.symJumpSel - 1 + len(flat)) % len(flat)
								p.invalidate()
							}
							return true
						case ui.KeyDown:
							if len(flat) > 0 {
								p.symJumpSel = (p.symJumpSel + 1) % len(flat)
								p.invalidate()
							}
							return true
						case ui.KeyEnter:
							if p.symJumpSel >= 0 && p.symJumpSel < len(flat) {
								jumpToSym(flat[p.symJumpSel])
							}
							return true
						}
						return false
					})
				if p.symJumpWantFocus {
					inp.Focus()
					p.symJumpWantFocus = false
				}
				cls := ui.Box(c).Size(18, 18).Radius(4).Center().Cursor(ui.CursorPointer).Shrink(0).
					Tooltip(tr("Close (Esc)", "关闭 (Esc)")).OnClick(func() { p.closeSymJump() })
				if cls.Hovered() {
					cls = cls.Background(theme.PillHover(u))
				}
				cls.Children(func() {
					ui.Icon(c, icons.Close).Size(10, 10).TextColor(u.TextMuted)
				})
			})
			ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))
			if len(flat) == 0 {
				ui.Text(c, tr("No symbols found", "未找到符号")).TextColor(u.TextMuted).
					FontSize(fonts.Scale(fonts.SizeCaption)).Padding(8, 6)
				return
			}
			ui.Scroll(c).MaxHeight(240).FillWidth().Children(func() {
				ui.Column(c).FillWidth().Gap(2).Children(func() {
					for i, fs := range flat {
						i, fs := i, fs
						row := ui.Row(c).FillWidth().Padding(4, 8).Gap(6).Radius(5).AlignItems(ui.Center).
							Cursor(ui.CursorPointer).OnClick(func() { jumpToSym(fs) })
						if i == p.symJumpSel {
							row = row.Background(theme.PillActive(u))
						} else if row.Hovered() {
							row = row.Background(theme.PillHover(u))
						}
						row.Children(func() {
							glyph, gCol := symbolKindBadge(u, fs.Sym.Kind)
							ui.Text(c, glyph).TextColor(gCol).Font(p.monoFamily()).FontSize(fonts.Scale(fonts.SizeBadge)).Bold().Width(14).Shrink(0)
							ui.Text(c, fs.Sym.Name).TextColor(u.Text).FontSize(fonts.Scale(fonts.SizeCaption)).SingleLine().Shrink(1).Ellipsis("…")
							if fs.Container != "" {
								ui.Text(c, fs.Container).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeBadge - 1)).SingleLine().Shrink(1).Ellipsis("…")
							}
							ui.Spacer(c)
							ui.Text(c, fmt.Sprintf(":%d", fs.Sym.SelectionRange.Start.Line+1)).
								TextColor(u.TextMuted).Font(p.monoFamily()).FontSize(fonts.Scale(fonts.SizeBadge - 1)).Shrink(0)
						})
					}
				})
			})
		})
	})
}

// ---------------------------------------------------------------------------
// Footer Upgrades: Diagnostic Counters & LSP Status Pill
// ---------------------------------------------------------------------------

func (p *Pane) footerDiagCounters(c *ui.Context, u *ui.Theme, f *File) {
	errCnt, warnCnt := p.diagnosticCounts()
	if !p.fileHasLSPUI(f) && errCnt == 0 && warnCnt == 0 {
		ui.Box(c).Size(0, 0)
		return
	}
	pill := ui.Row(c).Key("footer-diag-counters").Gap(6).Padding(1, 6).Radius(4).AlignItems(ui.Center).
		Cursor(ui.CursorPointer).Shrink(0).
		Tooltip(tr("Toggle Problems panel", "切换问题面板")).
		OnClick(func() { p.ToggleProblemsPanel() })
	if p.dockOpen && p.dockTab == dockProblems {
		pill = pill.Background(theme.PillActive(u))
	} else if pill.Hovered() {
		pill = pill.Background(theme.PillHover(u))
	}
	errCol := u.TextMuted
	if errCnt > 0 {
		errCol = theme.StatusError(u)
	}
	warnCol := u.TextMuted
	if warnCnt > 0 {
		warnCol = theme.StatusBlocked(u)
	}
	pill.Children(func() {
		ui.Text(c, fmt.Sprintf("✕ %d", errCnt)).TextColor(errCol).FontSize(fonts.Scale(fonts.SizeCaption)).SingleLine()
		ui.Text(c, fmt.Sprintf("⚠ %d", warnCnt)).TextColor(warnCol).FontSize(fonts.Scale(fonts.SizeCaption)).SingleLine()
	})
}

func truncateSingleLine(s string, maxRunes int) string {
	s = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", " "), "\n", " "))
	if maxRunes <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes-1]) + "…"
}

func (p *Pane) footerLSPStatusPill(c *ui.Context, u *ui.Theme, f *File) {
	st, ok := p.activeServerStatus()
	if !ok {
		ui.Box(c).Size(0, 0)
		return
	}
	prog := p.serverInstallProgress(st.ServerID)
	installing := !p.demoActive && prog.State == lsp.InstallRunning
	installErr := !p.demoActive && prog.State == lsp.InstallError &&
		st.State != lsp.StateReady && st.State != lsp.StateStarting && st.State != lsp.StateIndexing

	var canInstall bool
	var installMethod string
	if !p.demoActive && p.lspMgr != nil && (st.State == lsp.StateMissing || installErr) {
		if capInfo, capKnown := p.serverInstallCapability(st.ServerID); capKnown {
			canInstall = capInfo.canInstall
			installMethod = capInfo.method
		}
	}

	label := lspPillLabel(st)
	dotCol, pillTint, stateText := lspStateVisual(u, st)
	if installing {
		dotCol = theme.StatusWorking(u)
		pillTint = theme.StatusWorking(u).Alpha(0.14)
		if prog.Percent >= 0 {
			stateText = i18n.T("gotta.lsp.installing_pct", prog.Percent)
		} else {
			stateText = i18n.T("gotta.lsp.installing")
		}
	} else if installErr {
		dotCol = theme.StatusError(u)
		pillTint = theme.StatusError(u).Alpha(0.14)
		stateText = i18n.T("gotta.lsp.install_failed")
	}

	tip := fmt.Sprintf("LSP: %s (%s)", label, stateText)
	switch {
	case installing:
		if prog.Step != "" {
			tip += " — " + prog.Step
		}
		if prog.LogLine != "" && prog.LogLine != prog.Step {
			tip += "\n" + truncateSingleLine(prog.LogLine, 96)
		}
	case installErr && prog.Err != "":
		tip += " — " + prog.Err
	case st.State == lsp.StateMissing && canInstall && installMethod != "":
		tip += " — " + i18n.T("gotta.lsp.install_with", installMethod)
	case st.Message != "":
		tip += " — " + st.Message
	case st.Error != "":
		tip += " — " + st.Error
	}

	pill := ui.Row(c).Key("footer-lsp-pill").Gap(5).Padding(1, 7).Radius(4).AlignItems(ui.Center).
		Cursor(ui.CursorPointer).Shrink(0).Tooltip(tip)
	if pillTint.A > 0 {
		pill = pill.Background(pillTint)
	} else if pill.Hovered() {
		pill = pill.Background(theme.PillHover(u))
	}

	pill.PopoverMenuButton(func(m *ui.Menu) {
		if installing {
			m.Item(fmt.Sprintf("%s · %s", label, stateText)).Disabled(true)
			if prog.Step != "" {
				m.Item(truncateSingleLine(prog.Step, 68)).Disabled(true)
			}
			if prog.LogLine != "" && prog.LogLine != prog.Step {
				m.Item(truncateSingleLine(prog.LogLine, 68)).Disabled(true)
			}
			m.Separator()
			if m.Item(i18n.T("gotta.lsp.install_cancel")).Chosen() {
				p.CancelInstallLSP()
			}
			m.Separator()
			if m.Item(tr("Open lsp.toml", "打开 lsp.toml")).Chosen() {
				p.openLSPConfig()
			}
			return
		}

		if (st.State == lsp.StateMissing || installErr) && canInstall {
			installLbl := i18n.T("gotta.lsp.install_and_start", label)
			if installMethod != "" {
				installLbl = i18n.T("gotta.lsp.install_and_start_via", label, installMethod)
			}
			if m.Item(installLbl).Chosen() {
				p.InstallLSP()
			}
			m.Separator()
		}

		hdr := fmt.Sprintf("%s · %s", label, stateText)
		if st.Message != "" {
			hdr += " — " + st.Message
		}
		m.Item(hdr).Disabled(true)
		if st.RootPath != "" {
			m.Item(tr("Root: ", "根目录: ") + st.RootPath).Disabled(true)
		}
		if installErr && prog.Err != "" {
			m.Item(truncateSingleLine(prog.Err, 72)).Disabled(true)
		} else if st.Error != "" {
			m.Item(st.Error).Disabled(true)
		}
		m.Separator()
		restartLbl := tr("Restart LSP", "重启语言服务")
		if st.State == lsp.StateStopped {
			restartLbl = tr("Start LSP", "启动语言服务")
		}
		if m.Item(restartLbl).Disabled(p.lspMgr == nil).Chosen() {
			p.RestartLSP()
		}
		if m.Item(tr("Inlay Hints", "内联提示")).Checked(p.lspInlayHints).Chosen() {
			p.ToggleInlayHints()
		}
		if m.Item(tr("Open lsp.toml", "打开 lsp.toml")).Chosen() {
			p.openLSPConfig()
		}
		if st.InstallHint != "" {
			m.Separator()
			copyLbl := tr("Copy Install Command", "复制安装命令")
			if m.Item(copyLbl).Subtitle(st.InstallHint).Chosen() {
				p.copyText(st.InstallHint)
			}
		}
	}, ui.PopoverMenuButtonOptions{
		At:   ui.AnchorTopStart,
		Self: ui.AnchorBottomStart,
	}).Children(func() {
		// Slot 0: spinner while installing, status dot otherwise.
		if installing {
			ui.Spinner(c).Size(10, 10).TextColor(dotCol).Shrink(0)
		} else {
			ui.Box(c).Size(6, 6).Radius(3).Background(dotCol).Shrink(0)
		}

		// Slot 1: server label or compact install progress text.
		pillText := label
		if installing {
			if prog.Percent >= 0 {
				pillText = fmt.Sprintf("%s %d%%", label, prog.Percent)
			} else {
				pillText = i18n.T("gotta.lsp.installing_name", label)
			}
		}
		ui.Text(c, pillText).TextColor(u.Text).FontSize(fonts.Scale(fonts.SizeCaption)).SingleLine()

		// Slot 2: trailing indicator (stable positional placeholder when idle/ready).
		switch {
		case installing:
			ui.Box(c).Size(0, 0)
		case installErr:
			ui.Text(c, "!").TextColor(dotCol).FontSize(fonts.Scale(fonts.SizeBadge - 1)).Bold().SingleLine()
		case st.State == lsp.StateIndexing && st.Percent != nil:
			ui.Text(c, fmt.Sprintf("%d%%", *st.Percent)).TextColor(dotCol).FontSize(fonts.Scale(fonts.SizeBadge - 1)).SingleLine()
		case st.State == lsp.StateStarting || st.State == lsp.StateIndexing:
			ui.Text(c, "…").TextColor(dotCol).FontSize(fonts.Scale(fonts.SizeBadge - 1)).SingleLine()
		case st.State == lsp.StateMissing && canInstall:
			ui.Icon(c, icons.JumpDown).Size(10, 10).TextColor(dotCol).Shrink(0)
		case st.State == lsp.StateMissing:
			ui.Text(c, "!").TextColor(dotCol).FontSize(fonts.Scale(fonts.SizeBadge - 1)).Bold().SingleLine()
		default:
			ui.Box(c).Size(0, 0)
		}
	})
}

func lspPillLabel(st lsp.ServerStatus) string {
	if st.ServerName != "" {
		return st.ServerName
	}
	if st.ServerID != "" {
		return st.ServerID
	}
	return "LSP"
}

func lspStateVisual(u *ui.Theme, st lsp.ServerStatus) (dot ui.Color, bg ui.Color, text string) {
	switch st.State {
	case lsp.StateReady:
		return theme.StatusDone(u), ui.Transparent, tr("Ready", "就绪")
	case lsp.StateStarting:
		return theme.StatusWorking(u), theme.StatusWorking(u).Alpha(0.12), tr("Starting", "启动中")
	case lsp.StateIndexing:
		return theme.StatusWorking(u), theme.StatusWorking(u).Alpha(0.12), tr("Indexing", "索引中")
	case lsp.StateMissing:
		return theme.StatusBlocked(u), theme.StatusBlocked(u).Alpha(0.14), tr("Not installed", "未安装")
	case lsp.StateError:
		return theme.StatusError(u), theme.StatusError(u).Alpha(0.14), tr("Error", "错误")
	default:
		return theme.StatusIdle(u), ui.Transparent, tr("Stopped", "已停止")
	}
}

func symbolKindBadge(u *ui.Theme, k lsp.SymbolKind) (string, ui.Color) {
	switch k {
	case lsp.SymbolFunction, lsp.SymbolConstructor:
		return "ƒ", u.Accent
	case lsp.SymbolMethod:
		return "m", u.Accent
	case lsp.SymbolClass, lsp.SymbolStruct:
		return "T", theme.BadgeTeal(u)
	case lsp.SymbolInterface:
		return "I", theme.BadgeTeal(u)
	case lsp.SymbolEnum:
		return "E", theme.StatusBlocked(u)
	case lsp.SymbolField, lsp.SymbolProperty:
		return "p", theme.StatusWorking(u)
	case lsp.SymbolVariable:
		return "v", theme.StatusWorking(u)
	case lsp.SymbolConstant, lsp.SymbolEnumMember:
		return "c", theme.StatusDone(u)
	case lsp.SymbolModule, lsp.SymbolNamespace, lsp.SymbolPackage:
		return "N", u.TextMuted
	default:
		return "•", u.TextMuted
	}
}

// Keep unused-import guard clean if editor package is referenced via types.
var _ = editor.CompletionText
