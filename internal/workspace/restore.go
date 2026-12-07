package workspace

import (
	"encoding/json"
	"fmt"
	"time"

	"gotta/internal/editorpane"
	"gotta/internal/hc"
	"gotta/internal/termview"
	"os"
	"path/filepath"

	"github.com/egoist/mygo/ui"

	"gotta/internal/config"
)

// Persisted layout, written to workspace.json on quit: every window's
// tabs, pane trees with split percents, each pane's cwd, tab renames and
// colors, and the active tab. Blocks are not restored. Editor panes
// reopen their files; the explorer's open state and width persist.
type WinState struct {
	Tabs   []TabState `json:"tabs"`
	Active int        `json:"active"`
	// Sources are the machines the saved tabs streamed from: a pane is
	// a stream of one terminal, so those connections come back first.
	Sources []SourceState `json:"sources,omitempty"`
	// Spaces are the normal work areas the user made (a herdr machine's
	// come from its document), and Cur is the one the strip showed.
	Spaces    []SpaceState `json:"spaces,omitempty"`
	Cur       string       `json:"cur,omitempty"`
	Explorer  bool         `json:"explorer,omitempty"`
	ExplorerW float32      `json:"explorer_w,omitempty"`
	// ExplorerSet marks Explorer as the user's own choice. Without it a
	// save that has the field false is one from before the sidebar
	// opened by itself, and restoring it would start the window with
	// the navigator hidden for no reason the person gave.
	ExplorerSet bool `json:"explorer_set,omitempty"`
}

// SpaceState is one normal workspace as saved: the machine it sits on,
// its id there, and the name the user gave it.
type SpaceState struct {
	Machine string `json:"machine,omitempty"`
	ID      string `json:"id,omitempty"`
	Name    string `json:"name,omitempty"`
	Color   string `json:"color,omitempty"`
}

// TabState is a tab's rename, color, pin and pane tree. A herdr client
// tab carries its core instead of a tree: its panes are streams of that
// core's terminals, and dialing it again lays them out from what the
// core still has.
type TabState struct {
	Rename string      `json:"rename,omitempty"`
	Named  bool        `json:"named,omitempty"` // the person named the tab
	Color  string      `json:"color,omitempty"`
	Pinned     bool        `json:"pinned,omitempty"`
	Space      string      `json:"space,omitempty"` // the work area the tab belongs to
	SpaceName  string      `json:"-"`
	SpaceColor string      `json:"-"`
	Root       *NodeState  `json:"root,omitempty"`
	HC     *HCTabState `json:"hc,omitempty"`
}

// HCTabState is the core a client tab was showing: the options a dial
// needs, so a restart comes back to the same machine by the same way in.
type HCTabState struct {
	Label   string `json:"label,omitempty"`
	Machine string `json:"machine,omitempty"`
	Via     string `json:"via,omitempty"`
	Wsl     string `json:"wsl,omitempty"`
	Session string `json:"session,omitempty"`
	Bin     string `json:"bin,omitempty"`
	// Groups are this client's herdr tabs, in strip order. The core
	// keeps terminals, not layouts, so a tab's identity is the core
	// terminals it held when the window closed: dialing the core again
	// finds them by address and the grouping comes back with them.
	Groups []HCTabGroup `json:"groups,omitempty"`
	Cur    int          `json:"cur,omitempty"`
	Next   int          `json:"next_num,omitempty"`
}

// HCTabGroup is one herdr tab as saved: the name a person gave it (or
// none, which means it is called by its number), that number, and the
// core terminals it held in layout order.
type HCTabGroup struct {
	Name  string   `json:"name,omitempty"`
	Num   int      `json:"num,omitempty"`
	Addrs []string `json:"addrs,omitempty"`
}

