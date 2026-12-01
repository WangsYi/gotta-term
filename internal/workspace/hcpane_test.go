package workspace

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/hc"
)

// hcFakeCore is a herdr-core without a socket: it answers terminal.list
// from a slice and records every terminal.run / terminal.rm, which is
// what the layout tests are about. The panes themselves are fakePane,
// so no attach process is spawned.
type hcFakeCore struct {
	mu     sync.Mutex
	ns     []hc.Terminal
	ran    []hc.RunParams
	rmed   []string
	killed []string
	next   int
}

func (f *hcFakeCore) Terminals() []hc.Terminal {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]hc.Terminal(nil), f.ns...)
}

func (f *hcFakeCore) Get(addr string) *hc.Terminal {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.ns {
		if f.ns[i].Address == addr {
			t := f.ns[i]
			return &t
		}
	}
	return nil
}

// add puts a live terminal into the set, the way an event would.
func (f *hcFakeCore) add(t hc.Terminal) {
	f.mu.Lock()
	f.ns = append(f.ns, t)
	f.mu.Unlock()
}

// finish marks a terminal as ended, the way the core reports an exit.
func (f *hcFakeCore) finish(addr string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.ns {
		if f.ns[i].Address == addr {
			f.ns[i].State = "finished"
		}
	}
}

func (f *hcFakeCore) runs() []hc.RunParams {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]hc.RunParams(nil), f.ran...)
}

func (f *hcFakeCore) kills() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.killed...)
}

func (f *hcFakeCore) removed() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.rmed...)
}

// conn is the client handle the workspace calls: run makes a terminal,
// rm ends one, both recorded.
func (f *hcFakeCore) conn() *hc.Conn {
	return &hc.Conn{
		RunFunc: func(ctx context.Context, p hc.RunParams) (hc.RunResult, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.ran = append(f.ran, p)
			f.next++
			addr := fmt.Sprintf("t9%d", f.next)
			if p.On != "" {
				addr = p.On + "/" + addr
			}
			term := hc.Terminal{Address: addr, State: "live", Cwd: p.Cwd,
				Name: strptr(addr), CreatedMS: int64(100 + f.next)}
			f.ns = append(f.ns, term)
			return hc.RunResult{Terminal: term}, nil
		},
		// The core answers rm two ways, and both matter: a finished
		// terminal is forgotten, a live one is refused until it has been
		// killed — "live: t7 is still running (kill it first)". Closing
		// a pane is kill then rm, so the fake says the same.
		RmFunc: func(ctx context.Context, addr string) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			for _, t := range f.ns {
				if t.Address == addr && t.State == "live" {
					return fmt.Errorf("live: %s is still running (kill it first: hc kill %s)", addr, addr)
				}
			}
			f.rmed = append(f.rmed, addr)
			out := f.ns[:0]
			for _, t := range f.ns {
				if t.Address != addr {
					out = append(out, t)
				}
			}
			f.ns = out
			return nil
		},
		KillFunc: func(ctx context.Context, addr string) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			for i := range f.ns {
				if f.ns[i].Address == addr {
					f.ns[i].State = "finished"
					f.killed = append(f.killed, addr)
				}
			}
			return nil
		},
		KeepFunc: func(ctx context.Context, addr string, keep bool) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			for i := range f.ns {
				if f.ns[i].Address == addr {
					f.ns[i].Keep = keep
				}
			}
			return nil
		},
	}
}

// newHCCore mounts a client tab on a fake core with the given terminals.
// The tab is this machine's; newHCCoreOn mounts one on another.
func newHCCore(t *testing.T, terms ...hc.Terminal) (*Workspace, *hcUI, *Tab, *hcFakeCore) {
	t.Helper()
	return newHCCoreOn(t, "", terms...)
}

// newHCCoreOn mounts a client tab on one machine of a fake core: the
// core lists every machine, the tab shows one.
func newHCCoreOn(t *testing.T, machine string, terms ...hc.Terminal) (*Workspace, *hcUI, *Tab, *hcFakeCore) {
	t.Helper()
	testStore(t)
	w := newWS(t)
	core := &hcFakeCore{ns: terms}
	hu := newHCUI()
	hu.sub = core
	hu.machine = machine
	hu.c = core.conn()
	opts := hc.Options{Machine: machine}
	hu.opts = opts
	tb := &Tab{bounds: map[*PaneNode]ui.Rect{}, HCOpts: &opts}
	hu.on = tb
	w.hcSet(tb, hu)
	w.Tabs = append(w.Tabs, tb)
	w.Active = len(w.Tabs) - 1

	old := hcBridgePane
	t.Cleanup(func() { hcBridgePane = old })
	hcBridgePane = func(w *Workspace, opts hc.Options, addr string, cols, rows int) (PaneContent, error) {
		p := &fakePane{title: addr, hc: addr}
		// A real pane is a terminal, and a terminal answers a
		// right-click: the stub does the same so the menu can be read.
		p.blank = func(m *ui.Menu) { w.blankPaneMenu(m) }
		return p, nil
	}
	return w, hu, tb, core
}

