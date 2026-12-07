package workspace

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"gotta/internal/editorpane"
	"gotta/internal/fonts"
	"gotta/internal/hc"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/termview"
)

// Weights and step geometry for the Workspace-First 1–2 level navigator tree
// and Connections tray.
const (
	navWBlock  = 0.015
	navWBorder = 0.045
	navWHead   = 0.04
	navWSpace  = 0.015
	navWTab    = 0.0
	navWPane   = 0.0
	navWActive = 0.14
	navWHover  = 0.045
	navWAgent  = 0.09

	navIndentSpace = 6.0
	navStepMux     = 12.0

	navRowHHead  = 28.0
	navRowHSpace = 28.0
	navRowHTab   = 26.0
	navRowHPane  = 26.0
	navRowHMux   = 24.0
)

func navDefaultTint() ui.Color { return ui.Hex("#8a94a2") }
func navTrayTint() ui.Color    { return ui.Hex("#9b7ee0") }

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
	row = row.Background(s.bg(st))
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
			ui.Box(c).Width(3).Height(h).Radius(2).Background(col)
		}
		s.build(st)
	})
}

// navBlocks draws the top Connections tray (when herdr sources exist) followed
// by the Workspaces section head and either a 1-level flat tab list or 2-level
// Edge-style colored space groups.
func (w *Workspace) navBlocks(c *ui.Context, u *ui.Theme) {
	q := w.outlineQ()
	trayShown := w.navConnectionsTray(c, u, q)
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
						if st.hover {
							navAction(c, u, "+", i18n.T("gotta.space.new_space"), func() {
								w.promptNewSpace("")
							})
						} else if chipCount > 0 {
							navCountChip(c, u, tint, chipCount, false, "")
						}
					},
				})
			})
		})
		if wsOpen && len(vis) > 0 {
			if flat {
				sp := vis[0]
				spMatch := q == "" || outlineHit(q, sp.Name, sp.Folder)
				ui.Box(c).FillWidth().Padding(3, 6).Children(func() {
					ui.Column(c).FillWidth().Radius(7).Clip().
						Background(tint.Alpha(navWBlock)).
						Border(1, tint.Alpha(navWBorder)).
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
					ui.Box(c).FillWidth().Padding(3, 6).Children(func() {
						ui.Column(c).FillWidth().Radius(7).Clip().
							Background(spTint.Alpha(navWBlock)).
							Border(1, spTint.Alpha(navWBorder)).
							Children(func() {
								w.navSpace(c, u, spTint, sp, navIndentSpace)
							})
					})
				}
			}
		}
	}
	if w.srcErr != "" {
		w.outlineHint(c, u, w.srcErr)
		return
	}
	if q != "" && !trayShown && !w.navAnyHit(q) {
		w.outlineHint(c, u, i18n.T("gotta.outline.no_match"))
	}
}

// navConnectionsTray renders the collapsible top card for herdr cores (online,
// connecting, or offline) plus expandable unmounted background terminals.
func (w *Workspace) navConnectionsTray(c *ui.Context, u *ui.Theme, q string) bool {
	srcs := w.herdrSources()
	if len(srcs) == 0 {
		return false
	}
	var show []*herdrSource
	for _, src := range srcs {
		hit := q == "" || outlineHit(q, src.Name(), src.Key())
		if !hit {
			for _, term := range w.unmountedSourceTerms(src) {
				if outlineHit(q, term.DisplayName(), term.AgentName(), term.StatusMsg()) {
					hit = true
					break
				}
			}
		}
		if hit {
			show = append(show, src)
		}
	}
	if len(show) == 0 {
		return false
	}
	tint := navTrayTint()
	trayKey := "tray:connections"
	folded := !w.foldOpen(trayKey, true)
	ui.Box(c).FillWidth().Padding(3, 6).Children(func() {
		ui.Column(c).FillWidth().Radius(7).Clip().
			Background(tint.Alpha(navWBlock)).
			Border(1, tint.Alpha(navWBorder)).
			Children(func() {
				navRow(c, navRowSpec{
					height: navRowHHead,
					bg:     func(navRowState) ui.Color { return tint.Alpha(navWHead) },
					click:  func() { w.toggleOutlineFold(trayKey, true) },
					build: func(navRowState) {
						navCaret(c, u, !folded, func() { w.toggleOutlineFold(trayKey, true) })
						ui.Text(c, i18n.T("gotta.nav.connections")).FontSize(fonts.Scale(fonts.SizeCaption)).
							FontWeight(700).LetterSpacing(.4).TextColor(tint).SingleLine().Width(136)
						ui.Spacer(c)
						navCountChip(c, u, tint, len(srcs), false, "")
					},
				})
				if folded {
					return
				}
				for _, src := range show {
					w.navConnectionRow(c, u, tint, src, q)
				}
			})
	})
	return true
}

