package workspace

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentrules"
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
}
