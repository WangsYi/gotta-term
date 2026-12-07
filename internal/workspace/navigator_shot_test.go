package workspace

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/hc"
)

func TestNavigatorShot(t *testing.T) {
	testStore(t)
	w := newWS(t)
	// Two user groups with mixed environments + a connected herdr core with
	// an unmounted orphan terminal so the Connections tray, group colors, and
	// environment capsules all appear together.
	be := w.addOwnSpace("", "Backend")
	w.setOwnSpaceColour("", be.ID, "blue")
	ops := w.addOwnSpace("", "Ops")
	w.setOwnSpaceColour("", ops.ID, "green")
	w.pushTabIn(&fakePane{title: "arch", cwd: "~"}, "archlinux", be.Key)
	src := newHerdrSource(hc.Options{Machine: "ubuntu-vm"}, nil, &fakeHC{terms: hcTerms()})
	w.srcs.add(src)
	for _, name := range []string{"dev@ubuntu: ~", "dev@ubuntu: ~/build"} {
		n := &PaneNode{Leaf: &fakePane{title: name}, Source: src.Key()}
		w.Tabs = append(w.Tabs, &Tab{Root: n, Focused: n, bounds: map[*PaneNode]ui.Rect{},
			Rename: name, Space: ops.Key})
	}
	w.useSpace(ops.Key)

	w.explorerFor().width = 30
	tt := frameOutline(w)
	tt.Frame()
	out := filepath.Join("..", "..", "test-artifacts", "nav-open.png")
	os.MkdirAll(filepath.Dir(out), 0o755)
	f, err := os.Create(out)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
	f.Close()

	// Sidebar away: the chip and the + that connects a machine.
	w.explorerOpen = false
	if e := w.explorerFor(); e != nil {
		e.frac, e.seen = 0, true
	}
	tt.Frame()
	tt.Frame()
	out2 := filepath.Join("..", "..", "test-artifacts", "nav-closed.png")
	f2, err := os.Create(out2)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f2, tt.Image()); err != nil {
		t.Fatal(err)
	}
	f2.Close()
	t.Logf("wrote %s, %s", out, out2)
}
