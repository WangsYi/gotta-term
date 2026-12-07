package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentrules"
	"gotta/internal/hc"
	"gotta/internal/i18n"
)

func TestNavPaneAndAgentClicksSyncSpace(t *testing.T) {
	testStore(t)
	w := newWS(t)
	sp2 := w.addOwnSpace("", "work")
	p2 := &fakePane{title: "work-pane", cwd: `C:\work`}
	tb2 := w.pushTabIn(p2, "work-tab", sp2.Key)
	_ = tb2.Split(w, DirH, true) // 2 panes so tab expands to list navPane rows
	w.useSpace(spaceKey("", localSpaceID))
	if w.curSpaceKey() != spaceKey("", localSpaceID) {
		t.Fatalf("curSpace = %q", w.curSpaceKey())
	}
	w.setFold("space:"+sp2.Key, true)

	// Render the outline so navTab/navPane mount and click the pane row.
	tt := frameOutline(w)
	tt.Frame()
	row, ok := tt.Find("work-pane")
	if !ok {
		t.Fatalf("pane row missing in outline: %v", tt.Texts())
	}
	tt.ClickAt(row.X+row.W/2, row.Y+row.H/2)
	tt.Frame()
	if got := w.curSpaceKey(); got != sp2.Key {
		t.Fatalf("after clicking navPane row, space = %q, want %q", got, sp2.Key)
	}
	if w.ActiveTab() != tb2 {
		t.Fatalf("active tab = %v, want work-tab", w.ActiveTab())
	}

	// Switch back to local default, then trigger navAgentRow for the local pane.
	sp3 := w.addOwnSpace("", "other")
	w.pushTabIn(&fakePane{title: "other-pane"}, "other-tab", sp3.Key)
	w.useSpace(sp3.Key)

	// Wire muxJump from local default space to confirm it also syncs space.
	localTab := w.Tabs[0]
	localNode := localTab.Focused
	w.muxJump(&ui.Context{}, 0, localTab, localNode, &muxState{Kind: "tmux"}, muxChild{Kind: "window", ID: "0", Label: "win"})
	if got, want := w.curSpaceKey(), spaceKey("", localSpaceID); got != want {
		t.Fatalf("after muxJump, space = %q, want %q", got, want)
	}
	if w.Active != 0 {
		t.Fatalf("after muxJump, Active = %d, want 0", w.Active)
	}

	// Switch back to sp3 and click navAgentRow for the local plain pane.
	w.useSpace(sp3.Key)
	w.paneRule = map[*PaneNode]agentrules.Hit{localNode: {Agent: "codex", State: "working"}}
	w.paneTask = map[*PaneNode]string{localNode: "agent-task"}
	tt.Frame()
	if agentRow, ok := tt.Find("agent-task"); ok {
		tt.ClickAt(agentRow.X+agentRow.W/2, agentRow.Y+agentRow.H/2)
		tt.Frame()
	} else {
		t.Fatalf("agent row missing in outline: %v", tt.Texts())
	}
	if got, want := w.curSpaceKey(), spaceKey("", localSpaceID); got != want {
		t.Fatalf("after clicking navAgentRow, space = %q, want %q", got, want)
	}
	if w.Active != 0 {
		t.Fatalf("after clicking navAgentRow, Active = %d, want 0", w.Active)
	}

	// openSourceEntry bringing an already-open tab forward also switches to its user space.
	_, src := newSourceFixture(t)
	w2 := newWS(t)
	w2.srcs.add(src)
	spSrc := w2.addOwnSpace("", "sp1")
	oldBridge := hcBridgePane
	t.Cleanup(func() { hcBridgePane = oldBridge })
	hcBridgePane = func(ws *Workspace, opts hc.Options, addr string, cols, rows int) (PaneContent, error) {
		return fakeSourcePane(ws, addr), nil
	}
	tbSrc := w2.openSourceEntry(src, Ref{Group: "sp1", Entry: "tb1"}, "")
	if tbSrc == nil {
		t.Fatal("openSourceEntry returned nil")
	}
	w2.useSpace(spaceKey("", localSpaceID))
	w2.openSourceEntry(src, Ref{Group: "sp1", Entry: "tb1"}, "")
	if got, want := w2.curSpaceKey(), spSrc.Key; got != want {
		t.Fatalf("openSourceEntry reopen space = %q, want %q", got, want)
	}
	if w2.ActiveTab() != tbSrc {
		t.Fatal("openSourceEntry did not reactivate existing source tab")
	}
}

