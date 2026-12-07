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

// closeSourceTab is what a tab of a machine's space takes with it:
// each pane's terminal ends on the machine, and the document forgets
// the tab the window showed. Runs after the tab has left the strip, so
// a pane this window still streams elsewhere stays alive.
func (w *Workspace) closeSourceTab(t *Tab) {
	if t == nil || !w.isHerdrSpaceKey(w.tabSpace(t)) {
		return
	}
	m := machineOfSpace(w.tabSpace(t))
	hs, ok := w.srcs.get(m).(*herdrSource)
	if !ok {
		return
	}
	for _, n := range t.Leaves() {
		w.releaseSourceLeaf(n)
	}
	ref, ok := hs.refOf(t)
	if !ok {
		return // a tab the machine never arranged: its terminals alone
	}
	go func() {
		if err := hs.RemoveTabDoc(ref.Group, ref.Entry); err != nil {
			// A lost link could not drop the tab: remember it, or the
			// document resurrects the tab — and its agent — at the
			// next read.
			hs.pendRemove(ref.Group, ref.Entry)
		}
		w.post(func() { w.changed() })
	}()
}

// ensureSourceTabDoc gives a tab of a herdr machine an entry in that
// machine's document when it has none yet. A tab started in this window
// — "new terminal in this space" — has no arrangement until the
// machine's own app makes one; a pane moved into it must not wait that
// long, or the pane would leave the tab that named it and land in a tab
// the next launch cannot read.
func (w *Workspace) ensureSourceTabDoc(t *Tab) {
	if t == nil {
		return
	}
	if !w.isHerdrSpaceKey(w.tabSpace(t)) {
		return
	}
	m := machineOfSpace(w.tabSpace(t))
	hs, ok := w.srcs.get(m).(*herdrSource)
	if !ok {
		return
	}
	if _, found := hs.refOf(t); found {
		return // already the document's
	}
	box := sourceBox(t.Root)
	if box == nil {
		return
	}
	sp := w.spaceOf(w.tabSpace(t))
	if sp == nil || sp.ID == "" || sp.ID == "_" {
		return // no space to put it in yet
	}
	id, err := hs.AddTabDoc(sp.ID, box)
	if err != nil {
		w.srcErr = err.Error()
		w.changed()
		return
	}
	hs.remember(Ref{Source: hs.key, Group: sp.ID, Entry: id}, t)
}

// syncSourceTab writes a machine's tab arrangement back to its
// document: a split, a drag, a pane closed — the document is what the
// next launch restores, so the change only counts when it lands there.
// The tree is read here on the UI thread; the write runs beside it.
func (w *Workspace) syncSourceTab(t *Tab) {
	if t == nil {
		return
	}
	if !w.isHerdrSpaceKey(w.tabSpace(t)) {
		return
	}
	m := machineOfSpace(w.tabSpace(t))
	hs, ok := w.srcs.get(m).(*herdrSource)
	if !ok {
		return
	}
	ref, ok := hs.refOf(t)
	if !ok {
		return // a tab the machine never arranged
	}
	box := sourceBox(t.Root)
	go func() { _ = hs.WriteTabDoc(ref, box) }()
}

// confirmCloseSpace asks before a space goes. Closing one ends every
// tab in it, and on a herdr machine it drops the space from that
// machine's document as well — no click brings that back, so the ask
// comes first.
func (w *Workspace) confirmCloseSpace(sp WSpace) {
	msg := i18n.T("gotta.space.close_own_msg", sp.Name)
	herdr := w.isHerdrSpace(sp)
	if herdr {
		msg = i18n.T("gotta.space.close_msg", sp.Name)
	}
	w.ask = &confirmAsk{
		open:    true,
		title:   i18n.T("gotta.space.close_title"),
		message: msg,
		confirm: i18n.T("gotta.space.close_confirm"),
		danger:  true,
		onYes: func() {
			if herdr {
				w.closeSourceSpace(sp)
			} else {
				w.closeOwnSpace(sp)
			}
		},
	}
	w.changed()
}

// closeSourceSpace takes a machine's space out of the window for real:
// its tabs close — each ending its terminals and leaving the document —
// and the document drops the space itself.
func (w *Workspace) closeSourceSpace(sp WSpace) {
	for i := len(w.Tabs) - 1; i >= 0; i-- {
		if w.tabSpace(w.Tabs[i]) == sp.Key {
			w.CloseTab(i)
		}
	}
	if hs, ok := w.srcs.get(sp.Source).(*herdrSource); ok {
		go func() {
			if err := hs.RemoveSpaceDoc(sp.ID); err != nil {
				// A lost link could not drop the space: remember it,
				// or the document brings the space back at the next
				// read.
				hs.pendSpace(sp.ID)
			}
			w.post(func() { w.changed() })
		}()
	}
	if w.space == sp.Key {
		w.useSpace(spaceKey("", localSpaceID))
	}
	w.changed()
}
