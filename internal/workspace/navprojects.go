package workspace

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcli"
	"gotta/internal/config"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/project"
	"gotta/internal/session"
	"gotta/internal/settings"
	"gotta/internal/theme"
)

// renderProgressBar draws a sleek 2px live progress bar at the bottom of a
// clipped tab pill or sidebar row, or a zero-size placeholder when hidden so
// sibling positional element IDs stay stable.
func renderProgressBar(c *ui.Context, u *ui.Theme, state, pct int) {
	if state <= 0 {
		ui.Box(c).Size(0, 0)
		return
	}
	col := u.Accent
	switch state {
	case session.ProgressError:
		col = theme.StatusError(u)
	case session.ProgressPaused:
		col = theme.StatusBlocked(u)
	case session.ProgressNormal, session.ProgressIndeterminate:
		col = theme.StatusWorking(u)
	}
	frac := float32(pct) / 100
	if state == session.ProgressIndeterminate {
		frac = 0.45
	} else if frac < 0 {
		frac = 0
	} else if frac > 1 {
		frac = 1
	}
	lbl := fmt.Sprintf("progress:%d:%d", state, pct)
	ui.Box(c).Absolute().Left(2).Right(2).Bottom(0).Height(2).PassThrough().Label(lbl).
		Draw(func(p *ui.Painter, r ui.Rect) {
			if r.W <= 0 || r.H <= 0 {
				return
			}
			p.Fill(r, col.Alpha(0.18), 1)
			fillW := r.W * frac
			if state == session.ProgressIndeterminate {
				off := (r.W - fillW) * 0.5
				p.Fill(ui.Rect{X: r.X + off, Y: r.Y, W: fillW, H: r.H}, col.Alpha(0.85), 1)
			} else if fillW > 0 {
				if fillW < 2 {
					fillW = 2
				}
				p.Fill(ui.Rect{X: r.X, Y: r.Y, W: fillW, H: r.H}, col, 1)
			}
		})
}

func agentBrandColor(u *ui.Theme, agentID string) ui.Color {
	id, ok := findPresetOrAlias(agentID)
	if !ok {
		id = strings.ToLower(strings.TrimSpace(agentID))
	}
	dark := u == nil || u.Dark
	switch id {
	case "claude":
		if dark {
			return ui.Hex("#E07A5F")
		}
		return ui.Hex("#C95B3C")
	case "codex":
		if dark {
			return ui.Hex("#7C8CFF")
		}
		return ui.Hex("#4F46E5")
	case "pi":
		if dark {
			return ui.Hex("#A78BFA")
		}
		return ui.Hex("#7C3AED")
	case "gemini":
		if dark {
			return ui.Hex("#60A5FA")
		}
		return ui.Hex("#2563EB")
	case "agy":
		if dark {
			return ui.Hex("#38BDF8")
		}
		return ui.Hex("#0284C7")
	case "opencode":
		if dark {
			return ui.Hex("#34D399")
		}
		return ui.Hex("#059669")
	case "aider":
		if dark {
			return ui.Hex("#F59E0B")
		}
		return ui.Hex("#D97706")
	case "kimi":
		if dark {
			return ui.Hex("#38BDF8")
		}
		return ui.Hex("#0284C7")
	case "qwen":
		if dark {
			return ui.Hex("#818CF8")
		}
		return ui.Hex("#4F46E5")
	case "minimax":
		if dark {
			return ui.Hex("#F43F5E")
		}
		return ui.Hex("#E11D48")
	case "cursor":
		if dark {
			return ui.Hex("#E2E8F0")
		}
		return ui.Hex("#334155")
	case "copilot":
		if dark {
			return ui.Hex("#60A5FA")
		}
		return ui.Hex("#2563EB")
	case "goose":
		if dark {
			return ui.Hex("#FB923C")
		}
		return ui.Hex("#EA580C")
	case "cline":
		if dark {
			return ui.Hex("#2DD4BF")
		}
		return ui.Hex("#0D9488")
	}
	if u != nil {
		return u.Accent
	}
	return theme.StatusWorking(nil)
}

func agentStateLabel(state string) string {
	switch state {
	case "working":
		return i18n.T("gotta.agent.state_working")
	case "blocked":
		return i18n.T("gotta.agent.state_blocked")
	case "done":
		return i18n.T("gotta.agent.state_done")
	case "error":
		return i18n.T("gotta.agent.state_error")
	case "idle":
		return i18n.T("gotta.agent.state_idle")
	}
	return ""
}

func renderStatusDot(c *ui.Context, u *ui.Theme, state string) {
	col, ok := semanticStatusColor(u, state)
	if !ok || state == "idle" {
		return
	}
	switch state {
	case "blocked", "working":
		ui.Row(c).Size(14, 14).Radius(7).Background(col.Alpha(0.22)).
			Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Box(c).Size(6, 6).Radius(3).Background(col)
		})
	default:
		ui.Box(c).Size(6, 6).Radius(3).Background(col).Shrink(0)
	}
}

func renderEnvBadge(c *ui.Context, u *ui.Theme, envLabel string) {
	if envLabel == "" {
		return
	}
	bg := theme.HostBadgeBg(u)
	fg := theme.HostBadgeFg(u)
	bd := fg.Alpha(0.22)
	ui.Row(c).Padding(1, 6).Radius(5).Background(bg).Border(1, bd).Shrink(0).MaxWidth(96).Children(func() {
		ui.Text(c, envLabel).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).
			TextColor(fg).SingleLine().Ellipsis("…")
	})
}

func pillRowActiveBg(u *ui.Theme) ui.Color {
	return theme.PillActive(u)
}

type machineProjectGroup struct {
	targetID string
	label    string
	projects []sidebarProject
	active   bool
}

func machineDisplayLabel(targetID string) string {
	switch {
	case targetID == "" || targetID == "local":
		return i18n.T("gotta.sidebar.machine_local")
	case strings.HasPrefix(targetID, "wsl:"):
		return "WSL:" + strings.TrimPrefix(targetID, "wsl:")
	case strings.HasPrefix(targetID, "ssh:"):
		return "@" + strings.TrimPrefix(targetID, "ssh:")
	default:
		return targetID
	}
}

func machineIcon(targetID string) *ui.SVG {
	switch {
	case strings.HasPrefix(targetID, "wsl:"):
		return icons.Terminal
	case strings.HasPrefix(targetID, "ssh:"):
		return icons.Globe
	default:
		return icons.Monitor
	}
}

func machineSortRank(targetID string) int {
	switch {
	case targetID == "" || targetID == "local":
		return 0
	case strings.HasPrefix(targetID, "wsl:"):
		return 1
	case strings.HasPrefix(targetID, "ssh:"):
		return 2
	default:
		return 3
	}
}

