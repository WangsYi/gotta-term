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
	"gotta/internal/fonts"
	"gotta/internal/hc"
	"gotta/internal/i18n"
	"gotta/internal/icons"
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
	// A reported agent is a core's terminal: src and term are set, and
	// clicking brings that terminal's pane up.
	src  *herdrSource
	term hc.Terminal
	// An agent read off a screen belongs to a pane in this window: ti and
	// node are set, and clicking focuses it the way a tree row does. For an
	// agent inside a herdr multiplexer pane, mux and muxChild jump directly.
	ti       int
	node     *PaneNode
	tab      *Tab
	mux      *muxState
	muxChild *muxChild

	name  string
	state string
	// msg is the line under the name: what the agent says it is doing.
	// The core's own note wins; failing that the agent's own title, which
	// is where many put the task — dropping it left the row a dot, a name
	// and a colour and nothing to read.
	msg string
	// where is the machine the agent sits on — a core's name for a
	// reported row, the pane's host for one read off a screen. Without it
	// two agents with one name are one list of duplicates.
	where string
	// screen marks a row whose agent and state came from reading the
	// pane's own screen with herdr's rules, rather than from a core that
	// was told by the program.
	screen bool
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

// navAgentEntries collects both kinds and puts them in watching order.
func (w *Workspace) navAgentEntries() []navAgentEntry {
	q := w.outlineQ()
	var rows []navAgentEntry
	// The core's terminals: everything live that has something to say. A
	// shell with nothing to report is not an agent — the list is for
	// programs that carry a status, so a plain prompt with a foreground
	// name never shows up here.
	for _, src := range w.srcs.all() {
		hs, ok := src.(*herdrSource)
		if !ok || hs.sub == nil {
			continue
		}
		for _, term := range hs.terms() {
			if term.State != "live" || (term.Status == nil && !term.Reported) {
				continue
			}
			// The same rule the tree row reads: a shell with a command in it
			// is not an agent, and the list must not disagree with the row
			// above it. reportedAgentWithTask resolves Status.Msg, Status.Title,
			// live screen activity/prompt, Kind, term.Title, Name and Progress.
			name, state, detail, ok := reportedAgentWithTask(&term, w.hcTask[hcTaskKey(hs.Key(), term.Address)])
			if !ok {
				continue
			}
			if !outlineHit(q, term.DisplayName(), term.Address, name, state, hs.Name(), detail) {
				continue
			}
			rows = append(rows, navAgentEntry{
				src: hs, term: term, name: name,
				state: state, msg: detail,
				where: hs.Name(),
			})
		}
	}
	// The window's own panes, minus the ones the core already spoke for:
	// a client tab's terminal is listed above, and listing it twice would
	// make the same agent two rows with two different truths.
	for ti, t := range w.Tabs {
		if t == nil {
			continue
		}
		for _, n := range t.Leaves() {
			if n == nil {
				continue
			}
			if _, term := w.navTermWithSource(t, n); navCoreOwnsPane(term) {
				// The core owns this pane's state (reported or cleared/ended):
				// Loop 1 above lists it if an agent is active; never fall
				// through to stale local OSC 7501/screen guesses or local host.
				continue
			}
			where := w.navPaneWhere(t, n)
			if st := w.muxStates[n]; st != nil && st.Kind == "herdr" {
				for _, ch := range st.Children {
					if (ch.Kind != "agent" && ch.Agent == "") || ch.State == "" {
						continue
					}
					name := muxAgentDisplayName(ch)
					if name == "" || !outlineHit(q, name, ch.State, ch.Msg, ch.Label, where) {
						continue
					}
					chCopy := ch
					rows = append(rows, navAgentEntry{
						ti: ti, node: n, tab: t,
						mux: st, muxChild: &chCopy,
						name: name, state: ch.State, msg: ch.Msg,
						where: where,
					})
				}
				continue
			}
			a := w.navAgentFor(t, n)
			if a == nil || a.name == "" || !outlineHit(q, a.name, a.state, a.msg, where) {
				continue
			}
			rows = append(rows, navAgentEntry{
				ti: ti, node: n, tab: t,
				name: a.name, state: a.state, msg: a.msg,
				// A pane row that the program itself spoke is told, not
				// read: it belongs with the core's rows in the list, above
				// the ones this app recognised from pixels.
				screen: !a.told,
				where:  where,
			})
		}
	}
	sort.SliceStable(rows, func(i, j int) bool { return navAgentLess(rows[i], rows[j]) })
	return rows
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

// navPaneWhere returns the machine a pane runs on, preferring any owning
// herdr source (whose bridge pane runs local `hc attach` even when the core
// itself lives over SSH) before inspecting the pane's local session.
func (w *Workspace) navPaneWhere(t *Tab, n *PaneNode) string {
	if n != nil && n.Source != "" {
		if src := w.srcs.get(n.Source); src != nil {
			if name := src.Name(); name != "" {
				return name
			}
		}
	}
	if srcKey, _ := w.navTermWithSource(t, n); srcKey != "" {
		if src := w.srcs.get(srcKey); src != nil {
			if name := src.Name(); name != "" {
				return name
			}
		}
	}
	if t != nil && t.Space != "" {
		if sp := w.spaceOf(t.Space); sp != nil && sp.Source != "" {
			if src := w.srcs.get(sp.Source); src != nil {
				if name := src.Name(); name != "" {
					return name
				}
			}
		}
	}
	return navAgentWhere(n)
}

// navAgentWhere names the machine a plain pane's agent lives on. A client
// pane never comes here — its terminal is listed by the core that owns it
// and carries that core's name instead.
func navAgentWhere(n *PaneNode) string {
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
	if !w.foldOpen(outlineSectAgents, true) {
		// Folded: nothing to drag and nothing to read, so the tree takes
		// the panel and the section's head sits at the bottom.
		scroll(tree)
		w.navAgents(c, u)
		return
	}
	uiSplitPercent(c, &w.treePct, &w.navSplit, splitOpts{
		vertical: true,
		width:    1,
		color:    theme.ChromeDivider(u),
	},
		func() { scroll(tree) },
		func() {
			// Pin the Agents section header above the scroll area so scrolling
			// long agent lists never pushes the section title out of sight.
			rows := w.navAgentEntries()
			ui.Column(c).Grow(1).Shrink(1).MinHeight(0).FillWidth().Children(func() {
				w.navAgentsHead(c, u, rows, true)
				ui.Scroll(c).Grow(1).Shrink(1).MinHeight(0).FillWidth().ClipY().TrackScroll(&w.agentsScroll).Children(func() {
					ui.Column(c).FillWidth().Children(func() { w.navAgentsBody(c, u, rows) })
				})
			})
		}).Grow(1).Shrink(1).MinHeight(0).FillWidth()
}

// navAgents draws the folded/inline Agents section: its head and, if open, its body.
func (w *Workspace) navAgents(c *ui.Context, u *ui.Theme) {
	rows := w.navAgentEntries()
	head := w.foldOpen(outlineSectAgents, true)
	w.navAgentsHead(c, u, rows, head)
	if !head {
		return
	}
	w.navAgentsBody(c, u, rows)
}

func (w *Workspace) navAgentsHead(c *ui.Context, u *ui.Theme, rows []navAgentEntry, open bool) {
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
			click:  func() { w.toggleOutlineFold(outlineSectAgents, true) },
			build: func(navRowState) {
				navCaret(c, u, open, func() { w.toggleOutlineFold(outlineSectAgents, true) })
				ui.Text(c, i18n.T("gotta.outline.agents")).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(600).
					TextColor(u.Text.Alpha(0.85)).Grow(1).Shrink(0.2).MinWidth(64)
				if blocked > 0 {
					ui.Row(c).Height(18).Padding(0, 6).Radius(4).Justify(ui.Center).AlignItems(ui.Center).
						Background(ui.Hex("#e05561").Alpha(0.16)).Border(1, ui.Hex("#e05561").Alpha(0.32)).
						Shrink(3).Children(func() {
						ui.Text(c, fmt.Sprintf("%d %s", blocked, i18n.T("gotta.outline.blocked"))).
							FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).TextColor(ui.Hex("#e05561")).SingleLine()
					})
				} else if len(rows) > 0 {
					navCountChip(c, u, ui.Hex("#7d8794"), len(rows), false, "")
				}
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
// the agent type name.
func navAgentTitle(msg, fallback, agentName string) string {
	if s := strings.TrimSpace(msg); s != "" {
		return s
	}
	if s := strings.TrimSpace(fallback); s != "" {
		return s
	}
	return strings.TrimSpace(agentName)
}

// navAgentTooltip formats a concise hover tip carrying the agent type,
// state, machine and full message.
func navAgentTooltip(name, state, where, msg string) string {
	var parts []string
	for _, s := range []string{name, state, where} {
		if t := strings.TrimSpace(s); t != "" {
			parts = append(parts, t)
		}
	}
	head := strings.Join(parts, " · ")
	m := strings.TrimSpace(msg)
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
		w.restoreSpace = ""
		switch {
		case r.src != nil:
			w.jumpToTerm(r.src, r.term.Address)
		case r.mux != nil && r.muxChild != nil:
			w.muxJump(c, r.ti, r.tab, r.node, r.mux, *r.muxChild)
		case r.tab != nil:
			w.Activate(r.ti)
			r.tab.Focused = r.node
			r.node.hnd.Focus(c)
			w.changed()
		}
	}
	title := navAgentTitle(r.msg, "", r.name)
	col := navAgentColor(r.state)
	navRow(c, navRowSpec{
		height: navRowHPane,
		indent: 6,
		click:  activate,
		tip:    navAgentTooltip(r.name, r.state, r.where, r.msg),
		menu: func(m *ui.Menu) {
			if r.src != nil {
				w.navAgentMenu(m, r)
			}
		},
		bg: func(s navRowState) ui.Color {
			if s.hover {
				return col.Alpha(navWHover + 0.04)
			}
			return col.Alpha(navWAgent * 0.6)
		},
		build: func(navRowState) {
			navAgentIcon(c, r.name, title, 14, col)
			ui.Text(c, title).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(500).TextColor(col).
				SingleLine().Ellipsis("…").Grow(1).Shrink(0.2).MinWidth(48)
			if r.where != "" {
				// Whose machine, at the right, dim: the list's rows carry
				// titles, and a machine tag tells two agents apart.
				ui.Text(c, r.where).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted.Alpha(0.62)).
					SingleLine().Ellipsis("…").Shrink(3)
			}
		},
	})
}

// navAgentMenu is a reported agent's menu: bring it up, or end it. The
// ending is the one that loses work, so it is asked for.
func (w *Workspace) navAgentMenu(m *ui.Menu, r navAgentEntry) {
	src, addr := r.src, r.term.Address
	if m.Item(i18n.T("gotta.outline.open")).Chosen() {
		w.jumpToTerm(src, addr)
	}
	if m.Item(i18n.T("gotta.outline.end_terminal")).Chosen() {
		w.askClose(i18n.T("gotta.outline.end_terminal"), i18n.T("gotta.outline.ends_terminal"),
			i18n.T("gotta.outline.end_terminal_yes"), 1, func() {
				go func() {
					err := src.Act(Ref{Source: src.Key(), Term: addr}, Action{Kind: ActionKill})
					w.post(func() {
						if err != nil {
							w.srcErr = err.Error()
						}
						w.changed()
					})
				}()
			})
	}
}
