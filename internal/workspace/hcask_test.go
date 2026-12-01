package workspace

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/hc"
	"gotta/internal/i18n"
)

// installedHC is the hc on this machine, or "" — the tests that need a
// real binary skip without one.
func installedHC() string {
	if p := os.Getenv("LOCALAPPDATA"); p != "" {
		q := filepath.Join(p, "Programs", "herdr-core", "hc.exe")
		if _, err := os.Stat(q); err == nil {
			return q
		}
	}
	return ""
}

// stubBundled makes the bundled hc whatever a test needs it to be.
func stubBundled(t *testing.T, bin, ver string) {
	t.Helper()
	oldBin, oldVer := hcBundledBin, hcBinVersion
	t.Cleanup(func() { hcBundledBin, hcBinVersion = oldBin, oldVer })
	hcBundledBin = func() string { return bin }
	hcBinVersion = func(context.Context, string) string { return ver }
}

func stubHCResolve(t *testing.T, bin ...string) {
	t.Helper()
	old := hcResolve
	t.Cleanup(func() { hcResolve = old })
	name := "fake-hc"
	if len(bin) > 0 {
		name = bin[0]
	}
	hcResolve = func(context.Context, string) (hc.Resolved, error) {
		return hc.Resolved{Bin: name, Source: hc.SourceExplicit}, nil
	}
}

