package workspace

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/hc"
	"gotta/internal/i18n"
	"gotta/internal/termview"
)

// The navigator is four blocks, one per kind of machine a window talks
// to, and the block's own colour is what says which: 本机 for this
// machine's own shells, WSL for WSL distros, HERDR for the machines
// reached through a herdr core, SSH for the hosts a plain ssh process
// serves.
//
// Inside a block the tree is always the same three levels — 空间, tab,
// pane — and nothing is drawn with icons any more. A row's background
// carries the block's colour at a weight that says how deep the row
// sits, the row on screen takes a heavier wash of the same colour, and a
// pane whose program is an agent is washed with its state's colour
// instead. Colour, not glyphs, is what a person reads here.
const (
	navLocal = iota
	navWSL
	navHerdr
	navSSH
)

var navBlockOrder = []int{navLocal, navWSL, navHerdr, navSSH}

// The weights a row's background takes: strictly decreasing from block
// head → machine → space → tab → pane so depth reads cleanly, while a
// tinted border wraps the block card so the four environments stay
// distinct at a glance. navWActive is added to a level's weight for the
// row the window is showing, and navWHover for the one under the
// pointer.
const (
	navWBlock   = 0.015
	navWBorder  = 0.045
	navWHead    = 0.04
	navWMachine = 0.025
	navWSpace   = 0.015
	navWTab     = 0.0
	navWPane    = 0.0
	navWActive  = 0.14
	navWHover   = 0.045
	navWAgent   = 0.09
)

// Indentation per level, in DIP. With icons gone the indent is one of
// the few things left saying "this pane belongs to that tab", so the
// steps are wider than the old icon columns asked for.
const (
	navIndentSpace = 6.0
	navStepMux     = 12.0

	navRowHHead    = 28.0
	navRowHMachine = 28.0
	navRowHSpace   = 28.0
	navRowHTab     = 26.0
	navRowHPane    = 26.0
	navRowHMux     = 24.0
)

// The steps between levels are all navStepMux, so a pane's multiplexer
// children advance the same distance as a tab advances from its space.

// navTint is a block's colour. Four hues far apart, and none of them a
// colour an agent uses for its state (amber working, red blocked/error,
// green done), so a row's tint says which world it lives in before its
// text says anything about the program in it.
func navTint(u *ui.Theme, kind int) ui.Color {
	switch kind {
	case navWSL:
		return ui.Hex("#5b93e6") // cobalt blue: WSL distros
	case navHerdr:
		return ui.Hex("#9b7ee0") // violet: herdr core
	case navSSH:
		return ui.Hex("#43aba0") // teal-cyan: plain ssh hosts
	}
	return ui.Hex("#8a94a2") // cool slate: this machine
}

// navTitle is a block's name.
func navTitle(kind int) string {
	switch kind {
	case navWSL:
		return i18n.T("gotta.nav.wsl")
	case navHerdr:
		return i18n.T("gotta.nav.herdr")
	case navSSH:
		return i18n.T("gotta.nav.ssh")
	}
	return i18n.T("gotta.nav.local")
}

// navMachine is one machine's place in a block: what to call it, the
// source behind it when it is a connection, and the spaces the navigator
// lists under it.
type navMachine struct {
	key    string
	name   string
	src    Source
	spaces []WSpace
}

// navRowState is what a row's background is chosen from: the pointer over
// it, and a drag a drop target on it has just accepted.
type navRowState struct {
	hover bool
	drop  bool
}

// navRowSpec is one tree row: the colour it wears, how far in it sits,
// and what it does. prep gets the row before its children are built —
// that is where a drop target goes, since a hit target must mount
// whether or not anything is being dragged — and bg is asked after, with
// what prep learned.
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
	// active marks the row the window is looking at; canActive says the
	// row takes part in that highlight, and it keeps the bar mounted
	// either way — element ids are positional, so a child that appeared
	// only on focus would reshuffle its siblings' ids mid-gesture.
	active    bool
	canActive bool
	accent    ui.Color
}

// navActiveWash is how much harder the row a person is looking at is
// tinted than its neighbours. The bar alone was too quiet at the sidebar's
// width: with three levels of rows at low alpha, "which one is mine" came
// back as "probably the middle one".
const navActiveWash = 0.05

