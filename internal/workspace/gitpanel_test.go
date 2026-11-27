package workspace

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/gitcmd"
	"gotta/internal/i18n"
	"gotta/internal/theme"
)

// fakeGit scripts a gitcmd runner per leading command word, recording
// every argv it sees.
type fakeGit struct {
	mu    sync.Mutex
	calls [][]string
	stdin []string
	out   map[string][]byte
	err   map[string]error
}

func (f *fakeGit) run(ctx context.Context, args []string, stdin []byte) ([]byte, error) {
	f.mu.Lock()
	f.calls = append(f.calls, append([]string{}, args...))
	f.stdin = append(f.stdin, string(stdin))
	f.mu.Unlock()
	key := args[0]
	if len(args) > 1 {
		key = args[0] + " " + args[1]
	}
	if f.err != nil {
		if e, ok := f.err[key]; ok {
			return nil, e
		}
	}
	if o, ok := f.out[key]; ok {
		return o, nil
	}
	if o, ok := f.out[args[0]]; ok {
		return o, nil
	}
	return nil, nil
}

func (f *fakeGit) hasCall(want string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if strings.Join(c, " ") == want {
			return true
		}
	}
	return false
}

// gitWS is realWS with the git client seam pointed at a fake whose
// repo is D:\repo on branch main.
func gitWS(t *testing.T, f *fakeGit) *Workspace {
	t.Helper()
	w := realWS(t)
	w.gitClientFor = func(tg *gitTarget) *gitcmd.Client {
		return gitcmd.New(tg.dir, "", false, f.run)
	}
	return w
}

const gitStatusOut = "# branch.oid 0123456789abcdef0123456789abcdef01234567\x00" +
	"# branch.head main\x00" +
	"# branch.upstream origin/main\x00" +
	"# branch.ab +1 -0\x00" +
	"1 M. N... 100644 100644 100644 abc def staged.go\x00" +
	"1 .M N... 100644 100644 100644 abc def dirty.go\x00" +
	"? scratch.txt\x00"

const gitLogOut = "\x1eaaaabbbbcccc0123456789abcdef0123456789\x1faaaabbb\x1fAlice\x1f2026-10-30 10:00\x1fHEAD -> main, origin/main\x1fparent1\x1fAdd thing\n" +
	"\x1eddddbbbbcccc0123456789abcdef0123456789\x1fdddd111\x1fBob\x1f2026-10-29 09:00\x1f\x1fp1\x1fEarlier work\n"

const gitRefsOut = "refs/heads/main\tmain\torigin/main\t[ahead 1]\tabc1234\t*\n" +
	"refs/heads/feat\tfeat\t\t\tdef5678\t\n" +
	"refs/remotes/origin/main\torigin/main\t\t\tabc1234\t\n"

func baseGitOut() map[string][]byte {
	return map[string][]byte{
		"rev-parse --show-toplevel": []byte("D:\\repo\n"),
		"status":                    []byte(gitStatusOut),
		"log":                       []byte(gitLogOut),
		"for-each-ref":              []byte(gitRefsOut),
		"show":                      []byte("line one\nline two\n"),
		"commit":                    []byte("[main abc] msg\n"),
	}
}

// TestGitPanelStatus: opening the git page resolves the repo and lists
// the grouped changes.
func TestGitPanelStatus(t *testing.T) {
	testStore(t)
	f := &fakeGit{out: baseGitOut()}
	w := gitWS(t, f)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	w.GitOpen()
	tt.Advance(300 * time.Millisecond)
	waitFor(t, tt, func() bool { return w.git != nil && w.git.st != nil }, "git status")
	tt.Frame()
	for _, s := range []string{"main", "staged.go", "dirty.go", "scratch.txt", i18n.T("gotta.git.staged"), i18n.T("gotta.git.untracked")} {
		if !tt.HasText(s) {
			t.Fatalf("missing %q in %v", s, tt.Texts())
		}
	}
	if w.git.st.Branch != "main" || w.git.st.Ahead != 1 {
		t.Fatalf("status %+v", w.git.st)
	}
	if !f.hasCall("status --porcelain=v2 --branch --untracked-files=all -z") {
		t.Fatalf("status call %v", f.calls)
	}
}

