package workspace

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/theme"
)

// WSpace is one Workspace-First work area of the window — an Edge-style
// project/task group holding tabs of any environment (Local, WSL, SSH,
// Herdr), with no machine lock. Key is "/main" for the implicit default
// space or "/main-<n>" for user-created spaces.
type WSpace struct {
	Key    string
	Source string // always ""; retained on struct for legacy callers/tests
	ID     string // "main" for default, "main-N" for user groups
	Name   string
	Folder string
	Color  string // "", or one of TabColors' IDs
	Herdr  bool
}

// localSpaceID is the id of the window's default space.
const localSpaceID = "main"

// splitSpaceKey splits a "<machine>/<id>" space key into its parts.
func splitSpaceKey(key string) (machine, id string) {
	if i := strings.LastIndex(key, "/"); i >= 0 {
		return key[:i], key[i+1:]
	}
	return key, ""
}

// isHerdrSpace reports false under Workspace-First + Plan A: spaces are
// local project containers and never belong to a remote herdr document.
func (w *Workspace) isHerdrSpace(WSpace) bool { return false }

// isHerdrSpaceKey reports false under Workspace-First + Plan A.
func (w *Workspace) isHerdrSpaceKey(string) bool { return false }

// normalDefaultSpace is the implicit floor space of the window.
func normalDefaultSpace(_ string) WSpace {
	return WSpace{Key: spaceKey("", localSpaceID), ID: localSpaceID, Name: i18n.T("gotta.space.default")}
}

// spaceKey joins a machine and a space id into a tab's space key.
func spaceKey(machine, id string) string { return machine + "/" + id }

// addOwnSpace makes a new workspace group and switches to it.
func (w *Workspace) addOwnSpace(_ string, name string) WSpace {
	sp := w.addOwnSpaceMigrated("", name, "")
	w.useSpace(sp.Key)
	return sp
}

// addOwnSpaceSaved restores a saved space by id, name, and color without switching.
func (w *Workspace) addOwnSpaceSaved(_ string, id, name, color string) {
	if id == "" || id == localSpaceID {
		return
	}
	w.spMu.Lock()
	for _, s := range w.own {
		if s.ID == id {
			w.spMu.Unlock()
			return
		}
	}
	w.own = append(w.own, WSpace{Key: spaceKey("", id), ID: id, Name: name, Color: color})
	w.spMu.Unlock()
}

// addOwnSpaceMigrated adds a saved/migrated space, disambiguating colliding IDs.
func (w *Workspace) addOwnSpaceMigrated(id, name, color string) WSpace {
	w.spMu.Lock()
	taken := func(cand string) bool {
		if cand == "" || cand == localSpaceID {
			return true
		}
		for _, s := range w.own {
			if s.ID == cand {
				return true
			}
		}
		return false
	}
	cand := id
	if taken(cand) {
		for i := 1; ; i++ {
			if id != "" && id != localSpaceID {
				cand = id + "-" + itoa(i)
			} else {
				cand = localSpaceID + "-" + itoa(i)
			}
			if !taken(cand) {
				break
			}
		}
	}
	sp := WSpace{Key: spaceKey("", cand), ID: cand, Name: name, Color: color}
	w.own = append(w.own, sp)
	w.spMu.Unlock()
	return sp
}

// ownSpacesForAll returns every user-made space for persistence.
func (w *Workspace) ownSpacesForAll() []WSpace {
	w.spMu.Lock()
	defer w.spMu.Unlock()
	return append([]WSpace(nil), w.own...)
}

// ownSpacesFor returns the user-made spaces.
func (w *Workspace) ownSpacesFor(_ string) []WSpace {
	return w.ownSpacesForAll()
}

// normalSpaces lists the implicit default space followed by user-made spaces.
func (w *Workspace) normalSpaces(_ string) []WSpace {
	out := []WSpace{normalDefaultSpace("")}
	return append(out, w.ownSpacesForAll()...)
}

// renameOwnSpace retitles a user-made space.
func (w *Workspace) renameOwnSpace(_ string, id, name string) {
	w.spMu.Lock()
	for i := range w.own {
		if w.own[i].ID == id {
			w.own[i].Name = name
			break
		}
	}
	w.spMu.Unlock()
	w.changed()
}

