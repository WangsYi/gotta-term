package workspace

import (
	"context"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/herdr"
	"gotta/internal/session"
	"gotta/internal/termview"
	"gotta/internal/theme"
)

// herdrEnabled gates the remote herdr integration. The protocol layer
// and the pane bridge work, but the interactive client is not fit to
// use yet — so its entry points (SSH menu, command palette, keymap
// action) are hidden instead of shipping something broken. Flip this
// to true to bring them all back; nothing else needs changing.
const herdrEnabled = false

// actionEnabled reports whether a keymap action has a working UI
// behind it, so the palette and the keybinding list can skip the rest.
func actionEnabled(action string) bool {
	if action == "herdr:connect" {
		return herdrEnabled
	}
	return true
}

// herdrFetch connects and reads a server's snapshot; a test stubs it,
// having no ssh host to talk to.
var herdrFetch = func(host, name string) (*herdr.Client, *herdr.Snapshot, error) {
	c, err := herdr.Connect(host, name)
	if err != nil {
		return nil, nil, err
	}
	snap, err := c.Snapshot()
	if err != nil {
		return nil, nil, err
	}
	return c, snap, nil
}

// herdrBridgePane builds the pane behind one server-side terminal; a
// test stubs it so no process is spawned. It is assigned in init: the
// default reads back into the pane menu, and a package var that
// referred to it directly would be an initialization cycle.
var herdrBridgePane func(w *Workspace, c *herdr.Client, paneID string) (PaneContent, error)

func init() {
	herdrBridgePane = func(w *Workspace, c *herdr.Client, paneID string) (PaneContent, error) {
		self, err := os.Executable()
		if err != nil {
			return nil, err
		}
		// Control, not observe: the pane is meant to be typed into, and
		// the controller is the client that owns input *and* resize — an
		// observer could only watch a viewport it is not allowed to change.
		args := []string{self, "--herdr-bridge", "--host", c.Host, "--pane", paneID, "--bin", c.Bin, "--takeover"}
		if c.Session != "" {
			args = append(args, "--session", c.Session)
		}
		return w.newBridgePane(self, args)
	}
}

// herdrLiveEvery is the server poll interval of the live view. A herdr
// snapshot is a cheap socket read on the far side; two seconds is
// fast enough to see an agent go blocked while staying one cheap ssh
// stream instead of a connection per poll.
const herdrLiveEvery = 2 * time.Second

// herdrHealDelay waits out a blip before reattaching a lost pane; a
// test shortens it.
var herdrHealDelay = 700 * time.Millisecond

// herdrWatch starts the live snapshot stream; a test stubs it so no
// ssh is dialed. stop must end the stream.
var herdrWatch = func(c *herdr.Client, every time.Duration, onSnap func(*herdr.Snapshot), onErr func(error)) (stop func()) {
	done := make(chan struct{})
	cancelStream := make(chan struct{})
	go func() {
		defer close(done)
		delay := time.Second
		for {
			select {
			case <-cancelStream:
				return
			default:
			}
			err := c.Watch(newStopCtx(cancelStream), every, onSnap)
			select {
			case <-cancelStream:
				return
			default:
			}
			if err != nil && onErr != nil {
				onErr(err)
			}
			// The stream dropped (sleep, network, server restart):
			// back off, then reattach — a mirror that dies quietly is
			// worse than one that reconnects.
			select {
			case <-cancelStream:
				return
			case <-time.After(delay):
			}
			if delay < 8*time.Second {
				delay *= 2
			}
		}
	}()
	return func() {
		close(cancelStream)
		<-done
	}
}

// newBridgePane runs this binary in bridge mode as the pane's process:
// a raw terminal, since the frames already are the rendered screen.
func (w *Workspace) newBridgePane(self string, args []string) (PaneContent, error) {
	sess, err := session.NewRaw(self, args, 120, 32)
	if err != nil {
		return nil, err
	}
	p, err := termview.NewOn(sess, w.CurrentTheme())
	if err != nil {
		sess.Close()
		return nil, err
	}
	w.wireTerminalPane(p)
	return p, nil
}

