package workspace

import "testing"

func TestFuzzy(t *testing.T) {
	if fuzzyScore("spr", "Split pane right") < 0 {
		t.Fatal("no match")
	}
	if fuzzyScore("xyz", "Split pane right") >= 0 {
		t.Fatal("bogus match")
	}
	// word-start beats scattered
	if fuzzyScore("sp", "Split Pane") <= fuzzyScore("sp", "swap") {
		t.Fatal("ranking off")
	}
}
