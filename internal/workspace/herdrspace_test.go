package workspace

import (
	"strings"
	"testing"
	"time"

	"gotta/internal/hc"
	"gotta/internal/i18n"
)

// A document written by herdr-app often names neither the space nor its
// folder: the space is still somewhere, and herdr names one after its
// first terminal. Reading the terminal's folder is what keeps every
// unnamed space from reading "Space".
func TestUnnamedSpacesAreNamedByTheirFirstTerminal(t *testing.T) {
	testStore(t)
	core := &realcloseCore{terms: []hc.Terminal{
		{Address: "box-01/t1", State: "live", Cwd: "/home/dev"},
	}}
	src := newHerdrSource(hc.Options{Machine: "box-01"}, core.conn(), &fakeHC{terms: core.terms})
	src.layout = hc.Layout{Spaces: []hc.Space{{
		ID: "sp1",
		Tabs: []hc.LayoutTab{{ID: "tb1", Root: &hc.PaneBox{Type: "block",
			Content: &hc.BoxContent{Terminal: "t1"}}}},
	}}}
	src.lver = 1

	gs := src.Groups()
	if len(gs) != 1 {
		t.Fatalf("groups = %d, want the one space", len(gs))
	}
	// The document spells the terminal bare; the core this window
	// reaches answers "machine/t1".
	if gs[0].Name != "dev" {
		t.Fatalf("space name = %q, want the folder's tail", gs[0].Name)
	}
	if gs[0].Detail != "/home/dev" {
		t.Fatalf("space folder = %q, want the terminal's folder", gs[0].Detail)
	}

	// Nothing to go by at all: the spaces still tell each other apart.
	src.layout = hc.Layout{Spaces: []hc.Space{{ID: "sp1"}, {ID: "sp2"}}}
	gs = src.Groups()
	if len(gs) != 2 || gs[0].Name == gs[1].Name {
		t.Fatalf("names = %q, %q, want two different ones", gs[0].Name, gs[1].Name)
	}
	if gs[0].Name != i18n.T("gotta.outline.space_n", 1) || gs[1].Name != i18n.T("gotta.outline.space_n", 2) {
		t.Fatalf("names = %q, %q, want their places in the list", gs[0].Name, gs[1].Name)
	}
}

// Under Workspace-First + Plan A, spaces live locally without writing a
// remote herdr-app document, and tabs from any core live inside them.
func TestANewSpaceLandsInTheMachinesDocument(t *testing.T) {
	w, _, core, _ := machineReady(t)

	sp := w.addOwnSpace("", "scratch")

	if got, want := w.curSpaceKey(), sp.Key; got != want {
		t.Fatalf("strip shows %q, want the new space %q", got, want)
	}
	if sp.Source != "" || sp.Herdr {
		t.Fatalf("Workspace-First space must not lock to machine: %+v", sp)
	}
	if core.docCount() != 0 {
		t.Fatalf("Plan A created %d doc writes, want 0", core.docCount())
	}
}

// Renaming a space updates Gotta's local workspace state cleanly without
// mutating a remote herdr-app document.
func TestRenamingAHerdrSpaceWritesTheDocument(t *testing.T) {
	w, _, core, _ := machineReady(t)
	sp := w.addOwnSpace("", "checkout")

	w.renameOwnSpace("", sp.ID, "deploy")

	got := w.spaceOf(sp.Key)
	if got == nil || got.Name != "deploy" {
		t.Fatalf("renamed space = %+v, want deploy", got)
	}
	if core.docCount() != 0 || w.srcErr != "" {
		t.Fatalf("unexpected docCount=%d srcErr=%q", core.docCount(), w.srcErr)
	}
}

// Closing a user group confirms first, then closes its tabs and ends every
// herdr terminal held by its leaves without touching DocNameHerdr.
func TestClosingASpaceAsksFirst(t *testing.T) {
	w, _, core, tb := machineReady(t)
	sp := w.addOwnSpace("", "checkout")
	tb.Space = sp.Key
	w.useSpace(sp.Key)

	w.confirmCloseSpace(sp)

	if w.ask == nil || !w.ask.open {
		t.Fatal("closing a space did not ask")
	}
	if !strings.Contains(w.ask.message, "checkout") {
		t.Fatalf("the ask reads %q, want it to name the space", w.ask.message)
	}
	time.Sleep(50 * time.Millisecond)
	if k := core.kills(); len(k) != 0 {
		t.Fatalf("killed %v before the ask was answered", k)
	}
	if n := len(w.spaceTabs(sp.Key)); n != 1 {
		t.Fatalf("the space holds %d tabs, want the one still open", n)
	}

	w.ask.onYes()

	untilReal(t, "the space's tab to end", func() bool { return len(core.kills()) == 2 })
	if n := len(w.spaceTabs(sp.Key)); n != 0 {
		t.Fatalf("the space holds %d tabs after closing, want none", n)
	}
	if core.docCount() != 0 {
		t.Fatalf("Plan A close wrote %d remote docs, want 0", core.docCount())
	}
	if w.curSpaceKey() != spaceKey("", localSpaceID) {
		t.Fatalf("strip shows %q, want this machine's default space", w.curSpaceKey())
	}
}
