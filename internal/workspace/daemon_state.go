package workspace

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcli"
	"gotta/internal/agentproto"
	"gotta/internal/config"
	"gotta/internal/daemon"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/session"
	"gotta/internal/settings"
	"gotta/internal/shell"
	"gotta/internal/sshconfig"
	"gotta/internal/sshconn"
	"gotta/internal/termview"
	"gotta/internal/theme"
	"gotta/internal/vfs"
)

type daemonHostSnap struct {
	Host           string
	Connected      bool
	Connecting     bool
	UpgradePending bool
	Err            string
	Info           daemon.ServerInfo
	Panes          []daemon.PaneInfo
	Agents         []daemon.AgentInfo
	Resumes        []daemon.ResumeInfo
}

type agentUpgradeState struct {
	Running   bool
	Done      bool
	Command   string
	Output    string
	LastLine  string
	Err       string
	Warning   string
	UpdatedAt time.Time
}

type daemonMgr struct {
	mu      sync.Mutex
	local        *daemon.Client
	remotes      map[string]*daemon.Client
	cancels      map[string]context.CancelFunc
	connecting   map[string]bool
	connectingCh map[string]chan struct{}

	// Snapshot caches owned by UI thread (updated via w.post).
	hosts          []string // stable display order ("local", then remote hosts)
	snaps          map[string]daemonHostSnap
	agents         []agentcli.DetectedAgent
	skills         []agentcli.SkillTargetStatus
	envProbes      map[string]agentcli.EnvProbeResult
	envProbing     map[string]bool
	latestVersions map[string]agentcli.LatestInfo
	latestChecking map[string]bool
	agentUpgrades  map[string]*agentUpgradeState
	modelProbing   map[string]bool
	modelProbed    map[string]bool
	recentDirs     map[string][]string
	probeCtx       context.Context
	probeCancel    context.CancelFunc
	disableProbes  bool
}

func (d *daemonMgr) probeContext() context.Context {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.probeCtx == nil {
		d.probeCtx, d.probeCancel = context.WithCancel(context.Background())
	}
	return d.probeCtx
}