// NodeState is a persisted PaneNode: a leaf (Ch empty) carries the
// pane's cwd and shell; a split its direction and percent. An editor
// leaf carries its open file paths and the focused one; an SSH leaf
// the connect spec and extra args so it reopens on the remote.
type NodeState struct {
	Cwd     string   `json:"cwd,omitempty"`
	Shell   string   `json:"shell,omitempty"` // "pwsh", "wsl:<distro>"; "" is the default
	SSHHost string   `json:"ssh_host,omitempty"`
	SSHArgs []string `json:"ssh_args,omitempty"`
	// Source and Term are a pane that streams a machine's terminal: the
	// source it belongs to and the address to attach to. A pane with a
	// source is not a shell, and must not come back as one.
	Source  string        `json:"source,omitempty"`
	Term    string        `json:"term,omitempty"`
	Dir     int           `json:"dir,omitempty"`
	Percent float32       `json:"percent,omitempty"`
	Ch      [2]*NodeState `json:"ch,omitempty"`
	Files   []string      `json:"files,omitempty"`
	Active  string        `json:"active_file,omitempty"`
}

// restoreLogged says this launch has opened its log file already.
var restoreLogged bool

// restoreLog writes one line to restore.log beside the state file: what
// a launch found and what it rebuilt. "My tab did not come back" is
// answered by the file rather than by asking a person to describe a
// window. Each launch starts the file afresh.
func restoreLog(format string, args ...any) {
	p, err := file()
	if err != nil {
		return
	}
	// The launch truncates once, then appends: the file is one launch's
	// story, not a growing log.
	flag := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if !restoreLogged {
		flag = os.O_CREATE | os.O_WRONLY | os.O_TRUNC
		restoreLogged = true
	}
	f, err := os.OpenFile(filepath.Join(filepath.Dir(p), "restore.log"), flag, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s %s\n", time.Now().Format("2006-01-02 15:04:05"), fmt.Sprintf(format, args...))
}

func file() (string, error) {
	// GOTTA_STATE points the state file elsewhere (tests).
	if p := os.Getenv("GOTTA_STATE"); p != "" {
		return p, nil
	}
	dir, err := config.Dir()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return filepath.Join(dir, "workspace.json"), nil
}

// Save writes w's state. The app calls it when the window closes.
// Detached panes come home first so they persist and close as leaves.
func (w *Workspace) Save() error {
	w.RedockAll()
	return SaveWindows(nil, []*Workspace{w})
}

// PackTabs is a window's tabs in saved form. A window takes this before
// its panes are torn down, so its tabs come back with the rest even
// though the window itself is gone.
func PackTabs(w *Workspace) []TabState {
	if w == nil {
		return nil
	}
	out := make([]TabState, 0, len(w.Tabs))
	for _, t := range w.Tabs {
		out = append(out, packTab(w, t))
	}
	return out
}

// SaveWindows writes the state the app restores next launch: every
// window's tabs, in the first window's list and chrome. Restore opens one
// window, so a tab torn into a window of its own comes back beside the
// rest instead of vanishing. The app calls it as each window closes.
func SaveWindows(closed []TabState, wss []*Workspace) error {
	p, err := file()
	if err != nil {
		return err
	}
	out := WinState{}
	if len(wss) > 0 {
		if first := wss[0]; first != nil {
			out.Explorer = first.explorerOpen
			out.ExplorerSet = true
			if first.explorer != nil {
				out.ExplorerW = first.explorer.width
			}
			// The space the strip shows, not just the field it is kept
			// in: a window that never switched spaces has it empty, and
			// restore would then land wherever the tabs happen to be.
			out.Cur = first.curSpaceKey()
			for _, sp := range first.ownSpacesForAll() {
				out.Spaces = append(out.Spaces, SpaceState{
					Machine: "", ID: sp.ID, Name: sp.Name, Color: sp.Color})
			}
		}
	}
	// Windows that closed during this run come first: their tabs are
	// already packed, and restore flattens everything into one window
	// anyway.
	out.Tabs = append(out.Tabs, closed...)
	seen := map[string]bool{}
	for _, ws := range wss {
		if ws == nil {
			continue
		}
		for _, ss := range ws.sourceStates() {
			if seen[ss.Key] {
				continue
			}
			seen[ss.Key] = true
			out.Sources = append(out.Sources, ss)
		}
		for _, t := range ws.Tabs {
			// The first window's active tab is the one restore shows.
			if ws == wss[0] && t == ws.ActiveTab() {
				out.Active = len(out.Tabs)
			}
			out.Tabs = append(out.Tabs, packTab(ws, t))
		}
		// Held tabs belong to offline remote sources that did not finish
		// coming back before quit; keep them so the next launch still has them.
		out.Tabs = append(out.Tabs, ws.held...)
	}
	b, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, b, 0o644)
}

