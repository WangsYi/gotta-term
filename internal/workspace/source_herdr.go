package workspace

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"strings"
	"sync"
	"time"

	"gotta/internal/hc"
	"gotta/internal/i18n"
)

// herdrSource is one herdr machine: a core connection, the spaces it
// keeps in its `herdr-app` document, and the actions a pane on it
// answers to. It is the whole herdr integration, behind the Source
// interface — the window never sees a core.
//
// Herdr's model is machine → space → tab → pane. A space is a place to
// work and a tab is a piece of work inside it; the pane tree of a tab is
// the same shape as a Tab's. Groups are the spaces, entries their tabs,
// and Open turns one tab's tree into a PaneSpec.
type herdrSource struct {
	key     string // what a pane remembers: the machine's name, or where it came from
	name    string
	opts    hc.Options
	machine string
	label   string

	c   *hc.Conn
	sub hcSource

	mu            sync.Mutex
	status        SourceStatus
	everConnected bool
	dialing       bool
	autoAttempts  int
	closed        bool
	targetSpace   string
	layout        hc.Layout
	loaded        bool
	lver          uint64
	lerr          string

	// wmu serializes document writes. Two closes and a drag can queue
	// writes at once, and every write carries the version it read: an
	// unserialized second would fail its compare-and-set and the change
	// it carried would quietly not land.
	wmu sync.Mutex

	watch func(SourceEvent)

	// open remembers the tab an entry became: a space opened twice is
	// the same space, so a second click brings that tab forward.
	open map[Ref]*Tab

	// repaired remembers the terminal started in place of one the core
	// forgot. The document write can lose the version race — herdr-app
	// writes the same document — and without this a space reopened while
	// the write keeps losing would cost a terminal per visit.
	repaired map[string]string

	// pendKills/pendRemoves/pendSpaces are closes a lost link could not
	// perform. A close only counts when the machine hears about it: a
	// kill that never landed or a document that still names the tab
	// resurrects both at the next read, agent and all. The next link
	// flushes these after refreshing the document.
	pendKills   map[string]bool
	pendRemoves map[[2]string]bool // space id, tab id
	pendSpaces  map[string]bool
}

// newHerdrSource wraps a connection in a source. The link is already
// dialed by the caller: a source never dials itself, so the window can
// show "connecting" before there is one.
func newHerdrSource(opts hc.Options, c *hc.Conn, sub hcSource) *herdrSource {
	key := sourceKey(opts)
	name := sourceLocation(opts)
	s := &herdrSource{
		key:           key,
		name:          name,
		opts:          opts,
		machine:       opts.Machine,
		label:         name,
		c:             c,
		sub:           sub,
		status:        SourceOnline,
		everConnected: c != nil || sub != nil,
	}
	if c == nil {
		s.status = SourceConnecting
	}
	if c != nil {
		if n := c.Hello().Core.Name; n != "" {
			s.name = n
		}
	}
	if opts.Machine != "" {
		s.name = opts.Machine
	}
	// This machine's own core is a machine of its own in the list: the
	// same machine the shells run on, but its tabs are the herdr-app
	// document's. The two never mix, so they are two rows — both say
	// "本机", and the row's HERDR pill says which one is the connection.
	if opts.Machine == "" && opts.Via == "" && opts.Wsl == "" {
		s.name = i18n.T("gotta.hc.local_herdr")
	}
	return s
}

// sourceKey is what a pane remembers about where its stream comes from:
// the machine's name, else the way in.
func sourceKey(opts hc.Options) string {
	key := sourceLocation(opts)
	if opts.Session != "" {
		key += "#session=" + url.QueryEscape(opts.Session)
	}
	return key
}

func sourceLocation(opts hc.Options) string {
	switch {
	case opts.Machine != "":
		return opts.Machine
	case opts.Via != "":
		return opts.Via
	case opts.Wsl != "":
		return "wsl:" + opts.Wsl
	}
	return "core"
}

// Start runs a shell in a folder on the machine: a split of a pane of
// this machine is another terminal here, in the same folder.
func (s *herdrSource) Start(cwd string) (*PaneSpec, error) {
	s.mu.Lock()
	c, key, machine := s.c, s.key, s.machine
	s.mu.Unlock()
	if c == nil {
		return nil, errors.New(i18n.T("gotta.outline.core_offline"))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// A folder the core does not have is no reason to refuse: the core
	// starts the shell where it can and says where.
	// NoParent: the new terminal belongs to the machine, not to the one
	// it was split from. A pane that ended would otherwise take its
	// splits with it, which is not what a core keeps terminals for.
	// On: the terminal has to be born on the machine. Without it the
	// local core starts a shell of its own in a folder only that
	// machine has — a split on a Linux box read "cannot start
	// pwsh.exe: the directory name is invalid".
	res, err := c.Run(ctx, hc.RunParams{Cwd: cwd, NoParent: true, On: machine})
	if err != nil {
		return nil, err
	}
	return &PaneSpec{Source: key, Term: res.Address, Cwd: cwd}, nil
}

// openTab is the tab an entry already has, nil when it has none or the
// tab is gone.
func (s *herdrSource) openTab(ref Ref) *Tab {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.open[ref]
}

// refOf is the document entry a window tab was opened as, when it has
// one: a tab the user started by hand has no entry yet.
func (s *herdrSource) refOf(t *Tab) (Ref, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for ref, opened := range s.open {
		if opened == t {
			return ref, true
		}
	}
	return Ref{}, false
}

// MoveTabDoc moves one of the machine's tabs to another of its spaces
// in the `herdr-app` document — the write herdr-app itself makes when a
// tab is dragged between its screens. The document is the truth about
// that machine's spaces, so the move only lands when the write does;
// on success the in-memory layout and the open-tab map follow it, and
// the window's tab is still the same tab the document now names.
func (s *herdrSource) MoveTabDoc(tabID, fromSpace, toSpace string) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	s.mu.Lock()
	c, machine, ver := s.c, s.machine, s.lver
	l := s.layout
	s.mu.Unlock()
	if c == nil {
		return errors.New(i18n.T("gotta.outline.core_offline"))
	}
	if l.SpaceOf(fromSpace) == nil || l.SpaceOf(toSpace) == nil {
		return errors.New("no such space: " + fromSpace + " -> " + toSpace)
	}
	idx := -1
	for i := range l.SpaceOf(fromSpace).Tabs {
		if l.SpaceOf(fromSpace).Tabs[i].ID == tabID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return errors.New("no such tab: " + tabID)
	}
	// Work on a copy: a write that fails must not leave the machine's
	// document half-moved in memory.
	l = cloneLayout(l)
	from, to := l.SpaceOf(fromSpace), l.SpaceOf(toSpace)
	tb := from.Tabs[idx]
	from.Tabs = append(from.Tabs[:idx], from.Tabs[idx+1:]...)
	to.Tabs = append(to.Tabs, tb)
	writeLayout := cloneLayout(l)
	// The write speaks the machine's own names: this window's prefixed
	// terminals go back to the bare ids herdr-app there reads.
	if s.prefixedNamespace() {
		localizeLayoutTerminals(&writeLayout, machine)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	nv, err := c.DocSet(ctx, hc.DocNameHerdr, machine, writeLayout, ver)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.layout, s.lver = l, nv
	old := Ref{Source: s.key, Group: fromSpace, Entry: tabID}
	if t, ok := s.open[old]; ok {
		delete(s.open, old)
		if s.open == nil {
			s.open = map[Ref]*Tab{}
		}
		s.open[Ref{Source: s.key, Group: toSpace, Entry: tabID}] = t
	}
	s.mu.Unlock()
	return nil
}

// remember records the tab an entry opened as.
func (s *herdrSource) remember(ref Ref, t *Tab) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.open == nil {
		s.open = map[Ref]*Tab{}
	}
	s.open[ref] = t
}

