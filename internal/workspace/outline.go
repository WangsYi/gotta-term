package workspace

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentrules"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/settings"
	"gotta/internal/termview"
	"gotta/internal/theme"
)

// The sidebar's pages, switched from the top sidebar card header or status bar.
const (
	sideExplorer = iota
	sideOutline
	sideGit
)

// sideCardHeader is Zone 1 of the Left Sidebar: Kettu utility strip aligned with
// the workspace top bar, holding Collapse, [< >] history, Search, and New Session.
func (w *Workspace) sideCardHeader(c *ui.Context, u *ui.Theme) {
	iconBtn := func(ic *ui.SVG, tip string, enabled bool, onClick func(), rMenu func(*ui.Menu)) {
		b := ui.Row(c).Size(24, 24).Radius(6).Justify(ui.Center).AlignItems(ui.Center).Tooltip(tip).Label(tip)
		fg := u.TextMuted
		if !enabled {
			fg = u.TextMuted.Alpha(0.32)
		} else {
			b = b.Cursor(ui.CursorPointer)
			if b.Hovered() {
				b = b.Background(theme.PillHover(u))
				fg = u.Text
			}
			b.OnClick(onClick)
		}
		if rMenu != nil {
			b.ContextMenu(rMenu)
		}
		b.Children(func() {
			ui.Icon(c, ic).Size(13, 13).TextColor(fg)
		})
	}

	ui.Column(c).FillWidth().Shrink(0).Background(theme.SidebarBg(u)).Children(func() {
		ui.Row(c).Height(tabBarHeight(c)).FillWidth().
			Padding(0, 8, 0, 8).Gap(2).
			AlignItems(ui.Center).DragWindow().Children(func() {
			iconBtn(icons.PanelLeftClose, i18n.T("gotta.sidebar.toggle"), true, func() {
				w.explorerOpen = false
				w.changed()
			}, nil)
			iconBtn(icons.ChevStart, i18n.T("gotta.sidebar.back"), w.canNavBack(), w.navBack, nil)
			iconBtn(icons.ChevEnd, i18n.T("gotta.sidebar.forward"), w.canNavForward(), w.navForward, nil)

			ui.Spacer(c)

			iconBtn(icons.Search, i18n.T("gotta.sidebar.search"), true, w.OpenPalette, nil)
			iconBtn(icons.Plus, i18n.T("gotta.newsession.title"), true, func() {
				w.OpenNewSession("", "")
			}, w.newSessionMenu)
		})
		ui.Box(c).Height(1).FillWidth().Background(theme.ChromeDivider(u))
	})
}

// sidePanelView renders the left Navigator view (Files & Git live in the right inspector drawer).
func (w *Workspace) sidePanelView(c *ui.Context, u *ui.Theme) {
	w.outlineView(c, u)
}

// OutlineOpen shows the sidebar on the outline page (the scene hook).
func (w *Workspace) OutlineOpen() {
	w.sideView = sideOutline
	w.explorerOpen = true
	w.changed()
}

// outlineView renders Kettu's Project-first left navigator plus the live agent drawer.
func (w *Workspace) outlineView(c *ui.Context, u *ui.Theme) {
	ui.Box(c).Grow(1).Shrink(1).MinHeight(0).FillWidth().Clip().Background(theme.SidebarBg(u)).Children(func() {
		ui.Column(c).Fill().Children(func() {
			w.outlineQuickActions(c, u)
			if w.outlineQuery != "" {
				w.outlineActiveFilterChip(c, u)
			}
			w.navAgentsSplit(c, u, func() { w.navProjectsTree(c, u) })
			w.outlineFooter(c, u)
			w.sidebarToolsStrip(c, u)
			w.sidebarFooter(c, u)
			w.maybeMuxPoll()
		})
	})
}

