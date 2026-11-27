package workspace

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/hc"
	"gotta/internal/i18n"
)

// newSourceFixture is one machine in a fresh window: a herdr source with
// a fixed terminal set and one space, and pane factories that spawn
// nothing. The panes are the point — what happens to a pane when its
// program ends is what these tests are about.
func newSourceFixture(t *testing.T) (*Workspace, *herdrSource) {
	t.Helper()
	testStore(t)
	w := newWS(t)
	src := newHerdrSource(hc.Options{Machine: "box-01"}, nil, &fakeHC{terms: hcTerms()})
	src.layout = hc.Layout{Spaces: []hc.Space{{
		ID:     "sp1",
		Name:   "checkout",
		Folder: `C:\src\checkout`,
		Tabs: []hc.LayoutTab{
			{ID: "tb1", Name: "fix login", Root: box("t1")},
			{ID: "tb2", Name: "review", Root: &hc.PaneBox{Type: "row", Children: []hc.PaneBox{
				*box("t3"),
				*box("t9"),
			}}},
		},
	}}}
	w.srcs.add(src)

	oldBridge, oldRead := hcBridgePane, hcReadPane
	t.Cleanup(func() { hcBridgePane, hcReadPane = oldBridge, oldRead })
	hcBridgePane = func(w *Workspace, opts hc.Options, addr string, cols, rows int) (PaneContent, error) {
		return fakeSourcePane(w, addr), nil
	}
	hcReadPane = func(w *Workspace, opts hc.Options, addr string) (PaneContent, error) {
		return fakeSourcePane(w, "read "+addr), nil
	}
	return w, src
}

// fakeSourcePane is a pane that streams a terminal without a process.
func fakeSourcePane(w *Workspace, hcAddr string) PaneContent {
	p := &fakePane{title: hcAddr, hc: hcAddr}
	p.blank = func(m *ui.Menu) { w.blankPaneMenu(m) }
	return p
}

// box is a layout block holding one terminal.
func box(addr string) *hc.PaneBox {
	return &hc.PaneBox{Type: "block", Content: &hc.BoxContent{Terminal: addr}}
}

// A pane opened from a machine says so: the leaf carries the source key,
// so the outline can name the machine and the pane knows where it lives
// after a drag.
func TestSourcePaneCarriesItsMachine(t *testing.T) {
	w, src := newSourceFixture(t)
	tb := w.openSourceEntry(src, Ref{Group: "sp1", Entry: "tb1"}, "")
	if tb == nil {
		t.Fatal("the space did not open")
	}
	n := tb.Root
	if n == nil || n.Leaf == nil {
		t.Fatalf("the tab has no pane: %+v", tb.Root)
	}
	if n.Source != "box-01" {
		t.Fatalf("the pane's source = %q, want box-01", n.Source)
	}
	if got := w.sourceName(n.Source); got != "box-01" {
		t.Fatalf("the outline would call it %q, want box-01", got)
	}
}

// A split is the machine's too: the whole tree remembers where its panes
// come from, so no leaf is left saying "local" with a remote stream.
func TestSourceSplitKeepsItsMachine(t *testing.T) {
	w, src := newSourceFixture(t)
	tb := w.openSourceEntry(src, Ref{Group: "sp1", Entry: "tb2"}, "")
	if tb == nil {
		t.Fatal("the split space did not open")
	}
	if tb.Root.Ch[0] == nil || tb.Root.Ch[1] == nil {
		t.Fatalf("the layout was flattened: %+v", tb.Root)
	}
	if tb.Root.Source != "box-01" {
		t.Fatalf("the split says %q, want box-01", tb.Root.Source)
	}
	for _, n := range tb.Leaves() {
		if n.Source != "box-01" {
			t.Fatalf("leaf %q says %q, want box-01", hcPaneAddr(n.Leaf), n.Source)
		}
	}
}

