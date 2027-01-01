package workspace

import (
	"bytes"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
	"gotta/internal/editorpane"
	"gotta/internal/i18n"
	"gotta/internal/session"
	"gotta/internal/termview"
)

func TestTabSplitPreservesDaemonMetaAndHandlesSSHAgentPane(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	demo := agentproto.NewDemoSession(agentproto.Snapshot{AgentID: "pi", State: agentproto.StateIdle})
	ap := NewAgentSessionPane(w, demo, LaunchAgentRequest{
		TargetID: "ssh:dgx-head",
		AgentID:  "pi",
		Cwd:      "/home/wangs/llm",
		Label:    "Pi",
	})
	tb := w.ActiveTab()
	tb.Root = &PaneNode{
		Leaf:          ap,
		TargetID:      "ssh:dgx-head",
		DaemonHost:    "dgx-head",
		DaemonAgentID: "ag-pi-1",
		DaemonLabel:   "Pi",
		DaemonCwd:     "/home/wangs/llm",
	}
	tb.Focused = tb.Root
	tb.Maxed = true

	// Splitting an SSH AgentSessionPane must open an SSH terminal (not local ConPTY),
	// clear Maxed, and move daemon metadata onto the old leaf (not the parent split node).
	if err := tb.Split(w, DirH, true); err != nil {
		t.Fatalf("Tab.Split on SSH AgentSessionPane failed: %v", err)
	}
	if tb.LeafCount() != 2 {
		t.Fatalf("leaves = %d, want 2", tb.LeafCount())
	}
	if tb.Maxed {
		t.Fatal("Tab.Split must clear Maxed")
	}
	if tb.Root.DaemonAgentID != "" || tb.Root.Ch[0].DaemonAgentID != "ag-pi-1" {
		t.Fatalf("daemon metadata did not move to old leaf: root=%q left=%q", tb.Root.DaemonAgentID, tb.Root.Ch[0].DaemonAgentID)
	}
	tp, ok := tb.Root.Ch[1].Leaf.(*termview.Pane)
	if !ok {
		t.Fatalf("expected new split leaf to be *termview.Pane, got %T", tb.Root.Ch[1].Leaf)
	}
	if tp.Sess.SSHHost != "dgx-head" {
		t.Fatalf("new split SSHHost = %q, want dgx-head", tp.Sess.SSHHost)
	}
	tp.Close()
}

func TestAgentActionBarReplacesHandoffWithSplitTerminal(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	demo := agentproto.NewDemoSession(agentproto.Snapshot{AgentID: "pi", State: agentproto.StateIdle})
	ap := NewAgentSessionPane(w, demo, LaunchAgentRequest{
		TargetID: "ssh:dgx-head",
		AgentID:  "pi",
		Cwd:      "/home/wangs/llm",
		Label:    "Pi",
	})
	tb := w.ActiveTab()
	tb.Root = &PaneNode{Leaf: ap, TargetID: "ssh:dgx-head"}
	tb.Focused = tb.Root

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1200, 720)
	tt.Frame()

	if tt.HasText(i18n.T("gotta.agent.handoff")) {
		t.Fatal("expected duplicate handoff button removed from pane action bar")
	}
	btnTip := i18n.T("gotta.agent.open_terminal_split")
	r, ok := tt.Find(btnTip)
	if !ok {
		t.Fatalf("missing split terminal button %q in %v", btnTip, tt.Texts())
	}
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	if tb.LeafCount() != 2 {
		t.Fatalf("expected clicking split terminal button to split current tab: leaves=%d", tb.LeafCount())
	}
	if tp, ok := tb.Focused.Leaf.(*termview.Pane); !ok || tp.Sess.SSHHost != "dgx-head" {
		t.Fatalf("expected SSH terminal split on dgx-head, got %T", tb.Focused.Leaf)
	} else {
		tp.Close()
	}
}

type fakePromptStream struct {
	pr     *io.PipeReader
	pw     *io.PipeWriter
	exited chan struct{}
	once   sync.Once
	mu     sync.Mutex
	in     bytes.Buffer
}

