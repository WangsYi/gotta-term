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
	// A WSL distro, an SSH host, plus a herdr machine with two spaces:
	// what the navigator looks like once all four blocks have entries.
	w.pushTabIn(&fakePane{title: "arch", cwd: "~"}, "archlinux", w.spaceForMachine("wsl:archlinux"))
	w.pushTabIn(&fakePane{title: "box", cwd: "~"}, "ssh box", w.spaceForMachine("ssh:box"))
	w.addOwnSpace("ssh:box", "build")
	src := newHerdrSource(hc.Options{Machine: "ubuntu-vm"}, nil, &fakeHC{terms: hcTerms()})
	src.layout = hc.Layout{Spaces: []hc.Space{
		{ID: "sp1", Name: "ubuntu-vm"},
		{ID: "sp2", Name: "build", Folder: "/home/dev/build"},
	}}
	w.srcs.add(src)
	// Two of the machine's own tabs in its first space: the strip a herdr
	// space shows, which is where the machine dot used to sit.
	for _, name := range []string{"dev@ubuntu: ~", "dev@ubuntu: ~/build"} {
		n := &PaneNode{Leaf: &fakePane{title: name}, Source: src.Key()}
		w.Tabs = append(w.Tabs, &Tab{Root: n, Focused: n, bounds: map[*PaneNode]ui.Rect{},
			Rename: name, Space: spaceKey("ubuntu-vm", "sp1")})
	}
	w.useSpace(spaceKey("ubuntu-vm", "sp1"))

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
