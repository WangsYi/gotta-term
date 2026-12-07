package workspace

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/hc"
	"gotta/internal/i18n"
)

// stubDeploy answers the far side's questions — has it an hc, which
// processor it runs, and did the install land — without a WSL or an ssh
// to ask.
func stubDeploy(t *testing.T, hasHC bool, installErr error) {
	t.Helper()
	oldHas, oldInstall, oldBin, oldVer, oldArch := hcRemoteHasHC, hcDeployLinux, hcBundledLinux, hcRemoteVer, hcRemoteArch
	t.Cleanup(func() {
		hcRemoteHasHC, hcDeployLinux, hcBundledLinux, hcRemoteVer, hcRemoteArch = oldHas, oldInstall, oldBin, oldVer, oldArch
	})
	hcRemoteHasHC = func(context.Context, hc.Hop) bool { return hasHC }
	hcDeployLinux = func(context.Context, hc.Hop, string) error { return installErr }
	hcBundledLinux = func(arch string) string {
		if arch == "arm64" {
			return "/bundled/linux-aarch64"
		}
		return "/bundled/linux-x86_64"
	}
	hcRemoteArch = func(context.Context, hc.Hop) string { return "amd64" }
	// A machine with an hc answers with a version; the app carries the
	// bundled one, which stubBundled decides.
	hcRemoteVer = func(context.Context, hc.Hop) string {
		if hasHC {
			return "0.1.99"
		}
		return ""
	}
}

// A hop whose far machine has no hc gets the install guide, with the
// bundled core one button away.
func TestHCDeployOfferWhenTheFarSideHasNoHC(t *testing.T) {
	w, _, _, _ := newHCCore(t)
	stubDeploy(t, false, nil)

	conn := HCConn{Name: "archlinux", Wsl: "archlinux"}
	w.hcDeployOffer(conn, errors.New("hc: hello: EOF"))
	for i := 0; i < 200 && w.deployAsk == nil; i++ {
		time.Sleep(5 * time.Millisecond)
		w.drainWork()
	}
	if w.deployAsk == nil {
		t.Fatal("the guide did not open")
	}
	for i := 0; i < 200 && w.deployAsk.busy; i++ {
		time.Sleep(5 * time.Millisecond)
		w.drainWork()
	}
	if w.deployAsk.hasHC {
		t.Fatal("the far side was said to have an hc")
	}
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1200, 760)
	tt.Frame()
	texts := strings.Join(tt.Texts(), "|")
	for _, want := range []string{"archlinux", "install.sh", i18n.T("gotta.hc.deploy_install")} {
		if !strings.Contains(texts, want) {
			t.Fatalf("the guide is missing %q: %v", want, tt.Texts())
		}
	}
}

// When the far machine does have an hc, the failure is the connection's
// own, and all there is to do is try again.
func TestHCDeployOfferWhenTheErrorIsElsewhere(t *testing.T) {
	w, _, _, _ := newHCCore(t)
	stubDeploy(t, true, nil)

	w.hcDeployOffer(HCConn{Name: "box", Via: "me@box"}, errors.New("ssh: connection refused"))
	for i := 0; i < 200 && w.deployAsk == nil; i++ {
		time.Sleep(5 * time.Millisecond)
		w.drainWork()
	}
	for i := 0; i < 200 && (w.deployAsk == nil || w.deployAsk.busy); i++ {
		time.Sleep(5 * time.Millisecond)
		w.drainWork()
	}
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1200, 760)
	tt.Frame()
	texts := strings.Join(tt.Texts(), "|")
	if !strings.Contains(texts, "connection refused") {
		t.Fatalf("the real error is not shown: %v", tt.Texts())
	}
}

// The install button puts the bundled hc there and connects again: the
// fix and the retry are one action.
func TestHCDeployInstallRetries(t *testing.T) {
	w, _, _, _ := newHCCore(t)
	w.Tabs = w.Tabs[:0]
	w.Active = -1
	stubDeploy(t, false, nil)

	dialed := make(chan hc.Options, 1)
	old := hcDial
	t.Cleanup(func() { hcDial = old })
	hcDial = func(ctx context.Context, opts hc.Options) (*hc.Conn, hcSource, error) {
		dialed <- opts
		return nil, &fakeHC{terms: hcTerms()}, nil
	}

	conn := HCConn{Name: "archlinux", Wsl: "archlinux"}
	w.hcDeployOffer(conn, errors.New("hc: hello: EOF"))
	for i := 0; i < 200 && (w.deployAsk == nil || w.deployAsk.busy); i++ {
		time.Sleep(5 * time.Millisecond)
		w.drainWork()
	}
	w.hcDeployInstall(w.deployAsk)
	for i := 0; i < 200 && w.deployAsk != nil; i++ {
		time.Sleep(5 * time.Millisecond)
		w.drainWork()
	}
	if w.deployAsk != nil {
		t.Fatalf("the guide stayed open after installing: %+v", w.deployAsk)
	}
	for i := 0; i < 500; i++ {
		w.drainWork()
		select {
		case got := <-dialed:
			if got.Wsl != "archlinux" {
				t.Fatalf("retried with %+v, want the distro", got)
			}
			i = 500
		default:
			time.Sleep(5 * time.Millisecond)
			continue
		}
		break
	}
}

