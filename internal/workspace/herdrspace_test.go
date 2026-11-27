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

// A space made on a herdr machine is written into that machine's
// document, where herdr-app reads it too, and the window switches to it.
func TestANewSpaceLandsInTheMachinesDocument(t *testing.T) {
	w, src, core, _ := machineReady(t)

	w.addSourceSpace(src, "scratch")

	doc := core.lastDoc()
	if len(doc.Spaces) != 2 {
		t.Fatalf("document holds %d spaces, want the old one and the new", len(doc.Spaces))
	}
	sp := doc.Spaces[1]
	if sp.Name != "scratch" || sp.ID == "" {
		t.Fatalf("new space = %+v, want a named one", sp)
	}
	if n := len(sp.Tabs); n != 0 {
		t.Fatalf("new space holds %d tabs, want none", n)
	}
	if got, want := w.curSpaceKey(), spaceKey("box-01", sp.ID); got != want {
		t.Fatalf("strip shows %q, want the new space %q", got, want)
	}
	if got := len(src.layoutOf().Spaces); got != 2 {
		t.Fatalf("in-memory layout holds %d spaces, want both", got)
	}
	if g := src.Groups()[1]; g.Name != "scratch" {
		t.Fatalf("the outline reads %q, want the document's name", g.Name)
	}
}

// Renaming a herdr space is a write to its machine, not a window
// setting: herdr-app shows the same name.
func TestRenamingAHerdrSpaceWritesTheDocument(t *testing.T) {
	w, src, core, _ := machineReady(t)

	w.renameSourceSpace(WSpace{Key: spaceKey("box-01", "sp1"), Source: "box-01", ID: "sp1", Name: "checkout"}, "deploy")

	if sp := core.lastDoc().SpaceOf("sp1"); sp == nil || sp.Name != "deploy" {
		t.Fatalf("document space = %+v, want the new name", sp)
	}
	if g := src.Groups()[0]; g.Name != "deploy" {
		t.Fatalf("the outline reads %q, want the document's name", g.Name)
	}
	if w.srcErr != "" {
		t.Fatalf("rename reported %q", w.srcErr)
	}
}

// Closing a space is not undoable — its tabs end and a herdr space
// leaves the machine's document — so it asks before anything closes.
func TestClosingASpaceAsksFirst(t *testing.T) {
	w, _, core, _ := machineReady(t)
	sp := WSpace{Key: spaceKey("box-01", "sp1"), Source: "box-01", ID: "sp1", Name: "checkout"}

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
	if w.curSpaceKey() != spaceKey("", localSpaceID) {
		t.Fatalf("strip shows %q, want this machine's default space", w.curSpaceKey())
	}
}
