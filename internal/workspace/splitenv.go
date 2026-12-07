package workspace

import (
	"errors"
	"strings"

	"github.com/egoist/mygo/ui"

	"gotta/internal/i18n"
	"gotta/internal/shell"
	"gotta/internal/sshconfig"
	"gotta/internal/termview"
)

// resolveSplitTarget resolves t (falling back to ActiveTab) and target (falling
// back to t.Focused or the first leaf of t.Root).
func (w *Workspace) resolveSplitTarget(t *Tab, target *PaneNode) (*Tab, *PaneNode) {
	if t == nil {
		t = w.ActiveTab()
	}
	if t == nil {
		return nil, nil
	}
	if target == nil || !t.rootHas(target) || target.Leaf == nil {
		target = t.Focused
	}
	if (target == nil || target.Leaf == nil) && t.Root != nil {
		target = firstLeaf(t.Root)
	}
	return t, target
}

// insertLeafBeside splits target (defaulting to t.Focused / firstLeaf) in dir
// and mounts leaf (owned by source) into the new half. The new internal split
// node keeps Source == "" so mixed-environment trees remain pure at the leaves.
func (w *Workspace) insertLeafBeside(t *Tab, target *PaneNode, dir int, second bool, leaf PaneContent, source string) *PaneNode {
	if w == nil || leaf == nil {
		return nil
	}
	t, target = w.resolveSplitTarget(t, target)
	if t == nil {
		return nil
	}
	newLeaf := &PaneNode{Leaf: leaf, Source: source}
	if target == nil || target.Leaf == nil {
		t.Root = newLeaf
		t.Focused = newLeaf
		t.Maxed = false
		w.wireLeaf(t, newLeaf)
		w.changed()
		return newLeaf
	}
	old := *target
	old.hnd = ui.Handle{}
	old.dragH = ui.Handle{}
	old.confKey = ""
	*target = PaneNode{Dir: dir, Percent: 50}
	if second {
		target.Ch[0], target.Ch[1] = &old, newLeaf
	} else {
		target.Ch[0], target.Ch[1] = newLeaf, &old
	}
	w.swapNodeMeta(target, &old)
	w.wireLeaf(t, &old)
	w.wireLeaf(t, newLeaf)
	t.Focused = newLeaf
	t.Maxed = false
	w.changed()
	return newLeaf
}

// SplitShell splits the active tab's focused pane using an explicit shellID
// (local shell or "wsl:<distro>").
func (w *Workspace) SplitShell(dir int, shellID string) error {
	return w.splitShellAt(nil, nil, dir, shellID)
}

func (w *Workspace) splitShellAt(t *Tab, target *PaneNode, dir int, shellID string) error {
	if w == nil {
		return nil
	}
	t, target = w.resolveSplitTarget(t, target)
	if t == nil {
		return w.AddTabShell(shellID, "")
	}
	cwd := ""
	if !strings.HasPrefix(shellID, "wsl:") && target != nil && target.Leaf != nil && target.Source == "" {
		if tp, ok := target.Leaf.(*termview.Pane); !ok {
			cwd = target.Leaf.CWD()
		} else if tp.Sess != nil && tp.Sess.SSHHost == "" && !strings.HasPrefix(tp.Sess.ShellID(), "wsl:") {
			cwd = target.Leaf.CWD()
		}
	}
	pane, err := w.newPaneIn(shellID, cwd)
	if err != nil {
		return err
	}
	w.insertLeafBeside(t, target, dir, true, pane, "")
	return nil
}

// SplitSSH splits the active tab's focused pane to an SSH host.
func (w *Workspace) SplitSSH(dir int, host string) error {
	return w.splitSSHHostAt(nil, nil, dir, host, nil)
}

func (w *Workspace) splitSSHHostAt(t *Tab, target *PaneNode, dir int, host string, args []string) error {
	if w == nil {
		return nil
	}
	host = strings.TrimSpace(host)
	if host == "" {
		return nil
	}
	t, target = w.resolveSplitTarget(t, target)
	if t == nil {
		w.AddTabSSH(sshconfig.Host{Alias: host})
		return nil
	}
	pane, err := w.makeSSHPane(host, args)
	if err != nil {
		return err
	}
	w.insertLeafBeside(t, target, dir, true, pane, "")
	return nil
}

func (w *Workspace) resolveHerdrSource(sourceKey string) *herdrSource {
	if sourceKey != "" {
		hs, _ := w.srcs.get(sourceKey).(*herdrSource)
		return hs
	}
	srcs := w.herdrSources()
	for _, s := range srcs {
		if s.Status() == SourceOnline {
			return s
		}
	}
	if len(srcs) > 0 {
		return srcs[0]
	}
	return nil
}

// SplitHerdrNew spawns a fresh terminal on sourceKey (or the first online
// herdr source when empty) and splits it beside the active focused pane.
func (w *Workspace) SplitHerdrNew(dir int, sourceKey string) error {
	return w.splitHerdrNewAt(nil, nil, dir, sourceKey)
}

