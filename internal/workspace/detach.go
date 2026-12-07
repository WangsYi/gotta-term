package workspace

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"gotta/internal/editorpane"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/keymap"
	"gotta/internal/settings"
	"gotta/internal/theme"
)

// detached is an editor pane popped out into a window of its own. Its
// window draws the pane with a slim dock bar; closing the window or the
// dock button re-embeds the pane into the workspace it came from.
type detached struct {
	ws     *Workspace
	pane   *editorpane.Pane
	win    *mygo.Window
	home   *Tab        // the tab it left; re-docks there while still open
	ask    *confirmAsk // this window's confirm dialog
	svc           ui.Services // the window's services, for pane invalidations
	title         string      // last title pushed to the window
	docked        bool        // pane is back in a tab; closing no longer docks
	exited        bool        // pane exited (its last file closed); the window closes
}

// DetachEditor moves the editor pane ep out of its tab into a new
// window.
func (w *Workspace) DetachEditor(ep *editorpane.Pane) {
	for _, t := range w.Tabs {
		for _, n := range t.Leaves() {
			if n.Leaf == ep {
				if d := w.detachLeaf(t, n, ep); d != nil {
					if w.onDetached != nil {
						w.onDetached(d)
					} else {
						w.newDetachedWindow(d)
					}
				}
				return
			}
		}
	}
}

// pullLeaf removes n from t's split tree so its leaf can move elsewhere.
// An only-leaf local tab gets a fresh shell pane so the window keeps a
// live tab; an hc/herdr only-leaf tab clears its root cleanly; a split
// leaf's sibling takes its space.
func (w *Workspace) pullLeaf(t *Tab, n *PaneNode) bool {
	if n == t.Root {
		if w.hcTabState(t) != nil || w.herdrTabState(t) != nil {
			t.Root = nil
			t.Focused = nil
			t.Maxed = false
			return true
		}
		p, err := w.newPaneIn(w.Shell, n.Leaf.CWD())
		if err != nil {
			return false // no spare pane to hold the tab: keep the leaf put
		}
		p.OnExit(func() { w.post(func() { w.paneExited(t, p) }) })
		t.Root = &PaneNode{Leaf: p}
		t.Focused = t.Root
		t.Maxed = false
		return true
	}
	parent, which := t.parentOf(n)
	if parent == nil {
		return false
	}
	sib := parent.Ch[1-which]
	*parent = *sib
	switch t.Focused {
	case n:
		t.Focused = firstLeaf(parent)
	case sib:
		t.Focused = parent
	}
	t.Maxed = false
	return true
}

// detachLeaf pulls the pane's node out of the tree — the pane keeps
// running under the window it gets next.
func (w *Workspace) detachLeaf(t *Tab, n *PaneNode, ep *editorpane.Pane) *detached {
	if !w.pullLeaf(t, n) {
		return nil
	}
	d := &detached{ws: w, pane: ep, home: t}
	w.detached = append(w.detached, d)
	ep.SetTabsTop(true) // the window's title bar hosts the file tabs
	w.wireDetached(d)
	return d
}

// detachedEditor returns this workspace's live popped-out editor
// window, preferring one popped out from t.
func (w *Workspace) detachedEditor(t *Tab) *detached {
	var any *detached
	for _, d := range w.detached {
		if d.docked || d.exited || d.pane == nil {
			continue
		}
		if d.home == t {
			return d
		}
		if any == nil {
			any = d
		}
	}
	return any
}

// newDetachedWindow puts the pane's window on screen. Closing it —
// button or title bar — docks the pane back.
func (w *Workspace) newDetachedWindow(d *detached) {
	d.win = mygo.NewWindow(mygo.WindowOptions{
		Title:          d.pane.Title(),
		Width:          960,
		Height:         700,
		TitleBarStyle:  mygo.TitleBarHidden,
		TitleBarHeight: ScaledTitleBarHeight(settings.Current().Values().UIZoom),
		Content:        ui.View(func(c *ui.Context) { d.view(c) }),
	})
	d.win.OnClose(func(e *mygo.CloseEvent) { w.dockEditor(d) })
	d.win.OnClosed(func() { d.win = nil })
	w.changed()
}

