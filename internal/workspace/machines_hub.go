package workspace

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcfg"
	"gotta/internal/agentcli"
	"gotta/internal/fonts"
	"gotta/internal/gateway"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/theme"
)

const (
	hubTabAgents  = 0
	hubTabPool    = 1
	hubTabGateway = 2
)

// SetMachinesHubTab selects the active tab inside Settings -> Agents & Machines
// (0 = Agents & Login, 1 = Provider Pool, 2 = Local Gateway).
func (w *Workspace) SetMachinesHubTab(tab int) {
	if w.settingsPane == nil {
		return
	}
	ap := w.settingsPane.ensureAgentsPane("")
	ap.hubTab = tab
	w.changed()
}

// SetMachinesHubAgent selects an agent inside Settings -> Agents & Machines.
func (w *Workspace) SetMachinesHubAgent(id string) {
	if w.settingsPane == nil {
		return
	}
	ap := w.settingsPane.ensureAgentsPane("")
	ap.AgentID = id
	ap.agentPickedManually = true
	ap.hubTab = hubTabAgents
	w.changed()
}

// OpenMachinesModelPopupForScene opens a specific grouped model picker popup.
func (w *Workspace) OpenMachinesModelPopupForScene(key string) {
	if w.settingsPane == nil {
		return
	}
	ap := w.settingsPane.ensureAgentsPane("")
	ap.modelPopup.openKey = key
	ap.modelPopup.openFlag = true
	ap.modelPopup.query = ""
	ap.modelPopup.group = ""
	ap.modelPopup.wantFocus = true
	w.changed()
}

// SeedPoolDemoForScene populates the global pool with a sample provider if empty
// (used only by -tags scenes visual verification).
func (w *Workspace) SeedPoolDemoForScene() {
	pool := w.ensureGlobalPool()
	if len(pool.Providers) == 0 {
		if pre, ok := agentcfg.FindProviderPreset("openrouter"); ok {
			pool.Providers = []agentcfg.ProviderConfig{
				{
					ID:      pre.ID,
					Name:    pre.Name,
					BaseURL: pre.BaseURL,
					API:     pre.API,
					EnvKey:  pre.EnvKey,
					Models:  append([]agentcfg.ModelEntry(nil), pre.Models[:min(6, len(pre.Models))]...),
				},
			}
			pool.DefaultModel = pre.ID + "/" + pre.Models[0].ID
			if len(pre.Models) > 1 {
				pool.SetRoleModel(agentcfg.SlotFast, pre.ID+"/"+pre.Models[1].ID)
			}
			pool.SetRoleModel(agentcfg.SlotAdvisor, pre.ID+"/"+pre.Models[0].ID)
		}
	}
	if w.settingsPane != nil {
		ap := w.settingsPane.ensureAgentsPane("")
		ap.poolUI.selectedIdx = 0
	}
	w.changed()
}

func (a *AgentsPane) renderMachinesHub(c *ui.Context, u *ui.Theme) {
	w := a.W
	targets := w.ListEnvTargets()
	sel, agentID := a.resolveEffectiveTargetAndAgent(targets)
	pool := a.ensurePoolUIState()
	snap := w.gatewaySnapshot()
	st := theme.CurrentStyle()

	installedCnt := 0
	for _, ag := range sel.Probe.Agents {
		if ag.Installed {
			installedCnt++
		}
	}

	ui.Column(c).FillWidth().Grow(1).Shrink(1).MinWidth(0).MinHeight(0).Gap(12).Bind(&a.studioHnd).Children(func() {
		// Row 1: Single compact machine bar + live gateway status pill
		a.renderHubMachineBar(c, u, st, targets, sel, installedCnt, pool, snap)

		// Row 2: Clean 3-tab segmented switcher (Agents & Login | Provider Pool | Local Gateway)
		a.renderHubTabBar(c, u, st, installedCnt, pool, snap)

		// Active tab body (fills remaining modal height with independent scroll per column)
		switch a.hubTab {
		case hubTabPool:
			a.renderHubPoolTab(c, u, st, sel, pool)
		case hubTabGateway:
			a.renderHubGatewayTab(c, u, st, sel, pool, snap)
		default:
			a.renderHubAgentsTab(c, u, st, sel, agentID, pool, snap)
		}
	})
}

func (a *AgentsPane) renderHubMachineBar(
	c *ui.Context,
	u *ui.Theme,
	st theme.Style,
	targets []envTarget,
	sel envTarget,
	installedCnt int,
	pool *agentcfg.PoolConfig,
	snap gateway.Snapshot,
) {
	w := a.W
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		selIcon := icons.Monitor
		switch sel.Kind {
		case agentcli.EnvWSL:
			selIcon = icons.Terminal
		case agentcli.EnvSSH:
			selIcon = icons.Globe
		}
		selDot := u.TextMuted.Alpha(0.5)
		if sel.Online {
			selDot = theme.StatusDone(u)
		}
		if sel.Probing {
			selDot = theme.StatusWorking(u)
		}

		metaTip := sel.Detail
		if sel.Probe.OS != "" || sel.Probe.Arch != "" {
			osArch := strings.TrimSpace(sel.Probe.OS + " " + sel.Probe.Arch)
			if metaTip != "" {
				metaTip = osArch + " · " + metaTip
			} else {
				metaTip = osArch
			}
		}
		if sel.Probe.HomeDir != "" && sel.Probe.HomeDir != sel.Detail {
			metaTip += " · HOME " + sel.Probe.HomeDir
		}

		picker := ui.Row(c).Grow(0).Shrink(1).MinWidth(256).MaxWidth(400).Height(32).Padding(0, 11).Gap(8).
			AlignItems(ui.Center).Cursor(ui.CursorPointer).Tooltip(metaTip)
		picker = applyControlChrome(picker, u, st, u.Surface, theme.CardBorder(u))
		if picker.Hovered() {
			picker = picker.Background(theme.PillHover(u))
		}
		picker.PopoverMenuButton(func(m *ui.Menu) {
			groups := []string{agentcli.EnvLocal, agentcli.EnvWSL, agentcli.EnvSSH}
			first := true
			for _, kind := range groups {
				var list []envTarget
				for _, t := range targets {
					if t.Kind == kind {
						list = append(list, t)
					}
				}
				if len(list) == 0 {
					continue
				}
				if !first {
					m.Separator()
				}
				first = false
				for _, tgt := range list {
					tgt := tgt
					lbl := tgt.Name
					if tgt.Probed {
						cnt := 0
						for _, ag := range tgt.Probe.Agents {
							if ag.Installed {
								cnt++
							}
						}
						lbl = fmt.Sprintf("%s  (%d/%d)", tgt.Name, cnt, len(agentcli.Catalog()))
					} else if tgt.Kind == agentcli.EnvSSH {
						lbl = tgt.Name + "  (SSH)"
					} else if tgt.Kind == agentcli.EnvWSL {
						lbl = tgt.Name + "  (WSL)"
					}
					if m.Item(lbl).Checked(tgt.ID == sel.ID).Chosen() {
						a.selectTarget(tgt.ID)
					}
				}
			}
			m.Separator()
			if m.Item(i18n.T("gotta.daemon.connect_ssh")).Chosen() {
				w.OpenRemoteDaemonDialog()
			}
			if m.Item(i18n.T("gotta.env.refresh_all")).Chosen() {
				w.ProbeAllEnvironments()
			}
		}).Children(func() {
			ui.Icon(c, selIcon).Size(13, 13).TextColor(u.Accent).Shrink(0)
			ui.Text(c, sel.Name).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(600).
				TextColor(u.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(48)
			ui.Box(c).Size(6, 6).Radius(3).Background(selDot).Shrink(0)
			ui.Row(c).Padding(1, 5).Radius(4).Background(theme.HostBadgeBg(u)).Shrink(0).Children(func() {
				ui.Text(c, strings.ToUpper(sel.Kind)).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
					FontWeight(600).TextColor(theme.HostBadgeFg(u)).SingleLine()
			})
			if sel.Probed {
				ui.Text(c, fmt.Sprintf("%d/%d", installedCnt, len(agentcli.Catalog()))).
					FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine().Shrink(0)
			}
			ui.Icon(c, icons.ChevDown).Size(11, 11).TextColor(u.TextMuted).Shrink(0)
		})

		iconAction := func(ic *ui.SVG, tip string, fn func()) {
			b := ui.Row(c).Size(32, 32).Justify(ui.Center).AlignItems(ui.Center).
				Cursor(ui.CursorPointer).Tooltip(tip).Label(tip).Shrink(0)
			b = applyControlChrome(b, u, st, theme.InputBg(u), theme.CardBorder(u))
			fg := u.TextMuted
			if b.Hovered() {
				b = b.Background(theme.PillHover(u))
				fg = u.Text
			}
			b.OnClick(fn).Children(func() {
				ui.Icon(c, ic).Size(13, 13).TextColor(fg)
			})
		}
		iconAction(icons.Refresh, i18n.T("gotta.env.refresh_all"), func() { w.ProbeAllEnvironments() })
		iconAction(icons.Sparkles, i18n.T("gotta.env.install_skills"), func() { w.InstallEnvSkills(sel.ID, nil) })

		addSSH := ui.Row(c).Height(32).Padding(0, 10).Gap(4).AlignItems(ui.Center).
			Cursor(ui.CursorPointer).Shrink(0).Tooltip(i18n.T("gotta.daemon.connect_ssh"))
		addSSH = applyControlChrome(addSSH, u, st, theme.InputBg(u), theme.CardBorder(u))
		if addSSH.Hovered() {
			addSSH = addSSH.Background(theme.PillHover(u))
		}
		addSSH.OnClick(func() { w.OpenRemoteDaemonDialog() }).Children(func() {
			ui.Icon(c, icons.Plus).Size(11, 11).TextColor(u.Accent)
			ui.Text(c, "SSH").FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).TextColor(u.Text).SingleLine()
		})

		ui.Spacer(c)

		// Clickable Gateway quick-status pill -> jumps directly to Local Gateway tab.
		gwDot := u.TextMuted.Alpha(0.55)
		gwBg := theme.InputBg(u)
		gwBd := theme.CardBorder(u)
		gwFg := u.TextMuted
		gwTxt := i18n.T("gotta.hub.tab_gateway") + " · " + i18n.T("gotta.hub.gw_not_running_short")
		if pool.Gateway.Enabled && snap.Running {
			gwDot = theme.StatusDone(u)
			gwBg = gwDot.Alpha(0.12)
			gwBd = gwDot.Alpha(0.4)
			gwFg = gwDot
			gwTxt = fmt.Sprintf(":%d · %s", snap.Port, i18n.T("gotta.hub.gw_running_short"))
		}
		gwPill := ui.Row(c).Height(30).Padding(0, 10).Gap(6).Radius(st.ControlRadius).
			Background(gwBg).Border(1, gwBd).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
			Tooltip(i18n.T("gotta.hub.tab_gateway"))
		if gwPill.Hovered() {
			gwPill = gwPill.Background(gwBg.Mix(u.Text, 0.08))
		}
		gwPill.OnClick(func() {
			a.hubTab = hubTabGateway
			w.changed()
		}).Children(func() {
			ui.Box(c).Size(6, 6).Radius(3).Background(gwDot).Shrink(0)
			ui.Text(c, gwTxt).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
				FontWeight(600).TextColor(gwFg).SingleLine()
		})
	})

	if sel.Probe.Err != "" {
		ui.Row(c).FillWidth().Padding(6, 10).Radius(6).Background(theme.RiskDestructiveBg(u)).Children(func() {
			ui.Text(c, sel.Probe.Err).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(theme.RiskDestructiveFg(u)).Wrap()
		})
	}
}