// pump runs the queued UI work the way a frame would: a split answers
// on a goroutine, so the test has to let it land.
func pump(w *Workspace) {
	for i := 0; i < 20; i++ {
		w.drainWork()
		time.Sleep(5 * time.Millisecond)
	}
}

// leafTitles is the pane tree read left to right: the layout a person
// sees.
func leafTitles(t *Tab) []string {
	var out []string
	for _, n := range t.Leaves() {
		if n.Leaf != nil {
			out = append(out, n.Leaf.Title())
		}
	}
	return out
}

func liveTerm(addr, cwd string, created int64) hc.Terminal {
	return hc.Terminal{Address: addr, State: "live", Cwd: cwd,
		Name: strptr(addr), CreatedMS: created}
}

// Splitting a client tab asks the core for another terminal and hangs it
// in a new pane: the pane is the window's, the program is the core's.
func TestHCSplitRunsTerminalOnTheCore(t *testing.T) {
	w, hu, tb, core := newHCCore(t, liveTerm("t1", `C:\work`, 1))
	if err := w.hcMount(tb, hu, "t1", false, DirH); err != nil {
		t.Fatal(err)
	}
	if n := len(tb.Leaves()); n != 1 {
		t.Fatalf("mounted %d panes, want 1", n)
	}

	w.hcSplit(hu, DirH)
	pump(w)
	// The run answers on a goroutine; drain until the second pane exists.
	for i := 0; i < 200 && len(tb.Leaves()) < 2; i++ {
		time.Sleep(5 * time.Millisecond)
		w.drainWork()
	}
	if n := len(tb.Leaves()); n != 2 {
		t.Fatalf("split left %d panes, want 2 (%v)", n, leafTitles(tb))
	}
	ran := core.runs()
	if len(ran) != 1 {
		t.Fatalf("ran %d terminals, want 1", len(ran))
	}
	// It inherits where the focused terminal was, and is parentless so
	// closing the pane it was split from cannot end it.
	if ran[0].Cwd != `C:\work` {
		t.Fatalf("new terminal cwd = %q, want the focused terminal's", ran[0].Cwd)
	}
	if !ran[0].NoParent {
		t.Fatal("a split terminal was given a parent")
	}
	// The new pane is the focused one, and the tab follows it.
	addr := hu.sel
	if addr == "" || addr == "t1" {
		t.Fatalf("selection stayed on %q after a split", addr)
	}
	if got := leafTitles(tb); got[1] != addr {
		t.Fatalf("panes = %v, want the new terminal %s second", got, addr)
	}
	if tb.Focused == nil || tb.Focused.Leaf.Title() != addr {
		t.Fatal("the new pane did not take focus")
	}
}

// Closing a pane takes the view away and gives the space back to its
// sibling. The program keeps running: the terminal is the core's, and a
// pane is only the window that looks at it.
func TestHCClosePaneKeepsTheTerminal(t *testing.T) {
	w, hu, tb, core := newHCCore(t,
		liveTerm("t1", `C://work`, 1), liveTerm("t2", `C://work`, 2))
	if err := w.hcMount(tb, hu, "t1", false, DirH); err != nil {
		t.Fatal(err)
	}
	if err := w.hcMount(tb, hu, "t2", true, DirH); err != nil {
		t.Fatal(err)
	}
	addr := hu.sel

	w.hcClosePane(tb, hu)
	pump(w)
	for i := 0; i < 200 && len(tb.Leaves()) > 1; i++ {
		time.Sleep(5 * time.Millisecond)
		w.drainWork()
	}
	if n := len(tb.Leaves()); n != 1 {
		t.Fatalf("closing a pane left %d panes", n)
	}
	// Nothing was killed or removed: the terminal is still there, and
	// closing a view is not ending a program.
	if got := core.kills(); len(got) != 0 {
		t.Fatalf("killed %v, want nothing", got)
	}
	if got := core.removed(); len(got) != 0 {
		t.Fatalf("removed %v, want nothing", got)
	}
	// And the sync must not put it back: the address is marked.
	if !hu.nomount[addr] {
		t.Fatalf("%s would be mounted again", addr)
	}
	if tb.Root == nil || tb.Root.Leaf == nil {
		t.Fatal("the surviving pane was not collapsed into the root")
	}
	if tb.Root.Leaf.Title() != "t1" {
		t.Fatalf("surviving pane = %q, want t1", tb.Root.Leaf.Title())
	}
}