// wireDetached rebinds the pane's hooks from the workspace to its own
// window: invalidations repaint it, confirms show in it, the last file
// closing shuts it.
func (w *Workspace) wireDetached(d *detached) {
	ep := d.pane
	inv := func() {
		if f := d.svc.Invalidate; f != nil {
			f()
		}
	}
	ep.SetInvalidate(inv)
	ep.SetConfirm(func(title, msg, yes string, fn func()) {
		d.ask = &confirmAsk{open: true, title: title, message: " " + msg, confirm: yes, onYes: fn}
		inv()
	})
	ep.OnTabMenu = nil // the dock bar is the way back, not the tab menu
	ep.OnExit(func() {
		w.post(func() {
			d.exited = true
			w.detachDrop(d)
			if d.win != nil {
				d.win.Close()
			}
		})
	})
}

// view draws the detached window: a dock bar over the pane, its hosted
// menus and confirm dialog, minimal editor shortcuts.
func (d *detached) view(c *ui.Context) {
	w := d.ws
	d.svc = c.Services()
	v := settings.Current().Values()
	// A detached window is still this app's window: it follows the same
	// text scale and the same content zoom as the one it came from.
	fonts.SetTextScale(effectiveTextScale(c, v.UITextScale))
	c.SetZoom(v.UIZoom)
	th := w.CurrentTheme()
	c.SetTheme(th.UI())
	c.SetMenuPresentation(ui.PopoverMenus)
	u := th.UI()
	if mods, key, err := keymap.Chord(w.EffectiveChord("editor:save")); err == nil {
		c.OnShortcut(mods, key, func() { _ = d.pane.Save() })
	}
	d.pane.ApplyTheme(th)
	d.pane.ApplyFont(edFontFamily(v), v.EditorFontSize, v.EditorLineHeight)
	d.pane.ApplyOptions(v.EditorTabSize, v.EditorSoftWrap, v.EditorLineNumbers)
	ui.Column(c).Fill().Background(theme.Canvas(u)).Children(func() {
		// Detached editor: one unified floating rounded card starting cardInset
		// from the window edge, with the file tabs and dock-back button integrated
		// seamlessly inside the card's top row (matching the main workstation).
		bar := c.TitleBar()
		barH, capH := tabBarInnerHeight(c), captionInnerHeight(c)
		ui.Box(c).Grow(1).FillWidth().Padding(cardInset).Children(func() {
			ui.Column(c).Fill().Background(u.Background).
				Radius(10).Border(1, theme.CardBorder(u)).Clip().Children(func() {
				ui.Row(c).Height(barH).FillWidth().Shrink(0).Background(u.Background).
					Padding(0, 0, 0, 4).AlignItems(ui.Center).DragWindow().Children(func() {
					ui.Row(c).Shrink(1).MinWidth(0).Clip().Children(func() {
						d.pane.FileTabs(c)
					})
					ui.Spacer(c)
					ui.Row(c).Height(capH).AlignSelf(ui.Start).Shrink(0).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, icons.PiP).Size(16, 16).TextColor(u.TextMuted).Margin(0, 8).
							Label(i18n.T("gotta.editor.dock_back")).
							Cursor(ui.CursorPointer).Tooltip(i18n.T("gotta.editor.dock_back")).
							OnClick(func() { w.dockEditor(d) })
						if bar.Right > 0 {
							pad := max(bar.Right-cardOuterEdge, 0)
							ui.Box(c).Width(pad).Height(capH).Shrink(0)
						}
					})
				})
				d.pane.View(c).Grow(1)
			})
		})
	})
	if a := d.ask; a != nil && a.open {
		dialogAsk(c, &a.open, a.title, a.message, a.confirm, false, a.onYes)
		if !a.open {
			d.ask = nil
		}
	}
	if d.win != nil {
		if title := d.pane.Title(); title != d.title {
			d.title = title
			d.win.SetTitle(title)
		}
	}
}

