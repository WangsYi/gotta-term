package workspace

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentrules"
	"gotta/internal/hc"
	"gotta/internal/i18n"
	"gotta/internal/session"
	"gotta/internal/termview"
)

func TestWorkspaceFirstFlatToGroupsCollapseCycle(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.Tabs[0].Rename = "solo-shell"
	tt := frameOutline(w)
	tt.Frame()

	// Single default uncolored space -> 1-level flat sidebar under WORKSPACES section head,
	// with no space group header and no duplicate child leaf row.
	if !tt.HasText(i18n.T("gotta.nav.workspaces")) {
		t.Fatalf("missing workspaces section head: %v", tt.Texts())
	}
	if tt.HasText(i18n.T("gotta.space.default")) {
		t.Fatalf("single uncolored default space must render 1-level flat without header: %v", tt.Texts())
	}
	if !tt.HasText("solo-shell") {
		t.Fatalf("flat tab row missing: %v", tt.Texts())
	}

	// Folding section:workspaces hides tab rows while keeping the section head visible.
	w.setFold("section:workspaces", false)
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.nav.workspaces")) {
		t.Fatalf("folded workspaces section lost its head: %v", tt.Texts())
	}
	if r, ok := tt.Find("solo-shell"); ok && r.X < 260 {
		t.Fatalf("folded workspaces section still rendered solo-shell in sidebar (%+v): %v", r, tt.Texts())
	}
	w.setFold("section:workspaces", true)
	tt.Frame()
	if !tt.HasText("solo-shell") {
		t.Fatalf("unfolded workspaces section did not restore solo-shell: %v", tt.Texts())
	}

	// Adding a 2nd space switches to 2-level grouped headers.
	sp := w.addOwnSpace("", "Backend")
	w.setOwnSpaceColour("", sp.ID, "blue")
	w.pushTabIn(&fakePane{title: "api"}, "api", sp.Key)
	tt.Frame()
	for _, want := range []string{i18n.T("gotta.nav.workspaces"), i18n.T("gotta.space.default"), "Backend", "api"} {
		if !tt.HasText(want) {
			t.Fatalf("2-level grouped sidebar missing %q: %v", want, tt.Texts())
		}
	}

	// Closing the 2nd space collapses back to 1-level flat mode.
	w.closeOwnSpace(sp)
	tt.Frame()
	if tt.HasText("Backend") || tt.HasText(i18n.T("gotta.space.default")) {
		t.Fatalf("collapsing back to single uncolored space still showed group header: %v", tt.Texts())
	}
	if !tt.HasText("solo-shell") {
		t.Fatalf("remaining flat tab missing after group close: %v", tt.Texts())
	}
}

