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

	"gotta/internal/agentproto"
	"gotta/internal/editorpane"
	"gotta/internal/filetree"
	"gotta/internal/gitcmd"
	"gotta/internal/i18n"
	"gotta/internal/session"
	"gotta/internal/settings"
	"gotta/internal/termview"
	"gotta/internal/theme"
	"gotta/internal/vfs"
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

// A persisted pin must not leave a fresh panel unbound: pinning means
// "stay on what I bound", not "never bind at all". The first open still
// mounts the focused project and stays there across later focus hops.
func TestGitPanelPinnedStillBindsOnFirstOpen(t *testing.T) {
	testStore(t)
	settings.Current().Set(func(v *settings.Values) { v.GitFollowPinned = true })
	f := &fakeGit{out: baseGitOut()}
	w := gitWS(t, f)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	w.GitOpen()
	tt.Advance(300 * time.Millisecond)
	waitFor(t, tt, func() bool { return w.git != nil && w.git.st != nil }, "pinned initial bind")
	tt.Frame()
	g := w.git
	if !g.pinned {
		t.Fatal("persisted pin was lost")
	}
	if g.tgt == nil || g.root == "" {
		t.Fatalf("pinned panel stayed unbound: %s", g.debugState())
	}
	if !tt.HasText("staged.go") {
		t.Fatalf("pinned panel did not list changes: %v", tt.Texts())
	}
	bound := g.tgt.key()
	// A later focus hop must not drag the pinned panel elsewhere.
	other := NewAgentSessionPane(w, nil, LaunchAgentRequest{
		TargetID: "local", AgentID: "pi", Cwd: `D:\other`,
	})
	w.pushTabIn(other, "", w.curSpaceKey())
	tt.Frame()
	if g.tgt == nil || g.tgt.key() != bound {
		t.Fatalf("pinned panel followed to %+v, want %s", g.tgt, bound)
	}
}

