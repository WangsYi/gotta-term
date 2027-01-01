package workspace

import (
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
	"gotta/internal/shell"
	"gotta/internal/theme"
)

const (
	quickLaunchModeLaunch = "launch"
	quickLaunchModeBrowse = "browse"
)

type quickLaunchState struct {
	open           bool
	entered        bool
	mode           string // "launch" (default 2-panel project-first) | "browse" (inline folder browser)
	openedInBrowse bool
	targetID       string
	cwd            string
	splitOpen      bool
	splitTab       *Tab
	splitNode      *PaneNode
	splitDir       int
	splitSecond    bool
	worktree       bool

	projectQuery  string
	wantProjFocus bool
	projIdx       int
	projScroll    ui.ScrollState
	actionScroll  ui.ScrollState

	machineQuery  string
	wantMachFocus bool
	machineScroll ui.ScrollState
	picker        *NewSessionPane
}

type quickLaunchProject struct {
	targetID  string
	dir       string
	name      string
	envLabel  string
	isScratch bool
	isActive  bool
}

func (w *Workspace) newQuickLaunchPicker(targetID, cwd string) *NewSessionPane {
	sel := w.quickLaunchTarget(targetID)
	ns := NewNewSessionPane(w, targetID, cwd)
	ns.embedPicker = true
	ns.columnMode = true
	ns.dirCommitted = false
	ns.Cwd = cwd
	ns.openDirPicker(sel)
	return ns
}

func (w *Workspace) resolveInitialQuickLaunchTarget(targetID, cwd string) (string, string) {
	tID := strings.TrimSpace(targetID)
	dir := strings.TrimSpace(cwd)
	if tID == "" && dir == "" {
		hasLiveOrProj := len(w.projects) > 0
		if !hasLiveOrProj {
			for _, tb := range w.Tabs {
				if tb != nil && !isUtilityTab(tb) {
					hasLiveOrProj = true
					break
				}
			}
		}
		if hasLiveOrProj {
			if ft, fc := w.focusedEnvAndCwd(); fc != "" && fc != "." {
				tID, dir = ft, fc
			}
		}
	}
	if tID == "" {
		tID = "local"
	}
	if dir == "" || dir == "." {
		if tID == "local" {
			dir = ensureScratchProjectDir()
		} else {
			_, dir = w.suggestedCwdForTarget(tID)
			if dir == "" {
				dir = "~"
			}
		}
	}
	return tID, dir
}

// OpenNewSession opens the sleek 2-panel Project-First Quick Launch modal
// (Project -> Launch) anchored to the given project or the focused workspace
// project (defaulting to local ~/gotta-scratch).
func (w *Workspace) OpenNewSession(targetID, cwd string) {
	w.agentAsk = nil
	tID, dir := w.resolveInitialQuickLaunchTarget(targetID, cwd)
	w.quickLaunch = &quickLaunchState{
		open:          true,
		mode:          quickLaunchModeLaunch,
		targetID:      tID,
		cwd:           dir,
		splitDir:      DirH,
		splitSecond:   true,
		wantProjFocus: true,
	}
	w.ProbeEnvironment(tID)
	w.changed()
}

// OpenNewSessionSplit opens the Quick Launch modal targeting a split next to
// splitNode in splitTab using (dir, second).
func (w *Workspace) OpenNewSessionSplit(targetID, cwd string, splitTab *Tab, splitNode *PaneNode, dir int, second bool) {
	w.OpenNewSession(targetID, cwd)
	if ql := w.quickLaunch; ql != nil {
		ql.splitOpen = true
		ql.splitTab = splitTab
		ql.splitNode = splitNode
		ql.splitDir = dir
		ql.splitSecond = second
	}
}

// OpenNewSessionBrowse opens the Quick Launch modal directly inside its inline
// folder browser sub-mode so the user can add or pick a directory on targetID.
func (w *Workspace) OpenNewSessionBrowse(targetID string) {
	w.agentAsk = nil
	tID, dir := w.resolveInitialQuickLaunchTarget(targetID, "")
	ql := &quickLaunchState{
		open:           true,
		mode:           quickLaunchModeBrowse,
		openedInBrowse: true,
		targetID:       tID,
		cwd:            dir,
		wantMachFocus:  false,
	}
	ql.picker = w.newQuickLaunchPicker(tID, dir)
	w.quickLaunch = ql
	w.ProbeEnvironment(tID)
	w.changed()
}

// CloseNewSessionModal dismisses the floating Quick Launch modal.
func (w *Workspace) CloseNewSessionModal() {
	if w.quickLaunch == nil {
		return
	}
	w.quickLaunch.open = false
	w.quickLaunch.entered = false
	w.quickLaunch.projectQuery = ""
	w.quickLaunch.wantProjFocus = false
	w.quickLaunch.machineQuery = ""
	w.quickLaunch.wantMachFocus = false
	w.quickLaunch.picker = nil
	w.changed()
}

// OpenNewSessionReplacingEmpty ensures a blank startup window holds a live
// session in the default local scratch project and opens Quick Launch cleanly.
func (w *Workspace) OpenNewSessionReplacingEmpty() {
	dir := ensureScratchProjectDir()
	if len(w.Tabs) == 0 {
		_ = w.addTab(w.Shell, dir)
	} else if len(w.Tabs) == 1 && w.Tabs[0] != nil && w.Tabs[0].LeafCount() == 1 {
		if n := w.Tabs[0].Focused; n != nil && n.Leaf != nil {
			if _, isNS := n.Leaf.(*NewSessionPane); !isNS {
				if n.Leaf.CWD() == "" {
					w.Tabs[0].Focused.DaemonCwd = dir
				}
			}
		}
	}
	w.OpenNewSession("local", dir)
}

func (w *Workspace) quickLaunchAgents(targetID string) (installed []agentcli.DetectedAgent, catalog []agentcli.Preset) {
	defID := strings.ToLower(strings.TrimSpace(settings.Current().Values().DefaultAgent))
	dm := w.daemonMgrFor()
	if probe, ok := dm.envProbes[targetID]; ok {
		for _, ag := range probe.Agents {
			if ag.Installed {
				installed = append(installed, ag)
			}
		}
		if len(installed) > 0 {
			sort.SliceStable(installed, func(i, j int) bool {
				ai := strings.EqualFold(installed[i].Preset.ID, defID)
				aj := strings.EqualFold(installed[j].Preset.ID, defID)
				if ai != aj {
					return ai
				}
				return false
			})
			return installed, nil
		}
	}
	cat := append([]agentcli.Preset(nil), agentcli.Catalog()...)
	sort.SliceStable(cat, func(i, j int) bool {
		ai := strings.EqualFold(cat[i].ID, defID)
		aj := strings.EqualFold(cat[j].ID, defID)
		if ai != aj {
			return ai
		}
		return false
	})
	return nil, cat
}

