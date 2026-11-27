package workspace

import (
	"testing"
)

// A new terminal starts in the account's folder: the core's own folder
// is this app's install directory, and nobody keeps their work there.
func TestHCNewTerminalStartsAtHome(t *testing.T) {
	w, hu, _, core := newHCCore(t)
	hu.home = "/home/dev"

	w.hcNewTerminal(hu)
	pump(w)
	runs := core.runs()
	if len(runs) != 1 {
		t.Fatalf("the core ran %d terminals, want 1", len(runs))
	}
	if runs[0].Cwd != "/home/dev" {
		t.Fatalf("new terminal cwd = %q, want the account's folder", runs[0].Cwd)
	}
}

// A split copies the folder of the terminal it splits from; home is only
// the answer when there is nothing to copy.
func TestHCSplitInheritsTheFocusedFolder(t *testing.T) {
	w, hu, tb, core := newHCCore(t, liveTerm("t1", "/srv/api", 1))
	hu.home = "/home/dev"
	if err := w.hcMount(tb, hu, "t1", false, DirH); err != nil {
		t.Fatal(err)
	}

	w.hcSplit(hu, DirH)
	pump(w)
	runs := core.runs()
	if len(runs) != 1 {
		t.Fatalf("the core ran %d terminals, want 1", len(runs))
	}
	if runs[0].Cwd != "/srv/api" {
		t.Fatalf("split cwd = %q, want the focused terminal's folder", runs[0].Cwd)
	}
}

// Nothing focused, nothing to copy: the split falls back to home rather
// than to the core's own folder.
func TestHCSplitWithoutAPaneStartsAtHome(t *testing.T) {
	w, hu, _, core := newHCCore(t)
	hu.home = "/home/dev"

	w.hcSplit(hu, DirH)
	pump(w)
	runs := core.runs()
	if len(runs) != 1 {
		t.Fatalf("the core ran %d terminals, want 1", len(runs))
	}
	if runs[0].Cwd != "/home/dev" {
		t.Fatalf("split cwd = %q, want the account's folder", runs[0].Cwd)
	}
}
