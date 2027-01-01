package workspace

import (
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"gotta/internal/agentproto"
	"gotta/internal/browserpane"
	"gotta/internal/editorpane"
	"gotta/internal/fonts"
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
	tabMinWidth = 84.0 // two CJK characters and an ellipsis, at least
	tabMaxWidth = 220.0
)

// Eases: entrances are quick (~150 ms) like Warp's, theme changes a
// little slower. All of them are paint-only or a narrow layout anim —
// no springs, so nothing keeps running once settled.
var (
	easeIn    = ui.Animation{Duration: 180 * time.Millisecond, Ease: ternEaseOut}
	easeTheme = ui.Animation{Duration: 260 * time.Millisecond, Ease: ternEase}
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

var (
	debugFrames   = os.Getenv("GOTTA_DEBUG") == "1"
	lastSlowLogNs atomic.Int64
)

// View builds the window's content: the tab bar over the active tab's
// pane tree.
func (w *Workspace) View(c *ui.Context) ui.Element {
	if debugFrames {
		frameStart := time.Now()
		defer func() {
			if d := time.Since(frameStart); d > 8*time.Millisecond {
				nowNs := time.Now().UnixNano()
				prev := lastSlowLogNs.Load()
				if nowNs-prev > int64(250*time.Millisecond) && lastSlowLogNs.CompareAndSwap(prev, nowNs) {
					fmt.Printf("perf: View took %.2fms\n", float64(d.Microseconds())/1000.0)
				}
			}
		}()
	}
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
			w.changed()
		})
		mygo.Theme.OnUpdated(func() { w.changed() })
	}
	if !w.updateSubbed {
		w.updateSubbed = true
		updater.Default().Subscribe(func(updater.Snapshot) { w.changed() })
	}
	if !w.histSubbed {
		w.histSubbed = true
		agentproto.DefaultHistory().OnScanUpdate(func() { w.changed() })
	}
	w.shortcuts(c)
	if w.paletteOpen {
		w.paletteKeys(c)
	}
	if w.settingsOpen && (w.settingsPane == nil || w.settingsPane.capturing == "") {
		c.OnWindowShortcut(0, ui.KeyEscape, func() {
			w.CloseSettings()
		})
	} else if w.quickLaunch != nil && w.quickLaunch.open {
		w.quickLaunchKeys(c)
	} else if ap := w.focusedAgentPane(); ap != nil {
		ap.paneKeys(c)
	}
	sv := settings.Current().Values()
	// One text scale for every UI surface: the app's own labels, mygo's
	// widgets, menus and dialogs, multiplied by the OS accessibility
	// text scale. Terminal glyphs keep FontSize.
	fonts.SetTextScale(effectiveTextScale(c, sv.UITextScale))
	fonts.SetChatFontSize(sv.ChatFontSize)
	w.ensureIdleSleepTicker()
	// One zoom for the whole window, browser-style: SetZoom rebuilds
	// this frame at the new size before showing it. Unlike the text
	// scale, this also enlarges icons, spacing and the terminal grid.
	c.SetZoom(sv.UIZoom)
	th := w.CurrentTheme()
	theme.SetActivePack(th.Pack)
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
	u := th.UI()
	w.sideInputFocused = false
	for _, tab := range w.Tabs {
		if tab != nil {
			tab.stripBounds = ui.Rect{}
			tab.navBounds = ui.Rect{}
		}
	}
	if w.paneDrag != nil && !w.paneDrag.ended {
		w.paneDrag.dropLeaf = nil
	}
	if w.tabDrag != nil && !w.tabDrag.ended {
		w.tabDrag.dropLeaf = nil
	}
	root := ui.Column(c).Fill().Background(u.Background).Children(func() {
		// Kettu workstation: collapsible Left Project Sidebar + Canvas holding
		// minimal Top Context Bar and elevated multi-pane / right workbench cards.
		ui.Row(c).Grow(1).Shrink(1).MinHeight(0).FillWidth().Children(func() {
			w.sideSplit(c, th)
		})
		if w.paletteOpen {
			Palette(c, w, th)
		}
		if w.settingsOpen && w.settingsPane != nil {
			w.settingsOverlay(c, th)
		}
		if w.quickLaunch != nil && w.quickLaunch.open {
			w.quickLaunchOverlay(c, th)
		}
		w.confirmDialog(c)
		w.sshDialog(c)
		w.sshAuthDialog(c)
		w.textDialog(c)
		w.updateDialog(c)
		w.remoteDaemonDialog(c)
		w.memDiagDialog(c)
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
		if px != d.x || py != d.y {
			d.t0 = time.Now()
		}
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
		if !d.pending {
			// When dragging an inactive tab down from the top strip into the
			// pane area, flip back to the tab that was visible before press so
			// its drop zones take over for combining into a split.
			if w.tabDragSrc == "topTabPill" && !d.switchedBack &&
				d.prevTab != nil && d.prevTab != d.tab &&
				w.ActiveTab() == d.tab && w.tabStripBounds.H > 0 &&
				py > w.tabStripBounds.Y+w.tabStripBounds.H+6 {
				d.switchedBack = true
				if prevIdx := indexOf(w.Tabs, d.prevTab); prevIdx >= 0 {
					w.Activate(prevIdx)
					d.dropLeaf = nil
				}
			}
			w.tabDragHoverTab(px, py)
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
		} else if w.Win != nil && !down && time.Since(d.t0) > 2*time.Second {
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

// ActiveSettingsPane returns the open floating Settings modal pane, or the
// settings leaf in the active tab if any.
func (w *Workspace) ActiveSettingsPane() *SettingsPane {
	if w.settingsOpen && w.settingsPane != nil {
		return w.settingsPane
	}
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
		isDark := w.winDark
		if !w.winDarkSet {
			isDark = true
		}
		if w.Win != nil {
			isDark = mygo.Theme.IsDark()
		}
		if isDark {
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
	ui.Box(c).Fill().MinWidth(0).MinHeight(0).Children(func() {
		if t.Maxed {
			w.leafView(c, th, t, t.Focused, true)
			return
		}
		w.tabBody(c, th, t)
	})
}

// tabBody renders the tab's pane tree.
func (w *Workspace) tabBody(c *ui.Context, th *theme.Theme, t *Tab) {
	w.nodeView(c, th, t, t.Root)
}

// Floating card inset and inner top-bar geometry: both the Sidebar Card and
// Main Workspace Card float over the darker obsidian Canvas starting at
// y = cardInset from the top of the window, with their top headers integrated
// seamlessly inside the rounded cards.
const (
	cardInset     = float32(4)
	cardOuterEdge = cardInset + 1 // 4 DIP margin + 1 DIP card border
)

func tabBarInnerHeight(c *ui.Context) float32 {
	capIn := captionInnerHeight(c)
	return max(float32(36), max(tabBarHeight(c)-cardOuterEdge, capIn))
}

func captionInnerHeight(c *ui.Context) float32 {
	h := captionBarHeight(c) - 2*cardOuterEdge
	if h < 12 {
		h = 12
	}
	return h
}

// sideSplit lays out the flush 3-column Orchbee+Rex shell:
// Left Navigator Sidebar | Right Area (TabBar over Center Canvas | Right Inspector Drawer).
func (w *Workspace) sideSplit(c *ui.Context, th *theme.Theme) {
	u := th.UI()
	rightArea := func() {
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Fill().Background(theme.PaneCardBg(u)).Children(func() {
			w.workspaceTopBar(c, th)
			ui.Box(c).Height(1).FillWidth().Background(theme.ChromeDivider(u))
			ui.Box(c).Grow(1).Shrink(1).MinHeight(0).Fill().Children(func() {
				w.bodySplit(c, th)
			})
		})
	}
	var e *explorer
	if w.explorer != nil || w.explorerOpen {
		e = w.explorerFor()
	}
	if e == nil || (!w.explorerOpen && e.frac <= 0.01) {
		rightArea()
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
	frac := row.AnimateTo("sw", target, animDrawer)
	e.frac = frac
	if !w.explorerOpen && frac <= 0.01 {
		e.seen = false
	}
	row.Children(func() {
		if frac <= 0.01 {
			rightArea()
			return
		}
		sp := e.width * frac
		leftCol := func() {
			ui.Column(c).Fill().Background(theme.SidebarBg(u)).Children(func() {
				w.sideCardHeader(c, u)
				w.sidePanelView(c, u)
			})
		}
		uiSplitPercent(c, &sp, &e.split, splitOpts{
			width: 1,
			color: theme.ChromeDivider(u),
		}, leftCol, rightArea).MinWidth(0).Fill()
		if frac >= 0.99 {
			e.width = sp
		}
	})
}

func (w *Workspace) bodySplit(c *ui.Context, th *theme.Theme) {
	u := th.UI()
	if w.rightWidth <= 4 {
		w.rightWidth = 26
	}
	if !w.rightOpen && w.rightFrac <= 0.01 {
		ui.Row(c).Grow(1).Shrink(1).MinHeight(0).Fill().AlignItems(ui.Stretch).Children(func() {
			w.content(c, th)
		})
		return
	}
	row := ui.Row(c).Grow(1).Shrink(1).MinHeight(0).Fill().AlignItems(ui.Stretch)
	if !w.rightSeen {
		row.Jump("rw", w.rightFrac)
		w.rightSeen = true
	}
	target := float32(0)
	if w.rightOpen {
		target = 1
	}
	frac := row.AnimateTo("rw", target, animDrawer)
	w.rightFrac = frac
	if !w.rightOpen && frac <= 0.01 {
		w.rightSeen = false
	}
	row.Children(func() {
		if frac <= 0.01 {
			w.content(c, th)
			return
		}
		drawerPct := w.rightWidth * frac
		centerPct := 100 - drawerPct
		if centerPct < 40 {
			centerPct = 40
		}
		uiSplitPercent(c, &centerPct, &w.rightSplit, splitOpts{
			width: 1,
			color: theme.ChromeDivider(u),
		}, func() {
			ui.Row(c).Fill().MinWidth(0).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
				w.content(c, th)
			})
		}, func() {
			ui.Box(c).Fill().MinWidth(0).MinHeight(0).Children(func() {
				w.rightInspector(c, u)
			})
		}).MinWidth(0).MinHeight(0).Fill()
		if frac >= 0.99 {
			dw := 100 - centerPct
			if dw < 16 {
				dw = 16
			}
			if dw > 48 {
				dw = 48
			}
			w.rightWidth = dw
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
		fp.SetFocused((n == t.Focused || solo) && !w.focusCaptured())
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
		ep.SetLargeFileLimit(int64(max(v.EditorLargeFileMB, 1)) << 20)
		w.syncEditorLSPConfig(ep, v)
	}
	u := th.UI()
	focused := (n == t.Focused || solo) && !w.focusCaptured()
	pad := float32(0)
	rad := float32(0)
	cardBorder := ui.Transparent
	bdW := float32(0)
	st := theme.CurrentStyle()
	if t.LeafCount() > 1 {
		pad = 2
		rad = st.CardRadius
		if rad > 10 {
			rad = 10
		}
		bdW = 1
		cardBorder = theme.PaneCardBorder(u)
		if focused {
			cardBorder = u.Accent.Alpha(0.48)
		}
	}
	outer := ui.Box(c).Fill().Padding(pad, pad, pad, pad).Bind(&n.hnd)
	paneHov := outer.Hovered()
	dragging := w.paneDrag != nil && w.paneDrag.src == n
	outer.Children(func() {
		box := ui.Box(c).Fill().Radius(rad).Background(theme.PaneCardBg(u)).Border(bdW, cardBorder).Clip()
		if !n.entered {
			box.Jump("in", 0.35)
			n.entered = true
		}
		box = box.Opacity(box.AnimateTo("in", 1, easeIn))
		hideHdr := t.LeafCount() == 1 && isUtilityLeaf(p)
		box = box.Children(func() {
			ui.Box(c).Fill().Clip().Children(func() {
				p.View(c)
			})
			w.dropZones(c, n)
			if !hideHdr {
				w.paneTools(c, t, n, paneHov, dragging, n.menuOpen)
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
	})
	if b := n.hnd.Bounds(c); b.W > 0 {
		t.bounds[n] = b
	}
}

// --- Delta architectural top bar with Gotta multi-tab strip -----------------

const (
	stripPadStart  = float32(8)
	stripPadEnd    = float32(6)
	stripPadX      = stripPadStart + stripPadEnd
	stripGap       = float32(4)
	stripBtnW      = float32(26)
	topCtrlSize    = float32(26)
	topCtrlGap     = float32(2)
	topSplitFoldW  = float32(760)
	tabMaxPillW    = float32(188)
)

func (w *Workspace) workspaceTopBar(c *ui.Context, th *theme.Theme) {
	u := c.Theme()
	barH, capH := tabBarHeight(c), captionBarHeight(c)
	bar := ui.Row(c).Height(barH).FillWidth().MinWidth(0).DragWindow().Clip().
		Background(theme.ChromeBg(u)).Bind(&w.topBarHnd)
	at := w.ActiveTab()
	barW := w.topBarHnd.Bounds(c).W
	hasUpdate := w.updateBadgeShown(updater.Default().Snapshot())
	foldSplit := barW > 0 && (barW < topSplitFoldW || (hasUpdate && barW < topSplitFoldW+90))

	bar.Children(func() {
		// Left cluster: expand-sidebar toggle + multi-tab strip + new tab (+) button.
		stripRow := ui.Row(c).Grow(1).Shrink(1).MinWidth(0).Height(barH).Padding(0, stripPadEnd, 0, stripPadStart).Gap(stripGap).
			AlignItems(ui.Center).Clip().Bind(&w.tabStripHnd)
		w.tabStripBounds = w.tabStripHnd.Bounds(c)
		if d := w.paneDrag; d != nil && !d.pending {
			home := w.tabOf(d.src)
			overStrip := rectContains(w.tabStripBounds, d.x, d.y)
			overTab := w.tabUnder(d.x, d.y)
			if home != nil && home.LeafCount() > 1 && overStrip && (overTab == nil || overTab == home) {
				d.detachToTab = true
				stripRow = stripRow.Background(u.Accent.Alpha(0.10)).Border(1, u.Accent.Alpha(0.65)).Radius(6).
					Tooltip(i18n.T("gotta.pane.drop_to_new_tab"))
			} else {
				d.detachToTab = false
			}
		}
		stripW := w.tabStripBounds.W
		if stripW <= 0 {
			if barW > 0 {
				estRight := float32(260)
				if c.TitleBar().Right == 0 {
					estRight = 110
				}
				stripW = max(120, barW-estRight)
			} else {
				stripW = 240
			}
		}
		sideBtnW := float32(0)
		if !w.explorerOpen {
			sideBtnW = stripBtnW
		}
		// stripRow always mounts 4 non-tab siblings: sidebar-open-btn, start arrow, end arrow, addBtn.
		// So for N visible tabs there are N + 3 flex gaps.
		baseAvail := stripW - stripPadX - sideBtnW - stripBtnW - 3*stripGap

		vis := w.spaceTabs(w.curSpaceKey())
		if len(vis) == 0 && len(w.Tabs) > 0 {
			for i := range w.Tabs {
				vis = append(vis, i)
			}
		}
		maxNoArrow := int(baseAvail / (tabMinWidth + stripGap))
		scrollShown := len(vis) > maxNoArrow && len(vis) > 1
		tabSpace := baseAvail
		if scrollShown {
			tabSpace -= 2 * tabScrollArrowW
		}
		maxShow := int(tabSpace / (tabMinWidth + stripGap))
		if maxShow < 1 {
			maxShow = 1
		}
		if !scrollShown && len(vis) <= maxShow {
			tabSpace = baseAvail
		}
		if w.tabScrollFor != w.Active {
			w.tabScrollFor = w.Active
			activePos := -1
			for k, gi := range vis {
				if gi == w.Active {
					activePos = k
					break
				}
			}
			if activePos >= 0 {
				if activePos < w.tabScroll {
					w.tabScroll = activePos
				} else if activePos >= w.tabScroll+maxShow {
					w.tabScroll = activePos - maxShow + 1
				}
			}
		}
		if w.tabScroll > len(vis)-maxShow {
			w.tabScroll = max(0, len(vis)-maxShow)
		}
		if w.tabScroll < 0 {
			w.tabScroll = 0
		}
		end := min(len(vis), w.tabScroll+maxShow)
		shown := end - w.tabScroll
		scrollShown = len(vis) > shown
		if scrollShown {
			tabSpace = baseAvail - 2*tabScrollArrowW
		} else {
			tabSpace = baseAvail
		}
		tabW := float32(160)
		if shown > 0 {
			fitW := (tabSpace - float32(shown)*stripGap) / float32(shown)
			if fitW > tabMaxPillW {
				fitW = tabMaxPillW
			}
			if fitW < 24 {
				fitW = 24
			}
			tabW = fitW
		}

		stripRow.Children(func() {
			ctrlRad := theme.CurrentStyle().ControlRadius
			if !w.explorerOpen {
				sb := ui.Row(c).Key("sidebar-open-btn").Size(stripBtnW, stripBtnW).Radius(ctrlRad).Justify(ui.Center).AlignItems(ui.Center).
					Cursor(ui.CursorPointer).Shrink(0).Tooltip(i18n.T("gotta.sidebar.toggle")).Label(i18n.T("gotta.sidebar.toggle"))
				sbBg := ui.Transparent
				if sb.Hovered() {
					sbBg = theme.PillHover(u)
				}
				animHoverBg(sb, "bg", sbBg).OnClick(func() {
					w.explorerOpen = true
					w.changed()
				}).Children(func() {
					ui.Icon(c, icons.PanelLeftOpen).Size(15, 15).TextColor(u.TextMuted)
				})
			} else {
				ui.Box(c).Key("sidebar-open-btn").Size(0, 0).Shrink(0)
			}

			w.tabScrollArrow(c, th, true, scrollShown, w.tabScroll > 0, func() {
				if w.tabScroll > 0 {
					w.tabScroll--
					w.changed()
				}
			})
			for k := w.tabScroll; k < end; k++ {
				w.topTabPill(c, th, vis[k], tabW)
			}
			w.tabScrollArrow(c, th, false, scrollShown, end < len(vis), func() {
				if end < len(vis) {
					w.tabScroll++
					w.changed()
				}
			})

			addBtn := ui.Row(c).Size(stripBtnW, stripBtnW).Radius(ctrlRad).Justify(ui.Center).AlignItems(ui.Center).
				Cursor(ui.CursorPointer).Shrink(0).Tooltip(i18n.T("gotta.newsession.title")).
				Label(i18n.T("gotta.newsession.title"))
			addBg := ui.Transparent
			if addBtn.Hovered() {
				addBg = theme.PillHover(u)
			}
			animHoverBg(addBtn, "bg", addBg).ContextMenu(w.newSessionMenu).OnClick(func() {
				w.OpenNewSession("", "")
			}).Children(func() {
				ui.Icon(c, icons.Plus).Size(13, 13).TextColor(u.TextMuted)
			})
		})

		// Right cluster: layout splits (collapses into one dropdown on narrow bars),
		// right inspector drawer toggle, and optional update badge.
		ui.Row(c).Height(capH).AlignSelf(ui.Start).Shrink(0).Gap(topCtrlGap).AlignItems(ui.Center).Children(func() {
			ctrlRad := theme.CurrentStyle().ControlRadius
			canSplit := at != nil && at.Focused != nil && !isUtilityLeaf(at.Focused.Leaf)
			if foldSplit {
				splitBtn := ui.Row(c).Key("split-menu-btn").Size(topCtrlSize, topCtrlSize).Radius(ctrlRad).
					Justify(ui.Center).AlignItems(ui.Center).Shrink(0).
					Tooltip(i18n.T("gotta.menu.split_pane")).Label(i18n.T("gotta.menu.split_pane"))
				if canSplit {
					splitBg := ui.Transparent
					if splitBtn.Hovered() {
						splitBg = theme.PillHover(u)
					}
					splitBtn = animHoverBg(splitBtn.Cursor(ui.CursorPointer), "bg", splitBg).Menu(func(m *ui.Menu) {
						m.Submenu(i18n.T("terminal.menu.split_pane_right"), func(sm *ui.Menu) {
							w.splitCreateMenu(sm, at, at.Focused, DirH, true)
						})
						m.Submenu(i18n.T("terminal.menu.split_pane_down"), func(sm *ui.Menu) {
							w.splitCreateMenu(sm, at, at.Focused, DirV, true)
						})
						m.Submenu(i18n.T("terminal.menu.split_pane_left"), func(sm *ui.Menu) {
							w.splitCreateMenu(sm, at, at.Focused, DirH, false)
						})
						m.Submenu(i18n.T("terminal.menu.split_pane_up"), func(sm *ui.Menu) {
							w.splitCreateMenu(sm, at, at.Focused, DirV, false)
						})
					})
				} else {
					splitBtn = splitBtn.Opacity(0.30)
				}
				splitBtn.Children(func() {
					ui.Icon(c, icons.LayoutGrid).Size(13, 13).TextColor(u.TextMuted)
				})
			} else {
				splitR := ui.Row(c).Key("split-right-btn").Size(topCtrlSize, topCtrlSize).Radius(ctrlRad).
					Justify(ui.Center).AlignItems(ui.Center).Shrink(0).
					Tooltip(i18n.T("terminal.menu.split_pane_right")).Label(i18n.T("terminal.menu.split_pane_right"))
				if canSplit {
					splitRBg := ui.Transparent
					if splitR.Hovered() {
						splitRBg = theme.PillHover(u)
					}
					splitR = animHoverBg(splitR.Cursor(ui.CursorPointer), "bg", splitRBg).Menu(func(m *ui.Menu) {
						w.splitCreateMenu(m, at, at.Focused, DirH, true)
					})
				} else {
					splitR = splitR.Opacity(0.30)
				}
				splitR.Children(func() {
					ui.Icon(c, icons.Columns2).Size(13, 13).TextColor(u.TextMuted)
				})

				splitD := ui.Row(c).Key("split-down-btn").Size(topCtrlSize, topCtrlSize).Radius(ctrlRad).
					Justify(ui.Center).AlignItems(ui.Center).Shrink(0).
					Tooltip(i18n.T("terminal.menu.split_pane_down")).Label(i18n.T("terminal.menu.split_pane_down"))
				if canSplit {
					splitDBg := ui.Transparent
					if splitD.Hovered() {
						splitDBg = theme.PillHover(u)
					}
					splitD = animHoverBg(splitD.Cursor(ui.CursorPointer), "bg", splitDBg).Menu(func(m *ui.Menu) {
						w.splitCreateMenu(m, at, at.Focused, DirV, true)
					})
				} else {
					splitD = splitD.Opacity(0.30)
				}
				splitD.Children(func() {
					ui.Icon(c, icons.Rows2).Size(13, 13).TextColor(u.TextMuted)
				})
			}

			ui.Box(c).Width(1).Height(14).Margin(0, 2, 0, 2).Shrink(0).Background(theme.ChromeDivider(u))
			w.rightDrawerToggleButton(c, u)
			w.updateBadge(c, th)
		})

		// Keep the OS caption spacer as a direct child of bar so rightCluster's
		// right edge sits exactly 6 DIP left of the window caption buttons.
		capRight := c.TitleBar().Right
		if capRight > 0 {
			ui.Box(c).Width(capRight+6).Height(capH).Shrink(0)
		} else {
			ui.Box(c).Width(6).Shrink(0)
		}
	})
}

func (w *Workspace) tabBar(c *ui.Context, th *theme.Theme) {
	w.workspaceTopBar(c, th)
}

// Keep legacy tab-bar width helper referenced cleanly while browser tabs are retired.
var _ = arrowWidth
var _ = arrowOpacity

func (w *Workspace) rightDrawerToggleButton(c *ui.Context, u *ui.Theme) {
	btn := ui.Row(c).Size(topCtrlSize, topCtrlSize).Radius(theme.CurrentStyle().ControlRadius).Justify(ui.Center).AlignItems(ui.Center).
		Cursor(ui.CursorPointer).Shrink(0).Tooltip(i18n.T("gotta.inspector.toggle")).Label(i18n.T("gotta.inspector.toggle"))
	icCol := u.TextMuted
	btnBg := ui.Transparent
	if w.rightOpen {
		btnBg = theme.PillActive(u)
		icCol = u.Accent
	} else if btn.Hovered() {
		btnBg = theme.PillHover(u)
		icCol = u.Text
	}
	animHoverBg(btn, "bg", btnBg).OnClick(func() {
		w.ToggleRightDrawer()
	}).Children(func() {
		ui.Icon(c, icons.PanelRight).Size(14, 14).TextColor(icCol)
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
	ar := ui.Row(c).Height(28).Radius(6).Shrink(0).Justify(ui.Center).AlignItems(ui.Center).Clip()
	ar = ar.Width(ar.AnimateTo("aw", arrowWidth(shown), easeIn))
	ar = ar.Opacity(ar.AnimateTo("ao", arrowOpacity(shown, live), easeIn))
	if live && shown {
		ar = ar.Cursor(ui.CursorPointer)
		if ar.Hovered() {
			ar = ar.Background(theme.PillHover(t))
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

func (w *Workspace) topTabPill(c *ui.Context, th *theme.Theme, i int, width float32) {
	t := c.Theme()
	if i < 0 || i >= len(w.Tabs) {
		return
	}
	tab := w.Tabs[i]
	active := i == w.Active

	pillW := width - 2
	if tab.Pinned {
		pillW = min(34, max(22, width-2))
	} else if pillW < 22 {
		pillW = 22
	}
	st := theme.CurrentStyle()
	tabRad := st.ControlRadius
	if st.Tab == theme.TabTonalPill {
		tabRad = st.PillRadius
	}
	el := ui.Row(c).Height(28).Margin(0, 1).Radius(tabRad).
		AlignItems(ui.Center).Cursor(ui.CursorPointer).Clip()
	if !tab.entered {
		el.Jump("in", 0.35)
		el.Jump("w", pillW)
		tab.entered = true
		tab.lastZoom = c.Zoom()
	} else if tab.lastZoom != c.Zoom() {
		el.Jump("w", pillW)
		tab.lastZoom = c.Zoom()
	}
	wAnim := el.AnimateTo("w", pillW, easeIn)
	el = el.Opacity(el.AnimateTo("in", 1, easeIn)).Width(wAnim)
	if tab.Pinned {
		el = el.Justify(ui.Center).Padding(0, 0)
	}
	b := el.Bounds()
	pillBounds := b
	tab.stripBounds = b
	if d := w.paneDrag; d != nil && !d.pending && i != w.Active &&
		rectContains(tab.stripBounds, d.x, d.y) {
		el = el.Background(t.Accent.Alpha(0.24))
	} else if d := w.tabDrag; d != nil && !d.pending && d.tab != tab && d.switchedBack &&
		rectContains(tab.stripBounds, d.x, d.y) {
		el = el.Background(t.Accent.Alpha(0.24))
	}
	hov := el.Hovered()
	showClose := active || hov
	pgState, pgPct := w.tabProgress(tab)

	el.Children(func() {
		if active {
			renderActiveTabPlate(c, t, st, tabActiveMatchKey{})
		} else {
			ui.Box(c).Key("tab-active-plate").Size(0, 0)
		}
		if tab.Pinned {
			ui.Row(c).Absolute().Top(0).Bottom(0).Left(0).Right(0).
				Justify(ui.Center).AlignItems(ui.Center).PassThrough().Children(func() {
				if tab.Color != "" {
					ui.Box(c).Size(8, 8).Radius(4).Background(w.colorFor(tab.Color))
				} else if title := tab.Title(); title != "" {
					ui.Text(c, string([]rune(title)[0])).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(t.TextMuted)
				}
			})
			renderProgressBar(c, t, pgState, pgPct)
			return
		}
		ui.Row(c).Absolute().Top(0).Bottom(0).Left(0).Right(0).
			Padding(0, 8, 0, 9).Gap(6).AlignItems(ui.Center).PassThrough().Children(func() {
			if tab.Color != "" {
				ui.Box(c).Size(8, 8).Radius(4).Background(w.colorFor(tab.Color))
			} else {
				ic := icons.Terminal
				icCol := t.TextMuted
				if active {
					icCol = t.Accent
				}
				if tab.Focused != nil {
					switch lp := tab.Focused.Leaf.(type) {
					case *AgentSessionPane:
						ic = icons.ForAgent(lp.AgentID)
						icCol = agentBrandColor(t, lp.AgentID)
					case *MCPHubPane:
						ic = icons.Globe
						icCol = theme.BadgeTeal(t)
					case *NewSessionPane:
						ic = icons.Plus
					case *OverviewPane:
						ic = icons.ListTree
					case *editorpane.Pane:
						ic = icons.File
					case *browserpane.Pane:
						ic = icons.Globe
					case *SettingsPane:
						ic = icons.Settings
					case *AgentsPane:
						ic = icons.Monitor
					case *SubagentsBoardPane:
						ic = icons.ListTree
						icCol = t.Accent
					case *SideThreadPane:
						ic = icons.GitBranch
						if strings.HasPrefix(lp.ThreadKey, "btw-") {
							ic = icons.Sparkles
							icCol = theme.BadgeTeal(t)
						} else {
							icCol = t.Accent
						}
					}
				}
				ui.Icon(c, ic).Size(13, 13).TextColor(icCol)
			}

			mw := wAnim - 46
			if mw < 30 {
				mw = 30
			}
			titleCol := t.TextMuted
			weight := 500
			if active {
				titleCol = t.Text
				weight = 600
			}
			label := tab.Title()
			if tab.editing && tab.editBuf != "" {
				label = tab.editBuf
			}
			ui.Text(c, label).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(weight).
				TextColor(titleCol).SingleLine().Ellipsis("…").MaxWidth(mw)
			ui.Spacer(c)

			dotAlpha := float32(0)
			if tab.Unread && !showClose {
				dotAlpha = 1
			}
			ui.Box(c).Key("tab-unread").Size(6, 6).Radius(3).Background(t.Accent).Opacity(dotAlpha).Shrink(0)
		})

		renderProgressBar(c, t, pgState, pgPct)

		closeAlpha := float32(0)
		if showClose {
			closeAlpha = 1
		}
		x := ui.Row(c).Key("tab-close").Absolute().Top(4).Bottom(4).Right(4).Width(20).Radius(5).
			Justify(ui.Center).AlignItems(ui.Center).Opacity(closeAlpha)
		if showClose && x.Hovered() {
			x = x.Background(theme.PillHover(t))
		}
		x.Children(func() {
			ui.Icon(c, icons.Close).Size(11, 11).TextColor(t.TextMuted)
		})
		if showClose {
			x = x.Cursor(ui.CursorPointer)
		}
		x.HandleInput(func(ev ui.InputEvent) bool {
			if showClose && ev.Kind == ui.InputPointerDown {
				w.RequestCloseTab(i)
				return true
			}
			return false
		})
	})

	if active {
		el = el.Background(ui.Transparent).Border(1, ui.Transparent)
	} else {
		bg := ui.Transparent
		if hov {
			bg = theme.PillHover(t)
		}
		el = el.Background(bg).Border(1, ui.Transparent)
	}
	el.Drag(i)
	if _, over := ui.DragOver[int](el); over {
		el = el.BorderStartWidth(2).BorderColor(t.Accent)
	}
	if from, ok := ui.Drop[int](el); ok && from != i {
		w.MoveTab(from, i)
	}
	if d := w.tabDrag; d != nil && d.tab == tab && !d.pending && w.tabDragSrc == "topTabPill" && !el.Dragging() {
		d.ended = true
	}
	el.HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
			px, py := pillBounds.X+ev.X, pillBounds.Y+ev.Y
			prev := w.ActiveTab()
			w.tabDrag = &tabDrag{tab: tab, prevTab: prev, x: px, y: py, pressX: px, pressY: py, t0: time.Now(), pending: true, over: true, hoverTab: -1}
			w.tabDragSrc = "topTabPill"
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

func (w *Workspace) tabItem(c *ui.Context, th *theme.Theme, i int, width float32) {
	t := c.Theme()
	if i < 0 || i >= len(w.Tabs) {
		// A menu choice can shrink the strip inside the frame that laid
		// it out; the next frame draws the shorter strip.
		return
	}
	tab := w.Tabs[i]
	active := i == w.Active

	if tab.Pinned && !tab.editing {
		width = 36 // compact square pill pinned tab
	}
	pillW := width - 4
	if pillW < 28 {
		pillW = 28
	}
	el := ui.Row(c).Height(28).Margin(0, 2).Radius(7).AlignItems(ui.Center).Clip()
	if !tab.entered {
		el.Jump("in", 0.35)
		el.Jump("w", pillW)
		tab.entered = true
		tab.lastZoom = c.Zoom()
	} else if tab.lastZoom != c.Zoom() {
		el.Jump("w", pillW)
		tab.lastZoom = c.Zoom()
	}
	wAnim := el.AnimateTo("w", pillW, easeIn)
	el = el.Opacity(el.AnimateTo("in", 1, easeIn)).Width(wAnim)
	if tab.Pinned && !tab.editing {
		el = el.Justify(ui.Center).Padding(0, 0)
	}
	tab.stripBounds = el.Bounds() // pane-drag tab-switch hit rect
	if d := w.paneDrag; d != nil && !d.pending && i != w.Active &&
		rectContains(tab.stripBounds, d.x, d.y) {
		el = el.Background(t.Accent.Alpha(0.24))
	} else if d := w.tabDrag; d != nil && !d.pending && d.tab != tab && d.switchedBack &&
		rectContains(tab.stripBounds, d.x, d.y) {
		el = el.Background(t.Accent.Alpha(0.24))
	}
	hov := el.Hovered()
	el.Children(func() {
		if active {
			ui.Box(c).Absolute().Top(0).Bottom(0).Left(0).Right(0).Radius(7).
				PassThrough().Background(theme.PillActive(t)).Border(1, theme.CardBorder(t)).
				Transition(matchPlate(tabActiveMatchKey{}))
		} else {
			ui.Box(c).Size(0, 0)
		}
		if tab.Pinned && !tab.editing {
			ui.Row(c).Absolute().Top(0).Bottom(0).Left(0).Right(0).
				Justify(ui.Center).AlignItems(ui.Center).PassThrough().Children(func() {
				if tab.Color != "" {
					ui.Box(c).Size(8, 8).Radius(4).Background(w.colorFor(tab.Color))
				} else if title := tab.Title(); title != "" {
					ui.Text(c, string([]rune(title)[0])).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(t.TextMuted)
				}
			})
			return
		}
		content := ui.Row(c).Absolute().Top(0).Bottom(0).Left(0).Right(0).
			Padding(0, 8, 0, 10).Gap(6).AlignItems(ui.Center)
		if !tab.editing {
			content = content.PassThrough()
		}
		content.Children(func() {
		if tab.Color != "" {
			ui.Box(c).Size(8, 8).Radius(4).Background(w.colorFor(tab.Color))
		}
		if tab.Color == "" {
			ic := icons.Terminal
			icCol := t.TextMuted
			if active {
				icCol = t.Accent
			}
			if tab.Focused != nil {
				switch lp := tab.Focused.Leaf.(type) {
				case *AgentSessionPane:
					ic = icons.ForAgent(lp.AgentID)
					icCol = agentBrandColor(t, lp.AgentID)
				case *MCPHubPane:
					ic = icons.Globe
					icCol = theme.BadgeTeal(t)
				case *NewSessionPane:
					ic = icons.Plus
				case *OverviewPane:
					ic = icons.ListTree
				case *editorpane.Pane:
					ic = icons.File
				case *browserpane.Pane:
					ic = icons.Globe
				case *SettingsPane:
					ic = icons.Settings
				case *AgentsPane:
					ic = icons.Monitor
				case *SubagentsBoardPane:
					ic = icons.ListTree
					icCol = t.Accent
				case *SideThreadPane:
					ic = icons.GitBranch
					if strings.HasPrefix(lp.ThreadKey, "btw-") {
						ic = icons.Sparkles
						icCol = theme.BadgeTeal(t)
					} else {
						icCol = t.Accent
					}
				}
			}
			ui.Icon(c, ic).Size(13, 13).TextColor(icCol)
		}
		if tab.editing {
			inpW := wAnim - 46
			if inpW < 48 {
				inpW = 48
			}
			inp := ui.TextInput(c, &tab.editBuf).Width(inpW).Height(22).
				FontSize(fonts.SizeItem).Padding(0, 4).Radius(4).
				Background(theme.InputBg(t)).Border(1, t.Accent).
				Placeholder(tab.Title()).OnSubmit(func() {
				w.commitTabName(tab)
			})
			if tab.editFocus {
				inp.Focus()
				tab.editFocus = false
			} else if !inp.Focused() {
				if tab.editBuf == tab.editOrig {
					w.cancelTabName(tab)
				} else {
					w.commitTabName(tab)
				}
			}
			inp.HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind == ui.InputKeyDown && ev.Key == ui.KeyEscape {
					w.cancelTabName(tab)
					return true
				}
				return false
			})
		} else {
			mw := wAnim - 50
			if mw < 30 { // two CJK characters and an ellipsis
				mw = 30
			}
			titleColor := t.Text
			weight := 500
			if !active {
				titleColor = t.TextMuted
				weight = 400
			}
			ui.Text(c, tab.Title()).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(weight).TextColor(titleColor).SingleLine().Ellipsis("…").MaxWidth(mw)
		}
		ui.Spacer(c)
		})
		// The close x shows on the active or hovered tab as a subtle pill chip.
		if (active || hov) && !tab.editing {
			x := ui.Row(c).Absolute().Top(4).Bottom(4).Right(4).Width(22).Radius(5).Justify(ui.Center).AlignItems(ui.Center)
			if x.Hovered() {
				x = x.Background(theme.PillHover(t))
			}
			x.Children(func() {
				ui.Icon(c, icons.Close).Size(11, 11).TextColor(t.TextMuted)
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
	if active {
		el = el.Background(ui.Transparent).Border(1, ui.Transparent)
	} else {
		bg := ui.Transparent
		if hov {
			bg = theme.PillHover(t)
		}
		el = el.Background(bg).Border(1, ui.Transparent)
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
	if d := w.tabDrag; d != nil && d.tab == tab && !d.pending && w.tabDragSrc == "tabItem" && !el.Dragging() {
		d.ended = true
	}
	el.HandleInput(func(ev ui.InputEvent) bool {
		if tab.editing {
			return false
		}
		if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
			px, py := tab.stripBounds.X+ev.X, tab.stripBounds.Y+ev.Y
			w.tabDrag = &tabDrag{tab: tab, x: px, y: py, pressX: px, pressY: py, t0: time.Now(), pending: true, over: true}
			w.tabDragSrc = "tabItem"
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
	th := w.CurrentTheme()
	if th == nil {
		th = theme.Dark
	}
	for _, tc := range TabColors {
		if tc.ID == id {
			return th.Normal[tc.Index]
		}
	}
	return th.Accent
}

func (w *Workspace) tabMenu(m *ui.Menu, i int) {
	t := w.Tabs[i]
	pinLabel := i18n.T("workspace.tab.pin_tab")
	if t.Pinned {
		pinLabel = i18n.T("workspace.tab.unpin_tab")
	}
	if m.Item(pinLabel).Chosen() {
		w.TogglePinTab(i)
	}
	unreadLabel := i18n.T("gotta.tab.mark_unread")
	if t.Unread {
		unreadLabel = i18n.T("gotta.tab.clear_unread")
	}
	if m.Item(unreadLabel).Chosen() {
		w.ToggleTabUnread(i)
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
	// boundary or the current space's tab strip bounds (Warp's can_move_tab).
	vis := w.spaceTabs(w.tabSpace(t))
	pos := -1
	for k, gi := range vis {
		if gi == i {
			pos = k
			break
		}
	}
	if pos >= 0 && pos < len(vis)-1 && w.Tabs[vis[pos+1]].Pinned == t.Pinned &&
		m.Item(i18n.T("workspace.tab.move_tab_right")).Chosen() {
		w.MoveTab(i, vis[pos+1])
	}
	if pos > 0 && w.Tabs[vis[pos-1]].Pinned == t.Pinned &&
		m.Item(i18n.T("workspace.tab.move_tab_left")).Chosen() {
		w.MoveTab(i, vis[pos-1])
	}
	m.Separator()
	if m.Item(i18n.T("workspace.tab.move_to_window")).Chosen() {
		w.DetachTab(i)
	}
	m.Separator()
	if t.Focused != nil {
		if ap, ok := t.Focused.Leaf.(*AgentSessionPane); ok {
			if ap.IsSleeping() {
				if m.Item(i18n.T("gotta.agent.wake")).Chosen() {
					w.WakeAgentSession(ap, "", nil)
				}
			} else if ap.Sess != nil {
				st := ap.Sess.Meta().State
				if st == agentproto.StateWorking || st == agentproto.StateBlocked || st == agentproto.StateStarting {
					if m.Item(i18n.T("gotta.proto.stop")).Chosen() {
						w.stopLeafSession(t.Focused)
					}
				} else if st == agentproto.StateIdle || st == agentproto.StateDone {
					if m.Item(i18n.T("gotta.agent.sleep")).Chosen() {
						if w.SleepAgentSession(ap) {
							w.say(i18n.T("gotta.agent.slept_notice", ap.Title()))
						}
					}
				}
				if m.Item(i18n.T("gotta.agent.fork")).Chosen() {
					w.ForkAgentSession(ap, "")
				}
			}
			if m.Item(i18n.T("gotta.agent.restart_session")).Chosen() {
				w.RestartAgentSession(ap)
			}
			m.Separator()
		} else if tp, ok := t.Focused.Leaf.(*termview.Pane); ok && !tp.Exited() {
			if m.Item(i18n.T("gotta.proto.stop")).Chosen() {
				w.stopLeafSession(t.Focused)
			}
			m.Separator()
		}
	}
	if m.Item(i18n.T("terminal.menu.split_pane_right")).Chosen() {
		_ = t.Split(w, DirH, true)
	}
	if m.Item(i18n.T("terminal.menu.split_pane_down")).Chosen() {
		_ = t.Split(w, DirV, true)
	}
	w.splitEnvMenu(m, t, t.Focused)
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

	plusEl := ui.Row(c).Size(28, 28).Radius(6).Margin(0, 2).Shrink(0).Justify(ui.Center).AlignItems(ui.Center)
	plusBg := ui.Transparent
	if plusEl.Hovered() {
		plusBg = theme.PillHover(t)
	}
	animHoverBg(plusEl, "bg", plusBg).Children(func() {
		ui.Icon(c, icons.Plus).Size(13, 13).TextColor(t.TextMuted)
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

// newSessionMenu lists the shells a new tab can start, SSH hosts from
// ~/.ssh/config, plus reopening the last closed session. The connection +
// and the app menu share it.
func (w *Workspace) newSessionMenu(m *ui.Menu) {
	if m.Item(i18n.T("gotta.newsession.title") + "…").Chosen() {
		w.OpenNewSession("", "")
	}
	m.Separator()
	for _, sh := range shell.Available() {
		if m.Item(sh.Name).Chosen() {
			var foc *PaneNode
			if at := w.ActiveTab(); at != nil {
				foc = at.Focused
			}
			tID, pDir := w.activeProjectTargetAndDir(foc)
			dir := ""
			if tID == "local" || tID == sh.ID {
				dir = pDir
			} else if at := w.ActiveTab(); at != nil {
				dir = at.FocusedCWD()
			}
			_ = w.AddTabShell(sh.ID, dir)
		}
	}
	m.Submenu(i18n.T("gotta.menu.ssh"), func(sm *ui.Menu) {
		if sm.Item(i18n.T("gotta.ssh.custom")).Chosen() {
			w.sshAsk = &sshAsk{open: true, save: true}
			w.changed()
		}
		if hosts := sshconfig.Hosts(sshconfig.ConfigFile()); len(hosts) > 0 {
			sm.Separator()
			for _, h := range hosts {
				h := h
				if sm.Item(h.Label()).Chosen() {
					w.AddTabSSH(h)
				}
			}
		}
	})
	if at := w.ActiveTab(); at != nil {
		m.Separator()
		m.Submenu(i18n.T("gotta.split.current_pane"), func(sm *ui.Menu) {
			w.splitEnvMenu(sm, at, at.Focused)
		})
	}
	m.Separator()
	if m.Item(i18n.T("workspace.new_session.reopen_closed_session")).Disabled(len(w.closed) == 0).Chosen() {
		w.ReopenClosedSession()
	}
}

// closePaneAction closes the focused pane of t. Every close — the
// shortcut, the pane menu — goes through here.
func (w *Workspace) closePaneAction(t *Tab) {
	if t == nil {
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
	if strings.HasPrefix(b.Action, "terminal:") {
		if b.Action == "terminal:find" {
			if w.focusedTerm() == nil && !w.focusedSupportsFind() {
				return ""
			}
		} else if w.focusedTerm() == nil {
			return ""
		}
	}
	return chord
}

func (w *Workspace) focusedSupportsFind() bool {
	t := w.ActiveTab()
	if t == nil || t.Focused == nil || t.Focused.Leaf == nil {
		return false
	}
	_, ok := t.Focused.Leaf.(interface{ OpenFind() })
	return ok
}

func (w *Workspace) promptEditorGotoLine(ep *editorpane.Pane) {
	if ep == nil {
		return
	}
	if gl, ok := any(ep).(interface{ OpenGoToLine() }); ok {
		gl.OpenGoToLine()
		return
	}
	f := ep.Active()
	if f == nil {
		return
	}
	w.promptText(i18n.T("gotta.editor.goto_line"), "line[:col]", i18n.T("gotta.editor.goto_line"), func(val string) {
		val = strings.TrimSpace(val)
		if val == "" {
			return
		}
		lineStr, colStr, _ := strings.Cut(val, ":")
		line, err := strconv.Atoi(strings.TrimSpace(lineStr))
		if err != nil || line < 1 {
			return
		}
		col := 1
		if cStr := strings.TrimSpace(colStr); cStr != "" {
			if cVal, cerr := strconv.Atoi(cStr); cerr == nil && cVal >= 1 {
				col = cVal
			}
		}
		if f.St != nil {
			f.St.GoTo(editor.Pos{Line: line - 1, Col: col - 1})
			ep.Focus()
			w.changed()
			return
		}
		if f.Path != "" {
			_ = ep.OpenFileFS(f.FS, f.Path, line, col)
			w.changed()
		}
	})
}

func (w *Workspace) focusedAgentPane() *AgentSessionPane {
	t := w.ActiveTab()
	if t == nil || t.Focused == nil {
		return nil
	}
	if ap, ok := t.Focused.Leaf.(*AgentSessionPane); ok {
		return ap
	}
	return nil
}

func (w *Workspace) shortcuts(c *ui.Context) {
	claimedCtrlShiftF := false
	for _, b := range keymap.Defaults {
		chord := w.shortcutable(b)
		if chord == "" {
			continue
		}
		mods, key, err := keymap.Chord(chord)
		if err != nil {
			continue
		}
		if mods == (ui.Ctrl|ui.Shift) && key == ui.KeyF {
			claimedCtrlShiftF = true
		}
		action := b.Action
		c.OnShortcut(mods, key, func() { w.Run(action) })
	}
	// When not inside a terminal/findable pane, Ctrl+Shift+F opens Project Search.
	if !claimedCtrlShiftF && w.focusedTerm() == nil && !w.focusedSupportsFind() {
		c.OnShortcut(ui.Ctrl|ui.Shift, ui.KeyF, func() { w.Run("project:search") })
	}
}

// Run dispatches a keymap action.
func (w *Workspace) Run(action string) {
	t := w.ActiveTab()
	switch action {
	case "tab:new":
		var n *PaneNode
		if t != nil {
			n = t.Focused
		}
		_ = w.addTabLike(n)
	case "session:new":
		w.OpenNewSession("", "")
	case "workspace:overview":
		w.OpenOverviewPage()
	case "workspace:activity-mode":
		w.ToggleActivityMode()
	case "agent:next-attention":
		w.NextAttentionAgent()
	case "pane:go-to":
		w.OpenGoToPalette()
	case "file:open-palette":
		w.OpenFilesPalette()
	case "tab:toggle-unread":
		w.ToggleTabUnread(w.Active)
	case "tab:pin":
		w.TogglePinTab(w.Active)
	case "session:stop":
		w.StopFocusedSession()
	case "session:close":
		w.closePaneAction(t)
	case "terminal:find":
		if tp := w.focusedTerm(); tp != nil {
			tp.OpenFind()
		} else if t != nil && t.Focused != nil && t.Focused.Leaf != nil {
			if fp, ok := t.Focused.Leaf.(interface{ OpenFind() }); ok {
				fp.OpenFind()
			}
		}
	case "terminal:copy-mode":
		if tp := w.focusedTerm(); tp != nil {
			tp.ToggleCopyMode()
		}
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
	case "agent:restart":
		if t != nil && t.Focused != nil {
			if ap, ok := t.Focused.Leaf.(*AgentSessionPane); ok {
				w.RestartAgentSession(ap)
			}
		}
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
	case "pane:resize-left":
		w.ResizeFocusedPane(DirH, -0.05)
	case "pane:resize-right":
		w.ResizeFocusedPane(DirH, 0.05)
	case "pane:resize-up":
		w.ResizeFocusedPane(DirV, -0.05)
	case "pane:resize-down":
		w.ResizeFocusedPane(DirV, 0.05)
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
	case "app:memory-diagnostics":
		w.OpenMemoryDiagnostics()
	case "explorer:toggle":
		w.ToggleExplorer()
	case "git:toggle":
		w.ToggleGit()
	case "perf:toggle":
		w.TogglePerf()
	case "editor:save":
		if t != nil && t.Focused != nil {
			if ep, ok := t.Focused.Leaf.(*editorpane.Pane); ok {
				_ = ep.Save()
			}
		}
	case "editor:goto-line":
		if ep := w.focusedEditor(); ep != nil {
			w.promptEditorGotoLine(ep)
		}
	case "project:search":
		w.OpenProjectSearch()
	case "project:run-task":
		w.RunDefaultProjectTask()
	case "project:refresh":
		w.RefreshActiveProject()
	case "lsp:open-config":
		if lspFeatureEnabled {
			w.OpenLSPConfig()
		}
	case "editor:workspace-symbols":
		w.OpenWorkspaceSymbolsPalette()
	case "browser:open":
		w.OpenBrowser("")
	case "browser:split-right":
		w.OpenBrowserSplit("")
	case "editor:install-lsp":
		if ep := w.focusedEditor(); ep != nil {
			w.runEditorLSPAction(ep, action)
		} else if ep := w.findEditorPane(); ep != nil {
			w.runEditorLSPAction(ep, action)
		}
	case "window:close":
		w.RequestCloseWindow()
	default:
		if strings.HasPrefix(action, "editor:") {
			if ep := w.focusedEditor(); ep != nil {
				w.runEditorLSPAction(ep, action)
			}
		}
	}
	if len(action) == 5 && action[0] == 't' && action[4] >= '1' && action[4] <= '8' {
		vis := w.spaceTabs(w.curSpaceKey())
		if idx := int(action[4] - '1'); idx < len(vis) {
			w.Activate(vis[idx])
		}
	}
}
