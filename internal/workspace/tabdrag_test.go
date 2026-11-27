package workspace

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/hc"
)

// dragTabTo drags the tab row at b and releases below the strip.
func dragTabTo(tt *ui.Tester, b ui.Rect, y float32) {
	gx, gy := b.X+10, b.Y+b.H/2
	tt.Press(gx, gy)
	tt.Frame()
	for i := 1; i <= 6; i++ {
		tt.Move(gx, gy+(y-gy)*float32(i)/6)
		tt.Frame()
	}
	tt.Release(gx, y)
	tt.Frame()
}

// Dragging a tab below the strip tears it out: it leaves the strip and
// the app gets it for a window of its own, panes and all.
func TestTabDragTearsOut(t *testing.T) {
	testStore(t)
	w := newWS(t)
	if err := w.AddTab(`d:\two`); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()

	tab := w.Tabs[1]
	leaf := tab.Focused.Leaf
	var torn *Tab
	var into *Workspace
	w.OnTearOff = func(t *Tab, sx, sy int32) {
		torn = t
		into = NewBare(w.NewPane)
		into.Adopt(t)
	}
	b := tab.stripBounds
	if b.W == 0 {
		t.Fatal("tab row has no bounds")
	}
	dragTabTo(tt, b, b.Y+b.H+120)

	if torn == nil {
		t.Fatalf("no tear-off: %d tabs suggest it reordered", len(w.Tabs))
	}
	if torn != tab {
		t.Fatal("tore off the wrong tab")
	}
	if len(w.Tabs) != 1 || w.Tabs[0] == tab {
		t.Fatalf("strip holds %d tabs; the torn one is still there", len(w.Tabs))
	}
	if into == nil || len(into.Tabs) != 1 || into.Tabs[0] != tab || into.Active != 0 {
		t.Fatalf("new window got %v", into)
	}
	if tab.Focused == nil || tab.Focused.Leaf != leaf {
		t.Fatal("the pane did not come along")
	}
}

// A window whose last tab is torn out has nothing left to show: it
// closes, the tab living on in the window it was dropped into.
func TestTabDragTearsOutOnlyTab(t *testing.T) {
	testStore(t)
	w := newWS(t)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	tab := w.Tabs[0]
	var torn *Tab
	closed := 0
	w.OnLastTabClosed = func() { closed++ }
	w.OnTearOff = func(t *Tab, sx, sy int32) { torn = t }
	b := tab.stripBounds
	dragTabTo(tt, b, b.Y+b.H+120)
	if torn != tab {
		t.Fatal("the only tab was not torn off")
	}
	if closed != 1 {
		t.Fatalf("the emptied window did not close (closed=%d)", closed)
	}
	if len(w.Tabs) != 0 {
		t.Fatalf("source window kept %d tabs", len(w.Tabs))
	}
}

// Without a hook to close it, an emptied strip gets a fresh tab: the
// window stays a window rather than going blank.
func TestTabDragOnlyTabKeepsWindowWithoutCloseHook(t *testing.T) {
	testStore(t)
	w := newWS(t)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	tab := w.Tabs[0]
	w.OnTearOff = func(t *Tab, sx, sy int32) {}
	dragTabTo(tt, tab.stripBounds, tab.stripBounds.Y+tab.stripBounds.H+120)
	if len(w.Tabs) != 1 || w.Tabs[0] == tab {
		t.Fatalf("source window has %d tabs, want one fresh", len(w.Tabs))
	}
}

// A drag that stays up in the strip tears nothing out.
func TestTabDragInStripKeepsTab(t *testing.T) {
	testStore(t)
	w := newWS(t)
	if err := w.AddTab(`d:\two`); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	torn := 0
	w.OnTearOff = func(t *Tab, sx, sy int32) { torn++ }
	b := w.Tabs[1].stripBounds
	dragTabTo(tt, b, b.Y+b.H/2)
	if torn != 0 {
		t.Fatal("a click in the strip tore the tab out")
	}
	if len(w.Tabs) != 2 {
		t.Fatalf("tabs=%d, want 2", len(w.Tabs))
	}
}

