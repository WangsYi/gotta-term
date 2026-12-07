package workspace

import (
	"context"
	"errors"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/hc"
	"gotta/internal/i18n"
	"gotta/internal/session"
	"gotta/internal/termview"
)

// A herdr client tab is a window onto herdr-core. The layout is ours and
// the terminals are the core's: each leaf of the tab's pane tree streams
// one core terminal, so splitting a pane runs a new terminal there and
// closing one ends it there. Nothing here mirrors somebody else's screen
// — every pane is an attach stream of the program itself, so typing,
// resizing and scrolling go straight to it.
//
// The core has no notion of a layout (a terminal records only what
// started it, its pid, cwd and status), which is exactly why the layout
// belongs to the client: two clients can arrange the same terminals
// differently, and a window dragged to another monitor owes the core
// nothing.

// hcConnect dials a core; a test stubs it, having no runtime to reach.
var hcConnect = func(ctx context.Context, opts hc.Options) (*hc.Conn, *hc.Subscription, error) {
	c, err := hc.Connect(ctx, opts)
	if err != nil {
		return nil, nil, err
	}
	sub, err := c.Subscribe(ctx, hc.SubscribeParams{})
	if err != nil {
		_ = c.Close()
		return nil, nil, err
	}
	return c, sub, nil
}

// hcDial opens a client view of a core. It returns the terminal set
// separately from the connection so a test can hand back a fixture.
var hcDial = func(ctx context.Context, opts hc.Options) (*hc.Conn, hcSource, error) {
	c, sub, err := hcConnect(ctx, opts)
	if err != nil {
		return nil, nil, err
	}
	return c, sub, nil
}

// hcBridgePane builds the pane behind one core terminal: hc's own attach
// client, which is what herdr ships for this. One process does the work
// a bridge of ours needed two for, and typing, resize, scrollback and
// mouse take the path the core already supports instead of a protocol
// dialect of our own.
//
// The attach runs beside the connection it belongs to: a hop's terminal
// lives on the far core, and the local hc knows nothing of it — a
// pane that ran here would exit the moment it started.
var hcBridgePane func(w *Workspace, opts hc.Options, addr string, cols, rows int) (PaneContent, error)

// hcAttachProc is the process behind one attach pane: the local hc, or
// the far side's through the same hop the connection used. A terminal
// on another core has no address on this one, so a pane that ran here
// would exit the moment it started.
func hcAttachProc(opts hc.Options, addr string) (bin string, args []string) {
	attach := []string{"attach", addr, "--history", "200"}
	if opts.Session != "" {
		attach = append(attach, "--session", opts.Session)
	}
	switch {
	case opts.Wsl != "":
		return "wsl.exe", []string{"wsl.exe", "-d", opts.Wsl, "sh", "-c", hc.FarHCLine(attach)}
	case opts.Via != "":
		// -tt: `hc attach` takes the terminal over, and over a hop it
		// only gets one when ssh is told to ask for it. Without it the
		// pane opens on a blank screen — the attach draws nothing into
		// a pipe — and then exits, which reads as a stream that died.
		sshBin := hc.SSHBin()
		return sshBin, []string{sshBin, "-tt", opts.Via, hc.SSHShCommand(hc.FarHCLine(attach))}
	}
	bin = opts.Bin
	if bin == "" {
		bin = hc.DefaultBin()
	}
	return bin, append([]string{bin}, attach...)
}

// hcReadProc is the process behind a terminal that already ended:
// `hc attach` refuses a finished terminal and points at `hc read`, so
// the pane runs exactly that and shows the screen the program left.
func hcReadProc(opts hc.Options, addr string) (bin string, args []string) {
	read := []string{"read", addr}
	if opts.Session != "" {
		read = append(read, "--session", opts.Session)
	}
	switch {
	case opts.Wsl != "":
		return "wsl.exe", []string{"wsl.exe", "-d", opts.Wsl, "sh", "-c", hc.FarHCLine(read)}
	case opts.Via != "":
		sshBin := hc.SSHBin()
		return sshBin, []string{sshBin, opts.Via, hc.SSHShCommand(hc.FarHCLine(read))}
	}
	bin = opts.Bin
	if bin == "" {
		bin = hc.DefaultBin()
	}
	return bin, append([]string{bin}, read...)
}

// hcReadPane shows what a finished terminal left: its last screen, in
// the pane that was streaming it. The program ended, the pane does not
// have to.
//
// It is a variable for the same reason hcBridgePane is: the window's
// rule about a dead pane — keep its screen — is what a test needs to see
// without a core to read from.
var hcReadPane func(w *Workspace, opts hc.Options, addr string) (PaneContent, error)

func hcReadPaneProc(w *Workspace, opts hc.Options, addr string) (PaneContent, error) {
	bin, args := hcReadProc(opts, addr)
	p, err := w.newHCPane(opts, bin, args)
	if err != nil {
		return nil, err
	}
	if tp, ok := p.(*termview.Pane); ok {
		tp.HCTerminal = addr
	}
	return p, nil
}

func init() {
	hcReadPane = hcReadPaneProc
	hcBridgePane = func(w *Workspace, opts hc.Options, addr string, cols, rows int) (PaneContent, error) {
		// A terminal's line and screen size come from the pty itself:
		// NewRaw starts at the pane's size, and the pane resizes it.
		bin, args := hcAttachProc(opts, addr)
		p, err := w.newHCPane(opts, bin, args)
		if err != nil {
			return nil, err
		}
		// The pane carries its terminal, so a drag to another tab or
		// window keeps the pairing without any bookkeeping.
		if tp, ok := p.(*termview.Pane); ok {
			tp.HCTerminal = addr
		}
		return p, nil
	}
}

// newHCPane runs an attach client as the pane's process. A machine
// reached through the local core names it in the environment, the same
// way the connection itself does.
func (w *Workspace) newHCPane(opts hc.Options, bin string, args []string) (PaneContent, error) {
	var env []string
	if opts.Machine != "" {
		env = append(os.Environ(), "HC_MACHINE="+opts.Machine)
	}
	sess, err := session.NewRawEnv(bin, args, env, 120, 32)
	if err != nil {
		return nil, err
	}
	// A paste types into the machine's shell, so its files and paths
	// are the machine's: the attach client is a local process, and
	// without this a pasted image lands in %TEMP% with a path that
	// shell cannot read.
	sess.PasteDest = hcPasteDest(opts)
	p, err := termview.NewOn(sess, w.CurrentTheme())
	if err != nil {
		sess.Close()
		return nil, err
	}
	w.wireTerminalPane(p)
	return p, nil
}

// hcSource is the terminal set a client tab reads: the live
// subscription in a window, a fixture in a test.
type hcSource interface {
	Terminals() []hc.Terminal
	Get(addr string) *hc.Terminal
}

// hcUI is a tab's view of a core: the connection, the live terminal set,
// the panes streaming them, and where the user is in it.
type hcUI struct {
	c    *hc.Conn
	sub  hcSource
	opts hc.Options
	// machine is the one machine this client shows: "" is this machine,
	// a name is one the core is connected to. A client tab is a window
	// onto one machine — its terminals, the terminals it starts, its
	// title — so a second machine is a second tab, never a second level
	// inside this one. label is the machine's name as shown, when it is
	// known before the dial answers.
	machine string
	label   string
	// home is the account's folder where the core runs: where a new
	// terminal starts when none is on screen to copy a folder from.
	home string
	sel  string // the focused pane's terminal address
	on   *Tab   // the tab this draws into
	err  string // last failure, shown in the tree's footer

	// ids maps each open pane to the terminal it streams; byAddr is the
	// same edge backwards, since a terminal may be on screen once. nodes
	// finds a pane's leaf without walking the tree.
	ids      map[PaneContent]string
	byAddr   map[string]PaneContent
	nodes    map[PaneContent]*PaneNode
	expected map[PaneContent]bool // panes this client closes on purpose

	// notice is a transient line when an agent starts waiting on a
	// person; blocked counts the ones that are.
	notice   string
	noticeAt time.Time
	blocked  int
	healed   map[string]bool // addresses already reattached once on their own
	folded   map[string]bool // terminals whose children are folded
	// nomount is the terminals a pane could not be made for. The sync
	// that keeps the tab equal to the core runs on every event, and a
	// terminal that cannot be attached must not spawn an attach per
	// event: it waits for an explicit click or a fresh connection.
	nomount map[string]bool
	// offline is set when the core connection ended: the tree keeps
	// what it last knew, and a retry button replaces the panes.
	offline bool
	// known are the terminals the machine already had when the client
	// opened it. They are herdr's business — the document says which
	// panes share a screen — and a client that made a tab for each of
	// them would show a machine with one space of four panes as four
	// spaces.
	known map[string]bool
	// seen remembers the terminals the core has reported at least once.
	// A terminal that was just started is not in the set yet — the core
	// answers terminal.run before its change event — so "not in the set"
	// alone cannot mean "gone"; seen is what tells the two apart.
	seen map[string]bool
	// connecting is a tab made before the dial finished: it shows
	// progress (or the failure) instead of an empty pane.
	connecting bool
	// tabs are the herdr tabs of this client and cur is the one on
	// screen; on.Root/on.Focused always hold its layout. The core has
	// no tabs, so they are kept here, beside the connection.
	tabs []*hcTab
	cur  int
	// nextNum is the number the next tab gets: herdr numbers tabs in
	// order and never reuses a number.
	nextNum int
	// tabRects are the chips' places from the last frame, in window
	// coordinates, and tabPress is the chip a press started on (-1
	// none). A release lands on the pressed element, so the chip under
	// the pointer is found from these rects — that is the drag.
	tabRects []ui.Rect
	tabPress int
	// tabFolded hides a herdr tab's pane rows in the outline. The tree
	// is a two-level thing — tabs, then their panes — and a tab's rows
	// can be put away without hiding the tab itself.
	tabFolded map[*hcTab]bool
	// saved is the grouping a restored client comes back with. The
	// dial finishes before the tabs can be built, so it waits here.
	saved *HCTabState
}