func quickLaunchTargetFrom(targets []envTarget, targetID string) envTarget {
	for _, tgt := range targets {
		if tgt.ID == targetID {
			return tgt
		}
	}
	kind := agentcli.EnvLocal
	switch {
	case strings.HasPrefix(targetID, "wsl:"):
		kind = agentcli.EnvWSL
	case strings.HasPrefix(targetID, "ssh:"):
		kind = agentcli.EnvSSH
	}
	return envTarget{ID: targetID, Kind: kind, Name: shortProjectEnvLabel(targetID)}
}

func (w *Workspace) quickLaunchTarget(targetID string) envTarget {
	return quickLaunchTargetFrom(w.ListEnvTargets(), targetID)
}

func (w *Workspace) quickLaunchProjects(ql *quickLaunchState) []quickLaunchProject {
	_, allProjs := w.sidebarProjects("")
	var activeTarget, activeDir string
	if at := w.ActiveTab(); at != nil && !isUtilityTab(at) && tabPrimaryLeaf(at) != nil {
		activeTarget, activeDir = w.leafTargetAndDir(tabPrimaryLeaf(at))
	}
	seen := map[string]bool{}
	normKey := func(tID, dir string) string {
		if tID == "" {
			tID = "local"
		}
		d := strings.TrimSpace(dir)
		if tID == "local" {
			d = strings.ToLower(filepath.Clean(d))
		} else {
			d = strings.TrimRight(d, "/")
		}
		return tID + "\x00" + d
	}
	var out []quickLaunchProject
	add := func(tID, dir, name string, isScratch bool) {
		if tID == "" {
			tID = "local"
		}
		dir = strings.TrimSpace(dir)
		if dir == "" {
			return
		}
		k := normKey(tID, dir)
		if seen[k] {
			return
		}
		seen[k] = true
		if name == "" {
			name = projectDisplayName(tID, dir)
		}
		envLbl := ""
		if tID != "local" {
			envLbl = machineDisplayLabel(tID)
		}
		isActive := activeDir != "" && w.sameProject(activeTarget, activeDir, tID, dir)
		out = append(out, quickLaunchProject{
			targetID:  tID,
			dir:       dir,
			name:      name,
			envLabel:  envLbl,
			isScratch: isScratch,
			isActive:  isActive,
		})
	}

	// Ensure the currently selected non-scratch folder appears even before registration.
	if ql != nil && ql.cwd != "" && !isScratchProject(ql.targetID, ql.cwd) {
		found := false
		for _, p := range allProjs {
			if w.sameProject(p.targetID, p.dir, ql.targetID, ql.cwd) {
				found = true
				break
			}
		}
		if !found {
			add(ql.targetID, ql.cwd, projectDisplayName(ql.targetID, ql.cwd), false)
		}
	}

	// Active workspace project first, then other registered/open projects.
	for _, p := range allProjs {
		if isScratchProject(p.targetID, p.dir) {
			continue
		}
		if activeDir != "" && w.sameProject(activeTarget, activeDir, p.targetID, p.dir) {
			add(p.targetID, p.dir, p.name, false)
		}
	}
	for _, p := range allProjs {
		if isScratchProject(p.targetID, p.dir) {
			continue
		}
		add(p.targetID, p.dir, p.name, false)
	}
	// Always offer local Scratch in 1 click.
	add("local", scratchProjectDir(), i18n.T("gotta.project.scratch"), true)

	q := strings.ToLower(strings.TrimSpace(ql.projectQuery))
	if q == "" {
		return out
	}
	var filtered []quickLaunchProject
	for _, p := range out {
		hay := strings.ToLower(p.name + " " + p.dir + " " + p.targetID + " " + p.envLabel)
		if p.isScratch {
			hay += " scratch 临时 gotta-scratch"
		}
		if strings.Contains(hay, q) {
			filtered = append(filtered, p)
		}
	}
	return filtered
}

func (w *Workspace) quickLaunchSelectProject(ql *quickLaunchState, tID, dir string) {
	if tID == "" {
		tID = "local"
	}
	if ql.targetID == tID && ql.cwd == dir {
		return
	}
	ql.targetID = tID
	ql.cwd = dir
	if tID != "local" {
		ql.worktree = false
	}
	w.ProbeEnvironment(tID)
	w.changed()
}

func (w *Workspace) quickLaunchEnterBrowse(ql *quickLaunchState) {
	ql.mode = quickLaunchModeBrowse
	ql.picker = w.newQuickLaunchPicker(ql.targetID, ql.cwd)
	w.ProbeEnvironment(ql.targetID)
	w.changed()
}

func (w *Workspace) quickLaunchSelectMachine(ql *quickLaunchState, targetID string) {
	if targetID == ql.targetID && ql.picker != nil {
		return
	}
	ql.targetID = targetID
	if targetID == "local" {
		ql.cwd = ensureScratchProjectDir()
	} else {
		_, nextCwd := w.suggestedCwdForTarget(targetID)
		if nextCwd == "" {
			nextCwd = "~"
		}
		ql.cwd = nextCwd
	}
	ql.picker = w.newQuickLaunchPicker(targetID, ql.cwd)
	w.ProbeEnvironment(targetID)
	w.changed()
}

func (w *Workspace) quickLaunchCommitBrowse(ql *quickLaunchState, sel envTarget) {
	dir := strings.TrimSpace(ql.cwd)
	if ql.picker != nil {
		if d := strings.TrimSpace(ql.picker.activeTargetDir(sel)); d != "" {
			dir = d
		}
	}
	if dir == "" || dir == "." {
		if sel.ID == "local" {
			dir = ensureScratchProjectDir()
		} else {
			dir = "~"
		}
	}
	if !isScratchProject(sel.ID, dir) {
		w.AddProject(sel.ID, dir)
	}
	ql.targetID = sel.ID
	ql.cwd = dir
	if sel.ID != "local" {
		ql.worktree = false
	}
	ql.mode = quickLaunchModeLaunch
	ql.picker = nil
	ql.wantProjFocus = true
	w.ProbeEnvironment(sel.ID)
	w.changed()
}

