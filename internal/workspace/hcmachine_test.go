package workspace

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/hc"
)

// stubMachines answers the picker without a core: the rows it would
// show, and what the fetch would have said.
func stubMachines(t *testing.T, set hcMachineSet, err error) {
	t.Helper()
	stubHCResolve(t)
	old := hcMachines
	t.Cleanup(func() { hcMachines = old })
	hcMachines = func(w *Workspace) {
		go func() { w.post(func() { w.hcMachinesBack(set, err) }) }()
	}
}

// Opening a client asks which machine when the core knows more than
// this one, and the row picked decides the machine that comes up.
func TestHCPickMachineOpensThePickedTab(t *testing.T) {
	w, _, _, _ := newHCCore(t)
	w.Tabs = w.Tabs[:0] // no client tab yet
	w.Active = -1
	stubMachines(t, hcMachineSet{
		Local: "dev-pc",
		Machines: []hc.MachineView{
			{Name: "ubuntu-vm", Host: "dev-ubuntu", State: "connected"},
		},
		Terminals: []hc.Terminal{
			{Address: "t1", State: "live"},
			{Address: "ubuntu-vm/t2", State: "live"},
		},
	}, nil)

	oldDial := hcDial
	t.Cleanup(func() { hcDial = oldDial })
	hcDial = func(ctx context.Context, opts hc.Options) (*hc.Conn, hcSource, error) {
		if opts.Machine != "ubuntu-vm" {
			t.Fatalf("dialed machine %q, want the one picked", opts.Machine)
		}
		return nil, &fakeHC{terms: hcVMTerms()}, nil
	}
	stubHCResolve(t, "hc")

	w.openHCClient()
	if w.machineAsk == nil || !w.machineAsk.open {
		t.Fatal("the picker did not open")
	}
	pump(w)
	rows := w.machineAsk.rows
	if len(rows) != 2 {
		t.Fatalf("rows = %+v, want this machine and one other", rows)
	}
	if rows[0].machine != "" || rows[0].name != "dev-pc" || rows[0].terms != 1 {
		t.Fatalf("this machine's row = %+v", rows[0])
	}
	if rows[1].machine != "ubuntu-vm" || rows[1].terms != 1 {
		t.Fatalf("the other row = %+v", rows[1])
	}

	// Pick the other machine: it comes up as a source, and the strip
	// lands in its space.
	w.hcMachinePick(rows[1])
	src, ok := w.srcs.get("ubuntu-vm").(*herdrSource)
	if !ok {
		t.Fatal("the picked machine did not come up")
	}
	for i := 0; i < 400 && src.Status() != SourceOnline; i++ {
		w.drainWork()
		time.Sleep(5 * time.Millisecond)
	}
	if src.Status() != SourceOnline {
		t.Fatalf("the machine is %d, want online", src.Status())
	}
	if got := w.curSpace().Source; got != "ubuntu-vm" {
		t.Fatalf("the strip landed on %q, want the machine's space", got)
	}
	// A machine's tabs are window tabs in its space, never a tab of
	// their own with a second strip inside it.
	for _, tab := range w.Tabs {
		if got := w.tabMachine(tab); got != "ubuntu-vm" {
			t.Fatalf("a tab of %q sits in the machine's space", got)
		}
		if w.hcTabState(tab) != nil {
			t.Fatal("a machine view tab appeared — there is no such tab any more")
		}
	}
	if w.machineAsk != nil {
		t.Fatal("the picker stayed open after a choice")
	}
}

