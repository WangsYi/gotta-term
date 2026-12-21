package workspace

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcli"
	"gotta/internal/agentproto"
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
	diffScroll ui.ScrollState

	// Inline feedback banners (errors and action confirmations).
	bannerErr string
	bannerOK  string

	// Inline worktree diff preview state.
	diffFor     string
	diffBranch  string
	diffText    string
	diffErr     string
	diffLoading bool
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

func (s *SwarmPane) setErr(msg string) {
	s.bannerErr = strings.TrimSpace(msg)
	s.bannerOK = ""
	if s.W != nil {
		s.W.changed()
	}
}

func (s *SwarmPane) setOK(msg string) {
	s.bannerOK = strings.TrimSpace(msg)
	s.bannerErr = ""
	if s.W != nil {
		s.W.changed()
	}
}

func (s *SwarmPane) clearBanners() {
	s.bannerErr = ""
	s.bannerOK = ""
	if s.W != nil {
		s.W.changed()
	}
}

// shortSwarmBranch condenses "gotta/swarm-<id>-<member>" to "<member>" for
// compact pills while callers attach the full branch string as a tooltip.
func shortSwarmBranch(swarmID, branch string) string {
	b := strings.TrimSpace(branch)
	b = strings.TrimPrefix(b, "gotta/swarm-")
	if swarmID != "" {
		b = strings.TrimPrefix(b, swarmID+"-")
	}
	if i := strings.LastIndex(b, "/"); i >= 0 && i+1 < len(b) {
		b = b[i+1:]
	}
	return b
}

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

// OpenOverviewRichDemo populates Overview with realistic blocked, working,
// done, and error demo sessions so Needs You inbox states are visible.
func (w *Workspace) OpenOverviewRichDemo() {
	cwd := w.FocusedCWD()
	if cwd == "" {
		cwd = "."
	}
	now := time.Now()
	demos := []struct {
		label string
		snap  agentproto.Snapshot
	}{
		{
			label: "Claude · Auth Refactor",
			snap: agentproto.Snapshot{
				AgentID:   "claude",
				AgentName: "Claude Code",
				Protocol:  "claude-stream",
				TargetID:  "local",
				Cwd:       cwd,
				SessionID: "demo-ov-blocked",
				State:     agentproto.StateBlocked,
				Activity:  "Waiting approval: patch auth middleware",
				Entries: []agentproto.Entry{
					{
						ID:          "ov-ap-1",
						Kind:        agentproto.EntryApproval,
						Timestamp:   now.Add(-12 * time.Second),
						ApprovalID:  "ov-perm-1",
						ToolName:    "edit_file",
						Text:        "Update internal/auth/token.go to validate issuer claims?",
						RiskLevel:   agentproto.RiskHigh,
						Destructive: false,
						Command:     "edit internal/auth/token.go",
						DiffText:    "--- a/internal/auth/token.go\n+++ b/internal/auth/token.go\n@@ -42,3 +42,6 @@\n func Validate(tok string) error {\n+    if err := checkIssuer(tok); err != nil {\n+        return err\n+    }\n     return checkExpiry(tok)\n }",
						Options: []agentproto.ApprovalOption{
							{ID: "allow_once", Label: "Allow once", Kind: "allow_once"},
							{ID: "allow_always", Label: "Always allow", Kind: "allow_always"},
							{ID: "reject", Label: "Reject", Kind: "reject"},
						},
					},
				},
				PendingApproval: &agentproto.Entry{
					ID:         "ov-ap-1",
					Kind:       agentproto.EntryApproval,
					ApprovalID: "ov-perm-1",
					ToolName:   "edit_file",
					Text:       "Update internal/auth/token.go to validate issuer claims?",
					RiskLevel:  agentproto.RiskHigh,
				},
			},
		},
		{
			label: "Codex · Test Suite",
			snap: agentproto.Snapshot{
				AgentID:   "codex",
				AgentName: "Codex",
				Protocol:  "codex-rpc",
				TargetID:  "local",
				Cwd:       cwd,
				SessionID: "demo-ov-working",
				State:     agentproto.StateWorking,
				Activity:  "Running integration tests for session reconnect",
			},
		},
		{
			label: "Gemini · Docs Sync",
			snap: agentproto.Snapshot{
				AgentID:   "gemini",
				AgentName: "Gemini CLI",
				Protocol:  "acp",
				TargetID:  "local",
				Cwd:       cwd,
				SessionID: "demo-ov-done",
				State:     agentproto.StateDone,
				Activity:  "Updated architecture notes and verified links",
			},
		},
		{
			label: "Pi · Lint Fix",
			snap: agentproto.Snapshot{
				AgentID:   "pi",
				AgentName: "Pi",
				Protocol:  "pi-rpc",
				TargetID:  "local",
				Cwd:       cwd,
				SessionID: "demo-ov-error",
				State:     agentproto.StateError,
				Activity:  "Build failed: undefined symbol in parser.go",
				Err:       "exit status 1: undefined: parseHeader",
			},
		},
	}
	for _, d := range demos {
		sess := agentproto.NewDemoSession(d.snap)
		pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{
			TargetID: d.snap.TargetID,
			AgentID:  d.snap.AgentID,
			Cwd:      d.snap.Cwd,
			Label:    d.label,
		})
		w.pushTabIn(pane, d.label, w.curSpaceKey())
	}
	w.OpenOverviewPage()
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
	s.clearBanners()
}

