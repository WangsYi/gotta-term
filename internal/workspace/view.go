package workspace

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"gotta/internal/editorpane"
	"gotta/internal/fonts"
	"gotta/internal/hc"
	"gotta/internal/herdr"
	"gotta/internal/i18n"
	"gotta/internal/icons"

	"gotta/internal/keymap"
	"gotta/internal/settings"
	"gotta/internal/shell"
	"gotta/internal/sshconfig"
	"gotta/internal/termview"
	"gotta/internal/theme"
	"gotta/internal/updater"
)

// TabBarHeight matches Windows Terminal's WinUI 3 TabView title bar height in DIPs.
const TabBarHeight = 40

// ScaledTitleBarHeight returns the unzoomed window title bar height in DIPs
// matching the zoomed tab strip, so Windows' native caption controls stay the
// same height and vertical center as the menu button across zoom levels.
func ScaledTitleBarHeight(zoom float32) int {
	if zoom <= 0 {
		zoom = 1
	}
	return max(24, int(math.Ceil(float64(TabBarHeight)*float64(zoom))))
}

// effectiveTextScale combines the user's UI text scale setting with the
// platform's own accessibility TextScale preference (1.0 when unset).
func effectiveTextScale(c *ui.Context, setting float32) float32 {
	if setting <= 0 {
		setting = fonts.DefaultUITextScale
	}
	if pref := c.Preferences().TextScale; pref > 0 {
		return setting * pref
	}
	return setting
}

func tabBarHeight(c *ui.Context) float32 {
	return max(float32(TabBarHeight), c.TitleBar().Height)
}

func captionBarHeight(c *ui.Context) float32 {
	if th := c.TitleBar().Height; th > 0 {
		return th
	}
	return TabBarHeight
}

const (
	tabMinWidth = 84.0  // two CJK characters and an ellipsis, at least
	tabMaxWidth = 220.0
)

// Eases: entrances are quick (~150 ms) like Warp's, theme changes a
// little slower. All of them are paint-only or a narrow layout anim —
// no springs, so nothing keeps running once settled.
var (
	easeIn    = ui.Animation{Duration: 140 * time.Millisecond}
	easeTheme = ui.Animation{Duration: 250 * time.Millisecond}
)

// TabColors are Warp's TAB_COLOR_OPTIONS (ui_components/color_dot.rs) —
// ANSI red through cyan (palette indices 1..6).
var TabColors = []struct {
	ID    string
	Index int // index into the ANSI palette
}{
	{"red", 1}, {"green", 2}, {"yellow", 3}, {"blue", 4}, {"magenta", 5}, {"cyan", 6},
}

// ShellItem is the new-session menu's listing.
type ShellItem struct {
	ID, Name string
}

// View builds the window's content: the tab bar over the active tab's
// pane tree.
func (w *Workspace) View(c *ui.Context) ui.Element {
	if d := w.paneDrag; d != nil {
		if d.ended {
			w.paneDrag = nil
		} else {
			// The preview is decided per frame: a leaf the pointer left
			// must not keep the last frame's claim on the drop.
			d.dropLeaf, d.dropZone = nil, dropCenter
		}
	}
	w.drainWork()
	w.workMu.Lock()
	w.svc = c.Services()
	if inv := c.Services().Invalidate; inv != nil {
		w.invalidate = inv
	}
	w.workMu.Unlock()
	if !w.setSubbed {
		w.setSubbed = true
		settings.Current().Subscribe(func(settings.Values) {
			syncHCConfig()
			w.changed()
		})
		mygo.Theme.OnUpdated(func() { w.changed() })
	}
	if !w.updateSubbed {
		w.updateSubbed = true
		updater.Default().Subscribe(func(updater.Snapshot) { w.changed() })
	}
	w.ensureHCCoreSubscribed()
	w.shortcuts(c)
	if w.paletteOpen {
		w.paletteKeys(c)
	}
	sv := settings.Current().Values()
	// One text scale for every UI surface: the app's own labels, mygo's
	// widgets, menus and dialogs, multiplied by the OS accessibility
	// text scale. Terminal glyphs keep FontSize.
	fonts.SetTextScale(effectiveTextScale(c, sv.UITextScale))
	// One zoom for the whole window, browser-style: SetZoom rebuilds
	// this frame at the new size before showing it. Unlike the text
	// scale, this also enlarges icons, spacing and the terminal grid.
	c.SetZoom(sv.UIZoom)
	th := w.CurrentTheme()
	c.SetTheme(th.UI())
	c.SetMenuPresentation(ui.PopoverMenus)
	if w.Win != nil && (!w.winDarkSet || w.winDark != th.Dark) {
		w.winDark, w.winDarkSet = th.Dark, true
		src := mygo.ThemeDark
		if !th.Dark {
			src = mygo.ThemeLight
		}
		w.Win.SetWindowButtonsTheme(src)
	}
	root := ui.Column(c).Fill().Children(func() {
		// The sidebar runs the window's full height now: it governs the
		// tab group on the right, so the tab bar sits only over its own
		// group, right of the navigator — the way herdr-app's sidebar
		// runs past the strip it drives.
		ui.Row(c).Fill().Children(func() {
			w.activityBar(c, th.UI())
			// The rail's edge: one faint line between the activity bar
			// and whatever sits beside it, there open or closed.
			ui.Box(c).Width(1).AlignSelf(ui.Stretch).Background(theme.ChromeDivider(th.UI()))
			w.sideSplit(c, th)
		})
		if w.paletteOpen {
			Palette(c, w, th)
		}
		w.confirmDialog(c)
		w.sshDialog(c)
		w.sshAuthDialog(c)
		w.herdrDialog(c)
		w.hcMachineDialog(c)
		w.hcConnDialog(c)
		w.hcVerDialog(c)
		w.hcNoBinDialog(c)
		w.hcDeployDialog(c)
		w.textDialog(c)
		w.updateDialog(c)
		w.hcCoreDialog(c)
	})
	// A live pane drag tracks the pointer from the root — the source
	// leaf's own handlers die when a tab switch unmounts it mid-drag,
	// so position and release both come from polling, not events.
	if d := w.paneDrag; d != nil {
		px, py, over := root.PointerPosition()
		d.x, d.y = px, py
		d.over = over
		if inside, ok := pollCursorInside(w.hwnd()); ok {
			d.over = d.over && inside // GetCursorPos/GetWindowRect is the ground truth
		}
		if !d.pending {
			w.dragHoverTab(px, py)
		}
		// Arm on a down frame (synthetic test pointers never register
		// the OS button — an unarmed poll must not kill their drags).
		if pointerDown() {
			d.armed = true
		} else if d.armed {
			w.finishPaneDrag()
		}
		// Keep frames flowing while the pointer is off-window too, and
		// show the preview in a popup of its own — a chip drawn here would
		// stop at the window's edge, where the surface stops reporting
		// moves.
		root.Draw(func(p *ui.Painter, r ui.Rect) {
			p.After(33 * time.Millisecond)
		})
		if d2 := w.paneDrag; d2 != nil && !d2.pending && d2.src != nil && d2.src.Leaf != nil && w.Win != nil {
			if sx, sy, ok := cursorScreenPos(); ok {
				dragChipFollow(d2.src.paneLabel(), sx+14, sy+18)
			}
		}
	}
	// A tab-row drag polls the same way: the row's own events die once
	// the pointer leaves the window, so release + position come from
	// the OS, and a ghost chip names the tab being torn out.
	if d := w.tabDrag; d != nil {
		px, py, over := root.PointerPosition()
		d.x, d.y = px, py
		d.over = over
		if inside, ok := pollCursorInside(w.hwnd()); ok {
			d.over = d.over && inside
		}
		if d.pending {
			dx, dy := d.x-d.pressX, d.y-d.pressY
			if dx*dx+dy*dy > 16 {
				d.pending = false
			}
		}
		down := pointerDown()
		if down {
			d.armed = true
		}
		// A release can surface three ways: the OS button poll (real
		// pointers, possibly off-window), the engine drag ending (its
		// Dragging flag dropping — the only signal injected input that
		// never touches GetAsyncKeyState produces), or a 2s staleness
		// timeout that just drops the drag.
		if d.ended || d.armed && !down {
			w.finishTabDrag()
		} else if !down && time.Since(d.t0) > 2*time.Second {
			w.tabDrag = nil // synthetic or lost press — stop pinning frames
			dragChipHide()
		}
		root.Draw(func(p *ui.Painter, r ui.Rect) {
			p.After(33 * time.Millisecond)
		})
		// The preview is a popup window of its own, not a chip drawn in
		// this one: the pointer leaves this window's surface at its edge,
		// and a drag that crosses to another window would leave the chip
		// stuck at the border. It sits under the pointer's tip.
		if d2 := w.tabDrag; d2 != nil && !d2.pending && d2.tab != nil && w.Win != nil {
			if sx, sy, ok := cursorScreenPos(); ok {
				dragChipFollow(d2.tab.Title(), sx+14, sy+18)
			}
		}
	}
	return root
}