// KillTerm ends a terminal on the machine for real: the program stops
// and the core stops listing it. A pane of this machine closed in the
// window takes its terminal with it — only program exit, which shuts
// pane processes without closing tabs, leaves the machine alone.
func (s *herdrSource) KillTerm(addr string) error {
	return s.killTermWith(s.conn(), addr)
}

func (s *herdrSource) killTermWith(c *hc.Conn, addr string) error {
	if c == nil {
		return errors.New(i18n.T("gotta.outline.core_offline"))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// One that already ended only needs its listing gone.
	_ = c.Kill(ctx, addr)
	// The core records the exit a moment after the kill and rm answers
	// "still running" until it has: retry that window instead of
	// reporting a failed close.
	for i := 0; i < 40; i++ {
		err := c.Rm(ctx, addr)
		if err == nil || hcNoTerminal(err) {
			return nil
		}
		if !strings.Contains(err.Error(), "still running") {
			return err
		}
		time.Sleep(50 * time.Millisecond)
	}
	// rm kept refusing: the kill did not land, and reporting success
	// would leave the agent running while the window believes it ended.
	return fmt.Errorf("hc: %s is still running after the kill", addr)
}

// pendKill remembers a terminal whose end a lost link could not
// perform, so a later link finishes the close instead of the agent
// outliving its tab forever.
func (s *herdrSource) pendKill(addr string) {
	if addr == "" {
		return
	}
	s.mu.Lock()
	if s.pendKills == nil {
		s.pendKills = map[string]bool{}
	}
	s.pendKills[addr] = true
	s.mu.Unlock()
}

// pendRemove remembers a document tab a lost link could not drop.
func (s *herdrSource) pendRemove(spaceID, tabID string) {
	s.mu.Lock()
	if s.pendRemoves == nil {
		s.pendRemoves = map[[2]string]bool{}
	}
	s.pendRemoves[[2]string{spaceID, tabID}] = true
	s.mu.Unlock()
}

// pendSpace remembers a document space a lost link could not drop.
func (s *herdrSource) pendSpace(spaceID string) {
	if spaceID == "" {
		return
	}
	s.mu.Lock()
	if s.pendSpaces == nil {
		s.pendSpaces = map[string]bool{}
	}
	s.pendSpaces[spaceID] = true
	s.mu.Unlock()
}

// flushPending finishes closes a lost link could not perform: the
// terminals end, then the document drops the tabs and spaces, so the
// read that follows — and the next launch — never sees them again.
// Callers run it beside the UI thread right after a successful
// document read, where the version in hand is current.
func (s *herdrSource) flushPending() {
	s.flushPendingWith(s.conn())
}

func (s *herdrSource) flushPendingWith(c *hc.Conn) {
	s.mu.Lock()
	var kills []string
	for a := range s.pendKills {
		kills = append(kills, a)
	}
	var removes [][2]string
	for r := range s.pendRemoves {
		removes = append(removes, r)
	}
	var spaces []string
	for id := range s.pendSpaces {
		spaces = append(spaces, id)
	}
	s.mu.Unlock()
	if c == nil || (len(kills) == 0 && len(removes) == 0 && len(spaces) == 0) {
		return
	}
	for _, addr := range kills {
		if err := s.killTermWith(c, addr); err == nil {
			s.mu.Lock()
			delete(s.pendKills, addr)
			s.mu.Unlock()
		}
	}
	for _, r := range removes {
		if err := s.removeTabDocWith(c, r[0], r[1]); err == nil {
			s.mu.Lock()
			delete(s.pendRemoves, r)
			s.mu.Unlock()
		}
	}
	for _, id := range spaces {
		if err := s.removeSpaceDocWith(c, id); err == nil {
			s.mu.Lock()
			delete(s.pendSpaces, id)
			s.mu.Unlock()
		}
	}
}

// loadAndFlushWith flushes any queued remote closes off the UI thread when
// a connection comes up (Plan A leaves layout state in Gotta's workspace.json).
func (s *herdrSource) loadAndFlushWith(ctx context.Context, c *hc.Conn) error {
	if s == nil || c == nil {
		return nil
	}
	s.flushPendingWith(c)
	s.mu.Lock()
	s.loaded = true
	s.mu.Unlock()
	return nil
}

// RemoveTabDoc takes a tab out of the machine's document. A close is
// real only when the arrangement forgets the tab too: a document that
// still names a killed terminal would grow a replacement pane at the
// next open.
func (s *herdrSource) RemoveTabDoc(spaceID, tabID string) error {
	return s.removeTabDocWith(s.conn(), spaceID, tabID)
}

func (s *herdrSource) removeTabDocWith(c *hc.Conn, spaceID, tabID string) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	s.mu.Lock()
	machine, ver := s.machine, s.lver
	l := s.layout
	s.mu.Unlock()
	if c == nil {
		return errors.New(i18n.T("gotta.outline.core_offline"))
	}
	if l.SpaceOf(spaceID) == nil {
		return nil // the document never held it
	}
	idx := -1
	for i := range l.SpaceOf(spaceID).Tabs {
		if l.SpaceOf(spaceID).Tabs[i].ID == tabID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil // not the document's to forget
	}
	l = cloneLayout(l)
	sp := l.SpaceOf(spaceID)
	sp.Tabs = append(sp.Tabs[:idx], sp.Tabs[idx+1:]...)
	writeLayout := cloneLayout(l)
	if s.prefixedNamespace() {
		localizeLayoutTerminals(&writeLayout, machine)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	nv, err := c.DocSet(ctx, hc.DocNameHerdr, machine, writeLayout, ver)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.layout, s.lver = l, nv
	delete(s.open, Ref{Source: s.key, Group: spaceID, Entry: tabID})
	s.mu.Unlock()
	return nil
}

// RemoveSpaceDoc takes a whole space out of the machine's document —
// closing a space closes its tabs for real, and the arrangement drops
// the space with them.
func (s *herdrSource) RemoveSpaceDoc(spaceID string) error {
	return s.removeSpaceDocWith(s.conn(), spaceID)
}

func (s *herdrSource) removeSpaceDocWith(c *hc.Conn, spaceID string) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	s.mu.Lock()
	machine, ver := s.machine, s.lver
	l := s.layout
	s.mu.Unlock()
	if c == nil {
		return errors.New(i18n.T("gotta.outline.core_offline"))
	}
	idx := -1
	for i := range l.Spaces {
		if l.Spaces[i].ID == spaceID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil // not the document's to forget
	}
	l = cloneLayout(l)
	l.Spaces = append(l.Spaces[:idx], l.Spaces[idx+1:]...)
	writeLayout := cloneLayout(l)
	if s.prefixedNamespace() {
		localizeLayoutTerminals(&writeLayout, machine)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	nv, err := c.DocSet(ctx, hc.DocNameHerdr, machine, writeLayout, ver)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.layout, s.lver = l, nv
	for ref := range s.open {
		if ref.Group == spaceID {
			delete(s.open, ref)
		}
	}
	s.mu.Unlock()
	return nil
}

// WriteTabDoc puts a window tab's arrangement into the machine's
// document: this window is as much a writer of that machine as its own
// app is, and a split or a drag here must survive the window to count.
// The tree arrives already serialized — the window mutates its tree on
// the UI thread while this write runs beside it. A nil root means the
// tab holds nothing: the document drops the tab.
func (s *herdrSource) WriteTabDoc(ref Ref, root *hc.PaneBox) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	s.mu.Lock()
	c, machine, ver := s.c, s.machine, s.lver
	l := s.layout
	s.mu.Unlock()
	if c == nil {
		return errors.New(i18n.T("gotta.outline.core_offline"))
	}
	if l.SpaceOf(ref.Group) == nil {
		return nil // the space is gone from the document already
	}
	l = cloneLayout(l)
	sp := l.SpaceOf(ref.Group)
	tb := sp.TabOf(ref.Entry)
	if tb == nil {
		return nil // not the document's to write
	}
	if root == nil {
		for i := range sp.Tabs {
			if sp.Tabs[i].ID == ref.Entry {
				sp.Tabs = append(sp.Tabs[:i], sp.Tabs[i+1:]...)
				break
			}
		}
	} else {
		// The machine names a tab's root after the tab itself; ours
		// match so a document we rewrite reads native there.
		root.ID = ref.Entry
		tb.Root = root
	}
	writeLayout := cloneLayout(l)
	if s.prefixedNamespace() {
		localizeLayoutTerminals(&writeLayout, machine)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	nv, err := c.DocSet(ctx, hc.DocNameHerdr, machine, writeLayout, ver)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.layout, s.lver = l, nv
	if root == nil {
		delete(s.open, ref)
	}
	s.mu.Unlock()
	return nil
}

// AddTabDoc gives one of the machine's spaces a new tab holding box —
// the entry herdr-app itself writes when a pane of that machine leaves
// one arrangement for another, which is what a pane dropped on a
// space's row in the outline does here. It returns the id the document
// named the tab, for the window tab to remember as its ref.
func (s *herdrSource) AddTabDoc(spaceID string, root *hc.PaneBox) (string, error) {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	s.mu.Lock()
	c, machine, ver := s.c, s.machine, s.lver
	l := s.layout
	s.mu.Unlock()
	if c == nil {
		return "", errors.New(i18n.T("gotta.outline.core_offline"))
	}
	if root == nil {
		return "", errors.New("no terminal to arrange")
	}
	if l.SpaceOf(spaceID) == nil {
		return "", errors.New("no such space: " + spaceID)
	}
	// Work on a copy: a write that fails must not leave the machine's
	// document half-grown in memory.
	l = cloneLayout(l)
	id := tabBoxID()
	root.ID = id
	sp := l.SpaceOf(spaceID)
	sp.Tabs = append(sp.Tabs, hc.LayoutTab{ID: id, Root: root})
	writeLayout := cloneLayout(l)
	if s.prefixedNamespace() {
		localizeLayoutTerminals(&writeLayout, machine)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	nv, err := c.DocSet(ctx, hc.DocNameHerdr, machine, writeLayout, ver)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.layout, s.lver = l, nv
	s.mu.Unlock()
	return id, nil
}

// AddSpaceDoc gives the machine another place to work — the space
// herdr-app's own menu makes, written where both apps read it. The name
// is the user's; an empty one is left to the document, which names an
// unnamed space after the folder of its first terminal. It returns the
// id the document named the space, which is this window's key for it.
func (s *herdrSource) AddSpaceDoc(name string) (string, error) {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	s.mu.Lock()
	c, machine, ver := s.c, s.machine, s.lver
	l := s.layout
	s.mu.Unlock()
	if c == nil {
		return "", errors.New(i18n.T("gotta.outline.core_offline"))
	}
	// Work on a copy: a write that fails must not leave the document
	// half-grown in memory.
	l = cloneLayout(l)
	id := docBoxID("sp")
	l.Spaces = append(l.Spaces, hc.Space{ID: id, Name: name})
	writeLayout := cloneLayout(l)
	if s.prefixedNamespace() {
		localizeLayoutTerminals(&writeLayout, machine)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	nv, err := c.DocSet(ctx, hc.DocNameHerdr, machine, writeLayout, ver)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.layout, s.lver = l, nv
	s.mu.Unlock()
	return id, nil
}

// RenameSpaceDoc retitles a space in the machine's document: a space's
// name is the machine's, and herdr-app shows it too, so renaming here
// is a write there rather than a setting of this window.
func (s *herdrSource) RenameSpaceDoc(spaceID, name string) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	s.mu.Lock()
	c, machine, ver := s.c, s.machine, s.lver
	l := s.layout
	s.mu.Unlock()
	if c == nil {
		return errors.New(i18n.T("gotta.outline.core_offline"))
	}
	if l.SpaceOf(spaceID) == nil {
		return nil // not the document's to rename
	}
	l = cloneLayout(l)
	l.SpaceOf(spaceID).Name = name
	writeLayout := cloneLayout(l)
	if s.prefixedNamespace() {
		localizeLayoutTerminals(&writeLayout, machine)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	nv, err := c.DocSet(ctx, hc.DocNameHerdr, machine, writeLayout, ver)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.layout, s.lver = l, nv
	s.mu.Unlock()
	return nil
}

// docBoxID names a node of an arrangement this window writes. The
// machine's ids are a prefix plus hex; ours match the shape.
func docBoxID(prefix string) string {
	var b [15]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%s%d", prefix, time.Now().UnixNano())
	}
	return prefix + hex.EncodeToString(b[:])
}

// paneBoxID names a block of an arrangement: the machine calls a pane
// node "p" plus hex.
func paneBoxID() string { return docBoxID("p") }

// tabBoxID names a tab of an arrangement: "tb" plus hex, as herdr-app
// names the tabs it writes.
func tabBoxID() string { return docBoxID("tb") }

// sourceBox is a window tab's tree as the machine's document writes
// it: a block per pane, a row or column per split with the halves'
// weights the split's percent. A pane the machine cannot name — an
// editor, a repair card — has no block; the arrangement drops it.
func sourceBox(n *PaneNode) *hc.PaneBox {
	if n == nil {
		return nil
	}
	if n.Leaf != nil {
		addr := hcPaneAddr(n.Leaf)
		if addr == "" {
			return nil
		}
		return &hc.PaneBox{Type: "block", ID: paneBoxID(), Content: &hc.BoxContent{Terminal: addr}}
	}
	a, b := sourceBox(n.Ch[0]), sourceBox(n.Ch[1])
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	typ := "row"
	if n.Dir == DirV {
		typ = "column"
	}
	p := n.Percent
	if p <= 0 || p >= 100 {
		p = 50
	}
	a.Size = &hc.BoxSize{Weight: p / 100}
	b.Size = &hc.BoxSize{Weight: 1 - p/100}
	return &hc.PaneBox{Type: typ, ID: paneBoxID(), Children: []hc.PaneBox{*a, *b}}
}

// repairedTerm is the terminal this session started where one was
// missing, "" when it has started none.
func (s *herdrSource) repairedTerm(from string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.repaired[from]
}

// rememberRepair keeps that terminal, so the next open of the same pane
// streams it again instead of starting a second one.
func (s *herdrSource) rememberRepair(from, to string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.repaired == nil {
		s.repaired = map[string]string{}
	}
	s.repaired[from] = to
}

func (s *herdrSource) Key() string  { return s.key }
func (s *herdrSource) Name() string { return s.name }

// setLabel renames the source after a dial that named its way in: a key
// like "wsl:archlinux" is an address, not the name a person typed.
func (s *herdrSource) setLabel(label string) {
	if label == "" {
		return
	}
	s.name = label
}

// terms are the machine's terminals as the core last reported them:
// its own machine's, out of everything the core can see — a machine
// connection watches through the local core, which sees more.
func (s *herdrSource) terms() []hc.Terminal {
	s.mu.Lock()
	sub, machine := s.sub, s.machine
	s.mu.Unlock()
	if sub == nil {
		return nil
	}
	all := sub.Terminals()
	out := make([]hc.Terminal, 0, len(all))
	for _, t := range all {
		if m, _ := hc.MachineOf(t.Address); m == machine {
			out = append(out, t)
		}
	}
	return out
}

// Terminal is one terminal of the machine as the core last reported it,
// nil when the core does not list it. It is how a pane asks whether the
// program behind it is still running, which decides whether a dead
// stream is reattached or its screen kept.
func (s *herdrSource) Terminal(addr string) *hc.Terminal {
	s.mu.Lock()
	sub := s.sub
	s.mu.Unlock()
	if sub == nil || addr == "" {
		return nil
	}
	return sub.Get(addr)
}

// Missing says whether the machine's reported terminal set is a full one
// and does not hold addr — the document keeps a pane the core has
// forgotten. A set nobody has reported yet (no link, or an empty list)
// knows nothing, and "unknown" must never read as "gone": that is the
// same mistake that once closed tabs for terminals the core had not
// mentioned yet.
func (s *herdrSource) Missing(addr string) bool {
	if addr == "" {
		return false
	}
	s.mu.Lock()
	sub, machine := s.sub, s.machine
	s.mu.Unlock()
	if sub == nil {
		return false
	}
	all := sub.Terminals()
	if len(all) == 0 {
		// A subscription starts from a snapshot, so an empty list from a
		// real one is a core with nothing running: every terminal the
		// document names is gone. A fixture that reports nothing is a
		// different thing — it has not spoken.
		_, live := sub.(*hc.Subscription)
		return live
	}
	// A machine connection's terminals come through the core that
	// reaches it, addressed "machine/term"; a local document's are
	// plain. Both are the same terminal here.
	for _, t := range all {
		if t.Address == addr {
			return false
		}
		if machine != "" && t.Address == machine+"/"+addr {
			return false
		}
	}
	return true
}

// ReplaceTerm points the `herdr-app` document at a new terminal where a
// pane's old one used to be. Herdr's document is the truth about a
// machine's spaces, so a pane filled with a fresh terminal is only half
// a repair until the document says the same — otherwise the next open
// names the gone terminal again, and the space breeds a shell per visit.
//
// The write is the same versioned doc.set herdr-app itself makes; a
// conflict leaves the document to whoever won it.
func (s *herdrSource) ReplaceTerm(from, to string) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	s.mu.Lock()
	c, machine, ver, l := s.c, s.machine, s.lver, s.layout
	s.mu.Unlock()
	if c == nil {
		return errors.New(i18n.T("gotta.outline.core_offline"))
	}
	if from == "" || to == "" || from == to {
		return nil
	}
	nl := cloneLayout(l)
	if !retargetLayout(&nl, from, to) {
		// Nothing in the document names it: a tab the user started by
		// hand, or a document another writer already repaired.
		return nil
	}
	// The write speaks the machine's own names: herdr-app there reads
	// bare ids, so this window's prefixed ones go back to bare.
	writeLayout := cloneLayout(nl)
	if s.prefixedNamespace() {
		localizeLayoutTerminals(&writeLayout, machine)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	nv, err := c.DocSet(ctx, hc.DocNameHerdr, machine, writeLayout, ver)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.layout, s.lver = nl, nv
	s.mu.Unlock()
	return nil
}

// cloneLayout copies a layout deep enough to write back without moving
// the version the window is still reading.
func cloneLayout(l hc.Layout) hc.Layout {
	out := hc.Layout{Spaces: make([]hc.Space, len(l.Spaces))}
	for i := range l.Spaces {
		sp := l.Spaces[i]
		tabs := make([]hc.LayoutTab, len(sp.Tabs))
		for j := range sp.Tabs {
			tabs[j] = sp.Tabs[j]
			tabs[j].Root = cloneBox(sp.Tabs[j].Root)
		}
		sp.Tabs = tabs
		out.Spaces[i] = sp
	}
	return out
}

func cloneBox(b *hc.PaneBox) *hc.PaneBox {
	if b == nil {
		return nil
	}
	out := *b
	if b.Content != nil {
		c := *b.Content
		out.Content = &c
	}
	if b.Size != nil {
		z := *b.Size
		out.Size = &z
	}
	if len(b.Children) > 0 {
		out.Children = make([]hc.PaneBox, len(b.Children))
		for i := range b.Children {
			if cb := cloneBox(&b.Children[i]); cb != nil {
				out.Children[i] = *cb
			}
		}
	}
	return &out
}

// retargetLayout swaps one terminal for another wherever the document
// names it. It reports whether anything changed.
func retargetLayout(l *hc.Layout, from, to string) bool {
	hit := false
	for i := range l.Spaces {
		for j := range l.Spaces[i].Tabs {
			if retargetBox(l.Spaces[i].Tabs[j].Root, from, to) {
				hit = true
			}
		}
	}
	return hit
}

func retargetBox(b *hc.PaneBox, from, to string) bool {
	if b == nil {
		return false
	}
	hit := false
	if b.Content != nil && b.Content.Terminal == from {
		b.Content.Terminal = to
		hit = true
	}
	for i := range b.Children {
		if retargetBox(&b.Children[i], from, to) {
			hit = true
		}
	}
	return hit
}

func (s *herdrSource) Status() SourceStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status == SourceOnline && s.c != nil && s.c.Err() != nil {
		return SourceOffline
	}
	return s.status
}

func (s *herdrSource) conn() *hc.Conn {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.c
}

func (s *herdrSource) hasSub() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sub != nil
}

