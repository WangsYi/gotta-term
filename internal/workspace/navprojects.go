package workspace

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/theme"
)

func agentBrandColor(u *ui.Theme, agentID string) ui.Color {
	id, ok := findPresetOrAlias(agentID)
	if !ok {
		id = strings.ToLower(strings.TrimSpace(agentID))
	}
	dark := u == nil || u.Dark
	switch id {
	case "claude":
		if dark {
			return ui.Hex("#E07A5F")
		}
		return ui.Hex("#C95B3C")
	case "codex":
		if dark {
			return ui.Hex("#7C8CFF")
		}
		return ui.Hex("#4F46E5")
	case "pi":
		if dark {
			return ui.Hex("#A78BFA")
		}
		return ui.Hex("#7C3AED")
	case "gemini":
		if dark {
			return ui.Hex("#60A5FA")
		}
		return ui.Hex("#2563EB")
	case "agy":
		if dark {
			return ui.Hex("#38BDF8")
		}
		return ui.Hex("#0284C7")
	case "opencode":
		if dark {
			return ui.Hex("#34D399")
		}
		return ui.Hex("#059669")
	case "aider":
		if dark {
			return ui.Hex("#F59E0B")
		}
		return ui.Hex("#D97706")
	case "kimi":
		if dark {
			return ui.Hex("#38BDF8")
		}
		return ui.Hex("#0284C7")
	case "qwen":
		if dark {
			return ui.Hex("#818CF8")
		}
		return ui.Hex("#4F46E5")
	case "cursor":
		if dark {
			return ui.Hex("#E2E8F0")
		}
		return ui.Hex("#334155")
	case "copilot":
		if dark {
			return ui.Hex("#60A5FA")
		}
		return ui.Hex("#2563EB")
	case "goose":
		if dark {
			return ui.Hex("#FB923C")
		}
		return ui.Hex("#EA580C")
	case "cline":
		if dark {
			return ui.Hex("#2DD4BF")
		}
		return ui.Hex("#0D9488")
	}
	if u != nil {
		return u.Accent
	}
	return theme.StatusWorking(nil)
}

func agentStateLabel(state string) string {
	switch state {
	case "working":
		return i18n.T("gotta.agent.state_working")
	case "blocked":
		return i18n.T("gotta.agent.state_blocked")
	case "done":
		return i18n.T("gotta.agent.state_done")
	case "error":
		return i18n.T("gotta.agent.state_error")
	case "idle":
		return i18n.T("gotta.agent.state_idle")
	}
	return ""
}

func renderStatusDot(c *ui.Context, u *ui.Theme, state string) {
	col, ok := semanticStatusColor(u, state)
	if !ok || state == "idle" {
		return
	}
	switch state {
	case "blocked", "working":
		ui.Row(c).Size(14, 14).Radius(7).Background(col.Alpha(0.22)).
			Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Box(c).Size(6, 6).Radius(3).Background(col)
		})
	default:
		ui.Box(c).Size(6, 6).Radius(3).Background(col).Shrink(0)
	}
}

func renderEnvBadge(c *ui.Context, u *ui.Theme, envLabel string) {
	if envLabel == "" {
		return
	}
	bg := theme.HostBadgeBg(u)
	fg := theme.HostBadgeFg(u)
	bd := fg.Alpha(0.22)
	ui.Row(c).Padding(1, 6).Radius(5).Background(bg).Border(1, bd).Shrink(0).MaxWidth(96).Children(func() {
		ui.Text(c, envLabel).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).
			TextColor(fg).SingleLine().Ellipsis("…")
	})
}

func pillRowActiveBg(u *ui.Theme) ui.Color {
	return theme.PillActive(u)
}