// ActiveSettingsPane returns the settings leaf in the active tab, if any.
func (w *Workspace) ActiveSettingsPane() *SettingsPane {
	t := w.ActiveTab()
	if t == nil || t.Focused == nil {
		return nil
	}
	sp, _ := t.Focused.Leaf.(*SettingsPane)
	return sp
}

// CurrentTheme resolves the theme the settings select: the named theme,
// or the OS-appearance light/dark pair when SyncWithOS is on.
func (w *Workspace) CurrentTheme() *theme.Theme {
	v := settings.Current().Values()
	name := v.Theme
	if v.SyncWithOS {
		if mygo.Theme.IsDark() {
			name = v.SelectedDarkTheme
		} else {
			name = v.SelectedLightTheme
		}
	}
	if wt := theme.Find(name); wt != nil {
		th := *wt.Resolve()
		th.UIFont = v.UIFontName
		w.applyDivider(&th, v)
		return &th
	}
	th := *theme.Dark
	th.UIFont = v.UIFontName
	w.applyDivider(&th, v)
	return &th
}

// applyDivider puts the pane-divider settings on a theme: the split
// widgets read them from the ui.Theme the window paints with. An empty
// or malformed color falls back to a line that stays visible between
// panes full of text; the thickness is clamped to what the split layout
// can share.
func (w *Workspace) applyDivider(th *theme.Theme, v settings.Values) {
	if c, ok := theme.ParseColor(v.PaneDividerColor); ok {
		th.DividerColor = c
	} else {
		th.DividerColor = theme.DividerDefault(th)
	}
	th.DividerWidth = v.PaneDividerWidth
	if th.DividerWidth < 1 {
		th.DividerWidth = 1
	}
	if th.DividerWidth > 8 {
		th.DividerWidth = 8
	}
}

// content draws the active tab's pane tree, right of the sidebar.
func (w *Workspace) content(c *ui.Context, th *theme.Theme) {
	t := w.ActiveTab()
	if t == nil {
		w.emptySpacePage(c, th)
		return
	}
	ui.Box(c).Grow(1).FillWidth().Children(func() {
		if t.Maxed {
			w.leafView(c, th, t, t.Focused, true)
			return
		}
		// A tab mirroring a herdr server owns the whole session, so it
		// carries a navigator: the server's workspaces above, that
		// workspace's tabs beside them, the active tab's panes below.
		if hu := w.herdrTabState(t); hu != nil {
			ui.Column(c).Fill().Children(func() {
				w.herdrBar(c, th, hu)
				ui.Box(c).Grow(1).FillWidth().Children(func() { w.tabBody(c, th, t) })
			})
			return
		}
		w.tabBody(c, th, t)
	})
}

// tabBody is a tab's content area: the normal pane tree, or a herdr
// client's stream with its bar.
func (w *Workspace) tabBody(c *ui.Context, th *theme.Theme, t *Tab) {
	if hu := w.hcTabState(t); hu != nil {
		w.hcBody(c, th, t, hu)
		return
	}
	w.nodeView(c, th, t, t.Root)
}

