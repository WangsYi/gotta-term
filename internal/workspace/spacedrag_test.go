package workspace

import (
	"strings"
	"testing"

	"gotta/internal/hc"
)

// Dropping a tab on another of this machine's spaces re-keys it: the
// tab joins that space, the strip switches to it, and the tab is the
// one the strip shows.
func TestDropTabJoinsAnotherSpace(t *testing.T) {
	w := newWS(t) // one tab in this machine's default space
	defaults := spaceKey("", localSpaceID)
	work := w.addOwnSpace("", "work") // made and entered
	w.useSpace(defaults)              // back to the tab

	from := w.spaceTabs(defaults)[0]
	w.dropTabOnSpace(from, work)

	if got := w.tabSpace(w.Tabs[from]); got != work.Key {
		t.Fatalf("the tab sits in %q, want %q", got, work.Key)
	}
	if w.curSpaceKey() != work.Key {
		t.Fatalf("the strip shows %q, want the space it dropped on", w.curSpaceKey())
	}
	if w.Active != indexOfTab(w.Tabs, w.Tabs[from]) {
		t.Fatal("the moved tab is not the one showing")
	}
}

// A tab of one machine refuses a space of another: a local shell has no
// place in a remote space, and the sidebar says so instead of moving it.
func TestDropTabRefusesAnotherMachine(t *testing.T) {
	w := newWS(t)
	foreign := WSpace{Key: "ssh:box/main", Source: "ssh:box", ID: "main", Name: "box"}

	w.dropTabOnSpace(0, foreign)

	if w.srcErr == "" {
		t.Fatal("the cross-machine drop kept quiet")
	}
	if w.tabSpace(w.Tabs[0]) == foreign.Key {
		t.Fatal("the tab moved onto another machine's space")
	}
}

// A pane dropped on a space row leaves its tab and becomes a new tab of
// that space, which the strip then shows; the tab it left keeps its
// other panes.
func TestDropPaneJoinsAnotherSpaceAsTab(t *testing.T) {
	w := newWS(t)
	tb := w.ActiveTab()
	if err := tb.Split(w, DirH, true); err != nil {
		t.Fatal(err)
	}
	defaults := spaceKey("", localSpaceID)
	work := w.addOwnSpace("", "work")
	w.useSpace(defaults)

	src := tb.Leaves()[0]
	w.movePaneToSpace(src, work)

	if got := len(tb.Leaves()); got != 1 {
		t.Fatalf("the tab it left holds %d panes, want 1", got)
	}
	moved := w.Tabs[w.Active]
	if w.tabSpace(moved) != work.Key {
		t.Fatalf("the pane landed in %q, want %q", w.tabSpace(moved), work.Key)
	}
	if moved.Root != src || moved.Root.Leaf == nil {
		t.Fatal("the moved pane is not its new tab's whole tree")
	}
	if moved.Root.Leaf != src.Leaf {
		t.Fatal("the pane lost its session on the way over")
	}
}

// A removal that shifts Active onto a tab of ANOTHER space is a tab the
// strip never shows: Active aims back inside the space the user is in —
// at nothing, when that space is empty.
func TestRemoveTabKeepsActiveInsideTheSpace(t *testing.T) {
	w := newWS(t) // one tab in the default space
	w.addOwnSpace("", "work")
	_ = w.addTab(w.Shell, "") // a tab in the new space
	w.useSpace(spaceKey("", localSpaceID)) // the strip shows the default space

	w.removeTab(0) // the default space's only tab

	if w.Active != -1 {
		t.Fatalf("Active = %d, names a tab of the space the strip does not show", w.Active)
	}
}

// The machine a tab belongs to reads out of its space key; the default
// space of this machine has no machine at all.
func TestTabMachineReadsTheSpaceKey(t *testing.T) {
	w := newWS(t)
	if m := w.tabMachine(w.Tabs[0]); m != "" {
		t.Fatalf("a local tab's machine = %q, want none", m)
	}
	w.Tabs[0].Space = "ssh:box/main"
	if m := w.tabMachine(w.Tabs[0]); m != "ssh:box" {
		t.Fatalf("machine = %q, want ssh:box", m)
	}
	w.Tabs[0].Space = "dev-7/ab12"
	if m := w.tabMachine(w.Tabs[0]); m != "dev-7" {
		t.Fatalf("machine = %q, want dev-7", m)
	}
}

// A machine shows its spaces only while the window holds tabs of it:
// the ssh list on file is a phone book, not a presence list.
func TestSpacesListOnlyMachinesInUse(t *testing.T) {
	w := newWS(t)
	w.Tabs[0].Space = "ssh:box/main"

	machines := spaceMachines(w.allSpaces())
	if len(machines) != 2 || machines[0] != "" || machines[1] != "ssh:box" {
		t.Fatalf("spaces list machines %v, want this machine and ssh:box", machines)
	}

	// The tab (and with it the session) gone, the machine goes too.
	w.Tabs[0].Space = ""
	machines = spaceMachines(w.allSpaces())
	if len(machines) != 1 || machines[0] != "" {
		t.Fatalf("spaces list machines %v, want only this machine", machines)
	}
}

// A herdr connection through a hop (its key reads wsl:… or ssh:…)
// answers for its machine: the tabs it opened do not list the machine
// a second time as an ordinary one.
func TestSpacesSkipMachinesAHerdrConnectionAnswers(t *testing.T) {
	w := newWS(t)
	w.srcs.add(newHerdrSource(hc.Options{Wsl: "Ubuntu"}, nil, nil))
	w.Tabs[0].Space = "wsl:Ubuntu/ab12" // a tab the herdr source opened

	machines := spaceMachines(w.allSpaces())
	if n := strings.Count(strings.Join(machines, ","), "wsl:Ubuntu"); n != 1 {
		t.Fatalf("wsl:Ubuntu listed %d times (%v), want once as the herdr connection", n, machines)
	}
}

func spaceMachines(spaces []WSpace) []string {
	out := make([]string, len(spaces))
	for i, sp := range spaces {
		out[i] = sp.Source
	}
	return out
}
