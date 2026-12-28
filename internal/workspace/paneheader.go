package workspace

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/browserpane"
	"gotta/internal/editorpane"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/termview"
	"gotta/internal/theme"
)

const paneHeaderHeight = float32(34)

func semanticStatusColor(u *ui.Theme, state string) (ui.Color, bool) {
	switch state {
	case "working":
		return theme.StatusWorking(u), true
	case "blocked":
		return theme.StatusBlocked(u), true
	case "done":
		return theme.StatusDone(u), true
	case "error":
		return theme.StatusError(u), true
	case "idle":
		return u.TextMuted, true
	}
	return ui.Color{}, false
}

// paneHeader renders the Rex-style 34px per-pane header strip carrying the
// drag handle, semantic agent/shell indicator, Rex label / title, short CWD +
// environment badge, and always-mounted split/detach/menu/close buttons.
func (w *Workspace) paneHeader(c *ui.Context, th *theme.Theme, t *Tab, n *PaneNode, solo bool) {
	u := th.UI()
	focused := (n == t.Focused || solo) && !w.focusCaptured()
	dragging := w.paneDrag != nil && w.paneDrag.src == n

	title, cwd, hostBadge, isEd := w.paneHeaderMeta(n)
	ag := w.navAgentFor(t, n)
	if ag != nil && ag.name != "" && n.DaemonLabel == "" {
		title = ag.name
	}

	ui.Column(c).FillWidth().Children(func() {
		bar := ui.Row(c).Height(paneHeaderHeight).FillWidth().Padding(0, 6, 0, 8).Gap(6).
			AlignItems(ui.Center).Background(theme.PaneHeaderBg(u, focused))
		hov := bar.Hovered()

		bar.Children(func() {
			// Draggable left cluster: grip + dot/icon + label + cwd + @host badge.
			gripCursor := ui.CursorGrab
			if dragging {
				gripCursor = ui.CursorGrabbing
			}
			grip := ui.Row(c).Grow(1).Shrink(1).MinWidth(0).Height(paneHeaderHeight).
				Gap(6).AlignItems(ui.Center).Drag(n).Cursor(gripCursor).
				Label(i18n.T("gotta.pane.drag")).Tooltip(i18n.T("gotta.pane.drag")).
				Bind(&n.dragH)

			grip.Children(func() {
				gripAlpha := float32(0.35)
				if focused || hov || dragging {
					gripAlpha = 0.72
				}
				ui.Icon(c, icons.GripHorizontal).Size(12, 12).TextColor(u.TextMuted.Alpha(gripAlpha))

				if ag != nil {
					ui.Icon(c, icons.ForAgent(ag.name)).Size(14, 14).TextColor(agentBrandColor(u, ag.name)).Shrink(0)
					renderStatusDot(c, u, ag.state)
				} else if n.DaemonPaneID != "" {
					if agID, ok := findPresetOrAlias(n.DaemonLabel); ok {
						ui.Icon(c, icons.ForAgent(agID)).Size(14, 14).TextColor(agentBrandColor(u, agID)).Shrink(0)
					}
					ui.Box(c).Size(7, 7).Radius(4).Background(u.Accent).Shrink(0)
				} else if isEd {
					ui.Icon(c, icons.File).Size(13, 13).TextColor(u.TextMuted)
				} else {
					icCol := u.TextMuted
					if focused {
						icCol = u.Accent
					}
					ui.Icon(c, icons.Terminal).Size(13, 13).TextColor(icCol)
				}

				titleCol := u.TextMuted
				titleWeight := 500
				if focused || n.DaemonLabel != "" || ag != nil {
					titleCol = u.Text
				}
				if n.DaemonLabel != "" || focused {
					titleWeight = 600
				}
				ui.Text(c, title).FontSize(fonts.Scale(fonts.SizeCaption)).
					FontWeight(titleWeight).TextColor(titleCol).SingleLine().Ellipsis("…").Shrink(1)

				if cwd != "" && !samePathTitle(title, cwd) {
					ui.Text(c, shortHeaderPath(cwd)).FontSize(fonts.Scale(fonts.SizeBadge)).
						TextColor(u.TextMuted.Alpha(0.8)).SingleLine().Ellipsis("…").Shrink(2)
				}
				if ap, ok := n.Leaf.(*AgentSessionPane); ok {
					if badge := ap.ProtocolBadge(); badge != "" {
						bg := theme.BadgeTeal(u).Alpha(0.15)
						fg := theme.BadgeTeal(u)
						ui.Row(c).Padding(1, 5).Radius(4).Background(bg).Shrink(0).Children(func() {
							ui.Text(c, badge).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).TextColor(fg).SingleLine()
						})
					}
				}
				if hostBadge != "" {
					bg := theme.PillActive(u)
					fg := u.Accent
					if strings.HasPrefix(hostBadge, "@") {
						fg = theme.BadgeTeal(u)
						bg = fg.Alpha(0.14)
					}
					ui.Row(c).Padding(1, 5).Radius(4).Background(bg).Shrink(0).Children(func() {
						ui.Text(c, hostBadge).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).TextColor(fg).SingleLine()
					})
				}
			}).HandleInput(func(ev ui.InputEvent) bool {
				sb := n.dragH.Bounds(c)
				px, py := sb.X+ev.X, sb.Y+ev.Y
				switch ev.Kind {
				case ui.InputPointerDown:
					if n != t.Focused {
						t.Focused = n
					}
					w.paneDrag = &paneDrag{src: n, x: px, y: py, pressX: px, pressY: py, pending: true}
					w.watchRelease(120*time.Millisecond, func() {
						if w.paneDrag != nil {
							w.finishPaneDrag()
						}
					})
					return true
				case ui.InputPointerMove:
					d := w.paneDrag
					if d == nil || d.src != n {
						return false
					}
					if d.pending {
						dx, dy := px-d.pressX, py-d.pressY
						if dx*dx+dy*dy < 16 {
							return false
						}
						d.pending = false
					}
					d.x, d.y = px, py
					w.dragHoverTab(px, py)
					w.changed()
				case ui.InputPointerUp:
					if w.paneDrag != nil && w.paneDrag.src == n {
						w.finishPaneDrag()
					}
					return false
				}
				return false
			})

			if d := w.paneDrag; d != nil && d.src == n && !d.pending && !grip.Dragging() {
				d.ended = true
			}

			// Right-side pane actions — mounted unconditionally for positional ID stability.
			w.paneHeaderActions(c, u, t, n, solo, focused || hov || n.menuOpen)
		})

		bottomCol := theme.ChromeDivider(u)
		ui.Box(c).Height(1).FillWidth().Background(bottomCol)
	})
}