func (w *Workspace) groupProjectsByMachine(projects []sidebarProject) []machineProjectGroup {
	byTarget := map[string]*machineProjectGroup{}
	var order []string
	var activeTarget, activeDir string
	hasActive := false
	if at := w.ActiveTab(); at != nil && !isUtilityTab(at) && tabPrimaryLeaf(at) != nil {
		activeTarget, activeDir = w.leafTargetAndDir(tabPrimaryLeaf(at))
		hasActive = true
	}
	for _, p := range projects {
		tid := p.targetID
		if tid == "" {
			tid = "local"
		}
		g, ok := byTarget[tid]
		if !ok {
			g = &machineProjectGroup{targetID: tid, label: machineDisplayLabel(tid)}
			byTarget[tid] = g
			order = append(order, tid)
		}
		g.projects = append(g.projects, p)
		if hasActive && w.sameProject(activeTarget, activeDir, p.targetID, p.dir) {
			g.active = true
		}
	}
	// Deterministic order: Local -> WSL -> SSH, alphabetical within each tier.
	for i := 0; i < len(order); i++ {
		for j := i + 1; j < len(order); j++ {
			a, b := order[i], order[j]
			ra, rb := machineSortRank(a), machineSortRank(b)
			if rb < ra || (ra == rb && strings.ToLower(b) < strings.ToLower(a)) {
				order[i], order[j] = order[j], order[i]
			}
		}
	}
	out := make([]machineProjectGroup, 0, len(order))
	for _, k := range order {
		out = append(out, *byTarget[k])
	}
	return out
}

func (w *Workspace) projectQuickAgents(targetID string) []agentcli.Preset {
	var out []agentcli.Preset
	seen := map[string]bool{}
	if dm := w.daemon; dm != nil {
		if probe, ok := dm.envProbes[targetID]; ok {
			for _, ag := range probe.Agents {
				if ag.Installed && !seen[ag.Preset.ID] {
					seen[ag.Preset.ID] = true
					out = append(out, ag.Preset)
				}
			}
		}
	}
	if len(out) == 0 {
		for _, id := range []string{"claude", "codex", "pi", "opencode", "agy", "gemini"} {
			if p, ok := agentcli.FindPreset(id); ok && !seen[p.ID] {
				seen[p.ID] = true
				out = append(out, p)
			}
		}
	}
	return out
}

func (w *Workspace) openProjectSessionMenu(m *ui.Menu, targetID, dir string) {
	if m.Item(i18n.T("gotta.sidebar.new_shell")).Chosen() {
		w.LaunchAgent(LaunchAgentRequest{
			TargetID:  targetID,
			AgentID:   "",
			Cwd:       dir,
			Placement: "tab",
		})
	}
	agents := w.projectQuickAgents(targetID)
	if len(agents) > 0 {
		m.Separator()
		limit := min(len(agents), 6)
		var dual []agentcli.Preset
		for _, pre := range agents[:limit] {
			pre := pre
			if m.Item(pre.Name).Chosen() {
				w.launchQuickSession(LaunchAgentRequest{
					TargetID:  targetID,
					AgentID:   pre.ID,
					Cwd:       dir,
					Placement: "tab",
				}, false, false)
			}
			if pre.SupportsStructured() {
				dual = append(dual, pre)
			}
		}
		if len(dual) > 0 {
			m.Submenu(i18n.T("gotta.quicklaunch.cli_mode_sub"), func(sm *ui.Menu) {
				for _, pre := range dual {
					pre := pre
					if sm.Item(pre.Name).Chosen() {
						w.launchQuickSession(LaunchAgentRequest{
							TargetID:  targetID,
							AgentID:   pre.ID,
							Cwd:       dir,
							Placement: "tab",
						}, true, false)
					}
				}
			})
		}
	}
	m.Separator()
	if m.Item(i18n.T("gotta.sidebar.new_custom")).Chosen() {
		w.OpenNewSession(targetID, dir)
	}
}

func isSidebarSessionActive(s sidebarSession) bool {
	switch strings.ToLower(strings.TrimSpace(s.state)) {
	case "working", "blocked", "starting", "error":
		return true
	}
	return s.unread
}

func filterActiveProjects(pinned []sidebarSession, projects []sidebarProject) ([]sidebarSession, []sidebarProject) {
	var fp []sidebarSession
	for _, s := range pinned {
		if isSidebarSessionActive(s) {
			fp = append(fp, s)
		}
	}
	var out []sidebarProject
	for _, p := range projects {
		var actSess, actBg []sidebarSession
		for _, s := range p.sessions {
			if isSidebarSessionActive(s) {
				actSess = append(actSess, s)
			}
		}
		for _, s := range p.background {
			if isSidebarSessionActive(s) {
				actBg = append(actBg, s)
			}
		}
		if len(actSess) == 0 && len(actBg) == 0 {
			continue
		}
		cp := p
		cp.sessions = actSess
		cp.background = actBg
		out = append(out, cp)
	}
	return fp, out
}

