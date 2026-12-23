package workspace

import (
	"sort"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcli"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/settings"
	"gotta/internal/sshconfig"
	"gotta/internal/theme"
)

type agentLaunchAsk struct {
	open                bool
	targetID            string // "local", "wsl:<distro>", "ssh:<host>"
	agentID             string // "" = plain shell, else preset ID
	agentPickedManually bool
	cwd                 string
	label               string
	prompt              string
	yolo                bool
	placement           string // "tab", "split-right", "split-below"
}

type remoteDaemonAsk struct {
	open bool
	host string
}

func (w *Workspace) agentLaunchDialog(c *ui.Context) {
	d := w.agentAsk
	if d == nil || !d.open {
		return
	}
	u := c.Theme()
	targets := w.ListEnvTargets()
	var selTarget envTarget
	found := false
	for _, tgt := range targets {
		if tgt.ID == d.targetID {
			selTarget = tgt
			found = true
			break
		}
	}
	if !found && len(targets) > 0 {
		selTarget = targets[0]
		d.targetID = selTarget.ID
	}
	if !d.agentPickedManually && selTarget.Probed && d.agentID != "" {
		d.agentID = pickInstalledAgent(selTarget.Probe.Agents, d.agentID)
	}

	agents := selTarget.Probe.Agents
	if len(agents) == 0 {
		for _, p := range agentcli.Catalog() {
			agents = append(agents, agentcli.DetectedAgent{Preset: p})
		}
	}
	sorted := make([]agentcli.DetectedAgent, len(agents))
	copy(sorted, agents)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Installed != sorted[j].Installed {
			return sorted[i].Installed
		}
		return false
	})

	selectedPath := ""
	for _, ag := range sorted {
		if ag.Preset.ID == d.agentID {
			selectedPath = ag.Path
			break
		}
	}

	submit := func() {
		req := LaunchAgentRequest{
			TargetID:   d.targetID,
			AgentID:    d.agentID,
			BinaryPath: selectedPath,
			Cwd:        d.cwd,
			Label:      d.label,
			Prompt:     d.prompt,
			Yolo:       d.yolo,
			Placement:  d.placement,
		}
		d.open = false
		if req.AgentID != "" {
			settings.Current().Set(func(v *settings.Values) { v.DefaultAgent = req.AgentID })
		}
		w.LaunchAgent(req)
		w.changed()
	}

	quickDirs, _ := w.suggestedCwdForTarget(selTarget.ID)

	ui.Modal(c, &d.open, func() {
		dialogColumn(c).Width(560).Gap(12).Children(func() {
			// Header row: title + link to centralized Environments & Agents Hub
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Column(c).Grow(1).Gap(2).Children(func() {
					ui.Text(c, i18n.T("gotta.agent.launch_title")).FontSize(fonts.Scale(dialogTitleSize)).Bold()
					ui.Text(c, i18n.T("gotta.agent.launch_sub")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted)
				})
				mgr := ui.Row(c).Padding(5, 10).Radius(6).Background(theme.PillActive(u)).
					Border(1, theme.PillActiveBorder(u)).Cursor(ui.CursorPointer)
				if mgr.Hovered() {
					mgr = mgr.Background(u.Accent.Alpha(0.24))
				}
				mgr.OnClick(func() {
					tid := d.targetID
					d.open = false
					w.OpenMachinesSettings(tid)
				}).Children(func() {
					ui.Text(c, i18n.T("gotta.env.manage_link")).FontSize(fonts.Scale(fonts.SizeBadge)).
						FontWeight(600).TextColor(u.Accent).SingleLine()
				})
			})

			// Step 1: Target Environment (Local | WSL | SSH — compact inline + overflow menu)
			ui.Column(c).FillWidth().Gap(5).Children(func() {
				ui.Text(c, i18n.T("gotta.env.target_label")).FontSize(fonts.Scale(fonts.SizeCaption)).
					FontWeight(600).TextColor(u.TextMuted)
				var inline, overflow []envTarget
				sshShown := 0
				for _, tgt := range targets {
					if tgt.Kind != agentcli.EnvSSH || tgt.ID == d.targetID || tgt.Online || sshShown < 2 {
						inline = append(inline, tgt)
						if tgt.Kind == agentcli.EnvSSH && tgt.ID != d.targetID && !tgt.Online {
							sshShown++
						}
					} else {
						overflow = append(overflow, tgt)
					}
				}
				selectEnv := func(id string) {
					d.targetID = id
					d.agentPickedManually = false
					_, d.cwd = w.suggestedCwdForTarget(id)
					if _, ok := w.daemonMgrFor().envProbes[id]; !ok {
						w.ProbeEnvironment(id)
					}
					w.changed()
				}
				ui.Row(c).FillWidth().Wrap().Gap(6).Children(func() {
					for _, tgt := range inline {
						tgt := tgt
						sel := d.targetID == tgt.ID
						pill := ui.Row(c).Padding(5, 10).Gap(6).Radius(6).AlignItems(ui.Center).Cursor(ui.CursorPointer)
						fg := u.TextMuted
						if sel {
							pill = pill.Background(theme.PillActive(u)).Border(1, u.Accent)
							fg = u.Text
						} else {
							pill = pill.Background(theme.InputBg(u)).Border(1, theme.CardBorder(u))
							if pill.Hovered() {
								pill = pill.Background(theme.PillHover(u))
								fg = u.Text
							}
						}
						dot := u.TextMuted.Alpha(0.5)
						if tgt.Probing {
							dot = theme.StatusWorking(u)
						} else if tgt.Online {
							dot = theme.StatusDone(u)
						}
						pill.OnClick(func() {
							selectEnv(tgt.ID)
						}).Children(func() {
							ui.Box(c).Size(6, 6).Radius(3).Background(dot).Shrink(0)
							ui.Text(c, tgt.Name).FontSize(fonts.Scale(fonts.SizeCaption)).
								FontWeight(600).TextColor(fg).SingleLine()
							if tgt.Kind != agentcli.EnvLocal {
								ui.Text(c, strings.ToUpper(tgt.Kind)).FontSize(fonts.Scale(fonts.SizeBadge)).
									TextColor(u.TextMuted).SingleLine()
							}
						})
					}
					if len(overflow) > 0 {
						morePill := ui.Row(c).Padding(5, 10).Radius(6).AlignItems(ui.Center).
							Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).Cursor(ui.CursorPointer)
						if morePill.Hovered() {
							morePill = morePill.Background(theme.PillHover(u))
						}
						morePill.Menu(func(m *ui.Menu) {
							for _, ot := range overflow {
								ot := ot
								lbl := ot.Name
								if ot.Detail != "" {
									lbl += "  (" + ot.Detail + ")"
								}
								if m.Item(lbl).Chosen() {
									selectEnv(ot.ID)
								}
							}
						}).Children(func() {
							ui.Text(c, i18n.T("gotta.env.more_hosts", len(overflow))).
								FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted).SingleLine()
						})
					}
				})
			})

			// Step 2: Agent selection on the selected machine (with probed versions)
			ui.Column(c).FillWidth().Gap(5).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Text(c, i18n.T("gotta.env.agent_label")).FontSize(fonts.Scale(fonts.SizeCaption)).
						FontWeight(600).TextColor(u.TextMuted).Grow(1)
					if selTarget.Probing {
						ui.Text(c, i18n.T("gotta.env.probing")).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.Accent)
					}
					shellBtn := ui.Row(c).Padding(2, 8).Radius(5).Cursor(ui.CursorPointer)
					if d.agentID == "" {
						shellBtn = shellBtn.Background(theme.PillActive(u)).Border(1, u.Accent)
					} else {
						shellBtn = shellBtn.Background(theme.InputBg(u)).Border(1, theme.CardBorder(u))
					}
					shellBtn.OnClick(func() {
						d.agentID = ""
						d.agentPickedManually = true
						w.changed()
					}).Children(func() {
						ui.Text(c, i18n.T("gotta.env.plain_shell")).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.Text)
					})
				})

				for off := 0; off < len(sorted); off += 3 {
					end := min(off+3, len(sorted))
					ui.Row(c).FillWidth().Gap(6).Children(func() {
						for _, a := range sorted[off:end] {
							a := a
							sel := d.agentID == a.Preset.ID
							bg := theme.InputBg(u)
							fg := u.TextMuted
							bdr := theme.CardBorder(u)
							if a.Installed {
								fg = u.Text
							}
							if sel {
								bg = theme.PillActive(u)
								fg = u.Text
								bdr = u.Accent
							}
							card := ui.Column(c).Grow(1).MinWidth(0).Padding(7, 10).Gap(2).Radius(6).
								Background(bg).Border(1, bdr).Cursor(ui.CursorPointer)
							card.OnClick(func() {
								d.agentID = a.Preset.ID
								d.agentPickedManually = true
								w.changed()
							}).Children(func() {
								ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
									icCol := u.TextMuted
									if a.Installed {
										icCol = u.Accent
									}
									ui.Icon(c, icons.ForAgent(a.Preset.ID)).Size(13, 13).TextColor(icCol).Shrink(0)
									ui.Text(c, a.Preset.Name).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(600).
										TextColor(fg).SingleLine().Ellipsis("…").Grow(1).MinWidth(32)
								})
								sub := i18n.T("gotta.agent.missing_tag")
								subCol := u.TextMuted
								if a.Installed {
									if a.Version != "" {
										sub = "v" + strings.TrimPrefix(a.Version, "v")
									} else {
										sub = i18n.T("gotta.env.installed")
									}
									subCol = theme.StatusDone(u)
								}
								ui.Text(c, sub).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(subCol).SingleLine().Ellipsis("…")
							})
						}
						for pad := end - off; pad < 3; pad++ {
							ui.Box(c).Grow(1).MinWidth(0)
						}
					})
				}
			})

			// Step 3: Directory & Rex Label
			ui.Column(c).FillWidth().Gap(5).Children(func() {
				ui.Text(c, i18n.T("gotta.env.cwd_label")).FontSize(fonts.Scale(fonts.SizeCaption)).
					FontWeight(600).TextColor(u.TextMuted)
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					ui.TextInput(c, &d.cwd).Grow(1).Placeholder(i18n.T("gotta.env.cwd_hint")).
						FontSize(fonts.Scale(dialogInputSize)).Radius(6).Background(theme.InputBg(u)).Border(1, theme.CardBorder(u))
					if selTarget.Kind == agentcli.EnvLocal {
						if ui.Button(c, i18n.T("gotta.env.browse_dir")).Clicked() {
							def := resolveLocalAgentCwd(d.cwd)
							go func() {
								paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
									Title:       i18n.T("gotta.env.browse_dir"),
									DefaultPath: def,
									Directory:   true,
								})
								if err == nil && len(paths) > 0 {
									w.post(func() {
										d.cwd = paths[0]
										w.changed()
									})
								}
							}()
						}
					}
					ui.TextInput(c, &d.label).Width(130).Placeholder(i18n.T("gotta.env.label_field")).
						FontSize(fonts.Scale(dialogInputSize)).Radius(6).Background(theme.InputBg(u)).Border(1, theme.CardBorder(u))
				})
				if len(quickDirs) > 0 {
					ui.Row(c).FillWidth().Wrap().Gap(6).Children(func() {
						limit := min(len(quickDirs), 4)
						for _, qd := range quickDirs[:limit] {
							qd := qd
							ch := ui.Row(c).Padding(2, 7).Radius(5).Background(theme.InputBg(u)).
								Border(1, theme.CardBorder(u)).Cursor(ui.CursorPointer)
							if ch.Hovered() {
								ch = ch.Background(theme.PillHover(u))
							}
							ch.OnClick(func() {
								d.cwd = qd
								w.changed()
							}).Children(func() {
								ui.Text(c, shortHeaderPath(qd)).FontSize(fonts.Scale(fonts.SizeBadge)).
									TextColor(u.TextMuted).SingleLine()
							})
						}
					})
				}
			})

			// Step 4: Initial Prompt & Placement
			ui.Column(c).FillWidth().Gap(4).Children(func() {
				ui.Text(c, i18n.T("gotta.agent.prompt_label")).FontSize(fonts.Scale(fonts.SizeCaption)).
					FontWeight(600).TextColor(u.TextMuted)
				ui.TextInput(c, &d.prompt).AutoFocus().FillWidth().
					Placeholder(i18n.T("gotta.agent.prompt_hint")).FontSize(fonts.Scale(dialogInputSize)).
					Radius(6).Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).OnSubmit(submit)
			})

			ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
				ui.Row(c).Padding(2).Gap(2).Radius(7).Background(theme.TrayBg(u)).Children(func() {
					for _, pl := range []struct{ id, key string }{
						{"tab", "gotta.env.place_tab"},
						{"split-right", "gotta.env.place_right"},
						{"split-below", "gotta.env.place_below"},
					} {
						pl := pl
						active := d.placement == pl.id || (d.placement == "" && pl.id == "tab")
						b := ui.Row(c).Padding(4, 8).Radius(5).Cursor(ui.CursorPointer)
						fg := u.TextMuted
						if active {
							b = b.Background(theme.TrayChip(u))
							fg = u.Text
						}
						b.OnClick(func() {
							d.placement = pl.id
							w.changed()
						}).Children(func() {
							ui.Text(c, i18n.T(pl.key)).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).TextColor(fg).SingleLine()
						})
					}
				})
				ui.Checkbox(c, &d.yolo, i18n.T("gotta.agent.yolo"))
			})

			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, i18n.T("common.cancel")).Clicked() {
					d.open = false
				}
				if ui.PrimaryButton(c, i18n.T("gotta.agent.launch_btn")).Clicked() {
					submit()
				}
			})
		})
	})
	if !d.open {
		w.agentAsk = nil
	}
}

