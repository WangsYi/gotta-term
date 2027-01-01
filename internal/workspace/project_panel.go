package workspace

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/filetree"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/lsp"
	"gotta/internal/project"
	"gotta/internal/termview"
	"gotta/internal/theme"
	"gotta/internal/vfs"
)

// Crisp Lucide Play icon for the Project Task Runner toolbar button.
var iconPlay = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><polygon points="6 3 20 12 6 21 6 3"/></svg>`))

// explorerProjectState holds per-explorer project analysis cache and inline
// project-wide search state. All mutations happen on the UI thread via w.post.
type explorerProjectState struct {
	analyzedKey string // targetID + "\x00" + root
	analyzing   bool
	analyzeSeq  uint64
	current     *project.Project

	targetsOpen     bool
	targetsAutoSet  string // project ID for which initial auto-expand ran
	loadingTarget   string // relative path currently being loaded into LSP

	searchOpen    bool
	searchQuery   string
	searchCase    bool
	searchRegex   bool
	searchWord    bool
	searchRunning bool
	searchSeq     uint64
	searchCancel  context.CancelFunc
	searchLastKey string
	searchErr     string
	searchResult  project.SearchResult
	searchFolded  map[string]bool
	searchHandle  ui.Handle
	searchFocus   bool
}

func (e *explorer) projState() *explorerProjectState {
	if e.proj == nil {
		e.proj = &explorerProjectState{
			searchFolded: map[string]bool{},
		}
	}
	if e.proj.searchFolded == nil {
		e.proj.searchFolded = map[string]bool{}
	}
	return e.proj
}

// targetID returns the canonical project TargetID ("local", "wsl:<distro>",
// or "ssh:<host>") for the explorer's currently mounted root.
func (e *explorer) targetID() string {
	if strings.HasPrefix(e.fsLabel, "ssh:") || strings.HasPrefix(e.fsLabel, "wsl:") {
		return e.fsLabel
	}
	if sh, ok := e.fsys.(*vfs.SSHFS); ok && sh.Host != "" {
		return "ssh:" + sh.Host
	}
	return project.TargetLocal
}

// Project returns the latest analyzed project for this explorer root (may be nil).
func (e *explorer) Project() *project.Project {
	if e == nil || e.proj == nil {
		return nil
	}
	return e.proj.current
}

// ProjectSearchOpen reports whether inline Project-Wide Search is visible.
func (e *explorer) ProjectSearchOpen() bool {
	return e != nil && e.proj != nil && e.proj.searchOpen
}

// ProjectSearchResult returns the latest inline Project-Wide Search result.
func (e *explorer) ProjectSearchResult() project.SearchResult {
	if e == nil || e.proj == nil {
		return project.SearchResult{}
	}
	return e.proj.searchResult
}

// SetProjectSearch sets inline project search visibility and query (tests/scenes).
func (e *explorer) SetProjectSearch(open bool, query string) {
	if e == nil {
		return
	}
	ps := e.projState()
	ps.searchOpen = open
	ps.searchQuery = query
	ps.searchLastKey = ""
	if open {
		ps.searchFocus = true
	}
	if e.ws != nil {
		e.ws.changed()
	}
}

// ActiveProject returns the currently active analyzed project (preferring the
// mounted explorer root, falling back to an enclosing registered project for
// the focused pane's cwd).
func (w *Workspace) ActiveProject() *project.Project {
	if w.explorer != nil && w.explorer.proj != nil && w.explorer.proj.current != nil {
		return w.explorer.proj.current
	}
	targetID, cwd := w.focusedEnvAndCwd()
	if cwd != "" {
		if p, ok := w.projectManager().FindByPath(targetID, cwd); ok {
			return p
		}
	}
	return nil
}

// ensureExplorerProject schedules off-thread ecosystem analysis via
// project.Manager.Open whenever the explorer's mounted root changes.
func (w *Workspace) ensureExplorerProject(e *explorer) {
	if e == nil || e.tree == nil || e.root == "" {
		return
	}
	ps := e.projState()
	targetID := e.targetID()
	root := e.root
	key := targetID + "\x00" + root
	if ps.analyzedKey == key {
		return
	}
	ps.analyzedKey = key
	ps.analyzeSeq++
	seq := ps.analyzeSeq
	ps.analyzing = true

	mgr := w.projectManager()
	if cached, ok := mgr.Get(project.ProjectID(targetID, root)); ok {
		ps.current = cached
	} else {
		ps.current = nil
	}

	fsys := e.fs()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		proj, err := mgr.Open(ctx, targetID, root, fsys)
		w.post(func() {
			if ps.analyzeSeq != seq {
				return
			}
			ps.analyzing = false
			if err == nil && proj != nil {
				ps.current = proj
			}
			w.changed()
		})
	}()
}

// RefreshActiveProject forces a fresh off-thread ecosystem re-analysis of the
// current explorer root (or focused directory).
func (w *Workspace) RefreshActiveProject() {
	e := w.explorerFor()
	if e == nil || e.root == "" {
		return
	}
	ps := e.projState()
	ps.analyzedKey = ""
	w.ensureExplorerProject(e)
	w.say(i18n.T("gotta.project.refreshed"))
	w.changed()
}

// OpenProjectSearch opens the Right Files drawer and activates inline
// Project-Wide Search.
func (w *Workspace) OpenProjectSearch() {
	w.rightPage = rightFiles
	w.rightOpen = true
	e := w.explorerFor()
	if e != nil {
		ps := e.projState()
		ps.searchOpen = true
		ps.searchFocus = true
	}
	w.changed()
}

// OpenProjectSearchIn opens the Files drawer rooted at (targetID, dir) with
// inline Project-Wide Search active.
func (w *Workspace) OpenProjectSearchIn(targetID, dir string) {
	w.OpenProjectInExplorer(targetID, dir)
	if e := w.explorer; e != nil {
		ps := e.projState()
		ps.searchOpen = true
		ps.searchFocus = true
	}
	w.changed()
}

// projectKindBadgeStyle returns a compact short label and accent tint for a
// project ecosystem badge (C#, Py, Go, Rs, or generic).
func projectKindBadgeStyle(u *ui.Theme, kind project.Kind) (tag string, bg, fg ui.Color) {
	switch kind {
	case project.KindCSharp:
		c := ui.Hex("#9B6BFF")
		if !u.Dark {
			c = ui.Hex("#6B3FD6")
		}
		return "C#", c.Alpha(0.18), c
	case project.KindPython:
		c := ui.Hex("#E5B53B")
		if !u.Dark {
			c = ui.Hex("#B37B00")
		}
		return "Py", c.Alpha(0.18), c
	case project.KindGo:
		c := ui.Hex("#29B6D8")
		if !u.Dark {
			c = ui.Hex("#0B7F9E")
		}
		return "Go", c.Alpha(0.18), c
	case project.KindRust:
		c := ui.Hex("#E07446")
		if !u.Dark {
			c = ui.Hex("#B84A1E")
		}
		return "Rs", c.Alpha(0.18), c
	default:
		return "", theme.PillHover(u), u.TextMuted
	}
}

// explorerProjectStrip renders the compact icon-first Project Header Strip
// inside the Right Files drawer: Project Identity Badge + Solution/Sub-project/
// Environment selector popover, Quick Task Runner Play button, and inline
// Project-Wide Search toggle button.
func (w *Workspace) explorerProjectStrip(c *ui.Context, u *ui.Theme, e *explorer) {
	if e == nil || e.tree == nil || e.root == "" {
		ui.Box(c).Size(0, 0)
		return
	}
	w.ensureExplorerProject(e)
	ps := e.projState()
	proj := ps.current

	ui.Row(c).FillWidth().Height(24).Padding(0, 8, 1, 8).Gap(4).AlignItems(ui.Center).Children(func() {
		// Left: Project Identity Badge + Sub-project / Solution / Env switcher popover
		selectorLabel := ""
		kindTag := ""
		badgeBg := theme.PillHover(u)
		badgeFg := u.TextMuted
		if proj != nil {
			kindTag, badgeBg, badgeFg = projectKindBadgeStyle(u, proj.Kind)
			selectorLabel = projectStripSummary(proj)
		}
		if selectorLabel == "" {
			selectorLabel = e.fs().Base(e.root)
		}

		selBtn := ui.Row(c).Grow(1).Shrink(1).MinWidth(0).Height(20).Padding(0, 5, 0, 3).Gap(5).
			Radius(5).AlignItems(ui.Center).Cursor(ui.CursorPointer).
			Tooltip(i18n.T("gotta.project.selector_tip"))
		selBg := ui.Transparent
		if selBtn.Hovered() {
			selBg = theme.PillHover(u)
		}
		animHoverBg(selBtn, "bg", selBg).PopoverMenuButton(func(m *ui.Menu) {
			w.explorerProjectMenu(m, e, proj)
		}).Children(func() {
			if kindTag != "" {
				ui.Row(c).Height(15).Padding(0, 5).Radius(4).Background(badgeBg).
					Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Text(c, kindTag).FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(700).
						TextColor(badgeFg).SingleLine()
				})
			} else {
				ui.Box(c).Size(0, 0)
			}
			ui.Text(c, selectorLabel).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(500).
				TextColor(u.TextMuted).SingleLine().Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
			ui.Icon(c, icons.ChevDown).Size(10, 10).TextColor(u.TextMuted.Alpha(0.7)).Shrink(0)
		})

		// Right-1: Project/Solution list toggle (shown when LSP is enabled and project has solutions or multiple sub-projects)
		targetCount := 0
		if lspFeatureEnabled && proj != nil {
			targetCount = len(proj.Solutions)
			if len(proj.SubProjects) > 1 {
				targetCount += len(proj.SubProjects)
			}
		}
		if lspFeatureEnabled && proj != nil && (len(proj.Solutions) > 0 || len(proj.SubProjects) > 1) {
			if ps.targetsAutoSet != proj.ID {
				ps.targetsAutoSet = proj.ID
				if proj.Kind == project.KindCSharp && (len(proj.Solutions) > 0 || len(proj.SubProjects) > 1) {
					ps.targetsOpen = true
				}
			}
			tBtn := ui.Row(c).Height(20).Padding(0, 4).Gap(3).Radius(5).Justify(ui.Center).AlignItems(ui.Center).
				Cursor(ui.CursorPointer).Shrink(0).Tooltip(i18n.T("gotta.project.targets_tip")).
				Label(i18n.T("gotta.project.targets_title"))
			tBg := ui.Transparent
			tFg := u.TextMuted
			if ps.targetsOpen {
				tBg = theme.PillActive(u)
				tFg = u.Accent
			} else if tBtn.Hovered() {
				tBg = theme.PillHover(u)
				tFg = u.Text
			}
			animHoverBg(tBtn, "bg", tBg).OnClick(func() {
				ps.targetsOpen = !ps.targetsOpen
				w.changed()
			}).Children(func() {
				ui.Icon(c, icons.ListTree).Size(11, 11).TextColor(tFg)
				if targetCount > 0 {
					ui.Text(c, fmt.Sprintf("%d", targetCount)).FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(tFg).SingleLine()
				} else {
					ui.Box(c).Size(0, 0)
				}
			})
		} else {
			ui.Box(c).Size(0, 0)
		}

		// Right-2: Quick Task Runner icon button (Play + popover)
		taskBtn := ui.Row(c).Size(20, 20).Radius(5).Justify(ui.Center).AlignItems(ui.Center).
			Cursor(ui.CursorPointer).Shrink(0).Tooltip(i18n.T("gotta.project.tasks_tip")).
			Label(i18n.T("gotta.project.tasks"))
		taskBg := ui.Transparent
		taskFg := u.TextMuted
		if taskBtn.Hovered() {
			taskBg = theme.PillHover(u)
			taskFg = u.Accent
		}
		animHoverBg(taskBtn, "bg", taskBg).PopoverMenuButton(func(m *ui.Menu) {
			w.explorerTaskMenu(m, proj)
		}).Children(func() {
			ui.Icon(c, iconPlay).Size(11, 11).TextColor(taskFg)
		})

		// Right-2: Inline Project-Wide Search toggle icon button
		srchBtn := ui.Row(c).Size(20, 20).Radius(5).Justify(ui.Center).AlignItems(ui.Center).
			Cursor(ui.CursorPointer).Shrink(0).Tooltip(i18n.T("gotta.project.search_tip")).
			Label(i18n.T("gotta.project.search"))
		srchBg := ui.Transparent
		srchFg := u.TextMuted
		if ps.searchOpen {
			srchBg = theme.PillActive(u)
			srchFg = u.Accent
		} else if srchBtn.Hovered() {
			srchBg = theme.PillHover(u)
			srchFg = u.Text
		}
		animHoverBg(srchBtn, "bg", srchBg).OnClick(func() {
			ps.searchOpen = !ps.searchOpen
			if ps.searchOpen {
				ps.searchFocus = true
			}
			w.changed()
		}).Children(func() {
			ui.Icon(c, icons.Search).Size(11, 11).TextColor(srchFg)
		})
	})
}

func projectStripSummary(proj *project.Project) string {
	if proj == nil {
		return ""
	}
	if proj.ActiveSubProject != "" {
		for _, sp := range proj.SubProjects {
			if sp.ID == proj.ActiveSubProject {
				if sp.TargetFramework != "" {
					return sp.Name + " · " + sp.TargetFramework
				}
				return sp.Name
			}
		}
	}
	if proj.SolutionFile != "" {
		return proj.SolutionFile
	}
	if proj.ActiveEnv != "" {
		for _, env := range proj.Environments {
			if env.ID == proj.ActiveEnv {
				return env.Name
			}
		}
	}
	if len(proj.SubProjects) > 0 {
		sp := proj.SubProjects[0]
		if sp.TargetFramework != "" {
			return sp.Name + " · " + sp.TargetFramework
		}
		return sp.Name
	}
	if proj.KindLabel != "" && proj.Kind != project.KindGeneric {
		return proj.KindLabel
	}
	return proj.Name
}

// LoadProjectTarget activates a .sln, .slnx, or .csproj target in both the
// project manager and (for local C# workspaces) the LSP manager so code
// navigation immediately switches to that solution or project.
func (w *Workspace) LoadProjectTarget(e *explorer, proj *project.Project, targetRel string) {
	if proj == nil {
		return
	}
	targetRel = strings.TrimSpace(strings.ReplaceAll(targetRel, `\`, "/"))
	if targetRel == "" {
		return
	}
	var fsys vfs.FS = vfs.Local
	if e != nil {
		fsys = e.fs()
	}
	absTarget := joinProjectPath(fsys, proj.RootPath, targetRel)
	lower := strings.ToLower(targetRel)
	isSol := strings.HasSuffix(lower, ".sln") || strings.HasSuffix(lower, ".slnx") || strings.HasSuffix(lower, ".slnf")
	isCSProj := strings.HasSuffix(lower, ".csproj")
	base := path.Base(targetRel)

	var ps *explorerProjectState
	if e != nil {
		ps = e.projState()
		ps.loadingTarget = targetRel
	}
	w.say(i18n.T("gotta.project.loading_target", base))
	w.changed()

	projMgr := w.projectManager()
	lspMgr := w.lspManager()
	isLocal := fsys.Local() && proj.TargetID == project.TargetLocal
	projID := proj.ID
	rootPath := proj.RootPath
	isCSharp := proj.Kind == project.KindCSharp || isSol || isCSProj

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		var updated *project.Project
		var projErr error
		if isSol {
			updated, projErr = projMgr.SetActiveSolution(ctx, projID, targetRel, fsys)
		} else if isCSProj {
			projErr = projMgr.SetActiveSubProject(projID, "csproj:"+targetRel)
			if projErr == nil {
				updated, _ = projMgr.Get(projID)
			}
		}

		var lspErr error
		if projErr == nil && isLocal && isCSharp && (isSol || isCSProj) {
			lspErr = lspMgr.SetWorkspaceTarget(ctx, rootPath, "csharp", absTarget)
		}

		w.post(func() {
			if ps != nil && ps.loadingTarget == targetRel {
				ps.loadingTarget = ""
			}
			if updated != nil && ps != nil {
				ps.current = updated
			}
			switch {
			case projErr != nil:
				w.say(i18n.T("gotta.project.load_target_failed", base, projErr.Error()))
			case lspErr != nil:
				w.say(i18n.T("gotta.project.load_target_failed", base, lspErr.Error()))
			default:
				w.say(i18n.T("gotta.project.loaded_target", base))
			}
			w.changed()
		})
	}()
}

// projectTargetLSPState returns the live LSP ServerState and ActiveTarget for
// proj's C# language server (if any).
func (w *Workspace) projectTargetLSPState(proj *project.Project) (lsp.ServerStatus, bool) {
	if !lspFeatureEnabled || proj == nil || proj.TargetID != project.TargetLocal {
		return lsp.ServerStatus{}, false
	}
	wantNorm := lsp.NormalizePath(proj.RootPath)
	for _, st := range w.lspManager().Statuses() {
		if st.ServerID == "csharp" && lsp.NormalizePath(st.RootPath) == wantNorm {
			return st, true
		}
	}
	return lsp.ServerStatus{}, false
}

// explorerProjectTargetsSection renders a compact collapsible list of all
// discovered solutions (.sln/.slnx) and projects (.csproj) so users can choose
// which target to load into LSP for code navigation (clicking opens in LSP,
// trailing file icon opens the raw file in the editor).
func (w *Workspace) explorerProjectTargetsSection(c *ui.Context, u *ui.Theme, e *explorer) {
	if !lspFeatureEnabled || e == nil || e.tree == nil || e.root == "" {
		ui.Box(c).Size(0, 0)
		return
	}
	ps := e.projState()
	proj := ps.current
	if proj == nil || !ps.targetsOpen || (len(proj.Solutions) == 0 && len(proj.SubProjects) <= 1) {
		ui.Box(c).Size(0, 0)
		return
	}

	fsys := e.fs()
	lspSt, hasLSP := w.projectTargetLSPState(proj)
	activeTargetNorm := ""
	if hasLSP && lspSt.ActiveTarget != "" {
		activeTargetNorm = lsp.NormalizePath(lspSt.ActiveTarget)
	}

	ui.Column(c).Key("exp-project-targets").FillWidth().Margin(2, 8, 4, 8).Padding(5, 5).Gap(2).
		Radius(7).Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).Clip().Children(func() {
		ui.Row(c).FillWidth().Padding(1, 4, 2, 4).Gap(4).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.ListTree).Size(10, 10).TextColor(u.Accent).Shrink(0)
			ui.Text(c, i18n.T("gotta.project.targets_title")).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
				FontWeight(600).TextColor(u.TextMuted).SingleLine().Grow(1).MinWidth(0).Ellipsis("…")
			ui.Box(c).Size(16, 16).Radius(4).Center().Cursor(ui.CursorPointer).Shrink(0).
				Tooltip(i18n.T("gotta.project.refresh")).
				OnClick(func() { w.RefreshActiveProject() }).Children(func() {
				ui.Icon(c, icons.Refresh).Size(10, 10).TextColor(u.TextMuted)
			})
		})

		ui.Scroll(c).Key("exp-targets-scroll").MaxHeight(168).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Padding(0, 6, 0, 0).Gap(1).Children(func() {
				for _, solRel := range proj.Solutions {
					solRel := solRel
					solAbs := joinProjectPath(fsys, proj.RootPath, solRel)
					solNorm := lsp.NormalizePath(solAbs)
					isSelected := strings.EqualFold(solRel, proj.SolutionFile)
					isLoaded := activeTargetNorm != "" && activeTargetNorm == solNorm
					isLoading := ps.loadingTarget == solRel || (isLoaded && hasLSP && (lspSt.State == lsp.StateStarting || lspSt.State == lsp.StateIndexing))
					dotCol := u.TextMuted.Alpha(0.35)
					switch {
					case isLoading:
						dotCol = theme.StatusWorking(u)
					case isLoaded && hasLSP && lspSt.State == lsp.StateReady:
						dotCol = theme.StatusDone(u)
					case isSelected:
						dotCol = u.Accent
					}
					row := ui.Row(c).Key("exp-sol:" + solRel).FillWidth().Height(22).Padding(0, 6, 0, 4).Gap(5).Radius(4).
						AlignItems(ui.Center).Cursor(ui.CursorPointer).
						Tooltip(i18n.T("gotta.project.load_for_lsp") + "\n" + solRel)
					bg := ui.Transparent
					if isSelected || isLoaded {
						bg = theme.PillActive(u)
					} else if row.Hovered() {
						bg = theme.PillHover(u)
					}
					animHoverBg(row, "bg", bg).OnClick(func() {
						w.LoadProjectTarget(e, proj, solRel)
					}).Children(func() {
						if isLoading {
							ui.Spinner(c).Size(9, 9).TextColor(dotCol).Shrink(0)
						} else {
							ui.Box(c).Size(6, 6).Radius(3).Background(dotCol).Shrink(0)
						}
						base := path.Base(solRel)
						dir := path.Dir(solRel)
						ui.Text(c, base).FontSize(fonts.Scale(fonts.SizeCaption)).
							FontWeight(boolWeightLocal(isSelected || isLoaded)).
							TextColor(u.Text).SingleLine().Shrink(1).MinWidth(0).Ellipsis("…")
						if dir != "" && dir != "." {
							ui.Text(c, dir).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
								TextColor(u.TextMuted.Alpha(0.75)).SingleLine().Shrink(2).MinWidth(0).Ellipsis("…")
						} else {
							ui.Box(c).Size(0, 0)
						}
						ui.Spacer(c)
						openBtn := ui.Box(c).Size(17, 17).Radius(3).Center().Cursor(ui.CursorPointer).Shrink(0).
							Tooltip(i18n.T("gotta.project.open_sol_file")).
							OnClick(func() { _ = w.OpenPathFS(fsys, solAbs, 1, 1) })
						if openBtn.Hovered() {
							openBtn = openBtn.Background(theme.PillHover(u))
						}
						openBtn.Children(func() {
							ui.Icon(c, icons.File).Size(10, 10).TextColor(u.TextMuted)
						})
					})
				}

				if len(proj.Solutions) > 0 && len(proj.SubProjects) > 0 {
					ui.Box(c).FillWidth().Height(1).Margin(2, 4).Background(theme.ChromeDivider(u))
				} else {
					ui.Box(c).Size(0, 0)
				}

				for _, sp := range proj.SubProjects {
					sp := sp
					manifestRel := subProjectManifestPath(sp)
					isCSProj := strings.HasSuffix(strings.ToLower(manifestRel), ".csproj")
					projAbs := ""
					if manifestRel != "" {
						projAbs = joinProjectPath(fsys, proj.RootPath, manifestRel)
					}
					isLoaded := isCSProj && activeTargetNorm != "" && activeTargetNorm == lsp.NormalizePath(projAbs)
					isSelected := sp.ID == proj.ActiveSubProject
					isLoading := manifestRel != "" && (ps.loadingTarget == manifestRel || (isLoaded && hasLSP && (lspSt.State == lsp.StateStarting || lspSt.State == lsp.StateIndexing)))
					row := ui.Row(c).Key("exp-sp:" + sp.ID).FillWidth().Height(20).Padding(0, 6, 0, 8).Gap(5).Radius(4).
						AlignItems(ui.Center).Cursor(ui.CursorPointer)
					bg := ui.Transparent
					if isLoaded {
						bg = theme.PillActive(u)
					} else if row.Hovered() {
						bg = theme.PillHover(u)
					}
					animHoverBg(row, "bg", bg).OnClick(func() {
						if isCSProj {
							w.LoadProjectTarget(e, proj, manifestRel)
						} else if err := w.projectManager().SetActiveSubProject(proj.ID, sp.ID); err == nil {
							if updated, ok := w.projectManager().Get(proj.ID); ok {
								e.projState().current = updated
							}
							w.changed()
						}
					}).Children(func() {
						if isLoading {
							ui.Spinner(c).Size(8, 8).TextColor(theme.StatusWorking(u)).Shrink(0)
						} else {
							dotCol := u.TextMuted.Alpha(0.32)
							if isLoaded && hasLSP && lspSt.State == lsp.StateReady {
								dotCol = theme.StatusDone(u)
							} else if isSelected {
								dotCol = u.Accent.Alpha(0.85)
							}
							ui.Box(c).Size(5, 5).Radius(2.5).Background(dotCol).Shrink(0)
						}
						ui.Text(c, sp.Name).FontSize(fonts.Scale(fonts.SizeBadge)).
							TextColor(u.Text.Alpha(0.9)).SingleLine().Shrink(1).MinWidth(0).Ellipsis("…")
						if sp.TargetFramework != "" {
							ui.Text(c, sp.TargetFramework).FontSize(fonts.Scale(fonts.SizeBadge - 2)).
								TextColor(u.TextMuted).SingleLine().Shrink(2).MinWidth(0).Ellipsis("…")
						} else {
							ui.Box(c).Size(0, 0)
						}
						ui.Spacer(c)
						if manifestRel != "" {
							openBtn := ui.Box(c).Size(16, 16).Radius(3).Center().Cursor(ui.CursorPointer).Shrink(0).
								Tooltip(i18n.T("gotta.project.open_sol_file")).
								OnClick(func() { _ = w.OpenPathFS(fsys, projAbs, 1, 1) })
							if openBtn.Hovered() {
								openBtn = openBtn.Background(theme.PillHover(u))
							}
							openBtn.Children(func() {
								ui.Icon(c, icons.File).Size(9, 9).TextColor(u.TextMuted)
							})
						} else {
							ui.Box(c).Size(0, 0)
						}
					})
				}
			})
		})
	})
}

func boolWeightLocal(active bool) int {
	if active {
		return 600
	}
	return 400
}

// explorerProjectMenu builds the Solution / Sub-project / Environment switcher
// popover menu for the current project.
func (w *Workspace) explorerProjectMenu(m *ui.Menu, e *explorer, proj *project.Project) {
	if proj == nil {
		if m.Item(i18n.T("gotta.project.refresh")).Chosen() {
			w.RefreshActiveProject()
		}
		return
	}
	mgr := w.projectManager()
	fsys := e.fs()

	// All detected solutions (.sln / .slnx): load into LSP when enabled, else open directly in editor.
	if len(proj.Solutions) > 0 {
		m.Item(i18n.T("gotta.project.solutions_section")).Disabled(true)
		for _, solRel := range proj.Solutions {
			solRel := solRel
			lbl := solRel
			if strings.EqualFold(solRel, proj.SolutionFile) {
				lbl = "✓ " + lbl
			}
			if m.Item(lbl).Chosen() {
				if lspFeatureEnabled {
					w.LoadProjectTarget(e, proj, solRel)
				} else {
					_ = w.OpenPathFS(fsys, joinProjectPath(fsys, proj.RootPath, solRel), 1, 1)
				}
			}
		}
	} else if proj.SolutionFile != "" {
		if m.Item("✓ " + proj.SolutionFile).Chosen() {
			if lspFeatureEnabled {
				w.LoadProjectTarget(e, proj, proj.SolutionFile)
			} else {
				_ = w.OpenPathFS(fsys, joinProjectPath(fsys, proj.RootPath, proj.SolutionFile), 1, 1)
			}
		}
	}

	// Sub-projects (C# .csproj, Go modules/cmds, Rust workspace crates, Python pkgs)
	if len(proj.SubProjects) > 0 {
		if len(proj.Solutions) > 0 || proj.SolutionFile != "" {
			m.Separator()
		}
		for _, sp := range proj.SubProjects {
			sp := sp
			lbl := sp.Name
			var meta []string
			if sp.TargetFramework != "" {
				meta = append(meta, sp.TargetFramework)
			}
			if sp.OutputType != "" {
				meta = append(meta, sp.OutputType)
			} else if sp.Version != "" {
				meta = append(meta, "v"+sp.Version)
			}
			if len(meta) > 0 {
				lbl += " (" + strings.Join(meta, " · ") + ")"
			}
			if sp.ID == proj.ActiveSubProject {
				lbl = "✓ " + lbl
			}
			if m.Item(lbl).Chosen() {
				manifestRel := subProjectManifestPath(sp)
				if lspFeatureEnabled && strings.HasSuffix(strings.ToLower(manifestRel), ".csproj") {
					w.LoadProjectTarget(e, proj, manifestRel)
				} else if err := mgr.SetActiveSubProject(proj.ID, sp.ID); err == nil {
					if updated, ok := mgr.Get(proj.ID); ok {
						e.projState().current = updated
					}
					w.changed()
				}
			}
		}
	}

	// Submenu to open raw solution/project files directly in the editor
	if len(proj.Solutions) > 0 || len(proj.SubProjects) > 0 {
		m.Separator()
		m.Submenu(i18n.T("gotta.project.open_manifest"), func(sm *ui.Menu) {
			for _, solRel := range proj.Solutions {
				solRel := solRel
				if sm.Item(solRel).Chosen() {
					_ = w.OpenPathFS(fsys, joinProjectPath(fsys, proj.RootPath, solRel), 1, 1)
				}
			}
			if len(proj.Solutions) > 0 && len(proj.SubProjects) > 0 {
				sm.Separator()
			}
			for _, sp := range proj.SubProjects {
				sp := sp
				manifestRel := subProjectManifestPath(sp)
				if manifestRel == "" {
					continue
				}
				if sm.Item(sp.Name + " (" + path.Base(manifestRel) + ")").Chosen() {
					_ = w.OpenPathFS(fsys, joinProjectPath(fsys, proj.RootPath, manifestRel), 1, 1)
				}
			}
		})
	}

	// Environments (Python .venv / conda, .NET TFM, Cargo profiles, etc.)
	if len(proj.Environments) > 0 {
		m.Separator()
		for _, env := range proj.Environments {
			env := env
			lbl := env.Name
			if env.Version != "" {
				lbl += " (" + env.Version + ")"
			}
			if env.ID == proj.ActiveEnv {
				lbl = "✓ " + lbl
			}
			if m.Item(lbl).Chosen() {
				if err := mgr.SetActiveEnv(proj.ID, env.ID); err == nil {
					if updated, ok := mgr.Get(proj.ID); ok {
						e.projState().current = updated
					}
				}
				w.changed()
			}
		}
	}

	m.Separator()
	if m.Item(i18n.T("gotta.project.refresh")).Chosen() {
		w.RefreshActiveProject()
	}
}

func subProjectManifestPath(sp project.SubProject) string {
	p := strings.TrimSpace(sp.Path)
	if p == "" {
		return ""
	}
	lower := strings.ToLower(p)
	if strings.HasSuffix(lower, ".csproj") || strings.HasSuffix(lower, ".toml") ||
		strings.HasSuffix(lower, "go.mod") || strings.HasSuffix(lower, ".sln") || strings.HasSuffix(lower, ".slnx") {
		return p
	}
	switch sp.Kind {
	case project.SubProjectCrate:
		return path.Join(p, "Cargo.toml")
	case project.SubProjectGoMod:
		return path.Join(p, "go.mod")
	case project.SubProjectPackage:
		return path.Join(p, "pyproject.toml")
	default:
		return ""
	}
}

// orderedProjectTasks returns all tasks for proj with tasks belonging to
// ActiveSubProject ordered first.
func (w *Workspace) orderedProjectTasks(proj *project.Project) []project.Task {
	if proj == nil {
		return nil
	}
	tasks := w.projectManager().TasksFor(proj.ID)
	if len(tasks) == 0 {
		tasks = append(append([]project.Task(nil), proj.Tasks...), proj.CustomTasks...)
	}
	if proj.ActiveSubProject == "" || len(tasks) <= 1 {
		return tasks
	}
	sort.SliceStable(tasks, func(i, j int) bool {
		ai := tasks[i].SubProject == proj.ActiveSubProject
		aj := tasks[j].SubProject == proj.ActiveSubProject
		return ai && !aj
	})
	return tasks
}

func (w *Workspace) explorerTaskMenu(m *ui.Menu, proj *project.Project) {
	if proj == nil {
		m.Item(i18n.T("gotta.project.no_tasks")).Disabled(true)
		return
	}
	tasks := w.orderedProjectTasks(proj)
	if len(tasks) == 0 {
		m.Item(i18n.T("gotta.project.no_tasks")).Disabled(true)
	} else {
		for _, t := range tasks {
			t := t
			lbl := t.Name
			if cmd := t.CommandLine(); cmd != "" && cmd != t.Name {
				lbl = fmt.Sprintf("%s  ·  %s", t.Name, cmd)
			}
			if m.Item(lbl).Chosen() {
				w.RunProjectTask(proj, t)
			}
		}
	}
	m.Separator()
	if m.Item(i18n.T("gotta.project.add_task")).Chosen() {
		w.promptAddCustomTask(proj)
	}
}

func (w *Workspace) promptAddCustomTask(proj *project.Project) {
	if proj == nil {
		return
	}
	w.promptText(i18n.T("gotta.project.add_task"), i18n.T("gotta.project.add_task_prompt"), i18n.T("gotta.project.add_task_btn"), func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		fields := strings.Fields(raw)
		if len(fields) == 0 {
			return
		}
		task := project.Task{
			Name:    raw,
			Kind:    project.TaskCustom,
			Command: fields[0],
			Args:    fields[1:],
		}
		mgr := w.projectManager()
		if err := mgr.AddCustomTask(proj.ID, task); err == nil {
			if updated, ok := mgr.Get(proj.ID); ok && w.explorer != nil && w.explorer.proj != nil && w.explorer.proj.current != nil && w.explorer.proj.current.ID == proj.ID {
				w.explorer.proj.current = updated
			}
			w.changed()
		}
	})
}

// RunDefaultProjectTask runs the primary build/test/run task for the active project.
func (w *Workspace) RunDefaultProjectTask() {
	proj := w.ActiveProject()
	if proj == nil {
		// Try synchronous fallback analysis on focused local cwd if nothing analyzed yet.
		targetID, cwd := w.focusedEnvAndCwd()
		if cwd != "" && (targetID == "" || targetID == project.TargetLocal) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if p, err := w.projectManager().Open(ctx, targetID, gitRoot(cwd), vfs.Local); err == nil {
				proj = p
			}
		}
	}
	if proj == nil {
		w.say(i18n.T("gotta.project.no_tasks"))
		return
	}
	tasks := w.orderedProjectTasks(proj)
	if len(tasks) == 0 {
		w.say(i18n.T("gotta.project.no_tasks"))
		return
	}
	best := tasks[0]
	for _, wantKind := range []project.TaskKind{project.TaskBuild, project.TaskTest, project.TaskRun} {
		found := false
		for _, t := range tasks {
			if t.Kind == wantKind {
				best = t
				found = true
				break
			}
		}
		if found {
			break
		}
	}
	w.RunProjectTask(proj, best)
}

// formatTaskShellCommand constructs a runnable shell command including merged
// active environment variables and task-specific env vars.
func formatTaskShellCommand(proj *project.Project, task project.Task) string {
	mergedEnv := map[string]string{}
	if proj != nil && proj.ActiveEnv != "" {
		for _, env := range proj.Environments {
			if env.ID == proj.ActiveEnv {
				for k, v := range env.Env {
					mergedEnv[k] = v
				}
				break
			}
		}
	}
	for k, v := range task.Env {
		mergedEnv[k] = v
	}
	cmdLine := task.CommandLine()
	if len(mergedEnv) == 0 {
		return cmdLine
	}
	keys := make([]string, 0, len(mergedEnv))
	for k := range mergedEnv {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	isPosix := proj != nil && (strings.HasPrefix(proj.TargetID, "ssh:") || strings.HasPrefix(proj.TargetID, "wsl:"))
	var prefix strings.Builder
	for _, k := range keys {
		v := mergedEnv[k]
		if isPosix {
			fmt.Fprintf(&prefix, "%s='%s' ", k, strings.ReplaceAll(v, "'", `'\''`))
		} else {
			fmt.Fprintf(&prefix, "$env:%s='%s'; ", k, strings.ReplaceAll(v, "'", "''"))
		}
	}
	return prefix.String() + cmdLine
}

func resolveTaskCwd(proj *project.Project, task project.Task) string {
	if proj == nil {
		return ""
	}
	root := proj.RootPath
	if task.Cwd == "" || task.Cwd == "." {
		return root
	}
	if strings.HasPrefix(proj.TargetID, "ssh:") || strings.HasPrefix(proj.TargetID, "wsl:") {
		return path.Join(strings.ReplaceAll(root, `\`, "/"), strings.ReplaceAll(task.Cwd, `\`, "/"))
	}
	return filepath.Join(root, filepath.FromSlash(task.Cwd))
}

// RunProjectTask runs task inside a terminal split/tab using the project's
// target environment, resolved cwd, and active environment variables.
func (w *Workspace) RunProjectTask(proj *project.Project, task project.Task) {
	if proj == nil || strings.TrimSpace(task.Command) == "" {
		return
	}
	cwd := resolveTaskCwd(proj, task)
	cmdLine := formatTaskShellCommand(proj, task)
	w.say(i18n.T("gotta.project.running_task", task.Name))

	if w.onRunTask != nil {
		w.onRunTask(proj, task, cwd, cmdLine)
		return
	}

	var pane PaneContent
	var err error
	targetID := project.NormalizeTargetID(proj.TargetID)
	switch {
	case strings.HasPrefix(targetID, "ssh:"):
		host := strings.TrimPrefix(targetID, "ssh:")
		pane, err = w.makeSSHPaneIn(host, nil, cwd)
	case strings.HasPrefix(targetID, "wsl:"):
		pane, err = w.newPaneIn(targetID, cwd)
	default:
		pane, err = w.newPaneIn(w.Shell, cwd)
	}
	if err != nil || pane == nil {
		if err != nil {
			w.say(err.Error())
		}
		return
	}
	if t := w.ActiveTab(); t != nil {
		w.insertLeafBeside(t, t.Focused, DirV, true, pane)
	} else {
		w.pushTab(pane, task.Name)
	}
	if tp, ok := pane.(*termview.Pane); ok && tp.Sess != nil {
		go func(tp *termview.Pane, cmd string) {
			for i := 0; i < 80 && len(tp.Sess.CWD()) == 0; i++ {
				time.Sleep(50 * time.Millisecond)
			}
			tp.Sess.Submit(cmd)
		}(tp, cmdLine)
	}
}

// projectTasksForEntry returns tasks associated with a clicked project manifest
// file in the file tree (e.g. .csproj, .sln, Cargo.toml, go.mod, pyproject.toml).
func (w *Workspace) projectTasksForEntry(e *explorer, ent *filetree.Entry) (*project.Project, []project.Task) {
	if e == nil || ent == nil || ent.Dir {
		return nil, nil
	}
	proj := e.Project()
	if proj == nil {
		return nil, nil
	}
	nameLower := strings.ToLower(ent.Name)
	isManifest := strings.HasSuffix(nameLower, ".csproj") ||
		strings.HasSuffix(nameLower, ".sln") ||
		strings.HasSuffix(nameLower, ".slnx") ||
		nameLower == "cargo.toml" ||
		nameLower == "go.mod" ||
		nameLower == "pyproject.toml"
	if !isManifest {
		return nil, nil
	}
	rel := strings.ReplaceAll(relPathFS(e.fs(), e.root, ent.Path), `\`, "/")
	relDir := path.Dir(rel)
	var matchedSub string
	for _, sp := range proj.SubProjects {
		spPath := strings.TrimPrefix(strings.ReplaceAll(sp.Path, `\`, "/"), "./")
		if strings.EqualFold(spPath, rel) || strings.EqualFold(spPath, relDir) {
			matchedSub = sp.ID
			break
		}
	}
	all := w.orderedProjectTasks(proj)
	var out []project.Task
	if matchedSub != "" {
		for _, t := range all {
			if t.SubProject == matchedSub {
				out = append(out, t)
			}
		}
	}
	if len(out) == 0 {
		for _, t := range all {
			if t.Kind == project.TaskBuild || t.Kind == project.TaskTest || t.Kind == project.TaskRun {
				out = append(out, t)
			}
		}
	}
	if len(out) > 4 {
		out = out[:4]
	}
	return proj, out
}

// --- Inline Project-Wide Search Panel ---------------------------------------

func (w *Workspace) maybeRunProjectSearch(e *explorer) {
	if e == nil || e.tree == nil || e.root == "" {
		return
	}
	ps := e.projState()
	q := strings.TrimSpace(ps.searchQuery)
	key := fmt.Sprintf("%s|%s|%v|%v|%v", e.root, q, ps.searchCase, ps.searchRegex, ps.searchWord)
	if key == ps.searchLastKey {
		return
	}
	ps.searchLastKey = key
	if ps.searchCancel != nil {
		ps.searchCancel()
		ps.searchCancel = nil
	}
	if q == "" {
		ps.searchRunning = false
		ps.searchErr = ""
		ps.searchResult = project.SearchResult{}
		return
	}
	ps.searchSeq++
	seq := ps.searchSeq
	ps.searchRunning = true
	ps.searchErr = ""
	ctx, cancel := context.WithCancel(context.Background())
	ps.searchCancel = cancel

	fsys := e.fs()
	root := e.root
	opts := project.SearchOptions{
		Query:         q,
		CaseSensitive: ps.searchCase,
		Regex:         ps.searchRegex,
		WholeWord:     ps.searchWord,
		MaxResults:    300,
	}
	go func() {
		defer cancel()
		res, err := project.Search(ctx, fsys, root, opts)
		w.post(func() {
			if ps.searchSeq != seq {
				return
			}
			ps.searchRunning = false
			if err != nil {
				if ctx.Err() == nil {
					ps.searchErr = err.Error()
					ps.searchResult = project.SearchResult{}
				}
			} else {
				ps.searchErr = ""
				ps.searchResult = res
			}
			w.changed()
		})
	}()
}

func (w *Workspace) explorerProjectSearchView(c *ui.Context, u *ui.Theme, e *explorer) {
	ps := e.projState()
	w.maybeRunProjectSearch(e)

	ui.Column(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
		// Search input + compact Aa / .* / ab toggles
		ui.Row(c).FillWidth().Padding(0, 8, 5, 8).Gap(3).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Grow(1).Shrink(1).MinWidth(0).Height(26).Padding(0, 6).Gap(4).Radius(6).
				AlignItems(ui.Center).Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
				ui.Icon(c, icons.Search).Size(11, 11).TextColor(u.TextMuted).Shrink(0)
				inp := ui.TextInput(c, &ps.searchQuery).Bind(&ps.searchHandle).Grow(1).Shrink(1).MinWidth(0).
					Placeholder(i18n.T("gotta.project.search_placeholder")).FontSize(fonts.Scale(fonts.SizeCaption)).
					OnSubmit(func() {
						ps.searchLastKey = ""
						w.maybeRunProjectSearch(e)
					})
				if ps.searchFocus {
					inp.Focus()
					ps.searchFocus = false
				}
				if ps.searchQuery != "" {
					clr := ui.Row(c).Size(16, 16).Radius(4).Justify(ui.Center).AlignItems(ui.Center).
						Cursor(ui.CursorPointer).Shrink(0).OnClick(func() {
						ps.searchQuery = ""
						ps.searchLastKey = ""
						ps.searchResult = project.SearchResult{}
						ps.searchErr = ""
						w.changed()
					})
					clrBg := ui.Transparent
					clrFg := u.TextMuted
					if clr.Hovered() {
						clrBg = theme.PillHover(u)
						clrFg = u.Text
					}
					animHoverBg(clr, "bg", clrBg).Children(func() {
						ui.Icon(c, icons.Close).Size(10, 10).TextColor(clrFg)
					})
				} else {
					ui.Box(c).Size(0, 0)
				}
			})

			toggleChip := func(glyph, tip string, active *bool) {
				b := ui.Row(c).Height(24).Padding(0, 5).Radius(5).Justify(ui.Center).AlignItems(ui.Center).
					Cursor(ui.CursorPointer).Shrink(0).Tooltip(tip).Label(tip)
				bg := ui.Transparent
				fg := u.TextMuted
				if *active {
					bg = theme.PillActive(u)
					fg = u.Accent
				} else if b.Hovered() {
					bg = theme.PillHover(u)
					fg = u.Text
				}
				animHoverBg(b, "bg", bg).OnClick(func() {
					*active = !*active
					w.changed()
				}).Children(func() {
					ui.Text(c, glyph).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
						TextColor(fg).SingleLine()
				})
			}
			toggleChip("Aa", i18n.T("gotta.project.search_case"), &ps.searchCase)
			toggleChip(".*", i18n.T("gotta.project.search_regex"), &ps.searchRegex)
			toggleChip("ab", i18n.T("gotta.project.search_word"), &ps.searchWord)
		})

		// Summary / status line
		if ps.searchErr != "" {
			ui.Row(c).FillWidth().Margin(0, 8, 4, 8).Padding(5, 8).Radius(6).
				Background(theme.RiskDestructiveBg(u)).Children(func() {
				ui.Text(c, ps.searchErr).FontSize(fonts.Scale(fonts.SizeBadge)).
					TextColor(theme.RiskDestructiveFg(u)).Wrap().Grow(1).MinWidth(0)
			})
		} else if ps.searchRunning {
			ui.Row(c).FillWidth().Padding(2, 10, 4, 10).Children(func() {
				ui.Text(c, i18n.T("gotta.project.search_searching")).FontSize(fonts.Scale(fonts.SizeBadge)).
					TextColor(u.TextMuted).SingleLine()
			})
		} else if strings.TrimSpace(ps.searchQuery) != "" {
			res := ps.searchResult
			sumText := i18n.T("gotta.project.search_summary", res.TotalMatches, len(res.Files))
			if res.Truncated {
				sumText = i18n.T("gotta.project.search_summary_more", res.TotalMatches, len(res.Files))
			}
			ui.Row(c).FillWidth().Padding(2, 10, 4, 10).Children(func() {
				ui.Text(c, sumText).FontSize(fonts.Scale(fonts.SizeBadge)).
					TextColor(u.TextMuted).SingleLine()
			})
		} else {
			ui.Box(c).Size(0, 0)
		}

		// Grouped results list
		ui.Scroll(c).Grow(1).ClipY().Children(func() {
			ui.Column(c).FillWidth().Children(func() {
				if strings.TrimSpace(ps.searchQuery) == "" {
					ui.Row(c).FillWidth().Padding(16, 12).Justify(ui.Center).Children(func() {
						ui.Text(c, i18n.T("gotta.project.search_hint")).FontSize(fonts.Scale(fonts.SizeCaption)).
							TextColor(u.TextMuted)
					})
					return
				}
				if !ps.searchRunning && ps.searchErr == "" && len(ps.searchResult.Files) == 0 {
					ui.Row(c).FillWidth().Padding(16, 12).Justify(ui.Center).Children(func() {
						ui.Text(c, i18n.T("gotta.project.search_empty")).FontSize(fonts.Scale(fonts.SizeCaption)).
							TextColor(u.TextMuted)
					})
					return
				}
				for _, fm := range ps.searchResult.Files {
					fm := fm
					open := !ps.searchFolded[fm.RelPath]
					hdr := ui.Row(c).FillWidth().Gap(5).Margin(1, 6, 0, 6).Padding(3, 6).Radius(5).
						AlignItems(ui.Center).Cursor(ui.CursorPointer)
					hBg := ui.Transparent
					if hdr.Hovered() {
						hBg = theme.PillHover(u)
					}
					animHoverBg(hdr, "bg", hBg).OnClick(func() {
						ps.searchFolded[fm.RelPath] = open
						w.changed()
					}).Children(func() {
						animChevron(c, open, 9, u.TextMuted.Alpha(0.65))
						svg, colored := icons.ForFile(fm.Path, false, false)
						if colored {
							ui.Image(c, svg).Width(13).Height(13).Shrink(0)
						} else {
							ui.Icon(c, svg).Width(13).Height(13).TextColor(u.TextMuted).Shrink(0)
						}
						ui.Text(c, fm.RelPath).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(600).
							TextColor(u.Text).SingleLine().Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
						ui.Row(c).Padding(1, 5).Radius(8).Background(theme.PillHover(u)).Shrink(0).Children(func() {
							ui.Text(c, fmt.Sprintf("%d", len(fm.Matches))).
								FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).SingleLine()
						})
					})
					if open {
						for _, lm := range fm.Matches {
							lm := lm
							preview := strings.TrimSpace(lm.LineText)
							mRow := ui.Row(c).FillWidth().Gap(6).Margin(0.5, 6).Padding(2.5, 8, 2.5, 22).Radius(5).
								AlignItems(ui.Center).Cursor(ui.CursorPointer)
							mBg := ui.Transparent
							if mRow.Hovered() {
								mBg = theme.PillHover(u)
							}
							animHoverBg(mRow, "bg", mBg).OnClick(func() {
								_ = w.OpenPathFS(e.fs(), fm.Path, lm.Line, lm.Col)
							}).Children(func() {
								ui.Text(c, fmt.Sprintf("%d", lm.Line)).Width(28).
									FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted.Alpha(0.75)).
									SingleLine().Shrink(0)
								ui.Text(c, preview).FontSize(fonts.Scale(fonts.SizeCaption)).
									TextColor(u.Text.Alpha(0.88)).SingleLine().Ellipsis("…").
									Grow(1).Shrink(1).MinWidth(0)
							})
						}
					}
				}
			})
		})
	})
}

func joinProjectPath(fsys vfs.FS, root, rel string) string {
	if fsys == nil {
		fsys = vfs.Local
	}
	parts := strings.Split(strings.ReplaceAll(rel, `\`, "/"), "/")
	elems := make([]string, 0, 1+len(parts))
	elems = append(elems, root)
	for _, p := range parts {
		if p != "" && p != "." {
			elems = append(elems, p)
		}
	}
	return fsys.Clean(fsys.Join(elems...))
}

// OpenProjectExplorerDemo mounts root in the Files drawer, runs synchronous
// project analysis (and optional search) for deterministic scene captures.
func (w *Workspace) OpenProjectExplorerDemo(root, query string) {
	w.OpenFilesDrawer()
	w.mountExplorerTree(vfs.Local, root, "")
	e := w.explorerFor()
	if e == nil {
		return
	}
	ps := e.projState()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if proj, err := w.projectManager().Open(ctx, project.TargetLocal, e.root, vfs.Local); err == nil && proj != nil {
		ps.analyzedKey = project.TargetLocal + "\x00" + e.root
		ps.analyzing = false
		ps.current = proj
	}
	if strings.TrimSpace(query) != "" {
		ps.searchOpen = true
		ps.searchQuery = query
		ps.searchLastKey = fmt.Sprintf("%s|%s|%v|%v|%v", e.root, query, ps.searchCase, ps.searchRegex, ps.searchWord)
		if res, err := project.Search(ctx, vfs.Local, e.root, project.SearchOptions{Query: query, MaxResults: 100}); err == nil {
			ps.searchResult = res
			ps.searchErr = ""
		}
	}
	w.changed()
}