func (w *Workspace) quickLaunchPickLocalDialog(ql *quickLaunchState) {
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:    w.Win,
			Title:     i18n.T("gotta.sidebar.add_local_project"),
			Directory: true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		picked := strings.TrimSpace(paths[0])
		if picked == "" {
			return
		}
		w.post(func() {
			if !isScratchProject("local", picked) {
				w.AddProject("local", picked)
			}
			if w.quickLaunch != nil && w.quickLaunch.open {
				w.quickLaunch.targetID = "local"
				w.quickLaunch.cwd = picked
				w.quickLaunch.mode = quickLaunchModeLaunch
				w.quickLaunch.picker = nil
				w.quickLaunch.projQueryReset()
				w.quickLaunch.wantProjFocus = true
				w.ProbeEnvironment("local")
				w.changed()
			}
		})
	}()
}

func (ql *quickLaunchState) projQueryReset() {
	ql.projectQuery = ""
	ql.projIdx = 0
}

func (w *Workspace) quickLaunchPlacement() string {
	if ql := w.quickLaunch; ql != nil && ql.splitOpen {
		targetTab := ql.splitTab
		if targetTab == nil {
			targetTab = w.ActiveTab()
		}
		if targetTab != nil && !isUtilityTab(targetTab) {
			return splitPlacement(ql.splitDir, ql.splitSecond)
		}
	}
	return "tab"
}

func (w *Workspace) launchQuickSession(req LaunchAgentRequest, useCLI, worktree bool) {
	dispatch := func(r LaunchAgentRequest) {
		if !useCLI && r.AgentID != "" {
			if pre, ok := agentcli.FindPreset(r.AgentID); ok && pre.SupportsStructured() {
				w.LaunchStructuredAgent(r)
				return
			}
		}
		w.LaunchAgent(r)
	}
	if worktree && req.TargetID == "local" && req.AgentID != "" {
		repoDir := resolveLocalAgentCwd(req.Cwd)
		workerName := req.Label
		if strings.TrimSpace(workerName) == "" {
			workerName = req.AgentID
		}
		stamp := fmt.Sprintf("ns-%d", time.Now().UnixNano()%1_000_000)
		go func() {
			wtPath, _, err := createWorktree(repoDir, stamp, workerName)
			w.post(func() {
				if err != nil {
					w.say(err.Error())
					return
				}
				req.Cwd = wtPath
				dispatch(req)
			})
		}()
		return
	}
	dispatch(req)
}

func (w *Workspace) quickLaunchActiveDir(ql *quickLaunchState, sel envTarget) string {
	if ql.mode == quickLaunchModeBrowse && ql.picker != nil {
		if d := strings.TrimSpace(ql.picker.activeTargetDir(sel)); d != "" {
			return d
		}
	}
	dir := strings.TrimSpace(ql.cwd)
	if dir == "" || dir == "." {
		if ql.targetID == "local" {
			return ensureScratchProjectDir()
		}
		return "~"
	}
	return dir
}

func (w *Workspace) quickLaunchCommit(ql *quickLaunchState, agentID string, useCLI bool) {
	sel := w.quickLaunchTarget(ql.targetID)
	dir := w.quickLaunchActiveDir(ql, sel)
	tID := ql.targetID
	wt := ql.worktree && tID == "local" && agentID != ""
	placement := w.quickLaunchPlacement()
	if dir != "" && tID != "" && !isScratchProject(tID, dir) {
		w.AddProject(tID, dir)
	}
	binPath := ""
	if agentID != "" {
		if probe, ok := w.daemonMgrFor().envProbes[tID]; ok {
			for _, ag := range probe.Agents {
				if ag.Preset.ID == agentID && ag.Installed {
					binPath = ag.Path
					break
				}
			}
		}
	}
	var splitTab *Tab
	var splitNode *PaneNode
	if ql.splitOpen {
		splitTab = ql.splitTab
		splitNode = ql.splitNode
	}
	w.CloseNewSessionModal()
	w.launchQuickSession(LaunchAgentRequest{
		TargetID:   tID,
		AgentID:    agentID,
		BinaryPath: binPath,
		Cwd:        dir,
		Placement:  placement,
		SplitTab:   splitTab,
		SplitNode:  splitNode,
	}, useCLI, wt)
}

func (w *Workspace) quickLaunchCommitShell(ql *quickLaunchState, shellID string) {
	sel := w.quickLaunchTarget(ql.targetID)
	dir := w.quickLaunchActiveDir(ql, sel)
	tID := ql.targetID
	if dir != "" && tID != "" && !isScratchProject(tID, dir) {
		w.AddProject(tID, dir)
	}
	placement := w.quickLaunchPlacement()
	split := placement != "tab"
	var splitTab *Tab
	var splitNode *PaneNode
	if ql.splitOpen {
		splitTab = ql.splitTab
		splitNode = ql.splitNode
	}
	w.CloseNewSessionModal()
	if tID == "local" && shellID != "" && !split {
		_ = w.AddTabShell(shellID, dir)
		return
	}
	w.launchQuickSession(LaunchAgentRequest{
		TargetID:  tID,
		AgentID:   "",
		Cwd:       dir,
		Placement: placement,
		SplitTab:  splitTab,
		SplitNode: splitNode,
	}, false, false)
}

func (w *Workspace) quickLaunchKeys(c *ui.Context) {
	ql := w.quickLaunch
	if ql == nil || !ql.open {
		return
	}
	c.OnWindowShortcut(0, ui.KeyEscape, func() {
		if ql.mode == quickLaunchModeBrowse {
			if ql.picker != nil && (ql.picker.dirCreating || ql.picker.dirEditPath || strings.TrimSpace(ql.picker.dirQuery) != "") {
				ql.picker.closeOrBack()
				return
			}
			if strings.TrimSpace(ql.machineQuery) != "" {
				ql.machineQuery = ""
				w.changed()
				return
			}
			if !ql.openedInBrowse {
				ql.mode = quickLaunchModeLaunch
				ql.picker = nil
				ql.wantProjFocus = true
				w.changed()
				return
			}
			w.CloseNewSessionModal()
			return
		}
		if strings.TrimSpace(ql.projectQuery) != "" {
			ql.projectQuery = ""
			ql.projIdx = 0
			w.changed()
			return
		}
		w.CloseNewSessionModal()
	})
	if ql.mode == quickLaunchModeLaunch {
		c.OnShortcut(0, ui.KeyDown, func() {
			projs := w.quickLaunchProjects(ql)
			if len(projs) == 0 {
				return
			}
			ql.projIdx = (ql.projIdx + 1) % len(projs)
			p := projs[ql.projIdx]
			w.quickLaunchSelectProject(ql, p.targetID, p.dir)
		})
		c.OnShortcut(0, ui.KeyUp, func() {
			projs := w.quickLaunchProjects(ql)
			if len(projs) == 0 {
				return
			}
			ql.projIdx = (ql.projIdx + len(projs) - 1) % len(projs)
			p := projs[ql.projIdx]
			w.quickLaunchSelectProject(ql, p.targetID, p.dir)
		})
		c.OnShortcut(0, ui.KeyEnter, func() {
			installed, _ := w.quickLaunchAgents(ql.targetID)
			if len(installed) > 0 {
				w.quickLaunchCommit(ql, installed[0].Preset.ID, false)
				return
			}
			w.quickLaunchCommit(ql, "", false)
		})
	}
}

