package workspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"gotta/internal/editorpane"
	"gotta/internal/filetree"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/project"
	"gotta/internal/session"
	"gotta/internal/settings"
	"gotta/internal/shell"
	"gotta/internal/sshconfig"
	"gotta/internal/sshconn"
	"gotta/internal/termview"
	"gotta/internal/theme"
	"gotta/internal/vfs"
)

// explorer is the left project panel: a lazy file tree rooted at the
// git repository root containing the focused pane's cwd (Warp roots the
// tree at the repo, falling back to the cwd itself).
type explorer struct {
	ws           *Workspace
	tree         *filetree.Tree
	width        float32
	root         string
	fsys         vfs.FS               // nil/Local → this machine; an SSHFS for remote trees
	fsLabel      string               // header name for remote roots ("ssh:host")
	auto         bool                 // root follows the focused pane's cwd
	mtimes       map[string]time.Time // loaded dirs' last-seen mtime
	svc          ui.Services
	openIn       func(path string, line, col int)
	cd           func(dir string)
	rename       *filetree.Entry // entry being renamed inline
	renBuf       string
	renHandle    ui.Handle
	renFocused   bool
	search       string // live filename filter in the header toolbar
	errMsg       string // visible inline banner for delete/rename/create errors
	watchAt      time.Time
	watchBusy    bool
	selPath       string         // the row the user last clicked
	reveal        string         // auto-follow target: expand the chain to this path
	lastReveal    string         // the target reveal last ran for (change detection)
	scroll        ui.ScrollState // tree list scroll offset
	scrollToSel   bool           // scroll selected row into view on next layout pass
	sshRevealPath string         // pending reveal path while an SSH mount probe is in flight
	mountErr     string         // a remote root that failed to mount (ssh probe)
	sshBackend   vfs.SSHBackend // shared SSH connection bound to current ssh:* mount
	sshHome      string         // cached remote home directory for current ssh:* mount
	sshTargetCWD string         // latest remote cwd requested while an SSH mount probe is in flight
	sshAuthHost  string         // non-empty when mountErr can be resolved via password modal
	sshAuthArgs  []string
	sshAuthCWD   string
	sshProbeSeq  uint64 // cancels stale async SSH mount probes
	xferMu       sync.Mutex
	xfers        []*xfer    // in-flight and finished uploads/downloads
	frac         float32    // slide-in/out progress, 1 = fully open
	seen         bool       // frac's anim channel was Jump'd on this mount
	split        splitState // sidebar width splitter state
	proj         *explorerProjectState
}

func (w *Workspace) newExplorer() *explorer {
	return &explorer{ws: w, width: 22, auto: !settings.Current().Values().ExplorerFollowPinned, mtimes: map[string]time.Time{}}
}

// fs resolves the tree's filesystem (local when none is mounted).
func (e *explorer) fs() vfs.FS {
	if e.fsys == nil {
		return vfs.Local
	}
	return e.fsys
}

// remote reports a mounted non-default filesystem (WSL UNC or SSH),
// where upload/download/drag-upload actions apply.
func (e *explorer) remote() bool { return e.fsys != nil }

// --- transfers -------------------------------------------------------------

// xfer is an in-flight or just-finished upload/download, painted in the
// explorer's footer. Workers write done; the view reads state.
type xfer struct {
	label string
	dst   string // a download's local path — drives open/reveal buttons
	mu    sync.Mutex
	done  int64
	total int64
	err   string
	fin   bool
}

func (x *xfer) add(n int64) {
	x.mu.Lock()
	x.done += n
	x.mu.Unlock()
}
func (x *xfer) finish(err error) {
	x.mu.Lock()
	if err != nil {
		x.err = err.Error()
	}
	x.fin = true
	x.mu.Unlock()
}

func (x *xfer) state() (done, total int64, err string, fin bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.done, x.total, x.err, x.fin
}

// progress counts bytes through an io.Copy into a transfer.
type progressWriter struct {
	w  io.Writer
	fn func(int64)
}

func (p *progressWriter) Write(b []byte) (int, error) {
	n, err := p.w.Write(b)
	p.fn(int64(n))
	return n, err
}

// countReader counts bytes read for upload progress.
type countReader struct {
	r  io.Reader
	fn func(int64)
}

func (c *countReader) Read(b []byte) (int, error) {
	n, err := c.r.Read(b)
	c.fn(int64(n))
	return n, err
}

func (e *explorer) newXfer(label string, total int64) *xfer {
	t := &xfer{label: label, total: total}
	e.xferMu.Lock()
	e.xfers = append(e.xfers, t)
	e.xferMu.Unlock()
	return t
}

func (e *explorer) xfersList() []*xfer {
	e.xferMu.Lock()
	defer e.xferMu.Unlock()
	return append([]*xfer(nil), e.xfers...)
}

// dropXfer removes one row; clearDone drops every finished one.
func (e *explorer) dropXfer(x *xfer) {
	e.xferMu.Lock()
	defer e.xferMu.Unlock()
	e.xfers = slices.DeleteFunc(e.xfers, func(t *xfer) bool { return t == x })
}

func (e *explorer) clearDone() {
	e.xferMu.Lock()
	defer e.xferMu.Unlock()
	e.xfers = slices.DeleteFunc(e.xfers, func(t *xfer) bool {
		_, _, _, fin := t.state()
		return fin
	})
}

// download saves a remote file locally through the save dialog.
func (e *explorer) download(ent *filetree.Entry) {
	fsys, svc := e.fs(), e.svc
	go func() {
		dst, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Title:       i18n.T("file_tree.download"),
			DefaultPath: ent.Name,
		})
		if dst == "" || err != nil {
			return
		}
		st, _ := fsys.Stat(ent.Path)
		t := e.newXfer(i18n.T("gotta.xfer.downloading", ent.Name), st.Size)
		t.dst = dst
		f, err := os.Create(dst)
		if err == nil {
			err = fsys.ReadTo(ent.Path, &progressWriter{w: f, fn: func(n int64) {
				t.add(n)
				svc.Invalidate()
			}})
		}
		cerr := f.Close()
		if err == nil {
			err = cerr
		}
		t.finish(err)
		svc.Invalidate()
	}()
}

// upload copies local OS paths into dir — the menu's pick, or files
// dropped from Explorer.
func (e *explorer) upload(dir string, paths []string) {
	fsys, svc := e.fs(), e.svc
	go func() {
		var total int64
		var files []string
		for _, p := range paths {
			if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
				total += fi.Size()
				files = append(files, p)
			}
		}
		if len(files) == 0 {
			return
		}
		t := e.newXfer(i18n.T("gotta.xfer.uploading", filepath.Base(files[0])), total)
		for _, p := range files {
			f, err := os.Open(p)
			if err == nil {
				dst := fsys.Join(dir, filepath.Base(p))
				err = fsys.WriteFrom(dst, &countReader{r: f, fn: func(n int64) {
					t.add(n)
					svc.Invalidate()
				}})
				f.Close()
			}
			if err != nil {
				t.finish(err)
				return
			}
		}
		t.finish(nil)
		e.postReload(dir)
	}()
}

// pickUpload opens the file dialog and uploads the picks into dir.
func (e *explorer) pickUpload(dir string) {
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Title:    i18n.T("file_tree.upload_files"),
			Multiple: true,
		})
		if err == nil && len(paths) > 0 {
			e.upload(dir, paths)
		}
	}()
}

// gitRoot walks up from dir to the nearest directory holding .git, in
// the filesystem's own path syntax (posix trees too — WSL's // UNC
// paths stat through the local provider).
func gitRoot(dir string) string { return gitRootFS(vfs.Local, dir) }

func gitRootFS(fsys vfs.FS, dir string) string {
	d := fsys.Clean(dir)
	for {
		if _, err := fsys.Stat(fsys.Join(d, ".git")); err == nil {
			return d
		}
		up := fsys.Dir(d)
		if up == d {
			return fsys.Clean(dir)
		}
		d = up
	}
}

// explorerFor keeps the tree on the focused pane's filesystem — local
// git root, a WSL distro's UNC root, or an SSH host's remote home — in
// auto mode; pinned roots stay until the picker switches.
func (w *Workspace) explorerFor() *explorer {
	if w.explorer == nil {
		w.explorer = w.newExplorer()
	}
	e := w.explorer
	if e.auto {
		w.followFocusedPane(e)
	} else if e.tree == nil && e.root == "" && e.fsLabel == "" {
		w.followFocusedPane(e) // never mounted: start on the focused pane once
	}
	if e.tree == nil {
		return e
	}
	v := settings.Current().Values()
	e.tree.ShowHidden = v.EditorShowHiddenFiles
	e.tree.ShowSizes = v.EditorShowFileSizes
	e.openIn = func(p string, l, c2 int) { _ = w.OpenPathFS(e.fs(), p, l, c2) }
	e.cd = func(dir string) { w.cdFocused(dir) }
	e.tree.Drain()
	e.stepReveal()
	e.watchTick()
	return e
}

// openExplorerAtFocused switches the sidebar to Files and jumps the tree to
// the focused pane's current working directory.
func (w *Workspace) openExplorerAtFocused() {
	if w.explorer == nil {
		w.explorer = w.newExplorer()
	}
	e := w.explorer
	if e.svc == (ui.Services{}) && w.svc != (ui.Services{}) {
		e.svc = w.svc
	}
	w.rightPage = rightFiles
	w.rightOpen = true
	e.lastReveal = ""
	w.followFocusedPaneMode(e, true)
	w.changed()
}

// followFocusedPane roots the auto explorer on the focused leaf:
// an ssh tab's remote home, a wsl shell's distro, a herdr terminal's
// cwd, the active file's filesystem when an editor has the focus,
// else the local git root.
func (w *Workspace) followFocusedPane(e *explorer) {
	w.followFocusedPaneMode(e, false)
}

