package workspace

import (
	"fmt"
	"os"
	"time"

	"gotta/internal/i18n"
	"gotta/internal/icons"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// Drop zones on a pane while another pane is dragged onto it: the four
// edges tile it beside the target, the center swaps the two.
const (
	dropLeft = iota
	dropRight
	dropTop
	dropBottom
	dropCenter
)

// paneDrag tracks a live pane drag: the source leaf and the pointer's
// position in window coordinates, for painting the drop preview.
type paneDrag struct {
	src         *PaneNode
	x, y        float32
	pressX      float32
	pressY      float32
	pending     bool // still under the drag threshold: no preview yet
	ended       bool // the pointer released; cleared next build
	hoverTab    int  // tab row the pointer rests on (-1 none)
	hoverAt     time.Time
	dropLeaf    *PaneNode // leaf under the pointer right now (preview + commit)
	dropZone    int       // the zone it would take
	detachToTab bool      // released over own tab strip: pop out into standalone tab
	armed       bool      // a frame saw the button held — only then a poll-release counts
	over        bool      // pointer is over the window — false means a release off-window
}

// tabDrag tracks a drag begun on a tab row: a release off the window
// tears the tab into its own window, a release over another tab's pane area
// or sidebar row combines it into a split, and an in-strip release reorders.
type tabDrag struct {
	tab            *Tab
	prevTab        *Tab // active tab before press (topTabPill flip-back on drag down)
	x, y           float32
	pressX, pressY float32
	t0             time.Time
	pending        bool // below the move threshold — still a click
	armed          bool
	over           bool
	ended          bool // the engine drag released; commit in the View poll
	switchedBack   bool
	hoverTab       int
	hoverAt        time.Time
	dropLeaf       *PaneNode
	dropZone       int
}

func rectContains(b ui.Rect, x, y float32) bool {
	return b.W > 0 && b.H > 0 && x >= b.X && x < b.X+b.W && y >= b.Y && y < b.Y+b.H
}

func subtreeLeaves(n *PaneNode) []*PaneNode {
	if n == nil {
		return nil
	}
	if n.Leaf != nil {
		return []*PaneNode{n}
	}
	var out []*PaneNode
	out = append(out, subtreeLeaves(n.Ch[0])...)
	out = append(out, subtreeLeaves(n.Ch[1])...)
	return out
}

func dropZoneInRect(r ui.Rect, x, y float32, allowCenter bool) (px, py, pw, ph float32, zone int) {
	nx, ny := (x-r.X)/r.W, (y-r.Y)/r.H
	switch {
	case nx < .26:
		return 0, 0, .5, 1, dropLeft
	case nx > .74:
		return .5, 0, .5, 1, dropRight
	case ny < .26:
		return 0, 0, 1, .5, dropTop
	case ny > .74:
		return 0, .5, 1, .5, dropBottom
	case allowCenter:
		return 0, 0, 1, 1, dropCenter
	default:
		return .5, 0, .5, 1, dropRight
	}
}

func (w *Workspace) hwnd() uintptr {
	if w.Win == nil {
		return 0
	}
	return w.Win.NativeHandle()
}

// debugf traces drag decisions when GOTTA_DEBUG is set: the gestures
// only a real pointer can perform are the ones that fail silently.
func debugf(format string, args ...any) {
	if os.Getenv("GOTTA_DEBUG") != "" {
		fmt.Fprintf(os.Stderr, format+"\n", args...)
	}
}

// dropPoint is where a released drag ended: screen pixels (for the
// cross-window hand-off) and window pixels (for the strip check).
type dropPoint struct {
	sx, sy int32
	wx, wy int32
	inside bool // the release is within the window's frame
}

// releasePoint reads the release from the OS rather than from tracked
// element state: the pointer that ends a drag over another window never
// reaches this one's elements, and a stale over/y would misroute it.
func releasePoint(hwnd uintptr) (dropPoint, bool) {
	sx, sy, ok := cursorScreenPos()
	if !ok {
		return dropPoint{}, false
	}
	p := dropPoint{sx: sx, sy: sy}
	x, y, W, H, ok := WindowRectOf(hwnd)
	if !ok {
		p.wx, p.wy = sx, sy
		return p, true
	}
	p.wx, p.wy = sx-x, sy-y
	p.inside = p.wx >= 0 && p.wy >= 0 && p.wx < W && p.wy < H
	return p, true
}

// finishTabDrag commits a tab drag on release: the window under the
// pointer takes the tab when another one holds it, else an off-window
// release (or a clear pull below the strip) tears the tab into a window
// of its own; anything else was a reorder/click.
func (w *Workspace) finishTabDrag() {
	d := w.tabDrag
	w.tabDrag = nil
	dragChipHide()
	if d == nil || d.pending || d.tab == nil {
		debugf("tabdrag: drop ignored (no live drag)")
		return
	}
	idx := -1
	for i, t := range w.Tabs {
		if t == d.tab {
			idx = i
			break
		}
	}
	if idx < 0 {
		debugf("tabdrag: the tab left the strip")
		return
	}
	// A real window's frame is the truth for where the release landed; a
	// headless test has no pointer, so its tracked drag state decides.
	inside := d.over
	var sx, sy int32
	if w.Win != nil {
		pt, ok := releasePoint(w.hwnd())
		if !ok {
			w.DetachTab(idx)
			return
		}
		inside, sx, sy = pt.inside, pt.sx, pt.sy
	}
	if inside {
		if d.dropLeaf != nil && w.tabOf(d.dropLeaf) != nil && w.tabOf(d.dropLeaf) != d.tab {
			debugf("tabdrag: combining tab %d into dropLeaf zone %d", idx, d.dropZone)
			w.dropTabIntoLeaf(d.tab, d.dropLeaf, d.dropZone)
			return
		}
		if leaf, zone := w.tabDropTargetAt(d.tab, d.x, d.y); leaf != nil {
			debugf("tabdrag: combining tab %d into leaf at %g,%g zone %d", idx, d.x, d.y, zone)
			w.dropTabIntoLeaf(d.tab, leaf, zone)
			return
		}
		if overNav := w.navTabUnder(d.x, d.y); overNav != nil && overNav != d.tab {
			target := overNav.Focused
			if target == nil && overNav.Root != nil {
				target = firstLeaf(overNav.Root)
			}
			if target != nil {
				debugf("tabdrag: combining tab %d onto sidebar row", idx)
				w.dropTabIntoLeaf(d.tab, target, dropRight)
				return
			}
		}
		debugf("tabdrag: released in the strip — reorder only")
		return
	}
	debugf("tabdrag: released at screen %d,%d", sx, sy)
	// DropTabAt offers the tab to the window under the pointer and falls
	// back to a window of its own.
	w.DropTabAt(idx, sx, sy)
}

// watchRelease keeps the drag preview under the pointer from a goroutine
// and commits the drop when the OS button comes up: where this window
// paints no frames — the pointer is over another window, or this one
// stopped repainting — the in-frame poll would never see the release, and
// the preview would stall at the border. It only ever fires for a real
// pointer (the button was seen down first) and gives up on its own.
//
// delay lets the engine's own release handling (a ui.Drop inside this
// window) land first; the commit then finds nothing left to do.
func (w *Workspace) watchRelease(delay time.Duration, commit func()) {
	if w.Win == nil {
		return // headless test: the frame poll is the only driver
	}
	go func() {
		armed := false
		deadline := time.Now().Add(30 * time.Second)
		for time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
			if pointerDown() {
				armed = true
				if sx, sy, ok := cursorScreenPos(); ok {
					dragChipFollow("", sx+14, sy+18)
				}
				continue
			}
			if !armed {
				continue // synthetic press: no OS button to see come up
			}
			dragChipHide()
			if delay > 0 {
				time.Sleep(delay)
			}
			mygo.RunOnMain(commit)
			return
		}
		dragChipHide()
	}()
}