// navProjectsTree renders the sidebar's Projects section in either:
//   - Flat mode (default): Project → Session (inline machine badge on remote projects)
//   - Grouped mode: Machine → Project → Session
func (w *Workspace) navProjectsTree(c *ui.Context, u *ui.Theme) {
	pinned, projects := w.sidebarProjects(w.outlineQ())
	if w.projectsActiveOnly {
		pinned, projects = filterActiveProjects(pinned, projects)
	}
	grouped := settings.Current().Values().SidebarGroupByMachine
	tint := u.TextMuted

	// Pinned sessions section
	if len(pinned) > 0 {
		pinKey := "section:pinned"
		pinOpen := w.foldOpen(pinKey, true)
		ui.Column(c).FillWidth().Padding(4, 6, 0, 6).Children(func() {
			ui.Box(c).FillWidth().Radius(7).Clip().Children(func() {
				navRow(c, navRowSpec{
					height: navRowHHead,
					indent: 4,
					bg: func(st navRowState) ui.Color {
						if st.hover {
							return tint.Alpha(navWHover)
						}
						return ui.Transparent
					},
					click: func() { w.toggleOutlineFold(pinKey, true) },
					build: func(navRowState) {
						animChevron(c, pinOpen, 10, u.TextMuted.Alpha(0.65))
						ui.Icon(c, icons.BookmarkFill).Size(12, 12).TextColor(u.Accent).Shrink(0)
						ui.Text(c, i18n.T("gotta.sidebar.pinned")).FontSize(fonts.Scale(fonts.SizeCaption)).
							FontWeight(600).TextColor(u.TextMuted).SingleLine().Grow(1).MinWidth(48)
					},
				})
			})
			if pinOpen {
				for _, s := range pinned {
					w.navProjectSessionRow(c, u, s, 20, false)
				}
			}
		})
	}

	// Projects section
	projSectKey := "section:projects"
	projSectOpen := w.foldOpen(projSectKey, true)
	ui.Column(c).FillWidth().Padding(4, 6, 4, 6).Gap(1).Children(func() {
		ui.Box(c).FillWidth().Radius(7).Clip().Children(func() {
			navRow(c, navRowSpec{
				height: navRowHHead,
				indent: 4,
				bg: func(st navRowState) ui.Color {
					if st.hover {
						return tint.Alpha(navWHover)
					}
					return ui.Transparent
				},
				click: func() { w.toggleOutlineFold(projSectKey, true) },
				build: func(navRowState) {
					animChevron(c, projSectOpen, 10, u.TextMuted.Alpha(0.65))
					ui.Text(c, i18n.T("gotta.sidebar.projects")).FontSize(fonts.Scale(fonts.SizeCaption)).
						FontWeight(600).TextColor(u.TextMuted).SingleLine().Grow(1).MinWidth(48)
					if len(projects) > 0 {
						ui.Text(c, fmt.Sprintf("%d", len(projects))).FontSize(fonts.Scale(fonts.SizeBadge)).
							TextColor(u.TextMuted.Alpha(0.75)).SingleLine().Shrink(0).
							ContentTransition(numericRollTransition())
					}
					st := theme.CurrentStyle()
					actTip := i18n.T("gotta.sidebar.active_only")
					actCol := u.TextMuted.Alpha(0.78)
					actBg := ui.Transparent
					actBtn := ui.Row(c).Size(22, 22).Radius(st.ControlRadius).Justify(ui.Center).AlignItems(ui.Center).
						Cursor(ui.CursorPointer).Shrink(0)
					if w.projectsActiveOnly {
						actBg = theme.PillActive(u)
						actCol = u.Accent
					} else if actBtn.Hovered() {
						actBg = theme.PillHover(u)
						actCol = u.Text
					}
					animHoverBg(actBtn, "bg", actBg).Tooltip(actTip).Label(actTip).OnClick(func() {
						w.projectsActiveOnly = !w.projectsActiveOnly
						w.changed()
					}).Children(func() {
						ui.Icon(c, icons.Filter).Size(12, 12).TextColor(actCol)
					})
					grpTip := i18n.T("gotta.sidebar.group_by_machine")
					grpCol := u.TextMuted.Alpha(0.78)
					grpBg := ui.Transparent
					grpBtn := ui.Row(c).Size(22, 22).Radius(st.ControlRadius).Justify(ui.Center).AlignItems(ui.Center).
						Cursor(ui.CursorPointer).Shrink(0)
					if grouped {
						grpTip = i18n.T("gotta.sidebar.flat_projects")
						grpBg = theme.PillActive(u)
						grpCol = u.Accent
					} else if grpBtn.Hovered() {
						grpBg = theme.PillHover(u)
						grpCol = u.Text
					}
					animHoverBg(grpBtn, "bg", grpBg).Tooltip(grpTip).Label(grpTip).OnClick(func() {
						settings.Current().Set(func(v *settings.Values) {
							v.SidebarGroupByMachine = !v.SidebarGroupByMachine
						})
						w.changed()
					}).Children(func() {
						ui.Icon(c, icons.Monitor).Size(12, 12).TextColor(grpCol)
					})
					addBtn := ui.Row(c).Size(22, 22).Radius(st.ControlRadius).Justify(ui.Center).AlignItems(ui.Center).
						Cursor(ui.CursorPointer).Shrink(0).Tooltip(i18n.T("gotta.sidebar.add_project"))
					addBg := ui.Transparent
					if addBtn.Hovered() {
						addBg = theme.PillHover(u)
					}
					animHoverBg(addBtn, "bg", addBg).PopoverMenuButton(func(m *ui.Menu) {
						if m.Item(i18n.T("gotta.sidebar.add_local_project")).Chosen() {
							go func() {
								paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
									Parent:    w.Win,
									Title:     i18n.T("gotta.sidebar.add_local_project"),
									Directory: true,
								})
								if err == nil && len(paths) > 0 {
									w.post(func() {
										w.AddProject("local", paths[0])
										w.OpenNewSession("local", paths[0])
									})
								}
							}()
						}
						if m.Item(i18n.T("gotta.quicklaunch.add_remote_project")).Chosen() {
							w.OpenNewSessionBrowse("")
						}
					}).Children(func() {
						ui.Icon(c, icons.Plus).Size(12, 12).TextColor(u.TextMuted)
					})
				},
			})
		})

		if projSectOpen {
			if len(projects) == 0 {
				msg := i18n.T("gotta.sidebar.no_projects")
				if w.projectsActiveOnly {
					msg = i18n.T("gotta.sidebar.no_active_sessions")
				}
				w.outlineHint(c, u, msg)
			} else if grouped {
				for _, mg := range w.groupProjectsByMachine(projects) {
					w.navMachineGroup(c, u, mg)
				}
			} else {
				for _, p := range projects {
					w.navProjectRow(c, u, p, 4, true)
				}
			}
		}
	})
}

func (w *Workspace) navMachineGroup(c *ui.Context, u *ui.Theme, mg machineProjectGroup) {
	mk := "machgroup:" + mg.targetID
	open := w.foldOpen(mk, true)
	mIcon := machineIcon(mg.targetID)

	ui.Box(c).FillWidth().Radius(6).Clip().Children(func() {
		navRow(c, navRowSpec{
			height: 24,
			indent: 4,
			bg: func(st navRowState) ui.Color {
				if st.hover {
					return theme.PillHover(u)
				}
				return ui.Transparent
			},
			click: func() { w.toggleOutlineFold(mk, true) },
			build: func(st navRowState) {
				animChevron(c, open, 8, u.TextMuted.Alpha(0.55))
				icCol := u.TextMuted.Alpha(0.8)
				lblCol := u.TextMuted
				if mg.active {
					icCol = u.Accent
					lblCol = u.Text.Alpha(0.92)
				}
				ui.Icon(c, mIcon).Size(12, 12).TextColor(icCol).Shrink(0)
				ui.Text(c, mg.label).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(600).
					TextColor(lblCol).SingleLine().Ellipsis("…").Grow(1).MinWidth(36)
				if strings.HasPrefix(mg.targetID, "ssh:") {
					host := strings.TrimPrefix(mg.targetID, "ssh:")
					snap := w.daemonMgrFor().snaps[host]
					if snap.UpgradePending {
						wantVer := config.CurrentVersion()
						tip := i18n.T("gotta.daemon.upgrade_tip", snap.Info.Version, wantVer)
						upFg := theme.StatusBlocked(u)
						upBtn := ui.Row(c).Height(18).Padding(0, 6).Gap(3).Radius(9).Justify(ui.Center).AlignItems(ui.Center).
							Cursor(ui.CursorPointer).Shrink(0).Tooltip(tip).Label(tip)
						upContent := upFg
						upBg := upFg.Alpha(0.22)
						upBd := upFg.Alpha(0.65)
						if upBtn.Hovered() {
							upBg = upFg
							upBd = upFg
							if u.Dark {
								upContent = ui.Hex("#111111")
							} else {
								upContent = ui.Hex("#FFFFFF")
							}
						}
						upBtn = animHoverBg(upBtn, "bg", upBg).Border(1, upBtn.AnimateColor("bd", upBd, animHover))
						activeCnt := len(snap.Panes) + len(snap.Agents)
						curVer := snap.Info.Version
						upBtn.OnClick(func() {
							if activeCnt == 0 {
								w.RestartRemoteDaemon(host)
								return
							}
							w.ask = &confirmAsk{
								open:    true,
								title:   i18n.T("gotta.daemon.upgrade_title", host),
								message: i18n.T("gotta.daemon.upgrade_msg", curVer, wantVer, activeCnt),
								confirm: i18n.T("gotta.daemon.upgrade_confirm"),
								danger:  true,
								onYes:   func() { w.RestartRemoteDaemon(host) },
							}
							w.changed()
						}).Children(func() {
							ui.Icon(c, icons.ArrowUp).Size(10, 10).TextColor(upContent)
							ui.Text(c, i18n.T("gotta.daemon.upgrade_badge")).
								FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).
								TextColor(upContent).SingleLine()
						})
					} else {
						ui.Box(c).Size(0, 0)
					}
				} else {
					ui.Box(c).Size(0, 0)
				}
				ui.Text(c, fmt.Sprintf("%d", len(mg.projects))).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
					TextColor(u.TextMuted.Alpha(0.7)).SingleLine().Shrink(0).
					ContentTransition(numericRollTransition())
				plusCol := u.TextMuted.Alpha(0.0)
				if st.hover {
					plusCol = u.TextMuted
				}
				pb := ui.Row(c).Size(18, 18).Radius(4).Justify(ui.Center).AlignItems(ui.Center).
					Cursor(ui.CursorPointer).Shrink(0).Tooltip(i18n.T("gotta.sidebar.new_in_machine", mg.label))
				pbBg := ui.Transparent
				if pb.Hovered() {
					pbBg = theme.PillHover(u)
					plusCol = u.Accent
				}
				animHoverBg(pb, "bg", pbBg).OnClick(func() {
					w.OpenNewSessionBrowse(mg.targetID)
				}).Children(func() {
					ui.Icon(c, icons.Plus).Size(11, 11).TextColor(plusCol)
				})
			},
		})
	})

	if open {
		for _, p := range mg.projects {
			w.navProjectRow(c, u, p, 18, false)
		}
	}
}