func (a *AgentsPane) renderHubTabBar(
	c *ui.Context,
	u *ui.Theme,
	st theme.Style,
	installedCnt int,
	pool *agentcfg.PoolConfig,
	snap gateway.Snapshot,
) {
	ui.Row(c).FillWidth().Gap(4).BorderWidth(0, 0, 1, 0).BorderColor(theme.ChromeDivider(u)).Children(func() {
		tabs := []struct {
			id    int
			ic    *ui.SVG
			label string
			badge string
			dot   ui.Color
		}{
			{hubTabAgents, icons.Terminal, i18n.T("gotta.hub.tab_agents"), fmt.Sprintf("%d", installedCnt), ui.Transparent},
			{hubTabPool, icons.Sparkles, i18n.T("gotta.hub.tab_pool"), fmt.Sprintf("%d", len(pool.Providers)), ui.Transparent},
			{hubTabGateway, icons.Globe, i18n.T("gotta.hub.tab_gateway"), func() string {
				if snap.TotalReqs > 0 {
					return fmt.Sprintf("%d", snap.TotalReqs)
				}
				return ""
			}(), func() ui.Color {
				if pool.Gateway.Enabled && snap.Running {
					return theme.StatusDone(u)
				}
				return ui.Transparent
			}()},
		}
		for _, tb := range tabs {
			tb := tb
			active := a.hubTab == tb.id
			fg := u.TextMuted
			wt := 500
			borderCol := ui.Transparent
			if active {
				fg = u.Text
				wt = 600
				borderCol = u.Accent
			}
			el := ui.Row(c).Height(34).Padding(0, 12).Gap(6).AlignItems(ui.Center).
				Cursor(ui.CursorPointer).BorderWidth(0, 0, 2, 0).BorderColor(borderCol).Shrink(0)
			if !active && el.Hovered() {
				fg = u.Text
				el = el.Background(theme.PillHover(u).Alpha(0.5))
			}
			el.OnClick(func() {
				a.hubTab = tb.id
				a.W.changed()
			}).Children(func() {
				icCol := fg
				if active {
					icCol = u.Accent
				}
				ui.Icon(c, tb.ic).Size(13, 13).TextColor(icCol).Shrink(0)
				ui.Text(c, tb.label).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(wt).
					TextColor(fg).SingleLine()
				if tb.dot.A > 0 {
					ui.Box(c).Size(6, 6).Radius(3).Background(tb.dot).Shrink(0)
				} else {
					ui.Box(c).Size(0, 0)
				}
				if tb.badge != "" {
					bg := u.Text.Alpha(0.07)
					bfg := u.TextMuted
					if active {
						bg = u.Accent.Alpha(0.14)
						bfg = u.Accent
					}
					ui.Row(c).Height(17).Padding(0, 5).Radius(4).Background(bg).Center().Shrink(0).Children(func() {
						ui.Text(c, tb.badge).FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).
							TextColor(bfg).SingleLine()
					})
				} else {
					ui.Box(c).Size(0, 0)
				}
			})
		}
		ui.Spacer(c)
	})
}

// ===========================================================================
// TAB 1: Agents & Login (Master-Detail — zero scroll ping-pong!)
// ===========================================================================

func (a *AgentsPane) renderHubAgentsTab(
	c *ui.Context,
	u *ui.Theme,
	st theme.Style,
	sel envTarget,
	agentID string,
	pool *agentcfg.PoolConfig,
	snap gateway.Snapshot,
) {
	agents := sel.Probe.Agents
	if len(agents) == 0 {
		for _, p := range agentcli.Catalog() {
			agents = append(agents, agentcli.DetectedAgent{Preset: p})
		}
	}
	sorted := sortDetectedAgents(agents)
	installedCnt, upgradableCnt := 0, 0
	anyUpgrading := false
	for _, ag := range sorted {
		if !ag.Installed {
			continue
		}
		installedCnt++
		if up := a.W.AgentUpgradeState(sel.ID, ag.Preset.ID); up != nil && up.Running {
			anyUpgrading = true
		}
		if latest, has := a.W.AgentLatestVersion(ag); has && agentcli.IsNewerVersion(latest.Version, ag.Version) && agentcli.BuildUpgradePlan(ag).Supported {
			upgradableCnt++
		}
	}

	q := strings.ToLower(strings.TrimSpace(a.agentSearch))
	filtered := make([]agentcli.DetectedAgent, 0, len(sorted))
	for _, ag := range sorted {
		if q != "" && !strings.Contains(strings.ToLower(ag.Preset.Name+" "+ag.Preset.ID), q) {
			continue
		}
		filtered = append(filtered, ag)
	}

	ui.Row(c).FillWidth().Grow(1).Shrink(1).MinWidth(0).MinHeight(0).Gap(14).Children(func() {
		// Left rail: searchable agent list (installed pinned on top)
		ui.Column(c).Width(244).Shrink(0).FillHeight().MinHeight(0).Gap(8).Children(func() {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.TextInput(c, &a.agentSearch).Grow(1).MinWidth(80).Height(28).Padding(2, 8).Radius(6).
					FontSize(fonts.Scale(fonts.SizeBadge)).
					Placeholder(i18n.T("gotta.hub.search_agents_ph")).
					Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u))
				checking := a.W.IsCheckingAgentUpdates(sel.ID)
				chkBtn := ui.Row(c).Size(28, 28).Radius(6).Justify(ui.Center).AlignItems(ui.Center).
					Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).Shrink(0).
					Tooltip(i18n.T("gotta.env.check_updates"))
				if !checking {
					chkBtn = chkBtn.Cursor(ui.CursorPointer)
					if chkBtn.Hovered() {
						chkBtn = chkBtn.Background(theme.PillHover(u))
					}
				}
				chkBtn.OnClick(func() {
					if !checking {
						a.W.CheckAgentUpdates(sel.ID, true)
					}
				}).Children(func() {
					if checking {
						ui.Spinner(c).Size(12, 12).TextColor(u.Accent)
					} else {
						ui.Icon(c, icons.Refresh).Size(12, 12).TextColor(u.TextMuted)
					}
				})
			})

			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, fmt.Sprintf("%d / %d", installedCnt, len(sorted))).
					FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).SingleLine()
				ui.Spacer(c)
				if upgradableCnt > 0 {
					upBtn := ui.Row(c).Height(20).Padding(0, 7).Gap(3).Radius(4).Background(u.Accent).
						AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
					if anyUpgrading {
						upBtn = upBtn.Background(u.Accent.Alpha(0.5))
					}
					upBtn.OnClick(func() {
						if !anyUpgrading {
							a.W.UpgradeAllAgents(sel.ID)
						}
					}).Children(func() {
						ui.Icon(c, icons.ArrowUp).Size(10, 10).TextColor(u.AccentText)
						ui.Text(c, i18n.T("gotta.env.upgrade_all", upgradableCnt)).
							FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).TextColor(u.AccentText).SingleLine()
					})
				} else {
					ui.Box(c).Size(0, 0)
				}
			})

			ui.Scroll(c).Grow(1).Shrink(1).MinHeight(0).FillWidth().Children(func() {
				ui.Column(c).FillWidth().Padding(0, 8, 0, 0).Gap(3).Children(func() {
					if len(filtered) == 0 {
						ui.Text(c, i18n.T("gotta.hub.no_agent_match")).FontSize(fonts.Scale(fonts.SizeBadge)).
							TextColor(u.TextMuted).Padding(8, 6)
						return
					}
					for _, ag := range filtered {
						ag := ag
						active := ag.Preset.ID == agentID
						bg := ui.Transparent
						bd := ui.Transparent
						nameCol := u.TextMuted
						wt := 400
						if ag.Installed {
							nameCol = u.Text
							wt = 500
						}
						if active {
							bg = u.Accent.Alpha(0.14)
							bd = u.Accent.Alpha(0.45)
							nameCol = u.Text
							wt = 600
						}
						row := ui.Row(c).FillWidth().Padding(6, 8).Gap(7).Radius(6).
							Background(bg).Border(1, bd).AlignItems(ui.Center).Cursor(ui.CursorPointer)
						if !active && row.Hovered() {
							row = row.Background(theme.PillHover(u))
						}
						row.OnClick(func() {
							a.AgentID = ag.Preset.ID
							a.agentPickedManually = true
							a.W.changed()
						}).Children(func() {
							icCol := u.TextMuted
							if active || ag.Installed {
								icCol = u.Accent
							}
							ui.Icon(c, icons.ForAgent(ag.Preset.ID)).Size(14, 14).TextColor(icCol).Shrink(0)
							ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
								ui.Text(c, ag.Preset.Name).FontSize(fonts.Scale(fonts.SizeBadge + 0.5)).
									FontWeight(wt).TextColor(nameCol).SingleLine().Ellipsis("…")
								sub := i18n.T("gotta.hub.not_installed_badge")
								subCol := u.TextMuted.Alpha(0.65)
								if ag.Installed {
									sub = ag.Version
									if sub == "" {
										sub = i18n.T("gotta.hub.installed_badge")
									}
									subCol = theme.StatusDone(u)
								}
								ui.Text(c, sub).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1.5)).
									TextColor(subCol).SingleLine().Ellipsis("…")
							})
							mode := pool.ModeFor(ag.Preset.ID)
							if mode != agentcfg.ModeNative {
								mlbl := i18n.T("gotta.pool.mode_direct")
								mcol := u.Accent
								if mode == agentcfg.ModeGateway {
									mlbl = i18n.T("gotta.pool.mode_gateway")
									mcol = theme.StatusDone(u)
								}
								ui.Row(c).Height(16).Padding(0, 4).Radius(4).Background(mcol.Alpha(0.14)).
									Center().Shrink(0).Children(func() {
									ui.Text(c, mlbl).FontSize(fonts.Scale(fonts.SizeBadge - 2)).FontWeight(600).
										TextColor(mcol).SingleLine()
								})
							} else if latest, has := a.W.AgentLatestVersion(ag); has && ag.Installed && agentcli.IsNewerVersion(latest.Version, ag.Version) && agentcli.BuildUpgradePlan(ag).Supported {
								ui.Icon(c, icons.ArrowUp).Size(11, 11).TextColor(u.Accent).Shrink(0)
							} else {
								ui.Box(c).Size(0, 0)
							}
						})
					}
				})
			})
		})

		// Subtle vertical divider
		ui.Box(c).Width(1).FillHeight().Background(theme.ChromeDivider(u)).Shrink(0)

		// Right inspector: independently scrollable
		ui.Scroll(c).Grow(1).Shrink(1).MinWidth(0).FillHeight().MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Padding(0, 10, 12, 0).Gap(12).Children(func() {
				a.renderHubAgentInspector(c, u, st, sel, agentID, pool, snap)
			})
		})
	})
}

