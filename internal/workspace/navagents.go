package workspace

// The agent list is the navigator's other half. The tree above answers
// "where is everything"; this answers "what needs me", and it is what a
// person watches instead of cycling panes — every agent that says what it
// is doing, the ones needing a person first, click one and its pane comes
// forward.
//
// Two sources feed it, and they are not interchangeable. A herdr core
// reports its terminals' states: a word, a message, a thing to approve —
// the rich case, and the one that can say "blocked" and mean it. An agent
// in a plain pane reports nothing to anybody, so herdr's published screen
// rules read its own surface instead (internal/agentrules). A reported
// state outranks a read one in the same bucket, because being told beats
// being inferred.
//
// Every row names its machine. Two agents answering to one name — a pi in
// a local pane and a pi a core reported from another box — are indistinguishable in a list of bare names, and read as one agent printed twice.
//
// The list folds, and a folded list drops the split: the tree takes the
// whole panel and the section's head sits at the bottom, out of the way.

import (
	"fmt"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"
	"gotta/internal/agentcli"
	"gotta/internal/daemon"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/notify"
	"gotta/internal/settings"
	"gotta/internal/termview"
	"gotta/internal/theme"
)

// outlineSectAgents is the fold key of the list.
const outlineSectAgents = "agents"

// navAgentsHead is kept quiet so the Agents section separates via a hairline
// rather than a heavy flat band at the bottom of the sidebar card.
var navAgentsHead = ui.Transparent

// navAgentEntry is one line of the list.
type navAgentEntry struct {
	ti       int
	node     *PaneNode
	tab      *Tab
	mux      *muxState
	muxChild *muxChild

	name  string
	title string
	state string
	msg   string
	where string
	// screen marks a row whose agent and state came from reading the
	// pane's own screen with agentrules, rather than from OSC 7501.
	screen        bool
	daemonHost    string
	daemonPaneID  string
	daemonAgentID string
}

// navAgentRank orders the list: the state that needs a person first.
// "done" and "idle" sit last — they said their piece, they are not a
// reason to look.
func navAgentRank(e navAgentEntry) int {
	switch e.state {
	case "blocked":
		return 0
	case "working":
		return 1
	case "error":
		return 2
	case "":
		return 3
	}
	return 4
}

// navAgentEntries collects active pane agents filtered by the sidebar query
// and puts them in watching order.
func (w *Workspace) navAgentEntries() []navAgentEntry {
	return w.allAgentEntries(w.outlineQ())
}

// agentLeafSessionTitle returns the canonical session title for a structured
// AgentSessionPane leaf, matching Tab.Title() while preserving explicit user
// renames and ignoring stale generic placeholders like "Pi" or "Codex".
func agentLeafSessionTitle(t *Tab, n *PaneNode) string {
	if n == nil {
		return ""
	}
	ap, ok := n.Leaf.(*AgentSessionPane)
	if !ok || ap == nil {
		return ""
	}
	if t != nil && t.Rename != "" && (t.named || !isGenericAgentLabel(t.Rename, ap.AgentID, ap.agentDisplayName())) {
		return strings.TrimSpace(t.Rename)
	}
	return strings.TrimSpace(ap.Title())
}

// daemonAgentDisplayTitle returns the canonical display title for a detached
// background daemon agent without falling back to raw internal activity tags.
func daemonAgentDisplayTitle(a daemon.AgentInfo) string {
	if t := strings.TrimSpace(stripInlineBackticks(a.Title)); t != "" {
		return t
	}
	lbl := strings.TrimSpace(stripInlineBackticks(a.Label))
	if lbl != "" && !isGenericAgentLabel(lbl, a.AgentID, a.AgentName) {
		return lbl
	}
	if n := strings.TrimSpace(stripInlineBackticks(a.AgentName)); n != "" {
		return n
	}
	if lbl != "" {
		return lbl
	}
	if id := strings.ToLower(strings.TrimSpace(a.AgentID)); id != "" {
		if pre, ok := agentcli.FindPreset(id); ok && strings.TrimSpace(pre.Name) != "" {
			return strings.TrimSpace(pre.Name)
		}
		return strings.TrimSpace(a.AgentID)
	}
	return strings.TrimSpace(a.ID)
}

