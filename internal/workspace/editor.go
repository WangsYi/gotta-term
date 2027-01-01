package workspace

import (
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"gotta/internal/editorpane"
	"gotta/internal/i18n"
	"gotta/internal/settings"
	"gotta/internal/vfs"
)

// SplitContent inserts pane beside the focused leaf, like Split but
// with a given content (the editor pane) instead of a new terminal.
func (t *Tab) SplitContent(w *Workspace, dir int, pane PaneContent, second bool) {
	newLeaf := &PaneNode{Leaf: pane}
	if t.Focused == nil {
		if leaves := t.Leaves(); len(leaves) > 0 {
			t.Focused = leaves[0]
		} else {
			t.Root = newLeaf
			t.Focused = newLeaf
			pane.OnExit(func() { w.post(func() { w.paneExited(t, pane) }) })
			w.changed()
			return
		}
	}
	target := t.Focused
	old := *target
	old.hnd = ui.Handle{}
	old.dragH = ui.Handle{}
	old.confKey = ""
	*target = PaneNode{Dir: dir, Percent: 50}
	if second {
		target.Ch[0] = &old
		target.Ch[1] = newLeaf
	} else {
		target.Ch[0] = newLeaf
		target.Ch[1] = &old
	}
	w.swapNodeMeta(target, &old)
	pane.OnExit(func() { w.post(func() { w.paneExited(t, pane) }) })
	t.Focused = newLeaf
	t.Maxed = false
	w.changed()
}

// editorLeaf returns the active tab's editor pane, if one is open: Warp
// reuses one editor pane hosting file tabs.
func (t *Tab) editorLeaf() (*PaneNode, *editorpane.Pane) {
	for _, n := range t.Leaves() {
		if ep, ok := n.Leaf.(*editorpane.Pane); ok {
			return n, ep
		}
	}
	return nil, nil
}

// OpenPath opens a file in the tab's editor pane (creating one via a
// split), jumping to a 1-based line/col. Ctrl+click links and the file
// explorer's Open come here.
func (w *Workspace) OpenPath(path string, line, col int) error {
	return w.OpenPathFS(nil, path, line, col)
}

// editorTarget returns the workspace's single editor pane (popped out
// in a detached window, docked in the active tab, or moved from another
// tab of this window), creating one (splitting into the active tab, or
// opening an editor tab when the current space has no panes) when none
// exists yet. The returned reveal func focuses and repaints whichever
// window hosts it.
func (w *Workspace) editorTarget() (*editorpane.Pane, func()) {
	t := w.ActiveTab()
	if d := w.detachedEditor(t); d != nil {
		return d.pane, func() {
			d.svc.Invalidate()
			if d.win != nil {
				d.win.Focus()
			}
			w.changed()
		}
	}
	if t != nil {
		if n, ep := t.editorLeaf(); ep != nil {
			return ep, func() {
				t.Focused = n
				w.changed()
			}
		}
	}
	for _, ot := range w.Tabs {
		if ot == t {
			continue
		}
		n, ep := ot.editorLeaf()
		if ep == nil {
			continue
		}
		if n == ot.Root {
			if t == nil {
				ot.Space = w.spaceForTab(w.curSpaceKey(), ot)
				w.useSpace(ot.Space)
				w.Active = indexOfTab(w.Tabs, ot)
				return ep, func() { w.changed() }
			}
			idx := indexOfTab(w.Tabs, ot)
			w.Tabs = append(w.Tabs[:idx], w.Tabs[idx+1:]...)
			w.Active = indexOfTab(w.Tabs, t)
			t.SplitContent(w, DirH, ep, true)
			return ep, func() { w.changed() }
		}
		if w.pullLeaf(ot, n) {
			if t == nil {
				w.pushTab(ep, "")
			} else {
				t.SplitContent(w, DirH, ep, true)
			}
			return ep, func() { w.changed() }
		}
	}
	ep := w.newEditorPane()
	if t == nil {
		w.pushTab(ep, "")
	} else {
		t.SplitContent(w, DirH, ep, true)
	}
	return ep, func() { w.changed() }
}

