// Package workspace is one window's workspace: the tab list, the focused
// pane per tab, and the binary split tree under each tab. The tree's
// leaves hold PaneContent — termview.Pane today, code editor and file
// explorer leaves later.
package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
	"gotta/internal/agentrules"
	"gotta/internal/editorpane"
	"gotta/internal/gitcmd"
	"gotta/internal/i18n"
	"gotta/internal/lsp"
	"gotta/internal/agentcfg"
	"gotta/internal/gateway"
	"gotta/internal/mcphub"
	"gotta/internal/notify"
	"gotta/internal/project"
	"gotta/internal/session"
	"gotta/internal/settings"
	"gotta/internal/sshconfig"
	"gotta/internal/sshconn"
	"gotta/internal/termview"
	"gotta/internal/vfs"
)

// PaneContent is what a leaf of the split tree holds.
type PaneContent interface {
	View(c *ui.Context) ui.Element
	Title() string
	CWD() string
	Close()
	Exited() bool
	OnExit(func())
}

// NewPaneFunc makes a leaf's content: sh the shell's id ("" for the
// default), dir its starting directory.
type NewPaneFunc func(sh, dir string) (PaneContent, error)

// Direction of a split: DirH lays the children side by side (split
// right/left), DirV stacks them (split down/up).
const (
	DirH = iota
	DirV
)

// PaneNode is the split tree's node: a leaf (Leaf != nil) or a split of
// two children with the first taking Percent of the space.
type PaneNode struct {
	Leaf         PaneContent
	Dir          int
	Percent      float32
	Ch           [2]*PaneNode
	DaemonHost    string // "local" or SSH host when backed by daemon stream
	DaemonPaneID  string
	DaemonAgentID string
	DaemonLabel   string
	DaemonCwd      string // launched project directory when TUI agent emits no OSC 7
	TargetID       string // "local", "wsl:<distro>", "ssh:<host>"
	pendingRestore *NodeState
	reattaching    bool
	detachOnly     bool   // internal flag: DetachPaneToBackground skips KillPane
	menuOpen       bool
	splitRMenuOpen bool
	splitDMenuOpen bool
	split        splitState
	hnd          ui.Handle // the leaf's element, for bounds/focus
	dragH        ui.Handle // the pane-move strip's element
	confKey      string    // applied settings signature, for lazy re-apply
	entered      bool      // entrance fade's Jump ran; the pane fades in once
}

// Tab is one tab: a user rename/color over a pane tree.
type Tab struct {
	Rename string
	// Space is the work area the tab belongs to. "" reads as the local default.
	Space     string
	Color     string // "", or one of TabColors' IDs
	Pinned    bool   // pinned tabs shrink to an icon and stay leftmost
	Unread    bool   // unread activity indicator, cleared on Activate
	Root      *PaneNode
	Focused   *PaneNode // always a leaf
	Maxed     bool      // the focused pane fills the tab
	editing   bool
	editFocus bool
	editBuf   string
	editOrig  string
	named     bool
	entered   bool                  // tab-bar entrance anim's Jump ran
	lastZoom  float32               // UI zoom at last width jump
	bounds    map[*PaneNode]ui.Rect // leaf bounds of the last frame
	stripBounds ui.Rect               // tab row's rect, for drag-over hit tests
	navBounds   ui.Rect               // sidebar session row's rect, for tab-drag combine
}

// Workspace is one window's state.
type Workspace struct {
	Tabs   []*Tab
	Active int
	// space is the work area the strip shows; own are this machine's
	// spaces (a herdr machine's come from its source). spMu guards own:
	// source events and the UI thread both write.
	space         string
	own           []WSpace
	spMu          sync.Mutex
	spaceLastTab  map[string]*Tab
	// Space/restore fields
	Shell   string // new sessions' shell ("" = default), the menu's choice
	NewPane NewPaneFunc

	// OnLastTabClosed fires when the last tab closes (Warp closes the
	// window); OnNewWindow opens another window; OnTearOff gives a tab
	// torn out of the strip a window of its own — the app creates it, a
	// full window on an Adopt-ed workspace, placed at the screen point
	// the tab was let go at (0, 0 when it was asked for elsewhere, as by
	// the tab menu). OnDropTab asks the app whether another of its
	// windows lies under the screen point a dragged tab was released at,
	// which then adopts the tab — Windows Terminal's drag a tab from one
	// window to another.
	OnLastTabClosed  func()
	OnNewWindow      func()
	OnQuitCompletely func()
	OnTearOff        func(t *Tab, screenX, screenY int32)
	OnDropTab       func(t *Tab, screenX, screenY int32) bool

	// closed is the reopen-closed-session stack (most recent last).
	closed []TabState
	svc    ui.Services

	invalidate      func()
	setSubbed       bool
	updateSubbed    bool
	histSubbed      bool
	updateModalOpen bool
	paletteOpen     bool
	pal             paletteState
	settingsOpen    bool
	settingsPane    *SettingsPane
	// Win is the window holding this workspace; the window-buttons theme
	// and the close confirmation need it.
	Win        *mygo.Window
	winDark    bool
	winDarkSet bool
	// ask is a pending confirm dialog (close pane/tab/window while a
	// command runs); sshAsk the connect-to-host dialog.
	ask        *confirmAsk
	sshAsk     *sshAsk
	sshAuthAsk *sshAuthAsk
	sshPool    *sshconn.Pool
	sshPoolMu  sync.Once
	notice     string
	noticeAt   time.Time
	closeConfirmed bool
	// detached holds editor panes popped out into windows of their own.
	detached []*detached
	// syncInputs broadcasts submits to the tab's every terminal pane
	// (Synchronize inputs).
	syncInputs bool
	// paneDrag tracks a live pane drag for the drop preview; tabDrag a
	// drag on a tab row — released off-window it tears the tab out.
	paneDrag   *paneDrag
	tabDrag    *tabDrag
	tabDragSrc string // "topTabPill", "tabItem", or "navRow"
	// tabScroll is the strip's first visible tab when the space holds
	// more than the bar fits; the wheel and the end arrows move it.
	// tabScrollFor is the active tab the window was last synced to.
	tabScroll    int
	tabScrollFor int
	tabStripHnd    ui.Handle
	tabStripBounds ui.Rect
	topBarHnd      ui.Handle

	// explorerOpen tracks whether the left Navigator sidebar is expanded;
	// explorer holds the file-tree state and left sidebar split width.
	explorer     *explorer
	explorerOpen bool
	// rightOpen / rightPage / rightWidth drive the collapsible Right
	// Inspector Drawer (rightFiles | rightGit).
	rightOpen  bool
	rightPage  int
	rightWidth float32
	rightFrac  float32
	rightSeen  bool
	rightSplit splitState
	// git is the sidebar's git page (Alt+2); askText the generic
	// one-field modal it shares. gitClientFor is the tests' fake
	// runner seam (nil → real git).
	git          *gitPanel
	perf         *perfPanel
	askText      *textAsk
	quickLaunch  *quickLaunchState
	gitClientFor func(t *gitTarget) *gitcmd.Client
	onDetached   func(*detached) // test seam (nil → real OS window)
	// sideView picks the sidebar's page (sideExplorer/sideOutline);
	// explorerOpen is the sidebar's open state for either.
	sideView         int
	outlineCollapsed map[*Tab]bool
	// outlineQuery filters the navigator; outlineFold remembers which
	// blocks, machines and spaces are folded.
	outlineQuery       string
	sideInputFocused   bool
	outlineFold        map[string]bool
	outlineScroll      ui.ScrollState
	projectsActiveOnly bool
	subagentsViewMode  string // "tabs" | "grid"
	// treePct is the share of the navigator the tree takes under its
	// draggable divider; 0 until the outline first shows. Dragging the
	// divider up grows the agent list beneath it.
	treePct      float32
	navSplit     splitState
	agentsScroll ui.ScrollState
	// mux* track the navigator's multiplexer probes per leaf: what the
	// pane's terminal is attached to and its sub-tree. paneRule is the
	// same poll's answer for every pane from herdr's published agent
	// rules: which agent its screen shows and what state that screen is
	// in, which is what turns a pane's row into an agent's row. The poll
	// worker computes both and only w.post writes them, so the tree reads
	// them on the UI thread.
	paneRule map[*PaneNode]agentrules.Hit
	// paneRuleMiss counts the polls in a row that saw no agent in a pane
	// that still wears one, for the hold-over in the poll's post.
	paneRuleMiss map[*PaneNode]int
	// paneTold is what each pane's program said about itself (OSC 7501),
	// read off its own output by the terminal. It is kept apart from the
	// rules rather than merged into them because it outranks them: a
	// program's word about itself beats any reading of its screen, and a
	// row that mixed the two could not say which it was. Same poll, same
	// rule that only w.post writes it.
	paneTold map[*PaneNode]session.ProgramStatus
	// paneTask and hcTask keep the current activity or submitted prompt read
	// off each agent's terminal screen by the poll worker, so an agent whose
	// OSC 7501 status has no msg/title (and whose window title stays pinned
	// to its first prompt) still reflects the task it is working on now.
	paneTask     map[*PaneNode]string
	cliAgentPrev map[*PaneNode]string
	muxStates    map[*PaneNode]*muxState
	muxCollapsed map[*PaneNode]bool
	muxMiss      map[*PaneNode]time.Time
	muxPollAt    time.Time
	muxNext      time.Time // when the follow-up poll is armed (UI thread only)
	muxBusy      bool
	muxAgain     bool
	muxStatus    string // last mux jump's failure, shown in the outline

	// uiWork carries callbacks from session/file goroutines to the UI
	// thread, drained at the top of View (paneExited, tree loads).
	uiWork chan func()
	workMu sync.Mutex

	daemon   *daemonMgr
	agentAsk *agentLaunchAsk
	remAsk   *remoteDaemonAsk

	// Kettu Project-first navigation & session history.
	projects         []ProjectRef
	projectUpdatedAt map[string]time.Time
	gitBranches      map[string]*cachedGitBranch
	navHistory       []*Tab
	navCursor        int
	navSuppress      bool
	lastAttentionKey string

	// Built-in Loopback MCP Hub.
	mcpMu    sync.Mutex
	mcpStore *mcphub.Store
	mcpHub   *mcphub.Server
	gwMu        sync.Mutex
	gwPool      *agentcfg.PoolConfig
	gwSrv       *gateway.Server
	gwRetryStop chan struct{}

	// Multi-workspace LSP engine & VFS-backed Project Manager (lazy-init).
	lspMu           sync.Mutex
	lspMgr          *lsp.Manager
	lspUnsub        func()
	lspBatchRunning bool
	lspBatchCancel  context.CancelFunc
	projMu   sync.Mutex
	projMgr  *project.Manager
	// Test seam for project task execution.
	onRunTask   func(*project.Project, project.Task, string, string)
	testSSHFSFn func(ctx context.Context, host string) (vfs.FS, error)

	// Multi-provider voice input controller (system mic + Xiaomi RC003 ATVV).
	voice *voiceController

	// AG-UI Shared State right inspector tab view state.
	stateViewMode string
	stateEditKey  string
	stateEditBuf  string

	// Cached live ModelOption slices per (targetID + "|" + agentID) so the
	// 2-column agent/model switcher can show previously visited agents' real
	// models without inventing fake defaults.
	agentModelCache map[string][]agentproto.ModelOption
	// OnStateDirty is invoked (debounced) after structural workspace or session changes.
	OnStateDirty    func()
	saveMu          sync.Mutex
	saveTimer       *time.Timer
	// Test seams.
	onOpenURL         func(string)
	onOpenLocalFile   func(string)
	onRevealLocalPath func(string)
	resumeAgentHook   func(LaunchAgentRequest)
	forkAgentHook   func(LaunchAgentRequest)
	winFocusedFn    func() bool

	// Idle agent auto-sleep ticker.
	sleepOnce      sync.Once
	sleepMu        sync.Mutex
	sleepStop      chan struct{}
	lastIdleFreeAt time.Time

	// Built-in memory diagnostics modal state.
	memDiagOpen   bool
	memDiagReport MemoryReport
	memDiagNote   string
}

