package workspace

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcli"
	"gotta/internal/agentproto"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/theme"
)

const (
	ovFilterAll       = ""
	ovFilterAttention = "attention"
	ovFilterRunning   = "running"
	ovFilterDone      = "done"
	ovFilterErrors    = "errors"
)

// OverviewPane renders Kettu's centralized live dashboard: blocked agents
// needing user attention, active workspace sessions, and persistent background
// daemon sessions across local/WSL/SSH hosts.
type OverviewPane struct {
	W               *Workspace
	filter          string
	query           string
	selectedIdx     int
	approvalErr     string
	approvalSending map[string]bool
	scroll          ui.ScrollState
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

func overviewMatch(q string, parts ...string) bool {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return true
	}
	for _, word := range strings.Fields(q) {
		hit := false
		for _, p := range parts {
			if strings.Contains(strings.ToLower(p), word) {
				hit = true
				break
			}
		}
		if !hit {
			return false
		}
	}
	return true
}

func agentIDForEntry(w *Workspace, e navAgentEntry) string {
	if e.node != nil {
		if ap, ok := e.node.Leaf.(*AgentSessionPane); ok && ap.AgentID != "" {
			return ap.AgentID
		}
		if w != nil && w.paneTold != nil {
			if ps, ok := w.paneTold[e.node]; ok && strings.TrimSpace(ps.App) != "" {
				return strings.ToLower(strings.TrimSpace(ps.App))
			}
		}
	}
	if pre, ok := agentcli.FindPreset(strings.ToLower(strings.TrimSpace(e.name))); ok {
		return pre.ID
	}
	return strings.ToLower(strings.TrimSpace(e.name))
}

func entryApprovalInfo(e navAgentEntry) (*AgentSessionPane, *agentproto.Entry) {
	if e.node == nil {
		return nil, nil
	}
	ap, ok := e.node.Leaf.(*AgentSessionPane)
	if !ok || ap.Sess == nil {
		return nil, nil
	}
	snap := ap.Sess.Snapshot()
	if snap.PendingApproval == nil || snap.PendingApproval.Resolved {
		return nil, nil
	}
	return ap, snap.PendingApproval
}

func (o *OverviewPane) stateMatchesFilter(state string) bool {
	switch o.filter {
	case ovFilterAttention:
		return state == "blocked"
	case ovFilterRunning:
		return state == "working" || state == "running"
	case ovFilterDone:
		return state == "done" || state == "idle"
	case ovFilterErrors:
		return state == "error"
	default:
		return true
	}
}

func (o *OverviewPane) respondApproval(ap *AgentSessionPane, pa *agentproto.Entry, allow bool) {
	if ap == nil || ap.Sess == nil || pa == nil || pa.ApprovalID == "" {
		return
	}
	if o.approvalSending == nil {
		o.approvalSending = map[string]bool{}
	}
	if o.approvalSending[pa.ApprovalID] {
		return
	}
	optID := "reject"
	optLabel := i18n.T("gotta.overview.deny")
	if allow {
		optID = "allow_once"
		optLabel = i18n.T("gotta.overview.approve")
		for _, opt := range pa.Options {
			if opt.Kind == "allow_once" {
				optID = opt.ID
				if opt.Label != "" {
					optLabel = opt.Label
				}
				break
			}
		}
	} else {
		for _, opt := range pa.Options {
			if opt.Kind == "reject" {
				optID = opt.ID
				if opt.Label != "" {
					optLabel = opt.Label
				}
				break
			}
		}
	}
	o.approvalSending[pa.ApprovalID] = true
	o.approvalErr = ""
	w := o.W
	if w != nil {
		w.changed()
	}
	approvalID := pa.ApprovalID
	go func() {
		err := ap.Sess.RespondApproval(approvalID, optID, optLabel, allow)
		if w != nil {
			w.post(func() {
				delete(o.approvalSending, approvalID)
				if err != nil {
					o.approvalErr = err.Error()
				}
				w.changed()
			})
		}
	}()
}