// onMachine reports whether a terminal runs on this client's machine.
// The core lists every machine it can reach; a tab shows one of them.
func (hu *hcUI) onMachine(addr string) bool {
	m, _ := hc.MachineOf(addr)
	return m == hu.machine
}

// terms is this client's terminal set: its own machine's, out of
// everything the core can see.
func (hu *hcUI) terms() []hc.Terminal {
	if hu.sub == nil {
		return nil
	}
	all := hu.sub.Terminals()
	out := make([]hc.Terminal, 0, len(all))
	for _, t := range all {
		if hu.onMachine(t.Address) {
			out = append(out, t)
		}
	}
	return out
}

// treeTerms is the client's terminals as the tree shows them: this
// machine's live ones. A finished terminal stays only while a pane
// still streams it, so history that is on screen remains reachable —
// the core itself hides finished terminals (hc ls lists the live ones
// only), and a helper that ran once — the core spawns one named
// "add-<machine>" to add a machine — is not a row to click.
func (hu *hcUI) treeTerms() []hc.Terminal {
	all := hu.terms()
	out := make([]hc.Terminal, 0, len(all))
	for _, t := range all {
		if t.State == "live" || hu.byAddr[t.Address] != nil {
			out = append(out, t)
		}
	}
	return out
}

// machineLabel is the machine as the title and the tree name it: the
// machine's own name, or this machine's when the client shows this one.
func (hu *hcUI) machineLabel() string {
	if hu.machine != "" {
		return hu.machine
	}
	if hu.label != "" {
		return hu.label
	}
	if hu.c != nil {
		if name := hu.c.Hello().Core.Name; name != "" {
			return name
		}
	}
	return i18n.T("gotta.outline.local")
}

func newHCUI() *hcUI {
	hu := &hcUI{
		// A client opens on one empty herdr tab; the first terminal
		// fills it, the rest get tabs of their own.
		tabs:     []*hcTab{{}},
		tabPress: -1,
	}
	hu.ensure()
	return hu
}

// ensure makes every map a client writes to. A zero hcUI is a valid one
// — a tab built before the dial answers, a fixture — so a write must
// never assume the constructor ran. A nil map assigned to takes the
// whole window down, and losing a stream is exactly when that would
// happen, so the maps are made here rather than trusted.
func (hu *hcUI) ensure() {
	if hu.ids == nil {
		hu.ids = map[PaneContent]string{}
	}
	if hu.byAddr == nil {
		hu.byAddr = map[string]PaneContent{}
	}
	if hu.nodes == nil {
		hu.nodes = map[PaneContent]*PaneNode{}
	}
	if hu.expected == nil {
		hu.expected = map[PaneContent]bool{}
	}
	if hu.healed == nil {
		hu.healed = map[string]bool{}
	}
	if hu.folded == nil {
		hu.folded = map[string]bool{}
	}
	if hu.tabFolded == nil {
		hu.tabFolded = map[*hcTab]bool{}
	}
	if hu.nomount == nil {
		hu.nomount = map[string]bool{}
	}
	if hu.seen == nil {
		hu.seen = map[string]bool{}
	}
	if hu.known == nil {
		hu.known = map[string]bool{}
	}
}

// bind records that a pane streams a terminal. The maps are made on
// demand: a zero hcUI is a valid one (a tab built before the dial).
func (hu *hcUI) bind(pane PaneContent, addr string, n *PaneNode) {
	hu.ensure()
	if old, ok := hu.ids[pane]; ok && old != addr {
		delete(hu.byAddr, old)
	}
	hu.ids[pane] = addr
	hu.byAddr[addr] = pane
	if n != nil {
		hu.nodes[pane] = n
	}
}

// unbind forgets a pane's terminal; closing it is the caller's business.
func (hu *hcUI) unbind(pane PaneContent) {
	if addr, ok := hu.ids[pane]; ok {
		if hu.byAddr[addr] == pane {
			delete(hu.byAddr, addr)
		}
		delete(hu.ids, pane)
	}
	delete(hu.nodes, pane)
}

// paneFor is the pane streaming a terminal, if it is on screen.
func (hu *hcUI) paneFor(addr string) PaneContent {
	return hu.byAddr[addr]
}

// hcNode is the leaf streaming a terminal. It reads the tree rather than
// remembering a node: a split rewrites the nodes around a leaf, so the
// tree is the only truth about where a pane sits.
func (w *Workspace) hcNode(t *Tab, hu *hcUI, addr string) *PaneNode {
	p, ok := hu.byAddr[addr]
	if !ok {
		return nil
	}
	for _, n := range t.Leaves() {
		if n.Leaf == p {
			if hu.nodes == nil {
				hu.nodes = map[PaneContent]*PaneNode{}
			}
			hu.nodes[p] = n
			return n
		}
	}
	return nil
}

// mounted reports whether a terminal is already one of the tab's panes.
func (w *Workspace) mounted(t *Tab, hu *hcUI, addr string) bool {
	if w.hcNode(t, hu, addr) != nil {
		return true
	}
	// It was on screen and the node object is gone (the tab dropped the
	// pane): forget the pairing so a new one can be made.
	if p := hu.paneFor(addr); p != nil {
		hu.unbind(p)
	}
	return false
}

// hcTabState is the core view a tab carries, when it is a client tab.
func (w *Workspace) hcTabState(t *Tab) *hcUI {
	if t == nil {
		return nil
	}
	return w.hcs[t]
}

// hcSet registers a client view for its tab.
func (w *Workspace) hcSet(t *Tab, hu *hcUI) {
	if w.hcs == nil {
		w.hcs = map[*Tab]*hcUI{}
	}
	w.hcs[t] = hu
}

// hcActive is the client of the tab in front: what a new pane is added
// to.
func (w *Workspace) hcActive() *hcUI {
	if t := w.ActiveTab(); t != nil {
		return w.hcs[t]
	}
	return nil
}

// hcShown is the client the outline draws: the active tab's, else the
// window's first, since a row is also how a person brings that tab
// forward. A window with a client tab must never read as disconnected
// just because a shell tab happens to be in front.
func (w *Workspace) hcShown() *hcUI {
	if hu := w.hcActive(); hu != nil {
		return hu
	}
	for _, t := range w.Tabs {
		if hu := w.hcs[t]; hu != nil {
			return hu
		}
	}
	return nil
}