// The last pane is the tab: closing it closes the tab. The program goes
// on running, and the outline still lists it — a terminal is not the
// window that was watching it.
func TestHCCloseLastPaneClosesTheTab(t *testing.T) {
	w, hu, tb, core := newHCCore(t, liveTerm("t1", `C://work`, 1))
	if err := w.hcMount(tb, hu, "t1", false, DirH); err != nil {
		t.Fatal(err)
	}
	before := len(w.Tabs)

	w.hcClosePane(tb, hu)
	for i := 0; i < 200 && len(w.Tabs) >= before; i++ {
		time.Sleep(5 * time.Millisecond)
		w.drainWork()
	}
	if len(w.Tabs) != before-1 {
		t.Fatalf("%d tabs after closing the last pane, want %d", len(w.Tabs), before-1)
	}
	if got := core.kills(); len(got) != 0 {
		t.Fatalf("killed %v, want nothing", got)
	}
	if got := core.removed(); len(got) != 0 {
		t.Fatalf("removed %v, want nothing", got)
	}
}

// A terminal marked keep comes back as a fresh shell the moment its
// program ends, so ending it clears keep first: otherwise rm is refused
// and the pane reappears with a stand-in shell in it. Ending is the
// named command — closing the pane leaves the program alone.
func TestHCEndPaneClearsKeepFirst(t *testing.T) {
	term := liveTerm("t1", `C://work`, 1)
	term.Keep = true
	w, hu, tb, core := newHCCore(t, term, liveTerm("t2", `C://work`, 2))
	if err := w.hcMount(tb, hu, "t1", false, DirH); err != nil {
		t.Fatal(err)
	}
	if err := w.hcMount(tb, hu, "t2", true, DirH); err != nil {
		t.Fatal(err)
	}
	tb.Focused = tb.Leaves()[0]
	hu.sel = "t1"

	w.hcEndPane(tb, hu)
	if w.ask != nil && w.ask.open {
		yes := w.ask.onYes
		w.ask = nil
		yes()
	}
	for i := 0; i < 200 && len(tb.Leaves()) > 1; i++ {
		time.Sleep(5 * time.Millisecond)
		w.drainWork()
	}
	if n := len(tb.Leaves()); n != 1 {
		t.Fatalf("%d panes after ending a kept terminal", n)
	}
	core.mu.Lock()
	kept := core.ns[0].Keep
	core.mu.Unlock()
	if kept {
		t.Fatal("keep was not cleared before the kill")
	}
	if got := core.kills(); len(got) != 1 || got[0] != "t1" {
		t.Fatalf("killed %v, want [t1]", got)
	}
}

// Tapping a terminal that is already on screen focuses its pane instead
// of rebuilding a stream: the picture keeps its scrollback and the
// layout keeps its shape.
func TestHCFocusExistingPaneKeepsTheStream(t *testing.T) {
	w, hu, tb, _ := newHCCore(t,
		liveTerm("t1", `C:\work`, 1), liveTerm("t2", `C:\work`, 2))
	if err := w.hcMount(tb, hu, "t1", false, DirH); err != nil {
		t.Fatal(err)
	}
	first := tb.Root.Leaf
	if err := w.hcMount(tb, hu, "t2", true, DirH); err != nil {
		t.Fatal(err)
	}

	w.hcSelect(hu, "t1")
	if n := len(tb.Leaves()); n != 2 {
		t.Fatalf("%d panes after focusing t1, want 2", n)
	}
	if w.hcNode(tb, hu, "t1") == nil || tb.Focused != w.hcNode(tb, hu, "t1") {
		t.Fatal("focus did not move to t1's pane")
	}
	// The split rewrote the root; t1's pane object must be the same one
	// it was before, not a fresh attach stream.
	if leaves := tb.Leaves(); leaves[0].Leaf != first {
		t.Fatal("t1's pane was rebuilt instead of focused")
	}
}