// outlineQuickActions is the calm 3-entry primary navigation at the top of the
// left sidebar: New session, Overview (with live blocked/working badge), and
// Environments & Agents. Secondary hubs live in the quiet bottom tools strip.
func (w *Workspace) outlineQuickActions(c *ui.Context, u *ui.Theme) {
	installedCnt := 0
	if dm := w.daemon; dm != nil {
		if p, ok := dm.envProbes["local"]; ok {
			for _, a := range p.Agents {
				if a.Installed {
					installedCnt++
				}
			}
		} else {
			for _, a := range dm.agents {
				if a.Installed {
					installedCnt++
				}
			}
		}
	}
	entries := w.navAgentEntries()
	blockedCnt, workingCnt := 0, 0
	for _, e := range entries {
		switch e.state {
		case "blocked":
			blockedCnt++
		case "working":
			workingCnt++
		}
	}
	_, bgCount, _, _ := w.daemonStats()

	at := w.ActiveTab()
	isNewSess := at != nil && at.Focused != nil && func() bool { _, ok := at.Focused.Leaf.(*NewSessionPane); return ok }()
	isOverview := at != nil && at.Focused != nil && func() bool { _, ok := at.Focused.Leaf.(*OverviewPane); return ok }()
	isAgents := at != nil && at.Focused != nil && func() bool { _, ok := at.Focused.Leaf.(*AgentsPane); return ok }()

	navItem := func(ic *ui.SVG, label string, active bool, badge int, badgeAlert bool, trail string, onClick func()) {
		r := ui.Row(c).FillWidth().Height(29).Padding(0, 9).Gap(8).Radius(6).
			AlignItems(ui.Center).Cursor(ui.CursorPointer)
		fg := u.Text.Alpha(0.84)
		icCol := u.TextMuted
		weight := 500
		if active {
			fg = u.Text
			icCol = u.Accent
			weight = 600
		} else if r.Hovered() {
			r = r.Background(theme.PillHover(u))
			fg = u.Text
			icCol = u.Text
		}
		r.OnClick(onClick).Children(func() {
			if active {
				ui.Box(c).Absolute().Top(0).Bottom(0).Left(0).Right(0).Radius(6).
					PassThrough().Background(theme.PillActive(u)).
					Transition(matchPlate(navActiveMatchKey{}))
			} else {
				ui.Box(c).Size(0, 0)
			}
			ui.Row(c).Absolute().Top(0).Bottom(0).Left(0).Right(0).Padding(0, 9).Gap(8).
				AlignItems(ui.Center).PassThrough().Children(func() {
				ui.Icon(c, ic).Size(14, 14).TextColor(icCol).Shrink(0)
				ui.Text(c, label).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(weight).
					TextColor(fg).SingleLine().Ellipsis("…").Grow(1).MinWidth(48)
				if badge > 0 {
					bgCol := theme.InputBg(u)
					txtCol := u.TextMuted
					if badgeAlert {
						bgCol = theme.StatusBlocked(u)
						txtCol = u.AccentText
					}
					ui.Row(c).Height(18).MinWidth(18).Padding(0, 5).Radius(9).Background(bgCol).
						Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Children(func() {
						ui.Text(c, fmt.Sprintf("%d", badge)).FontSize(fonts.Scale(fonts.SizeBadge)).
							FontWeight(600).TextColor(txtCol).SingleLine()
					})
				} else if trail != "" {
					ui.Text(c, trail).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine().Shrink(0)
				}
			})
		})
	}

	overviewBadge := workingCnt + bgCount
	overviewAlert := false
	if blockedCnt > 0 {
		overviewBadge = blockedCnt
		overviewAlert = true
	}
	hubTrail := ""
	if installedCnt > 0 {
		hubTrail = fmt.Sprintf("%d", installedCnt)
	}

	ui.Column(c).FillWidth().Shrink(0).Padding(8, 8, 6, 8).Gap(1).Children(func() {
		navItem(icons.Plus, i18n.T("gotta.newsession.title"), isNewSess, 0, false, "Ctrl+N", func() {
			w.OpenNewSession("", "")
		})
		navItem(icons.ListTree, i18n.T("gotta.overview.title"), isOverview, overviewBadge, overviewAlert, "", func() {
			w.OpenOverviewPage()
		})
		navItem(icons.Monitor, i18n.T("gotta.env.sidebar_hub"), isAgents, 0, false, hubTrail, func() {
			w.OpenAgentsPage("")
		})
	})
}

