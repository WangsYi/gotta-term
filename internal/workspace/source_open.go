package workspace

import (
	"errors"

	"github.com/egoist/mygo/ui"

	"gotta/internal/hc"
)

// Dial is the connection a source's panes ride on. A pane is a stream of
// one core terminal, and the attach has to run the way that connection
// runs — local binary, wsl distro, or through the same ssh hop.
func (s *herdrSource) Dial() hc.Options { return s.opts }

// openSourceEntry opens one entry of a source as a tab. It is the whole
// point of the Source seam: the window asks for a pane tree and puts it
// in a tab, without knowing whether it came from a local shell or from
// another machine's herdr space.
func (w *Workspace) openSourceEntry(src Source, ref Ref, name string) *Tab {
	if src == nil {
		return nil
	}
	ref.Source = src.Key()
	// A space opened twice is the same space: bring its tab forward
	// instead of growing a second copy of it.
	if hs, ok := src.(*herdrSource); ok {
		if t := hs.openTab(ref); t != nil {
			if i := indexOfTab(w.Tabs, t); i >= 0 {
				w.Active = i
				w.changed()
				return t
			}
		}
	}
	spec, err := src.Open(ref)
	if err != nil {
		w.srcErr = "open: " + err.Error()
		w.changed()
		return nil
	}
	root, err := w.nodeForSpec(spec)
	if err != nil {
		w.srcErr = "open: " + err.Error()
		w.changed()
		return nil
	}
	w.srcErr = ""
	t := &Tab{Root: root, Focused: firstLeaf(root), bounds: map[*PaneNode]ui.Rect{}, Space: spaceKey(src.Key(), ref.Group)}
	if name != "" {
		t.Rename, t.named = name, true
	}
	w.wireSpecExit(t, root)
	if hs, ok := src.(*herdrSource); ok {
		hs.remember(ref, t)
	}
	w.Tabs = append(w.Tabs, t)
	w.useSpace(t.Space)
	w.Active = indexOfTab(w.Tabs, t)
	w.changed()
	return t
}

func sameTermAddr(hs *herdrSource, have, want string) bool {
	if have == "" || want == "" {
		return false
	}
	if have == want {
		return true
	}
	if hs != nil {
		if m := hs.machine; m != "" {
			if have == m+"/"+want || m+"/"+have == want {
				return true
			}
		}
		if rep := hs.repairedTerm(want); rep != "" && sameTermAddr(nil, have, rep) {
			return true
		}
	}
	return false
}

// tabStreaming finds the window tab already streaming exactly the
// terminals a source entry names, in that entry's space. A restart
// rebuilds a machine's tabs from the window's own save before the
// document is read; the two describe one tab, and opening the entry
// again would be a second window onto the same screens.
func (w *Workspace) tabStreaming(src Source, ref Ref) *Tab {
	spec, err := src.Open(ref)
	if err != nil {
		return nil
	}
	want := specTerms(spec)
	if len(want) == 0 {
		return nil
	}
	hs, _ := src.(*herdrSource)
	key := spaceKey(src.Key(), ref.Group)
	for _, t := range w.Tabs {
		if w.tabSpace(t) != key {
			continue
		}
		var got []string
		mismatch := false
		for _, n := range t.Leaves() {
			if n.Source == "" {
				continue // skip local leaves (e.g. a split editor)
			}
			if n.Source != src.Key() {
				mismatch = true
				break
			}
			got = append(got, hcPaneAddr(n.Leaf))
		}
		if mismatch || len(got) != len(want) {
			continue
		}
		allMatch := true
		for i := range want {
			if !sameTermAddr(hs, got[i], want[i]) {
				allMatch = false
				break
			}
		}
		if allMatch {
			return t
		}
	}
	return nil
}

// bindRestoredTabs links already-restored tabs back to their herdr document
// entries in hs.open without opening any additional tabs.
func (w *Workspace) bindRestoredTabs(hs *herdrSource) {
	if hs == nil {
		return
	}
	for _, g := range hs.Groups() {
		for _, e := range g.Entries {
			ref := Ref{Source: hs.key, Group: g.ID, Entry: e.ID}
			if existing := hs.openTab(ref); existing != nil && indexOfTab(w.Tabs, existing) >= 0 {
				continue
			}
			if t := w.tabStreaming(hs, ref); t != nil {
				hs.remember(ref, t)
			}
		}
	}
}

