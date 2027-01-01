package workspace

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcli"
	"gotta/internal/agentproto"
	"gotta/internal/config"
	"gotta/internal/editorpane"
	"gotta/internal/settings"
	"gotta/internal/termview"
)

// Persisted layout, written to workspace.json on quit: every window's
// tabs, pane trees with split percents, each pane's cwd, tab renames and
// colors, and the active tab. Blocks are not restored. Editor panes
// reopen their files; the explorer's open state and width persist.
type WinState struct {
	Tabs   []TabState `json:"tabs"`
	Active int        `json:"active"`
	// Spaces are the normal work areas the user made, and Cur is the one
	// the strip showed.
	Spaces    []SpaceState `json:"spaces,omitempty"`
	Cur       string       `json:"cur,omitempty"`
	Explorer  bool         `json:"explorer,omitempty"`
	ExplorerW float32      `json:"explorer_w,omitempty"`
	// ExplorerSet marks Explorer as the user's own choice. Without it a
	// save that has the field false is one from before the sidebar
	// opened by itself, and restoring it would start the window with
	// the navigator hidden for no reason the person gave.
	ExplorerSet bool         `json:"explorer_set,omitempty"`
	RightOpen   bool         `json:"right_open,omitempty"`
	RightPage   int          `json:"right_page,omitempty"`
	RightW      float32      `json:"right_w,omitempty"`
	Projects    []ProjectRef `json:"projects,omitempty"`
}

// SpaceState is one normal workspace as saved: the machine it sits on,
// its id there, and the name the user gave it.
type SpaceState struct {
	Machine string `json:"machine,omitempty"`
	ID      string `json:"id,omitempty"`
	Name    string `json:"name,omitempty"`
	Color   string `json:"color,omitempty"`
}

// TabState is a tab's rename, color, pin and pane tree.
type TabState struct {
	Rename     string     `json:"rename,omitempty"`
	Named      bool       `json:"named,omitempty"` // the person named the tab
	Color      string     `json:"color,omitempty"`
	Pinned     bool       `json:"pinned,omitempty"`
	Space      string     `json:"space,omitempty"` // the work area the tab belongs to
	SpaceName  string     `json:"-"`
	SpaceColor string     `json:"-"`
	Root       *NodeState `json:"root,omitempty"`
}

// NodeState is a persisted PaneNode: a leaf (Ch empty) carries the
// pane's cwd and shell; a split its direction and percent. An editor
// leaf carries its open file paths and the focused one; an SSH leaf
// the connect spec and extra args so it reopens on the remote.
type NodeState struct {
	Cwd          string        `json:"cwd,omitempty"`
	Shell        string        `json:"shell,omitempty"` // "pwsh", "wsl:<distro>"; "" is the default
	SSHHost      string        `json:"ssh_host,omitempty"`
	SSHArgs      []string      `json:"ssh_args,omitempty"`
	DaemonHost       string        `json:"daemon_host,omitempty"`
	DaemonPaneID     string        `json:"daemon_pane_id,omitempty"`
	DaemonAgentID    string        `json:"daemon_agent_id,omitempty"`
	DaemonLabel      string        `json:"daemon_label,omitempty"`
	AgentID          string        `json:"agent_id,omitempty"`
	AgentResumeToken string        `json:"agent_resume_token,omitempty"`
	AgentModel       string        `json:"agent_model,omitempty"`
	AgentThinking    string        `json:"agent_thinking,omitempty"`
	AgentYolo        bool          `json:"agent_yolo,omitempty"`
	AgentSnapshotID  string        `json:"agent_snapshot_id,omitempty"`
	TargetID         string        `json:"target_id,omitempty"`
	Dir          int           `json:"dir,omitempty"`
	Percent      float32       `json:"percent,omitempty"`
	Ch           [2]*NodeState `json:"ch,omitempty"`
	Files        []string      `json:"files,omitempty"`
	Active       string        `json:"active_file,omitempty"`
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
		if isUtilityTab(t) {
			continue
		}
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
			out.RightOpen = first.rightOpen
			out.RightPage = first.rightPage
			out.RightW = first.rightWidth
			first.dedupeProjects()
			out.Projects = append(out.Projects, first.projects...)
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
	keepSnaps := map[string]bool{}
	for _, ts := range closed {
		collectSnapshotIDs(ts.Root, keepSnaps)
	}
	for _, ws := range wss {
		if ws == nil {
			continue
		}
		for _, t := range ws.Tabs {
			if isUtilityTab(t) {
				continue
			}
			// The first window's active tab is the one restore shows.
			if ws == wss[0] && t == ws.ActiveTab() {
				out.Active = len(out.Tabs)
			}
			out.Tabs = append(out.Tabs, packTabWithKeep(ws, t, keepSnaps))
		}
	}
	pruneAgentTranscripts(keepSnaps)
	b, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, b, 0o644)
}

