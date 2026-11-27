package workspace

import (
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/hc"
)

// newMissingFixture is a machine whose document keeps a pane the core
// does not know: the shape herdr wrote survives, the program in it did
// not. The pane factory is a stub, so the only thing these tests watch
// is which pane the window decides to build.
func newMissingFixture(t *testing.T) (*Workspace, *herdrSource) {
	t.Helper()
	testStore(t)
	w := newWS(t)
	src := newHerdrSource(hc.Options{Machine: "box-01"}, nil, &fakeHC{terms: hcTerms()})
	src.layout = hc.Layout{Spaces: []hc.Space{{
		ID:   "sp1",
		Name: "checkout",
		Tabs: []hc.LayoutTab{
			{ID: "tb1", Name: "fix login", Root: &hc.PaneBox{Type: "row", Children: []hc.PaneBox{
				*box("t1"),
				*box("t404"),
			}}},
		},
	}}}
	w.srcs.add(src)

	oldBridge, oldRead, oldStart := hcBridgePane, hcReadPane, hcStartTerminal
	t.Cleanup(func() { hcBridgePane, hcReadPane, hcStartTerminal = oldBridge, oldRead, oldStart })
	hcBridgePane = func(w *Workspace, opts hc.Options, addr string, cols, rows int) (PaneContent, error) {
		return fakeSourcePane(w, addr), nil
	}
	hcReadPane = func(w *Workspace, opts hc.Options, addr string) (PaneContent, error) {
		return fakeSourcePane(w, "read "+addr), nil
	}
	hcStartTerminal = func(hs *herdrSource, cwd string) (*PaneSpec, error) {
		return &PaneSpec{Source: hs.Key(), Term: "t77", Cwd: cwd}, nil
	}
	return w, src
}