// sideSplit is the full-height sidebar and the tab area beside it. The
// navigator governs the tab group on the right, so both run the
// window's whole height and the tab bar sits only over its own group.
// The sidebar slides in and out as one piece; once settled, the
// divider between it and the tab area stays draggable.
func (w *Workspace) sideSplit(c *ui.Context, th *theme.Theme) {
	right := func() {
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Fill().Children(func() {
			w.tabBar(c, th)
			w.content(c, th)
		})
	}
	var e *explorer
	if w.explorer != nil || w.explorerOpen {
		e = w.explorerFor()
	}
	if e == nil || (!w.explorerOpen && e.frac <= 0.01) {
		right()
		return
	}
	row := ui.Row(c).Grow(1).Shrink(1).MinWidth(0).FillHeight()
	if !e.seen {
		row.Jump("sw", e.frac)
		e.seen = true
	}
	target := float32(0)
	if w.explorerOpen {
		target = 1
	}
	frac := row.AnimateTo("sw", target, ui.Animation{Duration: 200 * time.Millisecond})
	e.frac = frac
	if !w.explorerOpen && frac <= 0.01 {
		e.seen = false // closed: the next open re-jumps
	}
	row.Children(func() {
		if frac <= 0.01 {
			right()
			return
		}
		sp := e.width * frac
		u := th.UI()
		uiSplitPercent(c, &sp, &e.split, splitOpts{
			width: 1,
			color: theme.ChromeDivider(u),
		}, func() {
			w.sidePanelView(c, u)
		}, right).MinWidth(0).Fill()
		if frac >= 0.99 {
			e.width = sp // the divider binds through once settled
		}
	})
}

func (w *Workspace) nodeView(c *ui.Context, th *theme.Theme, t *Tab, n *PaneNode) {
	if n.Leaf != nil {
		w.leafView(c, th, t, n, false)
		return
	}
	uiSplitPercent(c, &n.Percent, &n.split, splitOpts{
		vertical: n.Dir != DirH,
		width:    th.DividerWidth,
		color:    th.DividerColor,
	}, func() { w.nodeView(c, th, t, n.Ch[0]) }, func() { w.nodeView(c, th, t, n.Ch[1]) }).Fill()
}

// leafView draws a pane and records its bounds (focus navigation and
// click-to-focus use them).
func (w *Workspace) leafView(c *ui.Context, th *theme.Theme, t *Tab, n *PaneNode, solo bool) {
	p := n.Leaf
	v := settings.Current().Values()
	if fp, ok := p.(interface {
		SetDim(bool)
		SetFocused(bool)
	}); ok {
		fp.SetDim(v.DimInactivePanes && t.LeafCount() > 1 && n != t.Focused && !solo)
		fp.SetFocused(n == t.Focused || solo)
	}
	if ap, ok := p.(interface {
		ApplySettings(string, float32, float32, bool, bool, bool, bool, *theme.Theme)
	}); ok {
		key := fmt.Sprintf("%s|%s|%g|%g|%v|%v|%v|%v", th.Name, v.FontName, v.FontSize, v.LineHeight, v.CursorBlink, v.AudibleBell, v.CopyOnSelect, v.DimInactivePanes)
		if n.confKey != key {
			n.confKey = key
			ap.ApplySettings(v.FontName, v.FontSize, v.LineHeight, v.CursorBlink, v.AudibleBell, v.CopyOnSelect, v.DimInactivePanes, th)
		}
	}
	if ep, ok := p.(*editorpane.Pane); ok {
		ep.ApplyTheme(th)
		ep.ApplyFont(edFontFamily(v), v.EditorFontSize, v.EditorLineHeight)
		ep.ApplyOptions(v.EditorTabSize, v.EditorSoftWrap, v.EditorLineNumbers)
	}
	box := ui.Box(c).Fill().Clip()
	if !n.entered {
		box.Jump("in", 0.35)
		n.entered = true
	}
	box = box.Opacity(box.AnimateTo("in", 1, easeIn))
	hov := box.Hovered()
	box = box.Children(func() {
		p.View(c)
		w.dropZones(c, n)
		// Per-pane controls: one top-center pull-tab shown when the
		// pointer is over the pane (or while dragging / while its menu
		// is open). Collapsed, it shows only the bare grip icon; hovering
		// the cue expands symmetrically into split, grip, ⋯ and ×.
		dragging := w.paneDrag != nil && w.paneDrag.src == n
		menuOpen := n.menuOpen
		if !solo && (hov || dragging || menuOpen) {
			w.paneTools(c, t, n, dragging, menuOpen)
		}
	})
	box.HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind == ui.InputPointerDown {
			if n != t.Focused {
				// Focus on press like a real terminal does, but without
				// invalidating: a rebuild between down and up would abort
				// a selection drag the press started. The terminal's own
				// repaint invalidations apply the focus change.
				t.Focused = n
				if _, isTerm := p.(*termview.Pane); !isTerm {
					w.changed()
				}
			}
		}
		return false
	})
	box.Bind(&n.hnd)
	if b := n.hnd.Bounds(c); b.W > 0 {
		t.bounds[n] = b
	}
}

// --- tab bar ---------------------------------------------------------------