// navAgentRowTitle returns the visible headline for a navAgentEntry, preferring
// the canonical session title before falling back to live status or agent name.
func navAgentRowTitle(r navAgentEntry) string {
	if s := strings.TrimSpace(stripInlineBackticks(r.title)); s != "" {
		return s
	}
	fallback := ""
	if r.tab != nil {
		fallback = strings.TrimSpace(r.tab.Title())
	}
	return navAgentTitle(r.msg, fallback, r.name)
}

// allAgentEntries collects active pane and background daemon agents matching q
// (pass "" for all agents regardless of sidebar filter).
func (w *Workspace) allAgentEntries(q string) []navAgentEntry {
	q = strings.ToLower(strings.TrimSpace(q))
	var rows []navAgentEntry
	for ti, t := range w.Tabs {
		if t == nil {
			continue
		}
		for _, n := range t.Leaves() {
			if n == nil {
				continue
			}
			where := w.navPaneWhere(t, n)
			a := w.navAgentFor(t, n)
			if a == nil || a.name == "" {
				continue
			}
			rowTitle := agentLeafSessionTitle(t, n)
			if rowTitle == "" && t.Rename != "" && t.named {
				rowTitle = strings.TrimSpace(t.Rename)
			}
			if !outlineHit(q, a.name, rowTitle, a.state, a.msg, where) {
				continue
			}
			rows = append(rows, navAgentEntry{
				ti: ti, node: n, tab: t,
				name: a.name, title: rowTitle, state: a.state, msg: a.msg,
				screen: !a.told,
				where:  where,
			})
		}
	}
	if w.daemon != nil {
		attached := map[string]bool{}
		attachedAgents := map[string]bool{}
		for _, t := range w.Tabs {
			if t == nil {
				continue
			}
			for _, n := range t.Leaves() {
				if n == nil {
					continue
				}
				h := n.DaemonHost
				if h == "" {
					h = "local"
				}
				if n.DaemonPaneID != "" {
					attached[h+"\x00"+n.DaemonPaneID] = true
				}
				if n.DaemonAgentID != "" {
					attachedAgents[h+"\x00"+n.DaemonAgentID] = true
				}
			}
		}
		for _, host := range w.daemon.hosts {
			snap, ok := w.daemon.snaps[host]
			if !ok {
				continue
			}
			where := host
			if host == "local" {
				where = localSourceName()
			}
			for _, p := range snap.Panes {
				if attached[host+"\x00"+p.ID] || p.Status.State == "" {
					continue
				}
				name := p.Status.App
				if name == "" {
					name = p.Label
				}
				if name == "" {
					name = p.Title
				}
				if name == "" || !outlineHit(q, name, p.Status.State, p.Status.Msg, where) {
					continue
				}
				rows = append(rows, navAgentEntry{
					name: name, state: p.Status.State, msg: p.Status.Msg,
					where: where, daemonHost: host, daemonPaneID: p.ID,
				})
			}
			for _, a := range snap.Agents {
				if attachedAgents[host+"\x00"+a.ID] {
					continue
				}
				name := firstNonEmpty(a.AgentID, a.Label)
				rowTitle := daemonAgentDisplayTitle(a)
				liveMsg := stripInlineBackticks(formatLiveActivity(a.Activity, a.State))
				st := string(a.State)
				if name == "" || !outlineHit(q, name, rowTitle, a.Label, a.Title, st, liveMsg, where) {
					continue
				}
				rows = append(rows, navAgentEntry{
					name: name, title: rowTitle, state: st, msg: liveMsg,
					where: where, daemonHost: host, daemonAgentID: a.ID,
				})
			}
		}
	}
	sort.SliceStable(rows, func(i, j int) bool { return navAgentLess(rows[i], rows[j]) })
	return rows
}

func attentionStateRank(state string) int {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "blocked":
		return 0
	case "error":
		return 1
	case "done":
		return 2
	}
	return 99
}

func attentionEntryKey(e navAgentEntry) string {
	switch {
	case e.node != nil:
		return fmt.Sprintf("leaf:%p", e.node)
	case e.daemonAgentID != "":
		return fmt.Sprintf("dag:%s:%s", e.daemonHost, e.daemonAgentID)
	case e.daemonPaneID != "":
		return fmt.Sprintf("dp:%s:%s", e.daemonHost, e.daemonPaneID)
	default:
		return e.name + ":" + e.where
	}
}

