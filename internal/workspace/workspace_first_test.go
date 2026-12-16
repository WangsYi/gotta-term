package workspace

import (
	"errors"
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentrules"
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

	// Kettu Project-first sidebar lists Projects section + active session row.
	if !tt.HasText(i18n.T("gotta.sidebar.projects")) {
		t.Fatalf("missing Projects section head: %v", tt.Texts())
	}
	if !tt.HasText("solo-shell") {
		t.Fatalf("project session row missing: %v", tt.Texts())
	}

	// Folding section:projects hides project rows while keeping the section head visible.
	w.setFold("section:projects", false)
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.sidebar.projects")) {
		t.Fatalf("folded projects section lost its head: %v", tt.Texts())
	}
	if r, ok := tt.Find("solo-shell"); ok && r.X < 260 {
		t.Fatalf("folded projects section still rendered solo-shell in sidebar (%+v): %v", r, tt.Texts())
	}
	w.setFold("section:projects", true)
	tt.Frame()
	if !tt.HasText("solo-shell") {
		t.Fatalf("unfolded projects section did not restore solo-shell: %v", tt.Texts())
	}

	// Adding another project/session groups cleanly under Projects.
	w.AddProject("local", `d:\backend`)
	w.pushTabIn(&fakePane{title: "api", cwd: `d:\backend`}, "api", w.curSpaceKey())
	tt.Frame()
	for _, want := range []string{i18n.T("gotta.sidebar.projects"), "backend", "api"} {
		if !tt.HasText(want) {
			t.Fatalf("projects sidebar missing %q: %v", want, tt.Texts())
		}
	}
}

func TestFlatTabClickActivatesFromNavigator(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.pushTabIn(&fakePane{title: "arch", cwd: "~"}, "arch", w.curSpaceKey())
	w.Activate(0)

	tt := frameOutline(w)
	tt.Frame()
	row, ok := tt.Find("arch")
	if !ok {
		t.Fatalf("no tab row for arch: %v", tt.Texts())
	}
	tt.ClickAt(row.X+row.W/2, row.Y+row.H/2)
	tt.Frame()

	if w.Active != 1 {
		t.Fatalf("clicking arch in navigator activated %d, want 1", w.Active)
	}
}

func TestSinglePaneMergeEnvBadgesAndMixedLocalBadge(t *testing.T) {
	testStore(t)
	w := newWS(t)

	// Pure local single-pane tab merges cleanly without a local badge.
	localTab := w.Tabs[0]
	localTab.Rename = "local-tab"
	localTab.Focused.Leaf.(*fakePane).title = "local-leaf"
	if sole := w.tabSingleLeaf(localTab); sole == nil {
		t.Fatal("single-pane tab should merge")
	}

	// SSH single-pane tab shows @host badge under its project row.
	sshNode := &PaneNode{Leaf: &termview.Pane{Sess: &session.Session{SSHHost: "prod"}}}
	sshTab := &Tab{Root: sshNode, Focused: sshNode, bounds: map[*PaneNode]ui.Rect{}, Rename: "prod-ssh", Space: w.curSpaceKey()}
	w.Tabs = append(w.Tabs, sshTab)

	tt := frameOutline(w)
	tt.Frame()
	if !tt.HasText("@prod") || !tt.HasText("prod-ssh") {
		t.Fatalf("missing SSH host badge or session in sidebar: %v", tt.Texts())
	}

	// Verify tabIsMixed model logic stays accurate for mixed vs pure-local splits.
	mixed := &Tab{
		Rename: "mixed-tab",
		Space:  w.curSpaceKey(),
		bounds: map[*PaneNode]ui.Rect{},
	}
	leftLocal := &PaneNode{Leaf: &fakePane{title: "win-shell"}}
	rightRemote := &PaneNode{Leaf: &termview.Pane{Sess: &session.Session{SSHHost: "prod"}}}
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
		t.Fatal("mixed local+ssh tab must report tabIsMixed=true")
	}
	if w.tabIsMixed(w.CurrentTheme().UI(), pureSplit) {
		t.Fatal("pure local split must report tabIsMixed=false")
	}
}

func TestCrossMachineSplitAndDropCenterSwap(t *testing.T) {
	testStore(t)
	w := newWS(t)

	// 1. SplitShell adds a local/WSL-style shell beside the initial pane.
	if err := w.SplitShell(DirH, "pwsh"); err != nil {
		t.Fatalf("SplitShell: %v", err)
	}
	tb := w.ActiveTab()
	if tb.LeafCount() != 2 {
		t.Fatalf("after SplitShell leaves=%d", tb.LeafCount())
	}

	// 2. Center swap (dropCenter) swaps Leaf and agent metadata.
	tb2 := &Tab{Space: w.curSpaceKey(), bounds: map[*PaneNode]ui.Rect{}}
	leafA := &fakePane{title: "pane-a"}
	leafB := &fakePane{title: "pane-b"}
	nodeA := &PaneNode{Leaf: leafA}
	nodeB := &PaneNode{Leaf: leafB}
	tb2.Root = &PaneNode{Dir: DirH, Percent: 50, Ch: [2]*PaneNode{nodeA, nodeB}}
	tb2.Focused = nodeA
	w.Tabs = append(w.Tabs, tb2)
	w.Activate(len(w.Tabs) - 1)

	w.paneRule = map[*PaneNode]agentrules.Hit{nodeA: {Agent: "codex", State: "working"}}
	w.paneTold = map[*PaneNode]session.ProgramStatus{nodeB: {App: "pi", State: "done"}}

	w.dropPane(nodeA, nodeB, dropCenter)

	if nodeB.Leaf != leafA || nodeA.Leaf != leafB {
		t.Fatalf("dropCenter failed to swap leaves")
	}
	if got := w.paneRule[nodeB]; got.Agent != "codex" {
		t.Fatalf("paneRule not swapped onto nodeB: %+v", w.paneRule)
	}
	if got := w.paneTold[nodeA]; got.App != "pi" {
		t.Fatalf("paneTold not swapped onto nodeA: %+v", w.paneTold)
	}
}

func TestWorkspaceFirstRestoreMigrationMixedAndRebuild(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.NewPane = func(sh, dir string) (PaneContent, error) {
		if dir == "bad-dir" {
			return nil, errors.New("boom")
		}
		return &fakePane{title: dir, cwd: dir}, nil
	}

	// Half-failed rebuild keeps the surviving half instead of failing the entire split.
	partialRoot, err := w.rebuild(&NodeState{
		Dir: DirH, Percent: 50,
		Ch: [2]*NodeState{
			{Cwd: "good-dir"},
			{Cwd: "bad-dir"},
		},
	})
	if err != nil {
		t.Fatalf("rebuild failed completely on one bad child: %v", err)
	}
	if partialRoot == nil || partialRoot.Leaf == nil || partialRoot.Leaf.CWD() != "good-dir" {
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
	if opsSp.Name != "Ops" || opsSp.Color != "green" {
		t.Fatalf("migrated group = %+v, want Ops/green", opsSp)
	}
	if w2.curSpaceKey() != opsSp.Key {
		t.Fatalf("curSpaceKey = %q, want migrated %q", w2.curSpaceKey(), opsSp.Key)
	}
}
