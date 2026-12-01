package workspace

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentrules"
	"gotta/internal/hc"
	"gotta/internal/i18n"
)

// fakeHC is a client tab's terminal set without a core behind it.
type fakeHC struct{ terms []hc.Terminal }

func (f *fakeHC) Terminals() []hc.Terminal { return f.terms }
func (f *fakeHC) Get(addr string) *hc.Terminal {
	for i := range f.terms {
		if f.terms[i].Address == addr {
			t := f.terms[i]
			return &t
		}
	}
	return nil
}

func strptr(s string) *string { return &s }

// hcTerms is this machine's terminals: a named shell, a blocked agent
// under it, a working one, and a finished terminal.
func hcTerms() []hc.Terminal {
	return []hc.Terminal{
		{Address: "t1", State: "live", CreatedMS: 1, Name: strptr("api-host"),
			Foreground: &hc.Foreground{Name: "pwsh.exe"}, Cwd: `C:\Users\dev\api`},
		{Address: "t2", State: "live", CreatedMS: 2, Parent: strptr("t1"),
			Status: &hc.Status{State: "blocked", App: "codex", Msg: "approve?"}, Reported: true},
		{Address: "t3", State: "live", CreatedMS: 3,
			Status: &hc.Status{State: "working", App: "claude"}},
		{Address: "t9", State: "finished", CreatedMS: 5, Reason: strptr("exited")},
	}
}

// hcVMTerms is another machine's terminals, addressed the way the core
// addresses them: machine first, then the terminal.
func hcVMTerms() []hc.Terminal {
	return []hc.Terminal{
		{Address: "ubuntu-vm/t1", State: "live", CreatedMS: 4, Title: "logs",
			Foreground: &hc.Foreground{Name: "bash"}, Cwd: "/srv/api"},
		{Address: "ubuntu-vm/t2", State: "live", CreatedMS: 6, Parent: strptr("ubuntu-vm/t1"),
			Status: &hc.Status{State: "working", App: "codex"}, Reported: true},
	}
}

// newHCFixture mounts a client tab on this machine's terminals.
func newHCFixture(t *testing.T) (*Workspace, *hcUI, *Tab) {
	t.Helper()
	return newHCMachineFixture(t, "", hcTerms())
}

// newHCFixtureVM mounts a client tab on another machine's terminals.
func newHCFixtureVM(t *testing.T) (*Workspace, *hcUI, *Tab) {
	t.Helper()
	return newHCMachineFixture(t, "ubuntu-vm", hcVMTerms())
}

// newHCMachineFixture mounts one client tab on one machine: the two are
// the same thing, which is what the tests below are about.
func newHCMachineFixture(t *testing.T, machine string, terms []hc.Terminal) (*Workspace, *hcUI, *Tab) {
	t.Helper()
	testStore(t)
	w := newWS(t)
	tb := &Tab{bounds: map[*PaneNode]ui.Rect{}, HCOpts: &hc.Options{Machine: machine}}
	w.Tabs = append(w.Tabs, tb)
	w.Active = len(w.Tabs) - 1
	hu := &hcUI{sub: &fakeHC{terms: terms}, ids: map[PaneContent]string{}, machine: machine}
	hu.on = tb
	w.hcSet(tb, hu)

	oldPane := hcBridgePane
	t.Cleanup(func() { hcBridgePane = oldPane })
	hcBridgePane = func(w *Workspace, opts hc.Options, addr string, cols, rows int) (PaneContent, error) {
		p := &fakePane{title: addr, hc: addr}
		p.blank = func(m *ui.Menu) { w.blankPaneMenu(m) }
		return p, nil
	}
	return w, hu, tb
}

// frameOutline renders the whole window with the outline open: the
// navigator is what these tests read.
func frameOutline(w *Workspace) *ui.Tester {
	w.OutlineOpen()
	if e := w.explorerFor(); e != nil {
		e.frac = 1 // the slide-in has landed; no animation wait
		e.seen = true
	}
	return ui.NewTester(func(c *ui.Context) { w.View(c) }, 1200, 720)
}

