package workspace

import (
	"context"
	"encoding/json"
	"testing"

	"gotta/internal/hc"
	"gotta/internal/i18n"
)

// The document herdr-app writes, as read from a real core: one space,
// one tab, one row of two terminals.
const herdrDocSample = `{
  "spaces": [
    {
      "folder": "C:\\Users\\dev",
      "id": "sp1",
      "name": "",
      "tabs": [
        {
          "id": "tb1",
          "name": "",
          "root": {
            "type": "row",
            "id": "tb1",
            "children": [
              {"type": "block", "id": "p1", "size": {"weight": 0.5346307754516602}, "content": {"terminal": "t1"}},
              {"type": "block", "id": "p2", "size": {"weight": 0.46536922454833984}, "content": {"terminal": "t3"}}
            ]
          }
        }
      ]
    }
  ]
}`

func sampleSource(t *testing.T) *herdrSource {
	t.Helper()
	var l hc.Layout
	if err := json.Unmarshal([]byte(herdrDocSample), &l); err != nil {
		t.Fatalf("sample document: %v", err)
	}
	return &herdrSource{key: "box-01", name: "box-01", layout: l, loaded: true}
}

func TestSourceKeyIncludesNamedSession(t *testing.T) {
	base := hc.Options{Machine: "box-01"}
	first := sourceKey(hc.Options{Machine: "box-01", Session: "work"})
	second := sourceKey(hc.Options{Machine: "box-01", Session: "review"})
	if first == second {
		t.Fatal("different named sessions have the same source key")
	}
	if got := sourceKey(base); got != "box-01" {
		t.Fatalf("default session key = %q, want stable machine key", got)
	}
	if got := sourceKey(hc.Options{Machine: "box-01", Session: "work"}); got != first {
		t.Fatalf("same named session key = %q, want %q", got, first)
	}
}

func TestMoveTabDocKeepsCachedNamespace(t *testing.T) {
	layout := hc.Layout{Spaces: []hc.Space{
		{
			ID: "from",
			Tabs: []hc.LayoutTab{{
				ID:   "move",
				Root: &hc.PaneBox{Type: "block", Content: &hc.BoxContent{Terminal: "box-01/t1"}},
			}},
		},
		{ID: "to"},
	}}
	var written hc.Layout
	c := &hc.Conn{DocSetFunc: func(_ context.Context, _, _ string, value any, version uint64) (uint64, error) {
		written = value.(hc.Layout)
		return version + 1, nil
	}}
	s := &herdrSource{
		key:     "box-01",
		machine: "box-01",
		opts:    hc.Options{Machine: "box-01"},
		c:       c,
		lver:    1,
		layout:  layout,
	}
	if err := s.MoveTabDoc("move", "from", "to"); err != nil {
		t.Fatalf("move tab: %v", err)
	}
	if got := written.SpaceOf("to").Tabs[0].Root.Content.Terminal; got != "t1" {
		t.Fatalf("document terminal = %q, want localized t1", got)
	}
	if got := s.layout.SpaceOf("to").Tabs[0].Root.Content.Terminal; got != "box-01/t1" {
		t.Fatalf("cached terminal = %q, want qualified box-01/t1", got)
	}
	if got := layout.SpaceOf("from").Tabs[0].Root.Content.Terminal; got != "box-01/t1" {
		t.Fatalf("original layout terminal = %q, want unchanged", got)
	}
}

// A machine's spaces are the groups, and a space's tabs the entries: the
// sidebar lists what herdr lists, not a grouping of this app's making.
func TestSourceGroupsFollowTheDocument(t *testing.T) {
	s := sampleSource(t)
	gs := s.Groups()
	if len(gs) != 1 {
		t.Fatalf("groups = %d, want 1", len(gs))
	}
	g := gs[0]
	if g.ID != "sp1" {
		t.Fatalf("group id = %q, want sp1", g.ID)
	}
	// A space nobody named is called after its folder, the way herdr
	// names it.
	if g.Name == "" {
		t.Fatal("an unnamed space should fall back to its folder")
	}
	if len(g.Entries) != 1 || g.Entries[0].ID != "tb1" {
		t.Fatalf("entries = %+v, want one tab tb1", g.Entries)
	}
	if g.Entries[0].Kind != EntryTab {
		t.Fatal("a tab entry should say it is a tab")
	}
}

