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

// openHerdrMenu clicks the navigator's connection + and hovers the
// herdr submenu, so a test can see the rows a person picks from.
func openHerdrMenu(t *testing.T, tt *ui.Tester) {
	t.Helper()
	r, ok := tt.Find(i18n.T("gotta.conn.new"))
	if !ok {
		t.Fatalf("connection + missing: %v", tt.Texts())
	}
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	hr, ok := tt.Find(i18n.T("gotta.hc.menu"))
	if !ok {
		t.Fatalf("herdr submenu not in menu: %v", tt.Texts())
	}
	tt.Move(hr.X+hr.W/2, hr.Y+hr.H/2)
	tt.Frame()
}

// The herdr menu lists what this machine offers without anyone
// configuring it: every WSL distro and every ssh config host, beside
// the saved connections and this machine.
func TestHCMenuListsAutoDiscoveredTargets(t *testing.T) {
	w, _, _, _ := newHCCore(t)
	cfg := filepath.Join(t.TempDir(), "config")
	os.WriteFile(cfg, []byte("Host box\n    HostName 10.0.0.5\n    User deploy\n"), 0o644)
	t.Setenv("GOTTA_SSH_CONFIG", cfg)
	oldWsl := hcWslDistros
	t.Cleanup(func() { hcWslDistros = oldWsl })
	hcWslDistros = func() []string { return []string{"Ubuntu-22.04"} }

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1200, 760)
	tt.Frame()
	openHerdrMenu(t, tt)
	if texts := strings.Join(tt.Texts(), "|"); !strings.Contains(texts, i18n.T("gotta.hc.local")) {
		t.Fatalf("the menu is missing this machine: %v", tt.Texts())
	}
	// The groups are submenus: hover each to see what is inside. One
	// at a time — opening one closes the other.
	for _, group := range []struct{ label, want string }{
		{"WSL", "Ubuntu-22.04"},
		{i18n.T("gotta.hc.auto_ssh"), "box"},
	} {
		gr, ok := tt.Find(group.label)
		if !ok {
			t.Fatalf("the menu is missing the %s group: %v", group.label, tt.Texts())
		}
		tt.Move(gr.X+gr.W/2, gr.Y+gr.H/2)
		tt.Frame()
		if texts := strings.Join(tt.Texts(), "|"); !strings.Contains(texts, group.want) {
			t.Fatalf("%s is missing %q: %v", group.label, group.want, tt.Texts())
		}
	}
}

// This machine opens its own core straight away: the picker asks which
// machine when the machine is not named, and here it is.
func TestHCMenuLocalOpensWithoutThePicker(t *testing.T) {
	w, _, _, _ := newHCCore(t) // its fixture tab is this machine's client
	n := len(w.Tabs)

	dialed := make(chan hc.Options, 1)
	old := hcDial
	t.Cleanup(func() { hcDial = old })
	hcDial = func(ctx context.Context, opts hc.Options) (*hc.Conn, hcSource, error) {
		dialed <- opts
		return nil, &fakeHC{terms: hcTerms()}, nil
	}
	stubBundled(t, "", "")

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1200, 760)
	tt.Frame()
	openHerdrMenu(t, tt)
	if err := tt.Click(i18n.T("gotta.hc.local")); err != nil {
		t.Fatalf("click this machine: %v", err)
	}
	tt.Frame()
	if w.machineAsk != nil {
		t.Fatal("the machine picker opened behind this machine")
	}
	if len(w.Tabs) != n {
		t.Fatalf("tabs = %d, want the open one focused (%d)", len(w.Tabs), n)
	}
	// The fixture tab's core was faked, not dialed: nothing new dialed.
	select {
	case o := <-dialed:
		t.Fatalf("dialed a second core: %+v", o)
	default:
	}
}

