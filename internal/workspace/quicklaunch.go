package workspace

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcli"
	"gotta/internal/agentproto"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/theme"
)

type quickLaunchState struct {
	open           bool
	entered        bool
	targetID       string
	cwd            string
	worktree       bool
	machineQuery   string
	wantMachFocus  bool
	machineScroll  ui.ScrollState
	picker         *NewSessionPane
	scroll         ui.ScrollState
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

// OpenNewSession opens the single-canvas 3-column Quick Launch modal
// (Machine -> Directory -> Launch) anchored to the given project or the
// focused project (defaulting to local ~/gotta-scratch).
// It never creates an extra "New Session" tab or forces view switching.
func (w *Workspace) OpenNewSession(targetID, cwd string) {
	w.agentAsk = nil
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
	ql := &quickLaunchState{
		open:     true,
		targetID: tID,
		cwd:      dir,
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
	dm := w.daemonMgrFor()
	if probe, ok := dm.envProbes[targetID]; ok {
		for _, ag := range probe.Agents {
			if ag.Installed {
				installed = append(installed, ag)
			}
		}
		if len(installed) > 0 {
			return installed, nil
		}
	}
	return nil, agentcli.Catalog()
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
	dir := strings.TrimSpace(ql.cwd)
	if ql.picker != nil && (dir == "" || dir == strings.TrimSpace(ql.picker.Cwd)) {
		if d := strings.TrimSpace(ql.picker.activeTargetDir(sel)); d != "" {
			return d
		}
	}
	if dir == "" || dir == "." {
		if ql.targetID == "local" {
			return ensureScratchProjectDir()
		}
		return "~"
	}
	return dir
}

// OpenQuickLaunchMachinesDemo focuses the machine search box for -tags scenes verification.
func (w *Workspace) OpenQuickLaunchMachinesDemo() {
	w.OpenNewSession("ssh:dgx-head", "/home/wangs/llm")
	if w.quickLaunch != nil {
		w.quickLaunch.machineQuery = "dgx"
		w.quickLaunch.wantMachFocus = true
	}
	w.changed()
}

// OpenQuickLaunchPickerDemo populates deterministic folder entries for -tags scenes verification.
func (w *Workspace) OpenQuickLaunchPickerDemo() {
	w.OpenNewSession("ssh:dgx-head", "/home/wangs/workspace")
	ql := w.quickLaunch
	if ql == nil || ql.picker == nil {
		return
	}
	ql.picker.dirBack = []string{"/home/wangs"}
	ql.picker.dirSelected = "llm"
	ql.picker.OpenDirPickerForScene("/home/wangs/workspace", []string{".cache", ".config", "hg", "llm", "sm", "warp-go"}, "")
	ql.picker.wantDirFocus = false
	w.changed()
}

func (w *Workspace) quickLaunchCommit(ql *quickLaunchState, agentID string, useCLI bool) {
	sel := w.quickLaunchTarget(ql.targetID)
	dir := w.quickLaunchActiveDir(ql, sel)
	tID := ql.targetID
	wt := ql.worktree && tID == "local" && agentID != ""
	if dir != "" && tID != "" && !isScratchProject(tID, dir) {
		w.AddProject(tID, dir)
	}
	label := ""
	binPath := ""
	if agentID != "" {
		if pre, ok := agentcli.FindPreset(agentID); ok {
			label = pre.Name
		}
		if probe, ok := w.daemonMgrFor().envProbes[tID]; ok {
			for _, ag := range probe.Agents {
				if ag.Preset.ID == agentID && ag.Installed {
					binPath = ag.Path
					break
				}
			}
		}
	}
	w.CloseNewSessionModal()
	w.launchQuickSession(LaunchAgentRequest{
		TargetID:   tID,
		AgentID:    agentID,
		BinaryPath: binPath,
		Cwd:        dir,
		Label:      label,
		Placement:  "tab",
	}, useCLI, wt)
}

func (w *Workspace) quickLaunchMachineColumn(c *ui.Context, u *ui.Theme, st theme.Style, ql *quickLaunchState, targets []envTarget) {
	q := strings.ToLower(strings.TrimSpace(ql.machineQuery))

	ui.Column(c).Width(196).FillHeight().Shrink(0).Background(theme.ChromeBg(u)).Padding(8, 7).Gap(6).Children(func() {
		ui.Row(c).FillWidth().Height(26).Padding(0, 7).Gap(5).Radius(5).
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
							Radius(5).AlignItems(ui.Center).Cursor(ui.CursorPointer)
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
							if tgt.Probed {
								cnt := 0
								for _, ag := range tgt.Probe.Agents {
									if ag.Installed {
										cnt++
									}
								}
								ui.Row(c).Width(14).Justify(ui.End).AlignItems(ui.Center).Shrink(0).Children(func() {
									ui.Text(c, fmt.Sprintf("%d", cnt)).Font(fonts.Family).
										FontSize(fonts.Scale(fonts.SizeBadge - 1)).
										TextColor(u.TextMuted.Alpha(0.8)).SingleLine()
								})
							} else {
								ui.Box(c).Size(14, 12).Shrink(0)
							}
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

func (w *Workspace) quickLaunchActionColumn(c *ui.Context, u *ui.Theme, st theme.Style, ql *quickLaunchState, sel envTarget, curDir string) {
	installed, fallback := w.quickLaunchAgents(ql.targetID)
	scratchDir := scratchProjectDir()

	ui.Column(c).Width(256).FillHeight().Shrink(0).Children(func() {
		ui.Scroll(c).TrackScroll(&ql.scroll).FillWidth().Grow(1).Shrink(1).Children(func() {
			ui.Column(c).FillWidth().Padding(8, 8).Gap(2).Children(func() {
				// Terminal row (1-click launch)
				termLbl := i18n.T("gotta.quicklaunch.terminal")
				termRow := ui.Row(c).FillWidth().Height(34).Padding(0, 9).Gap(8).Radius(st.ControlRadius).
					AlignItems(ui.Center).Cursor(ui.CursorPointer)
				termBg := ui.Transparent
				if termRow.Hovered() {
					termBg = theme.PillHover(u)
				}
				termRow = animHoverBg(termRow, "bg", termBg)
				termRow.OnClick(func() {
					w.quickLaunchCommit(ql, "", false)
				}).Children(func() {
					ui.Icon(c, icons.Terminal).Size(14, 14).TextColor(u.TextMuted).Shrink(0)
					ui.Text(c, termLbl).FontSize(fonts.Scale(fonts.SizeCaption)).
						FontWeight(500).TextColor(u.Text).Grow(1).SingleLine()
					ui.Text(c, "Shell").Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
						TextColor(u.TextMuted.Alpha(0.7)).SingleLine().Shrink(0)
				})

				ui.Box(c).FillWidth().Height(1).Margin(4, 4).Background(theme.ChromeDivider(u))

				renderAgentRow := func(pre agentcli.Preset, version string) {
					row := ui.Row(c).FillWidth().Height(34).Padding(0, 9).Gap(4).Radius(st.ControlRadius).
						AlignItems(ui.Center)
					rowBg := ui.Transparent
					if row.Hovered() {
						rowBg = theme.PillHover(u)
					}
					row = animHoverBg(row, "bg", rowBg)
					row.Children(func() {
						hit := ui.Row(c).Grow(1).MinWidth(0).FillHeight().Gap(8).
							AlignItems(ui.Center).Cursor(ui.CursorPointer)
						if version != "" {
							hit = hit.Tooltip(pre.Name + " " + version)
						}
						hit.OnClick(func() {
							w.quickLaunchCommit(ql, pre.ID, false)
						}).Children(func() {
							ui.Icon(c, icons.ForAgent(pre.ID)).Size(14, 14).TextColor(u.Accent).Shrink(0)
							ui.Text(c, pre.Name).FontSize(fonts.Scale(fonts.SizeCaption)).
								FontWeight(500).TextColor(u.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
							if pre.SupportsStructured() {
								ui.Row(c).Height(16).Padding(0, 5).Radius(st.BadgeRadius).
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
							cliBtn := ui.Row(c).Height(20).Padding(0, 5).Radius(st.ControlRadius).
								AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
								Tooltip(i18n.T("gotta.quicklaunch.cli_mode")).
								Label(pre.Name + " CLI")
							cliFg := u.TextMuted
							if cliBtn.Hovered() {
								cliBtn = cliBtn.Background(u.Text.Alpha(0.10))
								cliFg = u.Text
							}
							cliBtn.OnClick(func() {
								w.quickLaunchCommit(ql, pre.ID, true)
							}).Children(func() {
								ui.Text(c, "CLI").Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 2)).
									FontWeight(600).TextColor(cliFg).SingleLine()
							})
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
			})
		})

		ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))
		ui.Row(c).FillWidth().Height(34).Padding(0, 8).Gap(4).
			AlignItems(ui.Center).Background(theme.ChromeBg(u)).Children(func() {
			pathDisp := shortHeaderPath(curDir)
			if isScratchProject(ql.targetID, curDir) {
				pathDisp = "~/gotta-scratch"
			}
			if pathDisp == "" {
				pathDisp = scratchDir
			}
			ui.Text(c, pathDisp).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
				TextColor(u.TextMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").Tooltip(curDir)

			if sel.Kind == agentcli.EnvLocal {
				wtTip := i18n.T("gotta.quicklaunch.worktree_tip")
				wtBtn := ui.Row(c).Size(22, 22).Radius(st.ControlRadius).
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
					ui.Icon(c, icons.GitBranch).Size(11, 11).TextColor(wtFg)
				})
			}

			resTip := i18n.T("gotta.composer.resume")
			resBtn := ui.Row(c).Size(22, 22).Radius(st.ControlRadius).
				Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
				Tooltip(resTip).Label(resTip)
			if resBtn.Hovered() {
				resBtn = resBtn.Background(theme.PillHover(u))
			}
			resBtn.PopoverMenuButton(func(m *ui.Menu) {
				saved := agentproto.DefaultHistory().ListResumableInScope("", ql.targetID, curDir, "", true, 12)
				if len(saved) == 0 {
					m.Item(i18n.T("gotta.composer.no_sessions_dir")).Disabled(true)
					return
				}
				for _, ss := range saved {
					ss := ss
					lbl := ss.Title
					if lbl == "" {
						lbl = ss.SessionID
					}
					if ss.AgentID != "" {
						lbl = fmt.Sprintf("[%s] %s", ss.AgentID, lbl)
					}
					if m.Item(lbl).Chosen() {
						tID, dir, agID, tok := ql.targetID, curDir, ss.AgentID, ss.ResumeToken()
						w.CloseNewSessionModal()
						w.launchQuickSession(LaunchAgentRequest{
							TargetID:        tID,
							AgentID:         agID,
							Cwd:             dir,
							ResumeSessionID: tok,
							Placement:       "tab",
						}, false, false)
					}
				}
			}).Children(func() {
				ui.Icon(c, icons.History).Size(11, 11).TextColor(u.TextMuted)
			})

			hubTip := i18n.T("gotta.env.sidebar_hub")
			hubBtn := ui.Row(c).Size(22, 22).Radius(st.ControlRadius).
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
				ui.Icon(c, icons.Settings).Size(11, 11).TextColor(u.TextMuted)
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
	if ql.picker == nil {
		ql.picker = w.newQuickLaunchPicker(ql.targetID, ql.cwd)
	}
	curDir := w.quickLaunchActiveDir(ql, sel)
	ql.cwd = curDir
	machLbl := sel.Name
	if machLbl == "" {
		machLbl = i18n.T("gotta.env.local_name")
	}

	ui.Overlay(c, func() {
		modalBackdrop(c, func() {
			ui.Box(c).Absolute().Top(0).Bottom(0).Left(0).Right(0).
				Background(ui.RGBA(0, 0, 0, modalScrimAlpha(0.36))).
				OnClick(func() { w.CloseNewSessionModal() })

			ui.Row(c).Absolute().Top(0).Bottom(0).Left(0).Right(0).
				Padding(44, 24).Justify(ui.Center).AlignItems(ui.Start).PassThrough().Children(func() {
				card := ui.Column(c).Grow(1).Shrink(1).MaxWidth(880).Height(500).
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
					// Top bar: title + live target summary + Close icon
					ui.Row(c).FillWidth().Height(40).Padding(0, 12, 0, 14).Gap(8).
						AlignItems(ui.Center).Background(theme.ChromeBg(u)).Children(func() {
						ui.Text(c, i18n.T("gotta.quicklaunch.title")).
							FontSize(fonts.Scale(fonts.SizeBody - 1)).FontWeight(600).
							TextColor(u.Text).SingleLine().Shrink(0)
						targetSummary := machLbl + "  ·  " + shortHeaderPath(curDir)
						if isScratchProject(ql.targetID, curDir) {
							targetSummary = machLbl + "  ·  " + i18n.T("gotta.project.scratch")
						}
						ui.Text(c, targetSummary).Font(fonts.Family).
							FontSize(fonts.Scale(fonts.SizeBadge - 1)).
							TextColor(u.TextMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).
							Tooltip(curDir)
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

					// Single-canvas 3-column flow: 1. Machine -> 2. Directory/Project -> 3. Launch
					ui.Row(c).FillWidth().Grow(1).Shrink(1).MinHeight(0).Children(func() {
						w.quickLaunchMachineColumn(c, u, st, ql, targets)
						ui.Box(c).Width(1).FillHeight().Background(theme.ChromeDivider(u)).Shrink(0)
						ui.Box(c).Grow(1).MinWidth(0).FillHeight().Children(func() {
							ql.picker.renderDirColumn(c, u, sel)
						})
						ui.Box(c).Width(1).FillHeight().Background(theme.ChromeDivider(u)).Shrink(0)
						w.quickLaunchActionColumn(c, u, st, ql, sel, curDir)
					})
				})
			})
		})
	})
}