func (w *Workspace) tabBar(c *ui.Context, th *theme.Theme) {
	t := c.Theme()
	barH, capH := tabBarHeight(c), captionBarHeight(c)
	var h ui.Handle
	bar := ui.Row(c).Height(barH).FillWidth().MinWidth(0).Bind(&h).DragWindow().Clip()
	bar = bar.Background(bar.AnimateColor("bg", t.Surface, easeTheme))
	bar = bar.HandleInput(func(ev ui.InputEvent) bool {
		// The strip scrolls like Windows Terminal's: the wheel walks the
		// space's tabs while they overflow.
		if ev.Kind != ui.InputScroll {
			return false
		}
		if n := len(w.spaceTabs(w.curSpaceKey())); n > 0 {
			if ev.DY > 0 {
				w.tabScroll++
			} else if ev.DY < 0 {
				w.tabScroll--
			}
			if w.tabScroll < 0 {
				w.tabScroll = 0
			}
			if w.tabScroll > n-1 {
				w.tabScroll = n - 1
			}
			w.changed()
			return true
		}
		return false
	})
	bar.Children(func() {
		// The strip's room, from the window's current size: the bar's own
		// committed bounds are a frame behind, which on a resize or the
		// sidebar's slide laid tabs out over the buttons beside them.
		avail := h.Bounds(c).W
		if winW, _ := c.Size(); winW > 0 {
			row := winW - (activityRailWidth + 1) // the activity rail and its edge line
			avail = row
			if e := w.explorerFor(); e != nil && (w.explorerOpen || e.frac > 0.01) {
				// The sidebar takes its percentage of the row, sliding
				// in with frac, plus the 1 DIP split divider.
				avail -= row*(e.width/100)*e.frac + 1
			}
			// SplitPercent enforces a minimum pane width on the sidebar, so
			// last frame's laid-out bar width may be narrower than row*frac.
			if bW := h.Bounds(c).W; bW > 0 && bW < avail {
				avail = bW
			}
		}
		if avail <= 0 {
			avail = 1100 // first frame
		}
		// What the tabs must leave alone: the + and the app menu, and the
		// room the native window buttons take — the engine measures it.
		reserved := 76 + c.TitleBar().Right
		if w.updateBadgeShown(updater.Default().Snapshot()) {
			reserved += 86
		}
		if w.switcherShown() {
			// The space chip and the + beside it take their width out of
			// what the strip has for tabs.
			reserved += spaceChip + 12 + 28
		}
		// The strip shows one space's tabs: the work area the sidebar
		// switched to. Another space's tabs wait under their space, the
		// way herdr-app keeps a machine's screens apart.
		vis := w.spaceTabs(w.curSpaceKey())
		n := len(vis)
		room := avail - reserved
		// Overflow, Windows Terminal style: every tab shrinks toward the
		// min width first; once even that no longer fits, the strip
		// scrolls behind a pair of end arrows (and the wheel).
		scrolling := n > 0 && float32(n)*tabMinWidth > room
		fit, width := n, float32(tabMaxWidth)
		if n > 0 {
			if room < float32(n)*tabMaxWidth {
				width = room / float32(n)
			}
			if width < tabMinWidth {
				scrolling = true
				fit = int((room - 2*tabScrollArrowW) / tabMinWidth)
				if fit < 1 {
					fit = 1
				}
				width = tabMinWidth
			}
		}
		if !scrolling {
			fit = n
			w.tabScroll = 0
			w.tabScrollFor = w.Active
		} else {
			// The visible window follows the tab the person is in — when
			// the active tab changes, not while they are scrolling.
			if w.tabScrollFor != w.Active {
				w.tabScrollFor = w.Active
				for k, gi := range vis {
					if gi == w.Active {
						if k < w.tabScroll {
							w.tabScroll = k
						}
						if k >= w.tabScroll+fit {
							w.tabScroll = k - fit + 1
						}
						break
					}
				}
			}
			if w.tabScroll > n-fit {
				w.tabScroll = n - fit
			}
			if w.tabScroll < 0 {
				w.tabScroll = 0
			}
		}
		// Keep the scrollable/animating left strip in a shrinking, clipped
		// flex container so overflowing tabs or a sliding sidebar can never
		// shove the pinned app menu into the native window controls.
		ui.Row(c).Grow(1).Shrink(1).MinWidth(0).Height(barH).AlignItems(ui.Center).Clip().Children(func() {
			if w.switcherShown() {
				ui.Box(c).Width(2)
				w.spaceSwitcher(c, th)
				// The connection + sits on the chip's right: the pair is
				// "where I am" and "somewhere else to be".
				ui.Box(c).Width(2)
				w.newConnButton(c, th)
				ui.Box(c).Width(6)
			}
			// The arrows mount always and animate their width: mounting them
			// only when the strip overflows would shift every tab's position
			// id, snapping in-flight width animations — the "jump".
			w.tabScrollArrow(c, th, true, scrolling, w.tabScroll > 0, func() {
				if w.tabScroll > 0 {
					w.tabScroll--
					w.changed()
				}
			})
			for k := w.tabScroll; k < w.tabScroll+fit && k < n; k++ {
				w.tabItem(c, th, vis[k], width)
			}
			w.tabScrollArrow(c, th, false, scrolling, w.tabScroll+fit < n, func() {
				if w.tabScroll+fit < n {
					w.tabScroll++
					w.changed()
				}
			})
			// The + rides the strip's end — beside the last tab, where the
			// next one goes; the app menu stays pinned at the bar's right end.
			w.newTabButtons(c, th)
		})
		ui.Row(c).Height(capH).AlignSelf(ui.Start).Shrink(0).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Width(6).Shrink(0)
			w.updateBadge(c, th)
			w.menuButton(c, th)
			ui.Box(c).Width(6).Shrink(0)
			// TitleBarHidden's native min/max/close buttons sit over the
			// bar's right end; the engine says how much room they take.
			ui.Box(c).Width(c.TitleBar().Right).Height(capH).Shrink(0)
		})
	})
}

// tabScrollArrowW is the width of one of the strip's end arrows.
const tabScrollArrowW = 18.0

// tabScrollArrow is one end of a scrolling strip: it walks the visible
// window one tab over, dim when it can move no further. It keeps its
// place in the row at zero width while the strip does not scroll, so
// mounting it never shifts the tabs' ids.
func (w *Workspace) tabScrollArrow(c *ui.Context, th *theme.Theme, start, shown, live bool, on func()) {
	t := c.Theme()
	ar := ui.Row(c).Height(tabBarHeight(c)).Shrink(0).Justify(ui.Center).AlignItems(ui.Center).Clip()
	ar = ar.Width(ar.AnimateTo("aw", arrowWidth(shown), easeIn))
	ar = ar.Opacity(ar.AnimateTo("ao", arrowOpacity(shown, live), easeIn))
	if live && shown {
		ar = ar.Cursor(ui.CursorPointer)
		if ar.Hovered() {
			ar = ar.Background(ui.Hex("#1e1e22"))
		}
	}
	ar.Children(func() {
		ic := icons.ChevEnd
		if start {
			ic = icons.ChevStart
		}
		ui.Icon(c, ic).Size(12, 12).TextColor(t.Text)
	}).HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind == ui.InputPointerDown && live && shown {
			on()
			return true
		}
		return false
	})
}

func arrowWidth(shown bool) float32 {
	if shown {
		return tabScrollArrowW
	}
	return 0
}

func arrowOpacity(shown, live bool) float32 {
	switch {
	case !shown:
		return 0
	case !live:
		return 0.35
	}
	return 1
}

