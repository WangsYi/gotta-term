package workspace

import (
	"testing"

	"gotta/internal/i18n"
)

// A distro that hosts a herdr core is two things at once: the core's own
// machine, listed with HERDR, and a WSL distro holding ordinary shells in
// the WSL block. The core's block lists the core's document, so the
// plain shell tab has to keep its row under WSL — dropping every machine
// that a source also answers for would leave that tab with no row in the
// tree at all, running and invisible.
func TestADistroWithACoreKeepsItsPlainRows(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.pushTabIn(&fakePane{title: "u", cwd: "~"}, "ubuntu shell", spaceKey("wsl:Ubuntu", localSpaceID))
	w.srcs.add(&stubSource{key: "wsl:Ubuntu", name: "Ubuntu core"})

	local := w.navMachines(navLocal, "")
	if len(local) != 1 || local[0].key != "" {
		t.Fatalf("本机 holds %+v, want this machine alone", local)
	}
	wsl := w.navMachines(navWSL, "")
	if len(wsl) != 1 || wsl[0].key != "wsl:Ubuntu" {
		t.Fatalf("WSL holds %+v, want Ubuntu", wsl)
	}
	distro := &wsl[0]
	if distro.name != "Ubuntu" {
		t.Fatalf("distro row = %q, want its distro name", distro.name)
	}
	if got := len(distro.spaces); got != 1 {
		t.Fatalf("the distro lists %d spaces, want its floor", got)
	}
	if tabs := len(w.spaceTabs(distro.spaces[0].Key)); tabs != 1 {
		t.Fatalf("the distro's floor holds %d tabs, want the shell", tabs)
	}
	// And the core is still the core's row: the two listings are two
	// kinds of connection, not one listed twice.
	herdr := w.navMachines(navHerdr, "")
	if len(herdr) != 1 || herdr[0].name != "Ubuntu core" {
		t.Fatalf("HERDR = %+v, want the core alone", herdr)
	}
	// The tree says both, in their own blocks.
	tt := frameOutline(w)
	tt.Frame()
	for _, want := range []string{i18n.T("gotta.nav.wsl"), "Ubuntu", i18n.T("gotta.nav.herdr"), "Ubuntu core"} {
		if !tt.HasText(want) {
			t.Fatalf("the tree is missing %q: %v", want, tt.Texts())
		}
	}
}

func TestWSLMachineRowSwitchesFromTheLocalSpace(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.pushTabIn(&fakePane{title: "arch", cwd: "~"}, "arch", spaceKey("wsl:archlinux", localSpaceID))
	w.useSpace(spaceKey("", localSpaceID))

	tt := frameOutline(w)
	tt.Frame()
	row, ok := tt.Find("archlinux")
	if !ok {
		t.Fatalf("no WSL machine row: %v", tt.Texts())
	}
	tt.ClickAt(row.X+row.W/2, row.Y+row.H/2)
	tt.Frame()

	if got, want := w.curSpaceKey(), spaceKey("wsl:archlinux", localSpaceID); got != want {
		t.Fatalf("WSL machine click landed in %q, want %q", got, want)
	}
}

// The same holds for a host an ssh tab and an ssh core both reach.
func TestAHostWithACoreKeepsItsPlainRows(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.pushTabIn(&fakePane{title: "p", cwd: "~"}, "prod shell", spaceKey("ssh:prod", localSpaceID))
	w.srcs.add(&stubSource{key: "ssh:prod", name: "prod core"})

	ssh := w.navMachines(navSSH, "")
	if len(ssh) != 1 || ssh[0].key != "ssh:prod" {
		t.Fatalf("SSH = %+v, want the host with its shell", ssh)
	}
	if tabs := len(w.spaceTabs(ssh[0].spaces[0].Key)); tabs != 1 {
		t.Fatalf("the host holds %d tabs, want the shell", tabs)
	}
}

// The other half: a machine that exists only as a core has no ordinary
// work, so it belongs to HERDR alone — the blocks stay a partition, and
// a core does not grow a duplicate row under 本机 or WSL.
func TestACoreAloneIsOnlyInItsBlock(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.srcs.add(&stubSource{key: "wsl:Ubuntu", name: "Ubuntu core"})
	if got := w.navMachines(navLocal, ""); len(got) != 1 || got[0].key != "" {
		t.Fatalf("本机 holds %+v, want this machine alone", got)
	}
	if got := w.navMachines(navWSL, ""); len(got) != 0 {
		t.Fatalf("WSL holds %+v, want nothing", got)
	}
	if got := w.navMachines(navSSH, ""); len(got) != 0 {
		t.Fatalf("SSH holds %+v, want nothing", got)
	}
	if got := w.navMachines(navHerdr, ""); len(got) != 1 || got[0].name != "Ubuntu core" {
		t.Fatalf("HERDR holds %+v, want the core", got)
	}
}