func (w *Workspace) markStateDirty() {
	if w == nil || w.OnStateDirty == nil {
		return
	}
	w.saveMu.Lock()
	if w.saveTimer != nil {
		w.saveTimer.Stop()
	}
	w.saveTimer = time.AfterFunc(800*time.Millisecond, func() {
		w.post(func() {
			if w.OnStateDirty != nil {
				w.OnStateDirty()
			}
		})
	})
	w.saveMu.Unlock()
}

// NewEmpty returns a workspace configured for the main window without
// spawning an initial shell tab (callers restore saved tabs or call AddTab).
func NewEmpty(newPane NewPaneFunc) *Workspace {
	return &Workspace{NewPane: newPane, Active: -1, rightWidth: 26, sideView: sideOutline, explorerOpen: true}
}

// New returns a workspace with one tab on the default shell in dir.
// New is a workspace with one tab in dir, as the app opens a window.
func New(newPane NewPaneFunc, dir string) (*Workspace, error) {
	w := NewEmpty(newPane)
	if err := w.AddTab(dir); err != nil {
		return nil, err
	}
	return w, nil
}

// NewBare is a workspace with no tab: a torn-out tab's window adopts it,
// so the window holds that tab alone instead of a spare shell.
func NewBare(newPane NewPaneFunc) *Workspace {
	return &Workspace{NewPane: newPane, Active: -1}
}

// Adopt takes a tab torn out of another window's strip into this one.
// The tab keeps its panes and their live sessions; their hooks, which
// call back into the workspace they came from, are rebound here.
func (w *Workspace) Adopt(t *Tab) {
	if t == nil {
		return
	}
	if t.Space != "" && w.spaceOf(t.Space) == nil {
		t.Space = spaceKey("", localSpaceID)
	}
	t.entered = false // the tab bar fades this window in
	w.Tabs = append(w.Tabs, t)
	for _, n := range t.Leaves() {
		w.wireLeaf(t, n)
	}
	w.Activate(len(w.Tabs) - 1)
}

// wireLeaf points a leaf's hooks at this workspace — for panes that
// arrive from another window (Adopt) or move between tabs (a drag).
func (w *Workspace) wireLeaf(t *Tab, n *PaneNode) {
	if n == nil || n.Leaf == nil {
		return
	}
	switch p := n.Leaf.(type) {
	case *termview.Pane:
		w.wireTerminalPane(p)
		p.OnExit(func() { w.post(func() { w.paneExited(t, p) }) })
	case *editorpane.Pane:
		w.wireEditorPane(p)
	case *SettingsPane:
		p.W = w
	case *AgentSessionPane:
		p.W = w
	default:
		p.OnExit(func() { w.post(func() { w.paneExited(t, p) }) })
	}
}

// ActiveTab is the selected tab, nil only on a closed workspace.
func (w *Workspace) ActiveTab() *Tab {
	if w.Active < 0 || w.Active >= len(w.Tabs) {
		return nil
	}
	return w.Tabs[w.Active]
}

// AddTab opens a tab in dir and activates it.
func (w *Workspace) AddTab(dir string) error {
	return w.addTab(w.Shell, dir)
}

// AddTabShell opens a tab on an explicit shell in the current workspace.
func (w *Workspace) AddTabShell(sh, dir string) error {
	if pane, info, ok := w.newDaemonBackedLocalPane(sh, dir); ok {
		t := w.pushTabIn(pane, "", w.curSpaceKey())
		w.stampLocalDaemonLeaf(t, t.Focused, sh, dir, info)
		return nil
	}
	pane, err := w.newPaneIn(sh, dir)
	if err != nil {
		return err
	}
	w.pushTabIn(pane, "", w.curSpaceKey())
	return nil
}

// activeProjectTargetAndDir resolves the target environment and concrete project
// directory for opening a new terminal or split alongside n.
func (w *Workspace) activeProjectTargetAndDir(n *PaneNode) (targetID, dir string) {
	isConcrete := func(d string) bool {
		d = strings.TrimSpace(d)
		return d != "" && d != "." && d != "~"
	}
	if n != nil && n.Leaf != nil && !isAuxiliaryLeaf(n.Leaf) {
		tID, d := w.leafTargetAndDir(n)
		if isConcrete(d) {
			return tID, d
		}
	}
	if at := w.ActiveTab(); at != nil {
		for _, l := range at.Leaves() {
			if l == nil || l.Leaf == nil || isAuxiliaryLeaf(l.Leaf) {
				continue
			}
			tID, d := w.leafTargetAndDir(l)
			if isConcrete(d) {
				return tID, d
			}
		}
	}
	if n != nil && n.Leaf != nil && !isUtilityLeaf(n.Leaf) {
		tID, d := w.leafTargetAndDir(n)
		if isConcrete(d) {
			return tID, d
		}
	}
	return w.focusedEnvAndCwd()
}

// addTabLike opens a tab in the focused pane's context within the current space.
func (w *Workspace) addTabLike(n *PaneNode) error {
	targetID, dir := w.activeProjectTargetAndDir(n)
	if strings.HasPrefix(targetID, "ssh:") {
		host := strings.TrimPrefix(targetID, "ssh:")
		var args []string
		if tp, ok := leafTerm(n); ok && tp.Sess != nil && tp.Sess.SSHHost == host {
			args = tp.Sess.SSHArgs
		}
		p, err := w.makeSSHPaneIn(host, args, dir)
		if err != nil {
			return err
		}
		w.pushTab(p, "ssh "+host)
		if at := w.ActiveTab(); at != nil && at.Focused != nil {
			at.Focused.TargetID = targetID
			at.Focused.DaemonCwd = dir
		}
		return nil
	}
	if strings.HasPrefix(targetID, "wsl:") {
		return w.addTab(targetID, dir)
	}
	sh := w.Shell
	if tp, ok := leafTerm(n); ok && tp.Sess != nil && tp.Sess.SSHHost == "" {
		if id := tp.Sess.ShellID(); id != "" {
			sh = id
		}
	}
	return w.addTab(sh, dir)
}

// leafTerm unwraps a pane node's termview leaf.
func leafTerm(n *PaneNode) (*termview.Pane, bool) {
	if n == nil {
		return nil, false
	}
	tp, ok := n.Leaf.(*termview.Pane)
	return tp, ok
}

// AddTabSSH opens a dedicated SSH tab: the pane's process is ssh
// itself — a raw terminal with no blocks and no input editor. The
// session ends when ssh exits; there is no local shell to fall back to.
func (w *Workspace) AddTabSSH(h sshconfig.Host) {
	initCwd := ""
	var foc *PaneNode
	if at := w.ActiveTab(); at != nil {
		foc = at.Focused
	}
	if tID, dir := w.activeProjectTargetAndDir(foc); tID == "ssh:"+h.Alias && dir != "" && dir != "." && dir != "~" {
		initCwd = dir
	}
	p, err := w.makeSSHPaneIn(h.Alias, nil, initCwd)
	if err != nil {
		return
	}
	w.pushTabIn(p, "ssh "+h.Alias, w.curSpaceKey())
	if at := w.ActiveTab(); at != nil && at.Focused != nil {
		at.Focused.TargetID = "ssh:" + h.Alias
		if initCwd != "" {
			at.Focused.DaemonCwd = initCwd
		}
	}
}

// ConnectSSH opens an SSH tab on a typed target: spec is the single
// ssh argument (user@host) and port an optional -p override.
func (w *Workspace) ConnectSSH(spec, port string) {
	var args []string
	if port != "" {
		args = []string{"-p", port}
	}
	p, err := w.makeSSHPane(spec, args)
	if err != nil {
		return
	}
	w.pushTabIn(p, "ssh "+spec, w.curSpaceKey())
}

// pool returns this workspace's shared SSH connection pool.
func (w *Workspace) pool() *sshconn.Pool {
	w.sshPoolMu.Do(func() { w.sshPool = sshconn.NewPool() })
	return w.sshPool
}

func sshBackendPending(b vfs.SSHBackend) bool {
	if b == nil {
		return false
	}
	if c, ok := b.(*sshconn.Client); ok {
		return c.Connecting()
	}
	select {
	case <-b.Ready():
		return false
	default:
		return true
	}
}

// sshFSFor returns an SSHFS backed by an active or connecting shared SSH
// connection (preferring existing, then the workspace pool), or nil if none
// is live for (host, args). Undialed clients are ignored so callers never
// receive a backend guaranteed to fail with "ssh: not connected".
func (w *Workspace) sshFSFor(host string, args []string, existing *vfs.SSHFS) *vfs.SSHFS {
	if existing != nil && existing.Backend != nil {
		if existing.Backend.Alive() || sshBackendPending(existing.Backend) {
			return existing
		}
	}
	if c := w.pool().Get(host, args); c != nil && (c.Alive() || c.Connecting()) {
		return vfs.NewSSHWithBackend(host, args, c)
	}
	if len(args) == 0 {
		if c := w.pool().GetByHost(host); c != nil && (c.Alive() || c.Connecting()) {
			return vfs.NewSSHWithBackend(c.Host, c.Args, c)
		}
	}
	return nil
}