func newFakePromptStream() *fakePromptStream {
	pr, pw := io.Pipe()
	return &fakePromptStream{pr: pr, pw: pw, exited: make(chan struct{})}
}

func (f *fakePromptStream) Read(p []byte) (int, error)          { return f.pr.Read(p) }
func (f *fakePromptStream) Write(p []byte) (int, error)         { f.mu.Lock(); defer f.mu.Unlock(); return f.in.Write(p) }
func (f *fakePromptStream) Resize(cols, rows, width, height int) error { return nil }
func (f *fakePromptStream) Close() error {
	f.once.Do(func() {
		close(f.exited)
		_ = f.pw.Close()
		_ = f.pr.Close()
	})
	return nil
}
func (f *fakePromptStream) Exited() <-chan struct{} { return f.exited }
func (f *fakePromptStream) Pid() int                { return 0 }
func (f *fakePromptStream) written() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.in.String()
}

func TestSSHCDCommandAndIntegrateDoesNotSkipOnInitialCWD(t *testing.T) {
	if got := sshCDCommand(""); got != "" {
		t.Fatalf("empty cwd = %q, want empty", got)
	}
	if got := sshCDCommand("~"); got != "" {
		t.Fatalf("tilde cwd = %q, want empty", got)
	}
	if got := sshCDCommand("/home/wangs/llm"); got != "cd -- '/home/wangs/llm' 2>/dev/null;" {
		t.Fatalf("abs cwd = %q", got)
	}
	if got := sshCDCommand("~/work/it's"); got != `cd -- "$HOME/"'work/it'\''s' 2>/dev/null;` {
		t.Fatalf("home-rel cwd = %q", got)
	}

	fs := newFakePromptStream()
	defer fs.Close()
	sess, err := session.NewStream(fs, 120, 32)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	sess.SetInitialCWD("/home/wangs/llm")

	done := make(chan struct{})
	go func() {
		defer close(done)
		sshIntegrateIn(sess, sess.CWD(), "/home/wangs/llm", nil)
	}()

	_, _ = fs.pw.Write([]byte("wangs@dgx-1:~$ "))
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("sshIntegrateIn did not finish after prompt appeared")
	}
	if got := fs.written(); !strings.Contains(got, "cd -- '/home/wangs/llm' 2>/dev/null;") {
		t.Fatalf("expected sshIntegrateIn to inject cd command, got %q", got)
	}
}

func TestAddTabLikeAndSplitUseActiveProjectDir(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	demo := agentproto.NewDemoSession(agentproto.Snapshot{AgentID: "pi", State: agentproto.StateIdle, Cwd: "/home/wangs/llm"})
	ap := NewAgentSessionPane(w, demo, LaunchAgentRequest{
		TargetID: "ssh:dgx-head",
		AgentID:  "pi",
		Cwd:      "/home/wangs/llm",
		Label:    "Pi",
	})
	tb := w.ActiveTab()
	tb.Root = &PaneNode{
		Leaf:          ap,
		TargetID:      "ssh:dgx-head",
		DaemonHost:    "dgx-head",
		DaemonAgentID: "ag-pi-1",
		DaemonLabel:   "Pi",
		DaemonCwd:     "/home/wangs/llm",
	}
	tb.Focused = tb.Root

	if err := w.addTabLike(tb.Focused); err != nil {
		t.Fatalf("addTabLike failed: %v", err)
	}
	newTab := w.ActiveTab()
	tp, ok := newTab.Focused.Leaf.(*termview.Pane)
	if !ok {
		t.Fatalf("expected *termview.Pane, got %T", newTab.Focused.Leaf)
	}
	defer tp.Close()
	if tp.Sess.SSHHost != "dgx-head" {
		t.Fatalf("addTabLike SSHHost = %q, want dgx-head", tp.Sess.SSHHost)
	}
	if tp.CWD() != "/home/wangs/llm" {
		t.Fatalf("addTabLike CWD = %q, want /home/wangs/llm", tp.CWD())
	}

	// Non-terminal/editor leaf in a split tab inherits the project's target & directory.
	ed := editorpane.New(w.CurrentTheme())
	origTab := w.Tabs[0]
	origTab.Root = &PaneNode{
		Dir: DirH,
		Ch: [2]*PaneNode{
			{Leaf: ap, TargetID: "ssh:dgx-head", DaemonCwd: "/home/wangs/llm"},
			{Leaf: ed},
		},
	}
	origTab.Focused = origTab.Root.Ch[1]
	w.Activate(0)
	if err := origTab.Split(w, DirV, true); err != nil {
		t.Fatalf("Tab.Split from editor leaf failed: %v", err)
	}
	sp, ok := origTab.Focused.Leaf.(*termview.Pane)
	if !ok {
		t.Fatalf("expected split leaf *termview.Pane, got %T", origTab.Focused.Leaf)
	}
	defer sp.Close()
	if sp.Sess.SSHHost != "dgx-head" || sp.CWD() != "/home/wangs/llm" {
		t.Fatalf("split from editor leaf got host=%q cwd=%q, want dgx-head /home/wangs/llm", sp.Sess.SSHHost, sp.CWD())
	}
}