// sidebarToolsStrip tucks secondary hubs (Swarm, MCP, Workflows, Artifacts)
// into a quiet single-row 4-icon strip above the sidebar footer.
func (w *Workspace) sidebarToolsStrip(c *ui.Context, u *ui.Theme) {
	at := w.ActiveTab()
	isSwarm := at != nil && at.Focused != nil && func() bool { _, ok := at.Focused.Leaf.(*SwarmPane); return ok }()
	isMCP := at != nil && at.Focused != nil && func() bool { _, ok := at.Focused.Leaf.(*MCPHubPane); return ok }()
	isWorkflows := at != nil && at.Focused != nil && func() bool { _, ok := at.Focused.Leaf.(*WorkflowPane); return ok }()
	isArtifacts := at != nil && at.Focused != nil && func() bool { _, ok := at.Focused.Leaf.(*ArtifactsPane); return ok }()

	swarmWorkers := w.ensureSwarmMgr().ActiveWorkerCount()
	mcpCnt := len(w.ensureMCPHub().Tools()) + len(w.ensureMCPStore().List())
	wfCnt := len(w.Workflows().ListWorkflows())
	artCnt := len(w.Artifacts().List(""))

	toolBtn := func(ic *ui.SVG, label string, active bool, count int, live bool, onClick func()) {
		tip := label
		if count > 0 {
			tip = fmt.Sprintf("%s (%d)", label, count)
		}
		b := ui.Row(c).Grow(1).Shrink(1).MinWidth(0).Height(26).Radius(6).
			Justify(ui.Center).AlignItems(ui.Center).Gap(4).
			Cursor(ui.CursorPointer).Tooltip(tip).Label(label)
		fg := u.TextMuted
		if active {
			b = b.Background(theme.PillActive(u))
			fg = u.Accent
		} else if b.Hovered() {
			b = b.Background(theme.PillHover(u))
			fg = u.Text
		}
		b.OnClick(onClick).Children(func() {
			ui.Icon(c, ic).Size(13, 13).TextColor(fg).Shrink(0)
			if live {
				ui.Box(c).Size(5, 5).Radius(3).Background(theme.StatusWorking(u)).Shrink(0)
			} else if count > 0 {
				ui.Text(c, fmt.Sprintf("%d", count)).FontSize(fonts.Scale(fonts.SizeBadge)-1).
					TextColor(fg.Alpha(0.85)).SingleLine().Shrink(0)
			}
		})
	}

	ui.Box(c).Height(1).FillWidth().Shrink(0).Background(theme.ChromeDivider(u))
	ui.Row(c).Height(34).FillWidth().Shrink(0).Padding(0, 6).Gap(2).
		AlignItems(ui.Center).Background(theme.SidebarBg(u)).Children(func() {
		toolBtn(icons.GitBranch, i18n.T("gotta.inspector.swarm"), isSwarm, swarmWorkers, swarmWorkers > 0, func() {
			w.OpenSwarmPage()
		})
		toolBtn(icons.Globe, i18n.T("gotta.mcp.title"), isMCP, mcpCnt, false, func() {
			w.OpenMCPHubPage()
		})
		toolBtn(icons.Refresh, i18n.T("gotta.sidebar.workflows"), isWorkflows, wfCnt, false, func() {
			w.OpenWorkflowsPage()
		})
		toolBtn(icons.File, i18n.T("gotta.sidebar.artifacts"), isArtifacts, artCnt, false, func() {
			w.OpenArtifactsPage()
		})
	})
}

func (w *Workspace) outlineActiveFilterChip(c *ui.Context, u *ui.Theme) {
	ui.Row(c).FillWidth().Shrink(0).Padding(2, 10, 4, 10).Children(func() {
		chip := ui.Row(c).FillWidth().Height(24).Padding(0, 8).Gap(6).Radius(6).
			Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).AlignItems(ui.Center)
		chip.Children(func() {
			ui.Icon(c, icons.Filter).Size(11, 11).TextColor(u.Accent)
			ui.Text(c, w.outlineQuery).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.Text).SingleLine().Grow(1)
			ui.Icon(c, icons.Close).Size(11, 11).TextColor(u.TextMuted).Cursor(ui.CursorPointer).
				Tooltip(i18n.T("gotta.outline.clear")).OnClick(func() {
				w.outlineQuery = ""
				w.changed()
			})
		})
	})
}