func (w *Workspace) followFocusedPaneMode(e *explorer, jump bool) {
	if w.settingsOpen {
		return
	}
	if t := w.ActiveTab(); t != nil && t.Focused != nil && t.Focused.Leaf != nil {
		n := t.Focused
		switch lp := n.Leaf.(type) {
		case *AgentSessionPane:
			targetID := lp.TargetID
			if targetID == "" && lp.Sess != nil {
				targetID = lp.Sess.Meta().TargetID
			}
			if targetID == "" {
				targetID = n.TargetID
			}
			dir := lp.CWD()
			if dir == "" {
				dir = n.DaemonCwd
			}
			w.followTargetAndDir(e, targetID, dir, jump)
			return
		case *NewSessionPane:
			if lp.Cwd != "" && !strings.HasPrefix(lp.TargetID, "ssh:") {
				w.followTargetAndDir(e, lp.TargetID, lp.Cwd, jump)
				return
			}
		case *termview.Pane:
			cwd := ""
			if lp.Sess != nil {
				if ih := lp.Sess.InlineSSH(); ih != nil {
					var cur *vfs.SSHFS
					if lp.Sess.SSHFS != nil && lp.Sess.SSHFS.Host == ih.Host {
						cur = lp.Sess.SSHFS
					}
					w.autoMountSSHAt(e, ih.Host, ih.Args, lp.Sess.CWD(), cur, jump)
					return
				}
				if lp.Sess.SSHHost != "" {
					w.autoMountSSHAt(e, lp.Sess.SSHHost, lp.Sess.SSHArgs, lp.Sess.CWD(), lp.Sess.SSHFS, jump)
					return
				}
				if d, ok := strings.CutPrefix(lp.Sess.ShellID(), "wsl:"); ok {
					w.autoMountWSL(e, lp.Sess, d)
					return
				}
				cwd = lp.Sess.CWD()
			}
			if cwd == "" {
				cwd = n.DaemonCwd
			}
			if n.TargetID != "" && n.TargetID != "local" {
				w.followTargetAndDir(e, n.TargetID, cwd, jump)
				return
			}
			if cwd != "" {
				w.autoLocalRoot(e, cwd)
				return
			}
			w.autoLocal(e)
			return
		case *editorpane.Pane:
			w.autoMountEditor(e, lp)
			return
		}
		// Other utility leaves (Settings, Overview, Agents, MCPHub) keep the
		// mounted root intact so returning to a remote tab does not snap back.
		return
	}
	w.autoLocal(e)
}

func (w *Workspace) followTargetAndDir(e *explorer, targetID, dir string, jump bool) {
	if e == nil {
		return
	}
	targetID = strings.TrimSpace(targetID)
	dir = strings.TrimSpace(dir)
	switch {
	case strings.HasPrefix(targetID, "ssh:"):
		host := strings.TrimPrefix(targetID, "ssh:")
		w.autoMountSSHAt(e, host, nil, dir, nil, jump)
	case strings.HasPrefix(targetID, "wsl:"):
		distro := strings.TrimPrefix(targetID, "wsl:")
		w.autoMountWSLCWD(e, distro, dir)
	default:
		if dir != "" {
			w.autoLocalRoot(e, dir)
		} else {
			w.autoLocal(e)
		}
	}
}

// hasDotSegmentUnder reports whether target sits beneath root via any hidden
// (dot-prefixed) file or directory segment.
func hasDotSegmentUnder(fsys vfs.FS, root, target string) bool {
	rel, err := fsys.Rel(root, target)
	if err != nil || rel == "." || rel == "" {
		return false
	}
	for _, seg := range strings.FieldsFunc(rel, func(r rune) bool { return r == '/' || r == '\\' }) {
		if strings.HasPrefix(seg, ".") && seg != "." && seg != ".." {
			return true
		}
	}
	return false
}

func isUnderLocalRoot(root, target string) bool {
	r := strings.ToLower(filepath.Clean(root))
	t := strings.ToLower(filepath.Clean(target))
	if r == t {
		return true
	}
	sep := string(filepath.Separator)
	if strings.HasSuffix(r, sep) {
		return strings.HasPrefix(t, r)
	}
	return strings.HasPrefix(t, r+sep)
}

func ensureShowHiddenForTarget(e *explorer, fsys vfs.FS, target string) {
	if e.tree != nil && !e.tree.ShowHidden && hasDotSegmentUnder(fsys, e.root, target) {
		e.tree.ShowHidden = true
		e.tree.Reload()
	}
}

