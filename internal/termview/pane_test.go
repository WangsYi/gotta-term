package termview

import (
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/history"
	"gotta/internal/i18n"
	"gotta/internal/session"
	"gotta/internal/theme"
)

func artifacts(t *testing.T) string {
	d := filepath.Join(warpDir(t), "test-artifacts", "m1")
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	return d
}

func warpDir(t *testing.T) string {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	// internal/termview → repo root
	return filepath.Dir(filepath.Dir(wd))
}

func shot(t *testing.T, tt *ui.Tester, name string) {
	img := tt.Image()
	if img == nil {
		return
	}
	p := filepath.Join(artifacts(t), name)
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	png.Encode(f, img)
	t.Logf("saved %s", p)
}

func newPaneTester(t *testing.T) (*Pane, *ui.Tester) {
	return newPaneTesterShell(t, "powershell")
}

// newPaneTesterShell starts the pane on a chosen shell; "" uses the real
// default resolution (pwsh + real profile).
func newPaneTesterShell(t *testing.T, sh string) (*Pane, *ui.Tester) {
	fonts.Register()
	// powershell.exe (in-box) avoids intermittent CreateProcess stalls on the
	// Store-app pwsh launcher while it updates.
	t.Setenv("GOTTA_SHELL", sh)
	sess, err := session.New(120, 32)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sess.Close)
	p, err := NewOn(sess, theme.Dark)
	if err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) { p.View(c) }, 1100, 720)
	return p, tt
}

func waitFor(t *testing.T, tt *ui.Tester, cond func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if cond() {
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	tt.Frame()
	if !cond() {
		t.Fatalf("timed out waiting for %s", what)
	}
}

func waitPrompt(t *testing.T, p *Pane, tt *ui.Tester) {
	waitFor(t, tt, func() bool {
		return p.Sess.Running() == nil && p.Sess.CWD() != ""
	}, "first prompt")
}

func runCmd(t *testing.T, p *Pane, tt *ui.Tester, cmd string) *session.Block {
	before := len(p.Sess.Blocks())
	p.Sess.Submit(cmd)
	waitFor(t, tt, func() bool {
		bs := p.Sess.Blocks()
		return len(bs) > before && !bs[len(bs)-1].Running()
	}, "done: "+cmd)
	b := p.Sess.Blocks()[len(p.Sess.Blocks())-1]
	b.Settle()
	tt.Frame()
	return b
}

func TestBlocks(t *testing.T) {
	p, tt := newPaneTester(t)
	waitPrompt(t, p, tt)

	echo := runCmd(t, p, tt, "echo hello-warp")
	if !strings.Contains(echo.Output(), "hello-warp") {
		t.Fatalf("block output missing: %q", echo.Output())
	}
	fail := runCmd(t, p, tt, "cmd /c exit 3")
	if fail.ExitCode() != 3 {
		t.Fatalf("exit %d, want 3", fail.ExitCode())
	}
	big := runCmd(t, p, tt, "1..500")
	if !strings.Contains(big.Output(), "500") {
		t.Fatal("big output missing last line")
	}
	tt.Frame()
	shot(t, tt, "blocks.png")
}

func TestTypeAndSubmit(t *testing.T) {
	p, tt := newPaneTester(t)
	waitPrompt(t, p, tt)
	tt.Click(i18n.T("gotta.input.label"))
	tt.Type("echo typed-ok")
	tt.Key(0, ui.KeyEnter)
	waitFor(t, tt, func() bool {
		bs := p.Sess.Blocks()
		return len(bs) > 0 && !bs[len(bs)-1].Running()
	}, "typed command")
	b := p.Sess.Blocks()[0]
	if b.Command != "echo typed-ok" || !strings.Contains(b.Output(), "typed-ok") {
		t.Fatalf("block %+v", b.Command)
	}
}

func TestHistoryMenu(t *testing.T) {
	p, tt := newPaneTester(t)
	waitPrompt(t, p, tt)
	runCmd(t, p, tt, "echo hist-one")
	runCmd(t, p, tt, "echo hist-two")
	// History menu opens on Up at empty input.
	tt.Click(i18n.T("gotta.input.label"))
	tt.Key(0, ui.KeyUp)
	tt.Frame()
	if !tt.HasText("echo hist-two") {
		t.Fatalf("history menu did not open: %v", tt.Texts())
	}
	shot(t, tt, "history.png")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if got := p.ed.Buffer.String(); got != "echo hist-two" {
		t.Fatalf("history pick: %q", got)
	}
}

func TestAutosuggest(t *testing.T) {
	p, tt := newPaneTester(t)
	waitPrompt(t, p, tt)
	runCmd(t, p, tt, "echo suggestion-works")
	tt.Click(i18n.T("gotta.input.label"))
	tt.Type("echo suggestion")
	tt.Frame()
	if !tt.HasText("-works") {
		t.Fatalf("no ghost text: %v", tt.Texts())
	}
	shot(t, tt, "autosuggest.png")
	tt.Key(0, ui.KeyRight)
	if got := p.ed.Buffer.String(); got != "echo suggestion-works" {
		t.Fatalf("accepted %q", got)
	}
}

func sameDir(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if strings.EqualFold(filepath.Clean(a), filepath.Clean(b)) {
		return true
	}
	ai, errA := os.Stat(a)
	bi, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(ai, bi)
}

func TestCompletionMenu(t *testing.T) {
	p, tt := newPaneTester(t)
	waitPrompt(t, p, tt)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "completable-file.txt"), nil, 0o644)
	os.WriteFile(filepath.Join(dir, "completable-other.md"), nil, 0o644)
	runCmd(t, p, tt, "cd '"+dir+"'")
	waitFor(t, tt, func() bool {
		return sameDir(p.Sess.CWD(), dir)
	}, "cwd changed")
	tt.Click(i18n.T("gotta.input.label"))
	tt.Type("cat complet")
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if !tt.HasText("completable-file.txt") {
		t.Fatalf("completion menu: %v", tt.Texts())
	}
	shot(t, tt, "completion.png")
	tt.Key(0, ui.KeyEnter)
	if got := p.ed.Buffer.String(); !strings.Contains(got, "completable-file.txt") {
		t.Fatalf("completion applied: %q", got)
	}
	// Single match inserts directly.
	p.ed.Buffer.Set("cat completable-f")
	tt.Key(0, ui.KeyTab)
	if got := p.ed.Buffer.String(); !strings.Contains(got, "completable-file.txt") {
		t.Fatalf("direct completion: %q", got)
	}
}

