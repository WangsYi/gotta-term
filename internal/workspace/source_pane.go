package workspace

import (
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/i18n"
)

// A pane a source opened is an ordinary pane: it sits in an ordinary tab,
// it splits, drags and closes like any other. What it is not is a pane
// this window runs — its program lives on a machine — so when its stream
// ends the window cannot simply take the pane away. The rules a client
// tab applies to its own panes are applied here instead:
//
//   - the program finished: keep the screen it left, the way a terminal
//     does, so the output of a command that ran and exited is still
//     readable;
//   - the stream died but the program runs: reattach once, because a
//     dropped attach is not a dropped program;
//   - neither: leave the pane where it is with what it last drew.
//
// The point is that closing a pane is the only thing that removes a
// pane. Everything else keeps it.

// sourcePaneLost is what a pane's exit means for a tab built from a
// source. It is the source-era twin of hcPaneLost: a client tab has an
// hcUI to keep it in step, a plain tab has only the pane's own memory of
// where its stream came from.
func (w *Workspace) sourcePaneLost(t *Tab, pane PaneContent) {
	if t == nil || pane == nil {
		return
	}
	// The pane may already be gone: a person closed it, a collapse
	// replaced it, the tab was shut. Only its session needs shutting
	// then — the same rule a local pane follows.
	n := nodeOfPane(t, pane)
	if n == nil || !containsTab(w.Tabs, t) {
		pane.Close()
		return
	}
	hs, _ := w.srcs.get(n.Source).(*herdrSource)
	addr := hcPaneAddr(pane)
	if hs == nil || addr == "" {
		// Nothing to ask about the terminal: keep the pane and what it
		// last drew rather than closing a place somebody was reading.
		w.changed()
		return
	}
	if hs.Status() == SourceOffline || hs.isDialing() {
		n.healed = false
		w.changed()
		return
	}
	if term := hs.Terminal(addr); term != nil && term.State == "live" {
		w.healSourcePane(t, n, pane, hs, addr)
		return
	}
	w.freezeSourcePane(t, n, pane, hs, addr)
}

// healSourcePane remakes a lost stream once. A machine that dropped an
// attach has not dropped the program: reattaching puts the same terminal
// back in the same pane. A second death is a different story — the
// reattach has had its chance, and the pane keeps its screen.
func (w *Workspace) healSourcePane(t *Tab, n *PaneNode, dead PaneContent, hs *herdrSource, addr string) {
	if n.healed {
		w.changed()
		return
	}
	n.healed = true
	go func() {
		time.Sleep(hcHealDelay)
		w.post(func() {
			// The pane was closed, frozen or remade while the delay
			// ran: this death was already answered.
			if !containsTab(w.Tabs, t) || n.Leaf != dead || nodeOfPane(t, dead) != n {
				return
			}
			if hs.Status() == SourceOffline || hs.isDialing() {
				n.healed = false
				w.changed()
				return
			}
			if hs.Terminal(addr) == nil {
				// The terminal is gone from the core: there is nothing
				// left to reattach, and closing the pane is not this
				// code's call.
				w.changed()
				return
			}
			p, err := hcBridgePane(w, hs.opts, addr, 0, 0)
			if err != nil {
				w.srcErr = i18n.T("gotta.outline.reattach_failed", addr, err.Error())
				w.changed()
				return
			}
			n.Leaf = p
			dead.Close()
			w.watchSourcePane(t, n, p)
			w.changed()
		})
	}()
}

// freezeSourcePane shows what a finished terminal left in the pane that
// was streaming it: `hc attach` refuses a finished terminal, so the pane
// runs the read that shows its last screen. The program ended; the pane
// does not have to.
func (w *Workspace) freezeSourcePane(t *Tab, n *PaneNode, dead PaneContent, hs *herdrSource, addr string) {
	p, err := hcReadPane(w, hs.opts, addr)
	if err != nil {
		// A terminal the core no longer lists has no last screen to
		// read: what the pane is showing is the attach's own error
		// (`no terminal "t3"`), which is not a screen anyone asked to
		// keep. Its place is what is left, and the place says so.
		if hs.Missing(addr) {
			mp := w.newMissingPane(hs, addr, "")
			// A terminal that vanished under a live pane is not
			// replaced behind the person's back: the card is the
			// question, and the button is the answer.
			mp.auto = false
			mp.bind(t, n)
			n.Leaf = mp
			n.healed = false
			dead.Close()
			w.changed()
			return
		}
		// A read that cannot be made leaves the pane with the last frame
		// its own screen drew — still readable, still in place.
		w.changed()
		return
	}
	n.Leaf = p
	n.healed = false
	dead.Close()
	// The read exits as soon as it has printed: that exit is the pane's
	// final state, not a lost stream.
	p.OnExit(func() { w.post(func() { w.changed() }) })
	w.changed()
}

// watchSourcePane hooks a pane a source owns to the rule above, so a
// remounted pane is watched exactly like the first one was.
func (w *Workspace) watchSourcePane(t *Tab, n *PaneNode, pane PaneContent) {
	p := pane
	p.OnExit(func() { w.post(func() { w.sourcePaneLost(t, p) }) })
}