// sidebarFooter is Zone 4: quiet 36px bottom bar with Settings, Daemon status
// link to the Environments Hub, and a 1-click Light/Dark theme switcher.
func (w *Workspace) sidebarFooter(c *ui.Context, u *ui.Theme) {
	ui.Box(c).Height(1).FillWidth().Shrink(0).Background(theme.ChromeDivider(u))
	ui.Row(c).Height(36).FillWidth().Shrink(0).Padding(0, 8, 0, 8).Gap(6).
		AlignItems(ui.Center).Background(theme.SidebarBg(u)).Children(func() {
		setBtn := ui.Row(c).Size(26, 26).Radius(6).Justify(ui.Center).AlignItems(ui.Center).
			Cursor(ui.CursorPointer).Tooltip(i18n.T("menu.settings")).Label(i18n.T("menu.settings"))
		setFg := u.TextMuted
		if setBtn.Hovered() {
			setBtn = setBtn.Background(theme.PillHover(u))
			setFg = u.Text
		}
		setBtn.OnClick(func() {
			w.OpenSettingsPage("Appearance")
		}).Children(func() {
			ui.Icon(c, icons.Settings).Size(14, 14).TextColor(setFg)
		})

		localUp, bgCount, remoteHosts, _ := w.daemonStats()
		dotCol := u.TextMuted.Alpha(0.5)
		chipLabel := i18n.T("gotta.daemon.chip_running")
		if localUp {
			dotCol = theme.StatusDone(u)
		}
		if bgCount > 0 {
			chipLabel = i18n.T("gotta.daemon.chip_bg", bgCount)
		}
		if remoteHosts > 0 {
			chipLabel += fmt.Sprintf(" · %d SSH", remoteHosts)
		}
		dBtn := ui.Row(c).Height(24).Padding(0, 8).Gap(6).Radius(6).
			AlignItems(ui.Center).Cursor(ui.CursorPointer).Tooltip(i18n.T("gotta.daemon.chip_tip"))
		if dBtn.Hovered() {
			dBtn = dBtn.Background(theme.PillHover(u))
		}
		dBtn.OnClick(func() {
			w.OpenOverviewPage()
		}).Children(func() {
			ui.Box(c).Size(6, 6).Radius(3).Background(dotCol)
			ui.Text(c, chipLabel).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine()
		})

		ui.Spacer(c)

		nextTheme := "Light"
		themeLabel := i18n.T("gotta.env.theme_light")
		if !u.Dark {
			nextTheme = "Dark"
			themeLabel = i18n.T("gotta.env.theme_dark")
		}
		thBtn := ui.Row(c).Height(24).Padding(0, 8).Radius(6).AlignItems(ui.Center).
			Cursor(ui.CursorPointer).Tooltip(i18n.T("gotta.palette.theme"))
		if thBtn.Hovered() {
			thBtn = thBtn.Background(theme.PillHover(u))
		}
		thBtn.OnClick(func() {
			settings.Current().Set(func(v *settings.Values) { v.Theme = nextTheme })
			w.changed()
		}).Children(func() {
			ui.Text(c, themeLabel).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine()
		})
	})
}

// outlineHead is the page title. Folding is per section — a click on
// the section head — so there is no "fold everything" pair here: with
// three levels of rows they were two buttons for what one click does.
//
// The + on the right is the one way a machine joins the list: nothing
// is listed before it is connected, so the connection menu lives here
// rather than beside an empty list.
func (w *Workspace) outlineHead(c *ui.Context, u *ui.Theme) {
	ui.Row(c).Height(34).FillWidth().Shrink(0).Padding(0, 10, 0, 12).Gap(4).AlignItems(ui.Center).Children(func() {
		ui.Text(c, i18n.T("gotta.outline.title")).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(600).Grow(1)
		spBtn := ui.Row(c).Size(24, 24).Justify(ui.Center).AlignItems(ui.Center).Radius(6).
			Cursor(ui.CursorPointer).Tooltip(i18n.T("gotta.space.new_space")).Label(i18n.T("gotta.space.new_space"))
		if spBtn.Hovered() {
			spBtn = spBtn.Background(theme.PillHover(u))
		}
		spBtn.OnClick(func() {
			w.promptNewSpace("")
		}).Children(func() {
			ui.Icon(c, icons.FolderOpen).Size(14, 14).TextColor(u.TextMuted)
		})
		b := ui.Row(c).Size(24, 24).Justify(ui.Center).AlignItems(ui.Center).Radius(6).
			Cursor(ui.CursorPointer).Tooltip(i18n.T("gotta.conn.new")).Label(i18n.T("gotta.conn.new"))
		if b.Hovered() {
			b = b.Background(theme.PillHover(u))
		}
		b.PopoverMenuButton(w.newSessionMenu).Children(func() {
			ui.Icon(c, icons.Plus).Size(14, 14).TextColor(u.TextMuted)
		})
	})
}