// specTerms are the terminals a spec's leaves stream, in order.
func specTerms(s *PaneSpec) []string {
	if s == nil {
		return nil
	}
	if s.Leaf() {
		if s.Source == "" || s.Source == KeyLocal || s.Term == "" {
			return nil
		}
		return []string{s.Term}
	}
	return append(specTerms(s.Kids[0]), specTerms(s.Kids[1])...)
}

// wireSpecExit hooks each leaf of a source-built tree to what its exit
// means. A pane this window runs closes its place; a pane of a machine
// keeps its last screen and heals its stream — the difference a tab
// opened from a source makes.
func (w *Workspace) wireSpecExit(t *Tab, n *PaneNode) {
	if n == nil {
		return
	}
	if n.Leaf != nil {
		p := n.Leaf
		// A card standing in for a gone terminal is not a stream: it
		// fills itself in once it knows where it sits, and its going
		// away is a close, not a lost link.
		if mp, ok := p.(*missingPane); ok {
			mp.bind(t, n)
			return
		}
		if n.Source != "" {
			w.watchSourcePane(t, n, p)
			return
		}
		p.OnExit(func() { w.post(func() { w.paneExited(t, p) }) })
		return
	}
	w.wireSpecExit(t, n.Ch[0])
	w.wireSpecExit(t, n.Ch[1])
}

// nodeForSpec builds a pane tree from what a source hands over. A local
// leaf is a shell the window makes; a remote leaf is a stream of that
// source's terminal, attached the way the source dials.
//
// One half of a split failing does not take the other with it: a machine
// that lost one terminal still shows the rest.
func (w *Workspace) nodeForSpec(s *PaneSpec) (*PaneNode, error) {
	if s == nil {
		return nil, errEmpty
	}
	if s.Leaf() {
		return w.leafForSpec(s)
	}
	a, aerr := w.nodeForSpec(s.Kids[0])
	b, berr := w.nodeForSpec(s.Kids[1])
	switch {
	case a == nil && b == nil:
		if aerr != nil {
			return nil, aerr
		}
		return nil, berr
	case a == nil:
		return b, nil
	case b == nil:
		return a, nil
	}
	pct := s.Percent
	if pct <= 0 || pct >= 100 {
		pct = 50
	}
	// A split is the machine's when either half is: the pane's source is
	// what the outline shows, so it is taken from the leaves below.
	return &PaneNode{Dir: s.Dir, Percent: pct, Source: specSource(s), Ch: [2]*PaneNode{a, b}}, nil
}

// specSource is where a spec's panes come from: the first leaf that has
// a source of its own.
func specSource(s *PaneSpec) string {
	if s == nil {
		return ""
	}
	if s.Leaf() {
		if s.Source == KeyLocal {
			return ""
		}
		return s.Source
	}
	if src := specSource(s.Kids[0]); src != "" {
		return src
	}
	return specSource(s.Kids[1])
}

// leafForSpec is one pane: a local shell, or a stream of a core terminal.
func (w *Workspace) leafForSpec(s *PaneSpec) (*PaneNode, error) {
	if s.Source == "" || s.Source == KeyLocal {
		p, err := w.newPaneIn(s.Shell, s.Cwd)
		if err != nil {
			return nil, err
		}
		return &PaneNode{Leaf: p}, nil
	}
	src := w.srcs.get(s.Source)
	if src == nil {
		return nil, ErrNoSource
	}
	dial, ok := src.(interface{ Dial() hc.Options })
	if !ok {
		return nil, errors.New("workspace: source cannot open panes")
	}
	// The document keeps the place; the machine keeps the program. A
	// pane naming a terminal the machine no longer has is filled where
	// it stood — attaching to it would only put hc's error screen in
	// the pane, which is the bug this branch exists to fix.
	if hs, ok := src.(*herdrSource); ok && hs.Missing(s.Term) {
		return &PaneNode{Leaf: w.newMissingPane(hs, s.Term, s.Cwd), Source: s.Source}, nil
	}
	p, err := hcBridgePane(w, dial.Dial(), s.Term, 0, 0)
	if err != nil {
		return nil, err
	}
	return &PaneNode{Leaf: p, Source: s.Source}, nil
}
