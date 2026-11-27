package workspace

import (
	"testing"
	"time"
)

// Switching herdr tabs swaps the layout on screen: each tab keeps its
// panes, so the one coming in arrives as it was left.
func TestHCSwitchTabsSwapsThePane(t *testing.T) {
	w, hu, tb, _ := newHCCore(t,
		liveTerm("t1", `C://a`, 1), liveTerm("t2", `C://b`, 2))
	w.hcFillInitial(tb, hu)
	if got := shownTerminals(hu, tb); len(got) != 1 || got[0] != "t1" {
		t.Fatalf("setup shows %v", got)
	}

	w.hcUseTab(hu, 1)
	if got := shownTerminals(hu, tb); len(got) != 1 || got[0] != "t2" {
		t.Fatalf("switched to %v, want [t2]", got)
	}
	if hu.sel != "t2" {
		t.Fatalf("selection = %q, want t2", hu.sel)
	}

	w.hcUseTab(hu, 0)
	if got := shownTerminals(hu, tb); len(got) != 1 || got[0] != "t1" {
		t.Fatalf("switched back to %v, want [t1]", got)
	}
}

// A tab keeps its layout while another is on screen: a split made in one
// tab is still there after visiting a second one.
func TestHCTabKeepsItsLayoutWhileAway(t *testing.T) {
	w, hu, tb, _ := newHCCore(t,
		liveTerm("t1", `C://a`, 1), liveTerm("t2", `C://b`, 2),
		liveTerm("t3", `C://c`, 3))
	w.hcFillInitial(tb, hu)
	// Put a second pane into the first tab.
	if err := w.hcMount(tb, hu, "t3", true, DirH); err != nil {
		t.Fatal(err)
	}
	if n := len(tabPanes(hu.tabs[0])); n != 2 {
		t.Fatalf("first tab holds %d panes, want 2", n)
	}

	w.hcUseTab(hu, 1)
	w.hcUseTab(hu, 0)
	if n := len(tabPanes(hu.tabs[0])); n != 2 {
		t.Fatalf("after coming back the tab holds %d panes", n)
	}
	if got := shownTerminals(hu, tb); len(got) != 2 {
		t.Fatalf("screen shows %v, want both panes", got)
	}
}

// Closing the last pane of a herdr tab drops that tab and shows its
// neighbour: the window does not close while another tab is there.
func TestHCClosingATabShowsTheNext(t *testing.T) {
	w, hu, tb, core := newHCCore(t,
		liveTerm("t1", `C://a`, 1), liveTerm("t2", `C://b`, 2))
	w.hcFillInitial(tb, hu)
	w.hcUseTab(hu, 1)
	tabs := len(w.Tabs)

	w.hcClosePane(tb, hu)
	if w.ask != nil && w.ask.open {
		yes := w.ask.onYes
		w.ask = nil
		yes()
	}
	for i := 0; i < 300 && len(hu.tabs) > 1; i++ {
		time.Sleep(5 * time.Millisecond)
		w.drainWork()
	}
	if len(hu.tabs) != 1 {
		t.Fatalf("%d herdr tabs, want 1", len(hu.tabs))
	}
	if len(w.Tabs) != tabs {
		t.Fatalf("closing a herdr tab closed the window tab (%d windows tabs)", len(w.Tabs))
	}
	if got := shownTerminals(hu, tb); len(got) != 1 || got[0] != "t1" {
		t.Fatalf("screen shows %v, want the neighbour t1", got)
	}
	// The terminal is not removed: dropping the view leaves the program
	// on the core, where the outline still lists it.
	if got := core.removed(); len(got) != 0 {
		t.Fatalf("removed %v, want nothing", got)
	}
}

// The sidebar no longer switches a machine view's inner tabs — there is
// no machine view, and herdr tabs are window tabs, switched by the
// window's own strip. The switching machinery itself still backs the
// tests above.
