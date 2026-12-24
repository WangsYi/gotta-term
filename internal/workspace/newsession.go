package workspace

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcli"
	"gotta/internal/agentproto"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/settings"
	"gotta/internal/theme"
	"gotta/internal/vfs"
)

// NewSessionPane is Kettu's inline New Session Canvas — a distraction-free
// composer sitting directly in the main workspace instead of a modal dialog.
type NewSessionPane struct {
	W                   *Workspace
	TargetID            string // "local", "wsl:<distro>", "ssh:<host>"
	AgentID             string // "" = plain shell, else agentcli preset ID
	agentPickedManually bool
	Cwd                 string
	Label               string
	Prompt              string
	Yolo                bool
	UseCLI              bool
	Model               string
	ThinkingLevel       string
	Worktree            bool
	worktreeErr         string
	Placement           string // "replace", "split-right", "split-below"
	editingModel        bool
	showLabel           bool
	browsingDir         bool
	embedPicker         bool
	columnMode          bool
	dirCommitted        bool
	browseDir           string
	browseEntries       []string
	browseLoading       bool
	browseBusy          bool
	browseErr           string
	dirQuery            string
	dirErr              string
	dirBack             []string
	dirForward          []string
	dirSelected         string
	dirShowHidden       bool
	dirEditPath         bool
	dirPathBuf          string
	dirWantPath         bool
	dirCreating         bool
	dirNewName          string
	dirWantNew          bool
	wantDirFocus        bool
	browseSeq           uint64
	browseScroll        ui.ScrollState
	placesScroll        ui.ScrollState
	browseReadDir       func(targetID, dir string) (resolvedDir string, dirs []string, err error) // optional test hook
	browseMkdir         func(targetID, fullPath string) error                                     // optional test hook
	launching           bool
	wantFocus           bool
	promptComposing     bool
	scroll              ui.ScrollState
}

// NewNewSessionPane builds an inline NewSessionPane pre-bound to targetID & cwd.
func NewNewSessionPane(w *Workspace, targetID, cwd string) *NewSessionPane {
	if targetID == "" {
		targetID, _ = w.focusedEnvAndCwd()
		if targetID == "" {
			targetID = "local"
		}
	}
	if cwd == "" {
		_, cwd = w.suggestedCwdForTarget(targetID)
	}
	sel := settings.Current().Values().DefaultAgent
	if sel == "" {
		sel = "claude"
	}
	return &NewSessionPane{
		W:         w,
		TargetID:  targetID,
		AgentID:   sel,
		Cwd:       cwd,
		Placement: "replace",
		wantFocus: true,
	}
}

func (n *NewSessionPane) Title() string { return i18n.T("gotta.newsession.title") }
func (n *NewSessionPane) CWD() string   { return n.Cwd }
func (n *NewSessionPane) Close()        {}
func (n *NewSessionPane) Exited() bool  { return false }
func (n *NewSessionPane) OnExit(func()) {}

func (ns *NewSessionPane) applyTargetAndDir(targetID, cwd string) {
	if targetID != "" && targetID != ns.TargetID {
		nextCwd := cwd
		if nextCwd == "" {
			_, nextCwd = ns.W.suggestedCwdForTarget(targetID)
		}
		ns.TargetID = targetID
		ns.Cwd = nextCwd
		ns.Model = ""
		ns.editingModel = false
		ns.worktreeErr = ""
		ns.browsingDir = false
		ns.browseDir = ""
		ns.browseEntries = nil
		ns.browseLoading = false
		ns.browseErr = ""
		ns.resetDirPickerState()
		ns.browseSeq++
		if _, ok := ns.W.daemonMgrFor().envProbes[targetID]; !ok {
			ns.W.ProbeEnvironment(targetID)
		} else {
			ns.maybeProbeModels()
		}
		return
	}
	if cwd != "" {
		ns.Cwd = cwd
		ns.worktreeErr = ""
	}
	if ns.Cwd == "" {
		_, ns.Cwd = ns.W.suggestedCwdForTarget(ns.TargetID)
	}
}

func (ns *NewSessionPane) maybeProbeModels() {
	if ns == nil || ns.W == nil {
		return
	}
	sel, agentID := ns.resolveEffectiveTargetAndAgent(ns.W.ListEnvTargets())
	if agentID == "" || !agentcli.SupportsModelProbe(agentID) {
		return
	}
	if !sel.Probed {
		if sel.Kind == agentcli.EnvLocal {
			ns.W.ProbeAgentModels(sel.ID, agentID, "", false)
		}
		return
	}
	for _, ag := range sel.Probe.Agents {
		if ag.Preset.ID == agentID && ag.Installed {
			ns.W.ProbeAgentModels(sel.ID, agentID, ag.Path, false)
			return
		}
	}
}

func (ns *NewSessionPane) closeOrBack() {
	if ns.browsingDir {
		if ns.dirCreating {
			ns.dirCreating = false
			ns.dirNewName = ""
			ns.dirErr = ""
			ns.W.changed()
			return
		}
		if ns.dirEditPath {
			ns.dirEditPath = false
			ns.dirPathBuf = ""
			ns.dirErr = ""
			ns.W.changed()
			return
		}
		if strings.TrimSpace(ns.dirQuery) != "" {
			ns.dirQuery = ""
			ns.dirErr = ""
			ns.W.changed()
			return
		}
		ns.browsingDir = false
		ns.dirCommitted = false
		ns.resetDirPickerState()
		ns.W.changed()
		return
	}
	if ns.editingModel {
		ns.editingModel = false
		ns.W.changed()
		return
	}
	w := ns.W
	if len(w.Tabs) <= 1 {
		return
	}
	for i, tb := range w.Tabs {
		if tb == nil {
			continue
		}
		for _, l := range tb.Leaves() {
			if l.Leaf == ns {
				w.CloseTab(i)
				return
			}
		}
	}
}

func (ns *NewSessionPane) pickLocalFolder() {
	def := resolveLocalAgentCwd(ns.Cwd)
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:      ns.W.Win,
			Title:       i18n.T("gotta.env.browse_dir"),
			DefaultPath: def,
			Directory:   true,
		})
		if err == nil && len(paths) > 0 {
			ns.W.post(func() {
				ns.commitDirSelection(ns.TargetID, paths[0])
			})
		}
	}()
}

type dirCrumb struct {
	label     string
	path      string
	clickable bool
}

func isAbsDirQuery(q, kind string) bool {
	q = strings.TrimSpace(q)
	if q == "" {
		return false
	}
	if q == "~" || strings.HasPrefix(q, "~/") || strings.HasPrefix(q, "/") {
		return true
	}
	return kind == agentcli.EnvLocal && isWindowsDrivePath(q)
}

func parentDirFor(p, kind string) string {
	if kind == agentcli.EnvLocal {
		p = strings.TrimSpace(p)
		if p == "" {
			return ""
		}
		return filepath.Dir(p)
	}
	return posixParentDir(p)
}

