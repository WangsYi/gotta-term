package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/termview"
	"gotta/internal/theme"
)

// StatusBarHeight is the height in DIPs of the bottom workstation status bar.
const StatusBarHeight = 26

// statusBar renders the understated Midnight-Slate bottom bar tailored for a
// terminal-first workstation: quiet host/environment + breadcrumb path on the
// left, and subtle live agent indicator + git branch chips on the right.
func (w *Workspace) statusBar(c *ui.Context, u *ui.Theme) {
	ui.Row(c).Height(StatusBarHeight).FillWidth().Shrink(0).
		Background(theme.Canvas(u)).
		Padding(0, 10).Gap(4).AlignItems(ui.Center).
		Children(func() {
			// Left: quiet environment indicator + breadcrumb working path.
			envLabel, envCol, envPath := w.statusEnv(u)
			envBtn := ui.Row(c).Height(20).Padding(0, 6).Gap(6).Radius(5).
				AlignItems(ui.Center).Cursor(ui.CursorPointer)
			envTextCol := u.TextMuted
			if envBtn.Hovered() {
				envBtn = envBtn.Background(theme.PillHover(u))
				envTextCol = u.Text
			}
			envBtn.Tooltip(i18n.T("gotta.conn.new")).PopoverMenuButton(w.newSessionMenu).Children(func() {
				ui.Box(c).Size(6, 6).Radius(3).Background(envCol)
				ui.Text(c, envLabel).FontSize(fonts.SizeCaption).FontWeight(500).TextColor(envTextCol).SingleLine()
			})

			if envPath != "" {
				ui.Text(c, "›").FontSize(fonts.SizeCaption).TextColor(u.TextMuted.Alpha(0.5)).SingleLine()
				pRow := ui.Row(c).Height(20).Padding(0, 5).Radius(5).AlignItems(ui.Center).
					Shrink(1).MinWidth(0).Cursor(ui.CursorPointer)
				pCol := u.TextMuted
				if pRow.Hovered() {
					pRow = pRow.Background(theme.PillHover(u))
					pCol = u.Text
				}
				pRow.Tooltip(envPath).OnClick(func() {
					w.openExplorerAtFocused()
				}).Children(func() {
					ui.Text(c, shortenStatusPath(envPath)).FontSize(fonts.SizeCaption).
						TextColor(pCol).SingleLine().Ellipsis("…")
				})
			}

			ui.Spacer(c)

			// Right: live agent summary chip (if any agent is active).
			w.statusAgentChip(c, u)
			w.statusDaemonChip(c, u)

			// Git branch chip (when a repo branch is known).
			br := w.statusGitBranch()
			if br != "" {
				gb := ui.Row(c).Height(20).Padding(0, 6).Gap(4).Radius(5).
					AlignItems(ui.Center).Cursor(ui.CursorPointer)
				gbCol := u.TextMuted
				if gb.Hovered() {
					gb = gb.Background(theme.PillHover(u))
					gbCol = u.Text
				}
				gb.Tooltip(i18n.T("gotta.git.toggle")).OnClick(func() {
					w.toggleSidePage(sideGit)
				}).Children(func() {
					ui.Icon(c, icons.GitBranch).Size(12, 12).TextColor(gbCol)
					ui.Text(c, br).FontSize(fonts.SizeCaption).TextColor(gbCol).SingleLine()
				})
			}
		})
}

func (w *Workspace) toggleSidePage(page int) {
	switch page {
	case sideExplorer:
		w.ToggleExplorer()
	case sideGit:
		w.ToggleGit()
	default:
		w.sideView = sideOutline
		w.explorerOpen = !w.explorerOpen
		w.changed()
	}
}

func (w *Workspace) statusEnv(u *ui.Theme) (label string, col ui.Color, path string) {
	if tp := w.focusedTerm(); tp != nil && tp.Sess != nil {
		if ih := tp.Sess.InlineSSH(); ih != nil && ih.Host != "" {
			return "SSH: " + ih.Host, theme.BadgeTeal(u), tp.Sess.CWD()
		}
		if tp.Sess.SSHHost != "" {
			return "SSH: " + tp.Sess.SSHHost, theme.BadgeTeal(u), tp.Sess.CWD()
		}
		if d, ok := strings.CutPrefix(tp.Sess.ShellID(), "wsl:"); ok {
			return "WSL: " + d, u.Accent, tp.Sess.CWD()
		}
		return i18n.T("gotta.status.local"), ui.Hex("#6CC696"), tp.Sess.CWD()
	}
	if ep := w.focusedEditor(); ep != nil {
		if f := ep.Active(); f != nil {
			if f.FS != nil && !f.FS.Local() {
				lbl := "SSH"
				if w.explorer != nil && strings.HasPrefix(w.explorer.fsLabel, "ssh:") {
					lbl = "SSH: " + strings.TrimPrefix(w.explorer.fsLabel, "ssh:")
				}
				return lbl, theme.BadgeTeal(u), f.Path
			}
			return i18n.T("gotta.status.local"), ui.Hex("#6CC696"), f.Path
		}
	}
	return i18n.T("gotta.status.local"), ui.Hex("#6CC696"), w.focusedCWD()
}

