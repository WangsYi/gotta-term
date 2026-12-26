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

	overviewHistoryCacheTTL = 3 * time.Second
)

// OverviewPane renders Kettu's centralized live dashboard: blocked agents
// needing user attention, active workspace sessions, and persistent background
// daemon sessions across local/WSL/SSH hosts.
type OverviewPane struct {
	W                 *Workspace
	filter            string
	query             string
	selectedIdx       int
	approvalErr       string
	approvalSending   map[string]bool
	confirmApprovalID string
	confirmOptKind    string
	expandedApprovals map[string]bool
	scroll            ui.ScrollState

	histCache   []agentproto.SavedSession
	histCacheAt time.Time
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
	pa := *snap.PendingApproval
	// Backfill full Command / DiffText / Options from the matching timeline entry
	// when PendingApproval only carries a summary subset.
	for i := len(snap.Entries) - 1; i >= 0; i-- {
		ent := snap.Entries[i]
		if ent.Kind == agentproto.EntryApproval && ent.ApprovalID == pa.ApprovalID {
			if pa.Command == "" {
				pa.Command = ent.Command
			}
			if pa.DiffText == "" {
				pa.DiffText = ent.DiffText
			}
			if pa.ToolDetail == "" {
				pa.ToolDetail = ent.ToolDetail
			}
			if len(pa.Options) == 0 {
				pa.Options = ent.Options
			}
			if !pa.Destructive {
				pa.Destructive = ent.Destructive
			}
			if pa.RiskLevel == "" {
				pa.RiskLevel = ent.RiskLevel
			}
			break
		}
	}
	return ap, &pa
}

func isApprovalEntryDestructive(pa *agentproto.Entry) bool {
	if pa == nil {
		return false
	}
	if pa.Destructive || pa.RiskLevel == agentproto.RiskDestructive {
		return true
	}
	risk, dest := agentproto.ClassifyApprovalRisk(pa.ToolName, pa.Text, pa.Command+"\n"+pa.ToolDetail)
	return dest || risk == agentproto.RiskDestructive
}

func approvalHasOptionKind(pa *agentproto.Entry, kind string) bool {
	if pa == nil {
		return false
	}
	for _, opt := range pa.Options {
		if opt.Kind == kind {
			return true
		}
	}
	return false
}

type ovBlockingWidget struct {
	tab    *Tab
	node   *PaneNode
	pane   *AgentSessionPane
	widget *agentproto.WidgetSpec
	name   string
	where  string
}

func collectBlockingWidgets(w *Workspace) []ovBlockingWidget {
	if w == nil {
		return nil
	}
	var out []ovBlockingWidget
	for _, tb := range w.Tabs {
		if tb == nil {
			continue
		}
		for _, n := range tb.Leaves() {
			ap, ok := n.Leaf.(*AgentSessionPane)
			if !ok || ap == nil || ap.Sess == nil {
				continue
			}
			snap := ap.Sess.Snapshot()
			for i := len(snap.Entries) - 1; i >= 0; i-- {
				ent := snap.Entries[i]
				if ent.Kind == agentproto.EntryWidget && ent.Widget != nil &&
					ent.Widget.Blocking && ent.Widget.Status == "active" {
					lbl := ap.Title()
					if tTitle := strings.TrimSpace(tb.Title()); tTitle != "" && !strings.EqualFold(tTitle, lbl) {
						lbl = tTitle
					}
					out = append(out, ovBlockingWidget{
						tab:    tb,
						node:   n,
						pane:   ap,
						widget: ent.Widget,
						name:   lbl,
						where:  shortProjectEnvLabel(ap.TargetID),
					})
					break
				}
			}
		}
	}
	return out
}

type overviewUsageSummary struct {
	sessions        int
	inputTokens     int
	outputTokens    int
	cacheReadTokens int
	cacheHitPct     int
	avgTPS          float64
	costUSD         float64
}

