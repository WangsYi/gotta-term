package workspace

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcli"
	"gotta/internal/config"
	"gotta/internal/daemon"
	"gotta/internal/i18n"
	"gotta/internal/session"
	"gotta/internal/settings"
	"gotta/internal/sshconn"
	"gotta/internal/termview"
)

type daemonHostSnap struct {
	Host      string
	Connected bool
	Connecting bool
	Err       string
	Info      daemon.ServerInfo
	Panes     []daemon.PaneInfo
	Resumes   []daemon.ResumeInfo
}

type daemonMgr struct {
	mu      sync.Mutex
	local   *daemon.Client
	remotes map[string]*daemon.Client
	cancels map[string]context.CancelFunc

	// Snapshot caches owned by UI thread (updated via w.post).
	hosts  []string // stable display order ("local", then remote hosts)
	snaps  map[string]daemonHostSnap
	agents []agentcli.DetectedAgent
	skills []agentcli.SkillTargetStatus
}

func (w *Workspace) daemonMgrFor() *daemonMgr {
	if w.daemon == nil {
		w.daemon = &daemonMgr{
			remotes: map[string]*daemon.Client{},
			cancels: map[string]context.CancelFunc{},
			snaps:   map[string]daemonHostSnap{},
		}
	}
	return w.daemon
}

func (w *Workspace) daemonClient(host string) *daemon.Client {
	if w.daemon == nil {
		return nil
	}
	if host == "" || host == "local" {
		w.daemon.mu.Lock()
		c := w.daemon.local
		w.daemon.mu.Unlock()
		return c
	}
	w.daemon.mu.Lock()
	c := w.daemon.remotes[host]
	w.daemon.mu.Unlock()
	return c
}

// StartDaemon connects to (or spawns) the local persistent daemon, detects
// installed coding-agent CLIs, and starts the live event stream. Call once from
// app startup (skipped in unit tests unless attached explicitly).
func (w *Workspace) StartDaemon() {
	w.RefreshAgentsAndSkills()
	sv := settings.Current().Values()
	if !sv.DaemonEnabled || os.Getenv("GOTTA_NO_DAEMON") != "" {
		return
	}
	dm := w.daemonMgrFor()
	dm.recordHost("local")
	w.post(func() {
		dm.snaps["local"] = daemonHostSnap{Host: "local", Connecting: true}
		w.changed()
	})
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		cli, err := daemon.EnsureLocal(ctx, daemon.EnsureOpts{
			StateDir:   daemon.DefaultStateDir(),
			AutoResume: sv.DaemonAutoResume,
		})
		cancel()
		if err != nil {
			w.post(func() {
				dm.snaps["local"] = daemonHostSnap{Host: "local", Err: err.Error()}
				w.changed()
			})
			return
		}
		w.AttachDaemonClient("local", cli)
	}()
}

// AttachDaemonClient binds an already-connected daemon.Client ("local" or SSH
// host) to the workspace, starts event watching, and loads its pane snapshot.
// Useful both for production startup and deterministic workspace tests.
func (w *Workspace) AttachDaemonClient(host string, cli *daemon.Client) {
	if host == "" {
		host = "local"
	}
	dm := w.daemonMgrFor()
	dm.mu.Lock()
	if oldCancel, ok := dm.cancels[host]; ok {
		oldCancel()
	}
	if oldCli := dm.clientLocked(host); oldCli != nil && oldCli != cli {
		_ = oldCli.Close()
	}
	if host == "local" {
		dm.local = cli
	} else {
		dm.remotes[host] = cli
	}
	ctx, cancel := context.WithCancel(context.Background())
	dm.cancels[host] = cancel
	dm.mu.Unlock()

	dm.recordHost(host)
	w.refreshDaemonHost(host)
	go w.watchDaemonEvents(ctx, host, cli)
}

func (dm *daemonMgr) clientLocked(host string) *daemon.Client {
	if host == "" || host == "local" {
		return dm.local
	}
	return dm.remotes[host]
}

func (dm *daemonMgr) recordHost(host string) {
	dm.mu.Lock()
	defer dm.mu.Unlock()
	for _, h := range dm.hosts {
		if h == host {
			return
		}
	}
	dm.hosts = append(dm.hosts, host)
}