func (a *AgentsPane) renderHubAgentInspector(
	c *ui.Context,
	u *ui.Theme,
	st theme.Style,
	sel envTarget,
	agentID string,
	pool *agentcfg.PoolConfig,
	snap gateway.Snapshot,
) {
	if agentID == "" {
		return
	}
	spec, hasSpec := agentcfg.FindSpec(agentID)
	var detected agentcli.DetectedAgent
	for _, ag := range sel.Probe.Agents {
		if ag.Preset.ID == agentID {
			detected = ag
			break
		}
	}
	if detected.Preset.ID == "" {
		if p, found := agentcli.FindPreset(agentID); found {
			detected.Preset = p
		}
	}
	if hasSpec {
		a.ensureAgentCfgLoaded(sel, agentID)
		a.cfg.ensureMaps()
	}

	// Agent header card: icon, name, version, path, login dropdown, config file, upgrade, save
	headerCard := ui.Column(c).FillWidth().Padding(14, 16).Gap(10)
	headerCard = applyCardChrome(headerCard, u, st, u.Surface)
	headerCard.Children(func() {
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.ForAgent(agentID)).Size(20, 20).TextColor(u.Accent).Shrink(0)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					name := detected.Preset.Name
					if name == "" {
						name = spec.DisplayName
					}
					ui.Text(c, name).FontSize(fonts.Scale(fonts.SizeSubtitle - 1)).FontWeight(600).
						TextColor(u.Text).SingleLine().Ellipsis("…")
					if detected.Installed {
						ver := detected.Version
						if ver == "" {
							ver = i18n.T("gotta.hub.installed_badge")
						}
						ui.Row(c).Padding(1, 6).Radius(4).Background(theme.StatusDone(u).Alpha(0.14)).Shrink(0).Children(func() {
							ui.Text(c, ver).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
								FontWeight(600).TextColor(theme.StatusDone(u)).SingleLine()
						})
					} else {
						ui.Row(c).Padding(1, 6).Radius(4).Background(u.Text.Alpha(0.07)).Shrink(0).Children(func() {
							ui.Text(c, i18n.T("gotta.hub.not_installed_badge")).
								FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).SingleLine()
						})
					}
					if a.cfg.doc != nil && a.cfg.doc.AuthConfigured {
						ui.Row(c).Padding(1, 6).Radius(4).Background(theme.StatusDone(u).Alpha(0.14)).Shrink(0).Children(func() {
							ui.Text(c, i18n.T("gotta.agentcfg.auth_ok")).
								FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).TextColor(theme.StatusDone(u)).SingleLine()
						})
					} else {
						ui.Box(c).Size(0, 0)
					}
					if a.cfg.doc != nil && a.cfg.doc.EnvVars["minimaxModelSource"] != "" {
						src := a.cfg.doc.EnvVars["minimaxModelSource"]
						ui.Row(c).Padding(1, 6).Radius(4).Background(u.Accent.Alpha(0.12)).Shrink(0).Children(func() {
							ui.Text(c, i18n.T("gotta.agentcfg.source_label", src)).
								FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.Accent).SingleLine()
						})
					} else {
						ui.Box(c).Size(0, 0)
					}
				})
				sub := detected.Path
				if a.cfg.doc != nil && a.cfg.doc.ConfigPath != "" {
					sub = a.cfg.doc.ConfigPath
				} else if sub == "" && hasSpec {
					sub = spec.ConfigRelPath
				}
				ui.Text(c, sub).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
					TextColor(u.TextMuted).SingleLine().Ellipsis("…").Tooltip(sub)
			})

			if latest, has := a.W.AgentLatestVersion(detected); has && detected.Installed && agentcli.IsNewerVersion(latest.Version, detected.Version) && agentcli.BuildUpgradePlan(detected).Supported {
				deltaGhostBtn(c, u, i18n.T("gotta.hub.upgrade_short")+" → "+latest.Version, false, func() {
					a.W.UpgradeAgent(sel.ID, detected)
				})
			} else {
				ui.Box(c).Size(0, 0)
			}

			if hasSpec && len(spec.LoginMethods) > 1 {
				loginBtn := ui.Row(c).Height(28).Padding(0, 10).Gap(4).AlignItems(ui.Center).
					Cursor(ui.CursorPointer).Shrink(0)
				loginBtn = applyControlChrome(loginBtn, u, st, theme.InputBg(u), theme.CardBorder(u))
				if loginBtn.Hovered() {
					loginBtn = loginBtn.Background(theme.PillHover(u))
				}
				loginBtn.PopoverMenuButton(func(m *ui.Menu) {
					prevGroup := ""
					for _, lm := range spec.LoginMethods {
						lm := lm
						grp := lm.Kind
						if grp == "api_key" {
							grp = ""
						}
						if prevGroup != "" && grp != prevGroup {
							m.Separator()
						}
						prevGroup = grp
						lbl := lm.Label
						if lm.LabelKey != "" {
							lbl = i18n.T(lm.LabelKey)
						}
						if m.Item(lbl).Chosen() {
							a.launchAgentLoginMethod(sel, detected, lm)
						}
					}
				}, ui.PopoverMenuButtonOptions{At: ui.AnchorBottomEnd, Self: ui.AnchorTopEnd}).Children(func() {
					ui.Text(c, i18n.T("gotta.agentcfg.login")).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).
						TextColor(u.Text).SingleLine()
					ui.Icon(c, icons.ChevDown).Size(10, 10).TextColor(u.TextMuted)
				})
			} else if hasSpec {
				deltaGhostBtn(c, u, i18n.T("gotta.agentcfg.login"), false, func() {
					a.launchAgentLogin(sel, detected)
				})
			} else {
				ui.Box(c).Size(0, 0)
			}

			if hasSpec {
				deltaGhostBtn(c, u, i18n.T("gotta.agentcfg.open_file"), a.cfg.doc == nil, func() {
					a.openAgentConfigFile(sel, a.cfg.doc)
				})
				pBtn := ui.Box(c).Size(28, 28).Radius(6).Center().Cursor(ui.CursorPointer).Shrink(0).
					Tooltip(i18n.T("gotta.agentcfg.reload")).Label(i18n.T("gotta.agentcfg.reload"))
				if pBtn.Hovered() {
					pBtn = pBtn.Background(theme.PillHover(u))
				}
				pBtn.OnClick(func() { a.reloadAgentCfg(sel, spec) }).Children(func() {
					ui.Icon(c, icons.Refresh).Size(12, 12).TextColor(u.TextMuted)
				})
				if spec.SupportsStructuredEditor() && a.cfg.doc != nil && pool.ModeFor(spec.AgentID) == agentcfg.ModeNative {
					saveLbl := i18n.T("gotta.agentcfg.save")
					if a.cfg.saving {
						saveLbl = i18n.T("gotta.agentcfg.saving")
					}
					deltaPrimaryBtn(c, u, saveLbl, func() { a.saveAgentCfg(sel) })
				} else {
					ui.Box(c).Size(0, 0)
				}
			}
		})

		if !hasSpec {
			return
		}

		// Inline status / error / loading feedback strip
		switch {
		case a.cfg.loading:
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Spinner(c).Size(12, 12).TextColor(u.Accent)
				ui.Text(c, i18n.T("gotta.agentcfg.loading")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted)
			})
		case a.cfg.errMsg != "":
			ui.Row(c).FillWidth().Padding(6, 10).Radius(6).Background(theme.RiskDestructiveBg(u)).Children(func() {
				ui.Text(c, a.cfg.errMsg).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(theme.RiskDestructiveFg(u)).Wrap()
			})
		case a.cfg.statusMsg != "":
			ui.Row(c).FillWidth().Padding(6, 10).Gap(8).Radius(6).Background(theme.StatusDone(u).Alpha(0.12)).AlignItems(ui.Center).Children(func() {
				ui.Text(c, a.cfg.statusMsg).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(theme.StatusDone(u)).Grow(1).MinWidth(0)
				if a.cfg.showSavedHint {
					a.cardMiniAction(c, u, i18n.T("gotta.agentcfg.restart_sessions"), u.Accent, func() {
						a.restartMatchingSessions(sel, spec.AgentID)
					})
				} else {
					ui.Box(c).Size(0, 0)
				}
			})
		}

		// Multi-provider OAuth / API-key auth pills
		a.renderAuthEntriesStrip(c, u, sel, detected)

		// Inline MiniMax official API key form
		if a.cfg.showOfficialKey && spec.AgentID == "minimax" {
			ui.Row(c).FillWidth().Padding(8, 10).Gap(6).Radius(6).
				Background(theme.SidebarBg(u)).Border(1, u.Accent.Alpha(0.45)).AlignItems(ui.Center).Children(func() {
				keyInp := ui.TextInput(c, &a.cfg.officialKeyBuf).Grow(1).MinWidth(140).Height(26).Padding(2, 8).Radius(5).
					Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
					Placeholder(i18n.T("gotta.agentcfg.official_key_ph")).
					Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u)).
					OnSubmit(func() { a.applyOfficialMiniMaxKey(sel, detected, a.cfg.officialKeyBuf) })
				if !a.cfg.officialKeyReveal {
					keyInp.Password()
				}
				eyeBtn := ui.Box(c).Size(24, 24).Radius(5).Center().Cursor(ui.CursorPointer).Shrink(0).
					OnClick(func() {
						a.cfg.officialKeyReveal = !a.cfg.officialKeyReveal
						a.W.changed()
					})
				eyeBtn.Children(func() {
					col := u.TextMuted
					if a.cfg.officialKeyReveal {
						col = u.Accent
					}
					ui.Icon(c, icons.Lock).Size(11, 11).TextColor(col)
				})
				applyLbl := i18n.T("gotta.agentcfg.official_key_apply")
				if a.cfg.authBusy {
					applyLbl = i18n.T("gotta.agentcfg.saving")
				}
				deltaPrimaryBtn(c, u, applyLbl, func() {
					if !a.cfg.authBusy {
						a.applyOfficialMiniMaxKey(sel, detected, a.cfg.officialKeyBuf)
					}
				})
				cls := ui.Box(c).Size(22, 22).Radius(5).Center().Cursor(ui.CursorPointer).Shrink(0).
					OnClick(func() {
						a.cfg.showOfficialKey = false
						a.cfg.officialKeyBuf = ""
						a.W.changed()
					})
				cls.Children(func() {
					ui.Text(c, "×").FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted)
				})
			})
		} else {
			ui.Box(c).Size(0, 0)
		}
	})

	if !hasSpec {
		return
	}

	// Routing Mode Card — 3 unmistakable option tiles!
	curMode := pool.ModeFor(spec.AgentID)
	ui.Row(c).FillWidth().Gap(8).Children(func() {
		opts := []struct {
			id, titleKey, descKey string
			accent                ui.Color
		}{
			{agentcfg.ModeNative, "gotta.pool.mode_native", "gotta.hub.mode_native_desc", u.Accent},
			{agentcfg.ModeDirect, "gotta.pool.mode_direct", "gotta.hub.mode_direct_desc", u.Accent},
			{agentcfg.ModeGateway, "gotta.pool.mode_gateway", "gotta.hub.mode_gateway_desc", theme.StatusDone(u)},
		}
		for _, opt := range opts {
			opt := opt
			active := curMode == opt.id
			bg := u.Surface
			bd := theme.CardBorder(u)
			fg := u.Text
			if active {
				bg = opt.accent.Alpha(0.11)
				bd = opt.accent.Alpha(0.55)
				fg = opt.accent
			}
			tile := ui.Column(c).Grow(1).MinWidth(0).Padding(10, 12).Gap(3).Radius(8).
				Background(bg).Border(1, bd).Cursor(ui.CursorPointer)
			if !active && tile.Hovered() {
				tile = tile.Background(theme.PillHover(u))
			}
			tile.OnClick(func() {
				if curMode != opt.id {
					a.switchAgentPoolMode(sel, spec, opt.id)
				}
			}).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					dotCol := u.TextMuted.Alpha(0.35)
					if active {
						dotCol = opt.accent
					}
					ui.Box(c).Size(7, 7).Radius(4).Background(dotCol).Shrink(0)
					ui.Text(c, i18n.T(opt.titleKey)).FontSize(fonts.Scale(fonts.SizeCaption)).
						FontWeight(600).TextColor(fg).SingleLine()
				})
				ui.Text(c, i18n.T(opt.descKey)).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
					TextColor(u.TextMuted).Wrap()
			})
		}
	})

	// Mode-specific body: ZERO duplicate twin provider editors!
	if curMode != agentcfg.ModeNative {
		managedCard := ui.Column(c).FillWidth().Padding(16, 18).Gap(10)
		managedCard = applyCardChrome(managedCard, u, st, u.Surface)
		managedCard.Children(func() {
			ui.Text(c, i18n.T("gotta.hub.managed_title")).FontSize(fonts.Scale(fonts.SizeItem)).
				FontWeight(600).TextColor(u.Text)
			desc := i18n.T("gotta.hub.managed_direct_desc", len(pool.Providers), pool.TotalModels())
			if curMode == agentcfg.ModeGateway {
				ep := pool.Gateway.Origin() + "/v1"
				if snap.Running && snap.Origin != "" {
					ep = snap.Origin + "/v1"
				}
				desc = i18n.T("gotta.hub.managed_gateway_desc", ep)
			}
			ui.Text(c, desc).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted).Wrap()
			if len(pool.Providers) == 0 {
				ui.Row(c).FillWidth().Padding(7, 10).Radius(6).Background(theme.StatusBlocked(u).Alpha(0.12)).Children(func() {
					ui.Text(c, i18n.T("gotta.hub.gw_no_pool_warn")).FontSize(fonts.Scale(fonts.SizeBadge)).
						TextColor(theme.StatusBlocked(u)).Wrap()
				})
			} else {
				// Show synced provider/model chips clearly so users can verify active models at a glance.
				syncedModels := pool.AllModelIDs()
				activeMain := pool.DefaultModel
				var activeRoles map[string]string
				if a.cfg.doc != nil && strings.EqualFold(a.cfg.doc.Spec.AgentID, spec.AgentID) {
					if dm := strings.TrimSpace(a.cfg.doc.DefaultModel); dm != "" {
						activeMain = strings.TrimPrefix(dm, "gotta-gateway/")
					}
					activeRoles = a.cfg.doc.RoleModels
				}
				isDocRoleModel := func(mid string) bool {
					if len(activeRoles) == 0 {
						return isPoolRoleModel(pool, mid)
					}
					for _, rm := range activeRoles {
						r := strings.TrimPrefix(strings.TrimSpace(rm), "gotta-gateway/")
						if r != "" && (r == mid || strings.TrimSpace(rm) == mid) {
							return true
						}
					}
					return false
				}
				if len(syncedModels) > 0 {
					ui.Scroll(c).FillWidth().MaxHeight(110).Children(func() {
						ui.Column(c).FillWidth().Padding(0, 8, 0, 0).Gap(4).Children(func() {
							const perRow = 3
							limit := min(len(syncedModels), 30)
							for off := 0; off < limit; off += perRow {
								end := min(off+perRow, limit)
								ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
									for _, mid := range syncedModels[off:end] {
										bg, bd, fg := theme.InputBg(u), theme.ChromeDivider(u), u.TextMuted
										if mid == activeMain || (a.cfg.doc != nil && mid == strings.TrimSpace(a.cfg.doc.DefaultModel)) {
											bg, bd, fg = u.Accent.Alpha(0.14), u.Accent.Alpha(0.5), u.Accent
										} else if isDocRoleModel(mid) {
											sc := theme.StatusDone(u)
											bg, bd, fg = sc.Alpha(0.13), sc.Alpha(0.5), sc
										}
										ui.Row(c).Height(20).Padding(0, 6).Radius(4).Background(bg).Border(1, bd).
											AlignItems(ui.Center).Shrink(1).MinWidth(0).Children(func() {
											ui.Text(c, mid).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
												TextColor(fg).SingleLine().Ellipsis("…")
										})
									}
									ui.Spacer(c)
								})
							}
							if len(syncedModels) > limit {
								ui.Text(c, fmt.Sprintf("+%d", len(syncedModels)-limit)).Font(fonts.Family).
									FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted)
							}
						})
					})
				} else {
					ui.Box(c).Size(0, 0)
				}
			}
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				deltaPrimaryBtn(c, u, i18n.T("gotta.hub.sync_now"), func() {
					a.switchAgentPoolMode(sel, spec, curMode)
				})
				deltaGhostBtn(c, u, i18n.T("gotta.hub.manage_pool")+" →", false, func() {
					a.hubTab = hubTabPool
					a.W.changed()
				})
				deltaGhostBtn(c, u, i18n.T("gotta.agentcfg.open_file"), a.cfg.doc == nil, func() {
					a.openAgentConfigFile(sel, a.cfg.doc)
				})
			})
		})
		if len(spec.ModelRoles) > 0 && a.cfg.doc != nil {
			a.renderModelRolesCard(c, u, st, sel, spec, a.cfg.doc, pool, curMode)
		}
		return
	}

	// Native mode: profiles + model roles (when supported) + agent's own providers + Import to Pool
	doc := a.cfg.doc
	if doc == nil {
		return
	}
	if len(spec.ModelRoles) > 0 {
		a.renderModelRolesCard(c, u, st, sel, spec, doc, pool, curMode)
	}
	nativeCard := ui.Column(c).FillWidth().Padding(14, 16).Gap(10)
	nativeCard = applyCardChrome(nativeCard, u, st, u.Surface)
	nativeCard.Children(func() {
		a.renderProfilesStrip(c, u, sel, spec)
		if spec.LoginHint != "" {
			ui.Text(c, i18n.T("gotta.agentcfg.login_hint_fmt", spec.DisplayName, spec.LoginHint)).
				FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted)
		}
		if !spec.SupportsStructuredEditor() {
			ui.Text(c, i18n.T("gotta.agentcfg.raw_only_hint")).
				FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted)
			return
		}

			// Default model row (when agent has no dedicated Model Roles card above)
			if len(spec.ModelRoles) == 0 {
				nativeOpts := a.buildModelOptionsForAgent(doc, spec, pool, curMode)
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, i18n.T("gotta.agentcfg.default_model")).FontSize(fonts.Scale(fonts.SizeCaption)).
						TextColor(u.TextMuted).Width(72).Shrink(0)
					ui.TextInput(c, &doc.DefaultModel).Grow(1).MinWidth(120).Height(26).Padding(2, 8).Radius(6).
						Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
						Placeholder("provider/model-id").
						Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u))
					a.renderGroupedModelPickerBtn(c, u, "agent:"+spec.AgentID+":default", nativeOpts, doc.DefaultModel, false, 26, func(id string) {
						doc.DefaultModel = id
					})
				})
			} else {
				ui.Box(c).Size(0, 0)
			}

		_, _, totalPresets := agentcfg.CatalogMeta()
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("gotta.agentcfg.providers")).FontSize(fonts.Scale(fonts.SizeCaption)).
				FontWeight(600).TextColor(u.Text).SingleLine()
			ui.Text(c, fmt.Sprintf("%d", len(doc.Providers))).FontSize(fonts.Scale(fonts.SizeBadge)).
				TextColor(u.TextMuted).SingleLine()
			ui.Spacer(c)
			if len(doc.Providers) > 0 {
				deltaGhostBtn(c, u, i18n.T("gotta.pool.import_here"), false, func() {
					p := a.ensurePoolUIState()
					added := agentcfg.ImportProvidersFromDoc(p, doc)
					if err := a.W.saveAndApplyGlobalPool(p); err != nil {
						a.cfg.errMsg = err.Error()
					} else {
						a.cfg.errMsg = ""
						a.cfg.statusMsg = i18n.T("gotta.pool.imported_fmt", added)
						a.hubTab = hubTabPool
					}
					a.W.changed()
				})
			} else {
				ui.Box(c).Size(0, 0)
			}
			addBtn := ui.Row(c).Height(26).Padding(0, 9).Gap(4).Radius(6).
				Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
			if a.cfg.showProviderPicker {
				addBtn = addBtn.Background(u.Accent.Alpha(0.14)).Border(1, u.Accent.Alpha(0.5))
			} else if addBtn.Hovered() {
				addBtn = addBtn.Background(theme.PillHover(u))
			}
			addBtn.OnClick(func() {
				a.cfg.showProviderPicker = !a.cfg.showProviderPicker
				if !a.cfg.showProviderPicker {
					a.cfg.providerQuery = ""
				}
				a.W.changed()
			}).Children(func() {
				ui.Icon(c, icons.Plus).Size(11, 11).TextColor(u.TextMuted)
				ui.Text(c, i18n.T("gotta.agentcfg.add_provider")).FontSize(fonts.Scale(fonts.SizeBadge)).
					TextColor(u.Text).SingleLine()
				if totalPresets > 0 {
					ui.Text(c, fmt.Sprintf("%d", totalPresets)).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
						TextColor(u.TextMuted).SingleLine()
				} else {
					ui.Box(c).Size(0, 0)
				}
			})
		})

		if a.cfg.showProviderPicker {
			a.renderProviderPicker(c, u, doc, spec, totalPresets)
		} else {
			ui.Box(c).Size(0, 0)
		}

		for i := range doc.Providers {
			a.renderProviderEditorCard(c, u, doc, i)
		}
		if len(doc.Providers) == 0 {
			ui.Text(c, i18n.T("gotta.agentcfg.no_providers")).FontSize(fonts.Scale(fonts.SizeBadge)).
				TextColor(u.TextMuted)
		}
	})
}