// NextAttentionAgent jumps to the next agent needing attention
// (blocked > error > done), cycling across structured AgentSessionPane leaves,
// CLI/terminal panes, and background daemon panes/agents.
func (w *Workspace) NextAttentionAgent() bool {
	entries := w.allAgentEntries("")
	var cands []navAgentEntry
	for _, e := range entries {
		if attentionStateRank(e.state) < 99 {
			cands = append(cands, e)
		}
	}
	if len(cands) == 0 {
		w.lastAttentionKey = ""
		w.say(i18n.T("gotta.attention.none"))
		return false
	}
	sort.SliceStable(cands, func(i, j int) bool {
		ri, rj := attentionStateRank(cands[i].state), attentionStateRank(cands[j].state)
		if ri != rj {
			return ri < rj
		}
		return navAgentLess(cands[i], cands[j])
	})

	curIdx := -1
	at := w.ActiveTab()
	if at != nil && at.Focused != nil {
		for i, e := range cands {
			if e.tab == at && e.node == at.Focused {
				curIdx = i
				break
			}
		}
	}
	if curIdx < 0 && w.lastAttentionKey != "" {
		for i, e := range cands {
			if attentionEntryKey(e) == w.lastAttentionKey {
				curIdx = i
				break
			}
		}
	}
	pickIdx := 0
	if curIdx >= 0 {
		pickIdx = (curIdx + 1) % len(cands)
	}
	pick := cands[pickIdx]
	w.lastAttentionKey = attentionEntryKey(pick)
	switch {
	case pick.daemonAgentID != "":
		w.ReattachBackgroundAgent(pick.daemonHost, pick.daemonAgentID)
	case pick.daemonPaneID != "":
		w.ReattachBackgroundPane(pick.daemonHost, pick.daemonPaneID)
	case pick.tab != nil:
		w.Activate(pick.ti)
		pick.tab.Focused = pick.node
		if pick.node != nil && pick.node.Leaf != nil {
			if foc, ok := pick.node.Leaf.(interface{ Focus() }); ok {
				foc.Focus()
			}
		}
		w.changed()
	}
	return true
}

// checkCLIAgentNotifications detects CLI/terminal agent state transitions into
// blocked/done/error (via OSC 7501 or screen rules) and fires desktop
// notifications gated by Notifications.Enabled && Notifications.OnCLIAgent and
// active window/pane focus. UI thread only.
func (w *Workspace) checkCLIAgentNotifications() {
	if w.cliAgentPrev == nil {
		w.cliAgentPrev = map[*PaneNode]string{}
	}
	live := map[*PaneNode]bool{}
	nc := settings.Current().Values().Notifications
	for _, tb := range w.Tabs {
		if tb == nil {
			continue
		}
		for _, n := range tb.Leaves() {
			if n == nil || n.Leaf == nil {
				continue
			}
			// Structured AgentSessionPane handles its own notifications.
			if _, isStruct := n.Leaf.(*AgentSessionPane); isStruct {
				continue
			}
			live[n] = true
			ag := w.navAgentFor(tb, n)
			curState := ""
			if ag != nil {
				curState = strings.ToLower(strings.TrimSpace(ag.state))
			}
			prevState, seen := w.cliAgentPrev[n]
			w.cliAgentPrev[n] = curState
			if curState == "" || curState == prevState {
				continue
			}
			if !nc.Enabled || !nc.OnCLIAgent {
				continue
			}
			if w.isLeafFocusedAndWindowFocused(tb, n) {
				continue
			}
			var shouldNotify bool
			urgency := notify.UrgencyNormal
			switch curState {
			case "blocked":
				shouldNotify = nc.OnApproval
				urgency = notify.UrgencyCritical
			case "error":
				shouldNotify = nc.OnError
				urgency = notify.UrgencyCritical
			case "done":
				shouldNotify = nc.OnTurnDone && (!seen || prevState == "working" || prevState == "blocked" || prevState == "")
				urgency = notify.UrgencyNormal
			}
			if !shouldNotify {
				continue
			}
			title := strings.TrimSpace(ag.name)
			if n.DaemonLabel != "" {
				title = n.DaemonLabel
			} else if tb.Title() != "" && title != "" {
				title = title + " · " + tb.Title()
			} else if title == "" {
				title = tb.Title()
			}
			body := strings.TrimSpace(stripInlineBackticks(ag.msg))
			if body == "" {
				body = agentStateLabel(curState)
			}
			notify.Send(notify.Event{
				Kind:    notify.KindCLIAgent,
				Title:   title,
				Body:    body,
				Urgency: urgency,
				Sound:   nc.Sound,
			})
		}
	}
	for n := range w.cliAgentPrev {
		if !live[n] {
			delete(w.cliAgentPrev, n)
		}
	}
}