// GroupDemo makes a group of this name (or finds the existing one), gives it
// the colour, and moves the active tab into it.
func (w *Workspace) GroupDemo(name, color string) {
	at := w.ActiveTab()
	sp, ok := WSpace{}, false
	for _, s := range w.ownSpacesFor("") {
		if s.Name == name {
			sp, ok = s, true
			break
		}
	}
	if !ok {
		sp = w.addOwnSpace("", name)
	}
	if color != "" && color != "none" {
		w.setOwnSpaceColour("", sp.ID, color)
	}
	if at != nil {
		at.Space = sp.Key
	}
	w.useSpace(sp.Key)
	w.changed()
}

// setOwnSpaceColour gives a group its colour (one of TabColors' IDs) or clears it.
func (w *Workspace) setOwnSpaceColour(_ string, id, color string) {
	w.spMu.Lock()
	for i := range w.own {
		if w.own[i].ID == id {
			w.own[i].Color = color
			break
		}
	}
	w.spMu.Unlock()
	w.changed()
}

// ungroupSpace empties a group into the default space and drops the group:
// the tabs keep running and only the grouping disappears.
func (w *Workspace) ungroupSpace(sp WSpace) {
	if sp.ID == localSpaceID {
		return
	}
	def := spaceKey("", localSpaceID)
	for _, i := range w.spaceTabs(sp.Key) {
		if t := w.Tabs[i]; t != nil {
			t.Space = def
		}
	}
	w.closeOwnSpace(sp)
}

// closeOwnSpace closes the tabs of sp and removes user-made groups from the window.
func (w *Workspace) closeOwnSpace(sp WSpace) {
	closedTabs := 0
	for i := len(w.Tabs) - 1; i >= 0; i-- {
		if w.tabSpace(w.Tabs[i]) == sp.Key {
			closedTabs++
			w.CloseTab(i)
		}
	}
	if sp.ID != localSpaceID {
		w.spMu.Lock()
		for i := range w.own {
			if w.own[i].ID == sp.ID {
				w.own = append(w.own[:i], w.own[i+1:]...)
				break
			}
		}
		w.spMu.Unlock()
	} else if closedTabs == 0 && w.shouldCloseOnEmpty(sp.Key) && w.OnLastTabClosed != nil {
		w.OnLastTabClosed()
		return
	}
	if w.space == sp.Key {
		next := spaceKey("", localSpaceID)
		if cand := w.nextSpaceWithTabs(sp.Key, 0); cand != "" {
			next = cand
		}
		w.useSpace(next)
		return
	}
	w.changed()
}

// spaceOf finds a space by key, nil when there is none.
func (w *Workspace) spaceOf(key string) *WSpace {
	for _, s := range w.allSpaces() {
		if s.Key == key {
			return &s
		}
	}
	return nil
}

// allSpaces lists every workspace in the window.
func (w *Workspace) allSpaces() []WSpace {
	return w.normalSpaces("")
}

// curSpace is the space the strip shows. An unknown key falls back to default.
func (w *Workspace) curSpace() WSpace {
	if s := w.spaceOf(w.space); s != nil {
		return *s
	}
	w.space = spaceKey("", localSpaceID)
	if s := w.spaceOf(w.space); s != nil {
		return *s
	}
	return normalDefaultSpace("")
}

// curSpaceKey is the key of the space the strip shows.
func (w *Workspace) curSpaceKey() string { return w.curSpace().Key }

// useSpace switches the strip to a space's tabs. It restores that space's
// last active tab if still present, otherwise its first tab.
func (w *Workspace) useSpace(key string) {
	if key == "" {
		return
	}
	if w.space != key {
		w.tabScroll = 0
	}
	w.space = key
	if vis := w.spaceTabs(key); len(vis) > 0 {
		pick := vis[0]
		if last := w.spaceLastTab[key]; last != nil {
			for _, i := range vis {
				if w.Tabs[i] == last {
					pick = i
					break
				}
			}
		}
		w.Active = pick
		w.rememberSpaceTab(w.Tabs[pick])
	} else {
		w.Active = -1
	}
	w.changed()
}

// spaceTabs are the tabs of one space, in strip order.
func (w *Workspace) spaceTabs(key string) []int {
	var out []int
	for i, t := range w.Tabs {
		if w.tabSpace(t) == key {
			out = append(out, i)
		}
	}
	return out
}

// tabSpace is the space a tab belongs to; "" reads as the default space.
func (w *Workspace) tabSpace(t *Tab) string {
	if t == nil || t.Space == "" {
		return spaceKey("", localSpaceID)
	}
	return t.Space
}

// enterSpace switches the strip to key.
func (w *Workspace) enterSpace(key string) {
	w.useSpace(key)
}