// Choosing a terminal that is not on screen opens a pane for it. It used
// to reuse the focused pane, which stopped that pane's stream and left
// its terminal running on the core with nothing on screen — one row more
// than the tab had panes.
func TestHCSelectOpensAHiddenTerminal(t *testing.T) {
	w, hu, tb, _ := newHCCore(t,
		liveTerm("t1", `C:\work`, 1), liveTerm("t2", `C:\work`, 2))
	if err := w.hcMount(tb, hu, "t1", false, DirH); err != nil {
		t.Fatal(err)
	}
	w.hcSelect(hu, "t2")

	got := shownTerminals(hu, tb)
	if len(got) != 2 {
		t.Fatalf("panes = %v, want both terminals", got)
	}
	if !hasAll(got, "t1", "t2") {
		t.Fatalf("panes = %v: t1 lost its pane", got)
	}
	if hu.ids[tb.Focused.Leaf] != "t2" {
		t.Fatal("the new pane is not focused on t2")
	}
}

// Asking for a pane beside the focused one grows the layout instead: the
// two ways of picking a terminal are different verbs.
func TestHCOpenBesideSplits(t *testing.T) {
	w, hu, tb, _ := newHCCore(t,
		liveTerm("t1", `C:\work`, 1), liveTerm("t2", `C:\work`, 2))
	if err := w.hcMount(tb, hu, "t1", false, DirH); err != nil {
		t.Fatal(err)
	}
	w.hcOpenBeside(hu, "t2", DirV)

	if n := len(tb.Leaves()); n != 2 {
		t.Fatalf("%d panes, want 2", n)
	}
	if tb.Root.Dir != DirV {
		t.Fatalf("split direction = %v, want vertical", tb.Root.Dir)
	}
	if got := leafTitles(tb); got[0] != "t1" || got[1] != "t2" {
		t.Fatalf("panes = %v", got)
	}
}

// A terminal that ended has nothing left to stream: its pane goes, and
// the rest of the layout stays.
func TestHCEndedTerminalDropsItsPane(t *testing.T) {
	w, hu, tb, core := newHCCore(t,
		liveTerm("t1", `C:\work`, 1), liveTerm("t2", `C:\work`, 2))
	if err := w.hcMount(tb, hu, "t1", false, DirH); err != nil {
		t.Fatal(err)
	}
	if err := w.hcMount(tb, hu, "t2", true, DirH); err != nil {
		t.Fatal(err)
	}
	core.finish("t2")

	w.hcSync(hu, hc.Event{Type: "exit", Terminal: "t2"})
	if n := len(tb.Leaves()); n != 1 {
		t.Fatalf("%d panes after a terminal ended, want 1", n)
	}
	if got := leafTitles(tb); got[0] != "t1" {
		t.Fatalf("surviving pane = %v", got)
	}
	if w.hcNode(tb, hu, "t2") != nil {
		t.Fatal("the ended terminal is still mapped to a pane")
	}
}

// The split runs on this tab's machine, not just in the same folder: a
// client tab is one machine, so a pane split from one of its terminals
// starts another terminal there.
func TestHCSplitKeepsTheMachine(t *testing.T) {
	w, hu, tb, core := newHCCoreOn(t, "ubuntu-vm", liveTerm("ubuntu-vm/t1", "/srv", 1))
	if err := w.hcMount(tb, hu, "ubuntu-vm/t1", false, DirH); err != nil {
		t.Fatal(err)
	}
	w.hcSplit(hu, DirV)
	for i := 0; i < 200 && (len(core.runs()) == 0 || len(tb.Leaves()) < 2); i++ {
		time.Sleep(5 * time.Millisecond)
		w.drainWork()
	}
	ran := core.runs()
	if len(ran) != 1 {
		t.Fatalf("ran %d terminals", len(ran))
	}
	if ran[0].On != "ubuntu-vm" {
		t.Fatalf("split ran on %q, want ubuntu-vm", ran[0].On)
	}
	if ran[0].Cwd != "/srv" {
		t.Fatalf("split cwd = %q", ran[0].Cwd)
	}
	if !strings.HasPrefix(hu.sel, "ubuntu-vm/") {
		t.Fatalf("selection = %q, want a terminal on ubuntu-vm", hu.sel)
	}
}