// OpenQuickLaunchMachinesDemo focuses the machine search box inside browse mode for -tags scenes verification.
func (w *Workspace) OpenQuickLaunchMachinesDemo() {
	w.OpenNewSessionBrowse("ssh:dgx-head")
	if w.quickLaunch != nil {
		w.quickLaunch.machineQuery = "dgx"
		w.quickLaunch.wantMachFocus = true
	}
	w.changed()
}

// OpenQuickLaunchPickerDemo populates deterministic folder entries inside browse mode for -tags scenes verification.
func (w *Workspace) OpenQuickLaunchPickerDemo() {
	w.OpenNewSessionBrowse("ssh:dgx-head")
	ql := w.quickLaunch
	if ql == nil || ql.picker == nil {
		return
	}
	ql.openedInBrowse = false
	ql.picker.dirBack = []string{"/home/wangs"}
	ql.picker.dirSelected = "llm"
	ql.picker.OpenDirPickerForScene("/home/wangs/workspace", []string{".cache", ".config", "hg", "llm", "sm", "warp-go"}, "")
	ql.picker.wantDirFocus = false
	w.changed()
}

func shortAgeLabel(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t)
	if d < time.Minute {
		return "now"
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	if d < 24*time.Hour {
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	days := int(d.Hours() / 24)
	if days < 30 {
		return fmt.Sprintf("%dd", days)
	}
	return t.Format("01/02")
}

func (w *Workspace) quickLaunchProjectColumn(c *ui.Context, u *ui.Theme, st theme.Style, ql *quickLaunchState, projs []quickLaunchProject) {
	ui.Column(c).Width(236).FillHeight().Shrink(0).Background(theme.ChromeBg(u)).Children(func() {
		ui.Row(c).FillWidth().Padding(8, 8, 6, 8).Children(func() {
			ui.Row(c).FillWidth().Height(28).Padding(0, 8).Gap(6).Radius(st.ControlRadius).
				Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icons.Search).Size(12, 12).TextColor(u.TextMuted).Shrink(0)
				inp := ui.TextInput(c, &ql.projectQuery).Grow(1).Height(22).
					FontSize(fonts.Scale(fonts.SizeBadge)).
					Placeholder(i18n.T("gotta.quicklaunch.search_projects")).
					Background(ui.Transparent).Border(0, ui.Transparent).
					OnChange(func() {
						ql.projIdx = 0
					}).
					OnSubmit(func() {
						installed, _ := w.quickLaunchAgents(ql.targetID)
						if len(installed) > 0 {
							w.quickLaunchCommit(ql, installed[0].Preset.ID, false)
							return
						}
						w.quickLaunchCommit(ql, "", false)
					}).
					OnTextKey(func(k ui.TextKey) bool {
						if k.Mods != 0 {
							return false
						}
						switch k.Key {
						case ui.KeyDown:
							if len(projs) > 0 {
								ql.projIdx = (ql.projIdx + 1) % len(projs)
								p := projs[ql.projIdx]
								w.quickLaunchSelectProject(ql, p.targetID, p.dir)
							}
							return true
						case ui.KeyUp:
							if len(projs) > 0 {
								ql.projIdx = (ql.projIdx + len(projs) - 1) % len(projs)
								p := projs[ql.projIdx]
								w.quickLaunchSelectProject(ql, p.targetID, p.dir)
							}
							return true
						case ui.KeyEscape:
							if ql.projectQuery != "" {
								ql.projectQuery = ""
								ql.projIdx = 0
								w.changed()
								return true
							}
						}
						return false
					})
				if ql.wantProjFocus {
					inp.Focus()
					ql.wantProjFocus = false
				}
				if ql.projectQuery != "" {
					clr := ui.Row(c).Size(16, 16).Radius(4).Justify(ui.Center).AlignItems(ui.Center).
						Cursor(ui.CursorPointer).Shrink(0)
					if clr.Hovered() {
						clr = clr.Background(theme.PillHover(u))
					}
					clr.OnClick(func() {
						ql.projectQuery = ""
						ql.projIdx = 0
						ql.wantProjFocus = true
						w.changed()
					}).Children(func() {
						ui.Icon(c, icons.Close).Size(9, 9).TextColor(u.TextMuted)
					})
				} else {
					ui.Box(c).Size(0, 0)
				}
			})
		})

		ui.Scroll(c).TrackScroll(&ql.projScroll).FillWidth().Grow(1).Shrink(1).Children(func() {
			ui.Column(c).FillWidth().Padding(0, 7, 8, 7).Gap(2).Children(func() {
				if len(projs) == 0 {
					ui.Row(c).FillWidth().Height(52).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
						ui.Text(c, i18n.T("gotta.newsession.browse_no_match")).
							FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine()
					})
					return
				}
				for i, p := range projs {
					p := p
					idx := i
					selected := w.sameProject(ql.targetID, ql.cwd, p.targetID, p.dir) || (p.isScratch && isScratchProject(ql.targetID, ql.cwd))
					if selected {
						ql.projIdx = idx
					}
					row := ui.Row(c).FillWidth().Height(32).Padding(0, 8).Gap(7).
						Radius(st.ControlRadius).AlignItems(ui.Center).Cursor(ui.CursorPointer).Tooltip(p.dir)
					rowBg := ui.Transparent
					if selected {
						rowBg = theme.PillActive(u)
					} else if row.Hovered() {
						rowBg = theme.PillHover(u)
					}
					row = animHoverBg(row, "bg", rowBg)
					icCol := u.TextMuted.Alpha(0.85)
					nameCol := u.TextMuted
					wt := 500
					if selected {
						icCol = u.Accent
						nameCol = u.Text
						wt = 600
					} else if row.Hovered() {
						nameCol = u.Text
					}
					row.OnClick(func() {
						ql.projIdx = idx
						w.quickLaunchSelectProject(ql, p.targetID, p.dir)
					}).Children(func() {
						ui.Icon(c, icons.ProjectFolder).Size(13, 13).TextColor(icCol).Shrink(0)
						ui.Text(c, p.name).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(wt).
							TextColor(nameCol).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						if p.envLabel != "" {
							renderEnvBadge(c, u, p.envLabel)
						} else if p.isScratch {
							ui.Text(c, "~/gotta-scratch").Font(fonts.Family).
								FontSize(fonts.Scale(fonts.SizeBadge - 2)).
								TextColor(u.TextMuted.Alpha(0.62)).SingleLine().Shrink(0)
						} else {
							ui.Box(c).Size(0, 0)
						}
						if p.isActive {
							ui.Box(c).Size(5, 5).Radius(3).Background(u.Accent.Alpha(0.85)).Shrink(0)
						} else {
							ui.Box(c).Size(0, 0)
						}
					})
				}
			})
		})

		ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))
		ui.Row(c).FillWidth().Height(36).Padding(0, 7).Gap(4).AlignItems(ui.Center).Children(func() {
			browseBtn := ui.Row(c).Grow(1).MinWidth(0).Height(26).Padding(0, 8).Gap(6).
				Radius(st.ControlRadius).AlignItems(ui.Center).Cursor(ui.CursorPointer)
			if browseBtn.Hovered() {
				browseBtn = browseBtn.Background(theme.PillHover(u))
			}
			browseBtn.OnClick(func() {
				w.quickLaunchEnterBrowse(ql)
			}).Children(func() {
				ui.Icon(c, icons.Folder).Size(12, 12).TextColor(u.TextMuted).Shrink(0)
				ui.Text(c, i18n.T("gotta.quicklaunch.browse_folder")).
					FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).
					TextColor(u.TextMuted).SingleLine().Ellipsis("…")
			})

			pickTip := i18n.T("gotta.quicklaunch.pick_local")
			pickBtn := ui.Row(c).Size(26, 26).Radius(st.ControlRadius).
				Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
				Tooltip(pickTip).Label(pickTip)
			if pickBtn.Hovered() {
				pickBtn = pickBtn.Background(theme.PillHover(u))
			}
			pickBtn.OnClick(func() {
				w.quickLaunchPickLocalDialog(ql)
			}).Children(func() {
				ui.Icon(c, icons.FolderOpen).Size(12, 12).TextColor(u.TextMuted)
			})
		})
	})
}