func TestPlainWSLAndWSLHerdrNamespaceIsolation(t *testing.T) {
	testStore(t)
	w := newWS(t)

	oldBridge := hcBridgePane
	t.Cleanup(func() { hcBridgePane = oldBridge })
	hcBridgePane = func(ws *Workspace, opts hc.Options, addr string, cols, rows int) (PaneContent, error) {
		return fakeSourcePane(ws, addr), nil
	}

	sub := &fakeHC{terms: []hc.Terminal{{Address: "t1", State: "live"}}}
	var mu sync.Mutex
	var docWrites int
	var killed []string
	var started int
	coreConn := &hc.Conn{
		RunFunc: func(ctx context.Context, p hc.RunParams) (hc.RunResult, error) {
			mu.Lock()
			defer mu.Unlock()
			started++
			term := hc.Terminal{Address: "t99", State: "live"}
			sub.terms = append(sub.terms, term)
			return hc.RunResult{Terminal: term}, nil
		},
		KillFunc: func(ctx context.Context, addr string) error {
			mu.Lock()
			defer mu.Unlock()
			killed = append(killed, addr)
			return nil
		},
		RmFunc: func(ctx context.Context, addr string) error {
			return nil
		},
		DocSetFunc: func(ctx context.Context, name, on string, val any, ver uint64) (uint64, error) {
			mu.Lock()
			defer mu.Unlock()
			docWrites++
			return ver + 1, nil
		},
	}
	t.Cleanup(func() { _ = coreConn.Close() })

	hs := newHerdrSource(hc.Options{Wsl: "Ubuntu"}, coreConn, sub)
	hs.name = "Ubuntu core"
	w.srcs.add(hs)

	// Plain WSL shell tab + herdr tab coexist cleanly inside the active workspace.
	plainTab := w.pushTabIn(&fakePane{title: "bash", cwd: "~"}, "ubuntu shell", w.curSpaceKey())
	if w.ActiveTab() != plainTab {
		t.Fatal("active tab is not plain WSL tab")
	}

	// Opening a new herdr tab calls herdr Start() into the active space without writing DocNameHerdr.
	w.newHerdrTabInCurrentSpace(hs.Key(), "")
	for i := 0; i < 100; i++ {
		w.drainWork()
		mu.Lock()
		st := started
		mu.Unlock()
		if st == 1 && len(w.Tabs) >= 3 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	w.drainWork()
	if started != 1 {
		t.Fatalf("newHerdrTabInCurrentSpace called herdr Start %d times, want 1", started)
	}

	herdrTabIdx := -1
	for idx, tb := range w.Tabs {
		if len(tb.Leaves()) > 0 && tb.Leaves()[0].Source == hs.Key() {
			herdrTabIdx = idx
			break
		}
	}
	if herdrTabIdx < 0 {
		t.Fatal("no herdr tab opened in active workspace")
	}
	herdrPane := w.Tabs[herdrTabIdx].Leaves()[0]
	w.CloseTab(herdrTabIdx)
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		done := len(killed) > 0
		mu.Unlock()
		if done {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	gotKilled := append([]string(nil), killed...)
	gotWrites := docWrites
	mu.Unlock()
	if len(gotKilled) == 0 || gotWrites != 0 {
		t.Fatalf("closing herdr tab under Plan A: killed=%v docWrites=%d (want kill & 0 docWrites)", gotKilled, gotWrites)
	}

	// Offline herdr pane redials when selected/clicked via maybeRedialLeafSource.
	hs.offline()
	oldResolve, oldDial := hcResolve, hcDial
	t.Cleanup(func() { hcResolve, hcDial = oldResolve, oldDial })
	stubBundled(t, "", "")
	dialed := 0
	hcDial = func(ctx context.Context, opts hc.Options) (*hc.Conn, hcSource, error) {
		dialed++
		return nil, nil, errors.New("offline")
	}
	w.maybeRedialLeafSource(herdrPane)
	for i := 0; i < 100 && dialed == 0; i++ {
		w.drainWork()
		time.Sleep(5 * time.Millisecond)
	}
	w.drainWork()
	if dialed != 1 {
		t.Fatalf("maybeRedialLeafSource on offline herdr leaf dialed %d times, want 1", dialed)
	}
}

func TestTabOperationsRespectSpaceBoundaries(t *testing.T) {
	testStore(t)
	w := newWS(t) // Tabs[0] in /main
	sp2 := w.addOwnSpace("", "space2")
	t2 := w.pushTabIn(&fakePane{title: "s2-a"}, "s2-a", sp2.Key)
	t3 := w.pushTabIn(&fakePane{title: "s2-b"}, "s2-b", sp2.Key)
	t1b := w.pushTabIn(&fakePane{title: "m-b"}, "m-b", spaceKey("", localSpaceID))

	// Stay in /main and CloseTabsRight(0): must close m-b, NOT s2-a or s2-b.
	w.useSpace(spaceKey("", localSpaceID))
	w.Activate(0)
	w.CloseTabsRight(0)
	if indexOfTab(w.Tabs, t1b) >= 0 {
		t.Fatal("CloseTabsRight did not close right-hand tab in same space")
	}
	if indexOfTab(w.Tabs, t2) < 0 || indexOfTab(w.Tabs, t3) < 0 {
		t.Fatal("CloseTabsRight closed tabs belonging to another space")
	}

	// Re-add a second local tab at index after space2 tabs to verify ActivateDelta/ActivateLast/tab:N/MoveActive.
	t1c := w.pushTabIn(&fakePane{title: "m-c"}, "m-c", spaceKey("", localSpaceID))
	w.Activate(0)
	w.ActivateDelta(1)
	if w.ActiveTab() != t1c || w.curSpaceKey() != spaceKey("", localSpaceID) {
		t.Fatalf("ActivateDelta(1) landed on tab=%v space=%q, want m-c in /main", w.ActiveTab(), w.curSpaceKey())
	}
	w.Activate(0)
	w.ActivateLast()
	if w.ActiveTab() != t1c || w.curSpaceKey() != spaceKey("", localSpaceID) {
		t.Fatalf("ActivateLast landed on tab=%v space=%q", w.ActiveTab(), w.curSpaceKey())
	}

	// Run("tab:2") when in space2 selects space2's 2nd tab (t3), not raw w.Tabs[1].
	w.useSpace(sp2.Key)
	w.Run("tab:2")
	if w.ActiveTab() != t3 || w.curSpaceKey() != sp2.Key {
		t.Fatalf("Run(tab:2) landed on %v in %q, want t3 in %q", w.ActiveTab(), w.curSpaceKey(), sp2.Key)
	}

	// MoveActive(-1) in space2 swaps t3 with t2 instead of shifting past space2's boundary.
	w.MoveActive(-1)
	vis := w.spaceTabs(sp2.Key)
	if len(vis) != 2 || w.Tabs[vis[0]] != t3 || w.Tabs[vis[1]] != t2 {
		t.Fatalf("MoveActive(-1) reordered space2 to %+v", vis)
	}

	// useSpace remembers each space's last active tab and resets tabScroll.
	w.useSpace(spaceKey("", localSpaceID))
	w.Activate(indexOfTab(w.Tabs, t1c))
	w.tabScroll = 3
	w.useSpace(sp2.Key)
	if w.tabScroll != 0 {
		t.Fatalf("useSpace did not reset tabScroll, got %d", w.tabScroll)
	}
	w.useSpace(spaceKey("", localSpaceID))
	if w.ActiveTab() != t1c {
		t.Fatalf("useSpace forgot last active tab in /main: got %v, want m-c", w.ActiveTab())
	}
}

func TestClosingLastSSHFloorTabFallsBackToLocalWithActiveTab(t *testing.T) {
	testStore(t)
	w := newWS(t) // local tab at 0
	sshTab := w.pushTabIn(&fakePane{title: "ssh"}, "box", spaceKey("ssh:box", localSpaceID))
	idx := indexOfTab(w.Tabs, sshTab)
	w.Activate(idx)

	w.CloseTab(idx)
	if len(w.Tabs) != 1 {
		t.Fatalf("Tabs len = %d, want 1", len(w.Tabs))
	}
	if w.Active < 0 || w.ActiveTab() != w.Tabs[0] {
		t.Fatalf("after closing last ssh tab, Active = %d, space = %q", w.Active, w.curSpaceKey())
	}
	if got := w.curSpaceKey(); got != spaceKey("", localSpaceID) {
		t.Fatalf("after closing last ssh tab, space = %q, want /main", got)
	}
}

func TestReopenClosedSessionPreservesSpace(t *testing.T) {
	testStore(t)
	w := newWS(t)
	sp2 := w.addOwnSpace("", "ops")
	tab := w.pushTabIn(&fakePane{title: "one", cwd: `C:\ops`}, "ops-tab", sp2.Key)
	idx := indexOfTab(w.Tabs, tab)
	w.CloseTab(idx)

	w.useSpace(spaceKey("", localSpaceID))
	w.ReopenClosedSession()
	if got := w.curSpaceKey(); got != sp2.Key {
		t.Fatalf("reopened tab space = %q, want %q", got, sp2.Key)
	}
	if at := w.ActiveTab(); at == nil || w.tabSpace(at) != sp2.Key {
		t.Fatalf("reopened active tab space = %v, want %q", at, sp2.Key)
	}
}

func TestHiddenSpaceStripBoundsClearedOnSpaceSwitch(t *testing.T) {
	testStore(t)
	w := newWS(t)
	t0 := w.Tabs[0]
	t0.stripBounds = ui.Rect{X: 10, Y: 10, W: 120, H: 28}
	sp2 := w.addOwnSpace("", "second")
	w.pushTabIn(&fakePane{title: "two"}, "two", sp2.Key)
	w.useSpace(sp2.Key)

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1000, 600)
	tt.Frame()
	if got := w.tabUnder(20, 15); got != nil {
		t.Fatalf("tabUnder hit stale stripBounds from hidden space: %+v", got.Title())
	}
	if t0.stripBounds.W != 0 {
		t.Fatalf("hidden tab retained stale stripBounds = %+v", t0.stripBounds)
	}
}

func TestHCTakesMatchesSourceMachineNamespace(t *testing.T) {
	testStore(t)
	w := newWS(t)

	// Under Workspace-First, hcTakes allows mixed-machine splits everywhere.
	localSrc := newHerdrSource(hc.Options{}, nil, &fakeHC{})
	w.srcs.add(localSrc)
	localTarget := &Tab{Space: w.curSpaceKey()}
	if !w.hcTakes(localTarget, &fakePane{hc: "t5"}) {
		t.Fatal("hcTakes rejected local core terminal")
	}
	if !w.hcTakes(localTarget, &fakePane{hc: "other/t5"}) {
		t.Fatal("hcTakes rejected foreign machine terminal in Workspace-First mode")
	}

	// WSL core (src.machine == "", key == "wsl:Ubuntu")
	wslSrc := newHerdrSource(hc.Options{Wsl: "Ubuntu"}, nil, &fakeHC{})
	w.srcs.add(wslSrc)
	wslTarget := &Tab{Space: spaceKey(wslSrc.Key(), "sp1")}
	if !w.hcTakes(wslTarget, &fakePane{hc: "t7"}) {
		t.Fatal("hcTakes rejected wsl core terminal into wsl core space")
	}

	// SSH hop with explicit machine name (src.machine == "prod", key == "prod")
	sshSrc := newHerdrSource(hc.Options{Via: "me@box", Machine: "prod"}, nil, &fakeHC{})
	w.srcs.add(sshSrc)
	sshTarget := &Tab{Space: spaceKey(sshSrc.Key(), "sp1")}
	if !w.hcTakes(sshTarget, &fakePane{hc: "prod/t2"}) {
		t.Fatal("hcTakes rejected machine terminal into ssh core space")
	}
}

func TestJumpToTermEntersActualSpace(t *testing.T) {
	testStore(t)
	w := newWS(t)
	oldBridge := hcBridgePane
	t.Cleanup(func() { hcBridgePane = oldBridge })
	hcBridgePane = func(ws *Workspace, opts hc.Options, addr string, cols, rows int) (PaneContent, error) {
		return fakeSourcePane(ws, addr), nil
	}

	src := newHerdrSource(hc.Options{Machine: "box-01"}, nil, &fakeHC{terms: hcTerms()})
	w.srcs.add(src)
	sp2 := w.addOwnSpace("", "second")
	tb2 := w.openSpecAsTab(src, &PaneSpec{Source: src.Key(), Term: "t3"}, "t3")
	tb2.Space = sp2.Key
	w.useSpace(spaceKey("", localSpaceID))

	w.jumpToTerm(src, "t3")
	if got, want := w.curSpaceKey(), sp2.Key; got != want {
		t.Fatalf("jumpToTerm landed on %q, want %q", got, want)
	}
	if got := hcPaneAddr(w.ActiveTab().Focused.Leaf); got != "t3" {
		t.Fatalf("jumpToTerm focused pane = %q, want t3", got)
	}
}

func TestHerdrSourceDisconnectAutoReconnectAndReconcile(t *testing.T) {
	testStore(t)
	w := newWS(t)
	stubBundled(t, "", "")
	stubDeploy(t, false, nil)

	oldDelays := hcAutoReconnectDelays
	hcAutoReconnectDelays = []time.Duration{10 * time.Millisecond, 20 * time.Millisecond}
	t.Cleanup(func() { hcAutoReconnectDelays = oldDelays })

	oldDial, oldBridge, oldRead := hcDial, hcBridgePane, hcReadPane
	t.Cleanup(func() { hcDial, hcBridgePane, hcReadPane = oldDial, oldBridge, oldRead })

	var attached atomic.Int32
	hcBridgePane = func(ws *Workspace, opts hc.Options, addr string, cols, rows int) (PaneContent, error) {
		attached.Add(1)
		return fakeSourcePane(ws, addr), nil
	}
	hcReadPane = func(ws *Workspace, opts hc.Options, addr string) (PaneContent, error) {
		return fakeSourcePane(ws, "read "+addr), nil
	}

	docBytes, _ := json.Marshal(hc.Layout{Spaces: []hc.Space{{
		ID:   "sp1",
		Name: "main",
		Tabs: []hc.LayoutTab{{ID: "tb1", Name: "one", Root: box("t1")}},
	}}})

	c1 := &hc.Conn{
		DocGetFunc: func(ctx context.Context, name, on string) (hc.Doc, error) {
			return hc.Doc{Version: 1, Value: docBytes}, nil
		},
	}
	c2 := &hc.Conn{
		DocGetFunc: func(ctx context.Context, name, on string) (hc.Doc, error) {
			return hc.Doc{Version: 2, Value: docBytes}, nil
		},
	}
	t.Cleanup(func() {
		_ = c1.Close()
		_ = c2.Close()
	})

	sub1 := &fakeHC{terms: []hc.Terminal{{Address: "t1", State: "live"}}}
	sub2 := &fakeHC{terms: []hc.Terminal{{Address: "t1", State: "live"}}}

	var dialCount atomic.Int32
	hcDial = func(ctx context.Context, opts hc.Options) (*hc.Conn, hcSource, error) {
		n := dialCount.Add(1)
		switch n {
		case 1:
			return c1, sub1, nil
		case 2:
			return nil, nil, errors.New("hc starting")
		default:
			return c2, sub2, nil
		}
	}

	opts := hc.Options{Via: "me@box"}
	w.hcDialSource(opts, "box")
	for i := 0; i < 200 && dialCount.Load() < 1; i++ {
		w.drainWork()
		time.Sleep(5 * time.Millisecond)
	}
	w.drainWork()

	src, ok := w.srcs.get("me@box").(*herdrSource)
	if !ok || src.Status() != SourceOnline {
		t.Fatalf("initial connect failed: src=%v", w.srcs.get("me@box"))
	}
	if len(w.Tabs) == 0 || hcPaneAddr(w.ActiveTab().Focused.Leaf) != "t1" {
		t.Fatal("initial space tab did not open")
	}
	pane1 := w.ActiveTab().Focused.Leaf.(*fakePane)

	// Simulate remote hc disconnect + attach process exit while offline:
	// sourcePaneLost must NOT trigger reattach while offline.
	attachedBefore := attached.Load()
	_ = c1.Close()
	for i := 0; i < 100 && src.Status() != SourceOffline; i++ {
		w.drainWork()
		time.Sleep(5 * time.Millisecond)
	}
	pane1.exit()
	w.drainWork()
	time.Sleep(hcHealDelay + 20*time.Millisecond)
	w.drainWork()
	if got := attached.Load(); got != attachedBefore {
		t.Fatalf("sourcePaneLost reattached while source offline: attached %d -> %d", attachedBefore, got)
	}

	// Wait for auto-reconnect #1 (fails -> stays SourceOffline because everConnected=true)
	// and auto-reconnect #2 (succeeds with c2, reconciles dead pane1 -> reattached t1!).
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && (dialCount.Load() < 3 || src.Status() != SourceOnline || w.ActiveTab().Focused.Leaf == pane1) {
		w.drainWork()
		time.Sleep(10 * time.Millisecond)
	}
	w.drainWork()
	if dialCount.Load() != 3 || src.Status() != SourceOnline {
		t.Fatalf("auto-reconnect did not recover: dialCount=%d status=%v err=%q", dialCount.Load(), src.Status(), w.srcErr)
	}
	if w.srcs.get("me@box") != src {
		t.Fatal("failed reconnect replaced or dropped everConnected source")
	}
	if w.ActiveTab().Focused.Leaf == pane1 || w.ActiveTab().Focused.Leaf.Exited() {
		t.Fatal("reconcileSourcePanes did not reattach live pane after reconnect")
	}
}

func TestRestoreSourceFailureKeepsOfflineAndPreservesHeldTabs(t *testing.T) {
	testStore(t)
	statePath := filepath.Join(t.TempDir(), "workspace.json")
	t.Setenv("GOTTA_STATE", statePath)
	stubBundled(t, "", "")

	oldDial := hcDial
	t.Cleanup(func() { hcDial = oldDial })
	hcDial = func(ctx context.Context, opts hc.Options) (*hc.Conn, hcSource, error) {
		return nil, nil, errors.New("connection refused")
	}

	w := newWS(t)
	st := &WinState{
		Sources: []SourceState{{Key: "me@box", Via: "me@box"}},
		Tabs: []TabState{{
			Rename: "remote",
			Space:  "me@box/sp1",
			Root:   &NodeState{Source: "me@box", Term: "t1"},
		}},
	}
	w.Apply(st)
	for i := 0; i < 100 && w.srcErr == ""; i++ {
		w.drainWork()
		time.Sleep(5 * time.Millisecond)
	}
	w.drainWork()

	src, ok := w.srcs.get("me@box").(*herdrSource)
	if !ok {
		t.Fatal("failed restoreSource dropped source from w.srcs")
	}
	if src.Status() != SourceOffline {
		t.Fatalf("failed restoreSource status = %v, want SourceOffline", src.Status())
	}
	if len(w.held) != 1 {
		t.Fatalf("held tabs = %d, want 1", len(w.held))
	}

	if err := SaveWindows(nil, []*Workspace{w}); err != nil {
		t.Fatal(err)
	}
	saved := Load()
	if saved == nil || len(saved.Tabs) < 2 {
		t.Fatalf("SaveWindows dropped held tab: %+v", saved)
	}
	foundHeld := false
	for _, ts := range saved.Tabs {
		if ts.Space == spaceKey("", localSpaceID) && ts.Root != nil && ts.Root.Source == "me@box" && ts.Root.Term == "t1" {
			foundHeld = true
		}
	}
	if !foundHeld {
		t.Fatalf("saved Tabs missing held remote tab: %+v", saved.Tabs)
	}
}

func TestPrefixedDocWritesKeepQualifiedLayoutInMemory(t *testing.T) {
	var sent hc.Layout
	c := &hc.Conn{
		DocSetFunc: func(ctx context.Context, name, on string, val any, ver uint64) (uint64, error) {
			b, _ := json.Marshal(val)
			_ = json.Unmarshal(b, &sent)
			return ver + 1, nil
		},
	}
	src := newHerdrSource(hc.Options{Machine: "box-01"}, c, &fakeHC{})
	src.layout = hc.Layout{Spaces: []hc.Space{{
		ID:   "sp1",
		Tabs: []hc.LayoutTab{{ID: "tb1", Root: box("box-01/t1")}},
	}}}

	if _, err := src.AddTabDoc("sp1", box("box-01/t2")); err != nil {
		t.Fatal(err)
	}
	if got := sent.Spaces[0].Tabs[0].Root.Content.Terminal; got != "t1" {
		t.Fatalf("DocSet payload was not localized: got %q, want t1", got)
	}
	if got := src.layoutOf().Spaces[0].Tabs[0].Root.Content.Terminal; got != "box-01/t1" {
		t.Fatalf("in-memory layout lost prefix after AddTabDoc: got %q", got)
	}
	if got := src.layoutOf().Spaces[0].Tabs[1].Root.Content.Terminal; got != "box-01/t2" {
		t.Fatalf("in-memory layout lost prefix on new tab: got %q", got)
	}
	if _, err := src.AddSpaceDoc("extra"); err != nil {
		t.Fatal(err)
	}
	if got := src.layoutOf().Spaces[0].Tabs[0].Root.Content.Terminal; got != "box-01/t1" {
		t.Fatalf("in-memory layout lost prefix after AddSpaceDoc: got %q", got)
	}
}

func TestHealSourcePaneDoesNotLoopOnImmediateSecondExit(t *testing.T) {
	w, src := newSourceFixture(t)
	tb := w.openSourceEntry(src, Ref{Group: "sp1", Entry: "tb1"}, "")
	if tb == nil {
		t.Fatal("openSourceEntry failed")
	}
	oldHealDelay := hcHealDelay
	hcHealDelay = 5 * time.Millisecond
	t.Cleanup(func() { hcHealDelay = oldHealDelay })

	reattaches := 0
	hcBridgePane = func(ws *Workspace, opts hc.Options, addr string, cols, rows int) (PaneContent, error) {
		reattaches++
		return fakeSourcePane(ws, addr), nil
	}

	first := tb.Focused.Leaf.(*fakePane)
	first.exit()
	for i := 0; i < 100 && reattaches < 1; i++ {
		w.drainWork()
		time.Sleep(5 * time.Millisecond)
	}
	w.drainWork()
	if reattaches != 1 {
		t.Fatalf("first exit reattach count = %d, want 1", reattaches)
	}

	// Second immediate exit on the same node must not loop forever.
	second := tb.Focused.Leaf.(*fakePane)
	second.exit()
	w.drainWork()
	time.Sleep(30 * time.Millisecond)
	w.drainWork()
	if reattaches != 1 {
		t.Fatalf("second exit triggered repeat reattach: count = %d, want 1", reattaches)
	}
	if !strings.Contains(hcPaneAddr(tb.Focused.Leaf), "t1") {
		t.Fatalf("pane address lost: %q", hcPaneAddr(tb.Focused.Leaf))
	}
}

func TestEmptyNormalSpacesDisappearFromSidebarAndSwitchOnClose(t *testing.T) {
	testStore(t)
	w := newWS(t) // Tabs[0] in /main

	// Create custom space "staging" and open a tab in it; switch back to /main, then close /main's tab.
	ops := w.addOwnSpace("", "staging")
	opsTab := w.pushTabIn(&fakePane{title: "shell-1", cwd: `C:\work_dir`}, "shell-1", ops.Key)
	w.useSpace(spaceKey("", localSpaceID))

	// While both have tabs, both appear in the navigator.
	tt := frameOutline(w)
	tt.Frame()
	if !tt.HasText("staging") || !tt.HasText(i18n.T("gotta.space.default")) {
		t.Fatalf("expected both /main and staging in sidebar: %v", tt.Texts())
	}

	// Closing the only tab in /main automatically switches to "staging", and /main hides from sidebar.
	w.CloseTab(indexOfTab(w.Tabs, w.Tabs[0]))
	if got := w.curSpaceKey(); got != ops.Key {
		t.Fatalf("after closing /main tab, space = %q, want %q", got, ops.Key)
	}
	if w.ActiveTab() != opsTab {
		t.Fatalf("active tab = %v, want shell-1", w.ActiveTab())
	}
	tt.Frame()
	if tt.HasText(i18n.T("gotta.space.default")) {
		t.Fatalf("empty /main remained visible in sidebar: %v", tt.Texts())
	}

	// With another custom space "extra", closing the last staging tab switches to extra and prunes staging.
	extra := w.addOwnSpace("", "extra")
	extraTab := w.pushTabIn(&fakePane{title: "extra-shell", cwd: "~"}, "extra-shell", extra.Key)
	w.useSpace(ops.Key)
	w.CloseTab(indexOfTab(w.Tabs, opsTab))
	if got, want := w.curSpaceKey(), extra.Key; got != want {
		t.Fatalf("after closing last staging tab, space = %q, want %q", got, want)
	}
	if w.ActiveTab() != extraTab {
		t.Fatal("active tab did not land in extra")
	}
	if _, ok := w.findOwnSpace(ops.Key); ok {
		t.Fatal("empty custom space staging was not pruned from w.own after closing its last tab")
	}
	tt.Frame()
	if tt.HasText("staging") {
		t.Fatalf("empty staging still visible in sidebar: %v", tt.Texts())
	}

	// Ctrl+Shift+T restores both the pruned custom space "staging" and its tab.
	w.ReopenClosedSession()
	if got := w.curSpaceKey(); got != ops.Key {
		t.Fatalf("reopened space = %q, want %q", got, ops.Key)
	}
	if _, ok := w.findOwnSpace(ops.Key); !ok {
		t.Fatal("ReopenClosedSession did not restore pruned own space")
	}

	// Dragging the last tab out of "staging" onto /main also prunes "staging".
	w.pushTabIn(&fakePane{title: "local2", cwd: `C:\`}, "local2", spaceKey("", localSpaceID))
	opsTabs := w.spaceTabs(ops.Key)
	if len(opsTabs) != 1 {
		t.Fatalf("opsTabs = %v, want 1", opsTabs)
	}
	w.dropTabOnSpace(opsTabs[0], normalDefaultSpace(""))
	if _, ok := w.findOwnSpace(ops.Key); ok {
		t.Fatal("dropTabOnSpace left emptied own space in w.own")
	}
	tt.Frame()
	if tt.HasText("staging") {
		t.Fatalf("emptied staging remained visible after drag: %v", tt.Texts())
	}
}

func TestHerdrEmptySpaceHidesWhileRemoteDocTabsStayVisible(t *testing.T) {
	testStore(t)
	w := newWS(t)

	// Under Plan A, the Connections tray shows all registered herdr sources
	// (online or offline) and surfaces unmounted live terminals as background orphans.
	sub := &fakeHC{terms: []hc.Terminal{{Address: "box-01/t1", State: "live"}}}
	src := newHerdrSource(hc.Options{Machine: "box-01"}, &hc.Conn{}, sub)
	w.srcs.add(src)

	sub2 := &fakeHC{}
	src2 := newHerdrSource(hc.Options{Via: "me@box"}, &hc.Conn{}, sub2)
	src2.name = "empty-box"
	w.srcs.add(src2)

	tt := frameOutline(w)
	tt.Frame()
	if !tt.HasText("box-01") || !tt.HasText("empty-box") {
		t.Fatalf("Connections tray should list both sources: %v", tt.Texts())
	}
	if len(w.unmountedSourceTerms(src)) != 1 {
		t.Fatalf("unmountedSourceTerms = %d, want 1 orphan", len(w.unmountedSourceTerms(src)))
	}
	src2.offline()
	tt.Frame()
	if !tt.HasText("empty-box") {
		t.Fatalf("offline source disappeared from Connections tray: %v", tt.Texts())
	}
}

func TestCreateUserSpaceOpensDefaultTab(t *testing.T) {
	testStore(t)
	w := newWS(t)

	// Space creation opens a default tab inside the new Workspace-First group immediately.
	w.createUserSpace("", false, "dev")
	if w.curSpace().Name != "dev" {
		t.Fatalf("curSpace = %+v, want dev", w.curSpace())
	}
	devKey := w.curSpaceKey()
	if got := len(w.spaceTabs(devKey)); got != 1 {
		t.Fatalf("createUserSpace opened %d tabs in dev, want 1", got)
	}
	tt := frameOutline(w)
	tt.Frame()
	if !tt.HasText("dev") {
		t.Fatalf("newly created space dev missing from sidebar: %v", tt.Texts())
	}

	// Mixing a herdr split directly inside the user-created space keeps sp.Source == "".
	oldBridge := hcBridgePane
	t.Cleanup(func() { hcBridgePane = oldBridge })
	hcBridgePane = func(ws *Workspace, opts hc.Options, addr string, cols, rows int) (PaneContent, error) {
		return fakeSourcePane(ws, addr), nil
	}
	sub := &fakeHC{}
	var started int
	conn := &hc.Conn{
		RunFunc: func(ctx context.Context, p hc.RunParams) (hc.RunResult, error) {
			started++
			term := hc.Terminal{Address: "t88", State: "live"}
			sub.terms = append(sub.terms, term)
			return hc.RunResult{Terminal: term}, nil
		},
	}
	hs := newHerdrSource(hc.Options{Via: "me@box"}, conn, sub)
	w.srcs.add(hs)

	if err := w.SplitHerdrNew(DirH, hs.Key()); err != nil {
		t.Fatalf("SplitHerdrNew failed: %v", err)
	}
	untilReal(t, "herdr split leaf to land in dev tab", func() bool {
		w.drainWork()
		return w.ActiveTab().LeafCount() == 2
	})
	if started != 1 {
		t.Fatalf("SplitHerdrNew called Start %d times, want 1", started)
	}
	if w.curSpace().Source != "" || w.curSpace().Name != "dev" {
		t.Fatalf("curSpace = %+v, want unbound Workspace-First space dev", w.curSpace())
	}
}

func TestAutoReconnectNoAutoStartDropsStoppedUnusedSource(t *testing.T) {
	testStore(t)
	w := newWS(t)
	stubBundled(t, "", "")
	stubDeploy(t, false, nil)

	oldDelays := hcAutoReconnectDelays
	hcAutoReconnectDelays = []time.Duration{10 * time.Millisecond, 20 * time.Millisecond}
	t.Cleanup(func() { hcAutoReconnectDelays = oldDelays })

	oldDial, oldBridge := hcDial, hcBridgePane
	t.Cleanup(func() { hcDial, hcBridgePane = oldDial, oldBridge })
	hcBridgePane = func(ws *Workspace, opts hc.Options, addr string, cols, rows int) (PaneContent, error) {
		return fakeSourcePane(ws, addr), nil
	}

	c1 := &hc.Conn{
		KillFunc: func(context.Context, string) error { return nil },
		RmFunc:   func(context.Context, string) error { return nil },
	}
	t.Cleanup(func() { _ = c1.Close() })
	sub1 := &fakeHC{terms: []hc.Terminal{{Address: "t1", State: "live"}}}

	var dialCount atomic.Int32
	var reconnectNoAutoStart atomic.Bool
	hcDial = func(ctx context.Context, opts hc.Options) (*hc.Conn, hcSource, error) {
		if dialCount.Add(1) == 1 {
			return c1, sub1, nil
		}
		reconnectNoAutoStart.Store(opts.NoAutoStart)
		return nil, nil, hc.ErrServerStopped
	}

	opts := hc.Options{Via: "dgx-head"}
	w.hcDialSource(opts, "dgx-head")
	untilReal(t, "dgx-head initial connect", func() bool {
		w.drainWork()
		return dialCount.Load() >= 1 && len(w.Tabs) >= 2
	})

	// Close the only remote tab so dgx-head has no mounted panes or held tabs.
	w.CloseTab(1)
	if w.hasPaneForSource("dgx-head") {
		t.Fatal("expected no mounted pane for dgx-head after CloseTab")
	}

	_ = c1.Close()
	untilReal(t, "auto-reconnect drops stopped unused source", func() bool {
		w.drainWork()
		return dialCount.Load() >= 2 && w.srcs.get("dgx-head") == nil
	})
	time.Sleep(40 * time.Millisecond)
	w.drainWork()

	if !reconnectNoAutoStart.Load() {
		t.Fatal("background auto-reconnect did not set Options.NoAutoStart")
	}
	if dialCount.Load() != 2 {
		t.Fatalf("dialCount = %d, want 2 (stopped server should not retry)", dialCount.Load())
	}
	if w.srcs.get("dgx-head") != nil {
		t.Fatal("stopped unused source was not dropped from w.srcs")
	}
	if w.srcErr != "" {
		t.Fatalf("w.srcErr = %q, want empty after dropping unused stopped source", w.srcErr)
	}
}

func TestAutoReconnectNoAutoStartKeepsOfflineWhenPaneMounted(t *testing.T) {
	testStore(t)
	w := newWS(t)
	stubBundled(t, "", "")
	stubDeploy(t, false, nil)

	oldDelays := hcAutoReconnectDelays
	hcAutoReconnectDelays = []time.Duration{10 * time.Millisecond, 20 * time.Millisecond}
	t.Cleanup(func() { hcAutoReconnectDelays = oldDelays })

	oldDial, oldBridge := hcDial, hcBridgePane
	t.Cleanup(func() { hcDial, hcBridgePane = oldDial, oldBridge })
	hcBridgePane = func(ws *Workspace, opts hc.Options, addr string, cols, rows int) (PaneContent, error) {
		return fakeSourcePane(ws, addr), nil
	}

	c1 := &hc.Conn{}
	t.Cleanup(func() { _ = c1.Close() })
	sub1 := &fakeHC{terms: []hc.Terminal{{Address: "t1", State: "live"}}}

	var dialCount atomic.Int32
	var reconnectNoAutoStart atomic.Bool
	hcDial = func(ctx context.Context, opts hc.Options) (*hc.Conn, hcSource, error) {
		if dialCount.Add(1) == 1 {
			return c1, sub1, nil
		}
		reconnectNoAutoStart.Store(opts.NoAutoStart)
		return nil, nil, errors.New("EOF (hc server is not running)")
	}

	opts := hc.Options{Via: "dgx-head"}
	w.hcDialSource(opts, "dgx-head")
	untilReal(t, "dgx-head initial connect with mounted tab", func() bool {
		w.drainWork()
		return dialCount.Load() >= 1 && w.hasPaneForSource("dgx-head")
	})

	src, _ := w.srcs.get("dgx-head").(*herdrSource)
	if src == nil {
		t.Fatal("missing source dgx-head")
	}

	_ = c1.Close()
	untilReal(t, "auto-reconnect stops retrying when pane mounted", func() bool {
		w.drainWork()
		return dialCount.Load() >= 2 && strings.Contains(w.srcErr, "hc server is not running")
	})
	time.Sleep(40 * time.Millisecond)
	w.drainWork()

	if !reconnectNoAutoStart.Load() {
		t.Fatal("background auto-reconnect did not set Options.NoAutoStart")
	}
	if dialCount.Load() != 2 {
		t.Fatalf("dialCount = %d, want 2 (stopped server must not keep retrying)", dialCount.Load())
	}
	if w.srcs.get("dgx-head") != src || src.Status() != SourceOffline {
		t.Fatalf("expected source to stay SourceOffline with mounted pane; got src=%v status=%v", w.srcs.get("dgx-head"), src.Status())
	}
}
