package workspace

import (
	"fmt"

	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/theme"
)

// rightInspector renders Delta's flush right workbench drawer hosting Files,
// Git source control, and live Swarm status cleanly inside a hairline divider.
func (w *Workspace) rightInspector(c *ui.Context, u *ui.Theme) {
	ui.Column(c).Fill().MinWidth(0).Background(theme.PaneCardBg(u)).Clip().Children(func() {
		w.rightInspectorHeader(c, u)
		ui.Box(c).Height(1).FillWidth().Background(theme.ChromeDivider(u))
		ui.Column(c).Grow(1).Shrink(1).MinHeight(0).FillWidth().Children(func() {
			switch w.rightPage {
			case rightGit:
				w.gitView(c, u)
			case rightSwarm:
				w.renderSwarmDrawer(c, u)
			default:
				w.explorerView(c, u)
			}
		})
	})
}

func (w *Workspace) rightInspectorHeader(c *ui.Context, u *ui.Theme) {
	gitCount := 0
	if g := w.git; g != nil && g.st != nil {
		gitCount = len(g.st.Changes)
	}
	swarmCnt := w.ensureSwarmMgr().ActiveWorkerCount()
	ui.Row(c).Height(paneHeaderHeight).FillWidth().Padding(0, 6, 0, 6).Gap(2).AlignItems(ui.Center).Children(func() {
		w.inspectorTab(c, u, icons.FolderOpen, i18n.T("gotta.inspector.files"), rightFiles, 0)
		w.inspectorTab(c, u, icons.GitBranch, i18n.T("gotta.inspector.git"), rightGit, gitCount)
		w.inspectorTab(c, u, icons.ListTree, i18n.T("gotta.inspector.swarm"), rightSwarm, swarmCnt)
		ui.Spacer(c)
		closeBtn := ui.Row(c).Size(24, 24).Radius(6).Justify(ui.Center).AlignItems(ui.Center).
			Cursor(ui.CursorPointer).Tooltip(i18n.T("gotta.explorer.collapse")).Label(i18n.T("gotta.explorer.collapse"))
		closeCol := u.TextMuted
		if closeBtn.Hovered() {
			closeBtn = closeBtn.Background(theme.PillHover(u))
			closeCol = u.Text
		}
		closeBtn.OnClick(func() {
			w.rightOpen = false
			w.changed()
		}).Children(func() {
			ui.Icon(c, icons.Close).Size(13, 13).TextColor(closeCol)
		})
	})
}

func (w *Workspace) inspectorTab(c *ui.Context, u *ui.Theme, icon *ui.SVG, label string, page int, badge int) {
	active := w.rightPage == page
	col := u.TextMuted
	weight := 500
	if active {
		col = u.Text
		weight = 600
	}
	btn := ui.Column(c).Height(paneHeaderHeight).Padding(0, 6).Justify(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
	hov := btn.Hovered()
	if !active && hov {
		col = u.Text
	}
	btn.OnClick(func() {
		w.rightPage = page
		w.rightOpen = true
		w.changed()
	}).Children(func() {
		ui.Row(c).Grow(1).Gap(4).AlignItems(ui.Center).Children(func() {
			icCol := col
			if active {
				icCol = u.Accent
			}
			ui.Icon(c, icon).Size(13, 13).TextColor(icCol).Shrink(0)
			ui.Text(c, label).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(weight).TextColor(col).SingleLine().Shrink(0)
			if badge > 0 {
				ui.Row(c).Padding(1, 5).Radius(8).Background(theme.PillActive(u)).Children(func() {
					ui.Text(c, fmt.Sprintf("%d", badge)).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).TextColor(u.Accent).SingleLine()
				})
			}
		})
		lineCol := ui.Transparent
		if active {
			lineCol = u.Accent
		}
		ui.Box(c).FillWidth().Height(2).Background(lineCol)
	})
}
