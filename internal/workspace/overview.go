package workspace

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"gotta/internal/daemon"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/theme"
)

// OverviewPane renders Kettu's centralized live dashboard: blocked agents
// needing user attention, active workspace sessions, and persistent background
// daemon sessions across local/WSL/SSH hosts.
type OverviewPane struct {
	W      *Workspace
	scroll ui.ScrollState
}

func NewOverviewPane(w *Workspace) *OverviewPane {
	return &OverviewPane{W: w}
}

func (o *OverviewPane) Title() string { return i18n.T("gotta.overview.title") }
func (o *OverviewPane) CWD() string   { return "" }
func (o *OverviewPane) Close()        {}
func (o *OverviewPane) Exited() bool  { return false }
func (o *OverviewPane) OnExit(func()) {}

// OpenOverviewPage opens or focuses the singleton Overview dashboard tab.
func (w *Workspace) OpenOverviewPage() {
	for i, t := range w.Tabs {
		if t == nil {
			continue
		}
		for _, n := range t.Leaves() {
			if _, ok := n.Leaf.(*OverviewPane); ok {
				t.Focused = n
				w.Activate(i)
				return
			}
		}
	}
	op := NewOverviewPane(w)
	t := NewTabWith(op)
	t.Space = w.spaceForTab(w.curSpaceKey(), t)
	w.Tabs = append(w.Tabs, t)
	w.Activate(len(w.Tabs) - 1)
	if w.invalidate != nil {
		w.invalidate()
	}
}

