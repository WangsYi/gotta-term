package workspace

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"gotta/internal/editorpane"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/termview"
	"gotta/internal/theme"
)

// Weights and step geometry for the Workspace-First 1–2 level navigator tree
// and Connections tray.
const (
	navWBlock  = 0.0
	navWBorder = 0.0
	navWHead   = 0.0
	navWSpace  = 0.0
	navWTab    = 0.0
	navWPane   = 0.0
	navWActive = 0.12
	navWHover  = 0.055
	navWAgent  = 0.09

	navIndentSpace = 6.0
	navStepMux     = 12.0

	navRowHHead  = 28.0
	navRowHSpace = 28.0
	navRowHTab   = 26.0
	navRowHPane  = 26.0
	navRowHMux   = 24.0
)

func navDefaultTint() ui.Color { return theme.StatusIdle(nil) }
func navTrayTint() ui.Color    { return theme.BadgeTeal(nil) }

// navBadge is the compact environment capsule rendered on the right of a
// tab or pane row.
type navBadge struct {
	label string
	col   ui.Color
}

// navRowState is what a row's background is chosen from: the pointer over
// it, and a drag a drop target on it has just accepted.
type navRowState struct {
	hover bool
	drop  bool
}

// navRowSpec is one tree row: the colour it wears, how far in it sits,
// and what it does.
type navRowSpec struct {
	bg     func(st navRowState) ui.Color
	indent float32
	height float32
	click  func()
	dbl    func()
	menu   func(*ui.Menu)
	tip    string
	prep   func(row ui.Element, st *navRowState)
	build  func(st navRowState)
	// active marks the row the window is looking at; canActive keeps the
	// bar mounted even when inactive so positional element IDs stay stable.
	active    bool
	canActive bool
	accent    ui.Color
}

const navActiveWash = 0.05

// navRow draws one row of the navigator tree, keeping trailing padding clear of
// the scrollbar and measuring hover before building child controls.
func navRow(c *ui.Context, s navRowSpec) {
	row := ui.Row(c).FillWidth().Height(s.height).Padding(0, 6).PaddingEnd(18).Gap(6).
		PaddingStart(s.indent).AlignItems(ui.Center)
	if s.click != nil || s.dbl != nil {
		row = row.Cursor(ui.CursorPointer)
	}
	if s.tip != "" {
		row = row.Tooltip(s.tip)
	}
	var st navRowState
	if s.prep != nil {
		s.prep(row, &st)
	}
	st.hover = row.Hovered()
	dbl := s.dbl != nil && row.DoubleClicked()
	row = row.Background(row.AnimateColor("bg", s.bg(st), animHover))
	if s.click != nil {
		row.OnClick(s.click)
	}
	if dbl {
		s.dbl()
	}
	if s.menu != nil {
		row.ContextMenu(s.menu)
	}
	row.Children(func() {
		if s.canActive {
			col := ui.Transparent
			if s.active {
				col = s.accent
			}
			h := s.height - 6
			if h < 4 {
				h = 4
			}
			bar := ui.Box(c).Width(3).Height(h).Radius(2)
			bar.Background(bar.AnimateColor("bar", col, animHover))
		}
		s.build(st)
	})
}