// navAgentLess is the list's order: the state that needs a person first,
// and inside one state the agent a core was told about outranks the one
// whose screen we read ourselves — a program reporting its own state beats
// our reading of it, and both beat a guess.
func navAgentLess(a, b navAgentEntry) bool {
	ra, rb := navAgentRank(a), navAgentRank(b)
	if ra != rb {
		return ra < rb
	}
	if a.screen != b.screen {
		return !a.screen // told before read
	}
	if a.name != b.name {
		return a.name < b.name
	}
	return a.where < b.where // two agents, one name: a stable order
}

// navPaneWhere returns the machine or context a pane runs in.
func (w *Workspace) navPaneWhere(t *Tab, n *PaneNode) string {
	return navAgentWhere(n)
}

func localSourceName() string {
	return i18n.T("gotta.status.local")
}

// navAgentWhere names the machine a plain pane's agent lives on.
func navAgentWhere(n *PaneNode) string {
	if n != nil && n.DaemonHost != "" && n.DaemonHost != "local" {
		return n.DaemonHost
	}
	tp, ok := n.Leaf.(*termview.Pane)
	if !ok || tp.Sess == nil {
		return ""
	}
	switch {
	case tp.Sess.SSHHost != "":
		return tp.Sess.SSHHost
	case tp.Sess.InlineSSH() != nil:
		if ih := tp.Sess.InlineSSH(); ih.Host != "" {
			return ih.Host
		}
		return "ssh"
	case strings.HasPrefix(tp.Sess.ShellID(), "wsl:"):
		return strings.TrimPrefix(tp.Sess.ShellID(), "wsl:")
	}
	return localSourceName()
}

// navAgentsSplit lays the tree over the list with mygo's own draggable
// divider between them: dragging it up gives the list the panel, which is
// what a person watching four agents at once does.
func (w *Workspace) navAgentsSplit(c *ui.Context, u *ui.Theme, tree func()) {
	if w.treePct == 0 {
		w.treePct = 75
	}
	scroll := func(body func()) {
		ui.Scroll(c).Grow(1).Shrink(1).MinHeight(0).FillWidth().ClipY().Children(func() {
			ui.Column(c).FillWidth().Children(body)
		})
	}
	rows := w.navAgentEntries()
	defOpen := len(rows) > 0
	if !w.foldOpen(outlineSectAgents, defOpen) {
		// Compact resting bar when folded or idle: no empty 25% reserve.
		scroll(tree)
		ui.Box(c).Height(1).FillWidth().Shrink(0).Background(theme.ChromeDivider(u))
		w.navAgentsHead(c, u, rows, false, defOpen)
		return
	}
	uiSplitPercent(c, &w.treePct, &w.navSplit, splitOpts{
		vertical: true,
		width:    1,
		color:    theme.ChromeDivider(u),
	},
		func() { scroll(tree) },
		func() {
			ui.Column(c).Grow(1).Shrink(1).MinHeight(0).FillWidth().Children(func() {
				w.navAgentsHead(c, u, rows, true, defOpen)
				ui.Scroll(c).Grow(1).Shrink(1).MinHeight(0).FillWidth().ClipY().TrackScroll(&w.agentsScroll).Children(func() {
					ui.Column(c).FillWidth().Children(func() { w.navAgentsBody(c, u, rows) })
				})
			})
		}).Grow(1).Shrink(1).MinHeight(0).FillWidth()
}

// navAgents draws the folded/inline Agents section: its head and, if open, its body.
func (w *Workspace) navAgents(c *ui.Context, u *ui.Theme) {
	rows := w.navAgentEntries()
	defOpen := len(rows) > 0
	head := w.foldOpen(outlineSectAgents, defOpen)
	w.navAgentsHead(c, u, rows, head, defOpen)
	if !head {
		return
	}
	w.navAgentsBody(c, u, rows)
}

