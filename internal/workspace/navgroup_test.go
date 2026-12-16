package workspace

import (
	"strings"
	"testing"
)

// A group is a drawer of tabs with a colour of its own, the way Edge's
// vertical tabs are: the colour belongs to the group and reaches the
// rows under it, and ungrouping empties the drawer onto the machine's
// floor instead of ending the tabs in it.
func TestAGroupWearsItsOwnColour(t *testing.T) {
	testStore(t)
	w := newWS(t)
	sp := w.addOwnSpace("", "api")
	if sp.Color != "" {
		t.Fatalf("a new group starts coloured: %q", sp.Color)
	}
	block := navDefaultTint()
	if got := w.navGroupTint(block, *w.spaceOf(sp.Key)); got != block {
		t.Fatalf("an uncoloured group = %v, want the block's %v", got, block)
	}
	w.setOwnSpaceColour("", sp.ID, "green")
	got := w.navGroupTint(block, *w.spaceOf(sp.Key))
	if got == block {
		t.Fatal("a coloured group still wears the block's colour")
	}
	if want := w.colorFor("green"); got != want {
		t.Fatalf("group colour = %v, want the palette's %v", got, want)
	}
	// The project tree renders cleanly whether spaces are coloured or uncoloured.
	if err := w.AddTab(`d:\two`); err != nil {
		t.Fatal(err)
	}
	w.Tabs[1].Rename = "api"
	tt := frameOutline(w)
	tt.Frame()
	if !tt.HasText("api") {
		t.Fatalf("session left the tree: %v", tt.Texts())
	}
	w.setOwnSpaceColour("", sp.ID, "")
	tt.Frame()
	if !tt.HasText("api") {
		t.Fatalf("session missing after clearing space colour: %v", tt.Texts())
	}
}

// The colour is the group's, so it comes back with the group: a window
// that opens again shows the same coloured drawers.
func TestAGroupsColourSurvivesTheSave(t *testing.T) {
	testStore(t)
	w := newWS(t)
	sp := w.addOwnSpace("", "build")
	w.setOwnSpaceColour("", sp.ID, "cyan")
	if err := w.Save(); err != nil {
		t.Fatal(err)
	}
	st := Load()
	if st == nil {
		t.Fatal("no save to read back")
	}
	found := false
	for _, s := range st.Spaces {
		if s.ID == sp.ID {
			found = true
			if s.Color != "cyan" {
				t.Fatalf("the save lost the colour: %+v", s)
			}
		}
	}
	if !found {
		t.Fatalf("the save has no %q: %+v", sp.ID, st.Spaces)
	}
	w2 := newWS(t)
	w2.Apply(st)
	got := w2.spaceOf(sp.Key)
	if got == nil || got.Color != "cyan" {
		t.Fatalf("restored group = %+v, want cyan", got)
	}
}

// Ungroup is not close: the tabs move to the machine's floor space and
// keep their terminals; only the label disappears.
func TestUngroupEmptiesTheDrawerOntoTheFloor(t *testing.T) {
	testStore(t)
	w := newWS(t)
	// addOwnSpace lands the window in the new group, which has no tabs of
	// its own yet: the tabs are moved in by hand, the way a drag does it.
	sp := w.addOwnSpace("", "review")
	if err := w.AddTab("d:\\two"); err != nil {
		t.Fatal(err)
	}
	for _, mv := range w.Tabs {
		mv.Space = sp.Key
	}
	tabs := len(w.Tabs)
	w.ungroupSpace(sp)
	if len(w.Tabs) != tabs {
		t.Fatalf("ungrouping closed tabs: %d, want %d", len(w.Tabs), tabs)
	}
	for i, tb := range w.Tabs {
		if want := spaceKey("", localSpaceID); w.tabSpace(tb) != want {
			t.Fatalf("tab %d stayed in the group: %q, want %q", i, w.tabSpace(tb), want)
		}
	}
	if w.spaceOf(sp.Key) != nil {
		t.Fatal("the group survived its ungrouping")
	}
	for _, s := range w.ownSpacesFor("") {
		if s.ID == sp.ID {
			t.Fatalf("the group is still listed: %+v", s)
		}
	}
	// And the tree says so: no "review" row, the floor's tabs under it.
	tt := frameOutline(w)
	tt.Frame()
	if strings.Contains(strings.Join(tt.Texts(), "|"), "review") {
		t.Fatalf("an ungrouped drawer is still in the tree: %v", tt.Texts())
	}
}

// The floor has no drawer to take away: ungrouping it would move every
// tab of the machine onto... itself, and lose nothing on the way. It
// does nothing at all.
func TestTheFloorCannotBeUngrouped(t *testing.T) {
	testStore(t)
	w := newWS(t)
	floor := normalDefaultSpace("")
	w.ungroupSpace(floor)
	if w.ActiveTab() == nil {
		t.Fatal("ungrouping the floor closed the window's tabs")
	}
	if len(w.normalSpaces("")) == 0 {
		t.Fatal("the floor disappeared")
	}
}