// ensureConnectedSSHFS returns a live, ready filesystem for an SSH host,
// reusing an existing pooled connection, waiting for an in-flight dial,
// dialing a new shared connection if needed, or falling back to OpenSSH CLI
// when native Go SSH cannot handle host-specific config rules. Must be called
// off the UI thread.
func (w *Workspace) ensureConnectedSSHFS(ctx context.Context, host string) (vfs.FS, error) {
	if w.testSSHFSFn != nil {
		return w.testSSHFSFn(ctx, host)
	}
	host = strings.TrimSpace(host)
	if host == "" {
		return nil, fmt.Errorf("ssh: empty host")
	}
	if c := w.pool().GetByHost(host); c != nil {
		if c.Alive() {
			return vfs.NewSSHWithBackend(c.Host, c.Args, c), nil
		}
		if err := c.Dial(ctx, nil); err == nil && c.Alive() {
			return vfs.NewSSHWithBackend(c.Host, c.Args, c), nil
		}
	}
	c, reused := w.pool().Acquire(host, sshPath(), nil)
	err := c.Dial(ctx, nil)
	if err == nil && c.Alive() {
		return vfs.NewSSHWithBackend(c.Host, c.Args, c), nil
	}
	if !reused {
		_ = c.Close()
	}
	if errors.Is(err, sshconn.ErrAuthRequired) {
		return nil, err
	}
	// Fall back to OpenSSH CLI (BatchMode=yes) for configs relying on native
	// OpenSSH features (e.g., custom ProxyCommand / agent integrations).
	return vfs.NewSSH(host, sshPath()), nil
}

// pruneSSHClients closes any pooled SSH client no longer referenced by an open
// terminal pane, remote agent pane, daemon host, editor file, or pinned explorer tree.
func (w *Workspace) pruneSSHClients() {
	used := map[*sshconn.Client]bool{}
	usedHosts := map[string]bool{}
	markFS := func(fsys vfs.FS) {
		if sh, ok := fsys.(*vfs.SSHFS); ok && sh != nil {
			if c, ok := sh.Backend.(*sshconn.Client); ok && c != nil {
				used[c] = true
			}
		}
	}
	markEd := func(ep *editorpane.Pane) {
		if ep == nil {
			return
		}
		for i := 0; ; i++ {
			f := ep.FileAt(i)
			if f == nil {
				break
			}
			markFS(f.FS)
		}
	}
	for _, t := range w.Tabs {
		for _, n := range t.Leaves() {
			if tp, ok := n.Leaf.(*termview.Pane); ok && tp.Sess != nil && !tp.Sess.Exited() {
				markFS(tp.Sess.SSHFS)
			}
			if ap, ok := n.Leaf.(*AgentSessionPane); ok && strings.HasPrefix(ap.TargetID, "ssh:") {
				usedHosts[strings.TrimPrefix(ap.TargetID, "ssh:")] = true
			}
			if ep, ok := n.Leaf.(*editorpane.Pane); ok {
				markEd(ep)
			}
		}
	}
	if w.daemon != nil {
		w.daemon.mu.Lock()
		for h, cli := range w.daemon.remotes {
			if h != "" && h != "local" && cli != nil {
				usedHosts[h] = true
			}
		}
		w.daemon.mu.Unlock()
	}
	for _, d := range w.detached {
		if !d.docked && !d.exited {
			markEd(d.pane)
		}
	}
	if e := w.explorer; e != nil && !e.auto {
		markFS(e.fsys)
		if c, ok := e.sshBackend.(*sshconn.Client); ok && c != nil {
			used[c] = true
		}
	}
	w.pool().Prune(func(c *sshconn.Client) bool { return used[c] || usedHosts[c.Host] })
}

// makeSSHPane builds an SSH pane backed by a shared, multiplexed native Go SSH
// connection: the terminal PTY shell, file explorer, code editor, git panel,
// paste uploads and mux probes all share one authenticated connection — and
// splitting or opening another tab to the same host reuses it with no second
// password prompt.
func (w *Workspace) makeSSHPane(host string, args []string) (PaneContent, error) {
	return w.makeSSHPaneIn(host, args, "")
}

func (w *Workspace) makeSSHPaneIn(host string, args []string, initCwd string) (PaneContent, error) {
	client, reused := w.pool().Acquire(host, sshPath(), args)
	stream := sshconn.NewShellStream(client, 120, 32, !reused, func() {
		w.post(w.pruneSSHClients)
	})
	sess, err := session.NewStream(stream, 120, 32)
	if err != nil {
		_ = stream.Close()
		return nil, err
	}
	fsys := vfs.NewSSHWithBackend(host, args, client)
	sess.SSHHost = host
	sess.SSHArgs = append([]string(nil), args...)
	sess.SSHFS = fsys
	if d := strings.TrimSpace(initCwd); d != "" {
		sess.SetInitialCWD(d)
	}
	// Pasted files go to the remote's /tmp over the same shared SSH connection.
	sess.PasteDest = &session.PasteDest{
		FS:     fsys,
		Dir:    "/tmp",
		Show:   "/tmp",
		Upload: true,
		Async:  true,
	}
	p, err := termview.NewOn(sess, w.CurrentTheme())
	if err != nil {
		sess.Close()
		return nil, err
	}
	w.wireTerminalPane(p)
	go sshIntegrateIn(sess, sess.CWD(), initCwd, nil)
	return p, nil
}

// osc7Bootstrap installs a prompt hook on a remote bash/zsh so every
// prompt reports the cwd via OSC 7 — a leading space keeps it out of
// HISTCONTROL=ignorespace histories. GOTTA_SID marks the session's
// process tree for mux detection (a client inherits the marker).
func osc7Bootstrap(nonce string) string {
	return ` GOTTA_SID=` + nonce + `;export GOTTA_SID;` +
		`__g7(){ printf '\033]7;file://%s%s\033\\' "$HOSTNAME" "$PWD";};` +
		`precmd_functions+=(__g7);PROMPT_COMMAND="__g7${PROMPT_COMMAND:+;$PROMPT_COMMAND}"`
}

// sshIntegrate types the OSC 7 hook once the remote shell sits at a
// prompt — and not at all when it already reports (fish and vte-aware
// shells emit OSC 7 natively). Password and passphrase prompts end
// with ':' so the poll never types into them.
// seenCWD is the cwd at detection time — a new report means the
// remote already emits OSC 7 and typing is unnecessary. alive gates
// the poll: a nested ssh that died (timeout, auth fail, Ctrl+C) leaves
// the LOCAL shell's prompt on screen, which sshAtPrompt would mistake
// for the remote's and type bash into it — so callers pass a liveness
// probe (nil for dedicated ssh panes, sshUnder for inline).
func sshIntegrate(s *session.Session, seenCWD string, alive func() bool) {
	sshIntegrateIn(s, seenCWD, "", alive)
}

func sshCDCommand(initCwd string) string {
	d := strings.TrimSpace(initCwd)
	if d == "" || d == "~" {
		return ""
	}
	if strings.HasPrefix(d, "/") {
		return "cd -- '" + strings.ReplaceAll(d, "'", `'\''`) + "' 2>/dev/null;"
	}
	if strings.HasPrefix(d, "~/") {
		return `cd -- "$HOME/"'` + strings.ReplaceAll(strings.TrimPrefix(d, "~/"), "'", `'\''`) + "' 2>/dev/null;"
	}
	return ""
}

func sshIntegrateIn(s *session.Session, seenCWD, initCwd string, alive func() bool) {
	// Wait for shared SSH authentication to finish before starting the prompt
	// poll so typing a password or 2FA code never eats into the timeout.
	if s.SSHFS != nil && s.SSHFS.Backend != nil {
		<-s.SSHFS.Backend.Ready()
		if s.SSHFS.Backend.Err() != nil {
			return
		}
	}
	cdCmd := sshCDCommand(initCwd)
	for i := 0; i < 150; i++ {
		time.Sleep(300 * time.Millisecond)
		osc7Native := s.CWD() != seenCWD
		if s.Exited() || (osc7Native && cdCmd == "") || (alive != nil && !alive()) {
			return
		}
		if t := s.InitTerm(); t != nil && sshAtPrompt(t.Text()) {
			// Quiet injection: tty echo off around the bootstrap, then
			// erase the two lines it made — the echoed 'stty -echo'
			// and the fresh prompt — so only the MOTD and one clean
			// prompt remain.
			payload := cdCmd
			if !osc7Native {
				payload += osc7Bootstrap(s.Nonce())
			}
			s.SendInput([]byte(" stty -echo\r"))
			time.Sleep(350 * time.Millisecond)
			s.SendInput([]byte(payload + `;stty echo;printf '\033[2K\033[1A\033[2K\033[1A\033[2K\r'` + "\r"))
			return
		}
	}
}

// sshAtPrompt reports whether the remote's last line ends at a shell
// prompt rather than a login/password/auth prompt or program output.
func sshAtPrompt(text string) bool {
	lines := strings.Split(strings.TrimRight(text, "\n "), "\n")
	if len(lines) == 0 {
		return false
	}
	last := strings.TrimRight(lines[len(lines)-1], " ")
	if last == "" || len(last) > 200 {
		return false
	}
	switch r, _ := utf8.DecodeLastRuneInString(last); r {
	case '$', '#', '%', '>', '❯':
		return true
	}
	return false
}

// sshPath prefers Windows' native OpenSSH client: the first ssh.exe on
// PATH is often Git's MSYS build, which exits under ConPTY.
func sshPath() string {
	if root := os.Getenv("SystemRoot"); root != "" {
		if p := filepath.Join(root, "System32", "OpenSSH", "ssh.exe"); fileExists(p) {
			return p
		}
	}
	p, _ := exec.LookPath("ssh")
	return p
}

// NewTabWith returns a tab holding an existing pane content leaf
// (settings, and later the M4 editor leaves).
func NewTabWith(pc PaneContent) *Tab {
	leaf := &PaneNode{Leaf: pc}
	return &Tab{Root: leaf, Focused: leaf, bounds: map[*PaneNode]ui.Rect{}}
}

func (w *Workspace) addTab(sh, dir string) error {
	if pane, info, ok := w.newDaemonBackedLocalPane(sh, dir); ok {
		t := w.pushTabIn(pane, "", w.curSpaceKey())
		w.stampLocalDaemonLeaf(t, t.Focused, sh, dir, info)
		return nil
	}
	pane, err := w.newPaneIn(sh, dir)
	if err != nil {
		return err
	}
	w.pushTab(pane, "")
	return nil
}