// stubPref answers the version question in advance, or not at all.
func stubPref(t *testing.T, prefer string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pref.json")
	t.Setenv("GOTTA_HC_PREF", path)
	if prefer != "" {
		if err := os.WriteFile(path, []byte(`{"prefer":"`+prefer+`"}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// Two hcs of different versions are the user's choice, not ours —
// unless they already answered.
func TestHCChoose(t *testing.T) {
	r := hc.Resolved{Bin: `C:\hc\system.exe`, Source: hc.SourcePath, Version: "0.1.10"}
	bundled := `C:\gotta\hc.exe`

	if bin, ask := hcChoose(r, "", "0.1.17"); bin != r.Bin || ask {
		t.Fatalf("no bundled copy: bin = %q, ask = %v", bin, ask)
	}
	if bin, ask := hcChoose(r, bundled, "0.1.10"); bin != r.Bin || ask {
		t.Fatalf("same version: bin = %q, ask = %v", bin, ask)
	}
	if _, ask := hcChoose(r, bundled, "0.1.17"); !ask {
		t.Fatal("different versions did not ask")
	}
	// Already using the bundled one is an answer.
	rb := hc.Resolved{Bin: bundled, Source: hc.SourceBundled, Version: "0.1.17"}
	if bin, ask := hcChoose(rb, bundled, "0.1.17"); bin != bundled || ask {
		t.Fatalf("bundled source: bin = %q, ask = %v", bin, ask)
	}
	stubPref(t, "bundled")
	if bin, ask := hcChoose(r, bundled, "0.1.17"); bin != bundled || ask {
		t.Fatalf("answered bundled: bin = %q, ask = %v", bin, ask)
	}
	stubPref(t, "system")
	if bin, ask := hcChoose(r, bundled, "0.1.17"); bin != r.Bin || ask {
		t.Fatalf("answered system: bin = %q, ask = %v", bin, ask)
	}
}

// A connection's own hc is the one dialed with, and the machine it
// reaches becomes a source of the window — its terminals as tabs, in
// its own space, not a client tab of its own.
func TestHCOpenConnDialsWithItsOptions(t *testing.T) {
	bin := installedHC()
	if bin == "" {
		t.Skip("no installed hc")
	}
	w, _, _, _ := newHCCore(t)
	w.Tabs = w.Tabs[:0]
	w.Active = -1

	dialed := make(chan hc.Options, 1)
	oldDial := hcDial
	t.Cleanup(func() { hcDial = oldDial })
	hcDial = func(ctx context.Context, opts hc.Options) (*hc.Conn, hcSource, error) {
		dialed <- opts
		return nil, &fakeHC{terms: hcVMTerms()}, nil
	}
	stubBundled(t, "", "")

	conn := HCConn{Name: "vm", Machine: "ubuntu-vm", Session: "work", Bin: bin}
	w.hcOpenConn(conn)
	var got hc.Options
	for i := 0; i < 1000; i++ {
		w.drainWork()
		select {
		case got = <-dialed:
		default:
			time.Sleep(5 * time.Millisecond)
			continue
		}
		break
	}
	if got.Machine == "" && got.Session == "" {
		t.Fatal("never dialed")
	}
	if got.Machine != "ubuntu-vm" || got.Session != "work" {
		t.Fatalf("dialed with %+v", got)
	}
	if got.Bin != bin {
		t.Fatalf("dialed hc = %q, want the connection's own", got.Bin)
	}
	// The machine answers with two live terminals and no arrangement:
	// they are its two tabs, in its own space.
	src, _ := w.srcs.get("ubuntu-vm").(*herdrSource)
	if src == nil || src.Status() != SourceOnline {
		t.Fatalf("the machine is not in the window: %+v", src)
	}
	if got := w.curSpace().Source; got != "ubuntu-vm" {
		t.Fatalf("the strip is on space %q, want the machine's", got)
	}
	if len(w.Tabs) != 2 {
		t.Fatalf("tabs = %d, want the machine's two terminals", len(w.Tabs))
	}
	// The same connection again is the same machine, not a second one.
	w.hcOpenConn(conn)
	if len(w.Tabs) != 2 {
		t.Fatalf("tabs = %d, want the open ones kept", len(w.Tabs))
	}
}

// No hc anywhere — and no bundled copy — is the install guide, with the
// connection's own reason under it when it named a binary.
func TestHCNoBinAskGuidesTheInstall(t *testing.T) {
	w, _, _, _ := newHCCore(t)
	w.Tabs = w.Tabs[:0]
	w.Active = -1
	stubBundled(t, "", "")

	missing := filepath.Join(t.TempDir(), "not-there.exe")
	w.hcResolveThen(hc.Options{Bin: missing}, func(string) {
		t.Error("dialed with no hc")
	})
	for i := 0; i < 200 && w.noBinAsk == nil; i++ {
		time.Sleep(5 * time.Millisecond)
		w.drainWork()
	}
	if w.noBinAsk == nil {
		t.Fatal("the install guide did not open")
	}
	if !strings.Contains(w.noBinAsk.bad, "not-there") {
		t.Fatalf("bad = %q, want the missing path named", w.noBinAsk.bad)
	}
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1200, 760)
	tt.Frame()
	texts := strings.Join(tt.Texts(), "|")
	for _, want := range []string{"install.ps1", "install.sh", "herdr core"} {
		if !strings.Contains(texts, want) {
			t.Fatalf("the guide is missing %q: %v", want, tt.Texts())
		}
	}
}

// Two hcs of different versions ask once, and the answer is what gets
// dialed — and remembered for the next connection.
func TestHCVerAskAsksOnceAndRemembers(t *testing.T) {
	bin := installedHC()
	if bin == "" {
		t.Skip("no installed hc")
	}
	w, _, _, _ := newHCCore(t)
	w.Tabs = w.Tabs[:0]
	w.Active = -1
	stubBundled(t, filepath.Join(t.TempDir(), "bundled.exe"), "9.9.9")
	stubPref(t, "")

	dialed := make(chan string, 1)
	w.hcResolveThen(hc.Options{Bin: bin}, func(b string) { dialed <- b })
	for i := 0; i < 200 && w.verAsk == nil; i++ {
		time.Sleep(5 * time.Millisecond)
		w.drainWork()
	}
	if w.verAsk == nil {
		t.Fatal("the version question did not open")
	}
	// The question names both versions.
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1200, 760)
	tt.Frame()
	if texts := strings.Join(tt.Texts(), "|"); !strings.Contains(texts, "9.9.9") {
		t.Fatalf("the bundled version is not named: %v", tt.Texts())
	}
	// Answer: the bundled one — its own button, the way a person would.
	// The button is the label that names 9.9.9 without the other
	// version, which only the title does.
	label := ""
	for _, s := range tt.Texts() {
		if strings.Contains(s, "9.9.9") && !strings.Contains(s, "0.1.17") {
			label = s
			break
		}
	}
	if label == "" {
		t.Fatalf("no button offers the bundled hc: %v", tt.Texts())
	}
	want := w.verAsk.bundled
	if err := tt.Click(label); err != nil {
		t.Fatalf("click the bundled hc: %v", err)
	}
	tt.Frame()
	for i := 0; i < 1000; i++ {
		w.drainWork()
		select {
		case got := <-dialed:
			if got != want {
				t.Fatalf("dialed %q, want the bundled hc", got)
			}
			i = 1000
		default:
			time.Sleep(5 * time.Millisecond)
			continue
		}
		break
	}
	// Remembered: the next connection does not ask again.
	if hcPreference() != "bundled" {
		t.Fatalf("preference = %q, want bundled", hcPreference())
	}
	asked := false
	w.hcResolveThen(hc.Options{Bin: bin}, func(string) {})
	for i := 0; i < 100; i++ {
		time.Sleep(5 * time.Millisecond)
		w.drainWork()
		if w.verAsk != nil {
			asked = true
			break
		}
	}
	if asked {
		t.Fatal("asked again with the answer on file")
	}
}

// Saved connections survive a round trip, and saving one by a name that
// exists replaces it rather than growing a twin.
func TestHCConnsRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conns.json")
	t.Setenv("GOTTA_HC_CONNS", path)

	if got := LoadHCConns(); len(got) != 0 {
		t.Fatalf("no file yet, got %d connections", len(got))
	}
	conns := []HCConn{{Name: "vm", Machine: "ubuntu-vm"}}
	if err := SaveHCConns(conns); err != nil {
		t.Fatal(err)
	}
	if got := LoadHCConns(); len(got) != 1 || got[0].Machine != "ubuntu-vm" {
		t.Fatalf("loaded %+v", got)
	}
	// Same name: replaced, with the new way in.
	conns = upsertHCConn(conns, HCConn{Name: "vm", Via: "wangs@box"})
	if len(conns) != 1 || conns[0].Via != "wangs@box" || conns[0].Machine != "" {
		t.Fatalf("upsert = %+v", conns)
	}
	if err := SaveHCConns(conns); err != nil {
		t.Fatal(err)
	}
	got := LoadHCConns()
	if len(got) != 1 || got[0].Via != "wangs@box" {
		t.Fatalf("reloaded %+v", got)
	}
	// A second connection keeps its own row.
	conns = upsertHCConn(conns, HCConn{Name: "box", Via: "me@box"})
	if err := SaveHCConns(conns); err != nil {
		t.Fatal(err)
	}
	if got := LoadHCConns(); len(got) != 2 {
		t.Fatalf("loaded %d connections, want 2", len(got))
	}
}

// The connection editor draws the fields a person fills in, and the
// manage mode lists what was saved with a way to drop it.
func TestHCConnDialogDraws(t *testing.T) {
	w, _, _, _ := newHCCore(t)
	t.Setenv("GOTTA_HC_CONNS", filepath.Join(t.TempDir(), "conns.json"))
	if err := SaveHCConns([]HCConn{{Name: "vm", Machine: "ubuntu-vm"}}); err != nil {
		t.Fatal(err)
	}
	w.connAsk = &hcConnAsk{open: true}
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1200, 760)
	tt.Frame()
	texts := strings.Join(tt.Texts(), "|")
	for _, want := range []string{"herdr connection", "Machine", "ssh", "hc binary"} {
		if !strings.Contains(texts, want) {
			t.Fatalf("the editor is missing %q: %v", want, tt.Texts())
		}
	}

	// Manage mode: the saved row, with its machine named.
	w.connAsk = &hcConnAsk{open: true, manage: true}
	tt.Frame()
	texts = strings.Join(tt.Texts(), "|")
	for _, want := range []string{"herdr connections", "vm", "ubuntu-vm", "Delete"} {
		if !strings.Contains(texts, want) {
			t.Fatalf("manage is missing %q: %v", want, tt.Texts())
		}
	}
	// Dropping the row removes it from the file.
	if err := tt.Click("Delete"); err != nil {
		t.Fatalf("click delete: %v", err)
	}
	tt.Frame()
	if got := LoadHCConns(); len(got) != 0 {
		t.Fatalf("still saved: %+v", got)
	}
}

// An empty name is not a connection: the dialog says so and stays put.
func TestHCConnConnectNeedsAName(t *testing.T) {
	w, _, _, _ := newHCCore(t)
	w.connAsk = &hcConnAsk{open: true}
	w.hcConnConnect()
	if w.connAsk == nil || !w.connAsk.open {
		t.Fatal("the dialog closed on an empty name")
	}
	if w.connAsk.bad == "" {
		t.Fatal("no complaint about the empty name")
	}
}

// Connecting once saves the connection: the menu has it next time,
// with no checkbox and no second thought.
func TestHCConnAutoSavedOnConnect(t *testing.T) {
	stubHCResolve(t)
	w, _, _, _ := newHCCore(t)
	w.Tabs = w.Tabs[:0]
	w.Active = -1

	dialed := make(chan hc.Options, 2)
	old := hcDial
	t.Cleanup(func() { hcDial = old })
	hcDial = func(ctx context.Context, opts hc.Options) (*hc.Conn, hcSource, error) {
		dialed <- opts
		return nil, &fakeHC{terms: hcTerms()}, nil
	}
	stubBundled(t, "", "")

	// Through the machine picker, the way a person opens a vm's client.
	w.hcOpen(hc.Options{Machine: "ubuntu-vm"}, "ubuntu-vm")
	for i := 0; i < 500; i++ {
		w.drainWork()
		select {
		case <-dialed:
		default:
			time.Sleep(5 * time.Millisecond)
			continue
		}
		// The dial landing is only half of it: the connect completes on
		// the UI thread after the dial returns, and that is where the
		// connection is saved.
		w.drainWork()
		time.Sleep(5 * time.Millisecond)
		w.drainWork()
		break
	}
	conns := LoadHCConns()
	if len(conns) != 1 {
		t.Fatalf("saved %d connections, want the one just used: %+v", len(conns), conns)
	}
	if conns[0].Name != "ubuntu-vm" || conns[0].Machine != "ubuntu-vm" {
		t.Fatalf("saved %+v", conns[0])
	}
	// Again, the same way: the tab comes forward and the list is the
	// same list, not one entry longer.
	w.hcOpen(hc.Options{Machine: "ubuntu-vm"}, "ubuntu-vm")
	for i := 0; i < 100; i++ {
		w.drainWork()
		time.Sleep(5 * time.Millisecond)
	}
	if got := LoadHCConns(); len(got) != 1 {
		t.Fatalf("saved %d connections after opening it twice: %+v", len(got), got)
	}
	// A different connection under the same name keeps its own row:
	// the name grows a number rather than overwriting.
	w.hcOpen(hc.Options{Via: "me@box"}, "ubuntu-vm")
	for i := 0; i < 500; i++ {
		w.drainWork()
		select {
		case <-dialed:
		default:
			time.Sleep(5 * time.Millisecond)
			continue
		}
		// The dial landing is only half of it: the connect completes on
		// the UI thread after the dial returns, and that is where the
		// connection is saved.
		w.drainWork()
		time.Sleep(5 * time.Millisecond)
		w.drainWork()
		break
	}
	conns = LoadHCConns()
	if len(conns) != 2 {
		t.Fatalf("saved %d connections, want 2: %+v", len(conns), conns)
	}
	if conns[1].Name == "ubuntu-vm" || !strings.HasPrefix(conns[1].Name, "ubuntu-vm") {
		t.Fatalf("the second connection is named %q, want a numbered one", conns[1].Name)
	}
	if conns[1].Via != "me@box" {
		t.Fatalf("the second connection = %+v", conns[1])
	}
	// This machine's plain core is not saved: the menu always has it.
	w.hcOpen(hc.Options{}, "")
	for i := 0; i < 500; i++ {
		w.drainWork()
		select {
		case <-dialed:
		default:
			time.Sleep(5 * time.Millisecond)
			continue
		}
		// The dial landing is only half of it: the connect completes on
		// the UI thread after the dial returns, and that is where the
		// connection is saved.
		w.drainWork()
		time.Sleep(5 * time.Millisecond)
		w.drainWork()
		break
	}
	if got := LoadHCConns(); len(got) != 2 {
		t.Fatalf("this machine was saved into the list: %+v", got)
	}
}

type modalFocusPane struct {
	fakePane
	focused bool
	dim     bool
}

func (p *modalFocusPane) SetDim(d bool)     { p.dim = d }
func (p *modalFocusPane) SetFocused(f bool) { p.focused = f }
func (p *modalFocusPane) View(c *ui.Context) ui.Element {
	box := ui.Box(c).Fill().Focusable()
	if p.focused {
		box.Focus()
	}
	return box.Children(func() { ui.Text(c, p.title) })
}

// A focused terminal pane calls Focus() on every frame when allowed,
// which must stay suppressed while a modal dialog (like Manage herdr
// connections or SSH connect) is open so typing reaches its TextInputs.
func TestHCConnDialogCanTypeAcrossFieldsWithFocusedPane(t *testing.T) {
	testStore(t)
	stubBundled(t, "", "")
	t.Setenv("GOTTA_HC_CONNS", filepath.Join(t.TempDir(), "conns.json"))
	if err := SaveHCConns([]HCConn{{Name: "vm", Machine: "ubuntu-vm"}}); err != nil {
		t.Fatal(err)
	}

	var pane *modalFocusPane
	w := &Workspace{
		NewPane: func(sh, dir string) (PaneContent, error) {
			pane = &modalFocusPane{fakePane: fakePane{title: dir, cwd: dir}}
			return pane, nil
		},
		Active: -1,
	}
	if err := w.AddTab(`d:\alpha`); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1200, 760)
	tt.Frame()
	if !pane.focused {
		t.Fatal("active pane should be focused initially")
	}

	// 1. Direct New/Custom connection editor: active pane must stay unfocused
	// and typing + Tab across fields must land in TextInputs.
	w.connAsk = &hcConnAsk{open: true, noted: true}
	tt.Frame()
	if pane.focused {
		t.Fatal("active pane must not steal focus while connection modal is open")
	}
	tt.Type("prod")
	tt.Key(0, ui.KeyTab)
	tt.Type("box-1")
	tt.Key(0, ui.KeyTab)
	tt.Type("ops@box")
	tt.Key(0, ui.KeyTab)
	tt.Type("archlinux")
	tt.Frame()
	if w.connAsk == nil {
		t.Fatal("connAsk closed unexpectedly while typing")
	}
	if w.connAsk.name != "prod" || w.connAsk.machine != "box-1" || w.connAsk.via != "ops@box" || w.connAsk.wsl != "archlinux" {
		t.Fatalf("typed fields = name:%q machine:%q via:%q wsl:%q, want prod / box-1 / ops@box / archlinux",
			w.connAsk.name, w.connAsk.machine, w.connAsk.via, w.connAsk.wsl)
	}

	// 2. Manage connections -> click Edit -> focus stays inside modal for editing.
	w.connAsk = &hcConnAsk{open: true, manage: true, noted: true}
	tt.Frame()
	if pane.focused {
		t.Fatal("active pane must not steal focus while manage modal is open")
	}
	if err := tt.Click(i18n.T("gotta.hc.manage_edit")); err != nil {
		t.Fatalf("click edit: %v", err)
	}
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("vm-2")
	tt.Key(0, ui.KeyTab)
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("ubuntu-2")
	tt.Frame()
	if w.connAsk == nil {
		t.Fatal("connAsk closed unexpectedly while editing")
	}
	if w.connAsk.name != "vm-2" || w.connAsk.machine != "ubuntu-2" {
		t.Fatalf("edited fields = name:%q machine:%q, want vm-2 / ubuntu-2", w.connAsk.name, w.connAsk.machine)
	}

	// 3. Escape closes modal and returns focus to the active pane.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if w.connAsk != nil {
		t.Fatalf("modal stayed open after Escape: %+v", w.connAsk)
	}
	if !pane.focused {
		t.Fatal("active pane should regain focus after modal closes")
	}

	// 4. SSH dialog also accepts input with the focused pane behind it.
	w.sshAsk = &sshAsk{open: true, save: true}
	tt.Frame()
	if pane.focused {
		t.Fatal("active pane must not steal focus while ssh modal is open")
	}
	tt.Type("user@host")
	tt.Frame()
	if w.sshAsk == nil || w.sshAsk.target != "user@host" {
		t.Fatalf("ssh target = %+v, want user@host", w.sshAsk)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if w.sshAsk != nil || !pane.focused {
		t.Fatalf("ssh modal / pane focus after Escape: sshAsk=%+v focused=%v", w.sshAsk, pane.focused)
	}

	// 5. Sidebar outline filter keeps focus until clicking back into the pane.
	w.OutlineOpen()
	tt.Advance(300 * time.Millisecond)
	if err := tt.Click(i18n.T("gotta.outline.filter")); err != nil {
		t.Fatalf("click outline filter: %v", err)
	}
	tt.Frame()
	tt.Type("agent")
	tt.Frame()
	if w.outlineQuery != "agent" {
		t.Fatalf("outlineQuery = %q, want agent", w.outlineQuery)
	}
	if pane.focused {
		t.Fatal("active pane must not steal focus from sidebar filter input")
	}
	tt.ClickAt(900, 400)
	tt.Frame()
	if !pane.focused {
		t.Fatal("clicking active pane should return focus to it")
	}
}
