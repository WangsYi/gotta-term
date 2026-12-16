package workspace

import (
	"context"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcli"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/swarm"
	"gotta/internal/theme"
)

// SwarmPane renders Gotta's Delta-styled Multi-Agent Swarm orchestrator:
// worker swimlanes with isolated Git worktree badges + shared message board.
type SwarmPane struct {
	W          *Workspace
	activeID   string
	goalInput  string
	useWT      bool
	spawnName  string
	spawnRole  string
	spawnAgent string
	spawnBrief string
	postInput  string
	showCreate bool
	showSpawn  bool
	scroll     ui.ScrollState
}

func NewSwarmPane(w *Workspace) *SwarmPane {
	return &SwarmPane{
		W:          w,
		useWT:      true,
		spawnAgent: "claude",
	}
}

func (s *SwarmPane) Title() string { return i18n.T("gotta.inspector.swarm") }
func (s *SwarmPane) CWD() string   { return "" }
func (s *SwarmPane) Close()        {}
func (s *SwarmPane) Exited() bool  { return false }
func (s *SwarmPane) OnExit(func()) {}

// OpenSwarmPage opens or focuses the singleton Swarm orchestrator tab.
func (w *Workspace) OpenSwarmPage() {
	w.ensureSwarmMgr()
	for i, t := range w.Tabs {
		if t == nil {
			continue
		}
		for _, n := range t.Leaves() {
			if _, ok := n.Leaf.(*SwarmPane); ok {
				t.Focused = n
				w.Activate(i)
				return
			}
		}
	}
	sp := NewSwarmPane(w)
	t := NewTabWith(sp)
	t.Space = w.spaceForTab(w.curSpaceKey(), t)
	w.Tabs = append(w.Tabs, t)
	w.Activate(len(w.Tabs) - 1)
	w.changed()
}

// OpenSwarmDemo seeds a multi-agent Swarm demo and opens SwarmPane (scene/test hook).
func (w *Workspace) OpenSwarmDemo() {
	id := w.ensureSwarmMgr().SeedDemo()
	w.OpenSwarmPage()
	if at := w.ActiveTab(); at != nil && at.Focused != nil {
		if sp, ok := at.Focused.Leaf.(*SwarmPane); ok && id != "" {
			sp.activeID = id
		}
	}
	w.changed()
}

func (s *SwarmPane) currentSwarm(snaps []swarm.SwarmSnapshot) *swarm.SwarmSnapshot {
	if len(snaps) == 0 {
		return nil
	}
	for i := range snaps {
		if snaps[i].ID == s.activeID {
			return &snaps[i]
		}
	}
	s.activeID = snaps[len(snaps)-1].ID
	return &snaps[len(snaps)-1]
}

func (s *SwarmPane) createSwarmSubmit() {
	mgr := s.W.ensureSwarmMgr()
	goal := strings.TrimSpace(s.goalInput)
	if goal == "" {
		return
	}
	targetID, dir := s.W.focusedEnvAndCwd()
	if targetID == "" {
		targetID = "local"
	}
	sn := mgr.CreateSwarm(goal, dir, targetID, s.useWT)
	s.activeID = sn.ID
	s.goalInput = ""
	s.showCreate = false
	s.W.changed()
}

func (s *SwarmPane) spawnWorkerSubmit(swarmID string) {
	mgr := s.W.ensureSwarmMgr()
	brief := strings.TrimSpace(s.spawnBrief)
	if brief == "" {
		return
	}
	req := swarm.SpawnReq{
		Name:     strings.TrimSpace(s.spawnName),
		Role:     strings.TrimSpace(s.spawnRole),
		AgentID:  s.spawnAgent,
		Brief:    brief,
		Worktree: s.useWT,
	}
	s.spawnName = ""
	s.spawnRole = ""
	s.spawnBrief = ""
	s.showSpawn = false
	w := s.W
	w.changed()
	go func() {
		if _, err := mgr.SpawnMember(context.Background(), swarmID, req); err != nil {
			w.post(func() { w.say(err.Error()) })
		}
	}()
}

func (s *SwarmPane) postBoardSubmit(swarmID string) {
	txt := strings.TrimSpace(s.postInput)
	if txt == "" {
		return
	}
	s.postInput = ""
	mgr := s.W.ensureSwarmMgr()
	_ = mgr.PostMessage(swarmID, "user", "", txt)
	s.W.changed()
}