// pushTab mounts pane in a new active tab, named rename when given.
func (w *Workspace) pushTab(pane PaneContent, rename string) {
	w.pushTabIn(pane, rename, w.curSpaceKey())
}

// pushTabIn mounts pane in a new active tab of one space. The strip
// follows the tab: a tab on another machine takes the strip to that
// machine's space, the way herdr-app lands you on the screen you opened.
func (w *Workspace) pushTabIn(pane PaneContent, rename, space string) *Tab {
	leaf := &PaneNode{Leaf: pane}
	t := &Tab{Root: leaf, Focused: leaf, Rename: rename, bounds: map[*PaneNode]ui.Rect{}, Space: space}
	t.Space = w.spaceForTab(t.Space, t)
	w.Tabs = append(w.Tabs, t)
	if _, isStruct := pane.(*AgentSessionPane); !isStruct {
		pane.OnExit(func() { w.post(func() { w.paneExited(t, pane) }) })
	}
	w.Activate(indexOfTab(w.Tabs, t))
	if !isUtilityLeaf(pane) {
		tID, dir := w.leafTargetAndDir(leaf)
		w.touchProject(tID, dir)
	}
	return t
}

func (w *Workspace) isWindowFocused() bool {
	if w == nil {
		return false
	}
	if w.winFocusedFn != nil {
		return w.winFocusedFn()
	}
	if w.Win != nil {
		return w.Win.IsFocused()
	}
	return true
}

func (w *Workspace) isPaneFocusedAndWindowFocused(p PaneContent) bool {
	if w == nil || p == nil || !w.isWindowFocused() {
		return false
	}
	at := w.ActiveTab()
	return at != nil && at.Focused != nil && at.Focused.Leaf == p
}

func (w *Workspace) isLeafFocusedAndWindowFocused(t *Tab, n *PaneNode) bool {
	if w == nil || t == nil || n == nil || !w.isWindowFocused() {
		return false
	}
	at := w.ActiveTab()
	return at != nil && at == t && at.Focused == n
}

// wireTerminalPane hooks a terminal pane into the workspace.
func (w *Workspace) wireTerminalPane(tp *termview.Pane) {
	tp.OnOpenLink = w.OpenLink
	tp.OnBlank = func(m *ui.Menu) { w.paneMenuFor(tp, m) }
	tp.OnSubmit = func(cmd string) { w.syncSubmit(tp, cmd) }
	tp.OnCopy = func(text string) {
		w.writeClip(text)
		w.say(i18n.T("gotta.copymode.copied"))
	}
	// A terminal answers the pointer itself, so the box around it never
	// sees a click: without these a click on a pane's terminal — a
	// herdr attach most of all — would leave the keyboard beside it.
	tp.OnFocusRequest = func() { w.focusPaneOf(tp) }
	tp.OnFocusSettled = func() { w.changed() }
	tp.SetWinFocused(w.isWindowFocused)
	s := tp.Sess
	if s != nil {
		s.SetOnNotify(func(title, body string, urgency int) {
			w.post(func() {
				nc := settings.Current().Values().Notifications
				if !nc.Enabled || !nc.OnCLIAgent {
					return
				}
				if w.isPaneFocusedAndWindowFocused(tp) {
					return
				}
				nt := strings.TrimSpace(title)
				if nt == "" {
					if tb, n := w.tabOfPane(tp); n != nil && strings.TrimSpace(n.DaemonLabel) != "" {
						nt = n.DaemonLabel
					} else if tb != nil && strings.TrimSpace(tb.Title()) != "" {
						nt = tb.Title()
					} else {
						nt = "Gotta"
					}
				}
				notify.Send(notify.Event{
					Kind:    notify.KindTerminal,
					Title:   nt,
					Body:    body,
					Urgency: urgency,
					Sound:   nc.Sound,
				})
			})
		})
	}
	if s.SSHHost != "" && s.PasteDest == nil {
		w.configureRemotePasteDest(s, s.SSHHost, "")
	}
	if s.SSHHost == "" && s.Bare() && !strings.HasPrefix(s.ShellID(), "wsl:") {
		go watchInlineSSH(tp)
	}
}

// paneMenuFor is one pane's context menu. A right-click is about the
// pane under the pointer: the menu acts on that pane, and the keyboard
// follows it — a split of "whichever pane was focused last" is a split
// of the wrong pane.
func (w *Workspace) paneMenuFor(p PaneContent, m *ui.Menu) {
	t, n := w.tabOfPane(p)
	if t == nil {
		w.blankPaneMenu(m)
		return
	}
	if i := indexOfTab(w.Tabs, t); i >= 0 && i != w.Active {
		w.Activate(i)
	}
	if n != nil {
		t.Focused = n
	}
	w.blankPaneMenu(m)
}

// nodeOfPane finds the leaf holding p in t's split tree.
func nodeOfPane(t *Tab, p PaneContent) *PaneNode {
	if t == nil || p == nil {
		return nil
	}
	for _, n := range t.Leaves() {
		if n.Leaf == p {
			return n
		}
	}
	return nil
}

// tabOfPane finds the tab and leaf holding a pane.
func (w *Workspace) tabOfPane(p PaneContent) (*Tab, *PaneNode) {
	for _, t := range w.Tabs {
		if n := nodeOfPane(t, p); n != nil {
			return t, n
		}
	}
	return nil, nil
}

// focusPaneOf moves the keyboard to the pane holding p. It deliberately
// does not repaint: the press that got here may be the start of a
// selection drag, and a rebuild now would end it where it began.
func (w *Workspace) focusPaneOf(p PaneContent) {
	t := w.ActiveTab()
	if t == nil || p == nil {
		return
	}
	for _, n := range t.Leaves() {
		if n.Leaf != p {
			continue
		}
		t.Focused = n
		return
	}
}

// newPaneIn makes a pane; the shell choice rides on w's pane factory,
// set by the caller (main passes shell.NewPaneFor).
func (w *Workspace) newPaneIn(sh, dir string) (PaneContent, error) {
	p, err := w.NewPane(sh, dir)
	if err != nil {
		return nil, err
	}
	if tp, ok := p.(*termview.Pane); ok {
		w.wireTerminalPane(tp)
	}
	return p, nil
}

// say puts a transient line on the window's footer. It is news, not a
// failure: srcErr stays until something clears it, a notice fades.
func (w *Workspace) say(text string) {
	w.notice, w.noticeAt = text, time.Now()
	w.changed()
}

// blankPaneMenu draws a pane's menu: the splits, the pane's own naming,
// and closing it.
func (w *Workspace) blankPaneMenu(m *ui.Menu) {
	t := w.ActiveTab()
	if t == nil {
		return
	}
	if n := t.Focused; n != nil {
		if ep, ok := n.Leaf.(*editorpane.Pane); ok {
			w.editorPaneMenu(m, t, n, ep)
			return
		}
	}
	w.localPaneSplitItems(m, t)
	w.splitEnvMenu(m, t, t.Focused)
	if tp := w.focusedTerm(); tp != nil {
		m.Separator()
		if m.Item(i18n.T("terminal.menu.reset_terminal")).Chosen() {
			tp.ResetInput()
		}
	}
	m.Separator()
	if m.Item(i18n.T("menu.synchronize_inputs")).Checked(w.syncInputs).Chosen() {
		w.syncInputs = !w.syncInputs
		w.changed()
	}
	m.Separator()
	if t.LeafCount() > 1 && t.Focused != nil {
		if m.Item(i18n.T("gotta.pane.separate_to_tab")).Chosen() {
			w.DetachPaneToTab(t.Focused)
		}
		m.Separator()
	}
	if m.Item(i18n.T("terminal.menu.close_pane")).Chosen() {
		w.closePaneAction(t)
	}
}

func (w *Workspace) localPaneSplitItems(m *ui.Menu, t *Tab) {
	if m.Item(i18n.T("terminal.menu.split_pane_right")).Chosen() {
		_ = t.Split(w, DirH, true)
	}
	if m.Item(i18n.T("terminal.menu.split_pane_down")).Chosen() {
		_ = t.Split(w, DirV, true)
	}
	if m.Item(i18n.T("terminal.menu.split_pane_left")).Chosen() {
		_ = t.Split(w, DirH, false)
	}
	if m.Item(i18n.T("terminal.menu.split_pane_up")).Chosen() {
		_ = t.Split(w, DirV, false)
	}
}

// editorPaneMenu builds the pane menu for a local code/diff editor leaf.
func (w *Workspace) editorPaneMenu(m *ui.Menu, t *Tab, n *PaneNode, ep *editorpane.Pane) {
	w.localPaneSplitItems(m, t)
	w.splitEnvMenu(m, t, n)
	m.Separator()
	if t.LeafCount() > 1 {
		if m.Item(i18n.T("gotta.pane.separate_to_tab")).Chosen() {
			w.DetachPaneToTab(n)
		}
	}
	if m.Item(i18n.T("gotta.editor.move_to_window")).Chosen() {
		w.DetachEditor(ep)
	}
	m.Separator()
	if m.Item(i18n.T("terminal.menu.close_pane")).Chosen() {
		w.requestClosePane(t, n)
	}
}

// syncSubmit broadcasts a submitted command to the tab's other terminal
// panes when Synchronize inputs is on; busy panes skip it on their own.
func (w *Workspace) syncSubmit(src *termview.Pane, cmd string) {
	if !w.syncInputs {
		return
	}
	if t := w.ActiveTab(); t != nil {
		for _, l := range t.Leaves() {
			if tp, ok := l.Leaf.(*termview.Pane); ok && tp != src {
				tp.Sess.Submit(cmd)
			}
		}
	}
}

func (w *Workspace) rememberSpaceTab(t *Tab) {
	if t == nil {
		return
	}
	if w.spaceLastTab == nil {
		w.spaceLastTab = map[string]*Tab{}
	}
	w.spaceLastTab[w.tabSpace(t)] = t
}

func (w *Workspace) forgetSpaceTab(t *Tab) {
	if t == nil || len(w.spaceLastTab) == 0 {
		return
	}
	for k, v := range w.spaceLastTab {
		if v == t {
			delete(w.spaceLastTab, k)
		}
	}
}

// indexOfTab returns t's index in ts, or -1.
func indexOfTab(ts []*Tab, t *Tab) int {
	return indexOf(ts, t)
}