// TestGitPanelNotRepo: a dir outside git offers init, and a folder the
// person names — a repo auto-follow cannot reach is still one pick away.
func TestGitPanelNotRepo(t *testing.T) {
	testStore(t)
	f := &fakeGit{out: map[string][]byte{}, err: map[string]error{
		"rev-parse --show-toplevel": &gitcmd.Error{Err: errExit(128), Stderr: "fatal: not a git repository (or any of the parent directories)"},
	}}
	w := gitWS(t, f)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	w.GitOpen()
	tt.Advance(300 * time.Millisecond)
	waitFor(t, tt, func() bool { return w.git != nil && w.git.notRepo }, "not repo")
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.git.not_repo")) || !tt.HasText(i18n.T("gotta.git.init")) ||
		!tt.HasText(i18n.T("gotta.git.open_folder")) {
		t.Fatalf("not-repo UI: %v", tt.Texts())
	}
	if err := tt.Click(i18n.T("gotta.git.init")); err != nil {
		t.Fatalf("init click: %v", err)
	}
	waitFor(t, tt, func() bool { return f.hasCall("init") }, "git init")
}

// The folder picker is a tree dropped from the header chip: folders
// expand, files show for context, and a click on a folder binds the
// panel to it — pinned, so following does not take it back.
func TestGitPanelPicksAFolderFromTheTree(t *testing.T) {
	testStore(t)
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "repo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "readme.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	f := &fakeGit{out: map[string][]byte{}, err: map[string]error{
		"rev-parse --show-toplevel": &gitcmd.Error{Err: errExit(128), Stderr: "fatal: not a git repository"},
	}}
	w := newWS(t)
	w.gitClientFor = func(tg *gitTarget) *gitcmd.Client { return gitcmd.New(tg.dir, "", false, f.run) }
	g := w.gitPanelFor()
	g.pinned = true
	g.tgt = &gitTarget{kind: "local", dir: dir}
	g.key = g.tgt.key()

	tt := ui.NewTester(func(c *ui.Context) { w.gitView(c, theme.Dark.UI()) }, 600, 720)
	tt.Frame()
	if err := tt.Click(filepath.Base(dir)); err != nil {
		t.Fatalf("chip click: %v", err)
	}
	tt.Frame()
	waitFor(t, tt, func() bool {
		return g.pick != nil && len(g.pick.Visible()) > 1
	}, "the folder tree")
	tt.Frame()
	if !tt.HasText("readme.txt") || !tt.HasText("repo") {
		t.Fatalf("the tree shows %v, want the folder and the file", tt.Texts())
	}
	if err := tt.Click("repo"); err != nil {
		t.Fatalf("folder click: %v", err)
	}
	tt.Frame()
	if g.tgt == nil || g.tgt.kind != "local" || g.tgt.dir != filepath.Join(dir, "repo") {
		t.Fatalf("the panel bound to %+v, want the picked folder", g.tgt)
	}
	if !g.pinned || g.pickOpen {
		t.Fatalf("picked folder: pinned=%v open=%v, want pinned and closed", g.pinned, g.pickOpen)
	}
}

