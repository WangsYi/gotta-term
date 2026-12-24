package workspace

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/settings"
	"gotta/internal/termview"
	"gotta/internal/theme"
)

const (
	rightInfo  = 4
	rightState = 5
)

// OpenStateDrawer opens the right inspector drawer on the independent AG-UI Shared State tab.
func (w *Workspace) OpenStateDrawer() {
	w.rightPage = rightState
	w.rightOpen = true
	w.changed()
}

// OpenInfoDrawer opens the right inspector drawer on the Info tab.
func (w *Workspace) OpenInfoDrawer() {
	w.rightPage = rightInfo
	w.rightOpen = true
	w.changed()
}

// rightInspector renders Delta's flush right workbench drawer hosting Files,
// Git source control, Shared State, and active session Info
// cleanly on a single unified surface with a hairline divider.
func (w *Workspace) rightInspector(c *ui.Context, u *ui.Theme) {
	if w.git != nil && w.rightPage != rightGit {
		w.git.svc = c.Services()
		w.git.sync()
	}
	if w.perf != nil && (!w.rightOpen || w.rightPage != rightPerf) {
		w.perf.stopTimer()
	}
	ui.Column(c).Fill().MinWidth(0).Background(theme.SidebarBg(u)).Clip().Children(func() {
		w.rightInspectorHeader(c, u)
		ui.Box(c).Height(1).FillWidth().Background(theme.ChromeDivider(u))
		ui.Column(c).Grow(1).Shrink(1).MinHeight(0).FillWidth().Children(func() {
			switch w.rightPage {
			case rightGit:
				w.gitView(c, u)
			case rightPerf:
				w.perfView(c, u)
			case rightState:
				w.renderStateDrawer(c, u)
			case rightInfo:
				w.renderInfoDrawer(c, u)
			default:
				w.explorerView(c, u)
			}
		})
	})
}

func (w *Workspace) rightInspectorHeader(c *ui.Context, u *ui.Theme) {
	gitCount := 0
	if g := w.git; g != nil && g.st != nil {
		gitCount = len(g.st.Changes)
	}
	stateBadge := 0
	if ap := w.focusedAgentPane(); ap != nil && ap.Sess != nil {
		meta := ap.Sess.Meta()
		if meta.ClientStatePatchCount > 0 {
			stateBadge = meta.ClientStatePatchCount
		} else if meta.SharedStateCount > 0 {
			stateBadge = meta.SharedStateCount
		}
	}
	showStateTab := stateBadge > 0 || w.rightPage == rightState
	ui.Row(c).Height(paneHeaderHeight).FillWidth().Padding(0, 4, 0, 4).Gap(2).AlignItems(ui.Center).Children(func() {
		// Primary project companion tabs (Files, Git, Perf) stay prominently labeled;
		// niche inspector views tuck quietly to the right behind a hairline divider.
		ui.Row(c).Height(paneHeaderHeight).Gap(1).AlignItems(ui.Center).Shrink(0).Children(func() {
			w.inspectorPrimaryTab(c, u, icons.FolderOpen, i18n.T("gotta.inspector.files"), rightFiles, 0)
			w.inspectorPrimaryTab(c, u, icons.GitBranch, i18n.T("gotta.inspector.git"), rightGit, gitCount)
			w.inspectorPrimaryTab(c, u, icons.Activity, i18n.T("gotta.inspector.perf"), rightPerf, 0)
		})
		ui.Spacer(c)
		ui.Box(c).Width(1).Height(14).Background(theme.ChromeDivider(u)).Shrink(0)
		ui.Row(c).Height(paneHeaderHeight).Gap(1).AlignItems(ui.Center).Shrink(0).Children(func() {
			if showStateTab {
				w.inspectorIconTab(c, u, icons.Brain, i18n.T("gotta.inspector.tab_state"), rightState, stateBadge)
			} else {
				ui.Box(c).Size(0, 0)
			}
			w.inspectorIconTab(c, u, icons.Monitor, i18n.T("gotta.inspector.tab_info"), rightInfo, 0)
		})
		closeBtn := ui.Row(c).Size(20, 20).Radius(theme.CurrentStyle().ControlRadius).Justify(ui.Center).AlignItems(ui.Center).Shrink(0).
			Cursor(ui.CursorPointer).Tooltip(i18n.T("gotta.explorer.collapse")).Label(i18n.T("gotta.explorer.collapse"))
		closeCol := u.TextMuted
		if closeBtn.Hovered() {
			closeBtn = closeBtn.Background(theme.PillHover(u))
			closeCol = u.Text
		}
		closeBtn.OnClick(func() {
			w.rightOpen = false
			w.changed()
		}).Children(func() {
			ui.Icon(c, icons.Close).Size(12, 12).TextColor(closeCol)
		})
	})
}