// OpenHC opens a herdr client tab on a core's machine, or brings the tab
// already showing it forward: one machine, one tab.
func (w *Workspace) OpenHC(opts hc.Options) error {
	// A machine already linked comes forward through its space: its
	// tabs are window tabs now, not a view of their own.
	if src, ok := w.srcs.get(sourceKey(opts)).(*herdrSource); ok && src.Status() == SourceOnline {
		w.enterSpace(w.machineSpace(src))
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c, sub, err := hcConnect(ctx, opts)
	if err != nil {
		return err
	}
	return w.hcAttach(c, sub, opts)
}

// hcAttach wires a connection already in hand into the window. The
// machine becomes a source; its spaces are its document's, and their
// tabs are window tabs — a herdr tab is a window tab, fully
// corresponding, with no machine view of its own any more. A machine
// herdr has not arranged keeps the old shape: one tab per terminal in
// a space of its own.
func (w *Workspace) hcAttach(c *hc.Conn, sub *hc.Subscription, opts hc.Options) error {
	src := w.hcSourceUp(opts, c, sub)
	w.hcLoadLayout(src)
	w.hcSourceRefresh(src)
	w.hcWireSource(src)
	w.hcEnterMachine(src)
	return nil
}

// hcEnterMachine moves the strip to the machine: its first space comes
// up, tabs and all — or, for a machine with no arrangement, its
// terminals as tabs of a default space.
func (w *Workspace) hcEnterMachine(src *herdrSource) {
	if s := w.sourceSpaces(src); len(s) > 0 {
		w.enterSpace(s[0].Key)
		return
	}
	w.openMachineTerminals(src)
}

// openMachineTerminals gives a machine that keeps no arrangement the
// old shape: a tab per live terminal that has no pane yet, in the
// machine's default space.
func (w *Workspace) openMachineTerminals(src *herdrSource) {
	for _, term := range src.terms() {
		if term.State != "live" || w.paneStreaming(src.Key(), term.Address) {
			continue
		}
		w.openSpecAsTab(src, &PaneSpec{Source: src.Key(), Term: term.Address}, term.DisplayName())
	}
}

var hcAutoReconnectDelays = []time.Duration{1500 * time.Millisecond, 4 * time.Second}

// hcWireSource follows the machine's events and connection lifetime: when a
// terminal appears or leaves, it refreshes layout metadata and agent state;
// when the core connection drops, it marks the source offline and schedules
// bounded background reconnection.
func (w *Workspace) hcWireSource(src *herdrSource) {
	src.Watch(func(ev SourceEvent) {
		w.post(func() {
			switch ev.Kind {
			case SourceAdded:
				if len(src.layoutOf().Spaces) > 0 {
					w.hcSourceRefresh(src)
				}
				w.triggerAgentPoll()
			case SourceRemoved:
				w.hcSourceRefresh(src)
			case SourceChanged:
				w.triggerAgentPoll()
			}
			w.changed()
		})
	})
	if c := src.conn(); c != nil {
		c.SetOnClose(func(err error) {
			if !src.offlineIf(c) {
				return
			}
			w.post(func() {
				if w.sourcesClosed || src.isClosed() || w.srcs.get(src.Key()) != src {
					return
				}
				w.srcErr = src.Name() + ": " + i18n.T("gotta.outline.core_lost")
				w.changed()
				w.scheduleHCReconnect(src)
			})
		})
	}
	w.triggerAgentPoll()
}

func (w *Workspace) scheduleHCReconnect(src *herdrSource) {
	if w.sourcesClosed || src == nil || src.isClosed() {
		return
	}
	d, ok := src.nextAutoDelay(hcAutoReconnectDelays)
	if !ok {
		return
	}
	time.AfterFunc(d, func() {
		w.post(func() {
			if w.sourcesClosed || src.isClosed() || w.srcs.get(src.Key()) != src || src.Status() != SourceOffline {
				return
			}
			w.hcDialSourceWith(src.opts, src.Name(), "", true)
		})
	})
}

// reconcileSourcePanes inspects dead panes belonging to src once the source
// comes back online, reattaching live terminals or replacing vanished/finished ones.
func (w *Workspace) reconcileSourcePanes(src *herdrSource) {
	if src == nil || src.Status() != SourceOnline {
		return
	}
	changed := false
	for _, t := range w.Tabs {
		if t == nil {
			continue
		}
		for _, n := range t.Leaves() {
			if n.Source != src.Key() || n.Leaf == nil {
				continue
			}
			if !n.Leaf.Exited() {
				continue
			}
			n.healed = false
			addr := hcPaneAddr(n.Leaf)
			if addr == "" {
				continue
			}
			if term := src.Terminal(addr); term != nil && term.State == "live" {
				p, err := hcBridgePane(w, src.opts, addr, 0, 0)
				if err != nil {
					w.srcErr = i18n.T("gotta.outline.reattach_failed", addr, err.Error())
					changed = true
					continue
				}
				old := n.Leaf
				n.Leaf = p
				old.Close()
				w.watchSourcePane(t, n, p)
				changed = true
				continue
			}
			if src.Missing(addr) {
				mp := w.newMissingPane(src, addr, "")
				mp.auto = false
				mp.bind(t, n)
				old := n.Leaf
				n.Leaf = mp
				old.Close()
				changed = true
				continue
			}
			if term := src.Terminal(addr); term != nil && term.State != "live" {
				p, err := hcReadPane(w, src.opts, addr)
				if err != nil {
					continue
				}
				old := n.Leaf
				n.Leaf = p
				old.Close()
				p.OnExit(func() { w.post(func() { w.changed() }) })
				changed = true
			}
		}
	}
	if changed {
		w.changed()
	}
}

// paneStreaming says whether a window pane already streams one
// terminal: a machine's terminal is one view, wherever it sits.
func (w *Workspace) paneStreaming(source, addr string) bool {
	if addr == "" {
		return false
	}
	for _, t := range w.Tabs {
		for _, n := range t.Leaves() {
			if n.Source == source && hcPaneAddr(n.Leaf) == addr {
				return true
			}
		}
	}
	return false
}

// jumpToTerm brings one terminal's pane forward: the tab that streams
// it comes up and the pane takes focus. A terminal with no pane opens
// as a tab of its machine's space first.
func (w *Workspace) jumpToTerm(src *herdrSource, addr string) {
	for i, t := range w.Tabs {
		for _, n := range t.Leaves() {
			if n.Source == src.Key() && sameTermAddr(src, hcPaneAddr(n.Leaf), addr) {
				w.Activate(i)
				if n != t.Focused {
					t.Focused = n
				}
				w.changed()
				return
			}
		}
	}
	targetSpace := w.machineSpace(src)
	layout := src.layoutOf()
	for _, sp := range layout.Spaces {
		if sp.Recent {
			continue
		}
		found := false
		for _, tb := range sp.Tabs {
			if tb.Settled || tb.Root == nil {
				continue
			}
			for _, leaf := range boxLeaves(tb.Root) {
				if sameTermAddr(src, leaf, addr) {
					targetSpace = spaceKey(src.Key(), sp.ID)
					found = true
					break
				}
			}
			if found {
				break
			}
		}
		if found {
			break
		}
	}
	w.enterSpace(targetSpace)
	for i, t := range w.Tabs {
		for _, n := range t.Leaves() {
			if n.Source == src.Key() && sameTermAddr(src, hcPaneAddr(n.Leaf), addr) {
				w.Activate(i)
				t.Focused = n
				w.changed()
				return
			}
		}
	}
	if term := src.Terminal(addr); term != nil {
		w.openSpecAsTab(src, &PaneSpec{Source: src.Key(), Term: addr}, term.DisplayName())
	}
}

// watch feeds event changes into the UI thread: the tree, the statuses
// and the pane's own title all follow the core without a refresh button.
func (hu *hcUI) watch(w *Workspace) {
	if hu.c != nil {
		c := hu.c
		c.SetOnClose(func(error) {
			w.post(func() {
				if w.hcs[hu.on] != hu || hu.c != c {
					return
				}
				hu.offline = true
				hu.err = i18n.T("gotta.outline.core_lost")
				w.changed()
			})
		})
	}
	sub, ok := hu.sub.(*hc.Subscription)
	if !ok {
		return
	}
	sub.OnChange = func(ev hc.Event) {
		w.post(func() {
			if w.hcs[hu.on] != hu {
				return
			}
			w.hcSync(hu, ev)
		})
	}
}

// hcSync applies one event to the tab: status, panes that lost their
// terminal, selection and title.
func (w *Workspace) hcSync(hu *hcUI, ev hc.Event) {
	hu.ensure()
	terms := hu.terms()
	was := hu.blocked
	hu.blocked = hcBlocked(terms)
	if hu.blocked > was && ev.Type == "status" && hu.onMachine(ev.Terminal) {
		if t := hu.sub.Get(ev.Terminal); t != nil {
			hu.notice, hu.noticeAt = "⚠ "+t.DisplayName()+" is waiting for you", time.Now()
		}
	}
	// Everything the core reports now is a terminal it has reported
	// before: what is missing from the set afterwards is really gone.
	for _, t := range terms {
		hu.seen[t.Address] = true
	}
	// A pane whose terminal the core no longer has, or has ended, has
	// nothing left to stream: drop the pane and keep the tab.
	//
	// Two things made this close the window instead: a terminal that
	// was just started is not in the set yet — the core answers
	// terminal.run before its change event — so "not listed" read as
	// "ended" unmounted the brand-new pane, and when that pane was the
	// last one of the last herdr tab, hcUnmount closed the window tab,
	// which closed the app. Then the pane was looked for in the tree on
	// screen, which never holds the panes of the herdr tabs behind it,
	// so a background pane was unbound and remounted as a duplicate.
	// Both are answered here: seen says whether a missing terminal was
	// ever real, hcPaneTabbed says whether a pane still has a place.
	for pane, addr := range hu.ids {
		term := hu.sub.Get(addr)
		if term != nil && term.State == "live" {
			continue
		}
		if term == nil && !hu.seen[addr] {
			continue
		}
		if !hcPaneTabbed(hu, pane) {
			hu.unbind(pane)
			continue
		}
		node := w.hcNode(hu.on, hu, addr)
		if node == nil {
			// It sits in a herdr tab that is not on screen: the tab
			// drops it, and goes with it when that was its last pane.
			// A stream that died must not leave a blank tab behind.
			w.hcDropBackgroundPane(hu, addr, pane)
			continue
		}
		hu.expectLost(pane)
		w.hcDropPane(hu.on, hu, node)
	}
	// What the tab shows is what the core has: a terminal that appeared
	// while this tab was open — started here, by another client, by an
	// agent — gets its pane straight away, so the tree never lists one
	// more terminal than the window shows. The pane it gets does not
	// take the keyboard: a terminal appearing elsewhere is no reason to
	// stop typing where you were.
	focus := hu.on.Focused
	focusAddr := ""
	if focus != nil && focus.Leaf != nil {
		focusAddr = hu.ids[focus.Leaf]
	}
	for _, t := range terms {
		if t.State != "live" || hu.paneFor(t.Address) != nil || hu.nomount[t.Address] {
			continue
		}
		// A terminal the machine already had when the client opened it
		// belongs to the arrangement herdr keeps: the document says
		// which panes share a screen. Giving it a tab of its own would
		// show one space of four panes as four spaces.
		if hu.known[t.Address] {
			continue
		}
		// A tab that lost its last pane is an empty place to put this
		// terminal. Adding a chip instead leaves that tab behind as an
		// empty one, and a stream that keeps failing would grow the
		// strip by a tab per event.
		if hu.on != nil && hu.on.Root == nil {
			if err := w.hcMount(hu.on, hu, t.Address, false, DirH); err != nil {
				hu.err = err.Error()
				hu.nomount[t.Address] = true
				break
			}
			continue
		}
		if err := w.hcMountInNewTab(hu.on, hu, t.Address, false); err != nil {
			hu.err = err.Error()
			hu.nomount[t.Address] = true
			break
		}
	}
	if focusAddr != "" {
		if n := w.hcNode(hu.on, hu, focusAddr); n != nil {
			hu.on.Focused = n
			hu.sel = focusAddr
		}
	}
	// A selection whose terminal ended is emptied, and the tab falls
	// back to one that is live. A selection the core has never reported
	// is not ended: the core answers terminal.run first. Clearing it
	// here would mount a different terminal over the new pane.
	if hu.sel != "" {
		term := hu.sub.Get(hu.sel)
		if term != nil && term.State != "live" {
			hu.sel = ""
		} else if term == nil && hu.seen[hu.sel] {
			hu.sel = ""
		}
	}
	if hu.sel == "" && len(terms) > 0 {
		if next := hcPick(terms); next != "" {
			if err := w.hcMount(hu.on, hu, next, false, DirH); err != nil {
				hu.err = err.Error()
			}
		}
	}
	hu.on.Rename = hu.title()
	w.changed()
}

// hcRank orders terminals by how much a person is needed: a blocked one
// first, then a working one, then one that reported an error, then the
// rest of the live ones; finished terminals last.
func hcRank(t hc.Terminal) int {
	switch {
	case t.State != "live":
		return 4
	case t.StatusWord() == "blocked":
		return 0
	case t.StatusWord() == "working":
		return 1
	case t.StatusWord() == "error":
		return 2
	}
	return 3
}

// hcPick chooses the terminal to show first: one that needs a person,
// else one that is working, else the newest live one.
func hcPick(terms []hc.Terminal) string {
	best, bestRank := "", 99
	for _, t := range terms {
		if r := hcRank(t); r < bestRank {
			best, bestRank = t.Address, r
		}
	}
	return best
}

// hcRanked lists the live terminals in that order (n > 0 caps the list).
func hcRanked(terms []hc.Terminal, n int) []string {
	live := make([]hc.Terminal, 0, len(terms))
	for _, t := range terms {
		if t.State == "live" {
			live = append(live, t)
		}
	}
	sort.SliceStable(live, func(i, j int) bool {
		ri, rj := hcRank(live[i]), hcRank(live[j])
		if ri != rj {
			return ri < rj
		}
		return live[i].CreatedMS < live[j].CreatedMS
	})
	out := make([]string, 0, len(live))
	for _, t := range live {
		if n > 0 && len(out) == n {
			break
		}
		out = append(out, t.Address)
	}
	return out
}

// hcShallowestLeaf is the leaf split least, and how deep it sits: the
// place the next pane belongs, so a column of two fills before a third
// slice goes anywhere.
func hcShallowestLeaf(t *Tab) (*PaneNode, int) {
	var best *PaneNode
	bestDepth := 1 << 30
	var walk func(n *PaneNode, depth int)
	walk = func(n *PaneNode, depth int) {
		if n == nil || depth >= bestDepth {
			return
		}
		if n.Leaf != nil {
			best, bestDepth = n, depth
			return
		}
		walk(n.Ch[0], depth+1)
		walk(n.Ch[1], depth+1)
	}
	walk(t.Root, 0)
	return best, bestDepth
}

// hcTileOne puts one more terminal on screen, growing the layout evenly:
// the shallowest pane splits, and the axis follows its depth, so two
// terminals sit side by side, three make a column and a half, four make
// a square. A client shows what the core has — no terminal is left off
// screen because the window already had a few.
func (w *Workspace) hcTileOne(t *Tab, hu *hcUI, addr string) error {
	n, depth := hcShallowestLeaf(t)
	if n == nil {
		return w.hcMount(t, hu, addr, false, DirH)
	}
	t.Focused = n
	dir := DirH
	if depth%2 == 1 {
		dir = DirV
	}
	return w.hcMount(t, hu, addr, true, dir)
}

// hcFillInitial lays out the terminals a client finds. The core keeps no
// layout, so a fresh client starts from what exists: every live terminal
// of the machine, one pane each, ranked so the one waiting on a person
// lands first.
// hcFillInitial opens the terminals the core already has, one herdr tab
// each, and stays on the first: a client arriving at a machine sees the
// arrangements that machine was left in, not one wall of panes.
func (w *Workspace) hcFillInitial(t *Tab, hu *hcUI) {
	hu.ensure()
	if hu.sub == nil {
		return
	}
	// A restored window brings its herdr tabs back: the grouping is the
	// client's, and the core terminals it names are still there to put
	// in them.
	if hu.saved != nil && len(hu.saved.Groups) > 0 && w.hcFillSaved(t, hu) {
		return
	}
	// A restored tab that saved no grouping comes back as one tab holding
	// the terminals that are still there, side by side: that is the tab
	// the window closed, not a row of new ones.
	if hu.saved != nil {
		hu.saved = nil
		for i, addr := range hcRanked(hu.terms(), 0) {
			if err := w.hcMount(t, hu, addr, i > 0, DirH); err != nil {
				hu.err = err.Error()
				return
			}
		}
		hu.stash()
		return
	}
	// The machine's own arrangement is the truth about its screens:
	// herdr keeps the spaces, the tabs in them and the panes of each tab
	// in the core's document. The terminals alone do not say which panes
	// share a screen — a machine with four terminals may be one space
	// with four panes, which is how herdr-app shows it, and a client
	// that made a tab per terminal would show four spaces instead.
	for _, term := range hu.terms() {
		hu.known[term.Address] = true
	}
	if hs, ok := w.srcs.get(sourceKey(hu.opts)).(*herdrSource); ok {
		if w.hcFillHerdrTabs(t, hu, hs) {
			return
		}
	}
	// A machine herdr has not arranged yet: nothing says which panes
	// share a screen, so every terminal gets a tab of its own.
	for i, addr := range hcRanked(hu.terms(), 0) {
		if i == 0 {
			if err := w.hcMount(t, hu, addr, false, DirH); err != nil {
				hu.err = err.Error()
				return
			}
			continue
		}
		if err := w.hcMountInNewTab(t, hu, addr, false); err != nil {
			hu.err = err.Error()
			return
		}
	}
	hu.stash()
}

// hcFillHerdrTabs opens the machine's tabs the way herdr keeps them: one
// client tab per herdr tab, holding the panes of that tab where herdr
// put them.
func (w *Workspace) hcFillHerdrTabs(t *Tab, hu *hcUI, hs *herdrSource) bool {
	tabs := hs.tabs()
	if len(tabs) == 0 {
		return false
	}
	hu.ensure()
	// The client's tabs are herdr's tabs now: the strip shows the
	// machine's own screens, in herdr's order.
	made := make([]*hcTab, 0, len(tabs))
	for _, ht := range tabs {
		g := &hcTab{name: ht.Name, num: hu.takeNum()}
		root, err := w.hcMountTree(t, hu, hs.key, ht.Root)
		if err != nil {
			hu.err = err.Error()
			g.root, g.focused = nil, nil
		} else {
			g.root, g.focused = root, firstLeaf(root)
		}
		made = append(made, g)
	}
	hu.tabs = made
	// The first tab is the one on screen.
	hu.cur = 0
	g := hu.tabs[0]
	t.Root, t.Focused = g.root, g.focused
	t.bounds = map[*PaneNode]ui.Rect{}
	hu.sel = ""
	if g.focused != nil && g.focused.Leaf != nil {
		hu.sel = hu.ids[g.focused.Leaf]
	}
	t.Rename = hu.title()
	w.changed()
	return true
}

// hcMountTree mounts the terminals of one herdr tab and builds the tree
// herdr keeps: a row is a row, a column is a column, and the panes sit
// where they sat there. One half that cannot be attached does not take
// the other with it.
func (w *Workspace) hcMountTree(t *Tab, hu *hcUI, source string, box *hc.PaneBox) (*PaneNode, error) {
	if box == nil {
		return nil, errors.New("empty tab")
	}
	if box.Type == "block" || len(box.Children) == 0 {
		if box.Content == nil || box.Content.Terminal == "" {
			return nil, errors.New("no terminal")
		}
		addr := box.Content.Terminal
		pane, err := hcBridgePane(w, hu.opts, addr, 0, 0)
		if err != nil {
			return nil, err
		}
		leaf := &PaneNode{Leaf: pane, Source: source}
		hu.bind(pane, addr, leaf)
		pane.OnExit(func() { w.post(func() { w.hcPaneLost(t, hu, pane, addr) }) })
		if hu.sub != nil && hu.sub.Get(addr) != nil {
			hu.seen[addr] = true
		}
		return leaf, nil
	}
	dir := DirH
	if box.Type == "column" {
		dir = DirV
	}
	// Herdr's row can hold more than two panes, and its weights say how
	// much of the screen each takes. A window's tree splits in two, so
	// the row is folded: the first pane against the second, and what is
	// left of the row against the third.
	node, err := w.hcMountTree(t, hu, source, &box.Children[0])
	if err != nil {
		return nil, err
	}
	prev := 0.0
	if box.Children[0].Size != nil {
		prev = float64(box.Children[0].Size.Weight)
	}
	for i := 1; i < len(box.Children); i++ {
		child, err := w.hcMountTree(t, hu, source, &box.Children[i])
		if err != nil {
			return node, nil
		}
		cur := 0.0
		if box.Children[i].Size != nil {
			cur = float64(box.Children[i].Size.Weight)
		}
		pct := float32(50)
		if prev+cur > 0 {
			pct = float32(prev / (prev + cur) * 100)
		}
		if pct < 5 {
			pct = 5
		}
		if pct > 95 {
			pct = 95
		}
		node = &PaneNode{Dir: dir, Percent: pct, Source: source, Ch: [2]*PaneNode{node, child}}
		prev += cur
	}
	return node, nil
}

// hcFillSaved rebuilds the herdr tabs a window closed with. A saved tab
// whose terminals are all gone is dropped; a terminal the core gained
// while the window was away belongs to no saved tab and gets one of its
// own, which the sync does when it sees it.
func (w *Workspace) hcFillSaved(t *Tab, hu *hcUI) bool {
	savedCur, savedNext := hu.saved.Cur, hu.saved.Next
	live := map[string]bool{}
	for _, term := range hu.terms() {
		if term.State == "live" {
			live[term.Address] = true
		}
	}
	type group struct {
		name  string
		num   int
		addrs []string
	}
	var groups []group
	seen := map[string]bool{}
	for _, g := range hu.saved.Groups {
		var addrs []string
		for _, a := range g.Addrs {
			if live[a] && !seen[a] {
				addrs = append(addrs, a)
				seen[a] = true
			}
		}
		if len(addrs) == 0 {
			continue
		}
		groups = append(groups, group{g.Name, g.Num, addrs})
	}
	if len(groups) == 0 {
		return false
	}
	hu.saved = nil
	hu.tabs = nil
	for _, g := range groups {
		hu.tabs = append(hu.tabs, &hcTab{name: g.name, num: g.num})
	}
	for i, g := range groups {
		hu.cur = i
		t.Root, t.Focused = nil, nil
		t.bounds = map[*PaneNode]ui.Rect{}
		for j, a := range g.addrs {
			if err := w.hcMount(t, hu, a, j > 0, DirH); err != nil {
				hu.err = err.Error()
			}
		}
		hu.tabs[i].root, hu.tabs[i].focused = t.Root, t.Focused
	}
	// Numbers keep counting from where the window stopped: a number a
	// closed tab had is not handed out again.
	hu.nextNum = savedNext
	for _, g := range hu.tabs {
		if g.num >= hu.nextNum {
			hu.nextNum = g.num + 1
		}
	}
	if hu.nextNum < 1 {
		hu.nextNum = 1
	}
	// Put the tab that was on screen back in front.
	hu.cur = clampTab(savedCur, len(hu.tabs))
	g := hu.tabs[hu.cur]
	t.Root, t.Focused = g.root, g.focused
	t.bounds = map[*PaneNode]ui.Rect{}
	hu.sel = ""
	if g.focused != nil && g.focused.Leaf != nil {
		hu.sel = hu.ids[g.focused.Leaf]
	}
	if hu.sel == "" {
		for _, n := range tabPanes(g) {
			if n.Leaf != nil {
				if a := hu.ids[n.Leaf]; a != "" {
					hu.sel = a
					break
				}
			}
		}
	}
	hu.stash()
	return true
}

// clampTab keeps a restored current-tab index inside the tabs there are.
func clampTab(i, n int) int {
	if n <= 0 || i < 0 || i >= n {
		return 0
	}
	return i
}

func hcBlocked(terms []hc.Terminal) int {
	n := 0
	for _, t := range terms {
		if t.StatusWord() == "blocked" {
			n++
		}
	}
	return n
}

// hcMount puts a terminal on screen: the pane already streaming it, a
// new pane beside the focused one (split), or the focused pane rebind to
// it. This is the one place a pane and a terminal get paired.
func (w *Workspace) hcMount(t *Tab, hu *hcUI, addr string, split bool, dir int) error {
	hu.ensure()
	if addr == "" {
		return nil
	}
	// A client tab is one machine: a terminal from another one has no
	// pane here, however it was asked for.
	if !hu.onMachine(addr) {
		return errors.New(i18n.T("gotta.hc.other_machine", addr, hu.machineLabel()))
	}
	if w.mounted(t, hu, addr) {
		hu.sel = addr
		if n := w.hcNode(t, hu, addr); n != nil {
			t.Focused = n
		}
		t.Rename = hu.title()
		w.changed()
		return nil
	}
	pane, err := hcBridgePane(w, hu.opts, addr, 0, 0)
	if err != nil {
		return err
	}
	p := pane

	switch {
	case t.Root == nil:
		t.Root = &PaneNode{Leaf: p}
		t.Focused = t.Root
		t.bounds = map[*PaneNode]ui.Rect{}
		hu.bind(p, addr, t.Root)
	case split && t.Focused != nil && t.Focused.Leaf != nil:
		n := hcSplitNode(t, dir, true, p)
		hu.bind(p, addr, n)
	case t.Focused != nil && t.Focused.Leaf != nil:
		// Rebind the focused pane: the old stream goes, the layout
		// stays exactly where it is.
		node := t.Focused
		old := node.Leaf
		hu.expectLost(old)
		hu.unbind(old)
		node.Leaf = p
		hu.bind(p, addr, node)
		old.Close()
	default:
		t.Root = &PaneNode{Leaf: p}
		t.Focused = t.Root
		t.bounds = map[*PaneNode]ui.Rect{}
		hu.bind(p, addr, t.Root)
	}

	pane.OnExit(func() { w.post(func() { w.hcPaneLost(t, hu, pane, addr) }) })
	// A terminal the core already lists is one it has reported: it can
	// be judged missing later. One it has not listed yet is a terminal
	// that was just started, and its change event is still on the way.
	if hu.sub != nil && hu.sub.Get(addr) != nil {
		hu.seen[addr] = true
	}
	// A deliberate mount starts the healing budget afresh: the next
	// lost stream earns its one reattach again.
	delete(hu.healed, addr)
	delete(hu.nomount, addr)
	hu.sel = addr
	t.Rename = hu.title()
	w.changed()
	return nil
}

// hcPaneTabbed reports whether a pane has a place in this client: the
// tree on screen, or the layout of any herdr tab behind it. A pane of a
// background tab is not stale — every tab keeps its own tree.
func hcPaneTabbed(hu *hcUI, p PaneContent) bool {
	if hu == nil || p == nil {
		return false
	}
	if hu.on != nil {
		for _, n := range hu.on.Leaves() {
			if n.Leaf == p {
				return true
			}
		}
	}
	for _, g := range hu.tabs {
		if g == nil {
			continue
		}
		t := &Tab{Root: g.root}
		for _, n := range t.Leaves() {
			if n.Leaf == p {
				return true
			}
		}
	}
	return false
}

// hcSplitNode cuts the focused leaf in two and returns the new half. It
// mirrors Tab.SplitContent, without the shell-pane plumbing that only
// local panes need.
func hcSplitNode(t *Tab, dir int, second bool, pane PaneContent) *PaneNode {
	old := *t.Focused
	leaf := &PaneNode{Leaf: pane}
	*t.Focused = PaneNode{Dir: dir, Percent: 50}
	if second {
		t.Focused.Ch[0] = &PaneNode{Leaf: old.Leaf}
		t.Focused.Ch[1] = leaf
	} else {
		t.Focused.Ch[0] = leaf
		t.Focused.Ch[1] = &PaneNode{Leaf: old.Leaf}
	}
	t.Focused = leaf
	t.bounds = map[*PaneNode]ui.Rect{}
	return leaf
}

// expectLost marks a pane this client closes itself.
func (hu *hcUI) expectLost(p PaneContent) {
	hu.ensure()
	hu.expected[p] = true
}

// say puts a transient line on the client's footers. A terminal that
// ended is news, not a failure: hu.err is the lasting error line (and
// offers a reconnect), while a notice fades by itself after 12s.
func (hu *hcUI) say(text string) {
	hu.notice, hu.noticeAt = text, time.Now()
}

// hcSelect is what the tree's rows do: show that terminal, in the pane
// already streaming it or in a pane of its own.
func (w *Workspace) hcSelect(hu *hcUI, addr string) {
	if hu.sub == nil || addr == "" || hu.on == nil {
		return
	}
	// A terminal lives in one tab: selecting one that belongs to another
	// shows that tab rather than adding a second pane for the stream.
	if i := hu.tabOf(addr); i >= 0 && i != hu.cur {
		w.hcUseTab(hu, i)
	}
	if n := w.hcNode(hu.on, hu, addr); n != nil {
		hu.sel = addr
		hu.on.Focused = n
		hu.on.Rename = hu.title()
		w.changed()
		return
	}
	// A terminal that no tab holds gets one of its own. Taking
	// over the focused pane instead would hide a terminal that is still
	// running: the tree would list one more terminal than the tab shows,
	// and the pane a person was reading would be gone.
	if err := w.hcMount(hu.on, hu, addr, true, DirH); err != nil {
		hu.err = err.Error()
		w.changed()
	}
}

// hcOpenBeside shows a terminal in a new pane instead of the focused
// one — the tree's "open to the right".
func (w *Workspace) hcOpenBeside(hu *hcUI, addr string, dir int) {
	if hu.sub == nil || addr == "" || hu.on == nil {
		return
	}
	if err := w.hcMount(hu.on, hu, addr, true, dir); err != nil {
		hu.err = err.Error()
		w.changed()
	}
}

// runBase is where a terminal this client starts belongs: the focused
// terminal's folder, or the account's own when nothing is on screen —
// a window onto a core must not open terminals in the folder this app
// happens to have been installed in.
func (hu *hcUI) runBase() hc.RunParams {
	p := hc.RunParams{On: hu.machine, NoParent: true}
	if hu.sub != nil && hu.sel != "" {
		if t := hu.sub.Get(hu.sel); t != nil {
			p.Cwd = termCWD(t)
		}
	}
	if p.Cwd == "" {
		p.Cwd = hu.home
	}
	return p
}

// hcSplit runs a new terminal on the core and puts it in a new pane: the
// split is the client's, the program is the core's. It inherits the
// focused terminal's folder and this tab's machine — one machine per
// client — and is deliberately parentless: closing the pane it was split
// from must not end it.
func (w *Workspace) hcSplit(hu *hcUI, dir int) {
	if hu.sub == nil || hu.c == nil {
		return
	}
	p := hu.runBase()
	label := "shell"
	if p.On != "" {
		label = "shell on " + p.On
	}
	w.hcRunIn(hu, p, label, func(addr string) {
		w.hcOpenBeside(hu, addr, dir)
	})
}

// hcUnmount takes one pane off screen. The pane's stream is closed here
// and nowhere else: whether the program ends is a separate decision.
func (w *Workspace) hcUnmount(t *Tab, hu *hcUI, n *PaneNode) {
	if n == nil || n.Leaf == nil || t == nil {
		return
	}
	p := n.Leaf
	addr := hu.ids[p]
	hu.expectLost(p)
	hu.unbind(p)
	if len(t.Leaves()) <= 1 {
		// The last pane is the herdr tab. Closing it drops that tab and
		// shows a neighbour; only the last tab closes the client.
		p := n.Leaf
		hu.expectLost(p)
		hu.unbind(p)
		p.Close()
		if len(hu.tabs) > 1 {
			hu.stash()
			w.hcDropCurrentTab(hu)
			t.Rename = hu.title()
			w.changed()
			return
		}
		w.CloseTab(indexOfTab(w.Tabs, t))
		return
	}
	t.ClosePane(w, n)
	if hu.sel == addr {
		hu.sel = ""
		if f := t.Focused; f != nil && f.Leaf != nil {
			hu.sel = hu.ids[f.Leaf]
		}
	}
	t.Rename = hu.title()
	w.changed()
}

// hcClosePane takes a client tab's pane away and leaves the terminal
// running. A pane is a view of a terminal; the core is what keeps the
// program, which is the whole point of a core. Ending the program is
// hcEndPane, asked for by name.
//
// The address is remembered as not-to-mount, or the sync that mirrors
// the core would see a live terminal with no pane and put it straight
// back — the pane would appear to refuse to close.
func (w *Workspace) hcClosePane(t *Tab, hu *hcUI) {
	if t == nil || hu == nil {
		return
	}
	hu.ensure()
	n := t.Focused
	if n == nil || n.Leaf == nil {
		return
	}
	addr := hu.ids[n.Leaf]
	if addr != "" {
		hu.nomount[addr] = true
	}
	w.hcUnmount(t, hu, n)
	if addr != "" {
		w.say(i18n.T("gotta.outline.pane_detached", hu.machineLabel()))
	}
}

// hcEndPane ends the terminal on the core and drops its pane. This is
// the destructive one: `terminal.rm` is final, so it asks first.
func (w *Workspace) hcEndPane(t *Tab, hu *hcUI) {
	if t == nil || t.Root == nil || hu == nil || hu.c == nil {
		return
	}
	n := t.Focused
	if n == nil || n.Leaf == nil {
		return
	}
	addr := hu.ids[n.Leaf]
	w.askClose(i18n.T("gotta.outline.end_terminal"), i18n.T("gotta.outline.ends_terminal"), i18n.T("gotta.outline.end_terminal_yes"), 1, func() {
		// The attach dies with the program. That exit is this close,
		// not a lost stream: say so before the kill, or the pane would
		// be swapped for a read of its last screen — or reattached —
		// while the close is still running.
		hu.expectLost(n.Leaf)
		go func() {
			err := w.hcEndTerminal(hu, addr)
			w.post(func() {
				if w.hcs[t] != hu {
					return
				}
				if err != nil {
					hu.err = i18n.T("gotta.outline.end_terminal") + ": " + err.Error()
					w.changed()
					return
				}
				hu.err = ""
				// The pane goes only once the terminal is gone: a pane
				// dropped from a failed close would come straight back,
				// the core still listing a live terminal.
				w.hcUnmount(t, hu, n)
			})
		}()
	})
}

// hcEndTerminal ends a program on the core and forgets its terminal.
// The core's `terminal.rm` takes a finished terminal only and says so —
// "live: t7 is still running (kill it first)" — so closing a pane is
// kill, then rm, never rm alone. That is why closing a herdr pane used
// to do nothing at all: the rm was refused, the terminal stayed live,
// and the sync that mirrors the core put the pane straight back.
//
// A terminal marked keep is replaced by a fresh shell when its program
// ends, so keep is cleared first: closing a pane must not leave a
// stand-in running where the pane was.
func (w *Workspace) hcEndTerminal(hu *hcUI, addr string) error {
	if hu == nil || hu.c == nil || addr == "" {
		return nil
	}
	var term *hc.Terminal
	if hu.sub != nil {
		term = hu.sub.Get(addr)
	}
	if term == nil {
		// Nothing on the core answers to that address: there is no
		// program to end, and the pane's stream is already gone.
		return nil
	}
	ctx := hu.hcCtx()
	if term.Keep {
		_ = hu.c.Keep(ctx, addr, false)
	}
	if term.State == "live" {
		if err := hu.c.Kill(ctx, addr); err != nil && !hcNoTerminal(err) {
			return err
		}
	}
	// The core records the exit as an event a moment after the kill, and
	// rm answers "still running" until it has: retry that window rather
	// than report a failed close.
	var err error
	for i := 0; i < 40; i++ {
		err = hu.c.Rm(ctx, addr)
		if err == nil || hcNoTerminal(err) {
			return nil
		}
		if !strings.Contains(err.Error(), "still running") {
			return err
		}
		time.Sleep(50 * time.Millisecond)
	}
	return err
}

// hcNoTerminal reports the core's "no such terminal" answer, which for
// ending a program means the job is already done.
func hcNoTerminal(err error) bool {
	return err != nil && strings.Contains(err.Error(), "not_found")
}

// hcPaneWhy is the last thing a dead attach pane said before it went:
// the error a hop's hc prints on its way out ("attach needs a
// terminal", "not found") is on its screen, and a person told "it
// exited" deserves to see it.
func hcPaneWhy(pane PaneContent) string {
	tp, ok := pane.(*termview.Pane)
	if !ok || tp.Sess == nil {
		return ""
	}
	if e := tp.Sess.LastError(); e != "" {
		return e
	}
	term := tp.Sess.InitTerm()
	if term == nil {
		return ""
	}
	lines := strings.Split(strings.TrimRight(term.Text(), "\n"), "\n")
	// The last non-empty lines are where a dying program puts its
	// reason; three of them fit an error line without a wall of text.
	var tail []string
	for i := len(lines) - 1; i >= 0 && len(tail) < 3; i-- {
		if s := strings.TrimSpace(lines[i]); s != "" {
			tail = append([]string{s}, tail...)
		}
	}
	return strings.Join(tail, " · ")
}

// hcPaneLost heals a pane whose stream ended: the program may still run
// on the core, so reattaching is the fix, not closing the tab. A stream
// that dies again right away is a different story — the reattach has
// had its one chance, and what the dead attach said goes on the tab.
func (w *Workspace) hcPaneLost(t *Tab, hu *hcUI, pane PaneContent, addr string) {
	// This runs on the UI thread from a pane's exit, possibly long after
	// the tab was built; every map it touches must exist by then.
	hu.ensure()
	if hu.expected[pane] {
		delete(hu.expected, pane)
		return
	}
	if w.hcs[t] != hu || !containsTab(w.Tabs, t) {
		return
	}
	// A finished terminal is not a lost stream: the program ended on
	// purpose — a command that ran and exited — and what a terminal
	// keeps is the screen it left. attach refuses a finished terminal,
	// so the pane is swapped for the read that shows it.
	if hu.sub != nil {
		if term := hu.sub.Get(addr); term != nil && term.State != "live" {
			if node := w.hcNode(t, hu, addr); node != nil {
				if p, err := hcReadPane(w, hu.opts, addr); err == nil {
					old := node.Leaf
					hu.expectLost(old)
					hu.unbind(old)
					if old != nil {
						old.Close()
					}
					node.Leaf = p
					hu.bind(p, addr, node)
					// The read ends as soon as it has printed: its exit
					// is not a lost stream, it is the pane's final state.
					hu.expectLost(p)
				}
			}
			hu.err, hu.notice = "", ""
			w.changed()
			return
		}
	}
	why := hcPaneWhy(pane)
	gone := hu.sub == nil || hu.sub.Get(addr) == nil
	node := w.hcNode(t, hu, addr)
	switch {
	case gone, hu.healed[addr]:
		// Either the terminal is not on the core any more, or the
		// reattach died too: stop spawning, say why, and keep the
		// tab — an empty client with the reason beats a window that
		// quietly lost a whole tab.
		delete(hu.healed, addr)
		// A terminal ending is not a failure to reach the core: hu.err
		// would keep it on screen forever, paired with "cannot reach"
		// and a Retry button. Say it once, on the fading notice.
		msg := addr + " ended"
		if why != "" {
			msg += ": " + why
		}
		hu.err = ""
		hu.say(msg)
		if node != nil {
			w.hcDropPane(t, hu, node)
		}
		// The terminal is still live but its stream died twice: left
		// alone, the sync would see a live terminal with no pane and
		// hang a fresh tab on the strip for every event that follows —
		// a pane that cannot stay attached is not a reason to fill the
		// strip. It stays in the tree, one click from a retry.
		if hu.sub != nil {
			if term := hu.sub.Get(addr); term != nil && term.State == "live" {
				hu.nomount[addr] = true
			}
		}
	default:
		hu.healed[addr] = true
		msg := addr + " lost its stream — reattaching"
		if why != "" {
			msg += " (" + why + ")"
		}
		hu.err = ""
		hu.say(msg)
		w.changed()
		go func() {
			time.Sleep(hcHealDelay)
			w.post(func() {
				if w.hcs[t] != hu || hu.offline {
					return
				}
				if hu.sub == nil || hu.sub.Get(addr) == nil {
					hu.err = ""
					hu.say(addr + " is gone")
					if n := w.hcNode(t, hu, addr); n != nil {
						w.hcDropPane(t, hu, n)
					}
					w.changed()
					return
				}
				if err := w.hcRemount(t, hu, addr); err != nil {
					hu.err = "reattach " + addr + ": " + err.Error()
				} else {
					hu.err, hu.notice = "", ""
				}
				w.changed()
			})
		}()
	}
	w.changed()
}

// hcDropBackgroundPane takes a pane out of the herdr tab it sits in
// when that tab is not the one on screen. A tab left with no panes is
// dropped with it: one dead stream must not leave a blank tab on the
// strip, where it would look like a tab that never opened.
func (w *Workspace) hcDropBackgroundPane(hu *hcUI, addr string, pane PaneContent) bool {
	i := hu.tabOf(addr)
	if i < 0 || i == hu.cur || i >= len(hu.tabs) {
		return false
	}
	g := hu.tabs[i]
	if g == nil || g.root == nil {
		return false
	}
	t := &Tab{Root: g.root, Focused: g.focused, bounds: map[*PaneNode]ui.Rect{}}
	var found *PaneNode
	for _, n := range t.Leaves() {
		if n.Leaf == pane {
			found = n
			break
		}
	}
	if found == nil {
		return false
	}
	hu.expectLost(pane)
	hu.unbind(pane)
	pane.Close()
	if found == t.Root {
		g.root, g.focused = nil, nil
	} else {
		if parent, which := t.parentOf(found); parent != nil {
			*parent = *parent.Ch[1-which]
		}
		if t.Focused == found {
			t.Focused = firstLeaf(t.Root)
		}
		g.root, g.focused = t.Root, t.Focused
	}
	if g.root == nil {
		hu.tabs = append(hu.tabs[:i], hu.tabs[i+1:]...)
		if i < hu.cur {
			hu.cur--
		}
	}
	w.changed()
	return true
}

// hcDropPane takes one pane off screen and keeps the tab: the difference
// from hcUnmount, which lets the last pane close the client with it. A
// pane that died is not a person closing anything.
func (w *Workspace) hcDropPane(t *Tab, hu *hcUI, n *PaneNode) {
	if n == nil || n.Leaf == nil || t == nil {
		return
	}
	p := n.Leaf
	addr := hu.ids[p]
	hu.expectLost(p)
	hu.unbind(p)
	if len(t.Leaves()) <= 1 {
		t.Root = nil
		t.Focused = nil
		t.bounds = map[*PaneNode]ui.Rect{}
	} else {
		t.ClosePane(w, n)
	}
	if hu.sel == addr {
		hu.sel = ""
		if f := t.Focused; f != nil && f.Leaf != nil {
			hu.sel = hu.ids[f.Leaf]
		}
	}
	t.Rename = hu.title()
	w.changed()
}

// hcRemount replaces one pane's stream, keeping its place in the layout.
func (w *Workspace) hcRemount(t *Tab, hu *hcUI, addr string) error {
	node := w.hcNode(t, hu, addr)
	if node == nil {
		return w.hcMount(t, hu, addr, false, DirH)
	}
	pane, err := hcBridgePane(w, hu.opts, addr, 0, 0)
	if err != nil {
		return err
	}
	p := pane
	old := node.Leaf
	if old != nil {
		hu.expectLost(old)
		hu.unbind(old)
		old.Close()
	}
	node.Leaf = p
	hu.bind(p, addr, node)
	pane.OnExit(func() { w.post(func() { w.hcPaneLost(t, hu, pane, addr) }) })
	if hu.sel == "" {
		hu.sel = addr
	}
	t.Rename = hu.title()
	return nil
}

func containsTab(tabs []*Tab, t *Tab) bool {
	for _, x := range tabs {
		if x == t {
			return true
		}
	}
	return false
}

// hcTabTitle names a client tab after its mode and its machine:
// "herdr · ubuntu-vm". The terminal in focus is the pane bar's job —
// between tabs, what a person chooses is which core and which machine,
// and that is the one thing a tab strip is narrow enough to say.
func hcTabTitle(hu *hcUI) string {
	return "herdr · " + hu.machineLabel()
}

// title is the tab's shown title: the client's own, unless the user
// renamed it — a hand-given name is the one thing a client must not
// keep overwriting.
func (hu *hcUI) title() string {
	if hu.on != nil && hu.on.named {
		return hu.on.Rename
	}
	return hcTabTitle(hu)
}

// hcRun starts a program on the core, optionally in the selected
// terminal's folder, and puts it on screen.
func (w *Workspace) hcRun(hu *hcUI, p hc.RunParams) {
	w.hcRunIn(hu, p, hcRunLabel(p), func(addr string) {
		w.hcSelect(hu, addr)
	})
}

// hcRunIn runs a terminal and hands its address back on the UI thread:
// the one path both "run…" and "split" take.
func (w *Workspace) hcRunIn(hu *hcUI, p hc.RunParams, label string, after func(addr string)) {
	c := hu.c
	if c == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		res, err := c.Run(ctx, p)
		w.post(func() {
			if w.hcs[hu.on] != hu {
				return
			}
			if err != nil {
				hu.err = "run " + label + ": " + err.Error()
				w.changed()
				return
			}
			hu.err = ""
			after(res.Address)
		})
	}()
}

