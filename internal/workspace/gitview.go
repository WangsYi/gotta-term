package workspace

import (
	"context"
	"fmt"
	pathpkg "path"
	"strings"

	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/gitcmd"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/settings"
	"gotta/internal/theme"
)

// The git sidebar's rendering: header + branch chip over Changes (the
// staged/unstaged/untracked lists and the commit box) or Log (the
// commit list). IDEA's Commit and Git tool windows collapsed into one
// panel. State and all git IO live in gitpanel.go / internal/gitcmd.

var (
	gitColMod   = ui.Hex("#e5c07b") // modified
	gitColAdd   = ui.Hex("#98c379") // added
	gitColDel   = ui.Hex("#e05561") // deleted/error
	gitColRen   = ui.Hex("#61afef") // renamed/copied
	gitColConf  = ui.Hex("#c678dd") // conflicted
	gitColMuted = ui.Hex("#6b7280")
)

func (w *Workspace) gitView(c *ui.Context, u *ui.Theme) {
	g := w.gitPanelFor()
	g.svc = c.Services()
	if g.pickOpen && g.pick != nil {
		g.pick.Drain()
	}
	g.sync()
	var chip ui.Element
	ui.Box(c).Fill().Clip().Background(theme.SidebarBg(u)).Children(func() {
		ui.Column(c).Fill().Children(func() {
			chip = g.header(c, u)
			g.body(c, u)
			g.outStrip(c, u)
		})
	})
	if chip.Valid() {
		ui.Popover(c, chip, &g.pickOpen, func() { g.pickerPanel(c, u) })
	}
}

// header is the title row: GIT, the folder chip that drops the folder
// tree, then refresh and the ⋯ git-ops menu. The chip is the tree's
// anchor, so it comes back to gitView.
func (g *gitPanel) header(c *ui.Context, u *ui.Theme) ui.Element {
	var chip ui.Element
	ui.Row(c).Padding(6, 10).Gap(4).AlignItems(ui.Center).Children(func() {
		ui.Text(c, i18n.T("gotta.git.title")).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600)
		chip = ui.Row(c).Gap(4).Padding(3, 7).Radius(6).AlignItems(ui.Center).
			Cursor(ui.CursorPointer).Tooltip(i18n.T("gotta.git.open_folder"))
		if chip.Hovered() {
			chip = chip.Background(theme.PillHover(u))
		}
		chip.OnClick(g.openPicker).Children(func() {
			ui.Icon(c, icons.FolderOpen).Size(12, 12).TextColor(u.TextMuted)
			ui.Text(c, g.folderLabel()).TextColor(u.Text).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(500).SingleLine().Ellipsis("…")
			ui.Icon(c, icons.ChevDown).Size(11, 11).TextColor(u.TextMuted)
		})
		ui.Box(c).Grow(1)
		if g.busy > 0 || g.stBusy || g.resolving {
			ui.Text(c, "…").TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeBadge))
		}
		g.iconBtn(c, u, icons.Refresh, i18n.T("file_tree.refresh"), func() {
			g.refreshStatus()
			g.refreshRefs()
			g.refreshLog()
		})
		syncCol := u.TextMuted
		if !g.pinned {
			syncCol = u.Accent
		}
		loc := ui.Row(c).Size(24, 24).Radius(6).Justify(ui.Center).AlignItems(ui.Center)
		if !g.pinned {
			loc = loc.Background(u.Accent.Alpha(0.14))
		} else if loc.Hovered() {
			loc = loc.Background(theme.PillHover(u))
		}
		loc.Children(func() {
			ui.Icon(c, icons.Locate).Size(13, 13).TextColor(syncCol)
		}).Cursor(ui.CursorPointer).Tooltip(i18n.T("gotta.git.follow_hint")).
			HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind != ui.InputPointerDown {
					return false
				}
				switch ev.Button {
				case 0:
					g.followNow()
				case 1:
					g.pinned = !g.pinned
					settings.Current().Set(func(v *settings.Values) { v.GitFollowPinned = g.pinned })
					if !g.pinned {
						g.followNow()
					}
					g.ws.changed()
				}
				return true
			})
		more := g.iconBtn(c, u, icons.More, "Git", nil)
		more.Menu(func(m *ui.Menu) { g.moreMenu(m) })
	})
	ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))
	return chip
}

// iconBtn is a small clickable icon; fn==nil leaves it for .Menu.
func (g *gitPanel) iconBtn(c *ui.Context, u *ui.Theme, icon *ui.SVG, tip string, fn func()) ui.Element {
	r := ui.Row(c).Size(24, 24).Radius(6).Justify(ui.Center).AlignItems(ui.Center).
		Tooltip(tip).Cursor(ui.CursorPointer)
	col := u.TextMuted
	if r.Hovered() {
		r = r.Background(theme.PillHover(u))
		col = u.Text
	}
	if fn != nil {
		r = r.OnClick(fn)
	}
	r.Children(func() {
		ui.Icon(c, icon).Size(13, 13).TextColor(col)
	})
	return r
}

// pickerPanel is the folder tree dropped from the header chip: the
// machine's folders, expandable, and a click on one binds the panel to
// it. Files show muted for context but are not choices; the ".." row
// re-roots the tree one level up, so a folder outside the current one
// is reachable without a typed path.
func (g *gitPanel) pickerPanel(c *ui.Context, u *ui.Theme) {
	if g.pick == nil || g.pickFS == nil {
		return
	}
	ui.Column(c).Width(320).Gap(2).Children(func() {
		ui.Row(c).Padding(2, 6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, g.pickRoot).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine().Ellipsis("…").Grow(1)
		})
		ui.Scroll(c).MaxHeight(320).Children(func() {
			if parent := g.pickFS.Dir(g.pickRoot); parent != "" && parent != g.pickRoot {
				row := ui.Row(c).Gap(4).Padding(2, 6).AlignItems(ui.Center).Cursor(ui.CursorPointer)
				if row.Hovered() {
					row = row.Background(u.Accent.Alpha(0.10))
				}
				row.Children(func() {
					ui.Box(c).Width(14)
					ui.Icon(c, icons.FolderOpen).Size(13, 13).TextColor(u.TextMuted)
					ui.Text(c, "..").FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted)
				}).OnClick(g.pickUp)
			}
			entries := g.pick.Visible()
			for _, ent := range entries {
				ent := ent
				if ent.Path == g.pick.Root && len(entries) > 1 {
					continue // the root's own row is the header
				}
				depth := g.pick.DepthOf(ent)
				row := ui.Row(c).Gap(4).Padding(2, 6).
					PaddingStart(6 + float32(depth)*12).AlignItems(ui.Center)
				if row.Hovered() && ent.Dir {
					row = row.Background(u.Accent.Alpha(0.10))
				}
				row.Children(func() {
					if ent.Dir {
						mark := "▸"
						if ent.Loaded {
							mark = "▾"
						}
						ui.Text(c, mark).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeBadge)).Width(14).
							Cursor(ui.CursorPointer).
							OnClick(func() {
								if ent.Loaded {
									g.pick.Collapse(ent.Path)
								} else {
									g.pick.Expand(ent.Path)
								}
								g.ws.changed()
							})
					} else {
						ui.Box(c).Width(14)
					}
					svg, colored := icons.ForFile(ent.Path, ent.Dir, ent.Loaded)
					if colored {
						ui.Image(c, svg).Width(14).Height(14)
					} else {
						ui.Icon(c, svg).Width(14).TextColor(u.TextMuted)
					}
					col := u.Text
					if !ent.Dir {
						col = u.TextMuted
					}
					ui.Text(c, ent.Name).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(col).SingleLine().Ellipsis("…")
				})
				if ent.Dir {
					row.Cursor(ui.CursorPointer).OnClick(func() { g.pickChoose(ent.Path) })
				}
			}
		})
	})
}