// A tab dragged onto another window moves into that window's strip
// instead of tearing out a new one: Windows Terminal's cross-window drag.
func TestTabDropMovesToOtherWindow(t *testing.T) {
	testStore(t)
	w := newWS(t)
	if err := w.AddTab(`d:\two`); err != nil {
		t.Fatal(err)
	}
	other := NewBare(w.NewPane)
	if err := other.AddTab(`d:\there`); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()

	tab := w.Tabs[1]
	// The real pointer is over no window here: the drop hook answers for
	// it, as the app does when a window of its own lies under the point.
	drops, tears := 0, 0
	w.OnDropTab = func(t *Tab, sx, sy int32) bool {
		drops++
		other.Adopt(t)
		return true
	}
	w.OnTearOff = func(t *Tab, sx, sy int32) { tears++ }
	dragTabTo(tt, tab.stripBounds, tab.stripBounds.Y+tab.stripBounds.H+120)

	if drops != 1 || tears != 0 {
		t.Fatalf("drops=%d tears=%d, want the other window to take it", drops, tears)
	}
	if len(other.Tabs) != 2 || other.Tabs[1] != tab || other.Active != 1 {
		t.Fatalf("other window holds %d tabs, active %d", len(other.Tabs), other.Active)
	}
	if len(w.Tabs) != 1 || w.Tabs[0] == tab {
		t.Fatalf("source holds %d tabs, want the one left", len(w.Tabs))
	}
}

// With no window under the pointer the same drag tears a window out.
func TestTabDropWithoutTargetTearsOut(t *testing.T) {
	testStore(t)
	w := newWS(t)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	tab := w.Tabs[0]
	tears := 0
	w.OnDropTab = func(t *Tab, sx, sy int32) bool { return false }
	w.OnTearOff = func(t *Tab, sx, sy int32) { tears++ }
	dragTabTo(tt, tab.stripBounds, tab.stripBounds.Y+tab.stripBounds.H+120)
	if tears != 1 {
		t.Fatalf("tears=%d, want 1", tears)
	}
}

func TestHerdrTabCannotBeDraggedToAnotherWindowOrTornOff(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.srcs.add(newHerdrSource(hc.Options{Machine: "box-01"}, nil, nil))
	node := &PaneNode{Leaf: &fakePane{title: "remote"}, Source: "box-01"}
	tab := &Tab{
		Root:    node,
		Focused: node,
		Space:   spaceKey("box-01", "_"),
		bounds:  map[*PaneNode]ui.Rect{},
	}
	w.Tabs = append(w.Tabs, tab)
	w.useSpace(tab.Space)

	drops, tears := 0, 0
	w.OnDropTab = func(*Tab, int32, int32) bool {
		drops++
		return false
	}
	w.OnTearOff = func(*Tab, int32, int32) { tears++ }

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	dragTabTo(tt, tab.stripBounds, tab.stripBounds.Y+tab.stripBounds.H+120)

	if drops != 0 || tears != 0 {
		t.Fatalf("drops=%d tears=%d, want both routes blocked", drops, tears)
	}
	if indexOfTab(w.Tabs, tab) < 0 {
		t.Fatal("the Herdr tab left its source workspace")
	}

	if w.DropTabAt(indexOfTab(w.Tabs, tab), 100, 100) {
		t.Fatal("DropTabAt accepted the Herdr tab")
	}
	w.DetachTab(indexOfTab(w.Tabs, tab))
	if drops != 0 || tears != 0 || indexOfTab(w.Tabs, tab) < 0 {
		t.Fatal("DetachTab moved the Herdr tab")
	}
}

// Adopt points a pane that holds its workspace back at the new one: a
// settings page adopted into a torn-out window edits that window.
func TestAdoptRebindsPaneWorkspace(t *testing.T) {
	testStore(t)
	w := newWS(t)
	sp := NewSettingsPane(w, "Appearance")
	n := &PaneNode{Leaf: sp}
	tab := &Tab{Root: n, Focused: n, bounds: map[*PaneNode]ui.Rect{}}

	nw := NewBare(w.NewPane)
	nw.Adopt(tab)
	if len(nw.Tabs) != 1 || nw.Tabs[0] != tab || nw.Active != 0 {
		t.Fatalf("adopted tabs=%d active=%d", len(nw.Tabs), nw.Active)
	}
	if sp.W != nw {
		t.Fatal("the settings page still points at the window it came from")
	}
}