func (o *OverviewPane) cachedHistory(now time.Time) []agentproto.SavedSession {
	if o == nil {
		return agentproto.DefaultHistory().ListFor("", "", "", 200)
	}
	if o.histCacheAt.IsZero() || now.Sub(o.histCacheAt) >= overviewHistoryCacheTTL {
		o.histCache = agentproto.DefaultHistory().ListFor("", "", "", 200)
		o.histCacheAt = now
	}
	return o.histCache
}

func (o *OverviewPane) computeUsage() overviewUsageSummary {
	now := time.Now()
	return computeOverviewUsageAt(o.W, o.cachedHistory(now), now)
}

func computeOverviewUsage(w *Workspace) overviewUsageSummary {
	now := time.Now()
	return computeOverviewUsageAt(w, agentproto.DefaultHistory().ListFor("", "", "", 200), now)
}

func computeOverviewUsageAt(w *Workspace, hist []agentproto.SavedSession, now time.Time) overviewUsageSummary {
	var sum overviewUsageSummary
	y, m, d := now.Date()
	todayStart := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	seen := map[string]bool{}
	var tpsSum float64
	var tpsCount int

	// 1. Live structured agent tabs in this workspace.
	if w != nil {
		for _, tb := range w.Tabs {
			if tb == nil {
				continue
			}
			for _, n := range tb.Leaves() {
				ap, ok := n.Leaf.(*AgentSessionPane)
				if !ok || ap == nil || ap.Sess == nil {
					continue
				}
				snap := ap.Sess.Snapshot()
				u := snap.Usage
				if u.InputTokens == 0 && u.OutputTokens == 0 && u.CacheReadTokens == 0 && u.CostUSD == 0 && snap.Metrics == nil {
					continue
				}
				if snap.SessionID != "" {
					seen[strings.ToLower(snap.AgentID)+"|"+snap.SessionID] = true
				}
				sum.sessions++
				sum.inputTokens += u.InputTokens
				sum.outputTokens += u.OutputTokens
				sum.cacheReadTokens += u.CacheReadTokens
				c := u.CostUSD
				if c <= 0 {
					c = agentproto.EstimateTurnCostUSD(u.Model, u)
				}
				sum.costUSD += c
				if snap.Metrics != nil {
					tps := snap.Metrics.AvgTPS
					if tps <= 0 {
						tps = snap.Metrics.TPS
					}
					if tps > 0 {
						tpsSum += tps
						tpsCount++
					}
				}
			}
		}
	}

	// 2. Today's persisted sessions from HistoryStore (deduped against live sessions).
	for _, ss := range hist {
		if ss.UpdatedAt.Before(todayStart) {
			continue
		}
		key := strings.ToLower(ss.AgentID) + "|" + ss.SessionID
		if seen[key] {
			continue
		}
		if ss.InputTokens == 0 && ss.OutputTokens == 0 && ss.CacheReadTokens == 0 && ss.CostUSD == 0 {
			continue
		}
		seen[key] = true
		sum.sessions++
		sum.inputTokens += ss.InputTokens
		sum.outputTokens += ss.OutputTokens
		sum.cacheReadTokens += ss.CacheReadTokens
		c := ss.CostUSD
		if c <= 0 {
			c = agentproto.EstimateTurnCostUSD(ss.Model, agentproto.Usage{
				InputTokens:     ss.InputTokens,
				OutputTokens:    ss.OutputTokens,
				CacheReadTokens: ss.CacheReadTokens,
				Model:           ss.Model,
			})
		}
		sum.costUSD += c
	}

	if denom := sum.inputTokens + sum.cacheReadTokens; denom > 0 {
		sum.cacheHitPct = sum.cacheReadTokens * 100 / denom
	}
	if tpsCount > 0 {
		sum.avgTPS = tpsSum / float64(tpsCount)
	}
	return sum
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
	kind := "reject"
	if allow {
		kind = "allow_once"
	}
	o.respondApprovalKind(ap, pa, kind)
}