// A Kettu agent session carries its project on the pane itself, not in
// a terminal session; the git panel follows that project too.
func TestGitPanelTracksAgentSessionProject(t *testing.T) {
	testStore(t)
	dir := t.TempDir()
	w := newWS(t)
	ap := NewAgentSessionPane(w, nil, LaunchAgentRequest{
		TargetID: "local", AgentID: "pi", Cwd: dir,
	})
	w.pushTabIn(ap, "", w.curSpaceKey())
	got := w.gitTarget()
	if got == nil || got.kind != "local" || got.dir != dir {
		t.Fatalf("agent project target = %+v, want local %q", got, dir)
	}
	// A Kettu new-session canvas follows its selected project as well.
	ns := &NewSessionPane{W: w, TargetID: "local", Cwd: dir}
	w.pushTabIn(ns, "", w.curSpaceKey())
	if got := w.gitTarget(); got == nil || got.kind != "local" || got.dir != dir {
		t.Fatalf("new-session target = %+v, want local %q", got, dir)
	}
	// Remote Kettu targets map onto their own machine.
	ssh := w.gitTargetForEnv("ssh:box-01", "/home/dev/proj")
	if ssh == nil || ssh.kind != "ssh" || ssh.host != "box-01" || ssh.dir != "/home/dev/proj" {
		t.Fatalf("ssh agent target = %+v", ssh)
	}
	wsl := w.gitTargetForEnv("wsl:Ubuntu-22.04", "/home/dev/proj")
	if wsl == nil || wsl.kind != "wsl" || wsl.distro != "Ubuntu-22.04" || wsl.dir != "/home/dev/proj" {
		t.Fatalf("wsl agent target = %+v", wsl)
	}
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

func TestGitPanelChangedOnlyToggle(t *testing.T) {
	testStore(t)
	f := &fakeGit{out: baseGitOut()}
	w := gitWS(t, f)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	w.GitOpen()
	tt.Advance(300 * time.Millisecond)
	waitFor(t, tt, func() bool { return w.git != nil && w.git.st != nil }, "git status")
	tt.Frame()
	if !tt.HasText("scratch.txt") {
		t.Fatalf("expected untracked file before toggle: %v", tt.Texts())
	}
	if err := tt.Click(i18n.T("gotta.git.changed_only")); err != nil {
		t.Fatalf("click changed_only: %v", err)
	}
	tt.Frame()
	if !w.git.changedOnly {
		t.Fatal("changedOnly did not toggle on")
	}
	if tt.HasText("scratch.txt") {
		t.Fatalf("untracked file still visible with changedOnly: %v", tt.Texts())
	}
	if !tt.HasText("staged.go") || !tt.HasText("dirty.go") {
		t.Fatalf("tracked files missing with changedOnly: %v", tt.Texts())
	}
}

func TestGitPanelNotRepoNarrowWidth(t *testing.T) {
	testStore(t)
	f := &fakeGit{out: map[string][]byte{}, err: map[string]error{
		"rev-parse --show-toplevel": &gitcmd.Error{Err: errExit(128), Stderr: "fatal: not a git repository"},
	}}
	w := newWS(t)
	w.gitClientFor = func(tg *gitTarget) *gitcmd.Client { return gitcmd.New(tg.dir, "", false, f.run) }
	g := w.gitPanelFor()
	g.pinned = true
	g.tgt = &gitTarget{kind: "local", dir: `D:\plain`}
	g.key = g.tgt.key()
	g.notRepo = true
	g.fsRoot = `D:\plain`

	tt := ui.NewTester(func(c *ui.Context) { w.gitView(c, theme.Light.UI()) }, 230, 500)
	tt.Frame()
	for _, key := range []string{"gotta.git.init", "gotta.git.open_folder"} {
		label := i18n.T(key)
		if !tt.HasText(label) {
			t.Fatalf("missing %q in %v", label, tt.Texts())
		}
		if r, ok := tt.Find(label); ok && r.X+r.W > 231 {
			t.Fatalf("button %q clips past narrow drawer edge: rect=%+v", label, r)
		}
	}
}

func TestGitPanelCtrlEnterCommit(t *testing.T) {
	testStore(t)
	f := &fakeGit{out: baseGitOut()}
	w := gitWS(t, f)
	g := w.gitPanelFor()
	g.pinned = true
	g.tgt = &gitTarget{kind: "local", dir: `D:\repo`}
	g.key = g.tgt.key()
	g.cli = w.gitClient(g.tgt)
	g.st = gitcmd.ParseStatusV2([]byte(gitStatusOut))
	g.stAt = time.Now()
	g.msg = ""
	var msgBounds ui.Rect
	tt := ui.NewTester(func(c *ui.Context) {
		w.gitView(c, theme.Dark.UI())
		msgBounds = g.msgHandle.Bounds(c)
	}, 340, 640)
	tt.Frame()
	tt.Frame()
	if msgBounds.W <= 0 || msgBounds.H <= 0 {
		t.Fatalf("commit textarea has empty bounds: %+v texts=%v debug=%s", msgBounds, tt.Texts(), g.debugState())
	}
	tt.ClickAt(msgBounds.X+msgBounds.W/2, msgBounds.Y+msgBounds.H/2)
	tt.Frame()
	tt.Type("shortcut commit")
	tt.Frame()
	tt.Key(ui.Ctrl, ui.KeyEnter)
	waitFor(t, tt, func() bool { return f.hasCall("commit -F -") }, "ctrl+enter git commit")
}

func TestExplorerSearchAndErrorBanner(t *testing.T) {
	testStore(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "alpha.go"), []byte("package a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "beta.md"), []byte("# b"), 0o644); err != nil {
		t.Fatal(err)
	}
	w := newWS(t)
	e := w.newExplorer()
	e.auto = false
	e.newTree(w.newExplorer().fs(), dir)
	w.explorer = e
	tt := ui.NewTester(func(c *ui.Context) { w.explorerView(c, theme.Dark.UI()) }, 280, 600)
	waitFor(t, tt, func() bool { return len(e.tree.Visible()) > 1 }, "tree loaded")
	tt.Frame()
	e.search = "alpha"
	tt.Frame()
	if !tt.HasText("alpha.go") || tt.HasText("beta.md") {
		t.Fatalf("search filter failed: %v", tt.Texts())
	}
	e.search = "zzzz-no-match"
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.explorer.search_empty")) {
		t.Fatalf("missing search_empty message: %v", tt.Texts())
	}
	e.errMsg = "permission denied"
	tt.Frame()
	if !tt.HasText("permission denied") {
		t.Fatalf("missing inline error banner: %v", tt.Texts())
	}
	// Ensure rename uses filetree.Entry cleanly.
	var first *filetree.Entry
	for _, ent := range e.tree.Visible() {
		if !ent.Dir {
			first = ent
			break
		}
	}
	if first == nil {
		t.Fatal("expected at least one file entry")
	}
	e.rename, e.renBuf, e.renFocused = first, "renamed.go", false
	e.cancelRename()
	if e.rename != nil || e.renBuf != "" {
		t.Fatalf("cancelRename left state: %v %q", e.rename, e.renBuf)
	}
}