func (d *daemonMgr) closeProbes() {
	if d == nil {
		return
	}
	d.mu.Lock()
	cancel := d.probeCancel
	d.probeCancel = nil
	d.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (w *Workspace) daemonMgrFor() *daemonMgr {
	if w.daemon == nil {
		w.daemon = &daemonMgr{
			remotes:        map[string]*daemon.Client{},
			cancels:        map[string]context.CancelFunc{},
			connecting:     map[string]bool{},
			connectingCh:   map[string]chan struct{}{},
			snaps:          map[string]daemonHostSnap{},
			envProbes:      map[string]agentcli.EnvProbeResult{},
			envProbing:     map[string]bool{},
			latestVersions: map[string]agentcli.LatestInfo{},
			latestChecking: map[string]bool{},
			agentUpgrades:  map[string]*agentUpgradeState{},
			modelProbing:   map[string]bool{},
			modelProbed:    map[string]bool{},
			recentDirs:     map[string][]string{},
		}
	}
	if w.daemon.envProbes == nil {
		w.daemon.envProbes = map[string]agentcli.EnvProbeResult{}
	}
	if w.daemon.envProbing == nil {
		w.daemon.envProbing = map[string]bool{}
	}
	if w.daemon.latestVersions == nil {
		w.daemon.latestVersions = map[string]agentcli.LatestInfo{}
	}
	if w.daemon.latestChecking == nil {
		w.daemon.latestChecking = map[string]bool{}
	}
	if w.daemon.agentUpgrades == nil {
		w.daemon.agentUpgrades = map[string]*agentUpgradeState{}
	}
	if w.daemon.modelProbing == nil {
		w.daemon.modelProbing = map[string]bool{}
	}
	if w.daemon.modelProbed == nil {
		w.daemon.modelProbed = map[string]bool{}
	}
	if w.daemon.recentDirs == nil {
		w.daemon.recentDirs = map[string][]string{}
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
	if w.daemonClient("local") != nil {
		w.refreshDaemonHost("local")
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
	// Reattach any restored placeholder native agent or CLI leaves waiting for this host
	// on the UI thread (avoiding races on w.Tabs and duplicate concurrent reattaches).
	w.post(func() {
		for _, tb := range w.Tabs {
			if tb == nil {
				continue
			}
			for _, n := range tb.Leaves() {
				nh := n.DaemonHost
				if nh == "" {
					nh = "local"
				}
				if nh != host || n.reattaching {
					continue
				}
				if n.DaemonAgentID != "" {
					if ap, ok := n.Leaf.(*AgentSessionPane); ok && ap.Sess != nil && !ap.Sess.IsDaemonBacked() && ap.Sess.Meta().State == agentproto.StateStarting {
						n.reattaching = true
						go w.reattachPendingAgentLeaf(host, cli, n)
					}
				} else if n.DaemonPaneID != "" {
					if _, ok := n.Leaf.(*reconnectingPane); ok {
						n.reattaching = true
						go w.reattachPendingPaneLeaf(host, cli, n)
					}
				}
			}
		}
	})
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

// ShutdownLocalDaemon cleanly shuts down the local persistent gotta-daemon
// (used by "Quit Completely" in the tray/app menu).
func (w *Workspace) ShutdownLocalDaemon(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	if cli := w.daemonClient("local"); cli != nil {
		_ = cli.Shutdown(ctx)
		w.DetachDaemons()
		return
	}
	if cli, err := daemon.DialStateDir(ctx, daemon.DefaultStateDir()); err == nil {
		_ = cli.Shutdown(ctx)
		_ = cli.Close()
	}
}

func isSSHDisconnectedErr(err error) bool {
	if err == nil {
		return false
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "ssh: not connected") ||
		strings.Contains(low, "use of closed network connection") ||
		strings.Contains(low, "broken pipe") ||
		strings.Contains(low, "connection reset") ||
		strings.Contains(low, "daemon client closed") ||
		strings.Contains(low, "daemon connection unavailable")
}

// ConnectRemoteDaemon tunnels via sshconn pool to host's gotta-daemon.
func (w *Workspace) ConnectRemoteDaemon(host string) {
	w.connectRemoteDaemonOpt(host, false)
}

// ReconnectRemoteDaemon forces a fresh SSH daemon tunnel even when a stale client handle exists
// (e.g. after sleep/network drop causing "ssh: not connected").
func (w *Workspace) ReconnectRemoteDaemon(host string) {
	w.connectRemoteDaemonOpt(host, true)
}

func (w *Workspace) connectRemoteDaemonOpt(host string, force bool) {
	host = strings.TrimSpace(host)
	if host == "" {
		return
	}
	dm := w.daemonMgrFor()
	dm.mu.Lock()
	if dm.connecting == nil {
		dm.connecting = map[string]bool{}
	}
	if dm.connectingCh == nil {
		dm.connectingCh = map[string]chan struct{}{}
	}
	if dm.connecting[host] || (!force && dm.clientLocked(host) != nil) {
		dm.mu.Unlock()
		return
	}
	ch := make(chan struct{})
	dm.connecting[host] = true
	dm.connectingCh[host] = ch
	dm.mu.Unlock()
	dm.recordHost(host)
	w.post(func() {
		dm.snaps[host] = daemonHostSnap{Host: host, Connecting: true}
		w.changed()
	})
	go func() {
		defer func() {
			dm.mu.Lock()
			delete(dm.connecting, host)
			if dm.connectingCh[host] == ch {
				delete(dm.connectingCh, host)
			}
			close(ch)
			dm.mu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		sc, reused := w.pool().Acquire(host, "", nil)
		if force && reused && !sc.Connecting() && (!sc.Alive() || sc.Err() != nil) {
			_ = sc.Close()
			sc, _ = w.pool().Acquire(host, "", nil)
		}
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
		if force {
			w.post(func() {
				for _, tb := range w.Tabs {
					if tb == nil {
						continue
					}
					for _, n := range tb.Leaves() {
						if n.DaemonHost == host && n.DaemonAgentID != "" && !n.reattaching {
							if ap, ok := n.Leaf.(*AgentSessionPane); ok && ap.Sess != nil && ap.Sess.IsDaemonBacked() {
								n.reattaching = true
								go w.reattachPendingAgentLeafOpt(host, cli, n, true)
							}
						}
					}
				}
			})
		}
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

func (w *Workspace) dropRemoteDaemonClient(host string, stale *daemon.Client) {
	host = strings.TrimSpace(host)
	if host == "" || host == "local" {
		return
	}
	dm := w.daemonMgrFor()
	var toClose *daemon.Client
	dm.mu.Lock()
	cur := dm.remotes[host]
	if cur != nil && (stale == nil || cur == stale) {
		delete(dm.remotes, host)
		if cancel, ok := dm.cancels[host]; ok {
			cancel()
			delete(dm.cancels, host)
		}
		toClose = cur
	}
	dm.mu.Unlock()
	if toClose != nil {
		_ = toClose.Close()
	}
}

// waitOrConnectRemoteDaemon returns the live remote daemon client for host,
// initiating or joining an in-flight ConnectRemoteDaemon singleflight dial and
// waiting until it finishes or ctx expires.
func (w *Workspace) waitOrConnectRemoteDaemon(ctx context.Context, host string) *daemon.Client {
	return w.waitOrReconnectRemoteDaemon(ctx, host, false)
}

func (w *Workspace) waitOrReconnectRemoteDaemon(ctx context.Context, host string, force bool) *daemon.Client {
	host = strings.TrimSpace(host)
	if host == "" || host == "local" {
		return nil
	}
	if !force {
		if cli := w.daemonClient(host); cli != nil {
			return cli
		}
	}
	w.connectRemoteDaemonOpt(host, force)
	dm := w.daemonMgrFor()
	dm.mu.Lock()
	ch := dm.connectingCh[host]
	dm.mu.Unlock()
	if ch != nil {
		select {
		case <-ch:
		case <-ctx.Done():
		}
	}
	return w.daemonClient(host)
}

// RestartRemoteDaemon shuts down an outdated remote gotta-daemon, waits until
// it actually stops listening and exits, and then reconnects so the newly
// uploaded binary takes effect on the first try.
func (w *Workspace) RestartRemoteDaemon(host string) {
	host = strings.TrimSpace(host)
	if host == "" || host == "local" {
		return
	}
	cli := w.daemonClient(host)
	oldPID := w.daemonMgrFor().snaps[host].Info.PID
	w.say(i18n.T("gotta.daemon.restarting", host))
	go func() {
		if cli != nil {
			if oldPID <= 0 {
				ictx, icancel := context.WithTimeout(context.Background(), 2*time.Second)
				if info, err := cli.ServerInfo(ictx); err == nil && info != nil {
					oldPID = info.PID
				}
				icancel()
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = cli.Shutdown(ctx)
			cancel()
			deadline := time.Now().Add(4 * time.Second)
			for time.Now().Before(deadline) {
				pctx, pcancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
				err := cli.Ping(pctx)
				pcancel()
				if err != nil {
					break
				}
				time.Sleep(150 * time.Millisecond)
			}
			_ = cli.Close()
		}
		w.post(func() {
			w.DisconnectRemoteDaemon(host)
		})
		if oldPID > 0 {
			if sc, _ := w.pool().Acquire(host, "", nil); sc != nil && sc.Alive() {
				// Wait for the exact recorded PID to exit; only SIGTERM that PID if it lingers.
				script := fmt.Sprintf(`pid=%d
i=0
while [ $i -lt 13 ] && kill -0 "$pid" 2>/dev/null; do
  sleep 0.15
  i=$((i+1))
done
if kill -0 "$pid" 2>/dev/null; then
  kill "$pid" 2>/dev/null || true
  sleep 0.3
fi
state="$HOME/.local/state/gotta/daemon/daemon.json"
if ! kill -0 "$pid" 2>/dev/null && [ -f "$state" ] && grep -q '"pid"[[:space:]]*:[[:space:]]*%d[,}]' "$state" 2>/dev/null; then
  rm -f "$state"
fi`, oldPID, oldPID)
				_, _ = sc.Exec(script, 6*time.Second)
			}
		}
		w.post(func() {
			w.ReconnectRemoteDaemon(host)
		})
	}()
}

// DaemonUpgradeBadgeDemo marks a remote host as having an outdated daemon for
// scene/visual verification builds.
func (w *Workspace) DaemonUpgradeBadgeDemo(host string) {
	host = strings.TrimSpace(host)
	if host == "" {
		host = "dgx-head"
	}
	dm := w.daemonMgrFor()
	dm.recordHost(host)
	snap := dm.snaps[host]
	snap.Host = host
	snap.Connected = true
	snap.Info.Version = "0.2.15"
	snap.UpgradePending = true
	dm.snaps[host] = snap
	w.changed()
}

var daemonReconnectBackoffs = []time.Duration{
	1500 * time.Millisecond,
	4 * time.Second,
	10 * time.Second,
}

func (w *Workspace) watchDaemonEvents(ctx context.Context, host string, cli *daemon.Client) {
	attempt := 0
	for {
		ch, err := cli.SubscribeEvents(ctx)
		if err == nil {
			streamClosed := false
			for !streamClosed {
				select {
				case <-ctx.Done():
					return
				case ev, ok := <-ch:
					if !ok {
						streamClosed = true
						break
					}
					attempt = 0
					w.handleDaemonEvent(host, cli, ev)
				}
			}
		}
		if ctx.Err() != nil {
			return
		}
		retrying := attempt < len(daemonReconnectBackoffs)
		w.post(func() {
			dm := w.daemonMgrFor()
			snap := dm.snaps[host]
			snap.Connected = false
			snap.Connecting = retrying
			dm.snaps[host] = snap
			w.changed()
		})
		if !retrying {
			return
		}
		wait := daemonReconnectBackoffs[attempt]
		attempt++
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		w.refreshDaemonHost(host)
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
			dm := w.daemonMgrFor()
			snap := dm.snaps[host]
			for i := range snap.Panes {
				if snap.Panes[i].ID == p.ID {
					if snap.Panes[i].Epoch != 0 && !p.IsNewerThan(snap.Panes[i]) {
						return
					}
					snap.Panes[i] = p
					dm.snaps[host] = snap
					break
				}
			}
			if n := w.findDaemonLeaf(host, p.ID); n != nil {
				n.DaemonLabel = p.Label
			}
		})
	}
	if strings.HasPrefix(ev.Type, "agent.") {
		w.post(func() {
			dm := w.daemonMgrFor()
			snap := dm.snaps[host]
			switch ev.Type {
			case "agent.created", "agent.updated", "agent.exited":
				if ev.Agent != nil {
					a := *ev.Agent
					snap.Connected = true
					found := false
					for i := range snap.Agents {
						if snap.Agents[i].ID == a.ID {
							if snap.Agents[i].Epoch != 0 && !a.IsNewerThan(snap.Agents[i]) {
								return
							}
							snap.Agents[i] = a
							found = true
							break
						}
					}
					if !found {
						snap.Agents = append(snap.Agents, a)
					}
					dm.snaps[host] = snap
				if !isGenericAgentLabel(a.Label, a.AgentID, a.AgentName) {
					if n := w.findDaemonAgentLeaf(host, a.ID); n != nil {
						n.DaemonLabel = a.Label
					}
				} else if n := w.findDaemonAgentLeaf(host, a.ID); n != nil {
					if isGenericAgentLabel(n.DaemonLabel, a.AgentID, a.AgentName) {
						n.DaemonLabel = ""
					}
				}
					w.changed()
				}
			case "agent.removed":
				if ev.AgentID != "" {
					kept := snap.Agents[:0]
					for _, a := range snap.Agents {
						if a.ID != ev.AgentID {
							kept = append(kept, a)
						}
					}
					snap.Agents = kept
					dm.snaps[host] = snap
					w.changed()
				}
			}
		})
		return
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
		agents, _ := cli.ListAgents(ctx)
		resumes, _ := cli.ListResumes(ctx)
		w.post(func() {
			dm := w.daemonMgrFor()
			dm.recordHost(host)
			prev := dm.snaps[host]
			merged := panes
			if prev.Info.Epoch != 0 && prev.Info.Epoch == info.Epoch && len(prev.Panes) > 0 {
				prevByID := make(map[string]daemon.PaneInfo, len(prev.Panes))
				for _, pp := range prev.Panes {
					prevByID[pp.ID] = pp
				}
				merged = make([]daemon.PaneInfo, len(panes))
				for i, p := range panes {
					if old, ok := prevByID[p.ID]; ok && old.IsNewerThan(p) {
						merged[i] = old
					} else {
						merged[i] = p
					}
				}
			}
			mergedAgents := agents
			if prev.Info.Epoch != 0 && prev.Info.Epoch == info.Epoch && len(prev.Agents) > 0 && len(agents) > 0 {
				prevAg := make(map[string]daemon.AgentInfo, len(prev.Agents))
				for _, pa := range prev.Agents {
					prevAg[pa.ID] = pa
				}
				mergedAgents = make([]daemon.AgentInfo, len(agents))
				for i, a := range agents {
					if old, ok := prevAg[a.ID]; ok && old.IsNewerThan(a) {
						mergedAgents[i] = old
					} else {
						mergedAgents[i] = a
					}
				}
			}
			wantVer := strings.TrimSpace(config.CurrentVersion())
			upgradePending := wantVer != "" && info.Version != "" && info.Version != wantVer
			dm.snaps[host] = daemonHostSnap{
				Host:           host,
				Connected:      true,
				UpgradePending: upgradePending,
				Info:           *info,
				Panes:          merged,
				Agents:         mergedAgents,
				Resumes:        resumes,
			}
			for _, p := range merged {
				if n := w.findDaemonLeaf(host, p.ID); n != nil {
					n.DaemonLabel = p.Label
				}
			}
			for _, a := range mergedAgents {
				if n := w.findDaemonAgentLeaf(host, a.ID); n != nil {
					if !isGenericAgentLabel(a.Label, a.AgentID, a.AgentName) {
						n.DaemonLabel = a.Label
					} else if isGenericAgentLabel(n.DaemonLabel, a.AgentID, a.AgentName) {
						n.DaemonLabel = ""
					}
				}
			}
			w.triggerAgentPoll()
			w.changed()
		})
	}()
}

// RefreshAgentsAndSkills updates detected local coding-agent CLIs, versions,
// and SKILL.md installation statuses off the UI thread.
func (w *Workspace) RefreshAgentsAndSkills() {
	dm := w.daemonMgrFor()
	if !dm.envProbing["local"] {
		dm.envProbing["local"] = true
	}
	go func() {
		res := agentcli.ProbeLocal(context.Background())
		skills := agentcli.SkillStatus("")
		w.post(func() {
			dm.agents = res.Agents
			dm.skills = skills
			dm.envProbes["local"] = res
			delete(dm.envProbing, "local")
			w.changed()
		})
	}()
}

type envTarget struct {
	ID      string // "local", "wsl:<distro>", "ssh:<host>"
	Kind    string // agentcli.EnvLocal, agentcli.EnvWSL, agentcli.EnvSSH
	Name    string
	Detail  string
	Online  bool
	Snap    *daemonHostSnap
	Probed  bool
	Probing bool
	Probe   agentcli.EnvProbeResult
}

var (
	localHomeOnce sync.Once
	localHomeDir  string
)

func cachedLocalHomeDir() string {
	localHomeOnce.Do(func() {
		localHomeDir, _ = os.UserHomeDir()
	})
	return localHomeDir
}

// ListEnvTargets discovers Local PC, installed WSL distros, and known/connected SSH hosts.
func (w *Workspace) ListEnvTargets() []envTarget {
	dm := w.daemonMgrFor()
	var out []envTarget

	localProbe, hasLocal := dm.envProbes["local"]
	localSnap := dm.snaps["local"]
	localHome := localProbe.HomeDir
	if localHome == "" {
		localHome = cachedLocalHomeDir()
	}
	out = append(out, envTarget{
		ID:      "local",
		Kind:    agentcli.EnvLocal,
		Name:    i18n.T("gotta.env.local_name"),
		Detail:  localHome,
		Online:  true,
		Snap:    &localSnap,
		Probed:  hasLocal,
		Probing: dm.envProbing["local"],
		Probe:   localProbe,
	})

	for _, sh := range shell.Available() {
		if distro, ok := strings.CutPrefix(sh.ID, "wsl:"); ok {
			p, has := dm.envProbes[sh.ID]
			out = append(out, envTarget{
				ID:      sh.ID,
				Kind:    agentcli.EnvWSL,
				Name:    distro,
				Detail:  p.HomeDir,
				Online:  true,
				Probed:  has,
				Probing: dm.envProbing[sh.ID],
				Probe:   p,
			})
		}
	}

	sshSeen := map[string]bool{}
	addSSH := func(alias, detail string) {
		alias = strings.TrimSpace(alias)
		if alias == "" || alias == "local" || sshSeen[alias] {
			return
		}
		sshSeen[alias] = true
		id := "ssh:" + alias
		p, has := dm.envProbes[id]
		snap, hasSnap := dm.snaps[alias]
		var snapPtr *daemonHostSnap
		if hasSnap {
			cp := snap
			snapPtr = &cp
		}
		online := snap.Connected || (has && p.Err == "")
		if detail == "" && p.HomeDir != "" {
			detail = p.HomeDir
		}
		out = append(out, envTarget{
			ID:      id,
			Kind:    agentcli.EnvSSH,
			Name:    alias,
			Detail:  detail,
			Online:  online,
			Snap:    snapPtr,
			Probed:  has,
			Probing: dm.envProbing[id],
			Probe:   p,
		})
	}
	for _, h := range sshconfig.Hosts(sshconfig.ConfigFile()) {
		det := h.HostName
		if h.User != "" && det != "" {
			det = h.User + "@" + det
		}
		addSSH(h.Alias, det)
	}
	for _, h := range dm.hosts {
		if h != "local" {
			addSSH(h, "")
		}
	}
	return out
}

// ProbeEnvironment scans targetID ("local", "wsl:<distro>", or "ssh:<host>")
// off the UI thread and caches the probed agent versions & skill status.
func (w *Workspace) ProbeEnvironment(targetID string) {
	if targetID == "" {
		targetID = "local"
	}
	dm := w.daemonMgrFor()
	if dm.disableProbes || dm.envProbing[targetID] {
		return
	}
	pctx := dm.probeContext()
	if pctx.Err() != nil {
		return
	}
	dm.envProbing[targetID] = true
	w.changed()

	go func() {
		ctx, cancel := context.WithTimeout(pctx, 12*time.Second)
		defer cancel()
		var res agentcli.EnvProbeResult
		switch {
		case targetID == "local":
			res = agentcli.ProbeLocal(ctx)
		case strings.HasPrefix(targetID, "wsl:"):
			distro := strings.TrimPrefix(targetID, "wsl:")
			res = agentcli.ProbeWSL(ctx, distro)
		case strings.HasPrefix(targetID, "ssh:"):
			host := strings.TrimPrefix(targetID, "ssh:")
			sc, reused := w.pool().Acquire(host, "", nil)
			if reused && !sc.Connecting() && (!sc.Alive() || sc.Err() != nil) {
				_ = sc.Close()
				sc, _ = w.pool().Acquire(host, "", nil)
			}
			if err := sc.Dial(ctx, nil); err != nil {
				res = agentcli.EnvProbeResult{
					TargetID: targetID,
					Kind:     agentcli.EnvSSH,
					ProbedAt: time.Now(),
					Err:      err.Error(),
				}
				for _, p := range agentcli.Catalog() {
					res.Agents = append(res.Agents, agentcli.DetectedAgent{Preset: p})
				}
			} else {
				res = agentcli.ProbeSSH(ctx, host, sc)
			}
		default:
			res = agentcli.EnvProbeResult{TargetID: targetID, Err: "unknown environment", ProbedAt: time.Now()}
		}
		w.post(func() {
			delete(dm.envProbing, targetID)
			dm.envProbes[targetID] = res
			if targetID == "local" {
				dm.agents = res.Agents
				dm.skills = agentcli.SkillStatus("")
			}
			for _, tb := range w.Tabs {
				if tb == nil {
					continue
				}
				for _, l := range tb.Leaves() {
					if ns, ok := l.Leaf.(*NewSessionPane); ok && ns.TargetID == targetID {
						if res.HomeDir != "" && (ns.Cwd == "" || ns.Cwd == "~") {
							ns.Cwd = res.HomeDir
						}
						ns.maybeProbeModels()
					}
				}
			}
			w.dedupeProjects()
			w.changed()
			if res.Err == "" {
				w.CheckAgentUpdates(targetID, false)
			}
		})
	}()
}

func agentUpgradeKey(targetID, agentID string) string {
	if targetID == "" {
		targetID = "local"
	}
	return targetID + "|" + strings.ToLower(strings.TrimSpace(agentID))
}

// AgentLatestVersion returns the cached latest-version info for ag, if checked.
func (w *Workspace) AgentLatestVersion(ag agentcli.DetectedAgent) (agentcli.LatestInfo, bool) {
	if w == nil || w.daemon == nil || w.daemon.latestVersions == nil {
		return agentcli.LatestInfo{}, false
	}
	info, ok := w.daemon.latestVersions[agentcli.LatestCacheKey(ag)]
	return info, ok
}

// AgentUpgradeState returns the live or completed upgrade state for (targetID, agentID).
func (w *Workspace) AgentUpgradeState(targetID, agentID string) *agentUpgradeState {
	if w == nil || w.daemon == nil || w.daemon.agentUpgrades == nil {
		return nil
	}
	return w.daemon.agentUpgrades[agentUpgradeKey(targetID, agentID)]
}

// IsCheckingAgentUpdates reports whether registry version checks are currently
// in flight for targetID.
func (w *Workspace) IsCheckingAgentUpdates(targetID string) bool {
	if w == nil || w.daemon == nil || w.daemon.latestChecking == nil {
		return false
	}
	if targetID == "" {
		targetID = "local"
	}
	return w.daemon.latestChecking[targetID]
}

// CheckAgentUpdates queries npm/PyPI/GitHub Releases off the UI thread for all
// installed agents in targetID's last probe result.
func (w *Workspace) CheckAgentUpdates(targetID string, force bool) {
	if w == nil {
		return
	}
	if targetID == "" {
		targetID = "local"
	}
	dm := w.daemonMgrFor()
	if dm.latestChecking[targetID] {
		return
	}
	probe, ok := dm.envProbes[targetID]
	if !ok || len(probe.Agents) == 0 {
		return
	}
	var installed []agentcli.DetectedAgent
	for _, ag := range probe.Agents {
		if ag.Installed {
			installed = append(installed, ag)
		}
	}
	if len(installed) == 0 {
		return
	}
	dm.latestChecking[targetID] = true
	w.changed()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()

		type item struct {
			key  string
			info agentcli.LatestInfo
		}
		results := make([]item, len(installed))
		sem := make(chan struct{}, 4)
		var wg sync.WaitGroup
		for i, ag := range installed {
			wg.Add(1)
			go func(idx int, a agentcli.DetectedAgent) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				info := agentcli.FetchLatestVersion(ctx, a, force)
				results[idx] = item{key: agentcli.LatestCacheKey(a), info: info}
			}(i, ag)
		}
		wg.Wait()

		w.post(func() {
			delete(dm.latestChecking, targetID)
			for _, r := range results {
				if r.key != "" && (r.info.Version != "" || r.info.Err != "" || r.info.Source == "") {
					dm.latestVersions[r.key] = r.info
				}
			}
			w.changed()
		})
	}()
}

func (w *Workspace) hasActiveLocalAgentSession(agentID string) bool {
	if w == nil || agentID == "" {
		return false
	}
	for _, tb := range w.Tabs {
		if tb == nil {
			continue
		}
		for _, n := range tb.Leaves() {
			if n == nil || n.Leaf == nil || n.Leaf.Exited() {
				continue
			}
			if n.TargetID != "" && n.TargetID != "local" {
				continue
			}
			if ap, ok := n.Leaf.(*AgentSessionPane); ok && strings.EqualFold(ap.AgentID, agentID) {
				return true
			}
			if tp, ok := n.Leaf.(*termview.Pane); ok && tp.Sess != nil && tp.Sess.SSHHost == "" && !strings.HasPrefix(tp.Sess.ShellID(), "wsl:") {
				id := strings.ToLower(agentID)
				if strings.Contains(strings.ToLower(n.DaemonLabel), id) || strings.Contains(strings.ToLower(tp.Title()), id) {
					return true
				}
			}
		}
	}
	return false
}

// runOneAgentUpgrade executes a single agent upgrade synchronously (safe to
// call from a background goroutine for both single and sequential batch runs).
func (w *Workspace) runOneAgentUpgrade(targetID string, ag agentcli.DetectedAgent) bool {
	if targetID == "" {
		targetID = "local"
	}
	key := agentUpgradeKey(targetID, ag.Preset.ID)
	plan := agentcli.BuildUpgradePlan(ag)
	dm := w.daemonMgrFor()
	if !plan.Supported {
		w.post(func() {
			dm.agentUpgrades[key] = &agentUpgradeState{
				Done:      true,
				Err:       plan.Reason,
				UpdatedAt: time.Now(),
			}
			w.changed()
		})
		return false
	}

	warn := ""
	if runtime.GOOS == "windows" && targetID == "local" && ag.InstallMethod == agentcli.InstallNative {
		if w.hasActiveLocalAgentSession(ag.Preset.ID) {
			warn = i18n.T("gotta.env.upgrade_active_warn")
		}
	}

	w.post(func() {
		dm.agentUpgrades[key] = &agentUpgradeState{
			Running:   true,
			Command:   plan.DisplayCmd,
			Warning:   warn,
			UpdatedAt: time.Now(),
		}
		w.changed()
	})

	var (
		lineMu     sync.Mutex
		lastUpdate time.Time
		tailLines  []string
	)
	onLine := func(line string) {
		lineMu.Lock()
		tailLines = append(tailLines, line)
		if len(tailLines) > 40 {
			tailLines = tailLines[len(tailLines)-40:]
		}
		shouldPost := time.Since(lastUpdate) >= 150*time.Millisecond
		if shouldPost {
			lastUpdate = time.Now()
		}
		outSnap := strings.Join(tailLines, "\n")
		lineMu.Unlock()
		if !shouldPost {
			return
		}
		w.post(func() {
			if st := dm.agentUpgrades[key]; st != nil && st.Running {
				st.LastLine = line
				st.Output = outSnap
				w.changed()
			}
		})
	}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	var res agentcli.UpgradeResult
	switch {
	case targetID == "local":
		res = agentcli.UpgradeLocal(ctx, ag, onLine)
	case strings.HasPrefix(targetID, "wsl:"):
		res = agentcli.UpgradeWSL(ctx, strings.TrimPrefix(targetID, "wsl:"), ag, onLine)
	case strings.HasPrefix(targetID, "ssh:"):
		host := strings.TrimPrefix(targetID, "ssh:")
		dctx, dcancel := context.WithTimeout(ctx, 15*time.Second)
		sc, reused := w.pool().Acquire(host, "", nil)
		if reused && !sc.Connecting() && (!sc.Alive() || sc.Err() != nil) {
			_ = sc.Close()
			sc, _ = w.pool().Acquire(host, "", nil)
		}
		err := sc.Dial(dctx, nil)
		dcancel()
		if err != nil {
			res = agentcli.UpgradeResult{Command: plan.DisplayCmd, Err: err}
		} else {
			res = agentcli.UpgradeSSH(ctx, sc, ag)
		}
	default:
		res = agentcli.UpgradeResult{Command: plan.DisplayCmd, Err: context.DeadlineExceeded}
	}

	ok := res.Err == nil
	errMsg := ""
	if res.Err != nil {
		errMsg = res.Err.Error()
	}
	lastLine := ""
	if res.Output != "" {
		lines := strings.Split(strings.TrimSpace(res.Output), "\n")
		lastLine = strings.TrimSpace(lines[len(lines)-1])
	}
	w.post(func() {
		dm.agentUpgrades[key] = &agentUpgradeState{
			Running:   false,
			Done:      true,
			Command:   res.Command,
			Output:    res.Output,
			LastLine:  lastLine,
			Err:       errMsg,
			Warning:   warn,
			UpdatedAt: time.Now(),
		}
		if ok {
			w.say(i18n.T("gotta.env.upgrade_ok", ag.Preset.Name))
		} else {
			w.say(i18n.T("gotta.env.upgrade_fail", ag.Preset.Name, res.Err))
		}
		w.changed()
	})
	return ok
}

// UpgradeAgent runs a single agent's upgrade command off the UI thread and
// re-probes targetID on success.
func (w *Workspace) UpgradeAgent(targetID string, ag agentcli.DetectedAgent) {
	if w == nil {
		return
	}
	if targetID == "" {
		targetID = "local"
	}
	dm := w.daemonMgrFor()
	key := agentUpgradeKey(targetID, ag.Preset.ID)
	if st := dm.agentUpgrades[key]; st != nil && st.Running {
		return
	}
	plan := agentcli.BuildUpgradePlan(ag)
	if !plan.Supported {
		dm.agentUpgrades[key] = &agentUpgradeState{
			Done:      true,
			Err:       plan.Reason,
			UpdatedAt: time.Now(),
		}
		w.changed()
		return
	}
	dm.agentUpgrades[key] = &agentUpgradeState{
		Running:   true,
		Command:   plan.DisplayCmd,
		UpdatedAt: time.Now(),
	}
	w.changed()
	go func() {
		if w.runOneAgentUpgrade(targetID, ag) {
			w.post(func() { w.ProbeEnvironment(targetID) })
		}
	}()
}

// UpgradeAllAgents upgrades all installed agents in targetID that have a newer
// version available and a supported upgrade command, running sequentially to
// avoid package-manager lockfile contention.
func (w *Workspace) UpgradeAllAgents(targetID string) {
	if w == nil {
		return
	}
	if targetID == "" {
		targetID = "local"
	}
	dm := w.daemonMgrFor()
	probe, ok := dm.envProbes[targetID]
	if !ok {
		return
	}
	var queue []agentcli.DetectedAgent
	for _, ag := range probe.Agents {
		if !ag.Installed {
			continue
		}
		if st := dm.agentUpgrades[agentUpgradeKey(targetID, ag.Preset.ID)]; st != nil && st.Running {
			continue
		}
		latest, has := w.AgentLatestVersion(ag)
		if !has || !agentcli.IsNewerVersion(latest.Version, ag.Version) {
			continue
		}
		if !agentcli.BuildUpgradePlan(ag).Supported {
			continue
		}
		queue = append(queue, ag)
	}
	if len(queue) == 0 {
		return
	}
	go func() {
		anyOK := false
		for _, ag := range queue {
			if w.runOneAgentUpgrade(targetID, ag) {
				anyOK = true
			}
		}
		if anyOK {
			w.post(func() { w.ProbeEnvironment(targetID) })
		}
	}()
}

// DismissAgentUpgrade clears the inline upgrade status strip for (targetID, agentID).
func (w *Workspace) DismissAgentUpgrade(targetID, agentID string) {
	if w == nil || w.daemon == nil || w.daemon.agentUpgrades == nil {
		return
	}
	delete(w.daemon.agentUpgrades, agentUpgradeKey(targetID, agentID))
	w.changed()
}

// RunUpgradeInTerminal opens a terminal tab on targetID and types ag's upgrade
// command so interactive prompts (sudo, confirmations, passwords) can proceed.
func (w *Workspace) RunUpgradeInTerminal(targetID string, ag agentcli.DetectedAgent) {
	if w == nil {
		return
	}
	plan := agentcli.BuildUpgradePlan(ag)
	if !plan.Supported {
		return
	}
	if targetID == "" {
		targetID = "local"
	}
	cmdStr := plan.DisplayCmd
	switch {
	case targetID == "local":
		if runtime.GOOS == "windows" && strings.HasPrefix(cmdStr, `"`) {
			cmdStr = "& " + cmdStr
		}
		if err := w.AddTabShell(w.Shell, ""); err != nil {
			return
		}
	case strings.HasPrefix(targetID, "wsl:"):
		cmdStr = plan.ShellCmd
		if err := w.AddTabShell(targetID, ""); err != nil {
			return
		}
	case strings.HasPrefix(targetID, "ssh:"):
		cmdStr = plan.ShellCmd
		host := strings.TrimPrefix(targetID, "ssh:")
		p, err := w.makeSSHPane(host, nil)
		if err != nil {
			return
		}
		w.pushTabIn(p, "upgrade "+ag.Preset.ID, w.curSpaceKey())
	default:
		return
	}

	at := w.ActiveTab()
	if at == nil || at.Focused == nil {
		return
	}
	pane, ok := at.Focused.Leaf.(*termview.Pane)
	if !ok || pane.Sess == nil {
		return
	}
	go func() {
		// Briefly wait for the new shell to initialize before typing.
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			if pane.Sess.CWD() != "" || pane.Sess.SSHHost != "" {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if pane.Sess.SSHHost != "" {
			time.Sleep(600 * time.Millisecond)
		}
		pane.Sess.SendInput([]byte(cmdStr + "\r"))
	}()
}

// IsProbingAgentModels reports whether a model-list CLI probe is currently in
// flight for (targetID, agentID).
func (w *Workspace) IsProbingAgentModels(targetID, agentID string) bool {
	if w == nil || w.daemon == nil {
		return false
	}
	return w.daemon.modelProbing[agentModelCacheKey(targetID, agentID)]
}

// ProbeAgentModels asynchronously queries the target machine's agent CLI for
// its real supported models (e.g. `pi --list-models`, `opencode models`) and
// stores them in w.CacheAgentModels(targetID, agentID, ...).
func (w *Workspace) ProbeAgentModels(targetID, agentID, binPath string, force bool) {
	if w == nil {
		return
	}
	targetID = strings.TrimSpace(targetID)
	if targetID == "" {
		targetID = "local"
	}
	agentID = strings.ToLower(strings.TrimSpace(agentID))
	if !agentcli.SupportsModelProbe(agentID) {
		return
	}
	dm := w.daemonMgrFor()
	if dm.disableProbes {
		return
	}
	pctx := dm.probeContext()
	if pctx.Err() != nil {
		return
	}
	key := agentModelCacheKey(targetID, agentID)
	if dm.modelProbing[key] {
		return
	}
	if !force && (dm.modelProbed[key] || len(w.CachedAgentModels(targetID, agentID)) > 0) {
		return
	}
	dm.modelProbing[key] = true
	w.changed()

	go func() {
		ctx, cancel := context.WithTimeout(pctx, 15*time.Second)
		defer cancel()

		var models []agentcli.ProbedModel
		switch {
		case targetID == "local":
			models, _ = agentcli.ProbeLocalModels(ctx, agentID, binPath)
		case strings.HasPrefix(targetID, "wsl:"):
			distro := strings.TrimPrefix(targetID, "wsl:")
			models, _ = agentcli.ProbeWSLModels(ctx, distro, agentID, binPath)
		case strings.HasPrefix(targetID, "ssh:"):
			host := strings.TrimPrefix(targetID, "ssh:")
			var execer agentcli.SSHExecer
			if fsys := w.sshFSFor(host, nil, nil); fsys != nil {
				execer = fsys
			} else {
				dctx, dcancel := context.WithTimeout(ctx, 12*time.Second)
				sc, _ := w.pool().Acquire(host, "", nil)
				if err := sc.Dial(dctx, nil); err == nil {
					execer = sc
				}
				dcancel()
			}
			if execer != nil {
				models, _ = agentcli.ProbeSSHModels(ctx, execer, agentID, binPath)
			}
		}

		var opts []agentproto.ModelOption
		if len(models) > 0 {
			opts = make([]agentproto.ModelOption, len(models))
			for i, m := range models {
				opt := agentproto.ModelOption{
					ID:            m.ID,
					Name:          m.Name,
					Provider:      m.Provider,
					ContextWindow: m.ContextWindow,
				}
				if m.SupportsThinking {
					opt.ThinkingLevels = []string{"low", "medium", "high", "max"}
				}
				opts[i] = opt
			}
		}

		w.post(func() {
			delete(dm.modelProbing, key)
			dm.modelProbed[key] = true
			if len(opts) > 0 {
				w.CacheAgentModels(targetID, agentID, opts)
			}
			w.changed()
		})
	}()
}

// ProbeAllEnvironments probes local and WSL targets (and connected SSH hosts)
// that do not yet have a cached probe result.
func (w *Workspace) ProbeAllEnvironments() {
	dm := w.daemonMgrFor()
	for _, tgt := range w.ListEnvTargets() {
		if tgt.Kind == agentcli.EnvSSH && (tgt.Snap == nil || !tgt.Snap.Connected) {
			continue
		}
		if _, ok := dm.envProbes[tgt.ID]; ok {
			continue
		}
		w.ProbeEnvironment(tgt.ID)
	}
}

// InstallEnvSkills installs or updates Gotta's SKILL.md on the requested target.
func (w *Workspace) InstallEnvSkills(targetID string, agents []string) {
	if targetID == "" || targetID == "local" {
		w.RunSkillSetup(agents)
		return
	}
	dm := w.daemonMgrFor()
	if dm.disableProbes {
		return
	}
	pctx := dm.probeContext()
	if pctx.Err() != nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(pctx, 12*time.Second)
		defer cancel()
		var err error
		switch {
		case strings.HasPrefix(targetID, "wsl:"):
			err = agentcli.SetupWSLSkills(ctx, strings.TrimPrefix(targetID, "wsl:"), agents)
		case strings.HasPrefix(targetID, "ssh:"):
			host := strings.TrimPrefix(targetID, "ssh:")
			sc, _ := w.pool().Acquire(host, "", nil)
			if derr := sc.Dial(ctx, nil); derr != nil {
				err = derr
			} else {
				err = agentcli.SetupSSHSkills(sc, agents)
			}
		}
		w.post(func() {
			if err != nil {
				w.say(i18n.T("gotta.skill.setup_fail", err))
			} else {
				w.say(i18n.T("gotta.env.skill_remote_ok", targetID))
			}
			w.ProbeEnvironment(targetID)
		})
	}()
}

// recordRecentDir tracks recent directories per environment target.
func (dm *daemonMgr) recordRecentDir(targetID, dir string) {
	dir = strings.TrimSpace(dir)
	if targetID == "" || dir == "" || dir == "~" {
		return
	}
	cur := dm.recentDirs[targetID]
	next := []string{dir}
	for _, d := range cur {
		if d != dir && len(next) < 6 {
			next = append(next, d)
		}
	}
	dm.recentDirs[targetID] = next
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
	host = strings.TrimSpace(host)
	if strings.HasPrefix(host, "ssh:") {
		host = strings.TrimPrefix(host, "ssh:")
	}
	if host == "" {
		host = "local"
	}
	if host != "local" && !strings.HasPrefix(host, "wsl:") {
		sshCwd := resolvePOSIXCwd(cwd)
		lbl := strings.TrimSpace(label)
		if lbl == "" {
			if len(cmd) > 0 {
				lbl = cmd[0]
			} else {
				lbl = host
			}
		}
		opts := launchMountOpts{
			targetID:   "ssh:" + host,
			projectDir: sshCwd,
			label:      lbl,
		}
		w.launchRemoteTerminal(host, lbl, sshCwd, cmd, opts, func(rt *Tab, rn *PaneNode) {
			w.LaunchAgent(LaunchAgentRequest{
				TargetID:    "ssh:" + host,
				Cwd:         sshCwd,
				Label:       lbl,
				Placement:   "replace",
				ReplaceTab:  rt,
				ReplaceNode: rn,
			})
		})
		return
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

// LaunchAgentRequest configures launching a coding agent or interactive shell
// across Local, WSL, or SSH environments.
type LaunchAgentRequest struct {
	TargetID        string // "local", "wsl:<distro>", "ssh:<host>"
	AgentID         string // "" = plain shell, else agentcli preset ID
	BinaryPath      string // optional resolved path from probe
	Cwd             string
	Label           string
	Prompt          string
	InitialTitle    string
	Yolo            bool
	ResumeSessionID string
	ContinueLatest  bool
	Model           string
	ThinkingLevel   string
	ParentSessionID string
	PriorEntries    []agentproto.Entry
	HandoffContext  string
	HandoffNotice   string
	DraftPrompt     string
	DraftFiles      []string
	Placement                string    // "replace", "tab", "split-right", "split-below"
	ReplaceTab               *Tab      // when Placement == "replace", target tab holding ReplaceNode
	ReplaceNode              *PaneNode // when Placement == "replace", leaf to morph in-place
	ReplaceKillDaemonHost    string    // optional old daemon host to kill before creating replacement
	ReplaceKillDaemonAgentID string    // optional old daemon agent ID to kill before creating replacement
}

// LaunchAgent starts the requested agent (or plain shell when AgentID=="") on
// Local, WSL, or SSH using persistent daemon panes when available.
func (w *Workspace) LaunchAgent(req LaunchAgentRequest) {
	targetID := strings.TrimSpace(req.TargetID)
	if targetID == "" {
		targetID = "local"
	}
	dm := w.daemonMgrFor()

	var preset agentcli.Preset
	var argv []string
	if req.AgentID != "" {
		var ok bool
		preset, ok = agentcli.FindPreset(strings.ToLower(strings.TrimSpace(req.AgentID)))
		if !ok {
			w.say(i18n.T("gotta.agent.unknown", req.AgentID))
			return
		}
		bin := strings.TrimSpace(req.BinaryPath)
		if targetID == "local" && bin == "" {
			det, _ := agentcli.ResolvePreset(preset.ID)
			if !det.Installed {
				w.say(i18n.T("gotta.agent.not_installed", det.Preset.Name))
				return
			}
			bin = det.Path
		}
		argv = agentcli.BuildCommand(preset, bin, agentcli.LaunchOptions{
			Yolo:            req.Yolo,
			Prompt:          req.Prompt,
			ResumeSessionID: req.ResumeSessionID,
			ContinueLatest:  req.ContinueLatest,
			Model:           req.Model,
		})
	}

	label := strings.TrimSpace(req.Label)
	if label == "" {
		if preset.ID != "" {
			label = preset.ID
		} else {
			label = "shell"
		}
	}

	var replaceTab *Tab
	var replaceNode *PaneNode
	var targetTab *Tab
	var targetNode *PaneNode
	dir := DirH
	switch req.Placement {
	case "replace":
		replaceTab = req.ReplaceTab
		replaceNode = req.ReplaceNode
		if replaceTab == nil || replaceNode == nil {
			if at := w.ActiveTab(); at != nil && at.Focused != nil {
				replaceTab = at
				replaceNode = at.Focused
			}
		}
	case "split-right":
		targetTab = w.ActiveTab()
		if targetTab != nil {
			targetNode = targetTab.Focused
		}
		dir = DirH
	case "split-below":
		targetTab = w.ActiveTab()
		if targetTab != nil {
			targetNode = targetTab.Focused
		}
		dir = DirV
	}

	mountOpts := launchMountOpts{
		targetID:    targetID,
		label:       label,
		replaceTab:  replaceTab,
		replaceNode: replaceNode,
		splitTab:    targetTab,
		splitNode:   targetNode,
		dir:         dir,
	}

	switch {
	case targetID == "local":
		cwd := req.Cwd
		if cwd == "" {
			cwd = w.FocusedCWD()
		}
		cwd = resolveLocalAgentCwd(cwd)
		dm.recordRecentDir(targetID, cwd)
		mountOpts.projectDir = cwd

		cli := w.daemonClient("local")
		if cli == nil {
			p, err := w.newPaneIn("", cwd)
			if err != nil {
				w.say(err.Error())
				return
			}
			if len(argv) > 0 {
				line := agentcli.BuildShellLine(argv)
				if tp, ok := p.(*termview.Pane); ok && tp.Sess != nil {
					go func() {
						time.Sleep(450 * time.Millisecond)
						tp.Sess.SendInput([]byte(line + "\r"))
					}()
				}
			}
			w.mountLaunchedPane(p, "", "", mountOpts)
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			info, err := cli.CreatePane(ctx, daemon.CreatePaneRequest{
				Label:   label,
				Command: argv,
				Cwd:     cwd,
				Cols:    120,
				Rows:    32,
			})
			if err != nil {
				w.post(func() { w.say(err.Error()) })
				return
			}
			w.attachAndMountPaneWithOpts(cli, "local", info, mountOpts)
		}()

	case strings.HasPrefix(targetID, "wsl:"):
		distro := strings.TrimPrefix(targetID, "wsl:")
		wslCwd := resolvePOSIXCwd(req.Cwd)
		dm.recordRecentDir(targetID, wslCwd)
		mountOpts.projectDir = wslCwd

		var cmd []string
		shArg := targetID
		if len(argv) > 0 {
			shArg = ""
			cmd = []string{"wsl.exe", "-d", distro}
			if wslCwd != "" && wslCwd != "~" {
				cmd = append(cmd, "--cd", wslCwd)
			} else {
				cmd = append(cmd, "--cd", "~")
			}
			cmd = append(cmd, "--")
			cmd = append(cmd, agentcli.WrapPosixLoginShell(argv)...)
		}

		cli := w.daemonClient("local")
		if cli == nil {
			p, err := w.newPaneIn(targetID, wslCwd)
			if err != nil {
				w.say(err.Error())
				return
			}
			if len(argv) > 0 {
				line := agentcli.BuildPosixShellLine(argv)
				if tp, ok := p.(*termview.Pane); ok && tp.Sess != nil {
					go func() {
						time.Sleep(600 * time.Millisecond)
						tp.Sess.SendInput([]byte(line + "\r"))
					}()
				}
			}
			w.mountLaunchedPane(p, "", "", mountOpts)
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			info, err := cli.CreatePane(ctx, daemon.CreatePaneRequest{
				Label:   label,
				Shell:   shArg,
				Command: cmd,
				Cwd:     wslCwd,
				Cols:    120,
				Rows:    32,
			})
			if err != nil {
				w.post(func() { w.say(err.Error()) })
				return
			}
			w.attachAndMountPaneWithOpts(cli, "local", info, mountOpts)
		}()

	case strings.HasPrefix(targetID, "ssh:"):
		host := strings.TrimPrefix(targetID, "ssh:")
		sshCwd := resolvePOSIXCwd(req.Cwd)
		dm.recordRecentDir(targetID, sshCwd)
		mountOpts.projectDir = sshCwd

		remoteCmd := argv
		if len(argv) > 0 {
			remoteCmd = agentcli.WrapPosixLoginShell(argv)
		}
		reqCopy := req
		w.launchRemoteTerminal(host, label, sshCwd, remoteCmd, mountOpts, func(rt *Tab, rn *PaneNode) {
			r := reqCopy
			r.Placement = "replace"
			r.ReplaceTab = rt
			r.ReplaceNode = rn
			w.LaunchAgent(r)
		})
	}
}

func (w *Workspace) launchRemoteTerminal(host, label, sshCwd string, remoteCmd []string, mountOpts launchMountOpts, retryFn func(replaceTab *Tab, replaceNode *PaneNode)) {
	ph := &reconnectingPane{
		host:   host,
		cwd:    sshCwd,
		label:  label,
		status: i18n.T("gotta.daemon.connecting_remote", host),
	}
	w.mountLaunchedPane(ph, "", "", mountOpts)

	var phTab *Tab
	var phNode *PaneNode
	switch {
	case mountOpts.replaceTab != nil && mountOpts.replaceNode != nil && indexOf(w.Tabs, mountOpts.replaceTab) >= 0 && mountOpts.replaceTab.rootHas(mountOpts.replaceNode):
		phTab = mountOpts.replaceTab
		phNode = mountOpts.replaceNode
	case mountOpts.splitTab != nil && indexOf(w.Tabs, mountOpts.splitTab) >= 0:
		phTab = mountOpts.splitTab
		phNode = mountOpts.splitTab.Focused
	default:
		if at := w.ActiveTab(); at != nil {
			phTab = at
			phNode = at.Focused
		}
	}
	if retryFn != nil {
		ph.onRetry = func() {
			retryFn(phTab, phNode)
		}
	}
	swapOpts := mountOpts
	if phTab != nil && phNode != nil {
		swapOpts.replaceTab = phTab
		swapOpts.replaceNode = phNode
		swapOpts.splitTab = nil
		swapOpts.splitNode = nil
	}

	setStatus := func(msg string) {
		w.post(func() {
			if ph.closed.Load() {
				return
			}
			ph.errMsg = ""
			ph.status = msg
			w.changed()
		})
	}
	setErr := func(err error) {
		if err == nil {
			err = fmt.Errorf("%s", i18n.T("gotta.daemon.not_connected", host))
		}
		msg := err.Error()
		w.post(func() {
			if ph.closed.Load() {
				return
			}
			ph.errMsg = msg
			w.say(msg)
			w.changed()
		})
	}
	fallbackDirectSSH := func() {
		w.post(func() {
			if ph.closed.Load() || phTab == nil || phNode == nil || indexOf(w.Tabs, phTab) < 0 || !phTab.rootHas(phNode) {
				return
			}
			p, err := w.makeSSHPaneIn(host, nil, sshCwd)
			if err != nil {
				ph.errMsg = err.Error()
				w.say(err.Error())
				w.changed()
				return
			}
			w.mountLaunchedPane(p, "", "", swapOpts)
		})
	}

	go func() {
		cli := w.daemonClient(host)
		if cli == nil {
			setStatus(i18n.T("gotta.daemon.connecting_remote", host))
			ctxDial, cancelDial := context.WithTimeout(context.Background(), 20*time.Second)
			cli = w.waitOrReconnectRemoteDaemon(ctxDial, host, false)
			cancelDial()
		}
		if ph.closed.Load() {
			return
		}
		var info *daemon.PaneInfo
		var err error
		if cli != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			info, err = cli.CreatePane(ctx, daemon.CreatePaneRequest{
				Label:   label,
				Command: remoteCmd,
				Cwd:     sshCwd,
				Cols:    120,
				Rows:    32,
			})
			cancel()
			if err != nil && (isSSHDisconnectedErr(err) || errors.Is(err, context.DeadlineExceeded)) {
				setStatus(i18n.T("gotta.daemon.reconnecting_ssh", host))
				w.dropRemoteDaemonClient(host, cli)
				ctxReconn, cancelReconn := context.WithTimeout(context.Background(), 20*time.Second)
				cli = w.waitOrReconnectRemoteDaemon(ctxReconn, host, true)
				cancelReconn()
				if ph.closed.Load() {
					return
				}
				if cli != nil {
					ctx2, cancel2 := context.WithTimeout(context.Background(), 12*time.Second)
					info, err = cli.CreatePane(ctx2, daemon.CreatePaneRequest{
						Label:   label,
						Command: remoteCmd,
						Cwd:     sshCwd,
						Cols:    120,
						Rows:    32,
					})
					cancel2()
				}
			}
		}
		if ph.closed.Load() {
			if cli != nil && info != nil {
				kctx, kcancel := context.WithTimeout(context.Background(), 4*time.Second)
				_ = cli.KillPane(kctx, info.ID)
				kcancel()
			}
			return
		}
		if cli == nil || err != nil {
			if len(remoteCmd) == 0 {
				setStatus(i18n.T("gotta.daemon.fallback_ssh", host))
				fallbackDirectSSH()
				return
			}
			setErr(err)
			return
		}
		swapOpts.onFail = func(attachErr error) {
			if len(remoteCmd) == 0 {
				setStatus(i18n.T("gotta.daemon.fallback_ssh", host))
				fallbackDirectSSH()
				return
			}
			setErr(attachErr)
		}
		w.attachAndMountPaneWithOpts(cli, host, info, swapOpts)
	}()
}

type launchMountOpts struct {
	targetID      string
	projectDir    string
	label         string
	daemonAgentID string
	replaceTab    *Tab
	replaceNode   *PaneNode
	splitTab      *Tab
	splitNode     *PaneNode
	dir           int
	onFail        func(error)
}

// LaunchCLIAgent runs a coding-agent preset inside a persistent daemon pane
// (or opens a split in the active tab), falling back to a local shell tab if
// the daemon is disabled.
func (w *Workspace) LaunchCLIAgent(agentID, host, cwd, prompt string, yolo, splitRight bool) {
	target := host
	if target == "" {
		target = "local"
	} else if target != "local" && !strings.HasPrefix(target, "wsl:") && !strings.HasPrefix(target, "ssh:") {
		target = "ssh:" + target
	}
	placement := "tab"
	if splitRight {
		placement = "split-right"
	}
	w.LaunchAgent(LaunchAgentRequest{
		TargetID:  target,
		AgentID:   agentID,
		Cwd:       cwd,
		Prompt:    prompt,
		Yolo:      yolo,
		Placement: placement,
	})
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
// attach stream, keeping the underlying daemon PTY or native agent running.
func (w *Workspace) DetachPaneToBackground(t *Tab, n *PaneNode) {
	if t == nil || n == nil || (n.DaemonPaneID == "" && n.DaemonAgentID == "") {
		return
	}
	n.detachOnly = true
	t.ClosePane(w, n)
	w.markStateDirty()
	w.refreshDaemonHost(n.DaemonHost)
}

// ReattachBackgroundAgent attaches an unattached daemon-hosted native agent into a tab.
func (w *Workspace) ReattachBackgroundAgent(host, agentID string) {
	if host == "" {
		host = "local"
	}
	if existingTab, existingNode := w.findDaemonAgentTabAndLeaf(host, agentID); existingTab != nil {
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
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		sess, info, err := cli.AttachAgent(ctx, agentID)
		if err != nil {
			w.post(func() { w.say(err.Error()) })
			return
		}
		displayTarget := "local"
		if host != "local" {
			displayTarget = "ssh:" + host
		} else if info != nil && info.TargetID != "" {
			displayTarget = info.TargetID
		}
		agID := ""
		lbl := ""
		cwd := ""
		if info != nil {
			agID = info.AgentID
			if info.Label != "" && !isGenericAgentLabel(info.Label, info.AgentID, info.AgentName) {
				lbl = info.Label
			}
			cwd = info.Cwd
		}
		pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{
			TargetID: displayTarget,
			AgentID:  agID,
			Cwd:      cwd,
			Label:    lbl,
		})
		w.post(func() {
			w.mountLaunchedPane(pane, host, "", launchMountOpts{
				targetID:      displayTarget,
				projectDir:    cwd,
				label:         lbl,
				daemonAgentID: agentID,
			})
			w.refreshDaemonHost(host)
		})
	}()
}

// KillBackgroundAgent permanently stops a daemon-hosted native agent session.
func (w *Workspace) KillBackgroundAgent(host, agentID string) {
	if host == "" {
		host = "local"
	}
	cli := w.daemonClient(host)
	if cli == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = cli.KillAgent(ctx, agentID)
		w.refreshDaemonHost(host)
	}()
}

// RenameDaemonAgent updates the display label of a daemon-hosted native agent session.
func (w *Workspace) RenameDaemonAgent(host, agentID, label string) {
	if host == "" {
		host = "local"
	}
	cli := w.daemonClient(host)
	if cli == nil || agentID == "" {
		return
	}
	label = strings.TrimSpace(label)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		a, err := cli.RenameAgent(ctx, agentID, label)
		if err != nil {
			w.post(func() { w.say(err.Error()) })
			return
		}
		w.post(func() {
			if n := w.findDaemonAgentLeaf(host, a.ID); n != nil {
				n.DaemonLabel = a.Label
				if ap, ok := n.Leaf.(*AgentSessionPane); ok {
					ap.CustomLabel = a.Label
				}
			}
			w.refreshDaemonHost(host)
		})
	}()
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
		_ = cli.ClearResume(ctx, paneID)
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

func (w *Workspace) configureRemotePasteDest(sess *session.Session, sshHost, targetID string) {
	if sess == nil {
		return
	}
	if sshHost != "" && sshHost != "local" {
		sess.SSHHost = sshHost
		fsys := w.sshFSFor(sshHost, nil, sess.SSHFS)
		if fsys == nil {
			fsys = vfs.NewSSH(sshHost, "")
		}
		sess.SSHFS = fsys
		if sess.PasteDest == nil {
			sess.PasteDest = &session.PasteDest{
				FS:     fsys,
				Dir:    "/tmp",
				Show:   "/tmp",
				Upload: true,
				Async:  true,
			}
		}
		return
	}
	if distro, ok := strings.CutPrefix(targetID, "wsl:"); ok && distro != "" && sess.PasteDest == nil {
		sess.PasteDest = &session.PasteDest{
			FS:   vfs.PosixFS{},
			Dir:  "//wsl.localhost/" + distro + "/tmp",
			Show: "/tmp",
		}
	}
}

func (w *Workspace) attachAndMountPane(cli *daemon.Client, host string, info *daemon.PaneInfo, splitTab *Tab, splitNode *PaneNode, dir int, focus bool) {
	w.attachAndMountPaneWithOpts(cli, host, info, launchMountOpts{
		label:     info.Label,
		splitTab:  splitTab,
		splitNode: splitNode,
		dir:       dir,
	})
}

func (w *Workspace) attachAndMountPaneWithOpts(cli *daemon.Client, host string, info *daemon.PaneInfo, opts launchMountOpts) {
	fail := func(err error) {
		if opts.onFail != nil {
			opts.onFail(err)
			return
		}
		w.post(func() { w.say(err.Error()) })
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	st, pInfo, err := cli.Attach(ctx, info.ID, 120, 32, true)
	cancel()
	if err != nil {
		fail(err)
		return
	}
	sess, err := session.NewStream(st, 120, 32)
	if err != nil {
		_ = st.Close()
		fail(err)
		return
	}
	if host != "" && host != "local" {
		w.configureRemotePasteDest(sess, host, opts.targetID)
	}
	if pInfo != nil {
		info = pInfo
	}
	initCwd := strings.TrimSpace(opts.projectDir)
	if initCwd == "" && info != nil {
		initCwd = strings.TrimSpace(info.Cwd)
		opts.projectDir = initCwd
	}
	if initCwd != "" {
		sess.SetInitialCWD(initCwd)
	}
	if opts.targetID == "" {
		if host != "" && host != "local" {
			opts.targetID = "ssh:" + host
		} else if info != nil && strings.HasPrefix(info.Shell, "wsl:") {
			opts.targetID = info.Shell
		} else if info != nil {
			if wslID := wslDistroFromDaemonCommand(info.Command); wslID != "" {
				opts.targetID = wslID
			} else {
				opts.targetID = "local"
			}
		} else {
			opts.targetID = "local"
		}
	}
	w.configureRemotePasteDest(sess, host, opts.targetID)
	tp, err := termview.NewOn(sess, w.CurrentTheme())
	if err != nil {
		sess.Close()
		fail(err)
		return
	}
	w.wireTerminalPane(tp)
	if opts.label == "" {
		opts.label = info.Label
	}
	if opts.label == "" {
		opts.label = info.Title
	}
	if opts.label == "" && len(info.Command) > 0 {
		opts.label = info.Command[0]
	}

	w.post(func() {
		if opts.replaceTab != nil && opts.replaceNode != nil && (indexOf(w.Tabs, opts.replaceTab) < 0 || !opts.replaceTab.rootHas(opts.replaceNode)) {
			tp.Close()
			if cli != nil && info != nil && info.ID != "" {
				go func() {
					kctx, kcancel := context.WithTimeout(context.Background(), 4*time.Second)
					_ = cli.KillPane(kctx, info.ID)
					kcancel()
				}()
			}
			return
		}
		w.mountLaunchedPane(tp, host, info.ID, opts)
		w.refreshDaemonHost(host)
	})
}

func (w *Workspace) mountLaunchedPane(pane PaneContent, host, paneID string, opts launchMountOpts) {
	if opts.replaceTab != nil && opts.replaceNode != nil && indexOf(w.Tabs, opts.replaceTab) >= 0 && opts.replaceTab.rootHas(opts.replaceNode) {
		if opts.replaceNode.Leaf != nil {
			opts.replaceNode.Leaf.Close()
		}
		opts.replaceNode.Leaf = pane
		opts.replaceNode.DaemonHost = host
		opts.replaceNode.DaemonPaneID = paneID
		opts.replaceNode.DaemonAgentID = opts.daemonAgentID
		opts.replaceNode.DaemonLabel = opts.label
		opts.replaceNode.DaemonCwd = opts.projectDir
		opts.replaceNode.TargetID = opts.targetID
		opts.replaceNode.pendingRestore = nil
		opts.replaceNode.reattaching = false
		opts.replaceNode.confKey = ""
		opts.replaceNode.entered = false
		tab := opts.replaceTab
		if _, isStruct := pane.(*AgentSessionPane); !isStruct {
			pane.OnExit(func() { w.post(func() { w.paneExited(tab, pane) }) })
		}
		tab.Focused = opts.replaceNode
		w.Activate(indexOf(w.Tabs, tab))
		if opts.projectDir != "" {
			w.AddProject(opts.targetID, opts.projectDir)
		}
		w.markStateDirty()
		w.changed()
		return
	}
	if opts.splitTab != nil && indexOf(w.Tabs, opts.splitTab) >= 0 {
		w.mountSplitPane(opts.splitTab, opts.splitNode, pane, host, paneID, opts.label, opts.dir, true)
		if opts.splitTab.Focused != nil {
			opts.splitTab.Focused.DaemonAgentID = opts.daemonAgentID
			opts.splitTab.Focused.DaemonCwd = opts.projectDir
			opts.splitTab.Focused.TargetID = opts.targetID
		}
		if opts.projectDir != "" {
			w.AddProject(opts.targetID, opts.projectDir)
		}
		w.markStateDirty()
		return
	}
	tb := w.pushTabIn(pane, opts.label, w.curSpaceKey())
	if tb != nil && tb.Focused != nil {
		tb.Focused.DaemonHost = host
		tb.Focused.DaemonPaneID = paneID
		tb.Focused.DaemonAgentID = opts.daemonAgentID
		tb.Focused.DaemonLabel = opts.label
		tb.Focused.DaemonCwd = opts.projectDir
		tb.Focused.TargetID = opts.targetID
	}
	if opts.projectDir != "" {
		w.AddProject(opts.targetID, opts.projectDir)
	}
	w.markStateDirty()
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
		if host != "local" {
			targetID := strings.TrimSpace(ns.TargetID)
			if targetID == "" {
				targetID = "ssh:" + host
			}
			nsCopy := *ns
			w.ConnectRemoteDaemon(host)
			return &PaneNode{
				Leaf:           &reconnectingPane{host: host, cwd: ns.Cwd, label: ns.DaemonLabel},
				DaemonHost:     host,
				DaemonPaneID:   ns.DaemonPaneID,
				DaemonLabel:    ns.DaemonLabel,
				DaemonCwd:      ns.Cwd,
				TargetID:       targetID,
				pendingRestore: &nsCopy,
			}
		}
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
	initCwd := strings.TrimSpace(ns.Cwd)
	if initCwd == "" && info != nil {
		initCwd = strings.TrimSpace(info.Cwd)
	}
	if initCwd != "" {
		sess.SetInitialCWD(initCwd)
	}
	targetID := strings.TrimSpace(ns.TargetID)
	if targetID == "" {
		if host != "local" {
			targetID = "ssh:" + host
		} else if strings.HasPrefix(ns.Shell, "wsl:") {
			targetID = ns.Shell
		} else if info != nil && strings.HasPrefix(info.Shell, "wsl:") {
			targetID = info.Shell
		} else {
			targetID = "local"
		}
	}
	w.configureRemotePasteDest(sess, host, targetID)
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
		DaemonCwd:    initCwd,
		TargetID:     targetID,
	}
}

func (w *Workspace) tryRebuildDaemonAgentLeaf(ns *NodeState) *PaneNode {
	if ns == nil || ns.DaemonAgentID == "" {
		return nil
	}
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
	if cli != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		sess, info, err := cli.AttachAgent(ctx, ns.DaemonAgentID)
		cancel()
		if err == nil {
			targetID := strings.TrimSpace(ns.TargetID)
			if targetID == "" {
				if host != "local" {
					targetID = "ssh:" + host
				} else if info != nil && info.TargetID != "" {
					targetID = info.TargetID
				} else {
					targetID = "local"
				}
			}
			agID := strings.TrimSpace(ns.AgentID)
			lbl := strings.TrimSpace(ns.DaemonLabel)
			cwd := strings.TrimSpace(ns.Cwd)
			if info != nil {
				if agID == "" {
					agID = info.AgentID
				}
				if info.Label != "" && !isGenericAgentLabel(info.Label, info.AgentID, info.AgentName) {
					lbl = info.Label
				} else if isGenericAgentLabel(lbl, info.AgentID, info.AgentName) {
					lbl = ""
				}
				if cwd == "" {
					cwd = info.Cwd
				}
			}
			pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{
				TargetID: targetID,
				AgentID:  agID,
				Cwd:      cwd,
				Label:    lbl,
			})
			return &PaneNode{
				Leaf:          pane,
				DaemonHost:    host,
				DaemonAgentID: ns.DaemonAgentID,
				DaemonLabel:   lbl,
				DaemonCwd:     cwd,
				TargetID:      targetID,
			}
		}
		return nil
	}
	if host != "local" {
		// Remote SSH daemon is not connected yet: show a reconnecting placeholder
		// with prior transcript and kick off ConnectRemoteDaemon (AttachDaemonClient reattaches automatically).
		targetID := strings.TrimSpace(ns.TargetID)
		if targetID == "" {
			targetID = "ssh:" + host
		}
		prior := loadAgentTranscript(ns.AgentSnapshotID)
		agName := strings.TrimSpace(ns.DaemonLabel)
		if pre, ok := agentcli.FindPreset(ns.AgentID); ok && agName == "" {
			agName = pre.Name
		}
		demo := agentproto.NewDemoSession(agentproto.Snapshot{
			AgentID:       ns.AgentID,
			AgentName:     agName,
			TargetID:      targetID,
			Cwd:           ns.Cwd,
			Usage:         agentproto.Usage{Model: ns.AgentModel},
			ThinkingLevel: ns.AgentThinking,
			Yolo:          ns.AgentYolo,
			Entries:       prior,
			State:         agentproto.StateStarting,
			Activity:      "Reconnecting to " + host + "…",
			StartedAt:     time.Now(),
		})
		pane := NewAgentSessionPane(w, demo, LaunchAgentRequest{
			TargetID: targetID,
			AgentID:  ns.AgentID,
			Cwd:      ns.Cwd,
			Label:    ns.DaemonLabel,
		})
		nsCopy := *ns
		w.ConnectRemoteDaemon(host)
		return &PaneNode{
			Leaf:           pane,
			DaemonHost:     host,
			DaemonAgentID:  ns.DaemonAgentID,
			DaemonLabel:    ns.DaemonLabel,
			DaemonCwd:      ns.Cwd,
			TargetID:       targetID,
			pendingRestore: &nsCopy,
		}
	}
	return nil
}

type reconnectingPane struct {
	host    string
	cwd     string
	label   string
	status  string
	errMsg  string
	onRetry func()
	closed  atomic.Bool
}

func (r *reconnectingPane) Title() string {
	if strings.TrimSpace(r.label) != "" {
		return r.label
	}
	return r.host
}
func (r *reconnectingPane) CWD() string   { return r.cwd }
func (r *reconnectingPane) Close()        { r.closed.Store(true) }
func (r *reconnectingPane) Exited() bool  { return false }
func (r *reconnectingPane) OnExit(func()) {}
func (r *reconnectingPane) View(c *ui.Context) ui.Element {
	u := c.Theme()
	st := theme.CurrentStyle()
	return ui.Column(c).Fill().Background(theme.PaneCardBg(u)).Padding(24).
		Justify(ui.Center).AlignItems(ui.Center).Gap(10).Children(func() {
		if r.errMsg != "" {
			errCol := theme.StatusError(u)
			ui.Icon(c, icons.Close).Size(20, 20).TextColor(errCol)
			ui.Text(c, r.errMsg).
				FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(errCol).Wrap()
			if r.cwd != "" {
				ui.Text(c, r.cwd).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted)
			}
			if r.onRetry != nil {
				btn := ui.Row(c).Height(28).Padding(0, 12).Gap(6).Radius(st.ControlRadius).
					Background(errCol.Alpha(0.14)).Border(1, errCol.Alpha(0.45)).
					AlignItems(ui.Center).Cursor(ui.CursorPointer)
				if btn.Hovered() {
					btn = btn.Background(errCol.Alpha(0.24))
				}
				btn.OnClick(r.onRetry).Children(func() {
					ui.Icon(c, icons.Refresh).Size(12, 12).TextColor(errCol)
					ui.Text(c, i18n.T("gotta.agent.retry_turn")).FontSize(fonts.Scale(fonts.SizeBadge)).
						FontWeight(600).TextColor(errCol).SingleLine()
				})
			}
			return
		}
		msg := strings.TrimSpace(r.status)
		if msg == "" {
			msg = "Reconnecting to " + r.host + "…"
		}
		ui.Spinner(c).Size(18, 18).TextColor(u.Accent)
		ui.Text(c, msg).
			FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(500).TextColor(u.Text)
		if r.cwd != "" {
			ui.Text(c, r.cwd).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted)
		}
	})
}