// navProjectsTree renders Kettu's Pinned + Project-First sidebar hierarchy
// inside navAgentsSplit's top pane.
func (w *Workspace) navProjectsTree(c *ui.Context, u *ui.Theme) {
	pinned, projects := w.sidebarProjects(w.outlineQ())
	tint := u.TextMuted

	// Pinned sessions section
	if len(pinned) > 0 {
		pinKey := "section:pinned"
		pinOpen := w.foldOpen(pinKey, true)
		ui.Column(c).FillWidth().Padding(4, 6, 0, 6).Children(func() {
			ui.Box(c).FillWidth().Radius(7).Clip().Children(func() {
				navRow(c, navRowSpec{
					height: navRowHHead,
					indent: 4,
					bg: func(st navRowState) ui.Color {
						if st.hover {
							return tint.Alpha(navWHover)
						}
						return ui.Transparent
					},
					click: func() { w.toggleOutlineFold(pinKey, true) },
					build: func(navRowState) {
						chev := icons.ChevEnd
						if pinOpen {
							chev = icons.ChevDown
						}
						ui.Icon(c, chev).Size(10, 10).TextColor(u.TextMuted.Alpha(0.65)).Shrink(0)
						ui.Icon(c, icons.BookmarkFill).Size(12, 12).TextColor(u.Accent).Shrink(0)
						ui.Text(c, i18n.T("gotta.sidebar.pinned")).FontSize(fonts.Scale(fonts.SizeCaption)).
							FontWeight(600).TextColor(u.TextMuted).SingleLine().Grow(1).MinWidth(48)
					},
				})
			})
			if pinOpen {
				for _, s := range pinned {
					w.navProjectSessionRow(c, u, s, 8)
				}
			}
		})
	}

	// Projects section
	projSectKey := "section:projects"
	projSectOpen := w.foldOpen(projSectKey, true)
	ui.Column(c).FillWidth().Padding(4, 6, 4, 6).Gap(1).Children(func() {
		ui.Box(c).FillWidth().Radius(7).Clip().Children(func() {
			navRow(c, navRowSpec{
				height: navRowHHead,
				indent: 4,
				bg: func(st navRowState) ui.Color {
					if st.hover {
						return tint.Alpha(navWHover)
					}
					return ui.Transparent
				},
				click: func() { w.toggleOutlineFold(projSectKey, true) },
				build: func(navRowState) {
					chev := icons.ChevEnd
					if projSectOpen {
						chev = icons.ChevDown
					}
					ui.Icon(c, chev).Size(10, 10).TextColor(u.TextMuted.Alpha(0.65)).Shrink(0)
					ui.Text(c, i18n.T("gotta.sidebar.projects")).FontSize(fonts.Scale(fonts.SizeCaption)).
						FontWeight(600).TextColor(u.TextMuted).SingleLine().Grow(1).MinWidth(48)
					if len(projects) > 0 {
						ui.Text(c, fmt.Sprintf("%d", len(projects))).FontSize(fonts.Scale(fonts.SizeBadge)).
							TextColor(u.TextMuted.Alpha(0.75)).SingleLine().Shrink(0)
					}
					addBtn := ui.Row(c).Size(22, 22).Radius(6).Justify(ui.Center).AlignItems(ui.Center).
						Cursor(ui.CursorPointer).Shrink(0).Tooltip(i18n.T("gotta.sidebar.add_project"))
					if addBtn.Hovered() {
						addBtn = addBtn.Background(theme.PillHover(u))
					}
					addBtn.PopoverMenuButton(func(m *ui.Menu) {
						if m.Item(i18n.T("gotta.sidebar.add_local_project")).Chosen() {
							go func() {
								paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
									Parent:    w.Win,
									Title:     i18n.T("gotta.sidebar.add_local_project"),
									Directory: true,
								})
								if err == nil && len(paths) > 0 {
									w.post(func() {
										w.AddProject("local", paths[0])
										w.OpenNewSession("local", paths[0])
									})
								}
							}()
						}
						if m.Item(i18n.T("gotta.newsession.title")).Chosen() {
							w.OpenNewSession("", "")
						}
					}).Children(func() {
						ui.Icon(c, icons.Plus).Size(12, 12).TextColor(u.TextMuted)
					})
				},
			})
		})

		if projSectOpen {
			if len(projects) == 0 {
				w.outlineHint(c, u, i18n.T("gotta.sidebar.no_projects"))
			} else {
				for _, p := range projects {
					w.navProjectGroup(c, u, p)
				}
			}
		}
	})
}