func (w *Workspace) quickLaunchActionPanel(c *ui.Context, u *ui.Theme, st theme.Style, ql *quickLaunchState, sel envTarget, curDir string) {
	installed, fallback := w.quickLaunchAgents(ql.targetID)
	dm := w.daemonMgrFor()
	probing := dm.envProbing[ql.targetID]
	projName := projectDisplayName(ql.targetID, curDir)
	if isScratchProject(ql.targetID, curDir) {
		projName = i18n.T("gotta.project.scratch")
	}
	pathDisp := shortHeaderPath(curDir)
	if isScratchProject(ql.targetID, curDir) {
		pathDisp = "~/gotta-scratch"
	}
	recent := agentproto.DefaultHistory().ListResumableInScope("", ql.targetID, curDir, "", true, 4)

	ui.Column(c).Grow(1).MinWidth(0).FillHeight().Children(func() {
		// Selected project context header + icon-only options
		ui.Row(c).FillWidth().Height(36).Padding(0, 12).Gap(6).
			AlignItems(ui.Center).Background(u.Background).Children(func() {
			ui.Icon(c, machineIcon(ql.targetID)).Size(12, 12).TextColor(u.TextMuted).Shrink(0)
			ui.Text(c, projName).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(600).
				TextColor(u.Text).SingleLine().Shrink(0)
			ui.Text(c, pathDisp).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
				TextColor(u.TextMuted.Alpha(0.75)).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).
				Tooltip(curDir)

			if w.ActiveTab() != nil && !isUtilityTab(w.ActiveTab()) {
				splitTip := i18n.T("gotta.quicklaunch.split_open_tip")
				splitBtn := ui.Row(c).Size(24, 24).Radius(st.ControlRadius).
					Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
					Tooltip(splitTip).Label(splitTip)
				sFg := u.TextMuted
				if ql.splitOpen {
					splitBtn = splitBtn.Background(theme.PillActive(u))
					sFg = u.Accent
				} else if splitBtn.Hovered() {
					splitBtn = splitBtn.Background(theme.PillHover(u))
					sFg = u.Text
				}
				splitBtn.OnClick(func() {
					ql.splitOpen = !ql.splitOpen
					w.changed()
				}).Children(func() {
					ui.Icon(c, icons.PanelRight).Size(12, 12).TextColor(sFg)
				})
			} else {
				ui.Box(c).Size(0, 0)
			}

			if sel.Kind == agentcli.EnvLocal {
				wtTip := i18n.T("gotta.quicklaunch.worktree_tip")
				wtBtn := ui.Row(c).Size(24, 24).Radius(st.ControlRadius).
					Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
					Tooltip(wtTip).Label(wtTip)
				wtFg := u.TextMuted
				if ql.worktree {
					wtBtn = wtBtn.Background(theme.PillActive(u))
					wtFg = u.Accent
				} else if wtBtn.Hovered() {
					wtBtn = wtBtn.Background(theme.PillHover(u))
					wtFg = u.Text
				}
				wtBtn.OnClick(func() {
					ql.worktree = !ql.worktree
					w.changed()
				}).Children(func() {
					ui.Icon(c, icons.GitBranch).Size(12, 12).TextColor(wtFg)
				})
			} else {
				ui.Box(c).Size(0, 0)
			}

			hubTip := i18n.T("gotta.env.sidebar_hub")
			hubBtn := ui.Row(c).Size(24, 24).Radius(st.ControlRadius).
				Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
				Tooltip(hubTip).Label(hubTip)
			if hubBtn.Hovered() {
				hubBtn = hubBtn.Background(theme.PillHover(u))
			}
			hubBtn.OnClick(func() {
				tID := ql.targetID
				w.CloseNewSessionModal()
				w.OpenMachinesSettings(tID)
			}).Children(func() {
				ui.Icon(c, icons.Settings).Size(12, 12).TextColor(u.TextMuted)
			})
		})
		ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))

		ui.Scroll(c).TrackScroll(&ql.actionScroll).FillWidth().Grow(1).Shrink(1).Children(func() {
			ui.Column(c).FillWidth().Padding(10, 12, 12, 12).Gap(3).Children(func() {
				// Terminal row pinned first so it is always visible above the fold
				termRow := ui.Row(c).FillWidth().Height(36).Padding(0, 8, 0, 10).Gap(6).
					Radius(st.ControlRadius).AlignItems(ui.Center)
				termBg := ui.Transparent
				if termRow.Hovered() {
					termBg = theme.PillHover(u)
				}
				termRow = animHoverBg(termRow, "bg", termBg)
				shellHint := shortProjectEnvLabel(ql.targetID)
				if ql.targetID == "local" {
					shellHint = "Shell"
					for _, sh := range shell.Available() {
						if sh.ID == w.Shell {
							shellHint = sh.Name
							break
						}
					}
				}
				termRow.Children(func() {
					hit := ui.Row(c).Grow(1).MinWidth(0).FillHeight().Gap(9).
						AlignItems(ui.Center).Cursor(ui.CursorPointer)
					hit.OnClick(func() {
						w.quickLaunchCommit(ql, "", false)
					}).Children(func() {
						ui.Icon(c, icons.Terminal).Size(15, 15).TextColor(u.TextMuted).Shrink(0)
						ui.Text(c, i18n.T("gotta.quicklaunch.terminal")).FontSize(fonts.Scale(fonts.SizeCaption)).
							FontWeight(500).TextColor(u.Text).Grow(1).SingleLine()
						ui.Text(c, shellHint).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
							TextColor(u.TextMuted.Alpha(0.7)).SingleLine().Shrink(0)
					})
					if sel.Kind == agentcli.EnvLocal {
						if shs := shell.Available(); len(shs) > 1 {
							shBtn := ui.Row(c).Size(24, 24).Radius(st.ControlRadius).
								Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
								Tooltip(i18n.T("gotta.sidebar.new_shell"))
							if shBtn.Hovered() {
								shBtn = shBtn.Background(u.Text.Alpha(0.10))
							}
							shBtn.PopoverMenuButton(func(m *ui.Menu) {
								for _, sh := range shs {
									sh := sh
									if m.Item(sh.Name).Chosen() {
										w.quickLaunchCommitShell(ql, sh.ID)
									}
								}
							}).Children(func() {
								ui.Icon(c, icons.ChevDown).Size(11, 11).TextColor(u.TextMuted)
							})
						} else {
							ui.Box(c).Size(0, 0)
						}
					} else {
						ui.Box(c).Size(0, 0)
					}
				})

				ui.Box(c).FillWidth().Height(1).Margin(4, 6).Background(theme.ChromeDivider(u))

				// Subtle probing indicator when remote/local agents are still scanning
				if probing && len(installed) == 0 {
					ui.Row(c).FillWidth().Padding(0, 6, 4, 6).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Spinner(c).Size(11, 11).TextColor(u.Accent)
						ui.Text(c, i18n.T("gotta.env.probing")).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
							TextColor(u.TextMuted).SingleLine()
					})
				}

				renderAgentRow := func(pre agentcli.Preset, version string) {
					row := ui.Row(c).FillWidth().Height(36).Padding(0, 8, 0, 10).Gap(6).
						Radius(st.ControlRadius).AlignItems(ui.Center)
					rowBg := ui.Transparent
					if row.Hovered() {
						rowBg = theme.PillHover(u)
					}
					row = animHoverBg(row, "bg", rowBg)
					row.Children(func() {
						hit := ui.Row(c).Grow(1).MinWidth(0).FillHeight().Gap(9).
							AlignItems(ui.Center).Cursor(ui.CursorPointer)
						if version != "" {
							hit = hit.Tooltip(pre.Name + " " + version)
						}
						hit.OnClick(func() {
							w.quickLaunchCommit(ql, pre.ID, false)
						}).Children(func() {
							ui.Icon(c, icons.ForAgent(pre.ID)).Size(15, 15).
								TextColor(agentBrandColor(u, pre.ID)).Shrink(0)
							ui.Text(c, pre.Name).FontSize(fonts.Scale(fonts.SizeCaption)).
								FontWeight(500).TextColor(u.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
							if pre.SupportsStructured() {
								ui.Row(c).Height(17).Padding(0, 6).Radius(st.BadgeRadius).
									Background(theme.BadgeTeal(u)).AlignItems(ui.Center).Shrink(0).Children(func() {
									ui.Text(c, pre.ProtocolBadge()).FontSize(fonts.Scale(fonts.SizeBadge - 2)).
										FontWeight(600).TextColor(theme.BadgeTealText(u)).SingleLine()
								})
							} else if version != "" {
								ui.Text(c, version).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 2)).
									TextColor(u.TextMuted.Alpha(0.65)).SingleLine().Shrink(1).Ellipsis("…")
							}
						})
						if pre.SupportsStructured() {
							cliBtn := ui.Row(c).Size(24, 24).Radius(st.ControlRadius).
								Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
								Tooltip(i18n.T("gotta.quicklaunch.cli_mode")).
								Label(pre.Name + " CLI")
							cliFg := u.TextMuted.Alpha(0.75)
							if cliBtn.Hovered() {
								cliBtn = cliBtn.Background(u.Text.Alpha(0.10))
								cliFg = u.Text
							}
							cliBtn.OnClick(func() {
								w.quickLaunchCommit(ql, pre.ID, true)
							}).Children(func() {
								ui.Icon(c, icons.Terminal).Size(12, 12).TextColor(cliFg)
							})
						} else {
							ui.Box(c).Size(0, 0)
						}
					})
				}

				for _, ag := range installed {
					renderAgentRow(ag.Preset, ag.Version)
				}
				if len(installed) == 0 {
					for _, pre := range fallback {
						renderAgentRow(pre, "")
					}
				}

				// Inline recent sessions for the selected project
				if len(recent) > 0 {
					ui.Box(c).FillWidth().Height(1).Margin(6, 6, 4, 6).Background(theme.ChromeDivider(u))
					ui.Row(c).FillWidth().Padding(2, 10, 2, 10).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, icons.History).Size(11, 11).TextColor(u.TextMuted.Alpha(0.75)).Shrink(0)
						ui.Text(c, i18n.T("gotta.quicklaunch.recent_sessions")).
							FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).
							TextColor(u.TextMuted.Alpha(0.78)).SingleLine()
					})
					for _, ss := range recent {
						ss := ss
						lbl := strings.TrimSpace(ss.Title)
						if lbl == "" {
							lbl = ss.SessionID
						}
						age := shortAgeLabel(ss.UpdatedAt)
						rr := ui.Row(c).FillWidth().Height(30).Padding(0, 10).Gap(8).
							Radius(st.ControlRadius).AlignItems(ui.Center).Cursor(ui.CursorPointer).
							Tooltip(lbl)
						rBg := ui.Transparent
						if rr.Hovered() {
							rBg = theme.PillHover(u)
						}
						rr = animHoverBg(rr, "bg", rBg)
						rr.OnClick(func() {
							tID, dir, agID, tok, title := ql.targetID, curDir, ss.AgentID, ss.ResumeToken(), ss.Title
							placement := w.quickLaunchPlacement()
							w.CloseNewSessionModal()
							w.launchQuickSession(LaunchAgentRequest{
								TargetID:        tID,
								AgentID:         agID,
								Cwd:             dir,
								InitialTitle:    title,
								ResumeSessionID: tok,
								Placement:       placement,
							}, false, false)
						}).Children(func() {
							ui.Icon(c, icons.ForAgent(ss.AgentID)).Size(13, 13).
								TextColor(agentBrandColor(u, ss.AgentID)).Shrink(0)
							ui.Text(c, lbl).FontSize(fonts.Scale(fonts.SizeBadge)).
								TextColor(u.Text.Alpha(0.88)).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
							if age != "" {
								ui.Text(c, age).Font(fonts.Family).
									FontSize(fonts.Scale(fonts.SizeBadge - 2)).
									TextColor(u.TextMuted.Alpha(0.62)).SingleLine().Shrink(0)
							}
						})
					}
				}
			})
		})
	})
}