func (o *OverviewPane) respondApprovalKind(ap *AgentSessionPane, pa *agentproto.Entry, kind string) {
	if ap == nil || ap.Sess == nil || pa == nil || pa.ApprovalID == "" {
		return
	}
	allow := kind != "reject"
	// Destructive confirm guard: require explicit 2nd confirmation before executing.
	if allow && isApprovalEntryDestructive(pa) {
		if o.confirmApprovalID != pa.ApprovalID {
			o.confirmApprovalID = pa.ApprovalID
			o.confirmOptKind = "allow_once"
			if o.W != nil {
				o.W.changed()
			}
			return
		}
		// User must click the explicit Confirm destructive action button.
		return
	}
	if o.confirmApprovalID == pa.ApprovalID {
		o.confirmApprovalID = ""
		o.confirmOptKind = ""
	}
	o.sendApprovalNow(ap, pa, kind)
}

func (o *OverviewPane) confirmDestructiveApproval(ap *AgentSessionPane, pa *agentproto.Entry) {
	if ap == nil || ap.Sess == nil || pa == nil || pa.ApprovalID == "" {
		return
	}
	kind := o.confirmOptKind
	if kind == "" || kind == "allow_always" {
		kind = "allow_once"
	}
	o.confirmApprovalID = ""
	o.confirmOptKind = ""
	o.sendApprovalNow(ap, pa, kind)
}

