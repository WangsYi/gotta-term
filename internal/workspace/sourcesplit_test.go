package workspace

import (
	"strings"
	"testing"

	"gotta/internal/hc"
)

// A split inside a machine's tab starts its terminal on that machine.
// Without the machine, the local core runs a shell of its own in a
// folder only the far side has — the split that read
// `cannot start "pwsh.exe": the directory name is invalid`.
func TestSplitOnAMachineStartsTheTerminalThere(t *testing.T) {
	testStore(t)
	w := newWS(t)
	core := &hcFakeCore{ns: []hc.Terminal{liveTerm("ubuntu-vm/t1", "/home/dev", 1)}}
	src := newHerdrSource(hc.Options{Machine: "ubuntu-vm"}, core.conn(), core)
	src.layout = hc.Layout{Spaces: []hc.Space{{
		ID: "sp1", Name: "vm", Tabs: []hc.LayoutTab{
			{ID: "tb1", Name: "main", Root: box("ubuntu-vm/t1")},
		},
	}}}
	w.srcs.add(src)

	old := hcBridgePane
	t.Cleanup(func() { hcBridgePane = old })
	hcBridgePane = func(w *Workspace, opts hc.Options, addr string, cols, rows int) (PaneContent, error) {
		return fakeSourcePane(w, addr), nil
	}

	tb := w.openSourceEntry(src, Ref{Group: "sp1", Entry: "tb1"}, "")
	if tb == nil {
		t.Fatal("the space did not open")
	}
	if err := tb.Split(w, DirH, true); err != nil {
		t.Fatalf("split: %v", err)
	}
	pump(w)

	runs := core.runs()
	if len(runs) != 1 {
		t.Fatalf("the core was asked to run %d terminals, want one", len(runs))
	}
	if runs[0].On != "ubuntu-vm" {
		t.Fatalf("the terminal was started with on=%q, want the machine", runs[0].On)
	}
	// The folder is the machine's own: the pane it was split from sits
	// there, and a Linux path is not one this window can name.
	if runs[0].Cwd != "/home/dev" {
		t.Fatalf("started in %q, want the split pane's folder", runs[0].Cwd)
	}
	titles := leafTitles(tb)
	if len(titles) != 2 {
		t.Fatalf("panes = %v, want the split beside the first", titles)
	}
	if !strings.HasPrefix(titles[1], "ubuntu-vm/") {
		t.Fatalf("the new pane streams %q, want a terminal of the machine", titles[1])
	}
}
