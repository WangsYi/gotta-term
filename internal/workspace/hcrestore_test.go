package workspace

import (
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/hc"
)

// A client tab is saved as the core it watched, not as a pile of local
// shells: its panes are streams, and the terminals they stream live on
// the core, not here.
func TestPackTabKeepsTheCoreNotTheShells(t *testing.T) {
	w, hu, tb, _ := newHCCore(t, liveTerm("t1", `C://a`, 1))
	if err := w.hcMount(tb, hu, "t1", false, DirH); err != nil {
		t.Fatal(err)
	}
	hu.opts = hc.Options{Wsl: "archlinux"}
	hu.label = "arch"
	tb.Rename, tb.named = "arch (mine)", true

	st := packTab(w, tb)
	if st.HC == nil {
		t.Fatal("a client tab was saved without its core")
	}
	if st.Root != nil {
		t.Fatal("a client tab's panes were saved as local shells")
	}
	if st.HC.Label != "arch" || st.HC.Wsl != "archlinux" {
		t.Fatalf("saved core = %+v", st.HC)
	}
	if !st.Named || st.Rename != "arch (mine)" {
		t.Fatalf("saved name = %q (named %v)", st.Rename, st.Named)
	}

	// A local tab still saves its tree.
	w2, _, _, _ := newHCCore(t)
	local := w2.Tabs[0]
	local.Root = &PaneNode{Leaf: &fakePane{title: "shell"}}
	st2 := packTab(w2, local)
	if st2.HC != nil || st2.Root == nil {
		t.Fatalf("a local tab saved as %+v", st2)
	}
}
func TestSavedStateKeepsTheClientTab(t *testing.T) {
	testStore(t)
	t.Setenv("GOTTA_STATE", filepath.Join(t.TempDir(), "workspace.json"))

	w := newWS(t)
	opts := hc.Options{Wsl: "archlinux"}
	tb := &Tab{bounds: map[*PaneNode]ui.Rect{}, HCOpts: &opts}
	hu := newHCUI()
	hu.opts = opts
	hu.label = "arch"
	hu.on = tb
	tb.Rename = "arch (mine)"
	tb.named = true
	w.hcSet(tb, hu)
	w.Tabs = append(w.Tabs, tb)

	// What the window hands the file as it closes.
	closed := PackTabs(w)
	if err := SaveWindows(closed, nil); err != nil {
		t.Fatal(err)
	}
	saved := Load()
	if saved == nil || len(saved.Tabs) != 2 {
		t.Fatalf("state = %+v", saved)
	}
	var client *TabState
	for i := range saved.Tabs {
		if saved.Tabs[i].HC != nil {
			client = &saved.Tabs[i]
		}
	}
	if client == nil {
		t.Fatal("the client tab was not saved")
	}
	if client.Rename != "arch (mine)" || !client.Named || client.HC.Wsl != "archlinux" {
		t.Fatalf("saved client = %+v", client)
	}
}

// A local pane's name is the person's too, and a restart brings it back
// with the pane.
func TestLocalPaneNameSurvivesARestart(t *testing.T) {
	w := newWS(t)
	tb := w.ActiveTab()
	tb.Focused.Name = "build"
	st := packNode(tb.Root)
	if st.Name != "build" {
		t.Fatalf("packed name = %q", st.Name)
	}
	root, err := w.rebuild(st)
	if err != nil {
		t.Fatal(err)
	}
	if root.Name != "build" {
		t.Fatalf("restored name = %q", root.Name)
	}
}

// A name belongs to the terminal, so it is still there when the app
// starts again and dials the same core.
func TestPaneNameSurvivesARestart(t *testing.T) {
	w, hu, tb, core := newHCCore(t, liveTerm("t3", "/srv", 100))
	if err := w.hcMount(tb, hu, "t3", false, DirH); err != nil {
		t.Fatal(err)
	}
	hu.names = map[string]string{"t3": "build"}
	hcRememberName(hu.opts, "t3", 100, "build")

	// The app restarts: a new client, same core, same terminal.
	again := newHCUI()
	again.sub = core
	again.opts = hu.opts
	again.seedNames()

	term := core.Get("t3")
	if term == nil {
		t.Fatal("the terminal is gone")
	}
	if got := again.paneName(*term); got != "build" {
		t.Fatalf("name after a restart = %q, want build", got)
	}

	// Reset forgets it for good, not just until the next launch.
	hcRememberName(hu.opts, "t3", 100, "")
	third := newHCUI()
	third.sub = core
	third.opts = hu.opts
	third.seedNames()
	if got := third.paneName(*term); got == "build" {
		t.Fatal("a reset name came back after a restart")
	}
}

// The core hands an address out again after a restart; a name given to
// the old terminal must not land on the new one.
func TestPaneNameDoesNotFollowTheAddress(t *testing.T) {
	_, hu, _, core := newHCCore(t, liveTerm("t3", "/srv", 100))
	hcRememberName(hu.opts, "t3", 100, "build")

	// Same address, a newer terminal behind it.
	other := &hcFakeCore{ns: []hc.Terminal{liveTerm("t3", "/srv", 900)}}
	again := newHCUI()
	again.sub = other
	again.opts = hu.opts
	again.seedNames()

	term := other.Get("t3")
	if got := again.paneName(*term); got == "build" {
		t.Fatal("an old name followed the address to a new terminal")
	}
	_ = core
}
