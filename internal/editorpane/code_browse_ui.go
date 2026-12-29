package editorpane

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"gotta/internal/fonts"
	"gotta/internal/icons"
	"gotta/internal/lsp"
	"gotta/internal/theme"
	"gotta/internal/vfs"
)

// ---------------------------------------------------------------------------
// Rich Interactive Hover Actions (icon quick-action strip inside HoverCard)
// ---------------------------------------------------------------------------

func (p *Pane) buildRichHoverActions(f *File, plainCopy string, reqOffset int) func(c *ui.Context) {
	return func(c *ui.Context) {
		u := p.th.UI()
		ui.Column(c).FillWidth().Gap(4).Margin(4, 0, 0, 0).Children(func() {
			ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))
			// Compact icon-first quick-action strip right inside the hover popover.
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				hoverAction := func(svg *ui.SVG, tip string, fn func()) {
					btn := ui.Box(c).Size(22, 20).Radius(4).Center().Cursor(ui.CursorPointer).
						Tooltip(tip).Label(tip).OnClick(fn)
					if btn.Hovered() {
						btn = btn.Background(theme.PillHover(u))
					}
					col := u.TextMuted
					if btn.Hovered() {
						col = u.Text
					}
					btn.Children(func() {
						if svg != nil {
							ui.Icon(c, svg).Size(12, 12).TextColor(col)
						}
					})
				}
				hoverAction(icons.Locate, tr("Go to Definition (F12)", "转到定义 (F12)"), func() {
					p.gotoLocationAt(f, reqOffset, locDefinition)
				})
				hoverAction(icons.Search, tr("Peek Definition (Alt+F12)", "速览定义 (Alt+F12)"), func() {
					p.peekAt(f, reqOffset, locDefinition)
				})
				hoverAction(icons.ListTree, tr("Find References (Shift+F12)", "查找引用 (Shift+F12)"), func() {
					if f.St != nil && f.Buf != nil {
						f.St.GoTo(f.Buf.Pos(reqOffset))
					}
					p.FindReferences()
				})
				hoverAction(icons.GitBranch, tr("Call Hierarchy (Shift+Alt+H)", "调用层级 (Shift+Alt+H)"), func() {
					if f.St != nil && f.Buf != nil {
						f.St.GoTo(f.Buf.Pos(reqOffset))
					}
					p.ShowCallHierarchy()
				})
				ui.Spacer(c)
				hoverAction(icons.Copy, tr("Copy hover", "复制悬停信息"), func() {
					p.copyText(plainCopy)
				})
			})
		})
	}
}

// ---------------------------------------------------------------------------
// Inline Code Peek Overlay (Alt+F12)
// ---------------------------------------------------------------------------