// Every split goes through Tab.Split — the shortcut, the pane bar, and
// the context menus, which used to call it directly and so opened a
// local shell inside a tab whose panes are streams of core terminals.
// The door now decides whose split it is before any local pane exists.
func TestHCSplitThroughTheDoorGoesToTheCore(t *testing.T) {
	w, hu, tb, core := newHCCore(t,
		liveTerm("t1", `C:\work`, 1), liveTerm("t2", `C:\work`, 2))
	if err := w.hcMount(tb, hu, "t1", false, DirH); err != nil {
		t.Fatal(err)
	}
	if err := tb.Split(w, DirV, true); err != nil {
		t.Fatalf("split: %v", err)
	}
	for i := 0; i < 200 && (len(core.runs()) == 0 || len(tb.Leaves()) < 2); i++ {
		time.Sleep(5 * time.Millisecond)
		w.drainWork()
	}
	if ran := core.runs(); len(ran) != 1 {
		t.Fatalf("ran %d terminals, want the core's", len(ran))
	}
	// Both panes stream core terminals: no local shell slipped in.
	if got := len(tb.Leaves()); got != 2 {
		t.Fatalf("panes = %d, want 2", got)
	}
	for _, n := range tb.Leaves() {
		if hcPaneAddr(n.Leaf) == "" {
			t.Fatalf("a pane is not a core terminal: %v", leafTitles(tb))
		}
	}
}

// The pane menu's close is the shortcut's close: in a client tab it
// takes the view away and leaves the program on the core.
func TestHCClosePaneActionKeepsTheTerminal(t *testing.T) {
	w, hu, tb, core := newHCCore(t,
		liveTerm("t1", `C://work`, 1), liveTerm("t2", `C://work`, 2))
	if err := w.hcMount(tb, hu, "t1", false, DirH); err != nil {
		t.Fatal(err)
	}
	if err := w.hcMount(tb, hu, "t2", true, DirH); err != nil {
		t.Fatal(err)
	}
	addr := hu.sel

	w.closePaneAction(tb)
	pump(w)
	for i := 0; i < 200 && len(tb.Leaves()) > 1; i++ {
		time.Sleep(5 * time.Millisecond)
		w.drainWork()
	}
	if n := len(tb.Leaves()); n != 1 {
		t.Fatalf("closing a pane left %d panes", n)
	}
	if got := core.kills(); len(got) != 0 {
		t.Fatalf("killed %v, want nothing", got)
	}
	if !hu.nomount[addr] {
		t.Fatalf("%s would be mounted again", addr)
	}
}

// A terminal of another machine has no pane in this tab, even when the
// core can see it: the machine is the tab's, and asking for a foreign
// terminal is refused rather than half-done.
func TestHCMountRefusesAnotherMachine(t *testing.T) {
	w, hu, tb, _ := newHCCore(t,
		liveTerm("t1", `C:\work`, 1), liveTerm("ubuntu-vm/t7", "/srv", 2))
	if err := w.hcMount(tb, hu, "ubuntu-vm/t7", false, DirH); err == nil {
		t.Fatal("a foreign terminal was mounted")
	}
	if len(tb.Leaves()) != 0 {
		t.Fatalf("panes = %v, want none", leafTitles(tb))
	}
	if err := w.hcMount(tb, hu, "t1", false, DirH); err != nil {
		t.Fatalf("mount its own terminal: %v", err)
	}
	if got := leafTitles(tb); len(got) != 1 || got[0] != "t1" {
		t.Fatalf("panes = %v", got)
	}
}

// A fresh client opens one herdr tab per terminal the core has, and
// stays on the first: a tab is a layout, and the layouts a machine was
// left in are what a client arriving there should see — not one wall of
// panes, which is neither herdr's arrangement nor a place to type.
func TestHCFillInitialOpensATabPerTerminal(t *testing.T) {
	w, hu, tb, _ := newHCCore(t,
		liveTerm("t1", `C://a`, 1), liveTerm("t2", `C://b`, 2),
		liveTerm("t3", `C://c`, 3), liveTerm("t4", `C://d`, 4))
	w.hcFillInitial(tb, hu)

	if n := len(hu.tabs); n != 4 {
		t.Fatalf("%d herdr tabs, want 4 (%v)", n, leafTitles(tb))
	}
	for i, g := range hu.tabs {
		if n := len(tabPanes(g)); n != 1 {
			t.Fatalf("tab %d holds %d panes, want 1", i, n)
		}
	}
	// One tab on screen, the rest a click away in the sidebar.
	if got := shownTerminals(hu, tb); len(got) != 1 || got[0] != "t1" {
		t.Fatalf("panes on screen = %v, want [t1]", got)
	}
	if hu.sel != "t1" {
		t.Fatalf("selection = %q, want t1", hu.sel)
	}
	if len(tabPanes(hu.tabs[1])) != 1 || hu.tabTerms(hu.tabs[1])[0].Address != "t2" {
		t.Fatalf("second tab = %v", hu.tabTerms(hu.tabs[1]))
	}

	// A single live terminal is one tab and one pane, not an empty half.
	_, hu2, tb2, _ := newHCCore(t, liveTerm("only", `C://x`, 1))
	w.hcFillInitial(tb2, hu2)
	if len(hu2.tabs) != 1 || len(tb2.Leaves()) != 1 {
		t.Fatalf("%d tabs / %d panes for one terminal", len(hu2.tabs), len(tb2.Leaves()))
	}
}