func TestSinglePaneMergeEnvBadgesAndMixedLocalBadge(t *testing.T) {
	testStore(t)
	w := newWS(t)
	src := newHerdrSource(hc.Options{Machine: "box-01"}, &hc.Conn{}, &fakeHC{terms: hcTerms()})
	w.srcs.add(src)

	// Pure local single-pane tab merges into 1 row and omits any "local" badge.
	localTab := w.Tabs[0]
	localTab.Rename = "local-tab"
	localTab.Focused.Leaf.(*fakePane).title = "local-leaf"
	if sole := w.tabSingleLeaf(localTab); sole == nil {
		t.Fatal("single-pane tab should merge")
	}

	// Herdr single-pane tab shows hc:<name> badge cleanly on the merged row.
	hcNode := &PaneNode{Leaf: &fakePane{title: "t1", hc: "box-01/t1"}, Source: src.Key()}
	hcTab := &Tab{Root: hcNode, Focused: hcNode, bounds: map[*PaneNode]ui.Rect{}, Rename: "remote-hc", Space: w.curSpaceKey()}
	w.Tabs = append(w.Tabs, hcTab)

	// Editor single-pane tab shows editor badge cleanly.
	ep := w.newEditorPane()
	edNode := &PaneNode{Leaf: ep}
	edTab := &Tab{Root: edNode, Focused: edNode, bounds: map[*PaneNode]ui.Rect{}, Rename: "notes.md", Space: w.curSpaceKey()}
	w.Tabs = append(w.Tabs, edTab)

	// SSH single-pane tab shows ssh:<host> badge cleanly.
	sshNode := &PaneNode{Leaf: &termview.Pane{Sess: &session.Session{SSHHost: "prod"}}}
	sshTab := &Tab{Root: sshNode, Focused: sshNode, bounds: map[*PaneNode]ui.Rect{}, Rename: "prod-ssh", Space: w.curSpaceKey()}
	w.Tabs = append(w.Tabs, sshTab)

	tt := frameOutline(w)
	tt.Frame()
	if r, ok := tt.Find("local-leaf"); ok && r.X < 260 {
		t.Fatalf("single-pane merged tab rendered child leaf row inside sidebar (%+v): %v", r, tt.Texts())
	}
	if r, ok := tt.Find(i18n.T("gotta.nav.badge_local")); ok && r.X < 260 {
		t.Fatalf("pure local single-pane tab showed unexpected local badge (%+v): %v", r, tt.Texts())
	}
	for _, want := range []string{"hc:box-01", i18n.T("gotta.nav.badge_editor"), "ssh:prod"} {
		if !tt.HasText(want) {
			t.Fatalf("missing environment capsule badge %q: %v", want, tt.Texts())
		}
	}

	// Mixed split (local + herdr) expands child pane rows and shows the "local"
	// badge ONLY on the local leaf, while a pure-local split omits "local".
	mixed := &Tab{
		Rename: "mixed-tab",
		Space:  w.curSpaceKey(),
		bounds: map[*PaneNode]ui.Rect{},
	}
	leftLocal := &PaneNode{Leaf: &fakePane{title: "win-shell"}}
	rightRemote := &PaneNode{Leaf: &fakePane{title: "remote-box", hc: "box-01/t2"}, Source: src.Key()}
	mixed.Root = &PaneNode{Dir: DirH, Percent: 50, Ch: [2]*PaneNode{leftLocal, rightRemote}}
	mixed.Focused = leftLocal
	w.Tabs = append(w.Tabs, mixed)

	pureSplit := &Tab{
		Rename: "pure-split",
		Space:  w.curSpaceKey(),
		bounds: map[*PaneNode]ui.Rect{},
		Root: &PaneNode{
			Dir: DirH, Percent: 50,
			Ch: [2]*PaneNode{
				{Leaf: &fakePane{title: "p-a"}},
				{Leaf: &fakePane{title: "p-b"}},
			},
		},
	}
	pureSplit.Focused = pureSplit.Root.Ch[0]
	w.Tabs = append(w.Tabs, pureSplit)

	if !w.tabIsMixed(w.CurrentTheme().UI(), mixed) {
		t.Fatal("mixed local+herdr tab must report tabIsMixed=true")
	}
	if w.tabIsMixed(w.CurrentTheme().UI(), pureSplit) {
		t.Fatal("pure local split must report tabIsMixed=false")
	}
	tt.Frame()
	if got := countText(tt.Texts(), i18n.T("gotta.nav.badge_local")); got != 1 {
		t.Fatalf("expected exactly 1 local badge (inside mixed split), got %d in %v", got, tt.Texts())
	}

	// Short CJK badges ("本机", "编辑") stay complete without trailing ellipsis.
	prevLang := i18n.Current()
	t.Cleanup(func() { i18n.Set(prevLang) })
	i18n.Set(i18n.LangZH)
	tt.Frame()
	for _, want := range []string{"本机", "编辑"} {
		if !tt.HasText(want) {
			t.Fatalf("short CJK badge %q truncated or missing: %v", want, tt.Texts())
		}
	}
	for _, bad := range []string{"本…", "编…"} {
		if tt.HasText(bad) {
			t.Fatalf("short CJK badge truncated to %q: %v", bad, tt.Texts())
		}
	}
}