func (g *gitPanel) body(c *ui.Context, u *ui.Theme) {
	switch {
	case g.resolving:
		g.centerNote(c, u, i18n.T("gotta.git.resolving"))
	case g.noGit:
		g.centerNote(c, u, fmt.Sprintf(i18n.T("gotta.git.no_git"), g.cliLabel()))
	case g.notRepo:
		ui.Box(c).Grow(1).Center().Children(func() {
			ui.Column(c).Gap(10).AlignItems(ui.Center).Padding(12).Children(func() {
				ui.Icon(c, icons.GitBranch).Size(24, 24).TextColor(u.TextMuted)
				ui.Text(c, i18n.T("gotta.git.not_repo")).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeItem))
				if g.fsRoot != "" {
					ui.Text(c, g.fsRoot).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeBadge)).SingleLine().Ellipsis("…")
				}
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.PrimaryButton(c, i18n.T("gotta.git.init")).OnClick(func() {
						g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) {
							out, err := cli.Init(ctx)
							if err == nil {
								g.ws.post(func() { g.key = "" }) // rebind: it's a repo now
							}
							return out, err
						})
					})
					// A folder outside this one may well be the repo the
					// person meant: offer the tree without leaving the
					// panel.
					ui.Button(c, i18n.T("gotta.git.open_folder")).OnClick(g.openPicker)
				})
			})
		})
	case g.resErr != "":
		ui.Box(c).Grow(1).FillWidth().Center().Padding(14).Children(func() {
			ui.Column(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Text(c, g.resErr).FillWidth().TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption))
				ui.Button(c, i18n.T("gotta.git.open_folder")).OnClick(g.openPicker)
			})
		})
	case g.stErr != "" && g.st == nil:
		g.centerNote(c, u, g.stErr)
	default:
		g.branchRow(c, u)
		g.tabRow(c, u)
		if g.st != nil && g.st.Merging {
			ui.Row(c).Padding(4, 10).Gap(8).Background(gitColConf.Alpha(0.12)).AlignItems(ui.Center).Children(func() {
				ui.Text(c, i18n.T("gotta.git.merging")).TextColor(gitColConf).FontSize(fonts.Scale(fonts.SizeCaption)).Grow(1)
				ui.Text(c, i18n.T("gotta.git.merge_tool")).TextColor(u.Accent).FontSize(fonts.Scale(fonts.SizeCaption)).
					Cursor(ui.CursorPointer).OnClick(func() {
					if ch, ok := g.firstConflict(); ok {
						g.openMergeTool(ch)
					}
				})
				ui.Text(c, i18n.T("gotta.git.abort_short")).TextColor(u.Accent).FontSize(fonts.Scale(fonts.SizeCaption)).
					Cursor(ui.CursorPointer).OnClick(func() {
					g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) { return cli.Abort(ctx) })
				})
			})
		}
		switch {
		case g.todoOpen:
			g.rebaseView(c, u)
		case g.tab == 0:
			g.changesView(c, u)
		case g.tab == 2:
			g.branchesView(c, u)
		default:
			g.logView(c, u)
		}
	}
}

func (g *gitPanel) cliLabel() string {
	if g.cli != nil && g.cli.Label != "" {
		return " on " + g.cli.Label
	}
	return ""
}

func (g *gitPanel) centerNote(c *ui.Context, u *ui.Theme, s string) {
	ui.Box(c).Grow(1).Center().Padding(14).Children(func() {
		ui.Text(c, s).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeItem))
	})
}

// branchRow is the branch chip: name, ↑/↓ counts, upstream — click
// opens the branches popup.
func (g *gitPanel) branchRow(c *ui.Context, u *ui.Theme) {
	name := i18n.T("gotta.git.no_branch")
	upstream := ""
	var ahead, behind int
	if g.st != nil {
		upstream = g.st.Upstream
		ahead, behind = g.st.Ahead, g.st.Behind
		if g.st.Detached {
			oid := g.st.OID
			if len(oid) > 8 {
				oid = oid[:8]
			}
			name = i18n.T("gotta.git.detached") + " " + oid
		} else if g.st.Branch != "" {
			name = g.st.Branch
		}
	}
	row := ui.Row(c).Margin(6, 8, 2, 8).Padding(5, 8).Gap(6).Radius(7).AlignItems(ui.Center).
		Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
		Cursor(ui.CursorPointer).Tooltip(i18n.T("gotta.git.branches"))
	if row.Hovered() {
		row = row.Background(theme.PillHover(u))
	}
	row.Menu(func(m *ui.Menu) { g.branchMenu(m) }).Children(func() {
		ui.Icon(c, icons.GitBranch).Size(14, 14).TextColor(u.Accent)
		ui.Text(c, name).TextColor(u.Text).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(600).SingleLine()
		if ahead > 0 {
			ui.Text(c, fmt.Sprintf("↑%d", ahead)).TextColor(gitColAdd).FontSize(fonts.Scale(fonts.SizeCaption))
		}
		if behind > 0 {
			ui.Text(c, fmt.Sprintf("↓%d", behind)).TextColor(gitColDel).FontSize(fonts.Scale(fonts.SizeCaption))
		}
		ui.Box(c).Grow(1)
		if upstream != "" {
			ui.Text(c, upstream).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeBadge)).SingleLine().Ellipsis("…")
		}
	})
}

// tabRow is the Changes | Log | Branches segmented switcher.
func (g *gitPanel) tabRow(c *ui.Context, u *ui.Theme) {
	ui.Row(c).Margin(4, 8, 4, 8).Padding(2).Gap(2).Radius(7).
		Background(theme.TrayBg(u)).Children(func() {
		for i, key := range []string{"gotta.git.changes", "gotta.git.history", "gotta.git.branches_tab"} {
			i := i
			col := u.TextMuted
			tab := ui.Row(c).Grow(1).Padding(4, 6).Radius(5).Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer)
			if g.tab == i {
				col = u.Text
				tab = tab.Background(theme.TrayChip(u))
			} else if tab.Hovered() {
				tab = tab.Background(theme.PillHover(u))
				col = u.Text
			}
			tab.OnClick(func() {
				g.tab = i
				if i == 1 && g.commits == nil {
					g.refreshLog()
				}
				if i == 2 && g.branches == nil {
					g.refreshRefs()
				}
				g.ws.changed()
			}).Children(func() {
				ui.Text(c, i18n.T(key)).TextColor(col).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(500).SingleLine()
			})
		}
	})
}

// --- Changes --------------------------------------------------------------