// An ssh config host is one click away: the hop dials that machine's
// core over ssh, and the connection saves itself once it works.
func TestHCMenuAutoHopConnectsAndSaves(t *testing.T) {
	w, _, _, _ := newHCCore(t)
	w.Tabs = w.Tabs[:0]
	w.Active = -1
	cfg := filepath.Join(t.TempDir(), "config")
	os.WriteFile(cfg, []byte("Host box\n    HostName 10.0.0.5\n    User deploy\n"), 0o644)
	t.Setenv("GOTTA_SSH_CONFIG", cfg)

	dialed := make(chan hc.Options, 1)
	old := hcDial
	t.Cleanup(func() { hcDial = old })
	hcDial = func(ctx context.Context, opts hc.Options) (*hc.Conn, hcSource, error) {
		dialed <- opts
		return nil, &fakeHC{terms: hcTerms()}, nil
	}
	// The hop's core is the far machine's: nothing local to resolve.
	stubBundled(t, "", "")
	t.Setenv("GOTTA_HC_PREF", filepath.Join(t.TempDir(), "pref.json"))

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1200, 760)
	tt.Frame()
	openHerdrMenu(t, tt)
	// The host is under the SSH hosts group.
	sr, ok := tt.Find(i18n.T("gotta.hc.auto_ssh"))
	if !ok {
		t.Fatalf("no ssh hosts group: %v", tt.Texts())
	}
	tt.Move(sr.X+sr.W/2, sr.Y+sr.H/2)
	tt.Frame()
	if err := tt.Click("box"); err != nil {
		t.Fatalf("click the host: %v (%v)", err, tt.Texts())
	}
	var got hc.Options
	for i := 0; i < 500; i++ {
		w.drainWork()
		select {
		case got = <-dialed:
		default:
			time.Sleep(5 * time.Millisecond)
			continue
		}
		break
	}
	if got.Via != "box" {
		t.Fatalf("dialed %+v, want ssh box", got)
	}
	if got.Bin != "" {
		t.Fatalf("dialed hc = %q, want none — the hop uses the far one", got.Bin)
	}
	// Once it worked, the hop is a saved connection: the save lands on
	// the UI thread after the dial, so pump it there.
	var conns []HCConn
	for i := 0; i < 200; i++ {
		w.drainWork()
		if conns = LoadHCConns(); len(conns) > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if len(conns) != 1 || conns[0].Via != "box" {
		t.Fatalf("saved %+v, want the hop", conns)
	}
	// And it leaves the auto list: the saved row is what the menu shows.
	if got := hcAutoSSH(); len(got) != 0 {
		t.Fatalf("the used hop is still auto-listed: %+v", got)
	}
}

// A WSL distro is the same one click, and says wsl rather than ssh.
func TestHCMenuWslHop(t *testing.T) {
	w, _, _, _ := newHCCore(t)
	w.Tabs = w.Tabs[:0]
	w.Active = -1
	oldWsl := hcWslDistros
	t.Cleanup(func() { hcWslDistros = oldWsl })
	hcWslDistros = func() []string { return []string{"Ubuntu-22.04"} }

	dialed := make(chan hc.Options, 1)
	old := hcDial
	t.Cleanup(func() { hcDial = old })
	hcDial = func(ctx context.Context, opts hc.Options) (*hc.Conn, hcSource, error) {
		dialed <- opts
		return nil, &fakeHC{terms: hcTerms()}, nil
	}
	stubBundled(t, "", "")

	conn := HCConn{Name: "Ubuntu-22.04", Wsl: "Ubuntu-22.04"}
	w.hcOpenConn(conn)
	for i := 0; i < 500; i++ {
		w.drainWork()
		select {
		case got := <-dialed:
			if got.Wsl != "Ubuntu-22.04" {
				t.Fatalf("dialed %+v, want the distro", got)
			}
			i = 500
		default:
			time.Sleep(5 * time.Millisecond)
			continue
		}
		break
	}
	var conns []HCConn
	for i := 0; i < 200; i++ {
		w.drainWork()
		if conns = LoadHCConns(); len(conns) > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if len(conns) != 1 || conns[0].Wsl != "Ubuntu-22.04" {
		t.Fatalf("saved %+v, want the distro", conns)
	}
	if label := (HCConn{Name: "Ubuntu-22.04", Wsl: "Ubuntu-22.04"}).Label(); label != "Ubuntu-22.04" {
		t.Fatalf("label = %q", label)
	}
}

// A saved hop is the user's connection, not the auto list's: their name
// is what the menu shows.
func TestHCMenuAutoListSkipsSaved(t *testing.T) {
	testStore(t)
	if err := SaveHCConns([]HCConn{{Name: "prod", Via: "box"}}); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(t.TempDir(), "config")
	os.WriteFile(cfg, []byte("Host box\n    HostName 10.0.0.5\n"), 0o644)
	t.Setenv("GOTTA_SSH_CONFIG", cfg)

	for _, c := range hcAutoSSH() {
		if c.Via == "box" {
			t.Fatalf("the saved hop came back as %q", c.Name)
		}
	}
}