func (s *SwarmPane) openWorkerSession(swarmID string, mb swarm.MemberSnapshot) {
	mgr := s.W.ensureSwarmMgr()
	sess := mgr.MemberSession(swarmID, mb.Name)
	if sess == nil {
		return
	}
	// Focus existing pane if already mounted.
	for ti, tb := range s.W.Tabs {
		if tb == nil {
			continue
		}
		for _, l := range tb.Leaves() {
			if ap, ok := l.Leaf.(*AgentSessionPane); ok && ap.Sess == sess {
				tb.Focused = l
				s.W.Activate(ti)
				return
			}
		}
	}
	pane := NewAgentSessionPane(s.W, sess, LaunchAgentRequest{
		TargetID: mb.TargetID,
		AgentID:  mb.AgentID,
		Cwd:      mb.Cwd,
		Label:    fmt.Sprintf("@%s · %s", mb.Name, mb.AgentName),
	})
	s.W.pushTabIn(pane, pane.CustomLabel, s.W.curSpaceKey())
}

// View renders the Swarm orchestrator page in Delta's calm minimalist style.
func (s *SwarmPane) View(c *ui.Context) ui.Element {
	u := c.Theme()
	mgr := s.W.ensureSwarmMgr()
	snaps := mgr.ListSnapshots()
	cur := s.currentSwarm(snaps)

	return ui.Scroll(c).TrackScroll(&s.scroll).Fill().Background(theme.PaneCardBg(u)).Children(func() {
		ui.Column(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Column(c).FillWidth().MaxWidth(920).Padding(22, 28, 30, 28).Gap(18).Children(func() {
				// Top Header
				ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
					ui.Column(c).Grow(1).Gap(4).Children(func() {
						ui.Text(c, i18n.T("gotta.swarm.title")).FontSize(fonts.Scale(fonts.SizeTitle)).
							FontWeight(600).TextColor(u.Text).SingleLine()
						ui.Text(c, i18n.T("gotta.swarm.subtitle")).FontSize(fonts.Scale(fonts.SizeCaption)).
							TextColor(u.TextMuted).Wrap()
					})
					newBtn := ui.Row(c).Height(30).Padding(0, 12).Gap(6).Radius(7).
						Background(u.Accent).AlignItems(ui.Center).Cursor(ui.CursorPointer)
					if newBtn.Hovered() {
						newBtn = newBtn.Background(u.Accent.Alpha(0.88))
					}
					newBtn.OnClick(func() {
						s.showCreate = !s.showCreate
						s.W.changed()
					}).Children(func() {
						ui.Icon(c, icons.Plus).Size(13, 13).TextColor(u.AccentText)
						ui.Text(c, i18n.T("gotta.swarm.new")).FontSize(fonts.Scale(fonts.SizeCaption)).
							FontWeight(600).TextColor(u.AccentText).SingleLine()
					})
				})

				// Create Swarm form
				if s.showCreate || len(snaps) == 0 {
					ui.Column(c).FillWidth().Padding(14, 16).Gap(10).Radius(10).
						Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
						ui.TextInput(c, &s.goalInput).FillWidth().Height(32).FontSize(fonts.Scale(fonts.SizeItem)).
							Placeholder(i18n.T("gotta.swarm.goal_hint")).Padding(0, 10).Radius(7).
							Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
							OnSubmit(func() { s.createSwarmSubmit() })
						ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
							wtBtn := ui.Row(c).Height(26).Padding(0, 9).Gap(6).Radius(6).
								Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
								AlignItems(ui.Center).Cursor(ui.CursorPointer)
							wtCol := u.TextMuted
							if s.useWT {
								wtBtn = wtBtn.Background(theme.PillActive(u)).Border(1, theme.PillActiveBorder(u))
								wtCol = u.Accent
							}
							wtBtn.OnClick(func() {
								s.useWT = !s.useWT
								s.W.changed()
							}).Children(func() {
								ui.Icon(c, icons.GitBranch).Size(12, 12).TextColor(wtCol)
								ui.Text(c, i18n.T("gotta.swarm.worktree")).FontSize(fonts.Scale(fonts.SizeBadge)).
									TextColor(wtCol).SingleLine()
							})
							ui.Spacer(c)
							cBtn := ui.Row(c).Height(28).Padding(0, 14).Radius(7).Background(u.Accent).
								AlignItems(ui.Center).Cursor(ui.CursorPointer)
							cBtn.OnClick(func() { s.createSwarmSubmit() }).Children(func() {
								ui.Text(c, i18n.T("gotta.swarm.create")).FontSize(fonts.Scale(fonts.SizeBadge)).
									FontWeight(600).TextColor(u.AccentText).SingleLine()
							})
						})
					})
				} else {
					ui.Box(c).Size(0, 0)
				}

				// Swarm tabs switcher when multiple swarms exist
				if len(snaps) > 1 {
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						for i := range snaps {
							sn := snaps[i]
							active := cur != nil && cur.ID == sn.ID
							bg := theme.InputBg(u)
							fg := u.TextMuted
							bd := theme.CardBorder(u)
							if active {
								bg = theme.PillActive(u)
								fg = u.Text
								bd = theme.PillActiveBorder(u)
							}
							pill := ui.Row(c).Height(26).Padding(0, 10).Gap(6).Radius(6).
								Background(bg).Border(1, bd).AlignItems(ui.Center).Cursor(ui.CursorPointer)
							pill.OnClick(func() {
								s.activeID = sn.ID
								s.W.changed()
							}).Children(func() {
								ui.Text(c, sn.Goal).FontSize(fonts.Scale(fonts.SizeBadge)).
									FontWeight(600).TextColor(fg).MaxWidth(180).SingleLine().Ellipsis("…")
							})
						}
					})
				} else {
					ui.Box(c).Size(0, 0)
				}

				if cur == nil {
					ui.Text(c, i18n.T("gotta.swarm.empty")).FontSize(fonts.Scale(fonts.SizeCaption)).
						TextColor(u.TextMuted).Wrap()
					return
				}

				// Active Swarm Summary & Spawn Action
				ui.Row(c).FillWidth().Padding(12, 16).Gap(10).Radius(10).
					Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).AlignItems(ui.Center).Children(func() {
					ui.Column(c).Grow(1).Gap(3).Children(func() {
						ui.Text(c, cur.Goal).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(600).
							TextColor(u.Text).Wrap()
						meta := fmt.Sprintf("%s  ·  %s", shortProjectEnvLabel(cur.TargetID), cur.RepoDir)
						if cur.UseWorktrees {
							meta += "  ·  " + i18n.T("gotta.swarm.worktree")
						}
						ui.Text(c, meta).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine().Ellipsis("…")
					})
					spBtn := ui.Row(c).Height(28).Padding(0, 11).Gap(5).Radius(7).
						Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
						AlignItems(ui.Center).Cursor(ui.CursorPointer)
					if spBtn.Hovered() {
						spBtn = spBtn.Background(theme.PillHover(u))
					}
					spBtn.OnClick(func() {
						s.showSpawn = !s.showSpawn
						s.W.changed()
					}).Children(func() {
						ui.Icon(c, icons.Plus).Size(12, 12).TextColor(u.Accent)
						ui.Text(c, i18n.T("gotta.swarm.spawn")).FontSize(fonts.Scale(fonts.SizeBadge)).
							FontWeight(600).TextColor(u.Text).SingleLine()
					})
				})

				if s.showSpawn {
					s.renderSpawnForm(c, u, cur.ID)
				} else {
					ui.Box(c).Size(0, 0)
				}

				// Worker Swimlanes
				ui.Column(c).FillWidth().Gap(8).Children(func() {
					ui.Text(c, fmt.Sprintf("%s (%d)", i18n.T("gotta.swarm.workers"), len(cur.Members))).
						FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).TextColor(u.TextMuted).SingleLine()
					for i := range cur.Members {
						s.renderMemberRow(c, u, cur.ID, cur.Members[i])
					}
				})

				// Shared Message Board + @mention Composer
				ui.Column(c).FillWidth().Gap(8).Children(func() {
					ui.Text(c, i18n.T("gotta.swarm.board")).FontSize(fonts.Scale(fonts.SizeBadge)).
						FontWeight(600).TextColor(u.TextMuted).SingleLine()
					ui.Column(c).FillWidth().Padding(10, 14).Gap(8).Radius(10).
						Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
						for i := range cur.Messages {
							msg := cur.Messages[i]
							ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Start).Children(func() {
								ui.Text(c, "@"+msg.From).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
									TextColor(u.Accent).MinWidth(74).SingleLine()
								ui.Text(c, msg.Body).FontSize(fonts.Scale(fonts.SizeCaption)).
									TextColor(u.Text).Grow(1).Wrap()
							})
						}
						ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))
						ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
							ui.TextInput(c, &s.postInput).Grow(1).Height(30).
								FontSize(fonts.Scale(fonts.SizeCaption)).
								Placeholder(i18n.T("gotta.swarm.post_hint")).
								Background(ui.Transparent).Border(0, ui.Transparent).
								OnSubmit(func() { s.postBoardSubmit(cur.ID) })
							pBtn := ui.Row(c).Height(26).Padding(0, 11).Radius(6).
								Background(u.Accent).AlignItems(ui.Center).Cursor(ui.CursorPointer)
							pBtn.OnClick(func() { s.postBoardSubmit(cur.ID) }).Children(func() {
								ui.Text(c, i18n.T("gotta.swarm.post")).FontSize(fonts.Scale(fonts.SizeBadge)).
									FontWeight(600).TextColor(u.AccentText).SingleLine()
							})
						})
					})
				})
			})
		})
	})
}