// changesView lists the change groups then the commit box, IDEA's
// Commit tool window in miniature.
func (g *gitPanel) changesView(c *ui.Context, u *ui.Theme) {
	conf, staged, unstaged, untracked := groupsOf(g.st)
	ui.Scroll(c).Grow(1).ClipY().Children(func() {
		ui.Column(c).Children(func() {
			if len(conf) > 0 {
				g.group(c, u, "conf", i18n.T("gotta.git.conflicts"), conf, groupConf)
			}
			g.group(c, u, "staged", i18n.T("gotta.git.staged"), staged, groupStaged)
			g.group(c, u, "unstaged", i18n.T("gotta.git.unstaged"), unstaged, groupUnstaged)
			g.group(c, u, "untracked", i18n.T("gotta.git.untracked"), untracked, groupUntracked)
			if g.st != nil && len(g.st.Changes) == 0 {
				ui.Row(c).Padding(12).Children(func() {
					ui.Text(c, i18n.T("gotta.git.clean")).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption))
				})
			}
		})
	})
	g.commitArea(c, u)
}

type changeGroup int

const (
	groupStaged changeGroup = iota
	groupUnstaged
	groupUntracked
	groupConf
)

// groupsOf buckets the porcelain entries; a file staged and touched
// again (MM) lists under both, the way `git status -s` reads it.
func groupsOf(st *gitcmd.Status) (conf, staged, unstaged, untracked []gitcmd.Change) {
	if st == nil {
		return
	}
	for _, ch := range st.Changes {
		switch {
		case ch.Unmerged():
			conf = append(conf, ch)
		case ch.Untracked():
			untracked = append(untracked, ch)
		default:
			if ch.Staged() {
				staged = append(staged, ch)
			}
			if ch.Unstaged() {
				unstaged = append(unstaged, ch)
			}
		}
	}
	return
}

// group is a collapsible section: name + count on the header, file
// rows below, hover actions on the right.
func (g *gitPanel) group(c *ui.Context, u *ui.Theme, key, title string, list []gitcmd.Change, kind changeGroup) {
	collapsed := g.collapsed[key]
	head := ui.Row(c).Padding(4, 10).Gap(6).AlignItems(ui.Center).Cursor(ui.CursorPointer)
	head.Children(func() {
		mark := "▾"
		if collapsed {
			mark = "▸"
		}
		ui.Text(c, mark).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeBadge)).Width(12)
		ui.Text(c, title).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeBadge)).Bold()
		ui.Text(c, fmt.Sprintf("%d", len(list))).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeBadge))
		ui.Box(c).Grow(1)
		if head.Hovered() {
			g.groupActions(c, u, key, list, kind)
		}
	})
	head.OnClick(func() {
		g.collapsed[key] = !collapsed
		g.ws.changed()
	})
	if !collapsed {
		for _, ch := range list {
			g.changeRow(c, u, ch, kind)
		}
	}
}

// groupActions are the header's hover buttons.
func (g *gitPanel) groupActions(c *ui.Context, u *ui.Theme, key string, list []gitcmd.Change, kind changeGroup) {
	if len(list) == 0 {
		return
	}
	paths := func() []string {
		out := make([]string, len(list))
		for i, ch := range list {
			out[i] = ch.Path
		}
		return out
	}
	switch kind {
	case groupStaged:
		g.iconBtn(c, u, icons.ChevDown, i18n.T("gotta.git.unstage_all"), func() {
			g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) { return cli.UnstageAll(ctx) })
		})
	case groupUnstaged:
		g.iconBtn(c, u, icons.Plus, i18n.T("gotta.git.stage_all"), func() { g.stagePaths(paths()) })
		g.iconBtn(c, u, icons.Trash, i18n.T("gotta.git.discard_all"), func() { g.discardAll() })
	case groupUntracked:
		g.iconBtn(c, u, icons.Plus, i18n.T("gotta.git.stage_all"), func() { g.stagePaths(paths()) })
	case groupConf:
		g.iconBtn(c, u, icons.Close, i18n.T("gotta.git.abort"), func() {
			g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) { return cli.Abort(ctx) })
		})
	}
}

// statusBadge renders the one-letter change marker, IDEA's colored
// file-status letter.
func statusBadge(c *ui.Context, ch gitcmd.Change, kind changeGroup) {
	l := ch.Letter()
	col := gitColMuted
	switch l {
	case 'M', 'T':
		col = gitColMod
	case 'A', '?':
		col = gitColAdd
	case 'D':
		col = gitColDel
	case 'R', 'C':
		col = gitColRen
	case 'U':
		col = gitColConf
	}
	txt := string(l)
	if kind == groupConf {
		txt = "U"
	}
	ui.Text(c, txt).TextColor(col).FontSize(fonts.Scale(fonts.SizeBadge)).Bold().Width(14)
}

// changeRow is one changed file: badge, icon, name, hover actions,
// click for diff, right-click for the full menu.
func (g *gitPanel) changeRow(c *ui.Context, u *ui.Theme, ch gitcmd.Change, kind changeGroup) {
	row := ui.Row(c).Margin(1, 6).Padding(4, 8).PaddingStart(14).Gap(6).Radius(6).AlignItems(ui.Center).Cursor(ui.CursorPointer)
	if g.sel == ch.Path {
		row = row.Background(theme.PillActive(u))
	} else if row.Hovered() {
		row = row.Background(theme.PillHover(u))
	}
	row.Children(func() {
		mark := "☐"
		col := u.TextMuted
		if g.checked[ch.Path] {
			mark, col = "☑", u.Accent
		}
		ui.Text(c, mark).TextColor(col).FontSize(fonts.Scale(fonts.SizeCaption)).Width(14).Cursor(ui.CursorPointer).
			OnClick(func() {
				g.checked[ch.Path] = !g.checked[ch.Path]
				g.ws.changed()
			})
		statusBadge(c, ch, kind)
		if svg, colored := icons.ForFile(ch.Path, false, false); svg != nil {
			if colored {
				ui.Image(c, svg).Width(14).Height(14)
			} else {
				ui.Icon(c, svg).Width(14).TextColor(u.TextMuted)
			}
		}
		name := pathpkg.Base(ch.Path)
		dir := pathpkg.Dir(ch.Path)
		ui.Text(c, name).TextColor(u.Text).FontSize(fonts.Scale(fonts.SizeItem)).SingleLine()
		if ch.Orig != "" {
			ui.Text(c, "← "+ch.Orig).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeBadge)).SingleLine()
		}
		ui.Box(c).Grow(1)
		if dir != "." {
			ui.Text(c, dir).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeBadge)).SingleLine().Ellipsis("…")
		}
		if row.Hovered() {
			g.rowActions(c, u, ch, kind)
		}
	})
	row.OnClick(func() {
		g.sel = ch.Path
		g.openDiff(ch, kind == groupStaged)
		g.ws.changed()
	})
	row.PopoverMenu(func(m *ui.Menu) {
		g.sel = ch.Path
		g.changeMenu(m, ch, kind)
	})
}