func (w *Workspace) splitHerdrNewAt(t *Tab, target *PaneNode, dir int, sourceKey string) error {
	if w == nil {
		return nil
	}
	hs := w.resolveHerdrSource(sourceKey)
	if hs == nil {
		err := errors.New(i18n.T("gotta.outline.core_offline"))
		w.srcErr = err.Error()
		w.changed()
		return err
	}
	t, target = w.resolveSplitTarget(t, target)
	if t == nil {
		w.newHerdrTab(hs)
		return nil
	}
	cwd := ""
	if target != nil && target.Source == hs.Key() && target.Leaf != nil {
		if c := termCWD(hs.Terminal(hcPaneAddr(target.Leaf))); c != "" {
			cwd = c
		} else {
			cwd = target.Leaf.CWD()
		}
	}
	go func() {
		spec, err := hs.Start(cwd)
		w.post(func() {
			if err != nil {
				w.srcErr = err.Error()
				w.changed()
				return
			}
			if !containsTab(w.Tabs, t) {
				name := ""
				if term := hs.Terminal(spec.Term); term != nil {
					name = term.DisplayName()
				}
				w.openSpecAsTab(hs, spec, name)
				return
			}
			curTarget := target
			if !t.rootHas(curTarget) || curTarget.Leaf == nil {
				curTarget = t.Focused
			}
			if (curTarget == nil || curTarget.Leaf == nil) && t.Root != nil {
				curTarget = firstLeaf(t.Root)
			}
			leaf, lerr := w.leafForSpec(spec)
			if lerr != nil {
				w.srcErr = "open: " + lerr.Error()
				w.changed()
				return
			}
			if leaf.Leaf != nil {
				w.insertLeafBeside(t, curTarget, dir, true, leaf.Leaf, leaf.Source)
			}
		})
	}()
	return nil
}

// SplitHerdrTerm mounts an existing remote herdr terminal beside the active
// focused pane (or jumps to it when already mounted).
func (w *Workspace) SplitHerdrTerm(dir int, sourceKey, termAddr string) error {
	return w.splitHerdrTermAt(nil, nil, dir, sourceKey, termAddr)
}

func (w *Workspace) splitHerdrTermAt(t *Tab, target *PaneNode, dir int, sourceKey, termAddr string) error {
	if w == nil {
		return nil
	}
	hs, _ := w.srcs.get(sourceKey).(*herdrSource)
	if hs == nil {
		return ErrNoSource
	}
	if w.paneStreaming(sourceKey, termAddr) {
		w.jumpToTerm(hs, termAddr)
		return nil
	}
	t, target = w.resolveSplitTarget(t, target)
	if t == nil {
		name := ""
		if term := hs.Terminal(termAddr); term != nil {
			name = term.DisplayName()
		}
		w.openSpecAsTab(hs, &PaneSpec{Source: sourceKey, Term: termAddr}, name)
		return nil
	}
	leaf, err := w.leafForSpec(&PaneSpec{Source: sourceKey, Term: termAddr})
	if err != nil {
		w.srcErr = "open: " + err.Error()
		w.changed()
		return err
	}
	if leaf.Leaf != nil {
		w.insertLeafBeside(t, target, dir, true, leaf.Leaf, leaf.Source)
	}
	return nil
}

func (w *Workspace) newHerdrTab(src *herdrSource) {
	w.newHerdrTabWith(src, "")
}

func (w *Workspace) newHerdrTabInCurrentSpace(sourceKey, cwd string) {
	hs, ok := w.srcs.get(sourceKey).(*herdrSource)
	if !ok || hs == nil {
		return
	}
	w.newHerdrTabWith(hs, cwd)
}

func (w *Workspace) newHerdrTabWith(hs *herdrSource, cwd string) {
	if w == nil || hs == nil {
		return
	}
	if hs.conn() == nil {
		w.srcErr = i18n.T("gotta.outline.core_offline")
		w.changed()
		return
	}
	go func() {
		spec, err := hs.Start(cwd)
		w.post(func() {
			if err != nil {
				w.srcErr = err.Error()
				w.changed()
				return
			}
			name := ""
			if term := hs.Terminal(spec.Term); term != nil {
				name = term.DisplayName()
			}
			w.openSpecAsTab(hs, spec, name)
		})
	}()
}

// splitEnvMenu appends "Split right to…" and "Split down to…" submenus onto m.
func (w *Workspace) splitEnvMenu(m *ui.Menu, t *Tab, target *PaneNode) {
	if t == nil {
		return
	}
	m.Submenu(i18n.T("gotta.split.right_to"), func(sm *ui.Menu) {
		w.splitEnvTargetsMenu(sm, t, target, DirH)
	})
	m.Submenu(i18n.T("gotta.split.down_to"), func(sm *ui.Menu) {
		w.splitEnvTargetsMenu(sm, t, target, DirV)
	})
}

// splitEnvTargetsMenu populates directional cross-environment split targets
// (local shells, WSL distros, SSH hosts, and online herdr sources).
func (w *Workspace) splitEnvTargetsMenu(m *ui.Menu, t *Tab, target *PaneNode, dir int) {
	for _, sh := range shell.Available() {
		sh := sh
		if m.Item(sh.Name).Chosen() {
			_ = w.splitShellAt(t, target, dir, sh.ID)
		}
	}
	if hosts := sshconfig.Hosts(sshconfig.ConfigFile()); len(hosts) > 0 {
		m.Separator()
		m.Submenu(i18n.T("gotta.nav.ssh"), func(sm *ui.Menu) {
			for _, h := range hosts {
				h := h
				if sm.Item(h.Label()).Chosen() {
					_ = w.splitSSHHostAt(t, target, dir, h.Alias, nil)
				}
			}
		})
	}
	var online []*herdrSource
	for _, hs := range w.herdrSources() {
		if hs.Status() == SourceOnline {
			online = append(online, hs)
		}
	}
	if len(online) > 0 {
		m.Separator()
		for _, hs := range online {
			hs := hs
			if m.Item(i18n.T("gotta.split.herdr_item", hs.Name())).Chosen() {
				_ = w.splitHerdrNewAt(t, target, dir, hs.Key())
			}
		}
	}
}