// herdrUI is one tab's live view of a server: the snapshot it renders
// from, where in it the user is, and the handles it needs to act on
// the server rather than only watch it.
type herdrUI struct {
	c    *herdr.Client
	snap *herdr.Snapshot
	ws   string // selected workspace
	tab  string // selected tab inside it
	on   *Tab   // the tab this draws into
	err  string // last switch/refresh failure, shown on the bar

	// ids maps each local pane back to the server pane it mirrors —
	// what a split, a close or a mouse report has to name.
	ids map[PaneContent]string

	// expected holds panes this client is closing on purpose, so their
	// exit is not mistaken for a dropped stream.
	expected map[PaneContent]bool

	stop func() // stops the live snapshot stream

	// notice is a transient line the bar shows when an agent goes
	// blocked; noticeAt starts its fade and blocked counts them.
	notice   string
	noticeAt time.Time
	blocked  int
	// heals counts reattachments in the current window: a terminal
	// another client keeps taking back must not be fought over.
	heals     int
	healsFrom time.Time
	lastSnap  time.Time
	connected bool
}

// herdrTabState is the server view a tab carries, when it is that tab.
func (w *Workspace) herdrTabState(t *Tab) *herdrUI {
	if w.herdr == nil || w.herdr.on != t {
		return nil
	}
	return w.herdr
}

// OpenHerdr takes a server over inside one tab: every workspace, every
// tab and every pane of it reachable from the navigator above the
// panes, rather than one tab per workspace.
//
// Each pane is a bridge in control mode, so input and resize follow the
// pane like a native client. That displaces whatever client held that
// terminal before, which is the price of typing into it.
func (w *Workspace) OpenHerdr(host, name string) error {
	c, snap, err := herdrFetch(host, name)
	if err != nil {
		return err
	}
	return w.herdrApply(c, snap)
}

// herdrApply builds the tab for a snapshot already in hand. The fetch
// runs off the UI thread; this part must not.
func (w *Workspace) herdrApply(c *herdr.Client, snap *herdr.Snapshot) error {
	if snap.Empty() {
		return fmt.Errorf("herdr: no workspaces on %s — run `herdr` there once, or create one", c.Host)
	}
	ws := snap.FocusedWorkspaceID
	if snap.Workspace(ws) == nil {
		ws = snap.Workspaces[0].ID
	}
	hu := &herdrUI{c: c, snap: snap, ws: ws, connected: true, blocked: blockedCount(snap)}
	t := &Tab{bounds: map[*PaneNode]ui.Rect{}}
	if err := w.herdrFill(t, hu, ws, ""); err != nil {
		return err
	}
	t.Rename = herdrTitle(hu, ws, hu.tab)
	hu.on = t
	w.herdr = hu
	w.Tabs = append(w.Tabs, t)
	w.Active = len(w.Tabs) - 1
	hu.stop = herdrWatch(c, herdrLiveEvery,
		func(s *herdr.Snapshot) {
			w.post(func() {
				if w.herdr == hu {
					w.herdrSync(hu, s)
				}
			})
		},
		func(err error) {
			w.post(func() {
				if w.herdr == hu {
					hu.err = "live: " + err.Error()
					w.changed()
				}
			})
		})
	w.changed() // repaints; the invalidator is a no-op headless
	return nil
}