func (w *Workspace) navProjectGroup(c *ui.Context, u *ui.Theme, p sidebarProject) {
	fk := projectFoldKey(p)
	open := w.foldOpen(fk, true)
	activeProject := false
	if at := w.ActiveTab(); at != nil && !isUtilityTab(at) && at.Focused != nil {
		ft, fd := w.leafTargetAndDir(at.Focused)
		if w.sameProject(ft, fd, p.targetID, p.dir) {
			activeProject = true
		}
	}

	ui.Box(c).FillWidth().Radius(7).Clip().Children(func() {
		navRow(c, navRowSpec{
			height: 30,
			indent: 6,
			tip:    p.dir,
			bg: func(st navRowState) ui.Color {
				if st.hover {
					return theme.PillHover(u)
				}
				return ui.Transparent
			},
			click: func() { w.toggleOutlineFold(fk, true) },
			menu: func(m *ui.Menu) {
				if m.Item(i18n.T("gotta.sidebar.new_in_project")).Chosen() {
					w.OpenNewSession(p.targetID, p.dir)
				}
				if m.Item(i18n.T("gotta.sidebar.shell_in_project")).Chosen() {
					w.LaunchAgent(LaunchAgentRequest{
						TargetID:  p.targetID,
						AgentID:   "",
						Cwd:       p.dir,
						Placement: "tab",
					})
				}
				if p.dir != "" && p.dir != "." {
					if m.Item(i18n.T("gotta.sidebar.open_in_files")).Chosen() {
						w.OpenProjectInExplorer(p.targetID, p.dir)
					}
				}
				if p.explicit {
					m.Separator()
					if m.Item(i18n.T("gotta.sidebar.remove_project")).Chosen() {
						w.RemoveProject(p.targetID, p.dir)
					}
				}
			},
			build: func(st navRowState) {
				chev := icons.ChevEnd
				if open {
					chev = icons.ChevDown
				}
				ui.Icon(c, chev).Size(9, 9).TextColor(u.TextMuted.Alpha(0.55)).Shrink(0)
				folderCol := theme.StatusWorking(u).Alpha(0.82)
				if activeProject {
					folderCol = theme.StatusWorking(u)
				}
				ui.Icon(c, icons.ProjectFolder).Size(14, 14).TextColor(folderCol).Shrink(0)
				nameCol := u.Text.Alpha(0.88)
				if activeProject {
					nameCol = u.Text
				}
				ui.Text(c, p.name).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(600).
					TextColor(nameCol).SingleLine().Ellipsis("…").Grow(1).MinWidth(40)
				renderEnvBadge(c, u, p.envLabel)

				plusCol := u.TextMuted.Alpha(0.45)
				if st.hover {
					plusCol = u.Text
				}
				pb := ui.Row(c).Size(20, 20).Radius(5).Justify(ui.Center).AlignItems(ui.Center).
					Cursor(ui.CursorPointer).Shrink(0).Tooltip(i18n.T("gotta.sidebar.new_in_project"))
				if pb.Hovered() {
					pb = pb.Background(theme.PillHover(u))
					plusCol = u.Accent
				}
				pb.OnClick(func() {
					w.OpenNewSession(p.targetID, p.dir)
				}).Children(func() {
					ui.Icon(c, icons.Plus).Size(11, 11).TextColor(plusCol)
				})
			},
		})
	})

	if open {
		for _, s := range p.sessions {
			w.navProjectSessionRow(c, u, s, 16)
		}
		for _, bg := range p.background {
			w.navProjectBackgroundRow(c, u, bg, 16)
		}
	}
}