func (w *Workspace) tryRebuildAgentResumeLeaf(ns *NodeState) *PaneNode {
	if ns == nil || strings.TrimSpace(ns.AgentID) == "" {
		return nil
	}
	targetID := strings.TrimSpace(ns.TargetID)
	if targetID == "" {
		if ns.DaemonHost != "" && ns.DaemonHost != "local" {
			targetID = "ssh:" + ns.DaemonHost
		} else {
			targetID = "local"
		}
	}
	prior := loadAgentTranscript(ns.AgentSnapshotID)
	agName := strings.TrimSpace(ns.DaemonLabel)
	if pre, ok := agentcli.FindPreset(ns.AgentID); ok && agName == "" {
		agName = pre.Name
	}
	demo := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:       ns.AgentID,
		AgentName:     agName,
		TargetID:      targetID,
		Cwd:           ns.Cwd,
		Usage:         agentproto.Usage{Model: ns.AgentModel},
		ThinkingLevel: ns.AgentThinking,
		Yolo:          ns.AgentYolo,
		Entries:       prior,
		State:         agentproto.StateStarting,
		Activity:      "Resuming session…",
		StartedAt:     time.Now(),
	})
	pane := NewAgentSessionPane(w, demo, LaunchAgentRequest{
		TargetID: targetID,
		AgentID:  ns.AgentID,
		Cwd:      ns.Cwd,
		Label:    ns.DaemonLabel,
	})
	nsCopy := *ns
	node := &PaneNode{
		Leaf:           pane,
		DaemonHost:     ns.DaemonHost,
		DaemonLabel:    ns.DaemonLabel,
		DaemonCwd:      ns.Cwd,
		TargetID:       targetID,
		pendingRestore: &nsCopy,
	}
	w.post(func() {
		w.resumeRestoredAgentLeaf(node, &nsCopy, prior)
	})
	return node
}