func (a *AgentsPane) renderModelRolesCard(
	c *ui.Context,
	u *ui.Theme,
	st theme.Style,
	sel envTarget,
	spec agentcfg.AgentConfigSpec,
	doc *agentcfg.Doc,
	pool *agentcfg.PoolConfig,
	curMode string,
) {
	if doc.RoleModels == nil {
		doc.RoleModels = map[string]string{}
	}
	syncing := a.cfg.roleBufDoc == doc

	// Build grouped candidates owned by the user's REAL configured providers.
	groupedOpts := a.buildModelOptionsForAgent(doc, spec, pool, curMode)

	card := ui.Column(c).FillWidth().Padding(14, 16).Gap(8)
	card = applyCardChrome(card, u, st, u.Surface)
	card.Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.Sparkles).Size(13, 13).TextColor(u.Accent).Shrink(0)
			ui.Text(c, i18n.T("gotta.agentcfg.roles_title")).
				FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(600).TextColor(u.Text).SingleLine()
			ui.Spacer(c)
			if curMode != agentcfg.ModeNative {
				saveLbl := i18n.T("gotta.agentcfg.save")
				if a.cfg.saving {
					saveLbl = i18n.T("gotta.agentcfg.saving")
				}
				deltaPrimaryBtn(c, u, saveLbl, func() { a.saveAgentCfg(sel) })
			} else {
				ui.Box(c).Size(0, 0)
			}
		})

		// Main model row
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("gotta.agentcfg.role_main")).
				FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).TextColor(u.Text).Width(136).Shrink(0).SingleLine()
			ui.TextInput(c, &doc.DefaultModel).Grow(1).MinWidth(120).Height(26).Padding(2, 8).Radius(6).
				Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
				Placeholder("provider/model-id").
				Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u))
			a.renderGroupedModelPickerBtn(c, u, "agent:"+spec.AgentID+":main", groupedOpts, doc.DefaultModel, false, 26, func(id string) {
				doc.DefaultModel = id
			})
		})

		// Secondary / specialized role rows
		for _, role := range spec.ModelRoles {
			role := role
			ptr := a.cfg.roleBuf(doc, role.ID)
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Row(c).Width(178).Shrink(0).Gap(5).AlignItems(ui.Center).Tooltip(role.ID).Children(func() {
					ui.Text(c, i18n.T(role.LabelKey)).
						FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
					if tagKey := poolSlotTagKey(role.PoolSlot); tagKey != "" {
						col := poolSlotColor(u, role.PoolSlot)
						ui.Row(c).Height(16).Padding(0, 5).Radius(4).Background(col.Alpha(0.13)).Center().Shrink(0).Children(func() {
							ui.Text(c, i18n.T(tagKey)).FontSize(fonts.Scale(fonts.SizeBadge - 2)).FontWeight(600).
								TextColor(col).SingleLine()
						})
					} else {
						ui.Box(c).Size(0, 0)
					}
				})
				ui.TextInput(c, ptr).Grow(1).MinWidth(120).Height(26).Padding(2, 8).Radius(6).
					Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
					Placeholder(i18n.T("gotta.agentcfg.role_unset_ph")).
					Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u))
				a.renderGroupedModelPickerBtn(c, u, "agent:"+spec.AgentID+":role:"+role.ID, groupedOpts, strings.TrimSpace(*ptr), true, 26, func(id string) {
					*ptr = id
					if id == "" {
						delete(doc.RoleModels, role.ID)
					} else {
						doc.RoleModels[role.ID] = id
					}
				})
			})
			if syncing {
				if v := strings.TrimSpace(*ptr); v != "" {
					doc.RoleModels[role.ID] = v
				} else {
					delete(doc.RoleModels, role.ID)
				}
			}
		}

		if spec.AgentID == "minimax" {
			a.renderMiniMaxAdvisorPolicy(c, u, doc, syncing)
		}
	})
	a.cfg.roleBufDoc = doc
}

func (a *AgentsPane) renderMiniMaxAdvisorPolicy(c *ui.Context, u *ui.Theme, doc *agentcfg.Doc, syncing bool) {
	if doc.EnvVars == nil {
		doc.EnvVars = map[string]string{}
	}
	ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u)).Margin(2, 0)
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, i18n.T("gotta.minimax.advisor_policy")).
			FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).TextColor(u.Text).SingleLine()
		ui.Spacer(c)

		// Toggle: advisor.enabled
		en := strings.EqualFold(doc.EnvVars["minimax.advisor.enabled"], "true")
		enBg, enBd, enFg := theme.InputBg(u), theme.CardBorder(u), u.TextMuted
		if en {
			sc := poolSlotColor(u, agentcfg.SlotAdvisor)
			enBg, enBd, enFg = sc.Alpha(0.16), sc.Alpha(0.5), sc
		}
		enBtn := ui.Row(c).Height(22).Padding(0, 8).Gap(5).Radius(6).
			Background(enBg).Border(1, enBd).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
		enBtn.OnClick(func() {
			if en {
				doc.EnvVars["minimax.advisor.enabled"] = "false"
			} else {
				doc.EnvVars["minimax.advisor.enabled"] = "true"
			}
			a.W.changed()
		}).Children(func() {
			ui.Box(c).Size(5, 5).Radius(3).Background(enFg)
			ui.Text(c, i18n.T("gotta.minimax.advisor_enabled")).
				FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).TextColor(enFg).SingleLine()
		})
	})

	// Mode + schedule pills
	segRow := func(envKey string, opts []struct{ val, labelKey string }) {
		cur := strings.TrimSpace(doc.EnvVars[envKey])
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			for _, op := range opts {
				op := op
				active := cur == op.val
				fg := u.TextMuted
				el := ui.Row(c).Height(22).Padding(0, 8).Radius(6).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
				if active {
					el = el.Background(theme.PillActive(u)).Border(1, theme.PillActiveBorder(u))
					fg = u.Accent
				} else {
					el = el.Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u))
				}
				el.OnClick(func() {
					if active {
						delete(doc.EnvVars, envKey)
					} else {
						doc.EnvVars[envKey] = op.val
					}
					a.W.changed()
				}).Children(func() {
					ui.Text(c, i18n.T(op.labelKey)).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
						FontWeight(500).TextColor(fg).SingleLine()
				})
			}
		})
	}

	ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
		segRow("minimax.advisor.mode", []struct{ val, labelKey string }{
			{"passive", "gotta.minimax.advisor_passive"},
			{"proactive", "gotta.minimax.advisor_proactive"},
		})
		segRow("minimax.advisor.reviewSchedule", []struct{ val, labelKey string }{
			{"steps", "gotta.minimax.sched_steps"},
			{"time", "gotta.minimax.sched_time"},
		})
		ui.Spacer(c)
	})

	// Compact numeric fields: everySteps / intervalMs / timeoutMs / contextWindow
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		fields := []struct{ key, labelKey, ph string }{
			{"minimax.advisor.reviewEverySteps", "gotta.minimax.every_steps", "3"},
			{"minimax.advisor.reviewIntervalMs", "gotta.minimax.interval_ms", "60000"},
			{"minimax.advisor.timeoutMs", "gotta.minimax.timeout_ms", "300000"},
			{"minimax.defaultAdvisor.contextWindow", "gotta.minimax.context_window", "1048576"},
		}
		for _, f := range fields {
			ptr := a.cfg.envBuf(doc, f.key)
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Text(c, i18n.T(f.labelKey)).FontSize(fonts.Scale(fonts.SizeBadge - 1.5)).
					TextColor(u.TextMuted).SingleLine().Ellipsis("…")
				ui.TextInput(c, ptr).FillWidth().Height(24).Padding(2, 6).Radius(5).
					Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 0.5)).
					Placeholder(f.ph).
					Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u))
			})
			if syncing {
				if v := strings.TrimSpace(*ptr); v != "" {
					doc.EnvVars[f.key] = v
				} else {
					delete(doc.EnvVars, f.key)
				}
			}
		}
	})
}

func isPoolRoleModel(pool *agentcfg.PoolConfig, id string) bool {
	if pool == nil || id == "" {
		return false
	}
	for _, slot := range agentcfg.PoolRoleSlots() {
		if pool.RoleModel(slot) == id {
			return true
		}
	}
	return false
}

func poolSlotTagKey(slot string) string {
	switch slot {
	case agentcfg.SlotFast:
		return "gotta.pool.slot_tag_fast"
	case agentcfg.SlotSubagent:
		return "gotta.pool.slot_tag_subagent"
	case agentcfg.SlotAdvisor:
		return "gotta.pool.slot_tag_advisor"
	case agentcfg.SlotReasoning:
		return "gotta.pool.slot_tag_reasoning"
	default:
		return ""
	}
}