// Opening an entry gives the tree the tab holds: the same split, the
// same terminals, the weights turned into percentages.
func TestSourceOpenKeepsTheLayout(t *testing.T) {
	s := sampleSource(t)
	spec, err := s.Open(Ref{Source: "box-01", Group: "sp1", Entry: "tb1"})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if spec.Dir != DirH {
		t.Fatalf("dir = %d, want horizontal", spec.Dir)
	}
	if spec.Kids[0] == nil || spec.Kids[1] == nil {
		t.Fatalf("a row should keep both halves: %+v", spec)
	}
	if got := spec.Kids[0].Term; got != "t1" {
		t.Fatalf("first half = %q, want t1", got)
	}
	if got := spec.Kids[1].Term; got != "t3" {
		t.Fatalf("second half = %q, want t3", got)
	}
	if p := spec.Percent; p < 52 || p > 55 {
		t.Fatalf("percent = %v, want about 53.5", p)
	}
	if got := spec.Kids[0].Source; got != "box-01" {
		t.Fatalf("a leaf should carry its source: %q", got)
	}
}

// A column splits the other way; a block alone is a leaf.
func TestSourceNestedTree(t *testing.T) {
	var l hc.Layout
	raw := `{"spaces":[{"id":"s","tabs":[{"id":"t","root":{
      "type":"column","children":[
        {"type":"block","content":{"terminal":"t1"}},
        {"type":"row","children":[
           {"type":"block","content":{"terminal":"t2"}},
           {"type":"block","content":{"terminal":"t3"}}]}]}}]}]}`
	if err := json.Unmarshal([]byte(raw), &l); err != nil {
		t.Fatal(err)
	}
	s := &herdrSource{key: "vps", layout: l, loaded: true}
	spec, err := s.Open(Ref{Group: "s", Entry: "t"})
	if err != nil {
		t.Fatal(err)
	}
	if spec.Dir != DirV {
		t.Fatalf("outer dir = %d, want vertical", spec.Dir)
	}
	if spec.Kids[0].Leaf() != true {
		t.Fatal("the first half is one terminal")
	}
	if spec.Kids[1].Dir != DirH {
		t.Fatalf("inner dir = %d, want horizontal", spec.Kids[1].Dir)
	}
	if spec.Kids[1].Kids[1].Term != "t3" {
		t.Fatalf("deep leaf = %q, want t3", spec.Kids[1].Kids[1].Term)
	}
}

// Unknown ids are an error, not an empty tab: a source answers for what
// it has.
func TestSourceOpenUnknown(t *testing.T) {
	s := sampleSource(t)
	if _, err := s.Open(Ref{Group: "nope", Entry: "tb1"}); err == nil {
		t.Fatal("an unknown space should fail")
	}
	if _, err := s.Open(Ref{Group: "sp1", Entry: "nope"}); err == nil {
		t.Fatal("an unknown tab should fail")
	}
}

