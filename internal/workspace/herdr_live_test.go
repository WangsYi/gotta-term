package workspace

import (
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/herdr"
)

// herdrFixture builds a workspace with one mirrored tab and a client
// whose commands are recorded instead of sent.
type herdrFixture struct {
	w   *Workspace
	tab *Tab
	hu  *herdrUI
	mu  sync.Mutex
	ran []string
	cur *herdr.Snapshot // what api snapshot answers with
}

func newHerdrFixture(t *testing.T, snap *herdr.Snapshot) *herdrFixture {
	t.Helper()
	testStore(t)
	f := &herdrFixture{w: newWS(t), cur: snap}
	c := &herdr.Client{Host: "ubuntu-vm", Bin: "/home/dev/.local/bin/herdr",
		ExecFunc: func(host, cmd string) (string, error) {
			f.mu.Lock()
			f.ran = append(f.ran, cmd)
			cur := f.cur
			f.mu.Unlock()
			if strings.Contains(cmd, "'snapshot'") && cur != nil {
				body, err := json.Marshal(map[string]any{"result": map[string]any{"snapshot": cur}})
				if err != nil {
					return "{}", nil
				}
				return string(body), nil
			}
			return "{}", nil
		}}

	oldFetch, oldPane, oldWatch := herdrFetch, herdrBridgePane, herdrWatch
	t.Cleanup(func() { herdrFetch, herdrBridgePane, herdrWatch = oldFetch, oldPane, oldWatch })
	herdrFetch = func(host, name string) (*herdr.Client, *herdr.Snapshot, error) { return c, snap, nil }
	herdrBridgePane = func(w *Workspace, c *herdr.Client, paneID string) (PaneContent, error) {
		return &fakePane{title: paneID}, nil
	}
	herdrWatch = func(*herdr.Client, time.Duration, func(*herdr.Snapshot), func(error)) func() {
		return func() {}
	}
	if err := f.w.OpenHerdr("ubuntu-vm", ""); err != nil {
		t.Fatal(err)
	}
	f.tab = f.w.ActiveTab()
	f.hu = f.w.herdr
	return f
}

// setSnap changes what the next poll answers with.
func (f *herdrFixture) setSnap(s *herdr.Snapshot) {
	f.mu.Lock()
	f.cur = s
	f.mu.Unlock()
}

// plain drops the shell quoting so a test reads like the CLI it checks.
func plain(cmds []string) []string {
	out := make([]string, len(cmds))
	for i, c := range cmds {
		out[i] = strings.ReplaceAll(c, "'", "")
	}
	return out
}

func (f *herdrFixture) commands() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.ran...)
}

// waitCommands waits for a click's action to reach the client: the
// action runs off the UI thread so the window never blocks on ssh.
func (f *herdrFixture) waitCommands(t *testing.T, n int) []string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if got := f.commands(); len(got) >= n {
			return got
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d commands, got %v", n, f.commands())
	return nil
}

func twoWorkspaceSnap() *herdr.Snapshot {
	return &herdr.Snapshot{
		FocusedWorkspaceID: "w1",
		Workspaces: []herdr.WorkspaceRecord{
			{ID: "w1", Label: "demo", ActiveTabID: "w1:t1"},
			{ID: "w2", Label: "api", ActiveTabID: "w2:t1"},
		},
		Tabs: []herdr.TabRecord{
			{ID: "w1:t1", WorkspaceID: "w1", Label: "1"},
			{ID: "w2:t1", WorkspaceID: "w2", Label: "1"},
		},
		Panes: []herdr.PaneRecord{
			{ID: "w1:p1", TabID: "w1:t1", WorkspaceID: "w1"},
			{ID: "w2:p1", TabID: "w2:t1", WorkspaceID: "w2"},
		},
		Layouts: []herdr.LayoutRecord{
			{TabID: "w1:t1", Panes: []herdr.LayoutPane{{PaneID: "w1:p1"}}},
			{TabID: "w2:t1", Panes: []herdr.LayoutPane{{PaneID: "w2:p1"}}},
		},
	}
}