// RevealPathInExplorer opens the right sidebar File Explorer, expands ancestor
// directories to absPath, selects it, and scrolls it into view. Works for
// local, WSL, and SSH targets.
func (w *Workspace) RevealPathInExplorer(targetID, absPath string) {
	if w.explorer == nil {
		w.explorer = w.newExplorer()
	}
	e := w.explorer
	if e.svc == (ui.Services{}) && w.svc != (ui.Services{}) {
		e.svc = w.svc
	}
	w.rightPage = rightFiles
	w.rightOpen = true
	e.search = ""
	e.auto = false
	e.lastReveal = ""
	e.sshRevealPath = ""

	targetID = strings.TrimSpace(targetID)
	absPath = strings.TrimSpace(absPath)
	if absPath == "" {
		w.changed()
		return
	}

	switch {
	case strings.HasPrefix(targetID, "wsl:") || strings.HasPrefix(absPath, "//"):
		p := strings.ReplaceAll(absPath, `\`, "/")
		if strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "//") {
			if distro := strings.TrimPrefix(targetID, "wsl:"); distro != "" {
				p = "//wsl.localhost/" + distro + p
			}
		}
		clean := vfs.Posix.Clean(p)
		dir := clean
		if fi, err := vfs.Posix.Stat(clean); err != nil || !fi.Dir {
			dir = vfs.Posix.Dir(clean)
		}
		key := targetID
		if key == "" {
			key = "wsl:"
			parts := strings.Split(strings.TrimPrefix(clean, "//"), "/")
			if len(parts) >= 2 && parts[1] != "" {
				key = "wsl:" + parts[1]
			}
		}
		if e.tree == nil || e.fsLabel != key || !(clean == e.root || strings.HasPrefix(clean, e.root+"/")) {
			e.fsys, e.fsLabel, e.mountErr = vfs.Posix, key, ""
			e.sshBackend, e.sshHome, e.sshTargetCWD, e.sshAuthHost, e.sshAuthArgs, e.sshAuthCWD = nil, "", "", "", nil, ""
			e.newTree(vfs.Posix, gitRootFS(vfs.Posix, dir))
		}
		ensureShowHiddenForTarget(e, vfs.Posix, clean)
		e.askReveal(clean)
		e.scrollToSel = true
		w.changed()

	case strings.HasPrefix(targetID, "ssh:"):
		host := strings.TrimPrefix(targetID, "ssh:")
		if e.tree != nil && e.fsLabel == targetID {
			if target := resolveSSHPath(e.fs(), e.sshHome, absPath); target != "" &&
				(e.root == "/" || target == e.root || strings.HasPrefix(target, e.root+"/")) {
				ensureShowHiddenForTarget(e, e.fs(), target)
				e.askReveal(target)
				e.scrollToSel = true
				w.changed()
				return
			}
		}
		if sh, ok := e.fsys.(*vfs.SSHFS); ok && e.fsLabel == targetID {
			e.sshProbeSeq++
			seq := e.sshProbeSeq
			home := e.sshHome
			go func() {
				target := resolveSSHPath(sh, home, absPath)
				if target == "" {
					target = sh.Clean(strings.ReplaceAll(absPath, `\`, "/"))
				}
				root := sh.Dir(target)
				if fi, err := sh.Stat(target); err == nil && fi.Dir {
					root = target
				}
				w.post(func() {
					if e.sshProbeSeq != seq || e.fsLabel != targetID {
						return
					}
					if e.tree == nil || e.root != root {
						e.newTree(sh, root)
					}
					ensureShowHiddenForTarget(e, sh, target)
					e.askReveal(target)
					e.scrollToSel = true
					w.changed()
				})
			}()
			w.changed()
			return
		}
		e.sshRevealPath = absPath
		w.autoMountSSHAt(e, host, nil, absPath, nil, true)
		w.changed()

	default:
		clean := filepath.Clean(filepath.FromSlash(absPath))
		dir := clean
		if fi, err := os.Stat(clean); err != nil || !fi.IsDir() {
			dir = filepath.Dir(clean)
		}
		if e.tree == nil || e.remote() || e.root == "" || !isUnderLocalRoot(e.root, clean) {
			w.mountLocalRoot(e, dir)
		}
		ensureShowHiddenForTarget(e, e.fs(), clean)
		e.askReveal(clean)
		e.scrollToSel = true
		w.changed()
	}
}

// RevealFSPathInExplorer reveals absPath in the right sidebar explorer using
// the given filesystem (local, WSL Posix, SSHFS, or generic/test vfs.FS).
func (w *Workspace) RevealFSPathInExplorer(fsys vfs.FS, absPath string) {
	if fsys == nil || fsys == vfs.Local {
		w.RevealPathInExplorer("local", absPath)
		return
	}
	if sh, ok := fsys.(*vfs.SSHFS); ok {
		w.RevealPathInExplorer("ssh:"+sh.Host, absPath)
		return
	}
	if fsys.Local() {
		w.RevealPathInExplorer("", absPath)
		return
	}
	if w.explorer == nil {
		w.explorer = w.newExplorer()
	}
	e := w.explorer
	if e.svc == (ui.Services{}) && w.svc != (ui.Services{}) {
		e.svc = w.svc
	}
	w.rightPage = rightFiles
	w.rightOpen = true
	e.search = ""
	e.auto = false
	e.lastReveal = ""
	e.sshRevealPath = ""
	clean := fsys.Clean(absPath)
	if e.fsys != fsys || e.tree == nil || !(e.root == "/" || clean == e.root || strings.HasPrefix(clean, e.root+"/")) {
		e.fsys, e.fsLabel, e.mountErr = fsys, "remote", ""
		e.sshBackend, e.sshHome, e.sshTargetCWD, e.sshAuthHost, e.sshAuthArgs, e.sshAuthCWD = nil, "", "", "", nil, ""
		e.newTree(fsys, fsys.Dir(clean))
	}
	ensureShowHiddenForTarget(e, fsys, clean)
	e.askReveal(clean)
	e.scrollToSel = true
	w.changed()
}

// OpenProjectInExplorer opens the right Files inspector drawer rooted at the
// given target environment and directory (Local, WSL, or SSH).
func (w *Workspace) OpenProjectInExplorer(targetID, dir string) {
	if w.explorer == nil {
		w.explorer = w.newExplorer()
	}
	e := w.explorer
	if e.svc == (ui.Services{}) && w.svc != (ui.Services{}) {
		e.svc = w.svc
	}
	w.rightPage = rightFiles
	w.rightOpen = true
	e.lastReveal = ""
	e.auto = false
	w.followTargetAndDir(e, targetID, dir, true)
	w.changed()
}

// OpenProjectInGit opens the right Git inspector drawer bound to the given
// environment target and directory (Local, WSL, or SSH).
func (w *Workspace) OpenProjectInGit(targetID, dir string) {
	w.rightPage = rightGit
	w.rightOpen = true
	g := w.gitPanelFor()
	if g == nil {
		return
	}
	targetID = strings.TrimSpace(targetID)
	dir = strings.TrimSpace(dir)
	if dir == "" {
		dir = w.knownHomeForTarget(targetID)
	}
	var gt *gitTarget
	switch {
	case strings.HasPrefix(targetID, "ssh:"):
		host := strings.TrimPrefix(targetID, "ssh:")
		gt = &gitTarget{kind: "ssh", host: host, dir: dir, sh: w.sshFSFor(host, nil, nil)}
	case strings.HasPrefix(targetID, "wsl:"):
		distro := strings.TrimPrefix(targetID, "wsl:")
		if dir == "" {
			dir = "/"
		}
		gt = &gitTarget{kind: "wsl", distro: distro, dir: dir}
	default:
		if dir != "" {
			gt = &gitTarget{kind: "local", dir: dir}
		}
	}
	if gt != nil {
		g.bind(gt)
	}
	w.changed()
}

// newTree roots a fresh tree; async directory loads invalidate the UI
// so lazy expansion and reveals actually repaint.
func (e *explorer) newTree(fsys vfs.FS, root string) {
	e.root = fsys.Clean(root)
	e.tree = filetree.NewFS(fsys, e.root)
	svc := e.svc // snapshot on the UI thread: OnLoad fires on a worker
	e.tree.OnLoad = func() { svc.Invalidate() }
	e.tree.Expand(e.root)
}

// askReveal queues a path for the auto-follow reveal — run only when
// it changed so a user's own selection isn't pinned every frame.
func (e *explorer) askReveal(path string) {
	if path != e.lastReveal {
		e.reveal = path
		e.lastReveal = path
	}
}

// stepReveal walks the expansion one level closer to e.reveal per
// frame, then selects it — how a cd or an opened file surfaces in a
// lazily-loaded tree.
func (e *explorer) stepReveal() {
	if e.reveal == "" || e.tree == nil {
		return
	}
	fsys := e.fs()
	target := fsys.Clean(e.reveal)
	var chain []string
	for d := target; ; {
		chain = append(chain, d)
		if d == e.root {
			break
		}
		if up := fsys.Dir(d); up != d {
			d = up
		} else {
			e.reveal = "" // outside the root: nothing to reveal
			return
		}
	}
	for i := len(chain) - 1; i >= 0; i-- {
		ent := e.tree.Entry(chain[i])
		if ent == nil {
			if i+1 < len(chain) {
				e.tree.Expand(chain[i+1]) // its parent discovers it
			}
			return
		}
		if ent.Dir && !ent.Loaded {
			e.tree.Expand(chain[i])
			return
		}
	}
	e.selPath = target
	e.reveal = ""
	e.scrollToSel = true
}

// autoMountEditor follows an editor pane: a local file's tree roots at
// its directory like a shell cwd; a remote file keeps the remote tree
// it was opened from (same fs instance) or mounts its own directory,
// so focusing the editor never snaps the explorer back to local.
func (w *Workspace) autoMountEditor(e *explorer, ep *editorpane.Pane) {
	f := ep.Active()
	if f == nil {
		w.autoLocal(e)
		return
	}
	fsys := f.FS
	if fsys == nil || fsys == vfs.Local {
		w.mountLocalRoot(e, filepath.Dir(f.Path))
		e.askReveal(f.Path)
		return
	}
	if e.fsys == fsys && e.tree != nil {
		e.askReveal(f.Path)
		return // the file's own tree — keep its root
	}
	e.fsys = fsys
	e.sshBackend, e.sshHome, e.sshTargetCWD, e.sshAuthHost, e.sshAuthArgs, e.sshAuthCWD = nil, "", "", "", nil, ""
	e.fsLabel, e.mountErr = "remote", ""
	if sh, ok := fsys.(*vfs.SSHFS); ok {
		e.fsLabel = "ssh:" + sh.Host
		e.sshBackend = sh.Backend
	} else if fsys.Local() {
		e.fsLabel = ""
	}
	e.newTree(fsys, fsys.Dir(f.Path))
	e.askReveal(f.Path)
}

func (w *Workspace) autoLocal(e *explorer) {
	w.autoLocalRoot(e, w.focusedCWD())
}

// resolveSSHPath maps a remote cwd (absolute POSIX or ~ / ~/...) onto fsys.
func resolveSSHPath(fsys vfs.FS, home, cwd string) string {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		return ""
	}
	if cwd == "~" {
		if home != "" {
			return fsys.Clean(home)
		}
		return ""
	}
	if strings.HasPrefix(cwd, "~/") {
		if home != "" {
			return fsys.Clean(fsys.Join(home, strings.TrimPrefix(cwd, "~/")))
		}
		return ""
	}
	if strings.HasPrefix(cwd, "/") {
		return fsys.Clean(cwd)
	}
	return ""
}

// autoMountSSH follows an ssh context — a dedicated pane or a nested
// ssh inside a local one. When the pane (or workspace pool) already owns
// a shared SSH connection, the explorer waits for that connection to
// finish authenticating and mounts directly over it (zero second
// connection, works with password / 2FA / passphrase auth). When no
// shared connection exists yet (inline ssh inside a local shell, or a
// manual pick), it tries one silent key/agent dial and offers an
// interactive password button if authentication is required.
func (w *Workspace) autoMountSSH(e *explorer, host string, args []string, cwd string, sessFS *vfs.SSHFS) {
	w.autoMountSSHAt(e, host, args, cwd, sessFS, false)
}

func (w *Workspace) autoMountSSHAt(e *explorer, host string, args []string, cwd string, sessFS *vfs.SSHFS, jump bool) {
	if host == "" {
		return
	}
	key := "ssh:" + host
	sharedFS := w.sshFSFor(host, args, sessFS)
	var sharedBackend vfs.SSHBackend
	if sharedFS != nil {
		sharedBackend = sharedFS.Backend
	}
	if sharedBackend != nil && e.sshAuthHost == host && e.fsLabel == key {
		// A shared client appeared (e.g. from another tab or auth dialog):
		// clear the auth prompt and mount on it below.
		e.sshAuthHost, e.sshAuthArgs, e.sshAuthCWD = "", nil, ""
	}
	needMount := e.fsLabel != key || (sharedBackend != nil && e.sshBackend != sharedBackend) || (jump && e.fsys == nil && e.mountErr != "")
	if needMount {
		e.sshProbeSeq++
		seq := e.sshProbeSeq
		e.fsys, e.root, e.tree = nil, "", nil
		e.fsLabel, e.mountErr = key, ""
		e.sshBackend = sharedBackend
		e.sshHome, e.sshTargetCWD = "", cwd
		e.sshAuthHost, e.sshAuthArgs, e.sshAuthCWD = "", nil, ""

		initialReveal := e.sshRevealPath
		if sharedFS != nil && sharedBackend != nil {
			go w.probeSharedSSH(e, seq, key, sharedFS, cwd, initialReveal)
		} else if sessFS != nil && sessFS.Backend != nil {
			// The focused SSH pane's own connection already failed or closed
			// and no live pooled connection exists: surface its state instead
			// of silently opening another connection behind its back.
			if err := sessFS.Backend.Err(); err != nil {
				if errors.Is(err, sshconn.ErrCanceled) {
					e.mountErr = i18n.T("gotta.explorer.ssh_canceled")
				} else {
					e.mountErr = err.Error()
				}
			} else {
				e.mountErr = i18n.T("gotta.explorer.ssh_canceled")
			}
		} else {
			go w.probeSilentSSH(e, seq, key, host, append([]string(nil), args...), cwd, initialReveal)
		}
	} else if cwd != "" {
		e.sshTargetCWD = cwd
	}
	fsys, _ := e.fsys.(*vfs.SSHFS)
	if fsys == nil {
		if e.sshAuthHost != "" && (strings.HasPrefix(cwd, "/") || cwd == "~" || strings.HasPrefix(cwd, "~/")) {
			e.sshAuthCWD = cwd
		}
		return
	}
	if target := resolveSSHPath(fsys, e.sshHome, cwd); target != "" {
		if jump {
			if e.tree == nil || e.root != target {
				e.newTree(fsys, target)
			}
			e.selPath = target
			e.reveal = ""
			e.lastReveal = target
			return
		}
		e.sshFollow(fsys, target)
	}
}

func resolveSSHProbeReveal(fsys *vfs.SSHFS, home, revealPath string) (root, reveal string) {
	if strings.TrimSpace(revealPath) == "" {
		return "", ""
	}
	target := resolveSSHPath(fsys, home, revealPath)
	if target == "" {
		target = fsys.Clean(strings.ReplaceAll(revealPath, `\`, "/"))
	}
	if fi, err := fsys.Stat(target); err == nil && fi.Dir {
		return target, target
	}
	return fsys.Dir(target), target
}

func (w *Workspace) probeSharedSSH(e *explorer, seq uint64, key string, fsys *vfs.SSHFS, initialCWD, initialReveal string) {
	b := fsys.Backend
	<-b.Ready()
	if err := b.Err(); err != nil {
		w.post(func() {
			if e.sshProbeSeq != seq || e.fsLabel != key {
				return
			}
			if errors.Is(err, sshconn.ErrCanceled) {
				e.mountErr = i18n.T("gotta.explorer.ssh_canceled")
			} else {
				e.mountErr = err.Error()
			}
			w.changed()
		})
		return
	}
	home, err := fsys.Home()
	revealRoot, revealTarget := "", ""
	if err == nil && initialReveal != "" {
		revealRoot, revealTarget = resolveSSHProbeReveal(fsys, home, initialReveal)
	}
	w.post(func() {
		if e.sshProbeSeq != seq || e.fsLabel != key {
			return
		}
		if err != nil {
			e.mountErr = err.Error()
			w.changed()
			return
		}
		e.fsys = fsys
		e.sshBackend = b
		e.sshHome = home
		e.mountErr = ""
		if e.sshRevealPath != "" && revealTarget != "" {
			e.sshRevealPath = ""
			if e.tree == nil || e.root != revealRoot {
				e.newTree(fsys, revealRoot)
			}
			ensureShowHiddenForTarget(e, fsys, revealTarget)
			e.askReveal(revealTarget)
			e.scrollToSel = true
			w.changed()
			return
		}
		wantCWD := e.sshTargetCWD
		if wantCWD == "" {
			wantCWD = initialCWD
		}
		root := home
		if target := resolveSSHPath(fsys, home, wantCWD); target != "" {
			root = target
		}
		if e.tree == nil || e.root != root {
			e.newTree(fsys, root)
		}
		e.selPath = root
		e.reveal = ""
		e.lastReveal = root
		w.changed()
	})
}

func (w *Workspace) probeSilentSSH(e *explorer, seq uint64, key, host string, args []string, initialCWD, initialReveal string) {
	client := sshconn.NewClient(host, sshPath(), args)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	err := client.Dial(ctx, nil)
	cancel()
	if err != nil {
		_ = client.Close()
		authNeeded := errors.Is(err, sshconn.ErrAuthRequired) || errors.Is(err, sshconn.ErrHostKeyUnknown)
		w.post(func() {
			if e.sshProbeSeq != seq || e.fsLabel != key {
				return
			}
			if authNeeded {
				e.mountErr = i18n.T("gotta.explorer.ssh_auth_needed")
				e.sshAuthHost = host
				e.sshAuthArgs = args
				e.sshAuthCWD = initialCWD
			} else {
				e.mountErr = err.Error()
			}
			w.changed()
		})
		return
	}
	fsys := vfs.NewSSHWithBackend(host, args, client)
	home, herr := fsys.Home()
	if herr != nil {
		_ = client.Close()
		w.post(func() {
			if e.sshProbeSeq != seq || e.fsLabel != key {
				return
			}
			e.mountErr = herr.Error()
			w.changed()
		})
		return
	}
	revealRoot, revealTarget := "", ""
	if initialReveal != "" {
		revealRoot, revealTarget = resolveSSHProbeReveal(fsys, home, initialReveal)
	}
	w.pool().Register(client)
	w.post(func() {
		if e.sshProbeSeq != seq || e.fsLabel != key {
			w.pruneSSHClients()
			return
		}
		e.fsys = fsys
		e.sshBackend = client
		e.sshHome = home
		e.mountErr = ""
		e.sshAuthHost, e.sshAuthArgs, e.sshAuthCWD = "", nil, ""
		if tp := w.focusedTerm(); tp != nil && tp.Sess != nil {
			if ih := tp.Sess.InlineSSH(); ih != nil && ih.Host == host {
				tp.Sess.SSHFS = fsys
			}
		}
		if e.sshRevealPath != "" && revealTarget != "" {
			e.sshRevealPath = ""
			if e.tree == nil || e.root != revealRoot {
				e.newTree(fsys, revealRoot)
			}
			ensureShowHiddenForTarget(e, fsys, revealTarget)
			e.askReveal(revealTarget)
			e.scrollToSel = true
			w.changed()
			return
		}
		wantCWD := e.sshTargetCWD
		if wantCWD == "" {
			wantCWD = initialCWD
		}
		root := home
		if target := resolveSSHPath(fsys, home, wantCWD); target != "" {
			root = target
		}
		if e.tree == nil || e.root != root {
			e.newTree(fsys, root)
		}
		e.selPath = root
		e.reveal = ""
		e.lastReveal = root
		w.changed()
	})
}

// sshFollow tracks the remote cwd: reveal inside the mounted root,
// remount when the shell cds out of it.
func (e *explorer) sshFollow(fsys vfs.FS, cwd string) {
	root := fsys.Clean(cwd)
	inside := e.tree != nil && (root == e.root || strings.HasPrefix(root, e.root+"/"))
	if !inside {
		e.newTree(fsys, root)
	}
	e.askReveal(cwd)
}

// autoMountWSL follows a wsl pane: the tree roots at the session's
// reported cwd (or the distro root when unreported) through
// //wsl.localhost. A cwd under /mnt/<drive> maps back to the Windows
// drive — the UNC provider denies /mnt and the files are local anyway.
func (w *Workspace) autoMountWSL(e *explorer, s *session.Session, d string) {
	w.autoMountWSLCWD(e, d, s.CWD())
}

// autoMountWSLCWD is the same with a cwd supplied by a herdr core: an
// attach pane's own session reports gotta's folder, so the shell's cwd
// has to come from the terminal record.
func (w *Workspace) autoMountWSLCWD(e *explorer, d, cwd string) {
	if drive, rest, ok := mntDrive(cwd); ok {
		w.autoLocalRoot(e, drive+`:\`+rest)
		return
	}
	fsys := vfs.Posix
	base := "//wsl.localhost/" + d
	if _, err := os.Stat(base); err != nil {
		base = "//wsl$/" + d
	}
	root := base
	if strings.HasPrefix(cwd, "/") {
		cwdDir := fsys.Join(base, strings.TrimPrefix(cwd, "/"))
		root = gitRootFS(fsys, cwdDir)
		key := "wsl:" + d
		if e.fsLabel != key || e.root != root || e.tree == nil {
			e.fsys, e.fsLabel, e.mountErr = fsys, key, ""
			e.sshBackend, e.sshHome, e.sshTargetCWD, e.sshAuthHost, e.sshAuthArgs, e.sshAuthCWD = nil, "", "", "", nil, ""
			e.newTree(fsys, root)
		}
		e.askReveal(cwdDir)
		return
	}
	key := "wsl:" + d
	if e.fsLabel != key || e.root != root || e.tree == nil {
		e.fsys, e.fsLabel, e.mountErr = fsys, key, ""
		e.sshBackend, e.sshHome, e.sshTargetCWD, e.sshAuthHost, e.sshAuthArgs, e.sshAuthCWD = nil, "", "", "", nil, ""
		e.newTree(fsys, root)
	}
}

// mntDrive maps a /mnt/<drive>/path cwd to its Windows drive letter and
// backslash path; non-/mnt paths and bare "/mnt" return false.
func mntDrive(cwd string) (string, string, bool) {
	if len(cwd) < 7 || !strings.HasPrefix(cwd, "/mnt/") {
		return "", "", false
	}
	rest := cwd[5:]
	if rest[1] != '/' {
		return "", "", false
	}
	return strings.ToUpper(rest[:1]), strings.ReplaceAll(rest[2:], "/", `\`), true
}

// mountLocalRoot mounts the local tree at dir's git root without queuing a
// reveal, so callers like autoMountEditor can call askReveal once with the
// exact target path instead of oscillating between dir and file every frame.
func (w *Workspace) mountLocalRoot(e *explorer, dir string) {
	e.fsys, e.fsLabel, e.mountErr = nil, "", ""
	e.sshBackend, e.sshHome, e.sshTargetCWD, e.sshAuthHost, e.sshAuthArgs, e.sshAuthCWD = nil, "", "", "", nil, ""
	root := gitRoot(dir)
	if root != e.root || e.tree == nil {
		e.newTree(vfs.Local, root)
	}
}

// autoLocalRoot mounts the local tree at dir's git root and reveals
// dir inside it — the tree follows the shell's cd.
func (w *Workspace) autoLocalRoot(e *explorer, dir string) {
	w.mountLocalRoot(e, dir)
	e.askReveal(dir)
}

// mountExplorerTree roots the explorer on a chosen filesystem: WSL's
// UNC (local fs) or an SSH host's remote dir.
func (w *Workspace) mountExplorerTree(fsys vfs.FS, root, label string) {
	e := w.explorer
	if e == nil {
		e = w.newExplorer()
		w.explorer = e
	}
	e.sshProbeSeq++
	e.auto, e.fsys, e.fsLabel, e.mountErr = false, fsys, label, ""
	e.sshBackend, e.sshHome, e.sshTargetCWD, e.sshAuthHost, e.sshAuthArgs, e.sshAuthCWD = nil, "", "", "", nil, ""
	if sh, ok := fsys.(*vfs.SSHFS); ok {
		e.sshBackend = sh.Backend
	}
	e.newTree(fsys, root)
	w.changed()
}

// mountTypedPath mounts a path the user typed: //wsl… or other UNC
// spellings go through Posix fs (keeps //), anything else is local.
func (w *Workspace) mountTypedPath(p string) {
	if p == "" {
		return
	}
	if strings.HasPrefix(p, "//") || strings.HasPrefix(p, `\`) {
		w.mountExplorerTree(vfs.Posix, p, "")
		return
	}
	w.mountExplorerTree(vfs.Local, filepath.FromSlash(p), "")
}

// mountSSH mounts host's remote home in the explorer, reusing any live
// shared SSH connection for host first, or offering password auth if
// silent key/agent authentication fails.
func (w *Workspace) mountSSH(host string) {
	e := w.explorer
	if e == nil {
		e = w.newExplorer()
		w.explorer = e
	}
	e.auto = false
	e.fsLabel = ""
	e.sshBackend = nil
	w.autoMountSSH(e, host, nil, "", nil)
	w.changed()
}

// cdFocused types cd into the focused terminal pane.
func (w *Workspace) cdFocused(dir string) {
	t := w.ActiveTab()
	if t == nil || t.Focused == nil {
		return
	}
	tp, ok := t.Focused.Leaf.(*termview.Pane)
	if !ok || tp.Sess == nil {
		return
	}
	tp.Sess.Submit("cd " + shellQuote(dir))
}

func shellQuote(p string) string {
	if strings.ContainsAny(p, " 	'") {
		return "'" + strings.ReplaceAll(p, "'", "''") + "'"
	}
	return p
}

// focusedCWD is the cwd of the active tab's focused leaf (fallback ".").
func (w *Workspace) focusedCWD() string {
	if t := w.ActiveTab(); t != nil && t.Focused != nil {
		if t.Focused.Leaf != nil {
			if cwd := t.Focused.Leaf.CWD(); cwd != "" {
				return cwd
			}
		}
		if t.Focused.DaemonCwd != "" {
			return t.Focused.DaemonCwd
		}
	}
	if d, err := os.Getwd(); err == nil {
		return d
	}
	return "."
}

// watchTick polls loaded directories' mtimes about once a second off the UI
// thread; a changed directory reloads, picking up file creates/deletes/renames.
// Remote trees skip it: a stat per dir is an ssh call each.
func (e *explorer) watchTick() {
	if e.tree == nil || !e.fs().Local() || e.watchBusy || time.Since(e.watchAt) < time.Second {
		return
	}
	e.watchAt = time.Now()
	tree := e.tree
	var dirs []string
	for _, ent := range tree.Visible() {
		if ent.Dir && ent.Loaded {
			dirs = append(dirs, ent.Path)
		}
	}
	if len(dirs) == 0 {
		return
	}
	e.watchBusy = true
	w := e.ws
	go func() {
		stats := make(map[string]time.Time, len(dirs))
		for _, p := range dirs {
			if fi, err := os.Stat(p); err == nil {
				stats[p] = fi.ModTime()
			}
		}
		w.post(func() {
			e.watchBusy = false
			if e.tree != tree {
				return
			}
			changed := false
			for p, mt := range stats {
				if last, ok := e.mtimes[p]; ok && !mt.Equal(last) {
					e.tree.ReloadPath(p)
					changed = true
				}
				e.mtimes[p] = mt
			}
			if changed {
				w.changed()
			}
		})
	}()
}

// targetDir returns the directory where header New File / New Folder actions
// should create entries (selected dir, parent of selected file, or tree root).
func (e *explorer) targetDir() string {
	if e.tree == nil {
		return e.root
	}
	if e.selPath != "" {
		if ent := e.tree.Entry(e.selPath); ent != nil {
			if ent.Dir {
				return ent.Path
			}
			return e.fs().Dir(ent.Path)
		}
	}
	return e.root
}

var iconCollapseAll = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="m7 20 5-5 5 5"/><path d="m7 4 5 5 5-5"/></svg>`))

func (e *explorer) ghostToolbarBtn(c *ui.Context, u *ui.Theme, icon *ui.SVG, tip string, disabled bool, fn func()) ui.Element {
	btn := ui.Row(c).Size(22, 22).Radius(5).Justify(ui.Center).AlignItems(ui.Center).Shrink(0)
	col := u.TextMuted
	if disabled {
		btn = btn.Disabled(true)
	} else {
		btn = btn.Cursor(ui.CursorPointer).Tooltip(tip)
		if btn.Hovered() {
			btn = btn.Background(theme.PillHover(u))
			col = u.Text
		}
		if fn != nil {
			btn = btn.OnClick(fn)
		}
	}
	btn.Children(func() {
		ui.Icon(c, icon).Size(12, 12).TextColor(col)
	})
	return btn
}

// view renders the explorer column: header with the root picker, rows
// with icons and indent, italic dimmed ignored files, context menu.
func (w *Workspace) explorerView(c *ui.Context, u *ui.Theme) ui.Element {
	e := w.explorerFor()
	e.svc = c.Services()
	rootName := e.fsLabel
	if rootName == "" {
		rootName = e.fs().Base(e.root)
	}
	box := ui.Box(c).Fill().Clip()
	return box.Background(box.AnimateColor("bg", theme.SidebarBg(u), easeTheme)).Children(func() {
		ui.Column(c).Fill().Children(func() {
			ui.Row(c).Height(28).Padding(0, 8, 1, 10).Gap(6).AlignItems(ui.Center).Children(func() {
				// Workspace/host pill header inspired by the reference UI:
				// signature mint-teal rounded badge + root/host name + chevron.
				badgeCol := theme.PillActive(u)
				badgeIcon := icons.FolderOpen
				badgeFg := u.Accent
				if strings.HasPrefix(e.fsLabel, "ssh:") {
					badgeCol = theme.BadgeTeal(u)
					badgeFg = theme.BadgeTealText(u)
					badgeIcon = icons.Globe
				} else if strings.HasPrefix(e.fsLabel, "wsl:") {
					badgeCol = u.Accent.Alpha(0.22)
					badgeIcon = icons.Terminal
				}
				pick := ui.Row(c).Grow(1).Shrink(1).MinWidth(0).Height(24).
					AlignItems(ui.Center).Gap(7).Padding(0, 6, 0, 2).Radius(6)
				if pick.Hovered() && !e.auto {
					pick = pick.Background(theme.PillHover(u))
				}
				pick = pick.Children(func() {
					ui.Row(c).Size(20, 20).Radius(6).Background(badgeCol).
						Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Children(func() {
						ui.Icon(c, badgeIcon).Size(12, 12).TextColor(badgeFg)
					})
					ui.Text(c, rootName).TextColor(u.Text).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(500).
						SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
					ui.Icon(c, icons.ChevDown).Size(11, 11).TextColor(u.TextMuted).Shrink(0)
				}).PopoverMenuButton(w.explorerRootMenu)
				if e.auto {
					pick = pick.Disabled(true).Tooltip(i18n.T("gotta.explorer.root_auto"))
				} else {
					pick = pick.Cursor(ui.CursorPointer)
				}
				// Auto-follow sync toggle: left-click or right-click toggles persisted
				// project auto-follow (matching the Git panel's pin/follow behavior).
				syncCol := u.TextMuted
				sy := ui.Row(c).Size(24, 24).Justify(ui.Center).AlignItems(ui.Center).Radius(6).Shrink(0)
				if e.auto {
					syncCol = u.Accent
					sy = sy.Background(theme.PillActive(u))
				} else if sy.Hovered() {
					sy = sy.Background(theme.PillHover(u))
				}
				sy.Children(func() {
					ui.Icon(c, icons.Locate).Size(13, 13).TextColor(syncCol)
				}).Cursor(ui.CursorPointer).Tooltip(i18n.T("gotta.explorer.sync_hint")).
					HandleInput(func(ev ui.InputEvent) bool {
						if ev.Kind != ui.InputPointerDown {
							return false
						}
						if ev.Button == 0 || ev.Button == 1 {
							e.auto = !e.auto
							settings.Current().Set(func(v *settings.Values) { v.ExplorerFollowPinned = !e.auto })
							if e.auto {
								w.followFocusedPaneMode(e, true)
							}
							w.changed()
							return true
						}
						return false
					})
			})
			// Project identity strip: ecosystem badge + sub-project/env switcher,
			// quick task runner, and inline project-wide search toggle.
			w.explorerProjectStrip(c, u, e)
			w.explorerProjectTargetsSection(c, u, e)
			if e.ProjectSearchOpen() {
				w.explorerProjectSearchView(c, u, e)
				if xs := e.xfersList(); len(xs) > 0 {
					w.xferRows(c, u, e, xs)
				}
				return
			}
			// Compact ghost toolbar: live filename filter + New File / New Folder / Refresh.
			ui.Row(c).FillWidth().Padding(0, 8, 2, 8).Gap(3).AlignItems(ui.Center).Children(func() {
				ui.Row(c).Grow(1).Shrink(1).MinWidth(0).Height(22).Padding(0, 6).Gap(4).Radius(6).
					AlignItems(ui.Center).Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
					ui.Icon(c, icons.Search).Size(11, 11).TextColor(u.TextMuted).Shrink(0)
					ui.TextInput(c, &e.search).Grow(1).Shrink(1).MinWidth(0).
						Placeholder(i18n.T("gotta.explorer.search")).FontSize(fonts.Scale(fonts.SizeCaption))
					if e.search != "" {
						clr := ui.Row(c).Size(16, 16).Radius(4).Justify(ui.Center).AlignItems(ui.Center).
							Cursor(ui.CursorPointer).Shrink(0).OnClick(func() {
							e.search = ""
							w.changed()
						})
						clrCol := u.TextMuted
						if clr.Hovered() {
							clr = clr.Background(theme.PillHover(u))
							clrCol = u.Text
						}
						clr.Children(func() {
							ui.Icon(c, icons.Close).Size(10, 10).TextColor(clrCol)
						})
					}
				})
				noTree := e.tree == nil
				e.ghostToolbarBtn(c, u, icons.Plus, i18n.T("gotta.explorer.new_file"), noTree, func() {
					e.newUnder(e.targetDir(), false, w)
				})
				e.ghostToolbarBtn(c, u, icons.FolderOpen, i18n.T("gotta.explorer.new_folder"), noTree, func() {
					e.newUnder(e.targetDir(), true, w)
				})
				e.ghostToolbarBtn(c, u, iconCollapseAll, i18n.T("gotta.explorer.collapse_all"), noTree, func() {
					if e.tree != nil {
						e.reveal = ""
						e.tree.CollapseAll()
						w.changed()
					}
				})
				e.ghostToolbarBtn(c, u, icons.Refresh, i18n.T("gotta.explorer.refresh"), noTree, func() {
					if e.tree != nil {
						e.tree.ReloadPath(e.root)
						w.changed()
					}
				})
			})
			if e.errMsg != "" {
				ui.Row(c).FillWidth().Margin(0, 8, 4, 8).Padding(5, 8).Gap(6).Radius(6).
					Background(theme.RiskDestructiveBg(u)).AlignItems(ui.Center).Children(func() {
					ui.Text(c, e.errMsg).FontSize(fonts.Scale(fonts.SizeBadge)).
						TextColor(theme.RiskDestructiveFg(u)).Grow(1).Shrink(1).MinWidth(0).Wrap()
					dismiss := ui.Row(c).Size(18, 18).Radius(4).Justify(ui.Center).AlignItems(ui.Center).
						Cursor(ui.CursorPointer).Shrink(0).OnClick(func() {
						e.errMsg = ""
						w.changed()
					})
					dismiss.Children(func() {
						ui.Icon(c, icons.Close).Size(10, 10).TextColor(theme.RiskDestructiveFg(u))
					})
				})
			}
			scr := ui.Scroll(c).TrackScroll(&e.scroll).Grow(1).ClipY()
			if e.remote() {
				// Files dropped on empty space upload into the root.
				if files := scr.DroppedFiles(); len(files) > 0 {
					e.upload(e.root, files)
				}
			}
			scr.Children(func() {
				ui.Column(c).Children(func() {
					if e.tree == nil && e.fsLabel != "" {
						msg := e.mountErr
						if msg == "" {
							msg = i18n.T("gotta.explorer.remote_loading")
						}
						ui.Column(c).Gap(8).Padding(8, 12).Children(func() {
							ui.Text(c, msg).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeItem))
							if e.sshAuthHost != "" {
								host, args, cwd := e.sshAuthHost, e.sshAuthArgs, e.sshAuthCWD
								if ui.PrimaryButton(c, i18n.T("gotta.explorer.ssh_enter_pw")).Clicked() {
									w.openSSHAuthDialog(host, args, cwd)
								}
							} else if e.mountErr != "" && strings.HasPrefix(e.fsLabel, "ssh:") {
								if ui.Button(c, i18n.T("gotta.explorer.ssh_retry")).Clicked() {
									host := strings.TrimPrefix(e.fsLabel, "ssh:")
									e.fsLabel = ""
									e.sshBackend = nil
									if e.auto {
										w.followFocusedPane(e)
									} else {
										w.mountSSH(host)
									}
									w.changed()
								}
							}
						})
					}
					w.explorerRows(c, u, e)
				})
			})
			// Blank space in the list carries the root's menu — trees
			// that skip the fs watch (remote) still get a manual
			// Refresh there. Rows' own menus win on row hits.
			if e.tree != nil {
				scr.PopoverMenu(func(m *ui.Menu) {
					if root := e.tree.Entry(e.root); root != nil {
						e.selPath = root.Path
						w.explorerMenu(m, root, e)
					}
				})
			}
			if xs := e.xfersList(); len(xs) > 0 {
				w.xferRows(c, u, e, xs)
			}
		})
	})
}