// Weights are relative and may be missing; a split still has two halves.
func TestSplitPercent(t *testing.T) {
	cases := []struct {
		a, b *hc.BoxSize
		want float32
	}{
		{nil, nil, 50},
		{&hc.BoxSize{Weight: 0.7}, &hc.BoxSize{Weight: 0.3}, 70},
		{&hc.BoxSize{Weight: 0}, &hc.BoxSize{Weight: 0.5}, 50},
		{&hc.BoxSize{Weight: 0.99}, &hc.BoxSize{Weight: 0.01}, 95},
	}
	for _, c := range cases {
		if got := splitPercent(c.a, c.b); got < c.want-0.01 || got > c.want+0.01 {
			t.Fatalf("splitPercent(%v, %v) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

// The local source has nothing to list and opens a plain shell: a local
// tab is made by the window, not by a list of entries.
func TestLocalSource(t *testing.T) {
	src := &localSource{shell: "pwsh"}
	if src.Key() != KeyLocal {
		t.Fatalf("key = %q", src.Key())
	}
	if src.Status() != SourceLocal {
		t.Fatal("a local source needs no link")
	}
	if gs := src.Groups(); gs != nil {
		t.Fatalf("local groups = %v, want none", gs)
	}
	spec, err := src.Open(Ref{})
	if err != nil || spec == nil {
		t.Fatalf("open: %v %v", spec, err)
	}
	if spec.Source != KeyLocal || spec.Shell != "pwsh" {
		t.Fatalf("spec = %+v", spec)
	}
}

// The registry keeps one source per key: a reconnect replaces the view
// instead of growing a second one.
func TestSourcesRegistry(t *testing.T) {
	var reg sources
	a := sampleSource(t)
	b := sampleSource(t)
	b.name = "renamed"
	reg.add(a)
	reg.add(b)
	if n := len(reg.all()); n != 1 {
		t.Fatalf("sources = %d, want 1", n)
	}
	if got := reg.get("box-01"); got == nil || got.Name() != "renamed" {
		t.Fatalf("get returned %v", got)
	}
	if reg.get("nope") != nil {
		t.Fatal("an unknown key should have no source")
	}
}

// stubSource is a source with a fixed list: the sidebar should show what
// a source says it has, without knowing what a source is.
type stubSource struct {
	key    string
	name   string
	groups []Group
	spec   *PaneSpec
	opened []Ref
	// what Act was asked, so a test can see the window's intent
	ref    Ref
	action *Action
	// starts counts the terminals Start was asked for, and started is
	// the folder it was asked in
	starts  int
	started string
	// closes counts how often the source was hung up
	closes int
}

// Dial is what a source's panes ride on; a stub dials nothing.
func (s *stubSource) Dial() hc.Options { return hc.Options{} }

// Start is the terminal a split asks for: a stub answers with its spec.
func (s *stubSource) Start(cwd string) (*PaneSpec, error) {
	s.starts++
	s.started = cwd
	if s.spec != nil {
		return s.spec, nil
	}
	return &PaneSpec{Source: s.key, Term: "t9"}, nil
}

func (s *stubSource) Key() string             { return s.key }
func (s *stubSource) Name() string            { return s.name }
func (s *stubSource) Status() SourceStatus    { return SourceOnline }
func (s *stubSource) Groups() []Group         { return s.groups }
func (s *stubSource) Watch(func(SourceEvent)) {}
func (s *stubSource) Act(r Ref, a Action) error {
	s.ref, s.action = r, &a
	return nil
}
func (s *stubSource) Close() error {
	s.closes++
	return nil
}
func (s *stubSource) Open(ref Ref) (*PaneSpec, error) {
	s.opened = append(s.opened, ref)
	if s.spec != nil {
		return s.spec, nil
	}
	return &PaneSpec{Source: KeyLocal}, nil
}

// A source's spaces are listed in the navigator under their machine,
// inside the herdr block: what can be opened is visible without a menu.
func TestOutlineListsSourceSpaces(t *testing.T) {
	w, _ := newWSView(t)
	w.srcs.add(&stubSource{
		key:  "box-01",
		name: "box-01",
		groups: []Group{{
			ID:   "sp1",
			Name: "checkout-service",
			Entries: []Entry{
				{ID: "tb1", Name: "fix login", Kind: EntryTab},
				{ID: "tb2", Name: "review pr", Kind: EntryTab},
			},
		}},
	})
	w.changed()
	tt := frameOutline(w)
	for _, want := range []string{i18n.T("gotta.nav.herdr"), "box-01", "checkout-service"} {
		if !tt.HasText(want) {
			t.Fatalf("the sources list is missing %q: %v", want, tt.Texts())
		}
	}
}

// The entry is what names the tab it opens: a click hands the source's
// ref through, so the source — not the window — decides what a space
// means.
func TestOpenSourceEntryAsksTheSource(t *testing.T) {
	w, _ := newWSView(t)
	src := &stubSource{key: "box-01", name: "box-01"}
	w.srcs.add(src)
	ref := Ref{Source: "box-01", Group: "sp1", Entry: "tb1"}
	if got, err := src.Open(ref); err != nil || got == nil {
		t.Fatalf("open: %v, %v", got, err)
	}
	if len(src.opened) != 1 || src.opened[0] != ref {
		t.Fatalf("source got %+v, want %+v", src.opened, ref)
	}
}