func (w *Workspace) navProjectRow(c *ui.Context, u *ui.Theme, p sidebarProject, indent float32, showMachineBadge bool) {
	fk := projectFoldKey(p)
	open := w.foldOpen(fk, true)
	activeProj := false
	if at := w.ActiveTab(); at != nil && !isUtilityTab(at) && tabPrimaryLeaf(at) != nil {
		ft, fd := w.leafTargetAndDir(tabPrimaryLeaf(at))
		if w.sameProject(ft, fd, p.targetID, p.dir) {
			activeProj = true
		}
	}
	mLabel := ""
	if showMachineBadge && p.targetID != "" && p.targetID != "local" {
		mLabel = machineDisplayLabel(p.targetID)
	}
	tip := p.dir
	if mLabel != "" {
		tip = mLabel + " · " + p.dir
	}
	projMeta, _ := w.projectManager().Get(project.ProjectID(p.targetID, p.dir))
	if projMeta != nil && projMeta.KindLabel != "" && projMeta.Kind != project.KindGeneric {
		tip = projMeta.KindLabel + " · " + tip
	}

	ui.Box(c).FillWidth().Radius(7).Clip().Children(func() {
		navRow(c, navRowSpec{
			height: 28,
			indent: indent,
			tip:    tip,
			bg: func(st navRowState) ui.Color {
				if st.hover {
					return theme.PillHover(u)
				}
				return ui.Transparent
			},
			click: func() { w.toggleOutlineFold(fk, true) },
			menu: func(m *ui.Menu) {
				w.openProjectSessionMenu(m, p.targetID, p.dir)
				if p.dir != "" && p.dir != "." {
					m.Separator()
					if m.Item(i18n.T("gotta.sidebar.open_in_files")).Chosen() {
						w.OpenProjectInExplorer(p.targetID, p.dir)
					}
					if m.Item(i18n.T("gotta.project.search")).Chosen() {
						w.OpenProjectSearchIn(p.targetID, p.dir)
					}
					if m.Item(i18n.T("gotta.sidebar.open_in_git")).Chosen() {
						w.OpenProjectInGit(p.targetID, p.dir)
					}
				}
				if projMeta != nil {
					if tasks := w.orderedProjectTasks(projMeta); len(tasks) > 0 {
						m.Separator()
						m.Submenu(i18n.T("gotta.project.tasks"), func(sm *ui.Menu) {
							for _, tk := range tasks {
								tk := tk
								if sm.Item(tk.Name).Chosen() {
									w.RunProjectTask(projMeta, tk)
								}
							}
						})
					}
				}
				if p.explicit {
					m.Separator()
					if m.Item(i18n.T("gotta.sidebar.remove_project")).Chosen() {
						w.RemoveProject(p.targetID, p.dir)
					}
				}
			},
			build: func(st navRowState) {
				animChevron(c, open, 9, u.TextMuted.Alpha(0.55))
				folderCol := theme.StatusWorking(u).Alpha(0.78)
				if activeProj {
					folderCol = theme.StatusWorking(u)
				}
				ui.Icon(c, icons.ProjectFolder).Size(14, 14).TextColor(folderCol).Shrink(0)
				nameCol := u.Text.Alpha(0.90)
				if activeProj {
					nameCol = u.Text
				}
				ui.Text(c, p.name).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(600).
					TextColor(nameCol).SingleLine().Ellipsis("…").Grow(1).MinWidth(44)
				if projMeta != nil {
					if kTag, kBg, kFg := projectKindBadgeStyle(u, projMeta.Kind); kTag != "" {
						ui.Row(c).Height(15).Padding(0, 4).Radius(4).Background(kBg).
							Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Children(func() {
							ui.Text(c, kTag).FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(700).
								TextColor(kFg).SingleLine()
						})
					} else {
						ui.Box(c).Size(0, 0)
					}
				} else {
					ui.Box(c).Size(0, 0)
				}
				if mLabel != "" {
					renderEnvBadge(c, u, mLabel)
				} else {
					ui.Box(c).Size(0, 0)
				}

				// Compact paired tools: Files, Git, and + (Terminal / Agents quick-launch)
				actAlpha := float32(0.0)
				if st.hover || activeProj {
					actAlpha = 0.78
				}
				miniTool := func(ic *ui.SVG, tip string, onClick func()) {
					b := ui.Row(c).Size(18, 18).Radius(4).Justify(ui.Center).AlignItems(ui.Center).
						Cursor(ui.CursorPointer).Shrink(0).Tooltip(tip)
					fg := u.TextMuted.Alpha(actAlpha)
					bBg := ui.Transparent
					if b.Hovered() {
						bBg = theme.PillHover(u)
						fg = u.Accent
					}
					animHoverBg(b, "bg", bBg).OnClick(onClick).Children(func() {
						ui.Icon(c, ic).Size(11, 11).TextColor(fg)
					})
				}
				if p.dir != "" && p.dir != "." {
					miniTool(icons.FolderOpen, i18n.T("gotta.sidebar.open_in_files"), func() {
						w.OpenProjectInExplorer(p.targetID, p.dir)
					})
					miniTool(icons.GitBranch, i18n.T("gotta.sidebar.open_in_git"), func() {
						w.OpenProjectInGit(p.targetID, p.dir)
					})
				} else {
					ui.Box(c).Size(0, 0)
					ui.Box(c).Size(0, 0)
				}
				pb := ui.Row(c).Size(18, 18).Radius(4).Justify(ui.Center).AlignItems(ui.Center).
					Cursor(ui.CursorPointer).Shrink(0).Tooltip(i18n.T("gotta.sidebar.new_in_project"))
				plusCol := u.TextMuted.Alpha(0.42)
				if st.hover || activeProj {
					plusCol = u.TextMuted
				}
				pbBg := ui.Transparent
				if pb.Hovered() {
					pbBg = theme.PillHover(u)
					plusCol = u.Accent
				}
				animHoverBg(pb, "bg", pbBg).PopoverMenuButton(func(m *ui.Menu) {
					w.openProjectSessionMenu(m, p.targetID, p.dir)
				}).Children(func() {
					ui.Icon(c, icons.Plus).Size(11, 11).TextColor(plusCol)
				})
			},
		})
	})

	if open {
		// Step past the project's chevron (9) + gap (6) + folder (14) so child
		// session icons sit visibly indented beneath the project name.
		sessIndent := indent + 30
		for _, s := range p.sessions {
			w.navProjectSessionRow(c, u, s, sessIndent+float32(s.depth)*14, true)
		}
		for _, bg := range p.background {
			w.navProjectBackgroundRow(c, u, bg, sessIndent)
		}
	}
}