func hcRunLabel(p hc.RunParams) string {
	switch {
	case len(p.Argv) > 0:
		return strings.Join(p.Argv, " ")
	case p.Line != "":
		return p.Line
	}
	return "shell"
}

// hcAsk runs a one-line command in a new terminal: the "run…" entry,
// and only that. A new terminal is a shell — hcNewTerminal — because a
// line typed into a prompt runs and exits, and a pane that closes right
// after it opens reads as a bug, not as a command that finished.
func (w *Workspace) hcAsk(p func(string) hc.RunParams) {
	w.promptText(i18n.T("gotta.outline.run_command"), "cargo test", i18n.T("gotta.outline.run"), func(line string) {
		line = strings.TrimSpace(line)
		if line == "" {
			return
		}
		if hu := w.hcActive(); hu != nil {
			w.hcRun(hu, p(line))
		}
	})
}

// hcNewShellAt runs a plain shell on this client's machine, in cwd when
// it is known, and puts it in the focused pane. No prompt: "new
// terminal" means a terminal.
func (w *Workspace) hcNewShellAt(hu *hcUI, cwd string) {
	if hu == nil || hu.sub == nil || hu.c == nil {
		return
	}
	if cwd == "" {
		cwd = hu.home
	}
	p := hc.RunParams{On: hu.machine, NoParent: true, Cwd: cwd}
	label := "shell"
	if p.On != "" {
		label = "shell on " + p.On
	}
	w.hcRunIn(hu, p, label, func(addr string) { w.hcSelect(hu, addr) })
}

