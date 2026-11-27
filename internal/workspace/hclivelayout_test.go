package workspace

import (
	"testing"

	"gotta/internal/hc"
)

// The client shows the machine the way herdr keeps it: the tabs of the
// core's document, each with the panes of that tab. A client that made
// a tab for every terminal showed herdr's one space of four panes as
// four spaces.
func TestHCLiveClientFollowsHerdrsArrangement(t *testing.T) {
	liveHCBin(t)
	oldPane := hcBridgePane
	t.Cleanup(func() { hcBridgePane = oldPane })
	hcBridgePane = func(w *Workspace, opts hc.Options, addr string, cols, rows int) (PaneContent, error) {
		return &fakePane{title: addr, hc: addr}, nil
	}
	testStore(t)
	w := newWS(t)
	if err := w.OpenHC(hc.Options{}); err != nil {
		t.Fatalf("open: %v", err)
	}
	src, ok := w.srcs.get(sourceKey(hc.Options{})).(*herdrSource)
	if !ok {
		t.Fatal("no source for this machine")
	}
	// Every herdr tab is a window tab of its space, holding the panes
	// herdr put there, in the order the document keeps them.
	seen := 0
	for _, sp := range src.layoutOf().Spaces {
		if sp.Recent {
			continue
		}
		key := spaceKey(src.Key(), sp.ID)
		for _, tb := range sp.Tabs {
			if tb.Settled || tb.Root == nil {
				continue
			}
			seen++
			var wt *Tab
			for _, t := range w.Tabs {
				if w.tabSpace(t) == key {
					wt = t
					break
				}
			}
			if wt == nil {
				t.Fatalf("herdr tab %q of space %q has no window tab", tb.Name, sp.ID)
			}
			want := boxLeafAddrs(tb.Root)
			got := wt.Leaves()
			if len(got) != len(want) {
				t.Fatalf("tab %q holds %d panes, want the %d herdr put there", tb.Name, len(got), len(want))
			}
			for j, n := range got {
				if hcPaneAddr(n.Leaf) != want[j] {
					t.Fatalf("tab %q pane %d streams %q, want %q", tb.Name, j, hcPaneAddr(n.Leaf), want[j])
				}
			}
		}
	}
	if seen == 0 {
		t.Skip("this core keeps no arrangement")
	}
}

// boxLeafAddrs are the terminals a layout tree holds, in the order they
// sit: the panes of one herdr tab.
func boxLeafAddrs(b *hc.PaneBox) []string {
	if b == nil {
		return nil
	}
	if b.Type == "block" || len(b.Children) == 0 {
		if b.Content == nil {
			return nil
		}
		return []string{b.Content.Terminal}
	}
	var out []string
	for i := range b.Children {
		out = append(out, boxLeafAddrs(&b.Children[i])...)
	}
	return out
}
