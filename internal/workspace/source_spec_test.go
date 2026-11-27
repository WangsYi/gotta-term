package workspace

import (
	"testing"

	"gotta/internal/hc"
)

// leaves lists the terminals a spec streams, in order.
func specLeaves(s *PaneSpec) []string {
	if s == nil {
		return nil
	}
	if s.Leaf() {
		return []string{s.Term}
	}
	return append(specLeaves(s.Kids[0]), specLeaves(s.Kids[1])...)
}

// Herdr's rows hold any number of panes. A one-pane row used to panic
// on the second child it does not have — opening its tab took the whole
// window down — and a four-pane row quietly showed two.
func TestSpecOfTakesEveryPaneOfARow(t *testing.T) {
	s := &herdrSource{}
	four := &hc.PaneBox{Type: "row", Children: []hc.PaneBox{
		{Type: "block", Content: &hc.BoxContent{Terminal: "t1"}},
		{Type: "block", Content: &hc.BoxContent{Terminal: "t2"}},
		{Type: "block", Content: &hc.BoxContent{Terminal: "t3"}},
		{Type: "block", Content: &hc.BoxContent{Terminal: "t4"}},
	}}
	got := specLeaves(s.specOf(four))
	if len(got) != 4 {
		t.Fatalf("panes = %v, want the four of the row", got)
	}
	for i, want := range []string{"t1", "t2", "t3", "t4"} {
		if got[i] != want {
			t.Fatalf("pane %d = %q, want %q (%v)", i, got[i], want, got)
		}
	}
}

func TestSpecOfOnePaneRowIsThatPane(t *testing.T) {
	s := &herdrSource{}
	one := &hc.PaneBox{Type: "row", Children: []hc.PaneBox{
		{Type: "block", Content: &hc.BoxContent{Terminal: "t1"}},
	}}
	spec := s.specOf(one)
	if spec == nil || !spec.Leaf() || spec.Term != "t1" {
		t.Fatalf("spec = %+v, want the one pane", spec)
	}
}

// A block that holds no terminal — a mod's pane — is skipped, not a
// hole in the tree and not a reason to drop the panes beside it.
func TestSpecOfSkipsNonTerminals(t *testing.T) {
	s := &herdrSource{}
	mixed := &hc.PaneBox{Type: "row", Children: []hc.PaneBox{
		{Type: "block", Content: &hc.BoxContent{Mod: "editor"}},
		{Type: "block", Content: &hc.BoxContent{Terminal: "t2"}},
	}}
	got := specLeaves(s.specOf(mixed))
	if len(got) != 1 || got[0] != "t2" {
		t.Fatalf("panes = %v, want just t2", got)
	}
}
