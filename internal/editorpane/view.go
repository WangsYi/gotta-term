package editorpane

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/lsp"
	"gotta/internal/theme"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
)

// View builds the pane: a file-tab strip over the active editor and a
// footer like Warp's (cursor position, language, line ending, encoding).
func (p *Pane) View(c *ui.Context) ui.Element {
	p.svc = c.Services()
	p.drainWork()
	p.pollWatches()
	p.drainOpens()
	u := p.th.UI()
	col := ui.Column(c).Fill().Background(u.Background)
	if len(p.files) == 0 {
		return col.Center().Children(func() {
			ui.Text(c, i18n.T("gotta.editor.open_file_to_edit")).TextColor(u.TextMuted)
		})
	}
	f := p.Active()
	if f != nil {
		p.lspCheckChanges(f)
	}
	return col.Children(func() {
		if !p.tabsTop {
			p.tabStrip(c, u)
		} else {
			ui.Box(c).Size(0, 0)
		}
		if f == nil {
			return
		}
		p.breadcrumbBar(c, u, f)
		p.solutionFileBanner(c, u, f)
		if p.errMsg != "" {
			ui.Row(c).Padding(3, 10).Background(u.Surface).AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, p.errMsg).TextColor(u.Danger).FontSize(fonts.Scale(fonts.SizeCaption)).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				p.iconBtn(c, u, icons.Close, tr("Dismiss", "关闭"), false, func() {
					p.errMsg = ""
					p.invalidate()
				})
			})
		} else {
			ui.Box(c).Size(0, 0)
		}
		if f.Conflict {
			ui.Row(c).Gap(8).Padding(3, 10).Background(u.Surface).AlignItems(ui.Center).Children(func() {
				ui.Text(c, i18n.T("gotta.editor.changed_on_disk")).TextColor(u.Danger).FontSize(fonts.Scale(fonts.SizeCaption)).Grow(1)
				ui.Button(c, i18n.T("gotta.editor.reload")).OnClick(func() {
					p.reload(f)
					f.Conflict = false
					p.invalidate()
				})
			})
		} else {
			ui.Box(c).Size(0, 0)
		}
		p.inlineRenameBar(c, u, f)
		p.signatureHelpStrip(c, u, f)
		switch {
		case f.Loading:
			ui.Box(c).Grow(1).Center().Children(func() {
				ui.Text(c, i18n.T("gotta.explorer.remote_loading")).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeItem))
			})
		case f.OpenErr != "":
			ui.Box(c).Grow(1).Center().Children(func() {
				ui.Text(c, f.OpenErr).TextColor(u.Danger).FontSize(fonts.Scale(fonts.SizeItem))
			})
		case f.Kind == fileLog:
			p.logBody(c, u, f)
		case f.Kind == fileDiff:
			editor.DiffView(c, f.Diff).Grow(1)
		case f.Kind == fileMerge:
			p.mergeBody(c, u, f)
		case f.Kind == fileImage:
			ui.Box(c).Grow(1).Center().Padding(12).Children(func() {
				if f.Vid != nil {
					ui.Video(c, f.Vid).Fit(ui.Contain)
					return
				}
				ui.Image(c, f.Img).Fit(ui.Contain)
			})
		case f.Kind == fileVideo:
			p.videoPreviewBody(c, u, f)
		case f.Kind == fileBinary:
			ui.Scroll(c).Grow(1).Children(func() {
				ui.Text(c, hexDump(f.Bin)).Font(p.monoFamily()).FontSize(p.codeFontSize()).
					TextColor(u.TextMuted).Padding(10, 14)
			})
		case f.Preview && f.Img != nil:
			ui.Box(c).Grow(1).Center().Padding(12).Children(func() {
				ui.Image(c, f.Img).Fit(ui.Contain)
			})
		case f.Preview && isHTML(f.Name()):
			p.htmlPreviewBody(c, u, f)
		case f.Preview && isMarkdown(f.Name()):
			p.md.LoadImage = p.mdImages(f)
			p.md.OnLink = p.mdLinkHandler(f)
			p.md.LinkMenu = p.mdLinkMenu(f)
			mdTh := markdown.DefaultTheme(u)
			mdTh.Font = u.Font
			mdTh.FontSize = fonts.Scale(fonts.SizeBody)
			mdTh.CodeFont = p.monoFamily()
			p.md.Theme = mdTh
			ui.Scroll(c).Grow(1).Children(func() {
				markdown.View(c, f.Buf.String(), &p.md).FillWidth().Padding(14, 20)
			})
		case f.Preview && isCSV(f.Name()):
			p.csvBody(c, u, f)
		default:
			ui.Row(c).Grow(1).FillWidth().AlignItems(ui.Stretch).Children(func() {
				editor.View(c, f.St).Grow(1).MinWidth(140).FillHeight()
				p.sideOutlineRail(c, u, f)
			})
		}
		p.bottomDock(c, u, f)
		p.footer(c, u, f)
		p.codeActionsOverlay(c, u)
		p.docSymbolsOverlay(c, u, f)
		p.codePeekOverlay(c, u)
		p.breadcrumbDirOverlay(c, u)
	})
}

