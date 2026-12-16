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
	"gotta/internal/termview"
	"gotta/internal/theme"
)

// The sidebar's pages, switched from the top sidebar card header or status bar.
const (
	sideExplorer = iota
	sideOutline
	sideGit
)

// sideCardHeader is the top chrome strip of the flush Left Navigator Sidebar,
// aligned with the top tab bar height and carrying brand/title, New Connection
// (+), and collapse sidebar control.
func (w *Workspace) sideCardHeader(c *ui.Context, u *ui.Theme) {
	ui.Column(c).FillWidth().Shrink(0).Background(theme.ChromeBg(u)).Children(func() {
		ui.Row(c).Height(tabBarHeight(c)).FillWidth().
			Padding(0, 8, 0, 12).Gap(6).
			AlignItems(ui.Center).DragWindow().Children(func() {
			ui.Icon(c, icons.Terminal).Size(14, 14).TextColor(u.Accent)
			ui.Text(c, "Gotta").FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(600).
				TextColor(u.Text).SingleLine().Grow(1)

			// New connection / session menu (+).
			connBtn := ui.Row(c).Size(24, 24).Radius(6).Justify(ui.Center).AlignItems(ui.Center).
				Cursor(ui.CursorPointer).Tooltip(i18n.T("gotta.conn.new")).Label(i18n.T("gotta.conn.new"))
			connFg := u.TextMuted
			if connBtn.Hovered() {
				connBtn = connBtn.Background(theme.PillHover(u))
				connFg = u.Text
			}
			connBtn.PopoverMenuButton(w.newSessionMenu).Children(func() {
				ui.Icon(c, icons.Plus).Size(13, 13).TextColor(connFg)
			})

			// Collapse sidebar toggle.
			colBtn := ui.Row(c).Size(24, 24).Radius(6).Justify(ui.Center).AlignItems(ui.Center).
				Cursor(ui.CursorPointer).Tooltip(i18n.T("gotta.sidebar.toggle")).Label(i18n.T("gotta.sidebar.toggle"))
			colFg := u.TextMuted
			if colBtn.Hovered() {
				colBtn = colBtn.Background(theme.PillHover(u))
				colFg = u.Text
			}
			colBtn.OnClick(func() {
				w.explorerOpen = false
				w.changed()
			}).Children(func() {
				ui.Icon(c, icons.PanelLeftClose).Size(14, 14).TextColor(colFg)
			})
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

// outlineView is the window's navigator: one tree of what this window
// holds — its tabs, and inside them either local panes or, for a client
// tab, the herdr core's terminals — plus the agent list underneath.
//
// One tree, not two: a tab is the top level whatever it holds, so the
// shape of the sidebar never changes under the user. A client tab says
// so with a badge, and everything below that badge belongs to herdr.
func (w *Workspace) outlineView(c *ui.Context, u *ui.Theme) {
	ui.Box(c).Grow(1).Shrink(1).MinHeight(0).FillWidth().Clip().Background(theme.SidebarBg(u)).Children(func() {
		ui.Column(c).Fill().Children(func() {
			w.outlineQuickActions(c, u)
			w.outlineHead(c, u)
			w.outlineFilter(c, u)
			w.navAgentsSplit(c, u, func() { w.navBlocks(c, u) })
			w.outlineFooter(c, u)
			w.sidebarFooter(c, u)
			w.maybeMuxPoll()
		})
	})
}

// outlineQuickActions provides calm Orchbee-style primary actions at the top of
// the left sidebar: New workspace and Search (Ctrl+Shift+P).
func (w *Workspace) outlineQuickActions(c *ui.Context, u *ui.Theme) {
	ui.Column(c).FillWidth().Shrink(0).Padding(8, 10, 2, 10).Gap(4).Children(func() {
		ui.Row(c).FillWidth().Gap(6).Children(func() {
			newWs := ui.Row(c).Grow(1).Height(28).Padding(0, 8).Gap(6).Radius(7).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).
				Background(theme.InputBg(u)).Border(1, theme.CardBorder(u))
			nwCol := u.Text
			if newWs.Hovered() {
				newWs = newWs.Background(theme.PillHover(u))
			}
			newWs.OnClick(func() {
				w.promptNewSpace("")
			}).Children(func() {
				ui.Icon(c, icons.Plus).Size(12, 12).TextColor(u.Accent)
				ui.Text(c, i18n.T("gotta.sidebar.new_workspace")).FontSize(fonts.Scale(fonts.SizeCaption)).
					FontWeight(500).TextColor(nwCol).SingleLine().Ellipsis("…")
			})

			srch := ui.Row(c).Height(28).Padding(0, 9).Gap(5).Radius(7).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).
				Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
				Tooltip(i18n.T("gotta.sidebar.search"))
			if srch.Hovered() {
				srch = srch.Background(theme.PillHover(u))
			}
			srch.OnClick(func() {
				w.OpenPalette()
			}).Children(func() {
				ui.Icon(c, icons.Search).Size(12, 12).TextColor(u.TextMuted)
				ui.Text(c, i18n.T("gotta.sidebar.search")).FontSize(fonts.Scale(fonts.SizeCaption)).
					TextColor(u.TextMuted).SingleLine()
			})
		})
	})
}

// sidebarFooter is the compact 34px workstation strip at the bottom of the
// left sidebar replacing the legacy full-width bottom status bar.
func (w *Workspace) sidebarFooter(c *ui.Context, u *ui.Theme) {
	ui.Box(c).Height(1).FillWidth().Shrink(0).Background(theme.ChromeDivider(u))
	ui.Row(c).Height(34).FillWidth().Shrink(0).Padding(0, 8, 0, 8).Gap(6).
		AlignItems(ui.Center).Background(theme.ChromeBg(u)).Children(func() {
		setBtn := ui.Row(c).Size(24, 24).Radius(6).Justify(ui.Center).AlignItems(ui.Center).
			Cursor(ui.CursorPointer).Tooltip(i18n.T("menu.settings")).Label(i18n.T("menu.settings"))
		setFg := u.TextMuted
		if setBtn.Hovered() {
			setBtn = setBtn.Background(theme.PillHover(u))
			setFg = u.Text
		}
		setBtn.OnClick(func() {
			w.OpenSettingsPage("Appearance")
		}).Children(func() {
			ui.Icon(c, icons.Settings).Size(13, 13).TextColor(setFg)
		})

		localUp, bgCount, remoteHosts, _ := w.daemonStats()
		dotCol := u.TextMuted.Alpha(0.55)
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
		dBtn := ui.Row(c).Height(22).Padding(0, 7).Gap(5).Radius(6).
			AlignItems(ui.Center).Cursor(ui.CursorPointer).Tooltip(i18n.T("gotta.daemon.chip_tip"))
		if dBtn.Hovered() {
			dBtn = dBtn.Background(theme.PillHover(u))
		}
		dBtn.Menu(func(m *ui.Menu) {
			if m.Item(i18n.T("gotta.daemon.new_persistent")).Chosen() {
				w.SpawnDaemonTab("local", "", "", "", nil)
			}
			if m.Item(i18n.T("gotta.daemon.connect_ssh")).Chosen() {
				w.OpenRemoteDaemonDialog()
			}
			if m.Item(i18n.T("gotta.palette.daemon_resume")).Chosen() {
				w.RestoreDaemonResumes("local", "")
			}
		}).Children(func() {
			ui.Box(c).Size(6, 6).Radius(3).Background(dotCol)
			ui.Text(c, chipLabel).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine()
		})

		ui.Spacer(c)

		agBtn := ui.Row(c).Height(22).Padding(0, 8).Radius(6).AlignItems(ui.Center).
			Background(theme.PillActive(u)).Border(1, theme.PillActiveBorder(u)).
			Cursor(ui.CursorPointer).Tooltip(i18n.T("gotta.agent.launch_title"))
		if agBtn.Hovered() {
			agBtn = agBtn.Background(u.Accent.Alpha(0.24))
		}
		agBtn.OnClick(func() {
			w.OpenAgentLaunchDialog()
		}).Children(func() {
			ui.Text(c, i18n.T("gotta.sidebar.new_agent")).FontSize(fonts.Scale(fonts.SizeBadge)).
				FontWeight(600).TextColor(u.Accent).SingleLine()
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
		line, col = w.muxStatus, ui.Hex("#e5c07b")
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
		if t.Pinned {
			w.UnpinTab(i)
		} else {
			w.PinTab(i)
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