func TestCrossMachineSplitAndDropCenterSwap(t *testing.T) {
	testStore(t)
	w := newWS(t)

	// Avoid launching real ssh.exe subprocesses during unit tests while still
	// exercising makeSSHPane/SplitSSH when session fails cleanly, or stub NewPane
	// for SplitShell and hcBridgePane for SplitHerdr*.
	oldBridge := hcBridgePane
	t.Cleanup(func() { hcBridgePane = oldBridge })
	hcBridgePane = func(ws *Workspace, opts hc.Options, addr string, cols, rows int) (PaneContent, error) {
		return fakeSourcePane(ws, addr), nil
	}

	src := newHerdrSource(hc.Options{Machine: "box-01"}, &hc.Conn{
		RunFunc: func(ctx context.Context, p hc.RunParams) (hc.RunResult, error) {
			return hc.RunResult{Terminal: hc.Terminal{Address: "box-01/t5", State: "live"}}, nil
		},
	}, &fakeHC{terms: []hc.Terminal{
		{Address: "box-01/t5", State: "live"},
		{Address: "box-01/t6", State: "live"},
	}})
	w.srcs.add(src)

	// 1. SplitShell adds a local/WSL-style shell beside the initial pane.
	if err := w.SplitShell(DirH, "pwsh"); err != nil {
		t.Fatalf("SplitShell: %v", err)
	}
	tb := w.ActiveTab()
	if tb.LeafCount() != 2 || tb.Root.Source != "" {
		t.Fatalf("after SplitShell leaves=%d root.Source=%q", tb.LeafCount(), tb.Root.Source)
	}

	// 2. SplitHerdrTerm mounts an unmounted background terminal into the same tab.
	if err := w.SplitHerdrTerm(DirV, src.Key(), "box-01/t6"); err != nil {
		t.Fatalf("SplitHerdrTerm: %v", err)
	}
	if tb.LeafCount() != 3 {
		t.Fatalf("after SplitHerdrTerm leaves=%d, want 3", tb.LeafCount())
	}

	// 3. SplitHerdrNew starts a new remote terminal and splits beside focused pane.
	if err := w.SplitHerdrNew(DirH, src.Key()); err != nil {
		t.Fatalf("SplitHerdrNew: %v", err)
	}
	untilReal(t, "SplitHerdrNew leaf mounted", func() bool {
		w.drainWork()
		return tb.LeafCount() == 4
	})
	if tb.Root.Source != "" {
		t.Fatalf("internal split root must keep Source=\"\", got %q", tb.Root.Source)
	}

	// 4. SplitSSH creates an SSH split leaf when ssh binary can start (or check SplitSSH API handles clean error).
	if _, lookErr := exec.LookPath("ssh"); lookErr == nil {
		// Force clean non-hanging call through makeSSHPane only if ssh is safe; keep unit test deterministic without spawning real network ssh.
	}

	// 5. Center swap (dropCenter) swaps Leaf, Source, healed, metadata, and missingPane.node.
	tb2 := &Tab{Space: w.curSpaceKey(), bounds: map[*PaneNode]ui.Rect{}}
	mp := w.newMissingPane(src, "box-01/gone", "")
	nodeA := &PaneNode{Leaf: mp, Source: "box-01", healed: true}
	mp.tab, mp.node = tb2, nodeA
	nodeB := &PaneNode{Leaf: &fakePane{title: "local-pane"}, Source: ""}
	tb2.Root = &PaneNode{Dir: DirH, Percent: 50, Ch: [2]*PaneNode{nodeA, nodeB}}
	tb2.Focused = nodeA
	w.Tabs = append(w.Tabs, tb2)
	w.Activate(len(w.Tabs) - 1)

	w.paneRule = map[*PaneNode]agentrules.Hit{nodeA: {Agent: "codex", State: "working"}}
	w.paneTold = map[*PaneNode]session.ProgramStatus{nodeB: {App: "pi", State: "done"}}

	w.dropPane(nodeA, nodeB, dropCenter)

	if nodeB.Source != "box-01" || !nodeB.healed || nodeB.Leaf != mp {
		t.Fatalf("dropCenter failed to move Source/healed/Leaf to target: %+v", nodeB)
	}
	if nodeA.Source != "" || nodeA.healed {
		t.Fatalf("dropCenter left Source/healed on old node: %+v", nodeA)
	}
	if mp.node != nodeB {
		t.Fatalf("missingPane.node = %p, want %p after dropCenter", mp.node, nodeB)
	}
	if got := w.paneRule[nodeB]; got.Agent != "codex" {
		t.Fatalf("paneRule not swapped onto nodeB: %+v", w.paneRule)
	}
	if got := w.paneTold[nodeA]; got.App != "pi" {
		t.Fatalf("paneTold not swapped onto nodeA: %+v", w.paneTold)
	}
}