func (w *Workspace) navConnectionRow(c *ui.Context, u *ui.Theme, tint ui.Color, src *herdrSource, q string) {
	if src == nil {
		return
	}
	status := src.Status()
	orphans := w.unmountedSourceTerms(src)
	orphKey := "tray-orphans:" + src.Key()
	srcMatch := q == "" || outlineHit(q, src.Name(), src.Key())
	orphOpen := w.foldOpen(orphKey, false)
	if !srcMatch && len(orphans) > 0 {
		orphOpen = true
	}
	dotCol := ui.Hex("#e05561")
	nameCol := ui.Hex("#e05561")
	switch status {
	case SourceOnline:
		dotCol = ui.Hex("#52b788")
		nameCol = u.Text.Alpha(0.92)
	case SourceConnecting:
		dotCol = ui.Hex("#e5c07b")
		nameCol = u.Text.Alpha(0.85)
	}
	navRow(c, navRowSpec{
		height: navRowHTab,
		indent: navIndentSpace,
		bg: func(s navRowState) ui.Color {
			if s.hover {
				return tint.Alpha(navWHover)
			}
			return tint.Alpha(navWTab)
		},
		click: func() {
			switch status {
			case SourceOffline:
				w.hcDialSourceWith(src.opts, src.Name(), "", false)
			case SourceOnline:
				if !w.focusFirstSourcePane(src) && len(orphans) > 0 {
					w.toggleOutlineFold(orphKey, false)
				}
			}
		},
		menu: func(m *ui.Menu) { w.navConnectionMenu(m, src, orphans) },
		build: func(st navRowState) {
			ui.Box(c).Size(7, 7).Radius(4).Background(dotCol).Shrink(0)
			ui.Text(c, src.Name()).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(600).
				TextColor(nameCol).SingleLine().Ellipsis("…").Grow(1).Shrink(0.2).MinWidth(64)
			if stText := w.navLinkState(src.Key()); stText != "" {
				ui.Text(c, stText).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted.Alpha(0.75)).
					SingleLine().Shrink(3)
			} else if len(orphans) > 0 {
				pill := ui.Row(c).Height(18).Padding(0, 6).Radius(4).
					Justify(ui.Center).AlignItems(ui.Center).
					Background(tint.Alpha(0.16)).Border(1, tint.Alpha(0.32)).
					Cursor(ui.CursorPointer).Shrink(3).
					Label(i18n.T("gotta.conn.orphans_chip", len(orphans)))
				pill.HandleInput(func(ev ui.InputEvent) bool {
					switch ev.Kind {
					case ui.InputPointerDown:
						return true
					case ui.InputPointerUp:
						w.toggleOutlineFold(orphKey, false)
						return true
					}
					return false
				}).Children(func() {
					ui.Text(c, i18n.T("gotta.conn.orphans_chip", len(orphans))).
						FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).
						TextColor(tint).SingleLine()
				})
			}
			if st.hover {
				switch status {
				case SourceOnline:
					navAction(c, u, "+", i18n.T("gotta.conn.new_remote_tab", src.Name()), func() {
						w.newHerdrTab(src)
					})
					navActionIcon(c, u, icons.PanelRight, i18n.T("gotta.conn.split_remote", src.Name()), func() {
						_ = w.SplitHerdrNew(DirH, src.Key())
					})
				case SourceOffline:
					navAction(c, u, "↻", i18n.T("gotta.outline.reconnect"), func() {
						w.hcDialSourceWith(src.opts, src.Name(), "", false)
					})
				}
				navAction(c, u, "×", i18n.T("gotta.conn.disconnect"), func() {
					w.disconnectSource(src)
				})
			}
		},
	})
	if !orphOpen || status != SourceOnline {
		return
	}
	for _, term := range orphans {
		if !srcMatch && !outlineHit(q, term.DisplayName(), term.AgentName(), term.StatusMsg()) {
			continue
		}
		term := term
		name, state, msg, hasAg := reportedAgent(&term)
		title := term.DisplayName()
		rowCol := u.Text.Alpha(0.86)
		dot := u.TextMuted.Alpha(0.55)
		tip := ""
		if hasAg {
			title = navAgentTitle(msg, term.DisplayName(), name)
			dot = navAgentColor(state)
			rowCol = dot
			tip = navAgentTooltip(name, state, "", msg)
		}
		navRow(c, navRowSpec{
			height: navRowHPane,
			indent: navIndentSpace + navStepMux,
			tip:    tip,
			bg: func(s navRowState) ui.Color {
				if s.hover {
					return tint.Alpha(navWHover)
				}
				return tint.Alpha(navWPane)
			},
			click: func() {
				w.openSpecAsTab(src, &PaneSpec{Source: src.Key(), Term: term.Address}, term.DisplayName())
			},
			menu: func(m *ui.Menu) {
				if m.Item(i18n.T("gotta.conn.open_in_space")).Chosen() {
					w.openSpecAsTab(src, &PaneSpec{Source: src.Key(), Term: term.Address}, term.DisplayName())
				}
				if m.Item(i18n.T("gotta.conn.split_remote", term.DisplayName())).Chosen() {
					_ = w.SplitHerdrTerm(DirH, src.Key(), term.Address)
				}
				if m.Item(i18n.T("gotta.conn.split_remote_down", term.DisplayName())).Chosen() {
					_ = w.SplitHerdrTerm(DirV, src.Key(), term.Address)
				}
				m.Separator()
				if m.Item(i18n.T("gotta.outline.close_pane")).Chosen() {
					go func() {
						_ = src.KillTerm(term.Address)
						w.post(func() { w.changed() })
					}()
				}
			},
			build: func(st navRowState) {
				ui.Box(c).Size(6, 6).Radius(3).Background(dot).Shrink(0)
				ui.Text(c, title).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(rowCol).
					SingleLine().Ellipsis("…").Grow(1).Shrink(0.2).MinWidth(64)
				if st.hover {
					navActionIcon(c, u, icons.PanelRight, i18n.T("gotta.conn.split_remote", term.DisplayName()), func() {
						_ = w.SplitHerdrTerm(DirH, src.Key(), term.Address)
					})
					navAction(c, u, "×", i18n.T("gotta.outline.close_pane"), func() {
						go func() {
							_ = src.KillTerm(term.Address)
							w.post(func() { w.changed() })
						}()
					})
				}
			},
		})
	}
}

