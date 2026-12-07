package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/hc"
)

// Under Plan A, starting a new terminal on a herdr source opens a window tab
// in the active Workspace-First space without writing a remote DocNameHerdr
// layout document.
func TestANewTabInAMachinesSpaceJoinsItsDocument(t *testing.T) {
	w, src, core, _ := machineReady(t)
	src.c.RunFunc = func(context.Context, hc.RunParams) (hc.RunResult, error) {
		return hc.RunResult{Terminal: hc.Terminal{Address: "box-01/t7", State: "live", CreatedMS: 7}}, nil
	}
	sub := src.sub.(*fakeHC)
	sub.terms = append(sub.terms, hc.Terminal{Address: "box-01/t7", State: "live", CreatedMS: 7})

	wantSpace := w.curSpaceKey()
	before := len(w.spaceTabs(wantSpace))
	w.newHerdrTabInCurrentSpace(src.Key(), "")

	untilReal(t, "the new herdr tab to land on the workspace strip", func() bool {
		w.drainWork()
		return len(w.spaceTabs(wantSpace)) == before+1
	})
	tabs := w.spaceTabs(wantSpace)
	fresh := w.Tabs[tabs[len(tabs)-1]]
	if leaves := fresh.Leaves(); len(leaves) != 1 || leaves[0].Source != src.Key() || hcPaneAddr(leaves[0].Leaf) != "box-01/t7" {
		t.Fatalf("unexpected fresh herdr tab leaves: %+v", leaves)
	}
	if core.docCount() != 0 {
		t.Fatalf("Plan A new herdr tab wrote %d remote docs, want 0", core.docCount())
	}
}

// A restart parks a machine's tabs until the machine answers. A
// reconnect from the connection menu reuses the placeholder the dial put
// in the registry, and that branch must open them too: otherwise they
// wait forever while the machine is right there.
func TestAReconnectOpensTheTabsWaitingForTheMachine(t *testing.T) {
	testStore(t)
	w := newWS(t)
	// What hcDialSource leaves while the dial runs.
	src := newHerdrSource(hc.Options{Machine: "box-01"}, nil, nil)
	w.srcs.add(src)

	oldBridge := hcBridgePane
	t.Cleanup(func() { hcBridgePane = oldBridge })
	hcBridgePane = func(ws *Workspace, opts hc.Options, addr string, cols, rows int) (PaneContent, error) {
		return &fakePane{title: addr, hc: addr}, nil
	}

	// The window's own tab, kept while the machine is away, and the tab
	// the save parked.
	w.startupTabs = len(w.Tabs)
	w.held = []TabState{{
		Space: spaceKey("box-01", "sp1"),
		Root:  &NodeState{Source: "box-01", Term: "box-01/t2"},
	}}

	w.hcSourceUp(hc.Options{Machine: "box-01"}, nil, &fakeHC{terms: hcTerms()})

	if len(w.held) != 0 {
		t.Fatalf("%d tabs still waiting for a machine that answered", len(w.held))
	}
	tabs := w.spaceTabs(spaceKey("box-01", "sp1"))
	if len(tabs) != 1 {
		t.Fatalf("the machine's space holds %d tabs, want the parked one", len(tabs))
	}
	if got := hcPaneAddr(w.Tabs[tabs[0]].Focused.Leaf); got != "box-01/t2" {
		t.Fatalf("the parked tab streams %q, want its saved terminal", got)
	}
}