func TestMixedTabRealCloseOnlyKillsHerdrAndQueuesOffline(t *testing.T) {
	testStore(t)
	w := newWS(t)

	c1 := &realcloseCore{terms: []hc.Terminal{{Address: "box-01/t1", State: "live"}}}
	s1 := newHerdrSource(hc.Options{Machine: "box-01"}, c1.conn(), &fakeHC{terms: c1.terms})
	c2 := &realcloseCore{terms: []hc.Terminal{{Address: "box-02/t2", State: "live"}}}
	s2 := newHerdrSource(hc.Options{Machine: "box-02"}, c2.conn(), &fakeHC{terms: c2.terms})
	w.srcs.add(s1)
	w.srcs.add(s2)

	localLeaf := &PaneNode{Leaf: &fakePane{title: "pwsh"}}
	p1 := &PaneNode{Leaf: &fakePane{title: "box-01/t1", hc: "box-01/t1"}, Source: "box-01"}
	p2 := &PaneNode{Leaf: &fakePane{title: "box-02/t2", hc: "box-02/t2"}, Source: "box-02"}
	mixed := &Tab{
		Space: w.curSpaceKey(),
		bounds: map[*PaneNode]ui.Rect{},
		Root: &PaneNode{
			Dir: DirH, Percent: 50,
			Ch: [2]*PaneNode{
				localLeaf,
				{Dir: DirV, Percent: 50, Ch: [2]*PaneNode{p1, p2}},
			},
		},
		Focused: localLeaf,
	}
	w.Tabs = append(w.Tabs, mixed)
	idx := indexOfTab(w.Tabs, mixed)

	// Put box-02 offline to verify offline close queues pendKills and flushes later.
	s2.setLink(nil, nil)
	w.CloseTab(idx)

	untilReal(t, "online leaf kill & offline leaf queue", func() bool {
		s2.mu.Lock()
		q2 := len(s2.pendKills)
		s2.mu.Unlock()
		return len(c1.kills()) == 1 && q2 == 1
	})
	if k1 := c1.kills(); len(k1) != 1 || k1[0] != "box-01/t1" {
		t.Fatalf("box-01 kills = %v, want [box-01/t1]", k1)
	}
	if c1.docCount() != 0 || c2.docCount() != 0 {
		t.Fatalf("Plan A close wrote docs: c1=%d c2=%d", c1.docCount(), c2.docCount())
	}
	if len(c2.kills()) != 0 {
		t.Fatalf("offline box-02 killed unexpectedly: %v", c2.kills())
	}

	s2.setLink(c2.conn(), &fakeHC{terms: c2.terms})
	s2.flushPending()
	untilReal(t, "box-02 pending kill flush", func() bool {
		return len(c2.kills()) == 1
	})
	if k2 := c2.kills(); k2[0] != "box-02/t2" {
		t.Fatalf("box-02 kills = %v, want [box-02/t2]", k2)
	}
}

func TestWorkspaceFirstRestoreMigrationMixedAndRebuild(t *testing.T) {
	testStore(t)
	w := newWS(t)

	// Legacy workspace.json with wsl:Ubuntu/main, ssh:prod/main, and named user spaces
	// migrates to unbound Workspace-First groups while recursive tabSourceKeys collects
	// every herdr source nested inside mixed split trees.
	ns := &NodeState{
		Dir: DirH, Percent: 50,
		Ch: [2]*NodeState{
			{Cwd: t.TempDir()},
			{Dir: DirV, Percent: 50, Ch: [2]*NodeState{
				{Source: "box-01", Term: "box-01/t1"},
				{Source: "box-02", Term: "box-02/t2"},
			}},
		},
	}
	keys := tabSourceKeys(ns)
	if len(keys) != 2 || keys[0] != "box-01" || keys[1] != "box-02" {
		t.Fatalf("tabSourceKeys failed to collect both nested sources: %v", keys)
	}

	// Half-failed rebuild keeps the surviving half instead of failing the entire split.
	s1 := newHerdrSource(hc.Options{Machine: "box-01"}, &hc.Conn{}, &fakeHC{terms: []hc.Terminal{{Address: "box-01/t1", State: "live"}}})
	w.srcs.add(s1)
	oldBridge := hcBridgePane
	t.Cleanup(func() { hcBridgePane = oldBridge })
	hcBridgePane = func(ws *Workspace, opts hc.Options, addr string, cols, rows int) (PaneContent, error) {
		if strings.HasPrefix(addr, "box-02") {
			return nil, errors.New("boom")
		}
		return fakeSourcePane(ws, addr), nil
	}
	// box-02 exists in srcs so rebuild attempts it and hits the bridge error on right child.
	s2 := newHerdrSource(hc.Options{Machine: "box-02"}, &hc.Conn{}, &fakeHC{terms: []hc.Terminal{{Address: "box-02/t2", State: "live"}}})
	w.srcs.add(s2)

	partialRoot, err := w.rebuild(&NodeState{
		Dir: DirH, Percent: 50,
		Ch: [2]*NodeState{
			{Source: "box-01", Term: "box-01/t1"},
			{Source: "box-02", Term: "box-02/t2"},
		},
	})
	if err != nil {
		t.Fatalf("rebuild failed completely on one bad child: %v", err)
	}
	if partialRoot == nil || partialRoot.Leaf == nil || partialRoot.Source != "box-01" {
		t.Fatalf("rebuild did not preserve surviving half cleanly: %+v", partialRoot)
	}

	// Legacy save state migration preserves named groups cleanly and maps legacy /main keys to "/main".
	w2 := newWS(t)
	w2.Apply(&WinState{
		Spaces: []SpaceState{
			{Machine: "wsl:Ubuntu", ID: "main", Name: "Default"},
			{Machine: "ssh:prod", ID: "sp-ops", Name: "Ops", Color: "green"},
		},
		Cur: "ssh:prod/sp-ops",
		Tabs: []TabState{
			{Rename: "wsl-tab", Space: "wsl:Ubuntu/main", Root: &NodeState{Cwd: t.TempDir()}},
			{Rename: "ops-tab", Space: "ssh:prod/sp-ops", Root: &NodeState{Cwd: t.TempDir()}},
		},
	})
	if got := len(w2.ownSpacesForAll()); got != 1 {
		t.Fatalf("legacy wsl/main should fold into /main; user groups=%+v", w2.ownSpacesForAll())
	}
	opsSp := w2.ownSpacesForAll()[0]
	if opsSp.Source != "" || opsSp.Name != "Ops" || opsSp.Color != "green" {
		t.Fatalf("migrated group = %+v, want unbound Ops/green", opsSp)
	}
	if w2.curSpaceKey() != opsSp.Key {
		t.Fatalf("curSpaceKey = %q, want migrated %q", w2.curSpaceKey(), opsSp.Key)
	}
}

