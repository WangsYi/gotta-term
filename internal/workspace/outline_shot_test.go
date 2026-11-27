package workspace

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/hc"
	"gotta/internal/i18n"
)

// shotPane stands in for an attached terminal in screenshots: no
// process, just the kind of screen a build or an agent leaves behind.
type shotPane struct {
	hc    string
	lines []string
}

func (p *shotPane) View(c *ui.Context) ui.Element {
	return ui.Box(c).Fill().Background(ui.Hex("#14161a")).Padding(10, 12).Children(func() {
		ui.Column(c).Gap(3).Children(func() {
			for i, ln := range p.lines {
				col := ui.Hex("#c8ccd4")
				switch {
				case i == 0:
					col = ui.Hex("#8b93a1")
				case len(ln) > 0 && ln[0] == '>':
					col = ui.Hex("#7ee787")
				}
				ui.Text(c, ln).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(col).SingleLine()
			}
		})
	})
}
func (p *shotPane) Title() string          { return p.hc }
func (p *shotPane) HCTerminalAddr() string { return p.hc }
func (p *shotPane) CWD() string            { return `/srv/api` }
func (p *shotPane) Close()                 {}
func (p *shotPane) Exited() bool           { return false }
func (p *shotPane) OnExit(f func())        {}

// A rendered frame of the outline holding the core's tree, for looking
// at the navigator without a core running:
// HERDR_SHOT=1 go test -run TestOutlineShot.
func TestOutlineShot(t *testing.T) {
	if os.Getenv("HERDR_SHOT") == "" {
		t.Skip("set HERDR_SHOT=1 to write test-artifacts/outline-tree.png")
	}
	w, hu, tb := newHCFixture(t)
	hu.sub = &fakeHC{terms: shotTerms()}
	// The remote machine gets its own client tab: one machine per tab.
	vm := addVMTab(t, w)
	vm.sub = &fakeHC{terms: shotVMTerms()}
	tbVM := vm.on
	// Three panes, the way a client tab is laid out by hand: the build
	// on the left, a remote log on the upper right, an agent below it.
	screens := map[string][]string{
		"t1": {"~/src/api  main", "> go test ./...", "ok  \tapi/internal/handler\t0.42s",
			"ok  \tapi/internal/store\t1.08s", "--- FAIL: TestCharge (0.02s)",
			"    charge_test.go:88: got 1999, want 2000", "FAIL\tapi/internal/billing\t0.55s", "", "> _"},
		"ubuntu-vm/t1": {"/srv/api  $ ", "> tail -f logs/api.log", "12:04 charge: retry 1/3",
			"12:04 charge: retry 2/3", "12:05 charge: settled", "", "> _"},
		"t3": {"~/src/api  main", "> claude", "reading internal/billing/charge.go",
			"", "Waiting for approval:", "  > fix rounding in Charge()", "    add a test for 19.99"},
		"t13": {"C:\\Users\\dev> ", "> hc ls", "t1   pwsh.exe   ~",
			"t3   pwsh.exe   ~", "t13  pwsh.exe   ~", "", "> _"},
	}
	oldPane := hcBridgePane
	t.Cleanup(func() { hcBridgePane = oldPane })
	hcBridgePane = func(w *Workspace, opts hc.Options, addr string, cols, rows int) (PaneContent, error) {
		return &shotPane{hc: addr, lines: screens[addr]}, nil
	}
	if err := w.hcMount(tb, hu, "t1", false, DirH); err != nil {
		t.Fatal(err)
	}
	w.hcOpenBeside(hu, "t3", DirH)
	tb.Focused = tb.Leaves()[0]
	w.hcOpenBeside(hu, "t3", DirV)
	// A shell whose title is the program's whole path, the way a Store
	// PowerShell opens: the row names the folder instead.
	for _, n := range tb.Leaves() {
		if n.Leaf.Title() == "t3" {
			tb.Focused = n
		}
	}
	w.hcOpenBeside(hu, "t13", DirV)
	// The remote machine's tab holds its own terminals.
	if err := w.hcMount(tbVM, vm, "ubuntu-vm/t1", false, DirH); err != nil {
		t.Fatal(err)
	}
	if err := w.hcMount(tbVM, vm, "ubuntu-vm/t2", true, DirH); err != nil {
		t.Fatal(err)
	}

	hu.notice, hu.noticeAt = "⚠ billing is waiting for you", time.Now()
	hu.blocked = hcBlocked(hu.terms())
	vm.blocked = hcBlocked(vm.terms())
	tb.Rename = hcTabTitle(hu)
	tbVM.Rename = hcTabTitle(vm)
	w.Tabs[0].Rename = "build"
	w.Tabs = append(w.Tabs,
		&Tab{Rename: "notes", bounds: map[*PaneNode]ui.Rect{}},
		&Tab{Rename: "gotta", bounds: map[*PaneNode]ui.Rect{}},
	)
	w.Active = 1

	// A wider sidebar than the default 22%: the screenshot is for
	// reading row detail, not for judging the default split.
	w.explorerFor().width = 34
	tt := frameOutline(w)
	out := filepath.Join("..", "..", "test-artifacts", "outline-tree.png")
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		t.Fatal(err)
	}
	file, err := os.Create(out)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := png.Encode(file, tt.Image()); err != nil {
		t.Fatal(err)
	}
	t.Logf("wrote %s", out)

	// A second frame with the filter on, to see how a narrowed tree and
	// the clear button sit.
	w.outlineQuery = "api"
	tt.Frame()
	filtered := filepath.Join("..", "..", "test-artifacts", "outline-filter.png")
	f2, err := os.Create(filtered)
	if err != nil {
		t.Fatal(err)
	}
	defer f2.Close()
	if err := png.Encode(f2, tt.Image()); err != nil {
		t.Fatal(err)
	}
	t.Logf("wrote %s", filtered)
}