func (w *Workspace) resumeRestoredAgentLeaf(n *PaneNode, ns *NodeState, prior []agentproto.Entry) {
	if n == nil || ns == nil || strings.TrimSpace(ns.AgentID) == "" {
		return
	}
	var owner *Tab
	for _, tb := range w.Tabs {
		if tb != nil && tb.rootHas(n) {
			owner = tb
			break
		}
	}
	if owner == nil {
		return
	}
	targetID := strings.TrimSpace(ns.TargetID)
	if targetID == "" {
		if ns.DaemonHost != "" && ns.DaemonHost != "local" {
			targetID = "ssh:" + ns.DaemonHost
		} else {
			targetID = "local"
		}
	}
	handoff := ""
	if strings.TrimSpace(ns.AgentResumeToken) == "" && len(prior) > 0 {
		if ap, ok := n.Leaf.(*AgentSessionPane); ok && ap.Sess != nil {
			handoff = ap.Sess.BuildForkContext("")
		}
	}
	req := LaunchAgentRequest{
		TargetID:        targetID,
		AgentID:         ns.AgentID,
		Cwd:             ns.Cwd,
		Label:           ns.DaemonLabel,
		Yolo:            ns.AgentYolo,
		ResumeSessionID: strings.TrimSpace(ns.AgentResumeToken),
		Model:           ns.AgentModel,
		ThinkingLevel:   ns.AgentThinking,
		PriorEntries:    prior,
		HandoffContext:  handoff,
		Placement:       "replace",
		ReplaceTab:      owner,
		ReplaceNode:     n,
	}
	if w.resumeAgentHook != nil {
		w.resumeAgentHook(req)
		return
	}
	if flag.Lookup("test.v") != nil {
		return
	}
	w.LaunchStructuredAgent(req)
}

