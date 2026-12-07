// Package workspace is one window's workspace: the tab list, the focused
// pane per tab, and the binary split tree under each tab. The tree's
// leaves hold PaneContent — termview.Pane today, code editor and file
// explorer leaves later.
package workspace

import (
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

	"gotta/internal/agentrules"
	"gotta/internal/editorpane"
	"gotta/internal/gitcmd"
	"gotta/internal/hc"
	"gotta/internal/i18n"
	"gotta/internal/session"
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
	Leaf PaneContent
	// Source is where this leaf's stream comes from: "" for a pane the
	// window runs itself, a source key for one streaming a machine's
	// terminal. It travels with the leaf so a pane knows where it lives
	// after it is dragged, and so the outline can say whose it is.
	Source  string
	Dir     int
	Percent float32
	Ch      [2]*PaneNode

	// healed marks a source pane whose stream was already remade once:
	// a second death is not a lost link, and must not spawn a third
	// attach per event.
	healed   bool
	menuOpen bool
	split    splitState
	hnd      ui.Handle // the leaf's element, for bounds/focus
	dragH    ui.Handle // the pane-move strip's element
	confKey  string    // applied settings signature, for lazy re-apply
	entered  bool      // entrance fade's Jump ran; the pane fades in once
}

// Tab is one tab: a user rename/color over a pane tree.
type Tab struct {
	Rename string
	// Space is the work area the tab belongs to: "local:<id>" for this
	// machine's own, "<source key>/<space id>" for a herdr machine's.
	// "" reads as the local default. The strip shows one space's tabs.
	Space string
	// HCOpts is the core a client tab came from. It travels with the
	// tab so another window can dial the same core and adopt the
	// streams this tab's panes are already running.
	HCOpts    *hc.Options
	Color     string // "", or one of TabColors' IDs
	Pinned    bool   // pinned tabs shrink to an icon and stay leftmost
	Root      *PaneNode
	Focused   *PaneNode // always a leaf
	Maxed     bool      // the focused pane fills the tab
	editing   bool
	editFocus bool
	editBuf   string
	editOrig  string
	// named marks a title the user gave: a client tab otherwise names
	// itself after its mode and machine on every change.
	named       bool
	entered     bool                  // tab-bar entrance anim's Jump ran
	lastZoom    float32               // UI zoom at last width jump
	bounds      map[*PaneNode]ui.Rect // leaf bounds of the last frame
	stripBounds ui.Rect               // tab row's rect, for drag-over hit tests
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
	sourcesClosed bool
	// restoreSpace is the space a restored window showed when no space
	// answers to it yet: a machine's space is only known once its
	// document arrives, so the strip lands there after that read.
	restoreSpace    string
	restoreLegacyHC bool
	Shell           string // new sessions' shell ("" = default), the menu's choice
	NewPane         NewPaneFunc

	// OnLastTabClosed fires when the last tab closes (Warp closes the
	// window); OnNewWindow opens another window; OnTearOff gives a tab
	// torn out of the strip a window of its own — the app creates it, a
	// full window on an Adopt-ed workspace, placed at the screen point
	// the tab was let go at (0, 0 when it was asked for elsewhere, as by
	// the tab menu). OnDropTab asks the app whether another of its
	// windows lies under the screen point a dragged tab was released at,
	// which then adopts the tab — Windows Terminal's drag a tab from one
	// window to another.
	OnLastTabClosed func()
	OnNewWindow     func()
	OnTearOff       func(t *Tab, screenX, screenY int32)
	OnDropTab       func(t *Tab, screenX, screenY int32) bool

	// closed is the reopen-closed-session stack (most recent last).
	closed []TabState
	svc    ui.Services

	invalidate      func()
	setSubbed       bool
	updateSubbed    bool
	updateModalOpen bool
	hcCoreSubMgr    *hc.CoreManager
	hcCoreUnsub     func()
	hcCoreModalOpen bool
	hcCoreUI        hcCoreUIState
	paletteOpen     bool
	pal             paletteState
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
	herdrAsk   *herdrAsk     // the connect-to-herdr dialog
	machineAsk *hcMachineAsk // the pick-one-machine dialog
	connAsk    *hcConnAsk    // the herdr connection editor
	verAsk     *hcVerAsk     // two hcs, different versions: which one
	noBinAsk   *hcNoBinAsk   // no hc anywhere: how to install one
	deployAsk  *hcDeployAsk  // a hop's far machine has no hc: install there
	// herdr is the server a tab mirrors: one tab holds the whole
	// session, the navigator on top of its panes switching around it.
	herdr *herdrUI
	// hcs holds each client tab's view of its core: the terminals, the
	// panes streaming them, and where the user is. A window may hold
	// more than one — a pane dragged in from another window brings its
	// own client along.
	hcs map[*Tab]*hcUI
	// srcs are where tabs can come from, behind the Source interface: a
	// herdr machine's spaces, and anything else added later. The window
	// owns tabs; a source only says what there is to open.
	srcs sources
	// srcErr is the last failure opening from a source: a space that
	// could not be read, a machine that is not there. It is shown in the
	// sources list itself, where the action was taken.
	srcErr string
	// notice is a transient line for the window as a whole — a pane
	// closed while its program kept running, a split that landed. It
	// fades on its own; srcErr is the lasting one.
	notice   string
	noticeAt time.Time
	// held are the restored tabs waiting for a machine to come back:
	// their panes are streams, and a stream with no connection would be
	// rebuilt as a local shell.
	held []TabState
	// startupTabs is how many tabs a fresh window opened before a
	// restore: they go once a held tab arrives in their place.
	startupTabs    int
	closeConfirmed bool
	// detached holds editor panes popped out into windows of their own.
	detached []*detached
	// syncInputs broadcasts submits to the tab's every terminal pane
	// (Synchronize inputs).
	syncInputs bool
	// paneDrag tracks a live pane drag for the drop preview; tabDrag a
	// drag on a tab row — released off-window it tears the tab out.
	paneDrag *paneDrag
	tabDrag  *tabDrag
	// tabScroll is the strip's first visible tab when the space holds
	// more than the bar fits; the wheel and the end arrows move it.
	// tabScrollFor is the active tab the window was last synced to.
	tabScroll    int
	tabScrollFor int

	// explorer is the left file panel (Alt+1); explorerOpen persists.
	explorer     *explorer
	explorerOpen bool
	// git is the sidebar's git page (Alt+2); askText the generic
	// one-field modal it shares. gitClientFor is the tests' fake
	// runner seam (nil → real git).
	git          *gitPanel
	askText      *textAsk
	gitClientFor func(t *gitTarget) *gitcmd.Client
	onDetached   func(*detached) // test seam (nil → real OS window)
	// sideView picks the sidebar's page (sideExplorer/sideOutline);
	// explorerOpen is the sidebar's open state for either.
	sideView         int
	outlineCollapsed map[*Tab]bool
	// outlineQuery filters the navigator; outlineFold remembers which
	// blocks, machines and spaces are folded.
	outlineQuery     string
	sideInputFocused bool
	outlineFold      map[string]bool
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
	hcTask       map[string]string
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
}