func (s *herdrSource) connDead() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.c != nil && s.c.Err() != nil
}

func (s *herdrSource) beginDial(targetSpace string, resetAuto bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.dialing {
		if !s.closed && targetSpace != "" {
			s.targetSpace = targetSpace
		}
		return false
	}
	s.dialing = true
	s.status = SourceConnecting
	s.loaded = false
	if targetSpace != "" {
		s.targetSpace = targetSpace
	}
	if resetAuto {
		s.autoAttempts = 0
	}
	return true
}

func (s *herdrSource) isDialing() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dialing
}

func (s *herdrSource) endDial() {
	s.mu.Lock()
	s.dialing = false
	s.mu.Unlock()
}

func (s *herdrSource) isEverConnected() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.everConnected
}

func (s *herdrSource) markEverConnected() {
	s.mu.Lock()
	s.everConnected = true
	s.mu.Unlock()
}

func (s *herdrSource) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *herdrSource) setTargetSpace(key string) {
	if key == "" {
		return
	}
	s.mu.Lock()
	s.targetSpace = key
	s.mu.Unlock()
}

func (s *herdrSource) takeTargetSpace() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := s.targetSpace
	s.targetSpace = ""
	return k
}

func (s *herdrSource) offlineIf(c *hc.Conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || (c != nil && s.c != c) || s.status == SourceOffline {
		return false
	}
	s.status = SourceOffline
	return true
}