func poolSlotColor(u *ui.Theme, slot string) ui.Color {
	switch slot {
	case agentcfg.SlotFast:
		return theme.StatusDone(u)
	case agentcfg.SlotSubagent:
		return u.Accent
	case agentcfg.SlotAdvisor:
		return theme.StatusWorking(u)
	case agentcfg.SlotReasoning:
		return theme.StatusBlocked(u)
	default:
		return u.TextMuted
	}
}

// ===========================================================================
// TAB 2: Provider Pool (Master-Detail + Inline Searchable Model Manager!)
// ===========================================================================

func (a *AgentsPane) renderHubPoolTab(
	c *ui.Context,
	u *ui.Theme,
	st theme.Style,
	sel envTarget,
	pool *agentcfg.PoolConfig,
) {
	a.maybeAutoRefreshQuotas(pool)
	_, _, totalPresets := agentcfg.CatalogMeta()
	managedCnt := countManagedAgents(pool)
	poolOpts := pool.ModelOptionsGrouped()
	syncingRoles := a.poolUI.roleBufPool == pool

	modelPickerCell := func(popupKey, label string, tagCol ui.Color, val *string, placeholder string, allowClear bool) {
		ui.Row(c).Grow(1).Shrink(1).MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Width(94).Shrink(0).Gap(5).AlignItems(ui.Center).Children(func() {
				if tagCol.A > 0 {
					ui.Box(c).Size(6, 6).Radius(3).Background(tagCol).Shrink(0)
				} else {
					ui.Box(c).Size(0, 0)
				}
				ui.Text(c, label).FontSize(fonts.Scale(fonts.SizeBadge - 0.5)).
					TextColor(u.TextMuted).SingleLine().Ellipsis("…")
			})
			ui.TextInput(c, val).Grow(1).MinWidth(80).Height(26).Padding(2, 8).Radius(6).
				Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
				Placeholder(placeholder).
				Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u))
			a.renderGroupedModelPickerBtn(c, u, popupKey, poolOpts, *val, allowClear, 26, func(id string) {
				*val = id
			})
		})
	}

	// Compact toolbar: Main model + action buttons, then 2x2 canonical role slots
	toolbar := ui.Column(c).FillWidth().Padding(10, 12).Gap(7)
	toolbar = applyCardChrome(toolbar, u, st, u.Surface)
	toolbar.Children(func() {
		// Row 1: Main model + summary + Add provider + Sync all + Save
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			modelPickerCell("pool:main", i18n.T("gotta.agentcfg.role_main"), u.Accent, &pool.DefaultModel, "provider/model-id", false)
			ui.Text(c, i18n.T("gotta.pool.summary_fmt", len(pool.Providers), pool.TotalModels())).
				FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).SingleLine().Shrink(0)

			addBtn := ui.Row(c).Height(26).Padding(0, 9).Gap(4).Radius(6).
				Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
			if a.poolUI.showPicker {
				addBtn = addBtn.Background(u.Accent.Alpha(0.14)).Border(1, u.Accent.Alpha(0.5))
			} else if addBtn.Hovered() {
				addBtn = addBtn.Background(theme.PillHover(u))
			}
			addBtn.OnClick(func() {
				a.poolUI.showPicker = !a.poolUI.showPicker
				if !a.poolUI.showPicker {
					a.poolUI.pickerQuery = ""
				}
				a.W.changed()
			}).Children(func() {
				ui.Icon(c, icons.Plus).Size(11, 11).TextColor(u.Accent)
				ui.Text(c, i18n.T("gotta.agentcfg.add_provider")).FontSize(fonts.Scale(fonts.SizeBadge - 0.5)).
					FontWeight(500).TextColor(u.Text).SingleLine()
				if totalPresets > 0 {
					ui.Text(c, fmt.Sprintf("%d", totalPresets)).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
						TextColor(u.TextMuted).SingleLine()
				} else {
					ui.Box(c).Size(0, 0)
				}
			})

			deltaGhostBtn(c, u, i18n.T("gotta.hub.sync_count", managedCnt), managedCnt == 0, func() {
				a.syncAllAgentsToPool(sel)
			})
			deltaPrimaryBtn(c, u, i18n.T("gotta.agentcfg.save"), func() {
				if p, err := strconv.Atoi(strings.TrimSpace(a.poolUI.portBuf)); err == nil && p > 0 && p <= 65535 {
					pool.Gateway.Port = p
				}
				if err := a.W.saveAndApplyGlobalPool(pool); err != nil {
					a.poolUI.errMsg = err.Error()
					a.poolUI.statusMsg = ""
				} else {
					a.poolUI.errMsg = ""
					a.poolUI.statusMsg = i18n.T("gotta.pool.saved")
				}
				a.W.changed()
			})
		})

		// Row 2 & 3: 2x2 Canonical Role Slots (fast | subagent, advisor | reasoning)
		slotPairs := [][2]struct{ slot, labelKey string }{
			{{agentcfg.SlotFast, "gotta.pool.slot_fast"}, {agentcfg.SlotSubagent, "gotta.pool.slot_subagent"}},
			{{agentcfg.SlotAdvisor, "gotta.pool.slot_advisor"}, {agentcfg.SlotReasoning, "gotta.pool.slot_reasoning"}},
		}
		for _, pair := range slotPairs {
			ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
				for _, item := range pair {
					item := item
					ptr := a.poolUI.roleBuf(pool, item.slot)
					modelPickerCell("pool:slot:"+item.slot, i18n.T(item.labelKey), poolSlotColor(u, item.slot), ptr, i18n.T("gotta.agentcfg.role_unset_ph"), true)
					if syncingRoles {
						pool.SetRoleModel(item.slot, *ptr)
					}
				}
			})
		}
	})
	a.poolUI.roleBufPool = pool

	if a.poolUI.errMsg != "" {
		ui.Row(c).FillWidth().Padding(6, 10).Radius(6).Background(theme.RiskDestructiveBg(u)).Children(func() {
			ui.Text(c, a.poolUI.errMsg).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(theme.RiskDestructiveFg(u)).Wrap()
		})
	} else if a.poolUI.statusMsg != "" {
		ui.Row(c).FillWidth().Padding(6, 10).Radius(6).Background(theme.StatusDone(u).Alpha(0.12)).Children(func() {
			ui.Text(c, a.poolUI.statusMsg).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(theme.StatusDone(u)).Wrap()
		})
	} else {
		ui.Box(c).Size(0, 0)
	}

	if a.poolUI.showPicker {
		renderCatalogPickerPanel(c, u, &a.poolUI.pickerQuery, totalPresets, func(presetID string) {
			a.addPoolProvider(pool, presetID)
			a.poolUI.selectedIdx = len(pool.Providers) - 1
			a.poolUI.modelQuery = ""
			a.poolUI.showPicker = false
			a.poolUI.pickerQuery = ""
			a.W.changed()
		}, func() {
			a.poolUI.showPicker = false
			a.poolUI.pickerQuery = ""
			a.W.changed()
		})
	} else {
		ui.Box(c).Size(0, 0)
	}

	// Empty state
	if len(pool.Providers) == 0 {
		empty := ui.Column(c).FillWidth().Grow(1).Padding(36, 24).Gap(12).Center()
		empty = applyCardChrome(empty, u, st, u.Surface)
		empty.Children(func() {
			ui.Icon(c, icons.Sparkles).Size(24, 24).TextColor(u.Accent)
			ui.Text(c, i18n.T("gotta.hub.pool_empty_title")).FontSize(fonts.Scale(fonts.SizeSubtitle)).
				FontWeight(600).TextColor(u.Text)
			ui.Text(c, i18n.T("gotta.hub.pool_empty_desc")).FontSize(fonts.Scale(fonts.SizeCaption)).
				TextColor(u.TextMuted).MaxWidth(480).Wrap()
			ui.Row(c).Gap(8).Children(func() {
				deltaPrimaryBtn(c, u, i18n.T("gotta.hub.pool_add_from_catalog"), func() {
					a.poolUI.showPicker = true
					a.W.changed()
				})
				deltaGhostBtn(c, u, "+ "+i18n.T("gotta.agentcfg.custom_provider"), false, func() {
					a.addPoolProvider(pool, "")
					a.poolUI.selectedIdx = len(pool.Providers) - 1
					a.W.changed()
				})
			})
		})
		return
	}

	if a.poolUI.selectedIdx < 0 || a.poolUI.selectedIdx >= len(pool.Providers) {
		a.poolUI.selectedIdx = 0
	}

	// Master-Detail split
	ui.Row(c).FillWidth().Grow(1).Shrink(1).MinWidth(0).MinHeight(0).Gap(14).Children(func() {
		// Left provider list
		ui.Scroll(c).Width(228).Shrink(0).FillHeight().MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Padding(0, 8, 0, 0).Gap(4).Children(func() {
				for i := range pool.Providers {
					i := i
					pr := pool.Providers[i]
					active := i == a.poolUI.selectedIdx
					bg := u.Surface
					bd := theme.CardBorder(u)
					if active {
						bg = u.Accent.Alpha(0.14)
						bd = u.Accent.Alpha(0.5)
					}
					row := ui.Row(c).FillWidth().Padding(8, 10).Gap(8).Radius(7).
						Background(bg).Border(1, bd).AlignItems(ui.Center).Cursor(ui.CursorPointer)
					if !active && row.Hovered() {
						row = row.Background(theme.PillHover(u))
					}
					row.OnClick(func() {
						if a.poolUI.selectedIdx != i {
							a.poolUI.selectedIdx = i
							a.poolUI.modelQuery = ""
							a.poolUI.showCatalog = false
							a.poolUI.errMsg = ""
							a.poolUI.statusMsg = ""
							a.W.changed()
						}
					}).Children(func() {
						ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
							title := pr.Name
							if title == "" {
								title = pr.ID
							}
							ui.Text(c, title).FontSize(fonts.Scale(fonts.SizeBadge + 0.5)).
								FontWeight(600).TextColor(u.Text).SingleLine().Ellipsis("…")
							api := pr.API
							if api == "" {
								api = "openai-completions"
							}
							ui.Text(c, pr.ID+" · "+api).Font(fonts.Family).
								FontSize(fonts.Scale(fonts.SizeBadge - 2)).TextColor(u.TextMuted).SingleLine().Ellipsis("…")
						})
						if q, ok := a.poolUI.quotas[strings.ToLower(strings.TrimSpace(pr.ID))]; ok && q.Supported && q.Error == "" && q.Summary != "" {
							qCol := theme.StatusDone(u)
							if !q.Available {
								qCol = theme.StatusError(u)
							}
							ui.Row(c).Height(18).Padding(0, 5).Radius(4).Background(qCol.Alpha(0.12)).Center().Shrink(0).Children(func() {
								ui.Text(c, q.Summary).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 2)).
									FontWeight(600).TextColor(qCol).MaxWidth(76).SingleLine().Ellipsis("…")
							})
						} else {
							ui.Box(c).Size(0, 0)
						}
						ui.Row(c).Height(18).Padding(0, 6).Radius(4).Background(u.Accent.Alpha(0.12)).Center().Shrink(0).Children(func() {
							ui.Text(c, fmt.Sprintf("%d", len(pr.Models))).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
								FontWeight(600).TextColor(u.Accent).SingleLine()
						})
					})
				}
			})
		})

		ui.Box(c).Width(1).FillHeight().Background(theme.ChromeDivider(u)).Shrink(0)

		// Right selected provider editor + inline searchable model manager
		ui.Scroll(c).Grow(1).Shrink(1).MinWidth(0).FillHeight().MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Padding(0, 10, 12, 0).Gap(12).Children(func() {
				a.renderHubPoolProviderDetail(c, u, st, pool, a.poolUI.selectedIdx)
			})
		})
	})
}

