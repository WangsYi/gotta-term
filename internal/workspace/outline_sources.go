package workspace

import (
	"fmt"

	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/hc"
	"gotta/internal/i18n"
)

// createUserSpace makes a new workspace group and immediately opens a default
// tab in it so newly created spaces stay visible in the left navigator.
func (w *Workspace) createUserSpace(_ string, _ bool, name string) {
	prev := w.curSpaceKey()
	sp := w.addOwnSpace("", name)
	w.newTabInCurrentSpace()
	if len(w.spaceTabs(sp.Key)) == 0 {
		w.pruneOwnSpace(sp.Key)
		if prev != "" {
			w.useSpace(prev)
		}
	}
}

// promptNewSpace asks for a name and creates a new workspace group.
func (w *Workspace) promptNewSpace(_ string) {
	w.promptText(i18n.T("gotta.space.new_space"), i18n.T("gotta.space.name"),
		i18n.T("gotta.space.new_space"), func(n string) {
			if n = trimSpace(n); n != "" {
				w.createUserSpace("", false, n)
			}
		})
}

// newSpaceOn adds a "New space" menu item.
func (w *Workspace) newSpaceOn(m *ui.Menu, _ string, _ bool) {
	if m.Item(i18n.T("gotta.space.new_space")).Chosen() {
		w.promptNewSpace("")
	}
}

// navCountChip draws a compact, row-tinted numeric tally pill (tab count on
// spaces, pane count on split tabs, agent count in the agents header).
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

// outlineSpaceCount is the small count a space row wears.
func (w *Workspace) outlineSpaceCount(c *ui.Context, u *ui.Theme, tint ui.Color, n int, cur bool) {
	navCountChip(c, u, tint, n, cur, "")
}

// spaceDropOK reports whether a tab or pane drag can drop onto sp.
func (w *Workspace) spaceDropOK(sp WSpace) (tabOK, paneOK bool) {
	tabOK = w.tabDrag != nil && w.tabDrag.tab != nil &&
		w.tabSpace(w.tabDrag.tab) != sp.Key
	paneOK = w.paneDrag != nil && w.paneDrag.src != nil && w.paneDrag.src.Leaf != nil
	return tabOK, paneOK
}

// paneAgent returns the reporting hc.Terminal for pn via its own source
// (aligning with navAgentFor for mixed-environment split tabs).
func (w *Workspace) paneAgent(t *Tab, pn *PaneNode) *hc.Terminal {
	return w.navTermFor(t, pn)
}

// spaceRowMenu builds the context menu for a workspace group row.
func (w *Workspace) spaceRowMenu(m *ui.Menu, sp WSpace) {
	if m.Item(i18n.T("gotta.space.new_tab")).Chosen() {
		w.newTabInSpace(sp)
	}
	m.Separator()
	w.newSpaceOn(m, "", false)
	m.Separator()
	if m.Item(i18n.T("terminal.menu.split_pane_right")).Chosen() {
		w.splitInSpace(sp, DirH)
	}
	if m.Item(i18n.T("terminal.menu.split_pane_down")).Chosen() {
		w.splitInSpace(sp, DirV)
	}
	var spTab *Tab
	if w.curSpaceKey() == sp.Key {
		spTab = w.ActiveTab()
	} else if vis := w.spaceTabs(sp.Key); len(vis) > 0 {
		if last := w.spaceLastTab[sp.Key]; last != nil {
			for _, idx := range vis {
				if w.Tabs[idx] == last {
					spTab = last
					break
				}
			}
		}
		if spTab == nil {
			spTab = w.Tabs[vis[0]]
		}
	}
	if spTab != nil {
		w.splitEnvMenu(m, spTab, spTab.Focused)
	}
	if sp.ID != localSpaceID {
		m.Separator()
		m.Submenu(i18n.T("gotta.space.colour"), func(sm *ui.Menu) {
			if sm.Item(i18n.T("gotta.space.colour_none")).Checked(sp.Color == "").Chosen() {
				w.setOwnSpaceColour("", sp.ID, "")
			}
			for _, tc := range TabColors {
				if sm.Item(tc.ID).Checked(sp.Color == tc.ID).Chosen() {
					w.setOwnSpaceColour("", sp.ID, tc.ID)
				}
			}
		})
		if m.Item(i18n.T("gotta.space.ungroup")).Chosen() {
			w.ungroupSpace(sp)
		}
		m.Separator()
		if m.Item(i18n.T("gotta.space.rename")).Chosen() {
			w.promptTextValue(i18n.T("gotta.space.rename_title"), sp.Name,
				i18n.T("gotta.space.name"), i18n.T("gotta.space.rename_do"), func(n string) {
					if n = trimSpace(n); n != "" {
						w.renameOwnSpace("", sp.ID, n)
					}
				})
		}
		if m.Item(i18n.T("gotta.space.close")).Chosen() {
			w.confirmCloseSpace(sp)
		}
	}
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
