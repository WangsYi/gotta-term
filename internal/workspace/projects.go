package workspace

import (
	"path/filepath"
	"sort"
	"strings"

	"gotta/internal/daemon"
	"gotta/internal/editorpane"
	"gotta/internal/termview"
)

// ProjectRef identifies a workspace project folder anchored on an environment
// ("local", "wsl:<distro>", or "ssh:<host>") for Kettu's Project-first sidebar.
type ProjectRef struct {
	TargetID string `json:"target_id"`
	Dir      string `json:"dir"`
	Name     string `json:"name,omitempty"`
}

type sidebarSession struct {
	tabIdx     int
	tab        *Tab
	node       *PaneNode
	title      string
	agentID    string
	state      string // "", "blocked", "working", "done", "error", "idle"
	leafCount  int
	pinned     bool
	daemonHost string
	daemonPane *daemon.PaneInfo
	projectKey string
}

type sidebarProject struct {
	key        string
	targetID   string
	dir        string
	name       string
	envLabel   string
	explicit   bool
	sessions   []sidebarSession
	background []sidebarSession
}

func projectKey(targetID, dir string) string {
	t := strings.TrimSpace(targetID)
	if t == "" {
		t = "local"
	}
	d := normalizeProjectDir(t, dir)
	return strings.ToLower(t) + "\x00" + strings.ToLower(d)
}

