package workspace

import (
	"testing"
	"time"

	"gotta/internal/hc"
)

// shownTerminals is the terminals the tab has a pane for, in order.
func shownTerminals(hu *hcUI, t *Tab) []string {
	out := make([]string, 0, len(t.Leaves()))
	for _, n := range t.Leaves() {
		if addr := hu.ids[n.Leaf]; addr != "" {
			out = append(out, addr)
		}
	}
	return out
}

func hasAll(got []string, want ...string) bool {
	set := map[string]bool{}
	for _, a := range got {
		set[a] = true
	}
	for _, a := range want {
		if !set[a] {
			return false
		}
	}
	return true
}

// "New terminal" opens a tab of its own — herdr's + makes a tab, and a
// split is what adds a pane to one. It used to take over the focused
// pane, which closed that pane's stream and left the terminal it was
// showing alive on the core with nothing on screen.
func TestHCNewTerminalOpensItsOwnTab(t *testing.T) {
	w, hu, tb, core := newHCCore(t, liveTerm("t1", `C://a`, 1), liveTerm("t2", `C://a`, 2))
	for _, m := range []struct {
		addr  string
		split bool
	}{{"t1", false}, {"t2", true}} {
		if err := w.hcMount(tb, hu, m.addr, m.split, DirH); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(tb.Leaves()); n != 2 {
		t.Fatalf("setup left %d panes", n)
	}
	tabs := len(hu.tabs)

	w.hcNewTerminal(hu)
	for i := 0; i < 200 && len(hu.tabs) == tabs; i++ {
		time.Sleep(5 * time.Millisecond)
		w.drainWork()
	}

	if n := len(core.runs()); n != 1 {
		t.Fatalf("ran %d terminals, want 1", n)
	}
	if len(hu.tabs) != tabs+1 {
		t.Fatalf("%d herdr tabs, want %d", len(hu.tabs), tabs+1)
	}
	// The tab the person was in keeps both its panes...
	if n := len(tabPanes(hu.tabs[0])); n != 2 {
		t.Fatalf("the old tab holds %d panes, want 2", n)
	}
	// ...and the new terminal arrives in its own, on screen.
	if n := len(tb.Leaves()); n != 1 {
		t.Fatalf("the new tab shows %d panes, want 1", n)
	}
	if hu.sel == "" || hu.ids[tb.Focused.Leaf] != hu.sel {
		t.Fatalf("focus = %q, want the new terminal", hu.sel)
	}
}

// A terminal that appears while the client is open — started here, by
// another client, by an agent — gets a tab as soon as the core says so.
// It does not join the tab on screen: a terminal arriving is a new tab,
// the way herdr's + makes one, not a new pane nobody asked for.
func TestHCSyncOpensATabForATerminalThatAppeared(t *testing.T) {
	w, hu, tb, core := newHCCore(t, liveTerm("t1", `C://a`, 1))
	w.hcFillInitial(tb, hu)
	if got := shownTerminals(hu, tb); len(got) != 1 {
		t.Fatalf("setup shows %v", got)
	}

	core.add(liveTerm("t2", `C://b`, 2))
	w.hcSync(hu, hc.Event{Type: "terminal", Terminal: "t2"})

	if len(hu.tabs) != 2 {
		t.Fatalf("%d herdr tabs, want 2", len(hu.tabs))
	}
	if got := shownTerminals(hu, tb); len(got) != 1 || got[0] != "t1" {
		t.Fatalf("panes on screen = %v, want [t1]", got)
	}
	terms := hu.tabTerms(hu.tabs[1])
	if len(terms) != 1 || terms[0].Address != "t2" {
		t.Fatalf("the new tab = %v, want t2", terms)
	}
}

// A pane that appears because the core grew does not take the keyboard:
// an agent starting a terminal is no reason to stop typing where you
// were.
func TestHCSyncKeepsTheKeyboardWhereItWas(t *testing.T) {
	w, hu, tb, core := newHCCore(t, liveTerm("t1", `C://a`, 1), liveTerm("t2", `C://a`, 2))
	w.hcFillInitial(tb, hu)
	w.hcSelect(hu, "t1")

	core.add(liveTerm("t3", `C://a`, 3))
	w.hcSync(hu, hc.Event{Type: "terminal", Terminal: "t3"})

	if hu.paneFor("t3") == nil {
		t.Fatalf("t3 has no pane (%v)", leafTitles(tb))
	}
	if hu.sel != "t1" || tb.Focused == nil || hu.ids[tb.Focused.Leaf] != "t1" {
		t.Fatalf("focus moved to %q", hu.sel)
	}
}