func (w *Workspace) reattachPendingPaneLeaf(host string, cli *daemon.Client, n *PaneNode) {
	if cli == nil || n == nil || n.DaemonPaneID == "" {
		if n != nil {
			w.post(func() { n.reattaching = false })
		}
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	st, info, err := cli.Attach(ctx, n.DaemonPaneID, 120, 32, true)
	cancel()
	if err != nil {
		if !isDaemonNotFoundErr(err) {
			w.post(func() { n.reattaching = false })
			return
		}
		// Remote host confirmed pane is gone: spawn a fresh remote daemon pane in the same cwd.
		sctx, scancel := context.WithTimeout(context.Background(), 10*time.Second)
		created, cerr := cli.CreatePane(sctx, daemon.CreatePaneRequest{
			Label: n.DaemonLabel,
			Cwd:   n.DaemonCwd,
			Cols:  120,
			Rows:  32,
		})
		if cerr != nil {
			scancel()
			w.post(func() { n.reattaching = false })
			return
		}
		st, info, err = cli.Attach(sctx, created.ID, 120, 32, true)
		scancel()
		if err != nil {
			w.post(func() { n.reattaching = false })
			return
		}
	}
	sess, serr := session.NewStream(st, 120, 32)
	if serr != nil {
		_ = st.Close()
		w.post(func() { n.reattaching = false })
		return
	}
	w.configureRemotePasteDest(sess, host, n.TargetID)
	initCwd := strings.TrimSpace(n.DaemonCwd)
	if initCwd == "" && info != nil {
		initCwd = strings.TrimSpace(info.Cwd)
	}
	if initCwd != "" {
		sess.SetInitialCWD(initCwd)
	}
	tp, terr := termview.NewOn(sess, w.CurrentTheme())
	if terr != nil {
		sess.Close()
		w.post(func() { n.reattaching = false })
		return
	}
	w.wireTerminalPane(tp)
	w.post(func() {
		n.Leaf = tp
		if info != nil {
			n.DaemonPaneID = info.ID
			if info.Label != "" {
				n.DaemonLabel = info.Label
			}
		}
		n.DaemonCwd = initCwd
		n.pendingRestore = nil
		n.reattaching = false
		w.changed()
	})
}

func isDaemonNotFoundErr(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "not found")
}

