package workspace

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/theme"
)

// StatusBarHeight is the height in DIPs of the bottom workstation status bar.
const StatusBarHeight = 26

// statusBar renders a quiet icon-first bottom status bar keeping only the
// minimal essential identifiers (remote host/distro, working path, branch, counts).
func (w *Workspace) statusBar(c *ui.Context, u *ui.Theme) {
	st := theme.CurrentStyle()
	ui.Row(c).Height(StatusBarHeight).FillWidth().Shrink(0).
		Background(theme.Canvas(u)).
		Padding(0, 8).Gap(4).AlignItems(ui.Center).
		Children(func() {
			// Left: icon-first environment indicator + concise working path.
			envIcon, envText, envTip, envCol, envPath := w.statusEnv(u)
			envBtn := ui.Row(c).Height(20).Padding(0, 6).Gap(5).Radius(st.ControlRadius).
				AlignItems(ui.Center).Cursor(ui.CursorPointer)
			envFg := u.TextMuted
			if envBtn.Hovered() {
				envBtn = envBtn.Background(theme.PillHover(u))
				envFg = u.Text
			}
			envBtn.Tooltip(envTip).Label(envTip).PopoverMenuButton(w.newSessionMenu).Children(func() {
				ui.Box(c).Size(6, 6).Radius(3).Background(envCol).Shrink(0)
				ui.Icon(c, envIcon).Size(12, 12).TextColor(envFg).Shrink(0)
				if envText != "" {
					ui.Text(c, envText).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(500).TextColor(envFg).SingleLine()
				}
			})

			if envPath != "" {
				pRow := ui.Row(c).Height(20).Padding(0, 5).Gap(4).Radius(st.ControlRadius).AlignItems(ui.Center).
					Shrink(1).MinWidth(0).Cursor(ui.CursorPointer)
				pCol := u.TextMuted
				if pRow.Hovered() {
					pRow = pRow.Background(theme.PillHover(u))
					pCol = u.Text
				}
				pRow.Tooltip(envPath).OnClick(func() {
					w.openExplorerAtFocused()
				}).Children(func() {
					ui.Icon(c, icons.Folder).Size(11, 11).TextColor(pCol.Alpha(0.8)).Shrink(0)
					ui.Text(c, shortenStatusPath(envPath)).FontSize(fonts.Scale(fonts.SizeCaption)).
						TextColor(pCol).SingleLine().Ellipsis("…")
				})
			}

			ui.Spacer(c)

			// Right: icon+count live agent summary, daemon status, and git branch.
			w.statusAgentChip(c, u)
			w.statusDaemonChip(c, u)

			br := w.statusGitBranch()
			if br != "" {
				gb := ui.Row(c).Height(20).Padding(0, 6).Gap(4).Radius(st.ControlRadius).
					AlignItems(ui.Center).Cursor(ui.CursorPointer)
				gbCol := u.TextMuted
				if gb.Hovered() {
					gb = gb.Background(theme.PillHover(u))
					gbCol = u.Text
				}
				gb.Tooltip(i18n.T("gotta.git.toggle") + ": " + br).OnClick(func() {
					w.toggleSidePage(sideGit)
				}).Children(func() {
					ui.Icon(c, icons.GitBranch).Size(12, 12).TextColor(gbCol).Shrink(0)
					ui.Text(c, br).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(gbCol).SingleLine()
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

func (w *Workspace) statusEnv(u *ui.Theme) (ic *ui.SVG, text, tip string, col ui.Color, path string) {
	if tp := w.focusedTerm(); tp != nil && tp.Sess != nil {
		if ih := tp.Sess.InlineSSH(); ih != nil && ih.Host != "" {
			return icons.Globe, ih.Host, "SSH: " + ih.Host, theme.BadgeTeal(u), tp.Sess.CWD()
		}
		if tp.Sess.SSHHost != "" {
			return icons.Globe, tp.Sess.SSHHost, "SSH: " + tp.Sess.SSHHost, theme.BadgeTeal(u), tp.Sess.CWD()
		}
		if d, ok := strings.CutPrefix(tp.Sess.ShellID(), "wsl:"); ok {
			return icons.Terminal, d, "WSL: " + d, u.Accent, tp.Sess.CWD()
		}
		if t := w.ActiveTab(); t != nil && t.Focused != nil {
			if d, ok := strings.CutPrefix(t.Focused.TargetID, "wsl:"); ok && d != "" {
				return icons.Terminal, d, "WSL: " + d, u.Accent, tp.Sess.CWD()
			}
			if h, ok := strings.CutPrefix(t.Focused.TargetID, "ssh:"); ok && h != "" {
				return icons.Globe, h, "SSH: " + h, theme.BadgeTeal(u), tp.Sess.CWD()
			}
		}
		return icons.Monitor, "", i18n.T("gotta.status.local"), theme.StatusDone(u), tp.Sess.CWD()
	}
	if ep := w.focusedEditor(); ep != nil {
		if f := ep.Active(); f != nil {
			if f.FS != nil && !f.FS.Local() {
				host := ""
				tip = "SSH"
				if w.explorer != nil && strings.HasPrefix(w.explorer.fsLabel, "ssh:") {
					host = strings.TrimPrefix(w.explorer.fsLabel, "ssh:")
					tip = "SSH: " + host
				}
				return icons.Globe, host, tip, theme.BadgeTeal(u), f.Path
			}
			return icons.Monitor, "", i18n.T("gotta.status.local"), theme.StatusDone(u), f.Path
		}
	}
	if t := w.ActiveTab(); t != nil && t.Focused != nil {
		switch p := t.Focused.Leaf.(type) {
		case *AgentSessionPane:
			targetID := strings.TrimSpace(p.TargetID)
			if targetID == "" && p.Sess != nil {
				targetID = strings.TrimSpace(p.Sess.Meta().TargetID)
			}
			return statusEnvForTarget(u, targetID, p.CWD())
		case *NewSessionPane:
			return statusEnvForTarget(u, p.TargetID, p.Cwd)
		case *AgentsPane:
			return statusEnvForTarget(u, p.TargetID, p.Cwd)
		}
	}
	return icons.Monitor, "", i18n.T("gotta.status.local"), theme.StatusDone(u), w.focusedCWD()
}

func statusEnvForTarget(u *ui.Theme, targetID, cwd string) (*ui.SVG, string, string, ui.Color, string) {
	if h, ok := strings.CutPrefix(targetID, "ssh:"); ok && h != "" {
		return icons.Globe, h, "SSH: " + h, theme.BadgeTeal(u), cwd
	}
	if d, ok := strings.CutPrefix(targetID, "wsl:"); ok && d != "" {
		return icons.Terminal, d, "WSL: " + d, u.Accent, cwd
	}
	return icons.Monitor, "", i18n.T("gotta.status.local"), theme.StatusDone(u), cwd
}

type cachedGitBranch struct {
	branch    string
	fetchedAt time.Time
	loading   bool
}

const (
	gitBranchTTLLocal = 15 * time.Second
	gitBranchTTLSSH   = 30 * time.Second
)

func (w *Workspace) gitTargetForTargetAndDir(targetID, dir string) *gitTarget {
	targetID = strings.TrimSpace(targetID)
	dir = strings.TrimSpace(dir)
	if dir == "" || dir == "." {
		return nil
	}
	switch {
	case strings.HasPrefix(targetID, "ssh:"):
		host := strings.TrimPrefix(targetID, "ssh:")
		if host == "" {
			return nil
		}
		return &gitTarget{kind: "ssh", host: host, dir: dir, sh: w.sshFSFor(host, nil, nil)}
	case strings.HasPrefix(targetID, "wsl:"):
		distro := strings.TrimPrefix(targetID, "wsl:")
		if distro == "" {
			return nil
		}
		return &gitTarget{kind: "wsl", distro: distro, dir: dir}
	default:
		return &gitTarget{kind: "local", dir: dir}
	}
}

// cachedGitBranchFor returns the cached current git branch for (targetID, dir)
// and refreshes it asynchronously off the UI thread when stale or missing.
func (w *Workspace) cachedGitBranchFor(targetID, dir string) string {
	if w == nil {
		return ""
	}
	targetID = strings.TrimSpace(targetID)
	if targetID == "" {
		targetID = "local"
	}
	dir = strings.TrimSpace(dir)
	if dir == "" || dir == "." {
		return ""
	}
	// Fast path: reuse live git panel status when already bound to this workspace.
	if w.git != nil && w.git.st != nil && w.git.st.Branch != "" && w.git.tgt != nil {
		if w.sameProject(targetID, dir, gitTargetID(w.git.tgt), w.git.tgt.dir) {
			return w.git.st.Branch
		}
	}
	if w.gitBranches == nil {
		w.gitBranches = map[string]*cachedGitBranch{}
	}
	key := projectKey(targetID, dir)
	entry, ok := w.gitBranches[key]
	if !ok {
		entry = &cachedGitBranch{}
		w.gitBranches[key] = entry
	}
	ttl := gitBranchTTLLocal
	if strings.HasPrefix(targetID, "ssh:") {
		ttl = gitBranchTTLSSH
	}
	if !entry.loading && (entry.fetchedAt.IsZero() || time.Since(entry.fetchedAt) > ttl) {
		gt := w.gitTargetForTargetAndDir(targetID, dir)
		if gt != nil {
			entry.loading = true
			cli := w.gitClient(gt)
			go func(k string) {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				br, err := cli.CurrentBranch(ctx)
				if err != nil {
					br = ""
				}
				br = strings.TrimSpace(br)
				w.post(func() {
					if e := w.gitBranches[k]; e != nil {
						e.loading = false
						e.fetchedAt = time.Now()
						if e.branch != br {
							e.branch = br
							w.changed()
						}
					}
				})
			}(key)
		}
	}
	return entry.branch
}

func gitTargetID(gt *gitTarget) string {
	if gt == nil {
		return "local"
	}
	switch gt.kind {
	case "ssh":
		return "ssh:" + gt.host
	case "wsl":
		return "wsl:" + gt.distro
	default:
		return "local"
	}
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
	if t := w.ActiveTab(); t != nil && t.Focused != nil {
		if ap, ok := t.Focused.Leaf.(*AgentSessionPane); ok && ap != nil {
			return w.cachedGitBranchFor(ap.TargetID, ap.CWD())
		}
	}
	return ""
}

func (w *Workspace) statusAgentChip(c *ui.Context, u *ui.Theme) {
	var blocked, working, done int
	var tip string
	for _, t := range w.Tabs {
		if t == nil {
			continue
		}
		for _, n := range t.Leaves() {
			ag := w.navAgentFor(t, n)
			if ag == nil {
				continue
			}
			switch ag.state {
			case "blocked":
				blocked++
				if tip == "" && ag.msg != "" {
					tip = stripInlineBackticks(ag.msg)
				}
			case "working":
				working++
				if tip == "" && ag.msg != "" {
					tip = stripInlineBackticks(ag.msg)
				}
			case "done":
				done++
				if tip == "" && ag.msg != "" {
					tip = stripInlineBackticks(ag.msg)
				}
			}
		}
	}
	if blocked == 0 && working == 0 && done == 0 {
		return
	}
	var col ui.Color
	var ic *ui.SVG
	var count int
	var summary string
	switch {
	case blocked > 0:
		col = theme.StatusBlocked(u)
		ic = icons.Lock
		count = blocked
		summary = i18n.T("gotta.status.agents_blocked", blocked)
	case working > 0:
		col = theme.StatusWorking(u)
		ic = icons.Sparkles
		count = working
		summary = i18n.T("gotta.status.agents_working", working)
	default:
		col = theme.StatusDone(u)
		ic = icons.Check
		count = done
		summary = i18n.T("gotta.status.agents_done", done)
	}
	if tip != "" {
		summary = stripInlineBackticks(summary) + " — " + tip
	}
	chip := ui.Row(c).Height(20).Padding(0, 6).Gap(4).Radius(theme.CurrentStyle().BadgeRadius).AlignItems(ui.Center).
		Background(col.Alpha(0.14)).Border(1, col.Alpha(0.30)).Cursor(ui.CursorPointer)
	if chip.Hovered() {
		chip = chip.Background(col.Alpha(0.24))
	}
	chip.Tooltip(stripInlineBackticks(summary)).Label(stripInlineBackticks(summary)).OnClick(func() {
		w.OpenOverviewPage()
	}).Children(func() {
		if working > 0 && blocked == 0 {
			ui.Spinner(c).Size(10, 10).TextColor(col)
		} else {
			ui.Icon(c, ic).Size(11, 11).TextColor(col).Shrink(0)
		}
		ui.Text(c, fmt.Sprintf("%d", count)).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(600).TextColor(col).SingleLine()
	})
}

func (w *Workspace) statusDaemonChip(c *ui.Context, u *ui.Theme) {
	localUp, bgCount, remoteHosts, _ := w.daemonStats()
	if !localUp && bgCount == 0 && remoteHosts == 0 {
		return
	}
	bg := theme.BadgeTeal(u).Alpha(0.14)
	bd := theme.BadgeTeal(u).Alpha(0.30)
	fg := theme.BadgeTeal(u)
	tip := i18n.T("gotta.daemon.chip_running")
	if bgCount > 0 {
		tip = i18n.T("gotta.daemon.chip_bg", bgCount)
	}
	if remoteHosts > 0 {
		tip += fmt.Sprintf(" · %d SSH", remoteHosts)
	}
	if extra := i18n.T("gotta.daemon.chip_tip"); extra != "" {
		tip += " — " + extra
	}
	chip := ui.Row(c).Height(20).Padding(0, 6).Gap(5).Radius(theme.CurrentStyle().BadgeRadius).AlignItems(ui.Center).
		Background(bg).Border(1, bd).Cursor(ui.CursorPointer)
	if chip.Hovered() {
		chip = chip.Background(theme.BadgeTeal(u).Alpha(0.24))
	}
	chip.Tooltip(tip).Label(tip).OnClick(func() {
		w.OpenOverviewPage()
	}).Children(func() {
		ui.Box(c).Size(6, 6).Radius(3).Background(fg).Shrink(0)
		if bgCount > 0 {
			ui.Row(c).Gap(2).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Icon(c, icons.Terminal).Size(11, 11).TextColor(fg)
				ui.Text(c, fmt.Sprintf("%d", bgCount)).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(600).TextColor(fg).SingleLine()
			})
		}
		if remoteHosts > 0 {
			ui.Row(c).Gap(2).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Icon(c, icons.Globe).Size(11, 11).TextColor(fg)
				ui.Text(c, fmt.Sprintf("%d", remoteHosts)).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(600).TextColor(fg).SingleLine()
			})
		}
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