// hcNewTerminal opens a shell where the focused terminal is, which is
// what every "new terminal" entry means.
// hcNewTerminal runs a terminal in a tab of its own: herdr's + makes a
// tab, and a split — not a new terminal — is what adds a pane to one.
func (w *Workspace) hcNewTerminal(hu *hcUI) {
	w.hcNewNamedTab(hu, "")
}

// hcNewTab is herdr's tab.new: it asks what the tab is called before
// the terminal starts, and an empty answer leaves it called by number.
func (w *Workspace) hcNewTab(hu *hcUI) {
	if hu == nil || hu.sub == nil || hu.c == nil {
		return
	}
	w.promptTextOptional(i18n.T("gotta.outline.new_tab"), "",
		i18n.T("gotta.outline.new_tab_hint"), i18n.T("gotta.outline.create"), func(name string) {
			w.hcNewNamedTab(hu, name)
		})
}

// hcNewNamedTab starts the terminal a new tab holds.
func (w *Workspace) hcNewNamedTab(hu *hcUI, name string) {
	if hu == nil || hu.sub == nil || hu.c == nil {
		return
	}
	p := hu.runBase()
	label := "shell"
	if p.On != "" {
		label = "shell on " + p.On
	}
	w.hcRunIn(hu, p, label, func(addr string) {
		if err := w.hcMountInNewTabNamed(hu.on, hu, addr, true, name); err != nil {
			hu.err = err.Error()
			w.changed()
		}
	})
}