// navBlocks draws the top Connections tray (when herdr sources exist) followed
// by the Workspaces section head and either a 1-level flat tab list or 2-level
// Edge-style colored space groups.
func (w *Workspace) navBlocks(c *ui.Context, u *ui.Theme) {
	q := w.outlineQ()
	vis := w.navVisibleSpaces(q)
	tint := navDefaultTint()
	flat := len(vis) == 1 && vis[0].ID == localSpaceID && vis[0].Color == ""
	if len(vis) > 0 || q == "" {
		wsKey := "section:workspaces"
		wsOpen := w.foldOpen(wsKey, true)
		totalTabs, totalPanes := 0, 0
		for _, sp := range vis {
			for _, idx := range w.spaceTabs(sp.Key) {
				totalTabs++
				if t := w.Tabs[idx]; t != nil {
					totalPanes += len(t.Leaves())
				}
			}
		}
		chipCount := len(vis)
		if flat {
			chipCount = totalTabs
		}
		tip := ""
		if len(vis) > 0 {
			tip = i18n.T("gotta.nav.counts", len(vis), totalTabs, totalPanes)
		}
		ui.Box(c).FillWidth().Padding(4, 6, 0, 6).Children(func() {
			ui.Box(c).FillWidth().Radius(6).Clip().Children(func() {
				navRow(c, navRowSpec{
					height: navRowHHead,
					indent: 1,
					tip:    tip,
					bg: func(st navRowState) ui.Color {
						if st.hover {
							return tint.Alpha(navWHover)
						}
						return ui.Transparent
					},
					click: func() { w.toggleOutlineFold(wsKey, true) },
					menu:  func(m *ui.Menu) { w.newSpaceOn(m, "", false) },
					build: func(st navRowState) {
						navCaret(c, u, wsOpen, func() { w.toggleOutlineFold(wsKey, true) })
						ui.Text(c, i18n.T("gotta.nav.workspaces")).FontSize(fonts.Scale(fonts.SizeCaption)).
							FontWeight(700).LetterSpacing(.4).TextColor(tint).SingleLine().Width(136)
						ui.Spacer(c)
						if chipCount > 0 && !st.hover {
							navCountChip(c, u, tint, chipCount, false, "")
						}
						navActionSlot(c, u, st.hover, "+", i18n.T("gotta.space.new_space"), func() {
							w.promptNewSpace("")
						})
					},
				})
			})
		})
		if wsOpen && len(vis) > 0 {
			if flat {
				sp := vis[0]
				spMatch := q == "" || outlineHit(q, sp.Name, sp.Folder)
				ui.Box(c).FillWidth().Padding(2, 6).Children(func() {
					ui.Column(c).FillWidth().Radius(7).Clip().
						Children(func() {
							for _, idx := range w.spaceTabs(sp.Key) {
								if !spMatch && !w.navTabHit(idx, w.Tabs[idx], q) {
									continue
								}
								subQ := q
								if spMatch {
									subQ = ""
								}
								w.navTab(c, u, tint, idx, subQ, navIndentSpace)
							}
						})
				})
			} else {
				for _, sp := range vis {
					spTint := w.navGroupTint(tint, sp)
					ui.Box(c).FillWidth().Padding(2, 6).Children(func() {
						ui.Column(c).FillWidth().Radius(7).Clip().
							Children(func() {
								w.navSpace(c, u, spTint, sp, navIndentSpace)
							})
					})
				}
			}
		}
	}
	if q != "" && !w.navAnyHit(q) {
		w.outlineHint(c, u, i18n.T("gotta.outline.no_match"))
	}
	w.navDaemon(c, u)
}

// navAnyHit reports whether the filter matches any visible space, tab, pane, or daemon entry.
func (w *Workspace) navAnyHit(q string) bool {
	if len(w.navVisibleSpaces(q)) > 0 {
		return true
	}
	if w.daemon != nil {
		for host, snap := range w.daemon.snaps {
			for _, p := range snap.Panes {
				if outlineHit(q, host, p.ID, p.Label, p.Title, p.Cwd) {
					return true
				}
			}
			for _, r := range snap.Resumes {
				if outlineHit(q, host, r.Label, r.Cwd) {
					return true
				}
			}
		}
	}
	return false
}