// A new tab on the server shows up in the navigator without restarting
// the panes the user is typing into.
func TestHerdrLiveSnapshotAddsATabInPlace(t *testing.T) {
	f := newHerdrFixture(t, twoWorkspaceSnap())
	leaf := f.tab.Root.Leaf

	next := twoWorkspaceSnap()
	next.Tabs = append(next.Tabs, herdr.TabRecord{ID: "w1:t2", WorkspaceID: "w1", Label: "logs"})
	next.Panes = append(next.Panes, herdr.PaneRecord{ID: "w1:p2", TabID: "w1:t2", WorkspaceID: "w1"})
	next.Layouts = append(next.Layouts, herdr.LayoutRecord{TabID: "w1:t2", Panes: []herdr.LayoutPane{{PaneID: "w1:p2"}}})
	f.w.herdrSync(f.hu, next)

	if f.tab.Root.Leaf != leaf {
		t.Fatal("a tab appearing rebuilt the panes")
	}
	tt := ui.NewTester(func(c *ui.Context) { f.w.View(c) }, 1100, 720)
	tt.Frame()
	if texts := strings.Join(tt.Texts(), "|"); !strings.Contains(texts, "logs") {
		t.Fatalf("navigator = %q", texts)
	}
}

// A pane that appears or vanishes does rebuild, and the panes it
// replaces are closed rather than left running.
func TestHerdrLiveSnapshotRebuildsOnShapeChange(t *testing.T) {
	f := newHerdrFixture(t, twoWorkspaceSnap())
	before := f.tab.Root.Leaf.(*fakePane)

	next := twoWorkspaceSnap()
	next.Layouts[0].Panes = append(next.Layouts[0].Panes, herdr.LayoutPane{PaneID: "w1:p2"})
	next.Panes = append(next.Panes, herdr.PaneRecord{ID: "w1:p2", TabID: "w1:t1", WorkspaceID: "w1"})
	f.w.herdrSync(f.hu, next)

	if n := len(f.tab.Leaves()); n != 2 {
		t.Fatalf("two panes did not split: %d leaves", n)
	}
	if !before.closed {
		t.Fatal("the replaced pane was left running")
	}
	if got := f.hu.ids[f.tab.Focused.Leaf]; got == "" {
		t.Fatal("the new pane has no server id")
	}
}

// blocked is the one state that means a person is waited on: the tab
// title and the bar say so, and the transition announces itself once.
func TestHerdrBlockedRaisesANotice(t *testing.T) {
	f := newHerdrFixture(t, twoWorkspaceSnap())
	if f.tab.Rename != "demo" {
		t.Fatalf("title = %q", f.tab.Rename)
	}

	blocked := twoWorkspaceSnap()
	blocked.Workspaces[1].AgentStatus = "blocked"
	f.w.herdrSync(f.hu, blocked)

	if f.hu.blocked != 1 {
		t.Fatalf("blocked count = %d", f.hu.blocked)
	}
	if !strings.Contains(f.hu.notice, "api") {
		t.Fatalf("notice = %q", f.hu.notice)
	}
	if !strings.HasPrefix(f.tab.Rename, "⚠") {
		t.Fatalf("title = %q, want a warning mark", f.tab.Rename)
	}
	// Still blocked on the next poll: no second announcement.
	first := f.hu.notice
	f.w.herdrSync(f.hu, blocked)
	if f.hu.notice != first {
		t.Fatalf("the notice was re-raised: %q", f.hu.notice)
	}
}

// Clicking the navigator's + asks the server for a workspace, and the
// new tab button asks for a tab in the selected one.
func TestHerdrBarButtonsCreateOnTheServer(t *testing.T) {
	f := newHerdrFixture(t, twoWorkspaceSnap())
	tt := ui.NewTester(func(c *ui.Context) { f.w.View(c) }, 1100, 720)
	tt.Frame()
	if err := tt.Click("+ ws"); err != nil {
		t.Fatalf("click new workspace: %v", err)
	}
	ran := plain(f.waitCommands(t, 1))
	if !strings.Contains(ran[0], "workspace create") {
		t.Fatalf("commands = %v", ran)
	}

	tt.Frame()
	if err := tt.Click("+ tab"); err != nil {
		t.Fatalf("click new tab: %v", err)
	}
	ran = plain(f.waitCommands(t, 3))
	if !strings.Contains(strings.Join(ran, " ; "), "tab create --workspace w1") {
		t.Fatalf("commands = %v", ran)
	}
}

// The pane menu of a mirrored tab splits and closes on the server.
func TestHerdrPaneMenuActsOnTheServer(t *testing.T) {
	f := newHerdrFixture(t, twoWorkspaceSnap())
	f.w.herdrSplitPane(f.hu.focusedPaneID(f.w), "right")
	ran := plain(f.waitCommands(t, 1))
	if !strings.Contains(ran[0], "pane split w1:p1 --direction right") {
		t.Fatalf("commands = %v", ran)
	}
}