func (w *Workspace) reattachPendingAgentLeaf(host string, cli *daemon.Client, n *PaneNode) {
	w.reattachPendingAgentLeafOpt(host, cli, n, false)
}

func (w *Workspace) reattachPendingAgentLeafOpt(host string, cli *daemon.Client, n *PaneNode, replaceLive bool) {
	if cli == nil || n == nil || n.DaemonAgentID == "" {
		if n != nil {
			w.post(func() { n.reattaching = false })
		}
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	sess, info, err := cli.AttachAgent(ctx, n.DaemonAgentID)
	cancel()
	if err != nil {
		w.post(func() {
			n.reattaching = false
			// Only spawn a replacement session when the daemon confirms the old agent
			// is gone. Transient disconnects/timeouts/replaced clients must never spawn
			// duplicate remote agent instances.
			if !isDaemonNotFoundErr(err) {
				if curCli := w.daemonClient(host); curCli != nil && curCli != cli && n.DaemonAgentID != "" {
					n.reattaching = true
					go w.reattachPendingAgentLeafOpt(host, curCli, n, replaceLive)
					return
				}
				if ap, ok := n.Leaf.(*AgentSessionPane); ok && ap.Sess != nil {
					ap.Sess.MarkRemoteExited("Reconnect failed: " + err.Error())
				}
				w.changed()
				return
			}
			if pr := n.pendingRestore; pr != nil && strings.TrimSpace(pr.AgentID) != "" {
				n.pendingRestore = nil
				n.DaemonAgentID = ""
				entries := loadAgentTranscript(pr.AgentSnapshotID)
				w.resumeRestoredAgentLeaf(n, pr, entries)
				return
			}
			if replaceLive {
				if ap, ok := n.Leaf.(*AgentSessionPane); ok && ap.Sess != nil {
					snap := ap.Sess.Snapshot()
					agID := strings.TrimSpace(ap.AgentID)
					if agID == "" {
						agID = strings.TrimSpace(snap.AgentID)
					}
					if agID != "" {
						tok := ""
						if pre, ok := agentcli.FindPreset(agID); ok && pre.ResumeByFile && strings.TrimSpace(snap.SessionFile) != "" {
							tok = strings.TrimSpace(snap.SessionFile)
						} else if strings.TrimSpace(snap.SessionID) != "" {
							tok = strings.TrimSpace(snap.SessionID)
						}
						targetID := strings.TrimSpace(ap.TargetID)
						if targetID == "" {
							targetID = strings.TrimSpace(n.TargetID)
						}
						if targetID == "" {
							if host != "" && host != "local" {
								targetID = "ssh:" + host
							} else {
								targetID = "local"
							}
						}
						cwd := strings.TrimSpace(ap.CWD())
						if cwd == "" {
							cwd = strings.TrimSpace(n.DaemonCwd)
						}
						lbl := strings.TrimSpace(ap.CustomLabel)
						if lbl == "" {
							lbl = strings.TrimSpace(n.DaemonLabel)
						}
						liveNS := &NodeState{
							TargetID:         targetID,
							DaemonHost:       host,
							DaemonLabel:      lbl,
							Cwd:              cwd,
							AgentID:          agID,
							AgentResumeToken: tok,
							AgentModel:       snap.Usage.Model,
							AgentThinking:    snap.ThinkingLevel,
							AgentYolo:        snap.Yolo,
						}
						n.DaemonAgentID = ""
						w.resumeRestoredAgentLeaf(n, liveNS, snap.Entries)
						return
					}
				}
			}
			if ap, ok := n.Leaf.(*AgentSessionPane); ok && ap.Sess != nil {
				ap.Sess.MarkRemoteExited(err.Error())
			}
			w.changed()
		})
		return
	}
	w.post(func() {
		n.reattaching = false
		var oldSess *agentproto.Session
		if cur, ok := n.Leaf.(*AgentSessionPane); ok && cur.Sess != nil && cur.Sess.IsDaemonBacked() {
			if !replaceLive {
				sess.Close()
				return
			}
			oldSess = cur.Sess
		}
		targetID := n.TargetID
		if targetID == "" {
			targetID = "ssh:" + host
		}
		agID := ""
		lbl := n.DaemonLabel
		cwd := n.DaemonCwd
		if info != nil {
			agID = info.AgentID
			if info.Label != "" {
				lbl = info.Label
			}
			if info.Cwd != "" {
				cwd = info.Cwd
			}
		}
		pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{
			TargetID: targetID,
			AgentID:  agID,
			Cwd:      cwd,
			Label:    lbl,
		})
		n.Leaf = pane
		n.DaemonLabel = lbl
		n.DaemonCwd = cwd
		n.pendingRestore = nil
		if oldSess != nil {
			oldSess.Close()
		}
		w.changed()
	})
}

