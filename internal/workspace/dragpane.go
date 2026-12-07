package workspace

import (
	"fmt"
	"os"
	"time"

	"gotta/internal/hc"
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
	src      *PaneNode
	x, y     float32
	pressX   float32
	pressY   float32
	pending  bool // still under the drag threshold: no preview yet
	ended    bool // the pointer released; cleared next build
	hoverTab int  // tab row the pointer rests on (-1 none)
	hoverAt  time.Time
	dropLeaf *PaneNode // leaf under the pointer right now (preview + commit)
	dropZone int       // the zone it would take
	armed    bool // a frame saw the button held — only then a poll-release counts
	over     bool // pointer is over the window — false means a release off-window
}

// tabDrag tracks a drag begun on a tab row: a release off the window
// (or well below the strip) tears the tab into its own window — the
// Windows Terminal gesture — while an in-strip release still reorders.
type tabDrag struct {
	tab              *Tab
	x, y             float32
	pressX, pressY   float32
	t0               time.Time
	pending          bool // below the move threshold — still a click
	armed            bool
	over             bool
	ended            bool // the engine drag released; commit in the View poll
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
	inside := d.over && d.y <= float32(TabBarHeight)+24
	var sx, sy int32
	if w.Win != nil {
		pt, ok := releasePoint(w.hwnd())
		if !ok {
			w.DetachTab(idx)
			return
		}
		inside, sx, sy = pt.inside && pt.wy <= int32(TabBarHeight)+24, pt.sx, pt.sy
	}
	if inside {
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
func (w *Workspace) paneTools(c *ui.Context, t *Tab, n *PaneNode, dragging, menuOpen bool) {
	th := c.Theme()
	ui.Row(c).Key("pane-tools").Absolute().Top(0).Left(0).Right(0).Justify(ui.Center).PassThrough().Children(func() {
		chip := ui.Row(c).Key("pane-chip").AlignItems(ui.Center)
		chipHov := chip.Hovered()
		expanded := chipHov || dragging || menuOpen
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
			// Split right and split down ask whoever owns the pane: a
			// local tab splits here, a client tab asks the core, a herdr
			// tab asks the server.
			split := func(dir int) {
				t.Focused = n
				if hu := w.herdrTabState(t); hu != nil {
					side := "right"
					if dir == DirV {
						side = "down"
					}
					if id := hu.ids[n.Leaf]; id != "" {
						w.herdrSplitPane(id, side)
					}
					return
				}
				if hu := w.hcTabState(t); hu != nil {
					if id := hu.ids[n.Leaf]; id != "" {
						w.hcSelect(hu, id)
						w.hcSplit(hu, dir)
					}
					return
				}
				_ = t.Split(w, dir, true)
			}
			toolBtn := func(key string, ic *ui.SVG, label string, danger bool, onClick func(), menu func(*ui.Menu)) {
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
				if menu != nil {
					btn.ContextMenu(menu)
				}
				btn.Children(func() {
					ui.Icon(c, ic).Size(14, 14).TextColor(icCol)
				}).OnClick(onClick)
			}
			if expanded {
				toolBtn("pane-split-right", icons.PanelRight, i18n.T("terminal.menu.split_pane_right"), false,
					func() { split(DirH) }, func(m *ui.Menu) { w.splitEnvTargetsMenu(m, t, n, DirH) })
				toolBtn("pane-split-down", icons.PanelBottom, i18n.T("terminal.menu.split_pane_down"), false,
					func() { split(DirV) }, func(m *ui.Menu) { w.splitEnvTargetsMenu(m, t, n, DirV) })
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
				gripCol = th.TextMuted.Alpha(0.75)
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
				}, nil)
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
	d := w.paneDrag
	if d == nil || d.pending || n == d.src {
		return
	}
	t := c.Theme()
	r := n.hnd.Bounds(c)
	if r.W < 40 || r.H < 40 {
		return
	}
	zones := []struct {
		x, y, zw, zh   float32 // hit strip, fractions of the leaf
		px, py, pw, ph float32 // preview region it commits
		zone           int
	}{
		{0, 0, .26, 1, 0, 0, .5, 1, dropLeft},
		{.74, 0, .26, 1, .5, 0, .5, 1, dropRight},
		{.26, 0, .48, .26, 0, 0, 1, .5, dropTop},
		{.26, .74, .48, .26, 0, .5, 1, .5, dropBottom},
		{.26, .26, .48, .48, 0, 0, 1, 1, dropCenter},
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
	if d.x >= r.X && d.x < r.X+r.W && d.y >= r.Y && d.y < r.Y+r.H {
		nx, ny := (d.x-r.X)/r.W, (d.y-r.Y)/r.H
		var px, py, pw, ph float32
		zone := dropCenter
		switch {
		case nx < .26:
			px, py, pw, ph, zone = 0, 0, .5, 1, dropLeft
		case nx > .74:
			px, py, pw, ph, zone = .5, 0, .5, 1, dropRight
		case ny < .26:
			px, py, pw, ph, zone = 0, 0, 1, .5, dropTop
		case ny > .74:
			px, py, pw, ph, zone = 0, .5, 1, .5, dropBottom
		default:
			px, py, pw, ph = 0, 0, 1, 1
		}
		d.dropLeaf, d.dropZone = n, zone
		ui.Box(c).Absolute().Left(r.W*px).Top(r.H*py).Width(r.W*pw).Height(r.H*ph).
			Border(1.5, t.Accent).Background(t.Accent.Alpha(0.22)).PassThrough()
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
		src.Source, target.Source = target.Source, src.Source
		src.healed, target.healed = target.healed, src.healed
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
	for _, i := range w.spaceTabs(w.curSpaceKey()) {
		t := w.Tabs[i]
		b := t.stripBounds
		if b.W > 0 && x >= b.X && x < b.X+b.W && y >= b.Y && y < b.Y+b.H {
			if d.hoverTab != i {
				d.hoverTab, d.hoverAt = i, time.Now()
			} else if i != w.Active && time.Since(d.hoverAt) > 300*time.Millisecond {
				w.Activate(i)
				d.dropLeaf = nil // leaf rects are the old tab's now
			}
			return
		}
	}
}

// tabUnder returns the tab whose strip row contains the point, or nil.
func (w *Workspace) tabUnder(x, y float32) *Tab {
	for _, i := range w.spaceTabs(w.curSpaceKey()) {
		t := w.Tabs[i]
		b := t.stripBounds
		if b.W > 0 && x >= b.X && x < b.X+b.W && y >= b.Y && y < b.Y+b.H {
			return t
		}
	}
	return nil
}

// finishPaneDrag commits a release: over a leaf the stored preview
// zone applies (same tab via dropPane, another via dropPaneCross);
// over a foreign tab row the pane splits in beside that tab's focus;
// off the window it leaves as a window of its own, under the pointer.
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
	// Already applied by an engine ui.Drop on the same release.
	if w.tabOf(d.src) == nil {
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
	switch {
	case out:
		w.detachLeafWindow(d.src, sx, sy) // Windows-Terminal-style tear-out
	case overTab != nil && overTab != w.tabOf(d.src):
		// Released on another tab's row: the pane merges into that tab,
		// beside its focused leaf — how a lone pane joins another tab.
		w.movePaneToTab(d.src, overTab)
	case d.dropLeaf != nil && d.dropLeaf != d.src:
		if w.tabOf(d.dropLeaf) == w.tabOf(d.src) {
			w.dropPane(d.src, d.dropLeaf, d.dropZone)
		} else {
			w.dropPaneCross(d.src, d.dropLeaf, d.dropZone)
		}
	}
	w.changed()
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
	leaf := src.Leaf
	// The pane leaves this tab's client: the pairing is rebuilt by the
	// window that takes it, from the terminal the pane carries.
	if hu := w.hcs[home]; hu != nil {
		hu.unbind(leaf)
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
	// The node travels, not a fresh one built from its leaf: a pane
	// thrown into another window keeps its name and the machine its
	// stream comes from.
	n := *src
	n.hnd, n.dragH, n.confKey = ui.Handle{}, ui.Handle{}, ""
	// A client tab's pane carries its core with it: the window that takes
	// this leaf dials the same core and adopts the stream, which only
	// works if the tab still says which core — and which machine — it
	// came from.
	var opts *hc.Options
	if home.HCOpts != nil {
		o := *home.HCOpts
		opts = &o
	} else if src.Source != "" {
		// A source pane carries its machine the same way: the dial it
		// needs is the source's own.
		if s := w.srcs.get(src.Source); s != nil {
			if d, ok := s.(interface{ Dial() hc.Options }); ok {
				o := d.Dial()
				opts = &o
			}
		}
	}
	t := &Tab{Root: &n, Focused: &n, bounds: map[*PaneNode]ui.Rect{}, HCOpts: opts}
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