// paneTools is the pane's top-center interactive pull-tab: collapsed, it
// shows only the bare grip icon at the top edge without a background
// box or border; hovering the cue (or dragging / keeping its menu open)
// expands it symmetrically into split-right, split-down, the center drag
// grip, the ⋯ menu and × close.
func (w *Workspace) paneTools(c *ui.Context, t *Tab, n *PaneNode, paneHov, dragging, menuOpen bool) {
	th := c.Theme()
	ui.Row(c).Key("pane-tools").Absolute().Top(0).Left(0).Right(0).Justify(ui.Center).PassThrough().Children(func() {
		chip := ui.Row(c).Key("pane-chip").AlignItems(ui.Center)
		chipHov := chip.Hovered()
		expanded := chipHov || dragging || menuOpen || n.splitRMenuOpen || n.splitDMenuOpen
		if expanded {
			shadowA := float32(0.24)
			if !th.Dark {
				shadowA = 0.12
			}
			chip = chip.Height(28).Padding(0, 5).Gap(2).Radius(0, 0, 8, 8).
				BorderWidth(0, 1, 1, 1).BorderColor(th.Border).Background(th.Surface).
				Shadow(0, 2, 8, 0, ui.RGBA(0, 0, 0, shadowA))
		} else {
			chip = chip.Height(16).Padding(0, 10)
		}
		chip.Children(func() {
			toolBtn := func(key string, ic *ui.SVG, label string, danger bool, onClick func()) {
				btn := ui.Box(c).Key(key).Padding(4).Radius(4).Cursor(ui.CursorPointer).
					Label(label).Tooltip(label)
				icCol := th.TextMuted
				if btn.Hovered() {
					if danger {
						btn = btn.Background(th.Danger.Alpha(0.18))
						icCol = th.Danger
					} else {
						btn = btn.Background(th.Text.Alpha(0.10))
						icCol = th.Text
					}
				}
				btn.Children(func() {
					ui.Icon(c, ic).Size(14, 14).TextColor(icCol)
				}).OnClick(onClick)
			}
			splitMenuBtn := func(key string, ic *ui.SVG, label string, dir int, open *bool) {
				btn := ui.Box(c).Key(key).Padding(4).Radius(4).Cursor(ui.CursorPointer).
					Label(label).Tooltip(label)
				icCol := th.TextMuted
				if btn.Hovered() || *open {
					btn = btn.Background(th.Text.Alpha(0.10))
					icCol = th.Text
				}
				btn.Children(func() {
					ui.Icon(c, ic).Size(14, 14).TextColor(icCol)
				}).PopoverMenuButton(func(m *ui.Menu) {
					w.splitCreateMenu(m, t, n, dir, true)
				}, ui.PopoverMenuButtonOptions{Open: open})
			}
			if expanded {
				if t.LeafCount() > 1 {
					maxTip := i18n.T("gotta.pane.maximize")
					if t.Maxed {
						maxTip = i18n.T("gotta.pane.restore")
					}
					toolBtn("pane-max", icons.PiP, maxTip, false, func() {
						t.Focused = n
						w.ToggleMaximize()
					})
				} else {
					ui.Box(c).Key("pane-max").Size(0, 0)
				}
				splitMenuBtn("pane-split-right", icons.PanelRight, i18n.T("terminal.menu.split_pane_right"), DirH, &n.splitRMenuOpen)
				splitMenuBtn("pane-split-down", icons.PanelBottom, i18n.T("terminal.menu.split_pane_down"), DirV, &n.splitDMenuOpen)
				ui.Box(c).Key("pane-div-l").Size(1, 12).Margin(0, 1).Background(th.Border)
			}
			gripCursor := ui.CursorGrab
			if dragging {
				gripCursor = ui.CursorGrabbing
			}
			el := ui.Box(c).Key("pane-grip").Drag(n).Cursor(gripCursor).
				Label(i18n.T("gotta.pane.drag")).Tooltip(i18n.T("gotta.pane.drag")).
				Bind(&n.dragH)
			gripCol := th.TextMuted
			if expanded {
				el = el.Padding(4).Radius(4)
				if el.Hovered() || dragging {
					el = el.Background(th.Text.Alpha(0.10))
					gripCol = th.Text
				}
			} else {
				el = el.Padding(0, 2)
				if paneHov {
					alpha := float32(0.75)
					if t.LeafCount() > 1 {
						alpha = 0.85
					}
					gripCol = th.TextMuted.Alpha(alpha)
				} else if t.LeafCount() > 1 {
					gripCol = th.TextMuted.Alpha(0.45)
				} else {
					gripCol = th.TextMuted.Alpha(0)
				}
			}
			el.Children(func() {
				ui.Icon(c, icons.GripHorizontal).Size(14, 14).TextColor(gripCol)
			}).HandleInput(func(ev ui.InputEvent) bool {
				sb := n.dragH.Bounds(c)
				px, py := sb.X+ev.X, sb.Y+ev.Y
				switch ev.Kind {
				case ui.InputPointerDown:
					w.paneDrag = &paneDrag{src: n, x: px, y: py, pressX: px, pressY: py, pending: true}
					w.watchRelease(120*time.Millisecond, func() {
						if w.paneDrag != nil {
							w.finishPaneDrag()
						}
					})
					return true
				case ui.InputPointerMove:
					d := w.paneDrag
					if d == nil || d.src != n {
						return false
					}
					// Match the engine's threshold so a grip click never previews.
					if d.pending {
						dx, dy := px-d.pressX, py-d.pressY
						if dx*dx+dy*dy < 16 {
							return false
						}
						d.pending = false
					}
					d.x, d.y = px, py
					w.dragHoverTab(px, py)
					w.changed()
				case ui.InputPointerUp:
					// A press that dragged ends as a drag, not a click: the
					// engine's up never reaches here then (the View poll and
					// watchRelease commit it), so this only sees clicks.
					if w.paneDrag != nil && w.paneDrag.src == n {
						w.finishPaneDrag()
					}
					return false
				}
				return false
			})
			// A live drag past the threshold always has an engine drag
			// behind it; if the engine's is gone (release outside zones,
			// ESC), the preview state is stale — ended is the signal for
			// the View to drop it once the zones have had their last frame.
			if d := w.paneDrag; d != nil && d.src == n && !d.pending && !el.Dragging() {
				d.ended = true
			}
			if expanded {
				ui.Box(c).Key("pane-div-r").Size(1, 12).Margin(0, 1).Background(th.Border)
				if t.LeafCount() > 1 {
					toolBtn("pane-separate", icons.PanelTop, i18n.T("gotta.pane.separate_to_tab"), false, func() {
						w.DetachPaneToTab(n)
					})
				} else {
					ui.Box(c).Key("pane-separate").Size(0, 0)
				}
				moreBtn := ui.Box(c).Key("pane-more").Padding(4).Radius(4).Cursor(ui.CursorPointer).
					Label(i18n.T("gotta.pane.menu")).Tooltip(i18n.T("gotta.pane.menu"))
				moreCol := th.TextMuted
				if moreBtn.Hovered() || menuOpen {
					moreBtn = moreBtn.Background(th.Text.Alpha(0.10))
					moreCol = th.Text
				}
				moreBtn.Children(func() {
					ui.Icon(c, icons.More).Size(14, 14).TextColor(moreCol)
				}).PopoverMenuButton(func(m *ui.Menu) {
					w.paneMenuFor(n.Leaf, m)
				}, ui.PopoverMenuButtonOptions{Open: &n.menuOpen})
				toolBtn("pane-close", icons.Close, i18n.T("terminal.menu.close_pane"), true, func() {
					// The button names its own pane, so focus it first:
					// closing is the focused pane's action, whatever
					// kind of tab holds it.
					t.Focused = n
					w.closePaneAction(t)
				})
			}
		})
	})
}