// New returns a workspace with one tab on the default shell in dir.
// New is a workspace with one tab in dir, as the app opens a window.
func New(newPane NewPaneFunc, dir string) (*Workspace, error) {
	w := &Workspace{NewPane: newPane, Active: -1}
	// The outline is the window's navigator — its spaces drive the tab
	// group — so a fresh window opens on it, first item on the rail.
	w.sideView = sideOutline
	w.explorerOpen = true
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
		if m := machineOfSpace(t.Space); isNormalMachine(m) {
			t.Space = spaceKey(m, localSpaceID)
		} else {
			t.Space = spaceKey("", localSpaceID)
		}
	}
	t.entered = false // the tab bar fades this window in
	w.Tabs = append(w.Tabs, t)
	for _, n := range t.Leaves() {
		w.wireLeaf(t, n)
	}
	// A herdr pane brought its machine with it: this window dials the
	// same core, so a pane dragged here keeps healing the way the one
	// it left did.
	if t.HCOpts != nil {
		w.hcAdopt(t, *t.HCOpts)
	}
	w.Activate(len(w.Tabs) - 1)
}

// wireLeaf points a leaf's hooks at this workspace — for panes that
// arrive from another window (Adopt) or move between tabs (a drag). A
// pane of a machine is not one this window runs: its exit asks the
// machine, the way a source pane's always does.
func (w *Workspace) wireLeaf(t *Tab, n *PaneNode) {
	if n.Source != "" && n.Leaf != nil {
		w.watchSourcePane(t, n, n.Leaf)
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
	// The + means "a tab in this space": on this machine that is a
	// shell, on a herdr machine a terminal of its own.
	if sp := w.curSpace(); sp.Source != "" {
		w.newTabInCurrentSpace()
		return nil
	}
	return w.addTab(w.Shell, dir)
}

// AddTabShell opens a tab on an explicit shell, from the dropdown. A
// wsl shell runs on that distro, so its tab joins the distro's space.
func (w *Workspace) AddTabShell(sh, dir string) error {
	if strings.HasPrefix(sh, "wsl:") {
		pane, err := w.newPaneIn(sh, dir)
		if err != nil {
			return err
		}
		w.pushTabIn(pane, "", w.spaceForMachine(sh))
		return nil
	}
	// A local shell in a herdr space would be neither: it goes to this
	// machine's default.
	if sp := w.curSpace(); w.isHerdrSpace(sp) {
		w.useSpace(spaceKey("", localSpaceID))
	}
	return w.addTab(sh, dir)
}

// addTabLike opens a tab in the focused pane's context: an SSH pane
// reconnects to the same host, a WSL or named-shell pane spawns the
// same shell at its cwd — the behavior Split already has. Anything
// else falls back to the default shell in dir.
func (w *Workspace) addTabLike(n *PaneNode) error {
	// A pane of a machine's space asks its machine for the next tab: a
	// local shell dropped into a herdr space would be a tab of another
	// machine sitting in it. The request lands in the pane's own space,
	// which is not always the one the strip shows.
	if n != nil && n.Source != "" {
		if tab := w.tabOf(n); tab != nil && w.tabSpace(tab) != w.curSpaceKey() {
			w.useSpace(w.tabSpace(tab))
		}
		w.newTabInCurrentSpace()
		return nil
	}
	if tp, ok := leafTerm(n); ok && tp.Sess.SSHHost != "" {
		p, err := w.makeSSHPane(tp.Sess.SSHHost, tp.Sess.SSHArgs)
		if err != nil {
			return err
		}
		w.pushTab(p, "ssh "+tp.Sess.SSHHost)
		return nil
	}
	sh, dir := w.Shell, ""
	if n != nil && n.Leaf != nil {
		dir = n.Leaf.CWD()
		if tp, ok := n.Leaf.(*termview.Pane); ok {
			if id := tp.Sess.ShellID(); id != "" {
				sh = id
			}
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
	p, err := w.makeSSHPane(h.Alias, nil)
	if err != nil {
		return
	}
	w.pushTabIn(p, "ssh "+h.Alias, w.spaceForMachine("ssh:"+h.Alias))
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
	w.pushTabIn(p, "ssh "+spec, w.spaceForMachine("ssh:"+spec))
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
	select {
	case <-b.Ready():
		return false
	default:
		return true
	}
}

// sshFSFor returns an SSHFS backed by an active or connecting shared SSH
// connection (preferring existing, then the workspace pool), or nil if none
// is live for (host, args).
func (w *Workspace) sshFSFor(host string, args []string, existing *vfs.SSHFS) *vfs.SSHFS {
	if existing != nil && existing.Backend != nil {
		if existing.Backend.Alive() || sshBackendPending(existing.Backend) {
			return existing
		}
	}
	if c := w.pool().Get(host, args); c != nil {
		return vfs.NewSSHWithBackend(host, args, c)
	}
	if len(args) == 0 {
		if c := w.pool().GetByHost(host); c != nil {
			return vfs.NewSSHWithBackend(c.Host, c.Args, c)
		}
	}
	return nil
}

// pruneSSHClients closes any pooled SSH client no longer referenced by an open
// terminal pane, editor file, or pinned explorer tree.
func (w *Workspace) pruneSSHClients() {
	used := map[*sshconn.Client]bool{}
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
			if ep, ok := n.Leaf.(*editorpane.Pane); ok {
				markEd(ep)
			}
		}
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
	w.pool().Prune(func(c *sshconn.Client) bool { return used[c] })
}

// makeSSHPane builds an SSH pane backed by a shared, multiplexed native Go SSH
// connection: the terminal PTY shell, file explorer, code editor, git panel,
// paste uploads and mux probes all share one authenticated connection — and
// splitting or opening another tab to the same host reuses it with no second
// password prompt.
func (w *Workspace) makeSSHPane(host string, args []string) (PaneContent, error) {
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
	go sshIntegrate(sess, "", nil)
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
	// Wait for shared SSH authentication to finish before starting the prompt
	// poll so typing a password or 2FA code never eats into the timeout.
	if s.SSHFS != nil && s.SSHFS.Backend != nil {
		<-s.SSHFS.Backend.Ready()
		if s.SSHFS.Backend.Err() != nil {
			return
		}
	}
	for i := 0; i < 150; i++ {
		time.Sleep(300 * time.Millisecond)
		if s.Exited() || s.CWD() != seenCWD || (alive != nil && !alive()) {
			return
		}
		if t := s.InitTerm(); t != nil && sshAtPrompt(t.Text()) {
			// Quiet injection: tty echo off around the bootstrap, then
			// erase the two lines it made — the echoed 'stty -echo'
			// and the fresh prompt — so only the MOTD and one clean
			// prompt remain.
			s.SendInput([]byte(" stty -echo\r"))
			time.Sleep(350 * time.Millisecond)
			s.SendInput([]byte(osc7Bootstrap(s.Nonce()) + `;stty echo;printf '\033[2K\033[1A\033[2K\033[1A\033[2K\r'` + "\r"))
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
	pane.OnExit(func() { w.post(func() { w.paneExited(t, pane) }) })
	w.useSpace(t.Space) // where the tab actually landed, not where it was asked for
	w.Active = indexOfTab(w.Tabs, t)
	w.changed()
	return t
}

// wireTerminalPane hooks a terminal pane into the workspace.
func (w *Workspace) wireTerminalPane(tp *termview.Pane) {
	tp.OnOpenLink = w.OpenLink
	tp.OnBlank = func(m *ui.Menu) { w.paneMenuFor(tp, m) }
	tp.OnSubmit = func(cmd string) { w.syncSubmit(tp, cmd) }
	// A terminal answers the pointer itself, so the box around it never
	// sees a click: without these a click on a pane's terminal — a
	// herdr attach most of all — would leave the keyboard beside it.
	tp.OnFocusRequest = func() { w.focusPaneOf(tp) }
	tp.OnFocusSettled = func() { w.changed() }
	tp.SetWinFocused(func() bool {
		if w.Win != nil {
			return w.Win.IsFocused()
		}
		return true
	})
	s := tp.Sess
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
		// A client tab's menu acts on the selection rather than on the
		// tree's focus: point both at the pane that was clicked.
		if hu := w.hcs[t]; hu != nil {
			if addr := hu.ids[p]; addr != "" {
				hu.sel = addr
			}
		}
	}
	w.blankPaneMenu(m)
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

// focusPaneOf moves the keyboard to the pane holding p, and — in a
// herdr client tab — the selection to that pane's terminal, so the tree
// and the chips follow the click. It deliberately does not repaint: the
// press that got here may be the start of a selection drag, and a
// rebuild now would end it where it began. The release repaints.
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
		if hu := w.hcTabState(t); hu != nil {
			if addr := hu.ids[p]; addr != "" {
				hu.sel = addr
			}
		}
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
	// An editor pane is always local to this window — offer its detach
	// and close actions even when it lives inside an hc or herdr tab.
	if n := t.Focused; n != nil {
		if ep, ok := n.Leaf.(*editorpane.Pane); ok {
			w.editorPaneMenu(m, t, n, ep)
			return
		}
	}
	// A tab that mirrors a herdr server has server panes in it: its
	// splits and closes belong to the server, not to this window.
	if hu := w.herdrTabState(t); hu != nil {
		w.herdrPaneMenu(m, hu)
		return
	}
	// A client tab's panes are streams of the core's terminals: the same
	// menu, but every item asks the core.
	if hu := w.hcTabState(t); hu != nil {
		w.hcPaneMenu(m, hu)
		return
	}
	// The section's rule is the caller's: the menus that have items of
	// their own above put one there, and the pane controls (⋯) start
	// with the splits rather than with a line across nothing.
	w.localPaneSplitItems(m, t)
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
	if m.Item(i18n.T("terminal.menu.close_pane")).Chosen() {
		w.closePaneAction(t)
	}
	// A pane streaming a machine keeps its program when it closes: that
	// is what a core is for. Ending the program is a separate, named
	// command, because it is the one that loses work.
	if n := t.Focused; n != nil && n.Source != "" {
		if m.Item(i18n.T("gotta.outline.end_terminal")).Chosen() {
			w.endSourcePane(t, n)
		}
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

// editorPaneMenu builds the pane menu for a local code/diff editor leaf
// (whether in a local tab or split alongside an hc/herdr terminal).
func (w *Workspace) editorPaneMenu(m *ui.Menu, t *Tab, n *PaneNode, ep *editorpane.Pane) {
	if hu := w.hcTabState(t); hu != nil {
		if m.Item(i18n.T("terminal.menu.split_pane_right")).Chosen() {
			w.hcSplit(hu, DirH)
		}
		if m.Item(i18n.T("terminal.menu.split_pane_down")).Chosen() {
			w.hcSplit(hu, DirV)
		}
		m.Separator()
	} else if w.herdrTabState(t) == nil {
		w.localPaneSplitItems(m, t)
		m.Separator()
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
	w.rememberSpaceTab(w.Tabs[i])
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

// CloseSources hangs up the window's machines, once, when the window
// closes. The terminals stay on the core — a core outlives the clients
// that watch it — but the bridge processes are this window's, and none
// of them should outlive it.
func (w *Workspace) CloseSources() {
	w.sourcesClosed = true
	w.srcs.closeAll()
	if w.sshPool != nil {
		w.sshPool.CloseAll()
	}
	for t, hu := range w.hcs {
		delete(w.hcs, t)
		if sub, ok := hu.sub.(*hc.Subscription); ok && sub != nil {
			_ = sub.Close()
		}
		if hu.c != nil {
			_ = hu.c.Close()
		}
	}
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
	if st.Root != nil {
		w.closed = append(w.closed, st)
		if len(w.closed) > 10 {
			w.closed = w.closed[1:]
		}
	}
	w.forgetSpaceTab(t)
	for _, l := range t.Leaves() {
		l.Leaf.Close()
	}
	defer w.pruneSSHClients()
	// The pane processes go here; the machine's terminals go with them.
	// Closing a tab of a machine's space is a real close while the app
	// runs — the terminals end and the document forgets the tab — and
	// only program exit, which shuts panes without closing tabs, leaves
	// the machine's state alone.
	delete(w.hcs, t)
	// A closed server tab drops its mirror: nothing left to navigate,
	// and the next refresh must not write into a tab that is gone.
	if w.herdr != nil && w.herdr.on == t {
		if w.herdr.stop != nil {
			go w.herdr.stop() // the live stream must not outlive its tab
		}
		w.herdr = nil
	}
	w.Tabs = append(w.Tabs[:i], w.Tabs[i+1:]...)
	// The tab has left the strip, so the panes it held are the last
	// this window streams: their terminals end, the document forgets
	// the tab. (Torn-off tabs leave by removeTab, not here.)
	w.closeSourceTab(t)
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
		if empty && !w.isHerdrSpaceKey(sp) {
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
		if m, id := splitSpaceKey(sp); isNormalMachine(m) && id != "" && id != localSpaceID && ts.SpaceName != "" {
			w.addOwnSpaceSaved(m, id, ts.SpaceName, ts.SpaceColor)
		} else if isNormalMachine(m) {
			sp = spaceKey(m, localSpaceID)
		} else {
			sp = spaceKey("", localSpaceID)
		}
	}
	t := &Tab{Rename: ts.Rename, Color: ts.Color, Space: sp, Root: root, Focused: firstLeaf(root), bounds: map[*PaneNode]ui.Rect{}}
	w.wireSpecExit(t, root)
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
		return t.Rename
	}
	if t.Focused != nil {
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
		w.editingTab() != nil ||
		w.sideInputFocused ||
		(w.explorer != nil && w.explorer.rename != nil) ||
		(w.git != nil && w.git.pickOpen) ||
		(w.ask != nil && w.ask.open) ||
		(w.sshAsk != nil && w.sshAsk.open) ||
		(w.sshAuthAsk != nil && w.sshAuthAsk.open) ||
		(w.herdrAsk != nil && w.herdrAsk.open) ||
		(w.machineAsk != nil && w.machineAsk.open) ||
		(w.connAsk != nil && w.connAsk.open) ||
		(w.verAsk != nil && w.verAsk.open) ||
		(w.noBinAsk != nil && w.noBinAsk.open) ||
		(w.deployAsk != nil && w.deployAsk.open) ||
		(w.askText != nil && w.askText.open)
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
	t.editing = true
	t.editFocus = true
	switch {
	case w.hcTabState(t) != nil && !t.named:
		t.editBuf = ""
	case t.Rename != "":
		t.editBuf = t.Rename
	default:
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
	t.named = v != ""
	if v == "" {
		if hu := w.hcTabState(t); hu != nil {
			t.Rename = hu.title()
		}
	}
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
	if hu := w.hcTabState(t); hu != nil {
		t.Rename = hu.title()
	}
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
// A split whose tab is not this window's to split is decided here, at
// the one door every split goes through — a shortcut, a context menu,
// the pane bar. A herdr client tab splits by asking the core for
// another terminal and hanging its stream in a new pane: the pane is
// ours, what runs in it is the core's. A tab mirroring a herdr server
// splits on the server instead. Deciding here is what keeps a menu
// from opening a local shell inside such a tab.
func (t *Tab) Split(w *Workspace, dir int, second bool) error {
	if hu := w.hcTabState(t); hu != nil {
		w.hcSplit(hu, dir)
		return nil
	}
	if hu := w.herdrTabState(t); hu != nil {
		side := "right"
		if dir == DirV {
			side = "down"
		}
		w.herdrSplitPane(hu.focusedPaneID(w), side)
		return nil
	}
	if t.Focused == nil || t.Focused.Leaf == nil {
		return nil
	}
	// A pane of a machine splits into another terminal on that machine,
	// not into a local shell: a tab holding one machine's panes is what
	// the split is inside of.
	if t.Focused.Source != "" {
		return w.splitSourcePane(t, dir, second)
	}
	var pane PaneContent
	var err error
	if tp, ok := t.Focused.Leaf.(*termview.Pane); ok && tp.Sess.SSHHost != "" {
		pane, err = w.makeSSHPane(tp.Sess.SSHHost, tp.Sess.SSHArgs)
	} else {
		sh := w.Shell
		if tp, ok := t.Focused.Leaf.(*termview.Pane); ok {
			if id := tp.Sess.ShellID(); id != "" {
				sh = id
			}
		}
		// A split pane is wired like any other: without the hooks it
		// answers no right-click and its menu has no pane items.
		pane, err = w.newPaneIn(sh, t.FocusedCWD())
	}
	if err != nil {
		return err
	}
	newLeaf := &PaneNode{Leaf: pane}
	// The old leaf keeps what it was: its name and, above all, where its
	// stream comes from — a split of a machine's pane is still that
	// machine's pane.
	old := *t.Focused
	old.hnd = ui.Handle{}
	old.dragH = ui.Handle{}
	old.confKey = ""
	*t.Focused = PaneNode{Dir: dir, Percent: 50, Source: old.Source}
	if second {
		t.Focused.Ch[0] = &old
		t.Focused.Ch[1] = newLeaf
	} else {
		t.Focused.Ch[0] = newLeaf
		t.Focused.Ch[1] = &old
	}
	pane.OnExit(func() { w.post(func() { w.paneExited(t, pane) }) })
	t.Focused = newLeaf
	w.changed()
	return nil
}

// ToggleExplorer shows the left file panel (Alt+1), switching to it
// when another sidebar page is active and hiding the sidebar when it is
// already showing the file explorer.
func (w *Workspace) ToggleExplorer() {
	if w.explorerOpen && w.sideView == sideExplorer {
		w.explorerOpen = false
	} else {
		w.sideView = sideExplorer
		w.explorerOpen = true
	}
	w.changed()
}

// ClosePane closes a leaf and collapses the tree; the last leaf closes
// the tab.
func (t *Tab) ClosePane(w *Workspace, n *PaneNode) {
	if n == nil || n.Leaf == nil {
		return
	}
	n.Leaf.Close()
	if n == t.Root {
		w.CloseTab(indexOf(w.Tabs, t))
		return
	}
	parent, which := t.parentOf(n)
	if parent != nil {
		sib := parent.Ch[1-which]
		*parent = *sib
		if t.Focused == n {
			t.Focused = firstLeaf(parent)
		} else if t.Focused == sib {
			// The focused sibling's node object is orphaned by the
			// collapse; its content lives in the parent now.
			t.Focused = parent
		}
	}
	if n.Source != "" {
		// A machine's pane closes for real: its terminal ends, and the
		// arrangement that lost this leaf goes back to the document.
		w.releaseSourceLeaf(n)
		w.syncSourceTab(t)
	}
	t.Maxed = false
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
	*target = PaneNode{Dir: dir, Percent: 50, Source: mine.Source}
	if second {
		target.Ch[0], target.Ch[1] = &mine, src
	} else {
		target.Ch[0], target.Ch[1] = src, &mine
	}
	t.Focused = src
	t.Maxed = false
	// The arrangement changed shape — a drag is a change on the machine
	// when the tab is one of its spaces, and only the document carries
	// it to the next launch.
	w.syncSourceTab(t)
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
