package workspace

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/i18n"
)

// Under Workspace-First, plain tabs and herdr cores share workspaces cleanly:
// tabs sit flat in the active space (no 4-block protocol boxes), while connected
// herdr cores appear in the top Connections tray without duplicating rows.
func TestADistroWithACoreKeepsItsPlainRows(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.pushTabIn(&fakePane{title: "u", cwd: "~"}, "ubuntu shell", w.curSpaceKey())
	w.srcs.add(&stubSource{key: "wsl:Ubuntu", name: "Ubuntu core"})

	if got := len(w.spaceTabs(w.curSpaceKey())); got != 2 {
		t.Fatalf("current space holds %d tabs, want startup + ubuntu shell", got)
	}
	if srcs := w.srcs.all(); len(srcs) != 1 || srcs[0].Name() != "Ubuntu core" {
		t.Fatalf("sources = %+v, want Ubuntu core", srcs)
	}
	tt := frameOutline(w)
	tt.Frame()
	if !tt.HasText("ubuntu shell") {
		t.Fatalf("plain tab row missing from flat tree: %v", tt.Texts())
	}
	for _, oldHead := range []string{i18n.T("gotta.nav.wsl"), i18n.T("gotta.nav.herdr"), i18n.T("gotta.nav.ssh")} {
		if tt.HasText(oldHead) {
			t.Fatalf("unexpected legacy protocol block header %q: %v", oldHead, tt.Texts())
		}
	}
}

func TestFlatTabClickActivatesFromNavigator(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.pushTabIn(&fakePane{title: "arch", cwd: "~"}, "arch", w.curSpaceKey())
	w.Activate(0)

	tt := frameOutline(w)
	tt.Frame()
	row, ok := tt.Find("arch")
	if !ok {
		t.Fatalf("no tab row for arch: %v", tt.Texts())
	}
	tt.ClickAt(row.X+row.W/2, row.Y+row.H/2)
	tt.Frame()

	if w.Active != 1 {
		t.Fatalf("clicking arch in navigator activated %d, want 1", w.Active)
	}
}

func TestAHostAndHerdrPaneCoexistInOneWorkspace(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.pushTabIn(&fakePane{title: "p", cwd: "~"}, "prod shell", w.curSpaceKey())
	src := newHerdrSourceFromTest("ssh:prod", "prod core")
	w.srcs.add(src)
	n := &PaneNode{Leaf: &fakePane{title: "remote"}, Source: src.Key()}
	w.Tabs = append(w.Tabs, &Tab{Root: n, Focused: n, bounds: map[*PaneNode]ui.Rect{}, Rename: "hc pane", Space: w.curSpaceKey()})

	if len(w.herdrSources()) != 1 {
		t.Fatalf("herdrSources = %d, want 1", len(w.herdrSources()))
	}
	if !w.hasPaneForSource("ssh:prod") {
		t.Fatal("hasPaneForSource did not see mixed workspace herdr pane")
	}
	tt := frameOutline(w)
	tt.Frame()
	for _, want := range []string{i18n.T("gotta.nav.connections"), "prod core", "prod shell", "hc pane", "hc:prod core"} {
		if !tt.HasText(want) {
			t.Fatalf("tree missing %q: %v", want, tt.Texts())
		}
	}
}

func newHerdrSourceFromTest(key, name string) *herdrSource {
	hs := &herdrSource{key: key, name: name, status: SourceOnline}
	return hs
}