// View renders the Kettu Overview dashboard.
func (o *OverviewPane) View(c *ui.Context) ui.Element {
	u := c.Theme()
	w := o.W
	entries := w.navAgentEntries()
	var blocked []navAgentEntry
	workingCnt, doneCnt, errCnt := 0, 0, 0
	for _, e := range entries {
		switch e.state {
		case "blocked":
			blocked = append(blocked, e)
		case "working", "running":
			workingCnt++
		case "done", "idle":
			doneCnt++
		case "error":
			errCnt++
		}
	}

	_, projects := w.sidebarProjects("")
	var activeSess []sidebarSession
	var bgSess []sidebarSession
	for _, p := range projects {
		activeSess = append(activeSess, p.sessions...)
		bgSess = append(bgSess, p.background...)
	}

	// Build filtered views
	var visBlocked []navAgentEntry
	if o.filter == ovFilterAll || o.filter == ovFilterAttention {
		for _, e := range blocked {
			if overviewMatch(o.query, e.name, e.state, e.msg, e.where) {
				visBlocked = append(visBlocked, e)
			}
		}
	}
	var visActive []sidebarSession
	for _, s := range activeSess {
		if !o.stateMatchesFilter(s.state) {
			continue
		}
		targetID, dir := w.leafTargetAndDir(s.node)
		if overviewMatch(o.query, s.title, s.agentID, s.state, targetID, dir) {
			visActive = append(visActive, s)
		}
	}
	var visBg []sidebarSession
	for _, bg := range bgSess {
		matchFilter := false
		if o.filter == ovFilterAll {
			matchFilter = true
		} else if bg.state != "" {
			matchFilter = o.stateMatchesFilter(bg.state)
		} else if o.filter == ovFilterRunning {
			matchFilter = true
		}
		if !matchFilter {
			continue
		}
		cwd := ""
		if bg.daemonAgent != nil {
			cwd = bg.daemonAgent.Cwd
		} else if bg.daemonPane != nil {
			cwd = bg.daemonPane.Cwd
		}
		if overviewMatch(o.query, bg.title, bg.agentID, bg.daemonHost, cwd) {
			visBg = append(visBg, bg)
		}
	}

	// Build linear keyboard navigation list
	type ovTarget struct {
		tabIdx  int
		node    *PaneNode
		bgHost  string
		bgPane  string
		bgAgent string
	}
	var navTargets []ovTarget
	for _, e := range visBlocked {
		ti := -1
		if e.tab != nil {
			ti = indexOf(w.Tabs, e.tab)
		}
		navTargets = append(navTargets, ovTarget{tabIdx: ti, node: e.node, bgHost: e.daemonHost, bgPane: e.daemonPaneID, bgAgent: e.daemonAgentID})
	}
	for _, s := range visActive {
		navTargets = append(navTargets, ovTarget{tabIdx: s.tabIdx, node: s.node})
	}
	for _, bg := range visBg {
		pid := ""
		aid := ""
		if bg.daemonAgent != nil {
			aid = bg.daemonAgent.ID
		} else if bg.daemonPane != nil {
			pid = bg.daemonPane.ID
		}
		navTargets = append(navTargets, ovTarget{tabIdx: -1, bgHost: bg.daemonHost, bgPane: pid, bgAgent: aid})
	}

	selIdx := o.selectedIdx
	if selIdx >= len(navTargets) {
		selIdx = max(len(navTargets)-1, 0)
	}
	activateTarget := func(tgt ovTarget) {
		if tgt.tabIdx >= 0 && tgt.tabIdx < len(w.Tabs) {
			if tgt.node != nil && w.Tabs[tgt.tabIdx] != nil {
				w.Tabs[tgt.tabIdx].Focused = tgt.node
			}
			w.Activate(tgt.tabIdx)
			return
		}
		if tgt.bgHost != "" && tgt.bgAgent != "" {
			w.ReattachBackgroundAgent(tgt.bgHost, tgt.bgAgent)
			return
		}
		if tgt.bgHost != "" && tgt.bgPane != "" {
			w.ReattachBackgroundPane(tgt.bgHost, tgt.bgPane)
		}
	}

	root := ui.Scroll(c).TrackScroll(&o.scroll).Fill().Background(theme.PaneCardBg(u)).Focusable().
		HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind != ui.InputKeyDown || ev.Mods != 0 {
				return false
			}
			switch ev.Key {
			case ui.KeyEscape:
				if o.query != "" || o.filter != ovFilterAll {
					o.query = ""
					o.filter = ovFilterAll
					o.selectedIdx = 0
					w.changed()
					return true
				}
			case ui.KeyDown:
				if len(navTargets) > 0 {
					o.selectedIdx = min(o.selectedIdx+1, len(navTargets)-1)
					w.changed()
					return true
				}
			case ui.KeyUp:
				if len(navTargets) > 0 {
					o.selectedIdx = max(o.selectedIdx-1, 0)
					w.changed()
					return true
				}
			case ui.KeyEnter:
				if len(navTargets) > 0 && selIdx >= 0 && selIdx < len(navTargets) {
					activateTarget(navTargets[selIdx])
					return true
				}
			}
			return false
		})

	return root.Children(func() {
		ui.Column(c).FillWidth().Padding(24, 28, 32, 28).Gap(18).Children(func() {
			// Header
			ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(4).Children(func() {
					ui.Text(c, i18n.T("gotta.overview.title")).FontSize(fonts.Scale(fonts.SizeTitle)).
						FontWeight(600).TextColor(u.Text).SingleLine()
					ui.Text(c, i18n.T("gotta.overview.subtitle")).FontSize(fonts.Scale(fonts.SizeCaption)).
						TextColor(u.TextMuted).Wrap()
				})
				newBtn := ui.Row(c).Height(32).Padding(0, 12).Gap(6).Radius(theme.CurrentStyle().ControlRadius).Background(u.Accent).
					AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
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
				hubBtn := ui.Row(c).Height(32).Padding(0, 12).Gap(6).Radius(theme.CurrentStyle().ControlRadius).
					Background(theme.InputBg(u)).Border(theme.CurrentStyle().ControlBorderW, theme.CardBorder(u)).
					AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
				if hubBtn.Hovered() {
					hubBtn = hubBtn.Background(theme.PillHover(u))
				}
				hubBtn.OnClick(func() {
					w.OpenMachinesSettings("")
				}).Children(func() {
					ui.Icon(c, icons.Monitor).Size(13, 13).TextColor(u.TextMuted)
					ui.Text(c, i18n.T("gotta.env.sidebar_hub")).FontSize(fonts.Scale(fonts.SizeCaption)).
						TextColor(u.Text).SingleLine()
				})
			})

			// Clickable KPI Filter Cards
			ui.Row(c).FillWidth().Gap(10).Children(func() {
				filterCard := func(filterID, title string, count int, sub string, col ui.Color) {
					active := o.filter == filterID
					bg := theme.ComposerBg(u)
					bd := theme.CardBorder(u)
					if active {
						bg = theme.PillActive(u)
						bd = u.Accent
					}
					st := theme.CurrentStyle()
					card := ui.Column(c).Grow(1).Shrink(1).MinWidth(96).Radius(st.CardRadius).
						Background(bg).Padding(11, 14).Gap(5).Cursor(ui.CursorPointer)
					if active {
						card = card.Border(1.5, bd)
					} else if st.CardBorderWidth > 0 {
						card = card.Border(st.CardBorderWidth, bd)
					}
					if a := cardShadowAlpha(u, st); a > 0 {
						card = card.Shadow(0, 2, 8, 0, ui.RGBA(0, 0, 0, a*0.65))
					}
					if !active && card.Hovered() {
						card = card.Background(theme.PillHover(u))
					}
					card.OnClick(func() {
						if o.filter == filterID && filterID != ovFilterAll {
							o.filter = ovFilterAll
						} else {
							o.filter = filterID
						}
						o.selectedIdx = 0
						w.changed()
					}).Children(func() {
						ui.Text(c, title).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine()
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, fmt.Sprintf("%d", count)).FontSize(fonts.Scale(fonts.SizeTitle)).
								FontWeight(600).TextColor(col).SingleLine()
							if sub != "" {
								ui.Text(c, sub).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine()
							}
						})
					})
				}
				blkCol := u.Text
				if len(blocked) > 0 {
					blkCol = theme.StatusBlocked(u)
				}
				errCol := u.Text
				if errCnt > 0 {
					errCol = theme.StatusError(u)
				}
				filterCard(ovFilterAll, i18n.T("gotta.overview.filter_all"), len(activeSess)+len(bgSess), "", u.Text)
				filterCard(ovFilterAttention, i18n.T("gotta.overview.blocked"), len(blocked), "", blkCol)
				filterCard(ovFilterRunning, i18n.T("gotta.overview.working"), workingCnt, "", theme.StatusWorking(u))
				filterCard(ovFilterDone, i18n.T("gotta.overview.filter_done"), doneCnt, "", theme.StatusDone(u))
				filterCard(ovFilterErrors, i18n.T("gotta.overview.filter_errors"), errCnt, "", errCol)
			})

			// Search / filter bar + quick filter pills
			ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Row(c).Grow(1).Shrink(1).MinWidth(160).Height(32).Padding(0, 10).Gap(8).Radius(8).
					Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, icons.Search).Size(13, 13).TextColor(u.TextMuted).Shrink(0)
					ui.TextInput(c, &o.query).Grow(1).Height(26).FontSize(fonts.Scale(fonts.SizeCaption)).
						Placeholder(i18n.T("gotta.overview.search_placeholder")).
						Background(ui.Transparent).Border(0, ui.Transparent).
						OnTextKey(func(k ui.TextKey) bool {
							if k.Key == ui.KeyEscape && k.Mods == 0 {
								o.query = ""
								w.changed()
								return true
							}
							return false
						})
				})
				if o.query != "" || o.filter != ovFilterAll {
					clr := ui.Row(c).Height(28).Padding(0, 10).Radius(7).
						Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
						AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
					if clr.Hovered() {
						clr = clr.Background(theme.PillHover(u))
					}
					clr.OnClick(func() {
						o.query = ""
						o.filter = ovFilterAll
						o.selectedIdx = 0
						w.changed()
					}).Children(func() {
						ui.Text(c, i18n.T("gotta.overview.filter_all")).FontSize(fonts.Scale(fonts.SizeBadge)).
							TextColor(u.TextMuted).SingleLine()
					})
				} else {
					ui.Box(c).Size(0, 0)
				}
			})

			if o.approvalErr != "" {
				ui.Row(c).FillWidth().Padding(8, 12).Radius(8).
					Background(theme.RiskDestructiveBg(u)).Children(func() {
					ui.Text(c, o.approvalErr).FontSize(fonts.Scale(fonts.SizeCaption)).
						TextColor(theme.RiskDestructiveFg(u)).Wrap()
				})
			}

			rowCursor := 0

			// Blocked / Needs Attention
			if len(visBlocked) > 0 {
				ui.Column(c).FillWidth().Gap(8).Children(func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Box(c).Size(8, 8).Radius(4).Background(theme.StatusBlocked(u))
						ui.Text(c, i18n.T("gotta.overview.attention")).FontSize(fonts.Scale(fonts.SizeItem)).
							FontWeight(600).TextColor(u.Text).SingleLine()
					})
					for _, e := range visBlocked {
						e := e
						isSel := rowCursor == selIdx && len(navTargets) > 1
						rowCursor++
						ap, pa := entryApprovalInfo(e)
						bd := theme.StatusBlocked(u).Alpha(0.45)
						if isSel {
							bd = u.Accent
						}
						ui.Row(c).FillWidth().Radius(10).Background(theme.ComposerBg(u)).
							Border(1, bd).Padding(12, 14).Gap(10).AlignItems(ui.Center).Children(func() {
							ui.Icon(c, icons.ForAgent(agentIDForEntry(w, e))).Size(18, 18).TextColor(theme.StatusBlocked(u)).Shrink(0)
							ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(3).Children(func() {
								ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
									lbl := e.name
									if e.tab != nil && strings.TrimSpace(e.tab.Title()) != "" && !strings.EqualFold(e.tab.Title(), e.name) {
										lbl += " · " + e.tab.Title()
									}
									ui.Text(c, lbl).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(600).
										TextColor(u.Text).SingleLine().Ellipsis("…")
									if e.where != "" {
										ui.Row(c).Padding(1, 6).Radius(4).Background(theme.HostBadgeBg(u)).Shrink(0).Children(func() {
											ui.Text(c, e.where).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(theme.HostBadgeFg(u)).SingleLine()
										})
									}
									if pa != nil && pa.RiskLevel != "" {
										rBg := theme.RiskCautionBg(u)
										rFg := theme.RiskCautionFg(u)
										rTxt := i18n.T("gotta.agent.risk_medium")
										switch pa.RiskLevel {
										case agentproto.RiskDestructive:
											rBg = theme.RiskDestructiveBg(u)
											rFg = theme.RiskDestructiveFg(u)
											rTxt = i18n.T("gotta.agent.risk_destructive")
										case agentproto.RiskHigh:
											rBg = theme.RiskDestructiveBg(u)
											rFg = theme.RiskDestructiveFg(u)
											rTxt = i18n.T("gotta.agent.risk_high")
										case agentproto.RiskLow:
											rBg = theme.PillActive(u)
											rFg = theme.StatusDone(u)
											rTxt = i18n.T("gotta.agent.risk_low")
										}
										ui.Row(c).Padding(1, 6).Radius(4).Background(rBg).Shrink(0).Children(func() {
											ui.Text(c, rTxt).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).TextColor(rFg).SingleLine()
										})
									}
								})
								if e.msg != "" {
									ui.Text(c, e.msg).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted).
										SingleLine().Ellipsis("…")
								}
							})
							// Inline Approve / Deny buttons for structured agent approval cards
							if ap != nil && pa != nil {
								appBtn := ui.Row(c).Height(28).Padding(0, 10).Radius(7).Background(u.Accent).
									AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
								if appBtn.Hovered() {
									appBtn = appBtn.Background(u.Accent.Alpha(0.88))
								}
								appBtn.OnClick(func() {
									o.respondApproval(ap, pa, true)
								}).Children(func() {
									ui.Text(c, i18n.T("gotta.overview.approve")).FontSize(fonts.Scale(fonts.SizeBadge)).
										FontWeight(600).TextColor(u.AccentText).SingleLine()
								})
								denyBtn := ui.Row(c).Height(28).Padding(0, 10).Radius(7).
									Background(theme.InputBg(u)).Border(1, theme.StatusError(u).Alpha(0.45)).
									AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
								if denyBtn.Hovered() {
									denyBtn = denyBtn.Background(theme.PillHover(u))
								}
								denyBtn.OnClick(func() {
									o.respondApproval(ap, pa, false)
								}).Children(func() {
									ui.Text(c, i18n.T("gotta.overview.deny")).FontSize(fonts.Scale(fonts.SizeBadge)).
										FontWeight(600).TextColor(theme.StatusError(u)).SingleLine()
								})
							}
							jump := ui.Row(c).Height(28).Padding(0, 12).Radius(7).Background(theme.StatusBlocked(u)).
								AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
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
				if len(visActive) == 0 {
					ui.Row(c).FillWidth().Radius(10).Background(theme.ComposerBg(u)).
						Border(1, theme.CardBorder(u)).Padding(18, 18).Gap(12).AlignItems(ui.Center).Children(func() {
						ui.Text(c, i18n.T("gotta.overview.empty_active")).FontSize(fonts.Scale(fonts.SizeCaption)).
							TextColor(u.TextMuted).Grow(1).Wrap()
						cta := ui.Row(c).Height(28).Padding(0, 12).Radius(7).Background(u.Accent).
							AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
						if cta.Hovered() {
							cta = cta.Background(u.Accent.Alpha(0.88))
						}
						cta.OnClick(func() {
							w.OpenNewSession("", "")
						}).Children(func() {
							ui.Text(c, i18n.T("gotta.overview.empty_cta")).FontSize(fonts.Scale(fonts.SizeBadge)).
								FontWeight(600).TextColor(u.AccentText).SingleLine()
						})
						hub := ui.Row(c).Height(28).Padding(0, 10).Radius(7).
							Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
							AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
						if hub.Hovered() {
							hub = hub.Background(theme.PillHover(u))
						}
						hub.OnClick(func() {
							w.OpenMachinesSettings("")
						}).Children(func() {
							ui.Text(c, i18n.T("gotta.env.sidebar_hub")).FontSize(fonts.Scale(fonts.SizeBadge)).
								TextColor(u.Text).SingleLine()
						})
					})
				} else {
					for _, s := range visActive {
						s := s
						isSel := rowCursor == selIdx && len(navTargets) > 1
						rowCursor++
						targetID, dir := w.leafTargetAndDir(s.node)
						envLbl := shortProjectEnvLabel(targetID)
						bd := theme.CardBorder(u)
						if isSel {
							bd = u.Accent
						}
						st := theme.CurrentStyle()
						sCard := ui.Row(c).FillWidth().Radius(st.CardRadius).Background(theme.ComposerBg(u)).
							Padding(10, 14).Gap(10).AlignItems(ui.Center)
						if isSel {
							sCard = sCard.Border(1.5, bd)
						} else if st.CardBorderWidth > 0 {
							sCard = sCard.Border(st.CardBorderWidth, bd)
						}
						sCard.Children(func() {
							ic := icons.Terminal
							if s.agentID != "" {
								ic = icons.ForAgent(s.agentID)
							}
							ui.Icon(c, ic).Size(15, 15).TextColor(u.Accent).Shrink(0)
							if col, ok := semanticStatusColor(u, s.state); ok {
								ui.Box(c).Size(7, 7).Radius(4).Background(col).Shrink(0)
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
								AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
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
			if len(visBg) > 0 {
				ui.Column(c).FillWidth().Gap(8).Children(func() {
					ui.Text(c, i18n.T("gotta.overview.bg_list")).FontSize(fonts.Scale(fonts.SizeItem)).
						FontWeight(600).TextColor(u.Text).SingleLine()
					for _, bg := range visBg {
						bg := bg
						isSel := rowCursor == selIdx && len(navTargets) > 1
						rowCursor++
						isAgent := bg.daemonAgent != nil
						bgID := ""
						bgCwd := ""
						if isAgent {
							bgID = bg.daemonAgent.ID
							bgCwd = bg.daemonAgent.Cwd
						} else if bg.daemonPane != nil {
							bgID = bg.daemonPane.ID
							bgCwd = bg.daemonPane.Cwd
						}
						bd := theme.CardBorder(u)
						if isSel {
							bd = u.Accent
						}
						st := theme.CurrentStyle()
						sCard := ui.Row(c).FillWidth().Radius(st.CardRadius).Background(theme.ComposerBg(u)).
							Padding(10, 14).Gap(10).AlignItems(ui.Center)
						if isSel {
							sCard = sCard.Border(1.5, bd)
						} else if st.CardBorderWidth > 0 {
							sCard = sCard.Border(st.CardBorderWidth, bd)
						}
						sCard.Children(func() {
							ic := icons.Terminal
							if bg.agentID != "" {
								ic = icons.ForAgent(bg.agentID)
							}
							ui.Icon(c, ic).Size(15, 15).TextColor(u.TextMuted).Shrink(0)
							ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(2).Children(func() {
								ui.Text(c, bg.title).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(500).
									TextColor(u.Text).SingleLine().Ellipsis("…")
								ui.Text(c, fmt.Sprintf("%s  ·  %s", bg.daemonHost, bgCwd)).
									FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine().Ellipsis("…")
							})
							reBtn := ui.Row(c).Height(26).Padding(0, 10).Radius(6).Background(u.Accent).
								AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
							reBtn.OnClick(func() {
								if isAgent {
									w.ReattachBackgroundAgent(bg.daemonHost, bgID)
								} else {
									w.ReattachBackgroundPane(bg.daemonHost, bgID)
								}
							}).Children(func() {
								ui.Text(c, i18n.T("gotta.overview.reattach")).FontSize(fonts.Scale(fonts.SizeBadge)).
									FontWeight(600).TextColor(u.AccentText).SingleLine()
							})
							killBtn := ui.Row(c).Height(26).Padding(0, 10).Radius(6).
								Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
								AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
							killBtn.OnClick(func() {
								if isAgent {
									w.KillBackgroundAgent(bg.daemonHost, bgID)
								} else {
									w.KillBackgroundPane(bg.daemonHost, bgID)
								}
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