func TestInspectorTabsAndInfoDrawer(t *testing.T) {
	testStore(t)
	w := newWS(t)
	ap := NewAgentSessionPane(w, nil, LaunchAgentRequest{
		TargetID: "local", AgentID: "codex", Cwd: `D:\proj`,
	})
	w.pushTabIn(ap, "", w.curSpaceKey())
	w.OpenInfoDrawer()
	tt := ui.NewTester(func(c *ui.Context) { w.rightInspector(c, theme.Light.UI()) }, 320, 640)
	tt.Frame()
	for _, key := range []string{
		"gotta.inspector.files",
		"gotta.inspector.git",
		"gotta.inspector.tab_artifacts",
		"gotta.inspector.swarm",
		"gotta.inspector.tab_info",
		"gotta.inspector.info_agent",
		"gotta.inspector.info_protocol",
		"gotta.inspector.info_cwd",
		"gotta.inspector.info_tokens",
	} {
		label := i18n.T(key)
		if !tt.HasText(label) {
			t.Fatalf("missing %q in %v", label, tt.Texts())
		}
	}
	if !tt.HasText(`D:\proj`) {
		t.Fatalf("missing cwd in info drawer: %v", tt.Texts())
	}
}

func initTempGitRepo(t *testing.T, dir string) {
	t.Helper()
	runGit(t, dir, "init", "-b", "main")
	runGit(t, dir, "config", "user.email", "test@example.com")
	runGit(t, dir, "config", "user.name", "Test User")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", "README.md")
	runGit(t, dir, "commit", "-m", "initial")
}

// Reproduces the exact R2 bug: GitFollowPinned=true + startup NewSessionPane
// in a non-repo (e.g. UserHomeDir) auto-binds the Git drawer to the non-repo;
// launching/focusing an AgentSessionPane in a real Git repo must recover the
// Git drawer onto that repository automatically.
func TestGitPanelPinnedAutoBoundNonRepoRecoversOnAgentSession(t *testing.T) {
	testStore(t)
	settings.Current().Set(func(v *settings.Values) { v.GitFollowPinned = true })

	nonRepo := t.TempDir()
	repoDir := t.TempDir()
	initTempGitRepo(t, repoDir)

	w := NewBare(nil)
	ns := NewNewSessionPane(w, "local", nonRepo)
	w.pushTabIn(ns, "New", w.curSpaceKey())
	w.GitOpen()

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	g := w.gitPanelFor()
	waitFor(t, tt, func() bool { return g.notRepo && !g.resolving }, "initial non-repo bind")
	if !g.pinned || g.manualPick {
		t.Fatalf("unexpected initial flags: pinned=%v manualPick=%v", g.pinned, g.manualPick)
	}
	if g.tgt == nil || !strings.EqualFold(filepath.Clean(g.tgt.dir), filepath.Clean(nonRepo)) {
		t.Fatalf("initial target = %+v, want %q", g.tgt, nonRepo)
	}

	// Switch/launch a structured AgentSessionPane in the real temp Git repo.
	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID: "pi", Protocol: "pi-rpc", TargetID: "local", Cwd: repoDir, State: agentproto.StateIdle,
	})
	ap := NewAgentSessionPane(w, sess, LaunchAgentRequest{
		TargetID: "local", AgentID: "pi", Cwd: repoDir,
	})
	w.pushTabIn(ap, "pi", w.curSpaceKey())
	tt.Frame()

	waitFor(t, tt, func() bool {
		return g.st != nil && !g.notRepo && strings.EqualFold(filepath.Base(filepath.FromSlash(g.root)), filepath.Base(repoDir))
	}, "git panel recovers to agent repo "+g.debugState())
	if !g.pinned {
		t.Fatal("expected g.pinned to remain true once bound to a valid repo")
	}
}