// dropZones mounts one leaf's invisible drag targets and paints the
// layout a drop commits: a translucent region for an edge, the whole
// leaf for a swap.
func (w *Workspace) dropZones(c *ui.Context, n *PaneNode) {
	// Zones intercept hit-testing: mounted only while a real drag is
	// live, and never on the drag's own source leaf — mounting
	// mid-gesture reshuffles a leaf's element ids, which would kill
	// the pressed drag strip on the source side. An ended drag stays
	// mounted for the drop frame so ui.Drop can read droppedValue.
	if d := w.paneDrag; d != nil && !d.pending && n != d.src {
		t := c.Theme()
		r := n.hnd.Bounds(c)
		if r.W < 40 || r.H < 40 {
			return
		}
		zones := []struct {
			x, y, zw, zh float32 // hit strip, fractions of the leaf
			zone         int
		}{
			{0, 0, .26, 1, dropLeft},
			{.74, 0, .26, 1, dropRight},
			{.26, 0, .48, .26, dropTop},
			{.26, .74, .48, .26, dropBottom},
			{.26, .26, .48, .48, dropCenter},
		}
		for _, zn := range zones {
			z := ui.Box(c).Absolute().Left(r.W * zn.x).Top(r.H * zn.y).Width(r.W * zn.zw).Height(r.H * zn.zh)
			if src, ok := ui.Drop[*PaneNode](z); ok {
				w.dropPane(src, n, zn.zone)
			}
			ui.DragOver[*PaneNode](z) // marks the zone as a live target
		}
		// Preview the layout a release would commit, hit-tested from the
		// tracked pointer so it works even when the engine's DragOver lags.
		if rectContains(r, d.x, d.y) {
			px, py, pw, ph, zone := dropZoneInRect(r, d.x, d.y, true)
			d.dropLeaf, d.dropZone = n, zone
			ui.Box(c).Absolute().Left(r.W*px).Top(r.H*py).Width(r.W*pw).Height(r.H*ph).
				Border(1.5, t.Accent).Background(t.Accent.Alpha(0.22)).PassThrough()
		}
		return
	}
	if td := w.tabDrag; td != nil && !td.pending && td.tab != nil && w.tabOf(n) != td.tab {
		t := c.Theme()
		r := n.hnd.Bounds(c)
		if r.W < 40 || r.H < 40 {
			return
		}
		zones := []struct {
			x, y, zw, zh float32
			zone         int
		}{
			{0, 0, .26, 1, dropLeft},
			{.74, 0, .26, 1, dropRight},
			{.26, 0, .48, .26, dropTop},
			{.26, .74, .48, .26, dropBottom},
			{.26, .26, .48, .48, dropRight},
		}
		for _, zn := range zones {
			z := ui.Box(c).Absolute().Left(r.W * zn.x).Top(r.H * zn.y).Width(r.W * zn.zw).Height(r.H * zn.zh)
			if fromIdx, ok := ui.Drop[int](z); ok {
				srcTab := td.tab
				if srcTab == nil && fromIdx >= 0 && fromIdx < len(w.Tabs) {
					srcTab = w.Tabs[fromIdx]
				}
				w.tabDrag = nil
				dragChipHide()
				w.dropTabIntoLeaf(srcTab, n, zn.zone)
				return
			}
			ui.DragOver[int](z)
		}
		if rectContains(r, td.x, td.y) {
			px, py, pw, ph, zone := dropZoneInRect(r, td.x, td.y, false)
			td.dropLeaf, td.dropZone = n, zone
			ui.Box(c).Absolute().Left(r.W*px).Top(r.H*py).Width(r.W*pw).Height(r.H*ph).
				Border(1.5, t.Accent).Background(t.Accent.Alpha(0.22)).PassThrough()
		}
	}
}

