package workspace

import (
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
// and mounts leaf into the new half.
func (w *Workspace) insertLeafBeside(t *Tab, target *PaneNode, dir int, second bool, leaf PaneContent) *PaneNode {
	if w == nil || leaf == nil {
		return nil
	}
	t, target = w.resolveSplitTarget(t, target)
	if t == nil {
		return nil
	}
	newLeaf := &PaneNode{Leaf: leaf}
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
	if !strings.HasPrefix(shellID, "wsl:") && target != nil && target.Leaf != nil {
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
	w.insertLeafBeside(t, target, dir, true, pane)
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
	w.insertLeafBeside(t, target, dir, true, pane)
	return nil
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
// (local shells, WSL distros, and SSH hosts).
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
}
