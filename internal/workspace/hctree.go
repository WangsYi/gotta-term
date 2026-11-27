package workspace

import (
	"context"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/hc"
	"gotta/internal/i18n"
	"gotta/internal/theme"
)

// hcHealDelay waits out a blip before reattaching a lost pane.
var hcHealDelay = 600 * time.Millisecond

// hcBody draws a herdr client tab: the panes of the machine's tab, and
// nothing else. There is no strip of the machine's own tabs — a herdr
// tab is a window tab, and the strip above the panes is the window's.
func (w *Workspace) hcBody(c *ui.Context, th *theme.Theme, t *Tab, hu *hcUI) {
	if t.Root == nil {
		w.hcEmpty(c, th, hu)
		return
	}
	w.nodeView(c, th, t, t.Root)
}

// hcEmpty is the right panel with nothing selected.
func (w *Workspace) hcEmpty(c *ui.Context, th *theme.Theme, hu *hcUI) {
	u := th.UI()
	ui.Column(c).Fill().Gap(10).AlignItems(ui.Center).Center().Children(func() {
		switch {
		case hu.connecting:
			ui.Text(c, i18n.T("gotta.outline.connecting_long")).FontSize(fonts.Scale(fonts.SizeBody)).TextColor(u.TextMuted)
			ui.Text(c, "hc connect").FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted.Alpha(0.8))
		case hu.err != "":
			ui.Text(c, i18n.T("gotta.outline.cannot_reach")).FontSize(fonts.Scale(fonts.SizeBody)).TextColor(ui.Hex("#e05561"))
			ui.Text(c, hu.err).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted).SingleLine()
			if ui.Button(c, i18n.T("gotta.outline.retry")).Clicked() {
				w.hcReconnect(hu)
			}
		default:
			ui.Text(c, i18n.T("gotta.outline.no_selection")).FontSize(fonts.Scale(fonts.SizeBody)).TextColor(u.TextMuted)
			ui.Text(c, i18n.T("gotta.outline.pick_hint")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted.Alpha(0.8))
			if ui.Button(c, i18n.T("gotta.outline.new_terminal")).Clicked() {
				w.hcNewTab(hu)
			}
		}
	})
}

// hcReconnect drops the connection and dials the core again: after a
// restart the socket is different, and the old subscription is dead.
func (w *Workspace) hcReconnect(hu *hcUI) {
	opts := hu.opts
	hu.err = i18n.T("gotta.outline.reconnecting")
	w.changed()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		c, sub, err := hcConnect(ctx, opts)
		w.post(func() {
			if w.hcs[hu.on] != hu {
				if err == nil {
					_ = c.Close()
				}
				return
			}
			if err != nil {
				hu.err = "reconnect: " + err.Error()
				hu.offline = true
				w.changed()
				return
			}
			old := hu.c
			hu.c, hu.sub, hu.offline, hu.err = c, sub, false, ""
			w.hcSourceRefresh(w.hcSourceUp(opts, c, sub))
			hu.seedNames()
			hu.watch(w)
			if old != nil {
				go func() { _ = old.Close() }()
			}
			if next := hcPick(hu.terms()); next != "" {
				w.hcSelect(hu, next)
			}
			w.changed()
		})
	}()
}

// hcRowMenu is a terminal's context menu: the actions a client offers.
func (w *Workspace) hcRowMenu(m *ui.Menu, hu *hcUI, t hc.Terminal) {
	if t.State == "live" {
		if m.Item(i18n.T("gotta.outline.open")).Chosen() {
			w.hcFocus(hu, t.Address)
		}
		if m.Item(i18n.T("gotta.outline.open_beside")).Chosen() {
			w.hcActivateTab(hu)
			w.hcOpenBeside(hu, t.Address, DirH)
		}
		if m.Item(i18n.T("gotta.outline.send_text")).Chosen() {
			addr := t.Address
			w.promptText(i18n.T("gotta.outline.send_to", t.DisplayName()), "", i18n.T("gotta.outline.send"), func(text string) {
				w.hcDo(hu, "send", func() error {
					return hu.c.Send(hu.hcCtx(), addr, text, true)
				})
			})
		}
		if m.Item(i18n.T("gotta.outline.send_enter")).Chosen() {
			addr := t.Address
			w.hcDo(hu, "keys", func() error { return hu.c.Keys(hu.hcCtx(), addr, "enter") })
		}
		if m.Item(i18n.T("gotta.outline.new_here")).Chosen() {
			w.hcNewShellAt(hu, termCWD(&t))
		}
		m.Separator()
		if m.Item(i18n.T("gotta.outline.rename_pane")).Chosen() {
			w.hcRenamePane(hu, t.Address)
		}
		if hu.names[t.Address] != "" && m.Item(i18n.T("gotta.outline.reset_pane_name")).Chosen() {
			w.hcResetPaneName(hu, t.Address)
		}
		m.Separator()
		if m.Item(i18n.T("gotta.outline.keep")).Checked(t.Keep).Chosen() {
			addr, keep := t.Address, !t.Keep
			w.hcDo(hu, "keep", func() error { return hu.c.Keep(hu.hcCtx(), addr, keep) })
		}
		if m.Item(i18n.T("gotta.outline.interrupt")).Chosen() {
			addr := t.Address
			w.hcDo(hu, "interrupt", func() error {
				return hu.c.Keys(hu.hcCtx(), addr, "ctrl+c")
			})
		}
		m.Separator()
		if m.Item(i18n.T("gotta.outline.kill")).Chosen() {
			addr := t.Address
			w.hcDo(hu, "kill", func() error { return hu.c.Kill(hu.hcCtx(), addr) })
		}
		return
	}
	if m.Item(i18n.T("gotta.outline.rename_pane")).Chosen() {
		w.hcRenamePane(hu, t.Address)
	}
	if hu.names[t.Address] != "" && m.Item(i18n.T("gotta.outline.reset_pane_name")).Chosen() {
		w.hcResetPaneName(hu, t.Address)
	}
	m.Separator()
	if m.Item(i18n.T("gotta.outline.remove")).Chosen() {
		addr := t.Address
		w.hcDo(hu, "rm", func() error { return hu.c.Rm(hu.hcCtx(), addr) })
	}
}