// hcAdopt takes over a machine a dragged pane brought with it: the pane
// keeps streaming while the dial runs, and the source it names is what
// the pane's exit rules ask about afterwards. Nothing is rebuilt — the
// pairing is rebuilt from the terminal the pane carries, the way any
// source pane's is.
func (w *Workspace) hcAdopt(t *Tab, opts hc.Options) {
	if t == nil {
		return
	}
	if w.srcs.get(sourceKey(opts)) == nil {
		w.hcDialSource(opts, "")
	}
}

// hcPaneAddr is the core terminal a pane streams, "" for a local shell.
// It reads the pane rather than a table: a pane that travelled between
// tabs and windows carries its own answer.
func hcPaneAddr(p PaneContent) string {
	if a, ok := p.(interface{ HCTerminalAddr() string }); ok {
		return a.HCTerminalAddr()
	}
	return ""
}

// termCWD is where a terminal's shell stands now: the foreground
// program's folder when the core reported one, else the folder the
// terminal started in. A shell that cd'd moves the first; the second
// never moves, so following it pins a pane to where it was opened.
func termCWD(t *hc.Terminal) string {
	if t == nil {
		return ""
	}
	if t.Foreground != nil && t.Foreground.Cwd != "" {
		return t.Foreground.Cwd
	}
	return t.Cwd
}