// dropPane commits a dragged leaf onto target's zone: edges tile it
// into target's space, the center swaps the two leaves.
func (w *Workspace) dropPane(src, target *PaneNode, zone int) {
	if w.paneDrag != nil && w.paneDrag.src == src {
		w.paneDrag.ended = true
	}
	t := w.ActiveTab()
	if t == nil || src == nil || src == target {
		return
	}
	if zone == dropCenter {
		src.Leaf, target.Leaf = target.Leaf, src.Leaf
		w.swapNodeMeta(src, target)
		w.wireLeaf(t, src)
		w.wireLeaf(t, target)
		w.changed()
		return
	}
	dir, second := DirH, zone == dropRight
	if zone == dropTop || zone == dropBottom {
		dir, second = DirV, zone == dropBottom
	}
	t.MovePaneTo(w, src, target, dir, second)
}

// dragHoverTab switches the active tab when a dragged pane's pointer
// rests on a tab row — hovering flashes it active so its leaves' drop
// zones take over the preview, like dragging files onto VS Code tabs.
func (w *Workspace) dragHoverTab(x, y float32) {
	d := w.paneDrag
	if d == nil || d.pending {
		return
	}
	for i, t := range w.Tabs {
		if t == nil {
			continue
		}
		if rectContains(t.stripBounds, x, y) || rectContains(t.navBounds, x, y) {
			if d.hoverTab != i {
				d.hoverTab, d.hoverAt = i, time.Now()
			} else if i != w.Active && time.Since(d.hoverAt) > 300*time.Millisecond {
				w.Activate(i)
				d.dropLeaf = nil // leaf rects are the old tab's now
			}
			return
		}
	}
	d.hoverTab = -1
}