func (a *AgentsPane) renderHubPoolProviderDetail(
	c *ui.Context,
	u *ui.Theme,
	st theme.Style,
	pool *agentcfg.PoolConfig,
	idx int,
) {
	pc := &pool.Providers[idx]
	reveal := a.poolUI.revealKeys[idx]
	fetching := a.poolUI.fetchingIdx == idx
	cat, hasCat := agentcfg.FindProviderPreset(pc.ID)

	// Connection card
	connCard := ui.Column(c).FillWidth().Padding(14, 16).Gap(10)
	connCard = applyCardChrome(connCard, u, st, u.Surface)
	connCard.Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.TextInput(c, &pc.ID).Width(130).Height(26).Padding(2, 8).Radius(6).
				Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
				Placeholder("provider-id").
				Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u))
			ui.TextInput(c, &pc.Name).Grow(1).MinWidth(100).Height(26).Padding(2, 8).Radius(6).
				FontSize(fonts.Scale(fonts.SizeBadge)).
				Placeholder(i18n.T("gotta.hub.pool_provider_name_ph")).
				Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u))

			apiLbl := pc.API
			if apiLbl == "" {
				apiLbl = "openai-completions"
			}
			apiBtn := ui.Row(c).Height(26).Padding(0, 8).Gap(4).Radius(6).
				Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u)).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
			apiBtn.PopoverMenuButton(func(m *ui.Menu) {
				for _, api := range agentcfg.KnownAPIs() {
					api := api
					if m.Item(api).Checked(pc.API == api).Chosen() {
						pc.API = api
						a.W.changed()
					}
				}
			}, ui.PopoverMenuButtonOptions{At: ui.AnchorBottomEnd, Self: ui.AnchorTopEnd}).Children(func() {
				ui.Text(c, apiLbl).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).SingleLine()
				ui.Icon(c, icons.ChevDown).Size(10, 10).TextColor(u.TextMuted)
			})

			fetchLbl := i18n.T("gotta.hub.test_conn")
			if fetching {
				fetchLbl = i18n.T("gotta.agentcfg.fetching_models")
			}
			deltaGhostBtn(c, u, fetchLbl, fetching, func() { a.fetchPoolProviderModels(idx) })

			delBtn := ui.Box(c).Size(26, 26).Radius(6).Center().Cursor(ui.CursorPointer).Shrink(0).
				Tooltip(i18n.T("gotta.agentcfg.remove_provider"))
			if delBtn.Hovered() {
				delBtn = delBtn.Background(theme.RiskDestructiveBg(u))
			}
			delBtn.OnClick(func() {
				pool.Providers = append(pool.Providers[:idx], pool.Providers[idx+1:]...)
				if a.poolUI.selectedIdx >= len(pool.Providers) {
					a.poolUI.selectedIdx = max(0, len(pool.Providers)-1)
				}
				a.poolUI.statusMsg = ""
				a.poolUI.errMsg = ""
				a.W.changed()
			}).Children(func() {
				ui.Icon(c, icons.Trash).Size(12, 12).TextColor(u.TextMuted)
			})
		})

		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.TextInput(c, &pc.BaseURL).Grow(1).MinWidth(160).Height(26).Padding(2, 8).Radius(6).
				Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
				Placeholder("https://api.example.com/v1").
				Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u))
			keyPh := "API Key / $ENV_KEY"
			if pc.EnvKey != "" {
				keyPh = "$" + pc.EnvKey
			}
			keyInp := ui.TextInput(c, &pc.APIKey).Width(200).Height(26).Padding(2, 8).Radius(6).
				Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
				Placeholder(keyPh).
				Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u))
			if !reveal {
				keyInp.Password()
			}
			eye := ui.Box(c).Size(26, 26).Radius(6).Center().Cursor(ui.CursorPointer).Shrink(0).
				Tooltip(i18n.T("gotta.agentcfg.toggle_key"))
			if eye.Hovered() {
				eye = eye.Background(theme.PillHover(u))
			}
			eye.OnClick(func() {
				a.poolUI.revealKeys[idx] = !reveal
				a.W.changed()
			}).Children(func() {
				col := u.TextMuted
				if reveal {
					col = u.Accent
				}
				ui.Icon(c, icons.Lock).Size(12, 12).TextColor(col)
			})
		})

		if pc.EnvKey != "" {
			ui.Text(c, i18n.T("gotta.hub.pool_env_hint", pc.EnvKey)).
				Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted)
		} else {
			ui.Box(c).Size(0, 0)
		}
	})

	// Compact quota summary card inside the provider detail view.
	if q, ok := a.poolUI.quotas[strings.ToLower(strings.TrimSpace(pc.ID))]; ok && (q.Supported || q.Error != "") {
		qCard := ui.Column(c).FillWidth().Padding(10, 14).Gap(6)
		qCard = applyCardChrome(qCard, u, st, u.Surface)
		qCard.Children(func() {
			a.renderQuotaRowBody(c, u, pc.Name, pc.ID, q, true)
		})
	} else {
		ui.Box(c).Size(0, 0)
	}

	// Inline Searchable Model Manager Card (replaces cramped OS popup menu!)
	modCard := ui.Column(c).FillWidth().Padding(14, 16).Gap(10)
	modCard = applyCardChrome(modCard, u, st, u.Surface)
	modCard.Children(func() {
		mq := strings.ToLower(strings.TrimSpace(a.poolUI.modelQuery))
		var missingCat []agentcfg.ModelEntry
		if hasCat && len(cat.Models) > 0 {
			for _, cm := range cat.Models {
				if !hasModelID(pc.Models, cm.ID) {
					missingCat = append(missingCat, cm)
				}
			}
		}

		// Search / manual add + Add missing + Clear
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.TextInput(c, &a.poolUI.modelQuery).Grow(1).MinWidth(140).Height(28).Padding(2, 8).Radius(6).
				Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
				Placeholder(i18n.T("gotta.hub.pool_models_search_ph")).
				Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u)).
				OnSubmit(func() {
					mid := strings.TrimSpace(a.poolUI.modelQuery)
					if mid != "" && !hasModelID(pc.Models, mid) {
						pc.Models = append(pc.Models, agentcfg.ModelEntry{ID: mid, Name: mid})
						a.poolUI.modelQuery = ""
						a.W.changed()
					}
				})
			hasLive := strings.TrimSpace(pc.BaseURL) != ""
			if hasLive || (hasCat && len(cat.Models) > 0) {
				switch {
				case fetching:
					deltaGhostBtn(c, u, i18n.T("gotta.agentcfg.fetching_models"), true, nil)
				case hasLive && len(missingCat) > 0:
					deltaPrimaryBtn(c, u, i18n.T("gotta.hub.pool_add_all_btn"), func() {
						a.addAllPoolProviderModels(idx)
					})
				case hasLive:
					deltaGhostBtn(c, u, i18n.T("gotta.hub.pool_add_all_btn"), false, func() {
						a.addAllPoolProviderModels(idx)
					})
				case len(missingCat) > 0:
					deltaPrimaryBtn(c, u, i18n.T("gotta.agentcfg.catalog_add_all", len(missingCat)), func() {
						a.addAllPoolProviderModels(idx)
					})
				default:
					deltaGhostBtn(c, u, i18n.T("gotta.hub.pool_catalog_all_added", len(cat.Models)), true, nil)
				}
			} else {
				ui.Box(c).Size(0, 0)
			}
			if len(pc.Models) > 0 {
				deltaGhostBtn(c, u, i18n.T("gotta.hub.pool_clear_models"), false, func() {
					pc.Models = nil
					a.poolUI.statusMsg = ""
					a.poolUI.errMsg = ""
					a.W.changed()
				})
			} else {
				ui.Box(c).Size(0, 0)
			}
		})

		// Section A: Added models (wrapped chips, capped height with scroll)
		var addedShown []int
		for mi, m := range pc.Models {
			if mq == "" || strings.Contains(strings.ToLower(m.ID+" "+m.Name), mq) {
				addedShown = append(addedShown, mi)
			}
		}
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("gotta.hub.pool_models_added")).FontSize(fonts.Scale(fonts.SizeBadge)).
				FontWeight(600).TextColor(u.Text).SingleLine()
			ui.Text(c, fmt.Sprintf("%d", len(pc.Models))).FontSize(fonts.Scale(fonts.SizeBadge)).
				TextColor(u.TextMuted).SingleLine()
		})
		if len(pc.Models) == 0 {
			ui.Text(c, i18n.T("gotta.hub.pool_no_models_hint")).FontSize(fonts.Scale(fonts.SizeBadge)).
				TextColor(u.TextMuted)
		} else {
			ui.Scroll(c).FillWidth().MaxHeight(220).Children(func() {
				ui.Column(c).FillWidth().Padding(2, 8, 2, 0).Gap(4).Children(func() {
					const perRow = 3
					for off := 0; off < len(addedShown); off += perRow {
						end := min(off+perRow, len(addedShown))
						ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
							for _, mi := range addedShown[off:end] {
								mi := mi
								me := pc.Models[mi]
								fullID := me.ID
								if pc.ID != "" && !strings.Contains(fullID, "/") {
									fullID = pc.ID + "/" + me.ID
								}
								isDef := pool.DefaultModel == fullID
								isSmall := isPoolRoleModel(pool, fullID)
								bg, bd, fg := theme.InputBg(u), theme.ChromeDivider(u), u.Text
								if isDef {
									bg, bd, fg = u.Accent.Alpha(0.16), u.Accent.Alpha(0.55), u.Accent
								} else if isSmall {
									sc := theme.StatusDone(u)
									bg, bd, fg = sc.Alpha(0.13), sc.Alpha(0.5), sc
								}
								tip := i18n.T("gotta.agentcfg.set_default_tip")
								if me.Name != "" && me.Name != me.ID {
									tip = me.Name + " (" + me.ID + ")"
								}
								chip := ui.Row(c).Height(22).Padding(0, 7).Gap(4).Radius(5).
									Background(bg).Border(1, bd).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(1).MinWidth(0).
									Tooltip(tip)
								chip.OnClick(func() {
									pool.DefaultModel = fullID
									a.W.changed()
								}).Children(func() {
									ui.Text(c, me.ID).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
										TextColor(fg).SingleLine().Ellipsis("…")
									rm := ui.Box(c).Size(12, 12).Center().Cursor(ui.CursorPointer).Shrink(0).OnClick(func() {
										pc.Models = append(pc.Models[:mi], pc.Models[mi+1:]...)
										a.W.changed()
									})
									rm.Children(func() {
										ui.Text(c, "×").FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted)
									})
								})
							}
							ui.Spacer(c)
						})
					}
				})
			})
		}

		// Section B: Offline models.dev catalog reference (auto-collapses once all catalog items are added)
		if hasCat && len(cat.Models) > 0 {
			var catShown []agentcfg.ModelEntry
			for _, cm := range cat.Models {
				if mq == "" || strings.Contains(strings.ToLower(cm.ID+" "+cm.Name), mq) {
					catShown = append(catShown, cm)
				}
			}
			allAdded := len(missingCat) == 0
			expanded := !allAdded || a.poolUI.showCatalog || mq != ""
			ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))
			hdr := ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center)
			if allAdded && mq == "" {
				hdr = hdr.Cursor(ui.CursorPointer).OnClick(func() {
					a.poolUI.showCatalog = !a.poolUI.showCatalog
					a.W.changed()
				})
			}
			hdr.Children(func() {
				ui.Text(c, i18n.T("gotta.hub.pool_models_catalog")).FontSize(fonts.Scale(fonts.SizeBadge)).
					FontWeight(600).TextColor(u.TextMuted).SingleLine()
				ui.Text(c, fmt.Sprintf("%d", len(catShown))).FontSize(fonts.Scale(fonts.SizeBadge)).
					TextColor(u.TextMuted).SingleLine()
				if allAdded {
					ui.Row(c).Height(16).Padding(0, 5).Radius(4).Background(theme.StatusDone(u).Alpha(0.12)).Center().Shrink(0).Children(func() {
						ui.Text(c, "✓ "+i18n.T("gotta.hub.pool_all_added")).FontSize(fonts.Scale(fonts.SizeBadge - 2)).
							FontWeight(600).TextColor(theme.StatusDone(u)).SingleLine()
					})
				} else {
					ui.Text(c, i18n.T("gotta.hub.pool_catalog_missing_fmt", len(missingCat))).
						FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).SingleLine()
				}
				ui.Spacer(c)
				if allAdded && mq == "" {
					lbl := i18n.T("gotta.hub.pool_catalog_expand")
					if expanded {
						lbl = i18n.T("gotta.hub.pool_catalog_collapse")
					}
					ui.Text(c, lbl).FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).SingleLine().Shrink(0)
				} else {
					ui.Box(c).Size(0, 0)
				}
			})
			if expanded {
				ui.Scroll(c).FillWidth().MaxHeight(260).Children(func() {
					ui.Column(c).FillWidth().Padding(0, 8, 0, 0).Gap(3).Children(func() {
						for _, cm := range catShown {
							cm := cm
							added := hasModelID(pc.Models, cm.ID)
							bg := theme.InputBg(u)
							bd := ui.Transparent
							if added {
								bg = theme.StatusDone(u).Alpha(0.10)
								bd = theme.StatusDone(u).Alpha(0.32)
							}
							row := ui.Row(c).FillWidth().Padding(5, 8).Gap(8).Radius(6).
								Background(bg).Border(1, bd).AlignItems(ui.Center).Cursor(ui.CursorPointer)
							if row.Hovered() {
								row = row.Background(bg.Mix(u.Text, 0.06))
							}
							row.OnClick(func() {
								if added {
									for i := range pc.Models {
										if pc.Models[i].ID == cm.ID {
											pc.Models = append(pc.Models[:i], pc.Models[i+1:]...)
											break
										}
									}
								} else {
									pc.Models = append(pc.Models, cm)
								}
								a.W.changed()
							}).Children(func() {
								ui.Text(c, cm.ID).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
									TextColor(u.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
								if cm.ContextWindow > 0 {
									ui.Text(c, fmt.Sprintf("%dk", cm.ContextWindow/1000)).Font(fonts.Family).
										FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).SingleLine().Shrink(0)
								} else {
									ui.Box(c).Size(0, 0)
								}
								if cm.Reasoning {
									ui.Row(c).Height(16).Padding(0, 4).Radius(4).Background(u.Accent.Alpha(0.12)).Center().Shrink(0).Children(func() {
										ui.Text(c, i18n.T("gotta.hub.pool_reasoning")).FontSize(fonts.Scale(fonts.SizeBadge - 2)).TextColor(u.Accent).SingleLine()
									})
								} else {
									ui.Box(c).Size(0, 0)
								}
								if cm.Images {
									ui.Row(c).Height(16).Padding(0, 4).Radius(4).Background(theme.HostBadgeBg(u)).Center().Shrink(0).Children(func() {
										ui.Text(c, i18n.T("gotta.hub.pool_vision")).FontSize(fonts.Scale(fonts.SizeBadge - 2)).TextColor(theme.HostBadgeFg(u)).SingleLine()
									})
								} else {
									ui.Box(c).Size(0, 0)
								}
								stLbl := i18n.T("gotta.hub.pool_add_btn")
								stCol := u.TextMuted
								if added {
									stLbl = "✓ " + i18n.T("gotta.hub.pool_all_added")
									stCol = theme.StatusDone(u)
								}
								ui.Text(c, stLbl).Width(54).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
									FontWeight(600).TextColor(stCol).SingleLine().Shrink(0)
							})
						}
					})
				})
			} else {
				ui.Box(c).Size(0, 0)
			}
		}
	})
}

