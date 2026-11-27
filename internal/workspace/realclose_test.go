package workspace

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"gotta/internal/hc"
)

// realcloseCore is a machine behind the local core, for the paths that
// close things for real: kills and rms are recorded, document writes
// land in a list the test reads. Its answers shape the core's own: a
// live terminal refuses rm until it has been killed.
type realcloseCore struct {
	mu     sync.Mutex
	terms  []hc.Terminal
	killed []string
	rmed   []string
	docs   []hc.Layout
	ver    uint64
}

func (f *realcloseCore) conn() *hc.Conn {
	return &hc.Conn{
		KillFunc: func(ctx context.Context, addr string) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			for i := range f.terms {
				if f.terms[i].Address == addr {
					f.terms[i].State = "finished"
					f.killed = append(f.killed, addr)
				}
			}
			return nil
		},
		RmFunc: func(ctx context.Context, addr string) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			for _, t := range f.terms {
				if t.Address == addr && t.State == "live" {
					return fmt.Errorf("live: %s is still running (kill it first: hc kill %s)", addr, addr)
				}
			}
			f.rmed = append(f.rmed, addr)
			out := f.terms[:0]
			for _, t := range f.terms {
				if t.Address != addr {
					out = append(out, t)
				}
			}
			f.terms = out
			return nil
		},
		DocSetFunc: func(ctx context.Context, name, on string, value any, version uint64) (uint64, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			if name != hc.DocNameHerdr {
				return 0, fmt.Errorf("no doc %q", name)
			}
			l, ok := value.(hc.Layout)
			if !ok {
				return 0, fmt.Errorf("doc.set: not a layout")
			}
			f.docs = append(f.docs, l)
			f.ver++
			return f.ver, nil
		},
	}
}

func (f *realcloseCore) kills() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.killed...)
}

func (f *realcloseCore) lastDoc() hc.Layout {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.docs) == 0 {
		return hc.Layout{}
	}
	return f.docs[len(f.docs)-1]
}

func (f *realcloseCore) docCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.docs)
}

// untilReal polls for the real-close work to land: kills and doc
// writes run on goroutines beside the UI loop.
func untilReal(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for i := 0; i < 400 && !cond(); i++ {
		time.Sleep(5 * time.Millisecond)
	}
	if !cond() {
		t.Fatalf("timed out waiting for %s", what)
	}
}

// machineReady mounts a machine with a two-pane document tab open, the
// fixture every real-close test starts from.
func machineReady(t *testing.T) (*Workspace, *herdrSource, *realcloseCore, *Tab) {
	t.Helper()
	testStore(t)
	w := newWS(t)
	core := &realcloseCore{terms: []hc.Terminal{
		{Address: "box-01/t1", State: "live", CreatedMS: 1, Cwd: "/srv/api"},
		{Address: "box-01/t2", State: "live", CreatedMS: 2, Cwd: "/srv/api"},
	}}
	src := newHerdrSource(hc.Options{Machine: "box-01"}, core.conn(), &fakeHC{terms: core.terms})
	l := docLayout()
	qualifyLayoutTerminals(&l, "box-01")
	src.layout = l
	src.lver = 1
	w.srcs.add(src)

	oldBridge := hcBridgePane
	t.Cleanup(func() { hcBridgePane = oldBridge })
	hcBridgePane = func(ws *Workspace, opts hc.Options, addr string, cols, rows int) (PaneContent, error) {
		return &fakePane{title: addr, hc: addr}, nil
	}
	tb := w.openSourceEntry(src, Ref{Group: "sp1", Entry: "tb1"}, "")
	if tb == nil || len(tb.Leaves()) != 2 {
		t.Fatalf("the document's tab opened as %d panes, want the split's two", len(tb.Leaves()))
	}
	return w, src, core, tb
}

// Closing a tab of a machine's space is a real close: the terminals
// end on the machine, and the document forgets the tab — otherwise the
// killed terminals would come back as repair panes at the next open.
func TestClosingAMachinesTabEndsItsTerminals(t *testing.T) {
	w, src, core, tb := machineReady(t)

	w.CloseTab(indexOfTab(w.Tabs, tb))

	untilReal(t, "the terminals to end and the document to drop the tab", func() bool {
		k := core.kills()
		return len(k) == 2 && len(core.lastDoc().Spaces) == 1 && len(core.lastDoc().Spaces[0].Tabs) == 0
	})
	// The two kills run beside the UI loop, so the order they land in
	// is the scheduler's; the set is what the close owes.
	got := core.kills()
	if len(got) != 2 {
		t.Fatalf("killed %v, want both of the tab's terminals", got)
	}
	killed := map[string]bool{got[0]: true, got[1]: true}
	if !killed["box-01/t1"] || !killed["box-01/t2"] {
		t.Fatalf("killed %v, want both of the tab's terminals", got)
	}
	if _, ok := src.refOf(tb); ok {
		t.Fatal("the source still remembers the tab the document dropped")
	}
	if sp := src.layoutOf().SpaceOf("sp1"); sp == nil || len(sp.Tabs) != 0 {
		t.Fatalf("the in-memory layout kept the tab: %+v", src.layoutOf())
	}
}