// shotTerms is a tree worth looking at: a nested agent, one blocked
// child, one shell titled with its own exe path, one finished
// terminal — all on this machine.
func shotTerms() []hc.Terminal {
	return []hc.Terminal{
		{Address: "t1", State: "live", CreatedMS: 1, Name: strptr("api"),
			Foreground: &hc.Foreground{Name: "pwsh.exe"}, Cwd: `C:\Users\dev\api`},
		{Address: "t2", State: "live", CreatedMS: 2, Parent: strptr("t1"),
			Status: &hc.Status{State: "blocked", App: "codex", Msg: "approve the charge fix?"}, Reported: true},
		{Address: "t3", State: "live", CreatedMS: 3, Name: strptr("billing"),
			Status: &hc.Status{State: "working", App: "claude"}},
		{Address: "t4", State: "live", CreatedMS: 4, Name: strptr("docs"),
			Status: &hc.Status{State: "done", App: "codex"}},
		{Address: "t13", State: "live", CreatedMS: 8,
			Title:      `C:\Program Files\WindowsApps\Microsoft.PowerShell_7.6.0.0_x64__8wekyb3d8bbwe\pwsh.exe`,
			Foreground: &hc.Foreground{Name: "pwsh.exe"}, Cwd: `C:\Users\dev`},
		{Address: "t9", State: "finished", CreatedMS: 7, Reason: strptr("exited")},
	}
}

// shotVMTerms is the other machine's tree: its own log and its own
// agent, addressed with the machine the way the core addresses them.
func shotVMTerms() []hc.Terminal {
	return []hc.Terminal{
		{Address: "ubuntu-vm/t1", State: "live", CreatedMS: 5, Title: "logs",
			Foreground: &hc.Foreground{Name: "bash"}, Cwd: "/srv/api"},
		{Address: "ubuntu-vm/t2", State: "live", CreatedMS: 6, Name: strptr("worker"),
			Status: &hc.Status{State: "idle", App: "claude"}},
	}
}

