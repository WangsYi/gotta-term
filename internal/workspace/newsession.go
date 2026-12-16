package workspace

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcli"
	"gotta/internal/agentproto"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/settings"
	"gotta/internal/theme"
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
	Placement           string // "replace", "split-right", "split-below"
	editingDir          bool
	showLabel           bool
	launching           bool
	wantFocus           bool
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

// OpenNewSession opens or focuses an inline New Session Canvas, optionally
// pre-populated with targetID and project directory cwd.
func (w *Workspace) OpenNewSession(targetID, cwd string) {
	w.agentAsk = nil
	if targetID == "" {
		if targetID == "" {
			targetID = "local"
		}
		if fTarget, fCwd := w.focusedEnvAndCwd(); fTarget != "" && cwd == "" {
			targetID = fTarget
			if fCwd != "" {
				cwd = fCwd
			}
		}
	}
	for i, t := range w.Tabs {
		if t == nil || t.Focused == nil {
			continue
		}
		if ns, ok := t.Focused.Leaf.(*NewSessionPane); ok {
			ns.applyTargetAndDir(targetID, cwd)
			ns.wantFocus = true
			w.Activate(i)
			if _, ok := w.daemonMgrFor().envProbes[ns.TargetID]; !ok {
				w.ProbeEnvironment(ns.TargetID)
			}
			return
		}
	}
	ns := NewNewSessionPane(w, targetID, cwd)
	t := NewTabWith(ns)
	t.Space = w.spaceForTab(w.curSpaceKey(), t)
	w.Tabs = append(w.Tabs, t)
	w.Activate(len(w.Tabs) - 1)
	w.ProbeAllEnvironments()
	if _, ok := w.daemonMgrFor().envProbes[ns.TargetID]; !ok {
		w.ProbeEnvironment(ns.TargetID)
	}
	if w.invalidate != nil {
		w.invalidate()
	}
}

// OpenNewSessionReplacingEmpty morphs the blank startup tab into Kettu's
// inline New Session Canvas so launch never leaves a spare empty terminal row.
func (w *Workspace) OpenNewSessionReplacingEmpty() {
	targetID := "local"
	_, cwd := w.suggestedCwdForTarget(targetID)
	ns := NewNewSessionPane(w, targetID, cwd)
	if len(w.Tabs) == 1 && w.Tabs[0] != nil && w.Tabs[0].LeafCount() == 1 && w.Tabs[0].Focused != nil {
		n := w.Tabs[0].Focused
		if n.Leaf != nil {
			n.Leaf.Close()
		}
		n.Leaf = ns
		n.DaemonHost = ""
		n.DaemonPaneID = ""
		n.DaemonLabel = ""
		n.confKey = ""
		w.Tabs[0].Focused = n
		w.Activate(0)
	} else {
		t := NewTabWith(ns)
		t.Space = w.spaceForTab(w.curSpaceKey(), t)
		w.Tabs = append(w.Tabs, t)
		w.Activate(len(w.Tabs) - 1)
	}
	w.ProbeAllEnvironments()
	if _, ok := w.daemonMgrFor().envProbes[ns.TargetID]; !ok {
		w.ProbeEnvironment(ns.TargetID)
	}
}

func (ns *NewSessionPane) applyTargetAndDir(targetID, cwd string) {
	if targetID != "" && targetID != ns.TargetID {
		ns.TargetID = targetID
		if cwd == "" {
			_, ns.Cwd = ns.W.suggestedCwdForTarget(targetID)
		}
		if _, ok := ns.W.daemonMgrFor().envProbes[targetID]; !ok {
			ns.W.ProbeEnvironment(targetID)
		}
	}
	if cwd != "" {
		ns.Cwd = cwd
	}
	if ns.Cwd == "" {
		_, ns.Cwd = ns.W.suggestedCwdForTarget(ns.TargetID)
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
				ns.Cwd = paths[0]
				ns.editingDir = false
				ns.W.AddProject(ns.TargetID, ns.Cwd)
				ns.W.changed()
			})
		}
	}()
}

func (ns *NewSessionPane) submitLaunch(sel envTarget) {
	ns.submitLaunchWithOpts(sel, "", false)
}

