package workspace

import (
	"reflect"
	"testing"
)

func tabNums(hu *hcUI) []int {
	out := make([]int, 0, len(hu.tabs))
	for _, g := range hu.tabs {
		out = append(out, g.num)
	}
	return out
}

// Tab numbers are handed out in order and never reused: closing the
// second of three tabs leaves 1 and 3, and the next tab is 4 —
// "go to tab 3" keeps meaning the tab it said all session.
func TestHCTabNumbersGrowAndAreNotReused(t *testing.T) {
	w, hu, tb, _ := newHCCore(t,
		liveTerm("t1", `C://a`, 1), liveTerm("t2", `C://b`, 2),
		liveTerm("t3", `C://c`, 3))
	w.hcFillInitial(tb, hu)
	if got := tabNums(hu); !reflect.DeepEqual(got, []int{1, 2, 3}) {
		t.Fatalf("numbers = %v, want [1 2 3]", got)
	}

	// Close the middle tab the way the strip does, then open another.
	hu.stash()
	hu.tabs = append(hu.tabs[:1], hu.tabs[2:]...)
	if err := w.hcMountInNewTabNamed(tb, hu, "t4", false, ""); err != nil {
		t.Fatal(err)
	}
	if got := tabNums(hu); !reflect.DeepEqual(got, []int{1, 3, 4}) {
		t.Fatalf("numbers after closing 2 = %v, want [1 3 4]", got)
	}
	if hu.nextNum != 5 {
		t.Fatalf("next number = %d, want 5", hu.nextNum)
	}
}

// Moving a tab moves what is on screen with it: the tab stays current,
// only its place in the strip changes.
func TestHCTabMoveReordersTheStrip(t *testing.T) {
	w, hu, tb, _ := newHCCore(t,
		liveTerm("t1", `C://a`, 1), liveTerm("t2", `C://b`, 2),
		liveTerm("t3", `C://c`, 3))
	w.hcFillInitial(tb, hu)
	w.hcUseTab(hu, 1)

	w.hcMoveTab(hu, 1, 0)
	if got := tabNums(hu); !reflect.DeepEqual(got, []int{2, 1, 3}) {
		t.Fatalf("order after the move = %v, want [2 1 3]", got)
	}
	if hu.cur != 0 {
		t.Fatalf("current tab = %d, want 0: the moved tab stays on screen", hu.cur)
	}
	if got := shownTerminals(hu, tb); len(got) != 1 || got[0] != "t2" {
		t.Fatalf("screen shows %v, want [t2]", got)
	}
}

// A tab is called by its name; an empty name puts it back on the
// program running in it, which is herdr's own default. The prompt,
// the strip and the tree all agree on what that name is.
func TestHCTabRenameFallsBackToItsProgram(t *testing.T) {
	w, hu, tb, _ := newHCCore(t, liveTerm("t1", `C://a`, 1))
	w.hcFillInitial(tb, hu)
	hu.ensureTabs()

	w.hcRenameTab(hu, 0)
	if w.askText == nil {
		t.Fatal("rename opened no prompt")
	}
	w.askText.onYes("build")
	if got := hu.tabName(0); got != "build" {
		t.Fatalf("named tab reads %q, want build", got)
	}

	w.hcRenameTab(hu, 0)
	if got := w.askText.placeholder; got != hu.tabLabel(hu.tabs[0]) {
		t.Fatalf("the prompt calls the tab %q, the strip calls it %q", got, hu.tabLabel(hu.tabs[0]))
	}
	w.askText.onYes("")
	if got, want := hu.tabName(0), hu.tabLabel(hu.tabs[0]); got != want {
		t.Fatalf("unnamed tab reads %q, want %q", got, want)
	}
	if hu.tabName(0) == "1" {
		t.Fatal("an unnamed tab went back to its number instead of its program")
	}
}

// A restored client comes back as the tabs it closed with: the grouping
// follows the core terminals by address, the names and numbers with it,
// and the tab that was on screen is the one shown.
func TestHCFillSavedRestoresTheTabs(t *testing.T) {
	w, hu, tb, _ := newHCCore(t,
		liveTerm("t1", `C://a`, 1), liveTerm("t2", `C://b`, 2),
		liveTerm("t3", `C://c`, 3))
	hu.saved = &HCTabState{
		Groups: []HCTabGroup{
			{Name: "build", Num: 3, Addrs: []string{"t1", "t2"}},
			{Num: 7, Addrs: []string{"t3"}},
		},
		Cur:  1,
		Next: 8,
	}
	w.hcFillInitial(tb, hu)

	if len(hu.tabs) != 2 {
		t.Fatalf("restored %d tabs, want 2", len(hu.tabs))
	}
	if got := hu.tabs[0].name; got != "build" {
		t.Fatalf("first tab name = %q, want build", got)
	}
	if got := tabNums(hu); !reflect.DeepEqual(got, []int{3, 7}) {
		t.Fatalf("restored numbers = %v, want [3 7]", got)
	}
	if n := len(tabPanes(hu.tabs[0])); n != 2 {
		t.Fatalf("first tab holds %d panes, want 2", n)
	}
	if hu.cur != 1 {
		t.Fatalf("current tab = %d, want 1", hu.cur)
	}
	if got := shownTerminals(hu, tb); len(got) != 1 || got[0] != "t3" {
		t.Fatalf("screen shows %v, want [t3]", got)
	}
	if hu.nextNum != 8 {
		t.Fatalf("next number = %d, want 8", hu.nextNum)
	}
}

// A saved tab whose terminals are gone is dropped instead of coming back
// empty, and its number stays spent.
func TestHCFillSavedDropsTabsWithNoTerminals(t *testing.T) {
	w, hu, tb, _ := newHCCore(t, liveTerm("t1", `C://a`, 1))
	hu.saved = &HCTabState{
		Groups: []HCTabGroup{
			{Name: "gone", Num: 1, Addrs: []string{"t9"}},
			{Num: 2, Addrs: []string{"t1"}},
		},
		Cur:  0,
		Next: 4,
	}
	w.hcFillInitial(tb, hu)

	if len(hu.tabs) != 1 || hu.tabs[0].num != 2 {
		t.Fatalf("tabs = %v, want the one with num 2", tabNums(hu))
	}
	if hu.nextNum != 4 {
		t.Fatalf("next number = %d, want 4", hu.nextNum)
	}
}
