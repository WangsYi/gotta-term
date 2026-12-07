package workspace

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/theme"
)

// The tab bar carries the space a person is in whenever the sidebar is
// closed: the outline lists every space, but a closed sidebar leaves the
// strip without a word about which one it is showing, and switching
// would mean opening the sidebar to click a row. A chip naming the space
// and opening the same list keeps the one thing the strip cannot say —
// what this work area is called, and where else one can go — one click
// away.
//
// It is shown only while the sidebar is away: with the spaces listed
// beside the tabs, a second list of them would be a menu of something
// already on screen.

// spaceChip is the width the switcher reserves in the strip, so the tabs
// are laid out beside it rather than underneath.
const spaceChip = 196

// switcherShown says whether the strip carries the space chip: only
// while the sidebar is closed — open, it lists the spaces itself. It is
// not about having several spaces any more: the chip's neighbour is the
// +, and that is the only way to connect a machine when the navigator
// is away, so the pair stays out for as long as the sidebar does.
func (w *Workspace) switcherShown() bool {
	return !w.explorerOpen
}

// spaceSwitcher draws the current space's name at the strip's left,
// beside the sidebar toggle, and opens the spaces on a click.
func (w *Workspace) spaceSwitcher(c *ui.Context, th *theme.Theme) {
	u := th.UI()
	sp := w.curSpace()
	el := ui.Row(c).Height(26).Shrink(0).Padding(0, 8, 0, 10).Gap(6).
		AlignItems(ui.Center).Radius(7).Background(theme.TrayBg(u))
	if el.Hovered() {
		el = el.Background(theme.PillHover(u))
	}
	el.Children(func() {
		if !w.isHerdrSpace(sp) {
			ui.Icon(c, icons.Folder).Size(13, 13).TextColor(theme.BadgeTeal(u))
		} else {
			ui.Icon(c, icons.Terminal).Size(13, 13).TextColor(u.Accent)
		}
		ui.Text(c, sp.Name).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(u.Text).SingleLine().
			Ellipsis("…").MaxWidth(spaceChip - 64)
		ui.Icon(c, icons.ChevDown).Size(11, 11).TextColor(u.TextMuted)
	})
	el.Cursor(ui.CursorPointer).Tooltip(w.spaceTooltip(sp)).PopoverMenuButton(w.spaceMenu)
}

// spaceTooltip names the machine a space sits on: a space's name alone
// is not enough to say where it lives once the sidebar is out of sight.
func (w *Workspace) spaceTooltip(sp WSpace) string {
	if sp.Source == "" || sp.Source == KeyLocal {
		return sp.Name
	}
	return sp.Name + " · " + w.machineLabel(sp.Source)
}

// newConnButton is the + right of the space chip: with the navigator
// put away, this is where a machine is connected.
func (w *Workspace) newConnButton(c *ui.Context, th *theme.Theme) {
	u := th.UI()
	el := ui.Row(c).Size(28, 28).Justify(ui.Center).AlignItems(ui.Center).Radius(6)
	if el.Hovered() {
		el = el.Background(theme.PillHover(u))
	}
	el.Cursor(ui.CursorPointer).Tooltip(i18n.T("gotta.conn.new")).Label(i18n.T("gotta.conn.new")).
		PopoverMenuButton(w.newSessionMenu).Children(func() {
		ui.Icon(c, icons.Plus).Size(13, 13).TextColor(u.TextMuted)
	})
}

// machineLabel is what a machine is called in the strip: a herdr source
// its own name, an ordinary remote the host, this machine its own name.
func (w *Workspace) machineLabel(source string) string {
	if source == "" || source == KeyLocal {
		return localSourceName()
	}
	if src := w.srcs.get(source); src != nil {
		return src.Name()
	}
	return strings.TrimPrefix(strings.TrimPrefix(source, "wsl:"), "ssh:")
}

// spaceMenu lists every space the window knows, grouped the way the
// outline groups them — this machine, the ordinary remotes in use, then
// each herdr machine — and switches to the one chosen. A window with a
// single machine has one group, so its spaces list flat.
func (w *Workspace) spaceMenu(m *ui.Menu) {
	type group struct {
		name   string
		spaces []WSpace
	}
	filterVisible := func(sps []WSpace) []WSpace {
		var out []WSpace
		for _, sp := range sps {
			if w.navSpaceVisible(sp) {
				out = append(out, sp)
			}
		}
		return out
	}
	cur := w.curSpaceKey()
	groups := []group{{localSourceName(), filterVisible(w.normalSpaces(""))}}
	for _, m := range w.plainMachinesInUse("wsl:") {
		groups = append(groups, group{strings.TrimPrefix(m, "wsl:"), filterVisible(w.normalSpaces(m))})
	}
	for _, m := range w.plainMachinesInUse("ssh:") {
		groups = append(groups, group{strings.TrimPrefix(m, "ssh:"), filterVisible(w.normalSpaces(m))})
	}
	for _, src := range w.srcs.all() {
		if _, local := src.(*localSource); local {
			continue
		}
		groups = append(groups, group{src.Name(), filterVisible(w.sourceSpaces(src))})
	}
	// One machine's spaces are the whole list: a submenu for the only
	// machine would be a click spent on nothing.
	many := 0
	for _, g := range groups {
		if len(g.spaces) > 0 {
			many++
		}
	}
	add := func(mm *ui.Menu, sp WSpace) {
		if mm.Item(sp.Name).Radio(sp.Key == cur).Chosen() {
			w.restoreSpace = ""
			w.enterSpace(sp.Key)
		}
	}
	for _, g := range groups {
		if len(g.spaces) == 0 {
			continue
		}
		if many <= 1 {
			for _, sp := range g.spaces {
				add(m, sp)
			}
			continue
		}
		g := g
		m.Submenu(g.name, func(sm *ui.Menu) {
			for _, sp := range g.spaces {
				add(sm, sp)
			}
		})
	}
	m.Separator()
	if m.Item(i18n.T("gotta.space.show_sidebar")).Chosen() {
		w.OutlineOpen()
	}
}

// hasSourcePane says whether any tab streams a machine's terminal: the
// window then has spaces beyond this machine's own, which is what makes
// the navigator worth opening by itself.
func (w *Workspace) hasSourcePane() bool {
	for _, t := range w.Tabs {
		for _, n := range t.Leaves() {
			if n.Source != "" {
				return true
			}
		}
	}
	return false
}