// SetTabsTop moves the file-tab strip out of the pane: a host renders
// it in the window's title bar instead (detached editor window).
func (p *Pane) SetTabsTop(v bool) { p.tabsTop = v }

// FileTabs renders the open-file tab chips for a host's title bar, as
// tabStrip does inside the pane.
func (p *Pane) FileTabs(c *ui.Context) { p.tabStrip(c, p.th.UI()) }

// tabStrip renders open-file tabs as rounded floating pills matching the
// main workspace tab bar.
func (p *Pane) tabStrip(c *ui.Context, u *ui.Theme) {
	bg := u.Background
	if p.tabsTop {
		bg = ui.Transparent
	}
	ui.Column(c).FillWidth().Children(func() {
		ui.ScrollHorizontal(c).FillWidth().Padding(5, 8, 3, 8).Gap(4).Background(bg).AlignItems(ui.Center).Children(func() {
			for i, f := range p.files {
				i, f := i, f
				active := i == p.active
				tabKey := f.Path
				if tabKey == "" {
					tabKey = fmt.Sprintf("tab-%d", i)
				}
				t := ui.Row(c).Key("ed-tab:"+tabKey).Height(26).MaxWidth(240).Shrink(0).Gap(6).Padding(0, 6, 0, 10).Radius(6).AlignItems(ui.Center).
					Cursor(ui.CursorPointer).Tooltip(fileTip(f)).
					HandleInput(func(ev ui.InputEvent) bool {
						// Middle-click closes tab (VS Code parity).
						if ev.Kind == ui.InputPointerDown && ev.Button == 2 {
							p.CloseTab(i)
							return true
						}
						return false
					}).
					OnClick(func() {
						if p.active != i {
							p.recordNav()
							p.active = i
							p.invalidate()
						}
					})
				t.PopoverMenu(func(m *ui.Menu) { p.fileTabMenu(m, i) })
				tabHov := t.Hovered()
				tabBg := ui.Transparent
				switch {
				case active:
					tabBg = theme.PillActive(u)
				case tabHov:
					tabBg = theme.PillHover(u)
				}
				t = t.Background(t.AnimateColor("tabBg", tabBg, ui.Animation{Duration: 90 * time.Millisecond}))
				// Per-tab diagnostic dot color (errors take priority over warnings).
				var diagDot ui.Color
				for _, d := range f.lspDiags {
					switch d.Severity {
					case 0, lsp.SeverityError:
						diagDot = theme.StatusError(u)
					case lsp.SeverityWarning:
						if diagDot.A == 0 {
							diagDot = theme.StatusBlocked(u)
						}
					}
				}
				t.Children(func() {
					// Active tab subtle left accent bar (VS Code-style focus cue).
					barCol := ui.Transparent
					if active {
						barCol = u.Accent
					}
					ui.Box(c).Size(2, 12).Radius(1).Shrink(0).
						Background(t.AnimateColor("tabBar", barCol, ui.Animation{Duration: 110 * time.Millisecond}))
					if svg, colored := icons.ForFile(f.Path, false, false); svg != nil {
						if colored {
							ui.Image(c, svg).Width(14).Height(14).Shrink(0)
						} else {
							ui.Icon(c, svg).Width(14).Shrink(0).TextColor(pick(u, active))
						}
					} else {
						ui.Box(c).Size(0, 0)
					}
					name := f.Name()
					if f.DiffTitle != "" {
						name = f.DiffTitle
					}
					weight := 400
					if active {
						weight = 500
					}
					nameCol := pick(u, active)
					if diagDot.A > 0 {
						nameCol = diagDot
					}
					ui.Text(c, name).TextColor(nameCol).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(weight).
						MinWidth(0).Shrink(1).SingleLine().Ellipsis("…")
					if diagDot.A > 0 {
						ui.Box(c).Size(5, 5).Radius(2.5).Background(diagDot).Shrink(0)
					} else {
						ui.Box(c).Size(0, 0)
					}
					if f.ReadOnly {
						ui.Text(c, i18n.T("gotta.editor.read_only")).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeBadge)).Shrink(0)
					} else {
						ui.Box(c).Size(0, 0)
					}
					closeBtn := ui.Box(c).Size(18, 18).Shrink(0).Radius(4).Center().
						Cursor(ui.CursorPointer).Tooltip(i18n.T("gotta.editor.close_file")).Label("×").
						OnClick(func() { p.CloseTab(i) })
					closeHov := closeBtn.Hovered()
					if closeHov {
						closeBtn = closeBtn.Background(theme.PillHover(u))
					}
					closeBtn.Children(func() {
						// Dirty dot swaps to × on hover (VS Code behavior).
						if f.Dirty() && !closeHov && !tabHov {
							ui.Box(c).Size(6, 6).Radius(3).Background(u.Accent)
							return
						}
						col := u.TextMuted
						if closeHov {
							col = u.Text
						}
						ui.Text(c, "×").TextColor(col).FontSize(fonts.Scale(fonts.SizeCaption))
					})
				})
			}
		})
		if !p.tabsTop {
			ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))
		}
	})
}