// navRow draws one row of the tree: the row is the click target and
// carries the background, and the fold glyph, the text and the hover
// actions are its children. Hover is read before the children exist
// because the actions take their room from the name — a row that asks
// whether it is hovered after they appear answers "no", then "yes", for
// as long as the pointer sits there.
func navRow(c *ui.Context, s navRowSpec) {
	// The panel's own scrollbar and the divider beside it both ride over
	// the rows' right edge, so the last thing on a row keeps that much
	// clear of it. Rows stay square because navBlock's Radius(7).Clip()
	// rounds the card's outer corners; per-row radii pinch inward at
	// every seam between adjacent rows.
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
	// mygo counts the presses: a double click renames, and the single
	// click under it still selects.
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
			// The bar is the unambiguous one: background weights can only
			// be felt in comparison, a 3-DIP rule of the theme's own
			// colour is read at a glance.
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

// navBlocks draws the whole tree. A block is skipped only when it has
// nothing to be: no WSL distro, no herdr core connected and no ssh host
// with a tab leaves no block, because an empty band would say less than
// its absence. The one honest hint — the filter matched nothing anywhere
// — goes at the bottom, once, rather than in every block.
func (w *Workspace) navBlocks(c *ui.Context, u *ui.Theme) {
	q := w.outlineQ()
	filled := 0
	for _, kind := range navBlockOrder {
		if w.navBlock(c, u, kind, q) {
			filled++
		}
	}
	if w.srcErr != "" {
		w.outlineHint(c, u, w.srcErr)
		return
	}
	if q != "" && (filled == 0 || !w.navAnyHit(q)) {
		w.outlineHint(c, u, i18n.T("gotta.outline.no_match"))
	}
}

// navAnyHit reports whether the filter reaches anything at all.
func (w *Workspace) navAnyHit(q string) bool {
	for _, kind := range navBlockOrder {
		for _, m := range w.navMachines(kind, "") {
			if outlineHit(q, m.name) {
				return true
			}
			for _, sp := range m.spaces {
				if w.navSpaceHit(q, sp) {
					return true
				}
			}
		}
	}
	return false
}

// navBlock draws one block and reports whether it showed anything. The
// block is a bordered card of its own colour: the head carries the name,
// and every row below takes the colour at its level's weight.
func (w *Workspace) navBlock(c *ui.Context, u *ui.Theme, kind int, q string) bool {
	machines := w.navMachines(kind, q)
	if len(machines) == 0 {
		return false
	}
	tint := navTint(u, kind)
	folded := !w.foldOpen("block:"+navTitle(kind), true)
	ui.Box(c).FillWidth().Padding(3, 6).Children(func() {
		col := ui.Column(c).FillWidth().Radius(7).Clip().
			Background(tint.Alpha(navWBlock)).
			Border(1, tint.Alpha(navWBorder))
		col.Children(func() {
			w.navBlockHead(c, u, tint, kind, machines, folded)
			if folded {
				return
			}
			// This machine's own spaces hang straight under the head:
			// the head is its row, and naming the machine again under a
			// band that already says 本机 would print the word twice.
			for _, m := range machines {
				if kind == navLocal && m.key == "" {
					w.navSpaces(c, u, tint, m, navIndentSpace)
					continue
				}
				w.navMachine(c, u, tint, m)
			}
		})
	})
	return true
}

// navMachines are a block's machines with the spaces they list, narrowed
// by the filter. This machine belongs to 本机, plain WSL distros to WSL,
// herdr cores to HERDR, and plain ssh hosts to SSH — the four blocks
// are a partition, so each kind keeps its own colour and card.
func (w *Workspace) navMachines(kind int, q string) []navMachine {
	var out []navMachine
	add := func(machine, name string, src Source) {
		raw := w.normalSpaces(machine)
		if src != nil {
			raw = w.sourceSpaces(src)
		}
		var sps []WSpace
		for _, sp := range raw {
			if w.navSpaceVisible(sp) {
				sps = append(sps, sp)
			}
		}
		if src == nil && len(sps) == 0 {
			return
		}
		if q != "" && !outlineHit(q, name) {
			var hit []WSpace
			for _, sp := range sps {
				if w.navSpaceHit(q, sp) {
					hit = append(hit, sp)
				}
			}
			if len(hit) == 0 {
				return
			}
			sps = hit
		}
		out = append(out, navMachine{key: machine, name: name, src: src, spaces: sps})
	}
	switch kind {
	case navLocal:
		add("", localSourceName(), nil)
	case navWSL:
		for _, m := range w.plainMachinesInUse("wsl:") {
			add(m, strings.TrimPrefix(m, "wsl:"), nil)
		}
	case navSSH:
		for _, m := range w.plainMachinesInUse("ssh:") {
			add(m, strings.TrimPrefix(m, "ssh:"), nil)
		}
	case navHerdr:
		for _, src := range w.srcs.all() {
			if _, isLocal := src.(*localSource); isLocal {
				continue
			}
			add(src.Key(), src.Name(), src)
		}
	}
	return out
}

// navBlockHead is the band that names a block: its colour, its name, how
// much hangs under it, and the fold. For 本机 the head is also this
// machine's row — clicking it enters the machine's first space, its ＋
// makes another space, and its menu is the machine's. Multi-machine
// blocks (WSL, HERDR, SSH) fold on head click and leave per-machine
// status and ＋ actions on each machine row below.
func (w *Workspace) navBlockHead(c *ui.Context, u *ui.Theme, tint ui.Color, kind int, ms []navMachine, folded bool) {
	spaces, tabs, panes := 0, 0, 0
	for _, m := range ms {
		spaces += len(m.spaces)
		for _, sp := range m.spaces {
			for _, i := range w.spaceTabs(sp.Key) {
				tabs++
				if t := w.Tabs[i]; t != nil {
					panes += len(t.Leaves())
				}
			}
		}
	}
	tip := ""
	if spaces > 0 {
		// The tally lives in the tooltip: as a row it competed with the
		// block's name for room, and three numbers say less than the
		// word for each of them.
		tip = i18n.T("gotta.nav.counts", spaces, tabs, panes)
	}
	var menu func(*ui.Menu)
	if kind == navLocal {
		menu = func(m *ui.Menu) { w.newSpaceOn(m, "", false) }
	}
	navRow(c, navRowSpec{
		height: navRowHHead,
		tip:    tip,
		bg:     func(navRowState) ui.Color { return tint.Alpha(navWHead) },
		click: func() {
			// This machine's head lands in its first space, the way the
			// old machine row did; multi-machine block heads fold, since
			// their machines are the rows below.
			if kind == navLocal && len(ms) > 0 && len(ms[0].spaces) > 0 {
				w.restoreSpace = ""
				w.enterSpace(ms[0].spaces[0].Key)
				return
			}
			w.toggleOutlineFold("block:"+navTitle(kind), true)
		},
		menu: menu,
		build: func(st navRowState) {
			navCaret(c, u, !folded, func() { w.toggleOutlineFold("block:"+navTitle(kind), true) })
			// A name gives way last and the numbers beside it first:
			// CJK glyphs measure wide in mygo's fallback font, and a row
			// that has to choose between cutting "本机" and cutting
			// "3 · 1 · 2" should cut the numbers.
			// The block's name is one of four short words in every
			// language, so it gets a box wide enough for the longest and
			// no ellipsis: mygo measures a CJK glyph by its fallback
			// font's box, several times what it draws into, and an
			// ellipsis set on such a text cuts 本机 to 本… for room
			// that was there.
			ui.Text(c, navTitle(kind)).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(700).LetterSpacing(.4).
				TextColor(tint).SingleLine().Width(136)
			ui.Spacer(c)
			if kind == navLocal && st.hover {
				navAction(c, u, "+", i18n.T("gotta.space.new_space"), func() {
					w.promptNewSpace("")
				})
			}
		},
	})
}

// navMachine is a machine's caption inside a block that holds machines:
// its name, the link's state while it cannot take work, how many tabs
// live on it, and the ＋ that gives it another space. Clicking it enters
// its first space.
func (w *Workspace) navMachine(c *ui.Context, u *ui.Theme, tint ui.Color, m navMachine) {
	open := w.foldOpen("machine:"+m.key, true)
	total := 0
	for _, sp := range m.spaces {
		total += len(w.spaceTabs(sp.Key))
	}
	navRow(c, navRowSpec{
		height: navRowHMachine,
		indent: navIndentSpace,
		bg: func(s navRowState) ui.Color {
			a := float32(navWMachine)
			if s.hover {
				a += navWHover
			}
			return tint.Alpha(a)
		},
		click: func() {
			if len(m.spaces) > 0 {
				w.restoreSpace = ""
				w.enterSpace(m.spaces[0].Key)
			}
		},
		menu: func(menu *ui.Menu) { w.machineRowMenu(menu, m) },
		build: func(st navRowState) {
			hover := st.hover
			navCaret(c, u, open, func() { w.toggleOutlineFold("machine:"+m.key, true) })
			col := u.Text.Alpha(0.92)
			if m.src != nil && m.src.Status() == SourceOffline {
				col = ui.Hex("#e05561")
			}
			ui.Text(c, m.name).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(600).TextColor(col).SingleLine().
				Ellipsis("…").Grow(1).Shrink(0.2).MinWidth(64)
			if m.src != nil {
				if st := w.navLinkState(m.key); st != "" {
					ui.Text(c, st).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted.Alpha(0.7)).SingleLine().
						Shrink(3)
				}
			}
			if !open && total > 0 {
				w.outlineSpaceCount(c, u, tint, total, false)
			}
			if hover && (m.src == nil || m.src.Status() == SourceOnline) {
				navAction(c, u, "+", i18n.T("gotta.space.new_space"), func() {
					if m.src != nil {
						w.promptNewSourceSpace(m.src)
						return
					}
					w.promptNewSpace(m.key)
				})
			}
		},
	})
	if !open {
		return
	}
	w.navSpaces(c, u, tint, m, navIndentSpace+navStepMux)
}