func (w *Workspace) paneHeaderActions(c *ui.Context, u *ui.Theme, t *Tab, n *PaneNode, solo, active bool) {
	iconAlpha := float32(0.52)
	if active {
		iconAlpha = 0.92
	}
	split := func(dir int) {
		t.Focused = n
		_ = t.Split(w, dir, true)
	}
	hdrBtn := func(key string, ic *ui.SVG, tip string, danger bool, onClick func(), rMenu func(*ui.Menu)) {
		btn := ui.Row(c).Key(key).Size(22, 22).Radius(5).Justify(ui.Center).AlignItems(ui.Center).
			Shrink(0).Cursor(ui.CursorPointer).Label(tip).Tooltip(tip)
		fg := u.TextMuted.Alpha(iconAlpha)
		if btn.Hovered() {
			if danger {
				btn = btn.Background(u.Danger.Alpha(0.16))
				fg = u.Danger
			} else {
				btn = btn.Background(theme.PillHover(u))
				fg = u.Text
			}
		}
		if rMenu != nil {
			btn.ContextMenu(rMenu)
		}
		btn.Children(func() {
			ui.Icon(c, ic).Size(12, 12).TextColor(fg)
		}).OnClick(onClick)
	}

	ui.Row(c).Gap(2).AlignItems(ui.Center).Shrink(0).Children(func() {
		hdrBtn("pane-split-right", icons.PanelRight, i18n.T("terminal.menu.split_pane_right"), false,
			func() { split(DirH) }, func(m *ui.Menu) { w.splitEnvTargetsMenu(m, t, n, DirH) })
		hdrBtn("pane-split-down", icons.PanelBottom, i18n.T("terminal.menu.split_pane_down"), false,
			func() { split(DirV) }, func(m *ui.Menu) { w.splitEnvTargetsMenu(m, t, n, DirV) })

		// Detach daemon pane/agent to background OR toggle pane maximize for local panes.
		if n.DaemonPaneID != "" || n.DaemonAgentID != "" {
			hdrBtn("pane-detach", icons.PiP, i18n.T("gotta.daemon.detach"), false, func() {
				w.DetachPaneToBackground(t, n)
			}, nil)
		} else {
			maxTip := i18n.T("gotta.pane.maximize")
			if t.Maxed && solo {
				maxTip = i18n.T("gotta.pane.restore")
			}
			hdrBtn("pane-max", icons.PiP, maxTip, false, func() {
				t.Focused = n
				w.ToggleMaximize()
			}, nil)
		}

		moreBtn := ui.Row(c).Key("pane-more").Size(22, 22).Radius(5).Justify(ui.Center).AlignItems(ui.Center).
			Shrink(0).Cursor(ui.CursorPointer).Label(i18n.T("gotta.pane.menu")).Tooltip(i18n.T("gotta.pane.menu"))
		moreCol := u.TextMuted.Alpha(iconAlpha)
		if moreBtn.Hovered() || n.menuOpen {
			moreBtn = moreBtn.Background(theme.PillHover(u))
			moreCol = u.Text
		}
		moreBtn.Children(func() {
			ui.Icon(c, icons.More).Size(12, 12).TextColor(moreCol)
		}).PopoverMenuButton(func(m *ui.Menu) {
			w.paneMenuFor(n.Leaf, m)
		}, ui.PopoverMenuButtonOptions{Open: &n.menuOpen})

		hdrBtn("pane-close", icons.Close, i18n.T("terminal.menu.close_pane"), true, func() {
			t.Focused = n
			w.closePaneAction(t)
		}, nil)
	})
}