// DetachDaemons closes daemon RPC/event connections without killing any
// daemon-owned PTY processes (called on window close so agents keep running).
func (w *Workspace) DetachDaemons() {
	if w.daemon == nil {
		return
	}
	dm := w.daemon
	dm.mu.Lock()
	for _, cancel := range dm.cancels {
		cancel()
	}
	dm.cancels = map[string]context.CancelFunc{}
	local := dm.local
	dm.local = nil
	remotes := make([]*daemon.Client, 0, len(dm.remotes))
	for _, c := range dm.remotes {
		remotes = append(remotes, c)
	}
	dm.remotes = map[string]*daemon.Client{}
	dm.mu.Unlock()

	if local != nil {
		_ = local.Close()
	}
	for _, c := range remotes {
		_ = c.Close()
	}
}

// ConnectRemoteDaemon tunnels via sshconn pool to host's gotta-daemon.
func (w *Workspace) ConnectRemoteDaemon(host string) {
	host = strings.TrimSpace(host)
	if host == "" {
		return
	}
	dm := w.daemonMgrFor()
	dm.recordHost(host)
	w.post(func() {
		dm.snaps[host] = daemonHostSnap{Host: host, Connecting: true}
		w.changed()
	})
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		sc, _ := w.pool().Acquire(host, "", nil)
		if err := sc.Dial(ctx, nil); err != nil {
			w.post(func() {
				dm.snaps[host] = daemonHostSnap{Host: host, Err: err.Error()}
				w.say(i18n.T("gotta.daemon.connect_fail", host, err))
				w.changed()
			})
			return
		}
		sv := settings.Current().Values()
		cli, err := daemon.ConnectSSH(ctx, sc, daemon.RemoteOptions{
			Host:       host,
			AutoDeploy: sv.RemoteDaemonAutoDeploy,
			AutoResume: sv.DaemonAutoResume,
			Version:    config.CurrentVersion(),
		})
		if err != nil {
			w.post(func() {
				dm.snaps[host] = daemonHostSnap{Host: host, Err: err.Error()}
				w.say(i18n.T("gotta.daemon.connect_fail", host, err))
				w.changed()
			})
			return
		}
		w.AttachDaemonClient(host, cli)
		w.post(func() {
			w.say(i18n.T("gotta.daemon.connected_notice", host))
		})
	}()
}

// DisconnectRemoteDaemon closes the local client handle for a remote SSH host
// (remote daemon PTYs stay alive on that host).
func (w *Workspace) DisconnectRemoteDaemon(host string) {
	if w.daemon == nil || host == "" || host == "local" {
		return
	}
	dm := w.daemon
	dm.mu.Lock()
	if cancel, ok := dm.cancels[host]; ok {
		cancel()
		delete(dm.cancels, host)
	}
	cli := dm.remotes[host]
	delete(dm.remotes, host)
	kept := dm.hosts[:0]
	for _, h := range dm.hosts {
		if h != host {
			kept = append(kept, h)
		}
	}
	dm.hosts = kept
	delete(dm.snaps, host)
	dm.mu.Unlock()
	if cli != nil {
		_ = cli.Close()
	}
	w.changed()
}

func (w *Workspace) watchDaemonEvents(ctx context.Context, host string, cli *daemon.Client) {
	ch, err := cli.SubscribeEvents(ctx)
	if err != nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				w.post(func() {
					dm := w.daemonMgrFor()
					snap := dm.snaps[host]
					snap.Connected = false
					dm.snaps[host] = snap
					w.changed()
				})
				return
			}
			w.handleDaemonEvent(host, cli, ev)
		}
	}
}

func (w *Workspace) handleDaemonEvent(host string, cli *daemon.Client, ev daemon.Event) {
	if ev.Type == "ui.action" && ev.Action != nil && ev.Action.Kind == "split" {
		act := *ev.Action
		go w.handleDaemonSplitAction(host, cli, act)
		return
	}
	if ev.Type == "pane.updated" && ev.Pane != nil {
		p := *ev.Pane
		w.post(func() {
			if n := w.findDaemonLeaf(host, p.ID); n != nil {
				n.DaemonLabel = p.Label
			}
		})
	}
	w.refreshDaemonHost(host)
}

