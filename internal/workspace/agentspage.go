package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcfg"
	"gotta/internal/agentcli"
	"gotta/internal/config"
	"gotta/internal/editorpane"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/settings"
	"gotta/internal/termview"
	"gotta/internal/theme"
	"gotta/internal/vfs"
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
	useCLI              bool
	hostQuery           string
	Cwd                 string
	Label               string
	labelAuto           bool
	Prompt              string
	Yolo                bool
	Placement           string // "tab", "split-right", "split-below"
	studioHnd           ui.Handle
	scroll              ui.ScrollState
	cfg                 agentCfgState
	poolUI              poolUIState
	modelPopup          modelPopupState
	hubTab              int // 0=agents, 1=pool, 2=gateway
	agentSearch         string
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
				} else {
					w.CheckAgentUpdates(ap.TargetID, false)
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
	} else {
		w.CheckAgentUpdates(ap.TargetID, false)
	}
	if w.invalidate != nil {
		w.invalidate()
	}
}

func (w *Workspace) focusedEnvAndCwd() (targetID, cwd string) {
	targetID = "local"
	at := w.ActiveTab()
	var n *PaneNode
	if at != nil {
		n = at.Focused
	}
	if n != nil {
		if n.TargetID != "" {
			targetID = n.TargetID
		} else if n.DaemonHost != "" && n.DaemonHost != "local" {
			targetID = "ssh:" + n.DaemonHost
		}
		switch p := n.Leaf.(type) {
		case *termview.Pane:
			if p.Sess != nil {
				cwd = strings.TrimSpace(p.Sess.CWD())
				switch {
				case p.Sess.SSHHost != "":
					targetID = "ssh:" + p.Sess.SSHHost
				case p.Sess.InlineSSH() != nil && p.Sess.InlineSSH().Host != "":
					targetID = "ssh:" + p.Sess.InlineSSH().Host
				case strings.HasPrefix(p.Sess.ShellID(), "wsl:"):
					targetID = p.Sess.ShellID()
				}
			}
			if cwd == "" && n.DaemonCwd != "" {
				cwd = strings.TrimSpace(n.DaemonCwd)
			}
			if n.DaemonHost != "" && n.DaemonHost != "local" {
				targetID = "ssh:" + n.DaemonHost
			}
		case *AgentSessionPane:
			cwd = strings.TrimSpace(p.CWD())
			if p.TargetID != "" {
				targetID = p.TargetID
			} else if p.Sess != nil && p.Sess.Snapshot().TargetID != "" {
				targetID = p.Sess.Snapshot().TargetID
			}
			if cwd == "" && n.DaemonCwd != "" {
				cwd = strings.TrimSpace(n.DaemonCwd)
			}
		case *editorpane.Pane:
			if act := p.Active(); act != nil && act.Path != "" {
				fs := act.FS
				if sh, ok := fs.(*vfs.SSHFS); ok && sh.Host != "" {
					targetID = "ssh:" + sh.Host
					cwd = sh.Dir(act.Path)
				} else if d, posix, ok := uncToWSL(strings.ReplaceAll(act.Path, `\`, "/")); ok {
					targetID = "wsl:" + d
					cwd = vfs.Posix.Dir(posix)
				} else if fs == nil || fs == vfs.Local {
					cwd = filepath.Dir(act.Path)
				}
			}
		default:
			if n.Leaf != nil && !isUtilityLeaf(n.Leaf) {
				cwd = strings.TrimSpace(n.Leaf.CWD())
			}
			if cwd == "" && n.DaemonCwd != "" {
				cwd = strings.TrimSpace(n.DaemonCwd)
			}
		}
		if cwd == "" && n.DaemonPaneID != "" && w.daemon != nil {
			h := n.DaemonHost
			if h == "" {
				h = "local"
			}
			if snap, ok := w.daemon.snaps[h]; ok {
				for _, pi := range snap.Panes {
					if pi.ID == n.DaemonPaneID && strings.TrimSpace(pi.Cwd) != "" {
						cwd = strings.TrimSpace(pi.Cwd)
						break
					}
				}
			}
		}
	}
	utilityFocused := n == nil || isUtilityLeaf(n.Leaf)
	if cwd == "" {
		for _, tb := range w.Tabs {
			if tb == nil || isUtilityTab(tb) {
				continue
			}
			cand := tb.Leaves()
			if tb.Focused != nil {
				cand = append([]*PaneNode{tb.Focused}, cand...)
			}
			for _, l := range cand {
				if l == nil || isUtilityLeaf(l.Leaf) {
					continue
				}
				tID, dir := w.leafTargetAndDir(l)
				if dir == "" || dir == "." || dir == "~" {
					continue
				}
				if utilityFocused || tID == targetID {
					targetID = tID
					cwd = dir
					break
				}
			}
			if cwd != "" {
				break
			}
		}
	}
	if cwd == "" {
		for _, pr := range w.projects {
			dir := strings.TrimSpace(pr.Dir)
			if dir == "" || dir == "." || dir == "~" {
				continue
			}
			tID := pr.TargetID
			if tID == "" {
				tID = "local"
			}
			if utilityFocused || tID == targetID {
				targetID = tID
				cwd = dir
				break
			}
		}
	}
	if cwd == "" && targetID == "local" {
		if d := strings.TrimSpace(w.focusedCWD()); d != "" && d != "." {
			cwd = d
		}
	}
	return targetID, cwd
}

func isWindowsDrivePath(d string) bool {
	return len(d) >= 2 && d[1] == ':' && (('a' <= d[0] && d[0] <= 'z') || ('A' <= d[0] && d[0] <= 'Z'))
}

func (w *Workspace) suggestedCwdForTarget(targetID string) ([]string, string) {
	if targetID == "" {
		targetID = "local"
	}
	dm := w.daemonMgrFor()
	focTarget, focCwd := w.focusedEnvAndCwd()

	var quick []string
	seen := map[string]bool{}
	add := func(d string) {
		d = strings.TrimSpace(d)
		if d == "" || d == "." {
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
	addForTarget := func(d string) {
		if targetID == "local" {
			add(resolveLocalAgentCwd(d))
		} else if strings.HasPrefix(targetID, "ssh:") {
			t := strings.TrimSpace(d)
			if t == "" || isWindowsDrivePath(t) || strings.HasPrefix(strings.ToLower(t), "//wsl") || strings.HasPrefix(strings.ToLower(t), `\\wsl`) {
				return
			}
			add(strings.ReplaceAll(t, `\`, `/`))
		} else {
			add(resolvePOSIXCwd(d))
		}
	}

	if targetID == focTarget && focCwd != "" {
		addForTarget(focCwd)
	}
	for _, pr := range w.projects {
		tID := pr.TargetID
		if tID == "" {
			tID = "local"
		}
		if tID == targetID && pr.Dir != "" && pr.Dir != "." && pr.Dir != "~" {
			addForTarget(pr.Dir)
		}
	}
	for _, tb := range w.Tabs {
		if tb == nil || isUtilityTab(tb) {
			continue
		}
		for _, l := range tb.Leaves() {
			if l == nil || isUtilityLeaf(l.Leaf) {
				continue
			}
			tID, dir := w.leafTargetAndDir(l)
			if tID == targetID && dir != "" && dir != "." && dir != "~" {
				addForTarget(dir)
			}
		}
	}
	for _, d := range dm.recentDirs[targetID] {
		addForTarget(d)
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

func (a *AgentsPane) resolveEffectiveTargetAndAgent(targets []envTarget) (envTarget, string) {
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
	}
	agentID := a.AgentID
	if !a.agentPickedManually && sel.Probed && agentID != "" {
		agentID = pickInstalledAgent(sel.Probe.Agents, agentID)
	}
	return sel, agentID
}

// View renders the two-column Environments & Agents studio.
func (a *AgentsPane) View(c *ui.Context) ui.Element {
	u := c.Theme()
	w := a.W
	targets := w.ListEnvTargets()
	sel, agentID := a.resolveEffectiveTargetAndAgent(targets)

	return ui.Row(c).Fill().Background(u.Background).Children(func() {
		a.envRail(c, u, targets, sel.ID)
		ui.Box(c).Width(1).FillHeight().Background(theme.ChromeDivider(u))
		a.envStudio(c, u, sel, agentID)
	})
}

// renderEmbedded renders the redesigned 3-tab Environments, Agents, Provider Pool
// & Local Gateway hub inside Settings.
func (a *AgentsPane) renderEmbedded(c *ui.Context, u *ui.Theme) {
	a.renderMachinesHub(c, u)
}

func (a *AgentsPane) renderEmbeddedLegacyUnused(c *ui.Context, u *ui.Theme) {
	w := a.W
	targets := w.ListEnvTargets()
	sel, agentID := a.resolveEffectiveTargetAndAgent(targets)

	col := ui.Column(c).FillWidth().Gap(16).Bind(&a.studioHnd)
	avail := a.studioHnd.Bounds(c).W
	col.Children(func() {
		// Single-row machine switcher bar: grouped dropdown + Refresh all + SSH.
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
			selInstalled := 0
			for _, ag := range sel.Probe.Agents {
				if ag.Installed {
					selInstalled++
				}
			}

			st := theme.CurrentStyle()
			picker := ui.Row(c).Grow(1).Shrink(1).MinWidth(0).MaxWidth(420).Height(34).Padding(0, 12).Gap(8).AlignItems(ui.Center).Cursor(ui.CursorPointer)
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
				ui.Icon(c, selIcon).Size(14, 14).TextColor(u.Accent).Shrink(0)
				ui.Text(c, sel.Name).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(600).
					TextColor(u.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(48)
				ui.Box(c).Size(6, 6).Radius(3).Background(selDot).Shrink(0)
				ui.Row(c).Padding(1, 6).Radius(4).Background(theme.HostBadgeBg(u)).Shrink(0).Children(func() {
					ui.Text(c, strings.ToUpper(sel.Kind)).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
						FontWeight(600).TextColor(theme.HostBadgeFg(u)).SingleLine()
				})
				if sel.Probed {
					ui.Text(c, fmt.Sprintf("%d/%d", selInstalled, len(agentcli.Catalog()))).
						FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine().Shrink(0)
				}
				ui.Icon(c, icons.ChevDown).Size(12, 12).TextColor(u.TextMuted).Shrink(0)
			})

			ui.Text(c, fmt.Sprintf("%d", len(targets))).FontSize(fonts.Scale(fonts.SizeBadge)).
				TextColor(u.TextMuted).SingleLine().Shrink(0).Tooltip(i18n.T("gotta.agents.filter_hosts"))

			ui.Spacer(c)

			refBtn := ui.Row(c).Size(32, 32).Justify(ui.Center).AlignItems(ui.Center).
				Cursor(ui.CursorPointer).Tooltip(i18n.T("gotta.env.refresh_all")).Label(i18n.T("gotta.env.refresh_all"))
			refBtn = applyControlChrome(refBtn, u, st, theme.InputBg(u), theme.CardBorder(u))
			refFg := u.TextMuted
			if refBtn.Hovered() {
				refBtn = refBtn.Background(theme.PillHover(u))
				refFg = u.Text
			}
			refBtn.OnClick(func() {
				w.ProbeAllEnvironments()
			}).Children(func() {
				ui.Icon(c, icons.Refresh).Size(13, 13).TextColor(refFg)
			})
			addBtn := ui.Row(c).Height(32).Padding(0, 11).Gap(5).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
				Tooltip(i18n.T("gotta.daemon.connect_ssh"))
			addBtn = applyControlChrome(addBtn, u, st, theme.InputBg(u), theme.CardBorder(u))
			if addBtn.Hovered() {
				addBtn = addBtn.Background(theme.PillHover(u))
			}
			addBtn.OnClick(func() {
				w.OpenRemoteDaemonDialog()
			}).Children(func() {
				ui.Icon(c, icons.Plus).Size(12, 12).TextColor(u.Accent)
				ui.Text(c, "SSH").FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).TextColor(u.Text).SingleLine()
			})
		})

		a.envSummaryCard(c, u, sel)
		a.envGlobalPoolCard(c, u, sel)
		a.envModelConfigCard(c, u, sel, agentID)
		a.envAgentsSection(c, u, sel, agentID, avail)
	})
}

func deltaGhostBtn(c *ui.Context, u *ui.Theme, label string, disabled bool, onClick func()) {
	st := theme.CurrentStyle()
	btn := ui.Row(c).Height(28).Padding(0, 10).Gap(5).AlignItems(ui.Center).Shrink(0)
	btn = applyControlChrome(btn, u, st, theme.InputBg(u), theme.CardBorder(u))
	fg := u.Text
	if disabled {
		fg = u.TextMuted
	} else {
		btn = btn.Cursor(ui.CursorPointer)
		if btn.Hovered() {
			btn = btn.Background(theme.PillHover(u))
		}
	}
	btn.OnClick(func() {
		if !disabled && onClick != nil {
			onClick()
		}
	}).Children(func() {
		ui.Text(c, label).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).
			TextColor(fg).SingleLine()
	})
}

func deltaPrimaryBtn(c *ui.Context, u *ui.Theme, label string, onClick func()) {
	st := theme.CurrentStyle()
	btn := ui.Row(c).Height(30).Padding(0, 14).Gap(6).Radius(st.ControlRadius).
		Background(u.Accent).Justify(ui.Center).AlignItems(ui.Center).
		Cursor(ui.CursorPointer).Shrink(0)
	if btn.Hovered() {
		btn = btn.Background(u.Accent.Alpha(0.88))
	}
	btn.OnClick(func() {
		if onClick != nil {
			onClick()
		}
	}).Children(func() {
		ui.Text(c, label).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(600).
			TextColor(u.AccentText).SingleLine()
	})
}

func (a *AgentsPane) envRail(c *ui.Context, u *ui.Theme, targets []envTarget, activeID string) {
	w := a.W
	hq := strings.ToLower(strings.TrimSpace(a.hostQuery))
	ui.Column(c).Width(236).Shrink(0).FillHeight().Background(theme.SidebarBg(u)).Children(func() {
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

		// SSH / host search filter box (essential for 15+ host lists)
		ui.Row(c).FillWidth().Padding(8, 8, 4, 8).Children(func() {
			ui.Row(c).FillWidth().Height(28).Padding(0, 8).Gap(6).Radius(7).
				Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icons.Search).Size(12, 12).TextColor(u.TextMuted).Shrink(0)
				ui.TextInput(c, &a.hostQuery).Grow(1).Height(22).FontSize(fonts.Scale(fonts.SizeBadge)).
					Placeholder(i18n.T("gotta.agents.filter_hosts")).
					Background(ui.Transparent).Border(0, ui.Transparent).
					OnTextKey(func(k ui.TextKey) bool {
						if k.Key == ui.KeyEscape && k.Mods == 0 {
							a.hostQuery = ""
							w.changed()
							return true
						}
						return false
					})
			})
		})

		ui.Scroll(c).Grow(1).Shrink(1).MinHeight(0).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Padding(4, 8, 8, 8).Gap(2).Children(func() {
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
						if t.Kind != g.kind {
							continue
						}
						if hq != "" && g.kind == agentcli.EnvSSH {
							if !strings.Contains(strings.ToLower(t.Name+" "+t.Detail), hq) {
								continue
							}
						} else if hq != "" && !strings.Contains(strings.ToLower(t.Name+" "+t.Detail+" "+t.Kind), hq) {
							continue
						}
						list = append(list, t)
					}
					if len(list) == 0 {
						continue
					}
					ui.Row(c).Padding(8, 8, 3, 8).Children(func() {
						ui.Text(c, i18n.T(g.key)).FontSize(fonts.Scale(fonts.SizeBadge)).
							FontWeight(600).TextColor(u.TextMuted).SingleLine()
					})
					for _, tgt := range list {
						a.envRailRow(c, u, tgt, activeID)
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

func (a *AgentsPane) envRailRow(c *ui.Context, u *ui.Theme, tgt envTarget, activeID string) {
	active := activeID == tgt.ID
	row := ui.Row(c).FillWidth().Height(32).Padding(0, 8).Gap(8).Radius(7).
		AlignItems(ui.Center).Cursor(ui.CursorPointer)
	if !active && row.Hovered() {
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
		if active {
			plate := ui.Box(c).Absolute().Top(0).Bottom(0).Left(0).Right(0).Radius(7).PassThrough()
			if u.Dark {
				plate = plate.Background(theme.PillActive(u))
			} else {
				plate = plate.Background(u.Background).Border(1, theme.CardBorder(u))
			}
			plate.Transition(matchPlate(envRailMatchKey{}))
		} else {
			ui.Box(c).Size(0, 0)
		}
		ui.Row(c).Absolute().Top(0).Bottom(0).Left(0).Right(0).Padding(0, 8).Gap(8).
			AlignItems(ui.Center).PassThrough().Children(func() {
			icCol := u.TextMuted
			if active {
				icCol = u.Accent
			}
			ui.Icon(c, ic).Size(13, 13).TextColor(icCol).Shrink(0)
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
	})
}

func (a *AgentsPane) selectTarget(id string) {
	if a.TargetID == id {
		return
	}
	a.TargetID = id
	a.agentPickedManually = false
	_, a.Cwd = a.W.suggestedCwdForTarget(id)
	if _, ok := a.W.daemonMgrFor().envProbes[id]; !ok {
		a.W.ProbeEnvironment(id)
	} else {
		a.W.CheckAgentUpdates(id, false)
	}
	a.W.changed()
}

func pickInstalledAgent(agents []agentcli.DetectedAgent, current string) string {
	for _, ag := range agents {
		if ag.Preset.ID == current && ag.Installed {
			return current
		}
	}
	for _, ag := range sortDetectedAgents(agents) {
		if ag.Installed {
			return ag.Preset.ID
		}
	}
	return current
}

func (a *AgentsPane) envStudio(c *ui.Context, u *ui.Theme, sel envTarget, agentID string) {
	sc := ui.Scroll(c).TrackScroll(&a.scroll).Grow(1).Shrink(1).MinWidth(0).FillHeight().Bind(&a.studioHnd)
	avail := a.studioHnd.Bounds(c).W
	sc.Children(func() {
		ui.Row(c).FillWidth().Justify(ui.Center).Children(func() {
			ui.Column(c).Grow(1).Shrink(1).MinWidth(0).MaxWidth(880).Padding(20, 24, 32, 24).Gap(18).Children(func() {
				a.envSummaryCard(c, u, sel)
				a.envAgentsSection(c, u, sel, agentID, avail)
				a.envGlobalPoolCard(c, u, sel)
				a.envModelConfigCard(c, u, sel, agentID)
				a.envComposerCard(c, u, sel, agentID)
			})
		})
	})
}

// envSummaryCard uses a clean 2-line header so full machine name, kind badge,
// and OS/arch never collide with action buttons or collapse into ellipses.
func (a *AgentsPane) envSummaryCard(c *ui.Context, u *ui.Theme, sel envTarget) {
	w := a.W
	machIcon := icons.Monitor
	switch sel.Kind {
	case agentcli.EnvWSL:
		machIcon = icons.Terminal
	case agentcli.EnvSSH:
		machIcon = icons.Globe
	}

	st := theme.CurrentStyle()
	sumCard := ui.Column(c).FillWidth().Padding(14, 18).Gap(8)
	sumCard = applyCardChrome(sumCard, u, st, u.Surface)
	sumCard.Children(func() {
		// Row 1: Icon + full machine title on left, compact Delta action pills on right
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, machIcon).Size(17, 17).TextColor(u.Accent).Shrink(0)
			ui.Text(c, sel.Name).FontSize(fonts.Scale(17)).FontWeight(600).
				TextColor(u.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(80)

			ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				if sel.Kind == agentcli.EnvSSH && sel.Snap != nil && sel.Snap.UpgradePending {
					wantVer := config.CurrentVersion()
					curVer := sel.Snap.Info.Version
					activeCnt := len(sel.Snap.Panes) + len(sel.Snap.Agents)
					host := sel.Name
					tip := i18n.T("gotta.daemon.upgrade_tip", curVer, wantVer)
					upFg := theme.StatusBlocked(u)
					upBtn := ui.Row(c).Height(24).Padding(0, 8).Gap(4).Radius(12).Justify(ui.Center).AlignItems(ui.Center).
						Cursor(ui.CursorPointer).Shrink(0).Tooltip(tip).Label(tip)
					upContent := upFg
					if upBtn.Hovered() {
						upBtn = upBtn.Background(upFg).Border(1, upFg)
						if u.Dark {
							upContent = ui.Hex("#111111")
						} else {
							upContent = ui.Hex("#FFFFFF")
						}
					} else {
						upBtn = upBtn.Background(upFg.Alpha(0.22)).Border(1, upFg.Alpha(0.65))
					}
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
						ui.Icon(c, icons.ArrowUp).Size(11, 11).TextColor(upContent)
						ui.Text(c, i18n.T("gotta.daemon.upgrade_badge")).
							FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
							TextColor(upContent).SingleLine()
					})
				} else {
					ui.Box(c).Size(0, 0)
				}
				if sel.Kind == agentcli.EnvSSH && (sel.Snap == nil || !sel.Snap.Connected) {
					deltaGhostBtn(c, u, i18n.T("gotta.env.connect_daemon"), false, func() {
						w.ConnectRemoteDaemon(sel.Name)
					})
				}
				refLabel := i18n.T("gotta.env.refresh")
				if sel.Probing {
					refLabel = i18n.T("gotta.env.probing")
				}
				deltaGhostBtn(c, u, refLabel, sel.Probing, func() {
					w.ProbeEnvironment(sel.ID)
				})
				deltaGhostBtn(c, u, i18n.T("gotta.env.install_skills"), false, func() {
					w.InstallEnvSkills(sel.ID, nil)
				})
			})
		})

		// Row 2: Kind badge + OS/arch + HOME / detail (full readability, Shrink(0) badges)
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Padding(2, 7).Radius(5).Background(theme.HostBadgeBg(u)).Shrink(0).Children(func() {
				ui.Text(c, strings.ToUpper(sel.Kind)).FontSize(fonts.Scale(fonts.SizeBadge)).
					FontWeight(600).TextColor(theme.HostBadgeFg(u)).SingleLine()
			})
			if sel.Probe.OS != "" || sel.Probe.Arch != "" {
				meta := strings.TrimSpace(sel.Probe.OS + " " + sel.Probe.Arch)
				ui.Text(c, meta).FontSize(fonts.Scale(fonts.SizeCaption)).
					TextColor(u.TextMuted).SingleLine().Shrink(0)
			}
			sub := sel.Detail
			if sel.Probe.HomeDir != "" && sel.Probe.HomeDir != sel.Detail {
				if sub != "" {
					sub += " · "
				}
				sub += "HOME " + sel.Probe.HomeDir
			}
			if sub != "" {
				ui.Text(c, sub).FontSize(fonts.Scale(fonts.SizeCaption)).
					TextColor(u.TextMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			}
		})

		if sel.Probe.Err != "" {
			ui.Row(c).FillWidth().Padding(8, 10).Radius(6).Background(theme.RiskDestructiveBg(u)).Children(func() {
				ui.Text(c, sel.Probe.Err).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(theme.RiskDestructiveFg(u))
			})
		}
	})
}

func sortDetectedAgents(agents []agentcli.DetectedAgent) []agentcli.DetectedAgent {
	sorted := make([]agentcli.DetectedAgent, len(agents))
	copy(sorted, agents)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Installed != sorted[j].Installed {
			return sorted[i].Installed
		}
		ni := strings.ToLower(strings.TrimSpace(sorted[i].Preset.Name))
		nj := strings.ToLower(strings.TrimSpace(sorted[j].Preset.Name))
		if ni != nj {
			return ni < nj
		}
		return sorted[i].Preset.ID < sorted[j].Preset.ID
	})
	return sorted
}

func (a *AgentsPane) envAgentsSection(c *ui.Context, u *ui.Theme, sel envTarget, agentID string, availW float32) {
	agents := sel.Probe.Agents
	if len(agents) == 0 {
		for _, p := range agentcli.Catalog() {
			agents = append(agents, agentcli.DetectedAgent{Preset: p})
		}
	}
	sorted := sortDetectedAgents(agents)

	installedCnt := 0
	upgradableCnt := 0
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
	checking := a.W.IsCheckingAgentUpdates(sel.ID)

	cols := 2
	if availW > 0 && availW < 560 {
		cols = 1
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
			} else {
				ui.Box(c).Size(0, 0)
			}
			if upgradableCnt > 0 {
				upAllBtn := ui.Row(c).Height(26).Padding(0, 10).Gap(5).Radius(7).
					Background(u.Accent).AlignItems(ui.Center).Shrink(0)
				fg := u.AccentText
				if anyUpgrading {
					upAllBtn = upAllBtn.Background(u.Accent.Alpha(0.5))
				} else {
					upAllBtn = upAllBtn.Cursor(ui.CursorPointer)
					if upAllBtn.Hovered() {
						upAllBtn = upAllBtn.Background(u.Accent.Alpha(0.88))
					}
				}
				upAllBtn.OnClick(func() {
					if !anyUpgrading {
						a.W.UpgradeAllAgents(sel.ID)
					}
				}).Children(func() {
					ui.Icon(c, icons.ArrowUp).Size(12, 12).TextColor(fg).Shrink(0)
					ui.Text(c, i18n.T("gotta.env.upgrade_all", upgradableCnt)).
						FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).TextColor(fg).SingleLine()
				})
			} else {
				ui.Box(c).Size(0, 0)
			}
			if installedCnt > 0 {
				chkLabel := i18n.T("gotta.env.check_updates")
				if checking {
					chkLabel = i18n.T("gotta.env.checking_updates")
				}
				deltaGhostBtn(c, u, chkLabel, sel.Probing || checking, func() {
					a.W.CheckAgentUpdates(sel.ID, true)
				})
			} else {
				ui.Box(c).Size(0, 0)
			}
		})

		for off := 0; off < len(sorted); off += cols {
			end := min(off+cols, len(sorted))
			ui.Row(c).FillWidth().Gap(10).Children(func() {
				for _, ag := range sorted[off:end] {
					a.envAgentCard(c, u, sel, ag, agentID)
				}
				for pad := end - off; pad < cols; pad++ {
					ui.Box(c).Grow(1).MinWidth(0)
				}
			})
		}
	})
}

func (a *AgentsPane) envAgentCard(c *ui.Context, u *ui.Theme, sel envTarget, ag agentcli.DetectedAgent, agentID string) {
	selected := agentID == ag.Preset.ID
	bg := u.Surface
	bdr := theme.CardBorder(u)
	if selected {
		bg = theme.PillActive(u)
		bdr = u.Accent
	} else if !ag.Installed {
		bg = theme.SidebarBg(u)
	}

	latest, hasLatest := a.W.AgentLatestVersion(ag)
	hasUpdate := ag.Installed && hasLatest && agentcli.IsNewerVersion(latest.Version, ag.Version)
	plan := agentcli.BuildUpgradePlan(ag)
	up := a.W.AgentUpgradeState(sel.ID, ag.Preset.ID)

	st := theme.CurrentStyle()
	card := ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Padding(12, 14).Gap(6).Radius(st.CardRadius).
		Background(bg).Cursor(ui.CursorPointer)
	if selected {
		card = card.Border(1.5, u.Accent)
	} else if st.CardBorderWidth > 0 {
		card = card.Border(st.CardBorderWidth, bdr)
	}
	if a := cardShadowAlpha(u, st); a > 0 && ag.Installed {
		card = card.Shadow(0, 2, 8, 0, ui.RGBA(0, 0, 0, a*0.65))
	}
	if !selected && card.Hovered() {
		card = card.Background(theme.PillHover(u))
	}
	card.OnClick(func() {
		a.AgentID = ag.Preset.ID
		a.agentPickedManually = true
		if a.Label == "" || a.labelAuto {
			a.Label = ag.Preset.ID
			a.labelAuto = true
		}
		a.W.changed()
	}).Children(func() {
		// Row 1: icon + name + install-method pill + version/update pill + upgrade action
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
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
				TextColor(nameCol).SingleLine().Ellipsis("…").Grow(1).MinWidth(44)

			if ag.Installed {
				// Install method pill (npm / pnpm / native / scoop / brew / uv / manual)
				method := agentcli.InstallMethodLabel(ag.InstallMethod)
				mTip := i18n.T("gotta.env.install_via", method)
				if ag.InstallPackage != "" {
					mTip += " (" + ag.InstallPackage + ")"
				}
				if ag.RealPath != "" && ag.RealPath != ag.Path {
					mTip += "\n" + ag.RealPath
				}
				ui.Row(c).Padding(2, 5).Radius(5).Background(theme.PillHover(u)).Shrink(0).Tooltip(mTip).Children(func() {
					ui.Text(c, method).FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(500).
						TextColor(u.TextMuted).SingleLine()
				})

				// Version or vCurrent → vLatest badge
				curVer := strings.TrimPrefix(ag.Version, "v")
				if hasUpdate {
					vText := "v" + curVer + " → v" + strings.TrimPrefix(latest.Version, "v")
					vTip := i18n.T("gotta.env.update_available", curVer, strings.TrimPrefix(latest.Version, "v"))
					ui.Row(c).Padding(2, 6).Radius(5).Background(u.Accent.Alpha(0.16)).Shrink(0).Tooltip(vTip).Children(func() {
						ui.Text(c, vText).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
							TextColor(u.Accent).SingleLine()
					})
				} else {
					ver := i18n.T("gotta.env.installed")
					if curVer != "" {
						ver = "v" + curVer
					}
					vTip := ""
					pillBg := theme.StatusDone(u).Alpha(0.14)
					pillFg := theme.StatusDone(u)
					if hasLatest && latest.Err != "" {
						vTip = latest.Err
						pillBg = theme.StatusBlocked(u).Alpha(0.14)
						pillFg = theme.StatusBlocked(u)
					} else if hasLatest && latest.Version != "" {
						vTip = i18n.T("gotta.env.up_to_date")
					}
					pill := ui.Row(c).Padding(2, 6).Radius(5).Background(pillBg).Shrink(0)
					if vTip != "" {
						pill = pill.Tooltip(vTip)
					}
					pill.Children(func() {
						ui.Text(c, ver).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
							TextColor(pillFg).SingleLine()
					})
				}

				// One-click Upgrade control
				upLabel := i18n.T("gotta.env.upgrade") + " " + ag.Preset.Name
				if up != nil && up.Running {
					ui.Row(c).Height(20).Padding(0, 6).Radius(5).Background(u.Accent.Alpha(0.12)).
						AlignItems(ui.Center).Shrink(0).Tooltip(up.Command).Children(func() {
						ui.Text(c, i18n.T("gotta.env.upgrading")).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
							FontWeight(600).TextColor(u.Accent).SingleLine()
					})
				} else if plan.Supported && hasUpdate {
					ub := ui.Row(c).Height(20).Padding(0, 7).Gap(3).Radius(5).
						Background(u.Accent).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
						Tooltip(plan.DisplayCmd).Label(upLabel)
					if ub.Hovered() {
						ub = ub.Background(u.Accent.Alpha(0.86))
					}
					ub.OnClick(func() {
						a.W.UpgradeAgent(sel.ID, ag)
					}).Children(func() {
						ui.Icon(c, icons.ArrowUp).Size(10, 10).TextColor(u.AccentText).Shrink(0)
						ui.Text(c, i18n.T("gotta.env.upgrade")).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
							FontWeight(600).TextColor(u.AccentText).SingleLine()
					})
				} else if plan.Supported && hasLatest && latest.Version == "" && latest.Err == "" {
					ub := ui.Row(c).Size(20, 20).Radius(5).Background(theme.InputBg(u)).
						Border(1, theme.CardBorder(u)).Justify(ui.Center).AlignItems(ui.Center).
						Cursor(ui.CursorPointer).Shrink(0).
						Tooltip(i18n.T("gotta.env.upgrade") + ": " + plan.DisplayCmd).Label(upLabel)
					icFg := u.TextMuted
					if ub.Hovered() {
						ub = ub.Background(theme.PillHover(u))
						icFg = u.Text
					}
					ub.OnClick(func() {
						a.W.UpgradeAgent(sel.ID, ag)
					}).Children(func() {
						ui.Icon(c, icons.ArrowUp).Size(11, 11).TextColor(icFg).Shrink(0)
					})
				} else {
					ui.Box(c).Size(0, 0)
				}
			} else {
				ui.Box(c).Size(0, 0)
				ui.Row(c).Padding(2, 6).Radius(5).Background(theme.PillHover(u)).Shrink(0).Children(func() {
					ui.Text(c, i18n.T("gotta.agent.missing_tag")).FontSize(fonts.Scale(fonts.SizeBadge)).
						TextColor(u.TextMuted).SingleLine()
				})
				ui.Box(c).Size(0, 0)
			}
		})

		// Row 2: resolved path + skill state
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			pathText := ag.Path
			if pathText == "" && sel.Probed {
				pathText = i18n.T("gotta.env.not_found_in_path")
			} else if pathText == "" {
				pathText = i18n.T("gotta.env.click_refresh")
			}
			pt := ui.Text(c, pathText).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).
				SingleLine().Ellipsis("…").Grow(1).MinWidth(40)
			if ag.RealPath != "" && ag.RealPath != ag.Path {
				pt.Tooltip(ag.Path + "\n→ " + ag.RealPath)
			}

			// Quick Login icon for any installed agent with a known config spec.
			if ag.Installed {
				if spec, hasSpec := agentcfg.FindSpec(ag.Preset.ID); hasSpec {
					loginTip := i18n.T("gotta.agentcfg.login") + " " + ag.Preset.Name
					if spec.LoginHint != "" {
						loginTip += " (" + spec.LoginHint + ")"
					}
					lb := ui.Row(c).Size(20, 20).Radius(5).Background(theme.InputBg(u)).
						Border(1, theme.CardBorder(u)).Justify(ui.Center).AlignItems(ui.Center).
						Cursor(ui.CursorPointer).Shrink(0).Tooltip(loginTip).Label(loginTip)
					if lb.Hovered() {
						lb = lb.Background(theme.PillHover(u))
					}
					lb.OnClick(func() {
						a.AgentID = ag.Preset.ID
						a.agentPickedManually = true
						a.launchAgentLogin(sel, ag)
					}).Children(func() {
						ui.Icon(c, icons.Lock).Size(10, 10).TextColor(u.TextMuted).Shrink(0)
					})
				} else {
					ui.Box(c).Size(0, 0)
				}
			} else {
				ui.Box(c).Size(0, 0)
			}

			// Show skill state consistently on all installed or skill-applicable cards
			if ag.Preset.SkillRelPath != "" || ag.Installed {
				skText := i18n.T("gotta.agents.skill_missing")
				skCol := u.TextMuted
				if ag.SkillCurrent {
					skText = i18n.T("gotta.env.skill_ok")
					skCol = theme.StatusDone(u)
				} else if ag.SkillInstalled {
					skText = i18n.T("gotta.env.skill_outdated")
					skCol = theme.StatusBlocked(u)
				}
				ui.Text(c, skText).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(skCol).SingleLine().Shrink(0)
			} else {
				ui.Box(c).Size(0, 0)
			}
		})

		// Row 3: inline upgrade progress / outcome strip (0x0 placeholder when idle)
		if up != nil {
			stripBg := u.Accent.Alpha(0.10)
			stripFg := u.Accent
			msg := up.LastLine
			if msg == "" {
				msg = up.Command
			}
			switch {
			case up.Running:
				stripBg = u.Accent.Alpha(0.10)
				stripFg = u.Accent
				if msg == "" {
					msg = i18n.T("gotta.env.upgrading")
				}
			case up.Err != "":
				stripBg = theme.RiskDestructiveBg(u)
				stripFg = theme.RiskDestructiveFg(u)
				msg = i18n.T("gotta.env.upgrade_failed")
				if up.LastLine != "" {
					msg += ": " + up.LastLine
				} else {
					msg += ": " + up.Err
				}
			default:
				stripBg = theme.StatusDone(u).Alpha(0.12)
				stripFg = theme.StatusDone(u)
				msg = i18n.T("gotta.env.upgraded")
				if up.Command != "" {
					msg += " · " + up.Command
				}
			}

			tip := strings.TrimSpace(up.Output)
			if tip == "" {
				tip = up.Err
			}
			strip := ui.Column(c).FillWidth().Padding(6, 8).Gap(4).Radius(6).Background(stripBg)
			if tip != "" {
				strip = strip.Tooltip(tip)
			}
			strip.Children(func() {
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, msg).FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(stripFg).
						SingleLine().Ellipsis("…").Grow(1).MinWidth(24)
					if up.Err != "" && plan.Supported {
						a.cardMiniAction(c, u, i18n.T("gotta.env.upgrade_retry"), stripFg, func() {
							a.W.UpgradeAgent(sel.ID, ag)
						})
						a.cardMiniAction(c, u, i18n.T("gotta.env.upgrade_in_terminal"), stripFg, func() {
							a.W.RunUpgradeInTerminal(sel.ID, ag)
						})
					} else {
						ui.Box(c).Size(0, 0)
						ui.Box(c).Size(0, 0)
					}
					if !up.Running {
						a.cardMiniAction(c, u, i18n.T("gotta.env.upgrade_dismiss"), u.TextMuted, func() {
							a.W.DismissAgentUpgrade(sel.ID, ag.Preset.ID)
						})
					} else {
						ui.Box(c).Size(0, 0)
					}
				})
				if up.Warning != "" && (up.Running || up.Err != "") {
					ui.Text(c, up.Warning).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
						TextColor(theme.StatusBlocked(u)).SingleLine().Ellipsis("…")
				} else {
					ui.Box(c).Size(0, 0)
				}
			})
		} else {
			ui.Box(c).Size(0, 0)
		}
	})
}

func (a *AgentsPane) cardMiniAction(c *ui.Context, u *ui.Theme, label string, fg ui.Color, onClick func()) {
	btn := ui.Row(c).Padding(1, 5).Radius(4).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
	if btn.Hovered() {
		btn = btn.Background(u.Text.Alpha(0.08))
	}
	btn.OnClick(func() {
		if onClick != nil {
			onClick()
		}
	}).Children(func() {
		ui.Text(c, label).FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).
			TextColor(fg).SingleLine()
	})
}

func (a *AgentsPane) envComposerCard(c *ui.Context, u *ui.Theme, sel envTarget, agentID string) {
	w := a.W
	quickDirs, _ := w.suggestedCwdForTarget(sel.ID)

	selectedPath := ""
	agentLabel := i18n.T("gotta.env.plain_shell")
	var curPreset agentcli.Preset
	var hasPreset bool
	if agentID != "" {
		if p, ok := agentcli.FindPreset(agentID); ok {
			curPreset = p
			hasPreset = true
			agentLabel = p.Name
		}
		for _, ag := range sel.Probe.Agents {
			if ag.Preset.ID == agentID {
				selectedPath = ag.Path
				break
			}
		}
	}
	supportsStructured := hasPreset && curPreset.SupportsStructured()

	launch := func() {
		a.TargetID = sel.ID
		a.AgentID = agentID
		settings.Current().Set(func(v *settings.Values) {
			if agentID != "" {
				v.DefaultAgent = agentID
			}
		})
		req := LaunchAgentRequest{
			TargetID:   sel.ID,
			AgentID:    agentID,
			BinaryPath: selectedPath,
			Cwd:        a.Cwd,
			Label:      a.Label,
			Prompt:     a.Prompt,
			Yolo:       a.Yolo,
			Placement:  a.Placement,
		}
		if !a.useCLI && supportsStructured {
			w.LaunchStructuredAgent(req)
			return
		}
		w.LaunchAgent(req)
	}

	ui.Column(c).FillWidth().Padding(16, 18).Gap(12).Radius(10).
		Background(u.Surface).Border(1, theme.CardBorder(u)).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, i18n.T("gotta.env.launch_composer")).FontSize(fonts.Scale(fonts.SizeItem)).
				FontWeight(600).TextColor(u.Text).SingleLine().Grow(1)
			ui.Text(c, sel.Name+" · "+agentLabel).FontSize(fonts.Scale(fonts.SizeCaption)).
				TextColor(u.Accent).FontWeight(600).SingleLine().Shrink(0)

			// Explicit launch mode toggle: structured chat vs CLI
			if supportsStructured {
				ui.Row(c).Height(24).Padding(2, 2).Gap(2).Radius(7).Shrink(0).
					Background(theme.TrayBg(u)).AlignItems(ui.Center).Children(func() {
					chatActive := !a.useCLI
					chatBg := ui.Transparent
					chatFg := u.TextMuted
					if chatActive {
						chatBg = theme.PillActive(u)
						chatFg = u.Accent
					}
					chatBtn := ui.Row(c).Height(20).Padding(0, 8).Radius(5).
						Background(chatBg).AlignItems(ui.Center).Cursor(ui.CursorPointer)
					if !chatActive && chatBtn.Hovered() {
						chatBtn = chatBtn.Background(theme.PillHover(u))
					}
					chatBtn.OnClick(func() {
						a.useCLI = false
						w.changed()
					}).Children(func() {
						ui.Text(c, i18n.T("gotta.agents.launch_chat")).
							FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
							TextColor(chatFg).SingleLine()
					})

					cliActive := a.useCLI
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
						a.useCLI = true
						w.changed()
					}).Children(func() {
						ui.Text(c, i18n.T("gotta.agents.launch_cli")).
							FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
							TextColor(cliFg).SingleLine()
					})
				})
			}

			shellChip := ui.Row(c).Padding(3, 8).Radius(5).Cursor(ui.CursorPointer).Shrink(0)
			if agentID == "" {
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
					deltaGhostBtn(c, u, i18n.T("gotta.env.browse_dir"), false, func() {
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
					})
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
					FontSize(fonts.Scale(fonts.SizeItem)).Radius(6).Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
					OnChange(func() {
						a.labelAuto = false
					})
			})
			ui.Column(c).Grow(1).Gap(4).Children(func() {
				ui.Text(c, i18n.T("gotta.agent.prompt_label")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted)
				ui.TextInput(c, &a.Prompt).FillWidth().Placeholder(i18n.T("gotta.agent.prompt_hint")).
					FontSize(fonts.Scale(fonts.SizeItem)).Radius(6).Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
					OnSubmit(launch)
			})
		})

		// Placement + YOLO pill + Launch CTA
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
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

			// Unified Delta pill toggle for YOLO mode
			yoloPill := ui.Row(c).Height(26).Padding(0, 9).Gap(5).Radius(6).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
			yoloFg := u.TextMuted
			if a.Yolo {
				yoloPill = yoloPill.Background(theme.StatusBlocked(u).Alpha(0.14)).Border(1, theme.StatusBlocked(u).Alpha(0.4))
				yoloFg = theme.StatusBlocked(u)
			} else {
				yoloPill = yoloPill.Background(theme.InputBg(u)).Border(1, theme.CardBorder(u))
				if yoloPill.Hovered() {
					yoloPill = yoloPill.Background(theme.PillHover(u))
					yoloFg = u.Text
				}
			}
			yoloPill.OnClick(func() {
				a.Yolo = !a.Yolo
				w.changed()
			}).Children(func() {
				ui.Icon(c, icons.Lock).Size(11, 11).TextColor(yoloFg).Shrink(0)
				ui.Text(c, i18n.T("gotta.agent.yolo")).FontSize(fonts.Scale(fonts.SizeBadge)).
					FontWeight(500).TextColor(yoloFg).SingleLine()
			})

			ui.Spacer(c)

			ctaLabel := i18n.T("gotta.agent.launch_btn")
			if supportsStructured {
				if a.useCLI {
					ctaLabel = i18n.T("gotta.agents.launch_cli")
				} else {
					ctaLabel = i18n.T("gotta.agents.launch_chat")
				}
			}
			deltaPrimaryBtn(c, u, ctaLabel, launch)
		})
	})
}

var _ = (*termview.Pane)(nil)