// rowActions are a row's hover buttons, matching the group's verbs.
func (g *gitPanel) rowActions(c *ui.Context, u *ui.Theme, ch gitcmd.Change, kind changeGroup) {
	switch kind {
	case groupStaged:
		g.iconBtn(c, u, icons.ChevDown, i18n.T("gotta.git.unstage"), func() { g.unstage(ch) })
	case groupUnstaged:
		g.iconBtn(c, u, icons.Plus, i18n.T("gotta.git.stage"), func() { g.stage(ch) })
		g.iconBtn(c, u, icons.Trash, i18n.T("gotta.git.discard"), func() { g.discard(ch) })
	case groupUntracked:
		g.iconBtn(c, u, icons.Plus, i18n.T("gotta.git.stage"), func() { g.stage(ch) })
		g.iconBtn(c, u, icons.Trash, i18n.T("gotta.git.delete"), func() { g.clean(ch) })
	case groupConf:
		g.iconBtn(c, u, icons.GitBranch, i18n.T("gotta.git.merge_tool"), func() { g.openMergeTool(ch) })
		g.iconBtn(c, u, icons.Check, i18n.T("gotta.git.mark_resolved"), func() {
			g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) {
				return cli.MarkResolved(ctx, ch.Path)
			})
		})
	}
}

// commitArea is the message field plus Commit / ⋯ (amend, push).
func (g *gitPanel) commitArea(c *ui.Context, u *ui.Theme) {
	ui.Box(c).Height(1).FillWidth().Background(theme.ChromeDivider(u))
	ui.Column(c).Padding(10, 10).Gap(8).Children(func() {
		ui.Box(c).FillWidth().Radius(7).Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).Padding(4).Children(func() {
			ui.TextArea(c, &g.msg).FillWidth().Height(54).
				Placeholder(i18n.T("gotta.git.msg_placeholder")).FontSize(fonts.Scale(fonts.SizeItem))
		})
		if n := len(g.checkedPaths()); n > 0 {
			ui.Button(c, fmt.Sprintf(i18n.T("gotta.git.commit_checked"), n)).FillWidth().
				OnClick(func() { g.commitChecked(g.msg, false) })
		}
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			canCommit := g.st != nil && (len(stagedOf(g.st)) > 0 || g.st.OID != "")
			ui.PrimaryButton(c, i18n.T("gotta.git.commit")).Grow(1).
				Disabled(!canCommit || g.busy > 0).
				OnClick(func() { g.commit(false, false) })
			more := ui.Row(c).Size(28, 28).Radius(6).Justify(ui.Center).AlignItems(ui.Center).
				Border(1, theme.CardBorder(u)).Cursor(ui.CursorPointer)
			if more.Hovered() {
				more = more.Background(theme.PillHover(u))
			}
			more.Children(func() {
				ui.Icon(c, icons.More).Size(14, 14).TextColor(u.TextMuted)
			})
			more.Menu(func(m *ui.Menu) {
				if m.Item(i18n.T("gotta.git.amend")).Chosen() {
					g.commit(true, false)
				}
				if m.Item(i18n.T("gotta.git.commit_push")).Chosen() {
					g.commit(false, true)
				}
			})
		})
	})
}

func stagedOf(st *gitcmd.Status) []gitcmd.Change {
	var out []gitcmd.Change
	for _, ch := range st.Changes {
		if ch.Staged() {
			out = append(out, ch)
		}
	}
	return out
}

// --- Branches ---------------------------------------------------------------

// branchesView lists local and remote branches — IDEA's Branches
// tool window: rows expose the full per-branch action set.
func (g *gitPanel) branchesView(c *ui.Context, u *ui.Theme) {
	cur := ""
	if g.st != nil {
		cur = g.st.Branch
	}
	var locals, remotes []gitcmd.Branch
	for _, b := range g.branches {
		if b.Remote {
			remotes = append(remotes, b)
		} else {
			locals = append(locals, b)
		}
	}
	ui.Scroll(c).Grow(1).ClipY().Children(func() {
		ui.Column(c).Children(func() {
			// New branch row, IDEA's "+ New Branch" header action.
			newRow := ui.Row(c).Padding(3, 12).Gap(6).AlignItems(ui.Center).Cursor(ui.CursorPointer)
			if newRow.Hovered() {
				newRow = newRow.Background(u.Accent.Alpha(0.10))
			}
			newRow.Children(func() {
				ui.Icon(c, icons.Plus).Size(12, 12).TextColor(u.Accent)
				ui.Text(c, i18n.T("gotta.git.new_branch")).TextColor(u.Accent).FontSize(fonts.Scale(fonts.SizeCaption))
			}).OnClick(func() {
				g.ws.promptText(i18n.T("gotta.git.branch_title"), i18n.T("gotta.git.branch_name_ph"), i18n.T("gotta.git.create"), func(name string) {
					g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) { return cli.NewBranch(ctx, name, "") })
				})
			})
			ui.Row(c).Padding(2, 12).Children(func() {
				ui.Text(c, i18n.T("gotta.git.local_branches")).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeBadge)).Bold()
			})
			for _, b := range locals {
				g.branchEntry(c, u, b, cur, false)
			}
			if len(remotes) > 0 {
				ui.Box(c).Height(6)
				ui.Row(c).Padding(2, 12).Children(func() {
					ui.Text(c, i18n.T("gotta.git.remote_branches")).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeBadge)).Bold()
				})
				for _, b := range remotes {
					g.branchEntry(c, u, b, cur, true)
				}
			}
		})
	})
}

// branchEntry: icon, name, track info; click checks out (locals),
// right-click opens the shared per-branch menu.
func (g *gitPanel) branchEntry(c *ui.Context, u *ui.Theme, b gitcmd.Branch, cur string, remote bool) {
	row := ui.Row(c).Margin(1, 6).Padding(4, 10).PaddingStart(16).Gap(6).Radius(6).AlignItems(ui.Center).Cursor(ui.CursorPointer)
	isCur := !remote && b.Name == cur
	if isCur {
		row = row.Background(theme.PillActive(u))
	} else if row.Hovered() {
		row = row.Background(theme.PillHover(u))
	}
	row.Children(func() {
		if isCur {
			ui.Icon(c, icons.Check).Size(12, 12).TextColor(gitColAdd)
		}
		nameCol := u.Text
		if remote {
			nameCol = u.TextMuted
		}
		ui.Text(c, b.Name).TextColor(nameCol).FontSize(fonts.Scale(fonts.SizeCaption)).SingleLine()
		if b.Track != "" {
			ui.Text(c, b.Track).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeBadge)).SingleLine()
		}
		ui.Box(c).Grow(1)
		if row.Hovered() && !remote && !isCur {
			g.iconBtn(c, u, icons.Check, i18n.T("gotta.git.checkout"), func() {
				g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) { return cli.Switch(ctx, b.Name) })
			})
			g.iconBtn(c, u, icons.Trash, i18n.T("gotta.git.delete"), func() {
				g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) {
					return cli.DeleteBranch(ctx, b.Name, false)
				})
			})
		}
	})
	row.OnClick(func() {
		if remote {
			g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) { return cli.Track(ctx, b.Name) })
			return
		}
		if !isCur {
			g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) { return cli.Switch(ctx, b.Name) })
		}
	})
	row.PopoverMenu(func(m *ui.Menu) {
		if remote {
			g.remoteBranchActions(m, b)
		} else {
			g.localBranchActions(m, b, cur)
		}
	})
}

// --- Log -------------------------------------------------------------------