// navSpaces lists a machine's spaces, and each space its tabs and the
// tabs their panes — the three levels every block is made of.
func (w *Workspace) navSpaces(c *ui.Context, u *ui.Theme, tint ui.Color, m navMachine, indent float32) {
	for _, sp := range m.spaces {
		w.navSpace(c, u, tint, sp, indent)
	}
}

// navSpace is one work area: its name, how many tabs it holds, and, open,
// its tabs. The space the strip is showing wears the block's colour
// heaviest, so the room a person is standing in is the strongest row in
// the block. A tab or a pane dragged onto the row joins the space.
func (w *Workspace) navSpace(c *ui.Context, u *ui.Theme, tint ui.Color, sp WSpace, indent float32) {
	cur := sp.Key == w.curSpaceKey()
	open := w.foldOpen("space:"+sp.Key, cur)
	tabs := w.spaceTabs(sp.Key)
	// A group with a colour of its own runs its own colour all the way
	// down — the space row, its tabs, their panes — which is what makes
	// a drawer read as one object instead of a list with a heading.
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
		menu:   func(m *ui.Menu) { w.spaceRowMenu(m, sp) },
		// The colour answers three questions at once: is this the space
		// on screen, is a drag about to land here, is the pointer simply
		// on it.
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
				// The one mark a group gets: three DIP of its colour at
				// the row's left, where a tab strip would show its dot.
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
			if hover && !w.spaceOffline(sp) {
				navAction(c, u, "+", i18n.T("gotta.space.new_tab"), func() { w.newTabInSpace(sp) })
			}
			if hover {
				navAction(c, u, "×", i18n.T("gotta.space.close"), func() { w.confirmCloseSpace(sp) })
			}
		},
	})
	if !open {
		return
	}
	for _, i := range tabs {
		w.navTab(c, u, tint, i, q, indent+navStepMux)
	}
}

