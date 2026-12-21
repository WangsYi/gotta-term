package workspace

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"gotta/internal/daemon"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/theme"
)

// navDaemon draws the lightweight Rex-style persistent daemon strips under
// Workspaces: unattached running background panes (click to reattach), saved
// OSC 7577 resumable programs (when any exist), and connected remote SSH
// daemons. Renders nothing when no background/remote/resumable entries exist
// so simple tests and local sessions keep a minimal tree.
func (w *Workspace) navDaemon(c *ui.Context, u *ui.Theme) {
	if w.daemon == nil {
		return
	}
	dm := w.daemon
	q := w.outlineQ()
	tint := theme.BadgeTeal(u)

	attached := map[string]bool{}
	attachedAgents := map[string]bool{}
	for _, tb := range w.Tabs {
		if tb == nil {
			continue
		}
		for _, n := range tb.Leaves() {
			h := n.DaemonHost
			if h == "" {
				h = "local"
			}
			if n.DaemonPaneID != "" {
				attached[h+"\x00"+n.DaemonPaneID] = true
			}
			if n.DaemonAgentID != "" {
				attachedAgents[h+"\x00"+n.DaemonAgentID] = true
			}
		}
	}

	type bgEntry struct {
		host  string
		pane  daemon.PaneInfo
		agent *daemon.AgentInfo
	}
	var bg []bgEntry
	var remoteSnaps []daemonHostSnap
	type resEntry struct {
		host string
		rec  daemon.ResumeInfo
	}
	var resumes []resEntry

	for _, host := range dm.hosts {
		snap, ok := dm.snaps[host]
		if !ok {
			continue
		}
		if host != "local" {
			remoteSnaps = append(remoteSnaps, snap)
		}
		for _, p := range snap.Panes {
			if attached[host+"\x00"+p.ID] {
				continue
			}
			lbl := p.Label
			if lbl == "" {
				lbl = p.Title
			}
			if !outlineHit(q, host, p.ID, lbl, p.Cwd, p.Status.App, p.Status.State) {
				continue
			}
			bg = append(bg, bgEntry{host: host, pane: p})
		}
		for i := range snap.Agents {
			a := snap.Agents[i]
			if attachedAgents[host+"\x00"+a.ID] {
				continue
			}
			if !outlineHit(q, host, a.ID, a.Label, a.Cwd, a.AgentID, string(a.State)) {
				continue
			}
			ac := a
			bg = append(bg, bgEntry{host: host, agent: &ac})
		}
		for _, r := range snap.Resumes {
			if !outlineHit(q, host, r.Label, r.Cwd, strings.Join(r.Argv, " ")) {
				continue
			}
			resumes = append(resumes, resEntry{host: host, rec: r})
		}
	}

	if len(bg) > 0 {
		key := "section:background"
		open := w.foldOpen(key, true)
		navRow(c, navRowSpec{
			height: navRowHHead,
			indent: 4,
			bg: func(s navRowState) ui.Color {
				a := float32(navWHead)
				if s.hover {
					a += navWHover
				}
				return tint.Alpha(a)
			},
			click: func() { w.toggleOutlineFold(key, true) },
			build: func(navRowState) {
				navCaret(c, u, open, func() { w.toggleOutlineFold(key, true) })
				ui.Text(c, i18n.T("gotta.daemon.background_title")).FontSize(fonts.Scale(fonts.SizeCaption)).
					FontWeight(700).TextColor(u.TextMuted).SingleLine().Grow(1).Shrink(0.2).MinWidth(64)
				navCountChip(c, u, tint, len(bg), false, "")
			},
		})
		if open {
			for _, item := range bg {
				it := item
				isAgent := it.agent != nil
				id := it.pane.ID
				lbl := it.pane.Label
				name := it.pane.Label
				state := it.pane.Status.State
				agIconName := ""
				if isAgent {
					id = it.agent.ID
					lbl = it.agent.Label
					name = it.agent.Label
					if name == "" {
						name = it.agent.AgentName
					}
					if name == "" {
						name = it.agent.ID
					}
					state = string(it.agent.State)
					agIconName = it.agent.AgentID
				} else {
					if name == "" {
						name = it.pane.Title
					}
					if name == "" && len(it.pane.Command) > 0 {
						name = it.pane.Command[0]
					}
					if name == "" {
						name = it.pane.ID
					}
				}
				sub := it.host
				if it.host == "local" {
					sub = i18n.T("gotta.status.local")
				}
				navRow(c, navRowSpec{
					height: navRowHPane,
					indent: 14,
					tip:    fmt.Sprintf("%s (%s · %s)", name, id, sub),
					bg: func(s navRowState) ui.Color {
						if s.hover {
							return tint.Alpha(navWHover)
						}
						return ui.Transparent
					},
					click: func() {
						if isAgent {
							w.ReattachBackgroundAgent(it.host, id)
						} else {
							w.ReattachBackgroundPane(it.host, id)
						}
					},
					menu: func(m *ui.Menu) {
						if m.Item(i18n.T("gotta.daemon.reattach")).Chosen() {
							if isAgent {
								w.ReattachBackgroundAgent(it.host, id)
							} else {
								w.ReattachBackgroundPane(it.host, id)
							}
						}
						if m.Item(i18n.T("gotta.daemon.set_label")).Chosen() {
							w.promptTextValue(i18n.T("gotta.daemon.label_title"), lbl,
								i18n.T("gotta.daemon.label_hint"), i18n.T("gotta.outline.rename"), func(v string) {
									if isAgent {
										w.RenameDaemonAgent(it.host, id, v)
									} else {
										w.RenameDaemonPane(it.host, id, v)
									}
								})
						}
						m.Separator()
						if m.Item(i18n.T("gotta.outline.kill")).Chosen() {
							if isAgent {
								w.KillBackgroundAgent(it.host, id)
							} else {
								w.KillBackgroundPane(it.host, id)
							}
						}
					},
					build: func(st navRowState) {
						if agIconName != "" {
							ui.Icon(c, icons.ForAgent(agIconName)).Size(12, 12).TextColor(agentBrandColor(u, agIconName))
						} else {
							ui.Icon(c, icons.Terminal).Size(12, 12).TextColor(u.TextMuted)
						}
						ui.Text(c, name).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(u.Text.Alpha(0.88)).
							SingleLine().Ellipsis("…").Grow(1).Shrink(0.2).MinWidth(64)
						if state != "" {
							stLbl := agentStateLabel(state)
							if stLbl == "" {
								stLbl = state
							}
							ui.Text(c, stLbl).FontSize(fonts.Scale(fonts.SizeBadge)).
								TextColor(navAgentColorFor(u, state)).SingleLine().Shrink(3)
						}
						navEnvBadge(c, navBadge{label: sub, col: tint})
						navActionSlot(c, u, st.hover, "×", i18n.T("gotta.outline.kill"), func() {
							if isAgent {
								w.KillBackgroundAgent(it.host, id)
							} else {
								w.KillBackgroundPane(it.host, id)
							}
						})
					},
				})
			}
		}
	}

	if len(remoteSnaps) > 0 {
		sshTint := theme.BadgeTeal(u)
		key := "section:remote-daemons"
		open := w.foldOpen(key, true)
		navRow(c, navRowSpec{
			height: navRowHHead,
			indent: 4,
			bg: func(s navRowState) ui.Color {
				a := float32(navWHead)
				if s.hover {
					a += navWHover
				}
				return sshTint.Alpha(a)
			},
			click: func() { w.toggleOutlineFold(key, true) },
			build: func(st navRowState) {
				navCaret(c, u, open, func() { w.toggleOutlineFold(key, true) })
				ui.Text(c, i18n.T("gotta.daemon.remotes_title")).FontSize(fonts.Scale(fonts.SizeCaption)).
					FontWeight(700).TextColor(u.TextMuted).SingleLine().Grow(1).Shrink(0.2).MinWidth(64)
				navAction(c, u, "+", i18n.T("gotta.daemon.connect_ssh"), func() {
					w.OpenRemoteDaemonDialog()
				})
			},
		})
		if open {
			for _, rs := range remoteSnaps {
				s := rs
				navRow(c, navRowSpec{
					height: navRowHPane,
					indent: 14,
					bg: func(st navRowState) ui.Color {
						if st.hover {
							return sshTint.Alpha(navWHover)
						}
						return ui.Transparent
					},
					click: func() {
						if s.Connected {
							w.SpawnDaemonTab(s.Host, "", "", "", nil)
						} else {
							w.ConnectRemoteDaemon(s.Host)
						}
					},
					menu: func(m *ui.Menu) {
						if s.Connected && m.Item(i18n.T("gotta.outline.new_terminal")).Chosen() {
							w.SpawnDaemonTab(s.Host, "", "", "", nil)
						}
						if m.Item(i18n.T("gotta.daemon.disconnect")).Chosen() {
							w.DisconnectRemoteDaemon(s.Host)
						}
					},
					build: func(st navRowState) {
						ui.Icon(c, icons.Globe).Size(12, 12).TextColor(sshTint)
						ui.Text(c, s.Host).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(u.Text).
							SingleLine().Ellipsis("…").Grow(1).Shrink(0.2).MinWidth(64)
						badge := fmt.Sprintf("%d", len(s.Panes)+len(s.Agents))
						if s.Connecting {
							badge = "…"
						} else if !s.Connected {
							badge = i18n.T("gotta.daemon.offline")
						}
						navEnvBadge(c, navBadge{label: badge, col: sshTint})
					},
				})
			}
		}
	}

	if len(resumes) > 0 {
		key := "section:resumes"
		open := w.foldOpen(key, true)
		navRow(c, navRowSpec{
			height: navRowHHead,
			indent: 4,
			bg: func(s navRowState) ui.Color {
				a := float32(navWHead)
				if s.hover {
					a += navWHover
				}
				return tint.Alpha(a)
			},
			click: func() { w.toggleOutlineFold(key, true) },
			build: func(navRowState) {
				navCaret(c, u, open, func() { w.toggleOutlineFold(key, true) })
				ui.Text(c, i18n.T("gotta.daemon.resume_title")).FontSize(fonts.Scale(fonts.SizeCaption)).
					FontWeight(700).TextColor(u.TextMuted).SingleLine().Grow(1).Shrink(0.2).MinWidth(64)
				navAction(c, u, "↻", i18n.T("gotta.daemon.resume_all"), func() {
					for _, host := range dm.hosts {
						w.RestoreDaemonResumes(host, "")
					}
				})
			},
		})
		if open {
			for _, item := range resumes {
				it := item
				lbl := it.rec.Label
				if lbl == "" && len(it.rec.Argv) > 0 {
					lbl = strings.Join(it.rec.Argv, " ")
				}
				navRow(c, navRowSpec{
					height: navRowHPane,
					indent: 14,
					tip:    strings.Join(it.rec.Argv, " "),
					bg: func(st navRowState) ui.Color {
						if st.hover {
							return tint.Alpha(navWHover)
						}
						return ui.Transparent
					},
					click: func() { w.RestoreDaemonResumes(it.host, it.rec.ID) },
					build: func(navRowState) {
						ui.Icon(c, icons.Refresh).Size(11, 11).TextColor(u.Accent)
						ui.Text(c, lbl).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(u.Text).
							SingleLine().Ellipsis("…").Grow(1).Shrink(0.2).MinWidth(64)
					},
				})
			}
		}
	}
}

// navDaemonLabelPill draws a small Rex pane-label pill when a pane has a DaemonLabel.
func navDaemonLabelPill(c *ui.Context, label string) {
	if label == "" {
		return
	}
	u := c.Theme()
	tint := theme.BadgeTeal(u)
	ui.Row(c).Height(16).Padding(0, 5).Radius(4).Justify(ui.Center).AlignItems(ui.Center).
		Background(tint.Alpha(0.14)).Border(1, tint.Alpha(0.28)).Shrink(3).Children(func() {
		ui.Text(c, label).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(tint).SingleLine()
	})
}