// ===========================================================================
// TAB 3: Local Gateway Console (Hero + Routing Matrix + Live Request Log)
// ===========================================================================

func (a *AgentsPane) renderHubGatewayTab(
	c *ui.Context,
	u *ui.Theme,
	st theme.Style,
	sel envTarget,
	pool *agentcfg.PoolConfig,
	snap gateway.Snapshot,
) {
	a.maybeAutoRefreshQuotas(pool)
	ui.Scroll(c).FillWidth().Grow(1).Shrink(1).MinWidth(0).MinHeight(0).Children(func() {
		ui.Column(c).FillWidth().Padding(0, 10, 16, 0).Gap(14).Children(func() {
			// 1. Hero status + endpoint + port + virtual token + KPIs
			hero := ui.Column(c).FillWidth().Padding(16, 18).Gap(12)
			hero = applyCardChrome(hero, u, st, u.Surface)
			hero.Children(func() {
				ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
					dotCol := u.TextMuted.Alpha(0.55)
					stTxt := i18n.T("gotta.pool.gateway_off")
					btnLbl := i18n.T("gotta.hub.gw_enable")
					if pool.Gateway.Enabled && snap.Running {
						dotCol = theme.StatusDone(u)
						stTxt = i18n.T("gotta.pool.gateway_on")
						btnLbl = i18n.T("gotta.hub.gw_disable")
					}
					ui.Box(c).Size(9, 9).Radius(5).Background(dotCol).Shrink(0)
					ui.Text(c, stTxt).FontSize(fonts.Scale(fonts.SizeSubtitle - 1)).FontWeight(600).
						TextColor(u.Text).SingleLine()
					ui.Spacer(c)
					if pool.Gateway.Enabled && snap.Running {
						deltaGhostBtn(c, u, btnLbl, false, func() {
							pool.Gateway.Enabled = false
							if err := a.W.saveAndApplyGlobalPool(pool); err != nil {
								a.poolUI.errMsg = err.Error()
							} else {
								a.poolUI.errMsg = ""
							}
							a.W.changed()
						})
					} else {
						deltaPrimaryBtn(c, u, btnLbl, func() {
							pool.Gateway.Enabled = true
							if p, err := strconv.Atoi(strings.TrimSpace(a.poolUI.portBuf)); err == nil && p > 0 && p <= 65535 {
								pool.Gateway.Port = p
							}
							if err := a.W.saveAndApplyGlobalPool(pool); err != nil {
								a.poolUI.errMsg = err.Error()
							} else {
								a.poolUI.errMsg = ""
							}
							a.W.changed()
						})
					}
				})

				if a.poolUI.errMsg != "" {
					ui.Row(c).FillWidth().Padding(6, 10).Radius(6).Background(theme.RiskDestructiveBg(u)).Children(func() {
						ui.Text(c, a.poolUI.errMsg).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(theme.RiskDestructiveFg(u)).Wrap()
					})
				} else if snap.LastError != "" {
					ui.Row(c).FillWidth().Padding(6, 10).Radius(6).Background(theme.RiskDestructiveBg(u)).Children(func() {
						ui.Text(c, snap.LastError).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(theme.RiskDestructiveFg(u)).Wrap()
					})
				} else if a.poolUI.statusMsg != "" {
					ui.Row(c).FillWidth().Padding(6, 10).Radius(6).Background(theme.StatusDone(u).Alpha(0.12)).Children(func() {
						ui.Text(c, a.poolUI.statusMsg).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(theme.StatusDone(u)).Wrap()
					})
				} else {
					ui.Box(c).Size(0, 0)
				}

				// Dual Endpoints (OpenAI + Claude/Anthropic) + Port
				origin := pool.Gateway.Origin()
				if snap.Running && snap.Origin != "" {
					origin = snap.Origin
				}
				ep := origin + "/v1"
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, i18n.T("gotta.hub.gw_endpoint_openai")).Width(74).FontSize(fonts.Scale(fonts.SizeBadge)).
						TextColor(u.TextMuted).Shrink(0)
					ui.Row(c).Grow(1).MinWidth(140).Height(28).Padding(0, 10).Radius(6).
						Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u)).
						AlignItems(ui.Center).Children(func() {
						ui.Text(c, ep).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
							TextColor(u.Text).SingleLine().Grow(1)
						cp := ui.Box(c).Size(22, 22).Radius(4).Center().Cursor(ui.CursorPointer).Tooltip(i18n.T("gotta.proto.copy"))
						cp.OnClick(func() {
							a.W.svc.WriteClipboard(ep)
							a.poolUI.statusMsg = i18n.T("gotta.pool.gateway_copied")
							a.W.changed()
						}).Children(func() {
							ui.Icon(c, icons.Copy).Size(12, 12).TextColor(u.TextMuted)
						})
					})
					ui.Text(c, i18n.T("gotta.pool.gateway_port")).FontSize(fonts.Scale(fonts.SizeBadge)).
						TextColor(u.TextMuted).Shrink(0)
					ui.TextInput(c, &a.poolUI.portBuf).Width(70).Height(28).Padding(2, 7).Radius(6).
						Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
						Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u))
					deltaGhostBtn(c, u, i18n.T("gotta.hub.gw_apply_port"), false, func() {
						p, err := strconv.Atoi(strings.TrimSpace(a.poolUI.portBuf))
						if err != nil || p <= 0 || p > 65535 {
							a.poolUI.errMsg = i18n.T("gotta.hub.gw_port_bad")
							a.W.changed()
							return
						}
						pool.Gateway.Port = p
						if err := a.W.saveAndApplyGlobalPool(pool); err != nil {
							a.poolUI.errMsg = err.Error()
						} else {
							a.poolUI.errMsg = ""
							a.poolUI.statusMsg = i18n.T("gotta.pool.saved")
						}
						a.W.changed()
					})
				})
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, i18n.T("gotta.hub.gw_endpoint_claude")).Width(74).FontSize(fonts.Scale(fonts.SizeBadge)).
						TextColor(u.TextMuted).Shrink(0).Tooltip(i18n.T("gotta.hub.gw_endpoint_claude_tip"))
					ui.Row(c).Grow(1).MinWidth(140).Height(28).Padding(0, 10).Radius(6).
						Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u)).
						AlignItems(ui.Center).Tooltip(i18n.T("gotta.hub.gw_endpoint_claude_tip")).Children(func() {
						ui.Text(c, origin).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
							TextColor(u.Text).SingleLine().Grow(1)
						cp := ui.Box(c).Size(22, 22).Radius(4).Center().Cursor(ui.CursorPointer).Tooltip(i18n.T("gotta.proto.copy"))
						cp.OnClick(func() {
							a.W.svc.WriteClipboard(origin)
							a.poolUI.statusMsg = i18n.T("gotta.pool.gateway_copied")
							a.W.changed()
						}).Children(func() {
							ui.Icon(c, icons.Copy).Size(12, 12).TextColor(u.TextMuted)
						})
					})
				})

				// Virtual Token row
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, i18n.T("gotta.hub.gw_token")).Width(74).FontSize(fonts.Scale(fonts.SizeBadge)).
						TextColor(u.TextMuted).Shrink(0)
					shownTok := strings.Repeat("•", 20)
					if a.poolUI.revealToken {
						shownTok = pool.Gateway.Token
					}
					ui.Row(c).Grow(1).MinWidth(140).Height(28).Padding(0, 10).Gap(4).Radius(6).
						Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u)).
						AlignItems(ui.Center).Children(func() {
						ui.Text(c, shownTok).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
							TextColor(u.Text).SingleLine().Ellipsis("…").Grow(1)
						eye := ui.Box(c).Size(22, 22).Radius(4).Center().Cursor(ui.CursorPointer).Tooltip(i18n.T("gotta.agentcfg.toggle_key"))
						eye.OnClick(func() {
							a.poolUI.revealToken = !a.poolUI.revealToken
							a.W.changed()
						}).Children(func() {
							col := u.TextMuted
							if a.poolUI.revealToken {
								col = u.Accent
							}
							ui.Icon(c, icons.Lock).Size(12, 12).TextColor(col)
						})
						cp := ui.Box(c).Size(22, 22).Radius(4).Center().Cursor(ui.CursorPointer).Tooltip(i18n.T("gotta.proto.copy"))
						cp.OnClick(func() {
							a.W.svc.WriteClipboard(pool.Gateway.Token)
							a.poolUI.statusMsg = i18n.T("gotta.hub.gw_token_copied")
							a.W.changed()
						}).Children(func() {
							ui.Icon(c, icons.Copy).Size(12, 12).TextColor(u.TextMuted)
						})
						rg := ui.Box(c).Size(22, 22).Radius(4).Center().Cursor(ui.CursorPointer).Tooltip(i18n.T("gotta.hub.gw_token_regen"))
						rg.OnClick(func() { a.regenerateGatewayToken() }).Children(func() {
							ui.Icon(c, icons.Refresh).Size(12, 12).TextColor(u.TextMuted)
						})
					})
				})

				// KPI strip
				ui.Row(c).FillWidth().Gap(8).Children(func() {
					kpis := []struct {
						label string
						val   string
						col   ui.Color
					}{
						{i18n.T("gotta.hub.gw_kpi_providers"), fmt.Sprintf("%d", snap.Providers), u.Text},
						{i18n.T("gotta.hub.gw_kpi_models"), fmt.Sprintf("%d", snap.Models), u.Text},
						{i18n.T("gotta.hub.gw_kpi_reqs"), fmt.Sprintf("%d", snap.TotalReqs), u.Accent},
						{i18n.T("gotta.hub.gw_kpi_errors"), fmt.Sprintf("%d", snap.ErrorReqs), func() ui.Color {
							if snap.ErrorReqs > 0 {
								return theme.StatusError(u)
							}
							return u.TextMuted
						}()},
						{i18n.T("gotta.hub.gw_kpi_active"), fmt.Sprintf("%d", snap.ActiveReqs), u.Text},
					}
					for _, k := range kpis {
						ui.Column(c).Grow(1).Padding(8, 10).Gap(2).Radius(6).
							Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u)).Children(func() {
							ui.Text(c, k.val).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeSubtitle)).
								FontWeight(700).TextColor(k.col).SingleLine()
							ui.Text(c, k.label).FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).SingleLine()
						})
					}
				})
			})

			// 2. Provider Quotas Card
			a.renderHubQuotasCard(c, u, st, pool)

			// 3. Installed Agent Routing Matrix
			matCard := ui.Column(c).FillWidth().Padding(14, 16).Gap(10)
			matCard = applyCardChrome(matCard, u, st, u.Surface)
			matCard.Children(func() {
				managed := countManagedAgents(pool)
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, i18n.T("gotta.hub.gw_routing_title")).FontSize(fonts.Scale(fonts.SizeItem)).
						FontWeight(600).TextColor(u.Text).SingleLine()
					ui.Spacer(c)
					deltaGhostBtn(c, u, i18n.T("gotta.hub.sync_count", managed), managed == 0, func() {
						a.syncAllAgentsToPool(sel)
					})
				})
				var installed []agentcli.DetectedAgent
				for _, ag := range sortDetectedAgents(sel.Probe.Agents) {
					if ag.Installed {
						if _, ok := agentcfg.FindSpec(ag.Preset.ID); ok {
							installed = append(installed, ag)
						}
					}
				}
				if len(installed) == 0 {
					ui.Text(c, i18n.T("gotta.hub.gw_routing_empty")).FontSize(fonts.Scale(fonts.SizeCaption)).
						TextColor(u.TextMuted)
				} else {
					for _, ag := range installed {
						ag := ag
						spec, _ := agentcfg.FindSpec(ag.Preset.ID)
						curMode := pool.ModeFor(spec.AgentID)
						ui.Row(c).FillWidth().Padding(6, 8).Gap(8).Radius(6).
							Background(theme.InputBg(u)).AlignItems(ui.Center).Children(func() {
							ui.Icon(c, icons.ForAgent(spec.AgentID)).Size(14, 14).TextColor(u.Accent).Shrink(0)
							ui.Text(c, ag.Preset.Name).FontSize(fonts.Scale(fonts.SizeBadge + 0.5)).
								FontWeight(500).TextColor(u.Text).Grow(1).MinWidth(80).SingleLine().Ellipsis("…")
							ui.Row(c).Padding(2, 2).Gap(2).Radius(6).
								Background(u.Surface).Border(1, theme.ChromeDivider(u)).AlignItems(ui.Center).Shrink(0).Children(func() {
								for _, opt := range []struct{ id, key string }{
									{agentcfg.ModeNative, "gotta.pool.mode_native"},
									{agentcfg.ModeDirect, "gotta.pool.mode_direct"},
									{agentcfg.ModeGateway, "gotta.pool.mode_gateway"},
								} {
									opt := opt
									active := curMode == opt.id
									bg := ui.Transparent
									fg := u.TextMuted
									wt := 400
									if active {
										col := u.Accent
										if opt.id == agentcfg.ModeGateway {
											col = theme.StatusDone(u)
										}
										bg = col.Alpha(0.18)
										fg = col
										wt = 600
									}
									seg := ui.Row(c).Height(20).Padding(0, 9).Radius(4).Background(bg).
										AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
									seg.OnClick(func() {
										if curMode != opt.id {
											a.switchAgentPoolMode(sel, spec, opt.id)
										}
									}).Children(func() {
										ui.Text(c, i18n.T(opt.key)).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
											FontWeight(wt).TextColor(fg).SingleLine()
									})
								}
							})
						})
					}
				}
			})

			// 3. Recent Requests Log (zero secrets!)
			logCard := ui.Column(c).FillWidth().Padding(14, 16).Gap(8)
			logCard = applyCardChrome(logCard, u, st, u.Surface)
			logCard.Children(func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, i18n.T("gotta.hub.gw_logs_title")).FontSize(fonts.Scale(fonts.SizeItem)).
						FontWeight(600).TextColor(u.Text).SingleLine()
					ui.Spacer(c)
					ui.Text(c, i18n.T("gotta.hub.gw_no_secrets_hint")).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
						TextColor(u.TextMuted).SingleLine()
				})
				if len(snap.RecentCalls) == 0 {
					ui.Text(c, i18n.T("gotta.hub.gw_logs_empty")).FontSize(fonts.Scale(fonts.SizeBadge)).
						TextColor(u.TextMuted).Wrap()
				} else {
					for i := len(snap.RecentCalls) - 1; i >= 0; i-- {
						entry := snap.RecentCalls[i]
						stCol := theme.StatusDone(u)
						if entry.Status >= 400 || entry.Error != "" {
							stCol = theme.StatusError(u)
						}
						ui.Row(c).FillWidth().Padding(5, 8).Gap(8).Radius(5).
							Background(theme.InputBg(u)).AlignItems(ui.Center).Children(func() {
							ui.Text(c, entry.At.Format("15:04:05")).Font(fonts.Family).
								FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).Shrink(0)
							ui.Row(c).Width(36).Height(18).Radius(4).Background(stCol.Alpha(0.14)).Center().Shrink(0).Children(func() {
								ui.Text(c, fmt.Sprintf("%d", entry.Status)).Font(fonts.Family).
									FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).TextColor(stCol).SingleLine()
							})
							ui.Text(c, entry.Path).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
								TextColor(u.TextMuted).Width(148).SingleLine().Ellipsis("…").Shrink(0)
							ui.Text(c, entry.Model).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
								TextColor(u.Text).Grow(1).MinWidth(80).SingleLine().Ellipsis("…")
							ui.Text(c, fmt.Sprintf("%dms", entry.LatencyMS)).Font(fonts.Family).
								FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).Shrink(0)
						})
					}
				}
			})
		})
	})
}