func (s *SwarmPane) deleteSwarm(swarmID string) {
	w := s.W
	mgr := w.ensureSwarmMgr()
	go func() {
		err := mgr.DeleteSwarm(swarmID)
		w.post(func() {
			if err != nil {
				s.setErr(err.Error())
				return
			}
			if s.activeID == swarmID {
				s.activeID = ""
				s.diffFor = ""
				s.diffText = ""
				s.diffErr = ""
			}
			s.clearBanners()
		})
	}()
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
			w.post(func() {
				s.setErr(err.Error())
				w.say(err.Error())
			})
		}
	}()
}

func (s *SwarmPane) postBoardSubmit(swarmID string) {
	txt := strings.TrimSpace(s.postInput)
	if txt == "" {
		return
	}
	mgr := s.W.ensureSwarmMgr()
	if err := mgr.PostMessage(swarmID, "user", "", txt); err != nil {
		s.setErr(err.Error())
		return
	}
	s.postInput = ""
	s.clearBanners()
}

func (s *SwarmPane) stopMember(swarmID string, mb swarm.MemberSnapshot) {
	w := s.W
	mgr := w.ensureSwarmMgr()
	go func() {
		if err := mgr.StopMember(swarmID, mb.ID); err != nil {
			w.post(func() { s.setErr(err.Error()) })
		} else {
			w.post(func() { w.changed() })
		}
	}()
}

func (s *SwarmPane) retryMember(swarmID string, mb swarm.MemberSnapshot) {
	w := s.W
	mgr := w.ensureSwarmMgr()
	go func() {
		if err := mgr.RetryMember(swarmID, mb.ID); err != nil {
			w.post(func() { s.setErr(err.Error()) })
		} else {
			w.post(func() { w.changed() })
		}
	}()
}

func (s *SwarmPane) diffMember(swarmID string, mb swarm.MemberSnapshot) {
	w := s.W
	mgr := w.ensureSwarmMgr()
	s.diffFor = mb.ID
	s.diffBranch = mb.WorktreeBranch
	s.diffText = ""
	s.diffErr = ""
	s.diffLoading = true
	w.changed()
	go func() {
		diff, err := mgr.DiffMember(swarmID, mb.ID)
		w.post(func() {
			if s.diffFor != mb.ID {
				return
			}
			s.diffLoading = false
			if err != nil {
				s.diffErr = err.Error()
				s.setErr(err.Error())
				return
			}
			s.diffText = diff
			w.changed()
		})
	}()
}