func collectSnapshotIDs(n *NodeState, keep map[string]bool) {
	if n == nil {
		return
	}
	if n.AgentSnapshotID != "" {
		keep[n.AgentSnapshotID] = true
	}
	collectSnapshotIDs(n.Ch[0], keep)
	collectSnapshotIDs(n.Ch[1], keep)
}

func restoredSessionsDir() (string, error) {
	p, err := file()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(p), "restored-sessions"), nil
}

func safeSnapshotID(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
		if b.Len() >= 64 {
			break
		}
	}
	if b.Len() == 0 {
		return ""
	}
	return b.String()
}

func deriveSnapshotID(daemonAgentID, sessionID, targetID, agentID, cwd string, startedAt time.Time) string {
	if s := safeSnapshotID(daemonAgentID); s != "" {
		return "ag-" + s
	}
	if s := safeSnapshotID(sessionID); s != "" {
		return "sid-" + s
	}
	sum := sha1.Sum([]byte(fmt.Sprintf("%s|%s|%s|%d", targetID, agentID, cwd, startedAt.UnixNano())))
	return "tmp-" + hex.EncodeToString(sum[:8])
}

func saveAgentTranscript(id string, entries []agentproto.Entry) {
	id = safeSnapshotID(id)
	if id == "" || len(entries) == 0 {
		return
	}
	dir, err := restoredSessionsDir()
	if err != nil {
		return
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	const maxEntries = 200
	src := entries
	if len(src) > maxEntries {
		src = src[len(src)-maxEntries:]
	}
	cp := make([]agentproto.Entry, len(src))
	for i, e := range src {
		cp[i] = e
		if len(e.Images) > 0 {
			imgs := make([]agentproto.ImageBlock, len(e.Images))
			for j, im := range e.Images {
				if len(im.DataBase64) > 64*1024 {
					im.DataBase64 = ""
				}
				imgs[j] = im
			}
			cp[i].Images = imgs
		}
	}
	b, err := json.Marshal(cp)
	if err != nil {
		return
	}
	_ = os.WriteFile(filepath.Join(dir, id+".json"), b, 0o600)
}

func loadAgentTranscript(id string) []agentproto.Entry {
	id = safeSnapshotID(id)
	if id == "" {
		return nil
	}
	dir, err := restoredSessionsDir()
	if err != nil {
		return nil
	}
	b, err := os.ReadFile(filepath.Join(dir, id+".json"))
	if err != nil {
		return nil
	}
	var out []agentproto.Entry
	if json.Unmarshal(b, &out) != nil {
		return nil
	}
	const maxLoadedEntries = 200
	if len(out) > maxLoadedEntries {
		kept := make([]agentproto.Entry, maxLoadedEntries)
		copy(kept, out[len(out)-maxLoadedEntries:])
		out = kept
	}
	return out
}

func pruneAgentTranscripts(keep map[string]bool) {
	dir, err := restoredSessionsDir()
	if err != nil {
		return
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, ent := range ents {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".json") {
			continue
		}
		id := strings.TrimSuffix(ent.Name(), ".json")
		if !keep[id] {
			_ = os.Remove(filepath.Join(dir, ent.Name()))
		}
	}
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
	if len(s.Tabs) == 0 && len(s.Projects) == 0 {
		restoreLog("load %s: no tabs", p)
		return nil
	}
	restoreLog("load %s: %d tabs, active=%d", p, len(s.Tabs), s.Active)
	for i, t := range s.Tabs {
		restoreLog("  saved %d: %q", i, t.Rename)
	}
	return &s
}

// packTab is a tab's saved form.
func packTab(_ *Workspace, t *Tab) TabState {
	return packTabWithKeep(nil, t, nil)
}

func packTabWithKeep(_ *Workspace, t *Tab, keep map[string]bool) TabState {
	st := TabState{Rename: t.Rename, Named: t.named, Color: t.Color, Pinned: t.Pinned, Space: t.Space}
	st.Root = packNodeWithKeep(t.Root, keep)
	return st
}

func packNode(n *PaneNode) *NodeState {
	return packNodeWithKeep(n, nil)
}

func packNodeWithKeep(n *PaneNode, keep map[string]bool) *NodeState {
	if n == nil {
		return nil
	}
	if n.Leaf != nil {
		if lp, ok := n.Leaf.(*LazyTerminalPane); ok {
			cp := lp.State
			return &cp
		}
		if ep, ok := n.Leaf.(*editorpane.Pane); ok {
			return &NodeState{Files: ep.Paths(), Active: ep.ActivePath()}
		}
		st := &NodeState{
			Cwd:           n.Leaf.CWD(),
			DaemonHost:    n.DaemonHost,
			DaemonPaneID:  n.DaemonPaneID,
			DaemonAgentID: n.DaemonAgentID,
			DaemonLabel:   n.DaemonLabel,
			TargetID:      n.TargetID,
		}
		if st.Cwd == "" {
			st.Cwd = n.DaemonCwd
		}
		if ap, ok := n.Leaf.(*AgentSessionPane); ok {
			st.AgentID = ap.AgentID
			if ap.CustomLabel != "" {
				st.DaemonLabel = ap.CustomLabel
			}
			if ap.CWD() != "" {
				st.Cwd = ap.CWD()
			}
			if st.TargetID == "" {
				st.TargetID = ap.TargetID
			}
			if ap.sleeping && ap.sleepSaved != nil {
				sv := ap.sleepSaved
				if strings.TrimSpace(sv.ResumeToken) != "" {
					st.AgentResumeToken = sv.ResumeToken
				}
				if sv.Model != "" {
					st.AgentModel = sv.Model
				}
				if sv.ThinkingLevel != "" {
					st.AgentThinking = sv.ThinkingLevel
				}
				st.AgentYolo = sv.Yolo
				if len(sv.Entries) > 0 {
					snapID := deriveSnapshotID("", sv.SessionID, st.TargetID, st.AgentID, st.Cwd, sv.StartedAt)
					st.AgentSnapshotID = snapID
					if keep != nil {
						saveAgentTranscript(snapID, sv.Entries)
						keep[snapID] = true
					}
				}
			} else if ap.Sess != nil {
				snap := ap.Sess.Snapshot()
				if pre, ok := agentcli.FindPreset(ap.AgentID); ok && pre.ResumeByFile && strings.TrimSpace(snap.SessionFile) != "" {
					st.AgentResumeToken = strings.TrimSpace(snap.SessionFile)
				} else if strings.TrimSpace(snap.SessionID) != "" {
					st.AgentResumeToken = strings.TrimSpace(snap.SessionID)
				} else if n.pendingRestore != nil && strings.TrimSpace(n.pendingRestore.AgentResumeToken) != "" {
					st.AgentResumeToken = strings.TrimSpace(n.pendingRestore.AgentResumeToken)
				}
				st.AgentModel = snap.Usage.Model
				st.AgentThinking = snap.ThinkingLevel
				st.AgentYolo = snap.Yolo
				if len(snap.Entries) > 0 {
					snapID := deriveSnapshotID(n.DaemonAgentID, snap.SessionID, st.TargetID, st.AgentID, st.Cwd, snap.StartedAt)
					st.AgentSnapshotID = snapID
					if keep != nil {
						saveAgentTranscript(snapID, snap.Entries)
						keep[snapID] = true
					}
				}
				if strings.TrimSpace(snap.SessionID) != "" {
					agentproto.DefaultHistory().Record(agentproto.SavedSession{
						AgentID:         st.AgentID,
						SessionID:       snap.SessionID,
						ParentSessionID: snap.ParentSessionID,
						SessionFile:     snap.SessionFile,
						TargetID:        st.TargetID,
						Cwd:             st.Cwd,
						Title:           st.DaemonLabel,
						Model:           snap.Usage.Model,
						MessageCount:    len(snap.Entries),
						UpdatedAt:       time.Now(),
						Source:          "gotta",
					})
				}
			}
		}
		if tp, ok := n.Leaf.(*termview.Pane); ok {
			st.Shell = tp.Sess.ShellID()
			st.SSHHost = tp.Sess.SSHHost
			st.SSHArgs = tp.Sess.SSHArgs
		}
		return st
	}
	return &NodeState{Dir: n.Dir, Percent: n.Percent, Ch: [2]*NodeState{packNodeWithKeep(n.Ch[0], keep), packNodeWithKeep(n.Ch[1], keep)}}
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
	targetCurSpace := w.curSpaceKey()
	if s.Cur != "" {
		cur := migrateSpace(s.Cur)
		if w.spaceOf(cur) != nil {
			targetCurSpace = cur
		}
	}
	lazyEnabled := settings.Current().Values().LazyRestoreTerminals
	wantActive := -1
	if s.Active >= 0 && s.Active < len(s.Tabs) && migrateSpace(s.Tabs[s.Active].Space) == targetCurSpace {
		wantActive = s.Active
	} else {
		for idx, ts := range s.Tabs {
			if ts.Root != nil && migrateSpace(ts.Space) == targetCurSpace {
				wantActive = idx
				break
			}
		}
	}
	seenAgents := map[string]bool{}
	seenResumes := map[string]bool{}
	for tabIdx, ts := range s.Tabs {
		if ts.Root == nil {
			continue
		}
		// Deduplicate single-leaf tabs pointing to the exact same daemon agent or resume file
		// (e.g. saved by an earlier build whose concurrent reconnects spawned duplicate tabs).
		if ts.Root.Ch[0] == nil && ts.Root.Ch[1] == nil {
			if id := strings.TrimSpace(ts.Root.DaemonAgentID); id != "" {
				host := strings.TrimSpace(ts.Root.DaemonHost)
				if host == "" {
					host = "local"
				}
				k := host + "\x00" + id
				if seenAgents[k] {
					restoreLog("  skip duplicate daemon agent tab %q (%s)", ts.Rename, k)
					continue
				}
				seenAgents[k] = true
			}
			if tok := strings.TrimSpace(ts.Root.AgentResumeToken); tok != "" && strings.TrimSpace(ts.Root.AgentID) != "" {
				tgt := strings.TrimSpace(ts.Root.TargetID)
				if tgt == "" {
					tgt = "local"
				}
				k := tgt + "\x00" + strings.TrimSpace(ts.Root.AgentID) + "\x00" + tok
				if seenResumes[k] {
					restoreLog("  skip duplicate resumed agent tab %q (%s)", ts.Rename, k)
					continue
				}
				seenResumes[k] = true
			}
		}
		ts.Space = migrateSpace(ts.Space)
		root, err := w.rebuildNode(ts.Root, lazyEnabled && tabIdx != wantActive)
		if err != nil {
			continue
		}
		t := &Tab{Rename: ts.Rename, Color: ts.Color, Pinned: ts.Pinned, Space: ts.Space, Root: root, Focused: firstLeaf(root), bounds: map[*PaneNode]ui.Rect{}}
		t.Space = w.spaceForTab(t.Space, t)
		w.wireExit(t, root)
		w.Tabs = append(w.Tabs, t)
	}
	if len(w.Tabs) > keep {
		for _, t := range w.Tabs[:keep] {
			for _, l := range t.Leaves() {
				l.Leaf.Close()
			}
		}
		w.Tabs = w.Tabs[keep:]
	}
	if s.Cur != "" {
		cur := migrateSpace(s.Cur)
		if w.spaceOf(cur) != nil {
			w.useSpace(cur)
		}
	}
	w.explorerOpen = !s.ExplorerSet || s.Explorer
	w.sideView = sideOutline
	for _, pr := range s.Projects {
		w.AddProject(pr.TargetID, pr.Dir)
	}
	w.rightOpen = s.RightOpen
	switch s.RightPage {
	case rightGit, rightPerf:
		w.rightPage = s.RightPage
	default:
		w.rightPage = rightFiles
	}
	if s.RightW > 10 && s.RightW < 60 {
		w.rightWidth = s.RightW
	} else if w.rightWidth == 0 {
		w.rightWidth = 26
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

// rebuild expands a saved node eagerly, making a pane per leaf.
func (w *Workspace) rebuild(n *NodeState) (*PaneNode, error) {
	return w.rebuildNode(n, false)
}

func (w *Workspace) rebuildNode(n *NodeState, lazy bool) (*PaneNode, error) {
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
		if n.DaemonAgentID != "" {
			if node := w.tryRebuildDaemonAgentLeaf(n); node != nil {
				return node, nil
			}
		}
		if n.AgentID != "" {
			if node := w.tryRebuildAgentResumeLeaf(n); node != nil {
				return node, nil
			}
		}
		if lazy {
			return &PaneNode{
				Leaf:         newLazyTerminalPane(w, *n),
				TargetID:     n.TargetID,
				DaemonHost:   n.DaemonHost,
				DaemonPaneID: n.DaemonPaneID,
				DaemonLabel:  n.DaemonLabel,
				DaemonCwd:    n.Cwd,
			}, nil
		}
		return w.rebuildTerminalLeaf(n)
	}
	a, aerr := w.rebuildNode(n.Ch[0], lazy)
	b, berr := w.rebuildNode(n.Ch[1], lazy)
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

func (w *Workspace) rebuildTerminalLeaf(n *NodeState) (*PaneNode, error) {
	if n.DaemonPaneID != "" {
		if node := w.tryRebuildDaemonLeaf(n); node != nil {
			return node, nil
		}
	}
	if n.SSHHost != "" {
		pane, err := w.makeSSHPaneIn(n.SSHHost, n.SSHArgs, n.Cwd)
		if err != nil {
			return nil, err
		}
		return &PaneNode{Leaf: pane}, nil
	}
	sh := n.Shell
	if sh == "" {
		sh = w.Shell
	}
	pane, err := w.newPaneIn(sh, n.Cwd)
	if err != nil {
		return nil, err
	}
	if tp, ok := pane.(*termview.Pane); ok && tp.Sess != nil && n.Cwd != "" {
		tp.Sess.SetInitialCWD(n.Cwd)
	}
	return &PaneNode{Leaf: pane, TargetID: n.TargetID}, nil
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
		if _, isStruct := p.(*AgentSessionPane); !isStruct {
			p.OnExit(func() { w.post(func() { w.paneExited(t, p) }) })
		}
		return
	}
	w.wireExit(t, n.Ch[0])
	w.wireExit(t, n.Ch[1])
}
