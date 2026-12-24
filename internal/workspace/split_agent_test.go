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