// awaitCondition polls until cond holds: a placeholder fills itself on its own
// goroutine, so the test waits for the work to land rather than sleeping
// a fixed time.
func awaitCondition(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for i := 0; i < 400; i++ {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// The bug this file is about: a pane naming a terminal the machine no
// longer has used to run `hc attach` anyway, so the pane showed hc's own
// error — `error: no terminal "t3"`, `hint: see hc ls --all`. It now
// becomes a card that says so, and never starts an attach at all.
func TestGoneTerminalIsACardNotAnAttachError(t *testing.T) {
	w, src := newMissingFixture(t)
	release := make(chan struct{})
	hcStartTerminal = func(hs *herdrSource, cwd string) (*PaneSpec, error) {
		<-release
		return &PaneSpec{Source: hs.Key(), Term: "t77", Cwd: cwd}, nil
	}
	defer close(release)
	var attached []string
	hcBridgePane = func(w *Workspace, opts hc.Options, addr string, cols, rows int) (PaneContent, error) {
		attached = append(attached, addr)
		return fakeSourcePane(w, addr), nil
	}

	tb := w.openSourceEntry(src, Ref{Group: "sp1", Entry: "tb1"}, "")
	if tb == nil {
		t.Fatal("the space did not open")
	}
	leaves := tb.Leaves()
	if len(leaves) != 2 {
		t.Fatalf("the split lost a pane: %d leaves", len(leaves))
	}
	gone := leaves[1].Leaf
	mp, ok := gone.(*missingPane)
	if !ok {
		t.Fatalf("the gone pane is %T, want a card", gone)
	}
	if mp.addr != "t404" {
		t.Fatalf("the card names %q, want t404", mp.addr)
	}
	// The live pane attached; the gone one did not.
	if got := hcPaneAddr(leaves[0].Leaf); got != "t1" {
		t.Fatalf("the live pane streams %q, want t1", got)
	}
	for _, addr := range attached {
		if addr == "t404" {
			t.Fatal("the window attached to a terminal the core does not have")
		}
	}
	if got := hcPaneAddr(gone); got != "t404" {
		t.Fatalf("the card's origin = %q, want t404", got)
	}
}

// A card is not a dead end: it starts a terminal where the old one sat
// and puts the stream in the same place in the same split.
func TestGoneTerminalFillsItsPlace(t *testing.T) {
	w, src := newMissingFixture(t)
	tb := w.openSourceEntry(src, Ref{Group: "sp1", Entry: "tb1"}, "")
	if tb == nil {
		t.Fatal("the space did not open")
	}
	awaitCondition(t, "the pane to be filled", func() bool {
		w.drainWork()
		n := tb.Leaves()[1]
		return hcPaneAddr(n.Leaf) == "t77"
	})
	n := tb.Leaves()[1]
	if _, gone := n.Leaf.(*missingPane); gone {
		t.Fatal("the card is still the pane")
	}
	if n.Source != "box-01" {
		t.Fatalf("the filled pane says %q, want the machine", n.Source)
	}
}

// Missing is only ever a statement about a terminal list somebody
// reported: a link that has not spoken yet must not read as "everything
// is gone", which is how tabs were once closed for terminals the core
// had simply not mentioned.
func TestMissingNeedsAReportedTerminalSet(t *testing.T) {
	src := newHerdrSource(hc.Options{Machine: "box-01"}, nil, &fakeHC{terms: hcTerms()})
	if src.Missing("t1") {
		t.Fatal("t1 is in the list: not missing")
	}
	if !src.Missing("t404") {
		t.Fatal("t404 is not in the list: missing")
	}
	empty := newHerdrSource(hc.Options{Machine: "box-01"}, nil, &fakeHC{})
	if empty.Missing("t404") {
		t.Fatal("a set nobody reported says nothing about t404")
	}
	none := newHerdrSource(hc.Options{Machine: "box-01"}, nil, nil)
	if none.Missing("t404") {
		t.Fatal("a source with no link says nothing about t404")
	}
	// A machine's terminals come through the core that reaches it:
	// the document says "t3", the core says "box-01/t3".
	viaCore := newHerdrSource(hc.Options{Machine: "box-01"}, nil, &fakeHC{terms: []hc.Terminal{
		{Address: "box-01/t3", State: "live"},
	}})
	if viaCore.Missing("t3") {
		t.Fatal("box-01/t3 is t3 on that machine")
	}
}

// A terminal the core has forgotten mid-session leaves no screen to
// read: the pane says its terminal is gone instead of keeping the attach
// error it was showing.
func TestVanishedTerminalBecomesACard(t *testing.T) {
	w, _ := newMissingFixture(t)
	// Nothing to read: the terminal is not finished, it is gone.
	hcReadPane = func(w *Workspace, opts hc.Options, addr string) (PaneContent, error) {
		return nil, errors.New(`no terminal "t404"`)
	}
	pane := fakeSourcePane(w, "t404")
	n := &PaneNode{Leaf: pane, Source: "box-01"}
	tb := &Tab{Root: n, Focused: n, bounds: map[*PaneNode]ui.Rect{}}
	w.Tabs = append(w.Tabs, tb)

	w.sourcePaneLost(tb, pane)

	mp, ok := n.Leaf.(*missingPane)
	if !ok {
		t.Fatalf("the pane is %T, want a card", n.Leaf)
	}
	if mp.auto {
		t.Fatal("a terminal that vanished under a live pane is the person's call, not the window's")
	}
	if _, gone := tb.Leaves()[0].Leaf.(*missingPane); !gone {
		t.Fatalf("the card left the tree: %+v", tb.Leaves()[0].Leaf)
	}
}

// With no connection the document write never lands, so the second open
// of the same space still names the gone terminal: the repair this
// session already made is what keeps it from starting a second shell.
func TestAReopenedPaneStreamsTheRepairItAlreadyMade(t *testing.T) {
	w, src := newMissingFixture(t)
	core, _ := src.sub.(*fakeHC)
	starts := 0
	hcStartTerminal = func(hs *herdrSource, cwd string) (*PaneSpec, error) {
		starts++
		core.terms = append(core.terms, hc.Terminal{Address: "t77", State: "live"})
		return &PaneSpec{Source: hs.Key(), Term: "t77"}, nil
	}
	first := w.openSourceEntry(src, Ref{Group: "sp1", Entry: "tb1"}, "")
	if first == nil {
		t.Fatal("the space did not open")
	}
	awaitCondition(t, "the first repair", func() bool {
		w.drainWork()
		return hcPaneAddr(first.Leaves()[1].Leaf) == "t77"
	})

	// The tab goes; the entry is opened again, still naming t404.
	w.CloseTab(indexOfTab(w.Tabs, first))
	w.openSourceEntry(src, Ref{Group: "sp1", Entry: "tb1"}, "")

	var second *Tab
	for _, tab := range w.Tabs {
		if w.tabSpace(tab) == spaceKey(src.Key(), "sp1") {
			second = tab
		}
	}
	if second == nil {
		t.Fatal("the space did not open again")
	}
	awaitCondition(t, "the same repair", func() bool {
		w.drainWork()
		return hcPaneAddr(second.Leaves()[1].Leaf) == "t77"
	})
	if starts != 1 {
		t.Fatalf("the machine started %d terminals for one place, want 1", starts)
	}
}

// The document is herdr's truth: a pane filled with a fresh terminal is
// only repaired when the document names the new one, or the next open
// names the gone terminal again and breeds a shell per visit.
func TestRetargetLayoutSwapsOnlyThatTerminal(t *testing.T) {
	l := hc.Layout{Spaces: []hc.Space{{
		ID: "sp1",
		Tabs: []hc.LayoutTab{
			{ID: "tb1", Root: &hc.PaneBox{Type: "row", Children: []hc.PaneBox{
				*box("t1"),
				*box("t3"),
			}}},
			{ID: "tb2", Root: box("t3")},
			{ID: "tb3", Root: box("t9")},
		},
	}}}
	cp := cloneLayout(l)
	if !retargetLayout(&cp, "t3", "t77") {
		t.Fatal("the document names t3 and did not change")
	}
	if got := boxLeaves(cp.Spaces[0].Tabs[0].Root); got[1] != "t77" || got[0] != "t1" {
		t.Fatalf("the split reads %v, want [t1 t77]", got)
	}
	if got := boxLeaves(cp.Spaces[0].Tabs[1].Root); got[0] != "t77" {
		t.Fatalf("the second tab reads %v, want t77", got)
	}
	if got := boxLeaves(cp.Spaces[0].Tabs[2].Root); got[0] != "t9" {
		t.Fatalf("an unrelated terminal moved: %v", got)
	}
	// The layout the window is still reading must not have moved with
	// the copy that was written.
	if got := boxLeaves(l.Spaces[0].Tabs[0].Root); got[1] != "t3" {
		t.Fatalf("the original layout changed too: %v", got)
	}
	if retargetLayout(&cp, "t555", "t556") {
		t.Fatal("nothing names t555, yet the write reported a change")
	}
}

// The card as a person sees it, next to the pane that survived:
// MISSING_SHOT=1 go test -run TestMissingPaneShot.
func TestMissingPaneShot(t *testing.T) {
	if os.Getenv("MISSING_SHOT") == "" {
		t.Skip("set MISSING_SHOT=1 to write test-artifacts/missing-pane.png")
	}
	w, src := newMissingFixture(t)
	hcStartTerminal = func(hs *herdrSource, cwd string) (*PaneSpec, error) {
		return nil, errors.New("core unreachable")
	}
	tb := w.openSourceEntry(src, Ref{Group: "sp1", Entry: "tb1"}, "")
	if tb == nil {
		t.Fatal("the space did not open")
	}
	awaitCondition(t, "the card to say why", func() bool {
		w.drainWork()
		mp, ok := tb.Leaves()[1].Leaf.(*missingPane)
		return ok && mp.err != ""
	})
	w.Active = indexOfTab(w.Tabs, tb)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 620)
	tt.Frame()
	out := filepath.Join("..", "..", "test-artifacts", "missing-pane.png")
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
	t.Logf("wrote %s", out)
}
