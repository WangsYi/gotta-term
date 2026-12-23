package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/filetree"
	"gotta/internal/gitcmd"
	"gotta/internal/i18n"
	"gotta/internal/session"
	"gotta/internal/settings"
	"gotta/internal/vfs"
)

// The git sidebar page: repo resolution and the async plumbing — every
// git invocation runs off the UI thread and lands here through w.post,
// matching the explorer's worker pattern. gitView in gitview.go draws
// the state this file keeps.
type gitPanel struct {
	ws *Workspace

	// Repo binding: key is the focused-context identity the panel is
	// bound to; gen rejects worker results that outlived a rebind.
	key       string
	gen       int
	cli       *gitcmd.Client
	tgt       *gitTarget // the machine the panel speaks git with
	fsys      vfs.FS // fs the repo's files are opened through
	fsRoot    string // repo root in fsys's syntax
	root      string // the toplevel git reported (display + cd)
	resolving bool
	notRepo   bool
	noGit     bool
	resErr    string

	// Polled data.
	st       *gitcmd.Status
	stErr    string
	stAt     time.Time
	stBusy   bool
	commits  []gitcmd.Commit
	graph    []graphRow
	logScope string // "" = all refs; a branch/ref scopes the history
	logErr   string
	logAt    time.Time
	logBusy  bool
	branches []gitcmd.Branch
	stashes  []gitcmd.Stash
	brAt     time.Time
	brBusy   bool

	// Folder picker: the tree dropped from the header chip. It browses
	// the machine the panel is bound to, so a folder auto-follow cannot
	// reach is one click away; nil until opened, reset on a rebind.
	pickOpen bool
	pick     *filetree.Tree
	pickFS   vfs.FS
	pickRoot string
	svc      ui.Services

	// View state.
	tab         int // 0 changes, 1 history
	msg         string
	msgHandle   ui.Handle
	busy        int // mutation ops in flight
	out       string
	outErr    bool
	sel       string // selected change row's path
	expanded  map[string][]gitcmd.CommitFile // sha → files (nil = loading)
	checked   map[string]bool              // marked files for commit-checked
	pinned      bool // manual tracking: stay on the bound repo
	manualPick  bool // true when the user explicitly chose a folder via pickChoose
	todo      []gitcmd.TodoItem
	todoErr   string
	todoOpen  bool // the interactive-rebase editor is showing
	todoN     int  // how many commits the todo covers
	collapsed   map[string]bool // change-group collapse
	pending     map[string]bool // per-op spinners
	changedOnly bool            // hide untracked group to focus on tracked diffs
}

// gitClient builds the runner for a resolved target; gitClientFor is
// the test seam injecting a scripted fake.
func (w *Workspace) gitClient(t *gitTarget) *gitcmd.Client {
	if w.gitClientFor != nil {
		return w.gitClientFor(t)
	}
	return t.client()
}

func (w *Workspace) gitPanelFor() *gitPanel {
	if w.git == nil {
		w.git = &gitPanel{ws: w, expanded: map[string][]gitcmd.CommitFile{},
			pinned:  settings.Current().Values().GitFollowPinned,
			checked: map[string]bool{},
			collapsed: map[string]bool{}, pending: map[string]bool{}}
	}
	return w.git
}

// gitTarget is the repository context a focused leaf implies, mirroring
// followFocusedPane's rules: an ssh pane tracks the remote cwd, a wsl
// pane runs git inside the distro, an editor follows its file's fs.
type gitTarget struct {
	kind   string // "local" | "wsl" | "ssh"
	dir    string // cwd in the runner's command syntax
	distro string
	host   string
	args   []string
	sh     *vfs.SSHFS // the editor's remote fs, reused when given
}

// gitTargetFor places a folder the person typed on the machine t stands
// on — the panel's manual "open folder": a repo auto-follow cannot
// reach, on the same machine the panel already speaks git with.
func gitTargetFor(t *gitTarget, p string) *gitTarget {
	if d, posix, ok := uncToWSL(p); ok {
		return &gitTarget{kind: "wsl", distro: d, dir: posix}
	}
	if t == nil {
		return &gitTarget{kind: "local", dir: filepath.FromSlash(p)}
	}
	switch t.kind {
	case "ssh":
		return &gitTarget{kind: "ssh", host: t.host, args: t.args, dir: p}
	case "wsl":
		return &gitTarget{kind: "wsl", distro: t.distro, dir: p}
	}
	return &gitTarget{kind: "local", dir: filepath.FromSlash(p)}
}

func (t *gitTarget) key() string {
	switch t.kind {
	case "wsl":
		return "wsl|" + t.distro + "|" + t.dir
	case "ssh":
		return "ssh|" + t.host + "|" + t.dir
	}
	return "local|" + t.dir
}

func (t *gitTarget) sshFS() *vfs.SSHFS {
	if t.sh == nil {
		t.sh = vfs.NewSSH(t.host, sshPath())
		t.sh.Args = t.args
	}
	return t.sh
}