func (w *Workspace) tabItem(c *ui.Context, th *theme.Theme, i int, width float32) {
	t := c.Theme()
	if i < 0 || i >= len(w.Tabs) {
		// A menu choice can shrink the strip inside the frame that laid
		// it out; the next frame draws the shorter strip.
		return
	}
	tab := w.Tabs[i]
	active := i == w.Active

	if tab.Pinned {
		width = TabBarHeight // icon-only, square pinned tab
	}
	el := ui.Row(c).Height(tabBarHeight(c)).Padding(0, 4, 0, 8).Gap(6).AlignItems(ui.Center).Clip()
	if !tab.entered {
		el.Jump("in", 0.35)
		el.Jump("w", width)
		tab.entered = true
		tab.lastZoom = c.Zoom()
	} else if tab.lastZoom != c.Zoom() {
		el.Jump("w", width)
		tab.lastZoom = c.Zoom()
	}
	wAnim := el.AnimateTo("w", width, easeIn)
	el = el.Opacity(el.AnimateTo("in", 1, easeIn)).Width(wAnim)
	if tab.Pinned {
		el = el.Justify(ui.Center)
	}
	tab.stripBounds = el.Bounds() // pane-drag tab-switch hit rect
	if d := w.paneDrag; d != nil && !d.pending && i != w.Active &&
		d.x >= tab.stripBounds.X && d.x < tab.stripBounds.X+tab.stripBounds.W &&
		d.y >= tab.stripBounds.Y && d.y < tab.stripBounds.Y+tab.stripBounds.H {
		el = el.Background(t.Accent.Alpha(0.20))
	}
	hov := el.Hovered()
	el.Children(func() {
		if tab.Pinned {
			if tab.Color != "" {
				ui.Box(c).Size(8, 8).Radius(4).Background(w.colorFor(tab.Color))
			} else if title := tab.Title(); title != "" {
				ui.Text(c, string([]rune(title)[0])).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(t.TextMuted)
			}
			return
		}
		if tab.Color != "" {
			ui.Box(c).Size(8, 8).Radius(4).Background(w.colorFor(tab.Color))
		}
		// A client tab says so in the strip too: the glyph is the mode,
		// its colour is the state, so a blocked agent is visible without
		// opening the sidebar.
		if hu := w.hcTabState(tab); hu != nil {
			mark := t.Accent
			tip := i18n.T("gotta.outline.herdr_badge", 0)
			switch {
			case hu.connecting:
				mark = t.TextMuted
			case hu.offline || hu.sub == nil:
				mark = ui.Hex("#e05561")
			case hu.blocked > 0:
				mark = ui.Hex("#e05561")
			}
			ui.Icon(c, icons.Terminal).Size(11, 11).TextColor(mark).Tooltip(tip)
		}
		if tab.editing {
			ui.TextInput(c, &tab.editBuf).Width(80).Focus().OnSubmit(func() {
				tab.Rename = tab.editBuf
				// A name the user typed is theirs: a client tab stops
				// naming itself after its mode and machine.
				tab.named = strings.TrimSpace(tab.editBuf) != ""
				tab.editing = false
			})
		} else {
			mw := wAnim - 44
			if mw < 30 { // two CJK characters and an ellipsis
				mw = 30
			}
			titleColor := t.Text
			if !active {
				titleColor = t.TextMuted
			}
			ui.Text(c, tab.Title()).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(titleColor).SingleLine().Ellipsis("…").MaxWidth(mw)
		}
		ui.Spacer(c)
		// The close x shows on the active or hovered tab, as Warp's tabs
		// do; Absolute keeps it from taking layout space in a narrow tab.
		// It fills the tab's height so it's a generous hit target.
		if active || hov {
			x := ui.Row(c).Absolute().Top(0).Bottom(0).Right(0).Width(26).Justify(ui.Center).AlignItems(ui.Center)
			if x.Hovered() {
				x = x.Background(ui.Hex("#3a3a3f"))
			}
			x.Children(func() {
				ui.Icon(c, icons.Close).Size(12, 12).TextColor(t.TextMuted)
			})
			x.Cursor(ui.CursorPointer).HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind == ui.InputPointerDown {
					w.RequestCloseTab(i)
					return true
				}
				return false
			})
		}
	})
	// A tab holding a machine's panes says which machine on hover: the
	// strip is the space's, and the space already names its machine, so
	// a marker in the title's tail only added a red-looking dot to every
	// tab of a herdr space — and, on a narrow tab, sat under the close
	// button.
	if name := w.tabSourceName(tab); name != "" {
		el = el.Tooltip(i18n.T("gotta.outline.from_machine", name))
	}
	if active {
		el = el.Background(t.Background)
	} else if hov {
		el = el.Background(ui.Hex("#1e1e22"))
	} else {
		el = el.BorderEndWidth(1).BorderColor(theme.ChromeDivider(t))
	}
	el.Drag(i)
	if _, over := ui.DragOver[int](el); over {
		el = el.BorderStartWidth(2).BorderColor(t.Accent)
	}
	if from, ok := ui.Drop[int](el); ok && from != i {
		w.MoveTab(from, i)
	}
	// The engine drag (el.Drag above) ending is itself a release signal
	// — the only one injected input produces, since it never shows up in
	// GetAsyncKeyState. Defer the commit to the View poll so position and
	// over are fresh and Tabs isn't mutated mid-build.
	if d := w.tabDrag; d != nil && d.tab == tab && !d.pending && !el.Dragging() {
		d.ended = true
	}
	el.HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
			px, py := tab.stripBounds.X+ev.X, tab.stripBounds.Y+ev.Y
			w.tabDrag = &tabDrag{tab: tab, x: px, y: py, pressX: px, pressY: py, t0: time.Now(), pending: true, over: true}
			// The delay is the engine drop's head start: a tab released
			// on an outline space row commits there first, and the
			// release must find the drag already taken.
			w.watchRelease(120*time.Millisecond, func() {
				if w.tabDrag != nil {
					w.finishTabDrag()
				}
			})
			w.Activate(i)
			if fp := tab.Focused; fp != nil && fp.Leaf != nil {
				if foc, ok2 := fp.Leaf.(interface{ Focus() }); ok2 {
					foc.Focus()
				}
			}
			if ev.Clicks >= 2 {
				w.editTabName(tab)
			}
			return true
		}
		return false
	})
	el.PopoverMenu(func(m *ui.Menu) { w.tabMenu(m, i) })
}

func (w *Workspace) colorFor(id string) ui.Color {
	for _, tc := range TabColors {
		if tc.ID == id {
			return theme.Dark.Normal[tc.Index]
		}
	}
	return theme.Dark.Accent
}

