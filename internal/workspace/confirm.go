package workspace

import (
	"fmt"
	"os"

	"github.com/egoist/mygo/ui"

	"gotta/internal/editorpane"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/settings"
)

// confirmAsk is a pending confirmation dialog with Warp's wording
// (quit_warning: "Close tab?" / "You have N processes running in this
// tab.", "Yes, close" / "Cancel"). danger marks an action that cannot
// be undone — a deletion, a space closed for good — whose confirming
// button wears the warning color.
type confirmAsk struct {
	open    bool
	title   string
	message string
	confirm string
	danger  bool
	isQuit  bool
	onYes   func()
}

// Dialog sizes derived from the Fluent typography scale.
const (
	dialogWidth     = 420
	dialogTitleSize = fonts.SizeSubtitle
	dialogTextSize  = fonts.SizeBody
	dialogInputSize = fonts.SizeBody
)

// dialogColumn is the body every dialog of this window shares: its
// width, its gaps, and the text size its labels and buttons inherit.
func dialogColumn(c *ui.Context) ui.Element {
	return ui.Column(c).Key("dialog-body").Width(dialogWidth).Gap(12).
		FontSize(fonts.Scale(dialogTextSize)).Transition(modalCardTransition())
}

// dialogButton is one of an ask's two buttons. A dangerous ask's
// confirming button wears the theme's warning color: the action it
// takes cannot be undone, and red is what the app uses for deletions
// elsewhere. It keeps the look and the keyboard of the other buttons —
// padding, corners, focus, Enter.
func dialogButton(c *ui.Context, label string, danger bool, onClick func()) {
	t := c.Theme()
	if !danger {
		if ui.PrimaryButton(c, label).AutoFocus().Clicked() {
			onClick()
		}
		return
	}
	bg := t.Danger
	b := ui.Row(c).Center().Shrink(0).Focusable().AutoFocus().
		Padding(t.Space(1.5), t.Space(3.5)).Radius(t.Radius).
		Cursor(ui.CursorPointer)
	btnBg := bg
	switch {
	case b.Pressed():
		btnBg = bg.Alpha(0.78)
	case b.Hovered():
		btnBg = bg.Alpha(0.9)
	}
	b = animPressScale(animHoverBg(b, "bg", btnBg), "sc", true)
	b.OnClick(onClick).HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind == ui.InputKeyDown && (ev.Key == ui.KeyEnter || ev.Key == ui.KeySpace) {
			onClick()
			return true
		}
		return false
	}).Children(func() {
		ui.Text(c, label).FontSize(fonts.Scale(dialogTextSize)).TextColor(t.AccentText)
	})
}

// dialogAsk is one ask's content: its title, its message when it has
// one, and the two buttons. ui.Modal gives the panel, Escape and a
// click on the backdrop dismiss it, and Enter takes the confirming
// button — the detached window's asks read the same way.
func dialogAsk(c *ui.Context, open *bool, title, message, confirm string, danger bool, onYes func()) {
	ui.Modal(c, open, func() {
		dialogColumn(c).Children(func() {
			ui.Text(c, title).FontSize(fonts.Scale(dialogTitleSize)).Bold()
			if message != "" {
				ui.Text(c, message).FontSize(fonts.Scale(dialogTextSize)).TextColor(c.Theme().TextMuted)
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, i18n.T("common.cancel")).Clicked() {
					*open = false
				}
				dialogButton(c, confirm, danger, func() {
					*open = false
					onYes()
				})
			})
		})
	})
}

// confirmDialog renders the pending ask as a dialog in the window's
// own type.
func (w *Workspace) confirmDialog(c *ui.Context) {
	a := w.ask
	if a == nil || !a.open {
		return
	}
	if os.Getenv("GOTTA_DEBUG") != "" {
		th := c.Theme()
		fmt.Fprintf(os.Stderr, "dialog theme bg=%v text=%v dark=%v\n", th.Background, th.Text, th.Dark)
	}
	dialogAsk(c, &a.open, a.title, a.message, a.confirm, a.danger, a.onYes)
	if !a.open {
		w.ask = nil
	}
}

// askClose prompts when the setting is on and count commands run; the
// default runs the close directly.
func (w *Workspace) askClose(title, scope, confirm string, count int, yes func()) {
	w.askCloseKind(title, scope, confirm, count, false, yes)
}

func (w *Workspace) askCloseKind(title, scope, confirm string, count int, isQuit bool, yes func()) {
	v := settings.Current().Values()
	gated := v.ConfirmCloseSession
	if isQuit {
		gated = v.ConfirmQuit
	}
	if !gated || count == 0 {
		yes()
		return
	}
	w.ask = &confirmAsk{
		open:    true,
		title:   title,
		message: i18n.T("gotta.dialog.running", count, plural(count, i18n.T("gotta.dialog.process"), i18n.T("gotta.dialog.processes")), scope),
		confirm: confirm,
		isQuit:  isQuit,
		onYes:   yes,
	}
	if w.invalidate != nil {
		w.invalidate()
	}
}

// runningCommands counts blocks still running across the workspace.
func (w *Workspace) runningCommands() int {
	n := 0
	for _, t := range w.Tabs {
		n += t.runningCommands()
	}
	return n
}

// RequestCloseTab closes a tab, confirming first while a command runs
// or an editor has unsaved changes.
func (w *Workspace) RequestCloseTab(i int) {
	n := 0
	dirty := false
	if i >= 0 && i < len(w.Tabs) {
		n = w.Tabs[i].runningCommands()
		for _, lf := range w.Tabs[i].Leaves() {
			if ep, ok := lf.Leaf.(*editorpane.Pane); ok && ep.HasDirty() {
				dirty = true
			}
		}
	}
	if dirty && n == 0 {
		w.askClose(i18n.T("workspace.dialog.close_tab.title"), i18n.T("gotta.confirm.unsaved"), i18n.T("workspace.dialog.yes_close"), 1, func() {
			w.CloseTab(i)
		})
		return
	}
	w.askClose(i18n.T("workspace.dialog.close_tab.title"), i18n.T("workspace.dialog.running_suffix"), i18n.T("workspace.dialog.yes_close"), n, func() {
		w.CloseTab(i)
	})
}

// AskQuit reports whether the window's close needs the confirm dialog
// (main's OnClose calls it; the flag keeps a confirmed close from
// asking again).
func (w *Workspace) AskQuit() bool {
	if w.closeConfirmed {
		return false
	}
	return settings.Current().Values().ConfirmQuit && w.runningCommands() > 0
}

// RequestCloseWindow confirms quitting with running commands.
func (w *Workspace) RequestCloseWindow() {
	w.askCloseKind(i18n.T("workspace.dialog.quit.title"), ".", i18n.T("workspace.dialog.yes_quit"), w.runningCommands(), true, func() {
		if w.Win != nil {
			w.closeConfirmed = true
			w.Win.Close()
		}
	})
}

// runningCommandsIn returns the running blocks of one tab.
func runningCommandsIn(t *Tab) int { return t.runningCommands() }

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// RunningCommandsCount counts running command blocks in the workspace.
func (w *Workspace) RunningCommandsCount() int { return w.runningCommands() }