// navSpace renders one workspace group header and its tabs.
func (w *Workspace) navSpace(c *ui.Context, u *ui.Theme, tint ui.Color, sp WSpace, indent float32) {
	cur := sp.Key == w.curSpaceKey()
	open := w.foldOpen("space:"+sp.Key, cur)
	tabs := w.spaceTabs(sp.Key)
	tint = w.navGroupTint(tint, sp)
	tabOK, paneOK := w.spaceDropOK(sp)
	q := w.outlineQ()
	tip := ""
	if sp.Folder != "" {
		tip = sp.Folder
	}
	navRow(c, navRowSpec{
		height: navRowHSpace,
		indent: indent,
		tip:    tip,
		click: func() {
			w.enterSpace(sp.Key)
		},
		menu: func(m *ui.Menu) { w.spaceRowMenu(m, sp) },
		bg: func(s navRowState) ui.Color {
			a := float32(navWSpace)
			switch {
			case s.drop:
				a += navWActive + 0.06
			case cur:
				a += navWActive + navActiveWash
			case s.hover:
				a += navWHover
			}
			return tint.Alpha(a)
		},
		prep: func(row ui.Element, st *navRowState) {
			if from, ok := ui.Drop[int](row); ok {
				w.dropTabOnSpace(from, sp)
			}
			if src, ok := ui.Drop[*PaneNode](row); ok {
				w.movePaneToSpace(src, sp)
			}
			_, tabOver := ui.DragOver[int](row)
			_, paneOver := ui.DragOver[*PaneNode](row)
			st.drop = (tabOver && tabOK) || (paneOver && paneOK)
		},
		build: func(st navRowState) {
			hover := st.hover
			if sp.Color != "" {
				ui.Box(c).Size(3, 14).Radius(2).Background(tint)
			}
			navCaret(c, u, open, func() { w.toggleOutlineFold("space:"+sp.Key, cur) })
			name := ui.Text(c, sp.Name).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(600).
				SingleLine().Ellipsis("…").Grow(1).Shrink(0.2).MinWidth(64)
			if cur {
				name = name.TextColor(u.Text)
			} else {
				name = name.TextColor(u.Text.Alpha(0.92))
			}
			w.outlineSpaceCount(c, u, tint, len(tabs), cur)
			navActionSlot(c, u, hover, "+", i18n.T("gotta.space.new_tab"), func() { w.newTabInSpace(sp) })
			if sp.ID != localSpaceID {
				navActionSlot(c, u, hover, "×", i18n.T("gotta.space.close"), func() { w.confirmCloseSpace(sp) })
			}
		},
	})
	if !open {
		return
	}
	spMatch := q == "" || outlineHit(q, sp.Name, sp.Folder)
	subQ := q
	if spMatch {
		subQ = ""
	}
	for _, i := range tabs {
		if !spMatch && !w.navTabHit(i, w.Tabs[i], q) {
			continue
		}
		w.navTab(c, u, tint, i, subQ, indent+navStepMux)
	}
}

// navGroupTint is a space's colour: its own when it wears one, else the fallback tint.
func (w *Workspace) navGroupTint(fallback ui.Color, sp WSpace) ui.Color {
	if sp.Color == "" {
		return fallback
	}
	return w.colorFor(sp.Color)
}

// navLinkState is kept empty when no external link is active.
func (w *Workspace) navLinkState(string) string { return "" }

// tabSingleLeaf returns the sole leaf when t holds one pane with no mux children.
func (w *Workspace) tabSingleLeaf(t *Tab) *PaneNode {
	if t == nil {
		return nil
	}
	leaves := t.Leaves()
	if len(leaves) != 1 {
		return nil
	}
	sole := leaves[0]
	if st := w.muxStates[sole]; st != nil && len(st.Children) > 0 {
		return nil
	}
	return sole
}

// tabIsMixed reports whether a multi-pane tab mixes environments so local
// leaves receive an explicit "local" badge beside remote leaves.
func (w *Workspace) tabIsMixed(u *ui.Theme, t *Tab) bool {
	if t == nil {
		return false
	}
	leaves := t.Leaves()
	if len(leaves) < 2 {
		return false
	}
	for _, n := range leaves {
		if w.paneEnvBadge(u, n, false).label != "" {
			return true
		}
	}
	return false
}

func (w *Workspace) paneEnvBadge(u *ui.Theme, n *PaneNode, showLocal bool) navBadge {
	if n == nil || n.Leaf == nil {
		return navBadge{}
	}
	if _, ok := n.Leaf.(*editorpane.Pane); ok {
		return navBadge{label: i18n.T("gotta.nav.badge_editor"), col: theme.StatusBlocked(u)}
	}
	if tp, ok := n.Leaf.(*termview.Pane); ok && tp.Sess != nil {
		if tp.Sess.SSHHost != "" {
			return navBadge{label: "ssh:" + tp.Sess.SSHHost, col: theme.BadgeTeal(u)}
		}
		if sh := tp.Sess.ShellID(); strings.HasPrefix(sh, "wsl:") {
			distro := strings.TrimPrefix(sh, "wsl:")
			if distro == "" {
				return navBadge{label: "WSL", col: theme.StatusWorking(u)}
			}
			return navBadge{label: "WSL:" + distro, col: theme.StatusWorking(u)}
		}
	}
	if showLocal {
		return navBadge{label: i18n.T("gotta.nav.badge_local"), col: u.TextMuted}
	}
	return navBadge{}
}