// An arm64 machine gets the arm64 core: the x86_64 build cannot run
// there, and the installer carries both.
func TestHCDeployPicksTheCoreForTheFarArch(t *testing.T) {
	w, _, _, _ := newHCCore(t)
	w.Tabs = w.Tabs[:0]
	w.Active = -1
	stubDeploy(t, false, nil)
	hcRemoteArch = func(context.Context, hc.Hop) string { return "arm64" }

	var installed string
	hcDeployLinux = func(_ context.Context, _ hc.Hop, bin string) error {
		installed = bin
		return nil
	}
	oldDial := hcDial
	t.Cleanup(func() { hcDial = oldDial })
	hcDial = func(ctx context.Context, opts hc.Options) (*hc.Conn, hcSource, error) {
		return nil, &fakeHC{terms: hcTerms()}, nil
	}

	w.hcDeployOffer(HCConn{Name: "pi", Via: "me@pi"}, errors.New("hc: hello: EOF"))
	for i := 0; i < 200 && (w.deployAsk == nil || w.deployAsk.busy); i++ {
		time.Sleep(5 * time.Millisecond)
		w.drainWork()
	}
	if w.deployAsk == nil {
		t.Fatal("the guide did not open")
	}
	if w.deployAsk.arch != "arm64" {
		t.Fatalf("arch = %q, want the far machine's", w.deployAsk.arch)
	}
	w.hcDeployInstall(w.deployAsk)
	for i := 0; i < 300 && w.deployAsk != nil; i++ {
		time.Sleep(5 * time.Millisecond)
		w.drainWork()
	}
	if installed != "/bundled/linux-aarch64" {
		t.Fatalf("installed %q, want the arm64 core", installed)
	}
}

// A failed install says why and keeps the guide open: the next try is
// the same button.
func TestHCDeployInstallFailure(t *testing.T) {
	w, _, _, _ := newHCCore(t)
	stubDeploy(t, false, errors.New("no space left on device"))

	w.hcDeployOffer(HCConn{Name: "archlinux", Wsl: "archlinux"}, errors.New("hc: hello: EOF"))
	for i := 0; i < 200 && (w.deployAsk == nil || w.deployAsk.busy); i++ {
		time.Sleep(5 * time.Millisecond)
		w.drainWork()
	}
	w.hcDeployInstall(w.deployAsk)
	for i := 0; i < 200 && (w.deployAsk == nil || w.deployAsk.busy); i++ {
		time.Sleep(5 * time.Millisecond)
		w.drainWork()
	}
	if w.deployAsk == nil || w.deployAsk.bad == "" {
		t.Fatalf("the failure was not reported: %+v", w.deployAsk)
	}
	if !strings.Contains(w.deployAsk.bad, "no space") {
		t.Fatalf("bad = %q", w.deployAsk.bad)
	}
}

// A hop's failed dial opens the guide — that is where the question
// lives — while a local core's failure does not.
func TestHCDialFailureOnHopOpensTheGuide(t *testing.T) {
	w, _, _, _ := newHCCore(t)
	w.Tabs = w.Tabs[:0]
	w.Active = -1
	stubDeploy(t, false, nil)
	old := hcDial
	t.Cleanup(func() { hcDial = old })
	hcDial = func(ctx context.Context, opts hc.Options) (*hc.Conn, hcSource, error) {
		return nil, nil, errors.New("hc: hello: EOF")
	}

	w.hcOpen(hc.Options{Wsl: "archlinux"}, "archlinux")
	for i := 0; i < 200 && (w.deployAsk == nil || w.deployAsk.busy); i++ {
		time.Sleep(5 * time.Millisecond)
		w.drainWork()
	}
	if w.deployAsk == nil {
		t.Fatal("a hop's failure did not open the guide")
	}
	w.deployAsk = nil

	// A local failure is just the tab's error line.
	w.hcOpen(hc.Options{}, "")
	for i := 0; i < 200; i++ {
		time.Sleep(5 * time.Millisecond)
		w.drainWork()
	}
	if w.deployAsk != nil {
		t.Fatal("a local failure opened the far-machine guide")
	}
}