func TestRestartAgentSessionHeaderButtonAndSlashCommand(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	const sessFile = "/home/wangs/.pi/sessions/restart-test.jsonl"
	prior := []agentproto.Entry{
		{ID: "e1", Kind: agentproto.EntryUser, Text: "reload models.json"},
	}
	makePane := func() (*AgentSessionPane, *Tab) {
		demo := agentproto.NewDemoSession(agentproto.Snapshot{
			AgentID:       "pi",
			TargetID:      "ssh:dgx-head",
			Cwd:           "/home/wangs/llm",
			SessionID:     "sid-restart",
			SessionFile:   sessFile,
			State:         agentproto.StateIdle,
			ThinkingLevel: "high",
			Yolo:          true,
			Usage:         agentproto.Usage{Model: "nemochonk-nano"},
			Entries:       prior,
		})
		ap := NewAgentSessionPane(w, demo, LaunchAgentRequest{
			TargetID: "ssh:dgx-head",
			AgentID:  "pi",
			Cwd:      "/home/wangs/llm",
			Label:    "Pi",
		})
		ap.Prompt = "draft follow-up"
		tb := w.ActiveTab()
		tb.Root = &PaneNode{
			Leaf:          ap,
			TargetID:      "ssh:dgx-head",
			DaemonHost:    "dgx-head",
			DaemonAgentID: "ag-pi-old",
			DaemonLabel:   "Pi",
			DaemonCwd:     "/home/wangs/llm",
		}
		tb.Focused = tb.Root
		w.CacheAgentModels("ssh:dgx-head", "pi", []agentproto.ModelOption{{ID: "old-model", Name: "Old Model"}})
		return ap, tb
	}

	var got LaunchAgentRequest
	called := 0
	w.resumeAgentHook = func(req LaunchAgentRequest) {
		called++
		got = req
	}
	checkReq := func(via string) {
		t.Helper()
		if len(w.CachedAgentModels("ssh:dgx-head", "pi")) != 0 {
			t.Fatalf("%s: expected cached agent models cleared", via)
		}
		if got.Placement != "replace" {
			t.Fatalf("%s: Placement = %q, want replace", via, got.Placement)
		}
		if got.ReplaceKillDaemonHost != "dgx-head" || got.ReplaceKillDaemonAgentID != "ag-pi-old" {
			t.Fatalf("%s: ReplaceKill = (%q, %q), want (dgx-head, ag-pi-old)", via, got.ReplaceKillDaemonHost, got.ReplaceKillDaemonAgentID)
		}
		if got.ResumeSessionID != sessFile {
			t.Fatalf("%s: ResumeSessionID = %q, want %q", via, got.ResumeSessionID, sessFile)
		}
		if got.Model != "nemochonk-nano" || got.ThinkingLevel != "high" || !got.Yolo {
			t.Fatalf("%s: lost session settings: %+v", via, got)
		}
		if len(got.PriorEntries) != len(prior) || got.DraftPrompt != "draft follow-up" {
			t.Fatalf("%s: lost entries/draft: entries=%d draft=%q", via, len(got.PriorEntries), got.DraftPrompt)
		}
	}

	// 1. Header refresh icon button.
	ap1, tb1 := makePane()
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1200, 720)
	tt.Frame()
	tip := i18n.T("gotta.agent.restart_session")
	r, ok := tt.Find(tip)
	if !ok {
		t.Fatalf("missing restart button %q in %v", tip, tt.Texts())
	}
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	if called != 1 || !ap1.resuming || tb1.Root.DaemonAgentID != "" {
		t.Fatalf("header click did not trigger restart: called=%d resuming=%v daemonID=%q", called, ap1.resuming, tb1.Root.DaemonAgentID)
	}
	checkReq("header button")

	// 2. /restart slash command.
	ap2, tb2 := makePane()
	if !ap2.tryHostSlash("restart", nil) {
		t.Fatal("tryHostSlash(restart) returned false")
	}
	if called != 2 || !ap2.resuming || tb2.Root.DaemonAgentID != "" {
		t.Fatalf("/restart did not trigger restart: called=%d resuming=%v daemonID=%q", called, ap2.resuming, tb2.Root.DaemonAgentID)
	}
	checkReq("/restart")
}