func (p *Pane) codePeekOverlay(c *ui.Context, u *ui.Theme) {
	if !p.peekOpen {
		ui.Box(c).Size(0, 0)
		return
	}
	ui.Overlay(c, func() {
		ui.Box(c).Key("code-peek-backdrop").Absolute().Top(0).Bottom(0).Left(0).Right(0).
			Background(ui.RGBA(0, 0, 0, 0.18)).
			HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind == ui.InputPointerDown {
					p.closePeek()
					return true
				}
				return false
			})
		card := ui.Column(c).Key("code-peek-card").
			Absolute().Top(52).Left(20).Right(20).Height(320).
			Background(theme.ComposerBg(u)).Border(1, u.Accent.Alpha(0.55)).
			Radius(8).Shadow(0, 10, 28, 0, ui.RGBA(0, 0, 0, 0.36)).Clip().
			HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind == ui.InputPointerDown {
					return true
				}
				if ev.Kind == ui.InputKeyDown {
					switch ev.Key {
					case ui.KeyEscape:
						p.closePeek()
						return true
					case ui.KeyUp:
						if len(p.peekItems) > 1 {
							p.selectPeekItem((p.peekSel - 1 + len(p.peekItems)) % len(p.peekItems))
						}
						return true
					case ui.KeyDown:
						if len(p.peekItems) > 1 {
							p.selectPeekItem((p.peekSel + 1) % len(p.peekItems))
						}
						return true
					case ui.KeyEnter:
						p.openPeekCurrent(false)
						return true
					}
				}
				return false
			})
		card.Opacity(card.Animate("fadeIn", 1, 120*time.Millisecond)).Children(func() {
			// Header bar: title + current location + target pager + Open / Split / Close icons.
			ui.Row(c).FillWidth().Height(28).Padding(0, 10).Gap(6).Background(theme.ChromeBg(u)).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icons.Locate).Size(12, 12).TextColor(u.Accent).Shrink(0)
				ui.Text(c, p.peekTitle).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(600).TextColor(u.Text).SingleLine().Shrink(0)
				if p.peekPath != "" {
					locLbl := fmt.Sprintf("%s:%d", filepath.Base(p.peekPath), p.peekLine)
					ui.Text(c, locLbl).Font(p.monoFamily()).FontSize(fonts.Scale(fonts.SizeBadge)).
						TextColor(u.TextMuted).SingleLine().Shrink(1).Ellipsis("…")
				} else {
					ui.Box(c).Size(0, 0)
				}
				ui.Spacer(c)
				if len(p.peekItems) > 1 {
					p.iconBtn(c, u, icons.ChevStart, tr("Previous target (↑)", "上一个结果 (↑)"), false, func() {
						p.selectPeekItem((p.peekSel - 1 + len(p.peekItems)) % len(p.peekItems))
					})
					ui.Text(c, fmt.Sprintf("%d/%d", p.peekSel+1, len(p.peekItems))).
						FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).SingleLine().Shrink(0)
					p.iconBtn(c, u, icons.ChevEnd, tr("Next target (↓)", "下一个结果 (↓)"), false, func() {
						p.selectPeekItem((p.peekSel + 1) % len(p.peekItems))
					})
				} else {
					ui.Box(c).Size(0, 0)
					ui.Box(c).Size(0, 0)
					ui.Box(c).Size(0, 0)
				}
				p.iconBtn(c, u, icons.File, tr("Open in Editor (Enter)", "在编辑器中打开 (Enter)"), false, func() {
					p.openPeekCurrent(false)
				})
				p.iconBtn(c, u, icons.PanelRight, tr("Open to the Side", "右侧分屏打开"), false, func() {
					p.openPeekCurrent(true)
				})
				p.iconBtn(c, u, icons.Close, tr("Close Peek (Esc)", "关闭速览 (Esc)"), false, func() {
					p.closePeek()
				})
			})
			ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))

			// Body: syntax-highlighted read-only preview + optional right-side multi-target list.
			switch {
			case p.peekLoading:
				ui.Box(c).Grow(1).Center().Children(func() {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Spinner(c).Size(12, 12).TextColor(u.Accent)
						ui.Text(c, tr("Loading preview…", "正在加载代码预览…")).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption))
					})
				})
			case p.peekErr != "":
				ui.Box(c).Grow(1).Center().Children(func() {
					ui.Text(c, p.peekErr).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption))
				})
			default:
				ui.Row(c).Grow(1).FillWidth().AlignItems(ui.Stretch).Children(func() {
					if p.peekSt != nil {
						editor.View(c, p.peekSt).Grow(1).FillHeight()
					} else {
						ui.Box(c).Grow(1).Center().Children(func() {
							ui.Text(c, tr("Loading file…", "正在读取文件…")).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption))
						})
					}
					if len(p.peekItems) > 1 {
						ui.Box(c).Width(1).FillHeight().Background(theme.ChromeDivider(u))
						ui.Scroll(c).Width(220).FillHeight().Background(theme.DrawerBg(u)).Children(func() {
							ui.Column(c).FillWidth().Padding(4).Gap(2).Children(func() {
								for i, it := range p.peekItems {
									i, it := i, it
									sel := i == p.peekSel
									row := ui.Column(c).FillWidth().Padding(4, 6).Gap(2).Radius(4).
										Cursor(ui.CursorPointer).
										OnClick(func() { p.selectPeekItem(i) })
									if row.DoubleClicked() {
										p.selectPeekItem(i)
										p.openPeekCurrent(false)
									}
									if sel {
										row = row.Background(theme.PillActive(u))
									} else if row.Hovered() {
										row = row.Background(theme.PillHover(u))
									}
									row.Children(func() {
										ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
											ui.Text(c, filepath.Base(it.Path)).TextColor(u.Text).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
												Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
											ui.Text(c, fmt.Sprintf(":%d", it.Line)).Font(p.monoFamily()).
												TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeBadge - 1)).Shrink(0)
										})
										if it.Preview != "" {
											ui.Text(c, it.Preview).Font(p.monoFamily()).
												TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
												SingleLine().Ellipsis("…")
										}
									})
								}
							})
						})
					} else {
						ui.Box(c).Size(0, 0)
						ui.Box(c).Size(0, 0)
					}
				})
			}
		})
	})
}