// herdrFill lays one herdr tab's panes into t, replacing what was
// there: the tree is rebuilt because the server decides its shape.
func (w *Workspace) herdrFill(t *Tab, hu *herdrUI, wsID, tabID string) error {
	rec := hu.snap.Workspace(wsID)
	if rec == nil {
		return fmt.Errorf("herdr: workspace %s is gone", wsID)
	}
	if tabID == "" {
		tabID = rec.ActiveTabID
	}
	if tabID == "" {
		if ts := hu.snap.TabsOf(wsID); len(ts) > 0 {
			tabID = ts[0].ID
		}
	}
	ids := map[PaneContent]string{}
	root, leaves, err := w.herdrTree(hu.c, hu.snap, tabID, func(p PaneContent, id string) { ids[p] = id })
	if err != nil {
		return err
	}
	prev := t.Root
	t.Root, t.Focused = root, firstLeaf(root)
	t.bounds = map[*PaneNode]ui.Rect{}
	for _, p := range leaves {
		pane := p
		id := ids[p]
		pane.OnExit(func() { w.post(func() { w.herdrPaneLost(t, hu, pane, id) }) })
	}
	hu.ws, hu.tab, hu.ids = wsID, tabID, ids
	// The old panes go only now: closing them first would blank the
	// pane for as long as the new bridges take to start.
	if prev != nil {
		for _, n := range nodeLeaves(prev) {
			hu.expectLost(n.Leaf)
			n.Leaf.Close()
		}
	}
	return nil
}

// expectLost marks a pane this client closes itself.
func (hu *herdrUI) expectLost(p PaneContent) {
	if hu.expected == nil {
		hu.expected = map[PaneContent]bool{}
	}
	hu.expected[p] = true
}

// herdrPaneLost heals a bridge that died: a dropped ssh stream, a
// server restart, a taken-over terminal. It rebuilds the tab from a
// fresh snapshot rather than letting the pane's exit close the tab —
// the loss is this client's connection, not the server's pane.
func (w *Workspace) herdrPaneLost(t *Tab, hu *herdrUI, pane PaneContent, id string) {
	if hu.expected[pane] {
		delete(hu.expected, pane)
		return
	}
	if w.herdr != hu || hu.on != t || !slices.Contains(w.Tabs, t) {
		return // the user closed this tab; nothing to heal
	}
	if time.Since(hu.healsFrom) > 10*time.Second {
		hu.heals, hu.healsFrom = 0, time.Now()
	}
	hu.heals++
	if hu.heals > 5 {
		hu.err = "pane " + id + " keeps closing — another client may own it"
		w.changed()
		return
	}
	hu.err = "pane " + id + " lost its stream — reconnecting"
	w.changed()
	go func() {
		time.Sleep(herdrHealDelay)
		snap, err := hu.c.Snapshot()
		w.post(func() {
			if w.herdr != hu {
				return
			}
			if err != nil {
				hu.err = err.Error()
				w.changed()
				return
			}
			w.herdrSync(hu, snap, true)
		})
	}()
}

// herdrSwitch points the tab at another workspace or tab of the same
// server, rebuilding the panes to match.
func (w *Workspace) herdrSwitch(wsID, tabID string) {
	hu := w.herdr
	if hu == nil || hu.on == nil {
		return
	}
	if err := w.herdrFill(hu.on, hu, wsID, tabID); err != nil {
		hu.err = err.Error()
		w.changed()
		return
	}
	hu.err = ""
	hu.on.Rename = herdrTitle(hu, wsID, hu.tab)
	w.herdrFocus(hu, wsID, hu.tab)
	w.changed()
}

// herdrFocus moves the server's own focus to where the user just went.
// herdr marks finished agent work as seen on focus, so a mirror that
// never reports it would leave the host showing work nobody reads.
func (w *Workspace) herdrFocus(hu *herdrUI, wsID, tabID string) {
	if wsID == "" {
		return
	}
	c := hu.c
	go func() {
		if err := c.FocusWorkspace(wsID); err != nil {
			return
		}
		if tabID != "" {
			_ = c.FocusTab(tabID)
		}
	}()
}

