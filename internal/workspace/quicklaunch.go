package workspace

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcli"
	"gotta/internal/agentproto"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/theme"
)

type quickLaunchState struct {
	open     bool
	entered  bool
	targetID string
	cwd      string
	worktree bool
	browsing bool
	picker   *NewSessionPane
	scroll   ui.ScrollState
}

// OpenNewSession opens the Orca-style floating Quick Launch modal anchored to
// the given project (or the focused project, defaulting to local ~/gotta-scratch).
// It never creates an extra "New Session" tab.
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
	w.quickLaunch.browsing = false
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

func (w *Workspace) quickLaunchTarget(targetID string) envTarget {
	for _, tgt := range w.ListEnvTargets() {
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

func (w *Workspace) quickLaunchOpenPicker(ql *quickLaunchState) {
	sel := w.quickLaunchTarget(ql.targetID)
	ns := NewNewSessionPane(w, ql.targetID, ql.cwd)
	ns.embedPicker = true
	ns.browsingDir = true
	ns.wantDirFocus = true
	ns.loadDirEntries(sel, ql.cwd)
	ql.picker = ns
	ql.browsing = true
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

func (w *Workspace) quickLaunchCommit(ql *quickLaunchState, agentID string, useCLI bool) {
	dir := strings.TrimSpace(ql.cwd)
	if ql.browsing && ql.picker != nil && strings.TrimSpace(ql.picker.browseDir) != "" {
		dir = strings.TrimSpace(ql.picker.browseDir)
	}
	tID := ql.targetID
	wt := ql.worktree && tID == "local" && agentID != ""
	if dir == "" || dir == "." {
		if tID == "local" {
			dir = ensureScratchProjectDir()
		}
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

func (w *Workspace) quickLaunchOverlay(c *ui.Context, _ *theme.Theme) {
	ql := w.quickLaunch
	if ql == nil || !ql.open {
		return
	}
	u := c.Theme()
	st := theme.CurrentStyle()
	sel := w.quickLaunchTarget(ql.targetID)
	_, projects := w.sidebarProjects("")
	scratchDir := scratchProjectDir()

	curDir := ql.cwd
	if ql.browsing && ql.picker != nil && strings.TrimSpace(ql.picker.browseDir) != "" {
		curDir = strings.TrimSpace(ql.picker.browseDir)
	}
	projName := projectDisplayName(ql.targetID, curDir)
	envChip := shortProjectEnvLabel(ql.targetID)

	ui.Overlay(c, func() {
		ui.Box(c).Fill().Material(glass.Blur{Radius: 2.0}).Children(func() {
			ui.Box(c).Absolute().Top(0).Bottom(0).Left(0).Right(0).
				Background(ui.RGBA(0, 0, 0, 0.36)).
				OnClick(func() { w.CloseNewSessionModal() })

			ui.Row(c).Absolute().Top(0).Bottom(0).Left(0).Right(0).
				Padding(48, 24).Justify(ui.Center).AlignItems(ui.Start).PassThrough().Children(func() {
				cardW := float32(480)
				if ql.browsing {
					cardW = 580
				}
				card := ui.Column(c).Grow(1).Shrink(1).MaxWidth(cardW).MaxHeight(560).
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
					// 1. Header: Project selector + Close icon
					ui.Row(c).FillWidth().Height(46).Padding(0, 12).Gap(8).
						AlignItems(ui.Center).Background(theme.ChromeBg(u)).Children(func() {
						projBtn := ui.Row(c).Height(30).Padding(0, 10).Gap(6).Radius(st.ControlRadius).
							Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
							AlignItems(ui.Center).Cursor(ui.CursorPointer).Grow(1).MinWidth(0)
						if projBtn.Hovered() {
							projBtn = projBtn.Background(theme.PillHover(u))
						}
						projBtn.PopoverMenuButton(func(m *ui.Menu) {
							scLbl := i18n.T("gotta.project.scratch") + "  ·  ~/gotta-scratch"
							if m.Item(scLbl).Checked(isScratchProject(ql.targetID, curDir)).Chosen() {
								ql.targetID = "local"
								ql.cwd = ensureScratchProjectDir()
								ql.browsing = false
								ql.picker = nil
								w.ProbeEnvironment("local")
								w.changed()
							}
							if len(projects) > 0 {
								m.Separator()
								for _, pr := range projects {
									pr := pr
									lbl := pr.name
									if pr.envLabel != "" {
										lbl += "  ·  " + pr.envLabel
									}
									chk := w.sameProject(pr.targetID, pr.dir, ql.targetID, curDir)
									if m.Item(lbl).Checked(chk).Chosen() {
										ql.targetID = pr.targetID
										ql.cwd = pr.dir
										ql.browsing = false
										ql.picker = nil
										w.ProbeEnvironment(pr.targetID)
										w.changed()
									}
								}
							}
							// Machines (switch machine -> browse its folder)
							targets := w.ListEnvTargets()
							if len(targets) > 1 {
								m.Separator()
								for _, tgt := range targets {
									tgt := tgt
									if tgt.ID == "local" {
										continue
									}
									lbl := i18n.T("gotta.quicklaunch.other_folder") + "  (" + tgt.Name + ")"
									if m.Item(lbl).Chosen() {
										ql.targetID = tgt.ID
										_, ql.cwd = w.suggestedCwdForTarget(tgt.ID)
										if ql.cwd == "" {
											ql.cwd = "~"
										}
										w.ProbeEnvironment(tgt.ID)
										w.quickLaunchOpenPicker(ql)
									}
								}
							}
							m.Separator()
							if m.Item(i18n.T("gotta.quicklaunch.other_folder")).Chosen() {
								if ql.targetID == "local" {
									go func() {
										paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
											Parent:      w.Win,
											Title:       i18n.T("gotta.env.browse_dir"),
											DefaultPath: resolveLocalAgentCwd(curDir),
											Directory:   true,
										})
										if err == nil && len(paths) > 0 {
											w.post(func() {
												ql.cwd = paths[0]
												ql.browsing = false
												ql.picker = nil
												w.changed()
											})
										}
									}()
								} else {
									w.quickLaunchOpenPicker(ql)
								}
							}
						}).Children(func() {
							ui.Icon(c, icons.ProjectFolder).Size(14, 14).TextColor(u.Accent).Shrink(0)
							ui.Text(c, projName).FontSize(fonts.Scale(fonts.SizeCaption)).
								FontWeight(600).TextColor(u.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(40)
							if envChip != "" {
								ui.Text(c, envChip).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
									TextColor(u.TextMuted).SingleLine().Shrink(0)
							}
							ui.Icon(c, icons.ChevDown).Size(11, 11).TextColor(u.TextMuted).Shrink(0)
						})

						clsTip := i18n.T("gotta.widget.cancel")
						clsBtn := ui.Row(c).Size(28, 28).Radius(st.ControlRadius).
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

					// Optional embedded folder picker (opened only via "Browse folder…")
					if ql.browsing && ql.picker != nil {
						ui.Column(c).FillWidth().Padding(8, 12).Children(func() {
							ql.picker.renderUnifiedDirPicker(c, u, sel)
						})
						if !ql.picker.browsingDir {
							ql.cwd = ql.picker.Cwd
							ql.browsing = false
							ql.picker = nil
						}
						ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))
					}

					// 2. Direct 1-click Launch List: Terminal + Agents (default mode + CLI chip)
					installed, fallback := w.quickLaunchAgents(ql.targetID)
					ui.Scroll(c).TrackScroll(&ql.scroll).FillWidth().Grow(1).Shrink(1).MaxHeight(380).Children(func() {
						ui.Column(c).FillWidth().Padding(8, 10).Gap(3).Children(func() {
							// Terminal row
							termLbl := i18n.T("gotta.quicklaunch.terminal")
							termRow := ui.Row(c).FillWidth().Height(36).Padding(0, 10).Gap(10).Radius(st.ControlRadius).
								AlignItems(ui.Center).Cursor(ui.CursorPointer)
							if termRow.Hovered() {
								termRow = termRow.Background(theme.PillHover(u))
							}
							termRow.OnClick(func() {
								w.quickLaunchCommit(ql, "", false)
							}).Children(func() {
								ui.Icon(c, icons.Terminal).Size(15, 15).TextColor(u.TextMuted).Shrink(0)
								ui.Text(c, termLbl).FontSize(fonts.Scale(fonts.SizeBody - 1)).
									FontWeight(500).TextColor(u.Text).Grow(1).SingleLine()
								ui.Text(c, "Shell").Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
									TextColor(u.TextMuted.Alpha(0.7)).SingleLine().Shrink(0)
							})

							ui.Box(c).FillWidth().Height(1).Margin(4, 4).Background(theme.ChromeDivider(u))

							renderAgentRow := func(pre agentcli.Preset, version string) {
								row := ui.Row(c).FillWidth().Height(36).Padding(0, 10).Gap(6).Radius(st.ControlRadius).
									AlignItems(ui.Center)
								if row.Hovered() {
									row = row.Background(theme.PillHover(u))
								}
								row.Children(func() {
									hit := ui.Row(c).Grow(1).MinWidth(0).FillHeight().Gap(10).
										AlignItems(ui.Center).Cursor(ui.CursorPointer)
									hit.OnClick(func() {
										w.quickLaunchCommit(ql, pre.ID, false)
									}).Children(func() {
										ui.Icon(c, icons.ForAgent(pre.ID)).Size(15, 15).TextColor(u.Accent).Shrink(0)
										ui.Text(c, pre.Name).FontSize(fonts.Scale(fonts.SizeBody - 1)).
											FontWeight(500).TextColor(u.Text).SingleLine().Shrink(0)
										if version != "" {
											ui.Text(c, version).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
												TextColor(u.TextMuted.Alpha(0.65)).SingleLine().Shrink(1).Ellipsis("…")
										}
										ui.Spacer(c)
										if pre.SupportsStructured() {
											ui.Row(c).Height(18).Padding(0, 6).Radius(st.BadgeRadius).
												Background(theme.BadgeTeal(u)).AlignItems(ui.Center).Shrink(0).Children(func() {
												ui.Text(c, pre.ProtocolBadge()).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
													FontWeight(600).TextColor(theme.BadgeTealText(u)).SingleLine()
											})
										}
									})
									if pre.SupportsStructured() {
										cliBtn := ui.Row(c).Height(22).Padding(0, 7).Radius(st.ControlRadius).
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
											ui.Text(c, "CLI").Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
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

					// 3. Quiet icon-only footer
					ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))
					ui.Row(c).FillWidth().Height(34).Padding(0, 12).Gap(6).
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
						}

						resTip := i18n.T("gotta.composer.resume")
						resBtn := ui.Row(c).Size(24, 24).Radius(st.ControlRadius).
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
							ui.Icon(c, icons.History).Size(12, 12).TextColor(u.TextMuted)
						})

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
				})
			})
		})
	})
}