func (s *herdrSource) nextAutoDelay(delays []time.Duration) (time.Duration, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.autoAttempts >= len(delays) {
		return 0, false
	}
	d := delays[s.autoAttempts]
	s.autoAttempts++
	return d, true
}

// setLink is how a reconnect hands a fresh connection over.
func (s *herdrSource) setLink(c *hc.Conn, sub hcSource) {
	s.mu.Lock()
	oldC, oldSub := s.c, s.sub
	if oldC == c {
		oldC = nil
	}
	if oldSub == sub {
		oldSub = nil
	}
	s.c, s.sub = c, sub
	if c != nil || sub != nil {
		s.status = SourceOnline
		s.everConnected = true
		s.autoAttempts = 0
	} else {
		s.loaded = false
	}
	s.mu.Unlock()
	if oldSub != nil || oldC != nil {
		go func() {
			if ssub, ok := oldSub.(*hc.Subscription); ok && ssub != nil {
				_ = ssub.Close()
			}
			if oldC != nil {
				_ = oldC.Close()
			}
		}()
	}
}

// offline marks the link lost. The layout is kept: the spaces are still
// the machine's, even when nothing can be reached.
func (s *herdrSource) offline() {
	s.mu.Lock()
	s.status = SourceOffline
	s.mu.Unlock()
}