// herdrSync folds a new snapshot into a live tab. Panes are rebuilt
// only when the server's shape changed: a status or label change must
// not restart every bridge behind the tab.
func (w *Workspace) herdrSync(hu *herdrUI, snap *herdr.Snapshot, force ...bool) {
	prev := hu.snap
	hu.snap, hu.lastSnap, hu.connected = snap, time.Now(), true
	if n := herdrNotice(prev, snap); n != "" && n != hu.notice {
		hu.notice, hu.noticeAt = n, time.Now()
	}
	hu.blocked = blockedCount(snap)
	if snap.Empty() {
		hu.err = "the server has no workspaces — + opens one"
		w.changed()
		return
	}
	if snap.Workspace(hu.ws) == nil {
		next := snap.FocusedWorkspaceID
		if snap.Workspace(next) == nil {
			next = snap.Workspaces[0].ID
		}
		w.herdrSwitch(next, "")
		return
	}
	if snap.LayoutOf(hu.tab) == nil {
		w.herdrSwitch(hu.ws, "")
		return
	}
	rebuild := len(force) > 0 && force[0]
	if rebuild || !herdrSameShape(prev, snap, hu.tab) {
		if err := w.herdrFill(hu.on, hu, hu.ws, hu.tab); err != nil {
			hu.err = err.Error()
			w.changed()
			return
		}
	}
	hu.err = ""
	hu.on.Rename = herdrTitle(hu, hu.ws, hu.tab)
	w.changed()
}

// herdrSameShape reports whether two snapshots describe the same panes
// in the same tab. Ids in the server's order are the shape; geometry
// is not, since a mirrored tab lays itself out at the local width.
func herdrSameShape(a, b *herdr.Snapshot, tabID string) bool {
	if a == nil || b == nil {
		return false
	}
	la, lb := a.LayoutOf(tabID), b.LayoutOf(tabID)
	if la == nil || lb == nil {
		return la == nil && lb == nil
	}
	if len(la.Panes) != len(lb.Panes) {
		return false
	}
	for i := range la.Panes {
		if la.Panes[i].PaneID != lb.Panes[i].PaneID {
			return false
		}
	}
	return true
}

// herdrNotice reports an agent that just went blocked — the one state
// in herdr that means a person is being waited on. prev keeps the
// earlier line so a still-blocked agent does not re-announce itself.
func herdrNotice(prev, next *herdr.Snapshot) string {
	if next == nil {
		return ""
	}
	was := map[string]bool{}
	if prev != nil {
		for _, ws := range prev.Workspaces {
			if ws.AgentStatus == "blocked" {
				was[ws.ID] = true
			}
		}
	}
	for _, ws := range next.Workspaces {
		if ws.AgentStatus != "blocked" || was[ws.ID] {
			continue
		}
		name := ws.Label
		if name == "" {
			name = ws.ID
		}
		return "⚠ " + name + " is waiting for you"
	}
	return ""
}

// blockedCount is how many workspaces hold an agent that needs an
// answer, which is what the tab title and the bar's warning say.
func blockedCount(s *herdr.Snapshot) int {
	n := 0
	for _, ws := range s.Workspaces {
		if ws.AgentStatus == "blocked" {
			n++
		}
	}
	return n
}

// herdrRefresh re-reads the server off the UI thread, for the ⟳ button
// and after an action this client asked for.
func (w *Workspace) herdrRefresh() {
	hu := w.herdr
	if hu == nil {
		return
	}
	c := hu.c
	go func() {
		snap, err := c.Snapshot()
		w.post(func() {
			if w.herdr != hu {
				return // the tab closed while ssh was working
			}
			if err != nil {
				hu.err = err.Error()
				w.changed()
				return
			}
			w.herdrSync(hu, snap)
		})
	}()
}

