package workspace

import (
	"github.com/egoist/mygo/ui"

	"gotta/internal/hc"
	"gotta/internal/i18n"
)

// A herdr tab is a layout, not a terminal: herdr gives a person tabs to
// arrange terminals in, and a tab can hold one pane or several side by
// side. The core keeps terminals, not layouts — the layout is the
// client's — so the tabs live here, beside the connection, and the
// sidebar is where they are switched.
//
// Every client tab starts with one herdr tab. A new terminal opens a tab
// of its own, the way herdr's + does; a split adds a pane to the tab on
// screen. Closing a tab's last pane closes the tab, and the last tab
// closes the client.
type hcTab struct {
	// name is what the person called this tab. Empty is not a missing
	// name but herdr's own state: a tab nobody renamed is called by
	// its number.
	name string
	// num is the tab's public number, handed out in order. Numbers are
	// never reused — closing tab 2 does not turn tab 3 into 2 — which
	// is what makes "go to tab 3" mean the same thing all session.
	num     int
	root    *PaneNode
	focused *PaneNode
}

// ensureTabs makes sure the client has at least one herdr tab: a
// fixture, or a client built before tabs existed, has none. Tabs that
// predate the numbering get one here, in order.
func (hu *hcUI) ensureTabs() {
	if hu == nil {
		return
	}
	if len(hu.tabs) == 0 {
		hu.tabs = []*hcTab{{}}
		hu.cur = 0
	}
	for _, g := range hu.tabs {
		if g.num == 0 {
			g.num = hu.takeNum()
		}
	}
}

// takeNum hands out the next tab number. Numbers come from the highest
// one in use, so a restored session keeps counting where it stopped.
func (hu *hcUI) takeNum() int {
	for _, g := range hu.tabs {
		if g.num >= hu.nextNum {
			hu.nextNum = g.num + 1
		}
	}
	if hu.nextNum < 1 {
		hu.nextNum = 1
	}
	n := hu.nextNum
	hu.nextNum++
	return n
}

// newTab adds a tab at the end and gives it the next number. An empty
// name is herdr's "call it by its number".
func (hu *hcUI) newTab(name string) *hcTab {
	hu.ensureTabs()
	g := &hcTab{name: name, num: hu.takeNum()}
	hu.tabs = append(hu.tabs, g)
	return g
}

// stash saves the layout on screen into the herdr tab it belongs to.
// Every switch away from a tab goes through here, so coming back finds
// the tree as it was.
func (hu *hcUI) stash() {
	if hu == nil || hu.on == nil || hu.cur < 0 || hu.cur >= len(hu.tabs) {
		return
	}
	hu.tabs[hu.cur].root, hu.tabs[hu.cur].focused = hu.on.Root, hu.on.Focused
}

// hcUseTab shows herdr tab i: the layout on screen is kept where it
// came from, and the one coming in takes its place.
func (w *Workspace) hcUseTab(hu *hcUI, i int) {
	if hu == nil || hu.on == nil || i < 0 || i >= len(hu.tabs) || i == hu.cur {
		return
	}
	hu.stash()
	hu.cur = i
	g := hu.tabs[i]
	hu.on.Root, hu.on.Focused = g.root, g.focused
	hu.on.bounds = map[*PaneNode]ui.Rect{}
	hu.sel = ""
	if g.focused != nil && g.focused.Leaf != nil {
		hu.sel = hu.ids[g.focused.Leaf]
	}
	hu.on.Rename = hu.title()
	w.changed()
}

// hcMountInNewTab puts a terminal in a tab of its own. When show is
// false the view stays where it is: a terminal an agent started belongs
// in the tree, not in the way of the keyboard.
func (w *Workspace) hcMountInNewTab(t *Tab, hu *hcUI, addr string, show bool) error {
	return w.hcMountInNewTabNamed(t, hu, addr, show, "")
}