// xferRows paints the transfer list: per-row progress and, once a
// download lands, open / open-location icons. The trash clears rows
// that finished.
func (w *Workspace) xferRows(c *ui.Context, u *ui.Theme, e *explorer, xs []*xfer) {
	anyDone := false
	for _, t := range xs {
		if _, _, _, fin := t.state(); fin {
			anyDone = true
		}
	}
	ui.Column(c).FillWidth().Padding(6, 10).Children(func() {
		if anyDone {
			ui.Row(c).AlignItems(ui.Center).Children(func() {
				ui.Spacer(c)
				ui.Icon(c, icons.Trash).Size(11, 11).TextColor(u.TextMuted).
					Cursor(ui.CursorPointer).Tooltip(i18n.T("gotta.xfer.clear")).
					OnClick(e.clearDone)
			})
		}
		for _, t := range xs {
			w.xferRow(c, u, e, t)
		}
	})
}

// xferRow paints one transfer: label, a proportional progress bar and
// bytes/percent, the error, or its done-state action icons.
func (w *Workspace) xferRow(c *ui.Context, u *ui.Theme, e *explorer, t *xfer) {
	done, total, err, fin := t.state()
	ui.Column(c).FillWidth().Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, t.label).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted).Grow(1).SingleLine()
			switch {
			case err != "":
				ui.Text(c, err).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(theme.StatusError(u)).SingleLine().Ellipsis("…").MinWidth(0)
			case !fin && total > 0:
				ui.Text(c, fmt.Sprintf("%s/%s  %d%%", humanSize(done), humanSize(total), done*100/max(total, 1))).
					FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted).SingleLine()
			}
			if fin {
				ico := func(svg *ui.SVG, tip string, fn func()) {
					ui.Icon(c, svg).Size(13, 13).TextColor(u.TextMuted).
						Cursor(ui.CursorPointer).Tooltip(tip).OnClick(fn)
				}
				if t.dst != "" && err == "" {
					ico(icons.File, i18n.T("gotta.xfer.open"), func() { openPath(t.dst) })
					ico(icons.FolderOpen, i18n.T("gotta.xfer.open_location"), func() { reveal(t.dst) })
				}
				ico(icons.Close, i18n.T("gotta.xfer.dismiss"), func() { e.dropXfer(t) })
			}
		})
		frac := float32(1)
		if total > 0 && !fin {
			frac = float32(done) / float32(total)
			if frac > 1 {
				frac = 1
			}
		}
		if err != "" {
			frac = 1
		}
		ui.Row(c).FillWidth().Height(3).Margin(4, 0, 0, 0).Children(func() {
			barBg := u.Accent
			if err != "" {
				barBg = theme.StatusError(u)
			}
			ui.Box(c).Height(3).Grow(frac).Background(barBg)
			ui.Box(c).Height(3).Grow(1 - frac).Background(u.Border)
		})
	})
}

