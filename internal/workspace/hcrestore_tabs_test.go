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

// A tab started in a machine's space is the machine's arrangement too:
// the document is what the next launch and herdr-app there read, so the
// tab is written to it as it opens — a window-only tab would be gone the
// moment the window closes, while its terminal lives on.
func TestANewTabInAMachinesSpaceJoinsItsDocument(t *testing.T) {
	w, src, core, _ := machineReady(t)
	// The terminal the core starts for the new tab, and the listing the
	// client reads it from: a terminal the core has not reported yet is
	// a repair card, not a stream.
	src.c.RunFunc = func(context.Context, hc.RunParams) (hc.RunResult, error) {
		return hc.RunResult{Terminal: hc.Terminal{Address: "box-01/t7", State: "live", CreatedMS: 7}}, nil
	}
	sub := src.sub.(*fakeHC)
	sub.terms = append(sub.terms, hc.Terminal{Address: "box-01/t7", State: "live", CreatedMS: 7})

	w.newTerminalInSpace(WSpace{Key: spaceKey("box-01", "sp1"), Source: "box-01", ID: "sp1"})

	tabs := w.spaceTabs(spaceKey("box-01", "sp1"))
	if len(tabs) != 2 {
		t.Fatalf("the space holds %d tabs, want the document's and the new one", len(tabs))
	}
	fresh := w.Tabs[tabs[1]]
	untilReal(t, "the new tab to land in the document", func() bool {
		sp := core.lastDoc().SpaceOf("sp1")
		return sp != nil && len(sp.Tabs) == 2
	})
	doc := core.lastDoc().Spaces[0].Tabs[1]
	if got := boxLeaves(doc.Root); len(got) != 1 || got[0] != "t7" {
		t.Fatalf("the document's new tab holds %v, want the new terminal", got)
	}
	if doc.Root.ID != doc.ID {
		t.Fatalf("the tab's root is named %q, want the tab's own id %q", doc.Root.ID, doc.ID)
	}
	if ref, ok := src.refOf(fresh); !ok || ref.Entry != doc.ID {
		t.Fatalf("the new tab's document entry = %+v (found %v), want %q", ref, ok, doc.ID)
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

// The document and the window's own save describe the same tab: a
// restart rebuilds the tab from the save before the document is read,
// and opening the entry again would be a second window onto the same
// screens.
func TestADocumentEntryDoesNotDuplicateARestoredTab(t *testing.T) {
	testStore(t)
	w := newWS(t)
	core := &realcloseCore{terms: []hc.Terminal{
		{Address: "box-01/t1", State: "live", CreatedMS: 1},
		{Address: "box-01/t2", State: "live", CreatedMS: 2},
	}}
	src := newHerdrSource(hc.Options{Machine: "box-01"}, core.conn(), &fakeHC{terms: core.terms})
	l := docLayout()
	qualifyLayoutTerminals(&l, "box-01")
	src.layout = l
	src.lver = 1
	w.srcs.add(src)

	// What rebuild makes of the saved tab: the document's two panes, no
	// entry in the source yet.
	root := &PaneNode{Dir: DirH, Percent: 50, Source: "box-01", Ch: [2]*PaneNode{
		{Leaf: &fakePane{title: "one", hc: "box-01/t1"}, Source: "box-01"},
		{Leaf: &fakePane{title: "two", hc: "box-01/t2"}, Source: "box-01"},
	}}
	restored := &Tab{Root: root, Focused: firstLeaf(root), bounds: map[*PaneNode]ui.Rect{},
		Space: spaceKey("box-01", "sp1")}
	w.Tabs = append(w.Tabs, restored)

	w.enterSpace(spaceKey("box-01", "sp1"))

	if n := len(w.spaceTabs(spaceKey("box-01", "sp1"))); n != 1 {
		t.Fatalf("the space holds %d tabs, want the one the save restored", n)
	}
	ref := Ref{Source: "box-01", Group: "sp1", Entry: "tb1"}
	if got := src.openTab(ref); got != restored {
		t.Fatalf("the document's entry opened as %v, want the restored tab", got)
	}
}

// A restored window showed a machine's space, but that space is only
// known once the document is read: the strip lands there then, instead
// of staying on this machine's default.
func TestARestoredSpaceLandsWhenTheDocumentArrives(t *testing.T) {
	testStore(t)
	w := newWS(t)
	core := &realcloseCore{terms: []hc.Terminal{{Address: "box-01/t1", State: "live", CreatedMS: 1}}}
	src := newHerdrSource(hc.Options{Machine: "box-01"}, core.conn(), &fakeHC{terms: core.terms})
	l := docLayout()
	qualifyLayoutTerminals(&l, "box-01")
	src.layout = l
	src.lver = 1
	w.srcs.add(src)

	// Apply could not resolve the space when it ran: the machine's
	// document had not been read yet.
	w.restoreSpace = spaceKey("box-01", "sp1")
	w.useSpace(spaceKey("", localSpaceID))

	oldBridge := hcBridgePane
	t.Cleanup(func() { hcBridgePane = oldBridge })
	hcBridgePane = func(ws *Workspace, opts hc.Options, addr string, cols, rows int) (PaneContent, error) {
		return &fakePane{title: addr, hc: addr}, nil
	}
	w.hcSourceRefresh(src)

	untilReal(t, "the strip to land in the restored space", func() bool {
		w.drainWork()
		return w.curSpaceKey() == spaceKey("box-01", "sp1")
	})
	if w.restoreSpace != "" {
		t.Fatalf("the restored space is still pending: %q", w.restoreSpace)
	}
	if n := len(w.spaceTabs(spaceKey("box-01", "sp1"))); n != 1 {
		t.Fatalf("the restored space holds %d tabs, want the document's", n)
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
	if w.curSpaceKey() != spaceKey("box-01", "sp1") {
		t.Fatalf("curSpaceKey = %q, want box-01/sp1", w.curSpaceKey())
	}
	if got := hcPaneAddr(w.Tabs[0].Focused.Leaf); got != "box-01/t1" {
		t.Fatalf("restored pane = %q, want box-01/t1", got)
	}
	src := w.srcs.get("box-01").(*herdrSource)
	if got := src.openTab(Ref{Source: "box-01", Group: "sp1", Entry: "tb1"}); got != w.Tabs[0] {
		t.Fatalf("restored tab not bound in src.open: got=%v want=%v", got, w.Tabs[0])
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
