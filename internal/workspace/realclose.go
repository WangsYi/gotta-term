package workspace

import "gotta/internal/i18n"

// Closing for real while the app runs. A pane of a machine's space is
// the machine's own pane: closing it in this window ends its terminal
// there, and the machine's document forgets the arrangement that went
// with it — otherwise a killed terminal comes back as a repair pane
// and a closed tab never really closes. Only program exit leaves the
// machine untouched: a window close shuts pane processes directly and
// never passes through these paths.

// releaseSourceLeaf ends the terminal a leaving pane streamed, when no
// pane of this window still shows it. Called after the pane has left
// its tab, so a pane that moved away — not closed — is not the pane
// this asks about.
func (w *Workspace) releaseSourceLeaf(n *PaneNode) {
	if n == nil || n.Source == "" {
		return
	}
	hs, ok := w.srcs.get(n.Source).(*herdrSource)
	if !ok {
		return
	}
	addr := hcPaneAddr(n.Leaf)
	if addr == "" || w.paneStreaming(n.Source, addr) {
		return
	}
	go func() {
		if err := hs.KillTerm(addr); err != nil {
			// The link could not perform the close: remember it, or
			// the agent outlives its tab and the document brings both
			// back at the next read.
			hs.pendKill(addr)
		}
	}()
}

// closeSourceTab ends every herdr terminal streamed by t's leaves when the
// tab closes while the app runs. Called after t has left the strip so a
// pane still streaming elsewhere stays alive.
func (w *Workspace) closeSourceTab(t *Tab) {
	if t == nil {
		return
	}
	for _, n := range t.Leaves() {
		w.releaseSourceLeaf(n)
	}
}

// confirmCloseSpace asks before a space goes. Closing one closes every tab
// in it (ending any herdr terminals those tabs still hold).
func (w *Workspace) confirmCloseSpace(sp WSpace) {
	w.ask = &confirmAsk{
		open:    true,
		title:   i18n.T("gotta.space.close_title"),
		message: i18n.T("gotta.space.close_own_msg", sp.Name),
		confirm: i18n.T("gotta.space.close_confirm"),
		danger:  true,
		onYes: func() {
			w.closeOwnSpace(sp)
		},
	}
	w.changed()
}