// hcMountInNewTabNamed is the same with the tab's name: a new tab made
// by hand is named (or numbered) before its terminal arrives.
func (w *Workspace) hcMountInNewTabNamed(t *Tab, hu *hcUI, addr string, show bool, name string) error {
	if t == nil || hu == nil || addr == "" {
		return nil
	}
	prev, prevRoot, prevFocus := hu.cur, t.Root, t.Focused
	hu.stash()
	g := hu.newTab(name)
	hu.cur = len(hu.tabs) - 1
	t.Root, t.Focused = nil, nil
	t.bounds = map[*PaneNode]ui.Rect{}
	err := w.hcMount(t, hu, addr, false, DirH)
	if err != nil {
		// A tab whose terminal never arrived is not a tab: take it back
		// so the strip does not grow an empty chip per failure.
		hu.tabs = hu.tabs[:len(hu.tabs)-1]
		hu.cur = prev
		t.Root, t.Focused = prevRoot, prevFocus
		t.bounds = map[*PaneNode]ui.Rect{}
		hu.sel = ""
		if prevFocus != nil && prevFocus.Leaf != nil {
			hu.sel = hu.ids[prevFocus.Leaf]
		}
		return err
	}
	g.root, g.focused = t.Root, t.Focused
	if !show {
		hu.cur = prev
		t.Root, t.Focused = prevRoot, prevFocus
		t.bounds = map[*PaneNode]ui.Rect{}
		hu.sel = ""
		if prevFocus != nil && prevFocus.Leaf != nil {
			hu.sel = hu.ids[prevFocus.Leaf]
		}
		w.changed()
	}
	return err
}

// hcDropCurrentTab closes the herdr tab on screen after its panes are
// gone: the neighbour takes its place, and the last one closes the
// window tab. The panes themselves are unbound by the caller.
func (w *Workspace) hcDropCurrentTab(hu *hcUI) {
	if hu == nil || hu.on == nil || hu.cur < 0 || hu.cur >= len(hu.tabs) {
		return
	}
	hu.tabs = append(hu.tabs[:hu.cur], hu.tabs[hu.cur+1:]...)
	if len(hu.tabs) == 0 {
		w.CloseTab(indexOfTab(w.Tabs, hu.on))
		return
	}
	if hu.cur >= len(hu.tabs) {
		hu.cur = len(hu.tabs) - 1
	}
	// Loading the neighbour goes through the same door a click uses, but
	// the tree on screen was just emptied: stash first so the empty tree
	// is not written over a real one.
	g := hu.tabs[hu.cur]
	hu.on.Root, hu.on.Focused = g.root, g.focused
	hu.on.bounds = map[*PaneNode]ui.Rect{}
	hu.sel = ""
	if g.focused != nil && g.focused.Leaf != nil {
		hu.sel = hu.ids[g.focused.Leaf]
	}
	w.changed()
}

// hcCloseTab ends the programs a herdr tab holds and drops the tab: a
// neighbour takes its place, and the last tab closes the client. This is
// herdr's tab close — closing a tab ends its terminals — as opposed to
// closing the window tab, which only stops watching.
func (w *Workspace) hcCloseTab(hu *hcUI, i int) {
	if hu == nil || hu.on == nil || hu.c == nil || i < 0 || i >= len(hu.tabs) {
		return
	}
	g := hu.tabs[i]
	panes := tabPanes(g)
	cur := i == hu.cur
	if cur {
		g.root, g.focused = hu.on.Root, hu.on.Focused
	}
	go func() {
		for _, n := range panes {
			if n.Leaf == nil {
				continue
			}
			if addr := hu.ids[n.Leaf]; addr != "" {
				_ = w.hcEndTerminal(hu, addr)
			}
		}
		w.post(func() {
			if w.hcs[hu.on] != hu {
				return
			}
			for _, n := range panes {
				if n.Leaf == nil {
					continue
				}
				hu.expectLost(n.Leaf)
				hu.unbind(n.Leaf)
				n.Leaf.Close()
			}
			if cur {
				if len(hu.tabs) == 1 {
					w.CloseTab(indexOfTab(w.Tabs, hu.on))
					return
				}
				w.hcDropCurrentTab(hu)
			} else {
				hu.tabs = append(hu.tabs[:i], hu.tabs[i+1:]...)
				if i < hu.cur {
					hu.cur--
				}
			}
			hu.on.Rename = hu.title()
			w.changed()
		})
	}()
}

// hcRenameTab names a tab the way herdr does: a prompt holding the
// current name, and an empty answer puts the tab back on the program
// running in it. The prompt's placeholder is the very name the strip
// and the tree show, so a tab never answers to two names at once.
func (w *Workspace) hcRenameTab(hu *hcUI, i int) {
	if hu == nil || i < 0 || i >= len(hu.tabs) {
		return
	}
	g := hu.tabs[i]
	w.promptTextOptional(i18n.T("gotta.outline.rename_tab"), g.name, hu.tabLabel(g),
		i18n.T("gotta.outline.rename"), func(name string) {
			if w.hcs[hu.on] != hu {
				return
			}
			g.name = name
			if hu.on != nil {
				hu.on.Rename = hu.title()
			}
			w.changed()
		})
}