func (s *SwarmPane) mergeMember(swarmID string, mb swarm.MemberSnapshot) {
	w := s.W
	mgr := w.ensureSwarmMgr()
	go func() {
		out, err := mgr.MergeMember(swarmID, mb.ID)
		w.post(func() {
			if err != nil {
				s.setErr(err.Error())
				return
			}
			msg := i18n.T("gotta.swarm.merge_ok")
			if strings.TrimSpace(out) != "" {
				msg += " · @" + mb.Name
			}
			s.setOK(msg)
		})
	}()
}

func (s *SwarmPane) cleanupMember(swarmID string, mb swarm.MemberSnapshot) {
	w := s.W
	mgr := w.ensureSwarmMgr()
	go func() {
		err := mgr.CleanupWorktree(swarmID, mb.ID)
		w.post(func() {
			if err != nil {
				s.setErr(err.Error())
				return
			}
			if s.diffFor == mb.ID {
				s.diffFor = ""
				s.diffText = ""
				s.diffErr = ""
			}
			s.setOK(i18n.T("gotta.swarm.cleanup_ok") + " · @" + mb.Name)
		})
	}()
}

func openSwarmWorkerSession(w *Workspace, swarmID string, mb swarm.MemberSnapshot) {
	if w == nil {
		return
	}
	mgr := w.ensureSwarmMgr()
	sess := mgr.MemberSession(swarmID, mb.Name)
	if sess == nil {
		return
	}
	// Focus existing pane if already mounted.
	for ti, tb := range w.Tabs {
		if tb == nil {
			continue
		}
		for _, l := range tb.Leaves() {
			if ap, ok := l.Leaf.(*AgentSessionPane); ok && ap.Sess == sess {
				tb.Focused = l
				w.Activate(ti)
				return
			}
		}
	}
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{
		TargetID: mb.TargetID,
		AgentID:  mb.AgentID,
		Cwd:      mb.Cwd,
		Label:    fmt.Sprintf("@%s · %s", mb.Name, mb.AgentName),
	})
	w.pushTabIn(pane, pane.CustomLabel, w.curSpaceKey())
}

func (s *SwarmPane) openWorkerSession(swarmID string, mb swarm.MemberSnapshot) {
	openSwarmWorkerSession(s.W, swarmID, mb)
}

func (s *SwarmPane) renderBanner(c *ui.Context, u *ui.Theme) {
	if s.bannerErr == "" && s.bannerOK == "" {
		ui.Box(c).Size(0, 0)
		return
	}
	isErr := s.bannerErr != ""
	txt := s.bannerOK
	bg := theme.DiffAddBg(u)
	fg := theme.DiffAddFg(u)
	if isErr {
		txt = s.bannerErr
		bg = theme.RiskDestructiveBg(u)
		fg = theme.RiskDestructiveFg(u)
	}
	ui.Row(c).FillWidth().Padding(8, 12).Gap(8).Radius(8).
		Background(bg).Border(1, fg.Alpha(0.35)).AlignItems(ui.Center).Children(func() {
		ui.Text(c, txt).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(fg).Grow(1).MinWidth(0).Wrap()
		xBtn := ui.Row(c).Size(20, 20).Radius(5).Justify(ui.Center).AlignItems(ui.Center).
			Cursor(ui.CursorPointer).Shrink(0)
		if xBtn.Hovered() {
			xBtn = xBtn.Background(fg.Alpha(0.12))
		}
		xBtn.OnClick(func() { s.clearBanners() }).Children(func() {
			ui.Icon(c, icons.Close).Size(11, 11).TextColor(fg)
		})
	})
}

