package workspace

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"gotta/internal/daemon"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/theme"
	"gotta/internal/vfs"
)

// navProjectsTree renders Kettu's Pinned + Project-First sidebar hierarchy
// inside navAgentsSplit's top pane.
func (w *Workspace) navProjectsTree(c *ui.Context, u *ui.Theme) {
	pinned, projects := w.sidebarProjects(w.outlineQ())
	tint := navDefaultTint()

	// Pinned sessions section
	if len(pinned) > 0 {
		pinKey := "section:pinned"
		pinOpen := w.foldOpen(pinKey, true)
		ui.Box(c).FillWidth().Padding(4, 6, 0, 6).Children(func() {
			ui.Box(c).FillWidth().Radius(6).Clip().Children(func() {
				navRow(c, navRowSpec{
					height: navRowHHead,
					indent: 2,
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
				if pinOpen {
					for _, s := range pinned {
						w.navProjectSessionRow(c, u, s, 8)
					}
				}
			})
		})
	}

	// Projects section
	projSectKey := "section:projects"
	projSectOpen := w.foldOpen(projSectKey, true)
	ui.Box(c).FillWidth().Padding(4, 6, 4, 6).Children(func() {
		ui.Box(c).FillWidth().Radius(6).Clip().Children(func() {
			navRow(c, navRowSpec{
				height: navRowHHead,
				indent: 2,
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
					addBtn := ui.Row(c).Size(22, 22).Radius(5).Justify(ui.Center).AlignItems(ui.Center).
						Cursor(ui.CursorPointer).Shrink(0).Tooltip(i18n.T("gotta.sidebar.add_project"))
					if addBtn.Hovered() {
						addBtn = addBtn.Background(theme.PillHover(u))
					}
					addBtn.PopoverMenuButton(func(m *ui.Menu) {
						if m.Item(i18n.T("gotta.sidebar.add_local_project")).Chosen() {
							go func() {
								paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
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
	})
}

func (w *Workspace) navProjectGroup(c *ui.Context, u *ui.Theme, p sidebarProject) {
	fk := projectFoldKey(p)
	open := w.foldOpen(fk, true)
	activeProject := false
	if at := w.ActiveTab(); at != nil && !isUtilityTab(at) && at.Focused != nil {
		ft, fd := w.leafTargetAndDir(at.Focused)
		if projectKey(ft, fd) == p.key {
			activeProject = true
		}
	}

	navRow(c, navRowSpec{
		height: navRowHSpace,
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
			if p.targetID == "local" && p.dir != "" && p.dir != "." {
				if m.Item(i18n.T("gotta.sidebar.open_in_files")).Chosen() {
					w.rightPage = rightFiles
					w.rightOpen = true
					w.ExplorerMount(vfs.Local, p.dir, p.dir)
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
			ui.Icon(c, chev).Size(10, 10).TextColor(u.TextMuted.Alpha(0.65)).Shrink(0)
			fCol := u.TextMuted
			if activeProject {
				fCol = u.Accent
			}
			ui.Icon(c, icons.Folder).Size(13, 13).TextColor(fCol).Shrink(0)
			nameCol := u.Text.Alpha(0.88)
			if activeProject {
				nameCol = u.Text
			}
			ui.Text(c, p.name).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(600).
				TextColor(nameCol).SingleLine().Ellipsis("…").Grow(1).MinWidth(64)
			if p.envLabel != "" {
				bg := theme.PillActive(u)
				fg := u.Accent
				if strings.HasPrefix(p.envLabel, "@") {
					fg = theme.BadgeTeal(u)
					bg = fg.Alpha(0.14)
				}
				ui.Row(c).Padding(1, 5).Radius(4).Background(bg).Shrink(2).Children(func() {
					ui.Text(c, p.envLabel).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
						TextColor(fg).SingleLine()
				})
			}
			// Fixed slot + quick-launch trigger (always mounted for positional ID stability).
			plusCol := u.TextMuted.Alpha(0.42)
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

	if open {
		for _, s := range p.sessions {
			w.navProjectSessionRow(c, u, s, 18)
		}
		for _, bg := range p.background {
			w.navProjectBackgroundRow(c, u, bg, 18)
		}
	}
}

func (w *Workspace) navProjectSessionRow(c *ui.Context, u *ui.Theme, s sidebarSession, indent float32) {
	active := s.tabIdx == w.Active && s.tab != nil
	if s.tab != nil && s.tab.editing {
		navRow(c, navRowSpec{
			height: navRowHTab,
			indent: indent,
			bg:     func(navRowState) ui.Color { return theme.PillActive(u) },
			build: func(navRowState) {
				inp := ui.TextInput(c, &s.tab.editBuf).Grow(1).Height(22).FontSize(fonts.Scale(fonts.SizeCaption)).
					Background(theme.InputBg(u)).Border(1, u.Accent).Radius(4).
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
		return
	}

	navRow(c, navRowSpec{
		height:    navRowHTab,
		indent:    indent,
		canActive: true,
		active:    active,
		accent:    u.Accent,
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
			if d := w.tabDrag; d != nil && d.tab == s.tab && !d.pending && !row.Dragging() {
				d.ended = true
			}
			row.HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind == ui.InputPointerDown && ev.Button == 0 && b.W > 0 {
					px, py := b.X+ev.X, b.Y+ev.Y
					w.tabDrag = &tabDrag{tab: s.tab, x: px, y: py, pressX: px, pressY: py, t0: time.Now(), pending: true, over: true}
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
				return u.Accent.Alpha(0.24)
			}
			if active {
				return theme.PillActive(u)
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
				w.tabMenu(m, s.tabIdx)
			}
		},
		build: func(navRowState) {
			ic := icons.Terminal
			if s.agentID != "" {
				ic = icons.ForAgent(s.agentID)
			}
			icCol := u.TextMuted
			if active {
				icCol = u.Accent
			}
			ui.Icon(c, ic).Size(13, 13).TextColor(icCol).Shrink(0)
			fg := u.TextMuted
			weight := 400
			if active || s.state == "blocked" || s.state == "working" {
				fg = u.Text
			}
			if active {
				weight = 600
			}
			ui.Text(c, s.title).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(weight).
				TextColor(fg).SingleLine().Ellipsis("…").Grow(1).MinWidth(64)

			if s.leafCount > 1 {
				ui.Row(c).Padding(1, 5).Radius(4).Background(theme.InputBg(u)).Shrink(2).Children(func() {
					ui.Text(c, fmt.Sprintf("%d", s.leafCount)).FontSize(fonts.Scale(fonts.SizeBadge)).
						TextColor(u.TextMuted).SingleLine()
				})
			}
			if col, ok := semanticStatusColor(u, s.state); ok && s.state != "idle" {
				ui.Box(c).Size(7, 7).Radius(4).Background(col).Shrink(0)
			}
		},
	})
}

func (w *Workspace) navProjectBackgroundRow(c *ui.Context, u *ui.Theme, bg sidebarSession, indent float32) {
	var dp daemon.PaneInfo
	if bg.daemonPane != nil {
		dp = *bg.daemonPane
	}
	navRow(c, navRowSpec{
		height: navRowHTab,
		indent: indent,
		tip:    dp.Cwd,
		bg: func(st navRowState) ui.Color {
			if st.hover {
				return theme.PillHover(u)
			}
			return ui.Transparent
		},
		click: func() {
			w.ReattachBackgroundPane(bg.daemonHost, dp.ID)
		},
		menu: func(m *ui.Menu) {
			if m.Item(i18n.T("gotta.overview.reattach")).Chosen() {
				w.ReattachBackgroundPane(bg.daemonHost, dp.ID)
			}
			if m.Item(i18n.T("gotta.daemon.set_label")).Chosen() {
				w.promptTextValue(i18n.T("gotta.daemon.label_title"), dp.Label, i18n.T("gotta.daemon.label_hint"), i18n.T("gotta.outline.rename"), func(val string) {
					w.RenameDaemonPane(bg.daemonHost, dp.ID, val)
				})
			}
			m.Separator()
			if m.Item(i18n.T("gotta.overview.kill")).Chosen() {
				w.KillBackgroundPane(bg.daemonHost, dp.ID)
			}
		},
		build: func(navRowState) {
			ic := icons.Terminal
			if bg.agentID != "" {
				ic = icons.ForAgent(bg.agentID)
			}
			ui.Icon(c, ic).Size(12, 12).TextColor(u.TextMuted.Alpha(0.65)).Shrink(0)
			ui.Text(c, bg.title).FontSize(fonts.Scale(fonts.SizeCaption)).
				TextColor(u.TextMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(64)
			ui.Row(c).Padding(1, 5).Radius(4).Background(theme.InputBg(u)).Shrink(2).Children(func() {
				ui.Text(c, i18n.T("gotta.sidebar.bg_badge")).FontSize(fonts.Scale(fonts.SizeBadge)).
					TextColor(u.TextMuted).SingleLine()
			})
		},
	})
}