func (w *Workspace) hasHeldInSpace(key string) bool {
	for _, ts := range w.held {
		sp := ts.Space
		if sp == "" {
			sp = spaceKey("", localSpaceID)
		}
		if sp == key {
			return true
		}
	}
	return false
}

// navSpaceVisible reports whether sp should appear in the navigator and switcher:
// spaces with 0 open (and 0 held) tabs hide automatically.
func (w *Workspace) navSpaceVisible(sp WSpace) bool {
	return len(w.spaceTabs(sp.Key)) > 0 || w.hasHeldInSpace(sp.Key)
}

// navVisibleSpaces returns visible spaces optionally narrowed by filter q.
func (w *Workspace) navVisibleSpaces(q string) []WSpace {
	var out []WSpace
	for _, sp := range w.allSpaces() {
		if !w.navSpaceVisible(sp) {
			continue
		}
		if q != "" && !w.navSpaceHit(q, sp) {
			continue
		}
		out = append(out, sp)
	}
	return out
}

func (w *Workspace) findOwnSpace(key string) (WSpace, bool) {
	w.spMu.Lock()
	defer w.spMu.Unlock()
	for _, s := range w.own {
		if s.Key == key {
			return s, true
		}
	}
	return WSpace{}, false
}

func (w *Workspace) pruneOwnSpace(key string) {
	if key == "" {
		return
	}
	_, id := splitSpaceKey(key)
	if id == "" || id == localSpaceID {
		return
	}
	w.spMu.Lock()
	for i := range w.own {
		if w.own[i].ID == id {
			w.own = append(w.own[:i], w.own[i+1:]...)
			break
		}
	}
	w.spMu.Unlock()
}

func (w *Workspace) nextSpaceWithTabs(exclude string, near int) string {
	if len(w.Tabs) == 0 {
		return ""
	}
	def := spaceKey("", localSpaceID)
	if exclude != def && len(w.spaceTabs(def)) > 0 {
		return def
	}
	if near < 0 {
		near = 0
	}
	if near >= len(w.Tabs) {
		near = len(w.Tabs) - 1
	}
	if sp := w.tabSpace(w.Tabs[near]); sp != exclude {
		return sp
	}
	for _, t := range w.Tabs {
		if t != nil {
			if sp := w.tabSpace(t); sp != exclude {
				return sp
			}
		}
	}
	return w.tabSpace(w.Tabs[near])
}

// newTabInCurrentSpace opens a default local shell tab in the current space.
func (w *Workspace) newTabInCurrentSpace() {
	dir := ""
	if at := w.ActiveTab(); at != nil {
		dir = at.FocusedCWD()
	}
	_ = w.addTab(w.Shell, dir)
}

// newTabInSpace switches to sp and opens a default tab in it.
func (w *Workspace) newTabInSpace(sp WSpace) {
	if w.curSpaceKey() != sp.Key {
		w.useSpace(sp.Key)
	}
	w.newTabInCurrentSpace()
}

// splitInSpace switches to sp and splits its active tab.
func (w *Workspace) splitInSpace(sp WSpace, dir int) {
	if w.curSpaceKey() != sp.Key {
		w.useSpace(sp.Key)
	}
	t := w.ActiveTab()
	if t == nil {
		return
	}
	_ = t.Split(w, dir, true)
}

// openSpecAsTab mounts a source's PaneSpec as a new tab in the current space.
func (w *Workspace) openSpecAsTab(src Source, spec *PaneSpec, name string) *Tab {
	root, err := w.nodeForSpec(spec)
	if err != nil {
		w.srcErr = "open: " + err.Error()
		w.changed()
		return nil
	}
	w.srcErr = ""
	t := &Tab{Root: root, Focused: firstLeaf(root), bounds: map[*PaneNode]ui.Rect{}, Space: w.curSpaceKey()}
	if name != "" {
		t.Rename, t.named = name, true
	}
	w.wireSpecExit(t, root)
	w.Tabs = append(w.Tabs, t)
	w.Activate(len(w.Tabs) - 1)
	return t
}

// spaceTabsRightOf counts the tabs of t's space after it.
func (w *Workspace) spaceTabsRightOf(t *Tab) int {
	sp := w.tabSpace(t)
	n := 0
	for i := indexOfTab(w.Tabs, t) + 1; i < len(w.Tabs); i++ {
		if w.tabSpace(w.Tabs[i]) == sp {
			n++
		}
	}
	return n
}

