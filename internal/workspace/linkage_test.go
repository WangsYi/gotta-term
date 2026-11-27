package workspace

import (
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/hc"
	"gotta/internal/session"
	"gotta/internal/termview"
	"gotta/internal/theme"
	"gotta/internal/vfs"
)

// spacePane puts a herdr space's pane in front: a bridged terminal with
// a source key, the way openSourceEntry leaves it.
func spacePane(t *testing.T, w *Workspace, src *herdrSource, addr string) *PaneNode {
	t.Helper()
	sess := &session.Session{}
	p, err := termview.NewOn(sess, theme.Dark)
	if err != nil {
		t.Fatal(err)
	}
	p.HCTerminal = addr
	n := &PaneNode{Leaf: p, Source: src.Key()}
	tab := &Tab{Root: n, Focused: n, bounds: map[*PaneNode]ui.Rect{}, Space: spaceKey(src.Key(), "sp1")}
	w.Tabs = append(w.Tabs, tab)
	w.Active = indexOfTab(w.Tabs, tab)
	return n
}

// The explorer follows a herdr space's pane the way it follows a client
// tab's: the machine's terminal says where it stands, and the machine
// says which filesystem that is. Before this the pane looked like a
// local attach client and the tree snapped back to this machine.
func TestExplorerFollowsAHerdrSpacePane(t *testing.T) {
	testStore(t)

	t.Run("ssh", func(t *testing.T) {
		w := newWS(t)
		src := newHerdrSource(hc.Options{Machine: "box-01"}, nil, &fakeHC{terms: []hc.Terminal{
			{Address: "t1", State: "live", Cwd: "/home/dev/src"},
		}})
		w.srcs.add(src)
		spacePane(t, w, src, "t1")

		e := w.explorerFor()
		e.auto = true
		w.explorerFor()
		// The tree lands after the ssh home probe; what is decided here
		// is the filesystem the pane belongs to.
		if got := w.Explorer().fsLabel; got != "ssh:box-01" {
			t.Fatalf("explorer rooted on %q, want the machine's filesystem", got)
		}
	})

	t.Run("wsl", func(t *testing.T) {
		w := newWS(t)
		src := newHerdrSource(hc.Options{Wsl: "Ubuntu-22.04"}, nil, &fakeHC{terms: []hc.Terminal{
			{Address: "t1", State: "live", Cwd: "/home/dev/src"},
		}})
		w.srcs.add(src)
		spacePane(t, w, src, "t1")

		e := w.explorerFor()
		e.auto = true
		w.explorerFor()
		if got := w.Explorer().fsLabel; got != "wsl:Ubuntu-22.04" {
			t.Fatalf("explorer rooted on %q, want the distro", got)
		}
	})

	t.Run("local core", func(t *testing.T) {
		w := newWS(t)
		src := newHerdrSource(hc.Options{}, nil, &fakeHC{terms: []hc.Terminal{
			{Address: "t1", State: "live", Cwd: `C:\src\app`},
		}})
		w.srcs.add(src)
		spacePane(t, w, src, "t1")

		e := w.explorerFor()
		e.auto = true
		w.explorerFor()
		if got, want := w.Explorer().root, filepath.FromSlash(`C:\src\app`); got != want {
			t.Fatalf("explorer root = %q, want %q", got, want)
		}
	})

	// A terminal the machine has no record of is no reason to root a
	// remote pane on this machine: the tree keeps what it has.
	t.Run("unknown terminal", func(t *testing.T) {
		w := newWS(t)
		src := newHerdrSource(hc.Options{Machine: "box-01"}, nil, &fakeHC{})
		w.srcs.add(src)
		spacePane(t, w, src, "gone")

		e := w.explorerFor()
		e.auto = true
		e.fsLabel = "ssh:kept"
		w.explorerFor()
		if got := w.Explorer().fsLabel; got != "ssh:kept" {
			t.Fatalf("explorer moved to %q on a pane with no cwd", got)
		}
	})
}