// logView lists commits; a click expands the file list, a right-click
// opens the commit's menu.
func (g *gitPanel) logView(c *ui.Context, u *ui.Theme) {
	// Branch scope chip — GitLens/IDEA's log filter: all refs, HEAD, or
	// one branch's history.
	ui.Row(c).Padding(3, 10).Gap(6).AlignItems(ui.Center).Children(func() {
		name := i18n.T("gotta.git.scope_all")
		if g.logScope == "HEAD" {
			name = i18n.T("gotta.git.scope_head")
		} else if g.logScope != "" {
			name = g.logScope
		}
		chip := ui.Row(c).Gap(4).AlignItems(ui.Center).Padding(2, 7).Radius(4).Border(1, theme.ChromeDivider(u)).Cursor(ui.CursorPointer)
		if chip.Hovered() {
			chip = chip.Background(u.Accent.Alpha(0.12))
		}
		chip.Children(func() {
			ui.Icon(c, icons.GitBranch).Size(12, 12).TextColor(u.TextMuted)
			ui.Text(c, name).TextColor(u.Text).FontSize(fonts.Scale(fonts.SizeCaption)).SingleLine()
			ui.Icon(c, icons.ChevDown).Size(10, 10).TextColor(u.TextMuted)
		})
		chip.Menu(func(m *ui.Menu) {
			if m.Item(i18n.T("gotta.git.scope_all")).Checked(g.logScope == "").Chosen() {
				g.logScope = ""
				g.refreshLog()
			}
			if m.Item(i18n.T("gotta.git.scope_head")).Checked(g.logScope == "HEAD").Chosen() {
				g.logScope = "HEAD"
				g.refreshLog()
			}
			m.Separator()
			for _, b := range g.branches {
				b := b
				if m.Item(b.Name).Checked(g.logScope == b.Name).Chosen() {
					g.logScope = b.Name
					g.refreshLog()
				}
			}
		})
	})
	ui.Scroll(c).Grow(1).ClipY().Children(func() {
		ui.Column(c).Children(func() {
			if g.logErr != "" && len(g.commits) == 0 {
				ui.Row(c).Padding(12).Children(func() {
					ui.Text(c, g.logErr).TextColor(gitColDel).FontSize(fonts.Scale(fonts.SizeCaption))
				})
			}
			if len(g.commits) == 0 && g.logErr == "" {
				ui.Row(c).Padding(12).Children(func() {
					ui.Text(c, i18n.T("gotta.git.no_commits")).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption))
				})
			}
			for i, cm := range g.commits {
				gr := graphRow{n: 1, node: 0}
				if i < len(g.graph) {
					gr = g.graph[i]
				}
				g.commitRow(c, u, cm, gr)
			}
		})
	})
}

func (g *gitPanel) commitRow(c *ui.Context, u *ui.Theme, cm gitcmd.Commit, gr graphRow) {
	expanded, open := g.expanded[cm.SHA]
	// Stretch, not Center: the graph strip fills the row as laid out —
	// its lanes must run through expanded file lists, not stop at a
	// fixed height parked in the middle.
	row := ui.Row(c).AlignItems(ui.Stretch).Radius(6).Margin(0, 4)
	if g.sel == "sha:"+cm.SHA {
		row = row.Background(theme.PillActive(u))
	} else if row.Hovered() {
		row = row.Background(theme.PillHover(u))
	}
	mono := fonts.MonoStack(settings.Current().Values().FontName)
	row.Children(func() {
		graphStrip(c, gr)
		col := ui.Column(c).Grow(1).Padding(3, 10).PaddingStart(0).Gap(2)
		col.Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				mark := "▸"
				if open {
					mark = "▾"
				}
				ui.Text(c, mark).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeBadge)).Width(12)
				ui.Text(c, cm.Short).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeBadge)).Font(mono).SingleLine()
				for _, r := range cm.Refs {
					g.refChip(c, u, r)
				}
				ui.Text(c, cm.Subject).TextColor(u.Text).FontSize(fonts.Scale(fonts.SizeItem)).SingleLine().Ellipsis("…").Grow(1)
			})
			ui.Row(c).PaddingStart(16).Gap(6).Children(func() {
				ui.Text(c, cm.Author+" · "+cm.When).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeBadge)).SingleLine().Ellipsis("…")
			})
			if open {
				if expanded == nil {
					ui.Row(c).PaddingStart(16).Children(func() {
						ui.Text(c, "…").TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption))
					})
				} else {
					for _, cf := range expanded {
						g.commitFileRow(c, u, cm, cf)
					}
				}
			}
		})
	})
	row.OnClick(func() {
		g.sel = "sha:" + cm.SHA
		g.toggleCommit(cm.SHA)
	})
	row.PopoverMenu(func(m *ui.Menu) { g.commitMenu(m, cm) })
}

// refChip draws a decoration pill: HEAD green, branches accent, tags
// yellow, remotes muted — a compact stand-in for the log graph.
func (g *gitPanel) refChip(c *ui.Context, u *ui.Theme, r string) {
	col := u.Accent
	name := r
	switch {
	case strings.HasPrefix(r, "HEAD"):
		col = gitColAdd
		name = strings.TrimPrefix(r, "HEAD -> ")
	case strings.HasPrefix(r, "tag:"):
		col = gitColMod
		name = strings.TrimPrefix(r, "tag: ")
	case strings.Contains(r, "/"):
		col = u.TextMuted
	}
	ui.Row(c).Padding(0, 4).Radius(3).Background(col.Alpha(0.15)).AlignItems(ui.Center).Children(func() {
		ui.Text(c, name).TextColor(col).FontSize(fonts.Scale(fonts.SizeBadge)).SingleLine()
	})
}

// commitFileRow is one file inside an expanded commit.
func (g *gitPanel) commitFileRow(c *ui.Context, u *ui.Theme, cm gitcmd.Commit, cf gitcmd.CommitFile) {
	row := ui.Row(c).Padding(2, 0).PaddingStart(16).Gap(6).AlignItems(ui.Center)
	if row.Hovered() {
		row = row.Background(u.Accent.Alpha(0.10))
	}
	row.Children(func() {
		ch := gitcmd.Change{Path: cf.Path, X: cf.Status, Y: '.'}
		statusBadge(c, ch, groupStaged)
		ui.Text(c, cf.Path).TextColor(u.Text).FontSize(fonts.Scale(fonts.SizeCaption)).SingleLine().Ellipsis("…").Grow(1)
	})
	row.Cursor(ui.CursorPointer).OnClick(func() { g.openCommitDiff(cm.SHA, cm.Subject, cf) })
	row.PopoverMenu(func(m *ui.Menu) {
		if m.Item(i18n.T("gotta.git.show_diff")).Chosen() {
			g.openCommitDiff(cm.SHA, cm.Subject, cf)
		}
	})
}

// --- menus ------------------------------------------------------------------