// ---------------------------------------------------------------------------
// Collapsible Right-Side Symbol Outline Rail
// ---------------------------------------------------------------------------

func (p *Pane) sideOutlineRail(c *ui.Context, u *ui.Theme, f *File) {
	if !p.sideOutlineOpen || f == nil || f.Kind != fileText || f.Buf == nil || f.St == nil {
		ui.Box(c).Size(0, 0)
		return
	}
	curPos := lsp.UTF8OffsetToPosition(f.Buf.String(), f.St.Cursor())
	activeChain := enclosingSymbols(f.symbols, curPos)
	var activeKey string
	if len(activeChain) > 0 {
		last := activeChain[len(activeChain)-1]
		activeKey = fmt.Sprintf("%s@%d:%d", last.Name, last.SelectionRange.Start.Line, last.SelectionRange.Start.Character)
	}

	ui.Row(c).Key("editor-side-outline").Width(204).FillHeight().Shrink(0).Children(func() {
		ui.Box(c).Width(1).FillHeight().Background(theme.ChromeDivider(u))
		ui.Column(c).Grow(1).FillHeight().Background(theme.DrawerBg(u)).Children(func() {
			// Header: compact filter input + close icon.
			ui.Row(c).FillWidth().Height(28).Padding(0, 6).Gap(4).Background(theme.ChromeBg(u)).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icons.ListTree).Size(11, 11).TextColor(u.TextMuted).Shrink(0)
				ui.TextInput(c, &p.sideOutlineQuery).Grow(1).Shrink(1).MinWidth(0).Height(22).
					Padding(2, 7).Radius(5).
					FontSize(fonts.Scale(fonts.SizeBadge)).
					Placeholder(tr("Outline…", "大纲筛选…")).
					Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u))
				p.iconBtn(c, u, icons.Close, tr("Close Outline", "关闭大纲栏"), false, func() {
					p.sideOutlineOpen = false
					p.invalidate()
				})
			})
			ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))

			// Symbol tree body.
			q := strings.ToLower(strings.TrimSpace(p.sideOutlineQuery))
			if len(f.symbols) == 0 {
				ui.Box(c).Grow(1).Center().Padding(10).Children(func() {
					ui.Text(c, tr("No symbols", "暂无符号")).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption))
				})
				return
			}
			ui.Scroll(c).Key("side-outline-scroll").Grow(1).FillWidth().Children(func() {
				ui.Column(c).FillWidth().Padding(4, 4).Gap(1).Children(func() {
					if q != "" {
						for _, fs := range filterFlatSymbols(flattenDocumentSymbols(f.symbols, 0, ""), q) {
							p.renderSideOutlineRow(c, u, f, fs.Sym, 0, "", activeKey, false)
						}
					} else {
						p.renderSideOutlineTree(c, u, f, f.symbols, 0, "", activeKey)
					}
				})
			})
		})
	})
}

