package workspace

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"gotta/internal/i18n"
)

// runGit runs real git in dir, failing the test on error.
func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// TestGitPanelRealRepo exercises the whole pipeline on an actual
// repository: real rev-parse, real status, a real diff tab.
func TestGitPanelRealRepo(t *testing.T) {
	testStore(t)
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main")
	runGit(t, dir, "config", "user.email", "t@t")
	runGit(t, dir, "config", "user.name", "t")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", "a.txt")
	runGit(t, dir, "commit", "-m", "first")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\nTWO\nthree\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	w := realWS(t)
	if err := w.AddTabShell("", dir); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	w.GitOpen()
	tt.Advance(300 * time.Millisecond)
	g := w.gitPanelFor()
	waitFor(t, tt, func() bool {
		return g.st != nil && filepath.Base(filepath.FromSlash(g.root)) == filepath.Base(dir)
	}, "real repo status")
	tt.Frame()
	if !tt.HasText("a.txt") {
		t.Fatalf("change rows: %v", tt.Texts())
	}

	// Click the row: the diff tab should open in an editor leaf.
	if err := tt.Click("a.txt"); err != nil {
		t.Fatalf("row click: %v", err)
	}
	waitFor(t, tt, func() bool {
		t2 := w.ActiveTab()
		if t2 == nil {
			return false
		}
		_, ep := t2.editorLeaf()
		if ep == nil {
			return false
		}
		f := ep.Active()
		return f != nil && f.Diff != nil
	}, "diff tab")
	t2 := w.ActiveTab()
	_, ep := t2.editorLeaf()
	f := ep.Active()
	add, del := f.Diff.Stats()
	if add != 2 || del != 1 {
		t.Fatalf("diff stats +%d -%d", add, del)
	}
}

// TestGitPanelInitReal runs Initialize on a real non-repo dir: the
// client is real, so init has to actually create .git and the panel
// has to rebind onto it.
func TestGitPanelInitReal(t *testing.T) {
	testStore(t)
	dir := t.TempDir()
	w := realWS(t)
	if err := w.AddTabShell("", dir); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	w.GitOpen()
	tt.Advance(300 * time.Millisecond)
	g := w.gitPanelFor()
	waitFor(t, tt, func() bool {
		return g.notRepo && strings.Contains(strings.ReplaceAll(g.fsRoot, `\`, `/`), filepath.Base(dir))
	}, "not repo")
	if err := tt.Click("Initialize Repository"); err != nil {
		t.Fatalf("init click: %v", err)
	}
	waitFor(t, tt, func() bool { return g.st != nil }, "post-init status "+g.debugState())
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		t.Fatal("init didn't create .git")
	}
}

func (g *gitPanel) debugState() string {
	return fmt.Sprintf("key=%q cli=%v st=%v resolving=%v notRepo=%v noGit=%v resErr=%q stErr=%q out=%q outErr=%v",
		g.key, g.cli != nil, g.st != nil, g.resolving, g.notRepo, g.noGit, g.resErr, g.stErr, g.out, g.outErr)
}

func TestGitPanelRightClickMenuOpensFileAndDiff(t *testing.T) {
	testStore(t)
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main")
	runGit(t, dir, "config", "user.email", "t@t")
	runGit(t, dir, "config", "user.name", "t")
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sub", "b.go"), []byte("package sub\nvar x = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "first")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sub", "b.go"), []byte("package sub\nvar x = 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	w := realWS(t)
	if err := w.AddTabShell("", dir); err != nil {
		t.Fatal(err)
	}

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	w.GitOpen()
	tt.Advance(300 * time.Millisecond)
	g := w.gitPanelFor()
	waitFor(t, tt, func() bool {
		return g.st != nil && len(g.st.Changes) == 2
	}, "repo status "+g.debugState())
	tt.Advance(300 * time.Millisecond)
	tt.Frame()

	// Right-click a.txt -> "Open file"
	if err := tt.RightClick("a.txt"); err != nil {
		t.Fatalf("right click a.txt: %v", err)
	}
	tt.Frame()
	if err := tt.Click(i18n.T("gotta.git.open_file")); err != nil {
		t.Fatalf("click open_file: %v (texts=%v)", err, tt.Texts())
	}
	waitFor(t, tt, func() bool {
		t2 := w.ActiveTab()
		if t2 == nil {
			return false
		}
		_, ep := t2.editorLeaf()
		return ep != nil && ep.Active() != nil && ep.Active().Diff == nil
	}, "open file tab")
	leaves := w.ActiveTab().Leaves()
	if len(leaves) < 2 {
		t.Fatalf("SplitContent did not open editor pane: %+v", leaves)
	}

	// Right-click b.go -> "Show diff"
	if err := tt.RightClick("b.go"); err != nil {
		t.Fatalf("right click b.go: %v", err)
	}
	tt.Frame()
	if err := tt.Click(i18n.T("gotta.git.show_diff")); err != nil {
		t.Fatalf("click show_diff: %v (texts=%v)", err, tt.Texts())
	}
	waitFor(t, tt, func() bool {
		_, ep := w.ActiveTab().editorLeaf()
		return ep != nil && ep.Active() != nil && ep.Active().Diff != nil
	}, "open diff tab")
}

func TestGitPanelClickDeletedFileOpensDiff(t *testing.T) {
	testStore(t)
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main")
	runGit(t, dir, "config", "user.email", "t@t")
	runGit(t, dir, "config", "user.name", "t")
	if err := os.WriteFile(filepath.Join(dir, "gone.txt"), []byte("line1\nline2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "staged_gone.txt"), []byte("old1\nold2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "init")
	if err := os.Remove(filepath.Join(dir, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "rm", "staged_gone.txt")

	w := realWS(t)
	if err := w.AddTabShell("", dir); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	w.GitOpen()
	tt.Advance(300 * time.Millisecond)
	g := w.gitPanelFor()
	waitFor(t, tt, func() bool {
		return g.st != nil && filepath.Base(filepath.FromSlash(g.root)) == filepath.Base(dir)
	}, "real repo status")
	tt.Frame()

	for _, name := range []string{"gone.txt", "staged_gone.txt"} {
		if err := tt.Click(name); err != nil {
			t.Fatalf("click %s: %v (texts=%v)", name, err, tt.Texts())
		}
		waitFor(t, tt, func() bool {
			_, ep := w.ActiveTab().editorLeaf()
			if ep == nil || ep.Active() == nil || ep.Active().Diff == nil {
				return false
			}
			return filepath.Base(ep.Active().Path) == name
		}, "diff tab for "+name)
		if g.outErr {
			t.Fatalf("unexpected error clicking deleted %s: %s", name, g.out)
		}
		_, ep := w.ActiveTab().editorLeaf()
		add, del := ep.Active().Diff.Stats()
		if add != 0 || del != 2 {
			t.Fatalf("%s diff stats +%d -%d, want +0 -2", name, add, del)
		}
	}
}