// OpenPathFS is OpenPath on a filesystem — remote explorer trees pass
// their ssh FS so the editor pane reads the file over ssh.
func (w *Workspace) OpenPathFS(fsys vfs.FS, path string, line, col int) error {
	ep, reveal := w.editorTarget()
	if ep == nil {
		return nil
	}
	err := ep.OpenFileFS(fsys, path, line, col)
	if err != nil {
		ep.SetError(err.Error())
	}
	reveal()
	return err
}

// OpenPathPreviewFS opens path in the editor pane and forces preview mode on.
func (w *Workspace) OpenPathPreviewFS(fsys vfs.FS, path string) error {
	ep, reveal := w.editorTarget()
	if ep == nil {
		return nil
	}
	err := ep.OpenFileFS(fsys, path, 0, 0)
	if err != nil {
		ep.SetError(err.Error())
	} else {
		ep.SetActivePreview(true)
	}
	reveal()
	return err
}

func (w *Workspace) openLocalFileExternal(localPath string) {
	localPath = strings.TrimSpace(localPath)
	if localPath == "" {
		return
	}
	if w != nil && w.onOpenLocalFile != nil {
		w.onOpenLocalFile(localPath)
		return
	}
	openPath(localPath)
}

func (w *Workspace) revealLocalPath(localPath string) {
	localPath = strings.TrimSpace(localPath)
	if localPath == "" {
		return
	}
	if w != nil && w.onRevealLocalPath != nil {
		w.onRevealLocalPath(localPath)
		return
	}
	openLocalPathInExplorer(localPath)
}