func (w *Workspace) tabMenu(m *ui.Menu, i int) {
	t := w.Tabs[i]
	pinLabel, pinTo := i18n.T("workspace.tab.pin_tab"), true
	if t.Pinned {
		pinLabel, pinTo = i18n.T("workspace.tab.unpin_tab"), false
	}
	if m.Item(pinLabel).Chosen() {
		if pinTo {
			w.PinTab(i)
		} else {
			w.UnpinTab(i)
		}
	}
	if m.Item(i18n.T("workspace.tab.rename_tab")).Chosen() {
		w.editTabName(t)
	}
	if m.Item(i18n.T("workspace.tab.reset_tab_name")).Chosen() {
		w.resetTabName(t)
	}
	m.Submenu(i18n.T("gotta.tab.set_color"), func(sm *ui.Menu) {
		if sm.Item(i18n.T("workspace.tab.default_no_color")).Chosen() {
			t.Color = ""
		}
		for _, tc := range TabColors {
			if sm.Item(tc.ID).Chosen() {
				t.Color = tc.ID
			}
		}
	})
	// Move entries hide when the move would cross the pinned/unpinned
	// boundary or the tab list bounds (Warp's can_move_tab).
	if i < len(w.Tabs)-1 && w.Tabs[i+1].Pinned == t.Pinned &&
		m.Item(i18n.T("workspace.tab.move_tab_right")).Chosen() {
		w.MoveTab(i, i+1)
	}
	if i > 0 && w.Tabs[i-1].Pinned == t.Pinned &&
		m.Item(i18n.T("workspace.tab.move_tab_left")).Chosen() {
		w.MoveTab(i, i-1)
	}
	m.Separator()
	if m.Item(i18n.T("workspace.tab.move_to_window")).Disabled(w.isHerdrTab(t)).Chosen() {
		w.DetachTab(i)
	}
	m.Separator()
	if m.Item(i18n.T("terminal.menu.split_pane_right")).Chosen() {
		_ = t.Split(w, DirH, true)
	}
	if m.Item(i18n.T("terminal.menu.split_pane_down")).Chosen() {
		_ = t.Split(w, DirV, true)
	}
	m.Separator()
	if m.Item(i18n.T("workspace.tab.copy_tab_title")).Chosen() {
		w.writeClip(t.Title())
	}
	if tp := w.tabTerm(t); tp != nil {
		if m.Item(i18n.T("workspace.tab.copy_working_directory")).Chosen() {
			w.writeClip(tp.CWD())
		}
		if b := tp.Sess.GitBranch(); b != "" && m.Item(i18n.T("workspace.tab.copy_branch")).Chosen() {
			w.writeClip(b)
		}
	}
	m.Separator()
	// The closes shrink w.Tabs, and a menu choice is reported while the
	// frame that draws the strip is building: defer them past the build,
	// or the strip would keep drawing tabs that are already gone.
	if m.Item(i18n.T("workspace.tab.close_tab")).Chosen() {
		w.post(func() { w.RequestCloseTab(i) })
	}
	if m.Item(i18n.T("workspace.tab.close_other_tabs")).Disabled(len(w.spaceTabs(w.tabSpace(t))) < 2).Chosen() {
		w.post(func() { w.CloseOtherTabs(i) })
	}
	if m.Item(i18n.T("workspace.tab.close_tabs_to_the_right")).Disabled(w.spaceTabsRightOf(t) == 0).Chosen() {
		w.post(func() { w.CloseTabsRight(i) })
	}
}

// tabTerm is the tab's focused terminal pane, nil for non-terminal leaves.
func (w *Workspace) tabTerm(t *Tab) *termview.Pane {
	if t != nil && t.Focused != nil {
		if tp, ok := t.Focused.Leaf.(*termview.Pane); ok {
			return tp
		}
	}
	return nil
}

// newTabButtons is the strip's one +: a tab in the space the strip
// shows. Connecting a machine is not a tab and does not live here —
// the navigator's head carries it while the sidebar is open, the space
// chip's neighbour while it is closed.
func (w *Workspace) newTabButtons(c *ui.Context, th *theme.Theme) {
	t := c.Theme()

	plusEl := ui.Row(c).Height(tabBarHeight(c)).Shrink(0).Padding(0, 6).AlignItems(ui.Center)
	if plusEl.Hovered() {
		plusEl = plusEl.Background(ui.Hex("#1e1e22"))
	}
	plusEl.Children(func() {
		ui.Icon(c, icons.Plus).Size(12, 12).TextColor(t.Text)
	}).Cursor(ui.CursorPointer).Tooltip(i18n.T("gotta.outline.new_tab")).HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind == ui.InputPointerDown {
			var n *PaneNode
			if at := w.ActiveTab(); at != nil {
				n = at.Focused
			}
			_ = w.addTabLike(n)
			return true
		}
		return false
	})
}

// menuButton is the hamburger at the tab bar's right, left of the native
// window buttons: every feature the keymap exposes has a visible entry
// here, as Warp's app menu does.
func (w *Workspace) menuButton(c *ui.Context, th *theme.Theme) {
	t := c.Theme()
	el := ui.Row(c).Height(captionBarHeight(c)).AlignSelf(ui.Start).Shrink(0).Padding(0, 8, 0, 8).AlignItems(ui.Center)
	if el.Hovered() {
		el = el.Background(ui.Hex("#1e1e22"))
	}
	el.Children(func() {
		ui.Icon(c, icons.Menu).Size(16, 16).TextColor(t.TextMuted)
	}).Label(i18n.T("gotta.menu.main_menu")).Cursor(ui.CursorPointer).Tooltip(i18n.T("gotta.menu.main_menu")).PopoverMenuButton(w.appMenu)
}