// explorerRootMenu picks the tree's filesystem: this machine's cwd
// (auto), a WSL distro's UNC root, or an SSH host's remote home.
func (w *Workspace) explorerRootMenu(m *ui.Menu) {
	e := w.explorerFor()
	if item := m.Item(i18n.T("gotta.explorer.goto_path")); item.Chosen() {
		w.promptText(i18n.T("gotta.explorer.goto_path"), `D:\dir, //wsl.localhost/Ubuntu/home, /home`, i18n.T("gotta.explorer.go"), func(p string) {
			w.mountTypedPath(strings.TrimSpace(p))
		})
	}
	m.Separator()
	if item := m.Item(i18n.T("gotta.explorer.this_machine")); item.Chosen() {
		if e != nil {
			e.fsys, e.fsLabel = nil, ""
			e.root, e.tree = "", nil
			w.autoLocal(e)
			w.changed()
		}
	}
	var wsled []string
	for _, sh := range shell.Available() {
		if d, ok := strings.CutPrefix(sh.ID, "wsl:"); ok {
			wsled = append(wsled, d)
		}
	}
	hosts := sshconfig.Hosts(sshconfig.ConfigFile())
	if len(wsled) > 0 || len(hosts) > 0 {
		m.Separator()
	}
	for _, d := range wsled {
		d := d
		if m.Item("WSL  " + d).Chosen() {
			// //wsl.localhost resolves where \\wsl.localhost can't:
			// Go rewrites a leading \\ into a \\?\UNC\ name the wsl
			// pseudo-provider doesn't know (vfs.PosixFS documents it).
			root := "//wsl.localhost/" + d
			if _, err := os.Stat(root); err != nil {
				root = "//wsl$/" + d
			}
			w.mountExplorerTree(vfs.Posix, root, "wsl:"+d)
		}
	}
	for _, h := range hosts {
		h := h
		if m.Item("SSH  " + h.Alias).Chosen() {
			w.mountSSH(h.Alias)
		}
	}
}