// Reconciling / connecting a source with panes already restored must not
// duplicate those streaming terminals.
func TestADocumentEntryDoesNotDuplicateARestoredTab(t *testing.T) {
	testStore(t)
	w := newWS(t)
	core := &realcloseCore{terms: []hc.Terminal{
		{Address: "box-01/t1", State: "live", CreatedMS: 1},
		{Address: "box-01/t2", State: "live", CreatedMS: 2},
	}}
	src := newHerdrSource(hc.Options{Machine: "box-01"}, core.conn(), &fakeHC{terms: core.terms})
	w.srcs.add(src)

	root := &PaneNode{Dir: DirH, Percent: 50, Ch: [2]*PaneNode{
		{Leaf: &fakePane{title: "one", hc: "box-01/t1"}, Source: "box-01"},
		{Leaf: &fakePane{title: "two", hc: "box-01/t2"}, Source: "box-01"},
	}}
	restored := &Tab{Root: root, Focused: firstLeaf(root), bounds: map[*PaneNode]ui.Rect{},
		Space: w.curSpaceKey()}
	w.Tabs = append(w.Tabs[:0], restored)
	w.Activate(0)

	w.reconcileSourcePanes(src)
	w.hcAdoptOnConnect(src, false)

	if n := len(w.Tabs); n != 1 {
		t.Fatalf("tabs duplicated on reconnect: got %d, want 1", n)
	}
	if !w.paneStreaming("box-01", "box-01/t1") || !w.paneStreaming("box-01", "box-01/t2") {
		t.Fatal("restored source panes stopped streaming")
	}
}

// A restored workspace group and its saved herdr pane stay in that local
// space when the source reconnects under Plan A.
func TestARestoredSpaceLandsWhenTheDocumentArrives(t *testing.T) {
	testStore(t)
	w := newWS(t)
	sp := w.addOwnSpace("", "checkout")
	w.setOwnSpaceColour("", sp.ID, "blue")
	core := &realcloseCore{terms: []hc.Terminal{{Address: "box-01/t1", State: "live", CreatedMS: 1}}}
	src := newHerdrSource(hc.Options{Machine: "box-01"}, core.conn(), &fakeHC{terms: core.terms})
	w.srcs.add(src)
	w.Tabs = append(w.Tabs, &Tab{
		Root:   &PaneNode{Leaf: &fakePane{title: "box-01/t1", hc: "box-01/t1"}, Source: "box-01"},
		bounds: map[*PaneNode]ui.Rect{},
		Space:  sp.Key,
	})
	w.useSpace(sp.Key)

	w.hcSourceRefresh(src)
	w.drainWork()
	if w.curSpace().Name != "checkout" {
		t.Fatalf("curSpace = %q, want checkout", w.curSpace().Name)
	}
	if n := len(w.spaceTabs(sp.Key)); n != 1 {
		t.Fatalf("restored space holds %d tabs, want 1", n)
	}
}

