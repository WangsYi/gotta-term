package workspace

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/hc"
	"gotta/internal/i18n"
	"gotta/internal/theme"
)

// A space is the window's work-area level, the one herdr keeps: a
// machine holds spaces, a space holds tabs, a tab holds panes. Every
// tab of this window belongs to one space, and the strip shows the
// space the user is in — switching spaces switches the strip, the way
// herdr-app does it.
//
// Two kinds, as different as their tabs are:
//   - a normal workspace (普通工作区) holds ordinary tabs — shells on
//     this machine, ssh sessions, wsl. Its machine is this one, a WSL
//     distro or an ssh host.
//   - a herdr workspace (herdr工作区) is one herdr machine's own work
//     area from its document; its tabs stream that machine's terminals.
//
// Key is stable: "local:<id>" for this machine's own spaces,
// "wsl:<distro>/<id>" and "ssh:<host>/<id>" for the ordinary remote
// ones, "<source key>/<space id>" for herdr's.
//
// Source says which machine the space sits on: "" is this machine,
// "wsl:<distro>" and "ssh:<host>" are ordinary remotes, and a herdr
// source's key is a herdr workspace.

// WSpace is one work area of the window — the tree's group, in the sense
// Edge's vertical tabs use it: a named, coloured, foldable drawer of
// tabs. Colour is the group's own (one of TabColors' IDs) and travels
// with its name, not with the block it happens to sit in.
type WSpace struct {
	Key    string
	Source string // machine the space sits on; "" = this machine
	ID     string // the machine's own id for it, "main" for defaults
	Name   string
	Folder string
	Color  string // "", or one of TabColors' IDs
	Herdr  bool
}

// localSpaceID is the id of a machine's default space.
const localSpaceID = "main"

// isNormalMachine says whether a machine key is an ordinary one — this
// machine, a WSL distro, an ssh host — rather than a herdr source.
func isNormalMachine(source string) bool {
	return source == "" || source == "local" ||
		strings.HasPrefix(source, "wsl:") || strings.HasPrefix(source, "ssh:")
}

// splitSpaceKey splits a "<machine>/<id>" space key into its parts.
func splitSpaceKey(key string) (machine, id string) {
	if i := strings.LastIndex(key, "/"); i >= 0 {
		return key[:i], key[i+1:]
	}
	return key, ""
}

// isOwnSpaceID reports whether (machine, id) names an ordinary space
// owned by this window (the implicit "main" floor or a user-created group).
func (w *Workspace) isOwnSpaceID(machine, id string) bool {
	if id == localSpaceID {
		return true
	}
	if w == nil {
		return false
	}
	w.spMu.Lock()
	defer w.spMu.Unlock()
	for _, s := range w.own {
		if s.Source == machine && s.ID == id {
			return true
		}
	}
	return false
}

// isHerdrSpace reports whether sp belongs to a herdr source's document
// (as opposed to an ordinary local/WSL/SSH space sharing the same key).
func (w *Workspace) isHerdrSpace(sp WSpace) bool {
	if sp.Herdr {
		return true
	}
	if w == nil || sp.Source == "" || w.srcs.get(sp.Source) == nil {
		return false
	}
	return !w.isOwnSpaceID(sp.Source, sp.ID)
}

// isHerdrSpaceKey reports whether key names a herdr source's space.
func (w *Workspace) isHerdrSpaceKey(key string) bool {
	m, id := splitSpaceKey(key)
	if w == nil || m == "" || w.srcs.get(m) == nil {
		return false
	}
	return !w.isOwnSpaceID(m, id)
}

// isPlainRemoteTab reports whether t is an ordinary remote tab (WSL or SSH),
// excluding herdr client tabs, source-backed panes, and herdr document spaces
// even when a herdr core uses the same wsl:<distro> or ssh:<host> key.
func (w *Workspace) isPlainRemoteTab(t *Tab) bool {
	if t == nil || w.hcTabState(t) != nil {
		return false
	}
	m, id := splitSpaceKey(w.tabSpace(t))
	if !strings.HasPrefix(m, "wsl:") && !strings.HasPrefix(m, "ssh:") {
		return false
	}
	for _, n := range t.Leaves() {
		if n.Source != "" {
			return false
		}
	}
	if w.srcs.get(m) != nil {
		return w.isOwnSpaceID(m, id)
	}
	return true
}