func (w *Workspace) navAgentsHead(c *ui.Context, u *ui.Theme, rows []navAgentEntry, open, defOpen bool) {
	blocked := 0
	for _, r := range rows {
		if r.state == "blocked" {
			blocked++
		}
	}
	ui.Box(c).FillWidth().Shrink(0).Children(func() {
		navRow(c, navRowSpec{
			height: navRowHHead,
			bg:     func(navRowState) ui.Color { return navAgentsHead },
			click:  func() { w.toggleOutlineFold(outlineSectAgents, defOpen) },
			build: func(navRowState) {
				navCaret(c, u, open, func() { w.toggleOutlineFold(outlineSectAgents, defOpen) })
				ui.Text(c, i18n.T("gotta.outline.agents")).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(600).
					TextColor(u.Text.Alpha(0.85)).Grow(1).Shrink(0.2).MinWidth(64)
				if blocked > 0 {
					errCol := theme.StatusError(u)
					ui.Row(c).Height(18).Padding(0, 6).Radius(4).Justify(ui.Center).AlignItems(ui.Center).
						Background(errCol.Alpha(0.16)).Border(1, errCol.Alpha(0.32)).
						Shrink(3).Children(func() {
						ui.Text(c, fmt.Sprintf("%d %s", blocked, i18n.T("gotta.outline.blocked"))).
							FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).TextColor(errCol).SingleLine().
							ContentTransition(numericRollTransition())
					})
				} else if len(rows) > 0 {
					navCountChip(c, u, theme.StatusIdle(u), len(rows), false, "")
				}
				ab := ui.Row(c).Size(20, 20).Radius(4).Justify(ui.Center).AlignItems(ui.Center).
					Cursor(ui.CursorPointer).Tooltip(i18n.T("gotta.agent.launch_title")).
					Label(i18n.T("gotta.agent.launch_title")).Shrink(3)
				abBg := ui.Transparent
				if ab.Hovered() {
					abBg = u.Text.Alpha(0.1)
				}
				animHoverBg(ab, "bg", abBg).PopoverMenuButton(w.agentsAddMenu).Children(func() {
					ui.Icon(c, icons.Plus).Size(12, 12).TextColor(u.TextMuted)
				})
			},
		})
	})
}

func (w *Workspace) navAgentsBody(c *ui.Context, u *ui.Theme, rows []navAgentEntry) {
	if len(rows) == 0 {
		if w.outlineQ() != "" {
			w.outlineHint(c, u, i18n.T("gotta.outline.no_match"))
			return
		}
		w.outlineHint(c, u, i18n.T("gotta.outline.no_agents"))
		return
	}
	for _, r := range rows {
		w.navAgentRow(c, u, r)
	}
}

// navAgentTitle returns the single-line headline for an agent row: the
// agent's live message/task when present, else a pane/tab fallback, else
// the agent type name. Literal markdown backticks are stripped for clean UI.
func navAgentTitle(msg, fallback, agentName string) string {
	if s := strings.TrimSpace(stripInlineBackticks(msg)); s != "" {
		return s
	}
	if s := strings.TrimSpace(stripInlineBackticks(fallback)); s != "" {
		return s
	}
	return strings.TrimSpace(stripInlineBackticks(agentName))
}

// navAgentTooltip formats a concise hover tip carrying the agent type,
// state, machine and full message.
func navAgentTooltip(name, state, where, msg string) string {
	var parts []string
	if t := strings.TrimSpace(name); t != "" {
		parts = append(parts, t)
	}
	if s := agentStateLabel(state); s != "" {
		parts = append(parts, s)
	} else if t := strings.TrimSpace(state); t != "" {
		parts = append(parts, t)
	}
	if t := strings.TrimSpace(where); t != "" {
		parts = append(parts, t)
	}
	head := strings.Join(parts, " · ")
	m := strings.TrimSpace(stripInlineBackticks(msg))
	if m == "" || strings.EqualFold(m, strings.TrimSpace(name)) {
		return head
	}
	if head == "" {
		return m
	}
	return head + " — " + m
}

// navAgentIcon renders the agent type's monochrome icon tinted to its
// state color, preserving the agent name as an accessibility/test label
// when the visible title does not already repeat it.
func navAgentIcon(c *ui.Context, agentName, visibleTitle string, size float32, col ui.Color) {
	ic := ui.Icon(c, icons.ForAgent(agentName)).Size(size, size).TextColor(col).Shrink(0)
	if name := strings.TrimSpace(agentName); name != "" && !strings.EqualFold(strings.TrimSpace(visibleTitle), name) {
		ic.Label(name)
	}
}