// navGroupTint is a space's colour: its own when it wears one, the
// block's otherwise. A group takes its colour from the tab palette, so a
// coloured drawer matches a coloured tab in the strip above it.
func (w *Workspace) navGroupTint(block ui.Color, sp WSpace) ui.Color {
	if sp.Color == "" {
		return block
	}
	return w.colorFor(sp.Color)
}

// navLinkState is a machine's link in one word while it cannot take
// work: a core still dialling, or one that stopped answering. A machine
// that is fine says nothing — silence is the normal state.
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

func (w *Workspace) maybeRedialTabSpace(t *Tab) {
	if t == nil || !w.isHerdrSpaceKey(w.tabSpace(t)) {
		return
	}
	if hs, ok := w.srcs.get(w.tabMachine(t)).(*herdrSource); ok && hs.Status() == SourceOffline {
		w.hcDialSourceWith(hs.opts, hs.Name(), w.tabSpace(t), true)
	}
}

// navTab is one tab of a space and, open, the panes it holds.
func (w *Workspace) navTab(c *ui.Context, u *ui.Theme, tint ui.Color, i int, q string, indent float32) {
	if i < 0 || i >= len(w.Tabs) {
		return
	}
	t := w.Tabs[i]
	if t == nil {
		return
	}
	active := i == w.Active
	open := !w.outlineCollapsed[t]
	title := w.navTabTitle(t, i)
	leaves := t.Leaves()
	navRow(c, navRowSpec{
		height: navRowHTab,
		indent: indent,
		click: func() {
			w.restoreSpace = ""
			w.Activate(i)
			w.maybeRedialTabSpace(t)
		},
		dbl:    func() { w.editTabName(t) },
		menu:   func(m *ui.Menu) { w.outlineTabMenu(m, i, t) },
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
			// An agent anywhere in the tab shows its state here, in its
			// own colour: the folded row still says whether to open it.
			if word := w.navTabState(t); word != "" {
				ui.Text(c, word).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(navAgentColor(word)).SingleLine().
					Shrink(3)
			}
			if hover {
				navAction(c, u, "+", i18n.T("gotta.outline.new_terminal"), func() {
					w.Activate(i)
					if hu := w.hcTabState(t); hu != nil {
						w.hcNewTab(hu)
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
		q = "" // a hit on the tab itself shows the whole tab, panes and all
	}
	for _, n := range leaves {
		if q != "" && !w.navPaneHit(t, n, q) {
			continue
		}
		w.navPane(c, u, tint, i, t, n, indent+navStepMux)
	}
}

// navTabTitle is a tab's name in the tree: its own title, or its place in
// the space while it has none.
func (w *Workspace) navTabTitle(t *Tab, i int) string {
	if t != nil {
		if title := t.Title(); title != "" {
			return title
		}
	}
	return i18n.T("gotta.outline.tab_n", i+1)
}

// navPaneHit reports whether the filter reaches a pane: its own label, or
// the agent running in it and what that agent says.
func (w *Workspace) navPaneHit(t *Tab, n *PaneNode, q string) bool {
	if outlineHit(q, n.paneLabel()) {
		return true
	}
	a := w.navAgentFor(t, n)
	return a != nil && outlineHit(q, a.name, a.state, a.msg)
}

// navPane is one leaf: the pane's own name and the one word saying where
// its shell lives — or, when an agent has taken the pane over, a single
// compact line showing the agent's icon and title, both tinted with its
// state color.
func (w *Workspace) navPane(c *ui.Context, u *ui.Theme, tint ui.Color, ti int, t *Tab, n *PaneNode, indent float32) {
	focused := ti == w.Active && n == t.Focused
	a := w.navAgentFor(t, n)
	st := w.muxStates[n]
	hasMux := st != nil && len(st.Children) > 0
	dim := ti != w.Active
	var tip string
	if a != nil {
		tip = navAgentTooltip(a.name, a.state, "", a.msg)
	}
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
			w.maybeRedialTabSpace(t)
		},
		menu: func(m *ui.Menu) { w.navPaneMenu(m, ti, t, n) },
		// One bar in the whole tree, on the pane the keyboard is in — and
		// in ink, not the accent: the accent in several built-in themes is
		// a red, and a red rule beside every row the person is looking at
		// reads as a fault, not as focus.
		active: focused, canActive: true, accent: u.Text.Alpha(0.85),
		// An agent's row is washed with its state's colour.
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
				if hover {
					navAction(c, u, "×", i18n.T("gotta.outline.close_pane"), func() {
						w.requestClosePane(t, n)
					})
				}
				return
			}
			ui.Text(c, n.paneLabel()).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(titleCol).SingleLine().
				Ellipsis("…").Grow(1).Shrink(0.2).MinWidth(64)
			if word := w.navShellWord(n); word != "" {
				ui.Text(c, word).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(tint).SingleLine().
					MaxWidth(56).Ellipsis("…")
			}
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

// navShellWord is the one word a plain pane wears at its right: ssh or
// wsl, so a list of panes says which of them are elsewhere without a
// column of icons doing it.
func (w *Workspace) navShellWord(n *PaneNode) string {
	tp, ok := n.Leaf.(*termview.Pane)
	if !ok || tp.Sess == nil {
		return ""
	}
	switch {
	case tp.Sess.SSHHost != "":
		return "ssh"
	case strings.HasPrefix(tp.Sess.ShellID(), "wsl:"):
		return "wsl"
	}
	return ""
}

// navPaneMenu is a pane's menu: the splits and the close — the
// same actions the pane's own chip carries, so the navigator is not a
// read-only picture of the window.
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