// moreMenu is the header ⋯: remote ops, stash, tags.
// rebaseView renders the interactive-rebase todo editor: one row per
// commit with an action picker and reorder arrows, like git's todo
// file edited in a dialog.
func (g *gitPanel) rebaseView(c *ui.Context, u *ui.Theme) {
	ui.Row(c).Padding(4, 10).Gap(8).Background(u.Surface).AlignItems(ui.Center).Children(func() {
		ui.Text(c, fmt.Sprintf(i18n.T("gotta.git.rebase_n"), g.todoN)).Bold().FontSize(fonts.Scale(fonts.SizeItem)).Grow(1)
		ui.Text(c, "✕").TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption)).Cursor(ui.CursorPointer).
			OnClick(func() { g.todoOpen = false; g.ws.changed() })
	})
	if g.todoErr != "" {
		g.centerNote(c, u, g.todoErr)
		return
	}
	if g.todo == nil {
		g.centerNote(c, u, "…")
		return
	}
	ui.Scroll(c).Grow(1).ClipY().Children(func() {
		ui.Column(c).Children(func() {
			for i := range g.todo {
				g.todoRow(c, u, i)
			}
		})
	})
	ui.Box(c).Height(1).FillWidth().Background(theme.ChromeDivider(u))
	ui.Row(c).Padding(6, 12).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Grow(1)
		ui.Button(c, i18n.T("common.cancel")).OnClick(func() { g.todoOpen = false; g.ws.changed() })
		ui.PrimaryButton(c, i18n.T("gotta.git.start_rebase")).OnClick(func() { g.applyRebase() })
	})
}

// todoRow is one editable todo line: action menu, sha, subject,
// reorder arrows.
func (g *gitPanel) todoRow(c *ui.Context, u *ui.Theme, i int) {
	it := &g.todo[i]
	mono := fonts.MonoStack(settings.Current().Values().FontName)
	row := ui.Row(c).Padding(3, 10).Gap(8).AlignItems(ui.Center)
	row.Children(func() {
		act := ui.Row(c).Padding(1, 6).Radius(3).Cursor(ui.CursorPointer)
		if act.Hovered() {
			act = act.Background(u.Accent.Alpha(0.18))
		}
		act.Children(func() {
			ui.Text(c, it.Action).TextColor(u.Accent).FontSize(fonts.Scale(fonts.SizeCaption)).Width(54).Bold()
		})
		act.Menu(func(m *ui.Menu) {
			for _, a := range []string{"pick", "squash", "fixup", "drop", "edit"} {
				a := a
				if m.Item(a).Chosen() {
					it.Action = a
					g.ws.changed()
				}
			}
		})
		ui.Text(c, it.Short).Font(mono).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeBadge))
		ui.Text(c, it.Subject).TextColor(u.Text).FontSize(fonts.Scale(fonts.SizeCaption)).SingleLine().Ellipsis("…").Grow(1)
		mv := func(dir int, tip string, fn func()) {
			b := ui.Text(c, tip).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption)).Cursor(ui.CursorPointer)
			b.OnClick(fn)
		}
		if i > 0 {
			mv(-1, "↑", func() { g.todo[i-1], g.todo[i] = g.todo[i], g.todo[i-1]; g.ws.changed() })
		}
		if i < len(g.todo)-1 {
			mv(1, "↓", func() { g.todo[i], g.todo[i+1] = g.todo[i+1], g.todo[i]; g.ws.changed() })
		}
	})
}

func (g *gitPanel) moreMenu(m *ui.Menu) {
	w := g.ws
	if m.Item(i18n.T("gotta.git.open_folder")).Chosen() {
		g.openPicker()
	}
	m.Separator()
	if m.Item(i18n.T("gotta.git.fetch")).Chosen() {
		g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) { return cli.Fetch(ctx) })
	}
	m.Submenu(i18n.T("gotta.git.pull"), func(sm *ui.Menu) {
		if sm.Item(i18n.T("gotta.git.pull")).Chosen() {
			g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) { return cli.Pull(ctx, false, false) })
		}
		if sm.Item(i18n.T("gotta.git.pull_rebase")).Chosen() {
			g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) { return cli.Pull(ctx, true, false) })
		}
		if sm.Item(i18n.T("gotta.git.pull_ff")).Chosen() {
			g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) { return cli.Pull(ctx, false, true) })
		}
	})
	if m.Item(i18n.T("gotta.git.push")).Chosen() {
		g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) {
			return cli.Push(ctx, g.st == nil || g.st.Upstream == "")
		})
	}
	m.Separator()
	if m.Item(i18n.T("gotta.git.rebase_i")).Chosen() {
		g.openRebase(15)
	}
	m.Separator()
	if m.Item(i18n.T("gotta.git.stash")).Chosen() {
		w.promptText(i18n.T("gotta.git.stash_title"), i18n.T("gotta.git.stash_msg_ph"), i18n.T("gotta.git.stash"), func(msg string) {
			g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) { return cli.StashPush(ctx, msg, true) })
		})
	}
	m.Submenu(i18n.T("gotta.git.stashes"), func(sm *ui.Menu) {
		if len(g.stashes) == 0 {
			sm.Item(i18n.T("gotta.git.stash_empty")).Disabled(true)
		}
		for _, s := range g.stashes {
			s := s
			sm.Submenu(stashLabel(s), func(m2 *ui.Menu) {
				if m2.Item(i18n.T("gotta.git.stash_apply")).Chosen() {
					g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) { return cli.StashApply(ctx, s.Ref) })
				}
				if m2.Item(i18n.T("gotta.git.stash_pop")).Chosen() {
					g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) { return cli.StashPop(ctx, s.Ref) })
				}
				if m2.Item(i18n.T("gotta.git.stash_drop")).Chosen() {
					g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) { return cli.StashDrop(ctx, s.Ref) })
				}
			})
		}
	})
	m.Separator()
	if m.Item(i18n.T("gotta.git.tag")).Chosen() {
		w.promptText(i18n.T("gotta.git.tag_title"), i18n.T("gotta.git.tag_name_ph"), i18n.T("gotta.git.tag_do"), func(name string) {
			g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) { return cli.Tag(ctx, name, "HEAD") })
		})
	}
	if m.Item(i18n.T("gotta.git.abort")).Chosen() {
		g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) { return cli.Abort(ctx) })
	}
}

func stashLabel(s gitcmd.Stash) string {
	msg := s.Msg
	if len(msg) > 40 {
		msg = msg[:40] + "…"
	}
	return msg
}

// branchMenu is the branch chip's popup, IDEA's Branches popup
// structure: create/rename/checkout-revision on top, then each local
// and remote branch as a submenu with its full action set.
func (g *gitPanel) branchMenu(m *ui.Menu) {
	w := g.ws
	cur := ""
	if g.st != nil {
		cur = g.st.Branch
	}
	op := func(fn func(ctx context.Context, cli *gitcmd.Client) (string, error)) { g.op(fn) }
	if m.Item(i18n.T("gotta.git.new_branch")).Chosen() {
		w.promptText(i18n.T("gotta.git.branch_title"), i18n.T("gotta.git.branch_name_ph"), i18n.T("gotta.git.create"), func(name string) {
			op(func(ctx context.Context, cli *gitcmd.Client) (string, error) { return cli.NewBranch(ctx, name, "") })
		})
	}
	if cur != "" && m.Item(i18n.T("gotta.git.rename_branch")).Chosen() {
		w.promptText(i18n.T("gotta.git.rename_title"), cur, i18n.T("gotta.git.rename_do"), func(name string) {
			op(func(ctx context.Context, cli *gitcmd.Client) (string, error) { return cli.RenameBranch(ctx, cur, name) })
		})
	}
	if m.Item(i18n.T("gotta.git.checkout_rev")).Chosen() {
		w.promptText(i18n.T("gotta.git.checkout_rev"), "HEAD, tag, sha…", i18n.T("gotta.git.checkout"), func(rev string) {
			op(func(ctx context.Context, cli *gitcmd.Client) (string, error) { return cli.CheckoutSHA(ctx, rev) })
		})
	}
	m.Separator()
	var locals, remotes []gitcmd.Branch
	for _, b := range g.branches {
		if b.Remote {
			remotes = append(remotes, b)
		} else {
			locals = append(locals, b)
		}
	}
	for _, b := range locals {
		b := b
		title := b.Name + b.Track
		if b.Name == cur {
			title = "✓ " + title
		}
		m.Submenu(title, func(sm *ui.Menu) { g.localBranchActions(sm, b, cur) })
	}
	if len(remotes) > 0 {
		m.Separator()
		for _, b := range remotes {
			b := b
			m.Submenu(b.Name, func(sm *ui.Menu) { g.remoteBranchActions(sm, b) })
		}
	}
}