// View renders the Kettu Overview dashboard.
func (o *OverviewPane) View(c *ui.Context) ui.Element {
	u := c.Theme()
	w := o.W
	entries := w.navAgentEntries()
	var blocked []navAgentEntry
	workingCnt := 0
	for _, e := range entries {
		switch e.state {
		case "blocked":
			blocked = append(blocked, e)
		case "working":
			workingCnt++
		}
	}

	_, projects := w.sidebarProjects("")
	var activeSess []sidebarSession
	var bgSess []sidebarSession
	for _, p := range projects {
		activeSess = append(activeSess, p.sessions...)
		bgSess = append(bgSess, p.background...)
	}

	return ui.Scroll(c).TrackScroll(&o.scroll).Fill().Background(theme.PaneCardBg(u)).Children(func() {
		ui.Column(c).FillWidth().Padding(24, 28, 32, 28).Gap(20).Children(func() {
			// Header
			ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).Gap(4).Children(func() {
					ui.Text(c, i18n.T("gotta.overview.title")).FontSize(fonts.Scale(fonts.SizeTitle)).
						FontWeight(600).TextColor(u.Text).SingleLine()
					ui.Text(c, i18n.T("gotta.overview.subtitle")).FontSize(fonts.Scale(fonts.SizeCaption)).
						TextColor(u.TextMuted).Wrap()
				})
				newBtn := ui.Row(c).Height(32).Padding(0, 12).Gap(6).Radius(8).Background(u.Accent).
					AlignItems(ui.Center).Cursor(ui.CursorPointer)
				if newBtn.Hovered() {
					newBtn = newBtn.Background(u.Accent.Alpha(0.88))
				}
				newBtn.OnClick(func() {
					w.OpenNewSession("", "")
				}).Children(func() {
					ui.Icon(c, icons.Plus).Size(13, 13).TextColor(u.AccentText)
					ui.Text(c, i18n.T("gotta.newsession.title")).FontSize(fonts.Scale(fonts.SizeCaption)).
						FontWeight(600).TextColor(u.AccentText).SingleLine()
				})
				hubBtn := ui.Row(c).Height(32).Padding(0, 12).Gap(6).Radius(8).
					Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
					AlignItems(ui.Center).Cursor(ui.CursorPointer)
				if hubBtn.Hovered() {
					hubBtn = hubBtn.Background(theme.PillHover(u))
				}
				hubBtn.OnClick(func() {
					w.OpenAgentsPage("")
				}).Children(func() {
					ui.Icon(c, icons.Monitor).Size(13, 13).TextColor(u.TextMuted)
					ui.Text(c, i18n.T("gotta.env.sidebar_hub")).FontSize(fonts.Scale(fonts.SizeCaption)).
						TextColor(u.Text).SingleLine()
				})
			})

			// KPI row
			ui.Row(c).FillWidth().Gap(12).Children(func() {
				statCard := func(title string, count int, col ui.Color) {
					ui.Column(c).Grow(1).Shrink(1).MinWidth(110).Radius(10).
						Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).
						Padding(12, 14).Gap(6).Children(func() {
						ui.Text(c, title).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine()
						ui.Text(c, fmt.Sprintf("%d", count)).FontSize(fonts.Scale(fonts.SizeTitle)).
							FontWeight(600).TextColor(col).SingleLine()
					})
				}
				blkCol := u.Text
				if len(blocked) > 0 {
					blkCol = theme.StatusBlocked(u)
				}
				statCard(i18n.T("gotta.overview.blocked"), len(blocked), blkCol)
				statCard(i18n.T("gotta.overview.working"), workingCnt, theme.StatusWorking(u))
				statCard(i18n.T("gotta.overview.active"), len(activeSess), u.Text)
				statCard(i18n.T("gotta.overview.background"), len(bgSess), theme.StatusDone(u))
			})

			// Blocked / Needs Attention
			if len(blocked) > 0 {
				ui.Column(c).FillWidth().Gap(8).Children(func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Box(c).Size(8, 8).Radius(4).Background(theme.StatusBlocked(u))
						ui.Text(c, i18n.T("gotta.overview.attention")).FontSize(fonts.Scale(fonts.SizeItem)).
							FontWeight(600).TextColor(u.Text).SingleLine()
					})
					for _, e := range blocked {
						e := e
						ui.Row(c).FillWidth().Radius(10).Background(theme.ComposerBg(u)).
							Border(1, theme.StatusBlocked(u).Alpha(0.45)).
							Padding(12, 14).Gap(12).AlignItems(ui.Center).Children(func() {
							ui.Icon(c, icons.ForAgent(e.name)).Size(18, 18).TextColor(theme.StatusBlocked(u))
							ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(3).Children(func() {
								ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
									lbl := e.name
									if e.tab != nil && strings.TrimSpace(e.tab.Title()) != "" && !strings.EqualFold(e.tab.Title(), e.name) {
										lbl += " · " + e.tab.Title()
									}
									ui.Text(c, lbl).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(600).
										TextColor(u.Text).SingleLine().Ellipsis("…")
									if e.where != "" {
										ui.Row(c).Padding(1, 6).Radius(4).Background(theme.PillActive(u)).Children(func() {
											ui.Text(c, e.where).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.Accent).SingleLine()
										})
									}
								})
								if e.msg != "" {
									ui.Text(c, e.msg).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted).
										SingleLine().Ellipsis("…")
								}
							})
							jump := ui.Row(c).Height(28).Padding(0, 12).Radius(7).Background(theme.StatusBlocked(u)).
								AlignItems(ui.Center).Cursor(ui.CursorPointer)
							jump.OnClick(func() {
								if e.tab != nil {
									if idx := indexOf(w.Tabs, e.tab); idx >= 0 {
										if e.node != nil {
											e.tab.Focused = e.node
										}
										w.Activate(idx)
									}
								}
							}).Children(func() {
								ui.Text(c, i18n.T("gotta.overview.jump")).FontSize(fonts.Scale(fonts.SizeBadge)).
									FontWeight(600).TextColor(u.AccentText).SingleLine()
							})
						})
					}
				})
			}

			// Active Sessions
			ui.Column(c).FillWidth().Gap(8).Children(func() {
				ui.Text(c, i18n.T("gotta.overview.active_list")).FontSize(fonts.Scale(fonts.SizeItem)).
					FontWeight(600).TextColor(u.Text).SingleLine()
				if len(activeSess) == 0 {
					ui.Row(c).FillWidth().Radius(10).Background(theme.ComposerBg(u)).
						Border(1, theme.CardBorder(u)).Padding(16, 16).Children(func() {
						ui.Text(c, i18n.T("gotta.overview.empty_active")).FontSize(fonts.Scale(fonts.SizeCaption)).
							TextColor(u.TextMuted).Wrap()
					})
				} else {
					for _, s := range activeSess {
						s := s
						targetID, dir := w.leafTargetAndDir(s.node)
						envLbl := shortProjectEnvLabel(targetID)
						ui.Row(c).FillWidth().Radius(10).Background(theme.ComposerBg(u)).
							Border(1, theme.CardBorder(u)).Padding(10, 14).Gap(10).AlignItems(ui.Center).Children(func() {
							ic := icons.Terminal
							if s.agentID != "" {
								ic = icons.ForAgent(s.agentID)
							}
							ui.Icon(c, ic).Size(15, 15).TextColor(u.Accent)
							if col, ok := semanticStatusColor(u, s.state); ok {
								ui.Box(c).Size(7, 7).Radius(4).Background(col)
							}
							ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(2).Children(func() {
								ui.Text(c, s.title).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(600).
									TextColor(u.Text).SingleLine().Ellipsis("…")
								sub := dir
								if envLbl != "" {
									sub = envLbl + "  ·  " + dir
								}
								ui.Text(c, sub).FontSize(fonts.Scale(fonts.SizeBadge)).
									TextColor(u.TextMuted).SingleLine().Ellipsis("…")
							})
							focBtn := ui.Row(c).Height(26).Padding(0, 10).Radius(6).
								Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
								AlignItems(ui.Center).Cursor(ui.CursorPointer)
							if focBtn.Hovered() {
								focBtn = focBtn.Background(theme.PillHover(u))
							}
							focBtn.OnClick(func() {
								w.Activate(s.tabIdx)
							}).Children(func() {
								ui.Text(c, i18n.T("gotta.overview.focus")).FontSize(fonts.Scale(fonts.SizeBadge)).
									TextColor(u.Text).SingleLine()
							})
						})
					}
				}
			})

			// Background Daemon Sessions
			if len(bgSess) > 0 {
				ui.Column(c).FillWidth().Gap(8).Children(func() {
					ui.Text(c, i18n.T("gotta.overview.bg_list")).FontSize(fonts.Scale(fonts.SizeItem)).
						FontWeight(600).TextColor(u.Text).SingleLine()
					for _, bg := range bgSess {
						bg := bg
						var dp daemon.PaneInfo
						if bg.daemonPane != nil {
							dp = *bg.daemonPane
						}
						ui.Row(c).FillWidth().Radius(10).Background(theme.ComposerBg(u)).
							Border(1, theme.CardBorder(u)).Padding(10, 14).Gap(10).AlignItems(ui.Center).Children(func() {
							ic := icons.Terminal
							if bg.agentID != "" {
								ic = icons.ForAgent(bg.agentID)
							}
							ui.Icon(c, ic).Size(15, 15).TextColor(u.TextMuted)
							ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(2).Children(func() {
								ui.Text(c, bg.title).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(500).
									TextColor(u.Text).SingleLine().Ellipsis("…")
								ui.Text(c, fmt.Sprintf("%s  ·  %s", bg.daemonHost, dp.Cwd)).
									FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine().Ellipsis("…")
							})
							reBtn := ui.Row(c).Height(26).Padding(0, 10).Radius(6).Background(u.Accent).
								AlignItems(ui.Center).Cursor(ui.CursorPointer)
							reBtn.OnClick(func() {
								w.ReattachBackgroundPane(bg.daemonHost, dp.ID)
							}).Children(func() {
								ui.Text(c, i18n.T("gotta.overview.reattach")).FontSize(fonts.Scale(fonts.SizeBadge)).
									FontWeight(600).TextColor(u.AccentText).SingleLine()
							})
							killBtn := ui.Row(c).Height(26).Padding(0, 10).Radius(6).
								Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
								AlignItems(ui.Center).Cursor(ui.CursorPointer)
							killBtn.OnClick(func() {
								w.KillBackgroundPane(bg.daemonHost, dp.ID)
							}).Children(func() {
								ui.Text(c, i18n.T("gotta.overview.kill")).FontSize(fonts.Scale(fonts.SizeBadge)).
									TextColor(u.Danger).SingleLine()
							})
						})
					}
				})
			}
		})
	})
}