// The strip's + inside a herdr space asks that machine for a terminal:
// a local shell there would be another machine's tab in the space.
func TestNewTabInAHerdrSpaceStaysOnTheMachine(t *testing.T) {
	testStore(t)
	w := newWS(t)
	src := newHerdrSource(hc.Options{Machine: "box-01"}, nil, &fakeHC{terms: []hc.Terminal{
		{Address: "t1", State: "live", Cwd: "/home/dev/src"},
	}})
	src.layout = hc.Layout{Spaces: []hc.Space{{ID: "sp1", Name: "checkout"}}}
	w.srcs.add(src)

	oldStart, oldBridge := hcStartTerminal, hcBridgePane
	t.Cleanup(func() { hcStartTerminal, hcBridgePane = oldStart, oldBridge })
	asked := 0
	hcStartTerminal = func(hs *herdrSource, cwd string) (*PaneSpec, error) {
		asked++
		return &PaneSpec{Source: hs.Key(), Term: "t9"}, nil
	}
	hcBridgePane = func(ws *Workspace, opts hc.Options, addr string, cols, rows int) (PaneContent, error) {
		return &fakePane{title: addr}, nil
	}

	n := spacePane(t, w, src, "t1")
	before := len(w.Tabs)
	_ = w.addTabLike(n)
	// This source has no core behind it (the fixture is a terminal set,
	// not a link): the machine path answers with that, and — the point
	// of the test — no local shell lands in the herdr space.
	if asked != 0 {
		t.Fatalf("hcStartTerminal answered a tab request: %d", asked)
	}
	if got := len(w.Tabs); got != before {
		t.Fatalf("tabs = %d, want the window unchanged", got)
	}
	if w.srcErr == "" {
		t.Fatal("the tab request did not go to the machine")
	}
}

// The git panel follows the same pane: git runs where the terminal
// stands, not in this window's folder.
func TestGitFollowsAHerdrSpacePane(t *testing.T) {
	testStore(t)
	w := newWS(t)
	src := newHerdrSource(hc.Options{Machine: "box-01"}, nil, &fakeHC{terms: []hc.Terminal{
		{Address: "t1", State: "live", Cwd: "/home/dev/src"},
	}})
	w.srcs.add(src)
	spacePane(t, w, src, "t1")

	tgt := w.gitTarget()
	if tgt == nil {
		t.Fatal("no repo context for a herdr space's pane")
	}
	if tgt.kind != "ssh" || tgt.host != "box-01" || tgt.dir != "/home/dev/src" {
		t.Fatalf("git bound to %+v, want ssh box-01 at the terminal's folder", tgt)
	}
}

// A local core's terminal is this machine's business: the panel runs
// git here, in the folder the machine reports.
func TestGitFollowsALocalCorePane(t *testing.T) {
	testStore(t)
	w := newWS(t)
	src := newHerdrSource(hc.Options{}, nil, &fakeHC{terms: []hc.Terminal{
		{Address: "t1", State: "live", Cwd: `C:\src\app`},
	}})
	w.srcs.add(src)
	spacePane(t, w, src, "t1")

	tgt := w.gitTarget()
	if tgt == nil || tgt.kind != "local" || tgt.dir != filepath.FromSlash(`C:\src\app`) {
		t.Fatalf("git bound to %+v, want the local folder", tgt)
	}
}

// A shell that cd'd moves the folder the panel and the tree follow: the
// core reports the start folder in cwd and the live one in foreground.cwd,
// and following the first pins a pane to where it was opened — the bug
// that showed "not a git repository" for a shell standing in one.
func TestGitFollowsAShellsCurrentFolder(t *testing.T) {
	testStore(t)
	w := newWS(t)
	src := newHerdrSource(hc.Options{Machine: "box-01"}, nil, &fakeHC{terms: []hc.Terminal{{
		Address: "t1", State: "live", Cwd: "/home/dev",
		Foreground: &hc.Foreground{Name: "bash", Cwd: "/home/dev/proj"},
	}}})
	w.srcs.add(src)
	spacePane(t, w, src, "t1")

	tgt := w.gitTarget()
	if tgt == nil || tgt.kind != "ssh" || tgt.dir != "/home/dev/proj" {
		t.Fatalf("git bound to %+v, want the shell's current folder", tgt)
	}
	if _, cwd := w.sourceFocusedCWD(w.ActiveTab().Focused.Leaf); cwd != "/home/dev/proj" {
		t.Fatalf("the explorer follows %q, want the shell's current folder", cwd)
	}
}

func TestGitSSHTargetCarriesSSHFSAndPreservesPosixSubpaths(t *testing.T) {
	testStore(t)
	w := newWS(t)
	src := newHerdrSource(hc.Options{Machine: "box-01"}, nil, &fakeHC{terms: []hc.Terminal{
		{Address: "t1", State: "live", Cwd: "/home/dev/src"},
	}})
	w.srcs.add(src)
	spacePane(t, w, src, "t1")

	tgt := w.gitTarget()
	if tgt == nil {
		t.Fatal("gitTarget = nil")
	}
	fsys, root := tgt.fsOf("/home/dev/src")
	if _, ok := fsys.(*vfs.SSHFS); !ok || root != "/home/dev/src" {
		t.Fatalf("fsOf = (%T, %q), want (*vfs.SSHFS, /home/dev/src)", fsys, root)
	}
	g := w.gitPanelFor()
	g.fsys, g.fsRoot = fsys, root
	if got := g.abs("sub/file.go"); got != "/home/dev/src/sub/file.go" {
		t.Fatalf("abs(sub/file.go) = %q, want posix slashes preserved", got)
	}
}