func (p *Pane) renderSideOutlineTree(c *ui.Context, u *ui.Theme, f *File, syms []lsp.DocumentSymbol, depth int, prefix, activeKey string) {
	for i := range syms {
		sym := syms[i]
		key := fmt.Sprintf("%s/%s@%d", prefix, sym.Name, sym.SelectionRange.Start.Line)
		hasKids := len(sym.Children) > 0
		p.renderSideOutlineRow(c, u, f, sym, depth, key, activeKey, hasKids)
		if hasKids && !p.sideOutlineCollapsed[key] {
			p.renderSideOutlineTree(c, u, f, sym.Children, depth+1, key, activeKey)
		}
	}
}

func (p *Pane) renderSideOutlineRow(c *ui.Context, u *ui.Theme, f *File, sym lsp.DocumentSymbol, depth int, key, activeKey string, hasKids bool) {
	symKey := fmt.Sprintf("%s@%d:%d", sym.Name, sym.SelectionRange.Start.Line, sym.SelectionRange.Start.Character)
	isActive := symKey == activeKey
	indent := float32(4 + depth*12)
	row := ui.Row(c).FillWidth().Padding(3, 6, 3, indent).Gap(4).Radius(4).AlignItems(ui.Center).
		Cursor(ui.CursorPointer).
		OnClick(func() {
			p.recordNav()
			pos := sym.SelectionRange.Start
			if pos == (lsp.Position{}) && sym.Range.Start != (lsp.Position{}) {
				pos = sym.Range.Start
			}
			off := lsp.PositionToUTF8Offset(f.Buf.String(), pos)
			f.St.GoTo(f.Buf.Pos(off))
			p.invalidate()
		})
	if isActive {
		row = row.Background(theme.PillActive(u))
	} else if row.Hovered() {
		row = row.Background(theme.PillHover(u))
	}
	row.Children(func() {
		if hasKids {
			chev := icons.ChevDown
			if p.sideOutlineCollapsed[key] {
				chev = icons.Chevron
			}
			tbtn := ui.Box(c).Size(14, 14).Center().Radius(3).Cursor(ui.CursorPointer).Shrink(0).
				OnClick(func() {
					if p.sideOutlineCollapsed == nil {
						p.sideOutlineCollapsed = make(map[string]bool)
					}
					p.sideOutlineCollapsed[key] = !p.sideOutlineCollapsed[key]
					p.invalidate()
				})
			tbtn.Children(func() {
				ui.Icon(c, chev).Size(9, 9).TextColor(u.TextMuted)
			})
		} else {
			ui.Box(c).Size(14, 14).Shrink(0)
		}
		glyph, gCol := symbolKindBadge(u, sym.Kind)
		ui.Text(c, glyph).TextColor(gCol).Font(p.monoFamily()).FontSize(fonts.Scale(fonts.SizeBadge - 1)).Bold().Width(12).Shrink(0)
		fg := u.Text
		if !isActive {
			fg = u.Text.Alpha(0.9)
		}
		ui.Text(c, sym.Name).TextColor(fg).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(boolWeight(isActive)).
			Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		ui.Text(c, fmt.Sprintf("%d", sym.SelectionRange.Start.Line+1)).
			Font(p.monoFamily()).TextColor(u.TextMuted.Alpha(0.75)).FontSize(fonts.Scale(fonts.SizeBadge - 1)).Shrink(0)
	})
}

// ---------------------------------------------------------------------------
// Breadcrumb Sibling Directory Picker Overlay
// ---------------------------------------------------------------------------

