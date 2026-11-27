package workspace

import (
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/i18n"
)

// herdrAsk is the connect-to-server dialog's pending state.
type herdrAsk struct {
	open    bool
	host    string
	session string
	busy    bool
	bad     string
}

// herdrDialog asks which herdr server to mirror: an ssh host and,
// optionally, one of its named sessions.
func (w *Workspace) herdrDialog(c *ui.Context) {
	a := w.herdrAsk
	if a == nil {
		return
	}
	ui.Modal(c, &a.open, func() {
		ui.Column(c).Width(420).Gap(10).Children(func() {
			ui.Text(c, i18n.T("gotta.herdr.title")).Bold()
			ui.Text(c, i18n.T("gotta.herdr.host")).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(c.Theme().TextMuted)
			ui.TextInput(c, &a.host).AutoFocus().FillWidth().
				Placeholder("ubuntu-vm").
				OnSubmit(func() { w.herdrConnect() })
			ui.TextInput(c, &a.session).FillWidth().
				Placeholder(i18n.T("gotta.herdr.session_hint"))
			if a.bad != "" {
				ui.Text(c, a.bad).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(ui.Hex("#e05561"))
			}
			ui.Row(c).Gap(8).AlignItems(ui.Center).Justify(ui.End).Children(func() {
				if a.busy {
					ui.Text(c, i18n.T("gotta.herdr.connecting")).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(c.Theme().TextMuted)
				}
				if ui.Button(c, i18n.T("common.cancel")).Clicked() {
					a.open = false
				}
				if ui.PrimaryButton(c, i18n.T("gotta.herdr.connect")).Clicked() {
					w.herdrConnect()
				}
			})
		})
	})
	if !a.open {
		w.herdrAsk = nil
	}
}

// herdrConnect fetches the server off the UI thread — an ssh round trip
// plus a snapshot — and builds the tabs back here, where the workspace
// may be touched.
func (w *Workspace) herdrConnect() {
	a := w.herdrAsk
	if a == nil || a.busy {
		return
	}
	host, name := strings.TrimSpace(a.host), strings.TrimSpace(a.session)
	if host == "" {
		a.bad = i18n.T("gotta.herdr.no_host")
		return
	}
	a.busy, a.bad = true, ""
	go func() {
		c, snap, err := herdrFetch(host, name)
		mygo.RunOnMain(func() {
			if a != w.herdrAsk {
				return // the dialog went away while ssh was working
			}
			a.busy = false
			if err == nil {
				err = w.herdrApply(c, snap)
			}
			if err != nil {
				a.bad = err.Error()
				return
			}
			a.open = false
			w.herdrAsk = nil
		})
	}()
}