func (w *Workspace) inspectorPrimaryTab(c *ui.Context, u *ui.Theme, icon *ui.SVG, label string, page int, badge int) {
	st := theme.CurrentStyle()
	active := w.rightPage == page
	col := u.TextMuted
	weight := 500
	if active {
		col = u.Text
		weight = 600
	}
	btn := ui.Column(c).Height(paneHeaderHeight).Padding(0, 3).Justify(ui.Center).
		Cursor(ui.CursorPointer).Shrink(0).Tooltip(label).Label(label)
	if !active && btn.Hovered() {
		col = u.Text
	}
	pillBg := ui.Transparent
	pillBd := ui.Transparent
	pillRad := st.ControlRadius
	if st.Tab == theme.TabTonalPill {
		pillRad = st.PillRadius
	}
	if active && st.Tab != theme.TabUnderline {
		pillBg = theme.PillActive(u)
		switch st.Tab {
		case theme.TabRail:
			pillBd = u.Accent.Alpha(0.42)
		case theme.TabElevated:
			if u.Dark {
				pillBg = u.Surface
			} else {
				pillBg = ui.Hex("#FFFFFF")
			}
			pillBd = theme.CardBorder(u)
		case theme.TabPill:
			pillBd = theme.PillActiveBorder(u)
		}
	}
	btn.OnClick(func() {
		w.rightPage = page
		w.rightOpen = true
		w.changed()
	}).Children(func() {
		if st.Tab == theme.TabUnderline {
			ui.Row(c).Grow(1).Gap(4).AlignItems(ui.Center).Children(func() {
				icCol := col
				if active {
					icCol = u.Accent
				}
				ui.Icon(c, icon).Size(12, 12).TextColor(icCol).Shrink(0)
				ui.Text(c, label).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(weight).
					TextColor(col).SingleLine().Shrink(0)
				if badge > 0 {
					ui.Row(c).Padding(0, 4).Radius(st.BadgeRadius).Background(theme.PillActive(u)).Shrink(0).Children(func() {
						ui.Text(c, fmt.Sprintf("%d", badge)).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
							FontWeight(600).TextColor(u.Accent).SingleLine()
					})
				} else {
					ui.Box(c).Size(0, 0)
				}
			})
			lineCol := ui.Transparent
			if active {
				lineCol = u.Accent
			}
			ui.Box(c).FillWidth().Height(2).Background(lineCol)
			return
		}
		pill := ui.Row(c).Height(22).Padding(0, 5).Gap(3).Radius(pillRad).
			Background(pillBg).AlignItems(ui.Center).Clip()
		if pillBd.A > 0 {
			pill = pill.Border(1, pillBd)
		}
		pill.Children(func() {
			if active && st.Tab == theme.TabRail {
				ui.Box(c).Width(2).Height(12).Background(u.Accent).Shrink(0)
			} else {
				ui.Box(c).Size(0, 0)
			}
			icCol := col
			if active {
				icCol = u.Accent
			}
			ui.Icon(c, icon).Size(12, 12).TextColor(icCol).Shrink(0)
			ui.Text(c, label).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(weight).
				TextColor(col).SingleLine().Shrink(0)
			if badge > 0 {
				ui.Row(c).Padding(0, 4).Radius(st.BadgeRadius).Background(theme.PillActive(u)).Shrink(0).Children(func() {
					ui.Text(c, fmt.Sprintf("%d", badge)).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
						FontWeight(600).TextColor(u.Accent).SingleLine()
				})
			} else {
				ui.Box(c).Size(0, 0)
			}
		})
	})
}