func (w *Workspace) killDaemonLeaf(n *PaneNode) {
	if n == nil || n.detachOnly {
		return
	}
	if n.DaemonAgentID != "" {
		host := n.DaemonHost
		if host == "" {
			host = "local"
		}
		cli := w.daemonClient(host)
		if cli == nil {
			return
		}
		agentID := n.DaemonAgentID
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			_ = cli.KillAgent(ctx, agentID)
			w.refreshDaemonHost(host)
		}()
		return
	}
	if n.DaemonPaneID == "" {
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
		_ = cli.ClearResume(ctx, paneID)
		w.refreshDaemonHost(host)
	}()
}

func (w *Workspace) findDaemonAgentLeaf(host, agentID string) *PaneNode {
	_, n := w.findDaemonAgentTabAndLeaf(host, agentID)
	return n
}

func (w *Workspace) findDaemonAgentTabAndLeaf(host, agentID string) (*Tab, *PaneNode) {
	if agentID == "" {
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
			if n.DaemonAgentID == agentID {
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
	attachedAgents := map[string]bool{}
	for _, tb := range w.Tabs {
		if tb == nil {
			continue
		}
		for _, n := range tb.Leaves() {
			h := n.DaemonHost
			if h == "" {
				h = "local"
			}
			if n.DaemonPaneID != "" {
				attached[h+"\x00"+n.DaemonPaneID] = true
			}
			if n.DaemonAgentID != "" {
				attachedAgents[h+"\x00"+n.DaemonAgentID] = true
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
		for _, a := range snap.Agents {
			if !attachedAgents[host+"\x00"+a.ID] {
				bgCount++
			}
		}
	}
	return localUp, bgCount, remoteHosts, resumeCount
}

// OpenAgentLaunchDialog opens Kettu's inline New Session Canvas pre-seeded with
// the currently focused environment and directory.
func (w *Workspace) OpenAgentLaunchDialog() {
	w.OpenNewSession("", "")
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

func resolvePOSIXCwd(dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" || dir == "~" {
		return "~"
	}
	if runtime.GOOS == "windows" && len(dir) >= 2 && dir[1] == ':' && (('a' <= dir[0] && dir[0] <= 'z') || ('A' <= dir[0] && dir[0] <= 'Z')) {
		drive := strings.ToLower(dir[:1])
		rest := filepath.ToSlash(dir[2:])
		return "/mnt/" + drive + rest
	}
	if strings.HasPrefix(dir, "//wsl") {
		parts := strings.SplitN(strings.TrimPrefix(dir, "//"), "/", 3)
		if len(parts) == 3 {
			return "/" + strings.TrimLeft(parts[2], "/")
		}
		return "~"
	}
	return strings.ReplaceAll(dir, `\`, `/`)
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