func renderDiffLines(c *ui.Context, u *ui.Theme, diff string) {
	lines := strings.Split(strings.ReplaceAll(diff, "\r\n", "\n"), "\n")
	ui.Column(c).FillWidth().Gap(1).Children(func() {
		for _, line := range lines {
			bg := ui.Transparent
			fg := u.Text
			switch {
			case strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "---") || strings.HasPrefix(line, "diff ") || strings.HasPrefix(line, "index "):
				fg = u.TextMuted
			case strings.HasPrefix(line, "@@"):
				fg = theme.BadgeTeal(u)
				bg = theme.BadgeTeal(u).Alpha(0.08)
			case strings.HasPrefix(line, "+"):
				bg = theme.DiffAddBg(u)
				fg = theme.DiffAddFg(u)
			case strings.HasPrefix(line, "-"):
				bg = theme.DiffDelBg(u)
				fg = theme.DiffDelFg(u)
			}
			ui.Row(c).FillWidth().Padding(1, 8).Background(bg).Children(func() {
				ui.Text(c, line).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
					TextColor(fg).SingleLine()
			})
		}
	})
}

// View renders the Swarm orchestrator page in Delta's calm minimalist style.
func (s *SwarmPane) View(c *ui.Context) ui.Element {
	u := c.Theme()
	mgr := s.W.ensureSwarmMgr()
	snaps := mgr.ListSnapshots()
	cur := s.currentSwarm(snaps)

	return ui.Scroll(c).TrackScroll(&s.scroll).Fill().Background(theme.PaneCardBg(u)).Children(func() {
		ui.Column(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Column(c).FillWidth().MaxWidth(960).Padding(22, 28, 30, 28).Gap(16).Children(func() {
				// Top Header
				ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
						ui.Text(c, i18n.T("gotta.swarm.title")).FontSize(fonts.Scale(fonts.SizeTitle)).
							FontWeight(600).TextColor(u.Text).SingleLine()
						ui.Text(c, i18n.T("gotta.swarm.subtitle")).FontSize(fonts.Scale(fonts.SizeCaption)).
							TextColor(u.TextMuted).Wrap()
					})
					newBtn := ui.Row(c).Height(30).Padding(0, 12).Gap(6).Radius(7).
						Background(u.Accent).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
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

				// Inline error/success banner
				s.renderBanner(c, u)

				// Create Swarm form
				if s.showCreate || len(snaps) == 0 {
					ui.Column(c).FillWidth().Padding(14, 16).Gap(10).Radius(10).
						Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
						ui.TextInput(c, &s.goalInput).FillWidth().Height(32).FontSize(fonts.Scale(fonts.SizeItem)).
							Placeholder(i18n.T("gotta.swarm.goal_hint")).Padding(0, 10).Radius(7).
							Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
							OnSubmit(func() { s.createSwarmSubmit() })
						ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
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
							if len(snaps) > 0 {
								cancelBtn := ui.Row(c).Height(28).Padding(0, 11).Radius(7).
									Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
									AlignItems(ui.Center).Cursor(ui.CursorPointer)
								if cancelBtn.Hovered() {
									cancelBtn = cancelBtn.Background(theme.PillHover(u))
								}
								cancelBtn.OnClick(func() {
									s.showCreate = false
									s.goalInput = ""
									s.W.changed()
								}).Children(func() {
									ui.Text(c, i18n.T("gotta.swarm.cancel")).FontSize(fonts.Scale(fonts.SizeBadge)).
										TextColor(u.TextMuted).SingleLine()
								})
							} else {
								ui.Box(c).Size(0, 0)
							}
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
							pill := ui.Row(c).Key("swtab:"+sn.ID).Height(26).Padding(0, 10).Gap(6).Radius(6).
								Background(bg).Border(1, bd).AlignItems(ui.Center).Cursor(ui.CursorPointer)
							pill.OnClick(func() {
								s.activeID = sn.ID
								s.diffFor = ""
								s.diffText = ""
								s.diffErr = ""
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

				// Active Swarm Summary & Spawn / Delete Actions
				ui.Row(c).FillWidth().Padding(12, 16).Gap(10).Radius(10).
					Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).AlignItems(ui.Center).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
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
						AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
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
					delBtn := ui.Row(c).Height(28).Padding(0, 10).Gap(5).Radius(7).
						Background(theme.InputBg(u)).Border(1, theme.StatusError(u).Alpha(0.35)).
						AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
					if delBtn.Hovered() {
						delBtn = delBtn.Background(theme.RiskDestructiveBg(u))
					}
					delBtn.OnClick(func() { s.deleteSwarm(cur.ID) }).Children(func() {
						ui.Icon(c, icons.Trash).Size(12, 12).TextColor(theme.StatusError(u))
						ui.Text(c, i18n.T("gotta.swarm.delete")).FontSize(fonts.Scale(fonts.SizeBadge)).
							TextColor(theme.StatusError(u)).SingleLine()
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

				// Inline Worktree Diff Panel
				if s.diffFor != "" {
					s.renderDiffCard(c, u, cur.ID)
				} else {
					ui.Box(c).Size(0, 0)
				}

				// Shared Message Board + @mention Composer
				ui.Column(c).FillWidth().Gap(8).Children(func() {
					ui.Text(c, i18n.T("gotta.swarm.board")).FontSize(fonts.Scale(fonts.SizeBadge)).
						FontWeight(600).TextColor(u.TextMuted).SingleLine()
					ui.Column(c).FillWidth().Padding(10, 14).Gap(8).Radius(10).
						Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
						for i := range cur.Messages {
							msg := cur.Messages[i]
							ui.Row(c).Key("msg:" + msg.ID).FillWidth().Gap(8).AlignItems(ui.Start).Children(func() {
								fromCol := u.Accent
								if msg.Kind == "error" {
									fromCol = theme.StatusError(u)
								}
								ui.Text(c, "@"+msg.From).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
									TextColor(fromCol).MinWidth(74).SingleLine().Shrink(0)
								ui.Text(c, stripInlineBackticks(msg.Body)).FontSize(fonts.Scale(fonts.SizeCaption)).
									TextColor(u.Text).Grow(1).MinWidth(0).Wrap()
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
								Background(u.Accent).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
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

func (s *SwarmPane) renderDiffCard(c *ui.Context, u *ui.Theme, swarmID string) {
	label := i18n.T("gotta.swarm.diff")
	if s.diffBranch != "" {
		label += " · " + shortSwarmBranch(swarmID, s.diffBranch)
	}
	ui.Column(c).FillWidth().Radius(10).Background(theme.ComposerBg(u)).
		Border(1, theme.CardBorder(u)).Clip().Children(func() {
		ui.Row(c).FillWidth().Padding(8, 12).Gap(8).AlignItems(ui.Center).
			Background(theme.InputBg(u)).Children(func() {
			ui.Icon(c, icons.GitBranch).Size(12, 12).TextColor(theme.BadgeTeal(u)).Shrink(0)
			ui.Text(c, label).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
				TextColor(u.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").
				Tooltip(s.diffBranch)
			closeBtn := ui.Row(c).Size(20, 20).Radius(5).Justify(ui.Center).AlignItems(ui.Center).
				Cursor(ui.CursorPointer).Shrink(0)
			if closeBtn.Hovered() {
				closeBtn = closeBtn.Background(theme.PillHover(u))
			}
			closeBtn.OnClick(func() {
				s.diffFor = ""
				s.diffText = ""
				s.diffErr = ""
				s.W.changed()
			}).Children(func() {
				ui.Icon(c, icons.Close).Size(11, 11).TextColor(u.TextMuted)
			})
		})
		ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))
		switch {
		case s.diffLoading:
			ui.Row(c).Padding(12, 14).Children(func() {
				ui.Text(c, i18n.T("gotta.mcp.testing")).FontSize(fonts.Scale(fonts.SizeCaption)).
					TextColor(u.TextMuted)
			})
		case s.diffErr != "":
			ui.Row(c).Padding(12, 14).Children(func() {
				ui.Text(c, s.diffErr).FontSize(fonts.Scale(fonts.SizeCaption)).
					TextColor(theme.StatusError(u)).Wrap()
			})
		case strings.TrimSpace(s.diffText) == "":
			ui.Row(c).Padding(12, 14).Children(func() {
				ui.Text(c, "—").FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted)
			})
		default:
			ui.ScrollBoth(c).TrackScroll(&s.diffScroll).FillWidth().MaxHeight(260).Padding(6, 0).Children(func() {
				renderDiffLines(c, u, s.diffText)
			})
		}
	})
}

func (s *SwarmPane) renderSpawnForm(c *ui.Context, u *ui.Theme, swarmID string) {
	ui.Column(c).FillWidth().Padding(12, 14).Gap(8).Radius(10).
		Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			agBtn := ui.Row(c).Height(30).Padding(0, 10).Gap(6).Radius(7).
				Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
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
			ui.TextInput(c, &s.spawnName).Width(140).Height(30).FontSize(fonts.Scale(fonts.SizeCaption)).
				Placeholder(i18n.T("gotta.swarm.name_placeholder")).Padding(0, 8).Radius(7).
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
			cancelBtn := ui.Row(c).Height(30).Padding(0, 11).Radius(7).
				Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
			if cancelBtn.Hovered() {
				cancelBtn = cancelBtn.Background(theme.PillHover(u))
			}
			cancelBtn.OnClick(func() {
				s.showSpawn = false
				s.W.changed()
			}).Children(func() {
				ui.Text(c, i18n.T("gotta.swarm.cancel")).FontSize(fonts.Scale(fonts.SizeBadge)).
					TextColor(u.TextMuted).SingleLine()
			})
			okBtn := ui.Row(c).Height(30).Padding(0, 12).Radius(7).Background(u.Accent).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
			okBtn.OnClick(func() { s.spawnWorkerSubmit(swarmID) }).Children(func() {
				ui.Text(c, i18n.T("gotta.swarm.spawn")).FontSize(fonts.Scale(fonts.SizeBadge)).
					FontWeight(600).TextColor(u.AccentText).SingleLine()
			})
		})
	})
}

func smallActionPill(c *ui.Context, u *ui.Theme, label string, danger bool, onClick func()) {
	bg := theme.InputBg(u)
	bd := theme.CardBorder(u)
	fg := u.Text
	if danger {
		bg = theme.RiskDestructiveBg(u)
		bd = theme.StatusError(u).Alpha(0.4)
		fg = theme.RiskDestructiveFg(u)
	}
	btn := ui.Row(c).Height(24).Padding(0, 8).Radius(6).
		Background(bg).Border(1, bd).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
	if btn.Hovered() {
		if danger {
			btn = btn.Background(theme.StatusError(u).Alpha(0.22))
		} else {
			btn = btn.Background(theme.PillHover(u))
		}
	}
	btn.OnClick(onClick).Children(func() {
		ui.Text(c, label).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(fg).SingleLine()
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
	hasWT := mb.WorktreeBranch != "" || mb.WorktreePath != ""
	shortBr := shortSwarmBranch(swarmID, mb.WorktreeBranch)

	ui.Column(c).Key("mb:"+mb.ID).FillWidth().Padding(10, 14).Gap(8).Radius(9).
		Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.ForAgent(mb.AgentID)).Size(16, 16).TextColor(brandCol).Shrink(0)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "@"+mb.Name).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(600).
						TextColor(u.Text).SingleLine().Shrink(0)
					ui.Text(c, mb.Role+" · "+mb.AgentName).FontSize(fonts.Scale(fonts.SizeBadge)).
						TextColor(u.TextMuted).Grow(1).MinWidth(40).SingleLine().Ellipsis("…")
					if mb.WorktreeBranch != "" {
						ui.Row(c).Height(18).Padding(0, 6).Gap(4).Radius(4).
							Background(theme.BadgeTeal(u).Alpha(0.12)).AlignItems(ui.Center).
							Shrink(0).Tooltip(mb.WorktreeBranch).Children(func() {
							ui.Icon(c, icons.GitBranch).Size(10, 10).TextColor(theme.BadgeTeal(u))
							ui.Text(c, shortBr).FontSize(fonts.Scale(fonts.SizeBadge)).
								TextColor(theme.BadgeTeal(u)).MaxWidth(120).SingleLine().Ellipsis("…")
						})
					}
				})
				msg := mb.Activity
				if msg == "" {
					msg = mb.Brief
				}
				if msg != "" {
					ui.Text(c, stripInlineBackticks(msg)).FontSize(fonts.Scale(fonts.SizeCaption)).
						TextColor(u.TextMuted).SingleLine().Ellipsis("…")
				}
			})
			renderStatusDot(c, u, st)
			ui.Text(c, agentStateLabel(st)).FontSize(fonts.Scale(fonts.SizeBadge)).
				TextColor(u.TextMuted).SingleLine().Shrink(0)
		})

		// Action bar: inspect, worktree diff/merge/cleanup, retry, stop.
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			smallActionPill(c, u, i18n.T("gotta.swarm.open_chat"), false, func() {
				s.openWorkerSession(swarmID, mb)
			})
			if hasWT {
				smallActionPill(c, u, i18n.T("gotta.swarm.diff"), false, func() {
					s.diffMember(swarmID, mb)
				})
				smallActionPill(c, u, i18n.T("gotta.swarm.merge"), false, func() {
					s.mergeMember(swarmID, mb)
				})
				smallActionPill(c, u, i18n.T("gotta.swarm.cleanup"), false, func() {
					s.cleanupMember(swarmID, mb)
				})
			} else {
				ui.Box(c).Size(0, 0)
			}
			ui.Spacer(c)
			if st == "done" || st == "error" || st == "idle" {
				smallActionPill(c, u, i18n.T("gotta.swarm.retry"), false, func() {
					s.retryMember(swarmID, mb)
				})
			} else {
				ui.Box(c).Size(0, 0)
			}
			if st == "working" || st == "blocked" {
				smallActionPill(c, u, i18n.T("gotta.swarm.stop"), true, func() {
					s.stopMember(swarmID, mb)
				})
			} else {
				ui.Box(c).Size(0, 0)
			}
		})
	})
}

