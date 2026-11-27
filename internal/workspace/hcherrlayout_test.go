package workspace

import (
	"testing"

	"gotta/internal/hc"
)

// The machine's own document decides what a client shows. Herdr keeps a
// space of four panes as one tab, and a client that made a tab for every
// terminal showed that one space as four.
func TestHCFillInitialFollowsHerdrsArrangement(t *testing.T) {
	w, hu, tb, core := newHCCore(t,
		liveTerm("t1", `C://a`, 1),
		liveTerm("t2", `C://b`, 2),
		liveTerm("t3", `C://c`, 3),
	)
	src := w.hcSourceUp(hc.Options{}, core.conn(), core)
	src.mu.Lock()
	src.layout = hc.Layout{Spaces: []hc.Space{{
		ID: "s1", Name: "work",
		Tabs: []hc.LayoutTab{{
			ID: "tab1",
			Root: &hc.PaneBox{Type: "row", Children: []hc.PaneBox{
				{Type: "block", Content: &hc.BoxContent{Terminal: "t1"}},
				{Type: "block", Content: &hc.BoxContent{Terminal: "t2"}},
				{Type: "block", Content: &hc.BoxContent{Terminal: "t3"}},
			}},
		}},
	}}}
	src.mu.Unlock()

	w.hcFillInitial(tb, hu)

	if n := len(hu.tabs); n != 1 {
		t.Fatalf("%d client tabs, want 1: a space of three panes is one screen", n)
	}
	got := shownTerminals(hu, tb)
	if len(got) != 3 {
		t.Fatalf("panes on screen = %v, want the three panes of the tab", got)
	}
	for _, want := range []string{"t1", "t2", "t3"} {
		if hu.paneFor(want) == nil {
			t.Fatalf("%s has no pane (%v)", want, got)
		}
	}
}

// A machine with no arrangement of its own keeps the old shape: a tab
// per terminal, because nothing says which panes share a screen.
func TestHCFillInitialWithoutAnArrangementKeepsATabPerTerminal(t *testing.T) {
	w, hu, tb, _ := newHCCore(t,
		liveTerm("t1", `C://a`, 1),
		liveTerm("t2", `C://b`, 2),
	)
	w.hcFillInitial(tb, hu)

	if n := len(hu.tabs); n != 2 {
		t.Fatalf("%d client tabs, want 2", n)
	}
}