func navEnvBadge(c *ui.Context, b navBadge) {
	if b.label == "" {
		return
	}
	shrink := float32(0)
	long := len([]rune(b.label)) > 8
	if long {
		shrink = 3
	}
	ui.Row(c).Height(18).Padding(0, 5).Radius(4).
		Justify(ui.Center).AlignItems(ui.Center).
		Background(b.col.Alpha(0.14)).Border(1, b.col.Alpha(0.28)).
		Shrink(shrink).Children(func() {
		lbl := ui.Text(c, b.label).FontSize(fonts.Scale(fonts.SizeBadge)).
			FontWeight(500).TextColor(b.col).SingleLine()
		if long {
			lbl.MaxWidth(84).Ellipsis("…")
		}
	})
}

// navTab draws a merged single-pane row when sole != nil, or an expandable split
// tab row with its child pane rows below.
func (w *Workspace) navTab(c *ui.Context, u *ui.Theme, tint ui.Color, i int, q string, indent float32) {
	if i < 0 || i >= len(w.Tabs) {
		return
	}
	t := w.Tabs[i]
	if t == nil {
		return
	}
	active := i == w.Active
	title := w.navTabTitle(t, i)

	if sole := w.tabSingleLeaf(t); sole != nil {
		focused := active && sole == t.Focused
		a := w.navAgentFor(t, sole)
		badge := w.paneEnvBadge(u, sole, false)
		tip := ""
		if a != nil {
			tip = navAgentTooltip(a.name, a.state, "", a.msg)
		}
		navRow(c, navRowSpec{
			height: navRowHTab,
			indent: indent,
			tip:    tip,
			click: func() {
				w.Activate(i)
				t.Focused = sole
				sole.hnd.Focus(c)
				w.changed()
			},
			dbl:       func() { w.editTabName(t) },
			menu:      func(m *ui.Menu) { w.outlineTabMenu(m, i, t) },
			active:    focused,
			canActive: true,
			accent:    u.Text.Alpha(0.85),
			bg: func(s navRowState) ui.Color {
				if a != nil {
					col := navAgentColorFor(u, a.state)
					switch {
					case active && s.hover:
						return col.Alpha(navWAgent + navActiveWash + navWHover*0.4)
					case active:
						return col.Alpha(navWAgent + navActiveWash)
					case s.hover:
						return col.Alpha(navWAgent + navWHover*0.5)
					}
					return col.Alpha(navWAgent)
				}
				al := float32(navWTab)
				if active {
					al += navWActive + navActiveWash
				} else if s.hover {
					al += navWHover
				}
				return tint.Alpha(al)
			},
			build: func(st navRowState) {
				col := u.Text.Alpha(0.9)
				if active {
					col = u.Text
				}
				if a != nil {
					agCol := navAgentColorFor(u, a.state)
					if !active {
						agCol = agCol.Alpha(0.75)
					}
					rowTitle := agentLeafSessionTitle(t, sole)
					if rowTitle == "" {
						rowTitle = navAgentTitle(a.msg, title, a.name)
					}
					navAgentIcon(c, a.name, rowTitle, 14, agCol)
					ui.Text(c, rowTitle).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(600).
						TextColor(agCol).SingleLine().Ellipsis("…").Grow(1).Shrink(0.2).MinWidth(64)
				} else {
					if _, isEd := sole.Leaf.(*editorpane.Pane); isEd {
						ui.Icon(c, icons.File).Size(13, 13).TextColor(badge.col)
					} else if sole.Leaf != nil {
						ui.Icon(c, icons.Terminal).Size(13, 13).TextColor(col.Alpha(0.72))
					}
					ui.Text(c, title).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(600).TextColor(col).
						SingleLine().Ellipsis("…").Grow(1).Shrink(0.2).MinWidth(64)
				}
				if a != nil && a.state != "" {
					stLbl := agentStateLabel(a.state)
					if stLbl == "" {
						stLbl = a.state
					}
					ui.Text(c, stLbl).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(navAgentColorFor(u, a.state)).
						SingleLine().Shrink(3)
				}
				navEnvBadge(c, badge)
				navDaemonLabelPill(c, sole.DaemonLabel)
				navActionSlot(c, u, st.hover, "+", i18n.T("gotta.outline.new_terminal"), func() {
					w.Activate(i)
					t.Focused = sole
					_ = t.Split(w, DirH, true)
				})
				navActionSlot(c, u, st.hover, "×", i18n.T("gotta.outline.close_tab"), func() {
					w.RequestCloseTab(i)
				})
			},
		})
		return
	}

	open := !w.outlineCollapsed[t]
	leaves := t.Leaves()
	mixed := w.tabIsMixed(u, t)
	navRow(c, navRowSpec{
		height: navRowHTab,
		indent: indent,
		click: func() {
			w.Activate(i)
		},
		dbl:  func() { w.editTabName(t) },
		menu: func(m *ui.Menu) { w.outlineTabMenu(m, i, t) },
		bg: func(s navRowState) ui.Color {
			a := float32(navWTab)
			if active {
				a += navWActive + navActiveWash
			} else if s.hover {
				a += navWHover
			}
			return tint.Alpha(a)
		},
		build: func(st navRowState) {
			hover := st.hover
			col := u.Text.Alpha(0.9)
			if active {
				col = u.Text
			}
			navCaret(c, u, open, func() {
				if w.outlineCollapsed == nil {
					w.outlineCollapsed = map[*Tab]bool{}
				}
				w.outlineCollapsed[t] = open
				w.changed()
			})
			ui.Text(c, title).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(600).TextColor(col).
				SingleLine().Ellipsis("…").Grow(1).Shrink(0.2).MinWidth(64)
			if n := len(leaves); n > 1 {
				navCountChip(c, u, tint, n, active, i18n.T("gotta.outline.tab_panes", n))
			}
			if word := w.navTabState(t); word != "" {
				stLbl := agentStateLabel(word)
				if stLbl == "" {
					stLbl = word
				}
				ui.Text(c, stLbl).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(navAgentColorFor(u, word)).SingleLine().
					Shrink(3)
			}
			navActionSlot(c, u, hover, "+", i18n.T("gotta.outline.new_terminal"), func() {
				w.Activate(i)
				_ = t.Split(w, DirH, true)
			})
			navActionSlot(c, u, hover, "×", i18n.T("gotta.outline.close_tab"), func() {
				w.RequestCloseTab(i)
			})
		},
	})
	if !open {
		return
	}
	if q != "" && outlineHit(q, title) {
		q = ""
	}
	for _, n := range leaves {
		if q != "" && !w.navPaneHit(t, n, q) {
			continue
		}
		w.navPane(c, u, tint, i, t, n, mixed, indent+navStepMux)
	}
}

