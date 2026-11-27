package workspace

import "testing"

func TestCloseOtherTabsKeepsOne(t *testing.T) {
	testStore(t)
	w := newWS(t)
	for i := 0; i < 4; i++ {
		if err := w.AddTab("d:\two"); err != nil {
			t.Fatal(err)
		}
	}
	if len(w.Tabs) != 5 {
		t.Fatalf("tabs = %d", len(w.Tabs))
	}
	keep := w.Tabs[2]
	w.CloseOtherTabs(2)
	if len(w.Tabs) != 1 {
		t.Fatalf("after close others: %d tabs", len(w.Tabs))
	}
	if w.Tabs[0] != keep {
		t.Fatalf("kept the wrong tab")
	}
	if w.Active != 0 {
		t.Fatalf("active = %d", w.Active)
	}
}
