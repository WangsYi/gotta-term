package workspace

import (
	"log"

	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/i18n"
)

// Herdr keeps the shape of a space in its document; a core keeps the
// programs that are still running. The two drift: a terminal ends, the
// core forgets it, and the document still names it — so a client that
// trusts the document attaches to nothing and gets hc's own error
// (`error: no terminal "t3"`, `hint: see hc ls --all`) in a pane.
//
// That is a bug report, not a pane. A pane whose terminal is gone says
// so, and offers the one thing that helps: a terminal in its place.
// Filling it starts a shell on the machine where the old one sat and
// points the machine's document at the new address, so the space is
// whole again — for this window and for herdr-app, which reads the same
// document.
//
// The pane fills itself as soon as it is shown (auto): the space a
// person clicked opens the way herdr arranged it, and a program that
// ended is replaced rather than mourned. A restart that fails leaves
// the card, with the reason and the button.

// missingPane stands in for a pane whose terminal the machine no longer
// has.
type missingPane struct {
	w   *Workspace
	src *herdrSource

	addr string // the terminal the document names
	cwd  string // where the replacement starts

	tab  *Tab
	node *PaneNode

	auto   bool // fill without waiting for a click
	busy   bool
	err    string
	closed bool
	onExit func()
}

// newMissingPane is the empty pane for a terminal that is gone.
func (w *Workspace) newMissingPane(hs *herdrSource, addr, cwd string) *missingPane {
	return &missingPane{w: w, src: hs, addr: addr, cwd: cwd, auto: true}
}

// HCTerminalAddr keeps the pane's origin: a drag, a save or a reopen
// still says which terminal this place belongs to on the machine.
func (m *missingPane) HCTerminalAddr() string { return m.addr }

func (m *missingPane) Title() string { return m.addr }
func (m *missingPane) CWD() string   { return m.cwd }

// Close takes the card away. It is the window closing a pane, not a
// stream ending, so there is nothing to heal.
func (m *missingPane) Close() {
	if m.closed {
		return
	}
	m.closed = true
	if m.onExit != nil {
		f := m.onExit
		m.onExit = nil
		f()
	}
}

func (m *missingPane) Exited() bool    { return m.closed }
func (m *missingPane) OnExit(f func()) { m.onExit = f }

// bind ties the card to its place in the tree. The tree is rebuilt after
// panes are made, so this is where a placeholder learns where it sits.
func (m *missingPane) bind(t *Tab, n *PaneNode) {
	m.tab, m.node = t, n
	if m.auto {
		m.auto = false
		m.start()
	}
}

// start asks the machine for a terminal where the old one sat.
func (m *missingPane) start() {
	if m.busy || m.closed || m.src == nil || m.w == nil {
		return
	}
	m.busy, m.err = true, ""
	m.w.changed()
	addr, cwd := m.addr, m.cwd
	go func() {
		p, err := m.w.fillMissing(m.src, addr, cwd)
		m.w.post(func() {
			m.busy = false
			// Closed, or replaced, while the machine was starting the
			// terminal: the new stream has nowhere to go.
			if m.closed || m.node == nil || m.tab == nil ||
				!containsTab(m.w.Tabs, m.tab) || m.node.Leaf != PaneContent(m) {
				if p != nil {
					p.Close()
				}
				return
			}
			if err != nil {
				m.err = err.Error()
				m.w.changed()
				return
			}
			m.node.Leaf = p
			m.node.healed = false
			m.w.watchSourcePane(m.tab, m.node, p)
			m.w.changed()
		})
	}()
}

// closePane takes the card out of the tree. Closing a pane is the
// window's own act, so no notice about a terminal that is not there.
func (m *missingPane) closePane() {
	if m.tab == nil || m.node == nil {
		return
	}
	m.tab.ClosePane(m.w, m.node)
}

// View is the card: what is missing, why it may be, and the two things
// a person can do about it.
func (m *missingPane) View(c *ui.Context) ui.Element {
	u := m.w.CurrentTheme().UI()
	return ui.Column(c).Fill().Background(u.Background).Center().AlignItems(ui.Center).Gap(8).Children(func() {
		if m.busy {
			ui.Text(c, i18n.T("gotta.outline.term_restoring")).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(u.TextMuted)
			return
		}
		ui.Text(c, i18n.T("gotta.outline.term_gone", m.addr)).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(u.Text)
		ui.Text(c, i18n.T("gotta.outline.term_gone_hint")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted)
		if m.err != "" {
			ui.Text(c, m.err).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(ui.Hex("#e05561")).SingleLine().Ellipsis("…")
		}
		ui.Row(c).Gap(8).Children(func() {
			if ui.Button(c, i18n.T("gotta.outline.new_terminal")).Clicked() {
				m.start()
			}
			if ui.Button(c, i18n.T("gotta.outline.close_pane")).Clicked() {
				m.closePane()
			}
		})
	})
}

// fillMissing starts a terminal on the machine and streams it in the
// pane that lost one, then points the herdr-app document at the new
// address so the arrangement survives the next open.
//
// The document write goes out on its own goroutine: a pane must not wait
// for a document to be written before it can show a shell.
func (w *Workspace) fillMissing(hs *herdrSource, addr, cwd string) (PaneContent, error) {
	if hs == nil {
		return nil, ErrNoSource
	}
	// A terminal this session already started in that place is the one
	// to stream: the document may still name the gone
	// one because its write lost a race, and a space reopened must not
	// cost another shell each time.
	if to := hs.repairedTerm(addr); to != "" && hs.Terminal(to) != nil {
		if p, err := hcBridgePane(w, hs.opts, to, 0, 0); err == nil {
			go w.retargetTerm(hs, addr, to)
			return p, nil
		}
	}
	spec, err := hcStartTerminal(hs, cwd)
	if err != nil {
		return nil, err
	}
	p, err := hcBridgePane(w, hs.opts, spec.Term, 0, 0)
	if err != nil {
		// A terminal nobody can watch is a terminal nobody wants.
		_ = hs.Act(Ref{Source: hs.key, Term: spec.Term}, Action{Kind: ActionKill})
		return nil, err
	}
	hs.rememberRepair(addr, spec.Term)
	go w.retargetTerm(hs, addr, spec.Term)
	return p, nil
}

// hcStartTerminal runs a shell on the machine, in the folder the pane
// had. A variable for the same reason hcBridgePane is: the path from a
// gone terminal to a live one is what a test needs to see without a
// core.
var hcStartTerminal = func(hs *herdrSource, cwd string) (*PaneSpec, error) {
	return hs.Start(cwd)
}

// retargetTerm points the machine's document at a new terminal. A write
// that fails is not the pane's problem — it is a document herdr-app will
// fix the next time it arranges the space — so it is logged, not shown.
func (w *Workspace) retargetTerm(hs *herdrSource, from, to string) {
	if hs == nil || from == "" || to == "" || from == to {
		return
	}
	if err := hs.ReplaceTerm(from, to); err != nil {
		log.Printf("herdr-app layout: %s -> %s not written: %v", from, to, err)
	}
}