// dockEditor re-embeds the pane: into its home tab when that is still
// open, else as a new tab. Its hooks rebind as on creation.
func (w *Workspace) dockEditor(d *detached) {
	if d.docked || d.exited {
		return
	}
	d.docked = true
	ep := d.pane
	ep.SetTabsTop(false)
	w.wireEditorPane(ep)
	if i := indexOf(w.Tabs, d.home); i >= 0 {
		d.home.SplitContent(w, DirH, ep, true)
	} else {
		w.pushTab(ep, "")
	}
	w.detachDrop(d)
	if d.win != nil {
		d.win.Close()
	}
	w.changed()
}

func (w *Workspace) detachDrop(d *detached) {
	for i, x := range w.detached {
		if x == d {
			w.detached = append(w.detached[:i], w.detached[i+1:]...)
			return
		}
	}
}

// RedockAll brings every detached pane back before a save or quit.
func (w *Workspace) RedockAll() {
	for _, d := range append([]*detached(nil), w.detached...) {
		w.dockEditor(d)
	}
	w.detached = nil
}

// ---------------------------------------------------------------------------
// Cross-tab pane drops and whole-tab windows
// ---------------------------------------------------------------------------

// movePaneToTab moves a dragged leaf onto another tab's row: the leaf
// detaches from its home tree (no Close — it keeps running) and splits
// in beside the destination's focused leaf, which gains focus.
func (w *Workspace) movePaneToTab(src *PaneNode, dest *Tab) {
	if src == nil || src.Leaf == nil || dest == nil {
		return
	}
	if !w.hcTakes(dest, src.Leaf) {
		// A machine's tab holds that machine's terminals alone — and a
		// plain tab holds none of a machine's, since it writes nothing
		// the pane's arrangement could be recorded in.
		w.srcErr = i18n.T("gotta.tab.drop_machine")
		w.changed()
		return
	}
	if w.paneDrag != nil {
		w.paneDrag.ended = true
	}
	home := w.tabOf(src)
	if home == nil {
		return
	}
	if home == dest {
		return
	}
	if src == home.Root {
		// Whole-tab move: hand the leaf a fresh tab to live in, else
		// closing home kills it. Simplest path — move onto dest.
		home.Root = nil
	} else {
		parent, which := home.parentOf(src)
		sib := parent.Ch[1-which]
		*parent = *sib
		if home.Focused == sib {
			home.Focused = parent
		}
	}
	// Insert beside the destination's focused leaf (or as its root).
	var srcNode *PaneNode
	if dest.Root == nil {
		srcNode = src
		dest.Root = srcNode
		dest.Focused = srcNode
	} else {
		dst := dest.Focused
		if dst == nil {
			dst = firstLeaf(dest.Root)
		}
		// The node travels rather than a fresh one built from its
		// leaf: it carries the name and the machine its stream comes
		// from, and a dragged pane must not lose either.
		srcNode = src
		focused := *dst
		focused.hnd, focused.dragH, focused.confKey = ui.Handle{}, ui.Handle{}, ""
		*dst = PaneNode{Dir: DirH, Percent: 50, Source: focused.Source}
		dst.Ch[0], dst.Ch[1] = &focused, srcNode
		dest.Focused = srcNode
	}
	// The pane's hooks now name its new home: its exit closes that tab.
	w.wireLeaf(dest, srcNode)
	// An emptied home tab closes; the moved tab activates.
	if home.Root == nil || (home.Root.Leaf == nil && len(home.Leaves()) == 0) {
		home.Root = nil
		w.forgetSpaceTab(home)
		for i, x := range w.Tabs {
			if x == home {
				w.Tabs = append(w.Tabs[:i], w.Tabs[i+1:]...)
				if w.Active >= len(w.Tabs) {
					w.Active = len(w.Tabs) - 1
				}
				break
			}
		}
	}
	for i, x := range w.Tabs {
		if x == dest {
			w.Activate(i)
			break
		}
	}
	if len(w.Tabs) == 0 {
		_ = w.addTabLike(nil)
	}
	// The pane left one arrangement and joined another: both trees
	// changed, and the machine's document is where the change counts.
	// A tab the document has not arranged yet gets its entry first, so
	// the joined pane has somewhere to be read back from.
	w.ensureSourceTabDoc(dest)
	w.syncSourceTab(home)
	w.syncSourceTab(dest)
	w.changed()
}

