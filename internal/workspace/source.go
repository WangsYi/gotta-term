package workspace

import (
	"errors"
	"sync"
)

// A Source is where tabs come from. The window owns tabs — layouts, drag
// order, colours, pinning — and a source only answers what there is to
// open, hands over a pane tree, and acts on what it owns. That seam is
// what lets one window hold a local tab and a tab of a herdr machine
// without either knowing about the other.
//
// Two implementations ship: localSource (this machine's shells) and
// herdrSource (one machine's core, its spaces and tabs). A third — tmux,
// docker, another protocol — is a new Source, not a new UI.
type Source interface {
	// Key identifies the source: "local", a machine name, an ssh spec.
	// It is what a pane remembers about where its stream comes from.
	Key() string
	// Name is what the sidebar calls this source.
	Name() string
	// Status is the link's health: a local source is always ready.
	Status() SourceStatus
	// Groups are what can be opened, grouped the way the source groups
	// them: a machine's spaces. A source with nothing to list returns
	// nil, and the window shows no groups for it.
	Groups() []Group
	// Open builds the pane tree of one entry. It does not touch the
	// window: the caller puts the tree in a tab.
	Open(ref Ref) (*PaneSpec, error)
	// Watch reports changes — entries appearing, agents changing state,
	// entries going away. A local source has nothing to report.
	Watch(func(SourceEvent))
	// Act does something to a pane the source owns: end it, type into
	// it, keep it. A local source's panes are the window's own and need
	// no action here.
	Act(ref Ref, a Action) error
	// Close drops the source's link; panes already opened keep running
	// on whatever runs them.
	Close() error
}

// SourceStatus is how a source's link is doing.
type SourceStatus int

const (
	// SourceLocal is a source that never needs a link: this machine's
	// own shells, and anything else in-process.
	SourceLocal SourceStatus = iota
	// SourceConnecting is a source whose link is being made.
	SourceConnecting
	// SourceOnline is a source with a live link.
	SourceOnline
	// SourceOffline is a source that had a link and lost it.
	SourceOffline
)

// Group is one list a source offers: a machine's space list, or the
// tabs of one space.
type Group struct {
	// ID is the source's own id for the group — a space id for herdr.
	ID string
	// Name is what the sidebar shows: the space's name, or where its
	// first terminal sits when nobody named it.
	Name string
	// Detail is the line under the name: a folder, a count, a state.
	Detail string
	// Entries are what the group can open.
	Entries []Entry
}

// Entry is one openable thing: a space, or a tab inside one.
type Entry struct {
	ID     string
	Name   string
	Detail string
	Kind   EntryKind
	// State is what the thing is doing, when it says: working, blocked,
	// done. Empty when it does not report.
	State string
	// Open reports that this entry already has a tab in the window.
	Open bool
}

// EntryKind says what an entry is in its source's model.
type EntryKind int

const (
	// EntrySpace is a place to work: a herdr space, which a tab usually
	// becomes.
	EntrySpace EntryKind = iota
	// EntryTab is one piece of work inside a space: a herdr tab, whose
	// pane tree is what Open returns.
	EntryTab
)

// Ref names something on a source: a group (a space), an entry (a tab),
// and, when the action is about one pane, its terminal.
type Ref struct {
	Source string
	Group  string
	Entry  string
	Term   string
}

// PaneSpec is a pane a source wants opened: its origin and, when it is a
// split, its two halves. A leaf has no Kids.
//
// Source is "" for a local pane — the window makes it from Shell and Cwd
// — and a source key for a remote one, where Term is the terminal to
// stream and the rest is only a starting point.
type PaneSpec struct {
	Source  string
	Term    string
	Cwd     string
	Shell   string
	Name    string
	Dir     int
	Percent float32
	Kids    [2]*PaneSpec
}

// Leaf reports whether the spec is a single pane.
func (p *PaneSpec) Leaf() bool { return p != nil && p.Kids[0] == nil && p.Kids[1] == nil }

// ActionKind is what may be asked of a pane a source owns.
type ActionKind int

const (
	// ActionKill ends the program behind a pane.
	ActionKill ActionKind = iota
	// ActionSend pastes text and presses enter.
	ActionSend
	// ActionKeys presses named keys.
	ActionKeys
	// ActionKeep keeps a terminal alive across program exits.
	ActionKeep
	// ActionRename names a pane the way its source likes.
	ActionRename
)

// Action is one of those, with its text: what to type, which keys, the
// new name, "keep on" or "keep off".
type Action struct {
	Kind ActionKind
	Text string
	On   bool
}

// SourceEventKind is what happened on a source.
type SourceEventKind int

const (
	// SourceAdded is an entry (or a pane) that is new since the last
	// listing: a space somebody made in herdr, an agent's terminal.
	SourceAdded SourceEventKind = iota
	// SourceRemoved is one that is gone.
	SourceRemoved
	// SourceChanged is one whose name, state or folder changed.
	SourceChanged
)

// SourceEvent is one such change. Pane, when set, is the tree the caller
// may open without asking the source again — an agent's new terminal.
type SourceEvent struct {
	Kind SourceEventKind
	Ref  Ref
	Pane *PaneSpec
	Text string
}

// ErrNoSource is what a lookup of an unknown source key returns.
var ErrNoSource = errors.New("workspace: no such source")

// Starter is a source that can start something of its own, not only open
// what it already has. Splitting a pane of a machine asks for a terminal
// on that machine — dropping a local shell into a remote layout is the
// one thing a split should never do.
type Starter interface {
	// Start runs a shell in a folder on the source's machine and hands
	// back the pane that streams it.
	Start(cwd string) (*PaneSpec, error)
}

// sources is the window's registry: every source it can open from, in
// the order the sidebar lists them. The local source is not in it — the
// window's own shells are not a place tabs come from, they are tabs.
type sources struct {
	mu   sync.Mutex
	list []Source
}

// add puts a source in the registry, replacing one with the same key.
func (s *sources) add(src Source) {
	if src == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, old := range s.list {
		if old.Key() == src.Key() {
			s.list[i] = src
			return
		}
	}
	s.list = append(s.list, src)
}

// get finds a source by key.
// closeAll hangs up every machine: the window is going away, and a
// bridge process must not outlive it. The terminals themselves are the
// core's — they keep running, and the next window finds them again.
func (s *sources) closeAll() {
	s.mu.Lock()
	list := s.list
	s.list = nil
	s.mu.Unlock()
	for _, src := range list {
		_ = src.Close()
	}
}

func (s *sources) get(key string) Source {
	if key == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, src := range s.list {
		if src.Key() == key {
			return src
		}
	}
	return nil
}

// all is the registry in order.
func (s *sources) all() []Source {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Source, len(s.list))
	copy(out, s.list)
	return out
}

// drop forgets a source and closes it.
func (s *sources) drop(key string) {
	s.mu.Lock()
	var gone Source
	kept := s.list[:0]
	for _, src := range s.list {
		if src.Key() == key {
			gone = src
			continue
		}
		kept = append(kept, src)
	}
	s.list = kept
	s.mu.Unlock()
	if gone != nil {
		_ = gone.Close()
	}
}