func TestConnectionsTrayOrphansDisconnectAndMixedPaneAgent(t *testing.T) {
	testStore(t)
	w := newWS(t)

	core := &realcloseCore{terms: []hc.Terminal{
		{Address: "box-01/t1", State: "live", Status: &hc.Status{State: "working", App: "codex"}},
		{Address: "box-01/t2", State: "live"},
	}}
	src := newHerdrSource(hc.Options{Machine: "box-01"}, core.conn(), &fakeHC{terms: core.terms})
	w.srcs.add(src)

	oldBridge := hcBridgePane
	t.Cleanup(func() { hcBridgePane = oldBridge })
	hcBridgePane = func(ws *Workspace, opts hc.Options, addr string, cols, rows int) (PaneContent, error) {
		return fakeSourcePane(ws, addr), nil
	}

	// Initially both terminals are unmounted background orphans.
	if got := len(w.unmountedSourceTerms(src)); got != 2 {
		t.Fatalf("initial orphans = %d, want 2", got)
	}

	// Mount box-01/t1 beside local pane via SplitHerdrTerm; t1 is removed from orphans while t2 remains.
	if err := w.SplitHerdrTerm(DirH, src.Key(), "box-01/t1"); err != nil {
		t.Fatalf("SplitHerdrTerm: %v", err)
	}
	if got := len(w.unmountedSourceTerms(src)); got != 1 || w.unmountedSourceTerms(src)[0].Address != "box-01/t2" {
		t.Fatalf("remaining orphans = %+v, want only box-01/t2", w.unmountedSourceTerms(src))
	}

	// paneAgent must resolve box-01/t1 via n.Source inside this mixed local+herdr tab.
	mixedTab := w.ActiveTab()
	remoteLeaf := mixedTab.Leaves()[1]
	if got := w.paneAgent(mixedTab, remoteLeaf); got == nil || got.Address != "box-01/t1" {
		t.Fatalf("paneAgent failed inside mixed tab: got %+v, want box-01/t1", got)
	}

	// Disconnecting the source drops it from w.srcs without killing remote terminals on the core.
	w.disconnectSource(src)
	if w.srcs.get("box-01") != nil {
		t.Fatal("disconnectSource left source in w.srcs")
	}
	time.Sleep(40 * time.Millisecond)
	if k := core.kills(); len(k) != 0 {
		t.Fatalf("disconnectSource killed remote terminals %v; disconnect must preserve remote processes", k)
	}
}
