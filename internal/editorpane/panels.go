package editorpane

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/icons"
	"gotta/internal/lsp"
	"gotta/internal/theme"
)

const dockHeight float32 = 164

// bottomDock renders the collapsible bottom editor dock (Problems, References,
// Outline). Mounts a 0-size placeholder when collapsed to preserve stable
// positional element IDs.
func (p *Pane) bottomDock(c *ui.Context, u *ui.Theme, f *File) {
	if !p.dockOpen {
		ui.Box(c).Size(0, 0)
		return
	}
	problems := p.allProblems()
	errCnt, warnCnt := 0, 0
	for _, pr := range problems {
		switch pr.Diag.Severity {
		case 0, lsp.SeverityError:
			errCnt++
		case lsp.SeverityWarning:
			warnCnt++
		}
	}
	var outlineFlat []flatSymbol
	if f != nil {
		outlineFlat = flattenDocumentSymbols(f.symbols, 0, "")
	}

	ui.Column(c).Key("editor-bottom-dock").FillWidth().Height(dockHeight).Background(theme.DrawerBg(u)).Children(func() {
		ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))
		// Header bar with tabs + icon-first controls.
		ui.Row(c).FillWidth().Height(28).Padding(0, 8).Gap(4).Background(theme.ChromeBg(u)).AlignItems(ui.Center).Children(func() {
			p.dockTabBtn(c, u, dockProblems,
				tr("Problems", "问题"),
				fmt.Sprintf("%d/%d", errCnt, warnCnt),
				errCnt > 0,
			)
			p.dockTabBtn(c, u, dockReferences,
				tr("References", "引用"),
				fmt.Sprintf("%d", len(p.refs)),
				false,
			)
			p.dockTabBtn(c, u, dockOutline,
				tr("Outline", "大纲"),
				fmt.Sprintf("%d", len(outlineFlat)),
				false,
			)
			ui.Spacer(c)

			// Context-specific icon controls (fixed slot count for stable IDs).
			if p.dockTab == dockProblems {
				filterTip := tr("Errors only", "仅显示错误")
				if p.dockProblemFilter == 1 {
					filterTip = tr("Show all diagnostics", "显示全部诊断")
				}
				p.iconBtn(c, u, icons.Filter, filterTip, p.dockProblemFilter == 1, func() {
					if p.dockProblemFilter == 0 {
						p.dockProblemFilter = 1
					} else {
						p.dockProblemFilter = 0
					}
					p.invalidate()
				})
			} else if p.dockTab == dockReferences && p.refsSymbol != "" {
				ui.Text(c, p.refsSymbol).TextColor(u.TextMuted).Font(p.monoFamily()).
					FontSize(fonts.Scale(fonts.SizeBadge)).SingleLine().Ellipsis("…").MaxWidth(160)
			} else {
				ui.Box(c).Size(0, 0)
			}

			// Close dock icon button (uses SVG icon so tab close "×" stays unambiguous).
			p.iconBtn(c, u, icons.Close, tr("Close panel", "关闭面板"), false, func() {
				p.dockOpen = false
				p.invalidate()
			})
		})
		ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))

		// Active dock tab content.
		ui.Scroll(c).Key("editor-dock-scroll").Grow(1).FillWidth().Children(func() {
			switch p.dockTab {
			case dockProblems:
				p.dockProblemsBody(c, u, problems)
			case dockReferences:
				p.dockReferencesBody(c, u)
			case dockOutline:
				p.dockOutlineBody(c, u, f, outlineFlat)
			}
		})
	})
}

func (p *Pane) dockTabBtn(c *ui.Context, u *ui.Theme, tab dockTabKind, title, badge string, hasErr bool) {
	active := p.dockTab == tab
	btn := ui.Row(c).Height(22).Padding(0, 7).Gap(5).Radius(4).AlignItems(ui.Center).
		Cursor(ui.CursorPointer).Shrink(0).
		OnClick(func() {
			p.dockTab = tab
			if tab == dockOutline {
				if f := p.Active(); f != nil && p.lspActiveForFile(f) && !p.demoActive {
					p.refreshDocumentSymbols(f)
				}
			}
			p.invalidate()
		})
	if active {
		btn = btn.Background(theme.PillActive(u))
	} else if btn.Hovered() {
		btn = btn.Background(theme.PillHover(u))
	}
	lblCol := u.TextMuted
	if active {
		lblCol = u.Text
	}
	badgeCol := u.TextMuted
	if hasErr {
		badgeCol = theme.StatusError(u)
	}
	btn.Children(func() {
		ui.Text(c, title).TextColor(lblCol).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(boolWeight(active)).SingleLine()
		if badge != "" && badge != "0" && badge != "0/0" {
			ui.Text(c, badge).TextColor(badgeCol).FontSize(fonts.Scale(fonts.SizeBadge - 1)).SingleLine()
		} else {
			ui.Box(c).Size(0, 0)
		}
	})
}

