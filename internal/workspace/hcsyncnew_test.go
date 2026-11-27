package workspace

import (
	"testing"

	"gotta/internal/hc"
)

// A terminal that was just started is not in the subscription yet: the
// core answers `terminal.run` before its change event arrives. A sync in
// that window must not read "not listed" as "ended" — doing so unmounted
// the brand-new pane, and when it was the last pane of the last herdr
// tab that closed the window tab, which closes the window: the app
// vanished the moment a new terminal was named.
func TestHCSyncKeepsATerminalTheCoreHasNotReported(t *testing.T) {
	w, hu, tb, _ := newHCCore(t, liveTerm("t1", `C://a`, 1))
	w.hcFillInitial(tb, hu)
	windows := len(w.Tabs)

	// The new terminal exists on the core, but no event has carried it
	// into the subscription set yet.
	if err := w.hcMountInNewTabNamed(tb, hu, "t2", true, "probe"); err != nil {
		t.Fatalf("mount the new tab: %v", err)
	}
	if len(hu.tabs) != 2 {
		t.Fatalf("tabs = %d, want 2", len(hu.tabs))
	}

	// Any event is enough: a status line from another terminal is what
	// a real core sends constantly.
	w.hcSync(hu, hc.Event{Type: "status", Terminal: "t1"})

	if len(w.Tabs) != windows {
		t.Fatalf("window tabs = %d, want %d: the window tab was closed", len(w.Tabs), windows)
	}
	if len(hu.tabs) != 2 {
		t.Fatalf("herdr tabs = %d, want 2: the new tab was dropped", len(hu.tabs))
	}
	if tb.Root == nil || tb.Focused == nil {
		t.Fatalf("the new pane was unmounted before the core reported it")
	}
	if got := hu.ids[tb.Focused.Leaf]; got != "t2" {
		t.Fatalf("focused pane streams %q, want t2", got)
	}
}

// An ended terminal still loses its pane — but only the pane: a sync
// must never take the tab with it. hcUnmount closed the window tab when
// the pane was the last one of the last herdr tab, and a closed last
// tab closes the window.
func TestHCSyncDropsAnEndedPaneButKeepsTheTab(t *testing.T) {
	w, hu, tb, core := newHCCore(t, liveTerm("t1", `C://a`, 1))
	w.hcFillInitial(tb, hu)
	windows := len(w.Tabs)
	core.finish("t1")

	w.hcSync(hu, hc.Event{Type: "exit", Terminal: "t1"})

	if len(w.Tabs) != windows {
		t.Fatalf("window tabs = %d, want %d: a sync closed the window tab", len(w.Tabs), windows)
	}
	if len(hu.tabs) != 1 {
		t.Fatalf("herdr tabs = %d, want 1: a sync dropped the tab", len(hu.tabs))
	}
	// What is left is either an empty client — ready for the next
	// terminal — or the screen the ended one left. Never a dead pane
	// bound to a terminal the core no longer runs.
	for _, n := range tb.Leaves() {
		if addr := hu.ids[n.Leaf]; addr != "" && addr != "t1" {
			t.Fatalf("pane streams %q after t1 ended", addr)
		}
	}
}
