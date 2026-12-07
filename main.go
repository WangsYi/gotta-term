package main

import (
	_ "embed"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	_ "github.com/egoist/mygo/locales/zh-Hans" // MyGo's own menus/dialogs in Chinese
	"github.com/egoist/mygo/ui"

	"gotta/internal/config"
	"gotta/internal/fonts"
	"gotta/internal/hc"
	"gotta/internal/herdr"
	"gotta/internal/i18n"
	"gotta/internal/session"
	"gotta/internal/settings"
	"gotta/internal/termview"
	"gotta/internal/theme"
	"gotta/internal/updater"
	"gotta/internal/vfs"
	"gotta/internal/workspace"
)

//go:embed mygo.json
var embeddedMygoJSON []byte

var updatingExit atomic.Bool

func initRuntimeVersion() {
	if v := strings.TrimSpace(mygo.App.Version()); v != "" {
		config.SetRuntimeVersion(v)
		return
	}
	var meta struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(embeddedMygoJSON, &meta) == nil && strings.TrimSpace(meta.Version) != "" {
		config.SetRuntimeVersion(meta.Version)
	}
}

// terminalPane is the pane factory: a plain-terminal session with its
// shell ("" = default) started in dir — bare, matching the SSH panes.
func terminalPane(sh, dir string) (workspace.PaneContent, error) {
	sess, err := session.NewBare(120, 32, sh, dir)
	if err != nil {
		return nil, err
	}
	// A WSL pane's pasted files land in the distro's /tmp — written
	// through //wsl.localhost, shown to programs as /tmp.
	if d, ok := strings.CutPrefix(sh, "wsl:"); ok {
		sess.PasteDest = &session.PasteDest{
			FS:   vfs.Posix,
			Dir:  "//wsl.localhost/" + d + "/tmp",
			Show: "/tmp",
		}
	}
	return termview.NewOn(sess, theme.Dark)
}

// wins lists every open window's workspace, the first (main) window
// first: the state file restores one window, so saving reads them all.
var wins []*workspace.Workspace

// Window sizes used for every window the app opens.
const (
	winW, winH = 1280, 780
)

// newWindow opens a window on its own workspace (restored state, or one
// tab), with the tab bar as title bar and native window buttons.
func newWindow(w *workspace.Workspace) { openWindow(w, 0, 0) }

// openWindow opens a window on its workspace. A tab dragged out of
// another window is let go at (sx, sy) in screen pixels and its window
// lands there, the strip under the pointer, as Windows Terminal's does;
// (0, 0) means no point — the window goes where the OS puts it.
func openWindow(w *workspace.Workspace, sx, sy int32) {
	x, y := 0, 0
	if sx != 0 || sy != 0 {
		x, y = workspace.DropWindowPos(sx, sy, winW, winH)
	}
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:          "Gotta",
		Width:          winW,
		Height:         winH,
		X:              x,
		Y:              y,
		TitleBarStyle:  mygo.TitleBarHidden,
		TitleBarHeight: workspace.ScaledTitleBarHeight(settings.Current().Values().UIZoom),
		Content:        ui.View(func(c *ui.Context) { w.View(c) }),
	})
	applyWindowSettings(win)
	settings.Current().Subscribe(func(settings.Values) { applyWindowSettings(win) })
	w.Win = win
	wins = append(wins, w)
	win.OnClose(func(e *mygo.CloseEvent) {
		if updatingExit.Load() {
			return
		}
		if w.AskQuit() {
			e.PreventDefault()
			w.RequestCloseWindow()
		}
	})
	w.OnLastTabClosed = win.Close
	// A tab torn out of the strip — dragged out of the window, or
	// "Move to new window" — gets a full window of its own: tab strip,
	// explorer, palette, shortcuts, all of it, since it is a Workspace.
	w.OnTearOff = func(t *workspace.Tab, sx, sy int32) {
		nw := workspace.NewBare(terminalPane)
		nw.Adopt(t)
		openWindow(nw, sx, sy)
	}
	// A tab dragged from this window and released over another of ours
	// moves into that window's strip (and brings it up), Windows Terminal
	// style; anywhere else it tears out into a window of its own.
	w.OnDropTab = func(t *workspace.Tab, sx, sy int32) bool {
		other := windowAtPoint(w, sx, sy)
		if other == nil {
			return false
		}
		other.Adopt(t)
		other.Win.Focus()
		return true
	}
	w.OnNewWindow = func() {
		nw, err := workspace.New(terminalPane, "")
		if err != nil {
			return
		}
		newWindow(nw)
	}
	win.OnClosed(func() {
		// The state file is what the next launch restores, and this
		// window's own machines, spaces and current space are part of
		// it. Save while it is still tracked: a single-window app has
		// no other window to supply them, and a file without them
		// restores tabs that can never attach.
		_ = workspace.SaveWindows(closedTabs, wins)
		// Its tabs then join the closed list: the window leaves wins
		// below, and a later window's close must still carry them.
		closedTabs = append(closedTabs, workspace.PackTabs(w)...)
		untrackWindow(w)
		for _, t := range w.Tabs {
			for _, l := range t.Leaves() {
				l.Leaf.Close()
			}
		}
		// The terminals on a machine are not this window's to end: the
		// core keeps them, and the next launch finds them again. Only
		// the connections go with the window.
		w.CloseSources()
		log.Printf("window closed: %d tabs left, %d windows", len(w.Tabs), len(wins))
	})
}