func (w *Workspace) navProjectSessionRow(c *ui.Context, u *ui.Theme, s sidebarSession, indent float32, allowMatch bool) {
	active := s.tabIdx == w.Active && s.tab != nil
	if s.tab != nil && s.tab.editing {
		ui.Box(c).FillWidth().Radius(7).Clip().Children(func() {
			navRow(c, navRowSpec{
				height: 29,
				indent: indent,
				bg:     func(navRowState) ui.Color { return pillRowActiveBg(u) },
				build: func(navRowState) {
					inp := ui.TextInput(c, &s.tab.editBuf).Grow(1).Height(22).FontSize(fonts.Scale(fonts.SizeCaption)).
						Background(theme.InputBg(u)).Border(1, u.Accent).Radius(5).
						Placeholder(s.tab.Title()).OnSubmit(func() { w.commitTabName(s.tab) })
					if s.tab.editFocus {
						inp.Focus()
						s.tab.editFocus = false
					} else if !inp.Focused() {
						if s.tab.editBuf == s.tab.editOrig {
							w.cancelTabName(s.tab)
						} else {
							w.commitTabName(s.tab)
						}
					}
					inp.HandleInput(func(ev ui.InputEvent) bool {
						if ev.Kind == ui.InputKeyDown && ev.Key == ui.KeyEscape {
							w.cancelTabName(s.tab)
							return true
						}
						return false
					})
				},
			})
		})
		return
	}

	pkSt := theme.CurrentStyle()
	rowRad := pkSt.ControlRadius
	if pkSt.Tab == theme.TabTonalPill {
		rowRad = pkSt.PillRadius
	}
	pgState, pgPct := w.tabProgress(s.tab)
	ui.Box(c).FillWidth().Radius(rowRad).Clip().Children(func() {
		if active && allowMatch {
			plate := ui.Box(c).Key("nav-active-plate").Absolute().Top(0).Bottom(0).Left(0).Right(0).
				Radius(rowRad).Background(pillRowActiveBg(u)).PassThrough().ZIndex(-1).
				Transition(matchPlate(navActiveMatchKey{}))
			if pkSt.Tab == theme.TabRail || pkSt.Tab == theme.TabUnderline {
				barW := float32(2)
				barTop := float32(4)
				if pkSt.Tab == theme.TabUnderline {
					barW = 3
					barTop = 6
				}
				plate.Children(func() {
					ui.Box(c).Absolute().Left(0).Top(barTop).Bottom(barTop).Width(barW).
						Radius(barW / 2).Background(u.Accent).PassThrough()
				})
			}
		} else if active && (pkSt.Tab == theme.TabRail || pkSt.Tab == theme.TabUnderline) {
			barW := float32(2)
			barTop := float32(4)
			if pkSt.Tab == theme.TabUnderline {
				barW = 3
				barTop = 6
			}
			ui.Box(c).Absolute().Left(0).Top(barTop).Bottom(barTop).Width(barW).
				Radius(barW / 2).Background(u.Accent).PassThrough()
		} else {
			ui.Box(c).Size(0, 0)
		}
		if s.depth > 0 {
			railX := indent - 8
			if railX < 4 {
				railX = 4
			}
			ui.Box(c).Absolute().Left(railX).Top(3).Bottom(3).Width(1).
				Background(theme.ChromeDivider(u)).PassThrough()
		} else {
			ui.Box(c).Size(0, 0)
		}
		navRow(c, navRowSpec{
			height: 29,
			indent: indent,
			prep: func(row ui.Element, st *navRowState) {
				if s.tab == nil {
					return
				}
				b := row.Bounds()
				s.tab.stripBounds = b
				s.tab.navBounds = b
				if d := w.paneDrag; d != nil && !d.pending && s.tabIdx != w.Active &&
					rectContains(b, d.x, d.y) {
					st.drop = true
				}
				if d := w.tabDrag; d != nil && !d.pending && d.tab != s.tab &&
					rectContains(b, d.x, d.y) {
					st.drop = true
				}
				row.Drag(s.tabIdx)
				if d := w.tabDrag; d != nil && d.tab == s.tab && !d.pending && w.tabDragSrc == "navRow" && !row.Dragging() {
					d.ended = true
				}
				row.HandleInput(func(ev ui.InputEvent) bool {
					if ev.Kind == ui.InputPointerDown && ev.Button == 0 && b.W > 0 {
						px, py := b.X+ev.X, b.Y+ev.Y
						w.tabDrag = &tabDrag{tab: s.tab, x: px, y: py, pressX: px, pressY: py, t0: time.Now(), pending: true, over: true, hoverTab: -1}
						w.tabDragSrc = "navRow"
						w.watchRelease(120*time.Millisecond, func() {
							if w.tabDrag != nil {
								w.finishTabDrag()
							}
						})
					}
					return false
				})
			},
			bg: func(st navRowState) ui.Color {
				if st.drop {
					return u.Accent.Alpha(0.22)
				}
				if active {
					if allowMatch {
						return ui.Transparent
					}
					return pillRowActiveBg(u)
				}
				if st.hover {
					return theme.PillHover(u)
				}
				return ui.Transparent
			},
			click: func() {
				if s.tabIdx >= 0 && s.tabIdx < len(w.Tabs) {
					w.Activate(s.tabIdx)
					if fp := s.tab.Focused; fp != nil && fp.Leaf != nil {
						if foc, ok := fp.Leaf.(interface{ Focus() }); ok {
							foc.Focus()
						}
					}
				}
			},
			dbl: func() {
				if s.tab != nil {
					w.editTabName(s.tab)
				}
			},
			menu: func(m *ui.Menu) {
				if s.tabIdx >= 0 && s.tabIdx < len(w.Tabs) {
					if s.state == "error" && s.node != nil {
						if ap, ok := s.node.Leaf.(*AgentSessionPane); ok && ap != nil && ap.Sess != nil {
							if m.Item(i18n.T("gotta.sidebar.retry")).Chosen() {
								ap.retryLastTurn(ap.Sess.Snapshot())
							}
							m.Separator()
						}
					}
					w.tabMenu(m, s.tabIdx)
				}
			},
			build: func(st navRowState) {
				if s.agentID != "" {
					ui.Icon(c, icons.ForAgent(s.agentID)).Size(14, 14).
						TextColor(agentBrandColor(u, s.agentID)).Shrink(0)
				} else {
					ic := icons.Terminal
					icCol := u.TextMuted
					if active {
						icCol = u.Text
					}
					if s.tabIdx >= 0 && s.tabIdx < len(w.Tabs) && w.Tabs[s.tabIdx] != nil && w.Tabs[s.tabIdx].Focused != nil {
						switch lp := w.Tabs[s.tabIdx].Focused.Leaf.(type) {
						case *SubagentsBoardPane:
							ic = icons.ListTree
							icCol = u.Accent
						case *SideThreadPane:
							ic = icons.GitBranch
							icCol = u.Accent
							if strings.HasPrefix(lp.ThreadKey, "btw-") {
								ic = icons.Sparkles
								icCol = theme.BadgeTeal(u)
							}
						case *AgentSessionPane:
							ic = icons.ForAgent(lp.AgentID)
							icCol = agentBrandColor(u, lp.AgentID)
						}
					}
					ui.Icon(c, ic).Size(13, 13).TextColor(icCol).Shrink(0)
				}
				fg := u.TextMuted
				weight := 400
				if active || s.state == "blocked" || s.state == "working" || s.unread {
					fg = u.Text.Alpha(0.92)
				}
				if active || s.unread {
					fg = u.Text
					weight = 500
				}
				ui.Text(c, stripInlineBackticks(s.title)).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(weight).
					TextColor(fg).SingleLine().Ellipsis("…").Grow(1).MinWidth(48)

				if s.unread {
					ui.Box(c).Size(6, 6).Radius(3).Background(u.Accent).Shrink(0).
						Tooltip(i18n.T("gotta.sidebar.unread"))
				} else {
					ui.Box(c).Size(0, 0)
				}
				if s.leafCount > 1 {
					ui.Row(c).Padding(1, 5).Radius(5).Background(u.Text.Alpha(0.07)).Shrink(2).Children(func() {
						ui.Text(c, fmt.Sprintf("%d", s.leafCount)).FontSize(fonts.Scale(fonts.SizeBadge)).
							TextColor(u.TextMuted).SingleLine()
					})
				} else {
					ui.Box(c).Size(0, 0)
				}
				renderStatusDot(c, u, s.state)
				pinIcon := icons.Bookmark
				pinCol := u.TextMuted
				pinTip := i18n.T("workspace.tab.pin_tab")
				if s.pinned {
					pinIcon = icons.BookmarkFill
					pinCol = u.Accent
					pinTip = i18n.T("workspace.tab.unpin_tab")
				}
				navActionIconSlot(c, u, st.hover, pinIcon, pinCol, pinTip, func() {
					w.TogglePinTab(s.tabIdx)
				})
				navActionSlot(c, u, st.hover, "×", i18n.T("gotta.outline.close_tab"), func() {
					w.RequestCloseTab(s.tabIdx)
				})
			},
		})
		renderProgressBar(c, u, pgState, pgPct)
	})
}