// tabDragHoverTab activates a foreign tab when a dragged tab hovers over its
// strip pill or sidebar row for >= 260ms, exposing its drop zones.
func (w *Workspace) tabDragHoverTab(x, y float32) {
	d := w.tabDrag
	if d == nil || d.pending || d.tab == nil {
		return
	}
	for i, t := range w.Tabs {
		if t == nil || t == d.tab {
			continue
		}
		if rectContains(t.stripBounds, x, y) || rectContains(t.navBounds, x, y) {
			if d.hoverTab != i {
				d.hoverTab, d.hoverAt = i, time.Now()
			} else if i != w.Active && time.Since(d.hoverAt) > 260*time.Millisecond {
				w.Activate(i)
				d.switchedBack = true
				d.dropLeaf = nil
			}
			return
		}
	}
	d.hoverTab = -1
}

// tabUnder returns the tab whose strip/sidebar row contains the point, or nil.
func (w *Workspace) tabUnder(x, y float32) *Tab {
	for _, t := range w.Tabs {
		if t == nil {
			continue
		}
		if rectContains(t.stripBounds, x, y) || rectContains(t.navBounds, x, y) {
			return t
		}
	}
	return nil
}

// navTabUnder returns the tab whose sidebar session row contains (x, y).
func (w *Workspace) navTabUnder(x, y float32) *Tab {
	for _, t := range w.Tabs {
		if t == nil {
			continue
		}
		if rectContains(t.navBounds, x, y) {
			return t
		}
	}
	return nil
}