func (w *Workspace) navTabHit(i int, t *Tab, q string) bool {
	if q == "" {
		return true
	}
	if outlineHit(q, w.navTabTitle(t, i)) {
		return true
	}
	for _, n := range t.Leaves() {
		if w.navPaneHit(t, n, q) {
			return true
		}
	}
	return false
}

// navTabTitle is a tab's name in the tree: its own title, or its index label.
func (w *Workspace) navTabTitle(t *Tab, i int) string {
	if t != nil {
		if title := t.Title(); title != "" {
			return title
		}
	}
	return i18n.T("gotta.outline.tab_n", i+1)
}

// navPaneHit reports whether the filter reaches a pane: its label, its env
// badge, or the agent running in it and what that agent says.
func (w *Workspace) navPaneHit(t *Tab, n *PaneNode, q string) bool {
	if outlineHit(q, n.paneLabel(), w.paneEnvBadge(&ui.Theme{}, n, false).label) {
		return true
	}
	a := w.navAgentFor(t, n)
	return a != nil && outlineHit(q, a.name, a.state, a.msg)
}

// navPane renders one leaf row inside an expanded split or mux tab.
func (w *Workspace) navPane(c *ui.Context, u *ui.Theme, tint ui.Color, ti int, t *Tab, n *PaneNode, mixed bool, indent float32) {
	focused := ti == w.Active && n == t.Focused
	a := w.navAgentFor(t, n)
	st := w.muxStates[n]
	hasMux := st != nil && len(st.Children) > 0
	dim := ti != w.Active
	var tip string
	if a != nil {
		tip = navAgentTooltip(a.name, a.state, "", a.msg)
	}
	badge := w.paneEnvBadge(u, n, mixed)
	navRow(c, navRowSpec{
		height: navRowHPane,
		indent: indent,
		tip:    tip,
		click: func() {
			w.Activate(ti)
			t.Focused = n
			n.hnd.Focus(c)
			w.changed()
		},
		menu:      func(m *ui.Menu) { w.navPaneMenu(m, ti, t, n) },
		active:    focused,
		canActive: true,
		accent:    u.Text.Alpha(0.85),
		bg: func(s navRowState) ui.Color {
			if a != nil && !dim {
				col := navAgentColorFor(u, a.state)
				switch {
				case focused:
					return col.Alpha(navWAgent + navActiveWash)
				case s.hover:
					return col.Alpha(navWAgent + navWHover*0.6)
				}
				return col.Alpha(navWAgent)
			}
			switch {
			case focused:
				return tint.Alpha(navWPane + navWActive + navActiveWash)
			case s.hover:
				return tint.Alpha(navWPane + navWHover)
			}
			return tint.Alpha(navWPane)
		},
		build: func(st navRowState) {
			hover := st.hover
			if hasMux {
				navCaret(c, u, !w.muxCollapsed[n], func() {
					if w.muxCollapsed == nil {
						w.muxCollapsed = map[*PaneNode]bool{}
					}
					w.muxCollapsed[n] = !w.muxCollapsed[n]
					w.changed()
				})
			}
			titleCol := u.Text
			switch {
			case dim:
				titleCol = u.TextMuted.Alpha(0.62)
			case !focused:
				titleCol = u.Text.Alpha(0.9)
			}
			if a != nil {
				col := navAgentColorFor(u, a.state)
				if dim {
					col = col.Alpha(0.62)
				}
				title := agentLeafSessionTitle(t, n)
				if title == "" {
					title = navAgentTitle(a.msg, n.paneLabel(), a.name)
				}
				navAgentIcon(c, a.name, title, 14, col)
				ui.Text(c, title).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(500).
					TextColor(col).SingleLine().Ellipsis("…").Grow(1).
					Shrink(0.2).MinWidth(48)
				if a.state != "" {
					stLbl := agentStateLabel(a.state)
					if stLbl == "" {
						stLbl = a.state
					}
					ui.Text(c, stLbl).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(navAgentColorFor(u, a.state)).
						SingleLine().Shrink(3)
				}
				navEnvBadge(c, badge)
				navDaemonLabelPill(c, n.DaemonLabel)
				navActionSlot(c, u, hover, "×", i18n.T("gotta.outline.close_pane"), func() {
					w.requestClosePane(t, n)
				})
				return
			}
			ui.Text(c, n.paneLabel()).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(titleCol).SingleLine().
				Ellipsis("…").Grow(1).Shrink(0.2).MinWidth(64)
			navEnvBadge(c, badge)
			navDaemonLabelPill(c, n.DaemonLabel)
			navActionSlot(c, u, hover, "×", i18n.T("gotta.outline.close_pane"), func() {
				w.requestClosePane(t, n)
			})
		},
	})
	if !hasMux || w.muxCollapsed[n] {
		return
	}
	for _, ch := range st.Children {
		w.navMuxChild(c, u, tint, ti, t, n, st, ch, indent+navStepMux)
	}
}

