package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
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

	"gotta/internal/cli"
	"gotta/internal/config"
	"gotta/internal/daemon"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/session"
	"gotta/internal/settings"
	"gotta/internal/termview"
	"gotta/internal/theme"
	"gotta/internal/updater"
	"gotta/internal/vfs"
	"gotta/internal/voice"
	"gotta/internal/workspace"
)

//go:embed mygo.json
var embeddedMygoJSON []byte

var (
	updatingExit atomic.Bool
	appReady     atomic.Bool
)

func shouldEnforceSingleInstance() bool {
	return os.Getenv("GOTTA_SCENE") == "" &&
		os.Getenv("GOTTA_DEMO") == "" &&
		os.Getenv("GOTTA_ALLOW_MULTI") == ""
}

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
	maximized := sx == 0 && sy == 0
	if !maximized {
		x, y = workspace.DropWindowPos(sx, sy, winW, winH)
	}
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:          "Gotta",
		Width:          winW,
		Height:         winH,
		X:              x,
		Y:              y,
		Maximized:      maximized,
		TitleBarStyle:  mygo.TitleBarHidden,
		TitleBarHeight: workspace.ScaledTitleBarHeight(settings.Current().Values().UIZoom),
		Content:        ui.View(func(c *ui.Context) { w.View(c) }),
	})
	applyWindowSettings(win)
	settings.Current().Subscribe(func(settings.Values) { applyWindowSettings(win) })
	w.Win = win
	wins = append(wins, w)
	win.OnClose(func(e *mygo.CloseEvent) {
		if updatingExit.Load() || fullQuit.Load() {
			return
		}
		if trayEnabled.Load() && len(wins) <= 1 {
			e.PreventDefault()
			win.Hide()
			return
		}
		if w.AskQuit() {
			e.PreventDefault()
			w.RequestCloseWindow()
		}
	})
	var lastBgTrim atomic.Int64
	trimBg := func() {
		now := time.Now().UnixNano()
		prev := lastBgTrim.Load()
		if now-prev < int64(10*time.Second) || !lastBgTrim.CompareAndSwap(prev, now) {
			return
		}
		go w.TrimBackgroundMemoryAsync()
	}
	win.OnMinimize(trimBg)
	win.OnHide(trimBg)
	w.OnLastTabClosed = win.Close
	w.OnQuitCompletely = func() { quitApp(true) }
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
		w.DetachDaemons()
		w.CloseSources()
		for _, t := range w.Tabs {
			for _, l := range t.Leaves() {
				l.Leaf.Close()
			}
		}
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

func initMemoryTuning(isDaemon, isCPU bool) {
	if os.Getenv("GOGC") == "" {
		if isCPU {
			debug.SetGCPercent(25)
		} else {
			debug.SetGCPercent(30)
		}
	}
	if os.Getenv("GOMEMLIMIT") == "" {
		if isDaemon {
			debug.SetMemoryLimit(128 << 20)
		} else {
			debug.SetMemoryLimit(180 << 20)
		}
	}
}

func applyTextSmoothingEnv(mode string, force bool) {
	if !force && os.Getenv("MYGO_TEXT_SMOOTHING") != "" {
		return
	}
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "auto", "grayscale", "cleartype", "system":
		mode = strings.ToLower(strings.TrimSpace(mode))
	default:
		mode = "auto"
	}
	_ = os.Setenv("MYGO_TEXT_SMOOTHING", mode)
}

func applyRenderModeEnv(mode string) {
	if env := os.Getenv("MYGO_GPU"); env != "" {
		if env == "0" {
			workspace.SetResolvedRenderer("cpu", "")
		}
		return
	}
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "cpu":
		_ = os.Setenv("MYGO_GPU", "0")
		workspace.SetResolvedRenderer("cpu", "")
	case "gpu":
		_ = os.Setenv("MYGO_GPU", "1")
		workspace.SetResolvedRenderer("", "")
	default: // "auto"
		hwOK, adapter := workspace.ProbeHardwareGPU()
		if !hwOK {
			_ = os.Setenv("MYGO_GPU", "0")
			workspace.SetResolvedRenderer("cpu", adapter)
			log.Printf("render_mode=auto: no hardware D3D11 GPU (adapter=%q), switching to lightweight CPU+GDI (MYGO_GPU=0)", adapter)
		} else {
			workspace.SetResolvedRenderer("gpu", adapter)
		}
	}
}