func (w *Workspace) quickLaunchMachineColumn(c *ui.Context, u *ui.Theme, st theme.Style, ql *quickLaunchState, targets []envTarget) {
	q := strings.ToLower(strings.TrimSpace(ql.machineQuery))

	ui.Column(c).Width(188).FillHeight().Shrink(0).Background(theme.ChromeBg(u)).Padding(8, 7).Gap(6).Children(func() {
		ui.Row(c).FillWidth().Height(26).Padding(0, 7).Gap(5).Radius(st.ControlRadius).
			Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.Search).Size(11, 11).TextColor(u.TextMuted).Shrink(0)
			inp := ui.TextInput(c, &ql.machineQuery).Grow(1).Height(20).
				FontSize(fonts.Scale(fonts.SizeBadge)).
				Placeholder(i18n.T("gotta.quicklaunch.search_machines")).
				Background(ui.Transparent).Border(0, ui.Transparent).
				OnTextKey(func(k ui.TextKey) bool {
					if k.Key == ui.KeyEscape && k.Mods == 0 && ql.machineQuery != "" {
						ql.machineQuery = ""
						w.changed()
						return true
					}
					return false
				})
			if ql.wantMachFocus {
				inp.Focus()
				ql.wantMachFocus = false
			}
			if ql.machineQuery != "" {
				clr := ui.Row(c).Size(16, 16).Radius(4).Justify(ui.Center).AlignItems(ui.Center).
					Cursor(ui.CursorPointer).Shrink(0)
				if clr.Hovered() {
					clr = clr.Background(theme.PillHover(u))
				}
				clr.OnClick(func() {
					ql.machineQuery = ""
					ql.wantMachFocus = true
					w.changed()
				}).Children(func() {
					ui.Icon(c, icons.Close).Size(9, 9).TextColor(u.TextMuted)
				})
			} else {
				ui.Box(c).Size(0, 0)
			}
		})

		ui.Scroll(c).TrackScroll(&ql.machineScroll).FillWidth().Grow(1).Shrink(1).Children(func() {
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				groups := []struct {
					kind  string
					label string
				}{
					{agentcli.EnvLocal, i18n.T("gotta.env.group_local")},
					{agentcli.EnvWSL, i18n.T("gotta.env.group_wsl")},
					{agentcli.EnvSSH, i18n.T("gotta.env.group_ssh")},
				}
				matchedAny := false
				for _, g := range groups {
					var rows []envTarget
					for _, tgt := range targets {
						if tgt.Kind != g.kind {
							continue
						}
						if q != "" && !strings.Contains(strings.ToLower(tgt.Name), q) && !strings.Contains(strings.ToLower(tgt.ID), q) {
							continue
						}
						rows = append(rows, tgt)
					}
					if len(rows) == 0 {
						continue
					}
					matchedAny = true
					ui.Text(c, g.label).Padding(6, 6, 2, 6).
						FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).
						TextColor(u.TextMuted.Alpha(0.75)).SingleLine()
					for _, tgt := range rows {
						tgt := tgt
						active := tgt.ID == ql.targetID
						row := ui.Row(c).FillWidth().Height(28).Padding(0, 7).Gap(6).
							Radius(st.ControlRadius).AlignItems(ui.Center).Cursor(ui.CursorPointer)
						rowBg := ui.Transparent
						if active {
							rowBg = theme.PillActive(u)
						} else if row.Hovered() {
							rowBg = theme.PillHover(u)
						}
						row = animHoverBg(row, "bg", rowBg)
						dot := u.TextMuted.Alpha(0.32)
						if tgt.Online {
							dot = theme.StatusDone(u)
						} else if tgt.Probing {
							dot = theme.StatusWorking(u)
						}
						row.OnClick(func() {
							w.quickLaunchSelectMachine(ql, tgt.ID)
						}).Children(func() {
							ui.Icon(c, machineIcon(tgt.ID)).Size(12, 12).TextColor(u.TextMuted).Shrink(0)
							nameCol := u.TextMuted
							if active {
								nameCol = u.Text
							}
							ui.Text(c, tgt.Name).FontSize(fonts.Scale(fonts.SizeBadge)).
								FontWeight(500).TextColor(nameCol).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
							ui.Box(c).Size(6, 6).Radius(3).Background(dot).Shrink(0)
						})
					}
				}
				if !matchedAny {
					ui.Row(c).FillWidth().Height(48).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
						ui.Text(c, i18n.T("gotta.quicklaunch.no_machines")).
							FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine()
					})
				}
			})
		})
	})
}