// A folder explicitly chosen from the picker holds even when it is not a Git
// repo (so "Initialize Repository" stays reachable), and does NOT persist
// GitFollowPinned=true globally across future launches.
func TestGitPanelManualPickNonRepoStaysAndDoesNotPersistPin(t *testing.T) {
	testStore(t)
	settings.Current().Set(func(v *settings.Values) { v.GitFollowPinned = false })

	parent := t.TempDir()
	pickedDir := filepath.Join(parent, "plain-proj")
	if err := os.MkdirAll(pickedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	repoDir := t.TempDir()
	initTempGitRepo(t, repoDir)

	w := NewBare(nil)
	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID: "pi", Protocol: "pi-rpc", TargetID: "local", Cwd: repoDir, State: agentproto.StateIdle,
	})
	ap := NewAgentSessionPane(w, sess, LaunchAgentRequest{
		TargetID: "local", AgentID: "pi", Cwd: repoDir,
	})
	w.pushTabIn(ap, "pi", w.curSpaceKey())
	w.GitOpen()

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	g := w.gitPanelFor()
	waitFor(t, tt, func() bool { return g.st != nil && !g.notRepo }, "bound to repo")

	// Manually pick the non-repo folder.
	g.pickFS = vfs.Local
	g.pickChoose(pickedDir)
	waitFor(t, tt, func() bool { return g.notRepo && !g.resolving }, "manual pick non-repo")
	tt.Frame()

	if !g.manualPick || !g.pinned {
		t.Fatalf("expected manualPick=true pinned=true, got manualPick=%v pinned=%v", g.manualPick, g.pinned)
	}
	if settings.Current().Values().GitFollowPinned {
		t.Fatal("pickChoose must not persist GitFollowPinned=true globally")
	}

	// Focus another repo pane: manualPick must prevent sync() from yanking away.
	repo2 := t.TempDir()
	initTempGitRepo(t, repo2)
	sess2 := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID: "codex", Protocol: "codex-app", TargetID: "local", Cwd: repo2, State: agentproto.StateIdle,
	})
	ap2 := NewAgentSessionPane(w, sess2, LaunchAgentRequest{
		TargetID: "local", AgentID: "codex", Cwd: repo2,
	})
	w.pushTabIn(ap2, "codex", w.curSpaceKey())
	tt.Frame()
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	if g.tgt == nil || !strings.EqualFold(filepath.Clean(g.tgt.dir), filepath.Clean(pickedDir)) || !g.notRepo {
		t.Fatalf("sync() yanked away from manualPick non-repo: tgt=%+v notRepo=%v", g.tgt, g.notRepo)
	}

	// Clicking Initialize Repository initializes the manually picked folder
	// and rebinds onto it cleanly even while pinned=true.
	if err := tt.Click(i18n.T("gotta.git.init")); err != nil {
		t.Fatalf("click git init: %v", err)
	}
	waitFor(t, tt, func() bool { return g.st != nil && !g.notRepo }, "post-init on manualPick "+g.debugState())
	if _, err := os.Stat(filepath.Join(pickedDir, ".git")); err != nil {
		t.Fatalf("git init did not create .git in %q: %v", pickedDir, err)
	}
}

// When g.notRepo && g.pinned, the empty state displays the pinned status and a
// one-click "Follow Focused Pane" CTA that unpins, clears GitFollowPinned, and
// jumps to the focused pane's repo.
func TestGitPanelNotRepoPinnedFollowFocusedPaneCTA(t *testing.T) {
	testStore(t)
	settings.Current().Set(func(v *settings.Values) { v.GitFollowPinned = true })

	nonRepo := t.TempDir()
	repoDir := t.TempDir()
	initTempGitRepo(t, repoDir)

	w := NewBare(nil)
	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID: "pi", Protocol: "pi-rpc", TargetID: "local", Cwd: repoDir, State: agentproto.StateIdle,
	})
	ap := NewAgentSessionPane(w, sess, LaunchAgentRequest{
		TargetID: "local", AgentID: "pi", Cwd: repoDir,
	})
	w.pushTabIn(ap, "pi", w.curSpaceKey())
	w.GitOpen()

	g := w.gitPanelFor()
	g.tgt = &gitTarget{kind: "local", dir: nonRepo}
	g.key = g.tgt.key()
	g.notRepo = true
	g.fsRoot = nonRepo
	g.pinned = true
	g.manualPick = true

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()

	pinnedBadge := gitI18n("gotta.git.pinned_status", "Pinned (auto-follow paused)", "已固定（已暂停自动跟随）")
	followCTA := gitI18n("gotta.git.follow_focused", "Follow Focused Pane", "跟随当前面板")
	if !tt.HasText(pinnedBadge) || !tt.HasText(followCTA) {
		t.Fatalf("missing pinned badge or follow CTA in texts: %v", tt.Texts())
	}

	if err := tt.Click(followCTA); err != nil {
		t.Fatalf("click follow CTA: %v", err)
	}
	waitFor(t, tt, func() bool {
		return g.st != nil && !g.notRepo && strings.EqualFold(filepath.Base(filepath.FromSlash(g.root)), filepath.Base(repoDir))
	}, "follow CTA jump to repo "+g.debugState())
	if g.pinned || g.manualPick {
		t.Fatalf("expected pinned=false manualPick=false after CTA, got pinned=%v manualPick=%v", g.pinned, g.manualPick)
	}
	if settings.Current().Values().GitFollowPinned {
		t.Fatal("expected GitFollowPinned=false persisted after Follow Focused Pane CTA")
	}
}