// hcTakes reports whether a tab may take a dragged pane. A machine's
// tab is one machine, so it takes only the terminals of that machine:
// a pane of another core would either stream something the tab cannot
// reach or, worse, be written into a document that does not own it. A
// plain tab takes plain panes alone — a machine's pane dropped there
// leaves the document that keeps it and joins nothing that writes it
// back, so the next launch would not know it moved.
//
// The machine half comes from the tab's space, not from a mounted
// client: a tab its machine's document opened has no hcUI of its own.
// A tab that does have one answers from that client — it knows the
// core it streams from even when the space key is not set yet.
func (w *Workspace) hcTakes(t *Tab, p PaneContent) bool {
	if p == nil {
		return true
	}
	addr := hcPaneAddr(p)
	if hu := w.hcs[t]; hu != nil {
		return addr != "" && hu.onMachine(addr)
	}
	if !w.isHerdrSpaceKey(w.tabSpace(t)) {
		return addr == ""
	}
	src, ok := w.srcs.get(w.tabMachine(t)).(*herdrSource)
	if !ok {
		return false
	}
	pm, _ := hc.MachineOf(addr)
	return addr != "" && pm == src.machine
}

// openHCClient opens this machine's herdr core, or switches to the
// machine already open when one was named. A machine is a space group,
// not a tab, so this asks which one — and asks nothing when the core
// knows only this machine, which is the common case.
func (w *Workspace) openHCClient() {
	w.hcPickMachine("")
}