// The outline names the machine on the pane's own row: a tab can hold
// panes of more than one machine, and the row is where that shows.
func TestOpenSourceTabJoinsItsSpace(t *testing.T) {
	w, src := newSourceFixture(t)
	tb := w.openSourceEntry(src, Ref{Group: "sp1", Entry: "tb1"}, "")
	if tb == nil {
		t.Fatal("the space did not open")
	}
	if got := w.tabSpace(tb); got != spaceKey(src.Key(), "sp1") {
		t.Fatalf("the tab landed in %q, want its space", got)
	}
	if w.curSpaceKey() != spaceKey(src.Key(), "sp1") {
		t.Fatalf("the strip stayed on %q, want the space it opened into", w.curSpaceKey())
	}
}

// A finished program keeps its screen: the pane runs the read instead of
// vanishing, so the output of a command that ran and exited is still
// there to read.
func TestFinishedSourcePaneKeepsItsScreen(t *testing.T) {
	w, src := newSourceFixture(t)
	tb := w.openSourceEntry(src, Ref{Group: "sp1", Entry: "tb1"}, "")
	n := tb.Root
	// t9 is the fixture's finished terminal.
	dead := fakeSourcePane(w, "t9")
	n.Leaf = dead

	w.sourcePaneLost(tb, dead)

	if len(tb.Leaves()) != 1 {
		t.Fatalf("the pane was taken away: %d panes", len(tb.Leaves()))
	}
	if tb.Leaves()[0].Leaf == dead {
		t.Fatal("the pane was not swapped for a read of its last screen")
	}
	if got := hcPaneAddr(tb.Leaves()[0].Leaf); got != "read t9" {
		t.Fatalf("the pane streams %q, want the read of t9", got)
	}
}

// A stream that died while the program still runs is remade once: an
// attach that dropped is not a program that ended.
func TestLostSourceStreamIsRemade(t *testing.T) {
	w, src := newSourceFixture(t)
	old := hcHealDelay
	hcHealDelay = 0
	t.Cleanup(func() { hcHealDelay = old })

	tb := w.openSourceEntry(src, Ref{Group: "sp1", Entry: "tb1"}, "")
	n := tb.Root
	dead := fakeSourcePane(w, "t1")
	n.Leaf = dead

	w.sourcePaneLost(tb, dead)
	if !n.healed {
		t.Fatal("the pane did not record its one reattach")
	}
	// The reattach runs after the delay, off the UI thread.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && n.Leaf == dead {
		w.drainWork()
		time.Sleep(5 * time.Millisecond)
	}
	if n.Leaf == dead {
		t.Fatalf("the pane was not remade: %+v", n.Leaf)
	}
	if got := hcPaneAddr(n.Leaf); got != "t1" {
		t.Fatalf("the remade pane streams %q, want t1", got)
	}
	// A tab always keeps its pane: a lost stream is not a closed pane.
	if len(tb.Leaves()) != 1 {
		t.Fatalf("the pane was dropped: %d panes", len(tb.Leaves()))
	}
}

// Closing a pane of a machine ends the program behind it: in a terminal,
// closing a pane means ending what runs in it, not just looking away.
// Closing a pane of a machine takes the view away and leaves the
// program running: that is what the core is for. The pane is the window's,
// the terminal is the machine's.
func TestClosingASourcePaneTakesItsTab(t *testing.T) {
	w, _ := newSourceFixture(t)
	src := &stubSource{key: "box-01", name: "box-01"}
	w.srcs.add(src)

	n := &PaneNode{Leaf: fakeSourcePane(w, "t1"), Source: "box-01"}
	tb := &Tab{Root: n, Focused: n, bounds: map[*PaneNode]ui.Rect{}}
	w.Tabs = append(w.Tabs, tb)
	w.Active = len(w.Tabs) - 1

	w.requestClosePane(tb, n)
	w.drainWork()

	// The pane was the tab's only one, so the tab goes with it: a
	// terminal tab with no terminal has nothing left to show.
	if containsTab(w.Tabs, tb) {
		t.Fatalf("the pane is still there: %d panes", len(tb.Leaves()))
	}
}