// tabDropTargetAt resolves the active tab's leaf and split zone under (x, y)
// when dragging srcTab into the pane area.
func (w *Workspace) tabDropTargetAt(srcTab *Tab, x, y float32) (*PaneNode, int) {
	at := w.ActiveTab()
	if at == nil || at == srcTab {
		return nil, dropRight
	}
	for n, r := range at.bounds {
		if n == nil || n.Leaf == nil {
			continue
		}
		if rectContains(r, x, y) {
			_, _, _, _, zone := dropZoneInRect(r, x, y, false)
			return n, zone
		}
	}
	return nil, dropRight
}

// dropTabIntoLeaf grafts srcTab's entire pane tree beside target inside
// target's tab at zone, preserving live sessions and daemon metadata, then
// closes the now-empty srcTab.
func (w *Workspace) dropTabIntoLeaf(srcTab *Tab, target *PaneNode, zone int) {
	if w == nil || srcTab == nil || srcTab.Root == nil || target == nil || target.Leaf == nil {
		return
	}
	dest := w.tabOf(target)
	if dest == nil || dest == srcTab {
		return
	}
	dir, second := DirH, true
	switch zone {
	case dropLeft:
		dir, second = DirH, false
	case dropTop:
		dir, second = DirV, false
	case dropBottom:
		dir, second = DirV, true
	}
	srcRoot := srcTab.Root
	srcFocus := srcTab.Focused
	srcTab.Root = nil
	srcTab.Focused = nil

	mine := *target
	mine.hnd, mine.dragH, mine.confKey = ui.Handle{}, ui.Handle{}, ""
	*target = PaneNode{Dir: dir, Percent: 50}
	if second {
		target.Ch[0], target.Ch[1] = &mine, srcRoot
	} else {
		target.Ch[0], target.Ch[1] = srcRoot, &mine
	}
	w.swapNodeMeta(target, &mine)
	w.wireLeaf(dest, &mine)
	for _, lf := range subtreeLeaves(srcRoot) {
		w.wireLeaf(dest, lf)
	}
	if srcFocus != nil && srcRoot != nil && dest.rootHas(srcFocus) && srcFocus.Leaf != nil {
		dest.Focused = srcFocus
	} else {
		dest.Focused = firstLeaf(srcRoot)
	}
	dest.Maxed = false
	w.closeIfEmpty(srcTab)
	if idx := indexOf(w.Tabs, dest); idx >= 0 {
		w.Activate(idx)
	}
	w.markStateDirty()
	w.changed()
}