// One machine is not a choice: the picker closes itself and connects
// this machine's core, which is what opening a herdr client always did.
func TestHCPickMachineSkipsASingleMachine(t *testing.T) {
	w, _, _, _ := newHCCore(t)
	w.Tabs = w.Tabs[:0]
	w.Active = -1
	stubMachines(t, hcMachineSet{Local: "dev-pc", Terminals: []hc.Terminal{
		{Address: "t1", State: "live"},
	}}, nil)

	oldDial := hcDial
	t.Cleanup(func() { hcDial = oldDial })
	hcDial = func(ctx context.Context, opts hc.Options) (*hc.Conn, hcSource, error) {
		if opts.Machine != "" {
			t.Fatalf("dialed machine %q, want this one", opts.Machine)
		}
		return nil, &fakeHC{terms: hcTerms()}, nil
	}
	stubHCResolve(t, "hc")

	w.openHCClient()
	pump(w)
	if w.machineAsk != nil {
		t.Fatal("the picker asked about one machine")
	}
	// This machine's core is a machine of its own: a source named for
	// it, with the strip in its space — and no view tab of its own.
	src, ok := w.srcs.get("core").(*herdrSource)
	if !ok {
		t.Fatal("this machine's core never came up")
	}
	for i := 0; i < 400 && src.Status() != SourceOnline; i++ {
		w.drainWork()
		time.Sleep(5 * time.Millisecond)
	}
	if src.Status() != SourceOnline {
		t.Fatalf("the core is %d, want online", src.Status())
	}
	if got := w.curSpace().Source; got != "core" {
		t.Fatalf("the strip landed on %q, want the core's space", got)
	}
	for _, tab := range w.Tabs {
		if w.hcTabState(tab) != nil {
			t.Fatal("a machine view tab appeared — there is no such tab any more")
		}
	}
}

// A machine already open comes forward instead of growing a second tab
// onto the same terminals.
func TestHCOpenMachineFocusesTheOpenTab(t *testing.T) {
	w, hu, tb, _ := newHCCoreOn(t, "ubuntu-vm", liveTerm("ubuntu-vm/t1", "/srv", 1))
	w.hcPickMachine("ubuntu-vm")
	if w.ActiveTab() != tb {
		t.Fatalf("active tab is not the vm tab")
	}
	if hu.on != tb {
		t.Fatal("the tab's client was replaced")
	}
	// Asking again is the same tab, not a second window onto it.
	before := len(w.Tabs)
	w.hcPickMachine("ubuntu-vm")
	if len(w.Tabs) != before {
		t.Fatalf("tabs = %d, want the one already open", len(w.Tabs))
	}
}

// A pane dragged onto another tab stays on its machine: a client tab
// takes only the terminals of the machine it shows, so a foreign pane
// is left where it was rather than joined to a tab that cannot reach
// its terminal.
// addVMTab mounts a client tab on the vm's terminals in w.
func addVMTab(t *testing.T, w *Workspace) *hcUI {
	t.Helper()
	tb := &Tab{bounds: map[*PaneNode]ui.Rect{}, HCOpts: &hc.Options{Machine: "ubuntu-vm"}}
	w.Tabs = append(w.Tabs, tb)
	w.Active = len(w.Tabs) - 1
	hu := &hcUI{sub: &fakeHC{terms: hcVMTerms()}, ids: map[PaneContent]string{}, machine: "ubuntu-vm"}
	hu.on = tb
	w.hcSet(tb, hu)
	w.changed()
	return hu
}

func TestHCPaneWillNotJoinAnotherMachine(t *testing.T) {
	w, _, tbLocal, _ := newHCCore(t, liveTerm("t1", `C:\work`, 1))
	if err := w.hcMount(tbLocal, w.hcTabState(tbLocal), "t1", false, DirH); err != nil {
		t.Fatal(err)
	}
	vm := addVMTab(t, w)
	tbVM := vm.on

	// A pane of the vm's terminals, dropped on the local tab's row.
	foreign := &fakePane{title: "ubuntu-vm/t1", hc: "ubuntu-vm/t1"}
	if w.hcTakes(tbLocal, foreign) {
		t.Fatal("a client tab took a pane of another machine")
	}
	if !w.hcTakes(tbVM, foreign) {
		t.Fatal("the machine's own tab refused its pane")
	}
	if !w.hcTakes(&Tab{}, &fakePane{title: "pwsh"}) {
		t.Fatal("a plain tab refused a local shell")
	}
}

