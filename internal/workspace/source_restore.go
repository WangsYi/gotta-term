package workspace

import (
	"context"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/hc"
)

// A tab opened from a machine is an ordinary tab, and an ordinary tab is
// saved: its panes are written down with where they came from. That is
// the difference between a restart that brings the tab back and one that
// quietly turns every remote pane into a local shell.
//
// The machines themselves are saved beside the tabs — one entry per
// machine, with the way in — because a pane's stream needs a connection
// before there is anything to attach to. Restore dials them, then opens
// the tabs that were waiting.

// SourceState is one machine a saved tab streamed from: the options a
// dial needs, and the key its panes remember it by.
type SourceState struct {
	Key     string `json:"key"`
	Machine string `json:"machine,omitempty"`
	Via     string `json:"via,omitempty"`
	Wsl     string `json:"wsl,omitempty"`
	Session string `json:"session,omitempty"`
	Bin     string `json:"bin,omitempty"`
}

// sourceStates is what a save has to remember about the machines this
// window holds: one entry each, with the way in.
func (w *Workspace) sourceStates() []SourceState {
	if w == nil {
		return nil
	}
	var out []SourceState
	seen := map[string]bool{}
	for _, src := range w.srcs.all() {
		dial, ok := src.(interface{ Dial() hc.Options })
		if !ok || seen[src.Key()] {
			continue
		}
		seen[src.Key()] = true
		o := dial.Dial()
		out = append(out, SourceState{
			Key:     src.Key(),
			Machine: o.Machine,
			Via:     o.Via,
			Wsl:     o.Wsl,
			Session: o.Session,
			Bin:     o.Bin,
		})
	}
	return out
}

// tabSourceKeys is the machines a saved tab's panes come from.
func tabSourceKeys(n *NodeState) []string {
	if n == nil {
		return nil
	}
	if n.Source != "" {
		return []string{n.Source}
	}
	var out []string
	for _, ch := range n.Ch {
		out = append(out, tabSourceKeys(ch)...)
	}
	return out
}

func sourceReady(src Source) bool {
	if src == nil {
		return false
	}
	if hs, ok := src.(*herdrSource); ok {
		return hs.Status() == SourceOnline || hs.hasSub()
	}
	return src.Status() == SourceOnline
}

// restoreSource dials a saved machine and puts it back in the registry.
// The tabs waiting for it open as soon as it is up — a moment after the
// window, the way a restored client tab already arrives.
func (w *Workspace) restoreSource(ss SourceState) {
	opts := hc.Options{
		Machine: ss.Machine,
		Via:     ss.Via,
		Wsl:     ss.Wsl,
		Session: ss.Session,
		Bin:     ss.Bin,
	}
	src, _ := w.srcs.get(ss.Key).(*herdrSource)
	if src == nil {
		src = newHerdrSource(opts, nil, nil)
		src.markEverConnected()
		w.srcs.add(src)
	}
	if !src.beginDial("", true) {
		return
	}
	onCancel := func() {
		if w.srcs.get(ss.Key) == src {
			src.endDial()
			src.offline()
			w.changed()
		}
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
				if err != nil {
					if c != nil {
						_ = c.Close()
					}
					if w.srcs.get(ss.Key) == src {
						src.endDial()
						src.offline()
					}
					// The machine did not come back. Its tabs stay
					// held, and the sidebar still lists what it had:
					// one click opens a space again once it is up.
					w.srcErr = ss.Key + ": " + err.Error()
					restoreLog("source %q did not come back: %v", ss.Key, err)
					w.changed()
					return
				}
				if w.srcs.get(ss.Key) != src || w.sourcesClosed || src.isClosed() {
					if ssub, ok := sub.(*hc.Subscription); ok && ssub != nil {
						_ = ssub.Close()
					}
					if c != nil {
						_ = c.Close()
					}
					return
				}
				src.endDial()
				src = w.hcSourceUp(dial, c, sub)
				if c == nil {
					w.hcLoadLayout(src)
				}
				w.healTabSpaces()
				w.bindRestoredTabs(src)
				w.hcWireSource(src)
				w.reconcileSourcePanes(src)
				if key := w.restoreSpace; key != "" {
					switch {
					case w.spaceOf(key) != nil:
						w.restoreSpace = ""
						if w.restoreLegacyHC && len(w.spaceTabs(key)) == 0 {
							w.enterSpace(key)
						} else {
							w.useSpace(key)
						}
					case machineOfSpace(key) == src.key:
						w.restoreSpace = ""
						if w.curSpace().Source != src.key {
							if sps := w.sourceSpaces(src); len(sps) > 0 {
								w.useSpace(sps[0].Key)
							}
						}
					}
				}
				w.changed()
			})
		}()
	}, onCancel)
}

// holdTab parks a restored tab until the machine its panes stream from
// is back. A pane with nowhere to attach would otherwise be rebuilt as a
// local shell — the one thing it is not.
func (w *Workspace) holdTab(ts TabState) {
	w.held = append(w.held, ts)
}

// openHeld opens every held tab whose machines are all up. Called when a
// machine joins the registry, so a slow dial holds only its own tabs.
func (w *Workspace) openHeld() {
	if len(w.held) == 0 {
		return
	}
	var opened []*Tab
	kept := w.held[:0]
	for _, ts := range w.held {
		ready := true
		for _, key := range tabSourceKeys(ts.Root) {
			if !sourceReady(w.srcs.get(key)) {
				ready = false
				break
			}
		}
		if !ready {
			kept = append(kept, ts)
			continue
		}
		root, err := w.rebuild(ts.Root)
		if err != nil {
			restoreLog("held tab %q could not be rebuilt: %v", ts.Rename, err)
			continue
		}
		// The space is the tab's own: a held herdr tab returns to its
		// machine's space, not to this machine's default.
		opened = append(opened, &Tab{Rename: ts.Rename, Color: ts.Color, Pinned: ts.Pinned, Space: ts.Space,
			Root: root, Focused: firstLeaf(root), bounds: map[*PaneNode]ui.Rect{}})
	}
	w.held = kept
	if len(opened) == 0 {
		return
	}
	// The startup tab was only a placeholder for the tabs that were
	// still on their way: now that one has arrived, it goes.
	if w.startupTabs > 0 && w.startupTabs <= len(w.Tabs) {
		for _, t := range w.Tabs[:w.startupTabs] {
			for _, l := range t.Leaves() {
				l.Leaf.Close()
			}
		}
		w.Tabs = w.Tabs[w.startupTabs:]
		w.startupTabs = 0
	}
	for _, t := range opened {
		w.wireSpecExit(t, t.Root)
		w.Tabs = append(w.Tabs, t)
	}
	w.fixActive()
	w.changed()
}