// hcPaneMenu is what the terminal itself answers to a right-click in a
// client tab: another pane either way, another terminal, the name of
// the pane being looked at, and closing it. The pane is a stream, so
// every one of these asks the core rather than opening anything here.
func (w *Workspace) hcPaneMenu(m *ui.Menu, hu *hcUI) {
	if m.Item(i18n.T("terminal.menu.split_pane_right")).Chosen() {
		w.hcSplit(hu, DirH)
	}
	if m.Item(i18n.T("terminal.menu.split_pane_down")).Chosen() {
		w.hcSplit(hu, DirV)
	}
	if m.Item(i18n.T("gotta.outline.new_terminal")).Chosen() {
		w.hcNewTab(hu)
	}
	m.Separator()
	if m.Item(i18n.T("terminal.menu.rename_pane")).Chosen() {
		w.hcRenamePane(hu, hu.sel)
	}
	if hu.names[hu.sel] != "" && m.Item(i18n.T("terminal.menu.reset_pane_name")).Chosen() {
		w.hcResetPaneName(hu, hu.sel)
	}
	if tp := w.focusedTerm(); tp != nil && m.Item(i18n.T("terminal.menu.reset_terminal")).Chosen() {
		tp.ResetInput()
	}
	m.Separator()
	if m.Item(i18n.T("terminal.menu.close_pane")).Chosen() {
		w.hcClosePane(hu.on, hu)
	}
	// Closing a pane keeps its program: a pane is a view, and the core
	// is what keeps the terminal. Ending it is named separately.
	if hu.sel != "" && m.Item(i18n.T("gotta.outline.end_terminal")).Chosen() {
		w.hcEndPane(hu.on, hu)
	}
}

// hcRenamePane names one pane. The core has no rename — a terminal is
// named when it starts — so the name is the client's own, kept by
// address so the tree, the chips and a remount all say the same thing.
func (w *Workspace) hcRenamePane(hu *hcUI, addr string) {
	if hu == nil || addr == "" || hu.sub == nil {
		return
	}
	term := hu.sub.Get(addr)
	if term == nil {
		return
	}
	w.promptTextValue(i18n.T("gotta.outline.rename_pane"), hu.paneName(*term), hu.paneName(*term), i18n.T("gotta.outline.rename"), func(name string) {
		if w.hcs[hu.on] != hu {
			return
		}
		hu.ensure()
		hu.names[addr] = name
		// The name belongs to the terminal, not to this pane: written
		// down, it is still there after a restart.
		hcRememberName(hu.opts, addr, term.CreatedMS, name)
		w.changed()
	})
}

// hcResetPaneName gives a pane back the label its terminal carries: the
// name the user typed is not the terminal's to keep forever.
func (w *Workspace) hcResetPaneName(hu *hcUI, addr string) {
	if hu == nil || addr == "" {
		return
	}
	created := int64(0)
	if hu.sub != nil {
		if term := hu.sub.Get(addr); term != nil {
			created = term.CreatedMS
		}
	}
	delete(hu.names, addr)
	hcRememberName(hu.opts, addr, created, "")
	w.changed()
}

// hcDo runs one core action off the UI thread and reports what failed.
func (w *Workspace) hcDo(hu *hcUI, what string, fn func() error) {
	go func() {
		err := fn()
		w.post(func() {
			if w.hcs[hu.on] != hu {
				return
			}
			if err != nil {
				hu.err = what + ": " + err.Error()
			} else {
				hu.err = ""
			}
			w.changed()
		})
	}()
}

// hcCtx is a short deadline for one action: a core that hangs must not
// leave a menu item spinning forever.
func (hu *hcUI) hcCtx() context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	_ = cancel // the call keeps the deadline; leaks one timer per action
	return ctx
}