// outlineFilter is the search field: one query, both sections.
func (w *Workspace) outlineFilter(c *ui.Context, u *ui.Theme) {
	ui.Row(c).FillWidth().Shrink(0).Padding(0, 10).Gap(4).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Height(30).Grow(1).Children(func() {
			inp := ui.TextInput(c, &w.outlineQuery).Fill().
				Label(i18n.T("gotta.outline.filter")).
				Placeholder(i18n.T("gotta.outline.filter")).FontSize(fonts.Scale(fonts.SizeCaption)).
				Radius(7).Background(theme.InputBg(u)).Border(1, theme.CardBorder(u))
			if inp.Focused() {
				w.sideInputFocused = true
			}
		})
		if w.outlineQuery != "" {
			w.outlineButton(c, u, icons.Close, i18n.T("gotta.outline.clear"), func() {
				w.outlineQuery = ""
				w.changed()
			})
		}
	})
	ui.Box(c).Height(6).Shrink(0)
}

// outlineFooter is the page's status line: a transient agent notice
// first, then whatever failed last.
func (w *Workspace) outlineFooter(c *ui.Context, u *ui.Theme) {
	line, col := "", u.TextMuted
	switch {
	case w.notice != "" && time.Since(w.noticeAt) < 12*time.Second:
		line = w.notice
		c.After(500 * time.Millisecond)
	case w.muxStatus != "":
		line, col = w.muxStatus, theme.StatusBlocked(u)
	}
	if line == "" {
		return
	}
	ui.Box(c).FillWidth().Height(1).Shrink(0).Background(theme.ChromeDivider(u))
	ui.Row(c).FillWidth().Shrink(0).Padding(5, 10).Children(func() {
		ui.Text(c, line).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(col).SingleLine().Ellipsis("…")
	})
}

// outlineButton is one small icon action in a header.
func (w *Workspace) outlineButton(c *ui.Context, u *ui.Theme, icon *ui.SVG, tip string, on func()) {
	b := ui.Row(c).Size(24, 24).Justify(ui.Center).AlignItems(ui.Center).Radius(3).
		Cursor(ui.CursorPointer).Tooltip(tip)
	if b.Hovered() {
		b = b.Background(u.Background)
	}
	b.OnClick(on).Children(func() {
		ui.Icon(c, icon).Size(13, 13).TextColor(u.TextMuted)
	})
}

func (w *Workspace) toggleOutlineFold(key string, def bool) {
	w.setFold(key, !w.foldOpen(key, def))
}

// foldOpen is a row's effective open state: what the person left it at,
// or def the first time the tree draws it. The map stores the opposite —
// a key present means "the person folded this" — so a row that opens by
// default needs no entry, and one that starts folded does not look
// folded-by-choice to the toggle.
func (w *Workspace) foldOpen(key string, def bool) bool {
	if v, ok := w.outlineFold[key]; ok {
		return !v
	}
	return def
}

// setFold remembers a fold as the person left it.
func (w *Workspace) setFold(key string, open bool) {
	if w.outlineFold == nil {
		w.outlineFold = map[string]bool{}
	}
	w.outlineFold[key] = !open
	w.changed()
}

// outlineQ is the filter as typed: trimmed and lowercased.
func (w *Workspace) outlineQ() string {
	return strings.ToLower(strings.TrimSpace(w.outlineQuery))
}

// outlineHit reports whether any part contains the filter; an empty
// filter matches everything.
func outlineHit(q string, parts ...string) bool {
	if q == "" {
		return true
	}
	for _, p := range parts {
		if p != "" && strings.Contains(strings.ToLower(p), q) {
			return true
		}
	}
	return false
}

// outlineHint is a dim one-line placeholder inside a section.
func (w *Workspace) outlineHint(c *ui.Context, u *ui.Theme, text string) {
	ui.Row(c).FillWidth().Padding(3, 12).Children(func() {
		ui.Text(c, text).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted.Alpha(0.7)).SingleLine().Ellipsis("…")
	})
}