// newSessionMenu lists the shells a new tab can start, SSH hosts from
// ~/.ssh/config, plus reopening the last closed session: the + chevron
// and the app menu share it. Herdr connections get their own submenu:
// this machine, the saved ones, and what this machine offers without
// asking — every WSL distro and every ssh config host.
func (w *Workspace) newSessionMenu(m *ui.Menu) {
	m.Submenu(i18n.T("gotta.hc.menu"), func(sm *ui.Menu) {
		// This machine opens its own core: no picker behind the one
		// row that names it already.
		if sm.Item(i18n.T("gotta.hc.local")).Chosen() {
			w.hcOpen(hc.Options{}, "")
		}
		if conns := LoadHCConns(); len(conns) > 0 {
			sm.Separator()
			for _, cn := range conns {
				cn := cn
				if sm.Item(cn.Label()).Chosen() {
					w.hcOpenConn(cn)
				}
			}
		}
		if wsls := hcAutoWsl(); len(wsls) > 0 {
			sm.Submenu("WSL", func(wm *ui.Menu) {
				for _, cn := range wsls {
					cn := cn
					if wm.Item(cn.Name).Chosen() {
						w.hcOpenConn(cn)
					}
				}
			})
		}
		if hosts := hcAutoSSH(); len(hosts) > 0 {
			sm.Submenu(i18n.T("gotta.hc.auto_ssh"), func(hm *ui.Menu) {
				for _, cn := range hosts {
					cn := cn
					if hm.Item(cn.Name).Chosen() {
						w.hcOpenConn(cn)
					}
				}
			})
		}
		sm.Separator()
		if sm.Item(i18n.T("gotta.hc.custom")).Chosen() {
			w.connAsk = &hcConnAsk{open: true}
			w.changed()
		}
		if sm.Item(i18n.T("gotta.hc.manage")).Chosen() {
			w.connAsk = &hcConnAsk{open: true, manage: true}
			w.changed()
		}
		if sm.Item(i18n.T("gotta.hc.core_manage")).Chosen() {
			w.OpenHCCoreManager()
		}
	})
	m.Separator()
	for _, sh := range shell.Available() {
		if m.Item(sh.Name).Chosen() {
			// A distro already on screen is where it lives: land in its
			// space instead of listing it a second time.
			if strings.HasPrefix(sh.ID, "wsl:") && w.jumpToMachine(sh.ID) {
				continue
			}
			dir := ""
			if at := w.ActiveTab(); at != nil {
				dir = at.FocusedCWD()
			}
			_ = w.AddTabShell(sh.ID, dir)
		}
	}
	m.Submenu(i18n.T("gotta.menu.ssh"), func(sm *ui.Menu) {
		// The herdr client is gated: hidden while it is not usable.
		if herdrEnabled && sm.Item(i18n.T("gotta.herdr.connect_action")).Chosen() {
			w.herdrAsk = &herdrAsk{open: true}
			w.changed()
		}
		if sm.Item(i18n.T("gotta.ssh.custom")).Chosen() {
			w.sshAsk = &sshAsk{open: true, save: true}
			w.changed()
		}
		if hosts := sshconfig.Hosts(sshconfig.ConfigFile()); len(hosts) > 0 {
			sm.Separator()
			for _, h := range hosts {
				h := h
				if sm.Item(h.Label()).Chosen() {
					// A host this window is already talking to: show its
					// space rather than open a second machine for it.
					if w.jumpToMachine("ssh:" + h.Alias) {
						continue
					}
					w.AddTabSSH(h)
				}
			}
		}
	})
	m.Separator()
	if m.Item(i18n.T("workspace.new_session.reopen_closed_session")).Disabled(len(w.closed) == 0).Chosen() {
		w.ReopenClosedSession()
	}
}

// menuItem adds a keymap action to the menu under its binding's label,
// with the live shortcut shown.
func (w *Workspace) menuItem(m *ui.Menu, action string) {
	lbl := action
	for _, b := range keymap.Defaults {
		if b.Action == action {
			lbl = b.Label()
			break
		}
	}
	it := m.Item(lbl)
	if ch := w.EffectiveChord(action); ch != "" {
		if mods, key, err := keymap.Chord(ch); err == nil {
			it.Shortcut(mods, key)
		}
	}
	if it.Chosen() {
		w.Run(action)
	}
}

// appMenu is the main menu: session creation, the palette and finders,
// view toggles, pane layout, settings and window control.
func (w *Workspace) appMenu(m *ui.Menu) {
	t := w.ActiveTab()
	w.menuItem(m, "tab:new")
	w.menuItem(m, "window:new")
	m.Submenu(i18n.T("gotta.menu.new_session"), w.newSessionMenu)
	m.Separator()
	w.menuItem(m, "command-palette")
	w.menuItem(m, "file:open-palette")
	w.menuItem(m, "explorer:toggle")
	m.Separator()
	m.Submenu(i18n.T("gotta.menu.split_pane"), func(m *ui.Menu) {
		w.menuItem(m, "pane:split-right")
		w.menuItem(m, "pane:split-down")
		w.menuItem(m, "pane:split-left")
		w.menuItem(m, "pane:split-up")
	})
	if m.Item(i18n.T("settings.keybinding.toggle_maximize_active_pane")).Checked(t != nil && t.Maxed).Chosen() {
		w.ToggleMaximize()
	}
	if m.Item(i18n.T("menu.synchronize_inputs")).Checked(w.syncInputs).Chosen() {
		w.syncInputs = !w.syncInputs
		w.changed()
	}
	m.Separator()
	if m.Item(i18n.T("menu.settings")).Chosen() {
		w.OpenSettingsPage(settingPages[0])
	}
	snap := updater.Default().Snapshot()
	updLabel := i18n.T("gotta.update.check")
	if snap.Status == updater.StatusAvailable && snap.Release != nil {
		updLabel = i18n.T("gotta.update.available_menu", snap.Release.Version)
	}
	if m.Item(updLabel).Chosen() {
		if w.updateBadgeShown(snap) {
			w.OpenUpdateDialog()
		} else {
			w.CheckForUpdates()
		}
	}
	m.Separator()
	if m.Item(i18n.T("workspace.binding.close_window")).Chosen() {
		w.RequestCloseWindow()
	}
}

// closePaneAction closes the focused pane of t the way its tab needs:
// a client tab's pane is a stream of a core terminal, so closing it
// ends that terminal on the core; a mirrored tab's pane lives on the
// server; a local pane is only this window's. Every close — the
// shortcut, the pane menu — goes through here.
func (w *Workspace) closePaneAction(t *Tab) {
	if t == nil {
		return
	}
	// An editor pane is always local to this window even when split into an
	// hc or herdr tab, so closing it never asks the remote core/server.
	if t.Focused != nil {
		if _, isEd := t.Focused.Leaf.(*editorpane.Pane); isEd {
			w.requestClosePane(t, t.Focused)
			return
		}
	}
	if hu := w.hcTabState(t); hu != nil {
		w.hcClosePane(t, hu)
		return
	}
	if hu := w.herdrTabState(t); hu != nil {
		// A mirrored tab's panes live on the server: closing one here
		// has to close it there, or the mirror drifts.
		if id := hu.focusedPaneID(w); id != "" {
			w.herdrOp(func(c *herdr.Client) error { return c.ClosePane(id) })
		}
		return
	}
	w.requestClosePane(t, t.Focused)
}