func (p *Pane) breadcrumbDirOverlay(c *ui.Context, u *ui.Theme) {
	if !p.bcDirOpen {
		ui.Box(c).Size(0, 0)
		return
	}
	ui.Overlay(c, func() {
		ui.Box(c).Key("bc-dir-backdrop").Absolute().Top(0).Bottom(0).Left(0).Right(0).
			HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind == ui.InputPointerDown {
					p.closeBreadcrumbDir()
					return true
				}
				return false
			})
		bcPop := ui.Column(c).Key("bc-dir-popover").
			Absolute().Top(54).Left(20).Width(280).MaxHeight(300).
			Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).
			Radius(8).Shadow(0, 6, 20, 0, ui.RGBA(0, 0, 0, 0.28)).
			Padding(6).Gap(4).
			HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind == ui.InputKeyDown && ev.Key == ui.KeyEscape {
					p.closeBreadcrumbDir()
					return true
				}
				return ev.Kind == ui.InputPointerDown
			})
		bcPop.Opacity(bcPop.Animate("fadeIn", 1, 110*time.Millisecond)).Children(func() {
			ui.Row(c).FillWidth().Padding(2, 6).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icons.Folder).Size(12, 12).TextColor(u.Accent).Shrink(0)
				ui.Text(c, filepath.Base(p.bcDirPath)).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(600).
					TextColor(u.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				p.iconBtn(c, u, icons.Close, tr("Close (Esc)", "关闭 (Esc)"), false, func() {
					p.closeBreadcrumbDir()
				})
			})
			ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))
			switch {
			case p.bcDirLoading:
				ui.Text(c, tr("Loading…", "加载中…")).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption)).Padding(8, 6)
			case len(p.bcDirEntries) == 0:
				ui.Text(c, tr("Empty folder", "空目录")).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption)).Padding(8, 6)
			default:
				ui.Scroll(c).MaxHeight(240).FillWidth().Children(func() {
					ui.Column(c).FillWidth().Gap(1).Children(func() {
						fsys := p.bcDirFS
						if fsys == nil {
							fsys = vfs.Local
						}
						for _, ent := range p.bcDirEntries {
							ent := ent
							fullPath := fsys.Join(p.bcDirPath, ent.Name)
							row := ui.Row(c).FillWidth().Padding(4, 8).Gap(6).Radius(4).AlignItems(ui.Center).
								Cursor(ui.CursorPointer).
								OnClick(func() {
									if ent.Dir {
										p.openBreadcrumbDir(fsys, fullPath)
										return
									}
									p.closeBreadcrumbDir()
									p.recordNav()
									if fsys.Local() {
										p.jumpToFilePos(fullPath, 1, 1)
									} else if err := p.OpenFileFS(fsys, fullPath, 1, 1); err != nil {
										p.SetError(err.Error())
									}
								})
							if row.Hovered() {
								row = row.Background(theme.PillHover(u))
							}
							row.Children(func() {
								if ent.Dir {
									ui.Icon(c, icons.Folder).Size(12, 12).TextColor(u.TextMuted).Shrink(0)
								} else if svg, colored := icons.ForFile(ent.Name, false, false); svg != nil {
									if colored {
										ui.Image(c, svg).Width(12).Height(12).Shrink(0)
									} else {
										ui.Icon(c, svg).Width(12).Shrink(0).TextColor(u.TextMuted)
									}
								} else {
									ui.Icon(c, icons.File).Size(12, 12).TextColor(u.TextMuted).Shrink(0)
								}
								ui.Text(c, ent.Name).TextColor(u.Text).FontSize(fonts.Scale(fonts.SizeCaption)).
									Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
								if ent.Dir {
									ui.Icon(c, icons.Chevron).Size(10, 10).TextColor(u.TextMuted).Shrink(0)
								}
							})
						}
					})
				})
			}
		})
	})
}

// ---------------------------------------------------------------------------
// Bottom Dock: Call Hierarchy & Type Hierarchy Tab
// ---------------------------------------------------------------------------

