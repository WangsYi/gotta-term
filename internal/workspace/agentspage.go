package workspace

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcli"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/settings"
	"gotta/internal/termview"
	"gotta/internal/theme"
)

// AgentsPane is the centralized multi-environment Agents & Machines hub
// (Local, WSL distros, Remote SSH hosts): shows detected coding-agent CLIs,
// probed versions, Gotta skill states, daemon status, and an integrated launch
// studio.
type AgentsPane struct {
	W                   *Workspace
	TargetID            string // "local", "wsl:<distro>", "ssh:<host>"
	AgentID             string // "" = plain shell, else preset ID
	agentPickedManually bool
	Cwd                 string
	Label               string
	Prompt              string
	Yolo                bool
	Placement           string // "tab", "split-right", "split-below"
	scroll              ui.ScrollState
}

// NewAgentsPane creates the studio leaf centered on targetID.
func NewAgentsPane(w *Workspace, targetID string) *AgentsPane {
	if targetID == "" {
		targetID, _ = w.focusedEnvAndCwd()
	}
	sel := settings.Current().Values().DefaultAgent
	if sel == "" {
		sel = "claude"
	}
	_, cwd := w.suggestedCwdForTarget(targetID)
	return &AgentsPane{
		W:         w,
		TargetID:  targetID,
		AgentID:   sel,
		Cwd:       cwd,
		Placement: "tab",
	}
}

func (a *AgentsPane) Title() string { return i18n.T("gotta.agents_hub.title") }
func (a *AgentsPane) CWD() string   { return a.Cwd }
func (a *AgentsPane) Close()        {}
func (a *AgentsPane) Exited() bool  { return false }
func (a *AgentsPane) OnExit(func()) {}

// OpenAgentsPage opens or focuses the singleton Agents & Environments Hub tab,
// probing the selected environment (and all local/WSL targets if unprobed).
func (w *Workspace) OpenAgentsPage(targetID string) {
	if targetID == "" {
		targetID, _ = w.focusedEnvAndCwd()
	}
	for i, t := range w.Tabs {
		for _, n := range t.Leaves() {
			if ap, ok := n.Leaf.(*AgentsPane); ok {
				if targetID != "" {
					ap.TargetID = targetID
					if ap.Cwd == "" {
						_, ap.Cwd = w.suggestedCwdForTarget(targetID)
					}
				}
				t.Focused = n
				w.Activate(i)
				if _, ok := w.daemonMgrFor().envProbes[ap.TargetID]; !ok {
					w.ProbeEnvironment(ap.TargetID)
				}
				return
			}
		}
	}
	ap := NewAgentsPane(w, targetID)
	t := NewTabWith(ap)
	t.Space = w.spaceForTab(w.curSpaceKey(), t)
	w.Tabs = append(w.Tabs, t)
	w.Activate(len(w.Tabs) - 1)
	w.ProbeAllEnvironments()
	if _, ok := w.daemonMgrFor().envProbes[ap.TargetID]; !ok {
		w.ProbeEnvironment(ap.TargetID)
	}
	if w.invalidate != nil {
		w.invalidate()
	}
}

func (w *Workspace) focusedEnvAndCwd() (targetID, cwd string) {
	targetID = "local"
	if tp := w.focusedTerm(); tp != nil && tp.Sess != nil {
		cwd = tp.Sess.CWD()
		switch {
		case tp.Sess.SSHHost != "":
			targetID = "ssh:" + tp.Sess.SSHHost
		case tp.Sess.InlineSSH() != nil && tp.Sess.InlineSSH().Host != "":
			targetID = "ssh:" + tp.Sess.InlineSSH().Host
		case strings.HasPrefix(tp.Sess.ShellID(), "wsl:"):
			targetID = tp.Sess.ShellID()
		}
	}
	if at := w.ActiveTab(); at != nil && at.Focused != nil && at.Focused.DaemonHost != "" && at.Focused.DaemonHost != "local" {
		targetID = "ssh:" + at.Focused.DaemonHost
	}
	return targetID, cwd
}

