package workspace

import (
	"gotta/internal/i18n"
)

// localSource is this machine. It has no groups and no link: a local tab
// is not "opened from" anywhere, it is made by the window itself. The
// source exists so that a pane can say where it came from — "local" is a
// source key like a machine name — and so that a future source has
// something to sit beside.
type localSource struct {
	shell string
}

// KeyLocal is the source key of this machine's own panes.
const KeyLocal = "local"

func (l *localSource) Key() string  { return KeyLocal }
func (l *localSource) Name() string { return i18n.T("gotta.outline.local") }

// localSourceName is what the sidebar calls this machine, for the space
// list that lives outside the source.
func localSourceName() string { return i18n.T("gotta.outline.local") }

func (l *localSource) Status() SourceStatus { return SourceLocal }

// Groups is nil: there is nothing to list and open. The window makes a
// local tab from its own new-tab action, not from a list.
func (l *localSource) Groups() []Group { return nil }

// Open returns the spec of a plain shell. The caller sets Cwd — a local
// tab starts where the window says, not where a source says.
func (l *localSource) Open(Ref) (*PaneSpec, error) {
	return &PaneSpec{Source: KeyLocal, Shell: l.shell}, nil
}

func (l *localSource) Watch(func(SourceEvent)) {}

// Act is nothing: a local pane is the window's own, and the terminal it
// runs is reached through the pane itself.
func (l *localSource) Act(Ref, Action) error { return nil }

func (l *localSource) Close() error { return nil }