// The typed folder lands on the machine the panel is bound to: a posix
// path stays on the ssh host or inside the distro, and a WSL UNC path
// names its own distro.
func TestManualFolderStaysOnTheMachinesMachine(t *testing.T) {
	ssh := gitTargetFor(&gitTarget{kind: "ssh", host: "box-01", args: []string{"-p", "22"}}, "/home/dev/proj")
	if ssh.kind != "ssh" || ssh.host != "box-01" || ssh.dir != "/home/dev/proj" {
		t.Fatalf("ssh pick = %+v", ssh)
	}
	wsl := gitTargetFor(&gitTarget{kind: "wsl", distro: "Ubuntu-22.04"}, "/home/dev/proj")
	if wsl.kind != "wsl" || wsl.distro != "Ubuntu-22.04" || wsl.dir != "/home/dev/proj" {
		t.Fatalf("wsl pick = %+v", wsl)
	}
	unc := gitTargetFor(&gitTarget{kind: "wsl", distro: "Ubuntu-22.04"}, "//wsl.localhost/Debian/home/x")
	if unc.kind != "wsl" || unc.distro != "Debian" || unc.dir != "/home/x" {
		t.Fatalf("UNC pick = %+v", unc)
	}
	local := gitTargetFor(nil, `D:\repo`)
	if local.kind != "local" || local.dir != `D:\repo` {
		t.Fatalf("local pick = %+v", local)
	}
}

type exitErr int

func (e exitErr) Error() string { return "exit" }

func errExit(int) error { return exitErr(128) }

// TestGitPanelStageAndCommit: a stage op and a commit run the right
// argv; the message clears afterward.
func TestGitPanelStageAndCommit(t *testing.T) {
	testStore(t)
	f := &fakeGit{out: baseGitOut()}
	w := gitWS(t, f)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	w.GitOpen()
	tt.Advance(300 * time.Millisecond)
	waitFor(t, tt, func() bool { return w.git != nil && w.git.st != nil }, "status")
	g := w.git
	g.stagePaths([]string{"dirty.go"})
	waitFor(t, tt, func() bool { return f.hasCall("add -- dirty.go") }, "git add")
	g.msg = "test commit message"
	g.commit(false, false)
	waitFor(t, tt, func() bool { return f.hasCall("commit -F -") }, "git commit")
	waitFor(t, tt, func() bool { return g.msg == "" }, "msg cleared")
	f.mu.Lock()
	idx := -1
	for i, c := range f.calls {
		if strings.Join(c, " ") == "commit -F -" {
			idx = i
		}
	}
	got := f.stdin[idx]
	f.mu.Unlock()
	if got != "test commit message" {
		t.Fatalf("stdin %q", got)
	}
	if g.outErr {
		t.Fatalf("op failed: %s", g.out)
	}
}

// TestGitPanelLog: the Log tab lists commits and expands one.
func TestGitPanelLog(t *testing.T) {
	testStore(t)
	f := &fakeGit{out: baseGitOut()}
	w := gitWS(t, f)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	w.GitOpen()
	tt.Advance(300 * time.Millisecond)
	waitFor(t, tt, func() bool { return w.git != nil && w.git.st != nil }, "status")
	w.git.tab = 1
	w.git.refreshLog()
	waitFor(t, tt, func() bool { return len(w.git.commits) == 2 }, "log")
	tt.Frame()
	if !tt.HasText("Add thing") || !tt.HasText("Alice") {
		t.Fatalf("log rows: %v", tt.Texts())
	}
	// expand the first commit
	g := w.git
	g.toggleCommit("aaaabbbbcccc0123456789abcdef0123456789")
	waitFor(t, tt, func() bool {
		_, ok := g.expanded["aaaabbbbcccc0123456789abcdef0123456789"]
		return ok
	}, "commit files")
}

// TestGitGroups: the status bucketing.
func TestGitGroups(t *testing.T) {
	st := gitcmd.ParseStatusV2([]byte(gitStatusOut))
	conf, staged, unstaged, untracked := groupsOf(st)
	if len(conf) != 0 || len(staged) != 1 || len(unstaged) != 1 || len(untracked) != 1 {
		t.Fatalf("groups %d %d %d %d", len(conf), len(staged), len(unstaged), len(untracked))
	}
	if staged[0].Path != "staged.go" || unstaged[0].Path != "dirty.go" {
		t.Fatalf("grouping %+v %+v", staged, unstaged)
	}
}