// Activate brings tab i to the front (clamped). The strip shows one
// space, so a tab of another space takes the strip with it: an active
// tab outside the strip's space would draw its panes under another
// space's tabs.
func (w *Workspace) Activate(i int) {
	if len(w.Tabs) == 0 {
		return
	}
	if i < 0 {
		i = 0
	}
	if i >= len(w.Tabs) {
		i = len(w.Tabs) - 1
	}
	if sp := w.tabSpace(w.Tabs[i]); sp != w.curSpaceKey() {
		w.space = sp
		w.tabScroll = 0
	}
	w.Active = i
	w.Tabs[i].Unread = false
	w.materializeLazyTab(w.Tabs[i])
	for _, n := range w.Tabs[i].Leaves() {
		if ap, ok := n.Leaf.(*AgentSessionPane); ok {
			ap.touchActivity()
		}
	}
	w.rememberSpaceTab(w.Tabs[i])
	w.recordNavVisit(w.Tabs[i])
	w.markStateDirty()
	w.changed()
}

// ActivateDelta moves the selection n tabs over within the current space (no wrap).
func (w *Workspace) ActivateDelta(n int) {
	vis := w.spaceTabs(w.curSpaceKey())
	if len(vis) == 0 {
		return
	}
	pos := -1
	for k, idx := range vis {
		if idx == w.Active {
			pos = k
			break
		}
	}
	if pos < 0 {
		w.Activate(vis[0])
		return
	}
	next := pos + n
	if next < 0 {
		next = 0
	}
	if next >= len(vis) {
		next = len(vis) - 1
	}
	w.Activate(vis[next])
}

// ActivateLast selects the last tab of the current space.
func (w *Workspace) ActivateLast() {
	if vis := w.spaceTabs(w.curSpaceKey()); len(vis) > 0 {
		w.Activate(vis[len(vis)-1])
	}
}

// CloseSources closes pooled SSH clients, LSP servers, and Loopback MCP hub when the window closes.
func (w *Workspace) CloseSources() {
	w.stopIdleSleepTicker()
	w.closeLSPManager()
	if w.voice != nil {
		w.voice.Close()
	}
	if w.perf != nil {
		w.perf.close()
	}
	w.daemon.closeProbes()
	w.pool().CloseAll()
	w.mcpMu.Lock()
	hub := w.mcpHub
	w.mcpMu.Unlock()
	if hub != nil {
		_ = hub.Close()
	}
	w.gwMu.Lock()
	if w.gwRetryStop != nil {
		close(w.gwRetryStop)
		w.gwRetryStop = nil
	}
	gw := w.gwSrv
	w.gwSrv = nil
	w.gwMu.Unlock()
	if gw != nil {
		_ = gw.Stop()
	}
}

func (w *Workspace) ensureMCPStore() *mcphub.Store {
	w.mcpMu.Lock()
	defer w.mcpMu.Unlock()
	return w.ensureMCPStoreLocked()
}

func (w *Workspace) ensureMCPStoreLocked() *mcphub.Store {
	if w.mcpStore == nil {
		w.mcpStore = mcphub.NewStore("")
	}
	return w.mcpStore
}

func (w *Workspace) ensureMCPHub() *mcphub.Server {
	w.mcpMu.Lock()
	defer w.mcpMu.Unlock()
	return w.ensureMCPHubLocked()
}

func (w *Workspace) ensureMCPHubLocked() *mcphub.Server {
	if w.mcpHub == nil {
		srv := mcphub.NewServer(w.ensureMCPStoreLocked())
		_ = srv.Start()
		w.mcpHub = srv
	}
	return w.mcpHub
}

// sessionMCPConfig resolves external MCP servers and Claude config file path
// for one structured agent session.
func (w *Workspace) sessionMCPConfig(agentID, targetID, cwd string) (mcpServers []map[string]any, claudeCfg string, extraEnv []string) {
	w.mcpMu.Lock()
	srv := w.mcpHub
	if srv == nil {
		srv = mcphub.NewServer(w.ensureMCPStoreLocked())
	}
	w.mcpMu.Unlock()

	raw := srv.ACPMCPServersForWithHub(agentID, cwd, false)
	if targetID == "local" {
		mcpServers = raw
		if cfg, err := srv.WriteClaudeMCPConfigForWithHub(agentID, cwd, false); err == nil {
			claudeCfg = cfg
		}
		return mcpServers, claudeCfg, nil
	}
	// Remote SSH/WSL agents cannot reach Windows 127.0.0.1 MCP servers directly;
	// forward only non-local enabled HTTP MCP servers.
	for _, entry := range raw {
		uStr, _ := entry["url"].(string)
		if strings.Contains(uStr, "127.0.0.1") || strings.Contains(uStr, "localhost") {
			continue
		}
		mcpServers = append(mcpServers, entry)
	}
	return mcpServers, "", nil
}

// CloseTab closes tab i's panes and removes it.
func (w *Workspace) CloseTab(i int) {
	if i < 0 || i >= len(w.Tabs) {
		return
	}
	t := w.Tabs[i]
	st := TabState{Rename: t.Rename, Color: t.Color, Pinned: t.Pinned, Space: t.Space, Root: packNode(t.Root)}
	if ownSp, ok := w.findOwnSpace(w.tabSpace(t)); ok {
		st.SpaceName, st.SpaceColor = ownSp.Name, ownSp.Color
	}
	leaves := t.Leaves()
	allDetachOnly := len(leaves) > 0
	for _, l := range leaves {
		if !l.detachOnly {
			allDetachOnly = false
			break
		}
	}
	if st.Root != nil && !allDetachOnly {
		w.closed = append(w.closed, st)
		if len(w.closed) > 10 {
			w.closed = w.closed[1:]
		}
	}
	w.forgetSpaceTab(t)
	for _, l := range leaves {
		if !l.detachOnly {
			w.killDaemonLeaf(l)
		}
		l.detachOnly = false
		l.Leaf.Close()
	}
	defer w.pruneSSHClients()
	w.Tabs = append(w.Tabs[:i], w.Tabs[i+1:]...)
	w.markStateDirty()
	sp := w.tabSpace(t)
	switch {
	case len(w.Tabs) == 0:
		w.Active = -1
		if w.shouldCloseOnEmpty(sp) && w.OnLastTabClosed != nil {
			w.OnLastTabClosed()
		}
	case w.Active > i:
		w.Active--
	case w.Active == i:
		// The strip shows one space: the next tab of that space comes
		// up, and a space left empty shows its empty page.
		w.Active = -1
		for d := 0; d < len(w.Tabs); d++ {
			if lo := i - d; lo >= 0 && lo < len(w.Tabs) && w.tabSpace(w.Tabs[lo]) == sp {
				w.Active = lo
				break
			}
			if hi := i + d; hi >= 0 && hi < len(w.Tabs) && w.tabSpace(w.Tabs[hi]) == sp {
				w.Active = hi
				break
			}
		}
	}
	if len(w.Tabs) > 0 {
		wasCur := w.space == sp || (sp == spaceKey("", localSpaceID) && w.space == "")
		empty := len(w.spaceTabs(sp)) == 0
		if empty {
			w.pruneOwnSpace(sp)
		}
		if w.Active == -1 || (wasCur && empty) || w.spaceOf(w.space) == nil {
			if next := w.nextSpaceWithTabs(sp, i); next != "" {
				w.useSpace(next)
				return
			}
		}
	}
	w.changed()
}

// shouldCloseOnEmpty reports whether losing the last tab in closedSpace should
// close the window. While other workspaces remain in the window, emptying one
// workspace only shows its empty page instead of exiting the app.
func (w *Workspace) shouldCloseOnEmpty(closedSpace string) bool {
	if len(w.Tabs) > 0 {
		return false
	}
	if closedSpace != "" && closedSpace != spaceKey("", localSpaceID) {
		return false
	}
	return len(w.allSpaces()) <= 1
}

// CloseOtherTabs closes every tab of i's space but i: the strip shows
// one space, and "other" means the others the user can see.
func (w *Workspace) CloseOtherTabs(i int) {
	if i < 0 || i >= len(w.Tabs) {
		return
	}
	sp := w.tabSpace(w.Tabs[i])
	for j := len(w.Tabs) - 1; j >= 0; j-- {
		if j != i && w.tabSpace(w.Tabs[j]) == sp {
			w.CloseTab(j)
		}
	}
}

// CloseTabsRight closes the tabs of i's space to the right of i.
func (w *Workspace) CloseTabsRight(i int) {
	if i < 0 || i >= len(w.Tabs) {
		return
	}
	sp := w.tabSpace(w.Tabs[i])
	for j := len(w.Tabs) - 1; j > i; j-- {
		if w.tabSpace(w.Tabs[j]) == sp {
			w.CloseTab(j)
		}
	}
}

// PinTab marks tab i pinned and moves it into the pinned prefix (Warp:
// pinned tabs sit leftmost and collapse to an icon).
func (w *Workspace) PinTab(i int) {
	if i < 0 || i >= len(w.Tabs) || w.Tabs[i].Pinned {
		return
	}
	t := w.Tabs[i]
	t.Pinned = true
	w.Tabs = append(w.Tabs[:i], w.Tabs[i+1:]...)
	w.markStateDirty()
	ins := 0
	for ins < len(w.Tabs) && w.Tabs[ins].Pinned {
		ins++
	}
	w.Tabs = slices.Insert(w.Tabs, ins, t)
	w.Activate(indexOf(w.Tabs, t))
}

// UnpinTab clears the pin; the tab keeps its position.
func (w *Workspace) UnpinTab(i int) {
	if i < 0 || i >= len(w.Tabs) {
		return
	}
	w.Tabs[i].Pinned = false
	w.changed()
}

// TogglePinTab pins or unpins tab i.
func (w *Workspace) TogglePinTab(i int) {
	if i < 0 || i >= len(w.Tabs) {
		return
	}
	if w.Tabs[i].Pinned {
		w.UnpinTab(i)
		return
	}
	w.PinTab(i)
}

// MarkTabUnread sets the unread indicator on tab i unless it is currently active.
func (w *Workspace) MarkTabUnread(i int) {
	if i < 0 || i >= len(w.Tabs) || w.Tabs[i] == nil {
		return
	}
	w.Tabs[i].Unread = true
	w.changed()
}

// ToggleTabUnread toggles the unread indicator on tab i.
func (w *Workspace) ToggleTabUnread(i int) {
	if i < 0 || i >= len(w.Tabs) || w.Tabs[i] == nil {
		return
	}
	w.Tabs[i].Unread = !w.Tabs[i].Unread
	w.changed()
}