func (w *Workspace) handleDaemonSplitAction(host string, cli *daemon.Client, act daemon.UIAction) {
	if act.PaneID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	info, err := cli.InspectPane(ctx, act.PaneID)
	if err != nil {
		return
	}
	w.post(func() {
		// Ignore duplicate ui.action if already attached in this window.
		if w.findDaemonLeaf(host, act.PaneID) != nil {
			return
		}
		var targetTab *Tab
		var targetNode *PaneNode
		if act.SourcePaneID != "" {
			for _, tb := range w.Tabs {
				for _, l := range tb.Leaves() {
					if l.DaemonPaneID == act.SourcePaneID && (l.DaemonHost == "" || l.DaemonHost == host) {
						targetTab = tb
						targetNode = l
						break
					}
				}
				if targetNode != nil {
					break
				}
			}
		}
		if targetTab == nil {
			targetTab = w.ActiveTab()
			if targetTab != nil {
				targetNode = targetTab.Focused
			}
		}
		dir := DirH
		if act.SplitDir == "below" {
			dir = DirV
		}
		go w.attachAndMountPane(cli, host, info, targetTab, targetNode, dir, act.Focus)
	})
}

func (w *Workspace) refreshDaemonHost(host string) {
	cli := w.daemonClient(host)
	if cli == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		info, err := cli.ServerInfo(ctx)
		if err != nil {
			return
		}
		panes, _ := cli.ListPanes(ctx, "")
		resumes, _ := cli.ListResumes(ctx)
		w.post(func() {
			dm := w.daemonMgrFor()
			dm.recordHost(host)
			dm.snaps[host] = daemonHostSnap{
				Host:      host,
				Connected: true,
				Info:      *info,
				Panes:     panes,
				Resumes:   resumes,
			}
			for _, p := range panes {
				if n := w.findDaemonLeaf(host, p.ID); n != nil {
					n.DaemonLabel = p.Label
				}
			}
			w.triggerAgentPoll()
			w.changed()
		})
	}()
}

// RefreshAgentsAndSkills updates detected local coding-agent CLIs and SKILL.md
// installation statuses off the UI thread.
func (w *Workspace) RefreshAgentsAndSkills() {
	dm := w.daemonMgrFor()
	go func() {
		agents := agentcli.DetectLocal(context.Background())
		skills := agentcli.SkillStatus("")
		w.post(func() {
			dm.agents = agents
			dm.skills = skills
			w.changed()
		})
	}()
}

// RunSkillSetup installs or updates Gotta's SKILL.md across supported CLIs and
// refreshes settings/UI state.
func (w *Workspace) RunSkillSetup(agents []string) {
	go func() {
		res, err := agentcli.SetupSkills("", agentcli.SkillSetupOptions{Agents: agents})
		skills := agentcli.SkillStatus("")
		w.post(func() {
			dm := w.daemonMgrFor()
			dm.skills = skills
			if err != nil {
				w.say(i18n.T("gotta.skill.setup_fail", err))
			} else {
				updated := 0
				for _, r := range res {
					if r.Action == "installed" || r.Action == "updated" {
						updated++
					}
				}
				w.say(i18n.T("gotta.skill.setup_ok", len(res), updated))
			}
			w.changed()
		})
	}()
}

// SpawnDaemonTab spawns a new persistent daemon pane (local or remote SSH) and
// opens it as a new tab in the current space.
func (w *Workspace) SpawnDaemonTab(host, label, sh, cwd string, cmd []string) {
	if host == "" {
		host = "local"
	}
	cli := w.daemonClient(host)
	if cli == nil {
		if len(cmd) == 0 && host == "local" {
			if err := w.AddTabShell(sh, cwd); err != nil {
				w.say(err.Error())
			}
			return
		}
		w.say(i18n.T("gotta.daemon.not_connected", host))
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		info, err := cli.CreatePane(ctx, daemon.CreatePaneRequest{
			Label:   strings.TrimSpace(label),
			Shell:   sh,
			Command: cmd,
			Cwd:     cwd,
			Cols:    120,
			Rows:    32,
		})
		if err != nil {
			w.post(func() { w.say(err.Error()) })
			return
		}
		w.attachAndMountPane(cli, host, info, nil, nil, DirH, true)
	}()
}