// herdrOp runs one action against the server and refreshes: mutations
// go through herdr so the host, its other clients and this mirror stay
// one state, rather than this client editing its own copy.
func (w *Workspace) herdrOp(fn func(c *herdr.Client) error) {
	hu := w.herdr
	if hu == nil {
		return
	}
	c := hu.c
	go func() {
		err := fn(c)
		w.post(func() {
			if w.herdr != hu {
				return
			}
			if err != nil {
				hu.err = err.Error()
				w.changed()
			}
		})
		if err == nil {
			w.herdrRefresh()
		}
	}()
}

// herdrTitle names the tab after where it is: the workspace, plus the
// herdr tab's label when the workspace holds more than one, and a
// warning mark when an agent behind it is waiting on a person.
func herdrTitle(hu *herdrUI, wsID, tabID string) string {
	name := wsID
	ws := hu.snap.Workspace(wsID)
	if ws != nil && ws.Label != "" {
		name = ws.Label
	}
	if ts := hu.snap.TabsOf(wsID); len(ts) > 1 {
		for _, tb := range ts {
			if tb.ID == tabID {
				label := tb.Label
				if label == "" {
					label = tb.ID
				}
				name += " · " + label
				break
			}
		}
	}
	if hu.blocked > 0 {
		name = "⚠ " + name
	}
	return name
}

// herdrBar is the navigator: the server's workspaces, the selected
// workspace's tabs, the buttons that create and close them, and what
// the server is complaining about.
func (w *Workspace) herdrBar(c *ui.Context, th *theme.Theme, hu *herdrUI) {
	u := th.UI()
	ui.Row(c).Height(36).FillWidth().Gap(4).Padding(5, 10).AlignItems(ui.Center).
		Background(u.Surface).Children(func() {
			for _, ws := range hu.snap.Workspaces {
				hu.wsPill(c, th, w, ws)
			}
			if ui.Button(c, "+ ws").Tooltip("New workspace").Clicked() {
				w.herdrOp(func(cl *herdr.Client) error {
					_, err := cl.CreateWorkspace("", "")
					return err
				})
			}
			ui.Text(c, "│").TextColor(u.TextMuted).Padding(4, 0)
			for _, tb := range hu.snap.TabsOf(hu.ws) {
				hu.tabPill(c, th, w, tb)
			}
			if ui.Button(c, "+ tab").Tooltip("New tab").Clicked() {
				ws := hu.ws
				w.herdrOp(func(cl *herdr.Client) error {
					_, err := cl.CreateTab(ws, "")
					return err
				})
			}
			if ui.Button(c, "⟳").Tooltip("Refresh now").Clicked() {
				w.herdrRefresh()
			}
			if hu.blocked > 0 {
				ui.Box(c).Padding(2, 6).Radius(9).Background(ui.Hex("#3a2226")).Children(func() {
					ui.Textf(c, "⚠ %d blocked", hu.blocked).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(ui.Hex("#e05561"))
				})
			}
			if hu.notice != "" && time.Since(hu.noticeAt) < 12*time.Second {
				ui.Text(c, hu.notice).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(ui.Hex("#e05561"))
				c.After(500 * time.Millisecond) // let the notice expire
			}
			if hu.err != "" {
				ui.Text(c, hu.err).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(ui.Hex("#e05561"))
			}
		})
}