// ToggleActivityMode flips the sidebar between Project Tree and Rex Activity Mode.
func (w *Workspace) ToggleActivityMode() {
	var next bool
	settings.Current().Set(func(v *settings.Values) {
		v.SidebarActivityMode = !v.SidebarActivityMode
		next = v.SidebarActivityMode
	})
	if next && !w.explorerOpen {
		w.explorerOpen = true
	}
	w.changed()
}

// ToggleActivityGroup flips Activity Mode grouping between "priority" and "session".
func (w *Workspace) ToggleActivityGroup() {
	settings.Current().Set(func(v *settings.Values) {
		if strings.EqualFold(strings.TrimSpace(v.SidebarActivityGroup), "session") {
			v.SidebarActivityGroup = "priority"
		} else {
			v.SidebarActivityGroup = "session"
		}
	})
	w.changed()
}

// ResizeFocusedPane adjusts the nearest ancestor split matching dir (DirH or DirV)
// by deltaRatio (e.g. ±0.05), clamped to [0.15, 0.85] (15%..85%).
func (w *Workspace) ResizeFocusedPane(dir int, deltaRatio float32) bool {
	t := w.ActiveTab()
	if t == nil || t.Focused == nil {
		return false
	}
	cur := t.Focused
	for {
		parent, _ := t.parentOf(cur)
		if parent == nil {
			return false
		}
		if parent.Dir == dir {
			pct := parent.Percent
			if pct <= 0 {
				pct = 50
			}
			pct += deltaRatio * 100
			if pct < 15 {
				pct = 15
			}
			if pct > 85 {
				pct = 85
			}
			if pct != parent.Percent {
				parent.Percent = pct
				w.markStateDirty()
				w.changed()
				return true
			}
			return false
		}
		cur = parent
	}
}

// StopFocusedSession stops the currently focused leaf session (StopSession hook,
// structured agent Cancel, or Ctrl+C to a terminal pane).
func (w *Workspace) StopFocusedSession() {
	t := w.ActiveTab()
	if t == nil || t.Focused == nil {
		return
	}
	w.stopLeafSession(t.Focused)
}

func (w *Workspace) stopLeafSession(n *PaneNode) {
	if n == nil || n.Leaf == nil {
		return
	}
	if stopper, ok := n.Leaf.(interface{ StopSession() }); ok {
		stopper.StopSession()
		return
	}
	if ap, ok := n.Leaf.(*AgentSessionPane); ok && ap != nil && ap.Sess != nil {
		_ = ap.Sess.Cancel()
		w.changed()
		return
	}
	if tp, ok := n.Leaf.(*termview.Pane); ok && tp != nil && tp.Sess != nil {
		tp.Sess.SendInput([]byte{0x03})
		return
	}
}

func sliceForkEntries(entries []agentproto.Entry, upToEntryID string) (prior []agentproto.Entry, turnID string) {
	if len(entries) == 0 {
		return nil, ""
	}
	limit := len(entries)
	if upToEntryID != "" {
		for i, e := range entries {
			if e.ID == upToEntryID {
				limit = i + 1
				turnID = strings.TrimSpace(e.TurnID)
				break
			}
		}
	}
	prior = make([]agentproto.Entry, limit)
	copy(prior, entries[:limit])
	if turnID == "" {
		for i := limit - 1; i >= 0; i-- {
			if tid := strings.TrimSpace(prior[i].TurnID); tid != "" {
				turnID = tid
				break
			}
		}
	}
	return prior, turnID
}

// ForkAgentSession builds fork context from src up to upToEntryID and launches
// a new structured agent session tab with ParentSessionID, PriorEntries, and
// native Fork turn preservation when supported so forked chats never open blank.
func (w *Workspace) ForkAgentSession(src *AgentSessionPane, upToEntryID string) {
	if src == nil || src.Sess == nil {
		return
	}
	snap := src.Sess.Snapshot()
	priorEntries, turnID := sliceForkEntries(snap.Entries, upToEntryID)
	forkCtx := src.Sess.BuildForkContext(upToEntryID)
	label := strings.TrimSpace(src.CustomLabel)
	if label == "" {
		label = src.AgentID
	}
	if label != "" {
		label += " (fork)"
	}
	req := LaunchAgentRequest{
		TargetID:        src.TargetID,
		AgentID:         src.AgentID,
		BinaryPath:      src.BinPath,
		Cwd:             src.CwdDir,
		Label:           label,
		Model:           snap.Usage.Model,
		ThinkingLevel:   snap.ThinkingLevel,
		ParentSessionID: snap.SessionID,
		PriorEntries:    priorEntries,
		HandoffContext:  forkCtx,
		HandoffNotice:   i18n.T("gotta.agent.fork"),
		DraftPrompt:     "",
		Placement:       "tab",
	}
	launch := func(r LaunchAgentRequest) {
		if w.forkAgentHook != nil {
			w.forkAgentHook(r)
			return
		}
		w.LaunchStructuredAgent(r)
	}
	if snap.Capabilities.Fork {
		sess := src.Sess
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			forkedID, err := sess.Fork(ctx, turnID)
			cancel()
			w.post(func() {
				r := req
				if err == nil && strings.TrimSpace(forkedID) != "" {
					r.ResumeSessionID = strings.TrimSpace(forkedID)
					r.HandoffContext = ""
				}
				launch(r)
			})
		}()
		return
	}
	launch(req)
}

// stripInlineBackticks removes markdown inline backtick delimiters from
// single-line summaries, status messages, and previews.
func stripInlineBackticks(s string) string {
	if !strings.ContainsRune(s, '`') {
		return s
	}
	return strings.ReplaceAll(s, "`", "")
}

// ReopenClosedSession rebuilds the most recently closed tab (Warp's
// Reopen Closed Session).
func (w *Workspace) ReopenClosedSession() {
	if len(w.closed) == 0 {
		return
	}
	ts := w.closed[len(w.closed)-1]
	w.closed = w.closed[:len(w.closed)-1]
	root, err := w.rebuild(ts.Root)
	if err != nil {
		return
	}
	sp := ts.Space
	if sp != "" && w.spaceOf(sp) == nil {
		if _, id := splitSpaceKey(sp); id != "" && id != localSpaceID && ts.SpaceName != "" {
			w.addOwnSpaceSaved("", id, ts.SpaceName, ts.SpaceColor)
			sp = spaceKey("", id)
		} else {
			sp = spaceKey("", localSpaceID)
		}
	}
	t := &Tab{Rename: ts.Rename, Color: ts.Color, Space: sp, Root: root, Focused: firstLeaf(root), bounds: map[*PaneNode]ui.Rect{}}
	w.wireExit(t, root)
	w.Tabs = append(w.Tabs, t)
	if ts.Pinned {
		w.PinTab(len(w.Tabs) - 1)
	}
	w.Activate(indexOf(w.Tabs, t))
}

// writeClip copies text through the window's clipboard service.
func (w *Workspace) writeClip(s string) {
	w.workMu.Lock()
	svc := w.svc
	w.workMu.Unlock()
	svc.WriteClipboard(s) // nil-safe on a zero Services
}

// MoveTab moves the tab at i to position j.
func (w *Workspace) MoveTab(i, j int) {
	if i < 0 || i >= len(w.Tabs) {
		return
	}
	if j < 0 {
		j = 0
	}
	if j > len(w.Tabs)-1 {
		j = len(w.Tabs) - 1
	}
	if i == j {
		return
	}
	t := w.Tabs[i]
	w.Tabs = append(w.Tabs[:i], w.Tabs[i+1:]...)
	w.markStateDirty()
	w.Tabs = append(w.Tabs[:j], append([]*Tab{t}, w.Tabs[j:]...)...)
	w.Activate(indexOf(w.Tabs, t))
}

// MoveActive moves the active tab left (-1) or right (1) within the current space.
func (w *Workspace) MoveActive(d int) {
	vis := w.spaceTabs(w.curSpaceKey())
	pos := -1
	for k, idx := range vis {
		if idx == w.Active {
			pos = k
			break
		}
	}
	if pos < 0 {
		return
	}
	target := pos + d
	if target < 0 || target >= len(vis) {
		return
	}
	if w.Tabs[vis[target]].Pinned != w.Tabs[w.Active].Pinned {
		return
	}
	w.MoveTab(w.Active, vis[target])
}

func indexOf(ts []*Tab, t *Tab) int {
	for i, x := range ts {
		if x == t {
			return i
		}
	}
	return -1
}

// runningCommands counts the tab's running commands: a pane's blocks,
// and for a plain-terminal pane its shell's live child processes — a
// bare pane reports no blocks, so the count would otherwise always
// read zero and the close/quit confirmations would never fire.
func (t *Tab) runningCommands() int {
	n := 0
	for _, l := range t.Leaves() {
		c := 0
		if rc, ok := l.Leaf.(interface{ RunningCommands() int }); ok {
			c = rc.RunningCommands()
		}
		if c == 0 {
			if tp, ok := l.Leaf.(*termview.Pane); ok && commandRunning(tp) {
				c = 1
			}
		}
		n += c
	}
	return n
}

// Leaves returns the tree's leaf nodes in order.
func (t *Tab) Leaves() []*PaneNode {
	var out []*PaneNode
	var walk func(n *PaneNode)
	walk = func(n *PaneNode) {
		if n == nil {
			return
		}
		if n.Leaf != nil {
			out = append(out, n)
			return
		}
		walk(n.Ch[0])
		walk(n.Ch[1])
	}
	walk(t.Root)
	return out
}

// LeafCount is the tab's pane count.
func (t *Tab) LeafCount() int { return len(t.Leaves()) }

// Title is the tab's shown title: the rename, else the focused pane's.
// A shell names its tab after the working directory, and a full path in
// the strip says nothing its prompt does not: the last segment is the
// name a person reads.
func (t *Tab) Title() string {
	if t.Rename != "" {
		if !t.named && t.Focused != nil {
			if ap, ok := t.Focused.Leaf.(*AgentSessionPane); ok && ap != nil && isGenericAgentLabel(t.Rename, ap.AgentID, ap.agentDisplayName()) {
				if title := strings.TrimSpace(ap.Title()); title != "" {
					return title
				}
			}
		}
		return t.Rename
	}
	if t.Focused != nil {
		if ap, ok := t.Focused.Leaf.(*AgentSessionPane); ok && ap != nil {
			return strings.TrimSpace(ap.Title())
		}
		return tabTitle(t.Focused.paneLabel())
	}
	return ""
}