func boolWeight(active bool) int {
	if active {
		return 600
	}
	return 400
}

func (p *Pane) dockProblemsBody(c *ui.Context, u *ui.Theme, items []problemItem) {
	var filtered []problemItem
	for _, it := range items {
		if p.dockProblemFilter == 1 && it.Diag.Severity != 0 && it.Diag.Severity != lsp.SeverityError {
			continue
		}
		filtered = append(filtered, it)
	}
	if len(filtered) == 0 {
		ui.Box(c).FillWidth().Padding(14, 12).Children(func() {
			ui.Text(c, tr("No problems detected", "未发现问题")).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption))
		})
		return
	}
	ui.Column(c).FillWidth().Padding(4, 6).Gap(1).Children(func() {
		for _, it := range filtered {
			it := it
			row := ui.Row(c).FillWidth().Padding(3, 6).Gap(6).Radius(4).AlignItems(ui.Center).
				Cursor(ui.CursorPointer).
				OnClick(func() {
					p.jumpToFilePos(it.Path, it.Line, it.Col)
				})
			if row.Hovered() {
				row = row.Background(theme.PillHover(u))
			}
			glyph, gCol := diagSeverityBadge(u, it.Diag.Severity)
			diagCopy := formatDiagnosticCopy(it)
			row.Children(func() {
				ui.Text(c, glyph).TextColor(gCol).FontSize(fonts.Scale(fonts.SizeCaption)).Width(14).Shrink(0)
				ui.Text(c, it.Diag.Message).TextColor(u.Text).FontSize(fonts.Scale(fonts.SizeCaption)).
					Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				srcTag := it.Diag.Source
				if code := it.Diag.CodeString(); code != "" {
					if srcTag != "" {
						srcTag += " " + code
					} else {
						srcTag = code
					}
				}
				if srcTag != "" {
					ui.Text(c, srcTag).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeBadge - 1)).SingleLine().Shrink(0)
				} else {
					ui.Box(c).Size(0, 0)
				}
				locTxt := fmt.Sprintf("%s:%d:%d", filepath.Base(it.Path), it.Line, it.Col)
				ui.Text(c, locTxt).TextColor(u.TextMuted).Font(p.monoFamily()).FontSize(fonts.Scale(fonts.SizeBadge - 1)).SingleLine().Shrink(0)

				cpBtn := ui.Box(c).Size(18, 18).Radius(3).Center().Cursor(ui.CursorPointer).Shrink(0).
					Tooltip(tr("Copy diagnostic", "复制诊断信息")).
					OnClick(func() { p.copyText(diagCopy) })
				if cpBtn.Hovered() {
					cpBtn = cpBtn.Background(theme.PillHover(u))
				}
				cpBtn.Children(func() {
					ui.Icon(c, icons.Copy).Size(10, 10).TextColor(u.TextMuted)
				})
			})
		}
	})
}

func diagSeverityBadge(u *ui.Theme, sev lsp.DiagnosticSeverity) (string, ui.Color) {
	switch sev {
	case lsp.SeverityWarning:
		return "⚠", theme.StatusBlocked(u)
	case lsp.SeverityInformation:
		return "ℹ", theme.StatusWorking(u)
	case lsp.SeverityHint:
		return "•", u.TextMuted
	default:
		return "✕", theme.StatusError(u)
	}
}

func formatDiagnosticCopy(it problemItem) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s:%d:%d: %s", it.Path, it.Line, it.Col, it.Diag.Message)
	if it.Diag.Source != "" {
		fmt.Fprintf(&b, " (%s", it.Diag.Source)
		if code := it.Diag.CodeString(); code != "" {
			fmt.Fprintf(&b, " %s", code)
		}
		b.WriteByte(')')
	}
	return b.String()
}

