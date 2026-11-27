package workspace

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/hc"
	"gotta/internal/i18n"
)

// This machine's band is its machine row: it lands in the machine's
// first space and never makes one. Making spaces is the band's ＋ and
// menu's job, and a machine holds as many as the person needs.
func TestMachineRowEntersItsFirstSpace(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.addOwnSpace("", "second")
	first := w.normalSpaces("")[0].Key
	before := len(w.normalSpaces(""))
	// Somewhere else first, so the click has to move.
	w.useSpace(spaceKey("", localSpaceID+"-1"))

	tt := frameOutline(w)
	row, ok := tt.Find(i18n.T("gotta.nav.local"))
	if !ok {
		t.Fatalf("no block for this machine: %v", tt.Texts())
	}
	tt.ClickAt(row.X+row.W/2, row.Y+row.H/2)
	tt.Frame()

	if got := w.curSpaceKey(); got != first {
		t.Fatalf("machine row landed in %q, want its first space %q", got, first)
	}
	if got := len(w.normalSpaces("")); got != before {
		t.Fatalf("clicking a machine made a space: %d spaces, want %d", got, before)
	}
}

// The connection + sits in the navigator's head: with no machine listed
// before it is connected, that is the only door in.
func TestNavigatorHeadCarriesTheConnectionButton(t *testing.T) {
	testStore(t)
	w := newWS(t)
	tt := frameOutline(w)
	tt.Frame()

	r, ok := tt.Find(i18n.T("gotta.conn.new"))
	if !ok {
		t.Fatalf("no connection + in the navigator: %v", tt.Texts())
	}
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.menu.ssh")) {
		t.Fatalf("the + did not open the connection menu: %v", tt.Texts())
	}
}

// Connecting to a target that is already there lands where it lives:
// one machine, one listing, whatever the menu was clicked twice.
func TestConnectingAgainLandsOnTheMachine(t *testing.T) {
	testStore(t)

	t.Run("ssh", func(t *testing.T) {
		w := newWS(t)
		w.pushTabIn(&fakePane{title: "box", cwd: "~"}, "ssh box", w.spaceForMachine("ssh:box"))
		w.useSpace(spaceKey("", localSpaceID))

		if !w.jumpToMachine("ssh:box") {
			t.Fatal("a machine with an open tab was not found")
		}
		if got, want := w.curSpaceKey(), spaceKey("ssh:box", localSpaceID); got != want {
			t.Fatalf("landed in %q, want %q", got, want)
		}
		if got := len(w.remoteMachinesInUse()); got != 1 {
			t.Fatalf("the machine listed %d times, want once", got)
		}
	})

	t.Run("herdr", func(t *testing.T) {
		w := newWS(t)
		src := newHerdrSource(hc.Options{Machine: "box-01"}, nil, &fakeHC{terms: hcTerms()})
		src.layout = hc.Layout{Spaces: []hc.Space{{ID: "sp1", Name: "checkout"}, {ID: "sp2", Name: "build"}}}
		w.srcs.add(src)

		if !w.jumpToMachine("box-01") {
			t.Fatal("a connected herdr machine was not found")
		}
		if got, want := w.curSpaceKey(), spaceKey("box-01", "sp1"); got != want {
			t.Fatalf("landed in %q, want the machine's first space %q", got, want)
		}
	})
}

// A machine with no space is not a row: closing the last space a machine
// had takes the machine out of the navigator with it.
func TestClosingTheLastSpaceDropsTheMachine(t *testing.T) {
	testStore(t)
	w := newWS(t)
	sp := w.addOwnSpace("ssh:box", "only")
	w.useSpace(spaceKey("", localSpaceID))

	if !w.machineInUse("ssh:box") {
		t.Fatal("the machine is not listed with a space of its own")
	}
	w.closeOwnSpace(sp)
	if w.machineInUse("ssh:box") {
		t.Fatalf("the machine outlived its last space: %v", w.allSpaces())
	}
	tt := frameOutline(w)
	tt.Frame()
	if tt.HasText("ssh:box") {
		t.Fatalf("the empty machine still has a row: %v", tt.Texts())
	}
}

// A space's own actions act on that space: the tab it makes lands there
// and the strip follows it, whether or not it was on screen.
func TestSpaceActionsStayInTheirSpace(t *testing.T) {
	testStore(t)
	w := newWS(t)
	sp := w.addOwnSpace("", "second")
	w.useSpace(spaceKey("", localSpaceID))

	w.newTabInSpace(sp)
	if got := w.curSpaceKey(); got != sp.Key {
		t.Fatalf("the new tab did not switch to its space: %q", got)
	}
	if n := len(w.spaceTabs(sp.Key)); n != 1 {
		t.Fatalf("the space holds %d tabs, want the new one", n)
	}
	if n := len(w.spaceTabs(spaceKey("", localSpaceID))); n != 1 {
		t.Fatalf("the other space changed: %d tabs", n)
	}
}

// The strip's chip is where a machine is connected while the navigator
// is away, so it shows whenever the sidebar does — even with a single
// space, where switching alone would not need it.
func TestSpaceChipShowsWheneverTheSidebarIsAway(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.explorerOpen = true
	if w.switcherShown() {
		t.Fatal("the chip is drawn with the sidebar open")
	}
	w.explorerOpen = false
	if !w.switcherShown() {
		t.Fatal("no chip with the sidebar closed and one space")
	}
	// The + beside it opens the same menu the navigator's does.
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	r, ok := tt.Find(i18n.T("gotta.conn.new"))
	if !ok {
		t.Fatalf("no connection + beside the chip: %v", tt.Texts())
	}
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.menu.ssh")) {
		t.Fatalf("the chip's + did not open the connection menu: %v", tt.Texts())
	}
}

// An expanded machine row leaves space tallies to the space rows below it
// rather than stacking duplicate badges; folding it surfaces the total.
func TestMachineCountShowsOnlyWhenFolded(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.pushTabIn(&fakePane{title: "box", cwd: "~"}, "ssh box", w.spaceForMachine("ssh:box"))
	w.useSpace(spaceKey("", localSpaceID))

	tt := frameOutline(w)
	tt.Frame()
	if got := countText(tt.Texts(), "1"); got != 2 {
		t.Fatalf("expanded machine stacked counts: count(\"1\") = %d in %v, want 2 (local default + ssh default)", got, tt.Texts())
	}

	w.setFold("machine:ssh:box", false)
	tt.Frame()
	if got := countText(tt.Texts(), "1"); got != 2 {
		t.Fatalf("folded machine lost its summary count: count(\"1\") = %d in %v, want 2", got, tt.Texts())
	}
}