const explorerIndentStep float32 = 16

func (w *Workspace) explorerRows(c *ui.Context, u *ui.Theme, e *explorer) {
	if e.tree == nil {
		return
	}
	// The ".." row re-roots the tree one level up — a click means a
	// manual mount, so it also leaves auto-follow mode.
	hasParent := false
	if e.root != "" {
		if parent := e.fs().Dir(e.root); parent != "" && parent != e.root {
			hasParent = true
			row := ui.Row(c).Gap(6).Margin(0, 6).Padding(0, 8).Height(24).Radius(6).AlignItems(ui.Center).Cursor(ui.CursorPointer)
			if row.Hovered() {
				row = row.Background(theme.PillHover(u))
			}
			row.Children(func() {
				ui.Icon(c, icons.FolderOpen).Size(14, 14).TextColor(u.TextMuted)
				ui.Text(c, "..").TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeItem)).SingleLine()
			}).OnClick(func() {
				w.mountExplorerTree(e.fs(), parent, e.fsLabel)
			})
		}
	}
	entries := e.tree.Visible()
	query := strings.ToLower(strings.TrimSpace(e.search))
	shown := 0
	for _, ent := range entries {
		ent := ent
		if ent.Path == e.tree.Root && len(entries) > 1 {
			continue // the root's own row is the header
		}
		if query != "" && !strings.Contains(strings.ToLower(ent.Name), query) {
			continue
		}
		shown++
		if e.scrollToSel && ent.Path == e.selPath {
			rowIdx := shown - 1
			if hasParent {
				rowIdx++
			}
			e.scroll.Y = max(0, float32(rowIdx)*24-72)
			e.scrollToSel = false
		}
		depth := e.tree.DepthOf(ent)
		level := max(depth-1, 0)
		row := ui.Row(c).Key("exp-row:" + ent.Path).Margin(0, 6).Padding(0, 8).Height(24).
			Radius(6).AlignItems(ui.Center).Cursor(ui.CursorPointer)
		sel := ent.Path == e.selPath
		bg := ui.Transparent
		switch {
		case sel:
			bg = theme.PillActive(u)
		case row.Hovered():
			bg = theme.PillHover(u)
		}
		row = row.Background(row.AnimateColor("sel", bg, ui.Animation{Duration: 90 * time.Millisecond}))
		if e.remote() && ent.Dir {
			// Files dragged in from Explorer upload into this directory.
			if files := row.DroppedFiles(); len(files) > 0 {
				e.upload(ent.Path, files)
			}
			if row.FileDragOver() {
				row = row.Background(u.Accent.Alpha(0.22))
			}
		}
		e.rowContent(c, row, u, ent, level)
		row.OnClick(func() {
			e.reveal = ""
			e.selPath = ent.Path
			if ent.Dir {
				if ent.Loaded {
					e.tree.Collapse(ent.Path)
				} else {
					e.tree.Expand(ent.Path)
				}
				w.changed()
				return
			}
			if e.openIn != nil {
				e.openIn(ent.Path, 0, 0)
			}
			w.changed()
		})
		// A right-click selects the row first, then opens its menu —
		// actions read selPath/the clicked row as one.
		row.PopoverMenu(func(m *ui.Menu) {
			e.selPath = ent.Path
			w.explorerMenu(m, ent, e)
		})
	}
	if query != "" && shown == 0 {
		ui.Row(c).FillWidth().Padding(14, 12).Justify(ui.Center).Children(func() {
			ui.Text(c, i18n.T("gotta.explorer.search_empty")).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption))
		})
	}
}