func (s *SwarmPane) renderSpawnForm(c *ui.Context, u *ui.Theme, swarmID string) {
	ui.Column(c).FillWidth().Padding(12, 14).Gap(8).Radius(10).
		Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			agBtn := ui.Row(c).Height(30).Padding(0, 10).Gap(6).Radius(7).
				Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
				AlignItems(ui.Center).Cursor(ui.CursorPointer)
			agName := s.spawnAgent
			if pre, ok := agentcli.FindPreset(s.spawnAgent); ok {
				agName = pre.Name
			}
			agBtn.PopoverMenuButton(func(m *ui.Menu) {
				for _, pre := range agentcli.Catalog() {
					if !pre.SupportsStructured() {
						continue
					}
					pre := pre
					if m.Item(fmt.Sprintf("%s (%s)", pre.Name, pre.ProtocolBadge())).Checked(s.spawnAgent == pre.ID).Chosen() {
						s.spawnAgent = pre.ID
						s.W.changed()
					}
				}
			}).Children(func() {
				ui.Icon(c, icons.ForAgent(s.spawnAgent)).Size(13, 13).TextColor(agentBrandColor(u, s.spawnAgent))
				ui.Text(c, agName).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.Text).SingleLine()
				ui.Icon(c, icons.ChevDown).Size(10, 10).TextColor(u.TextMuted)
			})
			ui.TextInput(c, &s.spawnName).Width(110).Height(30).FontSize(fonts.Scale(fonts.SizeCaption)).
				Placeholder("name (e.g. api)").Padding(0, 8).Radius(7).
				Background(theme.InputBg(u)).Border(1, theme.CardBorder(u))
			ui.TextInput(c, &s.spawnRole).Grow(1).Height(30).FontSize(fonts.Scale(fonts.SizeCaption)).
				Placeholder(i18n.T("gotta.swarm.role_hint")).Padding(0, 8).Radius(7).
				Background(theme.InputBg(u)).Border(1, theme.CardBorder(u))
		})
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.TextInput(c, &s.spawnBrief).Grow(1).Height(30).FontSize(fonts.Scale(fonts.SizeCaption)).
				Placeholder(i18n.T("gotta.swarm.brief_hint")).Padding(0, 8).Radius(7).
				Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
				OnSubmit(func() { s.spawnWorkerSubmit(swarmID) })
			okBtn := ui.Row(c).Height(30).Padding(0, 12).Radius(7).Background(u.Accent).
				AlignItems(ui.Center).Cursor(ui.CursorPointer)
			okBtn.OnClick(func() { s.spawnWorkerSubmit(swarmID) }).Children(func() {
				ui.Text(c, i18n.T("gotta.swarm.spawn")).FontSize(fonts.Scale(fonts.SizeBadge)).
					FontWeight(600).TextColor(u.AccentText).SingleLine()
			})
		})
	})
}