func main() {
	initRuntimeVersion()
	isDaemon := len(os.Args) > 0 && os.Args[0] == "--daemon"
	if len(os.Args) > 1 && os.Args[1] == "--daemon" {
		isDaemon = true
	}
	if isDaemon {
		initMemoryTuning(true, false)
	}
	if maybeRunDaemon(os.Args[1:]) {
		return
	}
	if len(os.Args) > 1 && cli.IsCLICommand(os.Args[1]) {
		cli.AttachConsoleIfCLI()
		os.Exit(cli.Run(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
	}
	mygo.App.SetName("gotta")
	if shouldEnforceSingleInstance() {
		if !mygo.App.RequestSingleInstanceLock() {
			return
		}
		mygo.App.OnSecondInstance(func(args []string, workingDir string) {
			if !appReady.Load() {
				return
			}
			showOrFocusMainWindow()
		})
	}
	go updater.CleanupLeftovers()
	fonts.Register()
	fonts.Warm()         // list the system's fonts off the UI thread for the picker
	theme.WarmPreviews() // build the settings theme cards' thumbnails early
	if dir, err := config.Dir(); err == nil {
		logToFile(dir)
		settings.Current().Init(dir)
		applyRenderModeEnv(settings.Current().Values().RenderMode)
		applyTextSmoothingEnv(settings.Current().Values().TextSmoothing, false)
		theme.LoadCustom(dir)
		watchForCrashes(dir)
	}
	initMemoryTuning(false, os.Getenv("MYGO_GPU") == "0")
	upd := updater.Default()
	upd.SetSkippedHooks(
		func() string { return settings.Current().Values().SkippedUpdateVersion },
		func(ver string) {
			settings.Current().Set(func(v *settings.Values) { v.SkippedUpdateVersion = ver })
		},
	)
	upd.SetChannelHook(func() updater.Channel {
		return updater.EffectiveChannel(settings.Current().Values().UpdateChannel, config.CurrentVersion())
	})
	upd.SetMirrorHook(func() string {
		return settings.Current().Values().UpdateMirror
	})
	var ws *workspace.Workspace
	upd.SetOnBeforeRestart(func(portableRelaunch bool) {
		updatingExit.Store(true)
		if ws != nil {
			ws.StopGateway()
			if !portableRelaunch {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				ws.ShutdownLocalDaemon(ctx)
				cancel()
			}
		}
		mygo.RunOnMain(func() {
			_ = workspace.SaveWindows(closedTabs, wins)
			if appTray != nil {
				appTray.Destroy()
				appTray = nil
			}
		})
		if portableRelaunch {
			mygo.App.Relaunch()
			return
		}
		mygo.App.Quit()
	})
	var autoCheck atomic.Bool
	autoCheck.Store(settings.Current().Values().AutoCheckUpdates)
	var lastChannel updater.Channel = updater.EffectiveChannel(settings.Current().Values().UpdateChannel, config.CurrentVersion())
	var lastMirror string = settings.Current().Values().UpdateMirror
	fonts.SetTextScale(settings.Current().Values().UITextScale)
	mygo.App.SetLanguages("en", "zh-Hans") // so SetLocale can pick zh-Hans
	i18n.Set(settings.Current().Values().Language)
	settings.Current().Subscribe(func(v settings.Values) {
		i18n.Set(v.Language)
		fonts.SetTextScale(v.UITextScale)
		applyTextSmoothingEnv(v.TextSmoothing, true)
		mygo.RunOnMain(func() {
			refreshTrayMenu()
		})
		curCh := updater.EffectiveChannel(v.UpdateChannel, config.CurrentVersion())
		if curCh != lastChannel || v.UpdateMirror != lastMirror {
			lastChannel = curCh
			lastMirror = v.UpdateMirror
			upd.NotifyConfigChanged()
		}
		if autoCheck.Swap(v.AutoCheckUpdates) != v.AutoCheckUpdates && os.Getenv("GOTTA_NO_AUTO_UPDATE") == "" {
			if v.AutoCheckUpdates {
				upd.StartBackground(8*time.Second, 12*time.Hour)
			} else {
				upd.StopBackground()
			}
		}
	})
	var hadSaved bool
	if os.Getenv("GOTTA_DEMO") == "" && os.Getenv("GOTTA_SCENE") == "" {
		ws = workspace.NewEmpty(terminalPane)
		if settings.Current().Values().RestoreSession {
			if saved := workspace.Load(); saved != nil {
				hadSaved = len(saved.Tabs) > 0
				ws.Apply(saved)
			}
		}
		if !hadSaved {
			ws.OpenNewSessionReplacingEmpty()
		}
		if len(ws.Tabs) == 0 {
			if err := ws.AddTab(""); err != nil {
				log.Fatal(err)
			}
		}
	} else {
		var err error
		ws, err = workspace.New(terminalPane, "")
		if err != nil {
			log.Fatal(err)
		}
		if settings.Current().Values().RestoreSession {
			if saved := workspace.Load(); saved != nil {
				hadSaved = len(saved.Tabs) > 0
				ws.Apply(saved)
			}
		}
	}
	ws.OnStateDirty = func() {
		if !appReady.Load() || os.Getenv("GOTTA_DEMO") != "" || os.Getenv("GOTTA_SCENE") != "" {
			return
		}
		_ = workspace.SaveWindows(closedTabs, wins)
	}
	sceneInit(ws)
	mygo.App.WhenReady(func() {
		setupTray()
		ws.StartGateway()
		ws.StartDaemon()
		ws.StartVoiceRemote()
		newWindow(ws)
		appReady.Store(true)
		runScenes(ws)
		if autoCheck.Load() && os.Getenv("GOTTA_NO_AUTO_UPDATE") == "" {
			upd.StartBackground(8*time.Second, 12*time.Hour)
		}
		if os.Getenv("GOTTA_MEM_DIAG") == "1" {
			time.AfterFunc(5*time.Second, func() {
				mygo.RunOnMain(func() {
					log.Printf("memdiag:\n%s", workspace.CollectMemoryReport(ws).FormatText())
				})
			})
		}
	})
	mygo.App.OnWindowAllClosed(func() {
		if !trayEnabled.Load() || fullQuit.Load() || updatingExit.Load() {
			mygo.App.Quit()
		}
	})
	defer voice.StopAllSherpaServers()
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

func maybeRunDaemon(args []string) bool {
	if len(args) == 0 || args[0] != "--daemon" {
		return false
	}
	fs := flag.NewFlagSet("gotta --daemon", flag.ContinueOnError)
	stateDir := fs.String("state-dir", "", "daemon state directory")
	host := fs.String("host", "local", "host label")
	autoResume := fs.Bool("auto-resume", false, "auto-resume saved programs")
	if err := fs.Parse(args[1:]); err != nil {
		os.Exit(2)
	}
	err := daemon.RunForeground(context.Background(), daemon.Options{
		StateDir:   *stateDir,
		Host:       *host,
		Version:    config.CurrentVersion(),
		AutoResume: *autoResume,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	return true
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