func (w *Workspace) navConnectionMenu(m *ui.Menu, src *herdrSource, orphans []hc.Terminal) {
	status := src.Status()
	if status == SourceOnline {
		if m.Item(i18n.T("gotta.conn.new_remote_tab", src.Name())).Chosen() {
			w.newHerdrTab(src)
		}
		if m.Item(i18n.T("gotta.conn.split_remote", src.Name())).Chosen() {
			_ = w.SplitHerdrNew(DirH, src.Key())
		}
		if m.Item(i18n.T("gotta.conn.split_remote_down", src.Name())).Chosen() {
			_ = w.SplitHerdrNew(DirV, src.Key())
		}
		if len(orphans) > 0 {
			if m.Item(i18n.T("gotta.conn.adopt_all")).Chosen() {
				w.hcAdoptOnConnect(src, false)
			}
		}
	} else if status == SourceOffline {
		if m.Item(i18n.T("gotta.outline.reconnect")).Chosen() {
			w.hcDialSourceWith(src.opts, src.Name(), "", false)
		}
	}
	m.Separator()
	if m.Item(i18n.T("gotta.conn.disconnect")).Chosen() {
		w.disconnectSource(src)
	}
}

// navAnyHit reports whether the filter matches any visible space, tab, pane, or
// connection entry.
func (w *Workspace) navAnyHit(q string) bool {
	if len(w.navVisibleSpaces(q)) > 0 {
		return true
	}
	for _, src := range w.herdrSources() {
		if outlineHit(q, src.Name(), src.Key()) {
			return true
		}
		for _, term := range w.unmountedSourceTerms(src) {
			if outlineHit(q, term.DisplayName(), term.AgentName(), term.StatusMsg()) {
				return true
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
			w.restoreSpace = ""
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
			if hover {
				navAction(c, u, "+", i18n.T("gotta.space.new_tab"), func() { w.newTabInSpace(sp) })
				if sp.ID != localSpaceID {
					navAction(c, u, "×", i18n.T("gotta.space.close"), func() { w.confirmCloseSpace(sp) })
				}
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

// navLinkState is a machine's link state in one word while connecting or offline.
func (w *Workspace) navLinkState(machine string) string {
	src := w.srcs.get(machine)
	if src == nil {
		return ""
	}
	switch src.Status() {
	case SourceConnecting:
		return i18n.T("gotta.outline.connecting")
	case SourceOffline:
		return i18n.T("gotta.space.offline_short")
	}
	return ""
}

func (w *Workspace) maybeRedialLeafSource(n *PaneNode) {
	if n == nil || n.Source == "" {
		return
	}
	if hs, ok := w.srcs.get(n.Source).(*herdrSource); ok && hs.Status() == SourceOffline {
		w.hcDialSourceWith(hs.opts, hs.Name(), "", true)
	}
}

func (w *Workspace) maybeRedialTabSources(t *Tab) {
	if t == nil {
		return
	}
	seen := map[string]bool{}
	for _, n := range t.Leaves() {
		if n.Source != "" && !seen[n.Source] {
			seen[n.Source] = true
			w.maybeRedialLeafSource(n)
		}
	}
}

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
	if n.Source != "" {
		name := n.Source
		if src := w.srcs.get(n.Source); src != nil && src.Name() != "" {
			name = src.Name()
		} else {
			name = strings.TrimPrefix(strings.TrimPrefix(name, "wsl:"), "ssh:")
		}
		return navBadge{label: "hc:" + name, col: ui.Hex("#9b7ee0")}
	}
	if _, ok := n.Leaf.(*editorpane.Pane); ok {
		return navBadge{label: i18n.T("gotta.nav.badge_editor"), col: ui.Hex("#d19a66")}
	}
	if tp, ok := n.Leaf.(*termview.Pane); ok && tp.Sess != nil {
		if tp.Sess.SSHHost != "" {
			return navBadge{label: "ssh:" + tp.Sess.SSHHost, col: ui.Hex("#43aba0")}
		}
		if sh := tp.Sess.ShellID(); strings.HasPrefix(sh, "wsl:") {
			distro := strings.TrimPrefix(sh, "wsl:")
			if distro == "" {
				return navBadge{label: "WSL", col: ui.Hex("#5b93e6")}
			}
			return navBadge{label: "WSL:" + distro, col: ui.Hex("#5b93e6")}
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
				w.restoreSpace = ""
				w.Activate(i)
				t.Focused = sole
				sole.hnd.Focus(c)
				w.changed()
				w.maybeRedialLeafSource(sole)
			},
			dbl:       func() { w.editTabName(t) },
			menu:      func(m *ui.Menu) { w.outlineTabMenu(m, i, t) },
			active:    focused,
			canActive: true,
			accent:    u.Text.Alpha(0.85),
			bg: func(s navRowState) ui.Color {
				if a != nil {
					col := navAgentColor(a.state)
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
					agCol := navAgentColor(a.state)
					if !active {
						agCol = agCol.Alpha(0.75)
					}
					rowTitle := navAgentTitle(a.msg, title, a.name)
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
					ui.Text(c, a.state).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(navAgentColor(a.state)).
						SingleLine().Shrink(3)
				}
				navEnvBadge(c, badge)
				if st.hover {
					navAction(c, u, "+", i18n.T("gotta.outline.new_terminal"), func() {
						w.Activate(i)
						t.Focused = sole
						if sole.Source != "" {
							_ = w.SplitHerdrNew(DirH, sole.Source)
							return
						}
						_ = t.Split(w, DirH, true)
					})
					navAction(c, u, "×", i18n.T("gotta.outline.close_tab"), func() {
						w.RequestCloseTab(i)
					})
				}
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
			w.restoreSpace = ""
			w.Activate(i)
			w.maybeRedialTabSources(t)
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
				ui.Text(c, word).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(navAgentColor(word)).SingleLine().
					Shrink(3)
			}
			if hover {
				navAction(c, u, "+", i18n.T("gotta.outline.new_terminal"), func() {
					w.Activate(i)
					if t.Focused != nil && t.Focused.Source != "" {
						_ = w.SplitHerdrNew(DirH, t.Focused.Source)
						return
					}
					_ = t.Split(w, DirH, true)
				})
				navAction(c, u, "×", i18n.T("gotta.outline.close_tab"), func() {
					w.RequestCloseTab(i)
				})
			}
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
			w.restoreSpace = ""
			w.Activate(ti)
			t.Focused = n
			n.hnd.Focus(c)
			w.changed()
			w.maybeRedialLeafSource(n)
		},
		menu:      func(m *ui.Menu) { w.navPaneMenu(m, ti, t, n) },
		active:    focused,
		canActive: true,
		accent:    u.Text.Alpha(0.85),
		bg: func(s navRowState) ui.Color {
			if a != nil && !dim {
				col := navAgentColor(a.state)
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
				col := navAgentColor(a.state)
				if dim {
					col = col.Alpha(0.62)
				}
				title := navAgentTitle(a.msg, n.paneLabel(), a.name)
				navAgentIcon(c, a.name, title, 14, col)
				ui.Text(c, title).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(500).
					TextColor(col).SingleLine().Ellipsis("…").Grow(1).
					Shrink(0.2).MinWidth(48)
				if a != nil && a.state != "" {
					ui.Text(c, a.state).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(navAgentColor(a.state)).
						SingleLine().Shrink(3)
				}
				navEnvBadge(c, badge)
				if hover {
					navAction(c, u, "×", i18n.T("gotta.outline.close_pane"), func() {
						w.requestClosePane(t, n)
					})
				}
				return
			}
			ui.Text(c, n.paneLabel()).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(titleCol).SingleLine().
				Ellipsis("…").Grow(1).Shrink(0.2).MinWidth(64)
			navEnvBadge(c, badge)
			if hover {
				navAction(c, u, "×", i18n.T("gotta.outline.close_pane"), func() {
					w.requestClosePane(t, n)
				})
			}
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
				col = navAgentColor(ch.State)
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
		g := "▸"
		if open {
			g = "▾"
		}
		ui.Text(c, g).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(u.TextMuted.Alpha(0.85)).TextAlign(ui.Center)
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
		b = b.Background(u.Background.Alpha(0.5))
	}
	b.OnClick(on).Children(func() {
		ui.Text(c, glyph).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted).TextAlign(ui.Center)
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

// navAgentColor is an agent's state as a colour — the palette the herdr
// rows use, so a working row reads the same in every block.
func navAgentColor(state string) ui.Color {
	switch state {
	case "working":
		return ui.Hex("#d8a531")
	case "blocked":
		return ui.Hex("#e05561")
	case "done":
		return ui.Hex("#4ea86b")
	case "error":
		return ui.Hex("#e05561")
	case "idle":
		return ui.Hex("#7d8590")
	}
	return ui.Hex("#7d8590").Alpha(0.7)
}

// shellForegrounds are the foreground programs that mean "a prompt", not
// "a program reporting work". A terminal back at one of these has no
// agent in it whatever its status record says: the record outlives the
// program that wrote it, so without this filter a run that exited keeps
// its name and its state on the row for ever.
var shellForegrounds = map[string]bool{
	"sh": true, "ash": true, "dash": true, "bash": true, "zsh": true,
	"fish": true, "ksh": true, "xonsh": true, "elvish": true, "nu": true,
	"pwsh": true, "pwsh.exe": true, "powershell": true, "powershell.exe": true,
	"cmd": true, "cmd.exe": true,
}

// reportedAgent reads a core's record for what a terminal is running: the
// agent's name, its state and its detail line, and whether the record names
// an agent at all. A program that named itself in its status is the better
// witness — a herdr terminal's foreground is its integrated shell (pwsh,
// bash) the whole time an agent runs inside it — so the foreground decides
// only when the status names nobody, and a shell sitting there is a command
// running in a shell, nobody's agent. One rule here, read by the tree row
// and the list alike: the two disagreeing is how a pane read "Shell" under
// a list row that said "pi".
func reportedAgent(term *hc.Terminal) (name, state, msg string, ok bool) {
	return reportedAgentWithTask(term, "")
}

func reportedAgentWithTask(term *hc.Terminal, screenTask string) (name, state, msg string, ok bool) {
	if term == nil || term.StatusWord() == "" {
		return "", "", "", false
	}
	fg := ""
	if term.Foreground != nil {
		fg = term.Foreground.Name
	}
	if (term.Status == nil || term.Status.App == "") && shellForegrounds[fg] {
		return "", "", "", false
	}
	name, state = term.AgentName(), term.StatusWord()
	if name == "" {
		name = term.DisplayName()
	}
	if name == "" && state == "" {
		return "", "", "", false
	}
	return name, state, reportedAgentDetail(term, name, fg, screenTask), true
}

// reportedAgentDetail picks the line shown under a reported agent's name:
// its explicit status note, its status title, the live activity or prompt
// extracted from its screen (so multi-turn agents like Codex show what
// they are doing now instead of sticking on the first-turn title), what a
// blocked agent waits on, the terminal's own OSC title, or a custom name
// — followed by the percentage when reported.
func reportedAgentDetail(term *hc.Terminal, name, fg, screenTask string) string {
	detail := term.StatusMsg()
	if detail == "" {
		detail = term.StatusTitle()
	}
	if detail == "" && screenTask != "" {
		detail = screenTask
	}
	if detail == "" && term.Status != nil && term.Status.Kind != nil {
		detail = *term.Status.Kind
	}
	if detail == "" {
		detail = usefulTermTitle(term.Title, name, fg)
	}
	if detail == "" && term.Name != nil {
		if n := strings.TrimSpace(*term.Name); n != "" && !strings.EqualFold(n, name) {
			detail = n
		}
	}
	if term.Status != nil && term.Status.Progress != nil {
		if detail == "" {
			detail = fmt.Sprintf("%d%%", *term.Status.Progress)
		} else {
			detail = fmt.Sprintf("%s · %d%%", detail, *term.Status.Progress)
		}
	}
	return detail
}

// usefulTermTitle returns raw when it carries a real title rather than
// repeating the agent's own binary name or the hosting shell executable.
func usefulTermTitle(raw, agent, fg string) string {
	title := strings.TrimSpace(raw)
	if title == "" {
		return ""
	}
	leaf := pathLeaf(title)
	if strings.EqualFold(title, agent) || sameProgram(leaf, agent) {
		return ""
	}
	if shellForegrounds[strings.ToLower(leaf)] || (fg != "" && sameProgram(leaf, fg)) {
		return ""
	}
	return title
}

// navAgentFor reports the agent a pane is running, nil when the pane is
// still a plain shell. Four sources tell, in order of how much they know:
// a herdr terminal reports its own program, state and message; a
// multiplexer's snapshot names the agents under the pane and the state of
// its focused one; the program said what it is and what it is doing
// (OSC 7501, kept by the terminal); and last, a pane nobody reported is
// known by what its screen shows, read with the same rules herdr
// publishes. Being told beats being read: a guess that disagrees with the
// program about its own work is the guess that is wrong.
func navCoreOwnsPane(term *hc.Terminal) bool {
	return term != nil && (term.StatusWord() != "" || term.Reported || term.State != "live")
}

func (w *Workspace) navAgentFor(t *Tab, n *PaneNode) *navAgent {
	if srcKey, term := w.navTermWithSource(t, n); term != nil {
		if term.StatusWord() == "" {
			if navCoreOwnsPane(term) {
				// The core owns this terminal and actively cleared/ended its
				// status (e.g. Ctrl+C left Reported=true, Status=nil): never
				// resurrect stale OSC 7501 or screen-rule guesses.
				return nil
			}
		} else {
			// The core speaks for this pane. If it named an agent, that is the
			// row; if it did not, the pane is a plain shell as far as the tree
			// knows — reading its screen instead would put a second truth over
			// the one the core owns. The program's own report is not a second
			// truth: the core and this terminal read the same bytes, and a core
			// old enough to have dropped the record is no reason to say nothing.
			task := w.paneTask[n]
			if task == "" && srcKey != "" {
				task = w.hcTask[hcTaskKey(srcKey, term.Address)]
			}
			if name, state, msg, ok := reportedAgentWithTask(term, task); ok {
				if msg == "" {
					if a, ok2 := toldAgent(w.paneTold[n], name); ok2 && a.msg != "" {
						msg = a.msg
					}
				}
				return &navAgent{name: name, state: state, msg: msg, told: true}
			}
			if a, ok := toldAgent(w.paneTold[n], ""); ok {
				if a.msg == "" {
					a.msg = w.paneTask[n]
				}
				return a
			}
			return nil
		}
	}
	if st := w.muxStates[n]; st != nil {
		if st.Kind == "herdr" {
			if ch, ok := bestMuxAgent(st.Children); ok {
				return &navAgent{name: muxAgentDisplayName(ch), state: ch.State, msg: ch.Msg, told: true}
			}
			// herdr mux owns the surface inside this pane; don't let local
			// screen heuristics guess over its multiplexer chrome when no agent runs.
			return nil
		}
		for _, ch := range st.Children {
			if ch.Kind == "agent" && ch.State != "" {
				return &navAgent{name: ch.Label, state: ch.State, msg: ch.Msg, told: true}
			}
		}
	}
	// The program's own word, before anyone reads its screen for it. Where
	// it named no one, a rule's name fills the subject — it is the pane's
	// screen that says this is codex, and codex's own record that says what
	// codex is doing.
	if a, ok := toldAgent(w.paneTold[n], w.paneRule[n].Agent); ok {
		if a.msg == "" {
			a.msg = w.paneTask[n]
		}
		return a
	}
	// Last, the screen. herdr's published rules read what a person sees —
	// a spinner, a permission footer, a status border — so a pane running
	// an agent nobody reports still says which one and what it is doing.
	// A rule that only identifies an agent (state "unknown") says its name
	// and leaves the colour neutral: an unidentified state is not a claim.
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

func bestMuxAgent(children []muxChild) (muxChild, bool) {
	var best muxChild
	found := false
	for _, ch := range children {
		if (ch.Kind != "agent" && ch.Agent == "") || ch.State == "" {
			continue
		}
		if !found {
			best, found = ch, true
			continue
		}
		rb := navAgentRank(navAgentEntry{state: best.State})
		rc := navAgentRank(navAgentEntry{state: ch.State})
		if rc < rb || (rc == rb && ch.Focused && !best.Focused) {
			best = ch
		}
	}
	return best, found
}

// navTermFor is the core terminal a pane streams: what the client tab
// remembers for this leaf, read back from the subscription. A pane of an
// ordinary shell, and a client whose stream is down, answer nil — the row
// then says "pane", not "agent".
func (w *Workspace) navTermFor(t *Tab, n *PaneNode) *hc.Terminal {
	term := w.navTermAny(t, n)
	if term == nil || term.StatusWord() == "" {
		return nil
	}
	return term
}

// navTermAny is the terminal a pane streams, whether or not it has
// anything to say: the row wants the state, the screen pass wants the
// title the core holds for it.
func (w *Workspace) navTermAny(t *Tab, n *PaneNode) *hc.Terminal {
	_, term := w.navTermWithSource(t, n)
	return term
}

func (w *Workspace) navTermWithSource(t *Tab, n *PaneNode) (string, *hc.Terminal) {
	if n == nil || n.Leaf == nil {
		return "", nil
	}
	hu := w.hcTabState(t)
	// The pane carries its own terminal: hcBridgePane stamps it there, so
	// the pairing survives a drag, a split and the save file. Reading only
	// the tab client's map made every pane restored from the save look
	// like a plain shell — it streams a core terminal but was never bound
	// into that map — and the same agent then appeared twice in the list,
	// once told by the core and once read off its own screen.
	addr := hcPaneAddr(n.Leaf)
	if addr == "" && hu != nil {
		addr = hu.ids[n.Leaf]
	}
	if addr == "" {
		return "", nil
	}
	if hu != nil && hu.sub != nil {
		if term := hu.sub.Get(addr); term != nil {
			return n.Source, term
		}
	}
	return w.navSrcTermWithSource(n.Source, addr)
}

// navSrcTerm finds a terminal by address in the core a pane names, and
// failing that in any core the window holds: an address is unique inside
// one core, and a pane restored from the save names its source.
func (w *Workspace) navSrcTerm(source, addr string) *hc.Terminal {
	_, term := w.navSrcTermWithSource(source, addr)
	return term
}

func (w *Workspace) navSrcTermWithSource(source, addr string) (string, *hc.Terminal) {
	if hs, ok := w.srcs.get(source).(*herdrSource); ok {
		if term := hs.Terminal(addr); term != nil {
			return hs.Key(), term
		}
	}
	for _, s := range w.srcs.all() {
		hs, ok := s.(*herdrSource)
		if !ok {
			continue
		}
		if term := hs.Terminal(addr); term != nil {
			return hs.Key(), term
		}
	}
	return "", nil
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