// wsPill is one workspace: its agent dot, its label, a click to switch
// and a right-click menu that closes it. The label itself carries the
// click, since an event lands on the innermost element that wants it.
func (hu *herdrUI) wsPill(c *ui.Context, th *theme.Theme, w *Workspace, ws herdr.WorkspaceRecord) {
	u := th.UI()
	name := ws.Label
	if name == "" {
		name = ws.ID
	}
	if ws.ID == hu.ws {
		name = "▸ " + name
	}
	activate := func(ev ui.InputEvent) bool {
		// Take the press too: a released pointer only lands on the
		// element that held the press, and this has no drag of its own.
		switch ev.Kind {
		case ui.InputPointerDown:
			return true
		case ui.InputPointerUp:
			w.herdrSwitch(ws.ID, "")
			return true
		}
		return false
	}
	menu := func(m *ui.Menu) {
		if m.Item("New tab here").Chosen() {
			wsID := ws.ID
			w.herdrOp(func(cl *herdr.Client) error {
				_, err := cl.CreateTab(wsID, "")
				return err
			})
		}
		if m.Item("Rename…").Chosen() {
			hu.renameAsk(w, "workspace", ws.ID, ws.Label)
		}
		m.Separator()
		if m.Item("Close workspace").Chosen() {
			wsID := ws.ID
			w.herdrOp(func(cl *herdr.Client) error { return cl.CloseWorkspace(wsID) })
		}
	}
	ui.Row(c).Gap(3).AlignItems(ui.Center).Padding(1, 4).Radius(4).Cursor(ui.CursorPointer).
		HandleInput(activate).ContextMenu(menu).Children(func() {
		// A bare Text has no width inside a row, so the status marker
		// gets a box of its own to sit in.
		ui.Box(c).Width(12).Height(18).Children(func() {
			ui.Text(c, agentDot(ws.AgentStatus)).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(agentColor(ws.AgentStatus))
		})
		ui.Text(c, name).TextColor(u.Text).HandleInput(activate).ContextMenu(menu)
	})
}

// tabPill is one herdr tab inside the selected workspace.
func (hu *herdrUI) tabPill(c *ui.Context, th *theme.Theme, w *Workspace, tb herdr.TabRecord) {
	u := th.UI()
	name := tb.Label
	if name == "" {
		name = tb.ID
	}
	if tb.ID == hu.tab {
		name = "• " + name
	}
	activate := func(ev ui.InputEvent) bool {
		switch ev.Kind {
		case ui.InputPointerDown:
			return true
		case ui.InputPointerUp:
			w.herdrSwitch(hu.ws, tb.ID)
			return true
		}
		return false
	}
	menu := func(m *ui.Menu) {
		if m.Item("Rename…").Chosen() {
			hu.renameAsk(w, "tab", tb.ID, tb.Label)
		}
		if m.Item("Close tab").Chosen() {
			id := tb.ID
			w.herdrOp(func(cl *herdr.Client) error { return cl.CloseTab(id) })
		}
	}
	ui.Row(c).Gap(3).AlignItems(ui.Center).Padding(1, 4).Radius(4).Cursor(ui.CursorPointer).
		HandleInput(activate).ContextMenu(menu).Children(func() {
		ui.Box(c).Width(12).Height(18).Children(func() {
			ui.Text(c, agentDot(tb.AgentStatus)).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(agentColor(tb.AgentStatus))
		})
		ui.Text(c, name).TextColor(u.Text).HandleInput(activate).ContextMenu(menu)
	})
}

// renameAsk opens the one-field dialog the workspace already has for
// git and ssh prompts, and renames server state through it.
func (hu *herdrUI) renameAsk(w *Workspace, kind, id, current string) {
	w.promptText("Rename "+kind+" "+id, current, "Rename", func(v string) {
		v = strings.TrimSpace(v)
		if v == "" || v == current {
			return
		}
		w.herdrOp(func(cl *herdr.Client) error {
			if kind == "workspace" {
				return cl.RenameWorkspace(id, v)
			}
			return cl.RenameTab(id, v)
		})
	})
}

