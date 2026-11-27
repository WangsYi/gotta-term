package workspace

import (
	"context"
	"testing"
	"time"

	"gotta/internal/hc"
)

// A real core keeps herdr's spaces in its `herdr-app` document, and the
// source reads them the way herdr does: spaces, their tabs, and each
// tab's pane tree. This is the end-to-end answer to "can we manage all
// of a machine's spaces" — the list comes from the core, not from us.
func TestSourceLiveReadsTheMachinesSpaces(t *testing.T) {
	liveHCBin(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	c, sub, err := hcConnect(ctx, hc.Options{})
	if err != nil {
		t.Skipf("no core to read: %v", err)
	}
	defer c.Close()

	src := newHerdrSource(hc.Options{}, c, sub)
	if err := src.Refresh(ctx); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	groups := src.Groups()
	if len(groups) == 0 {
		t.Skip("this core has no spaces yet (herdr was never opened here)")
	}
	for _, g := range groups {
		if g.ID == "" || g.Name == "" {
			t.Fatalf("a space needs an id and a name: %+v", g)
		}
		for _, e := range g.Entries {
			if e.ID == "" {
				t.Fatalf("a tab needs an id: %+v", e)
			}
			spec, err := src.Open(Ref{Group: g.ID, Entry: e.ID})
			if err != nil {
				t.Fatalf("open %s/%s: %v", g.ID, e.ID, err)
			}
			if spec == nil {
				t.Fatalf("open %s/%s returned nothing", g.ID, e.ID)
			}
			if !spec.Leaf() && (spec.Kids[0] == nil || spec.Kids[1] == nil) {
				t.Fatalf("a split must have two halves: %+v", spec)
			}
		}
	}
}