// Ending a terminal is its own command: it asks first, then closes the
// pane for real. This is the one that loses work, so it is never what
// a plain close does — the close itself is the close an X does.
func TestEndingASourcePaneAsksThenCloses(t *testing.T) {
	w, _ := newSourceFixture(t)
	src := &stubSource{key: "box-01", name: "box-01"}
	w.srcs.add(src)

	n := &PaneNode{Leaf: fakeSourcePane(w, "t1"), Source: "box-01"}
	tb := &Tab{Root: n, Focused: n, bounds: map[*PaneNode]ui.Rect{}}
	w.Tabs = append(w.Tabs, tb)
	w.Active = len(w.Tabs) - 1

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1200, 760)
	tt.Frame()
	w.endSourcePane(tb, n)
	tt.Frame()
	if _, ok := tt.Find(i18n.T("gotta.outline.end_terminal")); !ok {
		t.Fatalf("no dialog: %v", tt.Texts())
	}
	tt.Click(i18n.T("gotta.outline.end_terminal_yes"))
	tt.Frame()
	w.drainWork()

	if containsTab(w.Tabs, tb) {
		t.Fatalf("the pane stayed after its terminal ended: %d panes", len(tb.Leaves()))
	}
}

// The pane's source decides what its row says: a local pane has no
// machine, and its row stays unlabelled.
func TestLocalPaneHasNoMachine(t *testing.T) {
	w, _ := newSourceFixture(t)
	if got := w.sourceName(""); got != "" {
		t.Fatalf("a local pane is called %q, want nothing", got)
	}
	if got := w.sourceName(KeyLocal); got != "" {
		t.Fatalf("the local key is called %q, want nothing", got)
	}
	if got := w.sourceName("box-01"); got != "box-01" {
		t.Fatalf("box-01 is called %q", got)
	}
	if i18n.T("gotta.outline.from_machine", "box-01") == "" {
		t.Fatal("the row has no tooltip to show")
	}
}

// Splitting a pane of a machine starts another terminal on that machine.
// A local shell in a remote layout would be the one pane that is not
// where it says it is.
func TestSplittingASourcePaneStartsOnTheMachine(t *testing.T) {
	w, _ := newSourceFixture(t)
	src := &stubSource{key: "box-01", name: "box-01", spec: &PaneSpec{Source: "box-01", Term: "t7"}}
	w.srcs.add(src)

	n := &PaneNode{Leaf: fakeSourcePane(w, "t1"), Source: "box-01"}
	tb := &Tab{Root: n, Focused: n, bounds: map[*PaneNode]ui.Rect{}}
	w.Tabs = append(w.Tabs, tb)
	w.Active = len(w.Tabs) - 1

	if err := tb.Split(w, DirH, true); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && len(tb.Leaves()) < 2 {
		w.drainWork()
		time.Sleep(5 * time.Millisecond)
	}
	if len(tb.Leaves()) != 2 {
		t.Fatalf("the split made %d panes, want 2", len(tb.Leaves()))
	}
	if src.starts != 1 {
		t.Fatalf("the machine was asked for %d terminals, want 1", src.starts)
	}
	got := map[string]bool{}
	for _, leaf := range tb.Leaves() {
		got[hcPaneAddr(leaf.Leaf)] = true
		if leaf.Source != "box-01" {
			t.Fatalf("a split leaf says %q, want box-01", leaf.Source)
		}
	}
	if !got["t7"] || !got["t1"] {
		t.Fatalf("panes = %v, want the old terminal and the new one", got)
	}
	if tb.Focused == nil || hcPaneAddr(tb.Focused.Leaf) != "t7" {
		t.Fatalf("the new pane is not focused: %+v", tb.Focused)
	}
}

// A split that arrives after its tab is gone is ended, not left running
// with nothing watching it.
func TestSplitIntoAClosedTabEndsTheTerminal(t *testing.T) {
	w, _ := newSourceFixture(t)
	src := &stubSource{key: "box-01", name: "box-01", spec: &PaneSpec{Source: "box-01", Term: "t7"}}
	w.srcs.add(src)

	n := &PaneNode{Leaf: fakeSourcePane(w, "t1"), Source: "box-01"}
	tb := &Tab{Root: n, Focused: n, bounds: map[*PaneNode]ui.Rect{}}
	w.Tabs = append(w.Tabs, tb)
	if err := tb.Split(w, DirH, true); err != nil {
		t.Fatal(err)
	}
	// The tab closes while the core is starting the terminal.
	w.Tabs = nil
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && src.action == nil {
		w.drainWork()
		time.Sleep(5 * time.Millisecond)
	}
	if src.action == nil || src.action.Kind != ActionKill {
		t.Fatalf("the orphan terminal was not ended: %+v", src.action)
	}
	if src.ref.Term != "t7" {
		t.Fatalf("ended %q, want t7", src.ref.Term)
	}
}