// herdrPaneMenu is the pane menu of a mirrored tab: the actions go to
// the server, so splitting or closing here splits or closes there.
func (w *Workspace) herdrPaneMenu(m *ui.Menu, hu *herdrUI) {
	paneID := hu.focusedPaneID(w)
	if m.Item("Split right").Shortcut(ui.Ctrl|ui.Shift, ui.KeyD).Chosen() {
		w.herdrSplitPane(paneID, "right")
	}
	if m.Item("Split down").Shortcut(ui.Ctrl|ui.Shift, ui.KeyE).Chosen() {
		w.herdrSplitPane(paneID, "down")
	}
	if m.Item("New tab").Shortcut(ui.Ctrl|ui.Shift, ui.KeyT).Chosen() {
		ws := hu.ws
		w.herdrOp(func(cl *herdr.Client) error {
			_, err := cl.CreateTab(ws, "")
			return err
		})
	}
	m.Separator()
	if m.Item("Close pane").Chosen() {
		w.herdrOp(func(cl *herdr.Client) error { return cl.ClosePane(paneID) })
	}
	if m.Item("Close tab").Chosen() {
		tab := hu.tab
		w.herdrOp(func(cl *herdr.Client) error { return cl.CloseTab(tab) })
	}
	m.Separator()
	if m.Item("Refresh").Chosen() {
		w.herdrRefresh()
	}
}

// herdrSplitPane splits the server-side pane the local focus is on.
func (w *Workspace) herdrSplitPane(paneID, dir string) {
	w.herdrOp(func(cl *herdr.Client) error {
		_, err := cl.SplitPane(paneID, dir)
		return err
	})
}

// focusedPaneID is the server id of the pane the local focus holds.
func (hu *herdrUI) focusedPaneID(w *Workspace) string {
	t := hu.on
	if t == nil || t.Focused == nil {
		return ""
	}
	return hu.ids[t.Focused.Leaf]
}

// agentDot is a one-cell status marker; herdr climbs agent state up
// from the pane to the tab and the workspace, so this is the whole
// "which agent needs me" signal at a glance.
func agentDot(state string) string {
	switch state {
	case "working", "blocked", "done", "idle":
		return "●"
	}
	return "○"
}

func agentColor(state string) ui.Color {
	switch state {
	case "working":
		return ui.Hex("#d8a531")
	case "blocked":
		return ui.Hex("#e05561")
	case "done":
		return ui.Hex("#4ea86b")
	case "idle":
		return ui.Hex("#7d8590")
	}
	return ui.Hex("#4a4f57")
}

// agentLabel is the word the bar and the title use for a state.
func agentLabel(state string) string {
	switch state {
	case "working":
		return "working"
	case "blocked":
		return "blocked"
	case "done":
		return "done"
	case "idle":
		return "idle"
	}
	return "no agent"
}

// herdrTree builds the pane tree for one herdr tab and reports the
// panes it created, so a switch can close them later.
func (w *Workspace) herdrTree(c *herdr.Client, snap *herdr.Snapshot, tabID string, note func(PaneContent, string)) (*PaneNode, []*termview.Pane, error) {
	var leaves []*termview.Pane
	mk := func(paneID string) (PaneContent, error) {
		p, err := herdrBridgePane(w, c, paneID)
		if err != nil {
			return nil, err
		}
		if note != nil {
			note(p, paneID)
		}
		if tp, ok := p.(*termview.Pane); ok {
			leaves = append(leaves, tp)
		}
		return p, nil
	}
	lay := snap.LayoutOf(tabID)
	if lay == nil || len(lay.Panes) == 0 {
		panes := snap.PanesOf(tabID)
		if len(panes) == 0 {
			return nil, nil, fmt.Errorf("herdr: tab %s has no panes", tabID)
		}
		lay = &herdr.LayoutRecord{Panes: make([]herdr.LayoutPane, len(panes))}
		for i, p := range panes {
			lay.Panes[i] = herdr.LayoutPane{PaneID: p.ID, Focused: p.Focused}
		}
	}
	root, err := herdrSplit(lay.Panes, mk)
	return root, leaves, err
}

// nodeLeaves lists a subtree's panes.
func nodeLeaves(n *PaneNode) []*PaneNode {
	if n == nil {
		return nil
	}
	if n.Leaf != nil {
		return []*PaneNode{n}
	}
	return append(nodeLeaves(n.Ch[0]), nodeLeaves(n.Ch[1])...)
}