// Tearing a pane out of a client tab keeps its machine: the window that
// takes it dials the same core and adopts the stream, which only works
// if the tab still says which machine it came from.
func TestHCTearOutCarriesTheMachine(t *testing.T) {
	w, _, tb, _ := newHCCoreOn(t, "ubuntu-vm", liveTerm("ubuntu-vm/t1", "/srv", 1))
	if err := w.hcMount(tb, w.hcTabState(tb), "ubuntu-vm/t1", false, DirH); err != nil {
		t.Fatal(err)
	}
	leaf := tb.Leaves()[0]
	w.detachLeafWindow(leaf, 0, 0)
	if tb.HCOpts == nil || tb.HCOpts.Machine != "ubuntu-vm" {
		t.Fatalf("the torn-out tab lost its machine: %+v", tb.HCOpts)
	}
	// The pane itself still streams its terminal, so the window that
	// adopts the tab has something to pair it with.
	if got := hcPaneAddr(leaf.Leaf); got != "ubuntu-vm/t1" {
		t.Fatalf("the pane streams %q", got)
	}
}

// The client names its tab after its mode and machine — unless the user
// renamed it, which is the one title a client must not keep
// overwriting.
func TestHCUserRenameSticks(t *testing.T) {
	w, hu, tb := newHCFixture(t)
	w.hcSelect(hu, "t1")
	if got := tb.Title(); !strings.Contains(got, "herdr ·") {
		t.Fatalf("title = %q, want the mode and the machine", got)
	}
	tb.Rename, tb.named = "work", true
	// A status change re-titles the tab: the user's name survives.
	w.hcSync(hu, hc.Event{Type: "status", Terminal: "t2", Seq: 30})
	if got := tb.Title(); got != "work" {
		t.Fatalf("title = %q, want the user's name", got)
	}
}

// The picker is drawn when it is open: the rows a person chooses
// between, and nothing else.
func TestHCMachineDialogListsTheMachines(t *testing.T) {
	stubHCResolve(t)
	w, _, _, _ := newHCCore(t)
	w.Tabs = w.Tabs[:0]
	w.Active = -1
	oldDial := hcDial
	t.Cleanup(func() { hcDial = oldDial })
	hcDial = func(ctx context.Context, opts hc.Options) (*hc.Conn, hcSource, error) {
		return nil, &fakeHC{terms: hcVMTerms()}, nil
	}
	stubHCResolve(t, "hc")
	w.machineAsk = &hcMachineAsk{open: true, local: "dev-pc", rows: []hcMachineRow{
		{machine: "", name: "dev-pc", terms: 3},
		{machine: "ubuntu-vm", name: "ubuntu-vm", host: "dev-ubuntu", state: "connected", terms: 1},
	}}
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1200, 760)
	tt.Frame()
	texts := strings.Join(tt.Texts(), "|")
	for _, want := range []string{"herdr client", "dev-pc", "ubuntu-vm", "this machine"} {
		if !strings.Contains(texts, want) {
			t.Fatalf("the picker is missing %q: %v", want, tt.Texts())
		}
	}
	// Choosing a row connects that machine and closes the dialog.
	if err := tt.Click("ubuntu-vm"); err != nil {
		t.Fatalf("click the machine: %v", err)
	}
	src, ok := w.srcs.get("ubuntu-vm").(*herdrSource)
	if !ok {
		t.Fatal("the picked machine did not come up")
	}
	// The dial completes on the UI thread under load: wait for it
	// rather than trusting one pump.
	for i := 0; i < 400 && src.Status() != SourceOnline; i++ {
		w.drainWork()
		time.Sleep(5 * time.Millisecond)
	}
	if w.machineAsk != nil {
		t.Fatal("the dialog stayed open")
	}
	if src.Status() != SourceOnline {
		t.Fatalf("the machine is %d, want online", src.Status())
	}
}