func (w *Workspace) navProjectSessionRow(c *ui.Context, u *ui.Theme, s sidebarSession, indent float32) {
	active := s.tabIdx == w.Active && s.tab != nil
	if s.tab != nil && s.tab.editing {
		ui.Box(c).FillWidth().Radius(7).Clip().Children(func() {
			navRow(c, navRowSpec{
				height: 29,
				indent: indent,
				bg:     func(navRowState) ui.Color { return pillRowActiveBg(u) },
				build: func(navRowState) {
					inp := ui.TextInput(c, &s.tab.editBuf).Grow(1).Height(22).FontSize(fonts.Scale(fonts.SizeCaption)).
						Background(theme.InputBg(u)).Border(1, u.Accent).Radius(5).
						Placeholder(s.tab.Title()).OnSubmit(func() { w.commitTabName(s.tab) })
					if s.tab.editFocus {
						inp.Focus()
						s.tab.editFocus = false
					} else if !inp.Focused() {
						if s.tab.editBuf == s.tab.editOrig {
							w.cancelTabName(s.tab)
						} else {
							w.commitTabName(s.tab)
						}
					}
					inp.HandleInput(func(ev ui.InputEvent) bool {
						if ev.Kind == ui.InputKeyDown && ev.Key == ui.KeyEscape {
							w.cancelTabName(s.tab)
							return true
						}
						return false
					})
				},
			})
		})
		return
	}

	ui.Box(c).FillWidth().Radius(7).Clip().Children(func() {
		navRow(c, navRowSpec{
			height: 29,
			indent: indent,
			prep: func(row ui.Element, st *navRowState) {
				if s.tab == nil {
					return
				}
				b := row.Bounds()
				s.tab.stripBounds = b
				if d := w.paneDrag; d != nil && !d.pending && s.tabIdx != w.Active &&
					b.W > 0 && d.x >= b.X && d.x < b.X+b.W && d.y >= b.Y && d.y < b.Y+b.H {
					st.drop = true
				}
				row.Drag(s.tabIdx)
				if d := w.tabDrag; d != nil && d.tab == s.tab && !d.pending && w.tabDragSrc == "navRow" && !row.Dragging() {
					d.ended = true
				}
				row.HandleInput(func(ev ui.InputEvent) bool {
					if ev.Kind == ui.InputPointerDown && ev.Button == 0 && b.W > 0 {
						px, py := b.X+ev.X, b.Y+ev.Y
						w.tabDrag = &tabDrag{tab: s.tab, x: px, y: py, pressX: px, pressY: py, t0: time.Now(), pending: true, over: true}
						w.tabDragSrc = "navRow"
						w.watchRelease(120*time.Millisecond, func() {
							if w.tabDrag != nil {
								w.finishTabDrag()
							}
						})
					}
					return false
				})
			},
			bg: func(st navRowState) ui.Color {
				if st.drop {
					return u.Accent.Alpha(0.22)
				}
				if active {
					return pillRowActiveBg(u)
				}
				if st.hover {
					return theme.PillHover(u)
				}
				return ui.Transparent
			},
			click: func() {
				if s.tabIdx >= 0 && s.tabIdx < len(w.Tabs) {
					w.Activate(s.tabIdx)
					if fp := s.tab.Focused; fp != nil && fp.Leaf != nil {
						if foc, ok := fp.Leaf.(interface{ Focus() }); ok {
							foc.Focus()
						}
					}
				}
			},
			dbl: func() {
				if s.tab != nil {
					w.editTabName(s.tab)
				}
			},
			menu: func(m *ui.Menu) {
				if s.tabIdx >= 0 && s.tabIdx < len(w.Tabs) {
					if s.state == "error" && s.node != nil {
						if ap, ok := s.node.Leaf.(*AgentSessionPane); ok && ap != nil && ap.Sess != nil {
							if m.Item(i18n.T("gotta.sidebar.retry")).Chosen() {
								ap.retryLastTurn(ap.Sess.Snapshot())
							}
							m.Separator()
						}
					}
					w.tabMenu(m, s.tabIdx)
				}
			},
			build: func(st navRowState) {
				if s.agentID != "" {
					ui.Icon(c, icons.ForAgent(s.agentID)).Size(14, 14).
						TextColor(agentBrandColor(u, s.agentID)).Shrink(0)
				} else {
					icCol := u.TextMuted
					if active {
						icCol = u.Text
					}
					ui.Icon(c, icons.Terminal).Size(13, 13).TextColor(icCol).Shrink(0)
				}
				fg := u.TextMuted
				weight := 400
				if active || s.state == "blocked" || s.state == "working" || s.unread {
					fg = u.Text.Alpha(0.92)
				}
				if active || s.unread {
					fg = u.Text
					weight = 500
				}
				ui.Text(c, stripInlineBackticks(s.title)).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(weight).
					TextColor(fg).SingleLine().Ellipsis("…").Grow(1).MinWidth(48)

				if s.unread && !active {
					ui.Box(c).Size(6, 6).Radius(3).Background(u.Accent).Shrink(0).
						Tooltip(i18n.T("gotta.sidebar.unread"))
				}
				if s.leafCount > 1 {
					ui.Row(c).Padding(1, 5).Radius(5).Background(u.Text.Alpha(0.07)).Shrink(2).Children(func() {
						ui.Text(c, fmt.Sprintf("%d", s.leafCount)).FontSize(fonts.Scale(fonts.SizeBadge)).
							TextColor(u.TextMuted).SingleLine()
					})
				}
				renderStatusDot(c, u, s.state)
				pinIcon := icons.Bookmark
				pinCol := u.TextMuted
				pinTip := i18n.T("workspace.tab.pin_tab")
				if s.pinned {
					pinIcon = icons.BookmarkFill
					pinCol = u.Accent
					pinTip = i18n.T("workspace.tab.unpin_tab")
				}
				navActionIconSlot(c, u, st.hover, pinIcon, pinCol, pinTip, func() {
					w.TogglePinTab(s.tabIdx)
				})
				navActionSlot(c, u, st.hover, "×", i18n.T("gotta.outline.close_tab"), func() {
					w.RequestCloseTab(s.tabIdx)
				})
			},
		})
	})
}