// LaunchCLIAgent runs a coding-agent preset inside a persistent daemon pane
// (or opens a split in the active tab), falling back to a local shell tab if
// the daemon is disabled.
func (w *Workspace) LaunchCLIAgent(agentID, host, cwd, prompt string, yolo, splitRight bool) {
	det, ok := agentcli.ResolvePreset(agentID)
	if !ok {
		w.say(i18n.T("gotta.agent.unknown", agentID))
		return
	}
	if host == "" {
		host = "local"
	}
	if host == "local" && !det.Installed {
		w.say(i18n.T("gotta.agent.not_installed", det.Preset.Name))
		return
	}
	if cwd == "" {
		cwd = w.FocusedCWD()
	}
	if host == "local" {
		cwd = resolveLocalAgentCwd(cwd)
	}
	argv := agentcli.BuildCommand(det.Preset, det.Path, agentcli.LaunchOptions{
		Yolo:   yolo,
		Prompt: prompt,
	})
	cli := w.daemonClient(host)
	if cli == nil {
		// Fallback when persistent daemon is turned off in settings: run via shell.
		p, err := w.newPaneIn("", cwd)
		if err != nil {
			w.say(err.Error())
			return
		}
		line := agentcli.BuildShellLine(argv)
		if tp, ok := p.(*termview.Pane); ok && tp.Sess != nil {
			go func() {
				time.Sleep(450 * time.Millisecond)
				tp.Sess.SendInput([]byte(line + "\r"))
			}()
		}
		if splitRight {
			w.mountSplitPane(w.ActiveTab(), nil, p, "", "", det.Preset.ID, DirH, true)
		} else {
			w.pushTabIn(p, det.Preset.ID, w.curSpaceKey())
		}
		return
	}

	var targetTab *Tab
	var targetNode *PaneNode
	if splitRight {
		targetTab = w.ActiveTab()
		if targetTab != nil {
			targetNode = targetTab.Focused
		}
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		info, err := cli.CreatePane(ctx, daemon.CreatePaneRequest{
			Label:   det.Preset.ID,
			Command: argv,
			Cwd:     cwd,
			Cols:    120,
			Rows:    32,
		})
		if err != nil {
			w.post(func() { w.say(err.Error()) })
			return
		}
		w.attachAndMountPane(cli, host, info, targetTab, targetNode, DirH, true)
	}()
}

// ReattachBackgroundPane attaches an unattached running daemon pane into a tab.
func (w *Workspace) ReattachBackgroundPane(host, paneID string) {
	if existingTab, existingNode := w.findDaemonTabAndLeaf(host, paneID); existingTab != nil {
		w.Activate(indexOf(w.Tabs, existingTab))
		existingTab.Focused = existingNode
		w.changed()
		return
	}
	cli := w.daemonClient(host)
	if cli == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		info, err := cli.InspectPane(ctx, paneID)
		if err != nil {
			w.post(func() { w.say(err.Error()) })
			return
		}
		w.attachAndMountPane(cli, host, info, nil, nil, DirH, true)
	}()
}

// DetachPaneToBackground removes n from its tab and closes only its
// AttachStream, keeping the underlying daemon PTY running in the background.
func (w *Workspace) DetachPaneToBackground(t *Tab, n *PaneNode) {
	if t == nil || n == nil || n.DaemonPaneID == "" {
		return
	}
	n.detachOnly = true
	t.ClosePane(w, n)
	w.refreshDaemonHost(n.DaemonHost)
}

// KillBackgroundPane kills a daemon pane (usually unattached) from the sidebar.
func (w *Workspace) KillBackgroundPane(host, paneID string) {
	cli := w.daemonClient(host)
	if cli == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = cli.KillPane(ctx, paneID)
		w.refreshDaemonHost(host)
	}()
}

// RenameDaemonPane sets a Rex label on a daemon-backed pane (attached or background).
func (w *Workspace) RenameDaemonPane(host, paneID, label string) {
	cli := w.daemonClient(host)
	if cli == nil || paneID == "" {
		return
	}
	label = strings.TrimSpace(label)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		p, err := cli.RenamePane(ctx, paneID, label)
		if err != nil {
			w.post(func() { w.say(err.Error()) })
			return
		}
		w.post(func() {
			if n := w.findDaemonLeaf(host, p.ID); n != nil {
				n.DaemonLabel = p.Label
			}
			w.refreshDaemonHost(host)
		})
	}()
}

// RestoreDaemonResumes restarts one or all persisted OSC 7577 programs on host
// and attaches them as tabs.
func (w *Workspace) RestoreDaemonResumes(host, id string) {
	if host == "" {
		host = "local"
	}
	cli := w.daemonClient(host)
	if cli == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		panes, err := cli.RestoreResumes(ctx, daemon.RestoreResumeRequest{
			ID:  id,
			All: id == "",
		})
		if err != nil {
			w.post(func() { w.say(err.Error()) })
			return
		}
		for i := range panes {
			p := panes[i]
			w.attachAndMountPane(cli, host, &p, nil, nil, DirH, i == 0)
		}
		w.refreshDaemonHost(host)
	}()
}

