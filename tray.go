package main

import (
	"context"
	_ "embed"
	"log"
	"os"
	"runtime"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"

	"gotta/internal/i18n"
	"gotta/internal/workspace"
)

//go:embed assets/icon.png
var embeddedTrayIcon []byte

var (
	appTray     *mygo.Tray
	trayEnabled atomic.Bool
	fullQuit    atomic.Bool
)

func setupTray() {
	if appTray != nil {
		return
	}
	if runtime.GOOS != "windows" {
		return
	}
	if os.Getenv("GOTTA_SCENE") != "" || os.Getenv("GOTTA_NO_TRAY") != "" {
		return
	}
	t, err := mygo.NewTray(mygo.TrayOptions{
		ID:      "gotta.tray",
		Icon:    embeddedTrayIcon,
		ToolTip: "Gotta",
		Menu:    buildTrayMenu(),
	})
	if err != nil {
		log.Printf("tray setup failed: %v", err)
		return
	}
	t.OnClick(func() {
		showOrFocusMainWindow()
	})
	appTray = t
	trayEnabled.Store(true)
}

func refreshTrayMenu() {
	if appTray != nil {
		appTray.SetMenu(buildTrayMenu())
	}
}

func buildTrayMenu() *mygo.Menu {
	return mygo.NewMenu([]*mygo.MenuItem{
		{
			Label: i18n.T("gotta.tray.show"),
			Click: func(*mygo.MenuItem, *mygo.Window) {
				showOrFocusMainWindow()
			},
		},
		{
			Label: i18n.T("gotta.env.sidebar_hub"),
			Click: func(*mygo.MenuItem, *mygo.Window) {
				w := showOrFocusMainWindow()
				if w != nil {
					w.OpenAgentsPage("")
				}
			},
		},
		{
			Label: i18n.T("gotta.agent.launch_title"),
			Click: func(*mygo.MenuItem, *mygo.Window) {
				w := showOrFocusMainWindow()
				if w != nil {
					w.OpenAgentLaunchDialog()
				}
			},
		},
		{
			Label: i18n.T("gotta.tray.new_window"),
			Click: func(*mygo.MenuItem, *mygo.Window) {
				nw, err := workspace.New(terminalPane, "")
				if err == nil {
					newWindow(nw)
				}
			},
		},
		mygo.Separator(),
		{
			Label: i18n.T("gotta.tray.quit_ui"),
			Click: func(*mygo.MenuItem, *mygo.Window) {
				quitApp(false)
			},
		},
		{
			Label: i18n.T("gotta.tray.quit_completely"),
			Click: func(*mygo.MenuItem, *mygo.Window) {
				quitApp(true)
			},
		},
	})
}

func showOrFocusMainWindow() *workspace.Workspace {
	for _, w := range wins {
		if w != nil && w.Win != nil && !w.Win.IsDestroyed() {
			if w.Win.IsMinimized() {
				w.Win.Restore()
			}
			w.Win.Show()
			w.Win.Focus()
			return w
		}
	}
	nw, err := workspace.New(terminalPane, "")
	if err != nil {
		return nil
	}
	newWindow(nw)
	return nw
}

func quitApp(stopDaemon bool) {
	if fullQuit.Swap(true) {
		return
	}
	_ = workspace.SaveWindows(closedTabs, wins)
	if appTray != nil {
		appTray.Destroy()
		appTray = nil
	}
	if stopDaemon {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		if len(wins) > 0 && wins[0] != nil {
			wins[0].ShutdownLocalDaemon(ctx)
		} else {
			var fallback workspace.Workspace
			fallback.ShutdownLocalDaemon(ctx)
		}
		cancel()
	} else {
		for _, w := range wins {
			if w != nil {
				w.DetachDaemons()
			}
		}
	}
	for _, w := range append([]*workspace.Workspace(nil), wins...) {
		if w != nil {
			w.CloseSources()
			if w.Win != nil && !w.Win.IsDestroyed() {
				w.Win.Close()
			}
		}
	}
	mygo.App.Quit()
}