// A tab of a machine's panes is saved with where each pane came from: a
// restart must bring the tab back as streams, not as local shells.
func TestSourcePaneIsSavedWithItsMachine(t *testing.T) {
	w, src := newSourceFixture(t)
	tb := w.openSourceEntry(src, Ref{Group: "sp1", Entry: "tb1"}, "fix login")
	if tb == nil {
		t.Fatal("the space did not open")
	}
	st := packTab(w, tb)
	if st.Root == nil {
		t.Fatal("the tab was saved without a tree")
	}
	if st.Root.Source != "box-01" || st.Root.Term != "t1" {
		t.Fatalf("saved pane = %+v, want box-01/t1", st.Root)
	}
	if st.Root.Shell != "" || st.Root.SSHHost != "" {
		t.Fatalf("a stream was saved as a shell: %+v", st.Root)
	}
	// The machine itself is saved beside it, with the way in.
	var found *SourceState
	for _, ss := range w.sourceStates() {
		if ss.Key == "box-01" {
			s := ss
			found = &s
		}
	}
	if found == nil || found.Machine != "box-01" {
		t.Fatalf("the machines are not saved: %+v", w.sourceStates())
	}
}

// A tab whose machine has not answered yet waits for it. Rebuilding it
// early would put a local shell where a remote stream was.
func TestSourceTabWaitsForItsMachine(t *testing.T) {
	testStore(t)
	w := newWS(t)
	oldPane, oldDial := hcBridgePane, hcDial
	t.Cleanup(func() { hcBridgePane, hcDial = oldPane, oldDial })
	hcBridgePane = func(w *Workspace, opts hc.Options, addr string, cols, rows int) (PaneContent, error) {
		return fakeSourcePane(w, addr), nil
	}
	// No machine answers in this test: the tab has to wait for one.
	hcDial = func(ctx context.Context, opts hc.Options) (*hc.Conn, hcSource, error) {
		return nil, nil, errors.New("no machine here")
	}

	w.Apply(&WinState{
		Sources: []SourceState{{Key: "box-01", Machine: "box-01"}},
		Tabs: []TabState{{Rename: "fix login", Root: &NodeState{Source: "box-01", Term: "t1"}}},
	})
	if len(w.held) != 1 {
		t.Fatalf("held = %d, want the tab to wait for its machine", len(w.held))
	}
	for _, tab := range w.Tabs {
		if tab.Rename == "fix login" {
			t.Fatal("the tab was rebuilt before its machine answered")
		}
	}

	// The machine answers: the tab arrives, and the startup tab goes.
	src := newHerdrSource(hc.Options{Machine: "box-01"}, nil, &fakeHC{terms: hcTerms()})
	w.srcs.add(src)
	w.openHeld()
	if len(w.held) != 0 {
		t.Fatalf("the tab is still held: %+v", w.held)
	}
	var got *Tab
	for _, tab := range w.Tabs {
		if tab.Rename == "fix login" {
			got = tab
		}
	}
	if got == nil {
		t.Fatalf("the tab did not come back: %d tabs", len(w.Tabs))
	}
	if got.Root == nil || got.Root.Source != "box-01" || hcPaneAddr(got.Root.Leaf) != "t1" {
		t.Fatalf("the pane came back as %+v", got.Root)
	}
	if len(w.Tabs) != 1 {
		t.Fatalf("the startup tab was left behind: %d tabs", len(w.Tabs))
	}
}