// HerdrTab is one of the machine's tabs as herdr keeps it: the tree of
// panes it holds, and the name a person gave it.
type HerdrTab struct {
	ID   string
	Name string
	Root *hc.PaneBox
}

// layoutOf is the machine's layout as it was last read.
func (s *herdrSource) layoutOf() hc.Layout {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.layout
}

// tabs are the machine's tabs in the order herdr keeps them: the tabs
// of every space, each with the tree of panes it holds. This is what a
// client shows: the terminals alone do not say which panes share a
// screen, and herdr's own document does.
func (s *herdrSource) tabs() []HerdrTab {
	layout := s.layoutOf()
	var out []HerdrTab
	for _, sp := range layout.Spaces {
		if sp.Recent {
			continue
		}
		for _, tb := range sp.Tabs {
			if tb.Settled || tb.Root == nil {
				continue
			}
			out = append(out, HerdrTab{ID: tb.ID, Name: tb.Name, Root: tb.Root})
		}
	}
	return out
}

// Refresh reads the machine's layout document: the spaces, their tabs,
// and each tab's pane tree. It is the one place herdr's structure comes
// from — Herdr keeps no spaces.json, the core's document is the truth.
func (s *herdrSource) Refresh(ctx context.Context) error {
	return s.refreshWithConn(ctx, s.conn())
}