// Load reads the saved state, nil when absent or corrupt.
func Load() *WinState {
	p, err := file()
	if err != nil {
		return nil
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	var s WinState
	if err := json.Unmarshal(b, &s); err != nil {
		restoreLog("load %s: %v", p, err)
		return nil
	}
	if len(s.Tabs) == 0 {
		restoreLog("load %s: no tabs", p)
		return nil
	}
	restoreLog("load %s: %d tabs, active=%d", p, len(s.Tabs), s.Active)
	for i, t := range s.Tabs {
		where := "local"
		if t.HC != nil {
			where = fmt.Sprintf("client wsl=%q machine=%q via=%q", t.HC.Wsl, t.HC.Machine, t.HC.Via)
		}
		restoreLog("  saved %d: %q (%s)", i, t.Rename, where)
	}
	return &s
}

// packTab is a tab's saved form. A client tab's panes are the core's
// terminals, not this window's shells: saving them as cwds would reopen
// a pile of local shells on restart, so a client keeps the core it was
// watching instead, and finds the terminals again by dialing it.
func packTab(ws *Workspace, t *Tab) TabState {
	st := TabState{Rename: t.Rename, Named: t.named, Color: t.Color, Pinned: t.Pinned, Space: t.Space}
	if hu := ws.hcTabState(t); hu != nil {
		st.HC = &HCTabState{
			Label:   hu.label,
			Machine: hu.opts.Machine,
			Via:     hu.opts.Via,
			Wsl:     hu.opts.Wsl,
			Session: hu.opts.Session,
			Bin:     hu.opts.Bin,
		}
		hu.ensureTabs()
		hu.stash()
		for _, g := range hu.tabs {
			grp := HCTabGroup{Name: g.name, Num: g.num}
			for _, term := range hu.tabTerms(g) {
				grp.Addrs = append(grp.Addrs, term.Address)
			}
			st.HC.Groups = append(st.HC.Groups, grp)
		}
		st.HC.Cur, st.HC.Next = hu.cur, hu.nextNum
		return st
	}
	st.Root = packNode(t.Root)
	return st
}

func packNode(n *PaneNode) *NodeState {
	if n == nil {
		return nil
	}
	if n.Leaf != nil {
		if ep, ok := n.Leaf.(*editorpane.Pane); ok {
			return &NodeState{Files: ep.Paths(), Active: ep.ActivePath()}
		}
		st := &NodeState{Cwd: n.Leaf.CWD(), Source: n.Source}
		if n.Source != "" {
			// A source pane is a stream: the shell it runs here is an
			// attach client, and saving that as the pane's shell would
			// reopen it as a local one.
			st.Term = hcPaneAddr(n.Leaf)
			return st
		}
		if tp, ok := n.Leaf.(*termview.Pane); ok {
			st.Shell = tp.Sess.ShellID()
			st.SSHHost = tp.Sess.SSHHost
			st.SSHArgs = tp.Sess.SSHArgs
		}
		return st
	}
	return &NodeState{Dir: n.Dir, Percent: n.Percent, Ch: [2]*NodeState{packNode(n.Ch[0]), packNode(n.Ch[1])}}
}

// Apply builds the workspace from a saved state (Load): one pane per
// leaf with its shell started in the saved cwd. Restored tabs replace
// the startup tab — a saved session shouldn't open with a spare local
// tab next to it; when nothing restores, the startup tab stays.
func (w *Workspace) Apply(s *WinState) {
	keep := len(w.Tabs)
	// Legacy workspace.json migration: fold per-machine spaces (<wsl:d>/main,
	// <ssh:h>/main, <herdr>/sp..., <herdr>/_) into Workspace-First local
	// groups or the default "/main" space.
	spaceMap := map[string]string{}
	for _, sp := range s.Spaces {
		oldKey := spaceKey(sp.Machine, sp.ID)
		if sp.ID == "" || sp.ID == localSpaceID {
			spaceMap[oldKey] = spaceKey("", localSpaceID)
			continue
		}
		migrated := w.addOwnSpaceMigrated(sp.ID, sp.Name, sp.Color)
		spaceMap[oldKey] = migrated.Key
	}
	migrateSpace := func(raw string) string {
		if raw == "" {
			return spaceKey("", localSpaceID)
		}
		if mapped, ok := spaceMap[raw]; ok {
			return mapped
		}
		if w.spaceOf(raw) != nil {
			return raw
		}
		return spaceKey("", localSpaceID)
	}
	// The machines come first: a tab of their panes cannot be rebuilt
	// until there is something to attach to.
	for _, ss := range s.Sources {
		if w.srcs.get(ss.Key) == nil {
			w.restoreSource(ss)
		}
	}
	for _, ts := range s.Tabs {
		if ts.HC != nil {
			w.restoreLegacyHC = true
			continue
		}
		if ts.Root == nil {
			continue
		}
		ts.Space = migrateSpace(ts.Space)
		// A tab whose machine is not up yet waits for it: rebuilding it
		// now would make local shells of its panes.
		held := false
		for _, key := range tabSourceKeys(ts.Root) {
			if !sourceReady(w.srcs.get(key)) {
				w.holdTab(ts)
				held = true
				break
			}
		}
		if held {
			continue
		}
		root, err := w.rebuild(ts.Root)
		if err != nil {
			continue
		}
		t := &Tab{Rename: ts.Rename, Color: ts.Color, Pinned: ts.Pinned, Space: ts.Space, Root: root, Focused: firstLeaf(root), bounds: map[*PaneNode]ui.Rect{}}
		t.Space = w.spaceForTab(t.Space, t)
		w.wireSpecExit(t, root)
		w.Tabs = append(w.Tabs, t)
	}
	if len(w.Tabs) > keep {
		for _, t := range w.Tabs[:keep] {
			for _, l := range t.Leaves() {
				l.Leaf.Close()
			}
		}
		w.Tabs = w.Tabs[keep:]
		w.startupTabs = 0
	} else if len(w.held) > 0 {
		// The startup tab waits for the tabs still on their way: they
		// replace it when they arrive, and dropping it now would leave
		// an empty window in the meantime.
		w.startupTabs = keep
	}
	if s.Cur != "" {
		cur := migrateSpace(s.Cur)
		if w.spaceOf(cur) != nil {
			w.useSpace(cur)
		}
	}
	// The navigator is where a window starts: its spaces drive the strip,
	// so it comes up open on the outline — unless the person closed it
	// and the save says so, in which case the strip's own space chip is
	// the way back. A save from before that choice was recorded opens
	// the sidebar, which is what "first use" means here.
	w.explorerOpen = !s.ExplorerSet || s.Explorer
	w.sideView = sideOutline
	// A client tab is navigated from the outline and from nowhere else:
	// restoring one with the sidebar away leaves a window that says
	// "herdr" and shows nowhere to look.
	for _, t := range w.Tabs {
		if w.hcTabState(t) != nil {
			w.explorerOpen = true
			break
		}
	}
	restoreLog("apply: %d tabs, active=%d explorer=%v", len(w.Tabs), w.Active, w.explorerOpen)
	for i, t := range w.Tabs {
		restoreLog("  tab %d: %q leaves=%d", i, t.Title(), len(t.Leaves()))
	}
	if s.ExplorerW > 4 && s.ExplorerW < 96 {
		w.explorer = w.newExplorer()
		w.explorer.width = s.ExplorerW
	}
	if len(w.Tabs) > 0 {
		// The active tab has to be one the strip shows: a save whose
		// active tab sat in another space (an older build could keep the
		// two apart) would draw panes under the wrong space's tabs.
		if s.Active >= 0 && s.Active < len(w.Tabs) && w.tabSpace(w.Tabs[s.Active]) == w.curSpaceKey() {
			w.Activate(s.Active)
		} else if vis := w.spaceTabs(w.curSpaceKey()); len(vis) > 0 {
			w.Activate(vis[0])
		}
	}
}

// rebuild expands a saved node, making a pane per leaf.
func (w *Workspace) rebuild(n *NodeState) (*PaneNode, error) {
	if n == nil {
		return nil, errEmpty
	}
	if n.Ch[0] == nil && n.Ch[1] == nil {
		if len(n.Files) > 0 {
			ep := editorpane.New(w.CurrentTheme())
			w.wireEditorPane(ep)
			for _, p := range n.Files {
				_ = ep.OpenFile(p, 0, 0) // missing files are skipped
			}
			if n.Active != "" {
				_ = ep.OpenFile(n.Active, 0, 0)
			}
			if len(ep.Paths()) == 0 {
				return nil, errEmpty // nothing left to restore
			}
			return &PaneNode{Leaf: ep}, nil
		}
		if n.SSHHost != "" {
			pane, err := w.makeSSHPane(n.SSHHost, n.SSHArgs)
			if err != nil {
				return nil, err
			}
			return &PaneNode{Leaf: pane}, nil
		}
		if n.Source != "" {
			src := w.srcs.get(n.Source)
			dial, ok := src.(interface{ Dial() hc.Options })
			if src == nil || !ok || n.Term == "" {
				return nil, errEmpty
			}
			// A saved pane whose terminal went away while the window
			// was closed comes back as its place, not as hc's error:
			// it fills itself with a terminal where it sat.
			if hs, ok := src.(*herdrSource); ok && hs.Missing(n.Term) {
				return &PaneNode{Leaf: w.newMissingPane(hs, n.Term, n.Cwd), Source: n.Source}, nil
			}
			p, err := hcBridgePane(w, dial.Dial(), n.Term, 0, 0)
			if err != nil {
				return nil, err
			}
			return &PaneNode{Leaf: p, Source: n.Source}, nil
		}
		sh := n.Shell
		if sh == "" {
			sh = w.Shell
		}
		pane, err := w.newPaneIn(sh, n.Cwd)
		if err != nil {
			return nil, err
		}
		return &PaneNode{Leaf: pane}, nil
	}
	a, aerr := w.rebuild(n.Ch[0])
	b, berr := w.rebuild(n.Ch[1])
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
	pct := n.Percent
	if pct <= 0 || pct >= 100 {
		pct = 50
	}
	return &PaneNode{Dir: n.Dir, Percent: pct, Ch: [2]*PaneNode{a, b}}, nil
}

var errEmpty = errNoNode{}

type errNoNode struct{}

func (errNoNode) Error() string { return "workspace: empty node" }

// wireExit hooks every leaf's exit to pane close.
func (w *Workspace) wireExit(t *Tab, n *PaneNode) {
	if n == nil {
		return
	}
	if n.Leaf != nil {
		p := n.Leaf
		p.OnExit(func() { w.post(func() { w.paneExited(t, p) }) })
		return
	}
	w.wireExit(t, n.Ch[0])
	w.wireExit(t, n.Ch[1])
}
