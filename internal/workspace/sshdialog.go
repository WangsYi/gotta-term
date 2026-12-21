package workspace

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/sshconfig"
	"gotta/internal/sshconn"
	"gotta/internal/theme"
	"gotta/internal/vfs"
)

// sshAsk is the connect-to-host dialog's pending state.
type sshAsk struct {
	open   bool
	target string
	save   bool
	bad    bool // the last submit failed to parse
}

// sshAuthAsk is the password-auth modal used when an inline SSH session (typed
// manually into a local shell) or a manual Explorer SSH mount requires a
// password to open a shared SSHFS connection.
type sshAuthAsk struct {
	open     bool
	host     string
	args     []string
	cwd      string
	password string
	busy     bool
	errMsg   string
}

// sshDialog renders the pending ask: a host field, a save-to-config
// checkbox and Cancel/Connect. Enter or Connect submits.
func (w *Workspace) sshDialog(c *ui.Context) {
	a := w.sshAsk
	if a == nil {
		return
	}
	ui.Modal(c, &a.open, func() {
		ui.Column(c).Width(420).Gap(12).Children(func() {
			ui.Text(c, i18n.T("gotta.ssh.title")).Bold()
			ui.TextInput(c, &a.target).AutoFocus().FillWidth().
				Placeholder("[user@]host[:port]").
				OnSubmit(func() { w.sshConnect() })
			if a.bad {
				ui.Text(c, i18n.T("gotta.ssh.invalid")).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(theme.StatusError(c.Theme()))
			}
			ui.Checkbox(c, &a.save, i18n.T("gotta.ssh.save_config"))
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, i18n.T("common.cancel")).Clicked() {
					a.open = false
				}
				if ui.PrimaryButton(c, i18n.T("gotta.ssh.connect")).Clicked() {
					w.sshConnect()
				}
			})
		})
	})
	if !a.open {
		w.sshAsk = nil
	}
}

// sshConnect validates the typed target and opens the SSH tab,
// appending a Host block to ~/.ssh/config when Save is checked.
func (w *Workspace) sshConnect() {
	a := w.sshAsk
	spec, port, ok := sshconfig.ParseTarget(a.target)
	if !ok {
		a.bad = true
		return
	}
	if a.save {
		user, host := sshconfig.SplitUser(spec)
		_, _ = sshconfig.AppendHost(sshconfig.ConfigFile(), sshconfig.Host{
			Alias: host,
			User:  user,
			Port:  port,
		})
	}
	a.open = false
	w.ConnectSSH(spec, port)
}

// openSSHAuthDialog opens the password dialog to establish a shared SSH
// connection for host (used by Explorer for inline/manual password SSH hosts).
func (w *Workspace) openSSHAuthDialog(host string, args []string, cwd string) {
	w.sshAuthAsk = &sshAuthAsk{
		open: true,
		host: host,
		args: append([]string(nil), args...),
		cwd:  cwd,
	}
	w.changed()
}

// sshAuthDialog renders the modal password prompt when Explorer needs
// credentials to establish a shared SSH connection.
func (w *Workspace) sshAuthDialog(c *ui.Context) {
	a := w.sshAuthAsk
	if a == nil {
		return
	}
	ui.Modal(c, &a.open, func() {
		ui.Column(c).Width(420).Gap(12).Children(func() {
			ui.Text(c, i18n.T("gotta.ssh.auth_title")+" — "+a.host).FontSize(fonts.Scale(fonts.SizeSubtitle)).Bold()
			ui.TextInput(c, &a.password).Password().AutoFocus().FillWidth().
				Placeholder(i18n.T("gotta.ssh.password_placeholder")).
				OnSubmit(func() { w.submitSSHAuth() })
			if a.errMsg != "" {
				ui.Text(c, a.errMsg).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(theme.StatusError(c.Theme()))
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, i18n.T("common.cancel")).Disabled(a.busy).Clicked() {
					a.open = false
				}
				label := i18n.T("gotta.ssh.connect")
				if a.busy {
					label = i18n.T("gotta.ssh.connecting")
				}
				if ui.PrimaryButton(c, label).Disabled(a.busy).Clicked() {
					w.submitSSHAuth()
				}
			})
		})
	})
	if !a.open {
		w.sshAuthAsk = nil
	}
}

func (w *Workspace) submitSSHAuth() {
	a := w.sshAuthAsk
	if a == nil || a.busy {
		return
	}
	pw := a.password
	host := a.host
	args := append([]string(nil), a.args...)
	cwd := a.cwd
	a.busy = true
	a.errMsg = ""
	w.changed()

	go func() {
		client := sshconn.NewClient(host, sshPath(), args)
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		err := client.Dial(ctx, sshconn.NewStaticPasswordPrompter(pw))
		cancel()
		if err != nil {
			_ = client.Close()
			msg := err.Error()
			if errors.Is(err, sshconn.ErrAuthRequired) || strings.Contains(strings.ToLower(msg), "unable to authenticate") {
				msg = i18n.T("gotta.ssh.auth_failed")
			}
			w.post(func() {
				if w.sshAuthAsk == a {
					a.busy = false
					a.errMsg = msg
					a.password = ""
					w.changed()
				}
			})
			return
		}
		fsys := vfs.NewSSHWithBackend(host, args, client)
		home, herr := fsys.Home()
		if herr != nil {
			_ = client.Close()
			w.post(func() {
				if w.sshAuthAsk == a {
					a.busy = false
					a.errMsg = herr.Error()
					w.changed()
				}
			})
			return
		}
		w.pool().Register(client)
		w.post(func() {
			if w.sshAuthAsk == a {
				a.open = false
				a.password = ""
				w.sshAuthAsk = nil
			}
			e := w.explorer
			if e == nil {
				e = w.newExplorer()
				w.explorer = e
			}
			e.sshProbeSeq++
			e.fsys = fsys
			e.sshBackend = client
			e.sshHome = home
			e.sshTargetCWD = cwd
			e.fsLabel = "ssh:" + host
			e.mountErr = ""
			e.sshAuthHost = ""
			e.sshAuthArgs = nil
			root := home
			if target := resolveSSHPath(fsys, home, cwd); target != "" {
				root = target
			}
			e.newTree(fsys, root)
			e.selPath = root
			e.reveal = ""
			e.lastReveal = root
			if tp := w.focusedTerm(); tp != nil && tp.Sess != nil {
				if ih := tp.Sess.InlineSSH(); ih != nil && ih.Host == host {
					tp.Sess.SSHFS = fsys
				}
			}
			// Rebind git panel on next sync if it is watching this host.
			if w.git != nil {
				w.git.key = ""
			}
			w.changed()
		})
	}()
}