// A machine's pane does not land in an ordinary tab, and the refusal
// leaves it whole: the node stays in the tab it came from with its
// source and its stream. An ordinary tab writes no arrangement, so a
// pane put there would leave the document that keeps it and join
// nothing the next launch reads back.
func TestDraggedSourcePaneKeepsItsMachine(t *testing.T) {
	w, src := newSourceFixture(t)
	from := w.openSourceEntry(src, Ref{Group: "sp1", Entry: "tb1"}, "fix login")
	if from == nil {
		t.Fatal("the space did not open")
	}
	to := &Tab{Root: &PaneNode{Leaf: fakeSourcePane(w, "local")}, bounds: map[*PaneNode]ui.Rect{}}
	to.Focused = to.Root
	w.Tabs = append(w.Tabs, to)

	w.movePaneToTab(from.Root, to)

	if n := len(to.Leaves()); n != 1 {
		t.Fatalf("the ordinary tab holds %d panes, want its own alone", n)
	}
	leaves := from.Leaves()
	if len(leaves) != 1 || leaves[0].Source != "box-01" {
		t.Fatalf("the machine's tab holds %+v, want its pane still there", leaves)
	}
	if got := hcPaneAddr(leaves[0].Leaf); got != "t1" {
		t.Fatalf("the pane streams %q, want t1", got)
	}
}

// A name is a name, not an address. A space nobody named is called after
// the last part of its folder, and a shell titled with its program's own
// path is named after the folder it sits in — the tail, both times.
func TestNamesShowThePathTail(t *testing.T) {
	if got := spaceFallbackName(`C:\Users\dev\projects\gotta\internal`, 1); got != "internal" {
		t.Fatalf("space name = %q, want the folder's tail", got)
	}
	if got := spaceFallbackName("/srv/api/", 1); got != "api" {
		t.Fatalf("space name = %q, want the folder's tail", got)
	}
	// A space whose document says nothing about where it is still has a
	// name of its own: two of them must not read alike.
	if got := spaceFallbackName("", 2); got != i18n.T("gotta.outline.space_n", 2) {
		t.Fatalf("space name = %q, want its place in the list", got)
	}
	term := hc.Terminal{
		Title:      `C:\Program Files\Apps\shell_7.6.0.0_x64\pwsh.exe`,
		Cwd:        `C:\src\checkout\internal`,
		Foreground: &hc.Foreground{Name: "pwsh.exe"},
	}
	if got := hcRowName(term); got != "internal" {
		t.Fatalf("row name = %q, want the folder's tail", got)
	}
	// A title that is a path but not the program's own is a place: its
	// tail names the row, the whole path stays in the tooltip.
	if got := hcRowName(hc.Terminal{Title: `/srv/api/handlers/http.go`}); got != "http.go" {
		t.Fatalf("row name = %q, want the file's name", got)
	}
}

// Closing the last tab of a machine hangs up nothing: the machine is
// still there, the terminals still run, and the outline can still list
// them. Only the window's own connection goes, and only when it closes.
func TestClosingATabKeepsTheMachine(t *testing.T) {
	w, _ := newSourceFixture(t)
	src := &stubSource{
		key:  "box-01",
		name: "box-01",
		groups: []Group{{ID: "sp1", Name: "checkout", Entries: []Entry{
			{ID: "tb1", Name: "fix login", Kind: EntryTab},
		}}},
		spec: &PaneSpec{Source: "box-01", Term: "t1"},
	}
	w.srcs.add(src)

	tb := w.openSourceEntry(src, Ref{Group: "sp1", Entry: "tb1"}, "fix login")
	if tb == nil {
		t.Fatal("the space did not open")
	}
	w.CloseTab(indexOfTab(w.Tabs, tb))

	if w.srcs.get("box-01") == nil {
		t.Fatal("closing the tab hung up the machine")
	}
	if src.closes != 0 {
		t.Fatalf("the source was closed %d times", src.closes)
	}
	// What the window still knows: the spaces it can open again.
	if groups := src.Groups(); len(groups) == 0 {
		t.Fatal("the machine lost its spaces")
	}
	// The window closing is when the bridge goes.
	w.CloseSources()
	if src.closes == 0 {
		t.Fatal("closing the window left the bridge running")
	}
}