func navActionIcon(c *ui.Context, u *ui.Theme, icon *ui.SVG, tip string, on func()) {
	b := ui.Row(c).Size(20, 20).Justify(ui.Center).AlignItems(ui.Center).Radius(3).
		Cursor(ui.CursorPointer).Tooltip(tip).Label(tip)
	if b.Hovered() {
		b = b.Background(u.Background.Alpha(0.5))
	}
	b.OnClick(on).Children(func() {
		ui.Icon(c, icon).Size(12, 12).TextColor(u.TextMuted)
	})
}

// navPaneMenu is a pane's context menu in the sidebar.
func (w *Workspace) navPaneMenu(m *ui.Menu, ti int, t *Tab, n *PaneNode) {
	if m.Item(i18n.T("terminal.menu.split_pane_right")).Chosen() {
		w.Activate(ti)
		t.Focused = n
		_ = t.Split(w, DirH, true)
	}
	if m.Item(i18n.T("terminal.menu.split_pane_down")).Chosen() {
		w.Activate(ti)
		t.Focused = n
		_ = t.Split(w, DirV, true)
	}
	w.splitEnvMenu(m, t, n)
	if n != nil && n.DaemonPaneID != "" {
		m.Separator()
		if m.Item(i18n.T("gotta.daemon.set_label")).Chosen() {
			w.PromptPaneLabel(t, n)
		}
		if m.Item(i18n.T("gotta.daemon.detach")).Chosen() {
			w.post(func() { w.DetachPaneToBackground(t, n) })
		}
	}
	m.Separator()
	if m.Item(i18n.T("gotta.outline.close_pane")).Chosen() {
		w.requestClosePane(t, n)
	}
}