func (o *OverviewPane) sendApprovalNow(ap *AgentSessionPane, pa *agentproto.Entry, kind string) {
	if ap == nil || ap.Sess == nil || pa == nil || pa.ApprovalID == "" {
		return
	}
	if o.approvalSending == nil {
		o.approvalSending = map[string]bool{}
	}
	if o.approvalSending[pa.ApprovalID] {
		return
	}
	allow := kind != "reject"
	optID := kind
	optLabel := i18n.T("gotta.overview.deny")
	switch kind {
	case "allow_once":
		optLabel = i18n.T("gotta.overview.approve")
	case "allow_always":
		optLabel = i18n.T("gotta.agent.always_allow")
	}
	for _, opt := range pa.Options {
		if opt.Kind == kind {
			optID = opt.ID
			if opt.Label != "" {
				optLabel = opt.Label
			}
			break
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
	blockingWidgets := collectBlockingWidgets(w)
	var visBlocked []navAgentEntry
	var visForms []ovBlockingWidget
	if o.filter == ovFilterAll || o.filter == ovFilterAttention {
		for _, e := range blocked {
			if overviewMatch(o.query, e.name, e.state, e.msg, e.where) {
				visBlocked = append(visBlocked, e)
			}
		}
		for _, bw := range blockingWidgets {
			if overviewMatch(o.query, bw.name, bw.widget.Title, bw.widget.Subtitle, bw.where) {
				visForms = append(visForms, bw)
			}
		}
	}
	attentionCount := len(blocked) + len(blockingWidgets)
	usageSummary := o.computeUsage()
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
		ap      *AgentSessionPane
		pa      *agentproto.Entry
	}
	var navTargets []ovTarget
	for _, e := range visBlocked {
		ti := -1
		if e.tab != nil {
			ti = indexOf(w.Tabs, e.tab)
		}
		ap, pa := entryApprovalInfo(e)
		navTargets = append(navTargets, ovTarget{
			tabIdx: ti, node: e.node, bgHost: e.daemonHost, bgPane: e.daemonPaneID, bgAgent: e.daemonAgentID,
			ap: ap, pa: pa,
		})
	}
	for _, bw := range visForms {
		ti := -1
		if bw.tab != nil {
			ti = indexOf(w.Tabs, bw.tab)
		}
		navTargets = append(navTargets, ovTarget{tabIdx: ti, node: bw.node})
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

	findSelectedApproval := func() (*AgentSessionPane, *agentproto.Entry) {
		if selIdx >= 0 && selIdx < len(navTargets) && navTargets[selIdx].ap != nil && navTargets[selIdx].pa != nil {
			return navTargets[selIdx].ap, navTargets[selIdx].pa
		}
		for _, tgt := range navTargets {
			if tgt.ap != nil && tgt.pa != nil {
				return tgt.ap, tgt.pa
			}
		}
		return nil, nil
	}

	if !c.FocusTakesText() {
		if ap, pa := findSelectedApproval(); ap != nil && pa != nil {
			c.OnShortcut(0, ui.KeyA, func() {
				o.respondApprovalKind(ap, pa, "allow_once")
			})
			c.OnShortcut(0, ui.KeyD, func() {
				o.respondApprovalKind(ap, pa, "reject")
			})
		}
	}

	root := ui.Scroll(c).TrackScroll(&o.scroll).Fill().Background(theme.PaneCardBg(u)).Focusable().
		HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind != ui.InputKeyDown || ev.Mods != 0 {
				return false
			}
			switch ev.Key {
			case ui.KeyEscape:
				if o.confirmApprovalID != "" {
					o.confirmApprovalID = ""
					o.confirmOptKind = ""
					w.changed()
					return true
				}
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
			case ui.KeyA:
				if !c.FocusTakesText() {
					if ap, pa := findSelectedApproval(); ap != nil && pa != nil {
						o.respondApprovalKind(ap, pa, "allow_once")
						return true
					}
				}
			case ui.KeyD:
				if !c.FocusTakesText() {
					if ap, pa := findSelectedApproval(); ap != nil && pa != nil {
						o.respondApprovalKind(ap, pa, "reject")
						return true
					}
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
				newBtn := ui.Row(c).Height(32).Padding(0, 12).Gap(6).Radius(theme.CurrentStyle().ControlRadius).
					AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
				newBg := u.Accent
				if newBtn.Hovered() {
					newBg = u.Accent.Alpha(0.88)
				}
				animPressScale(animHoverBg(newBtn, "bg", newBg), "sc", true).OnClick(func() {
					w.OpenNewSession("", "")
				}).Children(func() {
					ui.Icon(c, icons.Plus).Size(13, 13).TextColor(u.AccentText)
					ui.Text(c, i18n.T("gotta.newsession.title")).FontSize(fonts.Scale(fonts.SizeCaption)).
						FontWeight(600).TextColor(u.AccentText).SingleLine()
				})
				hubBtn := ui.Row(c).Height(32).Padding(0, 12).Gap(6).Radius(theme.CurrentStyle().ControlRadius).
					Border(theme.CurrentStyle().ControlBorderW, theme.CardBorder(u)).
					AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
				hubBg := theme.InputBg(u)
				if hubBtn.Hovered() {
					hubBg = theme.PillHover(u)
				}
				animPressScale(animHoverBg(hubBtn, "bg", hubBg), "sc", true).OnClick(func() {
					w.OpenMachinesSettings("")
				}).Children(func() {
					ui.Icon(c, icons.Monitor).Size(13, 13).TextColor(u.TextMuted)
					ui.Text(c, i18n.T("gotta.env.sidebar_hub")).FontSize(fonts.Scale(fonts.SizeCaption)).
						TextColor(u.Text).SingleLine()
				})
			})

			// Clickable KPI Filter Cards with gliding active selection frame + rolling counters
			ui.Row(c).FillWidth().Gap(10).Children(func() {
				filterCard := func(filterID, title string, count int, sub string, col ui.Color) {
					active := o.filter == filterID
					st := theme.CurrentStyle()
					card := ui.Column(c).Grow(1).Shrink(1).MinWidth(96).Radius(st.CardRadius).
						Padding(11, 14).Gap(5).Cursor(ui.CursorPointer)
					cardBg := theme.ComposerBg(u)
					if !active && card.Hovered() {
						cardBg = theme.PillHover(u)
					}
					card = animHoverBg(card, "bg", cardBg)
					if !active && st.CardBorderWidth > 0 {
						card = card.Border(st.CardBorderWidth, theme.CardBorder(u))
					}
					if a := cardShadowAlpha(u, st); a > 0 {
						card = card.Shadow(0, 2, 8, 0, ui.RGBA(0, 0, 0, a*0.65))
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
						if active {
							ui.Box(c).Key("ov-filter-plate").Absolute().Top(0).Bottom(0).Left(0).Right(0).
								Radius(st.CardRadius).Background(theme.PillActive(u)).Border(1.5, u.Accent).
								PassThrough().ZIndex(-1).Transition(matchPlate(overviewFilterMatchKey{}))
						} else {
							ui.Box(c).Size(0, 0)
						}
						ui.Text(c, title).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine()
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, fmt.Sprintf("%d", count)).FontSize(fonts.Scale(fonts.SizeTitle)).
								FontWeight(600).TextColor(col).SingleLine().
								ContentTransition(numericRollTransition())
							if sub != "" {
								ui.Text(c, sub).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine()
							}
						})
					})
				}
				blkCol := u.Text
				if attentionCount > 0 {
					blkCol = theme.StatusBlocked(u)
				}
				errCol := u.Text
				if errCnt > 0 {
					errCol = theme.StatusError(u)
				}
				filterCard(ovFilterAll, i18n.T("gotta.overview.filter_all"), len(activeSess)+len(bgSess), "", u.Text)
				filterCard(ovFilterAttention, i18n.T("gotta.overview.blocked"), attentionCount, "", blkCol)
				filterCard(ovFilterRunning, i18n.T("gotta.overview.working"), workingCnt, "", theme.StatusWorking(u))
				filterCard(ovFilterDone, i18n.T("gotta.overview.filter_done"), doneCnt, "", theme.StatusDone(u))
				filterCard(ovFilterErrors, i18n.T("gotta.overview.filter_errors"), errCnt, "", errCol)
			})

			// Compact Usage & Cost Summary Strip
			o.renderUsageSummary(c, u, usageSummary)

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
						Border(1, theme.CardBorder(u)).
						AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
					clrBg := theme.InputBg(u)
					if clr.Hovered() {
						clrBg = theme.PillHover(u)
					}
					animHoverBg(clr, "bg", clrBg).OnClick(func() {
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

			ui.Column(c).FillWidth().Children(func() {
				if o.approvalErr == "" {
					return
				}
				ui.Row(c).Key("ov-approval-err").FillWidth().Padding(8, 12).Radius(8).
					Background(theme.RiskDestructiveBg(u)).Transition(popSheetTransition()).Children(func() {
					ui.Text(c, o.approvalErr).FontSize(fonts.Scale(fonts.SizeCaption)).
						TextColor(theme.RiskDestructiveFg(u)).Wrap()
				})
			})

			rowCursor := 0

			// Blocked / Needs Attention (approvals + blocking ui_ask_form widgets)
			if len(visBlocked) > 0 || len(visForms) > 0 {
				ui.Column(c).FillWidth().Gap(8).Children(func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Box(c).Size(8, 8).Radius(4).Background(theme.StatusBlocked(u))
						ui.Text(c, i18n.T("gotta.overview.attention")).FontSize(fonts.Scale(fonts.SizeItem)).
							FontWeight(600).TextColor(u.Text).SingleLine()
						ui.Spacer(c)
						if len(visBlocked) > 0 {
							ui.Text(c, "A "+i18n.T("gotta.overview.approve")+" · D "+i18n.T("gotta.overview.deny")).
								FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted.Alpha(0.75)).SingleLine()
						} else {
							ui.Box(c).Size(0, 0)
						}
					})
					for _, e := range visBlocked {
						e := e
						isSel := rowCursor == selIdx && len(navTargets) > 1
						rowCursor++
						ap, pa := entryApprovalInfo(e)
						isDest := isApprovalEntryDestructive(pa)
						hasPreview := pa != nil && (strings.TrimSpace(pa.Command) != "" || strings.TrimSpace(pa.DiffText) != "" || strings.TrimSpace(pa.ToolDetail) != "")
						expKey := ""
						if pa != nil {
							expKey = pa.ApprovalID
						}
						expanded := expKey != "" && o.expandedApprovals != nil && o.expandedApprovals[expKey]
						confirming := pa != nil && o.confirmApprovalID != "" && o.confirmApprovalID == pa.ApprovalID
						bd := theme.StatusBlocked(u).Alpha(0.45)
						if isDest {
							bd = theme.RiskDestructiveFg(u).Alpha(0.65)
						}
						if isSel {
							bd = u.Accent
						}
						ui.Column(c).FillWidth().Radius(10).Background(theme.ComposerBg(u)).
							Border(1, bd).Padding(12, 14).Gap(8).Children(func() {
							ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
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
										if pa != nil && (pa.RiskLevel != "" || isDest) {
											rBg := theme.RiskCautionBg(u)
											rFg := theme.RiskCautionFg(u)
											rTxt := i18n.T("gotta.agent.risk_medium")
											switch {
											case isDest:
												rBg = theme.RiskDestructiveBg(u)
												rFg = theme.RiskDestructiveFg(u)
												rTxt = i18n.T("gotta.agent.risk_destructive")
											case pa.RiskLevel == agentproto.RiskHigh:
												rBg = theme.RiskDestructiveBg(u)
												rFg = theme.RiskDestructiveFg(u)
												rTxt = i18n.T("gotta.agent.risk_high")
											case pa.RiskLevel == agentproto.RiskLow:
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
								if hasPreview {
									expTip := i18n.T("gotta.agent.expand_detail")
									if expanded {
										expTip = i18n.T("gotta.agent.collapse_detail")
									}
									expBtn := ui.Row(c).Size(24, 24).Radius(theme.CurrentStyle().ControlRadius).
										Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
										Tooltip(expTip).Label(expTip)
									if expBtn.Hovered() {
										expBtn = expBtn.Background(theme.PillHover(u))
									}
									expBtn.OnClick(func() {
										if o.expandedApprovals == nil {
											o.expandedApprovals = map[string]bool{}
										}
										o.expandedApprovals[expKey] = !expanded
										w.changed()
									}).Children(func() {
										ic := icons.Chevron
										if expanded {
											ic = icons.ChevDown
										}
										ui.Icon(c, ic).Size(12, 12).TextColor(u.TextMuted)
									})
								} else {
									ui.Box(c).Size(0, 0)
								}
								// Inline Approve / Allow Always / Deny buttons for structured agent approval cards
								if ap != nil && pa != nil {
									appBg := u.Accent
									appFg := u.AccentText
									if isDest {
										appBg = theme.RiskDestructiveFg(u)
										appFg = theme.RiskDestructiveBg(u)
									}
									appBtn := ui.Row(c).Height(28).Padding(0, 10).Radius(7).Background(appBg).
										AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
									if appBtn.Hovered() {
										appBtn = appBtn.Background(appBg.Alpha(0.88))
									}
									appBtn.OnClick(func() {
										o.respondApprovalKind(ap, pa, "allow_once")
									}).Children(func() {
										ui.Text(c, i18n.T("gotta.overview.approve")).FontSize(fonts.Scale(fonts.SizeBadge)).
											FontWeight(600).TextColor(appFg).SingleLine()
									})
									if !isDest && approvalHasOptionKind(pa, "allow_always") {
										aaBtn := ui.Row(c).Height(28).Padding(0, 10).Radius(7).
											Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
											AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
										if aaBtn.Hovered() {
											aaBtn = aaBtn.Background(theme.PillHover(u))
										}
										aaBtn.OnClick(func() {
											o.respondApprovalKind(ap, pa, "allow_always")
										}).Children(func() {
											ui.Text(c, i18n.T("gotta.agent.always_allow")).FontSize(fonts.Scale(fonts.SizeBadge)).
												FontWeight(500).TextColor(u.Text).SingleLine()
										})
									} else {
										ui.Box(c).Size(0, 0)
									}
									denyBtn := ui.Row(c).Height(28).Padding(0, 10).Radius(7).
										Background(theme.InputBg(u)).Border(1, theme.StatusError(u).Alpha(0.45)).
										AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
									if denyBtn.Hovered() {
										denyBtn = denyBtn.Background(theme.PillHover(u))
									}
									denyBtn.OnClick(func() {
										o.respondApprovalKind(ap, pa, "reject")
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

							// Destructive 2-step inline confirmation guard
							if confirming && ap != nil && pa != nil {
								dFg := theme.RiskDestructiveFg(u)
								ui.Row(c).FillWidth().Padding(8, 10).Gap(8).Radius(7).
									Background(theme.RiskDestructiveBg(u)).Border(1, dFg.Alpha(0.55)).
									AlignItems(ui.Center).Children(func() {
									ui.Icon(c, icons.Lock).Size(12, 12).TextColor(dFg).Shrink(0)
									ui.Text(c, "Destructive command — confirm execution?").
										FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
										TextColor(dFg).Grow(1).MinWidth(0).Wrap()
									cBtn := ui.Row(c).Height(26).Padding(0, 10).Radius(6).
										Background(dFg).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
									if cBtn.Hovered() {
										cBtn = cBtn.Background(dFg.Alpha(0.86))
									}
									cBtn.OnClick(func() {
										o.confirmDestructiveApproval(ap, pa)
									}).Children(func() {
										ui.Text(c, "Confirm destructive action").FontSize(fonts.Scale(fonts.SizeBadge)).
											FontWeight(700).TextColor(theme.RiskDestructiveBg(u)).SingleLine()
									})
									xBtn := ui.Row(c).Height(26).Padding(0, 10).Radius(6).
										Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
										AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
									xBtn.OnClick(func() {
										o.confirmApprovalID = ""
										o.confirmOptKind = ""
										w.changed()
									}).Children(func() {
										ui.Text(c, i18n.T("gotta.widget.cancel")).FontSize(fonts.Scale(fonts.SizeBadge)).
											TextColor(u.TextMuted).SingleLine()
									})
								})
							} else {
								ui.Box(c).Size(0, 0)
							}

							// Expandable command & +/- diff preview
							if expanded && pa != nil {
								ui.Column(c).FillWidth().Gap(6).Children(func() {
									cmd := strings.TrimSpace(pa.Command)
									if cmd == "" {
										cmd = strings.TrimSpace(stripInlineBackticks(pa.ToolDetail))
									}
									if cmd != "" && cmd != strings.TrimSpace(pa.DiffText) {
										ui.Column(c).FillWidth().Padding(8, 10).Radius(6).
											Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
											Selectable().SelectionColor(u.Accent.Alpha(0.32)).Children(func() {
											ui.Text(c, trimToolOutput(cmd, 1200)).Font(fonts.Family).
												FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.Text).Wrap()
										})
									}
									if strings.TrimSpace(pa.DiffText) != "" {
										ui.Column(c).FillWidth().Padding(6, 6).Radius(6).
											Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
											Selectable().SelectionColor(u.Accent.Alpha(0.32)).Children(func() {
											renderDiffLines(c, u, pa.DiffText, 1200)
										})
									}
								})
							} else {
								ui.Box(c).Size(0, 0)
							}
						})
					}

					// Active blocking ui_ask_form widgets surfaced alongside approvals
					for _, bw := range visForms {
						bw := bw
						isSel := rowCursor == selIdx && len(navTargets) > 1
						rowCursor++
						bd := theme.BadgeTeal(u).Alpha(0.50)
						if isSel {
							bd = u.Accent
						}
						title := strings.TrimSpace(bw.widget.Title)
						if title == "" {
							title = i18n.T("gotta.widget.default_title")
						}
						ui.Row(c).Key("ov-form:"+bw.widget.ID).FillWidth().Radius(10).Background(theme.ComposerBg(u)).
							Border(1, bd).Padding(12, 14).Gap(10).AlignItems(ui.Center).Children(func() {
							ui.Icon(c, icons.Sparkles).Size(17, 17).TextColor(theme.BadgeTeal(u)).Shrink(0)
							ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(3).Children(func() {
								ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
									ui.Text(c, bw.name+" · "+title).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(600).
										TextColor(u.Text).SingleLine().Ellipsis("…")
									ui.Row(c).Padding(1, 6).Radius(4).Background(theme.BadgeTeal(u).Alpha(0.16)).Shrink(0).Children(func() {
										ui.Text(c, "Form").FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).
											TextColor(theme.BadgeTeal(u)).SingleLine()
									})
								})
								if sub := strings.TrimSpace(bw.widget.Subtitle); sub != "" {
									ui.Text(c, sub).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted).
										SingleLine().Ellipsis("…")
								}
							})
							openBtn := ui.Row(c).Height(28).Padding(0, 12).Radius(7).Background(u.Accent).
								AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
							openBtn.OnClick(func() {
								if bw.tab != nil {
									if idx := indexOf(w.Tabs, bw.tab); idx >= 0 {
										if bw.node != nil {
											bw.tab.Focused = bw.node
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
							// Inline Retry button on errored structured agent sessions
							if s.state == "error" && s.node != nil {
								if errAP, ok := s.node.Leaf.(*AgentSessionPane); ok && errAP != nil && errAP.Sess != nil {
									errCol := theme.StatusError(u)
									rtBtn := ui.Row(c).Height(26).Padding(0, 9).Gap(4).Radius(6).
										Background(errCol.Alpha(0.14)).Border(1, errCol.Alpha(0.42)).
										AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
									if rtBtn.Hovered() {
										rtBtn = rtBtn.Background(errCol.Alpha(0.24))
									}
									rtBtn.OnClick(func() {
										errAP.retryLastTurn(errAP.Sess.Snapshot())
									}).Children(func() {
										ui.Icon(c, icons.Refresh).Size(11, 11).TextColor(errCol).Shrink(0)
										ui.Text(c, i18n.T("gotta.sidebar.retry")).FontSize(fonts.Scale(fonts.SizeBadge)).
											FontWeight(600).TextColor(errCol).SingleLine()
									})
								} else {
									ui.Box(c).Size(0, 0)
								}
							} else {
								ui.Box(c).Size(0, 0)
							}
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

func (o *OverviewPane) renderUsageSummary(c *ui.Context, u *ui.Theme, sum overviewUsageSummary) {
	st := theme.CurrentStyle()
	card := ui.Row(c).FillWidth().Padding(10, 14).Gap(14).Radius(st.CardRadius).
		Background(theme.ComposerBg(u)).AlignItems(ui.Center).Wrap()
	if st.CardBorderWidth > 0 {
		card = card.Border(st.CardBorderWidth, theme.CardBorder(u))
	}
	card.Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Icon(c, icons.Activity).Size(13, 13).TextColor(u.Accent).Shrink(0)
			ui.Text(c, i18n.T("gotta.usage.title")+" · "+i18n.T("gotta.usage.today")).
				FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).TextColor(u.TextMuted).SingleLine()
		})
		if sum.sessions == 0 && sum.inputTokens == 0 && sum.outputTokens == 0 && sum.costUSD == 0 {
			ui.Text(c, i18n.T("gotta.usage.empty")).FontSize(fonts.Scale(fonts.SizeBadge)).
				TextColor(u.TextMuted.Alpha(0.75)).SingleLine()
			return
		}
		statPill := func(label, val string, valCol ui.Color) {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Text(c, label).FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).SingleLine()
				ui.Text(c, val).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeCaption)).
					FontWeight(600).TextColor(valCol).SingleLine()
			})
		}
		statPill(i18n.T("gotta.usage.tokens_in"), formatTokens(sum.inputTokens), u.Text)
		statPill(i18n.T("gotta.usage.tokens_out"), formatTokens(sum.outputTokens), u.Text)
		if sum.cacheReadTokens > 0 {
			statPill(i18n.T("gotta.usage.cache_hit"), fmt.Sprintf("%d%%", sum.cacheHitPct), theme.StatusDone(u))
		} else {
			ui.Box(c).Size(0, 0)
		}
		if sum.avgTPS > 0 {
			statPill(i18n.T("gotta.usage.avg_tps"), fmt.Sprintf("%.1f t/s", sum.avgTPS), u.Text)
		} else {
			ui.Box(c).Size(0, 0)
		}
		statPill(i18n.T("gotta.usage.sessions"), fmt.Sprintf("%d", sum.sessions), u.Text)
		ui.Spacer(c)
		ui.Row(c).Padding(2, 8).Radius(6).Background(theme.PillActive(u)).Shrink(0).Children(func() {
			ui.Text(c, formatCostUSD(sum.costUSD)).Font(fonts.Family).
				FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(700).TextColor(u.Accent).SingleLine()
		})
	})
}