// normalDefaultSpace is the implicit space every ordinary machine has.
// It is "默认" on every machine alike: the machine's row above already
// says which machine it is, and a floor space repeating the name reads
// twice.
func normalDefaultSpace(machine string) WSpace {
	return WSpace{Key: spaceKey(machine, localSpaceID), Source: machine, ID: localSpaceID, Name: i18n.T("gotta.space.default")}
}

// spaceKey joins a machine and a space id into a tab's space key.
func spaceKey(machine, id string) string { return machine + "/" + id }

// addOwnSpace makes a normal space on a machine and switches to it.
// The implicit default space owns the id "main" on every machine, so a
// space the user makes never takes it — two spaces on one key would be
// one space wearing two names.
func (w *Workspace) addOwnSpace(machine, name string) WSpace {
	w.spMu.Lock()
	id := localSpaceID
	for i := 1; ; i++ {
		taken := id == localSpaceID
		for _, s := range w.own {
			if s.Source == machine && s.ID == id {
				taken = true
				break
			}
		}
		if !taken {
			break
		}
		id = localSpaceID + "-" + itoa(i)
	}
	sp := WSpace{Key: spaceKey(machine, id), Source: machine, ID: id, Name: name}
	w.own = append(w.own, sp)
	w.spMu.Unlock()
	w.enterSpace(sp.Key)
	return sp
}

// addOwnSpaceSaved puts a saved space back by its machine, id and name,
// in the save's own order: restore is not a new-space switch.
func (w *Workspace) addOwnSpaceSaved(machine, id, name, color string) {
	if id == "" {
		return
	}
	w.spMu.Lock()
	for _, s := range w.own {
		if s.Source == machine && s.ID == id {
			w.spMu.Unlock()
			return
		}
	}
	w.own = append(w.own, WSpace{Key: spaceKey(machine, id), Source: machine, ID: id,
		Name: name, Color: color})
	w.spMu.Unlock()
}

// ownSpacesForAll are every user-made space, whatever machine they sit
// on: what a save persists.
func (w *Workspace) ownSpacesForAll() []WSpace {
	w.spMu.Lock()
	defer w.spMu.Unlock()
	return append([]WSpace(nil), w.own...)
}

// ownSpacesFor are the user's own spaces on one machine.
func (w *Workspace) ownSpacesFor(machine string) []WSpace {
	w.spMu.Lock()
	defer w.spMu.Unlock()
	var out []WSpace
	for _, s := range w.own {
		if s.Source == machine {
			out = append(out, s)
		}
	}
	return out
}

// normalSpaces are an ordinary machine's spaces: its implicit default,
// then the ones the user made.
func (w *Workspace) normalSpaces(machine string) []WSpace {
	out := []WSpace{normalDefaultSpace(machine)}
	return append(out, w.ownSpacesFor(machine)...)
}

// machineSpaces are a machine's spaces as the navigator lists them: a
// herdr machine's from its document, an ordinary machine's default plus
// the ones the user made.
func (w *Workspace) machineSpaces(machine string) []WSpace {
	if src := w.srcs.get(machine); src != nil {
		return w.sourceSpaces(src)
	}
	return w.normalSpaces(machine)
}

// machineInUse says whether the machine already has a space to land in.
// A machine with none is not listed at all: a connection nobody made
// yet is not a row, it is an entry in the connection menu.
func (w *Workspace) machineInUse(machine string) bool {
	for _, sp := range w.allSpaces() {
		if sp.Source == machine {
			return true
		}
	}
	return false
}

// plainMachinesInUse are the distros ("wsl:") or hosts ("ssh:") the
// window holds ordinary work on: a tab of their own shell, or a space
// the user made there.
//
// Deliberately not the same list as remoteMachinesInUse: that one drops
// a machine as soon as a source answers to its key, which is right for a
// "which connection should the new tab use" menu and wrong here. A
// herdr core living in a distro is a different kind of connection, and
// its block lists that core's document — the ordinary shell tab of the
// same distro belongs to 本机 all the same, and a list that skipped
// source-backed keys would leave that tab with no row anywhere.
func (w *Workspace) plainMachinesInUse(prefix string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(m string) {
		if m == "" || seen[m] || !strings.HasPrefix(m, prefix) || !isNormalMachine(m) {
			return
		}
		seen[m] = true
		out = append(out, m)
	}
	for _, t := range w.Tabs {
		if !w.isPlainRemoteTab(t) {
			continue
		}
		add(w.tabMachine(t))
	}
	for _, sp := range w.ownSpacesForAll() {
		add(sp.Source)
	}
	return out
}

