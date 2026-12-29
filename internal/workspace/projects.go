package workspace

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gotta/internal/agentproto"
	"gotta/internal/browserpane"
	"gotta/internal/daemon"
	"gotta/internal/editorpane"
	"gotta/internal/i18n"
	"gotta/internal/termview"
	"gotta/internal/vfs"
)

// ProjectRef identifies a workspace project folder anchored on an environment
// ("local", "wsl:<distro>", or "ssh:<host>") for Kettu's Project-first sidebar.
type ProjectRef struct {
	TargetID string `json:"target_id"`
	Dir      string `json:"dir"`
	Name     string `json:"name,omitempty"`
}

type sidebarSession struct {
	tabIdx          int
	tab             *Tab
	node            *PaneNode
	title           string
	agentID         string
	state           string // "", "blocked", "working", "done", "error", "idle"
	leafCount       int
	pinned          bool
	unread          bool
	sessionID       string
	parentSessionID string
	depth           int
	lastUpdated     time.Time
	daemonHost      string
	daemonPane      *daemon.PaneInfo
	daemonAgent     *daemon.AgentInfo
	projectKey      string
}

type sidebarProject struct {
	key         string
	targetID    string
	dir         string
	name        string
	envLabel    string
	explicit    bool
	lastUpdated time.Time
	sessions    []sidebarSession
	background  []sidebarSession
}

func projectKey(targetID, dir string) string {
	t := strings.TrimSpace(targetID)
	if t == "" {
		t = "local"
	}
	d := normalizeProjectDir(t, dir)
	if t == "local" {
		return strings.ToLower(t) + "\x00" + strings.ToLower(d)
	}
	return strings.ToLower(t) + "\x00" + d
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

func scratchProjectDir() string {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return filepath.Join(os.TempDir(), "gotta-scratch")
	}
	return filepath.Join(strings.TrimSpace(home), "gotta-scratch")
}

func ensureScratchProjectDir() string {
	dir := scratchProjectDir()
	_ = os.MkdirAll(dir, 0o755)
	return dir
}

func isScratchProject(targetID, dir string) bool {
	if targetID != "" && targetID != "local" {
		return false
	}
	return strings.EqualFold(normalizeProjectDir("local", dir), normalizeProjectDir("local", scratchProjectDir()))
}

