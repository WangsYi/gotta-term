package workspace

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcli"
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

// splitPlacement maps (dir, second) to LaunchAgentRequest.Placement.
func splitPlacement(dir int, second bool) string {
	if dir == DirV {
		if second {
			return "split-below"
		}
		return "split-above"
	}
	if second {
		return "split-right"
	}
	return "split-left"
}

// SplitShell splits the active tab's focused pane using an explicit shellID
// (local shell or "wsl:<distro>").
func (w *Workspace) SplitShell(dir int, shellID string) error {
	return w.splitShellAtDir(nil, nil, dir, true, shellID)
}

func (w *Workspace) splitShellAt(t *Tab, target *PaneNode, dir int, shellID string) error {
	return w.splitShellAtDir(t, target, dir, true, shellID)
}

func (w *Workspace) splitShellAtDir(t *Tab, target *PaneNode, dir int, second bool, shellID string) error {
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
	w.insertLeafBeside(t, target, dir, second, pane)
	return nil
}

// SplitSSH splits the active tab's focused pane to an SSH host.
func (w *Workspace) SplitSSH(dir int, host string) error {
	return w.splitSSHHostAtDir(nil, nil, dir, true, host, nil)
}

func (w *Workspace) splitSSHHostAt(t *Tab, target *PaneNode, dir int, host string, args []string) error {
	return w.splitSSHHostAtDir(t, target, dir, true, host, args)
}

func (w *Workspace) splitSSHHostAtDir(t *Tab, target *PaneNode, dir int, second bool, host string, args []string) error {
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
	w.insertLeafBeside(t, target, dir, second, pane)
	return nil
}

// splitCreateMenu populates the menu asking what to create in a new split
// beside target in t: plain terminal, installed/quick agents, CLI mode agents,
// other shells/WSL/SSH environments, or the custom New Session launcher.
func (w *Workspace) splitCreateMenu(m *ui.Menu, t *Tab, target *PaneNode, dir int, second bool) {
	if w == nil {
		return
	}
	t, target = w.resolveSplitTarget(t, target)
	if t == nil {
		return
	}
	targetID, dirCwd := w.activeProjectTargetAndDir(target)
	placement := splitPlacement(dir, second)
	if m.Item(i18n.T("gotta.sidebar.new_shell")).Chosen() {
		t.Focused = target
		_ = t.Split(w, dir, second)
	}
	agents := w.projectQuickAgents(targetID)
	if len(agents) > 0 {
		m.Separator()
		limit := min(len(agents), 12)
		var dual []agentcli.Preset
		for _, pre := range agents[:limit] {
			pre := pre
			binPath := ""
			if dm := w.daemon; dm != nil {
				if probe, ok := dm.envProbes[targetID]; ok {
					for _, ag := range probe.Agents {
						if ag.Preset.ID == pre.ID && ag.Installed {
							binPath = ag.Path
							break
						}
					}
				}
			}
			if m.Item(pre.Name).Chosen() {
				w.launchQuickSession(LaunchAgentRequest{
					TargetID:   targetID,
					AgentID:    pre.ID,
					BinaryPath: binPath,
					Cwd:        dirCwd,
					Placement:  placement,
					SplitTab:   t,
					SplitNode:  target,
				}, false, false)
			}
			if pre.SupportsStructured() {
				dual = append(dual, pre)
			}
		}
		if len(dual) > 0 {
			m.Submenu(i18n.T("gotta.quicklaunch.cli_mode_sub"), func(sm *ui.Menu) {
				for _, pre := range dual {
					pre := pre
					binPath := ""
					if dm := w.daemon; dm != nil {
						if probe, ok := dm.envProbes[targetID]; ok {
							for _, ag := range probe.Agents {
								if ag.Preset.ID == pre.ID && ag.Installed {
									binPath = ag.Path
									break
								}
							}
						}
					}
					if sm.Item(pre.Name).Chosen() {
						w.launchQuickSession(LaunchAgentRequest{
							TargetID:   targetID,
							AgentID:    pre.ID,
							BinaryPath: binPath,
							Cwd:        dirCwd,
							Placement:  placement,
							SplitTab:   t,
							SplitNode:  target,
						}, true, false)
					}
				}
			})
		}
	}
	m.Separator()
	m.Submenu(i18n.T("gotta.split.other_env"), func(sm *ui.Menu) {
		w.splitEnvTargetsMenuDir(sm, t, target, dir, second)
	})
	if m.Item(i18n.T("gotta.sidebar.new_custom")).Chosen() {
		w.OpenNewSessionSplit(targetID, dirCwd, t, target, dir, second)
	}
}

// splitEnvMenu appends "Split right to…" and "Split down to…" submenus onto m.
func (w *Workspace) splitEnvMenu(m *ui.Menu, t *Tab, target *PaneNode) {
	if t == nil {
		return
	}
	m.Submenu(i18n.T("gotta.split.right_to"), func(sm *ui.Menu) {
		w.splitCreateMenu(sm, t, target, DirH, true)
	})
	m.Submenu(i18n.T("gotta.split.down_to"), func(sm *ui.Menu) {
		w.splitCreateMenu(sm, t, target, DirV, true)
	})
}

// splitEnvTargetsMenu populates directional cross-environment split targets
// (local shells, WSL distros, and SSH hosts).
func (w *Workspace) splitEnvTargetsMenu(m *ui.Menu, t *Tab, target *PaneNode, dir int) {
	w.splitEnvTargetsMenuDir(m, t, target, dir, true)
}

func (w *Workspace) splitEnvTargetsMenuDir(m *ui.Menu, t *Tab, target *PaneNode, dir int, second bool) {
	for _, sh := range shell.Available() {
		sh := sh
		if m.Item(sh.Name).Chosen() {
			_ = w.splitShellAtDir(t, target, dir, second, sh.ID)
		}
	}
	if hosts := sshconfig.Hosts(sshconfig.ConfigFile()); len(hosts) > 0 {
		m.Separator()
		m.Submenu(i18n.T("gotta.nav.ssh"), func(sm *ui.Menu) {
			for _, h := range hosts {
				h := h
				if sm.Item(h.Label()).Chosen() {
					_ = w.splitSSHHostAtDir(t, target, dir, second, h.Alias, nil)
				}
			}
		})
	}
}