func (w *Workspace) attachAndMountPane(cli *daemon.Client, host string, info *daemon.PaneInfo, splitTab *Tab, splitNode *PaneNode, dir int, focus bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	st, pInfo, err := cli.Attach(ctx, info.ID, 120, 32, true)
	cancel()
	if err != nil {
		w.post(func() { w.say(err.Error()) })
		return
	}
	sess, err := session.NewStream(st, 120, 32)
	if err != nil {
		_ = st.Close()
		w.post(func() { w.say(err.Error()) })
		return
	}
	if host != "" && host != "local" {
		sess.SSHHost = host
		sess.SSHFS = w.sshFSFor(host, nil, nil)
	}
	tp, err := termview.NewOn(sess, w.CurrentTheme())
	if err != nil {
		sess.Close()
		w.post(func() { w.say(err.Error()) })
		return
	}
	w.wireTerminalPane(tp)
	if pInfo != nil {
		info = pInfo
	}
	title := info.Label
	if title == "" {
		title = info.Title
	}
	if title == "" && len(info.Command) > 0 {
		title = info.Command[0]
	}

	w.post(func() {
		if splitTab != nil && indexOf(w.Tabs, splitTab) >= 0 {
			w.mountSplitPane(splitTab, splitNode, tp, host, info.ID, info.Label, dir, focus)
		} else {
			tb := w.pushTabIn(tp, title, w.curSpaceKey())
			if tb != nil && tb.Focused != nil {
				tb.Focused.DaemonHost = host
				tb.Focused.DaemonPaneID = info.ID
				tb.Focused.DaemonLabel = info.Label
			}
		}
		w.refreshDaemonHost(host)
	})
}

func (w *Workspace) mountSplitPane(t *Tab, target *PaneNode, pane PaneContent, host, paneID, label string, dir int, focus bool) {
	if t == nil {
		return
	}
	if target == nil || target.Leaf == nil {
		target = t.Focused
	}
	if target == nil || target.Leaf == nil {
		return
	}
	newLeaf := &PaneNode{
		Leaf:         pane,
		DaemonHost:   host,
		DaemonPaneID: paneID,
		DaemonLabel:  label,
	}
	old := *target
	old.hnd = ui.Handle{}
	old.dragH = ui.Handle{}
	old.confKey = ""
	*target = PaneNode{Dir: dir, Percent: 50}
	target.Ch[0] = &old
	target.Ch[1] = newLeaf
	pane.OnExit(func() { w.post(func() { w.paneExited(t, pane) }) })
	if focus {
		t.Focused = newLeaf
	}
	w.changed()
}

func (w *Workspace) tryRebuildDaemonLeaf(ns *NodeState) *PaneNode {
	host := ns.DaemonHost
	if host == "" {
		host = "local"
	}
	cli := w.daemonClient(host)
	if cli == nil && host == "local" {
		sv := settings.Current().Values()
		if sv.DaemonEnabled && os.Getenv("GOTTA_NO_DAEMON") == "" {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			c, err := daemon.EnsureLocal(ctx, daemon.EnsureOpts{
				StateDir:   daemon.DefaultStateDir(),
				AutoResume: sv.DaemonAutoResume,
			})
			cancel()
			if err == nil {
				w.AttachDaemonClient("local", c)
				cli = c
			}
		}
	}
	if cli == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	st, info, err := cli.Attach(ctx, ns.DaemonPaneID, 120, 32, true)
	if err != nil {
		return nil
	}
	sess, err := session.NewStream(st, 120, 32)
	if err != nil {
		_ = st.Close()
		return nil
	}
	if host != "local" {
		sess.SSHHost = host
		sess.SSHFS = w.sshFSFor(host, nil, nil)
	}
	tp, err := termview.NewOn(sess, w.CurrentTheme())
	if err != nil {
		sess.Close()
		return nil
	}
	w.wireTerminalPane(tp)
	lbl := ns.DaemonLabel
	if info != nil && info.Label != "" {
		lbl = info.Label
	}
	return &PaneNode{
		Leaf:         tp,
		DaemonHost:   host,
		DaemonPaneID: ns.DaemonPaneID,
		DaemonLabel:  lbl,
	}
}

func (w *Workspace) killDaemonLeaf(n *PaneNode) {
	if n == nil || n.DaemonPaneID == "" || n.detachOnly {
		return
	}
	host := n.DaemonHost
	if host == "" {
		host = "local"
	}
	cli := w.daemonClient(host)
	if cli == nil {
		return
	}
	paneID := n.DaemonPaneID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		_ = cli.KillPane(ctx, paneID)
		w.refreshDaemonHost(host)
	}()
}