// renderSwarmDrawer renders a compact live scrollable Swarm summary inside the right Inspector Drawer.
func (w *Workspace) renderSwarmDrawer(c *ui.Context, u *ui.Theme) {
	mgr := w.ensureSwarmMgr()
	snaps := mgr.ListSnapshots()
	ui.Scroll(c).Fill().Children(func() {
		ui.Column(c).FillWidth().Padding(10, 12).Gap(10).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				ui.Text(c, fmt.Sprintf("%s (%d)", i18n.T("gotta.inspector.swarm"), len(snaps))).
					FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).TextColor(u.TextMuted).Grow(1).SingleLine()
				fullBtn := ui.Row(c).Height(24).Padding(0, 8).Radius(6).
					Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
					AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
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
				row := ui.Row(c).Key("drwmb:"+mb.ID).FillWidth().Padding(6, 8).Gap(6).Radius(7).
					Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).
					AlignItems(ui.Center).Cursor(ui.CursorPointer)
				if row.Hovered() {
					row = row.Background(theme.PillHover(u))
				}
				row.OnClick(func() {
					if mgr.MemberSession(sn.ID, mb.Name) != nil {
						openSwarmWorkerSession(w, sn.ID, mb)
					} else {
						w.OpenSwarmPage()
					}
				}).Children(func() {
					ui.Icon(c, icons.ForAgent(mb.AgentID)).Size(13, 13).TextColor(agentBrandColor(u, mb.AgentID)).Shrink(0)
					ui.Text(c, "@"+mb.Name).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
						TextColor(u.Text).SingleLine().Shrink(0)
					ui.Text(c, stripInlineBackticks(mb.Activity)).FontSize(fonts.Scale(fonts.SizeBadge)).
						TextColor(u.TextMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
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
				ui.Text(c, fmt.Sprintf("@%s: %s", m.From, stripInlineBackticks(m.Body))).
					FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).Wrap()
			}
		})
	})
}