// tabOf reports which tab's split tree owns node n.
func (w *Workspace) tabOf(n *PaneNode) *Tab {
	for _, t := range w.Tabs {
		if t.rootHas(n) {
			return t
		}
	}
	return nil
}

// rootHas reports whether n lives in this tab's tree.
func (t *Tab) rootHas(n *PaneNode) bool {
	for _, l := range t.Leaves() {
		if l == n {
			return true
		}
	}
	return false
}

// DetachTab hands tab i to the app, which opens it in a window of its
// own — Warp's "drag tab out to new window". That window is a full one
// (tab strip, explorer, palette, shortcuts: OnTearOff builds it on an
// Adopt-ed workspace), not a stripped-down viewer, and the tab's panes
// keep their live sessions: an in-process move, the PTYs can't cross a
// process boundary anyway.
func (w *Workspace) DetachTab(i int) { w.tearOffTab(i, 0, 0, false) }

// DropTabAt hands tab i to the app when another of its windows lies
// under the screen point it was released at, reporting whether it did —
// a tab dragged from one window and released over another moves there,
// as in Windows Terminal.
func (w *Workspace) DropTabAt(i int, sx, sy int32) bool {
	return w.tearOffTab(i, sx, sy, true)
}

func (w *Workspace) isHerdrTab(t *Tab) bool {
	if t == nil {
		return false
	}
	if w.isHerdrSpaceKey(w.tabSpace(t)) {
		return true
	}
	for _, n := range t.Leaves() {
		if n.Source != "" {
			return true
		}
	}
	return false
}

// tearOffTab takes tab i out of the strip and gives it away: to the
// window it was dropped on when the app reports one, else to a window of
// its own. Herdr-backed tabs stay in their workspace: a new workspace
// cannot safely take over the source and its live pane hooks.
func (w *Workspace) tearOffTab(i int, sx, sy int32, atPoint bool) bool {
	if i < 0 || i >= len(w.Tabs) {
		return false
	}
	t := w.Tabs[i]
	if w.isHerdrTab(t) {
		return false
	}
	if atPoint && w.OnDropTab != nil && w.OnDropTab(t, sx, sy) {
		w.removeTab(i)
		return true
	}
	if w.OnTearOff == nil {
		return false
	}
	w.removeTab(i)
	w.OnTearOff(t, sx, sy)
	return true
}

// removeTab drops tab i from the strip. An emptied strip has nothing left
// to show — its window is the one the tab was dragged out of, so it
// closes, as Windows Terminal's does; a window that cannot close (no
// hook) keeps a fresh tab instead of going blank.
func (w *Workspace) removeTab(i int) {
	if i >= 0 && i < len(w.Tabs) {
		w.forgetSpaceTab(w.Tabs[i])
	}
	w.Tabs = append(w.Tabs[:i], w.Tabs[i+1:]...)
	if w.Active >= len(w.Tabs) {
		w.Active = len(w.Tabs) - 1
	}
	if len(w.Tabs) == 0 {
		if w.OnLastTabClosed != nil {
			w.OnLastTabClosed()
			return
		}
		_ = w.addTabLike(nil)
	}
	// Indexes shift on removal, and the Active that named the tab gone
	// may now name one of another space — a tab the strip never shows.
	w.fixActive()
	w.changed()
}