func projectDisplayName(targetID, dir string) string {
	if isScratchProject(targetID, dir) {
		return i18n.T("gotta.project.scratch")
	}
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

func (w *Workspace) knownHomeForTarget(targetID string) string {
	t := strings.TrimSpace(targetID)
	if t == "" {
		t = "local"
	}
	if w != nil && w.daemon != nil {
		if p, ok := w.daemon.envProbes[t]; ok && strings.TrimSpace(p.HomeDir) != "" {
			return strings.TrimSpace(p.HomeDir)
		}
	}
	if t == "local" {
		if h, err := os.UserHomeDir(); err == nil {
			return strings.TrimSpace(h)
		}
	}
	return ""
}

func (w *Workspace) canonicalProjectDir(targetID, dir string) string {
	t := strings.TrimSpace(targetID)
	if t == "" {
		t = "local"
	}
	norm := normalizeProjectDir(t, dir)
	if t != "local" && (norm == "~" || strings.HasPrefix(norm, "~/")) {
		if home := w.knownHomeForTarget(t); home != "" {
			norm = normalizeProjectDir(t, agentproto.ExpandPosixTilde(norm, home))
		}
	}
	return norm
}

func (w *Workspace) projectKeyFor(targetID, dir string) string {
	t := strings.TrimSpace(targetID)
	if t == "" {
		t = "local"
	}
	return projectKey(t, w.canonicalProjectDir(t, dir))
}

// samePosixTildeAlias reports whether a and b refer to the same remote POSIX
// directory when one is "~" / "~/sub" and the other matches the probed HomeDir
// for that target. POSIX paths are compared case-sensitively and never match
// arbitrary /home/<other>/ paths.
func samePosixTildeAlias(a, b, home string) bool {
	if a == b {
		return true
	}
	home = strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(home), `\`, `/`), "/")
	if home == "" || !strings.HasPrefix(home, "/") {
		return false
	}
	tilde, abs := a, b
	if !(tilde == "~" || strings.HasPrefix(tilde, "~/")) {
		tilde, abs = b, a
	}
	if !(tilde == "~" || strings.HasPrefix(tilde, "~/")) {
		return false
	}
	if !strings.HasPrefix(abs, "/") {
		return false
	}
	rest := ""
	if strings.HasPrefix(tilde, "~/") {
		rest = strings.TrimLeft(tilde[2:], "/")
	}
	want := home
	if rest != "" {
		want = home + "/" + rest
	}
	return abs == want
}

func (w *Workspace) sameProject(t1, d1, t2, d2 string) bool {
	t1 = strings.TrimSpace(t1)
	if t1 == "" {
		t1 = "local"
	}
	t2 = strings.TrimSpace(t2)
	if t2 == "" {
		t2 = "local"
	}
	if !strings.EqualFold(t1, t2) {
		return false
	}
	c1 := w.canonicalProjectDir(t1, d1)
	c2 := w.canonicalProjectDir(t2, d2)
	if t1 == "local" {
		return strings.EqualFold(c1, c2)
	}
	if c1 == c2 {
		return true
	}
	return samePosixTildeAlias(c1, c2, w.knownHomeForTarget(t1))
}

// dedupeProjects canonicalizes and deduplicates w.projects in-place,
// collapsing tilde-relative and expanded absolute paths on the same target.
func (w *Workspace) dedupeProjects() {
	if len(w.projects) == 0 {
		return
	}
	var out []ProjectRef
	for _, pr := range w.projects {
		t := strings.TrimSpace(pr.TargetID)
		if t == "" {
			t = "local"
		}
		norm := w.canonicalProjectDir(t, pr.Dir)
		if norm == "" || norm == "." {
			continue
		}
		merged := false
		for i := range out {
			if w.sameProject(out[i].TargetID, out[i].Dir, t, norm) {
				// Prefer expanded absolute path over "~" / "~/..."
				if (out[i].Dir == "~" || strings.HasPrefix(out[i].Dir, "~/")) && strings.HasPrefix(norm, "/") {
					out[i].Dir = norm
				}
				if out[i].Name == "" {
					out[i].Name = projectDisplayName(t, out[i].Dir)
				}
				merged = true
				break
			}
		}
		if !merged {
			name := pr.Name
			if name == "" {
				name = projectDisplayName(t, norm)
			}
			out = append(out, ProjectRef{
				TargetID: t,
				Dir:      norm,
				Name:     name,
			})
		}
	}
	w.projects = out
}

// touchProject records recent activity on (targetID, dir) so projects sort
// by most-recently-updated in the sidebar.
func (w *Workspace) touchProject(targetID, dir string) {
	if w == nil {
		return
	}
	if targetID == "" {
		targetID = "local"
	}
	norm := w.canonicalProjectDir(targetID, dir)
	if norm == "" || norm == "." {
		return
	}
	if w.projectUpdatedAt == nil {
		w.projectUpdatedAt = map[string]time.Time{}
	}
	w.projectUpdatedAt[projectKey(targetID, norm)] = time.Now()
}

// AddProject registers (targetID, dir) in the sidebar's Projects list if not
// already present.
func (w *Workspace) AddProject(targetID, dir string) {
	if targetID == "" {
		targetID = "local"
	}
	norm := w.canonicalProjectDir(targetID, dir)
	if norm == "" || norm == "." {
		return
	}
	w.touchProject(targetID, norm)
	for i := range w.projects {
		if w.sameProject(w.projects[i].TargetID, w.projects[i].Dir, targetID, norm) {
			if (w.projects[i].Dir == "~" || strings.HasPrefix(w.projects[i].Dir, "~/")) && strings.HasPrefix(norm, "/") {
				w.projects[i].Dir = norm
				w.changed()
			}
			return
		}
	}
	w.projects = append(w.projects, ProjectRef{
		TargetID: targetID,
		Dir:      norm,
		Name:     projectDisplayName(targetID, norm),
	})
	w.markStateDirty()
	w.changed()
}

// RemoveProject removes an explicitly pinned project from the sidebar list.
func (w *Workspace) RemoveProject(targetID, dir string) {
	out := w.projects[:0]
	for _, p := range w.projects {
		if !w.sameProject(p.TargetID, p.Dir, targetID, dir) {
			out = append(out, p)
		}
	}
	w.projects = out
	w.markStateDirty()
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
	case *NewSessionPane, *OverviewPane, *AgentsPane, *SettingsPane, *MCPHubPane:
		return true
	}
	return false
}

func isAuxiliaryLeaf(p PaneContent) bool {
	if p == nil {
		return true
	}
	switch p.(type) {
	case *editorpane.Pane, *browserpane.Pane:
		return true
	}
	return isUtilityLeaf(p)
}

func tabPrimaryLeaf(t *Tab) *PaneNode {
	if t == nil {
		return nil
	}
	if t.Focused != nil && !isAuxiliaryLeaf(t.Focused.Leaf) {
		return t.Focused
	}
	var fallback *PaneNode
	for _, l := range t.Leaves() {
		if l == nil || l.Leaf == nil {
			continue
		}
		if _, ok := l.Leaf.(*AgentSessionPane); ok {
			return l
		}
		if !isAuxiliaryLeaf(l.Leaf) && fallback == nil {
			fallback = l
		}
	}
	if fallback != nil {
		return fallback
	}
	if t.Focused != nil {
		return t.Focused
	}
	if leaves := t.Leaves(); len(leaves) > 0 {
		return leaves[0]
	}
	return nil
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
		if act := p.Active(); act != nil && act.Path != "" {
			fs := act.FS
			if sh, ok := fs.(*vfs.SSHFS); ok && sh.Host != "" {
				targetID = "ssh:" + sh.Host
				dir = sh.Dir(act.Path)
			} else if d, posix, ok := uncToWSL(strings.ReplaceAll(act.Path, `\`, "/")); ok {
				targetID = "wsl:" + d
				dir = vfs.Posix.Dir(posix)
			} else if fs == nil || fs == vfs.Local {
				dir = filepath.Dir(act.Path)
			}
		} else if strings.HasPrefix(strings.ReplaceAll(dir, `\`, `/`), "//wsl.localhost/") {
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
	n := tabPrimaryLeaf(t)
	targetID, dir := w.leafTargetAndDir(n)
	title := strings.TrimSpace(t.Title())
	if t.Rename == "" && n != nil && t.Focused != n {
		if lbl := strings.TrimSpace(tabTitle(n.paneLabel())); lbl != "" {
			title = lbl
		}
	}
	var agID, state, sessionID, parentSessionID string
	var lastUpdated time.Time
	if n != nil {
		if ag := w.navAgentFor(t, n); ag != nil {
			agID = ag.name
			state = ag.state
			msg := navAgentDisplayMsg(ag, n)
			title = navAgentTitle(msg, title, ag.name)
		}
		if ap, ok := n.Leaf.(*AgentSessionPane); ok && ap != nil && ap.Sess != nil {
			snap := ap.Sess.Snapshot()
			sessionID = strings.TrimSpace(snap.SessionID)
			parentSessionID = strings.TrimSpace(snap.ParentSessionID)
			lastUpdated = snap.StartedAt
			for i := len(snap.Entries) - 1; i >= 0; i-- {
				if !snap.Entries[i].Timestamp.IsZero() {
					if snap.Entries[i].Timestamp.After(lastUpdated) {
						lastUpdated = snap.Entries[i].Timestamp
					}
					break
				}
			}
		}
		if sessionID == "" {
			if n.DaemonAgentID != "" {
				sessionID = n.DaemonAgentID
			} else if n.DaemonPaneID != "" {
				sessionID = n.DaemonPaneID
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
		tabIdx:          tabIdx,
		tab:             t,
		node:            n,
		title:           title,
		agentID:         agID,
		state:           state,
		leafCount:       t.LeafCount(),
		pinned:          t.Pinned,
		unread:          t.Unread,
		sessionID:       sessionID,
		parentSessionID: parentSessionID,
		lastUpdated:     lastUpdated,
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
	case strings.Contains(l, "minimax") || l == "mcode" || strings.HasPrefix(l, "mcode ") || strings.HasPrefix(l, "mcode-"):
		return "minimax", true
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
		norm := w.canonicalProjectDir(targetID, dir)
		k := projectKey(targetID, norm)
		if p, ok := byKey[k]; ok {
			if explicit {
				p.explicit = true
			}
			return p
		}
		if targetID != "local" {
			for _, ek := range order {
				p := byKey[ek]
				if w.sameProject(p.targetID, p.dir, targetID, norm) {
					if explicit {
						p.explicit = true
					}
					if (p.dir == "~" || strings.HasPrefix(p.dir, "~/")) && strings.HasPrefix(norm, "/") {
						p.dir = norm
					}
					return p
				}
			}
		}
		p := &sidebarProject{
			key:         k,
			targetID:    targetID,
			dir:         norm,
			name:        projectDisplayName(targetID, norm),
			envLabel:    shortProjectEnvLabel(targetID),
			explicit:    explicit,
			lastUpdated: w.projectUpdatedAt[k],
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
	attachedAgents := map[string]bool{}
	for idx, t := range w.Tabs {
		if t == nil {
			continue
		}
		for _, l := range t.Leaves() {
			h := l.DaemonHost
			if h == "" {
				h = "local"
			}
			if l.DaemonPaneID != "" {
				attachedDaemon[h+"\x00"+l.DaemonPaneID] = true
			}
			if l.DaemonAgentID != "" {
				attachedAgents[h+"\x00"+l.DaemonAgentID] = true
			}
		}
		if isUtilityTab(t) {
			continue
		}
		sess, targetID, dir := w.sessionSummaryForTab(idx, t)
		proj := ensureProj(targetID, dir, false)
		sess.projectKey = proj.key
		if sess.lastUpdated.After(proj.lastUpdated) {
			proj.lastUpdated = sess.lastUpdated
		}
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
				} else if wslID := wslDistroFromDaemonCommand(pi.Command); wslID != "" {
					targetID = wslID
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
				if pi.Status.State != "" {
					name := firstNonEmpty(pi.Status.App, pi.Label, pi.Title)
					if name != "" {
						title = navAgentTitle(pi.Status.Msg, firstNonEmpty(pi.Label, pi.Title), name)
					}
					if agID == "" && pi.Status.App != "" {
						if id, ok := findPresetOrAlias(pi.Status.App); ok {
							agID = id
						} else {
							agID = pi.Status.App
						}
					}
				}
				bgUpdated := pi.CreatedAt
				if pi.Status.At.After(bgUpdated) {
					bgUpdated = pi.Status.At
				}
				if bgUpdated.After(proj.lastUpdated) {
					proj.lastUpdated = bgUpdated
				}
				bg := sidebarSession{
					tabIdx:      -1,
					title:       title,
					agentID:     agID,
					state:       strings.ToLower(strings.TrimSpace(pi.Status.State)),
					sessionID:   pi.ID,
					lastUpdated: bgUpdated,
					daemonHost:  host,
					daemonPane:  &pi,
					projectKey:  proj.key,
				}
				if q != "" && !strings.Contains(strings.ToLower(bg.title+" "+proj.name+" "+proj.dir+" "+proj.envLabel+" "+bg.agentID), q) {
					continue
				}
				proj.background = append(proj.background, bg)
			}
			for i := range snap.Agents {
				ai := snap.Agents[i]
				if attachedAgents[host+"\x00"+ai.ID] {
					continue
				}
				targetID := "local"
				if host != "" && host != "local" {
					targetID = "ssh:" + host
				} else if ai.TargetID != "" {
					targetID = ai.TargetID
				}
				proj := ensureProj(targetID, ai.Cwd, false)
				msg := strings.TrimSpace(ai.Title)
				if msg == "" {
					msg = strings.TrimSpace(ai.Activity)
				}
				name := firstNonEmpty(ai.AgentID, ai.Label, ai.AgentName, ai.ID)
				title := navAgentTitle(msg, ai.Label, name)
				if title == "" {
					title = ai.ID
				}
				aiCopy := ai
				if ai.CreatedAt.After(proj.lastUpdated) {
					proj.lastUpdated = ai.CreatedAt
				}
				bg := sidebarSession{
					tabIdx:      -1,
					title:       title,
					agentID:     ai.AgentID,
					state:       strings.ToLower(strings.TrimSpace(string(ai.State))),
					sessionID:   firstNonEmpty(ai.SessionID, ai.ID),
					lastUpdated: ai.CreatedAt,
					daemonHost:  host,
					daemonAgent: &aiCopy,
					projectKey:  proj.key,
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
		if !pi.lastUpdated.Equal(pj.lastUpdated) {
			return pi.lastUpdated.After(pj.lastUpdated)
		}
		return strings.ToLower(pi.name) < strings.ToLower(pj.name)
	})
	for _, k := range order {
		p := byKey[k]
		if q != "" && len(p.sessions) == 0 && len(p.background) == 0 &&
			!strings.Contains(strings.ToLower(p.name+" "+p.dir+" "+p.envLabel), q) {
			continue
		}
		p.sessions = nestProjectSessions(p.sessions)
		projects = append(projects, *p)
	}
	return pinned, projects
}

// nestProjectSessions orders child sessions (with ParentSessionID matching
// another session in the same project) directly under their parent and stamps
// visual nesting depth (clamped to 3).
func nestProjectSessions(sessions []sidebarSession) []sidebarSession {
	if len(sessions) < 2 {
		return sessions
	}
	bySID := make(map[string]int, len(sessions))
	for i, s := range sessions {
		if s.sessionID != "" {
			if _, exists := bySID[s.sessionID]; !exists {
				bySID[s.sessionID] = i
			}
		}
	}
	children := make(map[int][]int)
	isChild := make([]bool, len(sessions))
	hasNested := false
	for i, s := range sessions {
		if s.parentSessionID == "" {
			continue
		}
		if pidx, ok := bySID[s.parentSessionID]; ok && pidx != i {
			children[pidx] = append(children[pidx], i)
			isChild[i] = true
			hasNested = true
		}
	}
	if !hasNested {
		return sessions
	}
	out := make([]sidebarSession, 0, len(sessions))
	visited := make([]bool, len(sessions))
	var walk func(idx, depth int)
	walk = func(idx, depth int) {
		if visited[idx] {
			return
		}
		visited[idx] = true
		cp := sessions[idx]
		if depth > 3 {
			depth = 3
		}
		cp.depth = depth
		out = append(out, cp)
		for _, ch := range children[idx] {
			walk(ch, depth+1)
		}
	}
	for i := range sessions {
		if !isChild[i] {
			walk(i, 0)
		}
	}
	for i := range sessions {
		if !visited[i] {
			walk(i, 0)
		}
	}
	return out
}

func wslDistroFromDaemonCommand(cmd []string) string {
	if len(cmd) == 0 {
		return ""
	}
	exe := strings.ToLower(filepath.Base(strings.TrimSpace(cmd[0])))
	if exe != "wsl.exe" && exe != "wsl" {
		return ""
	}
	for i := 1; i < len(cmd); i++ {
		arg := strings.TrimSpace(cmd[i])
		if (arg == "-d" || arg == "--distribution") && i+1 < len(cmd) {
			if d := strings.TrimSpace(cmd[i+1]); d != "" {
				return "wsl:" + d
			}
		}
		if d, ok := strings.CutPrefix(arg, "--distribution="); ok {
			if d = strings.TrimSpace(d); d != "" {
				return "wsl:" + d
			}
		}
		if d, ok := strings.CutPrefix(arg, "-d="); ok {
			if d = strings.TrimSpace(d); d != "" {
				return "wsl:" + d
			}
		}
	}
	return ""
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