// A client tab dragged into another window brings its core along: the
// new window dials the same core, adopts the streams the panes are
// already running, and keeps the layout exactly as it was.
func TestHCAdoptBringsTheClientAlong(t *testing.T) {
	stubHCResolve(t)
	w1, hu, tb, core := newHCCore(t,
		liveTerm("t1", `C://work`, 1), liveTerm("t2", `C://work`, 2))
	if err := w1.hcMount(tb, hu, "t1", false, DirH); err != nil {
		t.Fatal(err)
	}
	if err := w1.hcMount(tb, hu, "t2", true, DirH); err != nil {
		t.Fatal(err)
	}
	left, right := tb.Root.Ch[0].Leaf, tb.Root.Ch[1].Leaf
	if tb.Root.Dir != DirH {
		t.Fatal("the split is not what the test set up")
	}

	old := hcDial
	hcDial = func(ctx context.Context, opts hc.Options) (*hc.Conn, hcSource, error) {
		return core.conn(), core, nil
	}
	t.Cleanup(func() { hcDial = old })
	stubHCResolve(t, "hc")

	// The move: the tab leaves its window and arrives in another.
	w1.Tabs = w1.Tabs[:0]
	w2 := newWS(t)
	w2.Adopt(tb)
	pump(w2)

	// The panes were adopted, not rebuilt: the leaves are the same
	// objects, still streaming the terminals they were.
	if tb.Root.Ch[0].Leaf != left || tb.Root.Ch[1].Leaf != right {
		t.Fatal("a pane was rebuilt instead of adopted")
	}
	if tb.HCOpts == nil {
		t.Fatal("the tab lost the core it came from")
	}
	// The machine came along: the window that took the tab has the
	// source the panes' healing asks about. The dial completes on the
	// UI thread under load, so wait for it rather than trusting one
	// pump.
	var src *herdrSource
	for i := 0; i < 400; i++ {
		w2.drainWork()
		if s, ok := w2.srcs.get("core").(*herdrSource); ok {
			src = s
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if src == nil {
		t.Fatal("the new window did not dial the core the panes came from")
	}
	for i := 0; i < 400 && src.Status() != SourceOnline; i++ {
		w2.drainWork()
		time.Sleep(5 * time.Millisecond)
	}
	if src.Status() != SourceOnline {
		t.Fatalf("the core is %d, want online", src.Status())
	}
}

// A client tab can exist before the dial answers, and a restored one is
// built from a saved layout: its maps are not necessarily the
// constructor's. Losing a stream is the path that writes them from an
// event, and a nil map there took the whole window down with
// "assignment to entry in nil map" instead of reattaching.
func TestHCPaneLostHealsAZeroClient(t *testing.T) {
	w := newWS(t)
	core := &hcFakeCore{ns: []hc.Terminal{liveTerm("t1", `C://work`, 1)}}
	hu := &hcUI{sub: core}
	tb := &Tab{bounds: map[*PaneNode]ui.Rect{}}
	hu.on = tb
	w.hcSet(tb, hu)
	w.Tabs = append(w.Tabs, tb)
	w.Active = 0

	w.hcPaneLost(tb, hu, &fakePane{title: "t1", hc: "t1"}, "t1")

	// The reattach waits out a blip; the flag keeps it from waking into
	// a test store that is already gone.
	hu.offline = true
	if !strings.Contains(hu.notice, "reattaching") {
		t.Fatalf("notice = %q, want a reattach", hu.notice)
	}
	if hu.err != "" {
		t.Fatalf("a lost stream is not a dead core, err=%q", hu.err)
	}
}