// herdrSplit turns rectangles into nested splits. A pane layout is
// made by cutting a box, so the first straight line that separates the
// panes into two non-empty groups is a cut the server made: recurse on
// each side, and keep the cut's position as the split percentage.
func herdrSplit(panes []herdr.LayoutPane, mk func(string) (PaneContent, error)) (*PaneNode, error) {
	if len(panes) == 1 {
		p, err := mk(panes[0].PaneID)
		if err != nil {
			return nil, err
		}
		return &PaneNode{Leaf: p}, nil
	}
	if left, right, pct, ok := cutAcross(panes, DirH); ok {
		return joinNode(DirH, pct, left, right, mk)
	}
	if top, bottom, pct, ok := cutAcross(panes, DirV); ok {
		return joinNode(DirV, pct, top, bottom, mk)
	}
	// Overlapping rectangles — a zoomed tab, or a layout this client
	// cannot read: stack them so every pane stays reachable.
	first, err := herdrSplit(panes[:1], mk)
	if err != nil {
		return nil, err
	}
	rest, err := herdrSplit(panes[1:], mk)
	if err != nil {
		return nil, err
	}
	return &PaneNode{Dir: DirV, Percent: 50, Ch: [2]*PaneNode{first, rest}}, nil
}

func joinNode(dir int, pct float32, a, b []herdr.LayoutPane, mk func(string) (PaneContent, error)) (*PaneNode, error) {
	x, err := herdrSplit(a, mk)
	if err != nil {
		return nil, err
	}
	y, err := herdrSplit(b, mk)
	if err != nil {
		return nil, err
	}
	return &PaneNode{Dir: dir, Percent: pct, Ch: [2]*PaneNode{x, y}}, nil
}

// cutAcross finds a line that splits panes into two groups along dir,
// returning them in visual order (left/right or top/bottom) and where
// the line sits as a percentage of the whole.
func cutAcross(panes []herdr.LayoutPane, dir int) (a, b []herdr.LayoutPane, pct float32, ok bool) {
	sorted := append([]herdr.LayoutPane(nil), panes...)
	start := func(r herdr.Rect) int {
		if dir == DirH {
			return r.X
		}
		return r.Y
	}
	size := func(r herdr.Rect) int {
		if dir == DirH {
			return r.Width
		}
		return r.Height
	}
	for _, p := range sorted {
		if size(p.Rect) <= 0 {
			return nil, nil, 0, false // no geometry: do not guess a cut
		}
	}
	sort.SliceStable(sorted, func(i, j int) bool { return start(sorted[i].Rect) < start(sorted[j].Rect) })

	origin := start(sorted[0].Rect)
	end := 0
	for i := 0; i < len(sorted)-1; i++ {
		if e := start(sorted[i].Rect) + size(sorted[i].Rect); e > end {
			end = e
		}
		if end <= start(sorted[i+1].Rect) {
			// Everything up to i ends at or before the next one starts:
			// that gap is the divider.
			total := 0
			for _, p := range sorted {
				if e := start(p.Rect) + size(p.Rect); e > total {
					total = e
				}
			}
			if total <= origin {
				return nil, nil, 0, false
			}
			p := float32(end-origin) / float32(total-origin) * 100
			return sorted[:i+1], sorted[i+1:], p, true
		}
	}
	return nil, nil, 0, false
}

// newStopCtx bridges the stopper channel to a context: Watch blocks on
// it, and a close is what ends the stream.
func newStopCtx(stop <-chan struct{}) context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		select {
		case <-stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx
}
// splitPane splits the focused pane of t. Tab.Split is the door: it
// decides whose split this is — the core's for a client tab, the
// server's for a mirrored one, this window's otherwise — so every
// caller, shortcut or menu alike, gets the right one.
func (w *Workspace) splitPane(t *Tab, dir int, first bool) {
	if t == nil {
		return
	}
	_ = t.Split(w, dir, first)
}
