package workspace

import (
	"fmt"

	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/hc"
	"gotta/internal/i18n"
)

// createUserSpace makes a new space from a UI action and immediately opens a
// default tab in it so newly created spaces stay visible in the left navigator.
func (w *Workspace) createUserSpace(source string, herdr bool, name string) {
	if herdr {
		if hs, ok := w.srcs.get(source).(*herdrSource); ok {
			if w.addSourceSpace(hs, name) {
				w.newTabInCurrentSpace()
			}
		}
		return
	}
	prev := w.curSpaceKey()
	sp := w.addOwnSpace(source, name)
	w.newTabInCurrentSpace()
	if len(w.spaceTabs(sp.Key)) == 0 {
		w.pruneOwnSpace(sp.Key)
		if prev != "" {
			w.useSpace(prev)
		}
	}
}

// promptNewSpace asks for a name and makes a space on an ordinary
// machine: the machine row's + and menu both land here.
func (w *Workspace) promptNewSpace(machine string) {
	w.promptText(i18n.T("gotta.space.new_space"), i18n.T("gotta.space.name"),
		i18n.T("gotta.space.new_space"), func(n string) {
			if n = trimSpace(n); n != "" {
				w.createUserSpace(machine, false, n)
			}
		})
}

// promptNewSourceSpace asks for a name and writes a space to a herdr
// machine's document.
func (w *Workspace) promptNewSourceSpace(src Source) {
	w.promptText(i18n.T("gotta.space.new_space"), i18n.T("gotta.space.name"),
		i18n.T("gotta.space.new_space"), func(n string) {
			if n = trimSpace(n); n != "" {
				w.createUserSpace(src.Key(), true, n)
			}
		})
}

// newSpaceOn is the 新建空间 menu item for one machine: the space is
// written to the machine's own list, or to a herdr document when the
// machine is a connection. A machine that is not answering has no
// document to write, so the item is disabled there.
func (w *Workspace) newSpaceOn(m *ui.Menu, source string, herdr bool) {
	item := m.Item(i18n.T("gotta.space.new_space"))
	if herdr {
		if src := w.srcs.get(source); src != nil && src.Status() != SourceOnline {
			item.Disabled(true)
		}
	}
	if item.Chosen() {
		w.promptText(i18n.T("gotta.space.new_space"), i18n.T("gotta.space.name"),
			i18n.T("gotta.space.new_space"), func(n string) {
				if n = trimSpace(n); n != "" {
					w.createUserSpace(source, herdr, n)
				}
			})
	}
}

func (w *Workspace) machineRowMenu(m *ui.Menu, mc navMachine) {
	if mc.src != nil {
		hs, _ := mc.src.(*herdrSource)
		if hs != nil {
			item := m.Item(i18n.T("gotta.outline.reconnect"))
			if hs.Status() == SourceConnecting {
				item.Disabled(true)
			}
			if item.Chosen() {
				w.hcDialSourceWith(hs.opts, hs.Name(), "", false)
			}
			m.Separator()
		}
		w.newSpaceOn(m, mc.key, true)
		return
	}
	w.newSpaceOn(m, mc.key, false)
}

// navCountChip draws a compact, row-tinted numeric tally pill (tab count on
// machines/spaces, pane count on split tabs, agent count in the agents header).
// Keeping the active chip in the row's own tint with readable ink avoids the
// alarming red-dot look of theme accent on healthy rows.
func navCountChip(c *ui.Context, u *ui.Theme, tint ui.Color, n int, active bool, tip string) {
	if n <= 0 {
		return
	}
	bg, fg := u.Text.Alpha(0.065), u.TextMuted.Alpha(0.78)
	if active {
		bg, fg = tint.Alpha(0.22), u.Text.Alpha(0.92)
	}
	r := ui.Row(c).Height(18).MinWidth(20).Padding(0, 5).Radius(4).
		Justify(ui.Center).AlignItems(ui.Center).Background(bg).Shrink(3)
	if active {
		r = r.Border(1, tint.Alpha(0.34))
	} else {
		r = r.Border(1, u.Text.Alpha(0.08))
	}
	if tip != "" {
		r = r.Tooltip(tip)
	}
	r.Children(func() {
		ui.Text(c, fmt.Sprint(n)).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).TextColor(fg).SingleLine()
	})
}

// outlineSpaceCount is the small count a machine or space row wears.
func (w *Workspace) outlineSpaceCount(c *ui.Context, u *ui.Theme, tint ui.Color, n int, cur bool) {
	navCountChip(c, u, tint, n, cur, "")
}