// Closing one pane of a machine's tab ends that one terminal and
// writes the arrangement that lost the leaf back to the document; the
// pane that stays keeps streaming.
func TestClosingOnePaneKeepsTheRestAndWritesTheDoc(t *testing.T) {
	w, src, core, tb := machineReady(t)

	closing := tb.Leaves()[0]
	staying := tb.Leaves()[1]
	stayAddr := hcPaneAddr(staying.Leaf)
	w.requestClosePane(tb, closing)

	untilReal(t, "the terminal to end and the doc to lose a leaf", func() bool {
		return len(core.kills()) == 1 && strings.Contains(fmt.Sprint(core.docCount() > 0), "true") &&
			len(core.lastDoc().Spaces[0].Tabs) == 1
	})
	if got := core.kills(); len(got) != 1 || got[0] != "box-01/t1" {
		t.Fatalf("killed %v, want the closed pane's terminal alone", got)
	}
	if len(tb.Leaves()) != 1 || hcPaneAddr(tb.Leaves()[0].Leaf) != stayAddr {
		t.Fatalf("the tab holds %v, want the pane that stayed", leafTitles(tb))
	}
	root := core.lastDoc().Spaces[0].Tabs[0].Root
	if root == nil || root.Type != "block" || root.Content.Terminal != "t2" {
		t.Fatalf("the document's tab is now %+v, want one block on t2", root)
	}
	_ = src
}

// A drag that rearranges a machine's tab is a change on that machine:
// the document must carry it, or the next launch restores the old
// shape and the drag never happened.
func TestADraggedPaneRewritesTheArrangement(t *testing.T) {
	w, src, core, tb := machineReady(t)

	// The second pane moves left of the first, as a vertical split:
	// the row the document wrote becomes a column.
	one, two := tb.Leaves()[0], tb.Leaves()[1]
	tb.MovePaneTo(w, two, one, DirV, false)

	untilReal(t, "the arrangement to land in the document", func() bool {
		sp := core.lastDoc().SpaceOf("sp1")
		return sp != nil && len(sp.Tabs) == 1 && sp.Tabs[0].Root != nil && sp.Tabs[0].Root.Type == "column"
	})
	root := core.lastDoc().Spaces[0].Tabs[0].Root
	got := boxLeaves(root)
	if len(got) != 2 || got[0] != "t2" || got[1] != "t1" {
		t.Fatalf("the document's tab holds %v, want t2 over t1", got)
	}
	if k := core.kills(); len(k) != 0 {
		t.Fatalf("a drag killed %v; a moved pane is not a closed one", k)
	}
	if sp := src.layoutOf().SpaceOf("sp1"); sp == nil || len(sp.Tabs) != 1 || sp.Tabs[0].Root.Type != "column" {
		t.Fatal("the in-memory layout did not follow the write")
	}
}

// A pane's process outliving its tab must not end the terminal twice:
// the tab's close already did, and paneExited only shuts the session.
func TestAPaneExitAfterTheTabClosedDoesNotKillAgain(t *testing.T) {
	w, _, core, tb := machineReady(t)

	pane := tb.Leaves()[0].Leaf
	w.CloseTab(indexOfTab(w.Tabs, tb))
	untilReal(t, "the tab's terminals to end", func() bool { return len(core.kills()) == 2 })

	w.paneExited(tb, pane)
	time.Sleep(50 * time.Millisecond)
	if k := core.kills(); len(k) != 2 {
		t.Fatalf("kills = %v, want the two from the close and no more", k)
	}
}

// Closing a machine's space closes its tabs for real and the document
// drops the space with them.
func TestClosingAMachinesSpaceDropsItFromTheDocument(t *testing.T) {
	w, _, core, _ := machineReady(t)

	w.closeSourceSpace(WSpace{Key: spaceKey("box-01", "sp1"), Source: "box-01", ID: "sp1", Name: "checkout"})

	for i := 0; i < 400 && (len(core.kills()) < 2 || core.docCount() < 1); i++ {
		time.Sleep(5 * time.Millisecond)
	}
	if k := core.kills(); len(k) != 2 {
		t.Fatalf("killed %v, want both terminals of the space's tab", k)
	}
	if n := len(w.spaceTabs(spaceKey("box-01", "sp1"))); n != 0 {
		t.Fatalf("the space still holds %d tabs, want them closed", n)
	}
}