func (s *herdrSource) refreshWithConn(ctx context.Context, c *hc.Conn) error {
	if c == nil {
		return errors.New(i18n.T("gotta.outline.core_offline"))
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// The document lives where the core does. A connection that names a
	// machine asks there first. A hop (ssh, wsl) whose target does not
	// use that name for itself is answered by the core's own copy — the
	// connection IS that core. A machine reached through the local core
	// has no such second guess: "" would be the local core's own layout,
	// and one machine would show another machine's spaces.
	doc, err := c.DocGet(ctx, hc.DocNameHerdr, s.machine)
	if err != nil && s.machine != "" && (s.opts.Via != "" || s.opts.Wsl != "") {
		if own, oerr := c.DocGet(ctx, hc.DocNameHerdr, ""); oerr == nil {
			log.Printf("herdr-app layout on %q: %q did not answer, using the core's own copy", s.key, s.machine)
			doc, err = own, nil
		}
	}
	if err != nil {
		log.Printf("herdr-app layout on %q (machine %q): %v", s.key, s.machine, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		// A machine whose herdr was never opened has no layout document.
		// That is not a failure: it has no spaces yet, and the sidebar
		// says so by listing none.
		if strings.Contains(err.Error(), "not_found") || strings.Contains(err.Error(), "no such") {
			s.layout = hc.Layout{}
			s.loaded, s.lerr = true, ""
			// No document, nothing to remove from: the closes a lost
			// link queued for this document are done waiting.
			s.pendRemoves = nil
			s.pendSpaces = nil
			return nil
		}
		s.lerr = err.Error()
		return err
	}
	s.lerr = ""
	s.lver = doc.Version
	if len(doc.Value) == 0 {
		s.layout = hc.Layout{}
		s.loaded = true
		s.pendRemoves = nil
		s.pendSpaces = nil
		return nil
	}
	var l hc.Layout
	if err := json.Unmarshal(doc.Value, &l); err != nil {
		s.lerr = err.Error()
		log.Printf("herdr-app layout on %q: %v", s.key, err)
		return err
	}
	// A connection through the local core names a machine's terminals
	// with its prefix — the listing, an attach, a run all speak
	// "machine/term". The document herdr-app keeps on that machine
	// writes the bare ids its own core answers to, so the layout is
	// read into this window's namespace here, and put back into the
	// machine's before any write. A hop (ssh, wsl) is the machine's
	// core itself: bare ids are already its namespace, and stay so.
	if s.prefixedNamespace() {
		qualifyLayoutTerminals(&l, s.machine)
	}
	// No spaces can mean a machine herdr has not arranged — or a shape
	// this reader does not know. Without the layout a client falls back
	// to a tab per terminal, which is not the machine's own arrangement,
	// so the shape is worth a line in the log.
	if len(l.Spaces) == 0 {
		log.Printf("herdr-app layout on %q has no spaces: %s", s.key, truncateForLog(doc.Value))
	} else {
		log.Printf("herdr-app layout on %q: %s", s.key, layoutSummary(l))
	}
	s.layout = l
	s.loaded = true
	return nil
}

// prefixedNamespace says whether this window's addresses for the
// machine carry its name: a machine reached through the local core
// does, a hop (ssh, wsl) whose core is the machine itself does not.
func (s *herdrSource) prefixedNamespace() bool {
	return s.machine != "" && s.opts.Via == "" && s.opts.Wsl == ""
}

// qualifyLayoutTerminals moves a machine's document into this window's
// address space. Herdr-app on the machine writes terminal names the
// machine's own core answers to — bare ids, no machine in them — while
// every address this window hands to the local core (an attach, a
// terminal listing, a run's answer) carries the machine's name. A name
// that already has a machine in it is left alone.
func qualifyLayoutTerminals(l *hc.Layout, machine string) {
	if machine == "" {
		return
	}
	for _, sp := range l.Spaces {
		for _, tb := range sp.Tabs {
			qualifyBoxTerminals(tb.Root, machine)
		}
	}
}

func qualifyBoxTerminals(b *hc.PaneBox, machine string) {
	if b == nil {
		return
	}
	if b.Content != nil && b.Content.Terminal != "" {
		if m, _ := hc.MachineOf(b.Content.Terminal); m == "" {
			b.Content.Terminal = machine + "/" + b.Content.Terminal
		}
	}
	for i := range b.Children {
		qualifyBoxTerminals(&b.Children[i], machine)
	}
}

// localizeLayoutTerminals puts a layout back into the machine's own
// namespace before it is written: herdr-app there reads bare ids, and a
// document holding this window's prefixed names would name terminals
// that do not exist on the machine.
func localizeLayoutTerminals(l *hc.Layout, machine string) {
	if machine == "" {
		return
	}
	for _, sp := range l.Spaces {
		for _, tb := range sp.Tabs {
			localizeBoxTerminals(tb.Root, machine)
		}
	}
}

func localizeBoxTerminals(b *hc.PaneBox, machine string) {
	if b == nil {
		return
	}
	if b.Content != nil && b.Content.Terminal != "" {
		if m, _ := hc.MachineOf(b.Content.Terminal); m == machine {
			_, b.Content.Terminal = hc.MachineOf(b.Content.Terminal)
		}
	}
	for i := range b.Children {
		localizeBoxTerminals(&b.Children[i], machine)
	}
}

// layoutSummary is the log's one line: how many spaces and tabs the
// document holds, and the terminals of each tab. A machine reported as
// one tab of four panes and one reported as one tab of nothing are very
// different things, and the panes are what tell them apart.
func layoutSummary(l hc.Layout) string {
	var b strings.Builder
	tabs, panes, hidden := 0, 0, 0
	fmt.Fprintf(&b, "%d spaces", len(l.Spaces))
	for _, sp := range l.Spaces {
		for _, tb := range sp.Tabs {
			if tb.Settled {
				hidden++
				continue
			}
			if tb.Root == nil {
				hidden++
				continue
			}
			tabs++
			leaves := boxLeaves(tb.Root)
			panes += len(leaves)
			name := tb.Name
			if name == "" {
				name = tb.ID
			}
			fmt.Fprintf(&b, ", tab %q panes=%v", name, leaves)
		}
	}
	fmt.Fprintf(&b, " (%d tabs, %d panes", tabs, panes)
	if hidden > 0 {
		fmt.Fprintf(&b, ", %d settled/empty hidden", hidden)
	}
	b.WriteString(")")
	return b.String()
}

// boxLeaves are the terminals a layout tree holds, in the order they
// sit: the panes of one herdr tab.
func boxLeaves(b *hc.PaneBox) []string {
	if b == nil {
		return nil
	}
	if b.Type == "block" || len(b.Children) == 0 {
		if b.Content == nil || b.Content.Terminal == "" {
			return nil
		}
		return []string{b.Content.Terminal}
	}
	var out []string
	for i := range b.Children {
		out = append(out, boxLeaves(&b.Children[i])...)
	}
	return out
}

// truncateForLog keeps a document's first bytes for a log line: enough
// to see the shape of it, not enough to flood the file.
func truncateForLog(v []byte) string {
	const n = 600
	if len(v) <= n {
		return string(v)
	}
	return string(v[:n]) + "..."
}

// Groups lists the machine's spaces, each holding its tabs. A space
// nobody named is called after its folder, the way herdr names it.
func (s *herdrSource) Groups() []Group {
	cwds := s.termCwds()
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Group, 0, len(s.layout.Spaces))
	n := 0
	for _, sp := range s.layout.Spaces {
		if sp.Recent || s.pendSpaces[sp.ID] {
			continue
		}
		n++
		// An unnamed space is named after where it sits, the way herdr
		// names one: the document's folder, else the folder its first
		// terminal runs in — a document written by herdr-app often
		// says neither, and "Space" for every one of them says nothing.
		folder := sp.Folder
		if folder == "" {
			folder = cwds[spaceFirstTerm(sp)]
		}
		g := Group{ID: sp.ID, Name: sp.Name, Detail: folder}
		if g.Name == "" {
			g.Name = spaceFallbackName(folder, n)
		}
		for _, tb := range sp.Tabs {
			if tb.Settled || s.pendRemoves[[2]string{sp.ID, tb.ID}] {
				continue
			}
			e := Entry{ID: tb.ID, Name: tb.Name, Kind: EntryTab}
			if e.Name == "" {
				e.Name = i18n.T("gotta.outline.tab_n", len(g.Entries)+1)
			}
			g.Entries = append(g.Entries, e)
		}
		out = append(out, g)
	}
	return out
}

// Open turns one tab of one space into a pane tree.
func (s *herdrSource) Open(ref Ref) (*PaneSpec, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sp := s.layout.SpaceOf(ref.Group)
	if sp == nil {
		return nil, errors.New(i18n.T("gotta.hc.no_such_space", ref.Group))
	}
	tb := sp.TabOf(ref.Entry)
	if tb == nil || tb.Root == nil {
		return nil, errors.New(i18n.T("gotta.hc.no_such_tab", ref.Entry))
	}
	return s.specOf(tb.Root), nil
}

// specOf maps one layout node to a pane spec: a block is a leaf
// streaming one terminal, a row or column is a split whose halves take
// the weights herdr gave them.
func (s *herdrSource) specOf(n *hc.PaneBox) *PaneSpec {
	if n == nil {
		return nil
	}
	if n.Type == "block" || len(n.Children) == 0 {
		if n.Content == nil || n.Content.Terminal == "" {
			// A mod pane is not a terminal: it has nothing to stream.
			return nil
		}
		return &PaneSpec{Source: s.key, Term: n.Content.Terminal}
	}
	dir := DirH
	if n.Type == "column" {
		dir = DirV
	}
	// Herdr's row or column can hold any number of panes, and a spec
	// splits in two: the row is folded — the first pane against the
	// second, and what is left of the row against the third. A row of
	// one pane is that pane: indexing the second child of a one-child
	// row used to take the window down the moment its tab was opened,
	// and a four-pane row quietly showed two.
	node := s.specOf(&n.Children[0])
	if node == nil {
		return s.specOf(&hc.PaneBox{Type: n.Type, Children: n.Children[1:]})
	}
	prev := weightOf(n.Children[0].Size)
	for i := 1; i < len(n.Children); i++ {
		kid := s.specOf(&n.Children[i])
		if kid == nil {
			continue
		}
		cur := weightOf(n.Children[i].Size)
		pct := float32(50)
		if prev+cur > 0 {
			pct = float32(prev / (prev + cur) * 100)
		}
		if pct < 5 {
			pct = 5
		}
		if pct > 95 {
			pct = 95
		}
		node = &PaneSpec{Dir: dir, Percent: pct, Kids: [2]*PaneSpec{node, kid}}
		prev += cur
	}
	return node
}

// weightOf is a box's share of its parent; a missing size means the
// same share as its siblings.
func weightOf(s *hc.BoxSize) float32 {
	if s == nil {
		return 1
	}
	return s.Weight
}

// Watch hands changes to the window. Structural changes to the document
// are read on demand (Refresh); what streams here is the terminal set,
// so an agent that appears or ends shows up without a poll.
func (s *herdrSource) Watch(fn func(SourceEvent)) {
	s.mu.Lock()
	s.watch = fn
	sub, ok := s.sub.(*hc.Subscription)
	s.mu.Unlock()
	if !ok || sub == nil || fn == nil {
		return
	}
	sub.OnChange = func(ev hc.Event) {
		switch ev.Type {
		case "terminal", "created", "restarted":
			if t := sub.Get(ev.Terminal); t != nil && t.State == "live" {
				fn(SourceEvent{Kind: SourceAdded, Ref: Ref{Source: s.key, Term: t.Address}, Text: t.DisplayName()})
				return
			}
			fn(SourceEvent{Kind: SourceRemoved, Ref: Ref{Source: s.key, Term: ev.Terminal}})
		case "removed", "finished", "lost":
			fn(SourceEvent{Kind: SourceRemoved, Ref: Ref{Source: s.key, Term: ev.Terminal}})
		case "status", "title", "foreground":
			fn(SourceEvent{Kind: SourceChanged, Ref: Ref{Source: s.key, Term: ev.Terminal}})
		}
	}
}

// Act does something to one terminal on the machine.
func (s *herdrSource) Act(ref Ref, a Action) error {
	s.mu.Lock()
	c := s.c
	s.mu.Unlock()
	if c == nil {
		return errors.New(i18n.T("gotta.outline.core_offline"))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	switch a.Kind {
	case ActionKill:
		return c.Kill(ctx, ref.Term)
	case ActionSend:
		return c.Send(ctx, ref.Term, a.Text, true)
	case ActionKeys:
		return c.Keys(ctx, ref.Term, strings.Fields(a.Text)...)
	case ActionKeep:
		return c.Keep(ctx, ref.Term, a.On)
	case ActionRename:
		return c.Label(ctx, ref.Term, map[string]string{"title": a.Text})
	}
	return nil
}

type hcScreenReader interface {
	ReadScreen(addr string) string
}

// readScreen fetches a live terminal's current visible screen without
// scrolling its history, used by the navigator's poll worker for reporting
// core agents that do not stream into an open pane.
func (s *herdrSource) readScreen(addr string) string {
	if s == nil || addr == "" {
		return ""
	}
	s.mu.Lock()
	c, sub, st := s.c, s.sub, s.status
	s.mu.Unlock()
	if sr, ok := sub.(hcScreenReader); ok {
		return sr.ReadScreen(addr)
	}
	if st != SourceOnline || c == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	res, err := c.Read(ctx, addr, 0)
	if err != nil {
		return ""
	}
	return res.Text
}

func (s *herdrSource) Close() error {
	s.mu.Lock()
	c, sub := s.c, s.sub
	s.closed = true
	s.dialing = false
	s.c, s.sub = nil, nil
	s.status = SourceOffline
	s.mu.Unlock()
	if ssub, ok := sub.(*hc.Subscription); ok && ssub != nil {
		_ = ssub.Close()
	}
	if c != nil {
		return c.Close()
	}
	return nil
}

// spaceFallbackName is what an unnamed space is called: where it sits —
// the folder the document names, or the one its first terminal runs in,
// the way herdr names one — and, when neither says anything, its place
// in the list, so two unnamed spaces never read alike.
func spaceFallbackName(folder string, n int) string {
	if folder != "" {
		// A space nobody named is called after the folder's last part,
		// not after the whole road to it: the list is a name list, and
		// the path is there in the tooltip when it matters.
		if leaf := pathLeaf(folder); leaf != "" {
			return leaf
		}
		return folder
	}
	return i18n.T("gotta.outline.space_n", n)
}

// spaceFirstTerm is the first terminal an arrangement holds, read the
// way herdr's tree reads: a block's own terminal first, then its
// children's.
func spaceFirstTerm(sp hc.Space) string {
	for _, tb := range sp.Tabs {
		if addr := firstTermOf(tb.Root); addr != "" {
			return addr
		}
	}
	return ""
}

func firstTermOf(b *hc.PaneBox) string {
	if b == nil {
		return ""
	}
	if b.Content != nil && b.Content.Terminal != "" {
		return b.Content.Terminal
	}
	for i := range b.Children {
		if addr := firstTermOf(&b.Children[i]); addr != "" {
			return addr
		}
	}
	return ""
}

// termCwds are the machine's terminals' folders by address, spelled
// both ways: the core reached through the local one answers
// "machine/t1" while the document it holds names "t1".
func (s *herdrSource) termCwds() map[string]string {
	s.mu.Lock()
	sub := s.sub
	s.mu.Unlock()
	if sub == nil {
		return nil
	}
	all := sub.Terminals()
	out := make(map[string]string, len(all))
	for i := range all {
		cwd := termCWD(&all[i])
		if cwd == "" {
			continue
		}
		out[all[i].Address] = cwd
		if _, short, ok := strings.Cut(all[i].Address, "/"); ok {
			out[short] = cwd
		}
	}
	return out
}

// splitPercent is how much of a split the first half takes. Herdr stores
// weights, which are relative; the window draws percentages.
func splitPercent(a, b *hc.BoxSize) float32 {
	wa, wb := float32(0), float32(0)
	if a != nil {
		wa = a.Weight
	}
	if b != nil {
		wb = b.Weight
	}
	if wa <= 0 && wb <= 0 {
		return 50
	}
	if wa <= 0 {
		return 50
	}
	if wb <= 0 {
		return 50
	}
	p := wa / (wa + wb) * 100
	if p < 5 {
		p = 5
	}
	if p > 95 {
		p = 95
	}
	return p
}

// hcSourceUp puts a machine in the window's registry, replacing an older
// view of the same machine. The dial and the subscription are the
// source's now: a reconnect hands it a fresh pair instead of a new one.
func (w *Workspace) hcSourceUp(opts hc.Options, c *hc.Conn, sub hcSource) *herdrSource {
	// A reconnect hands the same source a fresh link: the spaces it
	// knows and the tabs it opened survive the dial. The tabs a restart
	// parked wait for a machine, not for a dial: they open here either
	// way, so a reconnect from the connection menu brings them back
	// instead of leaving them held forever.
	if old, ok := w.srcs.get(sourceKey(opts)).(*herdrSource); ok {
		old.setLink(c, sub)
		w.openHeld()
		return old
	}
	src := newHerdrSource(opts, c, sub)
	w.srcs.add(src)
	// A restored tab whose panes stream from this machine has been
	// waiting for it: now it has somewhere to attach.
	w.openHeld()
	return src
}

// hcLoadLayout flushes any pending kills queued while offline; under Plan A
// Gotta's own workspace state is the single layout truth.
func (w *Workspace) hcLoadLayout(src *herdrSource) {
	if src == nil {
		return
	}
	src.flushPending()
}

// hcSourceRefresh reconciles source-backed panes and agent state after a
// link update without reading a remote layout document.
func (w *Workspace) hcSourceRefresh(src *herdrSource) {
	if src == nil {
		return
	}
	w.healTabSpaces()
	w.bindRestoredTabs(src)
	w.reconcileSourcePanes(src)
	w.triggerAgentPoll()
	w.changed()
}

// herdrSources returns every herdr source known to this window (online,
// connecting, or offline) in registry order.
func (w *Workspace) herdrSources() []*herdrSource {
	var out []*herdrSource
	for _, s := range w.srcs.all() {
		if hs, ok := s.(*herdrSource); ok && hs != nil {
			out = append(out, hs)
		}
	}
	return out
}

// hasPaneForSource reports whether any leaf across w.Tabs streams from sourceKey.
func (w *Workspace) hasPaneForSource(sourceKey string) bool {
	if sourceKey == "" {
		return false
	}
	for _, t := range w.Tabs {
		if t == nil {
			continue
		}
		for _, n := range t.Leaves() {
			if n.Source == sourceKey {
				return true
			}
		}
	}
	return false
}

func (w *Workspace) hasHeldForSource(sourceKey string) bool {
	if sourceKey == "" {
		return false
	}
	for _, ts := range w.held {
		for _, k := range tabSourceKeys(ts.Root) {
			if k == sourceKey {
				return true
			}
		}
	}
	return false
}

// unmountedSourceTerms lists live terminals reported by src that are not
// currently mounted in any leaf of this workspace.
func (w *Workspace) unmountedSourceTerms(src *herdrSource) []hc.Terminal {
	if src == nil {
		return nil
	}
	var out []hc.Terminal
	for _, term := range src.terms() {
		if term.State != "live" || w.paneStreaming(src.Key(), term.Address) {
			continue
		}
		out = append(out, term)
	}
	return out
}

// disconnectSource drops src from this workspace and closes its link without
// killing any terminals running on the remote core.
func (w *Workspace) disconnectSource(src *herdrSource) {
	if src == nil {
		return
	}
	key, name := src.Key(), src.Name()
	w.srcs.drop(key)
	_ = src.Close()
	if w.outlineFold != nil {
		delete(w.outlineFold, "tray-orphans:"+key)
	}
	if strings.HasPrefix(w.srcErr, name+":") || strings.HasPrefix(w.srcErr, key+":") {
		w.srcErr = ""
	}
	w.changed()
}