func (w *Workspace) quickLaunchOverlay(c *ui.Context, _ *theme.Theme) {
	ql := w.quickLaunch
	if ql == nil || !ql.open {
		return
	}
	u := c.Theme()
	st := theme.CurrentStyle()
	targets := w.ListEnvTargets()
	sel := quickLaunchTargetFrom(targets, ql.targetID)
	if ql.mode == quickLaunchModeBrowse && ql.picker == nil {
		ql.picker = w.newQuickLaunchPicker(ql.targetID, ql.cwd)
	}
	curDir := w.quickLaunchActiveDir(ql, sel)
	if ql.mode == quickLaunchModeLaunch {
		ql.cwd = curDir
	}
	machLbl := sel.Name
	if machLbl == "" {
		machLbl = i18n.T("gotta.env.local_name")
	}

	maxW := float32(700)
	cardH := float32(460)
	if ql.mode == quickLaunchModeBrowse {
		maxW = 760
		cardH = 500
	}

	ui.Overlay(c, func() {
		modalBackdrop(c, func() {
			ui.Box(c).Absolute().Top(0).Bottom(0).Left(0).Right(0).
				Background(ui.RGBA(0, 0, 0, modalScrimAlpha(0.36))).
				OnClick(func() { w.CloseNewSessionModal() })

			ui.Row(c).Absolute().Top(0).Bottom(0).Left(0).Right(0).
				Padding(48, 24).Justify(ui.Center).AlignItems(ui.Start).PassThrough().Children(func() {
				card := ui.Column(c).Grow(1).Shrink(1).MaxWidth(maxW).Height(cardH).
					Radius(st.ModalRadius).Background(u.Background).
					Shadow(0, 20, 52, 0, ui.RGBA(0, 0, 0, 0.50)).Clip()
				if st.ModalBorderW > 0 {
					card = card.Border(st.ModalBorderW, theme.CardBorder(u))
				}
				if !ql.entered {
					card.Jump("in", 0)
					ql.entered = true
				}
				v := card.AnimateTo("in", 1, animModal)
				card = card.Opacity(0.25 + 0.75*v).
					Translate(0, -8*(1-v)).
					Scale(0.97+0.03*v, 0.97+0.03*v).
					TransformOrigin(0.5, 0.5)

				card.OnClick(func() {}).Children(func() {
					// Top header bar
					ui.Row(c).FillWidth().Height(38).Padding(0, 10, 0, 12).Gap(8).
						AlignItems(ui.Center).Background(theme.ChromeBg(u)).Children(func() {
						if ql.mode == quickLaunchModeBrowse && !ql.openedInBrowse {
							backTip := i18n.T("gotta.quicklaunch.back")
							backBtn := ui.Row(c).Size(24, 24).Radius(st.ControlRadius).
								Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
								Tooltip(backTip).Label(backTip)
							if backBtn.Hovered() {
								backBtn = backBtn.Background(theme.PillHover(u))
							}
							backBtn.OnClick(func() {
								ql.mode = quickLaunchModeLaunch
								ql.picker = nil
								ql.wantProjFocus = true
								w.changed()
							}).Children(func() {
								ui.Icon(c, icons.ChevStart).Size(12, 12).TextColor(u.TextMuted)
							})
						} else {
							ui.Box(c).Size(0, 0)
						}
						headerTitle := i18n.T("gotta.quicklaunch.title")
						if ql.mode == quickLaunchModeBrowse {
							headerTitle = i18n.T("gotta.quicklaunch.browse_title")
						}
						ui.Text(c, headerTitle).
							FontSize(fonts.Scale(fonts.SizeBody - 1)).FontWeight(600).
							TextColor(u.Text).SingleLine().Shrink(0)
						if ql.mode == quickLaunchModeBrowse {
							targetSummary := machLbl + "  ·  " + shortHeaderPath(curDir)
							ui.Text(c, targetSummary).Font(fonts.Family).
								FontSize(fonts.Scale(fonts.SizeBadge - 1)).
								TextColor(u.TextMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).
								Tooltip(curDir)
						} else {
							ui.Spacer(c)
						}
						clsTip := i18n.T("gotta.widget.cancel")
						clsBtn := ui.Row(c).Size(26, 26).Radius(st.ControlRadius).
							Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
							Tooltip(clsTip).Label(clsTip)
						if clsBtn.Hovered() {
							clsBtn = clsBtn.Background(theme.PillHover(u))
						}
						clsBtn.OnClick(func() { w.CloseNewSessionModal() }).Children(func() {
							ui.Icon(c, icons.Close).Size(13, 13).TextColor(u.TextMuted)
						})
					})
					ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))

					if ql.mode == quickLaunchModeBrowse {
						ui.Row(c).FillWidth().Grow(1).Shrink(1).MinHeight(0).Children(func() {
							w.quickLaunchMachineColumn(c, u, st, ql, targets)
							ui.Box(c).Width(1).FillHeight().Background(theme.ChromeDivider(u)).Shrink(0)
							ui.Box(c).Grow(1).MinWidth(0).FillHeight().Children(func() {
								ql.picker.renderDirColumn(c, u, sel)
							})
						})
						ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))
						ui.Row(c).FillWidth().Height(42).Padding(0, 12).Gap(10).
							AlignItems(ui.Center).Background(theme.ChromeBg(u)).Children(func() {
							ui.Text(c, curDir).Font(fonts.Family).
								FontSize(fonts.Scale(fonts.SizeBadge - 1)).
								TextColor(u.TextMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").
								Tooltip(curDir)
							useBtn := ui.Row(c).Height(28).Padding(0, 14).Gap(6).Radius(st.ControlRadius).
								Background(u.Accent).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
							if useBtn.Hovered() {
								useBtn = useBtn.Background(u.Accent.Alpha(0.88))
							}
							useBtn.OnClick(func() {
								w.quickLaunchCommitBrowse(ql, sel)
							}).Children(func() {
								ui.Icon(c, icons.Check).Size(12, 12).TextColor(u.AccentText)
								ui.Text(c, i18n.T("gotta.quicklaunch.select_folder")).
									FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
									TextColor(u.AccentText).SingleLine()
							})
						})
					} else {
						projs := w.quickLaunchProjects(ql)
						ui.Row(c).FillWidth().Grow(1).Shrink(1).MinHeight(0).Children(func() {
							w.quickLaunchProjectColumn(c, u, st, ql, projs)
							ui.Box(c).Width(1).FillHeight().Background(theme.ChromeDivider(u)).Shrink(0)
							w.quickLaunchActionPanel(c, u, st, ql, sel, curDir)
						})
					}
				})
			})
		})
	})
}