// Verifies focusedEnvAndCwd across AgentSessionPane, SwarmPane, editorpane.Pane,
// DaemonCwd fallback, and that suggestedCwdForTarget prefers w.projects and
// saved non-utility tab CWDs over os.UserHomeDir.
func TestFocusedEnvAndCwdAndSuggestedCwdPrefersProjectsOverHome(t *testing.T) {
	testStore(t)
	projDir := t.TempDir()
	agentDir := t.TempDir()
	swarmDir := t.TempDir()
	editorDir := t.TempDir()
	daemonDir := t.TempDir()

	w := NewBare(nil)

	// 1. Utility tab with no CWD + registered w.projects -> prefers project dir over UserHomeDir.
	ov := NewOverviewPane(w)
	w.pushTabIn(ov, "Overview", w.curSpaceKey())
	w.AddProject("local", projDir)
	tgt, cwd := w.focusedEnvAndCwd()
	if tgt != "local" || !strings.EqualFold(filepath.Clean(cwd), filepath.Clean(projDir)) {
		t.Fatalf("utility tab + project: got (%q, %q), want (local, %q)", tgt, cwd, projDir)
	}
	_, sug := w.suggestedCwdForTarget("local")
	if !strings.EqualFold(filepath.Clean(sug), filepath.Clean(projDir)) {
		t.Fatalf("suggestedCwdForTarget with project: got %q, want %q", sug, projDir)
	}

	// 2. AgentSessionPane -> reports its CwdDir and TargetID.
	ap := NewAgentSessionPane(w, nil, LaunchAgentRequest{
		TargetID: "local", AgentID: "pi", Cwd: agentDir,
	})
	w.pushTabIn(ap, "pi", w.curSpaceKey())
	tgt, cwd = w.focusedEnvAndCwd()
	if tgt != "local" || !strings.EqualFold(filepath.Clean(cwd), filepath.Clean(agentDir)) {
		t.Fatalf("AgentSessionPane: got (%q, %q), want (local, %q)", tgt, cwd, agentDir)
	}

	// 3. SwarmPane -> reports active swarm RepoDir.
	mgr := w.ensureSwarmMgr()
	sn := mgr.CreateSwarm("test swarm", swarmDir, "local", false)
	sp := NewSwarmPane(w)
	sp.activeID = sn.ID
	w.pushTabIn(sp, "Swarm", w.curSpaceKey())
	tgt, cwd = w.focusedEnvAndCwd()
	if tgt != "local" || !strings.EqualFold(filepath.Clean(cwd), filepath.Clean(swarmDir)) {
		t.Fatalf("SwarmPane: got (%q, %q), want (local, %q)", tgt, cwd, swarmDir)
	}

	// 4. editorpane.Pane -> reports filepath.Dir(Active().Path).
	filePath := filepath.Join(editorDir, "main.go")
	if err := os.WriteFile(filePath, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ep := editorpane.New(theme.Dark)
	if err := ep.OpenFile(filePath, 1, 1); err != nil {
		t.Fatal(err)
	}
	w.pushTabIn(ep, "Editor", w.curSpaceKey())
	tgt, cwd = w.focusedEnvAndCwd()
	if tgt != "local" || !strings.EqualFold(filepath.Clean(cwd), filepath.Clean(editorDir)) {
		t.Fatalf("editorpane.Pane: got (%q, %q), want (local, %q)", tgt, cwd, editorDir)
	}

	// 5. *termview.Pane with empty Sess.CWD() falls back to n.DaemonCwd.
	tp, err := termview.NewOn(&session.Session{}, theme.Dark)
	if err != nil {
		t.Fatal(err)
	}
	defer tp.Close()
	w.pushTabIn(tp, "term", w.curSpaceKey())
	w.ActiveTab().Focused.DaemonCwd = daemonDir
	tgt, cwd = w.focusedEnvAndCwd()
	if tgt != "local" || !strings.EqualFold(filepath.Clean(cwd), filepath.Clean(daemonDir)) {
		t.Fatalf("termview DaemonCwd fallback: got (%q, %q), want (local, %q)", tgt, cwd, daemonDir)
	}
}