func (w *Workspace) inspectorIconTab(c *ui.Context, u *ui.Theme, icon *ui.SVG, label string, page int, badge int) {
	active := w.rightPage == page
	btn := ui.Row(c).Size(22, 22).Radius(theme.CurrentStyle().ControlRadius).Justify(ui.Center).AlignItems(ui.Center).
		Cursor(ui.CursorPointer).Shrink(0).Tooltip(label).Label(label)
	icCol := u.TextMuted
	if active {
		btn = btn.Background(theme.PillActive(u))
		icCol = u.Accent
	} else if btn.Hovered() {
		btn = btn.Background(theme.PillHover(u))
		icCol = u.Text
	}
	btn.OnClick(func() {
		w.rightPage = page
		w.rightOpen = true
		w.changed()
	}).Children(func() {
		ui.Icon(c, icon).Size(12, 12).TextColor(icCol).Shrink(0)
		if badge > 0 {
			ui.Box(c).Absolute().Top(2).Right(2).Size(5, 5).Radius(3).Background(u.Accent)
		} else {
			ui.Box(c).Size(0, 0)
		}
	})
}

func (w *Workspace) gitMatchesFocused(g *gitPanel) bool {
	if g == nil {
		return false
	}
	ft := w.gitTarget()
	if ft == nil {
		return false
	}
	if strings.EqualFold(ft.key(), g.key) {
		return true
	}
	if g.tgt != nil && ft.kind == g.tgt.kind && g.fsys != nil && g.fsRoot != "" && ft.inside(g.fsys, g.fsRoot) {
		return true
	}
	return false
}

func (w *Workspace) renderInfoDrawer(c *ui.Context, u *ui.Theme) {
	mono := fonts.MonoStack(settings.Current().Values().FontName)
	branch := ""
	if g := w.git; g != nil && !g.resolving && !g.notRepo && g.st != nil && w.gitMatchesFocused(g) {
		if g.st.Branch != "" {
			branch = g.st.Branch
		} else if g.st.Detached && len(g.st.OID) >= 8 {
			branch = g.st.OID[:8]
		}
	}
	t := w.ActiveTab()
	var n *PaneNode
	if t != nil {
		n = t.Focused
	}
	if n == nil || n.Leaf == nil {
		ui.Box(c).Grow(1).FillWidth().Center().Padding(14).Children(func() {
			ui.Text(c, i18n.T("gotta.inspector.info_empty")).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption))
		})
		return
	}
	ui.Scroll(c).Grow(1).FillWidth().ClipY().Children(func() {
		ui.Column(c).FillWidth().Padding(10, 12).Gap(10).Children(func() {
			switch p := n.Leaf.(type) {
			case *AgentSessionPane:
				w.renderAgentInfoCard(c, u, mono, p, branch)
			case *termview.Pane:
				w.renderTermInfoCard(c, u, mono, p, n, branch)
			default:
				ui.Box(c).FillWidth().Padding(10, 10).Radius(8).Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
					ui.Text(c, i18n.T("gotta.inspector.info_empty")).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption)).Wrap()
				})
			}
		})
	})
}