// navAgentRow renders a single compact agent row: an agent-type icon
// tinted with its state color followed by the task/title in the same
// state color (and the machine tag on the right when present).
func (w *Workspace) navAgentRow(c *ui.Context, u *ui.Theme, r navAgentEntry) {
	activate := func() {
		switch {
		case r.daemonAgentID != "":
			w.ReattachBackgroundAgent(r.daemonHost, r.daemonAgentID)
		case r.daemonPaneID != "":
			w.ReattachBackgroundPane(r.daemonHost, r.daemonPaneID)
		case r.mux != nil && r.muxChild != nil:
			w.muxJump(c, r.ti, r.tab, r.node, r.mux, *r.muxChild)
		case r.tab != nil:
			w.Activate(r.ti)
			r.tab.Focused = r.node
			r.node.hnd.Focus(c)
			w.changed()
		}
	}
	title := navAgentRowTitle(r)
	stateCol := navAgentColorFor(u, r.state)
	brandCol := agentBrandColor(u, r.name)
	stateLbl := ""
	if r.msg == "" {
		stateLbl = agentStateLabel(r.state)
	}
	var menu func(*ui.Menu)
	if r.daemonAgentID != "" || r.daemonPaneID != "" {
		row := r
		menu = func(m *ui.Menu) {
			if m.Item(i18n.T("gotta.daemon.reattach")).Chosen() {
				activate()
			}
			m.Separator()
			if m.Item(i18n.T("gotta.daemon.kill_bg")).Chosen() {
				if row.daemonAgentID != "" {
					w.KillBackgroundAgent(row.daemonHost, row.daemonAgentID)
				} else if row.daemonPaneID != "" {
					w.KillBackgroundPane(row.daemonHost, row.daemonPaneID)
				}
			}
		}
	}
	pgState, pgPct := 0, -1
	if r.node != nil {
		pgState, pgPct = w.paneProgress(r.node)
	} else if r.daemonPaneID != "" {
		pgState, pgPct = w.daemonPaneProgress(r.daemonHost, r.daemonPaneID)
	}
	ui.Box(c).FillWidth().Padding(1, 6, 1, 6).Children(func() {
		ui.Box(c).FillWidth().Radius(7).Clip().Children(func() {
			navRow(c, navRowSpec{
				height: 28,
				indent: 6,
				click:  activate,
				menu:   menu,
				tip:    navAgentTooltip(r.name, r.state, r.where, firstNonEmpty(r.msg, title)),
				bg: func(s navRowState) ui.Color {
					if s.hover {
						return theme.PillHover(u)
					}
					if r.state == "blocked" {
						return stateCol.Alpha(0.08)
					}
					return ui.Transparent
				},
				build: func(navRowState) {
					navAgentIcon(c, r.name, title, 14, brandCol)
					textCol := u.Text.Alpha(0.92)
					if r.state == "idle" {
						textCol = u.TextMuted
					}
					ui.Text(c, title).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(500).TextColor(textCol).
						SingleLine().Ellipsis("…").Grow(1).Shrink(0.2).MinWidth(48)
					if stateLbl != "" {
						ui.Text(c, stateLbl).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(stateCol).
							SingleLine().Shrink(2)
					}
					if r.where != "" {
						ui.Text(c, r.where).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted.Alpha(0.68)).
							SingleLine().Ellipsis("…").Shrink(3)
					}
					renderStatusDot(c, u, r.state)
				},
			})
			renderProgressBar(c, u, pgState, pgPct)
		})
	})
}

func (w *Workspace) agentsAddMenu(m *ui.Menu) {
	var foc *PaneNode
	if at := w.ActiveTab(); at != nil {
		foc = at.Focused
	}
	tID, dir := w.activeProjectTargetAndDir(foc)
	if tID == "" {
		tID = "local"
	}
	if dir == "" || dir == "." {
		if tID == "local" {
			dir = ensureScratchProjectDir()
		} else {
			_, dir = w.suggestedCwdForTarget(tID)
		}
	}
	agents := w.projectQuickAgents(tID)
	for _, preset := range agents {
		preset := preset
		if m.Item(preset.Name).Chosen() {
			w.launchQuickSession(LaunchAgentRequest{
				TargetID:  tID,
				AgentID:   preset.ID,
				Cwd:       dir,
				Placement: "tab",
			}, false, false)
		}
	}
	if len(agents) > 0 {
		m.Separator()
	}
	if m.Item(i18n.T("gotta.newsession.title") + "…").Chosen() {
		w.OpenNewSession(tID, dir)
	}
	if m.Item(i18n.T("gotta.skill.setup_btn")).Chosen() {
		w.RunSkillSetup(nil)
	}
}