// navMuxChild is one row of a pane's multiplexer sub-tree — a tmux
// window, a herdr pane, an agent inside one — and jumps to it.
func (w *Workspace) navMuxChild(c *ui.Context, u *ui.Theme, tint ui.Color, ti int, t *Tab, n *PaneNode, st *muxState, ch muxChild, indent float32) {
	depth := ch.Depth
	if depth < 1 {
		depth = 1
	}
	isAgent := ch.Kind == "agent" || ch.Agent != ""
	agentName := muxAgentDisplayName(ch)
	tip := ch.Msg
	if isAgent {
		tip = navAgentTooltip(agentName, ch.State, "", ch.Msg)
	}
	navRow(c, navRowSpec{
		height: navRowHMux,
		indent: indent + float32(depth-1)*navStepMux,
		tip:    tip,
		bg: func(s navRowState) ui.Color {
			a := float32(navWPane) * 0.7
			switch {
			case ch.Focused:
				a += navWActive
			case s.hover:
				a += navWHover
			}
			return tint.Alpha(a)
		},
		click: func() {
			if ch.ID == "" && ch.TabID == "" {
				return
			}
			w.muxJump(c, ti, t, n, st, ch)
		},
		build: func(st navRowState) {
			col := u.TextMuted
			switch {
			case ch.State != "":
				col = navAgentColorFor(u, ch.State)
			case ch.Focused, st.hover:
				col = u.Text
			}
			if isAgent {
				title := navAgentTitle(ch.Msg, ch.Label, agentName)
				navAgentIcon(c, agentName, title, 13, col)
				ui.Text(c, title).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(500).TextColor(col).
					SingleLine().Ellipsis("…").Grow(1).Shrink(0.2).MinWidth(48)
				return
			}
			ui.Text(c, ch.Label).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(col).SingleLine().
				Ellipsis("…").Grow(1)
		},
	})
}

// navCaret is the tree's only fold affordance: a chevron glyph, not an
// icon, so it never collides with the + / × action glyphs on the row's
// right. It is its own hit target, so folding never selects the row it
// sits on.
func navCaret(c *ui.Context, u *ui.Theme, open bool, on func()) {
	btn := ui.Row(c).Size(16, 20).Justify(ui.Center).AlignItems(ui.Center).
		Cursor(ui.CursorPointer)
	btn.HandleInput(func(ev ui.InputEvent) bool {
		switch ev.Kind {
		case ui.InputPointerDown:
			return true
		case ui.InputPointerUp:
			on()
			return true
		}
		return false
	}).Children(func() {
		animChevron(c, open, 10, u.TextMuted.Alpha(0.85))
	})
}

// navAction is a row's hover action: one character and a tooltip. The
// icons are gone from the tree, so the ＋ and × a row offers on hover are
// text too — labelled, so a tester (and a screen reader) still knows what
// they are.
func navAction(c *ui.Context, u *ui.Theme, glyph, tip string, on func()) {
	b := ui.Row(c).Size(20, 20).Justify(ui.Center).AlignItems(ui.Center).Radius(3).
		Cursor(ui.CursorPointer).Tooltip(tip).Label(tip)
	if b.Hovered() {
		b = b.Background(theme.PillHover(u))
	}
	b.OnClick(on).Children(func() {
		ui.Text(c, glyph).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted).TextAlign(ui.Center)
	})
}

// navActionSlot mounts a hover row action unconditionally so sibling positional
// element IDs never shift when the pointer enters or leaves a row.
func navActionSlot(c *ui.Context, u *ui.Theme, visible bool, glyph, tip string, on func()) {
	alpha := float32(0)
	if visible {
		alpha = 1
	}
	b := ui.Row(c).Size(20, 20).Justify(ui.Center).AlignItems(ui.Center).Radius(3).
		Shrink(0).Opacity(alpha)
	if visible {
		b = b.Cursor(ui.CursorPointer).Tooltip(tip).Label(tip)
		if b.Hovered() {
			b = b.Background(theme.PillHover(u))
		}
		b.OnClick(on)
	}
	b.Children(func() {
		ui.Text(c, glyph).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted).TextAlign(ui.Center)
	})
}