// hcPickMachine asks which machine to connect to. An empty choice
// skips the question and opens this machine's core.
func (w *Workspace) hcPickMachine(machine string) {
	if machine != "" {
		w.hcOpen(hc.Options{Machine: machine}, "")
		return
	}
	w.machineAsk = &hcMachineAsk{open: true, busy: true}
	w.changed()
	hcMachines(w)
}

// sameConn reports whether a tab is already this connection: the same
// core, the same way in. Which hc runs it is an implementation
// detail — the user picks a machine, not a binary.
func (hu *hcUI) sameConn(opts hc.Options) bool {
	return hu.opts.Machine == opts.Machine &&
		hu.opts.Via == opts.Via &&
		hu.opts.Wsl == opts.Wsl &&
		hu.opts.Session == opts.Session
}

// hcOpen connects a herdr machine and shows its spaces. A machine has
// no tab of its own: its tabs are the window's, sitting in the spaces
// its document keeps, and connecting lands the strip in the first of
// them. A machine already connected comes forward through its space
// instead of dialing again.
func (w *Workspace) hcOpen(opts hc.Options, label string) {
	if src, ok := w.srcs.get(sourceKey(opts)).(*herdrSource); ok {
		if src.Status() == SourceOnline {
			w.enterSpace(w.machineSpace(src))
			return
		}
		if label == "" {
			label = src.Name()
		}
	}
	w.hcDialSource(opts, label)
}

// hcDialSource dials a machine's core off the UI thread and lands the
// strip in the machine's first space when it answers. The machine shows
// in the sidebar while the dial runs — a row that says "connecting"
// beats a window that freezes for a second, and a dial that fails is
// read where the machine is listed.
// ConnectHC dials a machine's core off the UI thread and lands the strip
// in its first space when it answers — the connection menu's own path,
// for callers outside the window.
func (w *Workspace) ConnectHC(opts hc.Options, label string) {
	w.hcDialSource(opts, label)
}

func (w *Workspace) hcDialSource(opts hc.Options, label string) {
	w.hcDialSourceWith(opts, label, "", false)
}

func (w *Workspace) hcDialSourceWith(opts hc.Options, label, targetSpace string, auto bool) {
	key := sourceKey(opts)
	src, _ := w.srcs.get(key).(*herdrSource)
	if src == nil {
		src = newHerdrSource(opts, nil, nil)
		w.srcs.add(src)
	}
	if !src.beginDial(targetSpace, !auto) {
		return
	}
	w.changed()
	onCancel := func() {
		src.endDial()
		if w.srcs.get(key) == src {
			if !src.isEverConnected() {
				w.srcs.drop(key)
			} else {
				src.offline()
			}
		}
		w.changed()
	}
	w.hcResolveThenOrCancel(opts, func(bin string) {
		dial := opts
		dial.Bin = bin
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			defer cancel()
			c, sub, err := hcDial(ctx, dial)
			if err == nil && c != nil {
				if src.isClosed() || w.sourcesClosed {
					if ssub, ok := sub.(*hc.Subscription); ok && ssub != nil {
						_ = ssub.Close()
					}
					_ = c.Close()
					return
				}
				_ = src.loadAndFlushWith(ctx, c)
			}
			w.post(func() {
				cur, ok := w.srcs.get(key).(*herdrSource)
				if !ok || cur != src || w.sourcesClosed || src.isClosed() {
					if ssub, ok := sub.(*hc.Subscription); ok && ssub != nil {
						_ = ssub.Close()
					}
					if c != nil {
						_ = c.Close()
					}
					return
				}
				src.endDial()
				if err != nil {
					if c != nil {
						_ = c.Close()
					}
					if !src.isEverConnected() {
						w.srcs.drop(key)
					} else {
						src.offline()
					}
					w.srcErr = src.key + ": " + err.Error()
					w.changed()
					if !auto {
						if _, hop := hc.HopOf(opts); hop {
							w.hcDeployOffer(hcConnOf(opts, label), err)
						}
					} else {
						w.scheduleHCReconnect(src)
					}
					return
				}
				w.hcSourceUp(dial, c, sub)
				// The dialer's label is the name the person gave the
				// connection (or the distro/host it reached); keep any
				// human label rather than overwriting it with the raw key.
				if label != "" && label != src.key && (opts.Machine != "" || opts.Via != "" || opts.Wsl != "") {
					src.setLabel(label)
				}
				w.srcErr = ""
				if c == nil {
					w.hcSourceRefresh(src)
				} else {
					w.healTabSpaces()
					w.bindRestoredTabs(src)
					if rkey := w.restoreSpace; rkey != "" && w.spaceOf(rkey) != nil {
						w.restoreSpace = ""
						if len(w.spaceTabs(rkey)) > 0 {
							w.useSpace(rkey)
						} else {
							w.enterSpace(rkey)
						}
					}
				}
				w.hcWireSource(src)
				w.reconcileSourcePanes(src)
				autoSaveHCConn(dial, label)
				want := src.takeTargetSpace()
				switch {
				case want != "" && w.spaceOf(want) != nil:
					w.enterSpace(want)
				case !auto:
					w.hcEnterMachine(src)
				default:
					if curSp := w.curSpace(); curSp.Source == src.Key() && len(w.spaceTabs(curSp.Key)) == 0 {
						w.enterSpace(curSp.Key)
					}
				}
				w.changed()
			})
		}()
	}, onCancel)
}

func indexOfTab(tabs []*Tab, t *Tab) int {
	for i, x := range tabs {
		if x == t {
			return i
		}
	}
	return -1
}