// What counts as an agent is the tree's whole message, so the rule lives
// in one place: a terminal whose program reports is an agent, and a
// plain shell is not — neither a shell that never reported, nor one whose
// agent left and cleared its status. The foreground name is no veto: a
// herdr terminal's foreground is its integrated shell for as long as the
// agent runs inside it, and the program's own word outranks the process
// list — the core itself calls that terminal pi.
func TestNavAgentForReportsOnlyRealAgents(t *testing.T) {
	testStore(t)
	quiet := liveTerm("t1", `C:pi`, 1)
	quiet.Foreground = &hc.Foreground{Name: "pwsh.exe"}
	blocked := liveTerm("t2", `C:pi`, 2)
	blocked.Status = &hc.Status{State: "blocked", App: "codex", Msg: "approve?"}
	working := liveTerm("t3", `C:pi`, 3)
	working.Status = &hc.Status{State: "working", App: "claude"}
	ghost := liveTerm("t4", `C:pi`, 4)
	ghost.Foreground = &hc.Foreground{Name: "bash"}
	ghost.Status = nil // the agent left: herdr cleared its status
	ghost.Reported = true
	// The agent is running inside the integrated shell: the foreground
	// names the shell, the status names the agent. This is what a real core
	// sends for a terminal running pi (t2sw: foreground pwsh.exe, status
	// {app:pi,state:working}), and vetoing it on the foreground name is
	// what made the row read "Shell" under a list row that said "pi".
	inside := liveTerm("t5", `C:\pi`, 5)
	inside.Foreground = &hc.Foreground{Name: "pwsh.exe", PID: 11696}
	inside.Status = &hc.Status{State: "working", App: "pi"}
	inside.Reported = true

	w, hu, tb, _ := newHCCore(t, quiet, blocked, working, ghost, inside)
	for _, addr := range []string{"t1", "t2", "t3", "t4", "t5"} {
		if err := w.hcMount(tb, hu, addr, addr != "t1", DirH); err != nil {
			t.Fatalf("mount %s: %v", addr, err)
		}
	}
	node := func(addr string) *PaneNode {
		for _, n := range tb.Leaves() {
			if hu.ids[n.Leaf] == addr {
				return n
			}
		}
		t.Fatalf("no pane streams %s", addr)
		return nil
	}

	if a := w.navAgentFor(tb, node("t1")); a != nil {
		t.Fatalf("a shell that never reported read as an agent: %+v", a)
	}
	if a := w.navAgentFor(tb, node("t4")); a != nil {
		t.Fatalf("a shell whose agent left and cleared its status read as an agent: %+v", a)
	}
	a := w.navAgentFor(tb, node("t2"))
	if a == nil || a.name != "codex" || a.state != "blocked" || a.msg != "approve?" {
		t.Fatalf("blocked agent = %+v, want codex / blocked / approve?", a)
	}
	if a := w.navAgentFor(tb, node("t3")); a == nil || a.name != "claude" || a.state != "working" {
		t.Fatalf("working agent = %+v, want claude / working", a)
	}
	if a := w.navAgentFor(tb, node("t5")); a == nil || a.name != "pi" || a.state != "working" {
		t.Fatalf("an agent inside its integrated shell = %+v, want pi / working", a)
	}
}

func TestHCBlockedNotice(t *testing.T) {
	w, hu, tb := newHCFixture(t)
	w.hcSelect(hu, "t1")
	before := hu.blocked
	w.hcSync(hu, hc.Event{Type: "status", Terminal: "t2", Seq: 10})
	if hu.blocked <= before {
		t.Fatalf("blocked went %d → %d", before, hu.blocked)
	}
	if !strings.Contains(hu.notice, "codex") && !strings.Contains(hu.notice, "t2") {
		t.Fatalf("notice = %q", hu.notice)
	}
	// The tab keeps naming its mode and its machine; the warning is the
	// strip icon's and the badge's, not a second thing in the title.
	if !strings.Contains(tb.Rename, "herdr ·") {
		t.Fatalf("tab title = %q", tb.Rename)
	}
	first := hu.notice
	w.hcSync(hu, hc.Event{Type: "status", Terminal: "t2", Seq: 11})
	if hu.notice != first {
		t.Fatalf("the notice was raised again: %q", hu.notice)
	}
}

// The pane follows the runtime: when the shown terminal is removed, the
// tab moves to a live one instead of keeping a dead stream.
func TestHCSelectedTerminalGoneFallsBack(t *testing.T) {
	w, hu, _ := newHCFixture(t)
	w.hcSelect(hu, "t9")
	f := hu.sub.(*fakeHC)
	f.terms = f.terms[:3] // t9 removed
	w.hcSync(hu, hc.Event{Type: "removed", Terminal: "t9", Seq: 20})
	if hu.sel == "t9" || hu.sel == "" {
		t.Fatalf("selection = %q", hu.sel)
	}
	if got := hu.paneFor(hu.sel); got == nil {
		t.Fatalf("selected %q has no pane", hu.sel)
	}
}

// The first terminal shown is the one that needs a person.
func TestHCPickPrefersBlocked(t *testing.T) {
	if got := hcPick(hcTerms()); got != "t2" {
		t.Fatalf("pick = %q, want the blocked t2", got)
	}
}