// client builds the runner; dir may be "" (ssh home) — Root rebinds it.
func (t *gitTarget) client() *gitcmd.Client {
	switch t.kind {
	case "wsl":
		return gitcmd.WSL(t.distro, t.dir)
	case "ssh":
		return gitcmd.SSH(t.sshFS(), t.dir)
	}
	return gitcmd.Local(t.dir)
}

// fsOf maps the resolved toplevel back to the fs the panel opens files
// and writes .gitignore through: UNC paths for WSL, the ssh channel
// for remotes.
func (t *gitTarget) fsOf(root string) (vfs.FS, string) {
	switch t.kind {
	case "wsl":
		base := "//wsl.localhost/" + t.distro
		if _, err := os.Stat(base); err != nil {
			base = "//wsl$/" + t.distro
		}
		return vfs.Posix, vfs.Posix.Join(base, strings.TrimPrefix(root, "/"))
	case "ssh":
		sh := t.sshFS()
		return sh, sh.Clean(root)
	}
	return vfs.Local, filepath.FromSlash(root)
}

// gitTarget resolves the focused leaf's repo context. A nil return
// means "keep the current binding" — settings and other non-file
// leaves don't yank the panel back to local, like the explorer's rule.
func (w *Workspace) gitTarget() *gitTarget {
	t := w.ActiveTab()
	var n *PaneNode
	if t != nil {
		n = t.Focused
	}
	if tp := w.focusedTerm(); tp != nil {
		if s := tp.Sess; s != nil {
			if ih := s.InlineSSH(); ih != nil {
				var cur *vfs.SSHFS
				if s.SSHFS != nil && s.SSHFS.Host == ih.Host {
					cur = s.SSHFS
				}
				return &gitTarget{kind: "ssh", host: ih.Host, args: ih.Args, sh: w.sshFSFor(ih.Host, ih.Args, cur), dir: sshCWD(s)}
			}
			if s.SSHHost != "" {
				return &gitTarget{kind: "ssh", host: s.SSHHost, args: s.SSHArgs, sh: w.sshFSFor(s.SSHHost, s.SSHArgs, s.SSHFS), dir: sshCWD(s)}
			}
			if d, ok := strings.CutPrefix(s.ShellID(), "wsl:"); ok {
				cwd := s.CWD()
				if cwd == "" && n != nil {
					cwd = n.DaemonCwd
				}
				if drv, rest, ok := mntDrive(cwd); ok {
					return &gitTarget{kind: "local", dir: drv + `:\` + rest}
				}
				return &gitTarget{kind: "wsl", distro: d, dir: cwd}
			}
		}
		// Daemon-backed terminals keep the launch environment on the node
		// when the session itself doesn't expose it.
		if n != nil {
			targetID := n.TargetID
			if targetID == "" && n.DaemonHost != "" && n.DaemonHost != "local" {
				targetID = "ssh:" + n.DaemonHost
			}
			if targetID != "" && targetID != "local" {
				return w.gitTargetForEnv(targetID, w.focusedCWD())
			}
		}
		return &gitTarget{kind: "local", dir: w.focusedCWD()}
	}
	if ep := w.focusedEditor(); ep != nil {
		if f := ep.Active(); f != nil && f.Path != "" {
			fs := f.FS
			if fs == nil {
				fs = vfs.Local
			}
			if sh, ok := fs.(*vfs.SSHFS); ok {
				return &gitTarget{kind: "ssh", sh: sh, dir: fs.Dir(f.Path)}
			}
			if fs == vfs.Posix {
				if d, p, ok := uncToWSL(f.Path); ok {
					return &gitTarget{kind: "wsl", distro: d, dir: fs.Dir(p)}
				}
			}
			return &gitTarget{kind: "local", dir: filepath.Dir(f.Path)}
		}
		return nil
	}
	if t == nil || n == nil || n.Leaf == nil {
		return &gitTarget{kind: "local", dir: w.focusedCWD()}
	}
	switch p := n.Leaf.(type) {
	case *AgentSessionPane:
		targetID := p.TargetID
		if targetID == "" && p.Sess != nil {
			targetID = p.Sess.Snapshot().TargetID
		}
		if targetID == "" {
			targetID = n.TargetID
		}
		dir := p.CWD()
		if dir == "" {
			dir = n.DaemonCwd
		}
		return w.gitTargetForEnv(targetID, dir)
	case *NewSessionPane:
		targetID := p.TargetID
		if targetID == "" {
			targetID = n.TargetID
		}
		return w.gitTargetForEnv(targetID, p.CWD())
	}
	return nil
}

// gitTargetForEnv builds a git target from a Kettu environment id
// ("local", "wsl:<distro>", "ssh:<host>") and its working directory.
func (w *Workspace) gitTargetForEnv(targetID, dir string) *gitTarget {
	switch {
	case strings.HasPrefix(targetID, "ssh:"):
		host := strings.TrimPrefix(targetID, "ssh:")
		if host == "" {
			return &gitTarget{kind: "local", dir: filepath.FromSlash(dir)}
		}
		if !strings.HasPrefix(dir, "/") {
			dir = ""
		}
		return &gitTarget{kind: "ssh", host: host, sh: w.sshFSFor(host, nil, nil), dir: dir}
	case strings.HasPrefix(targetID, "wsl:"):
		distro := strings.TrimPrefix(targetID, "wsl:")
		if drv, rest, ok := mntDrive(dir); ok {
			return &gitTarget{kind: "local", dir: drv + `:\` + rest}
		}
		return &gitTarget{kind: "wsl", distro: distro, dir: dir}
	default:
		if dir == "" {
			dir = w.focusedCWD()
		}
		return &gitTarget{kind: "local", dir: filepath.FromSlash(dir)}
	}
}

// dirFS renders t.dir in the fs path space (UNC for WSL, remote abs
// for ssh) so inside can compare it against the bound repo root.
func (t *gitTarget) dirFS() string {
	switch t.kind {
	case "wsl":
		base := "//wsl.localhost/" + t.distro
		if _, err := os.Stat(base); err != nil {
			base = "//wsl$/" + t.distro
		}
		return vfs.Posix.Join(base, strings.TrimPrefix(t.dir, "/"))
	case "ssh":
		return t.dir
	}
	return filepath.FromSlash(t.dir)
}

// inside reports whether the new target's dir lies under the already
// bound repo root — the common focus-hop case (terminal ↔ a file in
// the same repo). Then the binding stays and only the key updates,
// avoiding a blank-and-reload flash on every pane switch.
func (t *gitTarget) inside(fsys vfs.FS, root string) bool {
	rel, err := fsys.Rel(root, t.dirFS())
	return err == nil && rel != ".." &&
		!strings.HasPrefix(rel, "../") && !strings.HasPrefix(rel, "..\\")
}

// sshCWD is the remote cwd when the session reported one ("" → remote
// home at resolve time).
func sshCWD(s *session.Session) string {
	if cwd := s.CWD(); strings.HasPrefix(cwd, "/") {
		return cwd
	}
	return ""
}

// uncToWSL maps "//wsl.localhost/<d>/<p>" (or //wsl$/) back to the
// distro name and the path inside it.
func uncToWSL(p string) (distro, posix string, ok bool) {
	for _, pre := range []string{"//wsl.localhost/", "//wsl$/"} {
		if strings.HasPrefix(p, pre) {
			rest := p[len(pre):]
			if i := strings.IndexByte(rest, '/'); i >= 0 {
				return rest[:i], "/" + rest[i+1:], true
			}
			return rest, "/", true
		}
	}
	return "", "", false
}

// sync rebinds the panel to the focused context and keeps the poll
// alive; gitView calls it every build.
func (g *gitPanel) sync() {
	t := g.ws.gitTarget()
	if t == nil && g.tgt == nil {
		// A utility leaf never yanks the panel, but an unbound panel must
		// still mount somewhere instead of staying blank.
		t = &gitTarget{kind: "local", dir: g.ws.focusedCWD()}
	}
	// If the panel auto-bound to a non-repo (e.g. startup NewSessionPane in
	// UserHomeDir) even with pinned=true, recover onto the newly focused dir
	// unless the user explicitly picked that folder via pickChoose.
	autoRecoverNotRepo := g.notRepo && !g.manualPick && g.tgt != nil && t != nil && t.key() != g.tgt.key()
	if t != nil && (g.tgt == nil || autoRecoverNotRepo || (!g.pinned && t.key() != g.key)) {
		if !autoRecoverNotRepo && g.tgt != nil && g.st != nil && g.fsys != nil && g.fsRoot != "" && t.inside(g.fsys, g.fsRoot) {
			g.key = t.key() // same repo, different leaf dir: adopt, no rebind
		} else {
			g.bind(t)
		}
	}
	g.maybePoll()
}

// followNow rebinds to the focused pane's context once — the header's
// sync click; right-click toggles pinned instead (explorer's pair).
func (g *gitPanel) followNow() {
	g.key = "" // force a bind regardless of the inside shortcut
	g.manualPick = false
	t := g.ws.gitTarget()
	if t == nil {
		t = &gitTarget{kind: "local", dir: g.ws.focusedCWD()}
	}
	g.bind(t)
	g.ws.changed()
}

// pickFS is the filesystem the folder picker browses and where it
// starts: this machine's files, the UNC root inside a distro, or the
// ssh channel of a remote host — the machine the panel speaks git with.
func (t *gitTarget) pickFS() (vfs.FS, string) {
	switch t.kind {
	case "ssh":
		f := t.sshFS()
		root := t.dir
		if root == "" {
			root = "/"
		}
		return f, root
	case "wsl":
		base := "//wsl.localhost/" + t.distro
		if _, err := os.Stat(base); err != nil {
			base = "//wsl$/" + t.distro
		}
		return vfs.Posix, vfs.Posix.Join(base, strings.TrimPrefix(t.dir, "/"))
	}
	return vfs.Local, filepath.FromSlash(t.dir)
}

// openPicker drops the folder tree from the header chip, rooted where
// the panel stands. A tree is kept until the panel rebinds: opening and
// closing it costs no listing.
func (g *gitPanel) openPicker() {
	if g.tgt == nil {
		g.tgt = &gitTarget{kind: "local", dir: g.ws.focusedCWD()}
	}
	if g.pick == nil {
		fsys, root := g.tgt.pickFS()
		g.pickFS = fsys
		g.pickRoot = fsys.Clean(root)
		g.pick = filetree.NewFS(fsys, g.pickRoot)
		g.pick.OnLoad = func() { g.svc.Invalidate() }
		g.pick.Expand(g.pickRoot)
	}
	g.pickOpen = true
	g.ws.changed()
}

// pickUp re-roots the tree one level up, so a folder outside the one
// the panel stands on is reachable without a typed path.
func (g *gitPanel) pickUp() {
	if g.pickFS == nil {
		return
	}
	parent := g.pickFS.Dir(g.pickRoot)
	if parent == "" || parent == g.pickRoot {
		return
	}
	g.pickRoot = parent
	g.pick = filetree.NewFS(g.pickFS, parent)
	g.pick.OnLoad = func() { g.svc.Invalidate() }
	g.pick.Expand(parent)
	g.ws.changed()
}

// pickChoose binds the panel to a folder picked from the tree. A manual
// pick pins it in-memory for the session without altering global settings.
func (g *gitPanel) pickChoose(dir string) {
	if g.pickFS == nil {
		return
	}
	g.pinned = true
	g.pickOpen = false
	g.bind(gitTargetFor(g.tgt, dir))
	g.manualPick = true
	g.ws.changed()
}

// folderLabel is the header chip's word: the bound folder's own name,
// not the road to it.
func (g *gitPanel) folderLabel() string {
	if g.tgt == nil {
		return "…"
	}
	dir := strings.TrimRight(g.tgt.dir, "/\\")
	if i := strings.LastIndexAny(dir, "/\\"); i >= 0 && dir[i+1:] != "" {
		return dir[i+1:]
	}
	if dir == "" {
		return "/"
	}
	return dir
}

// bind swaps the repo: bump gen so in-flight results die, resolve the
// toplevel off-thread, then load everything fresh.
func (g *gitPanel) bind(t *gitTarget) {
	g.key = t.key()
	g.manualPick = false
	g.gen++
	g.cli, g.root, g.fsRoot, g.fsys, g.tgt = nil, "", "", nil, t
	g.pick, g.pickFS, g.pickRoot, g.pickOpen = nil, nil, "", false
	g.st, g.stErr, g.stAt = nil, "", time.Time{}
	g.commits, g.logErr, g.logAt = nil, "", time.Time{}
	g.branches, g.stashes, g.brAt = nil, nil, time.Time{}
	g.resolving, g.notRepo, g.noGit, g.resErr = true, false, false, ""
	g.stBusy, g.logBusy, g.brBusy = false, false, false
	g.out, g.outErr = "", false
	w := g.ws
	cli := w.gitClient(t)
	gen := g.gen
	go func() {
		// If the git target shares a connecting SSH client with the terminal,
		// wait for authentication instead of racing ahead and failing.
		if t.sh != nil && t.sh.Backend != nil {
			<-t.sh.Backend.Ready()
			if err := t.sh.Backend.Err(); err != nil {
				w.post(func() {
					if g.gen != gen {
						return
					}
					g.resolving = false
					g.resErr = err.Error()
					w.changed()
				})
				return
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		root, err := cli.Root(ctx)
		cancel()
		w.post(func() {
			if g.gen != gen {
				return
			}
			g.resolving = false
			if err != nil {
				g.cli = cli // kept so Init/retry ops can still run
				var ee *gitcmd.Error
				switch {
				case errors.As(err, &ee) && ee.NotRepo():
					g.notRepo = true
					g.root = cli.Dir
					if g.root == "" {
						g.root = t.dir
					}
					fsys, fsRoot := t.fsOf(cli.Dir)
					g.fsys, g.fsRoot = fsys, fsRoot
				case errors.As(err, &ee) && ee.Missing():
					g.noGit = true
				default:
					g.resErr = err.Error()
				}
				w.changed()
				return
			}
			g.cli, g.root = cli, root
			fsys, fsRoot := t.fsOf(root)
			g.fsys, g.fsRoot = fsys, fsRoot
			g.refreshStatus()
			g.refreshRefs()
			w.changed()
		})
	}()
}

// pollEvery is the status cadence: ssh roundtrips get a slow clock.
func (g *gitPanel) pollEvery() time.Duration {
	if g.cli != nil && g.cli.Remote {
		return 15 * time.Second
	}
	return 4 * time.Second
}

// maybePoll kicks overdue refreshes; every run checks busy flags so
// polls can't pile up on a slow remote.
func (g *gitPanel) maybePoll() {
	if g.cli == nil || g.resolving || g.notRepo || g.noGit || g.resErr != "" {
		return
	}
	if time.Since(g.stAt) > g.pollEvery() {
		g.refreshStatus()
	}
	if g.tab == 1 && time.Since(g.logAt) > 20*time.Second {
		g.refreshLog()
	}
	if time.Since(g.brAt) > 60*time.Second {
		g.refreshRefs()
	}
}

func (g *gitPanel) refreshStatus() {
	cli := g.cli
	if cli == nil || g.stBusy {
		return
	}
	g.stBusy = true
	gen := g.gen
	w := g.ws
	go func() {
		st, err := cli.Status(context.Background())
		w.post(func() {
			g.stBusy = false
			if g.gen != gen {
				return
			}
			g.stAt = time.Now()
			if err != nil {
				g.stErr = err.Error()
			} else {
				g.st, g.stErr = st, ""
			}
			w.changed()
		})
	}()
}

func (g *gitPanel) refreshLog() {
	cli := g.cli
	if cli == nil || g.logBusy {
		return
	}
	g.logBusy = true
	gen := g.gen
	scope := g.logScope
	w := g.ws
	go func() {
		commits, err := cli.LogRef(context.Background(), scope, 400)
		w.post(func() {
			g.logBusy = false
			if g.gen != gen {
				return
			}
			g.logAt = time.Now()
			if err != nil {
				g.logErr = err.Error()
			} else {
				g.commits, g.logErr = commits, ""
				g.graph = layoutGraph(commits)
			}
			w.changed()
		})
	}()
}

// refreshRefs reloads branches and stashes together — they're the
// branch popup's and stash menu's data.
func (g *gitPanel) refreshRefs() {
	cli := g.cli
	if cli == nil || g.brBusy {
		return
	}
	g.brBusy = true
	gen := g.gen
	w := g.ws
	go func() {
		ctx := context.Background()
		brs, berr := cli.Branches(ctx)
		ss, _ := cli.Stashes(ctx)
		w.post(func() {
			g.brBusy = false
			if g.gen != gen {
				return
			}
			g.brAt = time.Now()
			if berr == nil {
				g.branches = brs
			}
			g.stashes = ss
			w.changed()
		})
	}()
}

// op runs a mutation: marks busy, runs off-thread, publishes the
// output strip, then refreshes status (+refs/log when refs may have
// moved — most ops do, and the extra roundtrips are local-cheap).
func (g *gitPanel) op(fn func(ctx context.Context, cli *gitcmd.Client) (string, error)) {
	cli := g.cli
	if cli == nil {
		return
	}
	gen := g.gen
	g.busy++
	w := g.ws
	go func() {
		out, err := fn(context.Background(), cli)
		w.post(func() {
			g.busy--
			if g.gen != gen {
				return
			}
			if err != nil {
				g.out, g.outErr = err.Error(), true
			} else {
				g.out, g.outErr = out, false
			}
			g.refreshStatus()
			g.refreshRefs()
			g.refreshLog()
			w.changed()
		})
	}()
}

// pendingKey runs op with a row-level spinner.
func (g *gitPanel) pendingOp(key string, fn func(ctx context.Context, cli *gitcmd.Client) (string, error)) {
	if g.pending[key] {
		return
	}
	g.pending[key] = true
	w := g.ws
	g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) {
		out, err := fn(ctx, cli)
		w.post(func() { delete(g.pending, key) })
		return out, err
	})
}

// --- panel actions (called from gitview's handlers) -----------------

func (g *gitPanel) stage(ch gitcmd.Change)   { g.stagePaths([]string{ch.Path}) }
func (g *gitPanel) stagePaths(paths []string) {
	g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) {
		return cli.Stage(ctx, paths...)
	})
}
func (g *gitPanel) unstage(ch gitcmd.Change) {
	g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) {
		return cli.Unstage(ctx, ch.Path)
	})
}
func (g *gitPanel) discard(ch gitcmd.Change) {
	w := g.ws
	w.ask = &confirmAsk{
		open:    true,
		title:   i18n.T("gotta.git.discard_title"),
		message: i18n.T("gotta.git.discard_msg", ch.Path),
		confirm: i18n.T("gotta.git.discard"),
		danger:  true,
		onYes: func() {
			g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) {
				return cli.Discard(ctx, ch.Path)
			})
		},
	}
	w.changed()
}

// clean removes an untracked path — git clean -fd handles both files
// and directories, and the confirm names what disappears.
func (g *gitPanel) clean(ch gitcmd.Change) {
	w := g.ws
	w.ask = &confirmAsk{
		open:    true,
		title:   i18n.T("gotta.git.delete_title"),
		message: i18n.T("gotta.git.delete_msg", ch.Path),
		confirm: i18n.T("gotta.git.delete"),
		danger:  true,
		onYes: func() {
			g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) {
				return cli.Clean(ctx, ch.Path)
			})
		},
	}
	w.changed()
}

// discardAll resets every tracked worktree change; untracked files
// stay (that's checkout's semantics — matching IDEA's Rollback).
func (g *gitPanel) discardAll() {
	w := g.ws
	w.ask = &confirmAsk{
		open:    true,
		title:   i18n.T("gotta.git.discard_title"),
		message: i18n.T("gotta.git.discard_all_msg"),
		confirm: i18n.T("gotta.git.discard"),
		danger:  true,
		onYes: func() {
			g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) {
				return cli.Discard(ctx, ".")
			})
		},
	}
	w.changed()
}

func (g *gitPanel) commit(amend, push bool) {
	msg := strings.TrimSpace(g.msg)
	if msg == "" && !amend {
		g.out, g.outErr = i18n.T("gotta.git.no_message"), true
		g.ws.changed()
		return
	}
	w := g.ws
	setUpstream := g.st == nil || g.st.Upstream == ""
	g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) {
		out, err := cli.Commit(ctx, msg, amend)
		if err != nil {
			return "", err
		}
		w.post(func() { g.msg = "" })
		if !push {
			return out, nil
		}
		po, perr := cli.Push(ctx, setUpstream)
		if perr != nil {
			return "", fmt.Errorf("%s\n%s", out, perr.Error())
		}
		return out + "\n" + po, nil
	})
}

// ignore appends the path to the repo's .gitignore through the panel's
// fs — remote roots get the file written over their channel.
func (g *gitPanel) ignore(ch gitcmd.Change) {
	fsys := g.fsys
	if fsys == nil {
		return
	}
	path := fsys.Join(g.fsRoot, ".gitignore")
	line := "/" + strings.TrimPrefix(ch.Path, "/")
	gen := g.gen
	w := g.ws
	go func() {
		old, _ := fsys.Read(path)
		content := string(old)
		if content != "" && !strings.HasSuffix(content, "\n") {
			content += "\n"
		}
		content += line + "\n"
		err := fsys.Write(path, []byte(content))
		w.post(func() {
			if g.gen != gen {
				return
			}
			if err != nil {
				g.out, g.outErr = err.Error(), true
			} else {
				g.out, g.outErr = i18n.T("gotta.git.ignored", line), false
			}
			g.refreshStatus()
			w.changed()
		})
	}()
}

// openFile opens the worktree file in the tab's editor pane.
func (g *gitPanel) openFile(rel string) {
	fsys := g.fsys
	if fsys == nil {
		return
	}
	if err := g.ws.OpenPathFS(fsys, g.abs(rel), 0, 0); err != nil {
		g.out, g.outErr = err.Error(), true
		g.ws.changed()
	}
}

// openDiff fetches both sides off-thread then opens the editor pane's
// diff tab. Which revisions depends on the row: staged compares HEAD
// to the index, unstaged HEAD to the worktree, untracked empty to the
// worktree. Commit-file rows pass their revs in.
func (g *gitPanel) openDiff(ch gitcmd.Change, staged bool) {
	cli := g.cli
	fsys := g.fsys
	if cli == nil || fsys == nil {
		return
	}
	if ch.Unmerged() {
		g.openFile(ch.Path)
		return
	}
	gen := g.gen
	absPath := g.abs(ch.Path)
	w := g.ws
	go func() {
		ctx := context.Background()
		var oldText, newText []byte
		var err error
		oldPath := ch.Path
		if ch.Orig != "" {
			oldPath = ch.Orig
		}
		isDel := (staged && ch.X == 'D') || (!staged && ch.Y == 'D')
		if ch.Untracked() {
			newText, err = readCap(fsys, absPath)
		} else if staged {
			if ch.X != 'A' {
				oldText, _ = cli.ShowBlob(ctx, "HEAD:"+oldPath)
			}
			if ch.X != 'D' {
				newText, err = cli.ShowBlob(ctx, ":"+ch.Path)
			}
		} else {
			oldText, _ = cli.ShowBlob(ctx, "HEAD:"+oldPath)
			if len(oldText) == 0 && ch.X == 'A' {
				oldText, _ = cli.ShowBlob(ctx, ":"+ch.Path)
			}
			if ch.Y != 'D' {
				newText, err = readCap(fsys, absPath)
			}
		}
		w.post(func() {
			if g.gen != gen {
				return
			}
			if err != nil {
				g.out, g.outErr = err.Error(), true
				w.changed()
				return
			}
			if binaryBytes(oldText) || binaryBytes(newText) {
				if isDel {
					g.out, g.outErr = i18n.T("gotta.git.binary"), true
					w.changed()
					return
				}
				g.openFile(ch.Path)
				return
			}
			title := ch.Path
			if staged {
				title += " (staged)"
			}
			w.openDiffFS(fsys, absPath, title, string(oldText), string(newText))
		})
	}()
}

// openCommitDiff diffs a file between a commit and its first parent.
func (g *gitPanel) openCommitDiff(sha, subject string, cf gitcmd.CommitFile) {
	cli := g.cli
	if cli == nil {
		return
	}
	gen := g.gen
	w := g.ws
	go func() {
		ctx := context.Background()
		oldPath := cf.Path
		if cf.Orig != "" {
			oldPath = cf.Orig
		}
		var oldText, newText []byte
		var err error
		if cf.Status != 'A' {
			oldText, err = cli.ShowBlob(ctx, sha+"^:"+oldPath)
			if err != nil {
				oldText = nil // root commit / parentless
			}
		}
		if cf.Status != 'D' {
			newText, err = cli.ShowBlob(ctx, sha+":"+cf.Path)
		}
		w.post(func() {
			if g.gen != gen {
				return
			}
			if err != nil {
				g.out, g.outErr = err.Error(), true
				w.changed()
				return
			}
			if binaryBytes(oldText) || binaryBytes(newText) {
				g.out, g.outErr = i18n.T("gotta.git.binary"), true
				w.changed()
				return
			}
			w.openDiffFS(g.fsys, g.abs(cf.Path), sha[:min(7, len(sha))]+" "+cf.Path, string(oldText), string(newText))
		})
	}()
}

// openMergeTool reads the conflicted worktree file and opens the
// merge tab — IDEA's "Merge Revisions" dialog as an editor tab.
func (g *gitPanel) openMergeTool(ch gitcmd.Change) {
	fsys := g.fsys
	if fsys == nil {
		return
	}
	abs := g.abs(ch.Path)
	gen := g.gen
	w := g.ws
	go func() {
		text, err := readCap(fsys, abs)
		w.post(func() {
			if g.gen != gen {
				return
			}
			if err != nil {
				g.out, g.outErr = err.Error(), true
				w.changed()
				return
			}
			w.openMergeFS(fsys, abs, ch.Path, string(text))
		})
	}()
}

// markResolved runs `git add` for a merge tab's saved file — the pane
// calls back through openMergeFS's wiring.
func (g *gitPanel) markResolved(fsys vfs.FS, absPath string) {
	if fsys == nil || g.cli == nil {
		return
	}
	rel, err := fsys.Rel(g.fsRoot, absPath)
	if err != nil {
		return
	}
	g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) {
		return cli.MarkResolved(ctx, rel)
	})
}

// openBlame annotates the worktree file at HEAD into an editor tab —
// the panel's "Annotate" (IDEA's Git > Annotate).
func (g *gitPanel) openBlame(ch gitcmd.Change) {
	cli := g.cli
	if cli == nil {
		return
	}
	gen := g.gen
	w := g.ws
	go func() {
		lines, err := cli.Blame(context.Background(), ch.Path)
		w.post(func() {
			if g.gen != gen {
				return
			}
			if err != nil {
				g.out, g.outErr = err.Error(), true
				w.changed()
				return
			}
			var b strings.Builder
			for _, l := range lines {
				sha := l.SHA
				if len(sha) > 8 {
					sha = sha[:8]
				}
				fmt.Fprintf(&b, "%s %-14s %s %5d  %s\n", sha, l.Author,
					l.When.Format("2006-01-02"), l.Line, l.Text)
			}
			w.openTextFS(g.fsys, g.abs(ch.Path), "blame:"+ch.Path, b.String())
		})
	}()
}

// openTextFS opens a read-only text tab in the editor pane.
func (w *Workspace) openTextFS(fsys vfs.FS, path, title, text string) {
	ep, reveal := w.editorTarget()
	if ep == nil {
		return
	}
	ep.OpenText(path, title, text, fsys)
	reveal()
}

// checkedPaths lists the marked files' repo-relative paths.
func (g *gitPanel) checkedPaths() []string {
	var out []string
	for p, on := range g.checked {
		if on {
			out = append(out, p)
		}
	}
	return out
}

// commitChecked commits only the marked paths (git commit -o) — the
// changelist-style "commit a subset regardless of the index".
func (g *gitPanel) commitChecked(msg string, amend bool) {
	paths := g.checkedPaths()
	if len(paths) == 0 {
		return
	}
	g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) {
		out, err := cli.CommitOnly(ctx, msg, paths...)
		if err == nil {
			g.ws.post(func() { clear(g.checked) })
		}
		return out, err
	})
}

// openRebase fetches the todo list for the last n commits.
func (g *gitPanel) openRebase(n int) {
	cli := g.cli
	if cli == nil {
		return
	}
	gen := g.gen
	w := g.ws
	g.todoOpen, g.todoErr, g.todoN = true, "", n
	g.todo = nil
	w.changed()
	go func() {
		items, err := cli.RebaseTodo(context.Background(), n)
		w.post(func() {
			if g.gen != gen {
				return
			}
			if err != nil {
				g.todoErr = err.Error()
			} else {
				g.todo = items
			}
			w.changed()
		})
	}()
}

// todoText serializes the edited list into rebase -i's script format.
func (g *gitPanel) todoText() []byte {
	var b strings.Builder
	for _, it := range g.todo {
		fmt.Fprintf(&b, "%s %s %s\n", it.Action, it.SHA, it.Subject)
	}
	return []byte(b.String())
}

// applyRebase writes the todo to a scratch file and runs rebase -i
// with a sequence.editor that copies it over git's own todo.
func (g *gitPanel) applyRebase() {
	cli := g.cli
	if cli == nil || len(g.todo) == 0 {
		return
	}
	n := g.todoN
	todo := g.todoText()
	g.todoOpen = false
	gen := g.gen
	w := g.ws
	go func() {
		path, err := cli.WriteFile(context.Background(), "gotta-todo.txt", todo)
		w.post(func() {
			if g.gen != gen {
				return
			}
			if err != nil {
				g.out, g.outErr = err.Error(), true
				w.changed()
				return
			}
			g.op(func(ctx context.Context, c2 *gitcmd.Client) (string, error) {
				return c2.RebaseInteractive(ctx, "cp '"+path+"'", n)
			})
		})
	}()
}

// firstConflict returns a conflicted row for the banner's button.
func (g *gitPanel) firstConflict() (gitcmd.Change, bool) {
	if g.st == nil {
		return gitcmd.Change{}, false
	}
	for _, ch := range g.st.Changes {
		if ch.Unmerged() {
			return ch, true
		}
	}
	return gitcmd.Change{}, false
}

// abs joins a repo-relative path to the fs-visible root.
func (g *gitPanel) abs(rel string) string {
	if g.fsys == nil {
		return rel
	}
	if g.fsys == vfs.Local {
		rel = filepath.FromSlash(rel)
	}
	return g.fsys.Join(g.fsRoot, rel)
}

func readCap(fsys vfs.FS, path string) ([]byte, error) {
	const cap = 4 << 20
	st, err := fsys.Stat(path)
	if err != nil {
		return nil, err
	}
	if st.Size > cap {
		return nil, errors.New(i18n.T("gotta.git.too_big"))
	}
	return fsys.Read(path)
}

func binaryBytes(b []byte) bool {
	n := min(len(b), 8192)
	for i := 0; i < n; i++ {
		if b[i] == 0 {
			return true
		}
	}
	return false
}

// toggleCommit lazily loads then expands a commit's file list.
func (g *gitPanel) toggleCommit(sha string) {
	if _, ok := g.expanded[sha]; ok {
		delete(g.expanded, sha)
		g.ws.changed()
		return
	}
	cli := g.cli
	if cli == nil {
		return
	}
	g.expanded[sha] = nil
	gen := g.gen
	w := g.ws
	go func() {
		files, err := cli.CommitFiles(context.Background(), sha)
		w.post(func() {
			if g.gen != gen {
				return
			}
			if err != nil {
				delete(g.expanded, sha)
				g.out, g.outErr = err.Error(), true
			} else {
				g.expanded[sha] = files
			}
			w.changed()
		})
	}()
	g.ws.changed()
}

// openDiffFS opens (or creates) the window's editor pane and gives it a
// diff tab.
func (w *Workspace) openDiffFS(fsys vfs.FS, path, title, oldText, newText string) {
	ep, reveal := w.editorTarget()
	if ep == nil {
		return
	}
	ep.OpenDiff(path, title, fsys, oldText, newText)
	reveal()
}

// openMergeFS opens (or creates) the window's editor pane and gives it a
// merge tab; saving writes through fsys and marks the path resolved.
func (w *Workspace) openMergeFS(fsys vfs.FS, absPath, rel, text string) {
	ep, reveal := w.editorTarget()
	if ep == nil {
		return
	}
	ep.OpenMerge(fsys, absPath, rel, text)
	ep.OnMerged = func(fsys2 vfs.FS, abs2 string) {
		if g := w.git; g != nil {
			g.markResolved(fsys2, abs2)
		}
	}
	reveal()
}

// ToggleGit opens the right inspector drawer on the git page (Alt+2),
// closing it when already showing Git.
func (w *Workspace) ToggleGit() {
	if w.rightOpen && w.rightPage == rightGit {
		w.rightOpen = false
	} else {
		w.rightPage = rightGit
		w.rightOpen = true
	}
	w.changed()
}

// GitOpen opens the right inspector drawer on the git page (scene hook).
func (w *Workspace) GitOpen() {
	w.rightPage = rightGit
	w.rightOpen = true
	w.changed()
}

// GitTab selects the panel's page ("changes"|"log"), for tests and
// the scene hook.
func (w *Workspace) GitTab(name string) {
	g := w.gitPanelFor()
	switch name {
	case "log", "history":
		g.tab = 1
		g.refreshLog()
	case "branches", "branch":
		g.tab = 2
		g.refreshRefs()
	default:
		g.tab = 0
	}
	w.changed()
}