func (w *Workspace) navProjectBackgroundRow(c *ui.Context, u *ui.Theme, bg sidebarSession, indent float32) {
	isAgent := bg.daemonAgent != nil
	id := ""
	lbl := ""
	cwd := ""
	if isAgent {
		id = bg.daemonAgent.ID
		lbl = bg.daemonAgent.Label
		cwd = bg.daemonAgent.Cwd
	} else if bg.daemonPane != nil {
		id = bg.daemonPane.ID
		lbl = bg.daemonPane.Label
		cwd = bg.daemonPane.Cwd
	}
	pgState, pgPct := 0, -1
	if bg.daemonPane != nil {
		pgState, pgPct = w.daemonPaneProgress(bg.daemonHost, bg.daemonPane.ID)
	}
	ui.Box(c).FillWidth().Radius(7).Clip().Children(func() {
		navRow(c, navRowSpec{
			height: 29,
			indent: indent,
			tip:    cwd,
			bg: func(st navRowState) ui.Color {
				if st.hover {
					return theme.PillHover(u)
				}
				return ui.Transparent
			},
			click: func() {
				if isAgent {
					w.ReattachBackgroundAgent(bg.daemonHost, id)
				} else {
					w.ReattachBackgroundPane(bg.daemonHost, id)
				}
			},
			menu: func(m *ui.Menu) {
				if m.Item(i18n.T("gotta.overview.reattach")).Chosen() {
					if isAgent {
						w.ReattachBackgroundAgent(bg.daemonHost, id)
					} else {
						w.ReattachBackgroundPane(bg.daemonHost, id)
					}
				}
				if m.Item(i18n.T("gotta.daemon.set_label")).Chosen() {
					w.promptTextValue(i18n.T("gotta.daemon.label_title"), lbl, i18n.T("gotta.daemon.label_hint"), i18n.T("gotta.outline.rename"), func(val string) {
						if isAgent {
							w.RenameDaemonAgent(bg.daemonHost, id, val)
						} else {
							w.RenameDaemonPane(bg.daemonHost, id, val)
						}
					})
				}
				m.Separator()
				if m.Item(i18n.T("gotta.overview.kill")).Chosen() {
					if isAgent {
						w.KillBackgroundAgent(bg.daemonHost, id)
					} else {
						w.KillBackgroundPane(bg.daemonHost, id)
					}
				}
			},
			build: func(navRowState) {
				if bg.agentID != "" {
					ui.Icon(c, icons.ForAgent(bg.agentID)).Size(13, 13).
						TextColor(agentBrandColor(u, bg.agentID).Alpha(0.75)).Shrink(0)
				} else {
					ui.Icon(c, icons.Terminal).Size(12, 12).TextColor(u.TextMuted.Alpha(0.65)).Shrink(0)
				}
				ui.Text(c, stripInlineBackticks(bg.title)).FontSize(fonts.Scale(fonts.SizeCaption)).
					TextColor(u.TextMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(64)
				ui.Row(c).Padding(1, 5).Radius(5).Background(u.Text.Alpha(0.06)).Shrink(2).Children(func() {
					ui.Text(c, i18n.T("gotta.sidebar.bg_badge")).FontSize(fonts.Scale(fonts.SizeBadge)).
						TextColor(u.TextMuted).SingleLine()
				})
			},
		})
		renderProgressBar(c, u, pgState, pgPct)
	})
}

type activityItem struct {
	tabIdx        int
	tab           *Tab
	node          *PaneNode
	daemonHost    string
	daemonPaneID  string
	daemonAgentID string
	sessionName   string
	title         string
	agentID       string
	state         string
	msg           string
	where         string
	bucket        string // "attention", "working", "done", "idle"
	progressState int
	progressPct   int
	unread        bool
}

func activityBucketOf(state string) string {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "blocked", "error":
		return "attention"
	case "working", "starting":
		return "working"
	case "done":
		return "done"
	default:
		return "idle"
	}
}

func activityBucketRank(bucket string) int {
	switch bucket {
	case "attention":
		return 0
	case "working":
		return 1
	case "done":
		return 2
	default:
		return 3
	}
}

func activityStateSubRank(state string) int {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "blocked":
		return 0
	case "error":
		return 1
	case "working":
		return 2
	case "starting":
		return 3
	case "done":
		return 4
	default:
		return 5
	}
}