// jumpToMachine lands on a machine that is already connected: asking for
// a target twice shows where it already lives instead of opening a
// second listing of it. Reports whether the machine was there.
func (w *Workspace) jumpToMachine(machine string) bool {
	if machine == "" || machine == KeyLocal || !w.machineInUse(machine) {
		return false
	}
	sps := w.machineSpaces(machine)
	if len(sps) == 0 {
		return false
	}
	w.enterSpace(sps[0].Key)
	return true
}

// jumpToPlainMachine lands on an ordinary remote machine (WSL/SSH) if it
// is already in use with ordinary tabs/spaces, without hijacking into a
// herdr source sharing the same key.
func (w *Workspace) jumpToPlainMachine(machine string) bool {
	var list []string
	switch {
	case strings.HasPrefix(machine, "wsl:"):
		list = w.plainMachinesInUse("wsl:")
	case strings.HasPrefix(machine, "ssh:"):
		list = w.plainMachinesInUse("ssh:")
	default:
		return false
	}
	for _, m := range list {
		if m == machine {
			w.enterSpace(spaceKey(machine, localSpaceID))
			return true
		}
	}
	return false
}

// renameOwnSpace retitles a space the user made. A machine's default
// space is named after the machine and a herdr space's name is its
// document's, so neither is renamed here.
func (w *Workspace) renameOwnSpace(machine, id, name string) {
	w.spMu.Lock()
	for i := range w.own {
		if w.own[i].Source == machine && w.own[i].ID == id {
			w.own[i].Name = name
			break
		}
	}
	w.spMu.Unlock()
	w.changed()
}

// GroupDemo makes a group of this name on this machine (or finds the one
// that exists), gives it the colour, and moves the active tab into it.
// It is the scenes hook's way of showing the tree's coloured drawers:
// a screenshot of the navigator needs groups that nobody had time to
// click into being.
func (w *Workspace) GroupDemo(name, color string) {
	// The tab is taken before the group is made: making a space switches
	// the window into it, and an empty one leaves the window with no
	// active tab to move at all.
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

// setOwnSpaceColour gives a group its colour, one of TabColors' IDs, or
// takes it away. Only a space the user made has a colour of its own: a
// machine's floor space is not a drawer somebody built, and a herdr
// space's look belongs to its machine's document.
func (w *Workspace) setOwnSpaceColour(machine, id, color string) {
	w.spMu.Lock()
	for i := range w.own {
		if w.own[i].Source == machine && w.own[i].ID == id {
			w.own[i].Color = color
			break
		}
	}
	w.spMu.Unlock()
	w.changed()
}

// ungroupSpace empties a group into its machine's floor space and drops
// the group: the tabs live on and only the label goes, which is what
// Edge's Ungroup does. Closing would end the terminals, and nobody asked
// for that.
func (w *Workspace) ungroupSpace(sp WSpace) {
	if sp.ID == localSpaceID {
		return // the floor has no group to take away
	}
	def := spaceKey(sp.Source, localSpaceID)
	for _, i := range w.spaceTabs(sp.Key) {
		if t := w.Tabs[i]; t != nil {
			t.Space = def
		}
	}
	// Every tab moved, so closeOwnSpace finds nothing to close and only
	// the group itself leaves.
	w.closeOwnSpace(sp)
}

// addSourceSpace makes a space on a herdr machine. Its spaces live in
// the machine's document — herdr-app reads the same file — so the space
// is written there first, and the window switches to it once it exists.
func (w *Workspace) addSourceSpace(src Source, name string) bool {
	hs, ok := src.(*herdrSource)
	if !ok {
		return false
	}
	id, err := hs.AddSpaceDoc(name)
	if err != nil {
		w.srcErr = err.Error()
		w.changed()
		return false
	}
	w.srcErr = ""
	w.enterSpace(spaceKey(src.Key(), id))
	return true
}

// renameSourceSpace retitles a space on a herdr machine, in its own
// document: herdr-app shows the same name, so this is a write to the
// machine rather than a window setting.
func (w *Workspace) renameSourceSpace(sp WSpace, name string) {
	hs, ok := w.srcs.get(sp.Source).(*herdrSource)
	if !ok {
		return
	}
	if err := hs.RenameSpaceDoc(sp.ID, name); err != nil {
		w.srcErr = err.Error()
	} else {
		w.srcErr = ""
	}
	w.changed()
}

// closeOwnSpace closes the tabs of sp and, for a user-made group, removes the
// group itself from the window. On an implicit default space ("默认") that is
// the last remaining workspace, closing it may close the window if now empty;
// otherwise other workspaces stay open.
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
			if w.own[i].Source == sp.Source && w.own[i].ID == sp.ID {
				w.own = append(w.own[:i], w.own[i+1:]...)
				break
			}
		}
		w.spMu.Unlock()
	} else if closedTabs == 0 && w.shouldCloseOnEmpty(sp.Key) && w.OnLastTabClosed != nil {
		// User confirmed closing the last remaining empty workspace ("默认").
		w.OnLastTabClosed()
		return
	}
	if w.space == sp.Key {
		next := spaceKey("", localSpaceID)
		if sp.Source != "" && sp.ID != localSpaceID && w.machineInUse(sp.Source) {
			next = spaceKey(sp.Source, localSpaceID)
		} else if sp.ID == localSpaceID {
			for _, cand := range w.allSpaces() {
				if cand.Key != sp.Key {
					next = cand.Key
					break
				}
			}
		}
		w.useSpace(next)
		return
	}
	w.changed()
}

