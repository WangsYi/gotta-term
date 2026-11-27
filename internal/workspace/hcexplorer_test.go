package workspace

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/hc"
	"gotta/internal/termview"
)

// hcFocusPane puts a herdr attach pane in front without starting an
// attach process: the terminal address and the client's pane map are
// all the explorer needs to follow its cwd.
func hcFocusPane(hu *hcUI, tb *Tab, addr string) *termview.Pane {
	p := &termview.Pane{HCTerminal: addr}
	hu.ids[p] = addr
	tb.Focused = &PaneNode{Leaf: p}
	tb.Root = tb.Focused
	return p
}

// A herdr pane's own session runs from gotta's folder; the explorer
// must follow the cwd the core reports for the terminal it streams.
func TestHCExplorerFollowsTheTerminalCWD(t *testing.T) {
	dir := t.TempDir()
	w, hu, tb, _ := newHCCore(t, liveTerm("t1", dir, 1))
	hcFocusPane(hu, tb, "t1")

	e := w.newExplorer()
	w.followFocusedPane(e)

	if e.fsys != nil {
		t.Fatalf("a local core mounted a remote fs: %v", e.fsLabel)
	}
	if got, want := filepath.Clean(e.reveal), filepath.Clean(dir); got != want {
		t.Fatalf("reveal = %q, want the terminal's cwd %q", got, want)
	}
	if got, want := filepath.Clean(e.root), filepath.Clean(dir); got != want {
		t.Fatalf("root = %q, want %q", got, want)
	}
}

// Auto-follow is the other door into the same path: explorerFor calls
// followFocusedPane on every frame while the setting is on.
func TestHCExplorerAutoFollowRootsOnTheTerminal(t *testing.T) {
	dir := t.TempDir()
	w, hu, tb, _ := newHCCore(t, liveTerm("t1", dir, 1))
	hcFocusPane(hu, tb, "t1")

	e := w.newExplorer()
	e.SetAuto(true)
	w.explorer = e
	w.explorerFor()

	if e.tree == nil {
		t.Fatal("auto-follow mounted no tree")
	}
	if got, want := filepath.Clean(e.root), filepath.Clean(dir); got != want {
		t.Fatalf("root = %q, want the terminal's cwd %q", got, want)
	}
}

// A WSL core reports /mnt/c/… : that is the Windows drive the explorer
// can actually read, not a UNC path into the distro.
func TestHCExplorerFollowsAWSLTerminalsMntPath(t *testing.T) {
	dir := t.TempDir()
	vol := filepath.VolumeName(dir)
	if len(vol) < 2 {
		t.Skip("cwd has no drive letter")
	}
	rest := strings.TrimLeft(strings.TrimPrefix(dir, vol), `\/`)
	mnt := "/mnt/" + strings.ToLower(vol[:1]) + "/" + strings.ReplaceAll(rest, `\`, "/")

	w, hu, tb, _ := newHCCore(t, liveTerm("t1", mnt, 1))
	hu.opts = hc.Options{Wsl: "archlinux"}
	hcFocusPane(hu, tb, "t1")

	e := w.newExplorer()
	w.followFocusedPane(e)

	if e.fsys != nil {
		t.Fatalf("/mnt cwd mounted a remote fs: %v", e.fsLabel)
	}
	if got, want := filepath.Clean(e.reveal), filepath.Clean(dir); got != want {
		t.Fatalf("reveal = %q, want the Windows path %q (from %q)", got, want, mnt)
	}
}

// A pane dragged into another window tab still knows its terminal, so
// the explorer finds its owning client rather than the tab in front.
func TestHCExplorerFindsAPaneInAnotherTab(t *testing.T) {
	dir := t.TempDir()
	w, hu, tb, _ := newHCCore(t, liveTerm("t1", dir, 1))
	p := hcFocusPane(hu, tb, "t1")

	other := &Tab{bounds: map[*PaneNode]ui.Rect{}}
	other.Focused = &PaneNode{Leaf: p}
	other.Root = other.Focused
	w.Tabs = append(w.Tabs, other)
	w.Active = len(w.Tabs) - 1

	got, cwd := w.hcFocusedCWD(p)
	if got != hu || cwd != dir {
		t.Fatalf("focused terminal = (%p, %q), want (%p, %q)", got, cwd, hu, dir)
	}
}

// A terminal that has not reported a cwd yet follows the core
// account's home, not the attach client's folder.
func TestHCExplorerFallsBackToTheCoreHome(t *testing.T) {
	home := t.TempDir()
	w, hu, tb, _ := newHCCore(t, liveTerm("t1", "", 1))
	hu.home = home
	p := hcFocusPane(hu, tb, "t1")

	if _, cwd := w.hcFocusedCWD(p); cwd != home {
		t.Fatalf("cwd = %q, want the core home %q", cwd, home)
	}
	w.followFocusedPane(w.newExplorer())
}

// A pane that is not a herdr terminal keeps the ordinary session rules:
// the explorer must not mistake a local shell for a core terminal.
func TestHCExplorerLeavesLocalPanesAlone(t *testing.T) {
	w, _, tb, _ := newHCCore(t)
	p := &termview.Pane{}
	tb.Focused = &PaneNode{Leaf: p}
	tb.Root = tb.Focused

	if hu, cwd := w.hcFocusedCWD(p); hu != nil || cwd != "" {
		t.Fatalf("a local pane resolved to a herdr terminal: %p %q", hu, cwd)
	}
}

// The explorer's "cd to directory" must speak the herdr shell's path
// language: a WSL distro sees /mnt/<drive> and its UNC root as /…,
// while a local core keeps its Windows path.
func TestHCCDPathForWSLAndLocalCores(t *testing.T) {
	wsl := &hcUI{opts: hc.Options{Wsl: "archlinux"}}
	local := &hcUI{}
	for _, tc := range []struct {
		hu      *hcUI
		in, want string
	}{
		{wsl, `C:\Users\dev\work`, "/mnt/c/Users/dev/work"},
		{wsl, `\\wsl.localhost\archlinux\home\dev`, "/home/dev"},
		{wsl, `//wsl$\archlinux\srv\api`, "/srv/api"},
		{wsl, "/home/dev", "/home/dev"},
		{local, `C:\Users\dev\work`, `C:\Users\dev\work`},
	} {
		if got := hcCDPath(tc.hu, tc.in); got != tc.want {
			t.Errorf("hcCDPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