func (e *explorer) rowContent(c *ui.Context, row ui.Element, u *ui.Theme, ent *filetree.Entry, level int) {
	row.Children(func() {
		if level > 0 {
			guideCol := u.TextMuted.Alpha(0.18)
			for i := 0; i < level; i++ {
				ui.Box(c).Width(explorerIndentStep).AlignSelf(ui.Stretch).Shrink(0).PaddingLeft(5.5).Children(func() {
					ui.Box(c).Width(1).FillHeight().Background(guideCol)
				})
			}
		}
		if e.rename == ent {
			// Commit on blur only after the input has received focus at least once,
			// so AutoFocus's initial frame does not immediately dismiss the editor.
			if e.renHandle.Focused(c) {
				e.renFocused = true
			} else if e.renFocused {
				e.renFocused = false
				target := ent
				e.ws.post(func() {
					if e.rename == target {
						e.finishRename()
						e.ws.changed()
					}
				})
			}
			ui.TextInput(c, &e.renBuf).Bind(&e.renHandle).AutoFocus().Grow(1).MinWidth(0).
				OnSubmit(func() { e.finishRename() }).
				OnShortcut(0, ui.KeyEscape, func() { e.cancelRename() })
			return
		}
		svg, colored := icons.ForFile(ent.Path, ent.Dir, ent.Loaded)
		if ent.Dir {
			chev := icons.ChevEnd
			if ent.Loaded {
				chev = icons.ChevDown
			}
			ui.Row(c).Size(12, 12).Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Icon(c, chev).Size(9, 9).TextColor(u.TextMuted.Alpha(0.62))
			})
		} else {
			ui.Box(c).Size(12, 12).Shrink(0)
		}
		ui.Box(c).Width(5).Shrink(0)
		if colored {
			ui.Image(c, svg).Width(15).Height(15).Shrink(0)
		} else {
			tint := u.TextMuted
			if ent.Dir {
				tint = theme.StatusWorking(u).Alpha(0.82)
			}
			ui.Icon(c, svg).Width(15).Height(15).TextColor(tint).Shrink(0)
		}
		ui.Box(c).Width(6).Shrink(0)
		if ent.Dir {
			ui.Text(c, ent.Name).TextColor(u.Text).FontSize(fonts.Scale(fonts.SizeItem)).
				SingleLine().Ellipsis("…").MinWidth(0).Shrink(1).Grow(1)
			return
		}
		t := ui.Text(c, ent.Name).FontSize(fonts.Scale(fonts.SizeItem)).
			SingleLine().Ellipsis("…").MinWidth(0).Shrink(1).Grow(1)
		if ent.Ignored {
			t = t.TextColor(u.TextMuted).Italic()
		} else {
			t = t.TextColor(u.Text)
		}
		if e.tree.ShowSizes {
			ui.Text(c, humanSize(ent.Size)).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeBadge)).MarginLeft(6).Shrink(0)
		}
	})
}