// fileTabMenu is a file tab's context menu: path copies and close
// variants from the pane, then the owner's items (reveal, detach).
func (p *Pane) fileTabMenu(m *ui.Menu, i int) {
	f := p.files[i]
	if m.Item(i18n.T("terminal.menu.copy_path")).Chosen() {
		p.svc.WriteClipboard(fileTip(f))
	}
	if m.Item(i18n.T("gotta.editor.copy_name")).Chosen() {
		p.svc.WriteClipboard(f.Name())
	}
	if p.onOpenLocationSide != nil && f.Path != "" && f.Kind == fileText {
		if m.Item(tr("Open to the Side", "右侧分屏打开")).Chosen() {
			line, col := 1, 1
			if f.St != nil {
				pos := f.St.CursorPos()
				line, col = pos.Line+1, pos.Col+1
			}
			p.onOpenLocationSide(f.FS, f.Path, line, col)
		}
	}
	m.Separator()
	if m.Item(i18n.T("gotta.editor.close_file")).Chosen() {
		p.CloseTab(i)
	}
	if m.Item(i18n.T("gotta.editor.close_others")).Disabled(len(p.files) < 2).Chosen() {
		p.CloseOthers(i)
	}
	if m.Item(i18n.T("gotta.editor.close_right")).Disabled(i >= len(p.files)-1).Chosen() {
		p.CloseRight(i)
	}
	if p.OnTabMenu != nil {
		m.Separator()
		p.OnTabMenu(m, i)
	}
}

// mdImages loads relative image paths through the file's own filesystem
// (markdown.FileImages only reaches local files — remote reads go over
// the ssh channel, off the UI thread per markdown.Options).
func (p *Pane) mdImages(f *File) func(string) (ui.ImageSource, error) {
	fsys := f.fs()
	dir := fsys.Dir(f.Path)
	return func(url string) (ui.ImageSource, error) {
		if strings.Contains(url, "://") || strings.HasPrefix(url, "data:") {
			return nil, os.ErrNotExist
		}
		p2 := strings.TrimPrefix(url, "file:")
		if !fsys.IsAbs(p2) {
			p2 = fsys.Join(dir, p2)
		}
		data, err := fsys.Read(p2)
		if err != nil {
			return nil, err
		}
		if strings.HasSuffix(strings.ToLower(p2), ".svg") {
			return ui.ParseSVG(data)
		}
		return ui.DecodeBitmap(data)
	}
}

func pick(u *ui.Theme, active bool) ui.Color {
	if active {
		return u.Text
	}
	return u.TextMuted
}