func TestTopBarSplitButtonOpensAgentAndTerminalPicker(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	demo := agentproto.NewDemoSession(agentproto.Snapshot{AgentID: "codex", AgentName: "Codex CLI", State: agentproto.StateIdle, Cwd: `d:\proj`})
	ap := NewAgentSessionPane(w, demo, LaunchAgentRequest{
		TargetID: "local",
		AgentID:  "codex",
		Cwd:      `d:\proj`,
		Label:    "Codex CLI",
	})
	tb := w.ActiveTab()
	tb.Root = &PaneNode{
		Leaf:          ap,
		TargetID:      "local",
		DaemonHost:    "local",
		DaemonAgentID: "ag-codex-1",
		DaemonCwd:     `d:\proj`,
	}
	tb.Focused = tb.Root

	var got LaunchAgentRequest
	called := 0
	w.resumeAgentHook = func(req LaunchAgentRequest) {
		called++
		got = req
	}

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 760)
	tt.SetTitleBar(ui.TitleBar{Height: TabBarHeight, Right: 138})
	tt.Frame()
	tt.Frame()

	splitR, ok := tt.Find(i18n.T("terminal.menu.split_pane_right"))
	if !ok {
		t.Fatalf("missing top-bar split right button: %v", tt.Texts())
	}
	tt.ClickAt(splitR.X+splitR.W/2, splitR.Y+splitR.H/2)
	tt.Frame()

	menu := tt.Menu()
	for _, want := range []string{
		i18n.T("gotta.sidebar.new_shell"),
		"Codex CLI",
		"Pi",
		"OpenCode",
		i18n.T("gotta.split.other_env"),
		i18n.T("gotta.sidebar.new_custom"),
	} {
		found := false
		for _, it := range menu {
			if it == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("split picker menu missing %q: %v", want, menu)
		}
	}

	// Verify choosing "New custom session…" opens the modal targeting the exact tab and leaf.
	if err := tt.ChooseMenuItem(i18n.T("gotta.sidebar.new_custom")); err != nil {
		t.Fatalf("ChooseMenuItem(new_custom) failed: %v", err)
	}
	tt.Frame()
	if w.quickLaunch == nil || !w.quickLaunch.open || !w.quickLaunch.splitOpen || w.quickLaunch.splitTab != tb || w.quickLaunch.splitNode != tb.Root {
		t.Fatalf("expected custom split quick launch targeting current tab/node, got %+v", w.quickLaunch)
	}
	w.CloseNewSessionModal()
	tt.Frame()

	// Verify choosing Pi from the split picker mounts a second *AgentSessionPane in DirH split.
	tt.ClickAt(splitR.X+splitR.W/2, splitR.Y+splitR.H/2)
	tt.Frame()
	if err := tt.ChooseMenuItem("Pi"); err != nil {
		t.Fatalf("ChooseMenuItem(Pi) failed: %v", err)
	}
	tt.Frame()
	if tb.LeafCount() == 2 {
		if tb.Root.Dir != DirH {
			t.Fatalf("expected DirH split, got dir=%d", tb.Root.Dir)
		}
		if _, ok := tb.Root.Ch[1].Leaf.(*AgentSessionPane); !ok {
			t.Fatalf("expected right split leaf to be *AgentSessionPane, got %T", tb.Root.Ch[1].Leaf)
		}
		return
	}
	if called == 0 {
		t.Fatalf("expected Pi split to either mount placeholder pane or invoke launch hook (leaves=%d)", tb.LeafCount())
	}
	if got.Placement != "split-right" || got.SplitTab != tb || got.SplitNode != tb.Root || got.AgentID != "pi" {
		t.Fatalf("unexpected split launch req: %+v", got)
	}
}