func (w *Workspace) statusGitBranch() string {
	if tp := w.focusedTerm(); tp != nil && tp.Sess != nil {
		if br := tp.Sess.GitBranch(); br != "" {
			return br
		}
	}
	if w.git != nil && w.git.st != nil && w.git.st.Branch != "" {
		return w.git.st.Branch
	}
	return ""
}

func (w *Workspace) statusAgentChip(c *ui.Context, u *ui.Theme) {
	// Summarize live agents across open panes without allocating heavy lists.
	var blocked, working, done int
	var firstNode *PaneNode
	var firstTab *Tab
	for _, t := range w.Tabs {
		for _, n := range t.Leaves() {
			if _, ok := n.Leaf.(*termview.Pane); !ok {
				continue
			}
			ag := w.navAgentFor(t, n)
			if ag == nil {
				continue
			}
			switch ag.state {
			case "blocked":
				blocked++
				if firstNode == nil {
					firstNode, firstTab = n, t
				}
			case "working":
				working++
				if firstNode == nil {
					firstNode, firstTab = n, t
				}
			case "done":
				done++
				if firstNode == nil {
					firstNode, firstTab = n, t
				}
			}
		}
	}
	if blocked == 0 && working == 0 && done == 0 {
		return
	}
	var col ui.Color
	var text string
	switch {
	case blocked > 0:
		col = ui.Hex("#E5B567")
		text = fmt.Sprintf("%d blocked", blocked)
	case working > 0:
		col = u.Accent
		text = fmt.Sprintf("%d working", working)
	default:
		col = ui.Hex("#6CC696")
		text = fmt.Sprintf("%d done", done)
	}
	chip := ui.Row(c).Height(20).Padding(0, 8).Gap(5).Radius(5).AlignItems(ui.Center).
		Background(col.Alpha(0.15)).Border(1, col.Alpha(0.32)).Cursor(ui.CursorPointer)
	if chip.Hovered() {
		chip = chip.Background(col.Alpha(0.24))
	}
	chip.OnClick(func() {
		if firstTab != nil && firstNode != nil {
			if idx := indexOfTab(w.Tabs, firstTab); idx >= 0 {
				w.Activate(idx)
			}
			firstTab.Focused = firstNode
			w.changed()
			return
		}
		w.OutlineOpen()
	}).Children(func() {
		ui.Box(c).Size(6, 6).Radius(3).Background(col)
		ui.Text(c, text).FontSize(fonts.SizeCaption).FontWeight(500).TextColor(col).SingleLine()
	})
}

func (w *Workspace) statusDaemonChip(c *ui.Context, u *ui.Theme) {
	localUp, bgCount, remoteHosts, _ := w.daemonStats()
	if !localUp && bgCount == 0 && remoteHosts == 0 {
		return
	}
	col := navTrayTint()
	label := i18n.T("gotta.daemon.chip_running")
	if bgCount > 0 {
		label = i18n.T("gotta.daemon.chip_bg", bgCount)
	}
	if remoteHosts > 0 {
		label += fmt.Sprintf(" · %d SSH", remoteHosts)
	}
	chip := ui.Row(c).Height(20).Padding(0, 7).Gap(4).Radius(5).AlignItems(ui.Center).
		Background(col.Alpha(0.14)).Border(1, col.Alpha(0.28)).Cursor(ui.CursorPointer)
	if chip.Hovered() {
		chip = chip.Background(col.Alpha(0.22))
	}
	chip.Tooltip(i18n.T("gotta.daemon.chip_tip")).OnClick(func() {
		w.OutlineOpen()
	}).Children(func() {
		ui.Box(c).Size(6, 6).Radius(3).Background(col)
		ui.Text(c, label).FontSize(fonts.SizeCaption).FontWeight(500).TextColor(col).SingleLine()
	})
}

func shortenStatusPath(p string) string {
	if p == "" {
		return ""
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if strings.EqualFold(p, home) {
			return "~"
		}
		if len(p) > len(home) && strings.EqualFold(p[:len(home)], home) && (p[len(home)] == '\\' || p[len(home)] == '/') {
			return "~" + p[len(home):]
		}
	}
	if strings.HasPrefix(p, "/") {
		return p
	}
	return filepath.Clean(p)
}