// explorerMenu is Warp's file-tree context menu (file_tree/view.rs):
// files get Open/Open in New Pane/Duplicate; dirs get New File/Folder and
// Open in Terminal; project manifests get quick Build/Test/Run; everything
// gets copy paths, reveal, rename, delete.
func (w *Workspace) explorerMenu(m *ui.Menu, ent *filetree.Entry, e *explorer) {
	if !ent.Dir {
		lower := strings.ToLower(ent.Name)
		if lspFeatureEnabled && (strings.HasSuffix(lower, ".sln") || strings.HasSuffix(lower, ".slnx") || strings.HasSuffix(lower, ".slnf") || strings.HasSuffix(lower, ".csproj")) {
			if m.Item(i18n.T("gotta.project.load_for_lsp")).Chosen() {
				proj := e.projState().current
				if proj == nil && e.root != "" {
					if p, ok := w.projectManager().FindByPath(e.targetID(), e.root); ok {
						proj = p
					}
				}
				if proj != nil {
					rel := strings.ReplaceAll(relPathFS(e.fs(), proj.RootPath, ent.Path), `\`, "/")
					w.LoadProjectTarget(e, proj, rel)
				} else {
					w.LoadLocalCSharpTarget(e.root, ent.Path)
				}
			}
			m.Separator()
		}
		if m.Item(i18n.T("file_tree.open_file")).Chosen() {
			e.openIn(ent.Path, 0, 0)
		}
		if editorpane.IsHTMLPath(ent.Name) {
			if m.Item(i18n.T("gotta.html.builtin_preview")).Chosen() {
				_ = w.OpenPathPreviewFS(e.fs(), ent.Path)
			}
			if !e.remote() {
				if m.Item(i18n.T("gotta.html.open_default_browser")).Chosen() {
					w.openLocalFileExternal(ent.Path)
				}
			} else {
				if m.Item(i18n.T("gotta.html.download_open_browser")).Chosen() {
					w.downloadRemoteFile(e.fs(), ent.Path, nil, false, true)
				}
				if m.Item(i18n.T("gotta.html.save_as_open_browser")).Chosen() {
					w.downloadRemoteFile(e.fs(), ent.Path, nil, true, true)
				}
			}
		} else if editorpane.IsVideoPath(ent.Name) {
			if !e.remote() {
				if m.Item(i18n.T("gotta.video.open_default_player")).Chosen() {
					w.openLocalFileExternal(ent.Path)
				}
			} else {
				if m.Item(i18n.T("gotta.video.download_open_player")).Chosen() {
					w.downloadRemoteFile(e.fs(), ent.Path, nil, false, true)
				}
				if m.Item(i18n.T("gotta.video.save_as_open_player")).Chosen() {
					w.downloadRemoteFile(e.fs(), ent.Path, nil, true, true)
				}
			}
		}
		if m.Item(i18n.T("file_tree.open_in_new_pane")).Chosen() {
			w.OpenPathSplitFS(e.fs(), ent.Path)
		}
		if m.Item(i18n.T("gotta.editor.split_right")).Chosen() {
			_ = w.OpenPathToSideFS(e.fs(), ent.Path, 0, 0)
		}
		if proj, tasks := w.projectTasksForEntry(e, ent); len(tasks) > 0 {
			m.Separator()
			for _, tk := range tasks {
				tk := tk
				if m.Item(i18n.T("gotta.project.run_subtask", tk.Name)).Chosen() {
					w.RunProjectTask(proj, tk)
				}
			}
		}
		if e.remote() {
			if m.Item(i18n.T("file_tree.download")).Chosen() {
				e.download(ent)
			}
		}
	} else {
		if m.Item(i18n.T("file_tree.new_file")).Chosen() {
			e.newUnder(ent.Path, false, w)
		}
		if m.Item(i18n.T("file_tree.new_folder")).Chosen() {
			e.newUnder(ent.Path, true, w)
		}
		if e.remote() {
			if m.Item(i18n.T("file_tree.upload_files")).Chosen() {
				e.pickUpload(ent.Path)
			}
		}
		if e.fs().Local() {
			if m.Item(i18n.T("file_tree.cd_to_directory")).Chosen() && e.cd != nil {
				e.cd(ent.Path)
			}
		}
		if m.Item(i18n.T("file_tree.refresh")).Chosen() && e.tree != nil {
			e.tree.ReloadPath(ent.Path)
		}
	}
	termDir := ent.Path
	if !ent.Dir {
		termDir = e.fs().Dir(ent.Path)
	}
	if m.Item(i18n.T("gotta.explorer.open_in_terminal")).Chosen() {
		w.openExplorerPathInTerminal(e, termDir)
	}
	m.Separator()
	if m.Item(i18n.T("terminal.menu.copy_path")).Chosen() {
		w.writeClip(ent.Path)
		w.say(i18n.T("gotta.explorer.copied_path"))
	}
	if m.Item(i18n.T("file_tree.copy_relative_path")).Chosen() {
		w.writeClip(relPathFS(e.fs(), e.root, ent.Path))
		w.say(i18n.T("gotta.explorer.copied_path"))
	}
	if e.fs().Local() {
		if m.Item(i18n.T("file_tree.reveal_explorer")).Chosen() {
			reveal(ent.Path)
		}
	}
	if ent.Path != e.root {
		m.Separator()
		if m.Item(i18n.T("gotta.explorer.duplicate")).Chosen() {
			e.duplicateEntry(ent, w)
		}
		if m.Item(i18n.T("file_tree.rename")).Chosen() {
			e.rename, e.renBuf, e.renFocused = ent, ent.Name, false
			w.changed()
		}
		if m.Item(i18n.T("file_tree.delete")).Chosen() {
			e.requestDeleteEntry(ent, w)
		}
	}
}

func (e *explorer) cancelRename() {
	e.rename = nil
	e.renBuf = ""
	e.renFocused = false
	e.ws.changed()
}

func (e *explorer) finishRename() {
	if e.rename == nil {
		return
	}
	old, name := e.rename, strings.TrimSpace(e.renBuf)
	e.rename = nil
	e.renFocused = false
	if name != "" && name != old.Name {
		e.renameEntry(old.Path, name)
	}
}

func (e *explorer) renameEntry(oldPath, newName string) {
	fsys := e.fs()
	root := e.root
	w := e.ws
	oldRel := relPathFS(fsys, root, oldPath)
	parentDir := fsys.Dir(oldPath)
	parentRel := relPathFS(fsys, root, parentDir)
	newRel := newName
	if parentRel != "" && parentRel != "." && parentRel != parentDir {
		newRel = strings.TrimRight(strings.ReplaceAll(parentRel, `\`, "/"), "/") + "/" + newName
	}
	go func() {
		_, err := project.Rename(fsys, root, oldRel, newRel)
		w.post(func() {
			if err != nil {
				e.errMsg = err.Error()
			} else {
				e.errMsg = ""
			}
			if e.tree != nil {
				e.tree.ReloadPath(parentDir)
			}
			w.changed()
		})
	}()
}

func (e *explorer) duplicateEntry(ent *filetree.Entry, w *Workspace) {
	if ent == nil {
		return
	}
	fsys := e.fs()
	root := e.root
	rel := relPathFS(fsys, root, ent.Path)
	parentDir := fsys.Dir(ent.Path)
	go func() {
		_, err := project.Duplicate(fsys, root, rel)
		w.post(func() {
			if err != nil {
				e.errMsg = err.Error()
			} else {
				e.errMsg = ""
			}
			if e.tree != nil {
				e.tree.ReloadPath(parentDir)
			}
			w.changed()
		})
	}()
}

func (e *explorer) requestDeleteEntry(ent *filetree.Entry, w *Workspace) {
	if ent == nil {
		return
	}
	w.ask = &confirmAsk{
		open:    true,
		title:   i18n.T("file_tree.delete") + " " + ent.Name,
		message: i18n.T("gotta.explorer.delete_confirm", ent.Name),
		confirm: i18n.T("file_tree.delete"),
		danger:  true,
		onYes: func() {
			fsys := e.fs()
			root := e.root
			rel := relPathFS(fsys, root, ent.Path)
			parentDir := fsys.Dir(ent.Path)
			go func() {
				err := project.Delete(fsys, root, rel)
				w.post(func() {
					if err != nil {
						e.errMsg = err.Error()
					} else {
						e.errMsg = ""
					}
					if e.tree != nil {
						e.tree.ReloadPath(parentDir)
					}
					w.changed()
				})
			}()
		},
	}
	w.changed()
}

func (w *Workspace) openExplorerPathInTerminal(e *explorer, dir string) {
	if e == nil || dir == "" {
		return
	}
	targetID := e.targetID()
	switch {
	case strings.HasPrefix(targetID, "ssh:"):
		host := strings.TrimPrefix(targetID, "ssh:")
		if p, err := w.makeSSHPaneIn(host, nil, dir); err == nil {
			if t := w.ActiveTab(); t != nil {
				w.insertLeafBeside(t, t.Focused, DirV, true, p)
			} else {
				w.pushTab(p, "ssh "+host)
			}
		}
	case strings.HasPrefix(targetID, "wsl:"):
		if p, err := w.newPaneIn(targetID, dir); err == nil {
			if t := w.ActiveTab(); t != nil {
				w.insertLeafBeside(t, t.Focused, DirV, true, p)
			} else {
				w.pushTab(p, "")
			}
		}
	default:
		if p, err := w.newPaneIn(w.Shell, dir); err == nil {
			if t := w.ActiveTab(); t != nil {
				w.insertLeafBeside(t, t.Focused, DirV, true, p)
			} else {
				w.pushTab(p, "")
			}
		}
	}
}

// postReload reloads a tree dir on the UI thread after mutations done
// in a goroutine (remote ops are ssh calls — never on the UI thread).
func (e *explorer) postReload(dir string) {
	e.ws.post(func() {
		if e.tree != nil {
			e.tree.ReloadPath(dir)
			e.ws.changed()
		}
	})
}

func (e *explorer) newUnder(dir string, folder bool, w *Workspace) {
	title := i18n.T("gotta.explorer.new_file")
	placeholder := i18n.T("gotta.explorer.new_file_prompt")
	if folder {
		title = i18n.T("gotta.explorer.new_folder")
		placeholder = i18n.T("gotta.explorer.new_folder_prompt")
	}
	w.promptText(title, placeholder, i18n.T("gotta.explorer.create"), func(raw string) {
		name := strings.TrimSpace(raw)
		if name == "" {
			return
		}
		e.createEntry(dir, name, folder)
	})
}

func (e *explorer) createEntry(dir, name string, folder bool) {
	fsys := e.fs()
	root := e.root
	w := e.ws
	baseRel := relPathFS(fsys, root, dir)
	rel := strings.TrimPrefix(strings.ReplaceAll(name, `\`, "/"), "/")
	if baseRel != "" && baseRel != "." && baseRel != dir {
		rel = strings.TrimRight(strings.ReplaceAll(baseRel, `\`, "/"), "/") + "/" + rel
	}
	go func() {
		var created string
		var err error
		if folder {
			created, err = project.CreateDir(fsys, root, rel)
		} else {
			created, err = project.CreateFile(fsys, root, rel, nil)
		}
		w.post(func() {
			if err != nil {
				e.errMsg = err.Error()
				w.changed()
				return
			}
			e.errMsg = ""
			if e.tree != nil {
				e.tree.ReloadPath(dir)
				e.selPath = created
			}
			if !folder && created != "" && e.openIn != nil {
				e.openIn(created, 1, 1)
			}
			w.changed()
		})
	}()
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func fsExists(fsys vfs.FS, p string) bool {
	_, err := fsys.Stat(p)
	return err == nil
}

func relPathFS(fsys vfs.FS, root, p string) string {
	if r, err := fsys.Rel(root, p); err == nil {
		return r
	}
	return p
}

// windowsExplorerPath converts a local or WSL UNC (//wsl.localhost/...) path
// into the backslash form expected by explorer.exe.
func windowsExplorerPath(p string) string {
	s := strings.TrimSpace(p)
	if strings.HasPrefix(s, "//") {
		return strings.ReplaceAll(s, "/", `\`)
	}
	return filepath.Clean(filepath.FromSlash(s))
}

// reveal opens Explorer.exe with the file selected (Windows).
func reveal(path string) {
	_ = exec.Command("explorer.exe", "/select,"+windowsExplorerPath(path)).Start()
}

// openLocalPathInExplorer opens a local directory directly in Explorer.exe,
// or reveals a local file selected inside its parent directory.
func openLocalPathInExplorer(path string) {
	winPath := windowsExplorerPath(path)
	if fi, err := os.Stat(path); err == nil && fi.IsDir() {
		_ = exec.Command("explorer.exe", winPath).Start()
		return
	}
	_ = exec.Command("explorer.exe", "/select,"+winPath).Start()
}

// openPath opens a downloaded file with its associated app.
func openPath(path string) {
	cmd := exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", path)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = cmd.Start()
}

func humanSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%dM", n>>20)
	case n >= 1<<10:
		return fmt.Sprintf("%dK", n>>10)
	default:
		return fmt.Sprintf("%dB", n)
	}
}

// FocusedCWDHook exposes the focused pane's cwd for main's scene hook.
func (w *Workspace) FocusedCWD() string { return w.focusedCWD() }

// Explorer exposes the explorer for tests and the scene hook.
func (w *Workspace) Explorer() *explorer { return w.explorer }

// SetAuto turns auto-follow on/off for tests and the scene hook; the
// next frame re-follows the focused pane.
func (e *explorer) SetAuto(on bool) { e.auto = on }

// ExplorerMount is mountExplorerTree for tests and the scene hook.
func (w *Workspace) ExplorerMount(fsys vfs.FS, root, label string) {
	w.mountExplorerTree(fsys, root, label)
}

// ExplorerXferDemo seeds the transfer list for the scene hook: a done
// download (with its local path), a done upload, one still running.
func (w *Workspace) ExplorerXferDemo() {
	e := w.Explorer()
	if e == nil {
		return
	}
	dl := e.newXfer(i18n.T("gotta.xfer.downloading", "report.pdf"), 2_400_000)
	dl.dst = filepath.Join(os.TempDir(), "report.pdf")
	dl.add(2_400_000)
	dl.finish(nil)
	up := e.newXfer(i18n.T("gotta.xfer.uploading", "backup.tar"), 9_100_000)
	up.add(9_100_000)
	up.finish(nil)
	run := e.newXfer(i18n.T("gotta.xfer.uploading", "assets.zip"), 5_000_000)
	run.add(1_700_000)
}

// Filesystem is the explorer's mounted FS (vfs.Local when local).
func (e *explorer) Filesystem() vfs.FS { return e.fs() }

// ExpandPath expands a tree directory by absolute or root-relative path.
func (e *explorer) ExpandPath(rel string) {
	if e.tree == nil {
		return
	}
	fsys := e.fs()
	p := rel
	if !fsys.IsAbs(p) {
		p = fsys.Join(e.root, rel)
	}
	p = fsys.Clean(p)
	// expand every ancestor between root and p so nested expands work
	relParts, err := fsys.Rel(e.root, p)
	if err == nil && relParts != "." {
		cur := e.root
		e.tree.Expand(cur)
		for _, seg := range strings.FieldsFunc(relParts, func(r rune) bool {
			return r == '/' || r == '\\'
		}) {
			cur = fsys.Join(cur, seg)
			e.tree.Expand(cur)
		}
	}
}