// A frame of the source era: a space of a machine opened as an ordinary
// tab, beside a local one. It is the picture the two modes have to look
// like one interface.
// HERDR_SHOT=1 go test -run TestSourceShot.
func TestSourceShot(t *testing.T) {
	if os.Getenv("HERDR_SHOT") == "" {
		t.Skip("set HERDR_SHOT=1 to write test-artifacts/outline-source.png")
	}
	testStore(t)
	w := newWS(t)
	src := newHerdrSource(hc.Options{Machine: "box-01"}, nil, &fakeHC{terms: shotTerms()})
	src.name = "box-01"
	src.layout = hc.Layout{Spaces: []hc.Space{
		{ID: "sp1", Name: "checkout", Folder: `C:/src/checkout`, Tabs: []hc.LayoutTab{
			{ID: "tb1", Name: "fix login", Root: &hc.PaneBox{Type: "row", Children: []hc.PaneBox{
				*box("t1"), *box("t3"),
			}}},
			{ID: "tb2", Name: "review", Root: box("t4")},
		}},
		// A space nobody named: the list calls it after the folder's
		// last part, since that is a name and a path is not.
		{ID: "sp2", Name: "", Folder: `C:/Users/dev/projects/gotta/internal`, Tabs: []hc.LayoutTab{
			{ID: "tb3", Name: "write", Root: box("t2")},
		}},
	}}
	w.srcs.add(src)

	screens := map[string][]string{
		"t1": {"~/src/checkout  main", "> go test ./...", "ok  \tcheckout/handler\t0.42s", "> _"},
		"t3": {"~/src/checkout  main", "> claude", "", "Waiting for approval:", "  > fix rounding in total()"},
		"t4": {"~/src/checkout  main", "> git log --oneline -3", "9f2a1b3 fix total", "> _"},
	}
	oldPane, oldRead := hcBridgePane, hcReadPane
	t.Cleanup(func() { hcBridgePane, hcReadPane = oldPane, oldRead })
	hcBridgePane = func(w *Workspace, opts hc.Options, addr string, cols, rows int) (PaneContent, error) {
		return &shotPane{hc: addr, lines: screens[addr]}, nil
	}

	if tb := w.openSourceEntry(src, Ref{Group: "sp1", Entry: "tb1"}, "fix login"); tb == nil {
		t.Fatal("the space did not open")
	}
	// A second, ordinary tab beside it: the two modes side by side.
	w.Tabs[0].Rename = "notes"
	w.explorerFor().width = 34
	tt := frameOutline(w)

	out := filepath.Join("..", "..", "test-artifacts", "outline-source.png")
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		t.Fatal(err)
	}
	file, err := os.Create(out)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := png.Encode(file, tt.Image()); err != nil {
		t.Fatal(err)
	}
	t.Logf("wrote %s", out)
}

// The navigator in Chinese: the page's name and the filter's hint are
// what a zh reader stares at, so the words get a frame of their own.
// HERDR_SHOT=1 go test -run TestNavigatorShotZh.
func TestNavigatorShotZh(t *testing.T) {
	if os.Getenv("HERDR_SHOT") == "" {
		t.Skip("set HERDR_SHOT=1 to write test-artifacts/navigator-zh.png")
	}
	i18n.Set("zh-CN")
	defer i18n.Set("en")
	testStore(t)
	w := newWS(t)
	src := newHerdrSource(hc.Options{Machine: "box-01"}, nil, nil)
	src.name = "box-01"
	src.layout = hc.Layout{Spaces: []hc.Space{
		{ID: "sp1", Name: "checkout", Folder: `C:/src/checkout`, Tabs: []hc.LayoutTab{
			{ID: "tb1", Name: "fix login", Root: box("t1")},
		}},
		{ID: "sp2", Name: "internal", Folder: `C:/src/internal`, Tabs: []hc.LayoutTab{
			{ID: "tb2", Name: "write", Root: box("t2")},
		}},
	}}
	w.srcs.add(src)
	tt := frameOutline(w)
	tt.Frame()
	out := filepath.Join("..", "..", "test-artifacts", "navigator-zh.png")
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
	t.Logf("wrote %s", out)
}