// outlineTabMenu is a tab row's actions: the same ones the tab strip
// offers, so the outline is not a read-only view of the window. A client
// tab adds the two that only exist in its mode.
func (w *Workspace) outlineTabMenu(m *ui.Menu, i int, t *Tab) {
	if m.Item(i18n.T("gotta.outline.rename")).Chosen() {
		w.editTabName(t)
	}
	if m.Item(i18n.T("workspace.tab.reset_tab_name")).Chosen() {
		w.resetTabName(t)
	}
	if m.Item(i18n.T("gotta.outline.pin")).Checked(t.Pinned).Chosen() {
		w.TogglePinTab(i)
	}
	if i != w.Active && m.Item(i18n.T("gotta.sidebar.mark_unread")).Chosen() {
		w.MarkTabUnread(i)
	}
	if t.Focused != nil {
		if ag := w.navAgentFor(t, t.Focused); ag != nil && ag.state == "error" {
			if ap, ok := t.Focused.Leaf.(*AgentSessionPane); ok && ap != nil && ap.Sess != nil {
				if m.Item(i18n.T("gotta.sidebar.retry")).Chosen() {
					ap.retryLastTurn(ap.Sess.Snapshot())
				}
			}
		}
	}
	m.Separator()
	w.splitEnvMenu(m, t, t.Focused)
	m.Separator()
	if m.Item(i18n.T("gotta.outline.close_tab")).Chosen() {
		// Deferred past the build: the close shrinks w.Tabs, and this
		// menu is reported while the outline that drew it still builds.
		w.post(func() {
			w.CloseTab(i)
			w.changed()
		})
	}
}

// muxJump activates the pane's tab, focuses its leaf, and runs the
// focus chain in the pane's context — off the UI thread. A failure
// lands on the outline's status line rather than dying silently.
func (w *Workspace) muxJump(c *ui.Context, ti int, t *Tab, n *PaneNode, st *muxState, ch muxChild) {
	w.Activate(ti)
	t.Focused = n
	n.hnd.Focus(c)
	w.changed()
	tp, ok := n.Leaf.(*termview.Pane)
	if !ok {
		return
	}
	cmds := muxJumpCmds(st.Kind, ch)
	if len(cmds) == 0 {
		return
	}
	go func() {
		fail := func(err error) {
			w.post(func() {
				w.muxStatus = i18n.T("gotta.outline.mux_jump_fail", err)
			})
		}
		for _, argv := range cmds {
			if _, err := muxExec(tp, argv); err != nil {
				fail(err)
				return
			}
		}
		w.post(func() { w.muxStatus = "" })
	}()
}

// maybeMuxPoll refreshes the navigator's view of every terminal pane every
// few seconds, off the UI thread: which multiplexer a pane is attached to
// (and the sub-tree under it), and what each pane's screen says an agent
// is doing in it. Those two answers are what let a pane's row read
// "codex · working" before anyone opens it.
// muxPollEvery is the gap between two reads of the panes: long enough that
// an ssh link costs nothing worth arguing about, short enough that a badge
// keeps up with what a person can see.
const muxPollEvery = 4 * time.Second

// muxFollow keeps the poll on the clock instead of on the paint.
//
// It used to be reached only from the sidebar's View, so the screen rules ran
// because something else happened to repaint the window. A full-screen agent
// sitting at a menu is exactly the state worth showing, and it draws nothing
// new: the badge froze at whatever it had learned while the screen still
// moved, and an agent that nobody happened to look at at the right moment
// never appeared at all. One timer is armed at a time, so the paint path and
// the timer cannot multiply each other; a poll that arrives early simply
// falls through the gate below.
func (w *Workspace) muxFollow() {
	if w.muxNext.After(time.Now()) {
		return
	}
	w.muxNext = time.Now().Add(muxPollEvery)
	time.AfterFunc(muxPollEvery, func() { w.post(w.maybeMuxPoll) })
}

// triggerAgentPoll asks for an immediate screen/task poll — used when an
// hc terminal's status changes so the sidebar updates without waiting the
// full 4-second poll interval. UI thread only.
func (w *Workspace) triggerAgentPoll() {
	if !w.explorerOpen || w.sideView != sideOutline {
		return
	}
	if w.muxBusy {
		w.muxAgain = true
		return
	}
	w.muxPollAt = time.Time{}
	w.maybeMuxPoll()
}