func (w *Workspace) suggestedCwdForTarget(targetID string) ([]string, string) {
	dm := w.daemonMgrFor()
	focTarget, focCwd := w.focusedEnvAndCwd()

	var quick []string
	seen := map[string]bool{}
	add := func(d string) {
		d = strings.TrimSpace(d)
		if d == "" {
			return
		}
		key := strings.TrimRight(strings.ReplaceAll(d, `\`, `/`), `/`)
		if key == "" {
			key = "/"
		}
		key = strings.ToLower(key)
		if seen[key] {
			return
		}
		seen[key] = true
		quick = append(quick, d)
	}

	if targetID == focTarget && focCwd != "" {
		if targetID == "local" {
			add(resolveLocalAgentCwd(focCwd))
		} else {
			add(resolvePOSIXCwd(focCwd))
		}
	}
	for _, d := range dm.recentDirs[targetID] {
		add(d)
	}
	if p, ok := dm.envProbes[targetID]; ok && p.HomeDir != "" {
		add(p.HomeDir)
	}
	if targetID == "local" {
		if home, err := os.UserHomeDir(); err == nil {
			add(home)
		}
	} else {
		add("~")
	}
	def := ""
	if len(quick) > 0 {
		def = quick[0]
	}
	return quick, def
}

// View renders the two-column Environments & Agents studio.
func (a *AgentsPane) View(c *ui.Context) ui.Element {
	u := c.Theme()
	w := a.W
	targets := w.ListEnvTargets()
	var sel envTarget
	found := false
	for _, tgt := range targets {
		if tgt.ID == a.TargetID {
			sel = tgt
			found = true
			break
		}
	}
	if !found && len(targets) > 0 {
		sel = targets[0]
		a.TargetID = sel.ID
	}
	if !a.agentPickedManually && sel.Probed && a.AgentID != "" {
		a.AgentID = pickInstalledAgent(sel.Probe.Agents, a.AgentID)
	}

	return ui.Row(c).Fill().Background(u.Background).Children(func() {
		a.envRail(c, u, targets)
		ui.Box(c).Width(1).FillHeight().Background(theme.ChromeDivider(u))
		a.envStudio(c, u, sel)
	})
}

func (a *AgentsPane) envRail(c *ui.Context, u *ui.Theme, targets []envTarget) {
	w := a.W
	ui.Column(c).Width(236).FillHeight().Background(theme.SidebarBg(u)).Children(func() {
		ui.Row(c).Height(42).FillWidth().Padding(0, 10, 0, 14).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("gotta.env.rail_title")).FontSize(fonts.Scale(fonts.SizeItem)).
				FontWeight(600).TextColor(u.Text).SingleLine().Grow(1)
			refBtn := ui.Row(c).Size(26, 26).Radius(6).Justify(ui.Center).AlignItems(ui.Center).
				Cursor(ui.CursorPointer).Tooltip(i18n.T("gotta.env.refresh_all"))
			fg := u.TextMuted
			if refBtn.Hovered() {
				refBtn = refBtn.Background(theme.PillHover(u))
				fg = u.Text
			}
			refBtn.OnClick(func() {
				w.ProbeAllEnvironments()
			}).Children(func() {
				ui.Icon(c, icons.Refresh).Size(13, 13).TextColor(fg)
			})
		})
		ui.Box(c).Height(1).FillWidth().Background(theme.ChromeDivider(u))

		ui.Scroll(c).Grow(1).Shrink(1).MinHeight(0).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Padding(8, 8).Gap(2).Children(func() {
				groups := []struct {
					kind string
					key  string
				}{
					{agentcli.EnvLocal, "gotta.env.group_local"},
					{agentcli.EnvWSL, "gotta.env.group_wsl"},
					{agentcli.EnvSSH, "gotta.env.group_ssh"},
				}
				for _, g := range groups {
					var list []envTarget
					for _, t := range targets {
						if t.Kind == g.kind {
							list = append(list, t)
						}
					}
					if len(list) == 0 {
						continue
					}
					ui.Row(c).Padding(8, 8, 3, 8).Children(func() {
						ui.Text(c, i18n.T(g.key)).FontSize(fonts.Scale(fonts.SizeBadge)).
							FontWeight(600).TextColor(u.TextMuted).SingleLine()
					})
					for _, tgt := range list {
						a.envRailRow(c, u, tgt)
					}
				}
			})
		})

		ui.Box(c).Height(1).FillWidth().Background(theme.ChromeDivider(u))
		ui.Row(c).Height(40).FillWidth().Padding(0, 10).AlignItems(ui.Center).Children(func() {
			addSSH := ui.Row(c).FillWidth().Height(28).Padding(0, 8).Gap(6).Radius(6).
				AlignItems(ui.Center).Cursor(ui.CursorPointer)
			if addSSH.Hovered() {
				addSSH = addSSH.Background(theme.PillHover(u))
			}
			addSSH.OnClick(func() {
				w.OpenRemoteDaemonDialog()
			}).Children(func() {
				ui.Icon(c, icons.Plus).Size(13, 13).TextColor(u.Accent)
				ui.Text(c, i18n.T("gotta.daemon.connect_ssh")).FontSize(fonts.Scale(fonts.SizeCaption)).
					TextColor(u.TextMuted).SingleLine().Ellipsis("…")
			})
		})
	})
}

func (a *AgentsPane) envRailRow(c *ui.Context, u *ui.Theme, tgt envTarget) {
	active := a.TargetID == tgt.ID
	row := ui.Row(c).FillWidth().Height(32).Padding(0, 8).Gap(8).Radius(7).
		AlignItems(ui.Center).Cursor(ui.CursorPointer)
	if active {
		if u.Dark {
			row = row.Background(theme.PillActive(u))
		} else {
			row = row.Background(u.Background).Border(1, theme.CardBorder(u))
		}
	} else if row.Hovered() {
		row = row.Background(theme.PillHover(u))
	}
	dotCol := u.TextMuted.Alpha(0.5)
	if tgt.Online {
		dotCol = theme.StatusDone(u)
	}
	if tgt.Probing {
		dotCol = theme.StatusWorking(u)
	}
	ic := icons.Monitor
	switch tgt.Kind {
	case agentcli.EnvWSL:
		ic = icons.Terminal
	case agentcli.EnvSSH:
		ic = icons.Globe
	}
	installed := 0
	for _, ag := range tgt.Probe.Agents {
		if ag.Installed {
			installed++
		}
	}
	row.OnClick(func() {
		a.selectTarget(tgt.ID)
	}).Children(func() {
		ui.Icon(c, ic).Size(13, 13).TextColor(func() ui.Color {
			if active {
				return u.Accent
			}
			return u.TextMuted
		}())
		nameCol := u.TextMuted
		wt := 500
		if active {
			nameCol = u.Text
			wt = 600
		}
		ui.Text(c, tgt.Name).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(wt).
			TextColor(nameCol).SingleLine().Ellipsis("…").Grow(1).MinWidth(48)
		ui.Box(c).Size(6, 6).Radius(3).Background(dotCol).Shrink(0)
		if tgt.Probed {
			ui.Text(c, fmt.Sprintf("%d/%d", installed, len(agentcli.Catalog()))).
				FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine().Shrink(0)
		}
	})
}

func (a *AgentsPane) selectTarget(id string) {
	if a.TargetID == id {
		return
	}
	a.TargetID = id
	a.agentPickedManually = false
	_, a.Cwd = a.W.suggestedCwdForTarget(id)
	a.W.ProbeEnvironment(id)
	a.W.changed()
}

func pickInstalledAgent(agents []agentcli.DetectedAgent, current string) string {
	for _, ag := range agents {
		if ag.Preset.ID == current && ag.Installed {
			return current
		}
	}
	for _, ag := range agents {
		if ag.Installed {
			return ag.Preset.ID
		}
	}
	return current
}

func (a *AgentsPane) envStudio(c *ui.Context, u *ui.Theme, sel envTarget) {
	ui.Scroll(c).TrackScroll(&a.scroll).Grow(1).Shrink(1).MinWidth(0).FillHeight().Children(func() {
		ui.Row(c).FillWidth().Justify(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MaxWidth(880).Padding(22, 28, 32, 28).Gap(20).Children(func() {
				a.envSummaryCard(c, u, sel)
				a.envAgentsSection(c, u, sel)
				a.envComposerCard(c, u, sel)
			})
		})
	})
}

func (a *AgentsPane) envSummaryCard(c *ui.Context, u *ui.Theme, sel envTarget) {
	w := a.W
	ui.Column(c).FillWidth().Padding(16, 18).Gap(10).Radius(10).
		Background(u.Surface).Border(1, theme.CardBorder(u)).Children(func() {
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).Gap(4).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, sel.Name).FontSize(fonts.Scale(17)).FontWeight(600).TextColor(u.Text).SingleLine()
					ui.Row(c).Padding(2, 7).Radius(5).Background(theme.PillActive(u)).Children(func() {
						ui.Text(c, strings.ToUpper(sel.Kind)).FontSize(fonts.Scale(fonts.SizeBadge)).
							FontWeight(600).TextColor(u.Accent).SingleLine()
					})
					if sel.Probe.OS != "" || sel.Probe.Arch != "" {
						meta := strings.TrimSpace(sel.Probe.OS + " " + sel.Probe.Arch)
						ui.Text(c, meta).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted).SingleLine()
					}
				})
				sub := sel.Detail
				if sel.Probe.HomeDir != "" && sel.Probe.HomeDir != sel.Detail {
					if sub != "" {
						sub += " · "
					}
					sub += "HOME " + sel.Probe.HomeDir
				}
				if sub != "" {
					ui.Text(c, sub).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted).SingleLine().Ellipsis("…")
				}
			})

			ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
				if sel.Kind == agentcli.EnvSSH && (sel.Snap == nil || !sel.Snap.Connected) {
					if ui.Button(c, i18n.T("gotta.env.connect_daemon")).Clicked() {
						w.ConnectRemoteDaemon(sel.Name)
					}
				}
				refLabel := i18n.T("gotta.env.refresh")
				if sel.Probing {
					refLabel = i18n.T("gotta.env.probing")
				}
				if ui.Button(c, refLabel).Disabled(sel.Probing).Clicked() {
					w.ProbeEnvironment(sel.ID)
				}
				if ui.Button(c, i18n.T("gotta.env.install_skills")).Clicked() {
					w.InstallEnvSkills(sel.ID, nil)
				}
			})
		})

		if sel.Probe.Err != "" {
			ui.Row(c).FillWidth().Padding(8, 10).Radius(6).Background(theme.StatusError(u).Alpha(0.12)).Children(func() {
				ui.Text(c, sel.Probe.Err).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(theme.StatusError(u))
			})
		}
	})
}

func (a *AgentsPane) envAgentsSection(c *ui.Context, u *ui.Theme, sel envTarget) {
	agents := sel.Probe.Agents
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

	installedCnt := 0
	for _, ag := range sorted {
		if ag.Installed {
			installedCnt++
		}
	}

	ui.Column(c).FillWidth().Gap(10).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, i18n.T("gotta.env.agents_section")).FontSize(fonts.Scale(fonts.SizeItem)).
				FontWeight(600).TextColor(u.Text).SingleLine()
			ui.Text(c, fmt.Sprintf("%d / %d", installedCnt, len(sorted))).
				FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted).SingleLine()
			ui.Spacer(c)
			if sel.Probing {
				ui.Text(c, i18n.T("gotta.env.probing")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.Accent).SingleLine()
			}
		})

		for off := 0; off < len(sorted); off += 2 {
			end := min(off+2, len(sorted))
			ui.Row(c).FillWidth().Gap(10).Children(func() {
				for _, ag := range sorted[off:end] {
					a.envAgentCard(c, u, sel, ag)
				}
				if end-off == 1 {
					ui.Box(c).Grow(1).MinWidth(0)
				}
			})
		}
	})
}

func (a *AgentsPane) envAgentCard(c *ui.Context, u *ui.Theme, sel envTarget, ag agentcli.DetectedAgent) {
	selected := a.AgentID == ag.Preset.ID
	bg := u.Surface
	bdr := theme.CardBorder(u)
	if selected {
		bg = theme.PillActive(u)
		bdr = u.Accent
	} else if !ag.Installed {
		bg = theme.SidebarBg(u)
	}
	card := ui.Column(c).Grow(1).MinWidth(0).Padding(12, 14).Gap(6).Radius(8).
		Background(bg).Border(1, bdr).Cursor(ui.CursorPointer)
	if !selected && card.Hovered() {
		card = card.Background(theme.PillHover(u))
	}
	card.OnClick(func() {
		a.AgentID = ag.Preset.ID
		a.agentPickedManually = true
		if a.Label == "" {
			a.Label = ag.Preset.ID
		}
		a.W.changed()
	}).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			icCol := u.TextMuted
			if ag.Installed {
				icCol = u.Accent
			}
			ui.Icon(c, icons.ForAgent(ag.Preset.ID)).Size(15, 15).TextColor(icCol).Shrink(0)
			nameCol := u.TextMuted
			if ag.Installed {
				nameCol = u.Text
			}
			ui.Text(c, ag.Preset.Name).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(600).
				TextColor(nameCol).SingleLine().Grow(1).MinWidth(40)

			// Version or missing pill
			if ag.Installed {
				ver := ag.Version
				if ver == "" {
					ver = i18n.T("gotta.env.installed")
				} else {
					ver = "v" + strings.TrimPrefix(ver, "v")
				}
				ui.Row(c).Padding(2, 6).Radius(5).Background(theme.StatusDone(u).Alpha(0.14)).Shrink(0).Children(func() {
					ui.Text(c, ver).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
						TextColor(theme.StatusDone(u)).SingleLine()
				})
			} else {
				ui.Row(c).Padding(2, 6).Radius(5).Background(theme.PillHover(u)).Shrink(0).Children(func() {
					ui.Text(c, i18n.T("gotta.agent.missing_tag")).FontSize(fonts.Scale(fonts.SizeBadge)).
						TextColor(u.TextMuted).SingleLine()
				})
			}
		})

		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			pathText := ag.Path
			if pathText == "" && sel.Probed {
				pathText = i18n.T("gotta.env.not_found_in_path")
			} else if pathText == "" {
				pathText = i18n.T("gotta.env.click_refresh")
			}
			ui.Text(c, pathText).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).
				SingleLine().Ellipsis("…").Grow(1).MinWidth(40)

			if ag.Preset.SkillRelPath != "" {
				skText := i18n.T("gotta.env.skill_none")
				skCol := u.TextMuted
				if ag.SkillCurrent {
					skText = i18n.T("gotta.env.skill_ok")
					skCol = theme.StatusDone(u)
				} else if ag.SkillInstalled {
					skText = i18n.T("gotta.env.skill_outdated")
					skCol = theme.StatusBlocked(u)
				}
				ui.Text(c, skText).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(skCol).SingleLine().Shrink(0)
			}
		})
	})
}

func (a *AgentsPane) envComposerCard(c *ui.Context, u *ui.Theme, sel envTarget) {
	w := a.W
	quickDirs, _ := w.suggestedCwdForTarget(sel.ID)

	selectedPath := ""
	agentLabel := i18n.T("gotta.env.plain_shell")
	if a.AgentID != "" {
		if p, ok := agentcli.FindPreset(a.AgentID); ok {
			agentLabel = p.Name
		}
		for _, ag := range sel.Probe.Agents {
			if ag.Preset.ID == a.AgentID {
				selectedPath = ag.Path
				break
			}
		}
	}

	launch := func() {
		settings.Current().Set(func(v *settings.Values) {
			if a.AgentID != "" {
				v.DefaultAgent = a.AgentID
			}
		})
		w.LaunchAgent(LaunchAgentRequest{
			TargetID:   sel.ID,
			AgentID:    a.AgentID,
			BinaryPath: selectedPath,
			Cwd:        a.Cwd,
			Label:      a.Label,
			Prompt:     a.Prompt,
			Yolo:       a.Yolo,
			Placement:  a.Placement,
		})
	}

	ui.Column(c).FillWidth().Padding(16, 18).Gap(12).Radius(10).
		Background(u.Surface).Border(1, theme.CardBorder(u)).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, i18n.T("gotta.env.launch_composer")).FontSize(fonts.Scale(fonts.SizeItem)).
				FontWeight(600).TextColor(u.Text).SingleLine().Grow(1)
			ui.Text(c, sel.Name+" · "+agentLabel).FontSize(fonts.Scale(fonts.SizeCaption)).
				TextColor(u.Accent).FontWeight(600).SingleLine()

			shellChip := ui.Row(c).Padding(3, 8).Radius(5).Cursor(ui.CursorPointer)
			if a.AgentID == "" {
				shellChip = shellChip.Background(theme.PillActive(u)).Border(1, u.Accent)
			} else {
				shellChip = shellChip.Background(theme.InputBg(u)).Border(1, theme.CardBorder(u))
			}
			shellChip.OnClick(func() {
				a.AgentID = ""
				a.agentPickedManually = true
				w.changed()
			}).Children(func() {
				ui.Text(c, i18n.T("gotta.env.plain_shell")).FontSize(fonts.Scale(fonts.SizeBadge)).
					TextColor(u.Text).SingleLine()
			})
		})

		// Working Directory + Browse (local) + quick chips
		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Text(c, i18n.T("gotta.env.cwd_label")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted)
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.TextInput(c, &a.Cwd).Grow(1).Placeholder(i18n.T("gotta.env.cwd_hint")).
					FontSize(fonts.Scale(fonts.SizeItem)).Radius(6).Background(theme.InputBg(u)).Border(1, theme.CardBorder(u))
				if sel.Kind == agentcli.EnvLocal {
					if ui.Button(c, i18n.T("gotta.env.browse_dir")).Clicked() {
						def := resolveLocalAgentCwd(a.Cwd)
						go func() {
							paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
								Title:       i18n.T("gotta.env.browse_dir"),
								DefaultPath: def,
								Directory:   true,
							})
							if err == nil && len(paths) > 0 {
								w.post(func() {
									a.Cwd = paths[0]
									w.changed()
								})
							}
						}()
					}
				}
			})
			if len(quickDirs) > 0 {
				ui.Row(c).FillWidth().Gap(6).Children(func() {
					limit := min(len(quickDirs), 4)
					for _, qd := range quickDirs[:limit] {
						qd := qd
						chip := ui.Row(c).Padding(3, 8).Radius(5).Background(theme.InputBg(u)).
							Border(1, theme.CardBorder(u)).Cursor(ui.CursorPointer)
						if chip.Hovered() {
							chip = chip.Background(theme.PillHover(u))
						}
						chip.OnClick(func() {
							a.Cwd = qd
							w.changed()
						}).Children(func() {
							ui.Text(c, shortHeaderPath(qd)).FontSize(fonts.Scale(fonts.SizeBadge)).
								TextColor(u.TextMuted).SingleLine()
						})
					}
				})
			}
		})

		// Label + Initial Prompt row
		ui.Row(c).FillWidth().Gap(10).Children(func() {
			ui.Column(c).Width(200).Gap(4).Children(func() {
				ui.Text(c, i18n.T("gotta.env.label_field")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted)
				ui.TextInput(c, &a.Label).FillWidth().Placeholder(i18n.T("gotta.daemon.label_hint")).
					FontSize(fonts.Scale(fonts.SizeItem)).Radius(6).Background(theme.InputBg(u)).Border(1, theme.CardBorder(u))
			})
			ui.Column(c).Grow(1).Gap(4).Children(func() {
				ui.Text(c, i18n.T("gotta.agent.prompt_label")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted)
				ui.TextInput(c, &a.Prompt).FillWidth().Placeholder(i18n.T("gotta.agent.prompt_hint")).
					FontSize(fonts.Scale(fonts.SizeItem)).Radius(6).Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
					OnSubmit(launch)
			})
		})

		// Placement + YOLO + Launch CTA
		ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Padding(2).Gap(2).Radius(7).Background(theme.TrayBg(u)).Children(func() {
				places := []struct {
					id  string
					key string
				}{
					{"tab", "gotta.env.place_tab"},
					{"split-right", "gotta.env.place_right"},
					{"split-below", "gotta.env.place_below"},
				}
				for _, pl := range places {
					pl := pl
					active := a.Placement == pl.id || (a.Placement == "" && pl.id == "tab")
					b := ui.Row(c).Padding(4, 9).Radius(5).Cursor(ui.CursorPointer)
					fg := u.TextMuted
					if active {
						b = b.Background(theme.TrayChip(u))
						fg = u.Text
					}
					b.OnClick(func() {
						a.Placement = pl.id
						w.changed()
					}).Children(func() {
						ui.Text(c, i18n.T(pl.key)).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).TextColor(fg).SingleLine()
					})
				}
			})
			ui.Checkbox(c, &a.Yolo, i18n.T("gotta.agent.yolo"))
			ui.Spacer(c)
			if ui.PrimaryButton(c, i18n.T("gotta.agent.launch_btn")).Clicked() {
				launch()
			}
		})
	})
}

var _ = (*termview.Pane)(nil)