func (w *Workspace) paneHeaderMeta(n *PaneNode) (title, cwd, hostBadge string, isEd bool) {
	if n == nil || n.Leaf == nil {
		return "Terminal", "", "", false
	}
	if n.DaemonHost != "" && n.DaemonHost != "local" {
		hostBadge = "@" + n.DaemonHost
	}
	switch p := n.Leaf.(type) {
	case *AgentSessionPane:
		title = strings.TrimSpace(p.Title())
		cwd = p.CWD()
		if h, ok := strings.CutPrefix(p.TargetID, "ssh:"); ok && hostBadge == "" {
			hostBadge = "@" + h
		} else if d, ok := strings.CutPrefix(p.TargetID, "wsl:"); ok && hostBadge == "" {
			hostBadge = "WSL:" + d
		}
	case *AgentsPane:
		title = strings.TrimSpace(p.Title())
		cwd = p.CWD()
		if h, ok := strings.CutPrefix(p.TargetID, "ssh:"); ok && hostBadge == "" {
			hostBadge = "@" + h
		} else if d, ok := strings.CutPrefix(p.TargetID, "wsl:"); ok && hostBadge == "" {
			hostBadge = "WSL:" + d
		}
	case *editorpane.Pane:
		isEd = true
		title = strings.TrimSpace(p.Title())
		if title == "" {
			title = i18n.T("gotta.inspector.files")
		}
		cwd = p.CWD()
	case *browserpane.Pane:
		title = strings.TrimSpace(p.Title())
		if title == "" {
			title = i18n.T("gotta.browser.title")
		}
	case *termview.Pane:
		title = strings.TrimSpace(p.Title())
		cwd = p.CWD()
		if p.Sess != nil {
			if ih := p.Sess.InlineSSH(); ih != nil && ih.Host != "" {
				hostBadge = "@" + ih.Host
			} else if p.Sess.SSHHost != "" {
				hostBadge = "@" + p.Sess.SSHHost
			} else if d, ok := strings.CutPrefix(p.Sess.ShellID(), "wsl:"); ok && hostBadge == "" {
				hostBadge = "WSL:" + d
			}
			if title == "" {
				if sh := p.Sess.ShellID(); sh != "" {
					title = sh
				}
			}
		}
		if hostBadge == "" {
			if h, ok := strings.CutPrefix(n.TargetID, "ssh:"); ok && h != "" {
				hostBadge = "@" + h
			} else if d, ok := strings.CutPrefix(n.TargetID, "wsl:"); ok && d != "" {
				hostBadge = "WSL:" + d
			}
		}
		if cwd == "" && n.DaemonCwd != "" {
			cwd = n.DaemonCwd
		}
	default:
		title = strings.TrimSpace(n.Leaf.Title())
		cwd = n.Leaf.CWD()
	}
	if n.DaemonLabel != "" {
		useDaemonLabel := true
		if ap, ok := n.Leaf.(*AgentSessionPane); ok {
			agName := ap.agentDisplayName()
			if isGenericAgentLabel(n.DaemonLabel, ap.AgentID, agName) {
				useDaemonLabel = false
			}
		}
		if useDaemonLabel {
			title = n.DaemonLabel
		}
	}
	if title == "" {
		title = "shell"
	}
	return title, cwd, hostBadge, isEd
}

func samePathTitle(title, cwd string) bool {
	nt := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(title), `\`, `/`), `/`)
	nc := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(cwd), `\`, `/`), `/`)
	return nt != "" && nc != "" && strings.EqualFold(nt, nc)
}

func shortHeaderPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	norm := strings.ReplaceAll(p, `\`, `/`)
	norm = strings.TrimRight(norm, `/`)
	if norm == "" {
		return p
	}
	parts := strings.Split(strings.TrimPrefix(norm, "/"), "/")
	if len(parts) <= 2 {
		return p
	}
	return "…/" + strings.Join(parts[len(parts)-2:], "/")
}