// sourceSpaces are a machine's spaces as its source keeps them: a herdr
// machine's come from its document; any other source lists its groups.
func (w *Workspace) sourceSpaces(src Source) []WSpace {
	var out []WSpace
	for _, g := range src.Groups() {
		out = append(out, WSpace{Key: spaceKey(src.Key(), g.ID), Source: src.Key(), ID: g.ID, Name: g.Name, Folder: g.Detail, Herdr: true})
	}
	// A machine with no arrangement keeps a space of its own: its
	// terminals open there as tabs, one each. It is "默认" like every
	// other machine's floor — the machine's row says the machine.
	if len(out) == 0 {
		out = append(out, WSpace{Key: spaceKey(src.Key(), "_"), Source: src.Key(), ID: "_", Name: i18n.T("gotta.space.default"), Herdr: true})
	}
	return out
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

// allSpaces lists every space the window knows: this machine's own,
// the ordinary remotes it holds tabs for, and each herdr machine's
// from its document. An ordinary remote shows its spaces only while
// something of it is open — the ssh list on file is a phone book, not
// a presence list.
func (w *Workspace) allSpaces() []WSpace {
	var out []WSpace
	out = append(out, w.normalSpaces("")...)
	for _, m := range w.plainMachinesInUse("wsl:") {
		out = append(out, w.normalSpaces(m)...)
	}
	for _, m := range w.plainMachinesInUse("ssh:") {
		out = append(out, w.normalSpaces(m)...)
	}
	for _, src := range w.srcs.all() {
		out = append(out, w.sourceSpaces(src)...)
	}
	return out
}

// remoteMachinesInUse are the ordinary remote machines — WSL distros,
// ssh hosts — the window knows about, one each: the ones with tabs open,
// and the ones that still hold a space the user made (an emptied space
// is still a space, so its machine is still a row). A machine a herdr
// connection already answers for is that source's listing, not a second
// machine here.
func (w *Workspace) remoteMachinesInUse() []WSpace {
	var out []WSpace
	seen := map[string]bool{}
	add := func(m string) {
		if seen[m] {
			return
		}
		seen[m] = true
		if !strings.HasPrefix(m, "wsl:") && !strings.HasPrefix(m, "ssh:") {
			return
		}
		if w.srcs.get(m) != nil {
			return
		}
		out = append(out, normalDefaultSpace(m))
	}
	for _, t := range w.Tabs {
		add(w.tabMachine(t))
	}
	for _, sp := range w.ownSpacesForAll() {
		add(sp.Source)
	}
	return out
}

// curSpace is the space the strip shows. A key nothing answers to (a
// machine that went away) falls back to this machine's default.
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
// last active tab if still present, otherwise its first tab; a space with
// none shows the empty page.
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

// tabSpace is the space a tab belongs to; "" reads as this machine's
// default.
func (w *Workspace) tabSpace(t *Tab) string {
	if t.Space == "" {
		return spaceKey("", localSpaceID)
	}
	return t.Space
}

// enterSpace switches to a space and, for a herdr machine's space,
// opens the tabs its document keeps — the screens the machine says are
// there. Tabs the user closed come back with the space: herdr's doc is
// the truth about what a space holds.
func (w *Workspace) enterSpace(key string) {
	sp := w.spaceOf(key)
	if sp == nil || !w.isHerdrSpace(*sp) {
		w.useSpace(key)
		return
	}
	src := w.srcs.get(sp.Source)
	if src == nil {
		w.useSpace(key)
		return
	}
	if src.Status() == SourceOffline {
		// A machine that went away is not a closed door: clicking one of
		// its spaces dials it again, and the spaces fill when it answers.
		// A dial already running is left to finish.
		if hs, ok := src.(*herdrSource); ok {
			w.hcDialSourceWith(hs.opts, hs.Name(), key, false)
		}
	} else if src.Status() == SourceConnecting {
		if hs, ok := src.(*herdrSource); ok {
			hs.setTargetSpace(key)
		}
	}
	if src.Status() != SourceOnline {
		w.useSpace(key)
		return
	}
	// The machine's default space holds its terminals: a tab each, for
	// the ones no pane streams yet.
	if sp.ID == "_" {
		if hs, ok := src.(*herdrSource); ok {
			w.openMachineTerminals(hs)
		}
	}
	// The tabs open first, then the switch: the strip lands full.
	for _, g := range src.Groups() {
		if spaceKey(sp.Source, g.ID) != key {
			continue
		}
		for _, e := range g.Entries {
			ref := Ref{Source: sp.Source, Group: g.ID, Entry: e.ID}
			if hs, ok := src.(*herdrSource); ok {
				if t := hs.openTab(ref); t != nil && indexOfTab(w.Tabs, t) >= 0 {
					continue // already a window tab
				}
				if t := w.tabStreaming(src, ref); t != nil {
					// A tab the window's own save brought back streams
					// what this entry names: it is that entry, not a
					// second window onto the same screens.
					hs.remember(ref, t)
					continue
				}
			}
			w.openSourceEntry(src, ref, entryTitle(g, e))
		}
	}
	w.useSpace(key)
}

// entryTitle names the tab a space entry opens: the entry's own name,
// which is what herdr calls that tab.
func entryTitle(g Group, e Entry) string {
	if e.Name != "" {
		return e.Name
	}
	return g.Name
}

// machineSpace is the space a machine's own work lands in: its first
// document space, or a default one named after the machine when herdr
// has arranged nothing.
func (w *Workspace) machineSpace(src Source) string {
	if s := w.sourceSpaces(src); len(s) > 0 {
		return s[0].Key
	}
	return spaceKey(src.Key(), "_")
}

// spaceForMachine is the space a new tab on an ordinary machine joins:
// the one the strip shows when it is the machine's ordinary space, else its default.
func (w *Workspace) spaceForMachine(machine string) string {
	if cur := w.curSpace(); cur.Source == machine && !w.isHerdrSpace(cur) {
		return w.curSpaceKey()
	}
	return spaceKey(machine, localSpaceID)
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

// navSpaceVisible reports whether sp should appear in the left navigator
// and the switcher menu: ordinary spaces with 0 open tabs hide automatically,
// while Herdr spaces remain visible when they have open tabs, remote doc tabs,
// live layout-less terminals, or a non-online connection status.
func (w *Workspace) navSpaceVisible(sp WSpace) bool {
	if len(w.spaceTabs(sp.Key)) > 0 {
		return true
	}
	if !w.isHerdrSpace(sp) {
		return false
	}
	if w.hasHeldInSpace(sp.Key) {
		return true
	}
	src := w.srcs.get(sp.Source)
	if src == nil {
		return false
	}
	if src.Status() != SourceOnline {
		return true
	}
	if sp.ID == "_" {
		hs, ok := src.(*herdrSource)
		if !ok {
			return true
		}
		for _, term := range hs.terms() {
			if term.State == "live" {
				return true
			}
		}
		return false
	}
	for _, g := range src.Groups() {
		if g.ID == sp.ID {
			return len(g.Entries) > 0
		}
	}
	return false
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
	if key == "" || w.isHerdrSpaceKey(key) {
		return
	}
	m, id := splitSpaceKey(key)
	if id == "" || id == localSpaceID {
		return
	}
	w.spMu.Lock()
	for i := range w.own {
		if w.own[i].Source == m && w.own[i].ID == id {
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
	sameMachine := machineOfSpace(exclude)
	for _, t := range w.Tabs {
		if t == nil {
			continue
		}
		if sp := w.tabSpace(t); sp != exclude && machineOfSpace(sp) == sameMachine {
			return sp
		}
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
	return w.tabSpace(w.Tabs[near])
}

// newTabInCurrentSpace opens a tab in the space the strip shows: a
// local shell here, a wsl or ssh session on an ordinary remote, a
// terminal on a herdr machine.
func (w *Workspace) newTabInCurrentSpace() {
	sp := w.curSpace()
	if w.isHerdrSpace(sp) {
		w.newTerminalInSpace(sp)
		return
	}
	switch {
	case sp.Source == "" || sp.Source == "local":
		_ = w.addTab(w.Shell, "")
	case strings.HasPrefix(sp.Source, "wsl:"):
		_ = w.AddTabShell(sp.Source, "")
	case strings.HasPrefix(sp.Source, "ssh:"):
		host := strings.TrimPrefix(sp.Source, "ssh:")
		if p, err := w.makeSSHPane(host, nil); err == nil {
			w.pushTabIn(p, "ssh "+host, w.spaceForMachine(sp.Source))
		}
	default:
		w.newTerminalInSpace(sp)
	}
}

// newTabInSpace opens a tab in a space that is not necessarily the one
// on screen: the navigator's row actions act on the space they are on,
// not on whichever space the strip happens to show.
func (w *Workspace) newTabInSpace(sp WSpace) {
	if w.curSpaceKey() != sp.Key {
		w.enterSpace(sp.Key)
	}
	w.newTabInCurrentSpace()
}

// splitInSpace splits the space's active tab, switching to the space
// first: a split is always "this work area, one more pane".
func (w *Workspace) splitInSpace(sp WSpace, dir int) {
	if w.curSpaceKey() != sp.Key {
		w.enterSpace(sp.Key)
	}
	t := w.ActiveTab()
	if t == nil {
		return
	}
	_ = t.Split(w, dir, true)
}

// newTerminalInSpace asks a herdr machine for a terminal and shows it
// in that machine's space.
func (w *Workspace) newTerminalInSpace(sp WSpace) {
	hs, ok := w.srcs.get(sp.Source).(*herdrSource)
	if !ok {
		return
	}
	if hs.connDead() {
		hs.offlineIf(hs.conn())
	}
	if hs.Status() == SourceOffline {
		w.srcErr = i18n.T("gotta.outline.reconnecting")
		w.hcDialSourceWith(hs.opts, hs.Name(), sp.Key, false)
		w.changed()
		return
	}
	spec, err := hs.Start("")
	if err != nil {
		w.srcErr = err.Error()
		w.changed()
		return
	}
	t := w.openSpecAsTab(hs, spec, "")
	// A tab the window starts is part of the machine's arrangement too:
	// the document is what the next launch (and herdr-app there) reads,
	// and a tab only this window knows would be gone the moment it
	// closes, while its terminal lives on.
	if t != nil {
		w.ensureSourceTabDoc(t)
	}
}

// openSpecAsTab puts a spec's panes in a new window tab of the source's
// space: a terminal the user asked the machine to start, before herdr
// has arranged it into a tab of its own.
func (w *Workspace) openSpecAsTab(src Source, spec *PaneSpec, name string) *Tab {
	root, err := w.nodeForSpec(spec)
	if err != nil {
		w.srcErr = "open: " + err.Error()
		w.changed()
		return nil
	}
	w.srcErr = ""
	// The tab lands in the space the user is working in when that space
	// is this machine's: a + on a machine's second space belongs there,
	// not in the machine's first one.
	key := w.machineSpace(src)
	if cur := w.curSpace(); cur.Source == src.Key() {
		key = cur.Key
	}
	t := &Tab{Root: root, Focused: firstLeaf(root), bounds: map[*PaneNode]ui.Rect{}, Space: key}
	if name != "" {
		t.Rename, t.named = name, true
	}
	w.wireSpecExit(t, root)
	w.Tabs = append(w.Tabs, t)
	w.Activate(len(w.Tabs) - 1)
	return t
}

// spaceTabsRightOf counts the tabs of t's space after it: whether
// "close tabs to the right" has anything to close.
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

// tabMachine is the machine a tab belongs to, read from its space key:
// "" is this machine, "wsl:…" and "ssh:…" the ordinary remotes, a herdr
// source's key one of those machines. The space key is machine + "/" +
// id, and the machine never carries a slash of its own.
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

// healTabSpaces applies spaceForTab to the tabs already in the window,
// once a machine is up and its spaces are known: a stray tab moves to
// this machine's space, and the strip's active tab stays a tab the strip
// shows.
func (w *Workspace) healTabSpaces() {
	for _, t := range w.Tabs {
		if sp := w.spaceForTab(w.tabSpace(t), t); sp != w.tabSpace(t) {
			t.Space = sp
		}
	}
	// The strip shows the space its active tab is in. A tab that just
	// came home takes the strip with it — the person was looking at that
	// tab, and leaving the strip in a space the tab has left shows an
	// empty screen.
	if t := w.ActiveTab(); t != nil && w.tabSpace(t) != w.curSpaceKey() {
		w.space = w.tabSpace(t)
	}
}

// spaceForTab keeps the window's one invariant about spaces: a herdr
// machine's space holds that machine's panes and nothing else. A tab
// saved into one by an older build — a local shell opened while the
// strip happened to stand in a machine's space — comes back to this
// machine's own space instead of showing up in the machine's strip as a
// tab of no machine at all.
func (w *Workspace) spaceForTab(key string, t *Tab) string {
	m := machineOfSpace(key)
	if t == nil || (!w.isHerdrSpaceKey(key) && isNormalMachine(m)) {
		return key
	}
	hasSourceLeaf := false
	for _, n := range t.Leaves() {
		if n.Source == m {
			hasSourceLeaf = true
			break
		}
	}
	if !hasSourceLeaf {
		// The machine's space is not this tab's: the machine may not even be
		// in the window any more (a save from a build before spaces were
		// keyed per machine). Such a tab has nowhere to show, so it comes
		// home to this machine instead of waiting in a space nobody lists.
		return spaceKey("", localSpaceID)
	}
	// The "_" space is a stand-in for a machine whose arrangement had
	// not been read. Once the document answers, a tab parked there
	// comes home to the machine's first real space, where the sidebar
	// lists it: the stand-in's own row is gone the moment there is a
	// real one to show.
	if key == spaceKey(m, "_") {
		if src, ok := w.srcs.get(m).(*herdrSource); ok {
			if sps := w.sourceSpaces(src); len(sps) > 0 && sps[0].ID != "_" {
				return sps[0].Key
			}
		}
	}
	return key
}

// spaceTakes says whether sp may hold a dragged pane. An ordinary
// space holds anything; a herdr machine's space holds that machine's
// terminals — a pane streaming from elsewhere would be a window onto
// nothing there, the same rule a client tab keeps.
func (w *Workspace) spaceTakes(sp WSpace, p PaneContent) bool {
	if !w.isHerdrSpace(sp) {
		return true
	}
	src, ok := w.srcs.get(sp.Source).(*herdrSource)
	if !ok {
		return true
	}
	addr := hcPaneAddr(p)
	if addr == "" {
		return false
	}
	m, _ := hc.MachineOf(addr)
	return m == src.machine
}

// dropTabOnSpace commits a tab dragged onto a space's outline row: the
// tab joins that space and the strip switches to it. An ordinary tab
// re-keys; a herdr machine's tab moves in the machine's document first —
// the write herdr-app itself makes — because the document, not this
// window, is the truth about that machine's spaces.
func (w *Workspace) dropTabOnSpace(from int, sp WSpace) {
	if from < 0 || from >= len(w.Tabs) {
		return
	}
	// The drop took the drag: the release must not also tear the tab
	// out of the window, which is what a release below the strip
	// otherwise reads as.
	w.tabDrag = nil
	dragChipHide()
	t := w.Tabs[from]
	if w.tabSpace(t) == sp.Key {
		return
	}
	if w.tabMachine(t) != sp.Source || w.isHerdrSpaceKey(w.tabSpace(t)) != w.isHerdrSpace(sp) {
		w.srcErr = i18n.T("gotta.space.drop_machine")
		w.changed()
		return
	}
	// A herdr tab with an entry in the document moves there first; one
	// the user started by hand (no entry yet) just re-keys.
	if w.isHerdrSpace(sp) {
		if src, ok := w.srcs.get(sp.Source).(*herdrSource); ok {
			if ref, found := src.refOf(t); found {
				if err := src.MoveTabDoc(ref.Entry, ref.Group, sp.ID); err != nil {
					w.srcErr = err.Error()
					w.changed()
					return
				}
			}
		}
	}
	oldSp := w.tabSpace(t)
	t.Space = sp.Key
	if oldSp != sp.Key && len(w.spaceTabs(oldSp)) == 0 && !w.isHerdrSpaceKey(oldSp) {
		w.pruneOwnSpace(oldSp)
	}
	w.srcErr = ""
	w.enterSpace(sp.Key)
	w.Activate(indexOfTab(w.Tabs, t))
}

// movePaneToSpace commits a pane dragged onto a space's outline row:
// it leaves its tab and becomes a new tab of that space, which the
// strip then switches to. Within one space panes keep the drag they
// always had; this is the cross-space gesture the strip cannot show.
func (w *Workspace) movePaneToSpace(src *PaneNode, sp WSpace) {
	home := w.tabOf(src)
	if home == nil || src == nil || src.Leaf == nil {
		return
	}
	// The drop took the drag: the release has nothing left to commit.
	w.paneDrag = nil
	dragChipHide()
	if !w.spaceTakes(sp, src.Leaf) {
		w.srcErr = i18n.T("gotta.space.drop_machine")
		w.changed()
		return
	}
	// A herdr machine's space keeps its arrangements in the machine's
	// document, so the pane's new tab is written there before the pane
	// leaves the arrangement it came from: a document naming neither
	// would let the machine collect a terminal that is still on screen.
	// A write that fails leaves the drag unmoved, as a tab drag does.
	var hs *herdrSource
	var tabRef string
	if w.isHerdrSpace(sp) {
		if s, ok := w.srcs.get(sp.Source).(*herdrSource); ok {
			id, err := s.AddTabDoc(sp.ID, sourceBox(src))
			if err != nil {
				w.srcErr = err.Error()
				w.changed()
				return
			}
			hs, tabRef = s, id
		}
	}
	oldSp := w.tabSpace(home)
	// Out of the home tree, whole: no Close, the pane keeps running.
	if src == home.Root {
		home.Root = nil
	} else if parent, which := home.parentOf(src); parent != nil {
		sib := parent.Ch[1-which]
		*parent = *sib
		if home.Focused == sib {
			home.Focused = parent
		}
	}
	t := &Tab{Root: src, Focused: src, bounds: map[*PaneNode]ui.Rect{}, Space: sp.Key}
	w.wireLeaf(t, src)
	if hs != nil {
		// The new tab is a tab of the document now: later drags and
		// closes inside it find their ref, and the tab it left gives
		// the pane back out of its arrangement.
		hs.remember(Ref{Source: hs.key, Group: sp.ID, Entry: tabRef}, t)
		w.syncSourceTab(home)
	}
	w.Tabs = append(w.Tabs, t)
	w.srcErr = ""
	w.closeIfEmpty(home)
	if oldSp != sp.Key && len(w.spaceTabs(oldSp)) == 0 && !w.isHerdrSpaceKey(oldSp) {
		w.pruneOwnSpace(oldSp)
	}
	w.enterSpace(sp.Key)
	w.Activate(indexOfTab(w.Tabs, t))
}

// fixActive aims Active back inside the space the strip shows: a
// removal shifts indexes, and an Active that now names another space's
// tab is a tab nothing shows and no strip highlights.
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

// emptySpacePage is the content area when the space has no tab up.
func (w *Workspace) emptySpacePage(c *ui.Context, th *theme.Theme) {
	u := th.UI()
	sp := w.curSpace()
	ui.Column(c).Fill().Gap(10).AlignItems(ui.Center).Center().Children(func() {
		if w.isHerdrSpace(sp) {
			if hs, ok := w.srcs.get(sp.Source).(*herdrSource); ok {
				switch hs.Status() {
				case SourceConnecting:
					ui.Text(c, i18n.T("gotta.outline.connecting_long")).FontSize(fonts.Scale(fonts.SizeBody)).TextColor(u.TextMuted)
					ui.Text(c, sp.Name).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted.Alpha(0.8))
					return
				case SourceOffline:
					ui.Text(c, i18n.T("gotta.space.offline")).FontSize(fonts.Scale(fonts.SizeBody)).TextColor(u.TextMuted)
					ui.Text(c, sp.Name).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted.Alpha(0.8))
					if w.srcErr != "" {
						ui.Text(c, w.srcErr).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(ui.Hex("#e05561"))
					}
					if ui.Button(c, i18n.T("gotta.outline.reconnect")).Clicked() {
						w.hcDialSourceWith(hs.opts, hs.Name(), sp.Key, false)
					}
					return
				}
			}
		}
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