func (p *Pane) dockReferencesBody(c *ui.Context, u *ui.Theme) {
	if len(p.refs) == 0 {
		ui.Box(c).FillWidth().Padding(14, 12).Children(func() {
			ui.Text(c, tr("No references found", "未找到引用")).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption))
		})
		return
	}
	// Group references by file preserving encounter order.
	type refGroup struct {
		path  string
		items []refItem
	}
	var groups []refGroup
	idxByPath := make(map[string]int)
	for _, item := range p.refs {
		k := lsp.NormalizePath(item.Path)
		if gi, ok := idxByPath[k]; ok {
			groups[gi].items = append(groups[gi].items, item)
		} else {
			idxByPath[k] = len(groups)
			groups = append(groups, refGroup{path: item.Path, items: []refItem{item}})
		}
	}

	ui.Column(c).FillWidth().Padding(4, 6).Gap(2).Children(func() {
		for _, g := range groups {
			g := g
			// File group header.
			ui.Row(c).FillWidth().Padding(2, 6).Gap(5).AlignItems(ui.Center).Children(func() {
				if svg, colored := icons.ForFile(g.path, false, false); svg != nil {
					if colored {
						ui.Image(c, svg).Width(12).Height(12).Shrink(0)
					} else {
						ui.Icon(c, svg).Width(12).Shrink(0).TextColor(u.TextMuted)
					}
				}
				ui.Text(c, filepath.Base(g.path)).TextColor(u.Text).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(600).SingleLine()
				ui.Text(c, filepath.Dir(g.path)).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
					Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				ui.Text(c, fmt.Sprintf("%d", len(g.items))).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeBadge - 1)).Shrink(0)
			})
			for _, it := range g.items {
				it := it
				row := ui.Row(c).FillWidth().Padding(2, 8, 2, 22).Gap(8).Radius(4).AlignItems(ui.Center).
					Cursor(ui.CursorPointer).
					OnClick(func() {
						p.openLSPLocation(it.Loc)
					})
				if row.Hovered() {
					row = row.Background(theme.PillHover(u))
				}
				row.Children(func() {
					ui.Text(c, fmt.Sprintf("%d:%d", it.Line, it.Col)).TextColor(u.TextMuted).
						Font(p.monoFamily()).FontSize(fonts.Scale(fonts.SizeBadge - 1)).Width(44).Shrink(0)
					preview := it.Preview
					if preview == "" {
						preview = fmt.Sprintf("%s:%d", filepath.Base(it.Path), it.Line)
					}
					ui.Text(c, preview).TextColor(u.Text).Font(p.monoFamily()).FontSize(fonts.Scale(fonts.SizeCaption)).
						Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				})
			}
		}
	})
}

func (p *Pane) dockOutlineBody(c *ui.Context, u *ui.Theme, f *File, flat []flatSymbol) {
	if f == nil || f.Buf == nil || f.St == nil || len(flat) == 0 {
		ui.Box(c).FillWidth().Padding(14, 12).Children(func() {
			ui.Text(c, tr("No outline symbols", "暂无文档大纲符号")).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption))
		})
		return
	}
	ui.Column(c).FillWidth().Padding(4, 6).Gap(1).Children(func() {
		for _, fs := range flat {
			fs := fs
			indent := float32(6 + fs.Depth*14)
			row := ui.Row(c).FillWidth().Padding(3, 8, 3, indent).Gap(6).Radius(4).AlignItems(ui.Center).
				Cursor(ui.CursorPointer).
				OnClick(func() {
					pos := fs.Sym.SelectionRange.Start
					if pos == (lsp.Position{}) && fs.Sym.Range.Start != (lsp.Position{}) {
						pos = fs.Sym.Range.Start
					}
					off := lsp.PositionToUTF8Offset(f.Buf.String(), pos)
					f.St.GoTo(f.Buf.Pos(off))
					p.invalidate()
				})
			if row.Hovered() {
				row = row.Background(theme.PillHover(u))
			}
			row.Children(func() {
				glyph, gCol := symbolKindBadge(u, fs.Sym.Kind)
				ui.Text(c, glyph).TextColor(gCol).Font(p.monoFamily()).FontSize(fonts.Scale(fonts.SizeBadge)).Bold().Width(14).Shrink(0)
				ui.Text(c, fs.Sym.Name).TextColor(u.Text).FontSize(fonts.Scale(fonts.SizeCaption)).SingleLine().Shrink(1).Ellipsis("…")
				if fs.Sym.Detail != "" {
					ui.Text(c, fs.Sym.Detail).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeBadge - 1)).SingleLine().Shrink(1).Ellipsis("…")
				} else {
					ui.Box(c).Size(0, 0)
				}
				ui.Spacer(c)
				ui.Text(c, fmt.Sprintf(":%d", fs.Sym.SelectionRange.Start.Line+1)).
					TextColor(u.TextMuted).Font(p.monoFamily()).FontSize(fonts.Scale(fonts.SizeBadge - 1)).Shrink(0)
			})
		}
	})
}
