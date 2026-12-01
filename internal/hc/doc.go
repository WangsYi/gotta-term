package hc

import (
	"context"
	"encoding/json"
)

// Doc is one core document. A core stores JSON documents beside its
// terminals so that every client sees the same thing; version is what a
// write must still match, which is how two clients avoid overwriting
// each other.
type Doc struct {
	Value   json.RawMessage `json:"value"`
	Version uint64          `json:"version"`
}

// DocNameHerdr is the document herdr-app keeps its spaces, tabs and
// splits in. Herdr has no spaces.json: the layout lives in the machine's
// core, shared by every client that connects to it — which is what lets
// this app read the same spaces Herdr shows instead of inventing its own.
const DocNameHerdr = "herdr-app"

// DocGet reads a document from a machine's core. on selects the machine
// ("" is this one). DocGetFunc, when set, answers in tests without a daemon.
func (c *Conn) DocGet(ctx context.Context, name, on string) (Doc, error) {
	if c.DocGetFunc != nil {
		return c.DocGetFunc(ctx, name, on)
	}
	p := map[string]any{"name": name}
	if on != "" {
		p["on"] = on
	}
	var out Doc
	err := c.Call(ctx, "doc.get", p, &out)
	return out, err
}

// DocSet writes a document, if the core's copy is still at version.
// Null deletes the value but keeps the version counting.
// DocSetFunc, when set, answers instead of the wire — a test's stand-in.
func (c *Conn) DocSet(ctx context.Context, name, on string, value any, version uint64) (uint64, error) {
	if c.DocSetFunc != nil {
		return c.DocSetFunc(ctx, name, on, value, version)
	}
	p := map[string]any{"name": name, "value": value, "version": version}
	if on != "" {
		p["on"] = on
	}
	var out struct {
		Version uint64 `json:"version"`
	}
	err := c.Call(ctx, "doc.set", p, &out)
	return out.Version, err
}

// Layout is the document `herdr-app` writes: the spaces of one machine,
// each with its tabs, each tab a tree of panes. Herdr's model is one
// level deeper than this app's tabs — a space holds tabs, a tab holds
// panes — and the tree here is the same shape as a Tab's.
type Layout struct {
	Spaces []Space `json:"spaces"`
}

// Space is a place to work on one machine: a name, a folder, and the
// tabs open in it. Herdr names an unnamed space after where its first
// terminal is, so Name may be empty.
type Space struct {
	ID     string      `json:"id"`
	Name   string      `json:"name"`
	Folder string      `json:"folder"`
	Tabs   []LayoutTab `json:"tabs"`
	Recent bool        `json:"recent,omitempty"`
}

// LayoutTab is one piece of work in a space: a name and the pane tree
// it holds.
type LayoutTab struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Root    *PaneBox `json:"root"`
	Settled bool     `json:"settled,omitempty"`
}

// PaneBox is one node of a tab's layout: a row or column of children,
// or a block holding a terminal (or a mod's pane).
type PaneBox struct {
	Type     string      `json:"type"` // row, column, block
	ID       string      `json:"id"`
	Size     *BoxSize    `json:"size"`
	Content  *BoxContent `json:"content"`
	Children []PaneBox   `json:"children"`
}

// BoxSize is how much of its parent a node takes. Weights are relative
// between siblings; a missing one means "the same as the others".
type BoxSize struct {
	Weight float32 `json:"weight"`
}

// BoxContent is what a block holds: a terminal address, or a mod pane
// with its props.
type BoxContent struct {
	Terminal string          `json:"terminal"`
	Mod      string          `json:"mod"`
	Props    json.RawMessage `json:"props"`
}

// SpaceOf finds a space by id, nil when the layout has none.
func (l Layout) SpaceOf(id string) *Space {
	for i := range l.Spaces {
		if l.Spaces[i].ID == id {
			return &l.Spaces[i]
		}
	}
	return nil
}

// TabOf finds a tab inside a space, nil when it is not there.
func (s *Space) TabOf(id string) *LayoutTab {
	if s == nil {
		return nil
	}
	for i := range s.Tabs {
		if s.Tabs[i].ID == id {
			return &s.Tabs[i]
		}
	}
	return nil
}