func (s *SwarmPane) renderMemberRow(c *ui.Context, u *ui.Theme, swarmID string, mb swarm.MemberSnapshot) {
	brandCol := agentBrandColor(u, mb.AgentID)
	st := string(mb.State)
	if st == "starting" {
		st = "working"
	}
	if st == "exited" {
		st = "done"
	}
	row := ui.Row(c).FillWidth().Padding(10, 14).Gap(10).Radius(9).
		Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).AlignItems(ui.Center)
	row.Children(func() {
		ui.Icon(c, icons.ForAgent(mb.AgentID)).Size(16, 16).TextColor(brandCol).Shrink(0)
		ui.Column(c).Grow(1).Gap(2).Children(func() {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "@"+mb.Name).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(600).
					TextColor(u.Text).SingleLine().Shrink(0)
				ui.Text(c, mb.Role+" · "+mb.AgentName).FontSize(fonts.Scale(fonts.SizeBadge)).
					TextColor(u.TextMuted).Grow(1).MinWidth(40).SingleLine().Ellipsis("…")
				if mb.WorktreeBranch != "" {
					ui.Row(c).Height(18).Padding(0, 6).Gap(4).Radius(4).
						Background(u.Text.Alpha(0.06)).AlignItems(ui.Center).Shrink(0).Children(func() {
						ui.Icon(c, icons.GitBranch).Size(10, 10).TextColor(u.TextMuted)
						ui.Text(c, mb.WorktreeBranch).FontSize(fonts.Scale(fonts.SizeBadge)).
							TextColor(u.TextMuted).MaxWidth(140).SingleLine().Ellipsis("…")
					})
				}
			})
			msg := mb.Activity
			if msg == "" {
				msg = mb.Brief
			}
			if msg != "" {
				ui.Text(c, msg).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted).
					SingleLine().Ellipsis("…")
			}
		})
		renderStatusDot(c, u, st)
		ui.Text(c, agentStateLabel(st)).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine()
		openBtn := ui.Row(c).Height(26).Padding(0, 9).Radius(6).
			Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
			AlignItems(ui.Center).Cursor(ui.CursorPointer)
		if openBtn.Hovered() {
			openBtn = openBtn.Background(theme.PillHover(u))
		}
		openBtn.OnClick(func() { s.openWorkerSession(swarmID, mb) }).Children(func() {
			ui.Text(c, i18n.T("gotta.swarm.open_chat")).FontSize(fonts.Scale(fonts.SizeBadge)).
				TextColor(u.Text).SingleLine()
		})
		if st == "working" || st == "blocked" {
			stopBtn := ui.Row(c).Height(26).Padding(0, 9).Radius(6).
				Background(theme.StatusError(u).Alpha(0.14)).Border(1, theme.StatusError(u).Alpha(0.4)).
				AlignItems(ui.Center).Cursor(ui.CursorPointer)
			stopBtn.OnClick(func() {
				go func() { _ = s.W.ensureSwarmMgr().StopMember(swarmID, mb.Name) }()
			}).Children(func() {
				ui.Text(c, i18n.T("gotta.swarm.stop")).FontSize(fonts.Scale(fonts.SizeBadge)).
					TextColor(theme.StatusError(u)).SingleLine()
			})
		} else {
			ui.Box(c).Size(0, 0)
		}
	})
}