func (w *Workspace) renderAgentInfoCard(c *ui.Context, u *ui.Theme, mono string, p *AgentSessionPane, branch string) {
	var snap agentproto.Snapshot
	if p.Sess != nil {
		snap = p.Sess.Snapshot()
	}
	agentName := strings.TrimSpace(snap.AgentName)
	if agentName == "" {
		agentName = p.AgentID
	}
	if agentName == "" {
		agentName = "—"
	}
	protocol := strings.TrimSpace(snap.Protocol)
	if protocol == "" {
		protocol = "—"
	}
	model := strings.TrimSpace(snap.Usage.Model)
	if model == "" {
		model = "—"
	}
	thinking := "—"
	if strings.TrimSpace(snap.ThinkingLevel) != "" {
		thinking = thinkingLevelDisplay(snap.ThinkingLevel)
	}
	cwd := strings.TrimSpace(snap.Cwd)
	if cwd == "" {
		cwd = strings.TrimSpace(p.CWD())
	}
	if cwd == "" {
		cwd = "—"
	}
	target := strings.TrimSpace(snap.TargetID)
	if target == "" {
		target = strings.TrimSpace(p.TargetID)
	}
	if target == "" {
		target = "local"
	}
	stateStr := string(snap.State)
	if stateStr == "" {
		stateStr = string(agentproto.StateIdle)
	}
	stateCol := infoStatusColor(u, stateStr)
	used, window, pct := snap.EffectiveContextUsage()

	// Identity header card
	ui.Row(c).FillWidth().Padding(10, 10).Gap(8).Radius(8).AlignItems(ui.Center).
		Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
		ui.Icon(c, icons.ForAgent(p.AgentID)).Size(18, 18).TextColor(u.Accent).Shrink(0)
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, agentName).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(600).
				TextColor(u.Text).SingleLine().Ellipsis("…").MinWidth(0)
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(7, 7).Radius(4).Background(stateCol).Shrink(0)
				ui.Text(c, agentStateLabel(stateStr)).FontSize(fonts.Scale(fonts.SizeBadge)).
					TextColor(stateCol).FontWeight(500).SingleLine().Ellipsis("…").MinWidth(0)
			})
		})
		ui.Row(c).Padding(2, 6).Radius(5).Background(theme.HostBadgeBg(u)).Shrink(0).Children(func() {
			ui.Text(c, strings.ToUpper(protocol)).FontSize(fonts.Scale(fonts.SizeBadge)).
				FontWeight(600).TextColor(theme.HostBadgeFg(u)).SingleLine()
		})
	})

	// Core metadata card
	ui.Column(c).FillWidth().Padding(8, 10).Gap(7).Radius(8).
		Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
		infoRow(c, u, i18n.T("gotta.inspector.info_agent"), agentName, "")
		infoRow(c, u, i18n.T("gotta.inspector.info_protocol"), protocol, mono)
		infoRow(c, u, i18n.T("gotta.newsession.model"), model, mono)
		infoRow(c, u, i18n.T("gotta.newsession.thinking"), thinking, "")
		infoRow(c, u, i18n.T("gotta.inspector.info_status"), agentStateLabel(stateStr), "")
		infoRow(c, u, i18n.T("gotta.inspector.info_target"), target, mono)
		infoRow(c, u, i18n.T("gotta.inspector.info_cwd"), cwd, mono)
		if branch != "" {
			infoRow(c, u, i18n.T("gotta.inspector.info_branch"), branch, mono)
		}
		if snap.SessionID != "" {
			infoRow(c, u, i18n.T("gotta.inspector.info_session"), snap.SessionID, mono)
		}
		if snap.ParentSessionID != "" {
			infoRow(c, u, i18n.T("gotta.inspector.info_parent"), snap.ParentSessionID, mono)
		}
	})

	// Context & tokens card — full-width metric lines prevent clipping at narrow widths.
	ui.Column(c).FillWidth().Padding(8, 10).Gap(6).Radius(8).
		Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
		ctxText := fmt.Sprintf("%d%%", pct)
		if window > 0 {
			ctxText = fmt.Sprintf("%s / %s", formatTokens(used), formatTokens(window))
		} else if used > 0 {
			ctxText = formatTokens(used)
		}
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, i18n.T("gotta.composer.ctx_usage")).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).Grow(1)
			ui.Text(c, fmt.Sprintf("%d%%", pct)).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(600).
				Font(mono).TextColor(u.Text).Shrink(0)
		})
		barCol := u.Accent
		if pct >= 85 {
			barCol = theme.StatusError(u)
		} else if pct >= 65 {
			barCol = theme.StatusBlocked(u)
		}
		frac := float32(pct) / 100
		if frac < 0 {
			frac = 0
		} else if frac > 1 {
			frac = 1
		}
		ui.Row(c).FillWidth().Height(4).Radius(2).Background(u.Border).Clip().Children(func() {
			if frac > 0 {
				ui.Box(c).Height(4).Grow(frac).Radius(2).Background(barCol)
			}
			if frac < 1 {
				ui.Box(c).Height(4).Grow(1 - frac)
			}
		})
		if window > 0 || used > 0 {
			ui.Text(c, ctxText).FontSize(fonts.Scale(fonts.SizeCaption)).Font(mono).
				TextColor(u.TextMuted).FillWidth().Wrap()
		}
		ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))
		ui.Text(c, i18n.T("gotta.inspector.info_tokens")).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted)
		tokSummary := fmt.Sprintf("↑%s  ↓%s", formatTokens(snap.Usage.InputTokens), formatTokens(snap.Usage.OutputTokens))
		if snap.Usage.CacheReadTokens > 0 {
			tokSummary += fmt.Sprintf("  ↺%s", formatTokens(snap.Usage.CacheReadTokens))
		}
		ui.Text(c, tokSummary).FontSize(fonts.Scale(fonts.SizeCaption)).Font(mono).
			TextColor(u.Text).FillWidth().Wrap()
	})
}