// navActionIconSlot mounts an SVG icon hover action unconditionally to keep
// sibling positional element IDs stable across hover transitions.
func navActionIconSlot(c *ui.Context, u *ui.Theme, visible bool, ic *ui.SVG, fg ui.Color, tip string, on func()) {
	alpha := float32(0)
	if visible {
		alpha = 1
	}
	b := ui.Row(c).Size(20, 20).Justify(ui.Center).AlignItems(ui.Center).Radius(4).
		Shrink(0).Opacity(alpha)
	if visible {
		b = b.Cursor(ui.CursorPointer).Tooltip(tip).Label(tip)
		if b.Hovered() {
			b = b.Background(theme.PillHover(u))
		}
		b.OnClick(on)
	}
	b.Children(func() {
		ui.Icon(c, ic).Size(11, 11).TextColor(fg)
	})
}

// navAgent is the agent that has taken a pane over, as the tree shows it:
// who, what state, and what they said.
type navAgent struct {
	name  string // claude, codex, …
	state string // working, blocked, done, error, idle ("" when unknown)
	msg   string // the agent's own note about the work
	// told marks an agent that said this about itself — in its core's
	// record or with the status protocol — rather than one recognised from
	// its screen. The list puts the told rows first; a name read off pixels
	// is a guess, and a guess should not outrank a statement.
	told bool
}

// navAgentColorFor returns an agent's semantic state color derived from u.
func navAgentColorFor(u *ui.Theme, state string) ui.Color {
	switch state {
	case "working":
		return theme.StatusWorking(u)
	case "blocked":
		return theme.StatusBlocked(u)
	case "done":
		return theme.StatusDone(u)
	case "error":
		return theme.StatusError(u)
	case "idle":
		return theme.StatusIdle(u)
	}
	return theme.StatusIdle(u).Alpha(0.75)
}

// navAgentColor is kept for callers without a theme handle (defaults to dark).
func navAgentColor(state string) ui.Color {
	return navAgentColorFor(nil, state)
}

// navAgentFor reports the agent a pane is running, nil when the pane is
// still a plain shell.
func (w *Workspace) navAgentFor(t *Tab, n *PaneNode) *navAgent {
	if n != nil {
		if ap, ok := n.Leaf.(*AgentSessionPane); ok {
			return ap.NavAgent()
		}
	}
	if st := w.muxStates[n]; st != nil {
		for _, ch := range st.Children {
			if ch.Kind == "agent" && ch.State != "" {
				return &navAgent{name: ch.Label, state: ch.State, msg: ch.Msg, told: true}
			}
		}
	}
	if a, ok := toldAgent(w.paneTold[n], w.paneRule[n].Agent); ok {
		if a.msg == "" {
			a.msg = w.paneTask[n]
		}
		return a
	}
	if h, ok := w.paneRule[n]; ok {
		state := h.State
		if state == "unknown" {
			state = ""
		}
		return &navAgent{name: h.Agent, state: state, msg: w.paneTask[n]}
	}
	return nil
}

func muxAgentDisplayName(ch muxChild) string {
	if ch.Agent != "" {
		return ch.Agent
	}
	if ch.ID != "" && ch.ID != ch.PaneID {
		return ch.ID
	}
	return ch.Label
}

// navTabState is the state a tab speaks for: its most urgent agent's, or
// "" when no pane in the tab runs one. blocked outranks working outranks
// everything else — the state that needs a person is the one worth seeing
// from a folded row.
func (w *Workspace) navTabState(t *Tab) string {
	if t == nil {
		return ""
	}
	best := ""
	rank := func(state string) int {
		switch state {
		case "blocked":
			return 0
		case "error":
			return 1
		case "working":
			return 2
		case "done":
			return 3
		}
		return 4
	}
	for _, pn := range t.Leaves() {
		a := w.navAgentFor(t, pn)
		if a == nil || a.state == "" {
			continue
		}
		if best == "" || rank(a.state) < rank(best) {
			best = a.state
		}
	}
	return best
}

// navSpaceHit reports whether the filter reaches a space: its own name or
// folder, one of its tabs, or a pane under them — a hit three levels down
// still needs its path on screen.
func (w *Workspace) navSpaceHit(q string, sp WSpace) bool {
	if outlineHit(q, sp.Name, sp.Folder) {
		return true
	}
	for _, i := range w.spaceTabs(sp.Key) {
		t := w.Tabs[i]
		if t == nil {
			continue
		}
		if outlineHit(q, w.navTabTitle(t, i)) {
			return true
		}
		for _, n := range t.Leaves() {
			if w.navPaneHit(t, n, q) {
				return true
			}
		}
	}
	return false
}