// tabTitle shortens a path-like title to its last segment:
// "C:\work\gotta" and "/home/dev/gotta" are both "gotta". A title with
// a space is a command's own ("vim notes.md"), not a path, and is left
// alone; a drive or a root has no last segment to take.
func tabTitle(title string) string {
	if title == "" || strings.ContainsAny(title, " \t") || !strings.ContainsAny(title, `/\`) {
		return title
	}
	trimmed := strings.TrimRight(title, `/\`)
	if trimmed == "" {
		return title
	}
	if i := strings.LastIndexAny(trimmed, `/\`); i >= 0 {
		return trimmed[i+1:]
	}
	return title
}

// paneLabel is the pane's shown label: its content's own title.
func (n *PaneNode) paneLabel() string {
	if n != nil && n.Leaf != nil {
		return n.Leaf.Title()
	}
	return ""
}

// editingTab returns the tab currently editing its title, if any.
func (w *Workspace) editingTab() *Tab {
	for _, t := range w.Tabs {
		if t.editing {
			return t
		}
	}
	return nil
}

// focusCaptured reports whether a modal dialog, overlay, context menu,
// or non-pane text input currently owns keyboard focus, so the active
// terminal pane must not steal focus back on View.
func (w *Workspace) focusCaptured() bool {
	for _, t := range w.Tabs {
		for _, n := range t.Leaves() {
			if n.menuOpen {
				return true
			}
		}
	}
	return w.paletteOpen ||
		w.settingsOpen ||
		w.editingTab() != nil ||
		w.sideInputFocused ||
		(w.explorer != nil && w.explorer.rename != nil) ||
		(w.git != nil && w.git.pickOpen) ||
		(w.ask != nil && w.ask.open) ||
		(w.sshAsk != nil && w.sshAsk.open) ||
		(w.sshAuthAsk != nil && w.sshAuthAsk.open) ||
		(w.askText != nil && w.askText.open) ||
		(w.agentAsk != nil && w.agentAsk.open) ||
		(w.remAsk != nil && w.remAsk.open)
}

// editTabName puts the tab strip's editor on the tab's name. A client
// tab names itself after its mode and machine, and that is not a name to
// edit: the field starts empty there, so what a person types is the
// whole name and clearing it hands the title back.
func (w *Workspace) editTabName(t *Tab) {
	if t == nil {
		return
	}
	for _, other := range w.Tabs {
		if other != t && other.editing {
			other.editing = false
			other.editFocus = false
		}
	}
	if idx := indexOfTab(w.Tabs, t); idx >= 0 && (idx != w.Active || w.tabSpace(t) != w.curSpaceKey()) {
		w.Activate(idx)
	}
	w.explorerOpen = true
	w.sideView = sideOutline
	w.explorerFor().frac = 1
	t.editing = true
	t.editFocus = true
	if t.Rename != "" {
		t.editBuf = t.Rename
	} else {
		t.editBuf = t.Title()
	}
	t.editOrig = t.editBuf
	w.changed()
}

// commitTabName applies the inline tab rename buffer and closes edit mode.
func (w *Workspace) commitTabName(t *Tab) {
	if t == nil {
		return
	}
	t.editing = false
	t.editFocus = false
	if t.editBuf == t.editOrig && t.Rename == "" && !t.named {
		w.changed()
		return
	}
	v := strings.TrimSpace(t.editBuf)
	t.Rename = v
	w.markStateDirty()
	t.named = v != ""
	w.changed()
}

// cancelTabName discards any inline tab rename edits and exits edit mode.
func (w *Workspace) cancelTabName(t *Tab) {
	if t == nil {
		return
	}
	t.editing = false
	t.editFocus = false
	w.changed()
}

// resetTabName drops a hand-given name: the tab goes back to naming
// itself — a client tab after its mode and machine, a local one after
// its focused pane.
func (w *Workspace) resetTabName(t *Tab) {
	if t == nil {
		return
	}
	t.Rename, t.named = "", false
	w.changed()
}

// FocusedCWD is the focused pane's directory, for new tabs/splits.
func (t *Tab) FocusedCWD() string {
	if t.Focused != nil && t.Focused.Leaf != nil {
		return t.Focused.Leaf.CWD()
	}
	return ""
}

// Split turns the focused leaf into a split on the given side
// (second=true is "right"/"down") with a new pane that inherits it:
// an SSH pane splits into another session to the same host, a shell
// pane into the same shell at its working directory, anything else
// into the default shell. The new pane gets focus.
//
// splitPane splits the focused pane of t if t is non-nil.
func (w *Workspace) splitPane(t *Tab, dir int, second bool) {
	if t == nil {
		return
	}
	_ = t.Split(w, dir, second)
}

// Split opens a new pane in t alongside t.Focused, matching the focused
// pane's environment (local shell, WSL distro, or shared SSH host).
func (t *Tab) Split(w *Workspace, dir int, second bool) error {
	if t.Focused == nil || t.Focused.Leaf == nil {
		return nil
	}
	var pane PaneContent
	var daemonPaneID, daemonLabel, daemonCwd string
	var usedDaemon bool
	var err error
	var targetID, cwd string
	makeLocal := func(sh, dirPath string) (PaneContent, error) {
		if dp, info, ok := w.newDaemonBackedLocalPane(sh, dirPath); ok {
			usedDaemon = true
			if info != nil {
				daemonPaneID = info.ID
				daemonLabel = info.Label
				daemonCwd = info.Cwd
			}
			return dp, nil
		}
		return w.newPaneIn(sh, dirPath)
	}
	switch leaf := t.Focused.Leaf.(type) {
	case *termview.Pane:
		if leaf.Sess.SSHHost != "" {
			targetID = "ssh:" + leaf.Sess.SSHHost
			cwd = strings.TrimSpace(leaf.CWD())
			if cwd == "" || cwd == "~" || cwd == "." {
				if pTarget, pDir := w.activeProjectTargetAndDir(t.Focused); pTarget == targetID && pDir != "" {
					cwd = pDir
				}
			}
			pane, err = w.makeSSHPaneIn(leaf.Sess.SSHHost, leaf.Sess.SSHArgs, cwd)
		} else {
			sh := w.Shell
			if id := leaf.Sess.ShellID(); id != "" {
				sh = id
			} else if strings.HasPrefix(t.Focused.TargetID, "wsl:") {
				sh = t.Focused.TargetID
			}
			targetID = "local"
			if strings.HasPrefix(sh, "wsl:") {
				targetID = sh
			}
			cwd = strings.TrimSpace(t.FocusedCWD())
			if cwd == "" || cwd == "~" || cwd == "." {
				if _, pDir := w.activeProjectTargetAndDir(t.Focused); pDir != "" {
					cwd = pDir
				}
			}
			pane, err = makeLocal(sh, cwd)
		}
	case *AgentSessionPane:
		targetID = strings.TrimSpace(leaf.TargetID)
		cwd = strings.TrimSpace(leaf.CWD())
		if cwd == "" || cwd == "~" || cwd == "." {
			if pTarget, pDir := w.activeProjectTargetAndDir(t.Focused); pDir != "" && (targetID == "" || pTarget == targetID) {
				if targetID == "" {
					targetID = pTarget
				}
				cwd = pDir
			}
		}
		switch {
		case strings.HasPrefix(targetID, "ssh:"):
			pane, err = w.makeSSHPaneIn(strings.TrimPrefix(targetID, "ssh:"), nil, cwd)
		case strings.HasPrefix(targetID, "wsl:"):
			pane, err = makeLocal(targetID, cwd)
		default:
			pane, err = makeLocal(w.Shell, cwd)
		}
	default:
		targetID, cwd = w.activeProjectTargetAndDir(t.Focused)
		switch {
		case strings.HasPrefix(targetID, "ssh:"):
			pane, err = w.makeSSHPaneIn(strings.TrimPrefix(targetID, "ssh:"), nil, cwd)
		case strings.HasPrefix(targetID, "wsl:"):
			pane, err = makeLocal(targetID, cwd)
		default:
			if strings.HasPrefix(cwd, "/") && !strings.HasPrefix(cwd, "//wsl") {
				cwd = ""
			}
			pane, err = makeLocal(w.Shell, cwd)
		}
	}
	if err != nil {
		w.say(err.Error())
		return err
	}
	w.insertLeafBeside(t, t.Focused, dir, second, pane)
	if t.Focused != nil {
		if usedDaemon {
			t.Focused.DaemonHost = "local"
			t.Focused.DaemonPaneID = daemonPaneID
			t.Focused.DaemonLabel = daemonLabel
		}
		if targetID != "" {
			t.Focused.TargetID = targetID
		}
		if daemonCwd != "" {
			t.Focused.DaemonCwd = daemonCwd
		} else if cwd != "" {
			t.Focused.DaemonCwd = cwd
		}
	}
	if usedDaemon {
		w.markStateDirty()
		w.refreshDaemonHost("local")
	}
	return nil
}

// splitTerminalForPane focuses the leaf hosting content and splits its tab
// horizontally with a matching shell terminal.
func (w *Workspace) splitTerminalForPane(content PaneContent, dir int) {
	if w == nil || content == nil {
		return
	}
	for _, tb := range w.Tabs {
		if tb == nil {
			continue
		}
		for _, n := range tb.Leaves() {
			if n.Leaf == content {
				tb.Focused = n
				_ = tb.Split(w, dir, true)
				return
			}
		}
	}
}

const (
	rightFiles = 0
	rightGit   = 1
	rightPerf  = 2
)

// ToggleRightDrawer opens or collapses the right inspector drawer (Files | Git | Perf | State | Info).
func (w *Workspace) ToggleRightDrawer() {
	w.rightOpen = !w.rightOpen
	if !w.rightOpen && w.perf != nil {
		w.perf.stopTimer()
	}
	w.changed()
}

// OpenFilesDrawer opens the right inspector drawer on the Files tab.
func (w *Workspace) OpenFilesDrawer() {
	w.rightPage = rightFiles
	w.rightOpen = true
	w.changed()
}

// OpenGitDrawer opens the right inspector drawer on the Git tab.
func (w *Workspace) OpenGitDrawer() {
	w.rightPage = rightGit
	w.rightOpen = true
	w.changed()
}

// OpenPerfDrawer opens the right inspector drawer on the Performance tab.
func (w *Workspace) OpenPerfDrawer() {
	w.rightPage = rightPerf
	w.rightOpen = true
	if p := w.perfPanelFor(); p != nil {
		p.triggerNow()
	}
	w.changed()
}

// TogglePerf shows the right inspector drawer on the Performance tab (Alt+3),
// hiding it when already open on Performance.
func (w *Workspace) TogglePerf() {
	if w.rightOpen && w.rightPage == rightPerf {
		w.rightOpen = false
		if w.perf != nil {
			w.perf.stopTimer()
		}
	} else {
		w.rightPage = rightPerf
		w.rightOpen = true
		if p := w.perfPanelFor(); p != nil {
			p.triggerNow()
		}
	}
	w.changed()
}

// ToggleExplorer shows the right inspector drawer on the Files tab (Alt+1),
// hiding it when already open on Files.
func (w *Workspace) ToggleExplorer() {
	if w.rightOpen && w.rightPage == rightFiles {
		w.rightOpen = false
	} else {
		w.rightPage = rightFiles
		w.rightOpen = true
	}
	w.changed()
}

// ClosePane closes a leaf and collapses the tree; the last leaf closes
// the tab.
func (t *Tab) ClosePane(w *Workspace, n *PaneNode) {
	if n == nil || n.Leaf == nil {
		return
	}
	if n == t.Root {
		w.CloseTab(indexOf(w.Tabs, t))
		return
	}
	if !n.detachOnly {
		w.killDaemonLeaf(n)
	}
	n.detachOnly = false
	n.Leaf.Close()
	parent, which := t.parentOf(n)
	if parent != nil {
		sib := parent.Ch[1-which]
		*parent = *sib
		w.swapNodeMeta(parent, sib)
		if t.Focused == n {
			t.Focused = firstLeaf(parent)
		} else if t.Focused == sib {
			// The focused sibling's node object is orphaned by the
			// collapse; its content lives in the parent now.
			t.Focused = parent
		}
	}
	t.Maxed = false
	w.markStateDirty()
	w.changed()
}

// MovePaneTo detaches src from the tree and reinserts it beside target:
// dir DirH/DirV splits target's space, second=false puts src first
// (left or top). src gets focus.
func (t *Tab) MovePaneTo(w *Workspace, src, target *PaneNode, dir int, second bool) {
	if src == nil || target == nil || src == target || src.Leaf == nil || target.Leaf == nil || src == t.Root {
		return
	}
	parent, which := t.parentOf(src)
	sib := parent.Ch[1-which]
	*parent = *sib
	w.swapNodeMeta(parent, sib)
	if t.Focused == sib {
		// The sibling's node object is orphaned by the collapse; its
		// content lives in the parent now, as in ClosePane.
		t.Focused = parent
	}
	if target == sib {
		target = parent
	}
	// The pane that stays keeps what it was — its name, and the machine
	// its stream comes from: a dragged neighbour is no reason to forget
	// whose pane it is.
	mine := *target
	mine.hnd = ui.Handle{}
	mine.dragH = ui.Handle{}
	mine.confKey = ""
	*target = PaneNode{Dir: dir, Percent: 50}
	if second {
		target.Ch[0], target.Ch[1] = &mine, src
	} else {
		target.Ch[0], target.Ch[1] = src, &mine
	}
	w.swapNodeMeta(target, &mine)
	t.Focused = src
	t.Maxed = false
	w.markStateDirty()
	w.changed()
}

func firstLeaf(n *PaneNode) *PaneNode {
	for n != nil && n.Leaf == nil {
		n = n.Ch[0]
	}
	return n
}

// parentOf returns n's parent and which child n is.
func (t *Tab) parentOf(n *PaneNode) (*PaneNode, int) {
	var found *PaneNode
	which := -1
	var walk func(p *PaneNode)
	walk = func(p *PaneNode) {
		if p == nil || p.Leaf != nil || found != nil {
			return
		}
		for i := 0; i < 2; i++ {
			if p.Ch[i] == n {
				found, which = p, i
				return
			}
			walk(p.Ch[i])
		}
	}
	walk(t.Root)
	return found, which
}

// FocusPane focuses a leaf.
func (t *Tab) FocusPane(w *Workspace, n *PaneNode) {
	if n != nil && n.Leaf != nil {
		t.Focused = n
		w.changed()
	}
}

// NavigatePane focuses the leaf nearest the focused one in direction:
// 0=left 1=right 2=up 3=down, chosen from the leaf bounds of the last
// frame; without bounds, leaves in DFS order for next/prev.
func (t *Tab) NavigatePane(w *Workspace, dir int) {
	if t.Focused == nil {
		return
	}
	cur, ok := t.bounds[t.Focused]
	if !ok {
		w.navInOrder(1)
		return
	}
	var best *PaneNode
	bestScore := float32(1e9)
	for _, l := range t.Leaves() {
		if l == t.Focused {
			continue
		}
		r, ok := t.bounds[l]
		if !ok {
			continue
		}
		var d float32
		switch dir {
		case 0:
			d = cur.X - (r.X + r.W)
		case 1:
			d = r.X - (cur.X + cur.W)
		case 2:
			d = cur.Y - (r.Y + r.H)
		case 3:
			d = r.Y - (cur.Y + cur.H)
		}
		if d < -1 {
			continue // strictly behind
		}
		// Overlap in the cross axis makes a pane the nearer neighbor.
		var cross float32
		if dir < 2 {
			ov := min(cur.Y+cur.H, r.Y+r.H) - max(cur.Y, r.Y)
			cross = -ov
		} else {
			ov := min(cur.X+cur.W, r.X+r.W) - max(cur.X, r.X)
			cross = -ov
		}
		score := max(d, 0)*1000 - cross
		if score < bestScore {
			bestScore, best = score, l
		}
	}
	if best != nil {
		t.FocusPane(w, best)
	}
}

// navInOrder focuses the leaf n places over in DFS order (Ctrl+Shift+[/]).
func (w *Workspace) navInOrder(n int) {
	t := w.ActiveTab()
	if t == nil {
		return
	}
	leaves := t.Leaves()
	if len(leaves) < 2 {
		return
	}
	i := 0
	for j, l := range leaves {
		if l == t.Focused {
			i = j
		}
	}
	t.FocusPane(w, leaves[(i+n+len(leaves))%len(leaves)])
}

// NavPrev focuses the previous pane; NavNext the next.
func (w *Workspace) NavPrev() { w.navInOrder(-1) }
func (w *Workspace) NavNext() { w.navInOrder(1) }

// ToggleMaximize shows the focused pane full-tab or splits.
func (w *Workspace) ToggleMaximize() {
	if t := w.ActiveTab(); t != nil && t.LeafCount() > 1 {
		t.Maxed = !t.Maxed
		w.changed()
	}
}

// paneExited closes the pane whose shell ended; the callback runs on a
// PTY goroutine. It resolves the leaf by content: collapses orphan the
// node objects callbacks were wired to, while the pane lives on.
// post runs fn on the UI thread on the workspace's next frame.
func (w *Workspace) post(fn func()) {
	w.workMu.Lock()
	if w.uiWork == nil {
		w.uiWork = make(chan func(), 128)
	}
	ch := w.uiWork
	w.workMu.Unlock()
	select {
	case ch <- fn:
	default:
	}
	w.changed()
}

// drainWork runs queued callbacks; View calls it first.
func (w *Workspace) drainWork() {
	w.workMu.Lock()
	ch := w.uiWork
	w.workMu.Unlock()
	if ch == nil {
		return
	}
	for {
		select {
		case fn := <-ch:
			fn()
		default:
			return
		}
	}
}

func (w *Workspace) paneExited(t *Tab, pane PaneContent) {
	if _, isStruct := pane.(*AgentSessionPane); isStruct {
		// Structured agent chat panes keep their transcript and recovery/restart UI
		// open when the underlying daemon or agent process exits.
		w.changed()
		return
	}
	if indexOfTab(w.Tabs, t) < 0 {
		// The tab left the strip already — closed, torn off — and took
		// its terminal with it when it did: only the pane's own session
		// is left to shut, and closing it again must not kill twice.
		pane.Close()
		return
	}
	for _, n := range t.Leaves() {
		if n.Leaf == pane {
			t.ClosePane(w, n)
			return
		}
	}
	// The pane is gone from this tab already (a collapse replaced it);
	// only its session needs shutting.
	pane.Close()
}

// Refresh repaints the window (scene/test hooks that mutate pane state
// directly).
func (w *Workspace) Refresh() { w.changed() }

func (w *Workspace) changed() {
	w.workMu.Lock()
	inv := w.invalidate
	w.workMu.Unlock()
	if inv != nil {
		inv()
	}
}

func agentModelCacheKey(targetID, agentID string) string {
	t := strings.TrimSpace(targetID)
	if t == "" {
		t = "local"
	}
	return t + "|" + strings.ToLower(strings.TrimSpace(agentID))
}

// CacheAgentModels stores the live ModelOption slice last reported for (targetID, agentID)
// so switching back or inspecting another installed agent in the switcher can show its real models.
func (w *Workspace) CacheAgentModels(targetID, agentID string, models []agentproto.ModelOption) {
	if w == nil || len(models) == 0 || strings.TrimSpace(agentID) == "" {
		return
	}
	if w.agentModelCache == nil {
		w.agentModelCache = map[string][]agentproto.ModelOption{}
	}
	cp := make([]agentproto.ModelOption, len(models))
	for i, m := range models {
		cp[i] = m
		if len(m.ThinkingLevels) > 0 {
			cp[i].ThinkingLevels = append([]string(nil), m.ThinkingLevels...)
		}
	}
	w.agentModelCache[agentModelCacheKey(targetID, agentID)] = cp
}

// ClearCachedAgentModels drops cached live model options for (targetID, agentID)
// so restarting a session reloads updated config files cleanly.
func (w *Workspace) ClearCachedAgentModels(targetID, agentID string) {
	if w == nil || strings.TrimSpace(agentID) == "" {
		return
	}
	key := agentModelCacheKey(targetID, agentID)
	if w.agentModelCache != nil {
		delete(w.agentModelCache, key)
	}
	if w.daemon != nil && w.daemon.modelProbed != nil {
		delete(w.daemon.modelProbed, key)
	}
}

// CachedAgentModels returns a copy of previously cached live models for (targetID, agentID).
func (w *Workspace) CachedAgentModels(targetID, agentID string) []agentproto.ModelOption {
	if w == nil || w.agentModelCache == nil {
		return nil
	}
	src := w.agentModelCache[agentModelCacheKey(targetID, agentID)]
	if len(src) == 0 {
		return nil
	}
	cp := make([]agentproto.ModelOption, len(src))
	for i, m := range src {
		cp[i] = m
		if len(m.ThinkingLevels) > 0 {
			cp[i].ThinkingLevels = append([]string(nil), m.ThinkingLevels...)
		}
	}
	return cp
}