// A pane attaches through the hop its connection used: the far core's
// terminal has no address on this machine, and a pane that ran here
// would exit the moment it started.
func TestHCAttachProcFollowsTheHop(t *testing.T) {
	// This machine: the local hc.
	bin, args := hcAttachProc(hc.Options{}, "t7")
	if len(args) != 5 || args[1] != "attach" || args[2] != "t7" {
		t.Fatalf("local = %v", args)
	}
	if bin == "" {
		t.Fatal("no local hc")
	}
	// A WSL distro: same hop as the connection.
	bin, args = hcAttachProc(hc.Options{Wsl: "archlinux"}, "t7")
	if bin != "wsl.exe" || args[2] != "archlinux" {
		t.Fatalf("wsl = %v %v", bin, args)
	}
	if line := args[len(args)-1]; !strings.Contains(line, "exec hc attach t7") {
		t.Fatalf("wsl line = %q", line)
	}
	// An ssh target, the same way.
	bin, args = hcAttachProc(hc.Options{Via: "me@box"}, "t7")
	if bin != hc.SSHBin() || args[1] != "-tt" || args[2] != "me@box" {
		t.Fatalf("ssh = %v %v: attach needs a tty on the far side", bin, args)
	}
	if got, want := args[len(args)-1], hc.SSHShCommand(hc.FarHCLine([]string{"attach", "t7", "--history", "200"})); got != want {
		t.Fatalf("ssh line = %q, want %q", got, want)
	}
	// Session propagates on local, WSL, and SSH attach/read commands.
	_, args = hcAttachProc(hc.Options{Via: "me@box", Session: "my work"}, "t7")
	if got, want := args[len(args)-1], hc.SSHShCommand(hc.FarHCLine([]string{"attach", "t7", "--history", "200", "--session", "my work"})); got != want {
		t.Fatalf("ssh session line = %q, want %q", got, want)
	}
	_, args = hcReadProc(hc.Options{Wsl: "archlinux", Session: "dev"}, "t7")
	if got := args[len(args)-1]; !strings.Contains(got, "exec hc read t7 --session dev") {
		t.Fatalf("wsl read session = %q", got)
	}
}

// A connection that failed once leaves nothing behind — no tab, and no
// machine in the sidebar saying "connecting" forever. After the machine
// got its hc, opening it again dials — the one source — instead of
// answering with the old error.
func TestReopeningAFailedConnectionDialsAgain(t *testing.T) {
	w, _, _, _ := newHCCore(t)
	w.Tabs = w.Tabs[:0]
	w.Active = -1
	stubBundled(t, "", "")
	stubDeploy(t, false, nil)

	old := hcDial
	t.Cleanup(func() { hcDial = old })
	calls := 0
	hcDial = func(ctx context.Context, opts hc.Options) (*hc.Conn, hcSource, error) {
		calls++
		if calls == 1 {
			return nil, nil, errors.New("ssh: connection refused")
		}
		return nil, &fakeHC{terms: hcTerms()}, nil
	}

	w.hcOpen(hc.Options{Via: "me@box"}, "box")
	for i := 0; i < 200 && calls < 1; i++ {
		w.drainWork()
		time.Sleep(5 * time.Millisecond)
	}
	w.drainWork()
	if len(w.Tabs) != 0 {
		t.Fatalf("%d tabs after a failed dial: a machine has no tab of its own to fail in", len(w.Tabs))
	}
	if src := w.srcs.get("me@box"); src != nil {
		t.Fatalf("the machine that never answered is still listed: %v", src.Key())
	}

	// The machine answers now: the same source comes up, and the strip
	// lands in its space.
	w.hcOpen(hc.Options{Via: "me@box"}, "box")
	for i := 0; i < 300 && calls < 2; i++ {
		w.drainWork()
		time.Sleep(5 * time.Millisecond)
	}
	w.drainWork()
	if calls != 2 {
		t.Fatalf("dialed %d times, want 2", calls)
	}
	src, ok := w.srcs.get("me@box").(*herdrSource)
	if !ok {
		t.Fatal("the machine did not come back")
	}
	if src.Status() != SourceOnline {
		t.Fatalf("the machine is %d, want online", src.Status())
	}
	if got := w.curSpace().Source; got != "" {
		t.Fatalf("Workspace-First space must not lock to machine: %q", got)
	}
	if !w.hasPaneForSource("me@box") {
		t.Fatal("live terminals on me@box were not adopted into active workspace")
	}
}