// localBranchActions is the shared action set of one local branch —
// used by the branch popup's submenus and the Branches tab's row menus.
func (g *gitPanel) localBranchActions(sm *ui.Menu, b gitcmd.Branch, cur string) {
	w := g.ws
	op := func(fn func(ctx context.Context, cli *gitcmd.Client) (string, error)) { g.op(fn) }
	if b.Name != cur && sm.Item(i18n.T("gotta.git.checkout")).Chosen() {
		op(func(ctx context.Context, cli *gitcmd.Client) (string, error) { return cli.Switch(ctx, b.Name) })
	}
	if sm.Item(i18n.T("gotta.git.new_from")).Chosen() {
		w.promptText(i18n.T("gotta.git.branch_title"), b.Name+"-", i18n.T("gotta.git.create"), func(name string) {
			op(func(ctx context.Context, cli *gitcmd.Client) (string, error) { return cli.NewBranch(ctx, name, b.Name) })
		})
	}
	sm.Separator()
	if b.Name != cur && sm.Item(i18n.T("gotta.git.merge_x")).Chosen() {
		op(func(ctx context.Context, cli *gitcmd.Client) (string, error) { return cli.Merge(ctx, b.Name) })
	}
	if b.Name != cur && sm.Item(i18n.T("gotta.git.rebase_x")).Chosen() {
		op(func(ctx context.Context, cli *gitcmd.Client) (string, error) { return cli.Rebase(ctx, b.Name) })
	}
	sm.Separator()
	if sm.Item(i18n.T("gotta.git.push")).Chosen() {
		op(func(ctx context.Context, cli *gitcmd.Client) (string, error) { return cli.PushBranch(ctx, b.Name) })
	}
	if sm.Item(i18n.T("gotta.git.copy_name")).Chosen() {
		w.svc.WriteClipboard(b.Name)
	}
	if b.Name != cur && sm.Item(i18n.T("gotta.git.delete")).Chosen() {
		w.ask = &confirmAsk{
			open:    true,
			title:   i18n.T("gotta.git.delete_branch"),
			message: fmt.Sprintf(i18n.T("gotta.git.delete_branch_msg"), b.Name),
			confirm: i18n.T("gotta.git.delete"),
			danger:  true,
			onYes: func() {
				op(func(ctx context.Context, cli *gitcmd.Client) (string, error) {
					return cli.DeleteBranch(ctx, b.Name, false)
				})
			},
		}
	}
}

// remoteBranchActions mirrors localBranchActions for remote refs.
func (g *gitPanel) remoteBranchActions(sm *ui.Menu, b gitcmd.Branch) {
	w := g.ws
	op := func(fn func(ctx context.Context, cli *gitcmd.Client) (string, error)) { g.op(fn) }
	if sm.Item(i18n.T("gotta.git.track_checkout")).Chosen() {
		op(func(ctx context.Context, cli *gitcmd.Client) (string, error) { return cli.Track(ctx, b.Name) })
	}
	if sm.Item(i18n.T("gotta.git.new_from")).Chosen() {
		w.promptText(i18n.T("gotta.git.branch_title"), "", i18n.T("gotta.git.create"), func(name string) {
			op(func(ctx context.Context, cli *gitcmd.Client) (string, error) { return cli.NewBranch(ctx, name, b.Name) })
		})
	}
	if sm.Item(i18n.T("gotta.git.merge_x")).Chosen() {
		op(func(ctx context.Context, cli *gitcmd.Client) (string, error) { return cli.Merge(ctx, b.Name) })
	}
	if sm.Item(i18n.T("gotta.git.copy_name")).Chosen() {
		w.svc.WriteClipboard(b.Name)
	}
	if sm.Item(i18n.T("gotta.git.delete_remote")).Chosen() {
		host, name, _ := strings.Cut(b.Name, "/")
		w.ask = &confirmAsk{
			open:    true,
			title:   i18n.T("gotta.git.delete_remote"),
			message: fmt.Sprintf(i18n.T("gotta.git.delete_remote_msg"), b.Name),
			confirm: i18n.T("gotta.git.delete"),
			danger:  true,
			onYes: func() {
				op(func(ctx context.Context, cli *gitcmd.Client) (string, error) {
					return cli.DeleteRemoteBranch(ctx, host, name)
				})
			},
		}
	}
}

// changeMenu is a file row's context menu.
func (g *gitPanel) changeMenu(m *ui.Menu, ch gitcmd.Change, kind changeGroup) {
	switch kind {
	case groupConf:
		if m.Item(i18n.T("gotta.git.merge_tool")).Chosen() {
			g.openMergeTool(ch)
		}
		m.Separator()
		if m.Item(i18n.T("gotta.git.resolve_ours")).Chosen() {
			g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) {
				return cli.ResolveConflict(ctx, ch.Path, "ours")
			})
		}
		if m.Item(i18n.T("gotta.git.resolve_theirs")).Chosen() {
			g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) {
				return cli.ResolveConflict(ctx, ch.Path, "theirs")
			})
		}
		if m.Item(i18n.T("gotta.git.mark_resolved")).Chosen() {
			g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) {
				return cli.MarkResolved(ctx, ch.Path)
			})
		}
		m.Separator()
	case groupStaged:
		if m.Item(i18n.T("gotta.git.unstage")).Chosen() {
			g.unstage(ch)
		}
	case groupUntracked:
		if m.Item(i18n.T("gotta.git.stage")).Chosen() {
			g.stage(ch)
		}
		if m.Item(i18n.T("gotta.git.delete")).Chosen() {
			g.clean(ch)
		}
	default:
		if m.Item(i18n.T("gotta.git.stage")).Chosen() {
			g.stage(ch)
		}
		if m.Item(i18n.T("gotta.git.discard")).Chosen() {
			g.discard(ch)
		}
	}
	if kind != groupConf {
		if m.Item(i18n.T("gotta.git.show_diff")).Chosen() {
			g.openDiff(ch, kind == groupStaged)
		}
	}
	if m.Item(i18n.T("gotta.git.open_file")).Chosen() {
		g.openFile(ch.Path)
	}
	if !ch.Untracked() && m.Item(i18n.T("gotta.git.blame")).Chosen() {
		g.openBlame(ch)
	}
	m.Separator()
	if m.Item(i18n.T("terminal.menu.copy_path")).Chosen() {
		g.ws.svc.WriteClipboard(g.abs(ch.Path))
	}
	if kind != groupStaged {
		if m.Item(i18n.T("gotta.git.ignore")).Chosen() {
			g.ignore(ch)
		}
	}
}