// Switching workspace tells the server, so the host's "seen" state
// follows the user instead of showing work nobody has read.
func TestHerdrSwitchReportsFocus(t *testing.T) {
	f := newHerdrFixture(t, twoWorkspaceSnap())
	f.w.herdrSwitch("w2", "")
	ran := plain(f.waitCommands(t, 1))
	if !strings.Contains(ran[0], "workspace focus w2") {
		t.Fatalf("commands = %v", ran)
	}
}

// Closing the mirror tab stops the live stream: a watcher writing into
// a closed tab would outlive what it draws into.
func TestHerdrCloseTabStopsTheStream(t *testing.T) {
	f := newHerdrFixture(t, twoWorkspaceSnap())
	stopped := false
	f.hu.stop = func() { stopped = true }
	idx := f.w.Active
	f.w.CloseTab(idx)
	deadline := time.Now().Add(2 * time.Second)
	for !stopped && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !stopped {
		t.Fatal("the watcher outlived its tab")
	}
	if f.w.herdr != nil {
		t.Fatal("the closed tab kept the server view")
	}
}

// The server taking the selected workspace away must not leave the tab
// drawing panes that no longer exist.
func TestHerdrLiveSnapshotFollowsAClosedWorkspace(t *testing.T) {
	f := newHerdrFixture(t, twoWorkspaceSnap())
	shrunk := &herdr.Snapshot{
		FocusedWorkspaceID: "w2",
		Workspaces:         []herdr.WorkspaceRecord{{ID: "w2", Label: "api", ActiveTabID: "w2:t1"}},
		Tabs:               []herdr.TabRecord{{ID: "w2:t1", WorkspaceID: "w2", Label: "1"}},
		Panes:              []herdr.PaneRecord{{ID: "w2:p1", TabID: "w2:t1", WorkspaceID: "w2"}},
		Layouts:            []herdr.LayoutRecord{{TabID: "w2:t1", Panes: []herdr.LayoutPane{{PaneID: "w2:p1"}}}},
	}
	f.w.herdrSync(f.hu, shrunk)
	if f.hu.ws != "w2" || f.tab.Root.Leaf.Title() != "w2:p1" {
		t.Fatalf("ws=%q leaf=%q", f.hu.ws, f.tab.Root.Leaf.Title())
	}
	if f.tab.Rename != "api" {
		t.Fatalf("title = %q", f.tab.Rename)
	}
}

// A bridge that dies — dropped ssh, restarted server — is reattached
// from a fresh snapshot instead of closing the tab it was showing.
func TestHerdrHealsALostPane(t *testing.T) {
	old := herdrHealDelay
	herdrHealDelay = time.Millisecond
	t.Cleanup(func() { herdrHealDelay = old })

	f := newHerdrFixture(t, twoWorkspaceSnap())
	before := f.tab.Root.Leaf.(*fakePane)
	f.setSnap(twoWorkspaceSnap())

	f.w.post(func() { f.w.herdrPaneLost(f.tab, f.hu, before, "w1:p1") })
	waitFor(t, ui.NewTester(func(c *ui.Context) { f.w.View(c) }, 1100, 720), func() bool {
		return f.tab.Root.Leaf != PaneContent(before)
	}, "the lost pane to be rebuilt")

	if !slices.Contains(f.w.Tabs, f.tab) {
		t.Fatal("the healing closed the tab")
	}
	if got := f.tab.Root.Leaf.Title(); got != "w1:p1" {
		t.Fatalf("rebuilt pane = %q", got)
	}
}

// A pane this client closes itself is not a loss: switching workspace
// must not look like a reconnect.
func TestHerdrSwitchIsNotALoss(t *testing.T) {
	old := herdrHealDelay
	herdrHealDelay = time.Millisecond
	t.Cleanup(func() { herdrHealDelay = old })

	f := newHerdrFixture(t, twoWorkspaceSnap())
	f.w.herdrSwitch("w2", "")
	time.Sleep(20 * time.Millisecond)
	f.w.drainWork()
	if f.hu.err != "" {
		t.Fatalf("a switch reported a lost stream: %q", f.hu.err)
	}
	if f.w.herdr != f.hu || !slices.Contains(f.w.Tabs, f.tab) {
		t.Fatal("the switch disturbed the mirror")
	}
}