// A restored machine is dialed again on launch: its saved connection is
// what the parked tabs wait for.
func TestARestoredMachineIsDialedAgain(t *testing.T) {
	testStore(t)
	bin := filepath.Join(t.TempDir(), "hc.exe")
	if err := os.WriteFile(bin, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	stubBundled(t, bin, "")

	oldDial := hcDial
	t.Cleanup(func() { hcDial = oldDial })
	hcDial = func(context.Context, hc.Options) (*hc.Conn, hcSource, error) {
		// A dialed machine has a connection: its status says so, and the
		// document read is what the spaces come from.
		return &hc.Conn{}, &fakeHC{terms: hcTerms()}, nil
	}

	oldBridge := hcBridgePane
	t.Cleanup(func() { hcBridgePane = oldBridge })
	hcBridgePane = func(ws *Workspace, opts hc.Options, addr string, cols, rows int) (PaneContent, error) {
		return &fakePane{title: addr, hc: addr}, nil
	}

	w := newWS(t)
	w.startupTabs = len(w.Tabs)
	w.held = []TabState{{
		Space: spaceKey("box-01", "sp1"),
		Root:  &NodeState{Source: "box-01", Term: "box-01/t2"},
	}}
	w.restoreSource(SourceState{Key: "box-01", Machine: "box-01", Bin: bin})

	untilReal(t, "the machine to answer and its parked tab to open", func() bool {
		w.drainWork()
		return len(w.held) == 0 && len(w.spaceTabs(spaceKey("box-01", "sp1"))) == 1
	})
	src, ok := w.srcs.get("box-01").(*herdrSource)
	if !ok || src.Status() != SourceOnline {
		t.Fatalf("the machine is %v, want it online", w.srcs.get("box-01"))
	}
}

// Restoring a layout-backed herdr source must reopen ONLY the saved tabs from
// workspace.json, bind them to their document entries, and not open extra
// un-opened/closed tabs that remain in the core's herdr-app document.
func TestRestoreDoesNotOpenExtraDocTabs(t *testing.T) {
	testStore(t)
	bin := filepath.Join(t.TempDir(), "hc.exe")
	if err := os.WriteFile(bin, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	stubBundled(t, bin, "")

	layout := hc.Layout{Spaces: []hc.Space{{
		ID: "sp1", Name: "checkout",
		Tabs: []hc.LayoutTab{
			{ID: "tb1", Name: "first", Root: &hc.PaneBox{Type: "block", ID: "b1", Content: &hc.BoxContent{Terminal: "t1"}}},
			{ID: "tb2", Name: "second", Root: &hc.PaneBox{Type: "block", ID: "b2", Content: &hc.BoxContent{Terminal: "t2"}}},
			{ID: "tb3", Name: "third", Root: &hc.PaneBox{Type: "block", ID: "b3", Content: &hc.BoxContent{Terminal: "t3"}}},
		},
	}}}
	rawLayout, err := json.Marshal(layout)
	if err != nil {
		t.Fatal(err)
	}
	terms := []hc.Terminal{
		{Address: "box-01/t1", State: "live", CreatedMS: 1},
		{Address: "box-01/t2", State: "live", CreatedMS: 2},
		{Address: "box-01/t3", State: "live", CreatedMS: 3},
	}

	oldDial, oldBridge := hcDial, hcBridgePane
	t.Cleanup(func() { hcDial, hcBridgePane = oldDial, oldBridge })
	hcDial = func(context.Context, hc.Options) (*hc.Conn, hcSource, error) {
		conn := &hc.Conn{
			DocGetFunc: func(context.Context, string, string) (hc.Doc, error) {
				return hc.Doc{Value: rawLayout, Version: 1}, nil
			},
		}
		return conn, &fakeHC{terms: terms}, nil
	}
	hcBridgePane = func(ws *Workspace, opts hc.Options, addr string, cols, rows int) (PaneContent, error) {
		return &fakePane{title: addr, hc: addr}, nil
	}

	w := newWS(t)
	saved := &WinState{
		Sources: []SourceState{{Key: "box-01", Machine: "box-01", Bin: bin}},
		Cur:     spaceKey("box-01", "sp1"),
		Active:  0,
		Tabs: []TabState{{
			Rename: "first",
			Named:  true,
			Space:  spaceKey("box-01", "sp1"),
			Root:   &NodeState{Source: "box-01", Term: "box-01/t1"},
		}},
	}
	w.Apply(saved)

	untilReal(t, "restored herdr source and held tab", func() bool {
		w.drainWork()
		src, ok := w.srcs.get("box-01").(*herdrSource)
		return ok && src.Status() == SourceOnline && src.loaded && len(w.held) == 0
	})

	if len(w.Tabs) != 1 {
		t.Fatalf("restored %d tabs, want ONLY 1 saved tab (extra doc tabs opened on restart)", len(w.Tabs))
	}
	if w.curSpaceKey() != spaceKey("", localSpaceID) {
		t.Fatalf("curSpaceKey = %q, want default /main after legacy space migration", w.curSpaceKey())
	}
	if got := hcPaneAddr(w.Tabs[0].Focused.Leaf); got != "box-01/t1" {
		t.Fatalf("restored pane = %q, want box-01/t1", got)
	}
}

// Restoring a layout-less SSH herdr core (no herdr-app document, "_" floor space)
// must open only the saved tabs rather than spawning tabs for every live terminal
// running on the remote core.
func TestRestoreLayoutlessSSHHerdrDoesNotOpenAllLiveTerminals(t *testing.T) {
	testStore(t)
	sub := &fakeHC{terms: []hc.Terminal{
		{Address: "t1", State: "live", CreatedMS: 1},
		{Address: "t2", State: "live", CreatedMS: 2},
		{Address: "t3", State: "live", CreatedMS: 3},
	}}

	oldDial, oldBridge := hcDial, hcBridgePane
	t.Cleanup(func() { hcDial, hcBridgePane = oldDial, oldBridge })
	hcDial = func(context.Context, hc.Options) (*hc.Conn, hcSource, error) {
		conn := &hc.Conn{
			DocGetFunc: func(context.Context, string, string) (hc.Doc, error) {
				return hc.Doc{}, errors.New("not_found")
			},
		}
		return conn, sub, nil
	}
	hcBridgePane = func(ws *Workspace, opts hc.Options, addr string, cols, rows int) (PaneContent, error) {
		return &fakePane{title: addr, hc: addr}, nil
	}

	w := newWS(t)
	saved := &WinState{
		Sources: []SourceState{{Key: "ssh-box", Via: "ssh-box"}},
		Cur:     spaceKey("ssh-box", "_"),
		Active:  0,
		Tabs: []TabState{{
			Space: spaceKey("ssh-box", "_"),
			Root:  &NodeState{Source: "ssh-box", Term: "t1"},
		}},
	}
	w.Apply(saved)

	untilReal(t, "ssh herdr source restore", func() bool {
		w.drainWork()
		src, ok := w.srcs.get("ssh-box").(*herdrSource)
		return ok && src.Status() == SourceOnline && src.loaded && len(w.held) == 0
	})

	if len(w.Tabs) != 1 {
		t.Fatalf("ssh herdr restore opened %d tabs, want ONLY 1 saved tab (t2/t3 leaked)", len(w.Tabs))
	}
	if got := hcPaneAddr(w.Tabs[0].Focused.Leaf); got != "t1" {
		t.Fatalf("restored pane = %q, want t1", got)
	}

	// Background SourceAdded on a layout-less core must not auto-open unasked tabs either.
	src := w.srcs.get("ssh-box").(*herdrSource)
	if src.watch != nil {
		src.watch(SourceEvent{Kind: SourceAdded, Ref: Ref{Source: "ssh-box", Term: "t2"}})
		w.drainWork()
	}
	if len(w.Tabs) != 1 {
		t.Fatalf("SourceAdded opened extra herdr tabs: %d, want 1", len(w.Tabs))
	}
}

// Mixed local + held herdr restore must preserve the restored local tab
// instead of having openHeld overwrite it via stale startupTabs count.
func TestRestoreMixedLocalAndHeldHerdrKeepsLocalTab(t *testing.T) {
	testStore(t)
	bin := filepath.Join(t.TempDir(), "hc.exe")
	if err := os.WriteFile(bin, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	stubBundled(t, bin, "")

	oldDial, oldBridge := hcDial, hcBridgePane
	t.Cleanup(func() { hcDial, hcBridgePane = oldDial, oldBridge })
	hcDial = func(context.Context, hc.Options) (*hc.Conn, hcSource, error) {
		conn := &hc.Conn{
			DocGetFunc: func(context.Context, string, string) (hc.Doc, error) {
				return hc.Doc{}, errors.New("not_found")
			},
		}
		return conn, &fakeHC{terms: hcTerms()}, nil
	}
	hcBridgePane = func(ws *Workspace, opts hc.Options, addr string, cols, rows int) (PaneContent, error) {
		return &fakePane{title: addr, hc: addr}, nil
	}

	w := newWS(t)
	saved := &WinState{
		Sources: []SourceState{{Key: "box-01", Machine: "box-01", Bin: bin}},
		Cur:     spaceKey("", localSpaceID),
		Active:  0,
		Tabs: []TabState{
			{
				Rename: "local-kept",
				Space:  spaceKey("", localSpaceID),
				Root:   &NodeState{Cwd: t.TempDir()},
			},
			{
				Space: spaceKey("box-01", "_"),
				Root:  &NodeState{Source: "box-01", Term: "box-01/t1"},
			},
		},
	}
	w.Apply(saved)

	untilReal(t, "held herdr tab lands alongside local tab", func() bool {
		w.drainWork()
		src, ok := w.srcs.get("box-01").(*herdrSource)
		return ok && src.Status() == SourceOnline && src.loaded && len(w.held) == 0
	})

	if len(w.Tabs) != 2 {
		t.Fatalf("got %d tabs after mixed restore, want 2 (local tab was clobbered)", len(w.Tabs))
	}
	if w.Tabs[0].Rename != "local-kept" {
		t.Fatalf("tab 0 rename = %q, want local-kept", w.Tabs[0].Rename)
	}
}