// finishPaneDrag commits a release: over a leaf the stored preview
// zone applies (same tab via dropPane, another via dropPaneCross);
// over a foreign tab row the pane splits in beside that tab's focus;
// over the tab strip (own tab or empty space) a split pane separates into a
// standalone tab in this window; off the window it leaves as a window of its own.
func (w *Workspace) finishPaneDrag() {
	d := w.paneDrag
	if d == nil {
		return
	}
	w.paneDrag = nil
	dragChipHide()
	if d.pending || d.src == nil || d.src.Leaf == nil {
		return
	}
	home := w.tabOf(d.src)
	// Already applied by an engine ui.Drop on the same release.
	if home == nil {
		return
	}
	// The OS knows where the release landed even when the pointer left
	// this window's surface; the tracked state only stands in for a
	// window that has none (a headless test).
	out := !d.over
	var sx, sy int32
	if w.Win != nil {
		if p, ok := releasePoint(w.hwnd()); ok {
			sx, sy = p.sx, p.sy
			out = out || !p.inside
		}
	}
	overTab := w.tabUnder(d.x, d.y)
	overStrip := rectContains(w.tabStripBounds, d.x, d.y)
	switch {
	case out:
		w.detachLeafWindow(d.src, sx, sy) // Windows-Terminal-style tear-out
	case overTab != nil && overTab != home:
		// Released on another tab's row: the pane merges into that tab,
		// beside its focused leaf — how a lone pane joins another tab.
		w.movePaneToTab(d.src, overTab)
	case (d.detachToTab || overStrip) && home.LeafCount() > 1:
		w.DetachPaneToTab(d.src)
	case d.dropLeaf != nil && d.dropLeaf != d.src:
		if w.tabOf(d.dropLeaf) == home {
			w.dropPane(d.src, d.dropLeaf, d.dropZone)
		} else {
			w.dropPaneCross(d.src, d.dropLeaf, d.dropZone)
		}
	}
	w.changed()
}

// DetachPaneToTab pops src out of a multi-leaf split tab and mounts it as a
// standalone active tab right after its former home tab inside the same window,
// preserving live sessions and daemon metadata.
func (w *Workspace) DetachPaneToTab(src *PaneNode) *Tab {
	if w == nil || src == nil || src.Leaf == nil {
		return nil
	}
	home := w.tabOf(src)
	if home == nil || home.LeafCount() <= 1 {
		return nil
	}
	parent, which := home.parentOf(src)
	if parent == nil {
		return nil
	}
	sib := parent.Ch[1-which]
	*parent = *sib
	w.swapNodeMeta(sib, parent)
	if parent.Leaf != nil {
		w.wireLeaf(home, parent)
	} else {
		for _, lf := range subtreeLeaves(parent) {
			w.wireLeaf(home, lf)
		}
	}
	if home.Focused == sib {
		home.Focused = parent
	} else if !home.rootHas(home.Focused) {
		home.Focused = firstLeaf(home.Root)
	}
	home.Maxed = false

	newLeaf := &PaneNode{}
	*newLeaf = *src
	newLeaf.hnd = ui.Handle{}
	newLeaf.dragH = ui.Handle{}
	newLeaf.confKey = ""
	newLeaf.menuOpen = false
	newLeaf.splitRMenuOpen = false
	newLeaf.splitDMenuOpen = false
	w.swapNodeMeta(src, newLeaf)

	newTab := &Tab{
		Space:   w.tabSpace(home),
		Root:    newLeaf,
		Focused: newLeaf,
		bounds:  map[*PaneNode]ui.Rect{},
	}
	homeIdx := indexOf(w.Tabs, home)
	insertIdx := homeIdx + 1
	if homeIdx < 0 || insertIdx > len(w.Tabs) {
		insertIdx = len(w.Tabs)
	}
	w.Tabs = append(w.Tabs, nil)
	copy(w.Tabs[insertIdx+1:], w.Tabs[insertIdx:])
	w.Tabs[insertIdx] = newTab
	w.wireLeaf(newTab, newLeaf)
	w.Activate(insertIdx)
	w.markStateDirty()
	w.changed()
	return newTab
}