// The navigator is four colour-coded blocks over the agent list. The
// blocks are a partition of what the window talks to, so with no WSL
// distro, no core and no ssh host only this machine's band shows — and
// the way in is still the navigator's ＋ menu. The agent list is not one
// of the blocks and does not come and go with them: it is the other half
// of the panel, empty when nothing is running an agent, and foldable when
// a person wants the tree to have the whole panel.
func TestNavigatorIsTheFourBlocks(t *testing.T) {
	testStore(t)
	w := newWS(t)
	tt := frameOutline(w)
	texts := strings.Join(tt.Texts(), "|")
	for _, want := range []string{i18n.T("gotta.nav.local")} {
		if !strings.Contains(texts, want) {
			t.Fatalf("no %q block: %v", want, tt.Texts())
		}
	}
	for _, gone := range []string{i18n.T("gotta.nav.wsl"), i18n.T("gotta.nav.herdr"),
		i18n.T("gotta.nav.ssh"), i18n.T("gotta.outline.connect")} {
		if strings.Contains(texts, gone) {
			t.Fatalf("a window with no wsl, core and ssh host shows %q: %v", gone, tt.Texts())
		}
	}
	// The list is there, saying it has nothing — a head with no rows.
	if !strings.Contains(texts, i18n.T("gotta.outline.agents")) {
		t.Fatalf("the navigator lost its agent list: %v", tt.Texts())
	}
	if !strings.Contains(texts, i18n.T("gotta.outline.no_agents")) {
		t.Fatalf("an empty agent list should say so, not sit blank: %v", tt.Texts())
	}
}

// Blocks are a partition of the machines a window talks to, each in its
// own colour: local, a WSL distro, a herdr core and an ssh host join the
// bands, and the colours are four hues no two of them share — the tint is
// what a person reads before the words.
func TestNavigatorBlocksAreEachTheirOwnColour(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.pushTabIn(&fakePane{title: "ubuntu", cwd: "~"}, "ubuntu", spaceKey("wsl:Ubuntu", localSpaceID))
	aHerdrMachine(t, w)
	w.pushTabIn(&fakePane{title: "prod", cwd: "~"}, "ssh prod", w.spaceForMachine("ssh:prod"))
	tt := frameOutline(w)
	tt.Frame()
	for _, want := range []string{i18n.T("gotta.nav.local"), i18n.T("gotta.nav.wsl"),
		i18n.T("gotta.nav.herdr"), i18n.T("gotta.nav.ssh"), "Ubuntu", "box-01", "prod"} {
		if !tt.HasText(want) {
			t.Fatalf("the blocks are missing %q: %v", want, tt.Texts())
		}
	}
	seen := map[ui.Color]bool{}
	for _, kind := range navBlockOrder {
		col := navTint(w.CurrentTheme().UI(), kind)
		if seen[col] {
			t.Fatalf("block %d shares another block's colour %v", kind, col)
		}
		seen[col] = true
	}
}

// Three levels under every block: 空间, then its tabs, then the tabs'
// panes. A pane is listed, focused by a click, and closed from its row.
func TestNavigatorListsPanesUnderTheirTab(t *testing.T) {
	testStore(t)
	w := newWS(t)
	tb := w.ActiveTab()
	if err := tb.Split(w, DirH, true); err != nil {
		t.Fatal(err)
	}
	leaves := tb.Leaves()
	leaves[0].Leaf.(*fakePane).title = "left"
	leaves[1].Leaf.(*fakePane).title = "right"
	tt := frameOutline(w)
	tt.Frame()
	countText := func(want string) int {
		n := 0
		for _, s := range tt.Texts() {
			if s == want {
				n++
			}
		}
		return n
	}
	for _, want := range []string{i18n.T("gotta.nav.local"), w.navTabTitle(tb, 0), "left", "right"} {
		if !tt.HasText(want) {
			t.Fatalf("the tree is missing %q: %v", want, tt.Texts())
		}
	}
	if countText("left") != 2 {
		t.Fatalf("expected left in both tree and pane before fold: %v", tt.Texts())
	}
	if r, ok := tt.Find("left"); !ok || r.X >= 260 {
		t.Fatalf("first left match %+v should sit in the navigator sidebar", r)
	}
	// Fold the space and the tabs go with it: the fold a person sets is
	// the tree they see.
	w.setFold("space:"+w.tabSpace(tb), false)
	tt.Frame()
	if countText("left") != 1 {
		t.Fatalf("a folded space still lists its panes: %v", tt.Texts())
	}
	if r, ok := tt.Find("left"); !ok || r.X <= 260 {
		t.Fatalf("remaining left match %+v should only be the main pane", r)
	}
}