func (w *Workspace) downloadRemoteFile(fsys vfs.FS, remotePath string, content []byte, saveAs, openAfter bool) {
	remotePath = strings.TrimSpace(remotePath)
	if remotePath == "" {
		return
	}
	base := filepath.Base(strings.ReplaceAll(remotePath, `\`, "/"))
	if base == "" || base == "." || base == "/" {
		base = "download"
	}
	openedMsg := func(dst string) string {
		if editorpane.IsVideoPath(base) {
			return i18n.T("gotta.video.downloaded_opened", dst)
		}
		return i18n.T("gotta.html.downloaded_opened", dst)
	}
	if !saveAs {
		go func() {
			dir := filepath.Join(os.TempDir(), "gotta-html-preview")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				w.post(func() { w.say(err.Error()) })
				return
			}
			ext := filepath.Ext(base)
			stem := strings.TrimSuffix(base, ext)
			h := fnv.New32a()
			_, _ = h.Write([]byte(remotePath))
			dst := filepath.Join(dir, fmt.Sprintf("%s-%08x%s", stem, h.Sum32(), ext))
			var err error
			if len(content) > 0 {
				err = os.WriteFile(dst, content, 0o644)
			} else if fsys != nil {
				var f *os.File
				f, err = os.Create(dst)
				if err == nil {
					err = fsys.ReadTo(remotePath, f)
					if cerr := f.Close(); err == nil {
						err = cerr
					}
				}
			} else {
				err = fmt.Errorf("no remote filesystem available for %s", remotePath)
			}
			if err != nil {
				w.post(func() { w.say(err.Error()) })
				return
			}
			if openAfter {
				w.openLocalFileExternal(dst)
				w.post(func() { w.say(openedMsg(dst)) })
			} else {
				w.post(func() { w.say(dst) })
			}
		}()
		return
	}
	go func() {
		dst, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Title:       i18n.T("file_tree.download"),
			DefaultPath: base,
		})
		if dst == "" || err != nil {
			return
		}
		var x *xfer
		var total int64 = int64(len(content))
		if total == 0 && fsys != nil {
			if st, serr := fsys.Stat(remotePath); serr == nil {
				total = st.Size
			}
		}
		if w.explorer != nil {
			x = w.explorer.newXfer(i18n.T("gotta.xfer.downloading", base), total)
			x.dst = dst
		}
		if len(content) > 0 {
			err = os.WriteFile(dst, content, 0o644)
			if err == nil && x != nil {
				x.add(int64(len(content)))
			}
		} else if fsys != nil {
			var f *os.File
			f, err = os.Create(dst)
			if err == nil {
				if x != nil {
					err = fsys.ReadTo(remotePath, &progressWriter{w: f, fn: func(n int64) {
						x.add(n)
						w.post(func() { w.changed() })
					}})
				} else {
					err = fsys.ReadTo(remotePath, f)
				}
				if cerr := f.Close(); err == nil {
					err = cerr
				}
			}
		} else {
			err = fmt.Errorf("no remote filesystem available for %s", remotePath)
		}
		if x != nil {
			x.finish(err)
			w.post(func() { w.changed() })
		}
		if err != nil {
			w.post(func() { w.say(err.Error()) })
			return
		}
		if openAfter {
			w.openLocalFileExternal(dst)
			w.post(func() { w.say(openedMsg(dst)) })
		}
	}()
}

func edFontFamily(v settings.Values) string {
	if v.EditorFontName != "" {
		return v.EditorFontName
	}
	return v.FontName
}

func (w *Workspace) newEditorPane() *editorpane.Pane {
	ep := editorpane.New(w.CurrentTheme())
	w.wireEditorPane(ep)
	v := settings.Current().Values()
	ep.ApplyFont(edFontFamily(v), v.EditorFontSize, v.EditorLineHeight)
	ep.ApplyOptions(v.EditorTabSize, v.EditorSoftWrap, v.EditorLineNumbers)
	ep.SetLargeFileLimit(int64(max(v.EditorLargeFileMB, 1)) << 20)
	return ep
}

// wireEditorPane binds an editor pane's hooks to the workspace; the
// detached window rewires the same hooks through its own host.
func (w *Workspace) wireEditorPane(ep *editorpane.Pane) {
	ep.SetInvalidate(func() { w.changed() })
	ep.SetConfirm(func(title, msg, yes string, fn func()) {
		w.askClose(title, " "+msg, yes, 1, fn)
	})
	ep.SetWebViewFactory(w.webViewFactory())
	ep.SetOnOpenURL(func(raw string) {
		w.post(func() { w.openExternalURL(raw) })
	})
	ep.SetOnOpenExternalFile(func(localPath string) {
		w.openLocalFileExternal(localPath)
	})
	ep.SetOnLocateInExplorer(func(fsys vfs.FS, path string) {
		w.RevealFSPathInExplorer(fsys, path)
	})
	ep.SetOnRevealLocalPath(func(localPath string) {
		w.revealLocalPath(localPath)
	})
	ep.SetOnDownloadRemote(func(fsys vfs.FS, remotePath string, content []byte, saveAs, openAfter bool) {
		w.downloadRemoteFile(fsys, remotePath, content, saveAs, openAfter)
	})
	ep.OnTabMenu = func(m *ui.Menu, idx int) {
		if f := ep.FileAt(idx); f != nil {
			isLocal := f.FS == nil || f.FS.Local()
			if editorpane.IsHTMLPath(f.Name()) {
				if isLocal {
					if m.Item(i18n.T("gotta.html.open_default_browser")).Chosen() {
						w.openLocalFileExternal(f.Path)
					}
				} else {
					var bufBytes []byte
					if f.Buf != nil {
						bufBytes = []byte(f.Buf.String())
					}
					if m.Item(i18n.T("gotta.html.download_open_browser")).Chosen() {
						w.downloadRemoteFile(f.FS, f.Path, bufBytes, false, true)
					}
					if m.Item(i18n.T("gotta.html.save_as_open_browser")).Chosen() {
						w.downloadRemoteFile(f.FS, f.Path, bufBytes, true, true)
					}
				}
			} else if editorpane.IsVideoPath(f.Name()) {
				if isLocal {
					if m.Item(i18n.T("gotta.video.open_default_player")).Chosen() {
						w.openLocalFileExternal(f.Path)
					}
				} else {
					if m.Item(i18n.T("gotta.video.download_open_player")).Chosen() {
						w.downloadRemoteFile(f.FS, f.Path, nil, false, true)
					}
					if m.Item(i18n.T("gotta.video.save_as_open_player")).Chosen() {
						w.downloadRemoteFile(f.FS, f.Path, nil, true, true)
					}
				}
			}
			if !isLocal {
				var bufBytes []byte
				if f.Buf != nil {
					bufBytes = []byte(f.Buf.String())
				}
				if m.Item(i18n.T("gotta.html.download_local")).Chosen() {
					w.downloadRemoteFile(f.FS, f.Path, bufBytes, true, false)
				}
			}
			if f.Path != "" {
				if m.Item(i18n.T("gotta.chat.locate_in_files")).Chosen() {
					w.RevealFSPathInExplorer(f.FS, f.Path)
				}
			}
			// Windows Explorer only reaches local and WSL (UNC) files; an
			// SSH file has nothing to reveal.
			if isLocal {
				if m.Item(i18n.T("file_tree.reveal_explorer")).Chosen() {
					reveal(f.Path)
				}
			}
		}
		if m.Item(i18n.T("gotta.editor.move_to_window")).Chosen() {
			w.DetachEditor(ep)
		}
	}
	w.wireEditorLSP(ep, func() vfs.FS {
		if f := ep.Active(); f != nil {
			return f.FS
		}
		return nil
	})
}

// OpenPathSplit always opens the file in a NEW editor leaf.
func (w *Workspace) OpenPathSplit(path string) { w.OpenPathSplitFS(nil, path) }

// OpenPathSplitFS opens path in the window's single editor pane.
func (w *Workspace) OpenPathSplitFS(fsys vfs.FS, path string) {
	_ = w.OpenPathFS(fsys, path, 0, 0)
}

// OpenPathToSideFS opens path:line:col in a true side-by-side split editor pane
// beside the focused pane (reusing an existing second editor pane in the active
// tab when already split, so dual-pane code comparison stays clean).
func (w *Workspace) OpenPathToSideFS(fsys vfs.FS, path string, line, col int) error {
	t := w.ActiveTab()
	if t == nil {
		return w.OpenPathFS(fsys, path, line, col)
	}
	var curEp *editorpane.Pane
	if t.Focused != nil {
		curEp, _ = t.Focused.Leaf.(*editorpane.Pane)
	}
	// Look for another existing editor leaf in the active tab to reuse as the side pane.
	for _, n := range t.Leaves() {
		if ep, ok := n.Leaf.(*editorpane.Pane); ok && ep != curEp {
			err := ep.OpenFileFS(fsys, path, line, col)
			if err != nil {
				ep.SetError(err.Error())
			}
			t.Focused = n
			w.changed()
			return err
		}
	}
	// Otherwise split a fresh editor pane horizontally to the right.
	ep := w.newEditorPane()
	t.SplitContent(w, DirH, ep, true)
	err := ep.OpenFileFS(fsys, path, line, col)
	if err != nil {
		ep.SetError(err.Error())
	}
	w.changed()
	return err
}

// linkLoc is a printed path plus the :line:col suffix ghostty hands to
// OpenLink ("main.go:12:4"); Windows drive letters keep their colon.
var linkLoc = regexp.MustCompile(`^(.+?)(?::(\d+))?(?::(\d+))?$`)

// OpenLink resolves a Ctrl+clicked path against the pane's cwd and
// opens it in the editor. It returns false for non-path links so the
// terminal opens URLs with the system.
func (w *Workspace) OpenLink(link string) bool {
	m := linkLoc.FindStringSubmatch(link)
	if m == nil {
		return false
	}
	p, _ := expandHome(m[1])
	if !filepath.IsAbs(p) {
		p = filepath.Join(w.focusedCWD(), p)
	}
	fi, err := os.Stat(p)
	if err != nil || fi.IsDir() {
		return false
	}
	line, col := atoiOr(m[2], 0), atoiOr(m[3], 0)
	return w.OpenPath(p, line, col) == nil
}

func expandHome(p string) (string, bool) {
	if strings.HasPrefix(p, "~") {
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, strings.TrimPrefix(p, "~")), true
		}
	}
	return p, false
}

func atoiOr(s string, d int) int {
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	return d
}