// TestCompletionEnter: the menu that opens while typing has no pick —
// Enter submits the typed text. Only an item the user picked (Down,
// Tab) applies on Enter.
func TestCompletionEnter(t *testing.T) {
	p, tt := newPaneTester(t)
	waitPrompt(t, p, tt)
	dir := t.TempDir()
	for _, name := range []string{"poke-one.txt", "poke-two.txt", "beta-one.txt", "beta-two.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runCmd(t, p, tt, "cd '"+dir+"'")
	waitFor(t, tt, func() bool {
		return sameDir(p.Sess.CWD(), dir)
	}, "cwd changed")
	tt.Click(i18n.T("gotta.input.label"))
	tt.Type("cat poke")
	waitFor(t, tt, func() bool { return p.complOpen }, "completion menu")
	if p.complIdx != -1 {
		t.Fatalf("typed-open menu picked item %d unprompted", p.complIdx)
	}
	tt.Key(0, ui.KeyEnter)
	waitFor(t, tt, func() bool {
		bs := p.Sess.Blocks()
		return len(bs) > 0 && !bs[len(bs)-1].Running()
	}, "typed command")
	b := p.Sess.Blocks()[len(p.Sess.Blocks())-1]
	if b.Command != "cat poke" {
		t.Fatalf("Enter ran %q, not the typed text", b.Command)
	}
	// Picked: Down selects the first item, Enter applies it.
	tt.Click(i18n.T("gotta.input.label"))
	tt.Type("cat beta")
	waitFor(t, tt, func() bool { return p.complOpen }, "menu again")
	tt.Key(0, ui.KeyDown)
	if p.complIdx != 0 {
		t.Fatalf("Down picked %d, want 0", p.complIdx)
	}
	tt.Key(0, ui.KeyEnter)
	if got := p.ed.Buffer.String(); !strings.HasPrefix(got, "cat beta-") || got == "cat beta" {
		t.Fatalf("picked completion not applied: %q", got)
	}
}

func TestCtrlR(t *testing.T) {
	p, tt := newPaneTester(t)
	waitPrompt(t, p, tt)
	runCmd(t, p, tt, "echo searchable-cmd")
	tt.Click(i18n.T("gotta.input.label"))
	tt.Key(ui.Ctrl, ui.KeyR)
	tt.Frame()
	if !p.searchOpen {
		t.Fatal("search did not open")
	}
	tt.Type("searchable")
	tt.Frame()
	if !tt.HasText("echo searchable-cmd") {
		t.Fatalf("search results: %v", tt.Texts())
	}
	shot(t, tt, "search.png")
}

func TestBlockSelection(t *testing.T) {
	p, tt := newPaneTester(t)
	waitPrompt(t, p, tt)
	runCmd(t, p, tt, "echo select-me")
	tt.Frame()
	// Click the command line of the block.
	if err := tt.Click("echo select-me"); err != nil {
		t.Fatalf("click block: %v", err)
	}
	if p.sel == nil {
		t.Fatal("no block selected")
	}
	shot(t, tt, "selected.png")
	if err := tt.Click("Copy output"); err == nil {
		// menu item clicked if the menu opened; also test clipboard via key
	}
	if tt.Clipboard() == "" {
		// copy via context menu may have run already; else force
	}
}

func TestInteractiveInput(t *testing.T) {
	p, tt := newPaneTester(t)
	waitPrompt(t, p, tt)
	p.Sess.Submit("$n = Read-Host name; echo \"hello $n\"")
	waitFor(t, tt, func() bool {
		bs := p.Sess.Blocks()
		return len(bs) > 0 && strings.Contains(bs[len(bs)-1].Output(), "name")
	}, "Read-Host prompt")
	p.Sess.SendInput([]byte("warp\r"))
	waitFor(t, tt, func() bool {
		bs := p.Sess.Blocks()
		return !bs[len(bs)-1].Running()
	}, "Read-Host done")
	b := p.Sess.Blocks()[len(p.Sess.Blocks())-1]
	if !strings.Contains(b.Output(), "hello warp") {
		t.Fatalf("output %q", b.Output())
	}
	shot(t, tt, "interactive.png")
}

func TestInterrupt(t *testing.T) {
	p, tt := newPaneTester(t)
	waitPrompt(t, p, tt)
	p.Sess.Submit("ping -n 100 127.0.0.1")
	waitFor(t, tt, func() bool {
		bs := p.Sess.Blocks()
		return len(bs) > 0 && strings.Contains(bs[len(bs)-1].Output(), "127.0.0.1")
	}, "ping started")
	start := time.Now()
	if err := p.Sess.Interrupt(); err != nil {
		t.Fatalf("interrupt: %v", err)
	}
	// pwsh swallows the control event; the second Ctrl+C escalates.
	if err := p.Sess.Interrupt(); err != nil {
		t.Fatalf("interrupt 2: %v", err)
	}
	waitFor(t, tt, func() bool {
		bs := p.Sess.Blocks()
		return !bs[len(bs)-1].Running()
	}, "ping interrupted")
	if d := time.Since(start); d > 15*time.Second {
		t.Fatalf("interrupt took %s", d)
	}
	shot(t, tt, "interrupted.png")
}

func TestAltScreen(t *testing.T) {
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "go.mod"), []byte("module altdemo\n\ngo 1.21\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	prog := `package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Print("\x1b[?1049h\x1b[2J\x1b[Halt screen demo\n")
	var b [1]byte
	_, _ = os.Stdin.Read(b[:])
	fmt.Print("\x1b[?1049l")
}
`
	if err := os.WriteFile(filepath.Join(src, "main.go"), []byte(prog), 0o644); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(t.TempDir(), "altdemo.exe")
	out, err := buildCmd(src, exe)
	if err != nil {
		t.Fatalf("build altdemo: %v\n%s", err, out)
	}
	p, tt := newPaneTester(t)
	waitPrompt(t, p, tt)
	p.Sess.Submit(exe)
	waitFor(t, tt, func() bool { return p.Sess.Alt() }, "alt screen")
	tt.Frame()
	shot(t, tt, "altscreen.png")
	p.Sess.SendInput([]byte("q\r"))
	waitFor(t, tt, func() bool {
		bs := p.Sess.Blocks()
		return len(bs) > 0 && !bs[len(bs)-1].Running()
	}, "altdemo exit")
	if p.Sess.Alt() {
		t.Fatal("still alt after exit")
	}
	p.Sess.Blocks()[len(p.Sess.Blocks())-1].Settle()
	tt.Frame()
	shot(t, tt, "after-alt.png")
}

func TestExit(t *testing.T) {
	p, tt := newPaneTester(t)
	waitPrompt(t, p, tt)
	p.Sess.Submit("exit")
	waitFor(t, tt, func() bool { return p.Sess.Exited() }, "exit")
	tt.Frame()
	if !tt.HasText(i18n.T("terminal.banner.shell_exited")) {
		t.Fatalf("exited state: %v", tt.Texts())
	}
	shot(t, tt, "exited.png")
}

func buildCmd(dir, exe string) ([]byte, error) {
	return buildGo(dir, exe)
}

func TestAutosuggestCJK(t *testing.T) {
	p, tt := newPaneTester(t)
	waitPrompt(t, p, tt)
	p.Hist.Add(historyEntry("echo 中文字符"))
	tt.Click(i18n.T("gotta.input.label"))
	tt.Type("echo 中文")
	tt.Frame()
	if !tt.HasText("字符") {
		t.Fatalf("no ghost text for CJK: %v", tt.Texts())
	}
	shot(t, tt, "autosuggest-cjk.png")
	tt.Key(0, ui.KeyRight)
	if got := p.ed.Buffer.String(); got != "echo 中文字符" {
		t.Fatalf("accepted %q", got)
	}
}

func historyEntry(cmd string) history.Entry {
	return history.Entry{Command: cmd, Time: time.Now()}
}

// TestRealShell exercises the real default shell — pwsh with the user's
// real profile — submitting commands fast enough to hit the async
// committed-line repaint race, asserting exact output, exit codes and
// display heights, and that the shared PSReadLine history file gets clean
// commands only.
func TestRealShell(t *testing.T) {
	if _, err := exec.LookPath("pwsh"); err != nil {
		t.Skip("pwsh not installed")
	}
	histPath := pwshHistoryPath(t)
	var histBefore []byte
	if histPath != "" {
		histBefore, _ = os.ReadFile(histPath)
	}
	p, tt := newPaneTesterShell(t, "")
	waitPrompt(t, p, tt)

	echos := []string{"r1", "r2", "r3", "r4", "r5", "r6", "r7", "r8",
		"r9", "r10", "r11", "r12", "r13", "r14", "r15", "r16"}
	for _, r := range echos {
		b := runCmd(t, p, tt, "echo "+r)
		if b.ExitCode() != 0 {
			t.Fatalf("echo %s: exit %d", r, b.ExitCode())
		}
		if out := strings.TrimSpace(b.Output()); out != r {
			t.Fatalf("echo %s: output %q", r, out)
		}
		if b.DisplayRows() != 1 {
			t.Fatalf("echo %s: %d rows, want 1", r, b.DisplayRows())
		}
	}
	fail := runCmd(t, p, tt, "cmd /c exit 3")
	if fail.ExitCode() != 3 || strings.TrimSpace(fail.Output()) != "" {
		t.Fatalf("exit3: code=%d out=%q", fail.ExitCode(), fail.Output())
	}
	if fail.DisplayRows() != 0 {
		t.Fatalf("exit3: %d rows, want 0", fail.DisplayRows())
	}
	markerDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(markerDir, "real-shell-marker.txt"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCmd(t, p, tt, "cd '"+markerDir+"'")
	dir := runCmd(t, p, tt, "dir")
	if dir.ExitCode() != 0 || !strings.Contains(dir.Output(), "real-shell-marker.txt") {
		t.Fatalf("dir: code=%d out=%q", dir.ExitCode(), dir.Output())
	}
	if histPath != "" {
		// History persists when the shell exits (or incrementally).
		p.Sess.Submit("exit")
		waitFor(t, tt, func() bool { return p.Sess.Exited() }, "shell exit")
		waitFor(t, tt, func() bool {
			histAfter, _ := os.ReadFile(histPath)
			return len(histAfter) > len(histBefore)
		}, "psreadline history")
		histAfter, _ := os.ReadFile(histPath)
		gained := string(histAfter[len(histBefore):])
		if !strings.Contains(gained, "echo r1") || !strings.Contains(gained, "echo r16") {
			t.Fatalf("history missing commands: %q", gained)
		}
		if strings.Contains(gained, "gotta") {
			t.Fatalf("history polluted: %q", gained)
		}
	}
	shot(t, tt, "realshell.png")
}

// pwshHistoryPath resolves the PSReadLine history file the session's pwsh
// shares, without launching the shell.
func pwshHistoryPath(t *testing.T) string {
	out, err := exec.Command("pwsh", "-NoProfile", "-NonInteractive", "-Command",
		`(Get-PSReadLineOption).HistorySavePath`).Output()
	if err != nil {
		t.Skipf("no PSReadLine history path: %v", err)
	}
	return strings.TrimSpace(string(out))
}

// TestForeignProfile loads a fixture profile that installs its own OSC
// 133/9;9 integration and a PSConsoleHostReadLine override, then checks
// our integration still produces clean blocks.
func TestForeignProfile(t *testing.T) {
	profile := filepath.Join(t.TempDir(), "foreign.ps1")
	fixture := `
function prompt {
    $e=[char]27; $b=[char]7
    $c = 0; if (-not $?) { $c = 1 }
    if (-not $global:__fp_first) { [Console]::Out.Write("${e}]133;D;${c}${b}") }
    $global:__fp_first = $false
    [Console]::Out.Write("${e}]9;9;" + [char]34 + (Get-Location).Path + [char]34 + "${b}")
    [Console]::Out.Write("${e}]133;A${b}")
    [Console]::Out.Write("${e}]133;B${b}")
    return "FOREIGN> "
}
function global:PSConsoleHostReadLine {
    [Console]::Out.Write([char]27 + "]133;C" + [char]7)
    [Microsoft.PowerShell.PSConsoleReadLine]::ReadLine($Host.Runspace, $ExecutionContext)
}
`
	if err := os.WriteFile(profile, []byte(fixture), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOTTA_EXTRA_PROFILE", profile)
	p, tt := newPaneTester(t)
	waitPrompt(t, p, tt)

	echo := runCmd(t, p, tt, "echo hello-warp")
	out := echo.Output()
	if !strings.Contains(out, "hello-warp") {
		t.Fatalf("block output missing: %q", out)
	}
	if strings.Contains(out, "FOREIGN") || strings.Contains(out, "]133") || strings.Contains(out, "> echo") {
		t.Fatalf("foreign prompt leaked into block: %q", out)
	}
	fail := runCmd(t, p, tt, "cmd /c exit 3")
	if fail.ExitCode() != 3 {
		t.Fatalf("exit %d, want 3", fail.ExitCode())
	}
	markerDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(markerDir, "foreign-marker.txt"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCmd(t, p, tt, "cd '"+markerDir+"'")
	dir := runCmd(t, p, tt, "dir")
	if dir.ExitCode() != 0 || !strings.Contains(dir.Output(), "foreign-marker.txt") {
		t.Fatalf("dir block wrong: exit=%d out=%q", dir.ExitCode(), dir.Output())
	}
	shot(t, tt, "foreign-profile.png")
}

// TestRenderedOutput checks what the block terminals actually paint, not
// just what the router kept: a terminal shrunk to its content height
// would scroll everything above the cursor's row away, and blank output
// rows looked right in Text() but painted nothing.
func TestRenderedOutput(t *testing.T) {
	p, tt := newPaneTester(t)
	waitPrompt(t, p, tt)
	b1 := runCmd(t, p, tt, "echo hello-warp")
	b2 := runCmd(t, p, tt, "cmd /c exit 3")
	b3 := runCmd(t, p, tt, "dir")
	_ = b1
	_ = b2
	_ = b3
	p.ScrollY(0)
	tt.Frame()
	img := tt.Image()
	if img == nil {
		t.Skip("no image")
	}
	// glyphsBelow reports whether the span below a located label paints
	// any glyph (a pixel differing much from the pane background).
	bounds := img.Bounds()
	glyphsBelow := func(label string, rows int) (ui.Rect, bool) {
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("no text %q", label)
		}
		nonbg := 0
		for y := int(r.Y+r.H) + 2; y < int(r.Y+r.H)+rows*20 && y < bounds.Dy()-20; y++ {
			for x := 20; x < bounds.Dx()-20; x++ {
				cr, cg, cb, _ := img.At(x, y).RGBA()
				if int(cr>>8)+int(cg>>8)+int(cb>>8) > 90 {
					nonbg++
				}
			}
		}
		return r, nonbg > 30
	}
	r1, glyphs1 := glyphsBelow("echo hello-warp", 1)
	_, glyphs3 := glyphsBelow("dir", 8)
	shot(t, tt, "rendered-output.png")
	if !glyphs1 {
		t.Fatal("echo block: no output row rendered (blank row)")
	}
	// cmd /c exit 3 renders no terminal: its block is exactly one output
	// row shorter than the echo block's, measured between command rows.
	r2, ok2 := tt.Find("cmd /c exit 3")
	r3, ok3 := tt.Find("dir")
	if r1.H <= 0 {
		t.Fatalf("echo command label clipped or empty: %+v", r1)
	}
	if !ok2 || r2.H <= 0 {
		t.Fatalf("cmd /c exit 3 label missing or clipped: ok=%v rect=%+v", ok2, r2)
	}
	if !ok3 || r3.H <= 0 {
		t.Fatalf("dir label missing or clipped: ok=%v rect=%+v", ok3, r3)
	}
	gap1 := r2.Y - (r1.Y + r1.H)
	gap2 := r3.Y - (r2.Y + r2.H)
	if d := gap1 - gap2; d < p.cellH*0.8 {
		t.Fatalf("exit-3 block: %.0fpx gap vs %.0fpx for echo — a phantom output row renders", gap2, gap1)
	}
	if !glyphs3 {
		t.Fatal("dir block: output rows not rendered")
	}
	shot(t, tt, "rendered-output.png")
}

// TestRenderedOutputReal runs the same rendered-pixel assertions as
// TestRenderedOutput on the real default shell (pwsh + ConPTY), where
// the cursor ends on the row below the output and shrinking used to
// push the content into scrollback — the blank-row bug.
func TestRenderedOutputReal(t *testing.T) {
	p, tt := newPaneTesterShell(t, "")
	waitPrompt(t, p, tt)
	runCmd(t, p, tt, "echo hello-warp")
	tt.Frame()
	img := tt.Image()
	if img == nil {
		t.Skip("no image")
	}
	r, ok := tt.Find("echo hello-warp")
	if !ok {
		t.Fatal("no command text")
	}
	nonbg := 0
	for y := int(r.Y+r.H) + 2; y < int(r.Y+r.H)+20 && y < img.Bounds().Dy()-20; y++ {
		for x := 20; x < img.Bounds().Dx()-20; x++ {
			cr, cg, cb, _ := img.At(x, y).RGBA()
			if int(cr>>8)+int(cg>>8)+int(cb>>8) > 90 {
				nonbg++
			}
		}
	}
	shot(t, tt, "rendered-output-real.png")
	if nonbg <= 30 {
		t.Fatalf("echo block: %d glyph pixels below the command — blank row", nonbg)
	}
}