// spaceDropOK says whether a drag this space can take is live: a tab of
// another space on the same machine, or a pane the space can stream.
func (w *Workspace) spaceDropOK(sp WSpace) (tabOK, paneOK bool) {
	tabOK = w.tabDrag != nil && w.tabDrag.tab != nil &&
		w.tabMachine(w.tabDrag.tab) == sp.Source &&
		w.isHerdrSpaceKey(w.tabSpace(w.tabDrag.tab)) == w.isHerdrSpace(sp) &&
		w.tabSpace(w.tabDrag.tab) != sp.Key
	paneOK = w.paneDrag != nil && w.paneDrag.src != nil && w.paneDrag.src.Leaf != nil &&
		w.spaceTakes(sp, w.paneDrag.src.Leaf)
	return tabOK, paneOK
}

// paneAgent is the terminal a pane streams when it reports a status:
// nil for local panes and silent shells.
func (w *Workspace) paneAgent(t *Tab, pn *PaneNode) *hc.Terminal {
	if pn == nil || pn.Leaf == nil {
		return nil
	}
	addr := hcPaneAddr(pn.Leaf)
	if addr == "" {
		return nil
	}
	src := w.srcs.get(w.tabMachine(t))
	hs, ok := src.(*herdrSource)
	if !ok || hs.sub == nil {
		return nil
	}
	term := hs.sub.Get(addr)
	if term == nil || term.StatusWord() == "" {
		return nil
	}
	return term
}

// spaceRowMenu is a space's own actions: everything here acts on this
// space, whether or not the strip is showing it.
func (w *Workspace) spaceRowMenu(m *ui.Menu, sp WSpace) {
	isHerdr := w.isHerdrSpace(sp)
	if m.Item(i18n.T("gotta.space.new_tab")).Chosen() {
		w.newTabInSpace(sp)
	}
	m.Separator()
	// A machine holds as many spaces as the person needs: the menu of
	// any one of them can make another on the same machine.
	w.newSpaceOn(m, sp.Source, isHerdr)
	m.Separator()
	if m.Item(i18n.T("terminal.menu.split_pane_right")).Chosen() {
		w.splitInSpace(sp, DirH)
	}
	if m.Item(i18n.T("terminal.menu.split_pane_down")).Chosen() {
		w.splitInSpace(sp, DirV)
	}
	// An ordinary space is the user's own, and a herdr space's name is
	// theirs too: both are renamed here. Closing is real either way —
	// the tabs end, and a herdr space leaves its machine's document —
	// so it asks first. This machine's default space is the floor of
	// the machine and has neither; a herdr machine with no document
	// space yet has nothing to rename or close either.
	own := !isHerdr && sp.ID != localSpaceID
	herdr := isHerdr && sp.Source != "" && sp.ID != "_"
	if own {
		// A group is told apart by its colour before its name, so the
		// colour sits beside the name in the menu. Ungrouping empties
		// the drawer onto the machine's floor: the tabs go on living,
		// only the label goes.
		m.Separator()
		m.Submenu(i18n.T("gotta.space.colour"), func(sm *ui.Menu) {
			if sm.Item(i18n.T("gotta.space.colour_none")).Checked(sp.Color == "").Chosen() {
				w.setOwnSpaceColour(sp.Source, sp.ID, "")
			}
			for _, tc := range TabColors {
				if sm.Item(tc.ID).Checked(sp.Color == tc.ID).Chosen() {
					w.setOwnSpaceColour(sp.Source, sp.ID, tc.ID)
				}
			}
		})
		if m.Item(i18n.T("gotta.space.ungroup")).Chosen() {
			w.ungroupSpace(sp)
		}
	}
	if own || herdr {
		m.Separator()
		if m.Item(i18n.T("gotta.space.rename")).Chosen() {
			w.promptTextValue(i18n.T("gotta.space.rename_title"), sp.Name,
				i18n.T("gotta.space.name"), i18n.T("gotta.space.rename_do"), func(n string) {
					if n = trimSpace(n); n != "" {
						if own {
							w.renameOwnSpace(sp.Source, sp.ID, n)
						} else {
							w.renameSourceSpace(sp, n)
						}
					}
				})
		}
		if m.Item(i18n.T("gotta.space.close")).Chosen() {
			w.confirmCloseSpace(sp)
		}
	}
}

// spaceOffline says whether a space sits on a machine that cannot take
// a new tab right now: its + would ask a door that is not there.
func (w *Workspace) spaceOffline(sp WSpace) bool {
	if !w.isHerdrSpace(sp) {
		return false
	}
	src := w.srcs.get(sp.Source)
	return src != nil && src.Status() != SourceOnline
}

// machineOffline says whether a machine cannot take a new space right
// now: a herdr machine that is not answering has no document to write.
func (w *Workspace) machineOffline(machine string) bool {
	src := w.srcs.get(machine)
	return src != nil && src.Status() != SourceOnline
}

func trimSpace(s string) string {
	for len(s) > 0 && (s[0] == ' ' || s[0] == '\t') {
		s = s[1:]
	}
	for len(s) > 0 && (s[len(s)-1] == ' ' || s[len(s)-1] == '\t') {
		s = s[:len(s)-1]
	}
	return s
}
