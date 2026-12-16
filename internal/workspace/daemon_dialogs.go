package workspace

import (
	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcli"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/settings"
	"gotta/internal/sshconfig"
)

type agentLaunchAsk struct {
	open       bool
	agentID    string
	host       string
	prompt     string
	yolo       bool
	splitRight bool
}

type remoteDaemonAsk struct {
	open bool
	host string
}

func (w *Workspace) agentLaunchDialog(c *ui.Context) {
	d := w.agentAsk
	if d == nil || !d.open {
		return
	}
	u := c.Theme()
	dm := w.daemonMgrFor()
	agents := dm.agents
	if len(agents) == 0 {
		for _, p := range agentcli.Catalog() {
			agents = append(agents, agentcli.DetectedAgent{Preset: p})
		}
	}

	submit := func() {
		agentID := d.agentID
		host := d.host
		prompt := d.prompt
		yolo := d.yolo
		splitRight := d.splitRight
		d.open = false
		settings.Current().Set(func(v *settings.Values) { v.DefaultAgent = agentID })
		w.LaunchCLIAgent(agentID, host, "", prompt, yolo, splitRight)
		w.changed()
	}

	ui.Modal(c, &d.open, func() {
		dialogColumn(c).Width(460).Children(func() {
			ui.Text(c, i18n.T("gotta.agent.launch_title")).FontSize(fonts.Scale(dialogTitleSize)).Bold()
			ui.Text(c, i18n.T("gotta.agent.launch_sub")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted)

			for off := 0; off < len(agents); off += 3 {
				end := min(off+3, len(agents))
				ui.Row(c).FillWidth().Gap(6).Children(func() {
					for _, a := range agents[off:end] {
						sel := d.agentID == a.Preset.ID
						bg := u.Background
						fg := u.TextMuted
						bdr := u.Border
						if a.Installed {
							fg = u.Text
						}
						if sel {
							bg = u.Accent.Alpha(0.22)
							fg = u.Text
							bdr = u.Accent
						}
						id := a.Preset.ID
						ui.Row(c).Grow(1).Padding(6, 10).Radius(6).Background(bg).Border(1, bdr).
							Cursor(ui.CursorPointer).OnClick(func() {
							d.agentID = id
							w.changed()
						}).Children(func() {
							lbl := a.Preset.Name
							if !a.Installed {
								lbl += " · " + i18n.T("gotta.agent.missing_tag")
							}
							ui.Text(c, lbl).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(fg).SingleLine().Ellipsis("…")
						})
					}
				})
			}

			ui.Text(c, i18n.T("gotta.agent.prompt_label")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted)
			ui.TextInput(c, &d.prompt).AutoFocus().FillWidth().
				Placeholder(i18n.T("gotta.agent.prompt_hint")).FontSize(fonts.Scale(dialogInputSize)).OnSubmit(submit)

			ui.Row(c).FillWidth().Gap(16).AlignItems(ui.Center).Children(func() {
				ui.Checkbox(c, &d.yolo, i18n.T("gotta.agent.yolo"))
				ui.Checkbox(c, &d.splitRight, i18n.T("gotta.agent.open_split"))
			})

			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, i18n.T("common.cancel")).Clicked() {
					d.open = false
				}
				if ui.PrimaryButton(c, i18n.T("gotta.agent.launch_btn")).Clicked() {
					submit()
				}
			})
		})
	})
	if !d.open {
		w.agentAsk = nil
	}
}

func (w *Workspace) remoteDaemonDialog(c *ui.Context) {
	d := w.remAsk
	if d == nil || !d.open {
		return
	}
	u := c.Theme()
	knownHosts := sshconfig.Hosts(sshconfig.ConfigFile())

	submit := func() {
		host := d.host
		d.open = false
		w.ConnectRemoteDaemon(host)
		w.changed()
	}

	ui.Modal(c, &d.open, func() {
		dialogColumn(c).Width(420).Children(func() {
			ui.Text(c, i18n.T("gotta.daemon.connect_ssh_title")).FontSize(fonts.Scale(dialogTitleSize)).Bold()
			ui.Text(c, i18n.T("gotta.daemon.connect_ssh_hint")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted)
			ui.TextInput(c, &d.host).AutoFocus().FillWidth().
				Placeholder("user@host or ~/.ssh/config alias").FontSize(fonts.Scale(dialogInputSize)).OnSubmit(submit)

			if len(knownHosts) > 0 {
				ui.Row(c).FillWidth().Gap(6).Children(func() {
					limit := min(len(knownHosts), 6)
					for _, h := range knownHosts[:limit] {
						alias := h.Alias
						ui.Row(c).Padding(4, 8).Radius(4).Background(u.Background).Border(1, u.Border).
							Cursor(ui.CursorPointer).OnClick(func() {
							d.host = alias
							w.changed()
						}).Children(func() {
							ui.Text(c, alias).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.Text).SingleLine()
						})
					}
				})
			}

			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, i18n.T("common.cancel")).Clicked() {
					d.open = false
				}
				if ui.PrimaryButton(c, i18n.T("gotta.outline.connect")).Clicked() {
					submit()
				}
			})
		})
	})
	if !d.open {
		w.remAsk = nil
	}
}