// requestClosePane closes a leaf after the close confirmations the
// settings gate: unsaved editor changes and running commands.
func (w *Workspace) requestClosePane(t *Tab, n *PaneNode) {
	if n == nil || n.Leaf == nil {
		return
	}
	// A pane streaming a machine is not this window's process: closing
	// it means ending the terminal out there, then taking the pane away.
	if n.Source != "" {
		w.requestCloseSourcePane(t, n)
		return
	}
	if ep, ok := n.Leaf.(*editorpane.Pane); ok && ep.HasDirty() {
		w.askClose(i18n.T("gotta.confirm.close_editor"), i18n.T("gotta.confirm.unsaved"), i18n.T("workspace.dialog.yes_close"), 1, func() {
			t.ClosePane(w, n)
		})
		return
	}
	running := 0
	if rc, ok := n.Leaf.(interface{ RunningCommands() int }); ok {
		running = rc.RunningCommands()
	}
	w.askClose(i18n.T("workspace.dialog.close_pane.title"), i18n.T("workspace.dialog.running_suffix"), i18n.T("workspace.dialog.yes_close"), running, func() {
		t.ClosePane(w, n)
	})
}

// focusedTerm is the focused leaf when it's a terminal pane.
func (w *Workspace) focusedTerm() *termview.Pane {
	t := w.ActiveTab()
	if t == nil || t.Focused == nil {
		return nil
	}
	if tp, ok := t.Focused.Leaf.(*termview.Pane); ok {
		return tp
	}
	return nil
}

// focusedEditor is the focused leaf when it's an editor pane.
func (w *Workspace) focusedEditor() *editorpane.Pane {
	t := w.ActiveTab()
	if t == nil || t.Focused == nil {
		return nil
	}
	if ep, ok := t.Focused.Leaf.(*editorpane.Pane); ok {
		return ep
	}
	return nil
}

// --- shortcuts -------------------------------------------------------------

// shortcutable is the chord a binding registers as a window shortcut:
// builtin keys the terminal binds itself (Ctrl+C copy/^\x03, Ctrl+V
// paste) register nothing — unless the user rebound them.
func (w *Workspace) shortcutable(b keymap.Binding) string {
	chord := w.EffectiveChord(b.Action)
	if b.Builtin && chord == b.Win {
		return ""
	}
	// Chords belong to the surface they act on. The editor's keys save
	// and navigate only while an editor holds the focus; the terminal's
	// only while a terminal does — a window claim on the wrong surface
	// would eat the key before the pane's own handler ever saw it.
	// kimi-code binds Ctrl+S too, and the editor wants its Ctrl+V.
	if strings.HasPrefix(b.Action, "editor:") && w.focusedEditor() == nil {
		return ""
	}
	if strings.HasPrefix(b.Action, "terminal:") && w.focusedTerm() == nil {
		return ""
	}
	return chord
}

func (w *Workspace) shortcuts(c *ui.Context) {
	for _, b := range keymap.Defaults {
		chord := w.shortcutable(b)
		if chord == "" {
			continue
		}
		mods, key, err := keymap.Chord(chord)
		if err != nil {
			continue
		}
		action := b.Action
		if !actionEnabled(action) {
			continue
		}
		c.OnShortcut(mods, key, func() { w.Run(action) })
	}
}

// Run dispatches a keymap action.
func (w *Workspace) Run(action string) {
	t := w.ActiveTab()
	switch action {
	case "hc:open":
		w.openHCClient()
	case "herdr:connect":
		if herdrEnabled {
			w.herdrAsk = &herdrAsk{open: true}
			w.changed()
		}
	case "tab:new":
		var n *PaneNode
		if t != nil {
			n = t.Focused
		}
		_ = w.addTabLike(n)
	case "session:close":
		w.closePaneAction(t)
	case "terminal:paste":
		if tp := w.focusedTerm(); tp != nil {
			tp.Paste()
		}
	case "terminal:reset":
		if tp := w.focusedTerm(); tp != nil {
			tp.ResetInput()
		}
	case "input:focus":
		if tp := w.focusedTerm(); tp != nil {
			tp.Focus()
		}
	case "session:reopen":
		w.ReopenClosedSession()
	case "tab:next":
		w.ActivateDelta(1)
	case "tab:prev":
		w.ActivateDelta(-1)
	case "tab:last":
		w.ActivateLast()
	case "tab:move-left":
		w.MoveActive(-1)
	case "tab:move-right":
		w.MoveActive(1)
	case "pane:split-right":
		w.splitPane(t, DirH, true)
	case "pane:split-down":
		w.splitPane(t, DirV, true)
	case "pane:split-left":
		w.splitPane(t, DirH, false)
	case "pane:split-up":
		w.splitPane(t, DirV, false)
	case "pane:focus-left":
		if t != nil {
			t.NavigatePane(w, 0)
		}
	case "pane:focus-right":
		if t != nil {
			t.NavigatePane(w, 1)
		}
	case "pane:focus-up":
		if t != nil {
			t.NavigatePane(w, 2)
		}
	case "pane:focus-down":
		if t != nil {
			t.NavigatePane(w, 3)
		}
	case "pane:next", "pane:cycle-next":
		w.NavNext()
	case "pane:prev", "pane:cycle-prev":
		w.NavPrev()
	case "pane:maximize":
		w.ToggleMaximize()
	case "window:new":
		if w.OnNewWindow != nil {
			w.OnNewWindow()
		}
	case "tab:rename":
		w.editTabName(t)
	case "command-palette":
		w.OpenPalette()
	case "settings:open":
		w.OpenSettingsPage("Appearance")
	case "app:check-updates":
		w.CheckForUpdates()
	case "hc:manage-core":
		w.OpenHCCoreManager()
	case "explorer:toggle":
		w.ToggleExplorer()
	case "git:toggle":
		w.ToggleGit()
	case "editor:save":
		if t != nil && t.Focused != nil {
			if ep, ok := t.Focused.Leaf.(*editorpane.Pane); ok {
				_ = ep.Save()
			}
		}
	case "editor:goto-line":
		if ep := w.focusedEditor(); ep != nil {
			// the editor's own Ctrl+G find-line UI isn't in MyGo's editor
			// yet; the find bar covers in-file navigation.
			_ = ep
		}
	case "window:close":
		w.RequestCloseWindow()
	}
	if len(action) == 5 && action[0] == 't' && action[4] >= '1' && action[4] <= '8' {
		w.Activate(int(action[4] - '1'))
	}
}