// renderSwarmDrawer renders a compact live Swarm summary inside the right Inspector Drawer.
func (w *Workspace) renderSwarmDrawer(c *ui.Context, u *ui.Theme) {
	mgr := w.ensureSwarmMgr()
	snaps := mgr.ListSnapshots()
	ui.Column(c).Fill().Padding(10, 12).Gap(10).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Text(c, fmt.Sprintf("%s (%d)", i18n.T("gotta.inspector.swarm"), len(snaps))).
				FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).TextColor(u.TextMuted).Grow(1).SingleLine()
			fullBtn := ui.Row(c).Height(24).Padding(0, 8).Radius(6).
				Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
				AlignItems(ui.Center).Cursor(ui.CursorPointer)
			if fullBtn.Hovered() {
				fullBtn = fullBtn.Background(theme.PillHover(u))
			}
			fullBtn.OnClick(func() { w.OpenSwarmPage() }).Children(func() {
				ui.Text(c, i18n.T("gotta.overview.jump")).FontSize(fonts.Scale(fonts.SizeBadge)).
					TextColor(u.Text).SingleLine()
			})
		})
		if len(snaps) == 0 {
			ui.Text(c, i18n.T("gotta.swarm.empty")).FontSize(fonts.Scale(fonts.SizeCaption)).
				TextColor(u.TextMuted).Wrap()
			return
		}
		sn := snaps[len(snaps)-1]
		ui.Text(c, sn.Goal).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(600).TextColor(u.Text).Wrap()
		for i := range sn.Members {
			mb := sn.Members[i]
			st := string(mb.State)
			ui.Row(c).FillWidth().Padding(6, 8).Gap(6).Radius(7).
				Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).
				AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icons.ForAgent(mb.AgentID)).Size(13, 13).TextColor(agentBrandColor(u, mb.AgentID))
				ui.Text(c, "@"+mb.Name).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
					TextColor(u.Text).SingleLine()
				ui.Text(c, mb.Activity).FontSize(fonts.Scale(fonts.SizeBadge)).
					TextColor(u.TextMuted).Grow(1).SingleLine().Ellipsis("…")
				renderStatusDot(c, u, st)
			})
		}
		ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))
		ui.Text(c, i18n.T("gotta.swarm.board")).FontSize(fonts.Scale(fonts.SizeBadge)).
			FontWeight(600).TextColor(u.TextMuted).SingleLine()
		start := len(sn.Messages) - 5
		if start < 0 {
			start = 0
		}
		for _, m := range sn.Messages[start:] {
			ui.Text(c, fmt.Sprintf("@%s: %s", m.From, m.Body)).
				FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).Wrap()
		}
	})
}