func (w *Workspace) findDaemonLeaf(host, paneID string) *PaneNode {
	_, n := w.findDaemonTabAndLeaf(host, paneID)
	return n
}

func (w *Workspace) findDaemonTabAndLeaf(host, paneID string) (*Tab, *PaneNode) {
	if paneID == "" {
		return nil, nil
	}
	if host == "" {
		host = "local"
	}
	for _, tb := range w.Tabs {
		if tb == nil {
			continue
		}
		for _, n := range tb.Leaves() {
			if n.DaemonPaneID == paneID {
				nh := n.DaemonHost
				if nh == "" {
					nh = "local"
				}
				if nh == host {
					return tb, n
				}
			}
		}
	}
	return nil, nil
}

// daemonStats returns total running/attached/background daemon pane counts and
// connected remote host count for the status bar.
func (w *Workspace) daemonStats() (localUp bool, bgCount, remoteHosts, resumeCount int) {
	if w.daemon == nil {
		return false, 0, 0, 0
	}
	attached := map[string]bool{}
	for _, tb := range w.Tabs {
		if tb == nil {
			continue
		}
		for _, n := range tb.Leaves() {
			if n.DaemonPaneID != "" {
				h := n.DaemonHost
				if h == "" {
					h = "local"
				}
				attached[h+"\x00"+n.DaemonPaneID] = true
			}
		}
	}
	for host, snap := range w.daemon.snaps {
		if !snap.Connected {
			continue
		}
		if host == "local" {
			localUp = true
		} else {
			remoteHosts++
		}
		resumeCount += len(snap.Resumes)
		for _, p := range snap.Panes {
			if !attached[host+"\x00"+p.ID] {
				bgCount++
			}
		}
	}
	return localUp, bgCount, remoteHosts, resumeCount
}

// Test / Scene hook helper: opens the Launch CLI Agent dialog.
func (w *Workspace) OpenAgentLaunchDialog() {
	w.RefreshAgentsAndSkills()
	sel := settings.Current().Values().DefaultAgent
	if sel == "" {
		sel = "claude"
	}
	w.agentAsk = &agentLaunchAsk{
		open:       true,
		agentID:    sel,
		host:       "local",
		splitRight: false,
	}
	w.changed()
}

// OpenRemoteDaemonDialog opens the modal for connecting a remote SSH daemon (`-S <host>`).
func (w *Workspace) OpenRemoteDaemonDialog() {
	w.remAsk = &remoteDaemonAsk{open: true}
	w.changed()
}

// PromptPaneLabel opens a text prompt to assign or update a Rex label on pane n.
func (w *Workspace) PromptPaneLabel(t *Tab, n *PaneNode) {
	if n == nil || n.DaemonPaneID == "" {
		return
	}
	host := n.DaemonHost
	if host == "" {
		host = "local"
	}
	paneID := n.DaemonPaneID
	w.promptTextValue(i18n.T("gotta.daemon.label_title"), n.DaemonLabel, i18n.T("gotta.daemon.label_hint"), i18n.T("gotta.outline.rename"), func(val string) {
		w.RenameDaemonPane(host, paneID, val)
	})
}

// SetPaneLabel sets a label on the focused daemon pane (used by scenes/tests).
func (w *Workspace) SetFocusedPaneLabel(label string) {
	t := w.ActiveTab()
	if t == nil || t.Focused == nil || t.Focused.DaemonPaneID == "" {
		return
	}
	w.RenameDaemonPane(t.Focused.DaemonHost, t.Focused.DaemonPaneID, label)
}

func resolveLocalAgentCwd(dir string) string {
	dir = strings.TrimSpace(dir)
	if dir != "" {
		if runtime.GOOS == "windows" && strings.HasPrefix(dir, "/mnt/") && len(dir) >= 6 {
			d := dir[5]
			if (('a' <= d && d <= 'z') || ('A' <= d && d <= 'Z')) && (len(dir) == 6 || dir[6] == '/') {
				rest := `\`
				if len(dir) > 6 {
					rest = filepath.FromSlash(dir[6:])
				}
				win := strings.ToUpper(string(d)) + ":" + rest
				if st, err := os.Stat(win); err == nil && st.IsDir() {
					return win
				}
			}
		}
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			return dir
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		return home
	}
	return ""
}

var _ = (*sshconn.Client)(nil)
