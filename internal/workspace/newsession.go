package workspace

import (
	"fmt"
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
	"gotta/internal/swarm"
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
	Worktree            bool
	worktreeErr         string
	Placement           string // "replace", "split-right", "split-below"
	editingDir          bool
	editingModel        bool
	showLabel           bool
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

// OpenNewSession opens or focuses an inline New Session Canvas, optionally
// pre-populated with targetID and project directory cwd.
func (w *Workspace) OpenNewSession(targetID, cwd string) {
	w.agentAsk = nil
	if targetID == "" {
		targetID = "local"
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
		ns.worktreeErr = ""
		if cwd == "" {
			_, ns.Cwd = ns.W.suggestedCwdForTarget(targetID)
		}
		if _, ok := ns.W.daemonMgrFor().envProbes[targetID]; !ok {
			ns.W.ProbeEnvironment(targetID)
		}
	}
	if cwd != "" {
		ns.Cwd = cwd
		ns.worktreeErr = ""
	}
	if ns.Cwd == "" {
		_, ns.Cwd = ns.W.suggestedCwdForTarget(ns.TargetID)
	}
}

func (ns *NewSessionPane) closeOrBack() {
	if ns.editingDir {
		ns.editingDir = false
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
				ns.Cwd = paths[0]
				ns.editingDir = false
				ns.worktreeErr = ""
				ns.W.AddProject(ns.TargetID, ns.Cwd)
				ns.W.changed()
			})
		}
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
			wtPath, _, err := swarm.CreateWorktree(repoDir, stamp, workerName)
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
	req := LaunchAgentRequest{
		TargetID:        sel.ID,
		AgentID:         agentID,
		BinaryPath:      binPath,
		Cwd:             cwd,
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

func modelPresetsForAgent(agentID string) []string {
	switch strings.ToLower(strings.TrimSpace(agentID)) {
	case "claude":
		return []string{"claude-sonnet-4-5", "claude-opus-4-5", "claude-haiku-4-5"}
	case "codex":
		return []string{"gpt-5", "o3", "o4-mini", "gpt-4.1"}
	case "gemini", "agy":
		return []string{"gemini-2.5-pro", "gemini-2.5-flash"}
	case "opencode", "pi":
		return []string{"claude-sonnet-4-5", "gpt-5", "gemini-2.5-pro"}
	default:
		return nil
	}
}

// View renders Kettu's inline New Session Canvas.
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
							active := w.sameProject(p.targetID, p.dir, sel.ID, ns.Cwd)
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
								icCol := u.Accent.Alpha(0.85)
								if active {
									icCol = u.Accent
								}
								ui.Icon(c, icons.ProjectFolder).Size(12, 12).TextColor(icCol)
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

				// Minimalist Delta x Kettu Composer Card
				ui.Column(c).FillWidth().Radius(8).Background(theme.ComposerBg(u)).
					Border(1, theme.ComposerBorder(u)).Padding(10, 12, 8, 12).Gap(6).Children(func() {
					promptHint := i18n.T("gotta.newsession.prompt_agent")
					if agentID == "" {
						promptHint = i18n.T("gotta.newsession.prompt_shell")
					}
					promptLines := strings.Count(ns.Prompt, "\n") + 1
					promptH := float32(min(max(promptLines*20+14, 44), 132))
					inp := ui.TextArea(c, &ns.Prompt).FillWidth().MinHeight(44).Height(promptH).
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

					// Composer Bottom Controls Bar: Left ghost agent+mode, Right ask/yolo + single primary Start pill
					ui.Row(c).FillWidth().Height(28).Gap(6).AlignItems(ui.Center).Children(func() {
						// 1. Borderless Ghost Agent & Version PopoverMenuButton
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
						agPick := ui.Row(c).Height(26).Padding(0, 8).Gap(6).Radius(7).
							AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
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
								if m.Item(lbl).Checked(agentID == ag.Preset.ID).Chosen() {
									ns.AgentID = ag.Preset.ID
									ns.agentPickedManually = true
									w.changed()
								}
							}
							if len(installedAgents) > 0 {
								m.Separator()
							}
							if m.Item(i18n.T("gotta.env.plain_shell")).Checked(agentID == "").Chosen() {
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
								w.OpenAgentsPage(sel.ID)
							}
						}).Children(func() {
							ui.Icon(c, agentIcon).Size(13, 13).TextColor(u.Accent).Shrink(0)
							ui.Text(c, agentTitle).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(600).
								TextColor(u.Text).SingleLine().Ellipsis("…")
							if agentVer != "" {
								ui.Text(c, agentVer).FontSize(fonts.Scale(fonts.SizeBadge)).
									TextColor(u.TextMuted).SingleLine().Shrink(0)
							}
							ui.Icon(c, icons.ChevDown).Size(10, 10).TextColor(u.TextMuted).Shrink(0)
						})

						// 2. Hairline divider + Light borderless segmented mode switcher
						var curPreset agentcli.Preset
						var hasPreset bool
						if agentID != "" {
							curPreset, hasPreset = agentcli.FindPreset(agentID)
						}
						if hasPreset && curPreset.SupportsStructured() {
							ui.Box(c).Size(1, 14).Background(theme.ChromeDivider(u))
							ui.Row(c).Height(24).Padding(2, 2).Gap(2).Radius(7).Shrink(0).
								Background(u.Text.Alpha(0.05)).AlignItems(ui.Center).Children(func() {
								nativeActive := !ns.UseCLI
								natBg := ui.Transparent
								natFg := u.TextMuted
								if nativeActive {
									natBg = theme.PillActive(u)
									natFg = u.Accent
								}
								natBtn := ui.Row(c).Height(20).Padding(0, 8).Radius(5).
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
								cliBtn := ui.Row(c).Height(20).Padding(0, 8).Radius(5).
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
							ui.Box(c).Size(0, 0)
						}

						ui.Spacer(c)

						// 3. Permission ghost toggle (borderless unless active YOLO)
						if agentID != "" {
							perm := ui.Row(c).Height(26).Padding(0, 8).Gap(4).Radius(6).
								AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
							permFg := u.TextMuted
							permLabel := i18n.T("gotta.composer.ask_short")
							if ns.Yolo {
								perm = perm.Background(theme.StatusBlocked(u).Alpha(0.14))
								permFg = theme.StatusBlocked(u)
								permLabel = i18n.T("gotta.composer.yolo_short")
							} else if perm.Hovered() {
								perm = perm.Background(theme.PillHover(u))
								permFg = u.Text
							}
							perm.Tooltip(i18n.T("gotta.newsession.ask_mode")).OnClick(func() {
								ns.Yolo = !ns.Yolo
								w.changed()
							}).Children(func() {
								ui.Icon(c, icons.Lock).Size(11, 11).TextColor(permFg).Shrink(0)
								ui.Text(c, permLabel).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
									TextColor(permFg).SingleLine()
							})
						} else {
							ui.Box(c).Size(0, 0)
						}

						// 4. Primary Launch Button
						goBtn := ui.Row(c).Height(28).Padding(0, 14).Gap(5).Radius(14).
							Background(u.Accent).Justify(ui.Center).AlignItems(ui.Center).
							Cursor(ui.CursorPointer).Shrink(0)
						if goBtn.Hovered() && !ns.launching {
							goBtn = goBtn.Background(u.Accent.Alpha(0.88))
						}
						goBtn.OnClick(func() {
							if !ns.launching {
								ns.submitLaunch(sel, agentID)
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

					// Agent Execution Controls Row: Model, Thinking Effort, Git Worktree toggle
					if agentID != "" {
						ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))
						ui.Row(c).FillWidth().Padding(2, 0, 0, 0).Gap(6).AlignItems(ui.Center).Children(func() {
							// Model selector
							mdlLabel := ns.Model
							if mdlLabel == "" {
								mdlLabel = i18n.T("gotta.newsession.model")
							}
							mdlBtn := ui.Row(c).Height(24).Padding(0, 8).Gap(5).Radius(6).
								AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
							if ns.Model != "" {
								mdlBtn = mdlBtn.Background(theme.PillActive(u))
							} else if mdlBtn.Hovered() {
								mdlBtn = mdlBtn.Background(theme.PillHover(u))
							}
							mdlBtn.PopoverMenuButton(func(m *ui.Menu) {
								if m.Item(i18n.T("gotta.newsession.model") + " (Default)").Checked(ns.Model == "").Chosen() {
									ns.Model = ""
									ns.editingModel = false
									w.changed()
								}
								presets := modelPresetsForAgent(agentID)
								if len(presets) > 0 {
									m.Separator()
									for _, pm := range presets {
										pm := pm
										if m.Item(pm).Checked(ns.Model == pm).Chosen() {
											ns.Model = pm
											ns.editingModel = false
											w.changed()
										}
									}
								}
								m.Separator()
								if m.Item(i18n.T("gotta.newsession.edit_dir")).Chosen() {
									ns.editingModel = !ns.editingModel
									w.changed()
								}
							}).Children(func() {
								fg := u.TextMuted
								if ns.Model != "" {
									fg = u.Text
								}
								ui.Text(c, mdlLabel).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).
									TextColor(fg).SingleLine().MaxWidth(160).Ellipsis("…")
								ui.Icon(c, icons.ChevDown).Size(9, 9).TextColor(u.TextMuted).Shrink(0)
							})

							// Thinking Effort selector
							thLabel := i18n.T("gotta.newsession.thinking")
							if ns.ThinkingLevel != "" {
								thLabel = thLabel + " · " + ns.ThinkingLevel
							}
							thBtn := ui.Row(c).Height(24).Padding(0, 8).Gap(5).Radius(6).
								AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
							if ns.ThinkingLevel != "" {
								thBtn = thBtn.Background(theme.PillActive(u))
							} else if thBtn.Hovered() {
								thBtn = thBtn.Background(theme.PillHover(u))
							}
							thBtn.PopoverMenuButton(func(m *ui.Menu) {
								for _, lv := range []string{"", "low", "medium", "high", "max"} {
									lv := lv
									lbl := lv
									if lbl == "" {
										lbl = i18n.T("gotta.newsession.thinking") + " (Default)"
									}
									if m.Item(lbl).Checked(ns.ThinkingLevel == lv).Chosen() {
										ns.ThinkingLevel = lv
										w.changed()
									}
								}
							}).Children(func() {
								fg := u.TextMuted
								if ns.ThinkingLevel != "" {
									fg = u.Text
								}
								ui.Text(c, thLabel).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).
									TextColor(fg).SingleLine()
								ui.Icon(c, icons.ChevDown).Size(9, 9).TextColor(u.TextMuted).Shrink(0)
							})

							ui.Spacer(c)

							// Git Worktree Isolation toggle (local target)
							if sel.Kind == agentcli.EnvLocal {
								wtBtn := ui.Row(c).Height(24).Padding(0, 8).Gap(5).Radius(6).
									AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
									Tooltip(i18n.T("gotta.newsession.worktree_desc"))
								wtFg := u.TextMuted
								if ns.Worktree {
									wtBtn = wtBtn.Background(theme.PillActive(u)).Border(1, theme.PillActiveBorder(u))
									wtFg = u.Accent
								} else if wtBtn.Hovered() {
									wtBtn = wtBtn.Background(theme.PillHover(u))
									wtFg = u.Text
								}
								wtBtn.OnClick(func() {
									ns.Worktree = !ns.Worktree
									ns.worktreeErr = ""
									ns.wantFocus = true
									w.changed()
								}).Children(func() {
									ui.Icon(c, icons.GitBranch).Size(11, 11).TextColor(wtFg).Shrink(0)
									ui.Text(c, i18n.T("gotta.newsession.worktree")).
										FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).
										TextColor(wtFg).SingleLine()
								})
							}
						})
					}

					if ns.editingModel && agentID != "" {
						ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Text(c, i18n.T("gotta.newsession.model")).FontSize(fonts.Scale(fonts.SizeBadge)).
								TextColor(u.TextMuted).SingleLine()
							ui.TextInput(c, &ns.Model).Grow(1).Height(26).FontSize(fonts.Scale(fonts.SizeCaption)).
								Placeholder("e.g. claude-sonnet-4-5").Radius(6).
								Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
								OnSubmit(func() {
									ns.editingModel = false
									w.changed()
								})
						})
					}

					if ns.showLabel {
						ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Text(c, i18n.T("gotta.env.label_field")).FontSize(fonts.Scale(fonts.SizeBadge)).
								TextColor(u.TextMuted).SingleLine()
							ui.TextInput(c, &ns.Label).Grow(1).Height(28).FontSize(fonts.Scale(fonts.SizeCaption)).
								Placeholder(i18n.T("gotta.daemon.label_hint")).Radius(6).
								Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
								OnSubmit(func() {
									if !ns.launching {
										ns.submitLaunch(sel, agentID)
									}
								})
						})
					}

					if ns.worktreeErr != "" {
						ui.Row(c).FillWidth().Padding(6, 8).Radius(6).
							Background(theme.StatusError(u).Alpha(0.12)).Children(func() {
							ui.Text(c, ns.worktreeErr).FontSize(fonts.Scale(fonts.SizeBadge)).
								TextColor(theme.StatusError(u)).Wrap()
						})
					}
				})

				// Spacious Context Strip underneath Composer Card (Machine + Directory + Resume + Overflow)
				ui.Row(c).FillWidth().Padding(0, 4).Gap(6).AlignItems(ui.Center).Children(func() {
					// 1. Machine / Environment picker (full name, no clipping)
					machIcon := icons.Monitor
					switch sel.Kind {
					case agentcli.EnvWSL:
						machIcon = icons.Terminal
					case agentcli.EnvSSH:
						machIcon = icons.Globe
					}
					machBtn := ui.Row(c).Height(26).Padding(0, 8).Gap(6).Radius(7).
						AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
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
							if m.Item(lbl).Checked(tgt.ID == sel.ID).Chosen() {
								ns.applyTargetAndDir(tgt.ID, "")
								w.changed()
							}
						}
						m.Separator()
						if m.Item(i18n.T("gotta.daemon.connect_ssh")).Chosen() {
							w.OpenRemoteDaemonDialog()
						}
						if m.Item(i18n.T("gotta.env.sidebar_hub")).Chosen() {
							w.OpenAgentsPage(sel.ID)
						}
					}).Children(func() {
						ui.Icon(c, machIcon).Size(12, 12).TextColor(u.TextMuted).Shrink(0)
						ui.Text(c, sel.Name).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(500).
							TextColor(u.Text).SingleLine()
						ui.Icon(c, icons.ChevDown).Size(10, 10).TextColor(u.TextMuted).Shrink(0)
					})

					// 2. Project / Working Directory picker
					dirDisplay := shortHeaderPath(ns.Cwd)
					if dirDisplay == "" {
						dirDisplay = "~"
					}
					dirBtn := ui.Row(c).Height(26).Padding(0, 8).Gap(6).Radius(7).
						AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(1).MinWidth(100)
					if dirBtn.Hovered() {
						dirBtn = dirBtn.Background(theme.PillHover(u))
					}
					quickDirs, _ := w.suggestedCwdForTarget(sel.ID)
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
								ns.worktreeErr = ""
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
						ui.Icon(c, icons.FolderOpen).Size(12, 12).TextColor(u.Accent).Shrink(0)
						ui.Text(c, dirDisplay).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(500).
							TextColor(u.Text).SingleLine().Ellipsis("…")
						ui.Icon(c, icons.ChevDown).Size(10, 10).TextColor(u.TextMuted).Shrink(0)
					})

					ui.Spacer(c)

					// 3. Resume session ghost button
					if agentID != "" {
						resBtn := ui.Row(c).Height(26).Padding(0, 8).Gap(5).Radius(7).
							AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
						if resBtn.Hovered() {
							resBtn = resBtn.Background(theme.PillHover(u))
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
							ui.Icon(c, icons.History).Size(12, 12).TextColor(u.TextMuted).Shrink(0)
							ui.Text(c, i18n.T("gotta.composer.resume")).FontSize(fonts.Scale(fonts.SizeCaption)).
								FontWeight(500).TextColor(u.TextMuted).SingleLine()
						})
					} else {
						ui.Box(c).Size(0, 0)
					}

					// 4. Overflow menu: Label toggle + Placement + Probe status + Refresh
					var hasLiveTabs bool
					for _, tb := range w.Tabs {
						if tb != nil && !isUtilityTab(tb) {
							hasLiveTabs = true
							break
						}
					}
					placeLabel := i18n.T("gotta.newsession.open_here")
					switch ns.Placement {
					case "split-right":
						placeLabel = i18n.T("gotta.env.place_right")
					case "split-below":
						placeLabel = i18n.T("gotta.env.place_below")
					}
					probeTxt := i18n.T("gotta.newsession.probing")
					if sel.Probed {
						probeTxt = i18n.T("gotta.newsession.detected_count", len(installedAgents))
					}
					moreBtn := ui.Row(c).Size(26, 26).Radius(6).Justify(ui.Center).AlignItems(ui.Center).
						Cursor(ui.CursorPointer).Shrink(0).Tooltip(i18n.T("gotta.newsession.more_opts"))
					if moreBtn.Hovered() {
						moreBtn = moreBtn.Background(theme.PillHover(u))
					}
					moreBtn.PopoverMenuButton(func(m *ui.Menu) {
						if m.Item(i18n.T("gotta.newsession.label_btn")).Checked(ns.showLabel || ns.Label != "").Chosen() {
							ns.showLabel = !ns.showLabel
							w.changed()
						}
						if hasLiveTabs {
							m.Submenu(placeLabel, func(sm *ui.Menu) {
								for _, opt := range []struct{ id, key string }{
									{"replace", "gotta.newsession.open_here"},
									{"split-right", "gotta.env.place_right"},
									{"split-below", "gotta.env.place_below"},
								} {
									opt := opt
									if sm.Item(i18n.T(opt.key)).Checked(ns.Placement == opt.id || (ns.Placement == "" && opt.id == "replace")).Chosen() {
										ns.Placement = opt.id
										w.changed()
									}
								}
							})
						}
						m.Separator()
						m.Item(probeTxt).Disabled(true)
						if m.Item(i18n.T("gotta.env.refresh")).Chosen() {
							w.ProbeEnvironment(sel.ID)
						}
					}).Children(func() {
						ui.Icon(c, icons.More).Size(13, 13).TextColor(u.TextMuted)
					})
				})

				if ns.editingDir {
					ui.Row(c).FillWidth().Padding(0, 4).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.TextInput(c, &ns.Cwd).Grow(1).Height(30).FontSize(fonts.Scale(fonts.SizeCaption)).
							Placeholder(i18n.T("gotta.env.cwd_hint")).Radius(7).
							Background(theme.InputBg(u)).Border(1, u.Accent).
							OnSubmit(func() {
								ns.editingDir = false
								ns.worktreeErr = ""
								w.AddProject(sel.ID, ns.Cwd)
								w.changed()
							})
						okBtn := ui.Row(c).Height(30).Padding(0, 12).Radius(7).Background(u.Accent).
							Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer)
						okBtn.OnClick(func() {
							ns.editingDir = false
							ns.worktreeErr = ""
							w.AddProject(sel.ID, ns.Cwd)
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