// tabMachine returns the legacy machine prefix of a tab's space key, if any.
func (w *Workspace) tabMachine(t *Tab) string {
	return machineOfSpace(w.tabSpace(t))
}

// machineOfSpace is the machine half of a space key.
func machineOfSpace(key string) string {
	if i := strings.LastIndex(key, "/"); i >= 0 {
		return key[:i]
	}
	return key
}

// healTabSpaces normalizes tab spaces onto known workspace groups and keeps
// the strip aligned with the active tab.
func (w *Workspace) healTabSpaces() {
	for _, t := range w.Tabs {
		if sp := w.spaceForTab(w.tabSpace(t), t); sp != w.tabSpace(t) {
			t.Space = sp
		}
	}
	if t := w.ActiveTab(); t != nil && w.tabSpace(t) != w.curSpaceKey() {
		w.space = w.tabSpace(t)
	}
}

// spaceForTab normalizes key against known spaces in the window.
func (w *Workspace) spaceForTab(key string, t *Tab) string {
	if key == "" {
		return spaceKey("", localSpaceID)
	}
	if w.spaceOf(key) != nil {
		return key
	}
	return spaceKey("", localSpaceID)
}

// spaceTakes reports true for every space under Workspace-First: any pane of
// any environment can sit in any space.
func (w *Workspace) spaceTakes(WSpace, PaneContent) bool {
	return true
}

// dropTabOnSpace moves a dragged tab into sp and activates it.
func (w *Workspace) dropTabOnSpace(from int, sp WSpace) {
	if from < 0 || from >= len(w.Tabs) {
		return
	}
	w.tabDrag = nil
	dragChipHide()
	t := w.Tabs[from]
	if t == nil || w.tabSpace(t) == sp.Key {
		return
	}
	oldSp := w.tabSpace(t)
	t.Space = sp.Key
	if oldSp != sp.Key && len(w.spaceTabs(oldSp)) == 0 {
		w.pruneOwnSpace(oldSp)
	}
	w.srcErr = ""
	w.useSpace(sp.Key)
	w.Activate(indexOfTab(w.Tabs, t))
}

// movePaneToSpace detaches src from its tab and promotes it to a new tab in sp.
func (w *Workspace) movePaneToSpace(src *PaneNode, sp WSpace) {
	home := w.tabOf(src)
	if home == nil || src == nil || src.Leaf == nil {
		return
	}
	w.paneDrag = nil
	dragChipHide()
	oldSp := w.tabSpace(home)
	if src == home.Root {
		home.Root = nil
	} else if parent, which := home.parentOf(src); parent != nil {
		sib := parent.Ch[1-which]
		*parent = *sib
		w.swapNodeMeta(sib, parent)
		if parent.Leaf != nil {
			w.wireLeaf(home, parent)
		}
		if home.Focused == sib {
			home.Focused = parent
		}
	}
	t := &Tab{Root: src, Focused: src, bounds: map[*PaneNode]ui.Rect{}, Space: sp.Key}
	w.wireLeaf(t, src)
	w.Tabs = append(w.Tabs, t)
	w.srcErr = ""
	w.closeIfEmpty(home)
	if oldSp != sp.Key && len(w.spaceTabs(oldSp)) == 0 {
		w.pruneOwnSpace(oldSp)
	}
	w.useSpace(sp.Key)
	w.Activate(indexOfTab(w.Tabs, t))
}

// fixActive keeps w.Active pointing inside the current space.
func (w *Workspace) fixActive() {
	if vis := w.spaceTabs(w.curSpaceKey()); len(vis) > 0 {
		for _, i := range vis {
			if i == w.Active {
				return
			}
		}
		w.Active = vis[0]
		return
	}
	w.Active = -1
}

// emptySpacePage is shown when the active workspace has no tabs.
func (w *Workspace) emptySpacePage(c *ui.Context, th *theme.Theme) {
	u := th.UI()
	sp := w.curSpace()
	ui.Column(c).Fill().Gap(10).AlignItems(ui.Center).Center().Children(func() {
		ui.Text(c, i18n.T("gotta.space.empty")).FontSize(fonts.Scale(fonts.SizeBody)).TextColor(u.TextMuted)
		ui.Text(c, sp.Name).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted.Alpha(0.8))
		if ui.Button(c, i18n.T("gotta.outline.new_terminal")).Clicked() {
			w.newTabInCurrentSpace()
		}
	})
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b [20]byte
	p := len(b)
	for i > 0 {
		p--
		b[p] = byte('0' + i%10)
		i /= 10
	}
	return string(b[p:])
}