// A pane an agent has taken over reads as the agent: its name, its
// state, and what it says it is doing — the pane's own name is what the
// agent's word replaces, because the run is what a person came to watch.
func TestNavigatorAgentPaneRowShowsTheAgent(t *testing.T) {
	testStore(t)
	agent := liveTerm("t7", `/srv/api`, 1)
	agent.Status = &hc.Status{State: "blocked", App: "codex", Msg: "approve deploy?"}
	w, hu, tb, _ := newHCCore(t, agent)
	if err := w.hcMount(tb, hu, "t7", false, DirH); err != nil {
		t.Fatal(err)
	}
	tt := frameOutline(w)
	tt.Frame()
	for _, want := range []string{"codex", "blocked", "approve deploy?"} {
		if !tt.HasText(want) {
			t.Fatalf("the agent's row is missing %q: %v", want, tt.Texts())
		}
	}
	// The tab row wears its agent's state too: the answer to "should I
	// open this tab?" from a folded row.
	if got := w.navTabState(tb); got != "blocked" {
		t.Fatalf("tab state = %q, want blocked", got)
	}
}

// A pane of an ordinary shell gets its agent row from its screen, filled
// by the poll's rule pass. Nothing on screen, no agent: a shell at a
// prompt is listed as itself, in the block's own colour.
func TestNavigatorPlainPaneIsNoAgent(t *testing.T) {
	testStore(t)
	w := newWS(t)
	tb := w.ActiveTab()
	n := tb.Focused
	if a := w.navAgentFor(tb, n); a != nil {
		t.Fatalf("a plain pane read as an agent: %+v", a)
	}
	w.paneRule = map[*PaneNode]agentrules.Hit{
		n: {Agent: "claude", State: "blocked", RuleID: "live_blocked_form"},
	}
	a := w.navAgentFor(tb, n)
	if a == nil || a.name != "claude" {
		t.Fatalf("the agent on the pane's screen did not reach the row: %+v", a)
	}
	// The state is the rule's, not an inference from a live process: a
	// row that says blocked means a screen asked for a person.
	if a.state != "blocked" {
		t.Fatalf("state = %q, want the rule's blocked", a.state)
	}
}

// A split tab wears its pane count: how many panes its tree holds, one
// badge on the tab row. A single-pane tab wears none — a count of 1 is
// noise.
func TestOutlineTabRowWearsPaneCount(t *testing.T) {
	testStore(t)
	w := newWS(t)
	if err := w.AddTab("d:\\two"); err != nil {
		t.Fatal(err)
	}
	if err := w.Tabs[1].Split(w, DirH, true); err != nil {
		t.Fatal(err)
	}
	tt := frameOutline(w)
	tt.Frame()
	if !tt.HasText("2") {
		t.Fatalf("no pane count on the split tab: %v", tt.Texts())
	}
}

// A row's label never falls back to the foreground program: two unnamed
// shells would otherwise both read as the same shell name, with nothing
// to tell them apart.
func TestHCRowNameFallsBackToAddress(t *testing.T) {
	plain := hc.Terminal{Address: "t7", Foreground: &hc.Foreground{Name: "shell"}}
	if got := hcRowName(plain); got != "t7" {
		t.Fatalf("unnamed row = %q, want the address", got)
	}
	named := hc.Terminal{Address: "t7", Name: strptr("api")}
	if got := hcRowName(named); got != "api" {
		t.Fatalf("named row = %q", got)
	}
	titled := hc.Terminal{Address: "t7", Title: "logs", Name: strptr("")}
	if got := hcRowName(titled); got != "logs" {
		t.Fatalf("titled row = %q", got)
	}
}
func TestHCPanesWithTheSameNameAreNumbered(t *testing.T) {
	first := liveTerm("t1", `/a`, 1)
	first.Name = strptr("shell")
	second := liveTerm("t2", `/b`, 2)
	second.Name = strptr("shell")
	other := liveTerm("t3", `/c`, 3)
	other.Name = strptr("main")

	w, hu, tb, _ := newHCCore(t, first, second, other)
	for _, m := range []struct {
		addr   string
		second bool
		dir    int
	}{
		{"t1", false, DirH},
		{"t2", true, DirH},
		{"t3", true, DirV},
	} {
		if err := w.hcMount(tb, hu, m.addr, m.second, m.dir); err != nil {
			t.Fatalf("mount %s: %v", m.addr, err)
		}
	}

	labels := hu.paneLabels()
	if labels["t1"] != "shell 1" || labels["t2"] != "shell 2" {
		t.Fatalf("labels = %v, want shell 1 / shell 2", labels)
	}
	if labels["t3"] != "main" {
		t.Fatalf("a unique name was numbered: %q", labels["t3"])
	}
	if labels["shell"] != "" {
		t.Fatalf("a pane label leaked a shared name: %q", labels["shell"])
	}
}