// detachLeafWindow pops a leaf out of its tab: released over another of
// the app's windows it joins that window as a tab of its own, else it
// becomes a window of its own, placed where it was let go — a full
// window on a one-tab workspace, like a torn-out tab, and the pane
// (terminal or editor) keeps its live session.
func (w *Workspace) detachLeafWindow(src *PaneNode, sx, sy int32) {
	home := w.tabOf(src)
	if home == nil || (w.OnTearOff == nil && w.OnDropTab == nil) {
		return
	}
	if src == home.Root {
		home.Root = nil
	} else if parent, which := home.parentOf(src); parent != nil {
		sib := parent.Ch[1-which]
		*parent = *sib
		w.swapNodeMeta(sib, parent)
		if parent.Leaf != nil {
			w.wireLeaf(home, parent)
		}
		if home.Focused == sib {
			home.Focused = parent
		}
	}
	n := *src
	n.hnd, n.dragH, n.confKey = ui.Handle{}, ui.Handle{}, ""
	t := &Tab{Root: &n, Focused: &n, bounds: map[*PaneNode]ui.Rect{}}
	w.closeIfEmpty(home)
	w.changed()
	if w.OnDropTab != nil && w.OnDropTab(t, sx, sy) {
		return // another window took it, as a tab of its own
	}
	if w.OnTearOff != nil {
		w.OnTearOff(t, sx, sy)
	}
}

// dropPaneCross commits the preview zone when the target leaf lives in
// another tab: detach src from its home, split it into target's space.
func (w *Workspace) dropPaneCross(src, target *PaneNode, zone int) {
	home, dest := w.tabOf(src), w.tabOf(target)
	if home == nil || dest == nil || home == dest || src.Leaf == nil || target.Leaf == nil {
		return
	}
	if src == home.Root {
		home.Root = nil
	} else if parent, which := home.parentOf(src); parent != nil {
		sib := parent.Ch[1-which]
		*parent = *sib
		w.swapNodeMeta(sib, parent)
		if parent.Leaf != nil {
			w.wireLeaf(home, parent)
		}
		if home.Focused == sib {
			home.Focused = parent
		}
	}
	dir, second := DirH, true
	switch zone {
	case dropLeft:
		dir, second = DirH, false
	case dropTop:
		dir, second = DirV, false
	case dropBottom:
		dir, second = DirV, true
	}
	srcNode := src
	mine := *target
	mine.hnd, mine.dragH, mine.confKey = ui.Handle{}, ui.Handle{}, ""
	*target = PaneNode{Dir: dir, Percent: 50}
	if second {
		target.Ch[0], target.Ch[1] = &mine, srcNode
	} else {
		target.Ch[0], target.Ch[1] = srcNode, &mine
	}
	w.swapNodeMeta(target, &mine)
	w.wireLeaf(dest, &mine)
	dest.Focused = srcNode
	w.wireLeaf(dest, srcNode) // its exit now closes the tab it joined
	w.closeIfEmpty(home)
	w.changed()
}

func swapNodeMap[V any](m map[*PaneNode]V, a, b *PaneNode) {
	if m == nil || a == b {
		return
	}
	va, oka := m[a]
	vb, okb := m[b]
	delete(m, a)
	delete(m, b)
	if oka {
		m[b] = va
	}
	if okb {
		m[a] = vb
	}
}

func (w *Workspace) swapNodeMeta(a, b *PaneNode) {
	swapNodeMap(w.paneRule, a, b)
	swapNodeMap(w.paneRuleMiss, a, b)
	swapNodeMap(w.paneTold, a, b)
	swapNodeMap(w.paneTask, a, b)
	swapNodeMap(w.muxStates, a, b)
	swapNodeMap(w.muxCollapsed, a, b)
	swapNodeMap(w.muxMiss, a, b)
}

// closeIfEmpty removes a tab whose tree lost its last leaf — it owns
// no content anymore (the leaf moved, not closed). A strip that loses
// its last tab closes its window, as removeTab does.
func (w *Workspace) closeIfEmpty(t *Tab) {
	if t.Root != nil && (t.Root.Leaf != nil || len(t.Leaves()) > 0) {
		return
	}
	for i, x := range w.Tabs {
		if x == t {
			w.removeTab(i)
			return
		}
	}
}