// requestCloseSourcePane takes a machine's pane out of the window. The
// program keeps running: the pane is a view of a terminal, and closing a
// view is not closing the terminal. That is the whole point of a core
// that keeps terminals — the same reason closing this app does not end
// what it was watching.
//
// Ending the program is its own command (endSourcePane), because that is
// the one that loses work.
func (w *Workspace) requestCloseSourcePane(t *Tab, n *PaneNode) {
	// A machine's pane closes for real: ClosePane ends the terminal on
	// the machine and writes the arrangement back — a close that only
	// detached left a terminal nobody could close.
	t.ClosePane(w, n)
}

// endSourcePane ends the program behind a pane, then takes the pane
// away. This is the destructive one: it is asked for by name, and it
// says what it does before it does it. The close itself is the same
// real close an X does now — the confirm is what makes this one.
func (w *Workspace) endSourcePane(t *Tab, n *PaneNode) {
	w.askClose(i18n.T("gotta.outline.end_terminal"), i18n.T("gotta.outline.ends_terminal"),
		i18n.T("gotta.outline.end_terminal_yes"), 1, func() {
			// The pane goes first: once it is out of the tree its exit
			// is a close, not a lost stream, and no read pane is put
			// back in the place being taken away.
			t.ClosePane(w, n)
		})
}

// splitSourcePane splits a pane of a machine into another terminal on
// that machine. The terminal is started on the core — a local shell in a
// remote layout would be the one pane that is not where it says it is —
// so it lands in the pane a moment later, when the core answers with its
// address.
func (w *Workspace) splitSourcePane(t *Tab, dir int, second bool) error {
	node := t.Focused
	if node == nil || node.Leaf == nil {
		return nil
	}
	src := w.srcs.get(node.Source)
	starter, ok := src.(Starter)
	if !ok {
		return ErrNoSource
	}
	// The new terminal starts where the one being split sits: on the
	// machine's own filesystem, not this one's.
	cwd := t.FocusedCWD()
	if hs, ok := src.(*herdrSource); ok {
		if c := termCWD(hs.Terminal(hcPaneAddr(node.Leaf))); c != "" {
			cwd = c
		}
	}
	go func() {
		spec, err := starter.Start(cwd)
		w.post(func() {
			if err != nil {
				w.srcErr = i18n.T("gotta.outline.split_failed", err.Error())
				w.changed()
				return
			}
			// The pane may have been closed, or the tab shut, while the
			// core was starting the terminal: a pane with nowhere to go
			// is dropped, not put into another tab.
			if !containsTab(w.Tabs, t) || nodeOfPane(t, node.Leaf) != node {
				if spec != nil && spec.Term != "" {
					_ = src.Act(Ref{Source: src.Key(), Term: spec.Term}, Action{Kind: ActionKill})
				}
				return
			}
			pane, err := w.leafForSpec(spec)
			if err != nil || pane == nil || pane.Leaf == nil {
				if err != nil {
					w.srcErr = i18n.T("gotta.outline.split_failed", err.Error())
				}
				w.changed()
				return
			}
			leaf := insertPaneBeside(t, node, dir, second)
			leaf.Leaf = pane.Leaf
			leaf.Source = pane.Source
			w.watchSourcePane(t, leaf, pane.Leaf)
			t.Focused = leaf
			// The arrangement grew a pane: the machine's document is
			// the only thing that carries it past this window.
			w.syncSourceTab(t)
			w.changed()
		})
	}()
	return nil
}

// insertPaneBeside turns a leaf into a split and hands back the empty
// half for the new pane. The old leaf keeps its own node, so everything
// it remembered — its source, its name, its bounds — stays with it.
func insertPaneBeside(t *Tab, n *PaneNode, dir int, second bool) *PaneNode {
	old := *n
	old.hnd = ui.Handle{}
	old.dragH = ui.Handle{}
	old.confKey = ""
	leaf := &PaneNode{}
	*n = PaneNode{Dir: dir, Percent: 50, Source: old.Source}
	if second {
		n.Ch[0] = &old
		n.Ch[1] = leaf
	} else {
		n.Ch[0] = leaf
		n.Ch[1] = &old
	}
	return leaf
}

// tabSourceName is the machine a tab's panes come from, "" when they are
// this window's own. A tab that mixes machines has no single answer, so
// it gets no dot: the outline's rows say whose each pane is.
func (w *Workspace) tabSourceName(t *Tab) string {
	if t == nil {
		return ""
	}
	name := ""
	for _, n := range t.Leaves() {
		if n.Source == "" {
			continue
		}
		got := w.sourceName(n.Source)
		if got == "" {
			continue
		}
		if name != "" && name != got {
			return ""
		}
		name = got
	}
	return name
}

// nodeOfPane is the leaf holding a pane, nil when the tab no longer has
// it. A split rewrites the nodes above a leaf, so the tree is the only
// truth about where a pane sits.
func nodeOfPane(t *Tab, pane PaneContent) *PaneNode {
	if t == nil || pane == nil {
		return nil
	}
	for _, n := range t.Leaves() {
		if n.Leaf == pane {
			return n
		}
	}
	return nil
}

// sourceName is what a pane's source is called in the outline: a machine
// name, not a key. Empty for a pane the window runs itself, which is how
// a local row stays unlabelled.
func (w *Workspace) sourceName(key string) string {
	if key == "" || key == KeyLocal {
		return ""
	}
	if src := w.srcs.get(key); src != nil {
		return src.Name()
	}
	return key
}