func (w *Workspace) activityItems(q string) []activityItem {
	q = strings.ToLower(strings.TrimSpace(q))
	var out []activityItem
	attachedPanes := map[string]bool{}
	attachedAgents := map[string]bool{}

	for ti, tb := range w.Tabs {
		if tb == nil || isUtilityTab(tb) {
			continue
		}
		for _, n := range tb.Leaves() {
			if n == nil || n.Leaf == nil || isUtilityLeaf(n.Leaf) {
				continue
			}
			h := n.DaemonHost
			if h == "" {
				h = "local"
			}
			if n.DaemonPaneID != "" {
				attachedPanes[h+"\x00"+n.DaemonPaneID] = true
			}
			if n.DaemonAgentID != "" {
				attachedAgents[h+"\x00"+n.DaemonAgentID] = true
			}
			tID, dir := w.leafTargetAndDir(n)
			sessName := projectDisplayName(tID, dir)
			where := w.navPaneWhere(tb, n)
			ag := w.navAgentFor(tb, n)
			agentID, state, msg := "", "", ""
			if ag != nil {
				agentID = ag.name
				state = strings.ToLower(strings.TrimSpace(ag.state))
				msg = ag.msg
			}
			title := strings.TrimSpace(tb.Title())
			if len(tb.Leaves()) > 1 {
				if lbl := firstNonEmpty(n.DaemonLabel, n.paneLabel()); lbl != "" {
					title = lbl
				}
			}
			if st := agentLeafSessionTitle(tb, n); st != "" {
				title = st
			} else if tb.Rename != "" && tb.named {
				title = strings.TrimSpace(tb.Rename)
			} else if msg != "" {
				title = navAgentTitle(msg, title, agentID)
			} else if title == "" {
				title = firstNonEmpty(agentID, sessName, "Terminal")
			}
			if !outlineHit(q, title, agentID, state, msg, where, sessName) {
				continue
			}
			pgSt, pgPct := w.paneProgress(n)
			out = append(out, activityItem{
				tabIdx:        ti,
				tab:           tb,
				node:          n,
				sessionName:   sessName,
				title:         title,
				agentID:       agentID,
				state:         state,
				msg:           msg,
				where:         where,
				bucket:        activityBucketOf(state),
				progressState: pgSt,
				progressPct:   pgPct,
				unread:        tb.Unread,
			})
		}
	}

	if w.daemon != nil {
		for _, host := range w.daemon.hosts {
			snap, ok := w.daemon.snaps[host]
			if !ok || !snap.Connected {
				continue
			}
			where := host
			if host == "local" {
				where = localSourceName()
			}
			for _, p := range snap.Panes {
				if attachedPanes[host+"\x00"+p.ID] {
					continue
				}
				state := strings.ToLower(strings.TrimSpace(p.Status.State))
				agentID := p.Status.App
				title := firstNonEmpty(p.Status.Msg, p.Label, p.Title, p.ID)
				tID := "local"
				if host != "local" {
					tID = "ssh:" + host
				}
				sessName := projectDisplayName(tID, p.Cwd)
				if !outlineHit(q, title, agentID, state, p.Status.Msg, where, sessName, p.ID) {
					continue
				}
				pgSt, pgPct := w.daemonPaneProgress(host, p.ID)
				out = append(out, activityItem{
					tabIdx:        -1,
					daemonHost:    host,
					daemonPaneID:  p.ID,
					sessionName:   sessName,
					title:         title,
					agentID:       agentID,
					state:         state,
					msg:           p.Status.Msg,
					where:         where,
					bucket:        activityBucketOf(state),
					progressState: pgSt,
					progressPct:   pgPct,
				})
			}
			for _, a := range snap.Agents {
				if attachedAgents[host+"\x00"+a.ID] {
					continue
				}
				state := strings.ToLower(strings.TrimSpace(string(a.State)))
				title := daemonAgentDisplayTitle(a)
				tID := a.TargetID
				if host != "local" {
					tID = "ssh:" + host
				}
				sessName := projectDisplayName(tID, a.Cwd)
				if !outlineHit(q, title, a.AgentID, state, a.Activity, where, sessName, a.ID) {
					continue
				}
				out = append(out, activityItem{
					tabIdx:        -1,
					daemonHost:    host,
					daemonAgentID: a.ID,
					sessionName:   sessName,
					title:         title,
					agentID:       a.AgentID,
					state:         state,
					msg:           a.Activity,
					where:         where,
					bucket:        activityBucketOf(state),
				})
			}
		}
	}

	sort.SliceStable(out, func(i, j int) bool {
		ri, rj := activityStateSubRank(out[i].state), activityStateSubRank(out[j].state)
		if ri != rj {
			return ri < rj
		}
		return strings.ToLower(out[i].title) < strings.ToLower(out[j].title)
	})
	return out
}

// navActivityView renders the Rex Activity Mode sidebar grouping live panes
// and agents either by Priority (Needs Attention / Working / Done / Idle) or
// by Session/Project.
func (w *Workspace) navActivityView(c *ui.Context, u *ui.Theme) {
	items := w.activityItems(w.outlineQ())
	sv := settings.Current().Values()
	bySession := strings.EqualFold(strings.TrimSpace(sv.SidebarActivityGroup), "session")
	st := theme.CurrentStyle()

	ui.Scroll(c).Grow(1).Shrink(1).MinHeight(0).FillWidth().ClipY().Children(func() {
		ui.Column(c).FillWidth().Padding(4, 6, 4, 6).Gap(2).Children(func() {
			// Compact header strip: ACTIVITY + count + icon-only Priority/Session group toggle.
			ui.Row(c).Height(navRowHHead).FillWidth().Padding(0, 6).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icons.Activity).Size(12, 12).TextColor(u.Accent).Shrink(0)
				ui.Text(c, i18n.T("gotta.activity.title")).FontSize(fonts.Scale(fonts.SizeCaption)).
					FontWeight(600).TextColor(u.TextMuted).SingleLine().Grow(1).MinWidth(48)
				if len(items) > 0 {
					ui.Text(c, fmt.Sprintf("%d", len(items))).FontSize(fonts.Scale(fonts.SizeBadge)).
						TextColor(u.TextMuted.Alpha(0.75)).SingleLine().Shrink(0)
				} else {
					ui.Box(c).Size(0, 0)
				}
				grpTip := i18n.T("gotta.activity.group_priority")
				grpIcon := icons.LayoutGrid
				grpCol := u.TextMuted.Alpha(0.85)
				grpBtn := ui.Row(c).Size(22, 22).Radius(st.ControlRadius).Justify(ui.Center).AlignItems(ui.Center).
					Cursor(ui.CursorPointer).Shrink(0)
				if bySession {
					grpTip = i18n.T("gotta.activity.group_session")
					grpIcon = icons.ListTree
					grpBtn = grpBtn.Background(theme.PillActive(u))
					grpCol = u.Accent
				} else if grpBtn.Hovered() {
					grpBtn = grpBtn.Background(theme.PillHover(u))
					grpCol = u.Text
				}
				grpBtn.Tooltip(grpTip).Label(grpTip).OnClick(func() {
					w.ToggleActivityGroup()
				}).Children(func() {
					ui.Icon(c, grpIcon).Size(12, 12).TextColor(grpCol)
				})
			})

			if len(items) == 0 {
				w.outlineHint(c, u, i18n.T("gotta.activity.empty"))
				return
			}

			if bySession {
				type sessGrp struct {
					name   string
					rank   int
					items  []activityItem
				}
				byName := map[string]*sessGrp{}
				var order []string
				for _, it := range items {
					name := it.sessionName
					if name == "" {
						name = "Local"
					}
					g, ok := byName[name]
					if !ok {
						g = &sessGrp{name: name, rank: activityBucketRank(it.bucket)}
						byName[name] = g
						order = append(order, name)
					}
					if r := activityBucketRank(it.bucket); r < g.rank {
						g.rank = r
					}
					g.items = append(g.items, it)
				}
				sort.SliceStable(order, func(i, j int) bool {
					gi, gj := byName[order[i]], byName[order[j]]
					if gi.rank != gj.rank {
						return gi.rank < gj.rank
					}
					return strings.ToLower(gi.name) < strings.ToLower(gj.name)
				})
				for _, name := range order {
					g := byName[name]
					w.navActivityGroup(c, u, "act:sess:"+name, g.name, u.Accent, g.items)
				}
				return
			}

			buckets := []struct {
				key   string
				label string
				col   ui.Color
			}{
				{"attention", i18n.T("gotta.activity.needs_attention"), theme.StatusBlocked(u)},
				{"working", i18n.T("gotta.activity.working"), theme.StatusWorking(u)},
				{"done", i18n.T("gotta.activity.done"), theme.StatusDone(u)},
				{"idle", i18n.T("gotta.activity.idle"), theme.StatusIdle(u)},
			}
			for _, b := range buckets {
				var sub []activityItem
				for _, it := range items {
					if it.bucket == b.key {
						sub = append(sub, it)
					}
				}
				if len(sub) == 0 {
					continue
				}
				w.navActivityGroup(c, u, "act:prio:"+b.key, b.label, b.col, sub)
			}
		})
	})
}