func normalizeProjectDir(targetID, dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		if targetID == "local" || targetID == "" {
			return "."
		}
		return "~"
	}
	if targetID == "" || targetID == "local" {
		cleaned := filepath.Clean(dir)
		return cleaned
	}
	norm := strings.ReplaceAll(dir, `\`, `/`)
	if norm == "~/" {
		return "~"
	}
	if norm != "/" {
		norm = strings.TrimRight(norm, `/`)
		if norm == "" {
			norm = "/"
		}
	}
	return norm
}

func projectDisplayName(targetID, dir string) string {
	norm := normalizeProjectDir(targetID, dir)
	switch norm {
	case "", ".":
		return "Local"
	case "~":
		return "~"
	case "/":
		return "/"
	}
	slash := strings.ReplaceAll(norm, `\`, `/`)
	slash = strings.TrimRight(slash, `/`)
	if idx := strings.LastIndex(slash, "/"); idx >= 0 && idx+1 < len(slash) {
		return slash[idx+1:]
	}
	if len(slash) == 2 && slash[1] == ':' {
		return slash + `\`
	}
	return norm
}

func shortProjectEnvLabel(targetID string) string {
	switch {
	case targetID == "" || targetID == "local":
		return ""
	case strings.HasPrefix(targetID, "wsl:"):
		return "WSL:" + strings.TrimPrefix(targetID, "wsl:")
	case strings.HasPrefix(targetID, "ssh:"):
		return "@" + strings.TrimPrefix(targetID, "ssh:")
	default:
		return targetID
	}
}

// AddProject registers (targetID, dir) in the sidebar's Projects list if not
// already present.
func (w *Workspace) AddProject(targetID, dir string) {
	if targetID == "" {
		targetID = "local"
	}
	norm := normalizeProjectDir(targetID, dir)
	if norm == "" || norm == "." {
		return
	}
	k := projectKey(targetID, norm)
	for _, p := range w.projects {
		if projectKey(p.TargetID, p.Dir) == k {
			return
		}
	}
	w.projects = append(w.projects, ProjectRef{
		TargetID: targetID,
		Dir:      norm,
		Name:     projectDisplayName(targetID, norm),
	})
	w.changed()
}

// RemoveProject removes an explicitly pinned project from the sidebar list.
func (w *Workspace) RemoveProject(targetID, dir string) {
	k := projectKey(targetID, dir)
	out := w.projects[:0]
	for _, p := range w.projects {
		if projectKey(p.TargetID, p.Dir) != k {
			out = append(out, p)
		}
	}
	w.projects = out
	w.changed()
}

// projectFoldKey returns the fold map key for a Project row in the sidebar.
func projectFoldKey(p sidebarProject) string {
	return "project:" + p.key
}

func isUtilityLeaf(p PaneContent) bool {
	if p == nil {
		return true
	}
	switch p.(type) {
	case *NewSessionPane, *OverviewPane, *AgentsPane, *SettingsPane, *SwarmPane, *MCPHubPane:
		return true
	}
	return false
}

func isUtilityTab(t *Tab) bool {
	if t == nil || t.Root == nil {
		return true
	}
	leaves := t.Leaves()
	if len(leaves) == 0 {
		return true
	}
	for _, l := range leaves {
		if !isUtilityLeaf(l.Leaf) {
			return false
		}
	}
	return true
}

func (w *Workspace) leafTargetAndDir(n *PaneNode) (targetID, dir string) {
	targetID = "local"
	if n == nil || n.Leaf == nil {
		return targetID, ""
	}
	if n.TargetID != "" {
		targetID = n.TargetID
	} else if n.DaemonHost != "" && n.DaemonHost != "local" {
		targetID = "ssh:" + n.DaemonHost
	}
	dir = strings.TrimSpace(n.Leaf.CWD())
	if dir == "" {
		dir = strings.TrimSpace(n.DaemonCwd)
	}
	if dir == "" && n.DaemonPaneID != "" && w.daemon != nil {
		h := n.DaemonHost
		if h == "" {
			h = "local"
		}
		if snap, ok := w.daemon.snaps[h]; ok {
			for _, pi := range snap.Panes {
				if pi.ID == n.DaemonPaneID && strings.TrimSpace(pi.Cwd) != "" {
					dir = strings.TrimSpace(pi.Cwd)
					break
				}
			}
		}
	}
	switch p := n.Leaf.(type) {
	case *AgentSessionPane:
		if p.TargetID != "" {
			targetID = p.TargetID
		}
	case *termview.Pane:
		if p.Sess != nil {
			if p.Sess.SSHHost != "" {
				targetID = "ssh:" + p.Sess.SSHHost
			} else if ih := p.Sess.InlineSSH(); ih != nil && ih.Host != "" {
				targetID = "ssh:" + ih.Host
			} else if strings.HasPrefix(p.Sess.ShellID(), "wsl:") {
				targetID = p.Sess.ShellID()
			}
		}
	case *editorpane.Pane:
		if strings.HasPrefix(strings.ReplaceAll(dir, `\`, `/`), "//wsl.localhost/") {
			rest := strings.TrimPrefix(strings.ReplaceAll(dir, `\`, `/`), "//wsl.localhost/")
			if d, pth, ok := strings.Cut(rest, "/"); ok && d != "" {
				targetID = "wsl:" + d
				dir = "/" + pth
			}
		}
	}
	return targetID, normalizeProjectDir(targetID, dir)
}

func (w *Workspace) sessionSummaryForTab(tabIdx int, t *Tab) (sess sidebarSession, projTarget, projDir string) {
	n := t.Focused
	if n == nil {
		leaves := t.Leaves()
		if len(leaves) > 0 {
			n = leaves[0]
		}
	}
	targetID, dir := w.leafTargetAndDir(n)
	title := strings.TrimSpace(t.Title())
	var agID, state string
	if n != nil {
		if ag := w.navAgentFor(t, n); ag != nil {
			agID = ag.name
			state = ag.state
			if title == "" || strings.EqualFold(title, "shell") {
				title = ag.name
			}
		}
		if title == "" && n.DaemonLabel != "" {
			title = n.DaemonLabel
		}
		if agID == "" && n.DaemonLabel != "" {
			if _, ok := findPresetOrAlias(n.DaemonLabel); ok {
				agID = strings.ToLower(n.DaemonLabel)
			}
		}
	}
	if title == "" {
		title = projectDisplayName(targetID, dir)
	}
	projName := projectDisplayName(targetID, dir)
	if t.Rename == "" && (n == nil || n.DaemonLabel == "") && agID == "" && strings.EqualFold(title, projName) {
		title = "Terminal"
	}
	sess = sidebarSession{
		tabIdx:    tabIdx,
		tab:       t,
		node:      n,
		title:     title,
		agentID:   agID,
		state:     state,
		leafCount: t.LeafCount(),
		pinned:    t.Pinned,
	}
	return sess, targetID, dir
}

func findPresetOrAlias(label string) (string, bool) {
	l := strings.ToLower(strings.TrimSpace(label))
	switch {
	case strings.Contains(l, "claude"):
		return "claude", true
	case strings.Contains(l, "codex"):
		return "codex", true
	case strings.Contains(l, "gemini"):
		return "gemini", true
	case strings.Contains(l, "opencode"):
		return "opencode", true
	case l == "pi" || strings.HasPrefix(l, "pi ") || strings.HasPrefix(l, "pi-"):
		return "pi", true
	case l == "agy" || strings.Contains(l, "antigravity"):
		return "agy", true
	case strings.Contains(l, "aider"):
		return "aider", true
	case strings.Contains(l, "kimi"):
		return "kimi", true
	case strings.Contains(l, "qwen"):
		return "qwen", true
	case strings.Contains(l, "cursor"):
		return "cursor", true
	case strings.Contains(l, "copilot"):
		return "copilot", true
	case strings.Contains(l, "goose"):
		return "goose", true
	case strings.Contains(l, "cline"):
		return "cline", true
	}
	return "", false
}

// sidebarProjects builds the Kettu Project-first tree combining registered
// projects, active non-utility tabs, and detached background daemon sessions.
func (w *Workspace) sidebarProjects(query string) (pinned []sidebarSession, projects []sidebarProject) {
	q := strings.ToLower(strings.TrimSpace(query))
	byKey := map[string]*sidebarProject{}
	var order []string

	ensureProj := func(targetID, dir string, explicit bool) *sidebarProject {
		if targetID == "" {
			targetID = "local"
		}
		norm := normalizeProjectDir(targetID, dir)
		k := projectKey(targetID, norm)
		if p, ok := byKey[k]; ok {
			if explicit {
				p.explicit = true
			}
			return p
		}
		p := &sidebarProject{
			key:      k,
			targetID: targetID,
			dir:      norm,
			name:     projectDisplayName(targetID, norm),
			envLabel: shortProjectEnvLabel(targetID),
			explicit: explicit,
		}
		byKey[k] = p
		order = append(order, k)
		return p
	}

	for _, pr := range w.projects {
		p := ensureProj(pr.TargetID, pr.Dir, true)
		if pr.Name != "" {
			p.name = pr.Name
		}
	}

	attachedDaemon := map[string]bool{}
	for idx, t := range w.Tabs {
		if t == nil {
			continue
		}
		for _, l := range t.Leaves() {
			if l.DaemonPaneID != "" {
				h := l.DaemonHost
				if h == "" {
					h = "local"
				}
				attachedDaemon[h+"\x00"+l.DaemonPaneID] = true
			}
		}
		if isUtilityTab(t) {
			continue
		}
		sess, targetID, dir := w.sessionSummaryForTab(idx, t)
		proj := ensureProj(targetID, dir, false)
		sess.projectKey = proj.key
		if q != "" && !strings.Contains(strings.ToLower(sess.title+" "+proj.name+" "+proj.dir+" "+proj.envLabel+" "+sess.agentID), q) {
			continue
		}
		if sess.pinned {
			pinned = append(pinned, sess)
		}
		proj.sessions = append(proj.sessions, sess)
	}

	if w.daemon != nil {
		for host, snap := range w.daemon.snaps {
			if !snap.Connected {
				continue
			}
			for i := range snap.Panes {
				pi := snap.Panes[i]
				if attachedDaemon[host+"\x00"+pi.ID] {
					continue
				}
				targetID := "local"
				if host != "" && host != "local" {
					targetID = "ssh:" + host
				} else if strings.HasPrefix(pi.Shell, "wsl:") {
					targetID = pi.Shell
				}
				proj := ensureProj(targetID, pi.Cwd, false)
				title := strings.TrimSpace(pi.Label)
				if title == "" {
					title = strings.TrimSpace(pi.Title)
				}
				if title == "" && len(pi.Command) > 0 {
					title = filepath.Base(pi.Command[0])
				}
				if title == "" {
					title = pi.ID
				}
				agID, _ := findPresetOrAlias(title)
				if agID == "" && len(pi.Command) > 0 {
					agID, _ = findPresetOrAlias(filepath.Base(pi.Command[0]))
				}
				bg := sidebarSession{
					tabIdx:     -1,
					title:      title,
					agentID:    agID,
					daemonHost: host,
					daemonPane: &pi,
					projectKey: proj.key,
				}
				if q != "" && !strings.Contains(strings.ToLower(bg.title+" "+proj.name+" "+proj.dir+" "+proj.envLabel+" "+bg.agentID), q) {
					continue
				}
				proj.background = append(proj.background, bg)
			}
		}
	}

	sort.SliceStable(order, func(i, j int) bool {
		pi, pj := byKey[order[i]], byKey[order[j]]
		// Projects with live or background sessions first, then explicit registered projects.
		hi := len(pi.sessions) + len(pi.background)
		hj := len(pj.sessions) + len(pj.background)
		if (hi > 0) != (hj > 0) {
			return hi > 0
		}
		return strings.ToLower(pi.name) < strings.ToLower(pj.name)
	})
	for _, k := range order {
		p := byKey[k]
		if q != "" && len(p.sessions) == 0 && len(p.background) == 0 &&
			!strings.Contains(strings.ToLower(p.name+" "+p.dir+" "+p.envLabel), q) {
			continue
		}
		projects = append(projects, *p)
	}
	return pinned, projects
}

// recordNavVisit appends tab activation history for Kettu's [<] [>] back/forward
// utility buttons.
func (w *Workspace) recordNavVisit(t *Tab) {
	if t == nil || w.navSuppress {
		return
	}
	if w.navCursor >= 0 && w.navCursor < len(w.navHistory) && w.navHistory[w.navCursor] == t {
		return
	}
	if w.navCursor >= 0 && w.navCursor+1 < len(w.navHistory) {
		w.navHistory = w.navHistory[:w.navCursor+1]
	}
	w.navHistory = append(w.navHistory, t)
	if len(w.navHistory) > 32 {
		w.navHistory = w.navHistory[len(w.navHistory)-32:]
	}
	w.navCursor = len(w.navHistory) - 1
}

func (w *Workspace) canNavBack() bool {
	for i := w.navCursor - 1; i >= 0; i-- {
		if indexOf(w.Tabs, w.navHistory[i]) >= 0 {
			return true
		}
	}
	return false
}

func (w *Workspace) canNavForward() bool {
	for i := w.navCursor + 1; i < len(w.navHistory); i++ {
		if indexOf(w.Tabs, w.navHistory[i]) >= 0 {
			return true
		}
	}
	return false
}

func (w *Workspace) navBack() {
	for i := w.navCursor - 1; i >= 0; i-- {
		if idx := indexOf(w.Tabs, w.navHistory[i]); idx >= 0 {
			w.navCursor = i
			w.navSuppress = true
			w.Activate(idx)
			w.navSuppress = false
			return
		}
	}
}

func (w *Workspace) navForward() {
	for i := w.navCursor + 1; i < len(w.navHistory); i++ {
		if idx := indexOf(w.Tabs, w.navHistory[i]); idx >= 0 {
			w.navCursor = i
			w.navSuppress = true
			w.Activate(idx)
			w.navSuppress = false
			return
		}
	}
}