func (p *Pane) dockHierarchyBody(c *ui.Context, u *ui.Theme) {
	if p.hierLoading {
		ui.Box(c).FillWidth().Padding(14, 12).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Spinner(c).Size(11, 11).TextColor(u.Accent)
				ui.Text(c, tr("Loading hierarchy…", "正在加载层级…")).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption))
			})
		})
		return
	}
	if p.hierErr != "" {
		ui.Box(c).FillWidth().Padding(14, 12).Children(func() {
			ui.Text(c, p.hierErr).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption))
		})
		return
	}
	if len(p.hierNodes) == 0 {
		ui.Box(c).FillWidth().Padding(14, 12).Children(func() {
			ui.Text(c, tr("Use Shift+Alt+H or right-click a symbol to inspect Call / Type Hierarchy", "按 Shift+Alt+H 或右键符号查看调用层级 / 类型继承")).
				TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption))
		})
		return
	}
	ui.Column(c).FillWidth().Padding(4, 6).Gap(1).Children(func() {
		p.renderHierNodes(c, u, p.hierNodes, 0)
	})
}

func (p *Pane) renderHierNodes(c *ui.Context, u *ui.Theme, nodes []*hierNode, depth int) {
	for _, nd := range nodes {
		nd := nd
		indent := float32(6 + depth*16)
		row := ui.Row(c).FillWidth().Padding(3, 8, 3, indent).Gap(5).Radius(4).AlignItems(ui.Center).
			Cursor(ui.CursorPointer).
			OnClick(func() {
				if nd.Path != "" {
					p.jumpToFilePos(nd.Path, nd.Line, nd.Col)
				}
			})
		hov := row.Hovered()
		if hov {
			row = row.Background(theme.PillHover(u))
		}
		row.Children(func() {
			expBtn := ui.Box(c).Size(16, 16).Center().Radius(3).Cursor(ui.CursorPointer).Shrink(0).
				Tooltip(tr("Expand / Collapse", "展开/折叠")).
				OnClick(func() { p.toggleHierarchyNode(nd) })
			if expBtn.Hovered() {
				expBtn = expBtn.Background(theme.PillActive(u))
			}
			expBtn.Children(func() {
				if nd.Loading {
					ui.Spinner(c).Size(9, 9).TextColor(u.Accent)
				} else if nd.Expanded {
					ui.Icon(c, icons.ChevDown).Size(10, 10).TextColor(u.TextMuted)
				} else {
					ui.Icon(c, icons.Chevron).Size(10, 10).TextColor(u.TextMuted)
				}
			})
			glyph, gCol := symbolKindBadge(u, nd.Kind)
			ui.Text(c, glyph).TextColor(gCol).Font(p.monoFamily()).FontSize(fonts.Scale(fonts.SizeBadge)).Bold().Width(14).Shrink(0)
			ui.Text(c, nd.Name).TextColor(u.Text).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(boolWeight(depth == 0)).SingleLine().Shrink(1).Ellipsis("…")
			if nd.Detail != "" {
				ui.Text(c, nd.Detail).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeBadge - 1)).SingleLine().Shrink(1).Ellipsis("…")
			} else {
				ui.Box(c).Size(0, 0)
			}
			ui.Spacer(c)
			if nd.Path != "" {
				ui.Text(c, fmt.Sprintf("%s:%d", filepath.Base(nd.Path), nd.Line)).
					Font(p.monoFamily()).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeBadge - 1)).SingleLine().Shrink(0)
				sideBtn := ui.Box(c).Size(18, 18).Radius(3).Center().Cursor(ui.CursorPointer).Shrink(0).
					Tooltip(tr("Open to the Side", "右侧分屏打开")).
					OnClick(func() { p.OpenPathToSide(nil, nd.Path, nd.Line, nd.Col) })
				if sideBtn.Hovered() {
					sideBtn = sideBtn.Background(theme.PillHover(u))
				}
				sideBtn.Children(func() {
					ui.Icon(c, icons.PanelRight).Size(10, 10).TextColor(u.TextMuted)
				})
			} else {
				ui.Box(c).Size(0, 0)
				ui.Box(c).Size(0, 0)
			}
		})
		if nd.Expanded && len(nd.Children) > 0 {
			p.renderHierNodes(c, u, nd.Children, depth+1)
		}
	}
}