func canGoParentDir(p, kind string) bool {
	p = strings.TrimSpace(p)
	if p == "" || p == "~" {
		return false
	}
	if kind == agentcli.EnvLocal {
		cleaned := filepath.Clean(p)
		return filepath.Dir(cleaned) != cleaned
	}
	return posixParentDir(p) != strings.TrimRight(strings.ReplaceAll(p, `\`, `/`), "/") && p != "/"
}

func joinDirFor(base, name, kind string) string {
	if kind == agentcli.EnvLocal {
		return filepath.Join(base, filepath.FromSlash(name))
	}
	return posixJoinDir(base, name)
}

func dirBreadcrumbs(dir, kind string) []dirCrumb {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil
	}
	var all []dirCrumb
	if kind == agentcli.EnvLocal && isWindowsDrivePath(dir) {
		norm := filepath.Clean(dir)
		vol := filepath.VolumeName(norm)
		root := vol + `\`
		all = append(all, dirCrumb{label: root, path: root, clickable: true})
		rest := strings.TrimPrefix(norm, root)
		rest = strings.Trim(strings.ReplaceAll(rest, `\`, "/"), "/")
		if rest != "" {
			cur := root
			for _, seg := range strings.Split(rest, "/") {
				if seg == "" {
					continue
				}
				cur = filepath.Join(cur, seg)
				all = append(all, dirCrumb{label: seg, path: cur, clickable: true})
			}
		}
	} else {
		norm := strings.TrimRight(strings.ReplaceAll(dir, `\`, "/"), "/")
		if norm == "" || norm == "/" {
			return []dirCrumb{{label: "/", path: "/", clickable: true}}
		}
		all = append(all, dirCrumb{label: "/", path: "/", clickable: true})
		rest := strings.TrimLeft(norm, "/")
		cur := ""
		for _, seg := range strings.Split(rest, "/") {
			if seg == "" {
				continue
			}
			cur += "/" + seg
			all = append(all, dirCrumb{label: seg, path: cur, clickable: true})
		}
	}
	if len(all) > 5 {
		collapsed := make([]dirCrumb, 0, 6)
		collapsed = append(collapsed, all[0])
		collapsed = append(collapsed, dirCrumb{label: "…", clickable: false})
		collapsed = append(collapsed, all[len(all)-4:]...)
		return collapsed
	}
	return all
}

func (ns *NewSessionPane) resetDirPickerState() {
	ns.dirQuery = ""
	ns.dirErr = ""
	ns.dirSelected = ""
	ns.dirEditPath = false
	ns.dirPathBuf = ""
	ns.dirWantPath = false
	ns.dirCreating = false
	ns.dirNewName = ""
	ns.dirWantNew = false
	ns.browseBusy = false
	ns.wantDirFocus = false
}

func (ns *NewSessionPane) navigateDir(sel envTarget, dir string, recordHistory bool) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return
	}
	cur := strings.TrimSpace(ns.browseDir)
	if recordHistory && cur != "" && cur != dir {
		ns.dirBack = append(ns.dirBack, cur)
		if len(ns.dirBack) > 32 {
			ns.dirBack = ns.dirBack[len(ns.dirBack)-32:]
		}
		ns.dirForward = nil
	}
	ns.dirSelected = ""
	ns.dirEditPath = false
	ns.dirPathBuf = ""
	ns.dirCreating = false
	ns.dirNewName = ""
	ns.loadDirEntries(sel, dir)
}

func (ns *NewSessionPane) dirGoBack(sel envTarget) {
	if len(ns.dirBack) == 0 || ns.browseLoading || ns.browseBusy {
		return
	}
	prev := ns.dirBack[len(ns.dirBack)-1]
	ns.dirBack = ns.dirBack[:len(ns.dirBack)-1]
	if cur := strings.TrimSpace(ns.browseDir); cur != "" {
		ns.dirForward = append(ns.dirForward, cur)
	}
	ns.navigateDir(sel, prev, false)
}

func (ns *NewSessionPane) dirGoForward(sel envTarget) {
	if len(ns.dirForward) == 0 || ns.browseLoading || ns.browseBusy {
		return
	}
	next := ns.dirForward[len(ns.dirForward)-1]
	ns.dirForward = ns.dirForward[:len(ns.dirForward)-1]
	if cur := strings.TrimSpace(ns.browseDir); cur != "" {
		ns.dirBack = append(ns.dirBack, cur)
	}
	ns.navigateDir(sel, next, false)
}

func (ns *NewSessionPane) dirHomePath(sel envTarget) string {
	if sel.Kind == agentcli.EnvLocal {
		return resolveLocalAgentCwd("~")
	}
	if h := strings.TrimSpace(sel.Probe.HomeDir); h != "" {
		return h
	}
	return "~"
}

func localPlaceDrives(home string, projects []sidebarProject) []string {
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		p = strings.TrimSpace(p)
		if !isWindowsDrivePath(p) {
			return
		}
		vol := strings.ToUpper(filepath.VolumeName(filepath.Clean(p)))
		if vol == "" || seen[vol] {
			return
		}
		seen[vol] = true
		out = append(out, vol+`\`)
	}
	add(home)
	for _, pr := range projects {
		if pr.targetID == "local" {
			add(pr.dir)
		}
	}
	sort.Strings(out)
	return out
}

func isRootDirPath(p string) bool {
	p = strings.TrimSpace(p)
	if p == "" || p == "/" || p == "~" {
		return true
	}
	if len(p) <= 3 && strings.HasSuffix(p, `\`) || (len(p) == 3 && p[1] == ':' && (p[2] == '/' || p[2] == '\\')) {
		return true
	}
	return false
}

func (ns *NewSessionPane) createDirIn(sel envTarget, parentDir, rawName string, enterAfter bool) {
	clean, errMsg := validateNewDirName(rawName)
	if errMsg != "" {
		ns.dirErr = errMsg
		ns.W.changed()
		return
	}
	if ns.browseBusy {
		return
	}
	targetID := sel.ID
	kind := sel.Kind
	mkdirFn := ns.browseMkdir
	seq := ns.browseSeq
	probeHome := strings.TrimSpace(sel.Probe.HomeDir)

	ns.browseBusy = true
	ns.dirErr = ""
	ns.W.changed()

	go func() {
		var (
			full string
			err  error
		)
		switch {
		case mkdirFn != nil:
			resolvedBase := resolveRemoteBrowsePath(nil, parentDir, probeHome)
			full = posixJoinDir(resolvedBase, clean)
			err = mkdirFn(targetID, full)
		case kind == agentcli.EnvLocal:
			full = filepath.Join(parentDir, filepath.FromSlash(clean))
			err = vfs.Local.MkdirAll(full)
		case kind == agentcli.EnvSSH:
			fsys, ferr := ns.remoteSSHFS(targetID)
			if ferr != nil {
				err = ferr
			} else {
				resolvedBase := resolveRemoteBrowsePath(fsys, parentDir, probeHome)
				full = posixJoinDir(resolvedBase, clean)
				err = fsys.MkdirAll(full)
			}
		case kind == agentcli.EnvWSL:
			distro := strings.TrimPrefix(targetID, "wsl:")
			full = posixJoinDir(parentDir, clean)
			full = "/" + strings.TrimLeft(strings.ReplaceAll(full, `\`, "/"), "/")
			err = vfs.Posix.MkdirAll("//wsl.localhost/" + distro + full)
		default:
			err = fmt.Errorf("unsupported environment: %s", targetID)
		}
		ns.W.post(func() {
			if ns.browseSeq != seq || ns.TargetID != targetID {
				ns.browseBusy = false
				return
			}
			ns.browseBusy = false
			if err != nil {
				ns.dirErr = err.Error()
				ns.W.changed()
				return
			}
			if enterAfter {
				ns.loadDirEntries(sel, full)
			} else {
				ns.loadDirEntries(sel, parentDir)
			}
		})
	}()
}

func (ns *NewSessionPane) renameDirEntry(sel envTarget, parentDir, oldName, rawNewName string) {
	clean, errMsg := validateNewDirName(rawNewName)
	if errMsg != "" {
		ns.dirErr = errMsg
		ns.W.changed()
		return
	}
	if clean == oldName || ns.browseBusy {
		return
	}
	targetID := sel.ID
	kind := sel.Kind
	seq := ns.browseSeq
	oldFull := joinDirFor(parentDir, oldName, kind)
	newFull := joinDirFor(parentDir, clean, kind)

	ns.browseBusy = true
	ns.dirErr = ""
	ns.W.changed()

	go func() {
		var err error
		switch kind {
		case agentcli.EnvLocal:
			err = vfs.Local.Rename(oldFull, newFull)
		case agentcli.EnvSSH:
			fsys, ferr := ns.remoteSSHFS(targetID)
			if ferr != nil {
				err = ferr
			} else {
				err = fsys.Rename(oldFull, newFull)
			}
		case agentcli.EnvWSL:
			distro := strings.TrimPrefix(targetID, "wsl:")
			err = vfs.Posix.Rename("//wsl.localhost/"+distro+oldFull, "//wsl.localhost/"+distro+newFull)
		default:
			err = fmt.Errorf("unsupported environment: %s", targetID)
		}
		ns.W.post(func() {
			if ns.browseSeq != seq || ns.TargetID != targetID {
				ns.browseBusy = false
				return
			}
			ns.browseBusy = false
			if err != nil {
				ns.dirErr = err.Error()
				ns.W.changed()
				return
			}
			if strings.EqualFold(ns.Cwd, oldFull) {
				ns.Cwd = newFull
			}
			ns.loadDirEntries(sel, parentDir)
		})
	}()
}

func (ns *NewSessionPane) deleteDirEntry(sel envTarget, parentDir, full string) {
	if isRootDirPath(full) || ns.browseBusy {
		return
	}
	targetID := sel.ID
	kind := sel.Kind
	seq := ns.browseSeq

	ns.browseBusy = true
	ns.dirErr = ""
	ns.W.changed()

	go func() {
		var err error
		switch kind {
		case agentcli.EnvLocal:
			err = vfs.Local.Remove(full)
		case agentcli.EnvSSH:
			fsys, ferr := ns.remoteSSHFS(targetID)
			if ferr != nil {
				err = ferr
			} else {
				err = fsys.Remove(full)
			}
		case agentcli.EnvWSL:
			distro := strings.TrimPrefix(targetID, "wsl:")
			err = vfs.Posix.Remove("//wsl.localhost/" + distro + full)
		default:
			err = fmt.Errorf("unsupported environment: %s", targetID)
		}
		ns.W.post(func() {
			if ns.browseSeq != seq || ns.TargetID != targetID {
				ns.browseBusy = false
				return
			}
			ns.browseBusy = false
			if err != nil {
				ns.dirErr = err.Error()
				ns.W.changed()
				return
			}
			ns.loadDirEntries(sel, parentDir)
		})
	}()
}

func (ns *NewSessionPane) commitDirSelection(targetID, dir string) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return
	}
	ns.Cwd = dir
	ns.dirCommitted = true
	ns.browsingDir = false
	ns.resetDirPickerState()
	ns.worktreeErr = ""
	if targetID != "" {
		ns.W.AddProject(targetID, dir)
	}
	ns.W.changed()
}

func (ns *NewSessionPane) toggleDirPicker(sel envTarget) {
	if ns.browsingDir {
		ns.browsingDir = false
		ns.dirCommitted = false
		ns.resetDirPickerState()
		ns.W.changed()
		return
	}
	ns.openDirPicker(sel)
}

func (ns *NewSessionPane) openDirPicker(sel envTarget) {
	ns.browsingDir = true
	ns.dirCommitted = false
	ns.dirBack = nil
	ns.dirForward = nil
	ns.resetDirPickerState()
	ns.wantFocus = false
	start := strings.TrimSpace(ns.Cwd)
	if sel.Kind == agentcli.EnvLocal {
		if start == "" || !isWindowsDrivePath(start) {
			start = resolveLocalAgentCwd(start)
		}
	} else if start == "" || isWindowsDrivePath(start) {
		start = strings.TrimSpace(sel.Probe.HomeDir)
		if start == "" {
			start = "~"
		}
	}
	ns.loadDirEntries(sel, start)
}

// OpenDirPickerForScene opens the unified inline folder picker with
// deterministic fixture entries for -tags scenes visual verification.
func (ns *NewSessionPane) OpenDirPickerForScene(dir string, entries []string, query string) {
	ns.browsingDir = true
	ns.browseDir = dir
	ns.browseEntries = entries
	ns.browseLoading = false
	ns.browseBusy = false
	ns.browseErr = ""
	ns.dirErr = ""
	ns.dirQuery = query
	ns.wantFocus = false
	ns.wantDirFocus = true
	ns.W.changed()
}

func (ns *NewSessionPane) filterBrowseEntries(q string) []string {
	rawQ := strings.TrimSpace(q)
	low := strings.ToLower(rawQ)
	showDots := ns.dirShowHidden || strings.HasPrefix(rawQ, ".")
	var out []string
	for _, name := range ns.browseEntries {
		if !showDots && strings.HasPrefix(name, ".") {
			continue
		}
		if low != "" && !strings.Contains(strings.ToLower(name), low) {
			continue
		}
		out = append(out, name)
	}
	return out
}

func (ns *NewSessionPane) activeTargetDir(sel envTarget) string {
	curBrowse := strings.TrimSpace(ns.browseDir)
	if curBrowse == "" {
		curBrowse = strings.TrimSpace(ns.Cwd)
	}
	if ns.dirSelected != "" {
		for _, n := range ns.filterBrowseEntries(ns.dirQuery) {
			if n == ns.dirSelected {
				return joinDirFor(curBrowse, ns.dirSelected, sel.Kind)
			}
		}
	}
	return curBrowse
}

func (ns *NewSessionPane) renderDirColumn(c *ui.Context, u *ui.Theme, sel envTarget) {
	w := ns.W
	curBrowse := strings.TrimSpace(ns.browseDir)
	if curBrowse == "" {
		curBrowse = strings.TrimSpace(ns.Cwd)
	}
	canBack := len(ns.dirBack) > 0 && !ns.browseLoading && !ns.browseBusy
	canFwd := len(ns.dirForward) > 0 && !ns.browseLoading && !ns.browseBusy
	canUp := canGoParentDir(curBrowse, sel.Kind) && !ns.browseLoading && !ns.browseBusy
	crumbs := dirBreadcrumbs(curBrowse, sel.Kind)
	homePath := ns.dirHomePath(sel)

	_, allProjects := w.sidebarProjects("")
	quickDirs, _ := w.suggestedCwdForTarget(sel.ID)
	type placeItem struct {
		label string
		hint  string
		dir   string
		icon  *ui.SVG
	}
	var places []placeItem
	seenPlace := map[string]bool{}
	normKey := func(d string) string {
		if sel.Kind == agentcli.EnvLocal {
			return strings.ToLower(filepath.Clean(d))
		}
		return strings.TrimRight(d, "/")
	}
	addPlace := func(label, hint, dir string, ic *ui.SVG) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			return
		}
		k := normKey(dir)
		if seenPlace[k] {
			return
		}
		seenPlace[k] = true
		if label == "" {
			label = shortHeaderPath(dir)
		}
		places = append(places, placeItem{label: label, hint: hint, dir: dir, icon: ic})
	}
	if sel.Kind == agentcli.EnvLocal {
		addPlace(i18n.T("gotta.project.scratch"), "~/gotta-scratch", scratchProjectDir(), icons.ProjectFolder)
	}
	addPlace(i18n.T("gotta.newsession.browse_home"), "", homePath, icons.FolderOpen)
	for _, p := range allProjects {
		if p.targetID == sel.ID && len(places) < 10 {
			addPlace(p.name, "", p.dir, icons.ProjectFolder)
		}
	}
	for _, qd := range quickDirs {
		if len(places) < 10 {
			addPlace("", "", qd, icons.ProjectFolder)
		}
	}
	if sel.Kind == agentcli.EnvLocal {
		for _, drv := range localPlaceDrives(homePath, allProjects) {
			addPlace(drv, "", drv, icons.Monitor)
		}
	}

	filtered := ns.filterBrowseEntries(ns.dirQuery)

	iconBtn := func(ic *ui.SVG, tip string, enabled, active bool, onClick func()) {
		btn := ui.Row(c).Size(24, 24).Radius(5).
			Justify(ui.Center).AlignItems(ui.Center).Shrink(0).
			Tooltip(tip).Label(tip)
		fg := u.TextMuted.Alpha(0.32)
		if active {
			btn = btn.Background(theme.PillActive(u))
			fg = u.Accent
		}
		if enabled {
			btn = btn.Cursor(ui.CursorPointer)
			if !active {
				fg = u.TextMuted
				if btn.Hovered() {
					btn = btn.Background(theme.PillHover(u))
					fg = u.Text
				}
			}
		}
		btn.OnClick(func() {
			if enabled && onClick != nil {
				onClick()
			}
		}).Children(func() {
			ui.Icon(c, ic).Size(11, 11).TextColor(fg)
		})
	}

	ui.Column(c).Fill().Padding(8, 8).Gap(6).Children(func() {
		// Row 1: [←] [→] [↑] [Breadcrumb / Editable Path] [↻]
		ui.Row(c).FillWidth().Gap(3).AlignItems(ui.Center).Children(func() {
			iconBtn(icons.ChevStart, i18n.T("gotta.newsession.browse_back"), canBack, false, func() {
				ns.dirGoBack(sel)
			})
			iconBtn(icons.ChevEnd, i18n.T("gotta.newsession.browse_forward"), canFwd, false, func() {
				ns.dirGoForward(sel)
			})
			iconBtn(icons.ArrowUp, i18n.T("gotta.newsession.browse_up"), canUp, false, func() {
				ns.navigateDir(sel, parentDirFor(curBrowse, sel.Kind), true)
			})
			if ns.dirEditPath {
				ui.Row(c).Grow(1).MinWidth(0).Height(26).Padding(0, 7).Gap(4).Radius(5).
					Background(theme.InputBg(u)).Border(1, u.Accent.Alpha(0.8)).AlignItems(ui.Center).Children(func() {
					inp := ui.TextInput(c, &ns.dirPathBuf).Grow(1).Height(20).
						Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
						OnSubmit(func() {
							p := strings.TrimSpace(ns.dirPathBuf)
							if p != "" {
								ns.Cwd = p
								ns.navigateDir(sel, p, true)
							} else {
								ns.dirEditPath = false
								w.changed()
							}
						}).
						OnTextKey(func(k ui.TextKey) bool {
							if k.Key == ui.KeyEscape && k.Mods == 0 {
								ns.dirEditPath = false
								ns.dirPathBuf = ""
								w.changed()
								return true
							}
							return false
						}).
						Background(ui.Transparent).Border(0, ui.Transparent)
					if ns.dirWantPath {
						inp.Focus()
						ns.dirWantPath = false
					}
					clr := ui.Row(c).Size(16, 16).Radius(4).Justify(ui.Center).AlignItems(ui.Center).
						Cursor(ui.CursorPointer).Shrink(0)
					if clr.Hovered() {
						clr = clr.Background(theme.PillHover(u))
					}
					clr.OnClick(func() {
						ns.dirEditPath = false
						ns.dirPathBuf = ""
						w.changed()
					}).Children(func() {
						ui.Icon(c, icons.Close).Size(9, 9).TextColor(u.TextMuted)
					})
				})
			} else {
				addrBar := ui.Row(c).Grow(1).MinWidth(0).Height(26).Padding(0, 5).Gap(1).Radius(5).
					Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
					AlignItems(ui.Center).Cursor(ui.CursorText).Clip().
					Tooltip(i18n.T("gotta.newsession.browse_edit_path"))
				addrBar.Children(func() {
					if len(crumbs) == 0 {
						ui.Text(c, curBrowse).FontSize(fonts.Scale(fonts.SizeBadge)).
							FontWeight(500).TextColor(u.Text).SingleLine().Ellipsis("…").Grow(1)
					} else {
						for i, cr := range crumbs {
							cr := cr
							isLast := i == len(crumbs)-1
							if i > 0 && crumbs[i-1].label != "/" && !strings.HasSuffix(crumbs[i-1].label, `\`) {
								ui.Text(c, "›").FontSize(fonts.Scale(fonts.SizeBadge - 1)).
									TextColor(u.TextMuted.Alpha(0.45)).SingleLine().Shrink(0)
							}
							if !cr.clickable || isLast {
								fg := u.TextMuted
								wt := 400
								if isLast {
									fg = u.Text
									wt = 600
								}
								ui.Text(c, cr.label).Padding(1, 2).FontSize(fonts.Scale(fonts.SizeBadge)).
									FontWeight(wt).TextColor(fg).SingleLine().Shrink(0)
							} else {
								cb := ui.Row(c).Padding(1, 3).Radius(3).AlignItems(ui.Center).
									Cursor(ui.CursorPointer).Shrink(0)
								fg := u.TextMuted
								if cb.Hovered() {
									cb = cb.Background(theme.PillHover(u))
									fg = u.Text
								}
								cb.OnClick(func() {
									if !ns.browseLoading && !ns.browseBusy {
										ns.Cwd = cr.path
										ns.navigateDir(sel, cr.path, true)
									}
								}).Children(func() {
									ui.Text(c, cr.label).FontSize(fonts.Scale(fonts.SizeBadge)).
										FontWeight(500).TextColor(fg).SingleLine()
								})
							}
						}
						ui.Box(c).Grow(1).FillHeight().MinWidth(14).Cursor(ui.CursorText).OnClick(func() {
							ns.dirEditPath = true
							ns.dirPathBuf = curBrowse
							ns.dirWantPath = true
							w.changed()
						})
					}
				})
			}
			iconBtn(icons.Refresh, i18n.T("gotta.env.refresh"), !ns.browseLoading && !ns.browseBusy, false, func() {
				ns.loadDirEntries(sel, curBrowse)
			})
		})

		// Row 2: [Filter…] [+] [.*] [OS dialog (local)]
		ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Grow(1).MinWidth(0).Height(26).Padding(0, 7).Gap(5).Radius(5).
				Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
				AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icons.Search).Size(11, 11).TextColor(u.TextMuted).Shrink(0)
				ui.TextInput(c, &ns.dirQuery).Grow(1).Height(20).
					FontSize(fonts.Scale(fonts.SizeBadge)).
					Placeholder(i18n.T("gotta.newsession.browse_filter")).
					Background(ui.Transparent).Border(0, ui.Transparent).
					OnChange(func() { ns.dirSelected = "" }).
					OnTextKey(func(k ui.TextKey) bool {
						if k.Key == ui.KeyEscape && k.Mods == 0 && strings.TrimSpace(ns.dirQuery) != "" {
							ns.dirQuery = ""
							ns.dirSelected = ""
							w.changed()
							return true
						}
						return false
					})
				if ns.dirQuery != "" {
					clr := ui.Row(c).Size(16, 16).Radius(4).Justify(ui.Center).AlignItems(ui.Center).
						Cursor(ui.CursorPointer).Shrink(0)
					if clr.Hovered() {
						clr = clr.Background(theme.PillHover(u))
					}
					clr.OnClick(func() {
						ns.dirQuery = ""
						ns.dirSelected = ""
						w.changed()
					}).Children(func() {
						ui.Icon(c, icons.Close).Size(9, 9).TextColor(u.TextMuted)
					})
				} else {
					ui.Box(c).Size(0, 0)
				}
			})

			iconBtn(icons.Plus, i18n.T("gotta.newsession.browse_mkdir_btn"), !ns.browseBusy && !ns.browseLoading, ns.dirCreating, func() {
				ns.dirCreating = !ns.dirCreating
				ns.dirNewName = ""
				ns.dirErr = ""
				if ns.dirCreating {
					ns.dirWantNew = true
				}
				w.changed()
			})

			hidTip := i18n.T("gotta.newsession.browse_hidden")
			hidBtn := ui.Row(c).Size(24, 24).Radius(5).
				Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
				Tooltip(hidTip).Label(hidTip)
			hidFg := u.TextMuted
			if ns.dirShowHidden {
				hidBtn = hidBtn.Background(theme.PillActive(u))
				hidFg = u.Accent
			} else if hidBtn.Hovered() {
				hidBtn = hidBtn.Background(theme.PillHover(u))
				hidFg = u.Text
			}
			hidBtn.OnClick(func() {
				ns.dirShowHidden = !ns.dirShowHidden
				w.changed()
			}).Children(func() {
				ui.Text(c, ".*").Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
					FontWeight(600).TextColor(hidFg).SingleLine()
			})

			if sel.Kind == agentcli.EnvLocal {
				iconBtn(icons.FolderOpen, i18n.T("gotta.newsession.browse_os_dialog"), true, false, func() {
					ns.pickLocalFolder()
				})
			} else {
				ui.Box(c).Size(0, 0)
			}
		})

		if ns.dirErr != "" {
			ui.Text(c, ns.dirErr).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
				TextColor(theme.StatusError(u)).Wrap().Padding(0, 2)
		}

		// Unified scrollable column: pinned Places/Projects + live subfolders right underneath.
		openCurMenu := func(m *ui.Menu) {
			if m.Item(i18n.T("gotta.newsession.browse_mkdir_btn") + "…").Chosen() && !ns.browseBusy {
				ns.dirCreating = true
				ns.dirNewName = ""
				ns.dirErr = ""
				ns.dirWantNew = true
				w.changed()
			}
			if m.Item(i18n.T("gotta.env.refresh")).Chosen() && !ns.browseLoading && !ns.browseBusy {
				ns.loadDirEntries(sel, curBrowse)
			}
			m.Separator()
			if m.Item(i18n.T("gotta.newsession.browse_copy_cur")).Chosen() && curBrowse != "" {
				w.svc.WriteClipboard(curBrowse)
			}
			if sel.Kind == agentcli.EnvLocal && curBrowse != "" {
				if m.Item(i18n.T("gotta.newsession.browse_reveal")).Chosen() {
					reveal(curBrowse)
				}
			}
		}

		ui.Scroll(c).TrackScroll(&ns.browseScroll).FillWidth().Grow(1).Shrink(1).MinHeight(120).
			ContextMenu(openCurMenu).Children(func() {
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				// Pinned Places / Saved Projects for quick 1-click jump (no separate view!)
				if len(places) > 0 && strings.TrimSpace(ns.dirQuery) == "" {
					ui.Text(c, i18n.T("gotta.newsession.browse_places")).Padding(2, 6, 2, 6).
						FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).
						TextColor(u.TextMuted.Alpha(0.75)).SingleLine()
					curKey := normKey(curBrowse)
					for _, pl := range places {
						pl := pl
						active := normKey(pl.dir) == curKey && ns.dirSelected == ""
						pr := ui.Row(c).FillWidth().Height(26).Padding(0, 7).Gap(6).
							Radius(5).AlignItems(ui.Center).Cursor(ui.CursorPointer).Tooltip(pl.dir)
						prBg := ui.Transparent
						fg := u.TextMuted
						icFg := u.TextMuted.Alpha(0.85)
						if active {
							prBg = theme.PillActive(u)
							fg = u.Text
							icFg = u.Accent
						} else if pr.Hovered() {
							prBg = theme.PillHover(u)
							fg = u.Text
						}
						pr = animHoverBg(pr, "bg", prBg)
						pr.OnClick(func() {
							if !ns.browseBusy {
								ns.Cwd = pl.dir
								ns.navigateDir(sel, pl.dir, true)
							}
						}).Children(func() {
							ui.Icon(c, pl.icon).Size(12, 12).TextColor(icFg).Shrink(0)
							ui.Text(c, pl.label).FontSize(fonts.Scale(fonts.SizeBadge)).
								FontWeight(500).TextColor(fg).SingleLine().Ellipsis("…").Shrink(0)
							if pl.hint != "" {
								ui.Text(c, pl.hint).Font(fonts.Family).
									FontSize(fonts.Scale(fonts.SizeBadge - 1)).
									TextColor(u.TextMuted.Alpha(0.65)).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
							} else {
								ui.Spacer(c)
							}
						})
					}
					ui.Box(c).FillWidth().Height(1).Margin(4, 4).Background(theme.ChromeDivider(u))
				}

				if ns.dirCreating {
					ui.Row(c).FillWidth().Height(28).Padding(0, 6).Gap(5).Radius(5).
						Background(theme.PillActive(u)).Border(1, theme.PillActiveBorder(u)).
						AlignItems(ui.Center).Children(func() {
						ui.Icon(c, icons.ProjectFolder).Size(12, 12).TextColor(u.Accent).Shrink(0)
						ninp := ui.TextInput(c, &ns.dirNewName).Grow(1).Height(20).
							FontSize(fonts.Scale(fonts.SizeBadge)).
							Placeholder(i18n.T("gotta.newsession.browse_mkdir_placeholder")).
							Background(ui.Transparent).Border(0, ui.Transparent).
							OnChange(func() {
								if ns.dirErr != "" {
									ns.dirErr = ""
								}
							}).
							OnSubmit(func() {
								name := strings.TrimSpace(ns.dirNewName)
								ns.dirCreating = false
								ns.dirNewName = ""
								ns.createDirIn(sel, curBrowse, name, true)
							}).
							OnTextKey(func(k ui.TextKey) bool {
								if k.Key == ui.KeyEscape && k.Mods == 0 {
									ns.dirCreating = false
									ns.dirNewName = ""
									ns.dirErr = ""
									w.changed()
									return true
								}
								return false
							})
						if ns.dirWantNew {
							ninp.Focus()
							ns.dirWantNew = false
						}
						okBtn := ui.Row(c).Size(18, 18).Radius(4).Justify(ui.Center).AlignItems(ui.Center).
							Cursor(ui.CursorPointer).Shrink(0)
						if okBtn.Hovered() {
							okBtn = okBtn.Background(u.Accent.Alpha(0.2))
						}
						okBtn.OnClick(func() {
							name := strings.TrimSpace(ns.dirNewName)
							ns.dirCreating = false
							ns.dirNewName = ""
							ns.createDirIn(sel, curBrowse, name, true)
						}).Children(func() {
							ui.Icon(c, icons.Check).Size(10, 10).TextColor(u.Accent)
						})
						noBtn := ui.Row(c).Size(18, 18).Radius(4).Justify(ui.Center).AlignItems(ui.Center).
							Cursor(ui.CursorPointer).Shrink(0)
						if noBtn.Hovered() {
							noBtn = noBtn.Background(theme.PillHover(u))
						}
						noBtn.OnClick(func() {
							ns.dirCreating = false
							ns.dirNewName = ""
							ns.dirErr = ""
							w.changed()
						}).Children(func() {
							ui.Icon(c, icons.Close).Size(10, 10).TextColor(u.TextMuted)
						})
					})
				}

				if ns.browseLoading {
					ui.Row(c).FillWidth().Height(52).Gap(7).
						Justify(ui.Center).AlignItems(ui.Center).Children(func() {
						ui.Spinner(c).Size(13, 13).TextColor(u.Accent)
						ui.Text(c, i18n.T("gotta.newsession.browse_loading")).
							FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine()
					})
					return
				}
				if ns.browseErr != "" {
					ui.Row(c).FillWidth().Padding(8, 6).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, ns.browseErr).FontSize(fonts.Scale(fonts.SizeBadge)).
							TextColor(theme.StatusError(u)).Grow(1).MinWidth(0).Wrap()
						iconBtn(icons.Refresh, i18n.T("gotta.newsession.browse_retry"), true, false, func() {
							ns.loadDirEntries(sel, curBrowse)
						})
					})
					return
				}
				if len(filtered) == 0 {
					emptyMsg := i18n.T("gotta.newsession.browse_empty_hint")
					if strings.TrimSpace(ns.dirQuery) != "" {
						emptyMsg = i18n.T("gotta.newsession.browse_no_match")
					}
					ui.Row(c).FillWidth().Height(48).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
						ui.Text(c, emptyMsg).
							FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine()
					})
					return
				}
				for _, name := range filtered {
					name := name
					full := joinDirFor(curBrowse, name, sel.Kind)
					selected := ns.dirSelected == name
					row := ui.Row(c).FillWidth().Height(26).Padding(0, 4, 0, 7).Gap(5).
						Radius(5).AlignItems(ui.Center).Cursor(ui.CursorPointer)
					hov := row.Hovered()
					dbl := row.DoubleClicked()
					rowBg := ui.Transparent
					if selected {
						rowBg = theme.PillActive(u)
					} else if hov {
						rowBg = theme.PillHover(u)
					}
					row = animHoverBg(row, "bg", rowBg)
					if dbl && !ns.browseBusy {
						ns.Cwd = full
						ns.navigateDir(sel, full, true)
					}
					row.ContextMenu(func(m *ui.Menu) {
						if m.Item(i18n.T("gotta.newsession.browse_open_dir")).Chosen() && !ns.browseBusy {
							ns.Cwd = full
							ns.navigateDir(sel, full, true)
						}
						m.Separator()
						if m.Item(i18n.T("gotta.newsession.browse_mkdir_sub")).Chosen() && !ns.browseBusy {
							w.promptTextValue(
								i18n.T("gotta.newsession.browse_mkdir_btn"),
								"",
								i18n.T("gotta.newsession.browse_mkdir_placeholder"),
								i18n.T("gotta.newsession.browse_mkdir_btn"),
								func(val string) { ns.createDirIn(sel, full, val, true) },
							)
						}
						if m.Item(i18n.T("gotta.newsession.browse_rename")).Chosen() && !ns.browseBusy {
							w.promptTextValue(
								i18n.T("gotta.newsession.browse_rename_title"),
								name,
								i18n.T("gotta.newsession.browse_mkdir_placeholder"),
								i18n.T("gotta.newsession.browse_rename"),
								func(val string) { ns.renameDirEntry(sel, curBrowse, name, val) },
							)
						}
						if !isRootDirPath(full) {
							if m.Item(i18n.T("gotta.newsession.browse_delete")).Chosen() && !ns.browseBusy {
								w.ask = &confirmAsk{
									open:    true,
									title:   i18n.T("gotta.newsession.browse_delete"),
									message: i18n.T("gotta.newsession.browse_delete_msg", name),
									confirm: i18n.T("gotta.git.delete"),
									onYes:   func() { ns.deleteDirEntry(sel, curBrowse, full) },
								}
								w.changed()
							}
						}
						m.Separator()
						if m.Item(i18n.T("gotta.newsession.browse_copy_path")).Chosen() {
							w.svc.WriteClipboard(full)
						}
						if sel.Kind == agentcli.EnvLocal {
							if m.Item(i18n.T("gotta.newsession.browse_reveal")).Chosen() {
								reveal(full)
							}
						}
					}).Children(func() {
						hit := ui.Row(c).Grow(1).MinWidth(0).FillHeight().Gap(6).
							AlignItems(ui.Center).Cursor(ui.CursorPointer)
						hit.OnClick(func() {
							if !ns.browseBusy {
								ns.dirSelected = name
								w.changed()
							}
						}).Children(func() {
							icCol := u.Accent.Alpha(0.88)
							if strings.HasPrefix(name, ".") {
								icCol = u.TextMuted.Alpha(0.65)
							}
							ui.Icon(c, icons.ProjectFolder).Size(12, 12).TextColor(icCol).Shrink(0)
							ui.Text(c, name).FontSize(fonts.Scale(fonts.SizeBadge)).
								FontWeight(500).TextColor(u.Text).
								Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						})
						targetOp := float32(0)
						if selected || hov {
							targetOp = 1
						}
						enterBtn := ui.Row(c).Size(18, 18).Radius(4).Justify(ui.Center).AlignItems(ui.Center).
							Cursor(ui.CursorPointer).Shrink(0).
							Tooltip(i18n.T("gotta.newsession.browse_open_dir"))
						chevOp := enterBtn.AnimateTo("op", targetOp, animHover)
						enterBtn = enterBtn.Opacity(chevOp)
						if enterBtn.Hovered() {
							enterBtn = enterBtn.Background(u.Text.Alpha(0.10))
						}
						enterBtn.OnClick(func() {
							if !ns.browseBusy {
								ns.Cwd = full
								ns.navigateDir(sel, full, true)
							}
						}).Children(func() {
							ui.Icon(c, icons.ChevEnd).Size(10, 10).TextColor(u.TextMuted)
						})
					})
				}
			})
		})
	})
}

func (ns *NewSessionPane) exactBrowseMatch(q, kind string) (string, bool) {
	q = strings.TrimSpace(q)
	if q == "" {
		return "", false
	}
	for _, name := range ns.browseEntries {
		if kind == agentcli.EnvLocal {
			if strings.EqualFold(name, q) {
				return name, true
			}
		} else if name == q {
			return name, true
		}
	}
	return "", false
}

func (ns *NewSessionPane) submitDirOmnibox(sel envTarget) {
	if ns.browseBusy {
		return
	}
	curBrowse := ns.browseDir
	if curBrowse == "" {
		curBrowse = ns.Cwd
	}
	q := strings.TrimSpace(ns.dirQuery)
	if q == "" {
		if curBrowse != "" {
			ns.commitDirSelection(sel.ID, curBrowse)
		}
		return
	}
	if isAbsDirQuery(q, sel.Kind) {
		ns.commitOrCreateDir(sel, q, true)
		return
	}
	if matched, ok := ns.exactBrowseMatch(q, sel.Kind); ok {
		ns.commitDirSelection(sel.ID, joinDirFor(curBrowse, matched, sel.Kind))
		return
	}
	cleanName, errMsg := validateNewDirName(q)
	if errMsg != "" {
		ns.dirErr = errMsg
		ns.W.changed()
		return
	}
	ns.commitOrCreateDir(sel, cleanName, false)
}

func (ns *NewSessionPane) commitOrCreateDir(sel envTarget, nameOrAbs string, isAbs bool) {
	if ns.browseBusy {
		return
	}
	baseDir := strings.TrimSpace(ns.browseDir)
	if baseDir == "" {
		baseDir = strings.TrimSpace(ns.Cwd)
	}
	probeHome := strings.TrimSpace(sel.Probe.HomeDir)
	targetID := sel.ID
	kind := sel.Kind
	mkdirFn := ns.browseMkdir
	seq := ns.browseSeq

	ns.browseBusy = true
	ns.dirErr = ""
	ns.W.changed()

	go func() {
		var (
			finalDir string
			err      error
		)
		switch {
		case mkdirFn != nil:
			if isAbs {
				finalDir = resolveRemoteBrowsePath(nil, nameOrAbs, probeHome)
			} else {
				resolvedBase := resolveRemoteBrowsePath(nil, baseDir, probeHome)
				finalDir = posixJoinDir(resolvedBase, nameOrAbs)
			}
			err = mkdirFn(targetID, finalDir)
		case kind == agentcli.EnvLocal:
			if isAbs {
				finalDir = filepath.Clean(nameOrAbs)
				if nameOrAbs == "~" || strings.HasPrefix(nameOrAbs, "~/") {
					home := resolveLocalAgentCwd("~")
					if nameOrAbs == "~" {
						finalDir = home
					} else {
						finalDir = filepath.Join(home, filepath.FromSlash(strings.TrimPrefix(nameOrAbs, "~/")))
					}
				}
			} else {
				finalDir = filepath.Join(baseDir, filepath.FromSlash(nameOrAbs))
			}
			if st, serr := vfs.Local.Stat(finalDir); serr == nil {
				if !st.Dir {
					err = fmt.Errorf("%s", i18n.T("gotta.newsession.browse_not_dir"))
				}
			} else {
				err = vfs.Local.MkdirAll(finalDir)
			}
		case kind == agentcli.EnvSSH:
			var fsys *vfs.SSHFS
			fsys, err = ns.remoteSSHFS(targetID)
			if err == nil && fsys != nil {
				if isAbs {
					finalDir = resolveRemoteBrowsePath(fsys, nameOrAbs, probeHome)
				} else {
					resolvedBase := resolveRemoteBrowsePath(fsys, baseDir, probeHome)
					finalDir = posixJoinDir(resolvedBase, nameOrAbs)
				}
				if st, serr := fsys.Stat(finalDir); serr == nil {
					if !st.Dir {
						err = fmt.Errorf("%s", i18n.T("gotta.newsession.browse_not_dir"))
					}
				} else {
					err = fsys.MkdirAll(finalDir)
				}
			}
		case kind == agentcli.EnvWSL:
			distro := strings.TrimPrefix(targetID, "wsl:")
			if isAbs {
				finalDir = resolveRemoteBrowsePath(nil, nameOrAbs, probeHome)
			} else {
				resolvedBase := resolveRemoteBrowsePath(nil, baseDir, probeHome)
				finalDir = posixJoinDir(resolvedBase, nameOrAbs)
			}
			finalDir = "/" + strings.TrimLeft(strings.ReplaceAll(finalDir, `\`, "/"), "/")
			unc := "//wsl.localhost/" + distro + finalDir
			if st, serr := vfs.Posix.Stat(unc); serr == nil {
				if !st.Dir {
					err = fmt.Errorf("%s", i18n.T("gotta.newsession.browse_not_dir"))
				}
			} else {
				err = vfs.Posix.MkdirAll(unc)
			}
		default:
			err = fmt.Errorf("unsupported environment: %s", targetID)
		}

		ns.W.post(func() {
			if ns.browseSeq != seq || ns.TargetID != targetID || !ns.browsingDir {
				ns.browseBusy = false
				return
			}
			ns.browseBusy = false
			if err != nil {
				ns.dirErr = err.Error()
				ns.W.changed()
				return
			}
			ns.commitDirSelection(targetID, finalDir)
		})
	}()
}

func posixParentDir(p string) string {
	p = strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(p), `\`, `/`), "/")
	if p == "" || p == "/" {
		return "/"
	}
	idx := strings.LastIndex(p, "/")
	if idx <= 0 {
		return "/"
	}
	return p[:idx]
}

func posixJoinDir(base, name string) string {
	base = strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(base), `\`, `/`), "/")
	name = strings.TrimLeft(strings.ReplaceAll(strings.TrimSpace(name), `\`, `/`), "/")
	if base == "" {
		return "/" + name
	}
	return base + "/" + name
}

func sortDirNames(names []string) {
	sort.Slice(names, func(i, j int) bool {
		di := strings.HasPrefix(names[i], ".")
		dj := strings.HasPrefix(names[j], ".")
		if di != dj {
			return !di
		}
		return strings.ToLower(names[i]) < strings.ToLower(names[j])
	})
}

func validateNewDirName(raw string) (string, string) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", i18n.T("gotta.newsession.browse_mkdir_empty")
	}
	if strings.ContainsAny(name, "\\\x00") || strings.HasPrefix(name, "/") || strings.HasPrefix(name, "~") {
		return "", i18n.T("gotta.newsession.browse_mkdir_invalid")
	}
	name = strings.TrimRight(name, "/")
	if name == "" {
		return "", i18n.T("gotta.newsession.browse_mkdir_invalid")
	}
	for _, seg := range strings.Split(name, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", i18n.T("gotta.newsession.browse_mkdir_invalid")
		}
	}
	return name, ""
}

func (ns *NewSessionPane) remoteSSHFS(targetID string) (*vfs.SSHFS, error) {
	host := strings.TrimPrefix(targetID, "ssh:")
	if fsys := ns.W.sshFSFor(host, nil, nil); fsys != nil {
		return fsys, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	sc, _ := ns.W.pool().Acquire(host, "", nil)
	if derr := sc.Dial(ctx, nil); derr != nil {
		return nil, derr
	}
	return vfs.NewSSHWithBackend(host, nil, sc), nil
}

func resolveRemoteBrowsePath(fsys *vfs.SSHFS, dir, probeHome string) string {
	resolved := strings.TrimSpace(dir)
	if resolved == "" || resolved == "~" {
		if fsys != nil {
			if h, herr := fsys.Home(); herr == nil && h != "" {
				return h
			}
		}
		if probeHome != "" {
			return probeHome
		}
		return "/"
	}
	if strings.HasPrefix(resolved, "~/") {
		if fsys != nil {
			if h, herr := fsys.Home(); herr == nil && h != "" {
				return posixJoinDir(h, strings.TrimPrefix(resolved, "~/"))
			}
		}
		if probeHome != "" {
			return posixJoinDir(probeHome, strings.TrimPrefix(resolved, "~/"))
		}
	}
	return resolved
}

func (ns *NewSessionPane) loadDirEntries(sel envTarget, dir string) {
	ns.browseSeq++
	seq := ns.browseSeq
	ns.browseLoading = true
	ns.browseErr = ""
	ns.dirQuery = ""
	ns.dirErr = ""
	ns.browseBusy = false
	if dir != "" {
		ns.browseDir = dir
	}
	ns.W.changed()

	readFn := ns.browseReadDir
	probeHome := strings.TrimSpace(sel.Probe.HomeDir)
	targetID := sel.ID
	kind := sel.Kind

	go func() {
		var (
			resolved string
			dirs     []string
			err      error
		)
		if readFn != nil {
			resolved, dirs, err = readFn(targetID, dir)
		} else if kind == agentcli.EnvLocal {
			resolved = strings.TrimSpace(dir)
			if resolved == "" || resolved == "~" || strings.HasPrefix(resolved, "~/") {
				resolved = resolveLocalAgentCwd(resolved)
			}
			resolved = filepath.Clean(resolved)
			var ents []vfs.Entry
			ents, err = vfs.Local.ReadDir(resolved)
			if err == nil {
				for _, e := range ents {
					if e.Dir && e.Name != "." && e.Name != ".." {
						dirs = append(dirs, e.Name)
					}
				}
				sortDirNames(dirs)
			}
		} else if kind == agentcli.EnvSSH {
			var fsys *vfs.SSHFS
			fsys, err = ns.remoteSSHFS(targetID)
			if err == nil && fsys != nil {
				resolved = resolveRemoteBrowsePath(fsys, dir, probeHome)
				var ents []vfs.Entry
				ents, err = fsys.ReadDir(resolved)
				if err == nil {
					for _, e := range ents {
						if e.Dir && e.Name != "." && e.Name != ".." {
							dirs = append(dirs, e.Name)
						}
					}
					sortDirNames(dirs)
				}
			}
		} else if kind == agentcli.EnvWSL {
			distro := strings.TrimPrefix(targetID, "wsl:")
			resolved = resolveRemoteBrowsePath(nil, dir, probeHome)
			resolved = "/" + strings.TrimLeft(strings.ReplaceAll(resolved, `\`, "/"), "/")
			unc := "//wsl.localhost/" + distro + resolved
			if !strings.HasSuffix(unc, "/") {
				unc += "/"
			}
			var ents []vfs.Entry
			ents, err = vfs.Posix.ReadDir(unc)
			if err == nil {
				for _, e := range ents {
					if e.Dir && e.Name != "." && e.Name != ".." {
						dirs = append(dirs, e.Name)
					}
				}
				sortDirNames(dirs)
			}
		} else {
			err = fmt.Errorf("unsupported environment: %s", targetID)
		}

		ns.W.post(func() {
			if ns.browseSeq != seq || ns.TargetID != targetID {
				return
			}
			ns.browseLoading = false
			if err != nil {
				ns.browseErr = err.Error()
			} else {
				ns.browseDir = resolved
				ns.browseEntries = dirs
			}
			ns.W.changed()
		})
	}()
}

// resolveEffectiveTargetAndAgent returns the displayed target and agent ID
// without mutating ns inside View.
func (ns *NewSessionPane) resolveEffectiveTargetAndAgent(targets []envTarget) (envTarget, string) {
	var sel envTarget
	found := false
	for _, tgt := range targets {
		if tgt.ID == ns.TargetID {
			sel = tgt
			found = true
			break
		}
	}
	if !found && len(targets) > 0 {
		sel = targets[0]
	}
	agentID := ns.AgentID
	if !ns.agentPickedManually && sel.Probed && agentID != "" {
		agentID = pickInstalledAgent(sel.Probe.Agents, agentID)
	}
	return sel, agentID
}

func (ns *NewSessionPane) submitLaunch(sel envTarget, agentID string) {
	ns.submitLaunchWithOpts(sel, agentID, "", false)
}

func (ns *NewSessionPane) submitLaunchWithOpts(sel envTarget, agentID, resumeID string, contLatest bool) {
	if ns.launching {
		return
	}
	ns.TargetID = sel.ID
	ns.AgentID = agentID
	ns.worktreeErr = ""
	if ns.browsingDir && strings.TrimSpace(ns.browseDir) != "" {
		ns.Cwd = strings.TrimSpace(ns.browseDir)
		ns.browsingDir = false
		ns.resetDirPickerState()
	}

	if ns.Worktree && agentID != "" && sel.Kind == agentcli.EnvLocal {
		repoDir := resolveLocalAgentCwd(ns.Cwd)
		ns.launching = true
		ns.W.changed()
		workerName := ns.Label
		if strings.TrimSpace(workerName) == "" {
			workerName = agentID
		}
		stamp := fmt.Sprintf("ns-%d", time.Now().UnixNano()%1_000_000)
		go func() {
			wtPath, _, err := createWorktree(repoDir, stamp, workerName)
			ns.W.post(func() {
				ns.launching = false
				if err != nil {
					ns.worktreeErr = err.Error()
					ns.W.changed()
					return
				}
				ns.dispatchLaunch(sel, agentID, wtPath, resumeID, contLatest)
			})
		}()
		return
	}

	ns.dispatchLaunch(sel, agentID, ns.Cwd, resumeID, contLatest)
}

func (ns *NewSessionPane) dispatchLaunch(sel envTarget, agentID, cwd, resumeID string, contLatest bool) {
	binPath := ""
	if agentID != "" {
		for _, ag := range sel.Probe.Agents {
			if ag.Preset.ID == agentID && ag.Installed {
				binPath = ag.Path
				break
			}
		}
	}
	var repTab *Tab
	var repNode *PaneNode
	placement := ns.Placement
	if placement == "" || placement == "replace" {
		placement = "replace"
		for _, tb := range ns.W.Tabs {
			if tb == nil {
				continue
			}
			for _, l := range tb.Leaves() {
				if l.Leaf == ns {
					repTab = tb
					repNode = l
					break
				}
			}
		}
	}
	var launchPreset agentcli.Preset
	var hasLaunchPreset bool
	if agentID != "" {
		launchPreset, hasLaunchPreset = agentcli.FindPreset(agentID)
	}
	caps := launchCapsFor(launchPreset, hasLaunchPreset, ns.UseCLI)
	modelVal := ""
	if caps.model {
		modelVal = ns.Model
	}
	thinkingVal := ""
	if caps.thinking {
		thinkingVal = ns.ThinkingLevel
	}
	req := LaunchAgentRequest{
		TargetID:        sel.ID,
		AgentID:         agentID,
		BinaryPath:      binPath,
		Cwd:             cwd,
		Label:           ns.Label,
		Prompt:          ns.Prompt,
		Yolo:            caps.permission && ns.Yolo,
		ResumeSessionID: resumeID,
		ContinueLatest:  contLatest,
		Model:           modelVal,
		ThinkingLevel:   thinkingVal,
		Placement:       placement,
		ReplaceTab:      repTab,
		ReplaceNode:     repNode,
	}
	if !ns.UseCLI && agentID != "" {
		if pre, ok := agentcli.FindPreset(agentID); ok && pre.SupportsStructured() {
			ns.W.LaunchStructuredAgent(req)
		} else {
			ns.W.LaunchAgent(req)
		}
	} else {
		ns.W.LaunchAgent(req)
	}
	if placement != "replace" {
		ns.Prompt = ""
		if ns.W != nil {
			ns.W.changed()
		}
	}
}

type newSessionCaps struct {
	structured bool
	permission bool
	model      bool
	thinking   bool
}

func launchCapsFor(preset agentcli.Preset, hasPreset, useCLI bool) newSessionCaps {
	if !hasPreset {
		return newSessionCaps{}
	}
	structured := preset.SupportsStructured()
	if structured && !useCLI {
		perm := false
		if spec, ok := agentproto.LookupProtocol(preset.StructuredMode); ok {
			perm = spec.Capabilities.Permission != agentproto.PermissionNone
		}
		mdl := preset.StructuredFlags.ModelFlag != "" || preset.StructuredMode == "codex-rpc"
		th := preset.StructuredFlags.ThinkingFlag != "" ||
			preset.StructuredMode == "codex-rpc" ||
			preset.StructuredMode == "claude-stream"
		return newSessionCaps{
			structured: true,
			permission: perm,
			model:      mdl,
			thinking:   th,
		}
	}
	return newSessionCaps{
		structured: structured,
		permission: len(preset.YoloArgs) > 0,
		model:      preset.Flags.ModelFlag != "",
		thinking:   preset.Flags.ThinkingFlag != "",
	}
}

// View renders Kettu's inline New Session Canvas as a calm, structured
// 2-column dropdown form followed by the focused prompt & launch card.
func (ns *NewSessionPane) View(c *ui.Context) ui.Element {
	u := c.Theme()
	w := ns.W
	targets := w.ListEnvTargets()
	sel, agentID := ns.resolveEffectiveTargetAndAgent(targets)

	var installedAgents []agentcli.DetectedAgent
	var missingAgents []agentcli.DetectedAgent
	var curAgent *agentcli.DetectedAgent
	for i := range sel.Probe.Agents {
		ag := sel.Probe.Agents[i]
		if ag.Installed {
			installedAgents = append(installedAgents, ag)
		} else {
			missingAgents = append(missingAgents, ag)
		}
		if ag.Preset.ID == agentID {
			aCopy := ag
			curAgent = &aCopy
		}
	}

	var curPreset agentcli.Preset
	var hasPreset bool
	if agentID != "" {
		curPreset, hasPreset = agentcli.FindPreset(agentID)
	}
	caps := launchCapsFor(curPreset, hasPreset, ns.UseCLI)

	var hasLiveTabs bool
	for _, tb := range w.Tabs {
		if tb != nil && !isUtilityTab(tb) {
			hasLiveTabs = true
			break
		}
	}

	probeTxt := i18n.T("gotta.newsession.probing")
	if sel.Probed {
		probeTxt = i18n.T("gotta.newsession.detected_count", len(installedAgents))
	}

	envIconFor := func(kind string) *ui.SVG {
		switch kind {
		case agentcli.EnvWSL:
			return icons.Terminal
		case agentcli.EnvSSH:
			return icons.Globe
		default:
			return icons.Monitor
		}
	}

	selectBox := func(height float32, tooltip string) ui.Element {
		box := ui.Row(c).FillWidth().Height(height).Padding(0, 10).Gap(8).Radius(7).
			Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
			AlignItems(ui.Center).Cursor(ui.CursorPointer)
		if tooltip != "" {
			box = box.Tooltip(tooltip)
		}
		if box.Hovered() {
			box = box.Background(theme.PillHover(u))
		}
		return box
	}

	compactSelect := func(active bool, tooltip string) ui.Element {
		box := ui.Row(c).Height(28).Padding(0, 8).Gap(5).Radius(6).
			AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
		if tooltip != "" {
			box = box.Tooltip(tooltip)
		}
		if active {
			box = box.Background(theme.PillActive(u)).Border(1, theme.PillActiveBorder(u))
		} else {
			box = box.Background(theme.InputBg(u)).Border(1, theme.CardBorder(u))
			if box.Hovered() {
				box = box.Background(theme.PillHover(u))
			}
		}
		return box
	}

	root := ui.Scroll(c).TrackScroll(&ns.scroll).Fill().Background(theme.PaneCardBg(u)).Focusable().
		OnShortcut(0, ui.KeyEscape, func() {
			ns.closeOrBack()
		}).
		HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind == ui.InputKeyDown && ev.Key == ui.KeyEscape && ev.Mods == 0 {
				ns.closeOrBack()
				return true
			}
			return false
		})

	return root.Children(func() {
		ui.Column(c).FillWidth().Padding(22, 28, 24, 28).AlignItems(ui.Center).Children(func() {
			ui.Column(c).FillWidth().MaxWidth(760).Gap(12).Children(func() {
				// 1. Compact Header Row
				ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
					ui.Row(c).Size(28, 28).Radius(8).Background(theme.PillActive(u)).
						Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Children(func() {
						ui.Icon(c, icons.Terminal).Size(14, 14).TextColor(u.Accent)
					})
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(c, i18n.T("gotta.newsession.title")).FontSize(fonts.Scale(fonts.SizeTitle)).
							FontWeight(600).TextColor(u.Text).SingleLine().Ellipsis("…")
						ui.Text(c, i18n.T("gotta.newsession.subtitle")).FontSize(fonts.Scale(fonts.SizeCaption)).
							TextColor(u.TextMuted).Wrap()
					})
					ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
						if sel.Probed {
							ui.Row(c).Height(24).Padding(0, 6).Gap(4).Radius(6).
								AlignItems(ui.Center).Shrink(0).Tooltip(probeTxt).Children(func() {
								ui.Icon(c, icons.Sparkles).Size(12, 12).TextColor(u.TextMuted).Shrink(0)
								ui.Text(c, fmt.Sprintf("%d", len(installedAgents))).
									Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
									FontWeight(600).TextColor(u.TextMuted).SingleLine()
							})
						} else {
							ui.Row(c).Size(24, 24).Justify(ui.Center).AlignItems(ui.Center).
								Shrink(0).Tooltip(probeTxt).Children(func() {
								ui.Spinner(c).Size(12, 12).TextColor(u.TextMuted)
							})
						}
						refBtn := ui.Row(c).Size(26, 26).Radius(6).Justify(ui.Center).AlignItems(ui.Center).
							Cursor(ui.CursorPointer).Shrink(0).Tooltip(i18n.T("gotta.env.refresh")).Label(i18n.T("gotta.env.refresh"))
						if refBtn.Hovered() {
							refBtn = refBtn.Background(theme.PillHover(u))
						}
						refBtn.OnClick(func() {
							w.ProbeEnvironment(sel.ID)
						}).Children(func() {
							ui.Icon(c, icons.Refresh).Size(13, 13).TextColor(u.TextMuted)
						})
						hubTip := i18n.T("gotta.env.sidebar_hub")
						hubBtn := ui.Row(c).Size(26, 26).Radius(theme.CurrentStyle().ControlRadius).
							Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
							Tooltip(hubTip).Label(hubTip)
						hubFg := u.TextMuted
						if hubBtn.Hovered() {
							hubBtn = hubBtn.Background(theme.PillHover(u))
							hubFg = u.Text
						}
						hubBtn.OnClick(func() {
							w.OpenMachinesSettings(sel.ID)
						}).Children(func() {
							ui.Icon(c, icons.Settings).Size(13, 13).TextColor(hubFg)
						})
					})
				})

				// 2. Unified 2-Row Icon-First Form Card
				nsCard := ui.Column(c).FillWidth().Padding(10, 12, 6, 12)
				nsCard = applyCardChrome(nsCard, u, theme.CurrentStyle(), theme.ComposerBg(u))
				nsCard.Children(func() {
					// Row 1: Environment | Agent | compact Mode toggle (when supported)
					ui.Row(c).FillWidth().Gap(0).AlignItems(ui.Start).Children(func() {
						ui.Column(c).Grow(1).MinWidth(0).Children(func() {
							envBox := selectBox(32, i18n.T("gotta.newsession.row_env")+": "+sel.Name)
							envBox.PopoverMenuButton(func(m *ui.Menu) {
								for _, tgt := range targets {
									tgt := tgt
									lbl := tgt.Name
									if tgt.Probed {
										cnt := 0
										for _, ag := range tgt.Probe.Agents {
											if ag.Installed {
												cnt++
											}
										}
										lbl = fmt.Sprintf("%s  (%d)", tgt.Name, cnt)
									}
									if m.Item(lbl).Checked(tgt.ID == sel.ID).Chosen() {
										ns.applyTargetAndDir(tgt.ID, "")
										w.changed()
									}
								}
								m.Separator()
								if m.Item(i18n.T("gotta.daemon.connect_ssh")).Chosen() {
									w.OpenRemoteDaemonDialog()
								}
								if m.Item(i18n.T("gotta.env.refresh")).Chosen() {
									w.ProbeEnvironment(sel.ID)
								}
								if m.Item(i18n.T("gotta.env.sidebar_hub")).Chosen() {
									w.OpenMachinesSettings(sel.ID)
								}
							}).Children(func() {
								ui.Icon(c, envIconFor(sel.Kind)).Size(13, 13).TextColor(u.Accent).Shrink(0)
								ui.Text(c, sel.Name).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(500).
									TextColor(u.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
								if sel.Probed {
									ui.Text(c, fmt.Sprintf("%d", len(installedAgents))).
										FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).
										SingleLine().Shrink(0)
								}
								ui.Icon(c, icons.ChevDown).Size(11, 11).TextColor(u.TextMuted).Shrink(0)
							})
						})

						ui.Column(c).Grow(1).MinWidth(0).Padding(0, 0, 0, 8).Children(func() {
							agentIcon := icons.Terminal
							agentTitle := i18n.T("gotta.env.plain_shell")
							agentVer := ""
							if curAgent != nil {
								agentIcon = icons.ForAgent(curAgent.Preset.ID)
								agentTitle = curAgent.Preset.Name
								if curAgent.Version != "" {
									agentVer = "v" + curAgent.Version
								} else if sel.Probed && !curAgent.Installed {
									agentVer = i18n.T("gotta.newsession.not_installed")
								}
							} else if hasPreset {
								agentIcon = icons.ForAgent(curPreset.ID)
								agentTitle = curPreset.Name
								if sel.Probed {
									agentVer = i18n.T("gotta.newsession.not_installed")
								}
							}
							agBox := selectBox(32, i18n.T("gotta.newsession.row_agent"))
							agBox.PopoverMenuButton(func(m *ui.Menu) {
								for _, ag := range installedAgents {
									ag := ag
									lbl := ag.Preset.Name
									if ag.Version != "" {
										lbl += "  ·  v" + ag.Version
									}
									if m.Item(lbl).Checked(agentID == ag.Preset.ID).Chosen() {
										if ns.AgentID != ag.Preset.ID {
											ns.Model = ""
											ns.editingModel = false
										}
										ns.AgentID = ag.Preset.ID
										ns.agentPickedManually = true
										ns.maybeProbeModels()
										w.changed()
									}
								}
								if len(installedAgents) > 0 {
									m.Separator()
								}
								if m.Item(i18n.T("gotta.env.plain_shell")).Checked(agentID == "").Chosen() {
									if ns.AgentID != "" {
										ns.Model = ""
										ns.editingModel = false
									}
									ns.AgentID = ""
									ns.agentPickedManually = true
									w.changed()
								}
								if len(missingAgents) > 0 {
									m.Separator()
									m.Submenu(fmt.Sprintf("%s (%d)", i18n.T("gotta.newsession.not_installed"), len(missingAgents)), func(sm *ui.Menu) {
										for _, ag := range missingAgents {
											ag := ag
											if sm.Item(ag.Preset.Name).Checked(agentID == ag.Preset.ID).Chosen() {
												if ns.AgentID != ag.Preset.ID {
													ns.Model = ""
													ns.editingModel = false
												}
												ns.AgentID = ag.Preset.ID
												ns.agentPickedManually = true
												w.changed()
											}
										}
									})
								}
								m.Separator()
								if m.Item(i18n.T("gotta.env.sidebar_hub")).Chosen() {
									w.OpenMachinesSettings(sel.ID)
								}
							}).Children(func() {
								ui.Icon(c, agentIcon).Size(13, 13).TextColor(u.Accent).Shrink(0)
								ui.Text(c, agentTitle).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(500).
									TextColor(u.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
								if agentVer != "" {
									ui.Text(c, agentVer).FontSize(fonts.Scale(fonts.SizeBadge)).
										TextColor(u.TextMuted).SingleLine().Shrink(0)
								}
								ui.Icon(c, icons.ChevDown).Size(11, 11).TextColor(u.TextMuted).Shrink(0)
							})
						})

						if agentID != "" && caps.structured {
							ui.Row(c).Shrink(0).Padding(0, 0, 0, 8).Tooltip(i18n.T("gotta.newsession.opt_mode")).Children(func() {
								ui.Row(c).Height(32).Padding(2, 2).Gap(2).Radius(7).Shrink(0).
									Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
									AlignItems(ui.Center).Children(func() {
									nativeActive := !ns.UseCLI
									natBg := ui.Transparent
									natFg := u.TextMuted
									if nativeActive {
										natBg = theme.PillActive(u)
										natFg = u.Accent
									}
									natBtn := ui.Row(c).Height(26).Padding(0, 10).Radius(5).Shrink(0).
										Background(natBg).Justify(ui.Center).AlignItems(ui.Center).
										Cursor(ui.CursorPointer)
									if !nativeActive && natBtn.Hovered() {
										natBtn = natBtn.Background(theme.PillHover(u))
									}
									natBtn.OnClick(func() {
										ns.UseCLI = false
										w.changed()
									}).Children(func() {
										ui.Text(c, i18n.T("gotta.proto.mode_native", curPreset.ProtocolBadge())).
											FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
											TextColor(natFg).SingleLine()
										if nativeActive {
											ui.Box(c).Absolute().Bottom(1).Left(8).Right(8).Height(2).Radius(1).
												PassThrough().Background(u.Accent).
												Transition(matchPlate(nsModeMatchKey{}))
										} else {
											ui.Box(c).Size(0, 0)
										}
									})

									cliActive := ns.UseCLI
									cliBg := ui.Transparent
									cliFg := u.TextMuted
									if cliActive {
										cliBg = theme.PillActive(u)
										cliFg = u.Text
									}
									cliBtn := ui.Row(c).Height(26).Padding(0, 10).Radius(5).Shrink(0).
										Background(cliBg).Justify(ui.Center).AlignItems(ui.Center).
										Cursor(ui.CursorPointer)
									if !cliActive && cliBtn.Hovered() {
										cliBtn = cliBtn.Background(theme.PillHover(u))
									}
									cliBtn.OnClick(func() {
										ns.UseCLI = true
										w.changed()
									}).Children(func() {
										ui.Text(c, i18n.T("gotta.proto.mode_cli")).
											FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
											TextColor(cliFg).SingleLine()
										if cliActive {
											ui.Box(c).Absolute().Bottom(1).Left(8).Right(8).Height(2).Radius(1).
												PassThrough().Background(u.Accent).
												Transition(matchPlate(nsModeMatchKey{}))
										} else {
											ui.Box(c).Size(0, 0)
										}
									})
								})
							})
						} else {
							ui.Box(c).Size(0, 0)
						}
					})

					// Row 2: Merged Directory + Capability-Driven Options Bar (icon-first)
					ui.Row(c).FillWidth().Padding(8, 0, 0, 0).Wrap().Gap(0).AlignItems(ui.Center).Children(func() {
						// 1. Unified directory picker pill (recent projects + breadcrumbs + filter/create/paste + browse)
						ui.Row(c).Shrink(0).Padding(0, 6, 4, 0).Children(func() {
							dirDisplay := shortHeaderPath(ns.Cwd)
							if dirDisplay == "" {
								dirDisplay = "~"
							}
							dirTip := ns.Cwd
							if dirTip == "" {
								dirTip = i18n.T("gotta.newsession.browse_title")
							}
							dirBox := compactSelect(ns.browsingDir, dirTip)
							dirBox.OnClick(func() {
								ns.toggleDirPicker(sel)
							}).Children(func() {
								ui.Icon(c, icons.ProjectFolder).Size(12, 12).TextColor(u.Accent).Shrink(0)
								ui.Text(c, dirDisplay).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).
									TextColor(u.Text).SingleLine().MaxWidth(200).Ellipsis("…")
								ui.Icon(c, icons.ChevDown).Size(10, 10).TextColor(u.TextMuted).Shrink(0)
							})
						})

						// 3. Permission compact dropdown (icon + value only)
						if agentID != "" && caps.permission {
							ui.Row(c).Shrink(0).Padding(0, 6, 4, 0).Children(func() {
								permLabel := i18n.T("gotta.newsession.ask_mode")
								permFg := u.Text
								icCol := u.TextMuted
								if ns.Yolo {
									permLabel = i18n.T("gotta.newsession.yolo_mode")
									permFg = theme.StatusBlocked(u)
									icCol = theme.StatusBlocked(u)
								}
								permBox := compactSelect(ns.Yolo, i18n.T("gotta.newsession.opt_perm"))
								permBox.PopoverMenuButton(func(m *ui.Menu) {
									if m.Item(i18n.T("gotta.newsession.ask_mode")).Checked(!ns.Yolo).Chosen() {
										ns.Yolo = false
										w.changed()
									}
									if m.Item(i18n.T("gotta.newsession.yolo_mode")).Checked(ns.Yolo).Chosen() {
										ns.Yolo = true
										w.changed()
									}
								}).Children(func() {
									ui.Icon(c, icons.Lock).Size(11, 11).TextColor(icCol).Shrink(0)
									ui.Text(c, permLabel).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).
										TextColor(permFg).SingleLine().Shrink(0)
									ui.Icon(c, icons.ChevDown).Size(10, 10).TextColor(u.TextMuted).Shrink(0)
								})
							})
						} else {
							ui.Box(c).Size(0, 0)
						}

						// 4. Model compact dropdown (sparkles icon + value only)
						if agentID != "" && caps.model {
							ui.Row(c).Shrink(0).Padding(0, 6, 4, 0).Children(func() {
								mdlVal := ns.Model
								mdlTip := i18n.T("gotta.newsession.model")
								mdlFg := u.Text
								mdlIc := u.Accent
								if mdlVal == "" {
									mdlVal = i18n.T("gotta.newsession.default")
									mdlFg = u.TextMuted
									mdlIc = u.TextMuted
								} else {
									mdlTip = mdlTip + ": " + ns.Model
									if idx := strings.IndexByte(mdlVal, '/'); idx >= 0 && idx < len(mdlVal)-1 {
										mdlVal = mdlVal[idx+1:]
									}
								}
								mdlBox := compactSelect(ns.Model != "", mdlTip)
								mdlBox.PopoverMenuButton(func(m *ui.Menu) {
									if m.Item(i18n.T("gotta.newsession.default")).Checked(ns.Model == "").Chosen() {
										ns.Model = ""
										ns.editingModel = false
										w.changed()
									}
									cached := w.CachedAgentModels(sel.ID, agentID)
									if len(cached) > 0 {
										m.Separator()
										byProv := map[string][]agentproto.ModelOption{}
										var providers []string
										for _, pm := range cached {
											pKey := strings.TrimSpace(pm.Provider)
											if _, seen := byProv[pKey]; !seen {
												providers = append(providers, pKey)
											}
											byProv[pKey] = append(byProv[pKey], pm)
										}
										modelItemLabel := func(pm agentproto.ModelOption, withProv bool) string {
											name := strings.TrimSpace(pm.Name)
											if name == "" {
												name = pm.ID
											}
											if withProv && strings.TrimSpace(pm.Provider) != "" {
												return name + "  ·  " + strings.TrimSpace(pm.Provider)
											}
											return name
										}
										if len(cached) > 12 && len(providers) > 1 {
											for _, prov := range providers {
												prov := prov
												list := byProv[prov]
												subTitle := prov
												if subTitle == "" {
													subTitle = i18n.T("gotta.newsession.default")
												}
												subTitle = fmt.Sprintf("%s (%d)", subTitle, len(list))
												m.Submenu(subTitle, func(sm *ui.Menu) {
													for _, pm := range list {
														pm := pm
														if sm.Item(modelItemLabel(pm, false)).Checked(ns.Model == pm.ID).Chosen() {
															ns.Model = pm.ID
															ns.editingModel = false
															w.changed()
														}
													}
												})
											}
										} else {
											multiProv := len(providers) > 1
											for _, pm := range cached {
												pm := pm
												if m.Item(modelItemLabel(pm, multiProv)).Checked(ns.Model == pm.ID).Chosen() {
													ns.Model = pm.ID
													ns.editingModel = false
													w.changed()
												}
											}
										}
									} else if w.IsProbingAgentModels(sel.ID, agentID) {
										m.Separator()
										m.Item(i18n.T("gotta.newsession.models_loading")).Disabled(true)
									} else {
										m.Separator()
										m.Item(i18n.T("gotta.newsession.models_on_launch")).Disabled(true)
									}
									m.Separator()
									if agentcli.SupportsModelProbe(agentID) && curAgent != nil && curAgent.Installed {
										if m.Item(i18n.T("gotta.newsession.refresh_models")).Chosen() {
											w.ProbeAgentModels(sel.ID, agentID, curAgent.Path, true)
										}
									}
									if m.Item(i18n.T("gotta.newsession.custom_model")).Chosen() {
										ns.editingModel = !ns.editingModel
										w.changed()
									}
								}).Children(func() {
									ui.Icon(c, icons.Sparkles).Size(11, 11).TextColor(mdlIc).Shrink(0)
									ui.Text(c, mdlVal).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).
										TextColor(mdlFg).SingleLine().MaxWidth(140).Ellipsis("…")
									ui.Icon(c, icons.ChevDown).Size(10, 10).TextColor(u.TextMuted).Shrink(0)
								})
							})
						} else {
							ui.Box(c).Size(0, 0)
						}

						// 5. Thinking compact dropdown (brain icon + value only)
						if agentID != "" && caps.thinking {
							ui.Row(c).Shrink(0).Padding(0, 6, 4, 0).Children(func() {
								thVal := ns.ThinkingLevel
								thFg := u.Text
								thIc := u.Accent
								if thVal == "" {
									thVal = i18n.T("gotta.newsession.default")
									thFg = u.TextMuted
									thIc = u.TextMuted
								}
								thBox := compactSelect(ns.ThinkingLevel != "", i18n.T("gotta.newsession.thinking"))
								thBox.PopoverMenuButton(func(m *ui.Menu) {
									for _, lv := range []string{"", "low", "medium", "high", "max"} {
										lv := lv
										lbl := lv
										if lbl == "" {
											lbl = i18n.T("gotta.newsession.default")
										}
										if m.Item(lbl).Checked(ns.ThinkingLevel == lv).Chosen() {
											ns.ThinkingLevel = lv
											w.changed()
										}
									}
								}).Children(func() {
									ui.Icon(c, icons.Brain).Size(11, 11).TextColor(thIc).Shrink(0)
									ui.Text(c, thVal).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).
										TextColor(thFg).SingleLine().Shrink(0)
									ui.Icon(c, icons.ChevDown).Size(10, 10).TextColor(u.TextMuted).Shrink(0)
								})
							})
						} else {
							ui.Box(c).Size(0, 0)
						}

						// 6. Placement compact ghost dropdown (icon + value only)
						if hasLiveTabs {
							ui.Row(c).Shrink(0).Padding(0, 6, 4, 0).Children(func() {
								placeIcon := icons.PiP
								placeLabel := i18n.T("gotta.newsession.open_here")
								switch ns.Placement {
								case "split-right":
									placeIcon = icons.PanelRight
									placeLabel = i18n.T("gotta.env.place_right")
								case "split-below":
									placeIcon = icons.PanelBottom
									placeLabel = i18n.T("gotta.env.place_below")
								}
								plBtn := ui.Row(c).Height(28).Padding(0, 7).Gap(5).Radius(6).
									AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
									Tooltip(i18n.T("gotta.newsession.opt_place"))
								plFg := u.TextMuted
								if plBtn.Hovered() {
									plBtn = plBtn.Background(theme.PillHover(u))
									plFg = u.Text
								}
								plBtn.PopoverMenuButton(func(m *ui.Menu) {
									curPlace := ns.Placement
									if curPlace == "" {
										curPlace = "replace"
									}
									for _, opt := range []struct{ id, key string }{
										{"replace", "gotta.newsession.open_here"},
										{"split-right", "gotta.env.place_right"},
										{"split-below", "gotta.env.place_below"},
									} {
										opt := opt
										if m.Item(i18n.T(opt.key)).Checked(curPlace == opt.id).Chosen() {
											ns.Placement = opt.id
											w.changed()
										}
									}
								}).Children(func() {
									ui.Icon(c, placeIcon).Size(12, 12).TextColor(plFg).Shrink(0)
									ui.Text(c, placeLabel).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).
										TextColor(plFg).SingleLine().Shrink(0)
									ui.Icon(c, icons.ChevDown).Size(10, 10).TextColor(u.TextMuted).Shrink(0)
								})
							})
						} else {
							ui.Box(c).Size(0, 0)
						}

						// 7. Isolated Worktree compact toggle (git branch icon)
						if agentID != "" && sel.Kind == agentcli.EnvLocal {
							ui.Row(c).Shrink(0).Padding(0, 6, 4, 0).Children(func() {
								wtRow := ui.Row(c).Height(28).Padding(0, 7).Gap(5).Radius(6).
									AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
									Tooltip(i18n.T("gotta.newsession.worktree_desc"))
								wtFg := u.TextMuted
								wtIc := u.TextMuted
								if ns.Worktree {
									wtRow = wtRow.Background(theme.PillActive(u)).Border(1, theme.PillActiveBorder(u))
									wtFg = u.Text
									wtIc = u.Accent
								} else if wtRow.Hovered() {
									wtRow = wtRow.Background(theme.PillHover(u))
									wtFg = u.Text
									wtIc = u.Text
								}
								wtRow.OnClick(func() {
									ns.Worktree = !ns.Worktree
									ns.worktreeErr = ""
									ns.wantFocus = true
									w.changed()
								}).Children(func() {
									ui.Icon(c, icons.GitBranch).Size(12, 12).TextColor(wtIc).Shrink(0)
									ui.Text(c, i18n.T("gotta.newsession.worktree")).
										FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).
										TextColor(wtFg).SingleLine()
								})
							})
						} else {
							ui.Box(c).Size(0, 0)
						}

						// 8. Session label icon toggle
						ui.Row(c).Shrink(0).Padding(0, 0, 4, 0).Children(func() {
							trimmedLbl := strings.TrimSpace(ns.Label)
							lblFg := u.TextMuted
							lblBtn := ui.Row(c).Height(28).Radius(6).
								Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
								Tooltip(i18n.T("gotta.newsession.label_btn"))
							if trimmedLbl == "" {
								lblBtn = lblBtn.Width(28)
							} else {
								lblBtn = lblBtn.Padding(0, 8).Gap(5)
							}
							if ns.showLabel || trimmedLbl != "" {
								lblBtn = lblBtn.Background(theme.PillActive(u))
								lblFg = u.Accent
							} else if lblBtn.Hovered() {
								lblBtn = lblBtn.Background(theme.PillHover(u))
								lblFg = u.Text
							}
							lblBtn.OnClick(func() {
								ns.showLabel = !ns.showLabel
								w.changed()
							}).Children(func() {
								ui.Icon(c, icons.Bookmark).Size(12, 12).TextColor(lblFg).Shrink(0)
								if trimmedLbl != "" {
									ui.Text(c, trimmedLbl).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).
										TextColor(u.Text).SingleLine().MaxWidth(120).Ellipsis("…")
								}
							})
						})
					})

					// Unified inline folder picker (local, WSL, and remote SSH)
					if ns.browsingDir {
						ns.renderUnifiedDirPicker(c, u, sel)
					} else {
						ui.Box(c).Size(0, 0)
					}

					// Inline editors underneath Row 2
					if agentID != "" && ns.editingModel && caps.model {
						ui.Row(c).FillWidth().Padding(6, 0, 4, 0).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.TextInput(c, &ns.Model).Grow(1).Height(28).FontSize(fonts.Scale(fonts.SizeCaption)).
								Placeholder("provider/model").Radius(7).
								Background(theme.InputBg(u)).Border(1, u.Accent).
								OnSubmit(func() {
									ns.editingModel = false
									w.changed()
								})
							mOkBtn := ui.Row(c).Height(28).Padding(0, 12).Radius(7).Background(u.Accent).
								Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
							mOkBtn.OnClick(func() {
								ns.editingModel = false
								w.changed()
							}).Children(func() {
								ui.Text(c, i18n.T("gotta.newsession.apply")).
									FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
									TextColor(u.AccentText).SingleLine()
							})
						})
					} else {
						ui.Box(c).Size(0, 0)
					}

					if ns.showLabel {
						ui.Row(c).FillWidth().Padding(6, 0, 4, 0).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.TextInput(c, &ns.Label).Grow(1).Height(28).FontSize(fonts.Scale(fonts.SizeCaption)).
								Placeholder(i18n.T("gotta.daemon.label_hint")).Radius(7).
								Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
								OnSubmit(func() {
									if !ns.launching {
										ns.submitLaunch(sel, agentID)
									}
								})
						})
					} else {
						ui.Box(c).Size(0, 0)
					}
				})

				// 3. Focused Prompt & Launch Card
				ui.Column(c).FillWidth().Radius(10).Background(theme.ComposerBg(u)).
					Border(1, theme.ComposerBorder(u)).Padding(10, 14, 10, 14).Gap(8).Children(func() {
					promptHint := i18n.T("gotta.newsession.prompt_agent")
					if agentID == "" {
						promptHint = i18n.T("gotta.newsession.prompt_shell")
					}
					promptLines := strings.Count(ns.Prompt, "\n") + 1
					promptH := float32(min(max(promptLines*20+16, 48), 132))
					inp := ui.TextArea(c, &ns.Prompt).FillWidth().MinHeight(48).Height(promptH).
						FontSize(fonts.Scale(fonts.SizeItem)).
						Placeholder(promptHint).Background(ui.Transparent).Border(0, ui.Transparent).
						OnTextKey(func(k ui.TextKey) bool {
							if ns.promptComposing {
								return false
							}
							if k.Key == ui.KeyEscape && k.Mods == 0 {
								ns.closeOrBack()
								return true
							}
							if k.Key == ui.KeyEnter && k.Mods == 0 {
								if !ns.launching {
									ns.Prompt = k.Text()
									ns.submitLaunch(sel, agentID)
									k.SetText(ns.Prompt)
								}
								return true
							}
							return false
						})
					ns.promptComposing = inp.Composing()
					if ns.wantFocus {
						inp.Focus()
						ns.wantFocus = false
					}

					if ns.worktreeErr != "" {
						ui.Row(c).FillWidth().Padding(6, 8).Radius(6).
							Background(theme.StatusError(u).Alpha(0.12)).Children(func() {
							ui.Text(c, ns.worktreeErr).FontSize(fonts.Scale(fonts.SizeBadge)).
								TextColor(theme.StatusError(u)).Wrap()
						})
					} else {
						ui.Box(c).Size(0, 0)
					}

					// Build concise live summary without duplicating interactive button labels.
					summaryParts := []string{}
					effectiveCwd := ns.Cwd
					if ns.browsingDir && strings.TrimSpace(ns.browseDir) != "" {
						effectiveCwd = strings.TrimSpace(ns.browseDir)
					}
					if d := shortHeaderPath(effectiveCwd); d != "" {
						summaryParts = append(summaryParts, d)
					}
					if agentID == "" {
						summaryParts = append(summaryParts, "Shell")
					} else {
						aName := agentID
						if curAgent != nil {
							aName = curAgent.Preset.Name
						} else if hasPreset {
							aName = curPreset.Name
						}
						if hasPreset && curPreset.SupportsStructured() {
							if ns.UseCLI {
								summaryParts = append(summaryParts, aName+" (raw)")
							} else {
								summaryParts = append(summaryParts, aName+" ("+curPreset.ProtocolBadge()+")")
							}
						} else {
							summaryParts = append(summaryParts, aName)
						}
						if caps.permission && ns.Yolo {
							summaryParts = append(summaryParts, "YOLO")
						}
						if ns.Worktree && sel.Kind == agentcli.EnvLocal {
							summaryParts = append(summaryParts, "worktree")
						}
					}
					summaryTxt := strings.Join(summaryParts, " · ")

					ui.Row(c).FillWidth().Height(30).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, summaryTxt).FontSize(fonts.Scale(fonts.SizeBadge)).
							TextColor(u.TextMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")

						// Resume session icon button
						if agentID != "" {
							resTip := i18n.T("gotta.composer.resume")
							resBtn := ui.Row(c).Size(28, 28).Radius(theme.CurrentStyle().ControlRadius).
								Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
								Tooltip(resTip).Label(resTip)
							resFg := u.TextMuted
							if resBtn.Hovered() {
								resBtn = resBtn.Background(theme.PillHover(u))
								resFg = u.Text
							}
							resBtn.PopoverMenuButton(func(m *ui.Menu) {
								if m.Item(i18n.T("gotta.composer.continue_latest")).Chosen() {
									ns.submitLaunchWithOpts(sel, agentID, "", true)
								}
								m.Separator()
								saved := agentproto.DefaultHistory().ListResumableInScope(agentID, sel.ID, ns.Cwd, "", true, 12)
								if len(saved) == 0 {
									m.Item(i18n.T("gotta.composer.no_sessions_dir")).Disabled(true)
								} else {
									for _, ss := range saved {
										ss := ss
										lbl := ss.Title
										if lbl == "" {
											lbl = ss.SessionID
										}
										if ss.Model != "" {
											lbl += "  ·  " + ss.Model
										}
										if m.Item(lbl).Chosen() {
											ns.submitLaunchWithOpts(sel, agentID, ss.ResumeToken(), false)
										}
									}
								}
								allSaved := agentproto.DefaultHistory().ListResumableInScope(agentID, sel.ID, ns.Cwd, "", false, 15)
								if len(allSaved) > len(saved) {
									m.Separator()
									m.Submenu(i18n.T("gotta.composer.all_dirs"), func(sm *ui.Menu) {
										for _, ss := range allSaved {
											ss := ss
											lbl := ss.Title
											if lbl == "" {
												lbl = ss.SessionID
											}
											if dir := shortHeaderPath(ss.Cwd); dir != "" {
												lbl += "  ·  " + dir
											}
											if sm.Item(lbl).Chosen() {
												ns.submitLaunchWithOpts(sel, agentID, ss.ResumeToken(), false)
											}
										}
									})
								}
							}).Children(func() {
								ui.Icon(c, icons.History).Size(13, 13).TextColor(resFg)
							})
						} else {
							ui.Box(c).Size(0, 0)
						}

						// Primary Launch Icon Button (matches circular Send button in AgentSessionPane)
						startLbl := i18n.T("gotta.newsession.start")
						startTip := startLbl + " (Enter)"
						if ns.launching {
							startTip = i18n.T("gotta.proto.starting")
						}
						goBtn := ui.Row(c).Size(30, 30).Radius(15).
							Background(u.Accent).Justify(ui.Center).AlignItems(ui.Center).
							Cursor(ui.CursorPointer).Shrink(0).Tooltip(startTip).Label(startLbl)
						if goBtn.Hovered() && !ns.launching {
							goBtn = goBtn.Background(u.Accent.Alpha(0.88))
						}
						goBtn.OnClick(func() {
							if !ns.launching {
								ns.submitLaunch(sel, agentID)
							}
						}).Children(func() {
							if ns.launching {
								ui.Spinner(c).Size(13, 13).TextColor(u.AccentText)
							} else {
								ui.Icon(c, icons.ArrowUp).Size(15, 15).TextColor(u.AccentText)
							}
						})
					})
				})
			})
		})
	})
}

func (ns *NewSessionPane) renderUnifiedDirPicker(c *ui.Context, u *ui.Theme, sel envTarget) {
	w := ns.W
	st := theme.CurrentStyle()
	curBrowse := ns.browseDir
	if curBrowse == "" {
		curBrowse = ns.Cwd
	}
	canBack := len(ns.dirBack) > 0 && !ns.browseLoading && !ns.browseBusy
	canFwd := len(ns.dirForward) > 0 && !ns.browseLoading && !ns.browseBusy
	canUp := canGoParentDir(curBrowse, sel.Kind) && !ns.browseLoading && !ns.browseBusy
	crumbs := dirBreadcrumbs(curBrowse, sel.Kind)
	homePath := ns.dirHomePath(sel)

	// Collect sidebar Places: Home, local drives (Windows), and saved/recent projects on this machine.
	_, allProjects := w.sidebarProjects("")
	quickDirs, _ := w.suggestedCwdForTarget(sel.ID)
	type placeItem struct {
		label string
		dir   string
		icon  *ui.SVG
	}
	var places []placeItem
	seenPlace := map[string]bool{}
	normKey := func(d string) string {
		if sel.Kind == agentcli.EnvLocal {
			return strings.ToLower(filepath.Clean(d))
		}
		return strings.TrimRight(d, "/")
	}
	addPlace := func(label, dir string, ic *ui.SVG) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			return
		}
		k := normKey(dir)
		if seenPlace[k] {
			return
		}
		seenPlace[k] = true
		if label == "" {
			label = shortHeaderPath(dir)
		}
		places = append(places, placeItem{label: label, dir: dir, icon: ic})
	}
	addPlace(i18n.T("gotta.newsession.browse_home"), homePath, icons.FolderOpen)
	if sel.Kind == agentcli.EnvLocal {
		for _, drv := range localPlaceDrives(homePath, allProjects) {
			addPlace(drv, drv, icons.Monitor)
		}
	}
	for _, p := range allProjects {
		if p.targetID == sel.ID && len(places) < 12 {
			addPlace(p.name, p.dir, icons.ProjectFolder)
		}
	}
	for _, qd := range quickDirs {
		if len(places) < 12 {
			addPlace("", qd, icons.ProjectFolder)
		}
	}

	filtered := ns.filterBrowseEntries(ns.dirQuery)
	targetCommitDir := curBrowse
	if ns.dirSelected != "" {
		found := false
		for _, n := range filtered {
			if n == ns.dirSelected {
				found = true
				break
			}
		}
		if found {
			targetCommitDir = joinDirFor(curBrowse, ns.dirSelected, sel.Kind)
		}
	}

	iconBtn := func(ic *ui.SVG, tip string, enabled, active bool, onClick func()) {
		btn := ui.Row(c).Size(26, 26).Radius(5).
			Justify(ui.Center).AlignItems(ui.Center).Shrink(0).
			Tooltip(tip).Label(tip)
		fg := u.TextMuted.Alpha(0.32)
		if active {
			btn = btn.Background(theme.PillActive(u))
			fg = u.Accent
		}
		if enabled {
			btn = btn.Cursor(ui.CursorPointer)
			if !active {
				fg = u.TextMuted
				if btn.Hovered() {
					btn = btn.Background(theme.PillHover(u))
					fg = u.Text
				}
			}
		}
		btn.OnClick(func() {
			if enabled && onClick != nil {
				onClick()
			}
		}).Children(func() {
			ui.Icon(c, ic).Size(12, 12).TextColor(fg)
		})
	}

	bodyH := float32(236)
	if ns.embedPicker {
		bodyH = 330
	}

	outer := ui.Column(c).FillWidth().Gap(8)
	if !ns.embedPicker {
		outer = outer.Padding(8, 10).Radius(9).Background(theme.InputBg(u)).Border(1, theme.CardBorder(u))
	}
	outer.Children(func() {
		// 1. Standard Toolbar: [←] [→] [↑] [Breadcrumb / Editable Path] [Filter…] [+] [.*] [↻] [OS]
		ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
			iconBtn(icons.ChevStart, i18n.T("gotta.newsession.browse_back"), canBack, false, func() {
				ns.dirGoBack(sel)
			})
			iconBtn(icons.ChevEnd, i18n.T("gotta.newsession.browse_forward"), canFwd, false, func() {
				ns.dirGoForward(sel)
			})
			iconBtn(icons.ArrowUp, i18n.T("gotta.newsession.browse_up"), canUp, false, func() {
				ns.navigateDir(sel, parentDirFor(curBrowse, sel.Kind), true)
			})

			// Address / Breadcrumb bar (click empty area to edit path; Enter navigates, never mkdir)
			if ns.dirEditPath {
				ui.Row(c).Grow(1).MinWidth(100).Height(28).Padding(0, 8).Gap(6).Radius(6).
					Background(theme.InputBg(u)).Border(1, u.Accent.Alpha(0.8)).AlignItems(ui.Center).Children(func() {
					inp := ui.TextInput(c, &ns.dirPathBuf).Grow(1).Height(22).
						Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
						OnSubmit(func() {
							p := strings.TrimSpace(ns.dirPathBuf)
							if p != "" {
								ns.navigateDir(sel, p, true)
							} else {
								ns.dirEditPath = false
								w.changed()
							}
						}).
						OnTextKey(func(k ui.TextKey) bool {
							if k.Key == ui.KeyEscape && k.Mods == 0 {
								ns.dirEditPath = false
								ns.dirPathBuf = ""
								w.changed()
								return true
							}
							return false
						}).
						Background(ui.Transparent).Border(0, ui.Transparent)
					if ns.dirWantPath {
						inp.Focus()
						ns.dirWantPath = false
					}
					clr := ui.Row(c).Size(18, 18).Radius(4).Justify(ui.Center).AlignItems(ui.Center).
						Cursor(ui.CursorPointer).Shrink(0)
					if clr.Hovered() {
						clr = clr.Background(theme.PillHover(u))
					}
					clr.OnClick(func() {
						ns.dirEditPath = false
						ns.dirPathBuf = ""
						w.changed()
					}).Children(func() {
						ui.Icon(c, icons.Close).Size(10, 10).TextColor(u.TextMuted)
					})
				})
			} else {
				addrBar := ui.Row(c).Grow(1).MinWidth(100).Height(28).Padding(0, 6).Gap(1).Radius(6).
					Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
					AlignItems(ui.Center).Cursor(ui.CursorText).Clip().
					Tooltip(i18n.T("gotta.newsession.browse_edit_path"))
				addrBar.Children(func() {
					if len(crumbs) == 0 {
						ui.Text(c, curBrowse).FontSize(fonts.Scale(fonts.SizeBadge)).
							FontWeight(500).TextColor(u.Text).SingleLine().Ellipsis("…").Grow(1)
					} else {
						for i, cr := range crumbs {
							cr := cr
							isLast := i == len(crumbs)-1
							if i > 0 && crumbs[i-1].label != "/" && !strings.HasSuffix(crumbs[i-1].label, `\`) {
								ui.Text(c, "›").FontSize(fonts.Scale(fonts.SizeBadge)).
									TextColor(u.TextMuted.Alpha(0.45)).SingleLine().Shrink(0).Padding(0, 1)
							}
							if !cr.clickable || isLast {
								fg := u.TextMuted
								wt := 400
								if isLast {
									fg = u.Text
									wt = 600
								}
								ui.Text(c, cr.label).Padding(2, 3).FontSize(fonts.Scale(fonts.SizeBadge)).
									FontWeight(wt).TextColor(fg).SingleLine().Shrink(0)
							} else {
								cb := ui.Row(c).Padding(2, 4).Radius(4).AlignItems(ui.Center).
									Cursor(ui.CursorPointer).Shrink(0)
								fg := u.TextMuted
								if cb.Hovered() {
									cb = cb.Background(theme.PillHover(u))
									fg = u.Text
								}
								cb.OnClick(func() {
									if !ns.browseLoading && !ns.browseBusy {
										ns.navigateDir(sel, cr.path, true)
									}
								}).Children(func() {
									ui.Text(c, cr.label).FontSize(fonts.Scale(fonts.SizeBadge)).
										FontWeight(500).TextColor(fg).SingleLine()
								})
							}
						}
						// Trailing click area switches to editable absolute path mode.
						ui.Box(c).Grow(1).FillHeight().MinWidth(18).Cursor(ui.CursorText).OnClick(func() {
							ns.dirEditPath = true
							ns.dirPathBuf = curBrowse
							ns.dirWantPath = true
							w.changed()
						})
					}
				})
			}

			// Dedicated Filter input (strictly filters list, NEVER creates folders)
			ui.Row(c).Width(136).Height(28).Padding(0, 7).Gap(5).Radius(6).
				Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
				AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Icon(c, icons.Search).Size(11, 11).TextColor(u.TextMuted).Shrink(0)
				finp := ui.TextInput(c, &ns.dirQuery).Grow(1).Height(22).
					FontSize(fonts.Scale(fonts.SizeBadge)).
					Placeholder(i18n.T("gotta.newsession.browse_filter")).
					Background(ui.Transparent).Border(0, ui.Transparent).
					OnChange(func() {
						ns.dirSelected = ""
					}).
					OnTextKey(func(k ui.TextKey) bool {
						if k.Key == ui.KeyEscape && k.Mods == 0 {
							ns.closeOrBack()
							return true
						}
						return false
					})
				if ns.wantDirFocus {
					finp.Focus()
					ns.wantDirFocus = false
				}
				if ns.dirQuery != "" {
					clr := ui.Row(c).Size(16, 16).Radius(4).Justify(ui.Center).AlignItems(ui.Center).
						Cursor(ui.CursorPointer).Shrink(0)
					if clr.Hovered() {
						clr = clr.Background(theme.PillHover(u))
					}
					clr.OnClick(func() {
						ns.dirQuery = ""
						ns.dirSelected = ""
						w.changed()
					}).Children(func() {
						ui.Icon(c, icons.Close).Size(9, 9).TextColor(u.TextMuted)
					})
				} else {
					ui.Box(c).Size(0, 0)
				}
			})

			// New Folder button (explicit creation only)
			iconBtn(icons.Plus, i18n.T("gotta.newsession.browse_mkdir_btn"), !ns.browseBusy && !ns.browseLoading, ns.dirCreating, func() {
				ns.dirCreating = !ns.dirCreating
				ns.dirNewName = ""
				ns.dirErr = ""
				if ns.dirCreating {
					ns.dirWantNew = true
				}
				w.changed()
			})

			// Hidden dotfiles toggle (.*)
			hidTip := i18n.T("gotta.newsession.browse_hidden")
			hidBtn := ui.Row(c).Size(26, 26).Radius(5).
				Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
				Tooltip(hidTip).Label(hidTip)
			hidFg := u.TextMuted
			if ns.dirShowHidden {
				hidBtn = hidBtn.Background(theme.PillActive(u))
				hidFg = u.Accent
			} else if hidBtn.Hovered() {
				hidBtn = hidBtn.Background(theme.PillHover(u))
				hidFg = u.Text
			}
			hidBtn.OnClick(func() {
				ns.dirShowHidden = !ns.dirShowHidden
				w.changed()
			}).Children(func() {
				ui.Text(c, ".*").Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
					FontWeight(600).TextColor(hidFg).SingleLine()
			})

			iconBtn(icons.Refresh, i18n.T("gotta.env.refresh"), !ns.browseLoading && !ns.browseBusy, false, func() {
				ns.loadDirEntries(sel, curBrowse)
			})
			if sel.Kind == agentcli.EnvLocal {
				iconBtn(icons.FolderOpen, i18n.T("gotta.newsession.browse_os_dialog"), true, false, func() {
					ns.pickLocalFolder()
				})
			} else {
				ui.Box(c).Size(0, 0)
			}
		})

		if ns.dirErr != "" {
			ui.Text(c, ns.dirErr).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
				TextColor(theme.StatusError(u)).Wrap().Padding(0, 4)
		}

		// 2. Standard Split Body: Left Places rail + Right Folder List
		ui.Row(c).FillWidth().Height(bodyH).Radius(8).
			Background(u.Surface).Border(1, theme.CardBorder(u)).Clip().Children(func() {

			// Left rail: Places (Home, drives, saved/recent projects)
			ui.Scroll(c).TrackScroll(&ns.placesScroll).Width(156).FillHeight().Shrink(0).
				Background(theme.ChromeBg(u)).Children(func() {
				ui.Column(c).FillWidth().Padding(8, 6).Gap(2).Children(func() {
					ui.Text(c, i18n.T("gotta.newsession.browse_places")).Padding(2, 8, 4, 8).
						FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).
						TextColor(u.TextMuted.Alpha(0.75)).SingleLine()
					curKey := normKey(curBrowse)
					for _, pl := range places {
						pl := pl
						active := normKey(pl.dir) == curKey
						pr := ui.Row(c).FillWidth().Height(28).Padding(0, 8).Gap(6).
							Radius(5).AlignItems(ui.Center).Cursor(ui.CursorPointer).Tooltip(pl.dir)
						fg := u.TextMuted
						icFg := u.TextMuted.Alpha(0.85)
						if active {
							pr = pr.Background(theme.PillActive(u))
							fg = u.Text
							icFg = u.Accent
						} else if pr.Hovered() {
							pr = pr.Background(theme.PillHover(u))
							fg = u.Text
						}
						pr.OnClick(func() {
							if !ns.browseBusy {
								ns.navigateDir(sel, pl.dir, true)
							}
						}).Children(func() {
							ui.Icon(c, pl.icon).Size(12, 12).TextColor(icFg).Shrink(0)
							ui.Text(c, pl.label).FontSize(fonts.Scale(fonts.SizeBadge)).
								FontWeight(500).TextColor(fg).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						})
					}
				})
			})

			ui.Box(c).Width(1).FillHeight().Background(theme.ChromeDivider(u)).Shrink(0)

			// Right pane: Folder list (single-click select, double-click or › enter)
			openCurMenu := func(m *ui.Menu) {
				if m.Item(i18n.T("gotta.newsession.browse_mkdir_btn") + "…").Chosen() && !ns.browseBusy {
					ns.dirCreating = true
					ns.dirNewName = ""
					ns.dirErr = ""
					ns.dirWantNew = true
					w.changed()
				}
				if m.Item(i18n.T("gotta.env.refresh")).Chosen() && !ns.browseLoading && !ns.browseBusy {
					ns.loadDirEntries(sel, curBrowse)
				}
				m.Separator()
				if !ns.embedPicker {
					if m.Item(i18n.T("gotta.newsession.browse_launch_here")).Chosen() && curBrowse != "" && !ns.browseBusy {
						ns.commitDirSelection(sel.ID, curBrowse)
						ns.submitLaunch(sel, ns.AgentID)
					}
				}
				if m.Item(i18n.T("gotta.newsession.browse_set_cwd")).Chosen() && curBrowse != "" && !ns.browseBusy {
					ns.commitDirSelection(sel.ID, curBrowse)
				}
				m.Separator()
				if m.Item(i18n.T("gotta.newsession.browse_copy_cur")).Chosen() && curBrowse != "" {
					w.svc.WriteClipboard(curBrowse)
				}
				if sel.Kind == agentcli.EnvLocal && curBrowse != "" {
					if m.Item(i18n.T("gotta.newsession.browse_reveal")).Chosen() {
						reveal(curBrowse)
					}
				}
			}

			ui.Scroll(c).TrackScroll(&ns.browseScroll).Grow(1).MinWidth(0).FillHeight().
				ContextMenu(openCurMenu).Children(func() {
				ui.Column(c).FillWidth().Padding(6, 6).Gap(2).Children(func() {
					// Inline New Folder row (only when user clicked + New Folder)
					if ns.dirCreating {
						ui.Row(c).FillWidth().Height(30).Padding(0, 8).Gap(6).Radius(6).
							Background(theme.PillActive(u)).Border(1, theme.PillActiveBorder(u)).
							AlignItems(ui.Center).Children(func() {
							ui.Icon(c, icons.ProjectFolder).Size(13, 13).TextColor(u.Accent).Shrink(0)
							ninp := ui.TextInput(c, &ns.dirNewName).Grow(1).Height(22).
								FontSize(fonts.Scale(fonts.SizeBadge)).
								Placeholder(i18n.T("gotta.newsession.browse_mkdir_placeholder")).
								Background(ui.Transparent).Border(0, ui.Transparent).
								OnChange(func() {
									if ns.dirErr != "" {
										ns.dirErr = ""
									}
								}).
								OnSubmit(func() {
									name := strings.TrimSpace(ns.dirNewName)
									ns.dirCreating = false
									ns.dirNewName = ""
									ns.createDirIn(sel, curBrowse, name, true)
								}).
								OnTextKey(func(k ui.TextKey) bool {
									if k.Key == ui.KeyEscape && k.Mods == 0 {
										ns.dirCreating = false
										ns.dirNewName = ""
										ns.dirErr = ""
										w.changed()
										return true
									}
									return false
								})
							if ns.dirWantNew {
								ninp.Focus()
								ns.dirWantNew = false
							}
							okBtn := ui.Row(c).Size(20, 20).Radius(4).Justify(ui.Center).AlignItems(ui.Center).
								Cursor(ui.CursorPointer).Shrink(0)
							if okBtn.Hovered() {
								okBtn = okBtn.Background(u.Accent.Alpha(0.2))
							}
							okBtn.OnClick(func() {
								name := strings.TrimSpace(ns.dirNewName)
								ns.dirCreating = false
								ns.dirNewName = ""
								ns.createDirIn(sel, curBrowse, name, true)
							}).Children(func() {
								ui.Icon(c, icons.Check).Size(11, 11).TextColor(u.Accent)
							})
							noBtn := ui.Row(c).Size(20, 20).Radius(4).Justify(ui.Center).AlignItems(ui.Center).
								Cursor(ui.CursorPointer).Shrink(0)
							if noBtn.Hovered() {
								noBtn = noBtn.Background(theme.PillHover(u))
							}
							noBtn.OnClick(func() {
								ns.dirCreating = false
								ns.dirNewName = ""
								ns.dirErr = ""
								w.changed()
							}).Children(func() {
								ui.Icon(c, icons.Close).Size(11, 11).TextColor(u.TextMuted)
							})
						})
					}

					if ns.browseLoading {
						ui.Row(c).FillWidth().Height(80).Gap(8).
							Justify(ui.Center).AlignItems(ui.Center).Children(func() {
							ui.Spinner(c).Size(14, 14).TextColor(u.Accent)
							ui.Text(c, i18n.T("gotta.newsession.browse_loading")).
								FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine()
						})
						return
					}
					if ns.browseErr != "" {
						ui.Row(c).FillWidth().Padding(10, 8).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Text(c, ns.browseErr).FontSize(fonts.Scale(fonts.SizeBadge)).
								TextColor(theme.StatusError(u)).Grow(1).MinWidth(0).Wrap()
							iconBtn(icons.Refresh, i18n.T("gotta.newsession.browse_retry"), true, false, func() {
								ns.loadDirEntries(sel, curBrowse)
							})
						})
						return
					}
					if len(filtered) == 0 {
						emptyMsg := i18n.T("gotta.newsession.browse_empty_hint")
						if strings.TrimSpace(ns.dirQuery) != "" {
							emptyMsg = i18n.T("gotta.newsession.browse_no_match")
						}
						ui.Row(c).FillWidth().Height(80).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
							ui.Text(c, emptyMsg).
								FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine()
						})
						return
					}
					for _, name := range filtered {
						name := name
						full := joinDirFor(curBrowse, name, sel.Kind)
						selected := ns.dirSelected == name
						row := ui.Row(c).FillWidth().Height(28).Padding(0, 6, 0, 8).Gap(6).
							Radius(5).AlignItems(ui.Center).Cursor(ui.CursorPointer)
						hov := row.Hovered()
						dbl := row.DoubleClicked()
						if selected {
							row = row.Background(theme.PillActive(u))
						} else if hov {
							row = row.Background(theme.PillHover(u))
						}
						if dbl && !ns.browseBusy {
							ns.navigateDir(sel, full, true)
						}
						row.ContextMenu(func(m *ui.Menu) {
							if m.Item(i18n.T("gotta.newsession.browse_open_dir")).Chosen() && !ns.browseBusy {
								ns.navigateDir(sel, full, true)
							}
							if !ns.embedPicker {
								if m.Item(i18n.T("gotta.newsession.browse_launch_here")).Chosen() && !ns.browseBusy {
									ns.commitDirSelection(sel.ID, full)
									ns.submitLaunch(sel, ns.AgentID)
								}
							}
							if m.Item(i18n.T("gotta.newsession.browse_set_cwd")).Chosen() && !ns.browseBusy {
								ns.commitDirSelection(sel.ID, full)
							}
							m.Separator()
							if m.Item(i18n.T("gotta.newsession.browse_mkdir_sub")).Chosen() && !ns.browseBusy {
								w.promptTextValue(
									i18n.T("gotta.newsession.browse_mkdir_btn"),
									"",
									i18n.T("gotta.newsession.browse_mkdir_placeholder"),
									i18n.T("gotta.newsession.browse_mkdir_btn"),
									func(val string) { ns.createDirIn(sel, full, val, true) },
								)
							}
							if m.Item(i18n.T("gotta.newsession.browse_rename")).Chosen() && !ns.browseBusy {
								w.promptTextValue(
									i18n.T("gotta.newsession.browse_rename_title"),
									name,
									i18n.T("gotta.newsession.browse_mkdir_placeholder"),
									i18n.T("gotta.newsession.browse_rename"),
									func(val string) { ns.renameDirEntry(sel, curBrowse, name, val) },
								)
							}
							if !isRootDirPath(full) {
								if m.Item(i18n.T("gotta.newsession.browse_delete")).Chosen() && !ns.browseBusy {
									w.ask = &confirmAsk{
										open:    true,
										title:   i18n.T("gotta.newsession.browse_delete"),
										message: i18n.T("gotta.newsession.browse_delete_msg", name),
										confirm: i18n.T("gotta.git.delete"),
										onYes:   func() { ns.deleteDirEntry(sel, curBrowse, full) },
									}
									w.changed()
								}
							}
							m.Separator()
							if m.Item(i18n.T("gotta.newsession.browse_copy_path")).Chosen() {
								w.svc.WriteClipboard(full)
							}
							if sel.Kind == agentcli.EnvLocal {
								if m.Item(i18n.T("gotta.newsession.browse_reveal")).Chosen() {
									reveal(full)
								}
							}
						}).Children(func() {
							hit := ui.Row(c).Grow(1).MinWidth(0).FillHeight().Gap(7).
								AlignItems(ui.Center).Cursor(ui.CursorPointer)
							hit.OnClick(func() {
								if !ns.browseBusy {
									ns.dirSelected = name
									w.changed()
								}
							}).Children(func() {
								icCol := u.Accent.Alpha(0.88)
								if strings.HasPrefix(name, ".") {
									icCol = u.TextMuted.Alpha(0.65)
								}
								ui.Icon(c, icons.ProjectFolder).Size(13, 13).TextColor(icCol).Shrink(0)
								ui.Text(c, name).FontSize(fonts.Scale(fonts.SizeBadge)).
									FontWeight(500).TextColor(u.Text).
									Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
							})
							// Quick enter chevron (always visible on selected/hover for single-click drilling)
							chevOp := float32(0)
							if selected || hov {
								chevOp = 1
							}
							enterBtn := ui.Row(c).Size(20, 20).Radius(4).Justify(ui.Center).AlignItems(ui.Center).
								Cursor(ui.CursorPointer).Shrink(0).Opacity(chevOp).
								Tooltip(i18n.T("gotta.newsession.browse_open_dir"))
							if enterBtn.Hovered() {
								enterBtn = enterBtn.Background(u.Text.Alpha(0.10))
							}
							enterBtn.OnClick(func() {
								if !ns.browseBusy {
									ns.navigateDir(sel, full, true)
								}
							}).Children(func() {
								ui.Icon(c, icons.ChevEnd).Size(10, 10).TextColor(u.TextMuted)
							})
						})
					}
				})
			})
		})

		// 3. Standard Action Footer (shown in dialog mode; inline NewSessionPane keeps Launch as primary CTA)
		if ns.embedPicker {
			ui.Row(c).FillWidth().Height(36).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, targetCommitDir).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
					TextColor(u.TextMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").Tooltip(targetCommitDir)

				cancelBtn := ui.Row(c).Height(30).Padding(0, 14).Radius(st.ControlRadius).
					Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
					Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
				if cancelBtn.Hovered() {
					cancelBtn = cancelBtn.Background(theme.PillHover(u))
				}
				cancelBtn.OnClick(func() {
					ns.browsingDir = false
					ns.dirCommitted = false
					ns.resetDirPickerState()
					w.changed()
				}).Children(func() {
					ui.Text(c, i18n.T("gotta.widget.cancel")).FontSize(fonts.Scale(fonts.SizeCaption)).
						FontWeight(500).TextColor(u.Text).SingleLine()
				})

				chooseBtn := ui.Row(c).Height(30).Padding(0, 16).Radius(st.ControlRadius).
					Background(u.Accent).Justify(ui.Center).AlignItems(ui.Center).
					Cursor(ui.CursorPointer).Shrink(0)
				if chooseBtn.Hovered() {
					chooseBtn = chooseBtn.Opacity(0.9)
				}
				chooseBtn.OnClick(func() {
					if targetCommitDir != "" && !ns.browseBusy {
						ns.commitDirSelection(sel.ID, targetCommitDir)
					}
				}).Children(func() {
					ui.Text(c, i18n.T("gotta.newsession.browse_choose")).FontSize(fonts.Scale(fonts.SizeCaption)).
						FontWeight(600).TextColor(u.AccentText).SingleLine()
				})
			})
		}
	})
}
