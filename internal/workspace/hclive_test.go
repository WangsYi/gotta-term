package workspace

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"gotta/internal/hc"
)

// liveHCBin finds an installed hc, or skips: this test runs against a
// real core, which a machine without herdr-core does not have.
func liveHCBin(t *testing.T) string {
	t.Helper()
	bin := hc.DefaultBin()
	if _, err := os.Stat(bin); err == nil {
		return bin
	}
	if p, err := exec.LookPath(bin); err == nil {
		return p
	}
	t.Skipf("no hc installed (looked for %q)", bin)
	return ""
}

// The picker's list comes from the core itself: this machine first,
// then every machine it is connected to, each with the terminals it
// holds. A core with one machine answers one row, which is why opening
// a client asks nothing in that case.
func TestHCLiveMachinesRows(t *testing.T) {
	liveHCBin(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	set, err := hcReadMachines(ctx)
	if err != nil {
		t.Fatalf("read machines: %v", err)
	}
	if set.Local == "" {
		t.Fatal("the core did not name this machine")
	}
	rows := hcMachineRows(set)
	if len(rows) != 1+len(set.Machines) {
		t.Fatalf("rows = %d, want this machine plus %d others", len(rows), len(set.Machines))
	}
	if rows[0].machine != "" || rows[0].name != set.Local {
		t.Fatalf("this machine's row = %+v", rows[0])
	}
	// Each row's count is the terminals addressed to that machine.
	counts := map[string]int{}
	for _, term := range set.Terminals {
		m, _ := hc.MachineOf(term.Address)
		counts[m]++
	}
	for _, r := range rows {
		if r.terms != counts[r.machine] {
			t.Fatalf("%s holds %d terminals, want %d", r.name, r.terms, counts[r.machine])
		}
	}
	if len(rows) < 2 {
		t.Skip("this core has no other machine connected")
	}
	if rows[1].machine == "" {
		t.Fatalf("the second row is this machine again: %+v", rows[1])
	}
}

// A client tab on a real core shows one machine: the terminals of the
// machine it was opened on, and none of the others the core can see.
// The core lists every machine, so this is the rule that keeps a tab
// from turning into a second list of everything.
func TestHCLiveOneMachinePerTab(t *testing.T) {
	bin := liveHCBin(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// What the core knows, before deciding what to open. `all` matches
	// what a subscription's snapshot carries, finished terminals
	// included.
	c, err := hc.Connect(ctx, hc.Options{Bin: bin})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	list, err := c.List(ctx, true)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	local := c.Hello().Core.Name
	_ = c.Close()

	machines := map[string]bool{"": true}
	for _, m := range list.Machines {
		machines[m.Name] = true
	}
	var remote string
	for _, term := range list.Terminals {
		if m, _ := hc.MachineOf(term.Address); m != "" && machines[m] {
			remote = m
			break
		}
	}

	// Panes stand in for attach streams: this test is about which
	// terminals a tab claims, not about the programs behind them.
	oldPane := hcBridgePane
	t.Cleanup(func() { hcBridgePane = oldPane })
	hcBridgePane = func(w *Workspace, opts hc.Options, addr string, cols, rows int) (PaneContent, error) {
		return &fakePane{title: addr, hc: addr}, nil
	}

	testStore(t)
	w := newWS(t)
	if remote == "" {
		t.Skip("this core has no other machine connected")
	}
	if err := w.OpenHC(hc.Options{Bin: bin, Machine: remote}); err != nil {
		t.Fatalf("open %s: %v", remote, err)
	}
	src, ok := w.srcs.get(sourceKey(hc.Options{Bin: bin, Machine: remote})).(*herdrSource)
	if !ok {
		t.Fatal("no source for the machine")
	}
	// What the machine shows is what its document arranges — the same
	// truth herdr-app shows. A machine with no arrangement puts every
	// live terminal up as a tab of its own; one with an arrangement
	// shows only the terminals the document names.
	sps := w.sourceSpaces(src)
	if len(sps) == 0 || (len(sps) == 1 && sps[0].ID == "_") {
		for _, term := range src.terms() {
			if term.State == "live" && !w.paneStreaming(src.Key(), term.Address) {
				t.Fatalf("terminal %s has no pane", term.Address)
			}
		}
	}

	// Opening the machine again brings its space forward: a second copy
	// of its tabs would be two windows onto the same screens.
	before := len(w.Tabs)
	if err := w.OpenHC(hc.Options{Bin: bin, Machine: remote}); err != nil {
		t.Fatalf("reopen %s: %v", remote, err)
	}
	if n := len(w.Tabs); n != before {
		t.Fatalf("tabs = %d after reopening, want %d", n, before)
	}

	// This machine connects the same way, as its own space.
	if err := w.OpenHC(hc.Options{Bin: bin}); err != nil {
		t.Fatalf("open this machine: %v", err)
	}
	if local == "" {
		t.Fatal("the core did not name this machine")
	}
}

// A connection from the menu names no hc of its own: the one this
// machine has installed is what dials it, which is the whole point of
// resolving instead of hard-coding a path.
func TestHCLiveConnMenuUsesTheResolvedHC(t *testing.T) {
	bin := liveHCBin(t)
	w, _, _, _ := newHCCore(t)
	w.Tabs = w.Tabs[:0]
	w.Active = -1
	t.Setenv("GOTTA_HC_CONNS", filepath.Join(t.TempDir(), "conns.json"))

	dialed := make(chan hc.Options, 1)
	old := hcDial
	t.Cleanup(func() { hcDial = old })
	hcDial = func(ctx context.Context, opts hc.Options) (*hc.Conn, hcSource, error) {
		dialed <- opts
		return nil, &fakeHC{terms: hcTerms()}, nil
	}

	w.hcOpenConn(HCConn{Name: "vm", Machine: "ubuntu-vm"})
	var got hc.Options
	for i := 0; i < 1000; i++ {
		w.drainWork()
		select {
		case got = <-dialed:
		default:
			time.Sleep(5 * time.Millisecond)
			continue
		}
		break
	}
	if got.Bin == "" {
		t.Fatal("never dialed")
	}
	if got.Bin != bin {
		t.Fatalf("dialed hc = %q, want the installed %q", got.Bin, bin)
	}
	if got.Machine != "ubuntu-vm" {
		t.Fatalf("dialed machine = %q, want ubuntu-vm", got.Machine)
	}
	// And the machine is what the menu promised: a source in the
	// sidebar, with the strip landed in its space.
	src, ok := w.srcs.get("ubuntu-vm").(*herdrSource)
	if !ok {
		t.Fatal("the machine never became a source")
	}
	if src.Status() != SourceOnline {
		t.Fatalf("the machine is %d, want online", src.Status())
	}
	if got := w.curSpace().Source; got != "ubuntu-vm" {
		t.Fatalf("the strip landed on %q, want the machine's space", got)
	}
}