func TestPaneToolsSplitPickerAndSeparateButton(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	a1 := NewAgentSessionPane(w, agentproto.NewDemoSession(agentproto.Snapshot{AgentID: "codex", AgentName: "Codex CLI", State: agentproto.StateIdle}), LaunchAgentRequest{TargetID: "local", AgentID: "codex"})
	a2 := NewAgentSessionPane(w, agentproto.NewDemoSession(agentproto.Snapshot{AgentID: "pi", AgentName: "Pi", State: agentproto.StateIdle}), LaunchAgentRequest{TargetID: "local", AgentID: "pi"})
	n1 := &PaneNode{Leaf: a1, TargetID: "local", DaemonAgentID: "ag-codex"}
	n2 := &PaneNode{Leaf: a2, TargetID: "local", DaemonAgentID: "ag-pi"}
	tb := w.ActiveTab()
	tb.Root = &PaneNode{Dir: DirH, Percent: 50, Ch: [2]*PaneNode{n1, n2}}
	tb.Focused = n2

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1200, 760)
	tt.Frame()

	// Hover right pane, then its top-center grip cue to expand the pull-tab.
	r2 := leafRect(t, tb, n2)
	tt.Move(r2.X+r2.W/2, r2.Y+r2.H/2)
	tt.Frame()
	tt.Move(r2.X+r2.W/2, r2.Y+6)
	tt.Frame()

	// Click pane-split-down inside the right pane's pull-tab (immediately left of the centered grip & divider).
	tt.ClickAt(r2.X+r2.W/2-29, r2.Y+14)
	tt.Frame()
	if !n2.splitDMenuOpen {
		t.Fatal("expected splitDMenuOpen to stay true while split-down menu is open")
	}
	if !tt.HasText(i18n.T("gotta.sidebar.new_shell")) || !tt.HasText("Pi") {
		t.Fatalf("pane-split-down popover missing expected items: %v", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// Re-hover chip and click Separate to New Tab button.
	tt.Move(r2.X+r2.W/2, r2.Y+6)
	tt.Frame()
	sepBtn, ok := tt.Find(i18n.T("gotta.pane.separate_to_tab"))
	if !ok {
		t.Fatalf("pane pull-tab separate button missing: %v", tt.Texts())
	}
	tt.ClickAt(sepBtn.X+sepBtn.W/2, sepBtn.Y+sepBtn.H/2)
	tt.Frame()

	if len(w.Tabs) != 2 {
		t.Fatalf("expected 2 tabs after separating split agent pane, got %d", len(w.Tabs))
	}
	if w.Tabs[0].LeafCount() != 1 || w.Tabs[0].Root.Leaf != a1 || w.Tabs[0].Root.DaemonAgentID != "ag-codex" {
		t.Fatalf("left agent tab lost state after separate: leaves=%d daemon=%q", w.Tabs[0].LeafCount(), w.Tabs[0].Root.DaemonAgentID)
	}
	if w.Tabs[1].LeafCount() != 1 || w.Tabs[1].Root.Leaf != a2 || w.Tabs[1].Root.DaemonAgentID != "ag-pi" {
		t.Fatalf("separated agent tab lost state: leaves=%d daemon=%q", w.Tabs[1].LeafCount(), w.Tabs[1].Root.DaemonAgentID)
	}
	if w.Active != 1 {
		t.Fatalf("expected separated tab active (1), got %d", w.Active)
	}
}