// closedTabs are the tabs of windows that closed during this run: the
// state file carries them beside the open windows' tabs, so closing two
// windows one after another does not lose the first one's tabs.
var closedTabs []workspace.TabState

// untrackWindow drops a closed window from the save list.
func untrackWindow(w *workspace.Workspace) {
	for i, x := range wins {
		if x == w {
			wins = append(wins[:i], wins[i+1:]...)
			return
		}
	}
}

// windowAtPoint finds which of the app's windows a tab released at
// (sx, sy) was dropped on: the front-most of ours whose frame holds the
// point, never the one it came from. Windows Terminal's cross-window tab
// move rests on this — a release anywhere over another window counts,
// its tab strip or its terminal alike.
func windowAtPoint(src *workspace.Workspace, sx, sy int32) *workspace.Workspace {
	for _, h := range workspace.WindowsTopDown() {
		for _, w := range wins {
			if w == src || w.Win == nil || w.Win.NativeHandle() != h {
				continue
			}
			x, y, ww, hh, ok := workspace.WindowRectOf(h)
			if !ok {
				continue
			}
			if sx >= x && sx < x+ww && sy >= y && sy < y+hh {
				return w
			}
		}
	}
	return nil
}

func main() {
	// A herdr client pane's process is this binary in bridge mode: it
	// streams one herdr-core terminal into its stdout and carries the
	// keyboard back. It must run before any UI setup — no window, no
	// settings, no pty of its own.
	if len(os.Args) > 1 && os.Args[1] == "--hc-bridge" {
		os.Exit(hc.RunBridgeCLI(os.Args[2:]))
	}
	// A herdr pane's process is this binary in bridge mode: it carries
	// one remote terminal's frames into its stdout and the keyboard
	// back. It must run before any UI setup — no window, no settings.
	if len(os.Args) > 1 && os.Args[1] == "--herdr-bridge" {
		os.Exit(herdr.RunBridgeCLI(os.Args[2:]))
	}
	// --herdr-info prints what the client sees on a host (binary,
	// version, snapshot), for an endpoint that will not render.
	if len(os.Args) > 1 && os.Args[1] == "--herdr-info" {
		os.Exit(herdr.RunInfoCLI(os.Args[2:]))
	}
	if hc.RelaunchCleanViaShell() {
		os.Exit(0)
	}
	initRuntimeVersion()
	go updater.CleanupLeftovers()
	go hc.CleanupManagedLeftovers()
	fonts.Register()
	fonts.Warm()         // list the system's fonts off the UI thread for the picker
	theme.WarmPreviews() // build the settings theme cards' thumbnails early
	if dir, err := config.Dir(); err == nil {
		settings.Current().Init(dir)
		theme.LoadCustom(dir)
		watchForCrashes(dir)
		logToFile(dir)
	}
	applyHCSettings := func(v settings.Values) {
		hc.SetConfig(hc.Config{Mode: v.HerdrCoreMode, CustomPath: v.HerdrCorePath})
	}
	applyHCSettings(settings.Current().Values())
	hc.DefaultManager().SetOnInstalled(func(string, string) {
		settings.Current().Set(func(v *settings.Values) { v.HerdrCoreMode = hc.ModeManaged })
		applyHCSettings(settings.Current().Values())
	})
	upd := updater.Default()
	upd.SetSkippedHooks(
		func() string { return settings.Current().Values().SkippedUpdateVersion },
		func(ver string) {
			settings.Current().Set(func(v *settings.Values) { v.SkippedUpdateVersion = ver })
		},
	)
	upd.SetOnBeforeRestart(func(portableRelaunch bool) {
		updatingExit.Store(true)
		mygo.RunOnMain(func() {
			_ = workspace.SaveWindows(closedTabs, wins)
		})
		if portableRelaunch {
			mygo.App.Relaunch()
			return
		}
		mygo.App.Quit()
	})
	var autoCheck atomic.Bool
	autoCheck.Store(settings.Current().Values().AutoCheckUpdates)
	fonts.SetTextScale(settings.Current().Values().UITextScale)
	mygo.App.SetLanguages("en", "zh-Hans") // so SetLocale can pick zh-Hans
	i18n.Set(settings.Current().Values().Language)
	settings.Current().Subscribe(func(v settings.Values) {
		i18n.Set(v.Language)
		fonts.SetTextScale(v.UITextScale)
		hc.SetConfig(hc.Config{Mode: v.HerdrCoreMode, CustomPath: v.HerdrCorePath})
		if autoCheck.Swap(v.AutoCheckUpdates) != v.AutoCheckUpdates && os.Getenv("GOTTA_NO_AUTO_UPDATE") == "" {
			if v.AutoCheckUpdates {
				upd.StartBackground(8*time.Second, 12*time.Hour)
			} else {
				upd.StopBackground()
			}
		}
	})
	ws, err := workspace.New(terminalPane, "")
	if err != nil {
		log.Fatal(err)
	}
	if settings.Current().Values().RestoreSession {
		if saved := workspace.Load(); saved != nil {
			ws.Apply(saved)
		}
	}
	sceneInit(ws)
	mygo.App.WhenReady(func() {
		newWindow(ws)
		runScenes(ws)
		if autoCheck.Load() && os.Getenv("GOTTA_NO_AUTO_UPDATE") == "" {
			upd.StartBackground(8*time.Second, 12*time.Hour)
		}
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

// watchForCrashes keeps evidence of a crash. gotta is started from
// Explorer, where a panic's message goes nowhere: a window that closes
// on its own leaves no trace to read. Every unhandled panic and fatal
// runtime error — from any goroutine — is copied to crash.log beside
// the settings, so the next report can carry a stack instead of a
// description of what the window did.
func watchForCrashes(dir string) {
	// Append, never truncate: a crash that happens twice is two facts,
	// and the launch after a crash must not erase the evidence of it.
	f, err := os.OpenFile(filepath.Join(dir, "crash.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	_ = debug.SetCrashOutput(f, debug.CrashOptions{})
	_ = f.Close() // the runtime keeps its own descriptor
}

// logToFile keeps log.Fatal's last words. gotta is started from
// Explorer, where a fatal error's stderr goes nowhere: a launch that
// dies leaves no trace, and "it just closed" is all a report can say.
func logToFile(dir string) {
	f, err := os.OpenFile(filepath.Join(dir, "gotta.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	log.SetOutput(f)
	log.SetFlags(log.LstdFlags)
}

// applyWindowSettings pushes the opacity/blur settings to the window
// (Warp's appearance.window.override_opacity / override_blur).
func applyWindowSettings(win *mygo.Window) {
	v := settings.Current().Values()
	if v.WindowOpacity > 0 {
		win.SetOpacity(float64(v.WindowOpacity) / 100)
	}
	if v.WindowBlur > 0 {
		win.SetVibrancy(mygo.VibrancyAcrylic)
	} else {
		win.SetVibrancy(mygo.VibrancyNone)
	}
}