func (w *Workspace) navProjectBackgroundRow(c *ui.Context, u *ui.Theme, bg sidebarSession, indent float32) {
	isAgent := bg.daemonAgent != nil
	id := ""
	lbl := ""
	cwd := ""
	if isAgent {
		id = bg.daemonAgent.ID
		lbl = bg.daemonAgent.Label
		cwd = bg.daemonAgent.Cwd
	} else if bg.daemonPane != nil {
		id = bg.daemonPane.ID
		lbl = bg.daemonPane.Label
		cwd = bg.daemonPane.Cwd
	}
	ui.Box(c).FillWidth().Radius(7).Clip().Children(func() {
		navRow(c, navRowSpec{
			height: 29,
			indent: indent,
			tip:    cwd,
			bg: func(st navRowState) ui.Color {
				if st.hover {
					return theme.PillHover(u)
				}
				return ui.Transparent
			},
			click: func() {
				if isAgent {
					w.ReattachBackgroundAgent(bg.daemonHost, id)
				} else {
					w.ReattachBackgroundPane(bg.daemonHost, id)
				}
			},
			menu: func(m *ui.Menu) {
				if m.Item(i18n.T("gotta.overview.reattach")).Chosen() {
					if isAgent {
						w.ReattachBackgroundAgent(bg.daemonHost, id)
					} else {
						w.ReattachBackgroundPane(bg.daemonHost, id)
					}
				}
				if m.Item(i18n.T("gotta.daemon.set_label")).Chosen() {
					w.promptTextValue(i18n.T("gotta.daemon.label_title"), lbl, i18n.T("gotta.daemon.label_hint"), i18n.T("gotta.outline.rename"), func(val string) {
						if isAgent {
							w.RenameDaemonAgent(bg.daemonHost, id, val)
						} else {
							w.RenameDaemonPane(bg.daemonHost, id, val)
						}
					})
				}
				m.Separator()
				if m.Item(i18n.T("gotta.overview.kill")).Chosen() {
					if isAgent {
						w.KillBackgroundAgent(bg.daemonHost, id)
					} else {
						w.KillBackgroundPane(bg.daemonHost, id)
					}
				}
			},
			build: func(navRowState) {
				if bg.agentID != "" {
					ui.Icon(c, icons.ForAgent(bg.agentID)).Size(13, 13).
						TextColor(agentBrandColor(u, bg.agentID).Alpha(0.75)).Shrink(0)
				} else {
					ui.Icon(c, icons.Terminal).Size(12, 12).TextColor(u.TextMuted.Alpha(0.65)).Shrink(0)
				}
				ui.Text(c, stripInlineBackticks(bg.title)).FontSize(fonts.Scale(fonts.SizeCaption)).
					TextColor(u.TextMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(64)
				ui.Row(c).Padding(1, 5).Radius(5).Background(u.Text.Alpha(0.06)).Shrink(2).Children(func() {
					ui.Text(c, i18n.T("gotta.sidebar.bg_badge")).FontSize(fonts.Scale(fonts.SizeBadge)).
						TextColor(u.TextMuted).SingleLine()
				})
			},
		})
	})
}