func (w *Workspace) maybeMuxPoll() {
	w.muxFollow()
	if w.muxBusy || time.Since(w.muxPollAt) < muxPollEvery {
		return
	}
	var leaves, screened []*PaneNode
	paneHints := map[*PaneNode]panePollHint{}
	for _, t := range w.Tabs {
		if t == nil {
			continue
		}
		for _, n := range t.Leaves() {
			if n == nil {
				continue
			}
			tp, ok := n.Leaf.(*termview.Pane)
			if !ok {
				continue
			}
			screened = append(screened, n)
			if !tp.Sess.Alt() {
				delete(w.muxStates, n)
				continue
			}
			if miss, ok := w.muxMiss[n]; ok && time.Since(miss) < 30*time.Second {
				continue
			}
			leaves = append(leaves, n)
		}
	}
	if len(leaves) == 0 && len(screened) == 0 {
		return
	}
	w.muxPollAt = time.Now()
	w.muxBusy = true
	w.muxAgain = false
	prefer := map[*PaneNode]string{}
	for _, n := range leaves {
		if prev := w.muxStates[n]; prev != nil {
			prefer[n] = prev.Kind
		}
	}
	go func() {
		next := map[*PaneNode]*muxState{}
		var misses []*PaneNode
		var stale []*PaneNode // client alive, fetch failed — keep last rows
		for _, n := range leaves {
			tp, _ := n.Leaf.(*termview.Pane)
			st, present := muxFetch(tp, prefer[n])
			if st != nil {
				st.Fetched = time.Now()
				next[n] = st
			} else if prefer[n] != "" && present[prefer[n]] {
				stale = append(stale, n)
			} else {
				misses = append(misses, n)
			}
		}
		agents, told, tasks := collectPaneAgentInfo(screened, paneHints)
		w.post(func() {
			// Queried panes take their fresh result (or none); panes
			// skipped by the miss backoff keep their last state.
			for n := range w.muxStates {
				if slices.Contains(leaves, n) && !slices.Contains(stale, n) {
					delete(w.muxStates, n)
				}
			}
			if w.muxStates == nil {
				w.muxStates = map[*PaneNode]*muxState{}
			}
			for n, st := range next {
				w.muxStates[n] = st
			}
			if w.muxMiss == nil {
				w.muxMiss = map[*PaneNode]time.Time{}
			}
			for _, n := range misses {
				w.muxMiss[n] = time.Now()
			}
			for _, n := range leaves {
				if _, ok := next[n]; ok {
					delete(w.muxMiss, n)
				}
			}
			// The screens, with a hold-over. A program's title is not a
			// steady signal: pi's passes through "pi", "π - project" and the
			// command it is running ("npm view pi-token-speed version"), so
			// one poll can read an agent and the next nothing. A row that
			// appeared and vanished every four seconds would be unreadable,
			// so a pane keeps its agent until two polls in a row say
			// otherwise — eight seconds of a stale badge after an agent
			// exits, against a row that does not blink while it works.
			if w.paneRule == nil {
				w.paneRule = map[*PaneNode]agentrules.Hit{}
			}
			if w.paneRuleMiss == nil {
				w.paneRuleMiss = map[*PaneNode]int{}
			}
			for _, n := range screened {
				if paneHints[n].skipScreen {
					delete(w.paneRule, n)
					delete(w.paneRuleMiss, n)
					continue
				}
				if h, ok := agents[n]; ok {
					w.paneRule[n] = h
					delete(w.paneRuleMiss, n)
					continue
				}
				if _, live := w.paneRule[n]; !live {
					continue
				}
				if w.paneRuleMiss[n]++; w.paneRuleMiss[n] >= 2 {
					delete(w.paneRule, n)
					delete(w.paneRuleMiss, n)
				}
			}
			// A program that speaks the status protocol speaks for
			// itself, above anything the rules infer from its screen.
			w.keepTold(screened, told)
			w.paneTask = tasks
			// A pane that left the window leaves the answer with it.
			for n := range w.paneRule {
				if !slices.Contains(screened, n) {
					delete(w.paneRule, n)
					delete(w.paneRuleMiss, n)
				}
			}
			w.muxBusy = false
			if w.muxAgain {
				w.muxAgain = false
				w.muxPollAt = time.Time{}
				w.maybeMuxPoll()
			}
		})
	}()
}