func (ns *NewSessionPane) submitLaunchWithOpts(sel envTarget, resumeID string, contLatest bool) {
	binPath := ""
	if ns.AgentID != "" {
		for _, ag := range sel.Probe.Agents {
			if ag.Preset.ID == ns.AgentID && ag.Installed {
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
	req := LaunchAgentRequest{
		TargetID:        ns.TargetID,
		AgentID:         ns.AgentID,
		BinaryPath:      binPath,
		Cwd:             ns.Cwd,
		Label:           ns.Label,
		Prompt:          ns.Prompt,
		Yolo:            ns.Yolo,
		ResumeSessionID: resumeID,
		ContinueLatest:  contLatest,
		Model:           ns.Model,
		ThinkingLevel:   ns.ThinkingLevel,
		Placement:       placement,
		ReplaceTab:      repTab,
		ReplaceNode:     repNode,
	}
	if !ns.UseCLI && ns.AgentID != "" {
		if pre, ok := agentcli.FindPreset(ns.AgentID); ok && pre.SupportsStructured() {
			ns.W.LaunchStructuredAgent(req)
			return
		}
	}
	ns.W.LaunchAgent(req)
}

// View renders Kettu's inline New Session Canvas.
func (ns *NewSessionPane) View(c *ui.Context) ui.Element {
	u := c.Theme()
	w := ns.W
	targets := w.ListEnvTargets()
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
		ns.TargetID = sel.ID
	}
	if !ns.agentPickedManually && sel.Probed && ns.AgentID != "" {
		ns.AgentID = pickInstalledAgent(sel.Probe.Agents, ns.AgentID)
	}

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
		if ag.Preset.ID == ns.AgentID {
			aCopy := ag
			curAgent = &aCopy
		}
	}

	return ui.Scroll(c).TrackScroll(&ns.scroll).Fill().Background(theme.PaneCardBg(u)).Children(func() {
		ui.Column(c).FillWidth().Padding(42, 28, 32, 28).AlignItems(ui.Center).Children(func() {
			ui.Column(c).FillWidth().MaxWidth(740).Gap(18).Children(func() {
				// Calm hero heading
				ui.Column(c).FillWidth().Gap(6).Children(func() {
					ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
						ui.Row(c).Size(30, 30).Radius(8).Background(theme.PillActive(u)).
							Justify(ui.Center).AlignItems(ui.Center).Children(func() {
							ui.Icon(c, icons.Terminal).Size(15, 15).TextColor(u.Accent)
						})
						ui.Text(c, i18n.T("gotta.newsession.title")).FontSize(fonts.Scale(fonts.SizeTitle)).
							FontWeight(600).TextColor(u.Text).SingleLine()
					})
					ui.Text(c, i18n.T("gotta.newsession.subtitle")).FontSize(fonts.Scale(fonts.SizeCaption)).
						TextColor(u.TextMuted).Wrap()
				})

				// Quick Project Chips from registered/recent projects
				_, projects := w.sidebarProjects("")
				if len(projects) > 0 {
					ui.Row(c).FillWidth().Gap(6).Clip().Children(func() {
						limit := min(len(projects), 5)
						for _, p := range projects[:limit] {
							p := p
							active := strings.EqualFold(p.targetID, ns.TargetID) &&
								strings.EqualFold(normalizeProjectDir(p.targetID, p.dir), normalizeProjectDir(ns.TargetID, ns.Cwd))
							chip := ui.Row(c).Height(26).Padding(0, 10).Gap(6).Radius(7).
								AlignItems(ui.Center).Cursor(ui.CursorPointer)
							fg := u.TextMuted
							if active {
								chip = chip.Background(theme.PillActive(u)).Border(1, theme.PillActiveBorder(u))
								fg = u.Text
							} else {
								chip = chip.Background(theme.InputBg(u)).Border(1, theme.CardBorder(u))
								if chip.Hovered() {
									chip = chip.Background(theme.PillHover(u))
									fg = u.Text
								}
							}
							chip.OnClick(func() {
								ns.applyTargetAndDir(p.targetID, p.dir)
								w.changed()
							}).Children(func() {
								ui.Icon(c, icons.ProjectFolder).Size(12, 12).TextColor(func() ui.Color {
									if active {
										return u.Accent
									}
									return ui.Hex("#4D9BF5").Alpha(0.85)
								}())
								ui.Text(c, p.name).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).
									TextColor(fg).SingleLine()
								if p.envLabel != "" {
									ui.Text(c, p.envLabel).FontSize(fonts.Scale(fonts.SizeBadge)).
										TextColor(u.TextMuted).SingleLine()
								}
							})
						}
					})
				}

				// Kettu Composer Card
				ui.Column(c).FillWidth().Radius(14).Background(theme.ComposerBg(u)).
					Border(1, theme.ComposerBorder(u)).Padding(14, 16, 12, 16).Gap(12).Children(func() {
					promptHint := i18n.T("gotta.newsession.prompt_agent")
					if ns.AgentID == "" {
						promptHint = i18n.T("gotta.newsession.prompt_shell")
					}
					inp := ui.TextInput(c, &ns.Prompt).FillWidth().Height(36).
						FontSize(fonts.Scale(fonts.SizeItem)).
						Placeholder(promptHint).Background(ui.Transparent).Border(0, ui.Transparent).
						OnSubmit(func() {
							ns.submitLaunch(sel)
						})
					if ns.wantFocus {
						inp.Focus()
						ns.wantFocus = false
					}

					// Composer Bottom Controls Bar
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						// Permission / YOLO toggle
						if ns.AgentID != "" {
							perm := ui.Row(c).Height(28).Padding(0, 9).Gap(5).Radius(7).
								AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
							permFg := u.TextMuted
							if ns.Yolo {
								perm = perm.Background(theme.StatusBlocked(u).Alpha(0.15)).Border(1, theme.StatusBlocked(u).Alpha(0.45))
								permFg = theme.StatusBlocked(u)
							} else {
								perm = perm.Background(theme.InputBg(u)).Border(1, theme.CardBorder(u))
								if perm.Hovered() {
									perm = perm.Background(theme.PillHover(u))
									permFg = u.Text
								}
							}
							permLabel := i18n.T("gotta.composer.ask_short")
							if ns.Yolo {
								permLabel = i18n.T("gotta.composer.yolo_short")
							}
							perm.Tooltip(i18n.T("gotta.newsession.ask_mode")).OnClick(func() {
								ns.Yolo = !ns.Yolo
								w.changed()
							}).Children(func() {
								ui.Icon(c, icons.Lock).Size(12, 12).TextColor(permFg)
								ui.Text(c, permLabel).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).
									TextColor(permFg).SingleLine()
							})
						}

						// Optional label toggle
						lblBtn := ui.Row(c).Height(28).Padding(0, 9).Gap(5).Radius(7).
							AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
							Background(theme.InputBg(u)).Border(1, theme.CardBorder(u))
						lblFg := u.TextMuted
						if ns.showLabel || ns.Label != "" {
							lblBtn = lblBtn.Background(theme.PillActive(u)).Border(1, theme.PillActiveBorder(u))
							lblFg = u.Text
						} else if lblBtn.Hovered() {
							lblBtn = lblBtn.Background(theme.PillHover(u))
							lblFg = u.Text
						}
						lblText := i18n.T("gotta.newsession.label_btn")
						if ns.Label != "" {
							lblText = ns.Label
						}
						lblBtn.OnClick(func() {
							ns.showLabel = !ns.showLabel
							w.changed()
						}).Children(func() {
							ui.Text(c, lblText).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(lblFg).SingleLine()
						})

						ui.Spacer(c)

						// Segmented toggle: Native Structured Protocol (ACP/RPC) vs Interactive CLI
						var curPreset agentcli.Preset
						var hasPreset bool
						if ns.AgentID != "" {
							curPreset, hasPreset = agentcli.FindPreset(ns.AgentID)
						}
						if hasPreset && curPreset.SupportsStructured() {
							ui.Row(c).Height(28).Padding(2, 2).Gap(2).Radius(7).Shrink(0).
								Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
								AlignItems(ui.Center).Children(func() {
								nativeActive := !ns.UseCLI
								natBg := ui.Transparent
								natFg := u.TextMuted
								if nativeActive {
									natBg = theme.PillActive(u)
									natFg = u.Accent
								}
								natBtn := ui.Row(c).Height(22).Padding(0, 8).Radius(5).
									Background(natBg).AlignItems(ui.Center).Cursor(ui.CursorPointer)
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
								})

								cliActive := ns.UseCLI
								cliBg := ui.Transparent
								cliFg := u.TextMuted
								if cliActive {
									cliBg = theme.PillActive(u)
									cliFg = u.Text
								}
								cliBtn := ui.Row(c).Height(22).Padding(0, 8).Radius(5).
									Background(cliBg).AlignItems(ui.Center).Cursor(ui.CursorPointer)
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
								})
							})
						} else {
							ui.Box(c).Size(0, 0)
						}

						// Kettu-style Agent & Version PopoverMenuButton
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
						}
						agPick := ui.Row(c).Height(28).Padding(0, 10).Gap(6).Radius(7).
							AlignItems(ui.Center).Cursor(ui.CursorPointer).
							Background(theme.InputBg(u)).Border(1, theme.CardBorder(u))
						if agPick.Hovered() {
							agPick = agPick.Background(theme.PillHover(u))
						}
						agPick.PopoverMenuButton(func(m *ui.Menu) {
							for _, ag := range installedAgents {
								ag := ag
								lbl := ag.Preset.Name
								if ag.Version != "" {
									lbl += "  ·  v" + ag.Version
								}
								if m.Item(lbl).Checked(ns.AgentID == ag.Preset.ID).Chosen() {
									ns.AgentID = ag.Preset.ID
									ns.agentPickedManually = true
									w.changed()
								}
							}
							if len(installedAgents) > 0 {
								m.Separator()
							}
							if m.Item(i18n.T("gotta.env.plain_shell")).Checked(ns.AgentID == "").Chosen() {
								ns.AgentID = ""
								ns.agentPickedManually = true
								w.changed()
							}
							if len(missingAgents) > 0 {
								m.Separator()
								m.Submenu(i18n.T("gotta.newsession.not_installed"), func(sm *ui.Menu) {
									for _, ag := range missingAgents {
										ag := ag
										if sm.Item(ag.Preset.Name).Chosen() {
											ns.AgentID = ag.Preset.ID
											ns.agentPickedManually = true
											w.changed()
										}
									}
								})
							}
							m.Separator()
							if m.Item(i18n.T("gotta.env.sidebar_hub")).Chosen() {
								w.OpenAgentsPage(ns.TargetID)
							}
						}).Children(func() {
							ui.Icon(c, agentIcon).Size(13, 13).TextColor(u.Accent)
							ui.Text(c, agentTitle).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(600).
								TextColor(u.Text).SingleLine()
							if agentVer != "" {
								ui.Text(c, agentVer).FontSize(fonts.Scale(fonts.SizeBadge)).
									TextColor(u.TextMuted).SingleLine()
							}
							ui.Icon(c, icons.ChevDown).Size(11, 11).TextColor(u.TextMuted)
						})

						// Primary Launch Button
						goBtn := ui.Row(c).Height(28).Padding(0, 12).Gap(5).Radius(14).
							Background(u.Accent).Justify(ui.Center).AlignItems(ui.Center).
							Cursor(ui.CursorPointer).Shrink(0)
						if goBtn.Hovered() {
							goBtn = goBtn.Background(u.Accent.Alpha(0.88))
						}
						goBtn.OnClick(func() {
							if !ns.launching {
								ns.submitLaunch(sel)
							}
						}).Children(func() {
							if ns.launching {
								ui.Spinner(c).Size(12, 12).TextColor(u.AccentText)
								ui.Text(c, i18n.T("gotta.proto.starting")).FontSize(fonts.Scale(fonts.SizeCaption)).
									FontWeight(600).TextColor(u.AccentText).SingleLine()
							} else {
								ui.Text(c, i18n.T("gotta.newsession.start")).FontSize(fonts.Scale(fonts.SizeCaption)).
									FontWeight(600).TextColor(u.AccentText).SingleLine()
							}
						})
					})

					if ns.showLabel {
						ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Text(c, i18n.T("gotta.env.label_field")).FontSize(fonts.Scale(fonts.SizeBadge)).
								TextColor(u.TextMuted).SingleLine()
							ui.TextInput(c, &ns.Label).Grow(1).Height(28).FontSize(fonts.Scale(fonts.SizeCaption)).
								Placeholder(i18n.T("gotta.daemon.label_hint")).Radius(6).
								Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
								OnSubmit(func() { ns.submitLaunch(sel) })
						})
					}
				})

				// Kettu Context Strip right underneath Composer Card (Machine + Folder + Placement)
				ui.Row(c).FillWidth().Padding(0, 4).Gap(8).AlignItems(ui.Center).Children(func() {
					// Machine / Environment picker
					machIcon := icons.Monitor
					switch sel.Kind {
					case agentcli.EnvWSL:
						machIcon = icons.Terminal
					case agentcli.EnvSSH:
						machIcon = icons.Globe
					}
					machBtn := ui.Row(c).Height(28).Padding(0, 9).Gap(6).Radius(7).
						AlignItems(ui.Center).Cursor(ui.CursorPointer)
					if machBtn.Hovered() {
						machBtn = machBtn.Background(theme.PillHover(u))
					}
					machBtn.PopoverMenuButton(func(m *ui.Menu) {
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
							if m.Item(lbl).Checked(tgt.ID == ns.TargetID).Chosen() {
								ns.applyTargetAndDir(tgt.ID, "")
								w.changed()
							}
						}
						m.Separator()
						if m.Item(i18n.T("gotta.daemon.connect_ssh")).Chosen() {
							w.OpenRemoteDaemonDialog()
						}
						if m.Item(i18n.T("gotta.env.sidebar_hub")).Chosen() {
							w.OpenAgentsPage(ns.TargetID)
						}
					}).Children(func() {
						ui.Icon(c, machIcon).Size(12, 12).TextColor(u.TextMuted)
						ui.Text(c, sel.Name).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(500).
							TextColor(u.Text).SingleLine()
						ui.Icon(c, icons.ChevDown).Size(10, 10).TextColor(u.TextMuted)
					})

					// Project / Working Directory picker
					dirDisplay := shortHeaderPath(ns.Cwd)
					if dirDisplay == "" {
						dirDisplay = "~"
					}
					dirBtn := ui.Row(c).Height(28).Padding(0, 9).Gap(6).Radius(7).
						AlignItems(ui.Center).Cursor(ui.CursorPointer)
					if dirBtn.Hovered() {
						dirBtn = dirBtn.Background(theme.PillHover(u))
					}
					quickDirs, _ := w.suggestedCwdForTarget(ns.TargetID)
					dirBtn.PopoverMenuButton(func(m *ui.Menu) {
						if sel.Kind == agentcli.EnvLocal {
							if m.Item(i18n.T("gotta.newsession.pick_dir")).Chosen() {
								ns.pickLocalFolder()
							}
							m.Separator()
						}
						for _, qd := range quickDirs {
							qd := qd
							if m.Item(qd).Checked(strings.EqualFold(qd, ns.Cwd)).Chosen() {
								ns.Cwd = qd
								ns.editingDir = false
								w.changed()
							}
						}
						if len(quickDirs) > 0 {
							m.Separator()
						}
						if m.Item(i18n.T("gotta.newsession.edit_dir")).Chosen() {
							ns.editingDir = !ns.editingDir
							w.changed()
						}
					}).Children(func() {
						ui.Icon(c, icons.FolderOpen).Size(12, 12).TextColor(u.Accent)
						ui.Text(c, dirDisplay).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(500).
							TextColor(u.Text).SingleLine()
						ui.Icon(c, icons.ChevDown).Size(10, 10).TextColor(u.TextMuted)
					})

					if ns.AgentID != "" {
						resBtn := ui.Row(c).Height(26).Padding(0, 9).Gap(5).Radius(7).
							AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
						if resBtn.Hovered() {
							resBtn = resBtn.Background(theme.PillHover(u))
						}
						resBtn.PopoverMenuButton(func(m *ui.Menu) {
							if m.Item(i18n.T("gotta.composer.continue_latest")).Chosen() {
								ns.submitLaunchWithOpts(sel, "", true)
							}
							m.Separator()
							saved := agentproto.DefaultHistory().ListFor(ns.AgentID, ns.TargetID, ns.Cwd, 10)
							if len(saved) == 0 {
								m.Item(i18n.T("gotta.composer.no_sessions")).Disabled(true)
								return
							}
							for _, ss := range saved {
								ss := ss
								lbl := ss.Title
								if lbl == "" {
									lbl = ss.SessionID
								}
								if dir := shortHeaderPath(ss.Cwd); dir != "" {
									lbl += "  ·  " + dir
								}
								if m.Item(lbl).Chosen() {
									ns.submitLaunchWithOpts(sel, ss.ResumeToken(), false)
								}
							}
						}).Children(func() {
							ui.Icon(c, icons.History).Size(12, 12).TextColor(u.TextMuted)
							ui.Text(c, i18n.T("gotta.composer.resume")).FontSize(fonts.Scale(fonts.SizeCaption)).
								FontWeight(500).TextColor(u.TextMuted).SingleLine()
						})
					} else {
						ui.Box(c).Size(0, 0)
					}

					ui.Spacer(c)

					// Placement selector when there are other non-utility tabs
					var hasLiveTabs bool
					for _, tb := range w.Tabs {
						if tb != nil && !isUtilityTab(tb) {
							hasLiveTabs = true
							break
						}
					}
					if hasLiveTabs {
						placeLabel := i18n.T("gotta.newsession.open_here")
						switch ns.Placement {
						case "split-right":
							placeLabel = i18n.T("gotta.env.place_right")
						case "split-below":
							placeLabel = i18n.T("gotta.env.place_below")
						}
						plBtn := ui.Row(c).Height(26).Padding(0, 8).Gap(4).Radius(6).
							AlignItems(ui.Center).Cursor(ui.CursorPointer)
						if plBtn.Hovered() {
							plBtn = plBtn.Background(theme.PillHover(u))
						}
						plBtn.PopoverMenuButton(func(m *ui.Menu) {
							for _, opt := range []struct{ id, key string }{
								{"replace", "gotta.newsession.open_here"},
								{"split-right", "gotta.env.place_right"},
								{"split-below", "gotta.env.place_below"},
							} {
								opt := opt
								if m.Item(i18n.T(opt.key)).Checked(ns.Placement == opt.id || (ns.Placement == "" && opt.id == "replace")).Chosen() {
									ns.Placement = opt.id
									w.changed()
								}
							}
						}).Children(func() {
							ui.Text(c, placeLabel).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine()
							ui.Icon(c, icons.ChevDown).Size(10, 10).TextColor(u.TextMuted)
						})
					}

					// Compact Probe status + 1-click refresh
					probeTxt := i18n.T("gotta.newsession.probing")
					if sel.Probed {
						probeTxt = i18n.T("gotta.newsession.detected_count", len(installedAgents))
					}
					ui.Text(c, probeTxt).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine()
					ref := ui.Row(c).Size(24, 24).Radius(6).Justify(ui.Center).AlignItems(ui.Center).
						Cursor(ui.CursorPointer).Tooltip(i18n.T("gotta.env.refresh"))
					if ref.Hovered() {
						ref = ref.Background(theme.PillHover(u))
					}
					ref.OnClick(func() {
						w.ProbeEnvironment(ns.TargetID)
					}).Children(func() {
						ui.Icon(c, icons.Refresh).Size(12, 12).TextColor(u.TextMuted)
					})
				})

				if ns.editingDir {
					ui.Row(c).FillWidth().Padding(0, 4).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.TextInput(c, &ns.Cwd).Grow(1).Height(30).FontSize(fonts.Scale(fonts.SizeCaption)).
							Placeholder(i18n.T("gotta.env.cwd_hint")).Radius(7).
							Background(theme.InputBg(u)).Border(1, u.Accent).
							OnSubmit(func() {
								ns.editingDir = false
								w.AddProject(ns.TargetID, ns.Cwd)
								w.changed()
							})
						okBtn := ui.Row(c).Height(30).Padding(0, 12).Radius(7).Background(u.Accent).
							Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer)
						okBtn.OnClick(func() {
							ns.editingDir = false
							w.AddProject(ns.TargetID, ns.Cwd)
							w.changed()
						}).Children(func() {
							ui.Text(c, i18n.T("gotta.newsession.apply")).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(600).TextColor(u.AccentText).SingleLine()
						})
					})
				}
			})
		})
	})
}