// hcMoveTab puts a tab at another place in the strip — herdr's tab.move,
// which is what a drag across the chips commits.
func (w *Workspace) hcMoveTab(hu *hcUI, from, to int) {
	if hu == nil || from == to || from < 0 || to < 0 || from >= len(hu.tabs) || to >= len(hu.tabs) {
		return
	}
	hu.stash()
	cur := hu.tabs[hu.cur]
	g := hu.tabs[from]
	rest := make([]*hcTab, 0, len(hu.tabs)-1)
	rest = append(rest, hu.tabs[:from]...)
	rest = append(rest, hu.tabs[from+1:]...)
	out := make([]*hcTab, 0, len(hu.tabs))
	out = append(out, rest[:to]...)
	out = append(out, g)
	out = append(out, rest[to:]...)
	hu.tabs = out
	for i, x := range hu.tabs {
		if x == cur {
			hu.cur = i
			break
		}
	}
	w.changed()
}

// hcAddPaneToTab mounts a terminal beside the focused pane of the tab on
// screen: a split is the tab's, not a new tab.
func (w *Workspace) hcAddPaneToTab(hu *hcUI, addr string, dir int) error {
	return w.hcMount(hu.on, hu, addr, true, dir)
}

// tabOf finds the herdr tab a terminal is on, -1 when no tab holds it.
// A terminal lives in exactly one tab; showing it means showing that
// tab, not adding a second pane for the same stream.
func (hu *hcUI) tabOf(addr string) int {
	if hu == nil || addr == "" {
		return -1
	}
	for i, g := range hu.tabs {
		for _, t := range hu.tabTerms(g) {
			if t.Address == addr {
				return i
			}
		}
	}
	return -1
}

// tabPanes is a tab's panes in layout order. Empty tabs have none.
func tabPanes(g *hcTab) []*PaneNode {
	if g == nil || g.root == nil {
		return nil
	}
	var out []*PaneNode
	var walk func(n *PaneNode)
	walk = func(n *PaneNode) {
		if n == nil {
			return
		}
		if n.Leaf != nil {
			out = append(out, n)
			return
		}
		walk(n.Ch[0])
		walk(n.Ch[1])
	}
	walk(g.root)
	return out
}

// tabLabel is the one name a herdr tab answers to. herdr app derives it
// in a single place — a hand-given name, else the program running in
// the tab — and every surface that names a tab reads that same string:
// the strip, the outline, the rename prompt. A second naming rule for
// the tree is what once made "标签 3" and "main2" look like two tabs.
//
// num stays as identity: drag, restore, menus, and the fallback when a
// tab holds no readable terminal. It is not a second displayed name.
func (hu *hcUI) tabLabel(g *hcTab) string {
	if g == nil {
		return ""
	}
	if g.name != "" {
		return g.name
	}
	if hu != nil {
		for _, n := range tabPanes(g) {
			if n.Leaf == nil || hu.sub == nil {
				continue
			}
			if addr := hu.ids[n.Leaf]; addr != "" {
				if term := hu.sub.Get(addr); term != nil {
					// A terminal an agent reports for says the
					// agent's name, the way herdr labels a tab by
					// the program in it; anything else says the
					// terminal's own name.
					if term.Status != nil && term.Status.App != "" {
						return term.Status.App
					}
					return hu.paneName(*term)
				}
			}
		}
	}
	if g.num > 0 {
		return i18n.T("gotta.outline.tab_n", g.num)
	}
	return i18n.T("gotta.outline.tab")
}

// tabName is that name by index.
func (hu *hcUI) tabName(i int) string {
	if hu == nil || i < 0 || i >= len(hu.tabs) {
		return ""
	}
	return hu.tabLabel(hu.tabs[i])
}

// hcStepTab moves to the next (d=1) or previous (d=-1) tab, wrapping:
// herdr's tab.next/tab.prev, which the strip's wheel also runs.
func (w *Workspace) hcStepTab(hu *hcUI, d int) {
	if hu == nil || len(hu.tabs) < 2 || d == 0 {
		return
	}
	hu.ensureTabs()
	i := (hu.cur + d) % len(hu.tabs)
	if i < 0 {
		i += len(hu.tabs)
	}
	w.hcUseTab(hu, i)
}

// tabTerms are the core terminals a tab streams, in layout order.
func (hu *hcUI) tabTerms(g *hcTab) []hc.Terminal {
	var out []hc.Terminal
	for _, n := range tabPanes(g) {
		if n.Leaf == nil {
			continue
		}
		addr := hu.ids[n.Leaf]
		if addr == "" {
			continue
		}
		if t := hu.sub.Get(addr); t != nil {
			out = append(out, *t)
		}
	}
	return out
}