func (w *Workspace) renderTermInfoCard(c *ui.Context, u *ui.Theme, mono string, p *termview.Pane, n *PaneNode, branch string) {
	cwd := strings.TrimSpace(p.CWD())
	if cwd == "" {
		cwd = strings.TrimSpace(n.DaemonCwd)
	}
	if cwd == "" {
		cwd = "—"
	}
	target := strings.TrimSpace(n.TargetID)
	if target == "" && p.Sess != nil {
		if p.Sess.SSHHost != "" {
			target = "ssh:" + p.Sess.SSHHost
		} else if sid := p.Sess.ShellID(); sid != "" {
			target = sid
		}
	}
	if target == "" {
		target = "local"
	}
	ui.Column(c).FillWidth().Padding(8, 10).Gap(7).Radius(8).
		Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
		infoRow(c, u, i18n.T("gotta.inspector.info_target"), target, mono)
		infoRow(c, u, i18n.T("gotta.inspector.info_cwd"), cwd, mono)
		if branch != "" {
			infoRow(c, u, i18n.T("gotta.inspector.info_branch"), branch, mono)
		}
		if n.DaemonPaneID != "" {
			infoRow(c, u, i18n.T("gotta.inspector.info_session"), n.DaemonPaneID, mono)
		} else if n.DaemonAgentID != "" {
			infoRow(c, u, i18n.T("gotta.inspector.info_session"), n.DaemonAgentID, mono)
		}
	})
}

func infoRow(c *ui.Context, u *ui.Theme, label, value, font string) {
	ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).
			Width(56).Shrink(0).SingleLine().Ellipsis("…").Tooltip(label)
		txt := ui.Text(c, value).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.Text).
			Grow(1).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…").Tooltip(value)
		if font != "" {
			txt.Font(font)
		}
	})
}

func infoStatusColor(u *ui.Theme, state string) ui.Color {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case string(agentproto.StateWorking), "running":
		return theme.StatusWorking(u)
	case string(agentproto.StateBlocked), "approval", "waiting":
		return theme.StatusBlocked(u)
	case string(agentproto.StateDone), "completed":
		return theme.StatusDone(u)
	case string(agentproto.StateError), "failed":
		return theme.StatusError(u)
	default:
		return theme.StatusIdle(u)
	}
}