func (w *Workspace) navActivityGroup(c *ui.Context, u *ui.Theme, foldKey, title string, dotCol ui.Color, items []activityItem) {
	open := w.foldOpen(foldKey, true)
	ui.Box(c).FillWidth().Radius(6).Clip().Children(func() {
		navRow(c, navRowSpec{
			height: 24,
			indent: 4,
			bg: func(st navRowState) ui.Color {
				if st.hover {
					return theme.PillHover(u)
				}
				return ui.Transparent
			},
			click: func() { w.toggleOutlineFold(foldKey, true) },
			build: func(navRowState) {
				chev := icons.ChevEnd
				if open {
					chev = icons.ChevDown
				}
				ui.Icon(c, chev).Size(9, 9).TextColor(u.TextMuted.Alpha(0.55)).Shrink(0)
				ui.Box(c).Size(6, 6).Radius(3).Background(dotCol).Shrink(0)
				ui.Text(c, title).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(600).
					TextColor(u.TextMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(40)
				ui.Text(c, fmt.Sprintf("%d", len(items))).FontSize(fonts.Scale(fonts.SizeBadge)).
					TextColor(u.TextMuted.Alpha(0.75)).SingleLine().Shrink(0)
			},
		})
	})
	if !open {
		return
	}
	for _, it := range items {
		w.navActivityRow(c, u, it)
	}
}

func (w *Workspace) navActivityRow(c *ui.Context, u *ui.Theme, it activityItem) {
	active := it.tab != nil && it.tabIdx == w.Active && (it.node == nil || it.tab.Focused == it.node)
	activate := func() {
		switch {
		case it.daemonAgentID != "":
			w.ReattachBackgroundAgent(it.daemonHost, it.daemonAgentID)
		case it.daemonPaneID != "":
			w.ReattachBackgroundPane(it.daemonHost, it.daemonPaneID)
		case it.tab != nil:
			w.Activate(it.tabIdx)
			if it.node != nil {
				it.tab.Focused = it.node
				if it.node.Leaf != nil {
					if foc, ok := it.node.Leaf.(interface{ Focus() }); ok {
						foc.Focus()
					}
				}
			}
			w.changed()
		}
	}
	var menu func(*ui.Menu)
	if it.tab != nil && it.tabIdx >= 0 && it.tabIdx < len(w.Tabs) {
		idx := it.tabIdx
		menu = func(m *ui.Menu) { w.tabMenu(m, idx) }
	} else if it.daemonAgentID != "" || it.daemonPaneID != "" {
		item := it
		menu = func(m *ui.Menu) {
			if m.Item(i18n.T("gotta.daemon.reattach")).Chosen() {
				activate()
			}
			m.Separator()
			if m.Item(i18n.T("gotta.daemon.kill_bg")).Chosen() {
				if item.daemonAgentID != "" {
					w.KillBackgroundAgent(item.daemonHost, item.daemonAgentID)
				} else if item.daemonPaneID != "" {
					w.KillBackgroundPane(item.daemonHost, item.daemonPaneID)
				}
			}
		}
	}

	ui.Box(c).FillWidth().Radius(7).Clip().Children(func() {
		navRow(c, navRowSpec{
			height: 29,
			indent: 18,
			tip:    navAgentTooltip(firstNonEmpty(it.agentID, it.title), it.state, it.where, it.msg),
			click:  activate,
			menu:   menu,
			bg: func(st navRowState) ui.Color {
				if active {
					return pillRowActiveBg(u)
				}
				if st.hover {
					return theme.PillHover(u)
				}
				if it.state == "blocked" {
					return theme.StatusBlocked(u).Alpha(0.08)
				}
				return ui.Transparent
			},
			build: func(navRowState) {
				if it.agentID != "" {
					ui.Icon(c, icons.ForAgent(it.agentID)).Size(14, 14).
						TextColor(agentBrandColor(u, it.agentID)).Shrink(0)
				} else {
					ui.Icon(c, icons.Terminal).Size(13, 13).TextColor(u.TextMuted).Shrink(0)
				}
				fg := u.Text.Alpha(0.92)
				if it.bucket == "idle" && !active && !it.unread {
					fg = u.TextMuted
				}
				ui.Text(c, stripInlineBackticks(it.title)).FontSize(fonts.Scale(fonts.SizeCaption)).
					FontWeight(500).TextColor(fg).SingleLine().Ellipsis("…").Grow(1).MinWidth(48)
				if it.unread {
					ui.Box(c).Size(6, 6).Radius(3).Background(u.Accent).Shrink(0)
				} else {
					ui.Box(c).Size(0, 0)
				}
				if it.daemonPaneID != "" || it.daemonAgentID != "" {
					ui.Row(c).Padding(1, 5).Radius(5).Background(u.Text.Alpha(0.06)).Shrink(2).Children(func() {
						ui.Text(c, i18n.T("gotta.sidebar.bg_badge")).FontSize(fonts.Scale(fonts.SizeBadge)).
							TextColor(u.TextMuted).SingleLine()
					})
				} else if it.sessionName != "" {
					ui.Text(c, it.sessionName).FontSize(fonts.Scale(fonts.SizeBadge)).
						TextColor(u.TextMuted.Alpha(0.68)).SingleLine().Ellipsis("…").Shrink(3)
				} else {
					ui.Box(c).Size(0, 0)
				}
				renderStatusDot(c, u, it.state)
			},
		})
		renderProgressBar(c, u, it.progressState, it.progressPct)
	})
}