// commitMenu is a log row's context menu — IDEA's Git Log actions.
func (g *gitPanel) commitMenu(m *ui.Menu, cm gitcmd.Commit) {
	w := g.ws
	if m.Item(i18n.T("gotta.git.copy_sha")).Chosen() {
		w.svc.WriteClipboard(cm.SHA)
	}
	if m.Item(i18n.T("gotta.git.checkout_rev")).Chosen() {
		g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) { return cli.CheckoutSHA(ctx, cm.SHA) })
	}
	if m.Item(i18n.T("gotta.git.new_branch_here")).Chosen() {
		w.promptText(i18n.T("gotta.git.branch_title"), i18n.T("gotta.git.branch_name_ph"), i18n.T("gotta.git.create"), func(name string) {
			g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) { return cli.NewBranch(ctx, name, cm.SHA) })
		})
	}
	if m.Item(i18n.T("gotta.git.tag")).Chosen() {
		w.promptText(i18n.T("gotta.git.tag_title"), i18n.T("gotta.git.tag_name_ph"), i18n.T("gotta.git.tag_do"), func(name string) {
			g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) { return cli.Tag(ctx, name, cm.SHA) })
		})
	}
	m.Separator()
	if m.Item(i18n.T("gotta.git.revert")).Chosen() {
		g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) { return cli.Revert(ctx, cm.SHA) })
	}
	if m.Item(i18n.T("gotta.git.cherry")).Chosen() {
		g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) { return cli.CherryPick(ctx, cm.SHA) })
	}
	if g.st != nil && cm.SHA == g.st.OID {
		if m.Item(i18n.T("gotta.git.reword")).Chosen() {
			w.promptText(i18n.T("gotta.git.reword"), i18n.T("gotta.git.msg_placeholder"), i18n.T("gotta.git.apply"), func(msg string) {
				g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) { return cli.Reword(ctx, msg) })
			})
		}
		if len(cm.Parents) == 1 && m.Item(i18n.T("gotta.git.squash")).Chosen() {
			g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) {
				return cli.SquashIntoParent(ctx, cm.Subject)
			})
		}
	}
	if len(cm.Parents) == 1 && m.Item(i18n.T("gotta.git.drop_commit")).Chosen() {
		w.ask = &confirmAsk{open: true, title: i18n.T("gotta.git.drop_commit"),
			message: fmt.Sprintf(i18n.T("gotta.git.drop_commit_msg"), cm.Short),
			confirm: i18n.T("gotta.git.drop_commit"),
			danger:  true,
			onYes: func() {
				g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) { return cli.DropCommit(ctx, cm.SHA) })
			}}
	}
	m.Submenu(i18n.T("gotta.git.reset_here"), func(sm *ui.Menu) {
		if sm.Item(i18n.T("gotta.git.reset_soft")).Chosen() {
			g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) { return cli.Reset(ctx, cm.SHA, "--soft") })
		}
		if sm.Item(i18n.T("gotta.git.reset_mixed")).Chosen() {
			g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) {
				return cli.Reset(ctx, cm.SHA, "--mixed")
			})
		}
		if sm.Item(i18n.T("gotta.git.reset_hard")).Chosen() {
			w.ask = &confirmAsk{
				open:    true,
				title:   i18n.T("gotta.git.reset_hard_title"),
				message: fmt.Sprintf(i18n.T("gotta.git.reset_hard_msg"), cm.Short),
				confirm: i18n.T("gotta.git.reset_hard"),
				danger:  true,
				onYes: func() {
					g.op(func(ctx context.Context, cli *gitcmd.Client) (string, error) { return cli.Reset(ctx, cm.SHA, "--hard") })
				},
			}
		}
	})
}

// outStrip is the op output line at the panel's bottom.
func (g *gitPanel) outStrip(c *ui.Context, u *ui.Theme) {
	if g.out == "" {
		return
	}
	ui.Box(c).Height(1).FillWidth().Background(theme.ChromeDivider(u))
	ui.Row(c).Padding(4, 10).Gap(6).AlignItems(ui.Center).Children(func() {
		col := u.TextMuted
		if g.outErr {
			col = gitColDel
		}
		ui.Text(c, g.out).TextColor(col).FontSize(fonts.Scale(fonts.SizeBadge)).Grow(1).SingleLine().Ellipsis("…").Tooltip(g.out)
		ui.Text(c, "✕").TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeBadge)).Cursor(ui.CursorPointer).
			OnClick(func() { g.out = ""; g.ws.changed() })
	})
}

// --- generic prompt dialog ---------------------------------------------------

// textAsk is a single-field modal (branch name, tag, stash message),
// wired like sshAsk: the workspace keeps it and textDialog renders it.
type textAsk struct {
	open        bool
	title       string
	placeholder string
	confirm     string
	buf         string
	// optional keeps an empty answer valid: a herdr tab with no name is
	// called by the program running in it, which is a name the person
	// can choose to leave alone.
	optional bool
	onYes    func(string)
}

// promptText opens the modal; onYes gets the trimmed field.
func (w *Workspace) promptText(title, placeholder, confirm string, onYes func(string)) {
	w.promptTextValue(title, "", placeholder, confirm, onYes)
}

// promptTextOptional is promptText for a field where an empty answer is
// a real answer.
func (w *Workspace) promptTextOptional(title, value, placeholder, confirm string, onYes func(string)) {
	w.askText = &textAsk{open: true, title: title, buf: value, placeholder: placeholder,
		confirm: confirm, optional: true, onYes: onYes}
	w.changed()
}

// promptTextValue is promptText with the field already filled, for a
// field that edits something which has a value: a name being changed,
// not one being typed for the first time.
func (w *Workspace) promptTextValue(title, value, placeholder, confirm string, onYes func(string)) {
	w.askText = &textAsk{open: true, title: title, buf: value, placeholder: placeholder, confirm: confirm, onYes: onYes}
	w.changed()
}

func (w *Workspace) textDialog(c *ui.Context) {
	a := w.askText
	if a == nil {
		return
	}
	submit := func() {
		if strings.TrimSpace(a.buf) == "" && !a.optional {
			return
		}
		a.open = false
		a.onYes(strings.TrimSpace(a.buf))
	}
	ui.Modal(c, &a.open, func() {
		dialogColumn(c).Children(func() {
			ui.Text(c, a.title).FontSize(fonts.Scale(dialogTitleSize)).Bold()
			ui.TextInput(c, &a.buf).AutoFocus().FillWidth().FontSize(fonts.Scale(dialogInputSize)).
				Placeholder(a.placeholder).OnSubmit(submit)
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, i18n.T("common.cancel")).Clicked() {
					a.open = false
				}
				if ui.PrimaryButton(c, a.confirm).Clicked() {
					submit()
				}
			})
		})
	})
	if !a.open {
		w.askText = nil
	}
}