func (a *AgentsPane) renderHubQuotasCard(c *ui.Context, u *ui.Theme, st theme.Style, pool *agentcfg.PoolConfig) {
	qCard := ui.Column(c).FillWidth().Padding(14, 16).Gap(10)
	qCard = applyCardChrome(qCard, u, st, u.Surface)
	qCard.Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("gotta.hub.gw_quotas_title")).FontSize(fonts.Scale(fonts.SizeItem)).
				FontWeight(600).TextColor(u.Text).SingleLine()
			if !a.poolUI.quotasFetchedAt.IsZero() {
				ui.Text(c, i18n.T("gotta.hub.gw_quotas_updated", a.poolUI.quotasFetchedAt.Format("15:04:05"))).
					FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).SingleLine()
			} else {
				ui.Box(c).Size(0, 0)
			}
			ui.Spacer(c)
			refBtn := ui.Row(c).Size(24, 24).Radius(6).Justify(ui.Center).AlignItems(ui.Center).
				Cursor(ui.CursorPointer).Shrink(0).
				Tooltip(i18n.T("gotta.hub.gw_quotas_refresh")).Label(i18n.T("gotta.hub.gw_quotas_refresh"))
			if refBtn.Hovered() && !a.poolUI.quotasLoading {
				refBtn = refBtn.Background(theme.PillHover(u))
			}
			refBtn.OnClick(func() {
				a.refreshPoolQuotas(true)
			}).Children(func() {
				if a.poolUI.quotasLoading {
					ui.Spinner(c).Size(12, 12).TextColor(u.Accent)
				} else {
					ui.Icon(c, icons.Refresh).Size(12, 12).TextColor(u.TextMuted)
				}
			})
		})

		if len(pool.Providers) == 0 {
			ui.Text(c, i18n.T("gotta.hub.gw_quotas_empty")).FontSize(fonts.Scale(fonts.SizeCaption)).
				TextColor(u.TextMuted)
			return
		}

		for _, pr := range pool.Providers {
			q, hasQ := a.poolUI.quotas[strings.ToLower(strings.TrimSpace(pr.ID))]
			if !hasQ {
				q = gateway.ProviderQuota{
					ProviderID:   pr.ID,
					ProviderName: pr.Name,
					Adapter:      gateway.DetectQuotaAdapter(pr),
					Supported:    gateway.DetectQuotaAdapter(pr) != "",
				}
			}
			ui.Column(c).Key("gw-quota:"+pr.ID).FillWidth().Padding(8, 10).Gap(6).Radius(7).
				Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u)).Children(func() {
				a.renderQuotaRowBody(c, u, pr.Name, pr.ID, q, false)
			})
		}
	})
}

func (a *AgentsPane) renderQuotaRowBody(c *ui.Context, u *ui.Theme, name, id string, q gateway.ProviderQuota, showRefresh bool) {
	title := strings.TrimSpace(name)
	if title == "" {
		title = strings.TrimSpace(id)
	}
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, title).FontSize(fonts.Scale(fonts.SizeBadge + 0.5)).
			FontWeight(600).TextColor(u.Text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(48)
		if q.Plan != "" {
			ui.Row(c).Height(17).Padding(0, 6).Radius(4).Background(u.Accent.Alpha(0.12)).Center().Shrink(0).Children(func() {
				ui.Text(c, q.Plan).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 2)).
					FontWeight(600).TextColor(u.Accent).SingleLine()
			})
		} else {
			ui.Box(c).Size(0, 0)
		}
		ui.Spacer(c)

		switch {
		case q.FetchedAt.IsZero() && a.poolUI.quotasLoading:
			ui.Row(c).Gap(5).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Spinner(c).Size(10, 10).TextColor(u.TextMuted)
				ui.Text(c, i18n.T("gotta.hub.gw_quotas_loading")).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
					TextColor(u.TextMuted).SingleLine()
			})
		case !q.FetchedAt.IsZero() && !q.Supported:
			ui.Text(c, i18n.T("gotta.hub.gw_quotas_unsupported")).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
				TextColor(u.TextMuted).SingleLine().Shrink(0)
		case q.Error != "":
			errTxt := q.Error
			if errTxt == "API key not set" {
				errTxt = i18n.T("gotta.hub.gw_quotas_no_key")
			}
			ui.Text(c, errTxt).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
				TextColor(theme.StatusError(u)).MaxWidth(240).SingleLine().Ellipsis("…").Tooltip(errTxt).Shrink(1)
		case q.Unlimited:
			lbl := i18n.T("gotta.hub.gw_quotas_unlimited")
			if q.TotalUsed != nil {
				lbl += " · " + i18n.T("gotta.hub.gw_quotas_used") + " " + gateway.FormatQuotaAmount(*q.TotalUsed, q.Currency)
			}
			ui.Text(c, lbl).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
				FontWeight(600).TextColor(theme.StatusDone(u)).SingleLine().Shrink(0)
		case q.Balance != nil || q.Summary != "":
			val := q.Summary
			if q.Balance != nil {
				val = gateway.FormatQuotaAmount(*q.Balance, q.Currency)
			}
			col := theme.StatusDone(u)
			if !q.Available {
				col = theme.StatusError(u)
			}
			ui.Text(c, val).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
				FontWeight(700).TextColor(col).SingleLine().Shrink(0)
		default:
			ui.Text(c, i18n.T("gotta.hub.gw_quotas_unsupported")).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
				TextColor(u.TextMuted).SingleLine().Shrink(0)
		}

		if showRefresh {
			refBtn := ui.Row(c).Size(22, 22).Radius(5).Justify(ui.Center).AlignItems(ui.Center).
				Cursor(ui.CursorPointer).Shrink(0).
				Tooltip(i18n.T("gotta.hub.gw_quotas_refresh")).Label(i18n.T("gotta.hub.gw_quotas_refresh"))
			if refBtn.Hovered() && !a.poolUI.quotasLoading {
				refBtn = refBtn.Background(theme.PillHover(u))
			}
			refBtn.OnClick(func() {
				a.refreshPoolQuotas(true)
			}).Children(func() {
				if a.poolUI.quotasLoading {
					ui.Spinner(c).Size(10, 10).TextColor(u.Accent)
				} else {
					ui.Icon(c, icons.Refresh).Size(11, 11).TextColor(u.TextMuted)
				}
			})
		} else {
			ui.Box(c).Size(0, 0)
		}
	})

	for _, w := range q.Windows {
		pct := float32(w.UsedPercent)
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		fillCol := theme.StatusDone(u)
		if w.Exceeded || pct >= 90 {
			fillCol = theme.StatusError(u)
		} else if pct >= 70 {
			fillCol = theme.StatusBlocked(u)
		}
		lbl := localizedQuotaWindowLabel(w.Label)
		var metric string
		switch {
		case w.Unit == "%":
			metric = fmt.Sprintf("%s %.0f%%", i18n.T("gotta.hub.gw_quotas_remaining"), 100-pct)
		case w.Limit > 0:
			metric = fmt.Sprintf("%.2f / %.2f", w.Used, w.Limit)
		default:
			metric = fmt.Sprintf("%.0f%%", pct)
		}
		resetStr := ""
		if !w.ResetAt.IsZero() {
			if rem := time.Until(w.ResetAt); rem > 0 {
				resetStr = i18n.T("gotta.hub.gw_quotas_reset_in", formatResetDuration(rem))
			}
		}
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, lbl).Width(56).FontSize(fonts.Scale(fonts.SizeBadge - 1.5)).
				TextColor(u.TextMuted).SingleLine().Shrink(0)
			ui.Box(c).Grow(1).Height(5).Radius(3).Background(u.Text.Alpha(0.10)).Clip().Children(func() {
				ui.Row(c).Fill().Gap(0).Children(func() {
					if pct > 0 {
						ui.Box(c).Grow(pct).FillHeight().Radius(3).Background(fillCol)
					} else {
						ui.Box(c).Size(0, 0)
					}
					if pct < 100 {
						ui.Box(c).Grow(100 - pct).FillHeight()
					} else {
						ui.Box(c).Size(0, 0)
					}
				})
			})
			ui.Text(c, metric).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1.5)).
				TextColor(u.Text).SingleLine().Shrink(0)
			if resetStr != "" {
				ui.Text(c, resetStr).FontSize(fonts.Scale(fonts.SizeBadge - 2)).
					TextColor(u.TextMuted).SingleLine().Shrink(0)
			} else {
				ui.Box(c).Size(0, 0)
			}
		})
	}
}

func localizedQuotaWindowLabel(lbl string) string {
	switch strings.ToLower(strings.TrimSpace(lbl)) {
	case "5h":
		return i18n.T("gotta.hub.gw_quotas_window_5h")
	case "weekly":
		return i18n.T("gotta.hub.gw_quotas_window_weekly")
	case "monthly":
		return i18n.T("gotta.hub.gw_quotas_window_monthly")
	case "daily":
		return i18n.T("gotta.hub.gw_quotas_window_daily")
	default:
		return lbl
	}
}

func formatResetDuration(d time.Duration) string {
	if d < time.Minute {
		return "<1m"
	}
	mins := int(d.Minutes())
	days := mins / (24 * 60)
	mins %= 24 * 60
	hrs := mins / 60
	mins %= 60
	switch {
	case days > 0:
		return fmt.Sprintf("%dd %dh", days, hrs)
	case hrs > 0:
		return fmt.Sprintf("%dh %dm", hrs, mins)
	default:
		return fmt.Sprintf("%dm", mins)
	}
}