// footer is Warp's editor footer: cursor line:col, language, EOL, UTF-8 —
// image and binary previews show their dimensions and size instead.
func (p *Pane) footer(c *ui.Context, u *ui.Theme, f *File) {
	var pos editor.Pos
	lang := "Plain Text"
	if f.Buf != nil {
		pos = f.St.CursorPos()
		if l := f.Buf.Language(); l != nil && l.Name != "" {
			lang = l.Name
		}
	}
	ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))
	ui.Row(c).FillWidth().Height(26).Gap(8).Padding(0, 10).Background(theme.SidebarBg(u)).AlignItems(ui.Center).Children(func() {
		p.footerLSPStatusPill(c, u, f)
		if p.navBusy {
			ui.Row(c).Key("footer-nav-busy").Gap(4).Padding(1, 6).Radius(4).AlignItems(ui.Center).
				Background(theme.StatusWorking(u).Alpha(0.12)).Shrink(0).Children(func() {
				ui.Spinner(c).Size(9, 9).TextColor(theme.StatusWorking(u)).Shrink(0)
				lbl := tr("Navigating…", "跳转中…")
				if p.navBusyLabel != "" {
					lbl = p.navBusyLabel
				}
				ui.Text(c, lbl).TextColor(theme.StatusWorking(u)).FontSize(fonts.Scale(fonts.SizeBadge - 1)).SingleLine()
			})
		} else {
			ui.Box(c).Size(0, 0)
		}
		p.footerDiagCounters(c, u, f)
		ui.Text(c, fmt.Sprintf("%s  ·  %s", f.fs().Dir(f.Path), i18n.T("gotta.editor.files_count", len(p.files)))).
			TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption)).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		switch f.Kind {
		case fileDiff:
			add, del := f.Diff.Stats()
			ui.Text(c, fmt.Sprintf("+%d -%d", add, del)).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption)).SingleLine().Shrink(0)
		case fileMerge:
			done, total := f.Merge.progress()
			ui.Text(c, fmt.Sprintf(i18n.T("gotta.git.resolved_n"), done, total)).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption)).SingleLine().Shrink(0)
		case fileLog:
			p.logFooter(c, u, f)
		case fileImage:
			ui.Text(c, fmt.Sprintf("%d×%d  ·  %s", f.ImgW, f.ImgH, humanSize(f.Size))).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption)).SingleLine().Shrink(0)
		case fileVideo:
			ext := strings.ToUpper(strings.TrimPrefix(f.Name(), strings.TrimSuffix(f.Name(), filepath.Ext(f.Name()))))
			ext = strings.TrimPrefix(ext, ".")
			if ext == "" {
				ext = "VIDEO"
			}
			ui.Text(c, fmt.Sprintf("%s  ·  %s", ext, humanSize(f.Size))).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption)).SingleLine().Shrink(0)
		case fileBinary:
			ui.Text(c, fmt.Sprintf("%s  ·  %s", i18n.T("gotta.editor.binary"), humanSize(f.Size))).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption)).SingleLine().Shrink(0)
			return
		default:
			if f.Buf == nil { // a remote file still probing
				return
			}
			ui.Text(c, i18n.T("gotta.editor.ln_col", pos.Line+1, pos.Col+1)).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption)).SingleLine().Shrink(0)
			ui.Text(c, lang).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption)).SingleLine().Shrink(0)
			ui.Text(c, f.Buf.LineEnding()).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption)).SingleLine().Shrink(0)
			ui.Text(c, "UTF-8").TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption)).SingleLine().Shrink(0)
		}
	})
}

// hexDump formats bytes as offset/hex/ascii rows for the binary preview.
func hexDump(data []byte) string {
	var sb strings.Builder
	for i := 0; i < len(data); i += 16 {
		row := data[i:min(i+16, len(data))]
		fmt.Fprintf(&sb, "%08x  ", i)
		for j, b := range row {
			if j == 8 {
				sb.WriteString(" ")
			}
			fmt.Fprintf(&sb, "%02x ", b)
		}
		for j := len(row); j < 16; j++ {
			if j == 8 {
				sb.WriteString(" ")
			}
			sb.WriteString("   ")
		}
		sb.WriteString("  ")
		for _, b := range row {
			if b >= 0x20 && b < 0x7f {
				sb.WriteByte(b)
			} else {
				sb.WriteByte('.')
			}
		}
		sb.WriteByte('\n')
	}
	return sb.String()
}

func humanSize(n int64) string {
	switch {
	case n >= 1<<40:
		return fmt.Sprintf("%.1f TB", float64(n)/(1<<40))
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}