func (w *Workspace) remoteDaemonDialog(c *ui.Context) {
	d := w.remAsk
	if d == nil || !d.open {
		return
	}
	u := c.Theme()
	knownHosts := sshconfig.Hosts(sshconfig.ConfigFile())

	submit := func() {
		host := d.host
		d.open = false
		w.ConnectRemoteDaemon(host)
		w.changed()
	}

	ui.Modal(c, &d.open, func() {
		dialogColumn(c).Width(420).Children(func() {
			ui.Text(c, i18n.T("gotta.daemon.connect_ssh_title")).FontSize(fonts.Scale(dialogTitleSize)).Bold()
			ui.Text(c, i18n.T("gotta.daemon.connect_ssh_hint")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted)
			ui.TextInput(c, &d.host).AutoFocus().FillWidth().
				Placeholder("user@host or ~/.ssh/config alias").FontSize(fonts.Scale(dialogInputSize)).OnSubmit(submit)

			if len(knownHosts) > 0 {
				ui.Row(c).FillWidth().Wrap().Gap(6).Children(func() {
					limit := min(len(knownHosts), 6)
					for _, h := range knownHosts[:limit] {
						alias := h.Alias
						ui.Row(c).Padding(4, 8).Radius(4).Background(u.Background).Border(1, theme.CardBorder(u)).
							Cursor(ui.CursorPointer).OnClick(func() {
							d.host = alias
							w.changed()
						}).Children(func() {
							ui.Text(c, alias).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.Text).SingleLine()
						})
					}
				})
			}

			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, i18n.T("common.cancel")).Clicked() {
					d.open = false
				}
				if ui.PrimaryButton(c, i18n.T("gotta.outline.connect")).Clicked() {
					submit()
				}
			})
		})
	})
	if !d.open {
		w.remAsk = nil
	}
}
