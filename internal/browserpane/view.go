package browserpane

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/theme"
)

// View renders the icon-first browser toolbar and either the zero-overhead
// start page, an inline fallback notice, or the live native ui.WebView.
func (p *Pane) View(c *ui.Context) ui.Element {
	u := c.Theme()
	p.ensureWebView()

	p.mu.Lock()
	curURL := p.url
	canBack := p.canBack
	canFwd := p.canFwd
	loading := p.loading
	errMsg := p.errMsg
	unloaded := p.unloaded
	wv := p.wv
	wantFocus := p.wantFocus
	agentAttached := p.agentAttached
	userTookOver := p.userTookOver
	takeoverReason := p.takeoverReason
	p.wantFocus = false
	p.mu.Unlock()

	return ui.Column(c).Fill().Background(u.Background).Children(func() {
		// Compact icon-first navigation bar.
		ui.Row(c).FillWidth().Height(34).Padding(0, 8).Gap(4).
			Background(theme.ChromeBg(u)).AlignItems(ui.Center).Children(func() {
			p.navBtn(c, u, icons.ChevStart, i18n.T("gotta.browser.back"), canBack, func() {
				if p.HasWebView() {
					p.wv.Page().GoBack()
				}
			})
			p.navBtn(c, u, icons.ChevEnd, i18n.T("gotta.browser.forward"), canFwd, func() {
				if p.HasWebView() {
					p.wv.Page().GoForward()
				}
			})
			if loading {
				p.navBtn(c, u, icons.Close, i18n.T("gotta.browser.stop"), true, func() {
					if p.HasWebView() {
						p.wv.Page().Stop()
					}
					p.mu.Lock()
					p.loading = false
					p.mu.Unlock()
					p.invalidate()
				})
			} else {
				p.navBtn(c, u, icons.Refresh, i18n.T("gotta.browser.reload"), curURL != "" && curURL != "about:blank", func() {
					if p.HasWebView() {
						p.wv.Page().Reload()
					} else if curURL != "" {
						p.Navigate(curURL)
					}
				})
			}

			// Scheme indicator + single-border address bar input.
			ic := icons.Globe
			icCol := u.TextMuted
			if strings.HasPrefix(strings.ToLower(curURL), "https://") {
				ic = icons.Lock
				icCol = theme.StatusDone(u)
			}
			ui.Icon(c, ic).Size(12, 12).TextColor(icCol).Shrink(0)
			inp := ui.TextInput(c, &p.addrInput).Grow(1).Shrink(1).MinWidth(80).Height(24).
				Padding(2, 8).Radius(6).
				Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u)).
				FontSize(fonts.Scale(fonts.SizeCaption)).
				Placeholder(i18n.T("gotta.browser.url_placeholder")).
				OnSubmit(func() { p.Navigate(p.addrInput) }).
				OnShortcut(0, ui.KeyEscape, func() {
					p.mu.Lock()
					p.addrInput = p.url
					p.mu.Unlock()
					p.invalidate()
				})
			if wantFocus {
				inp.AutoFocus()
			}

			// Collaborative Take Over / Hand Back pill when driven by an agent.
			if agentAttached {
				lbl := i18n.T("gotta.browser.take_over")
				tip := i18n.T("gotta.browser.take_over_tip")
				dotCol := theme.StatusWorking(u)
				bgCol := theme.BadgeTeal(u).Alpha(0.14)
				fgCol := theme.BadgeTeal(u)
				bdCol := theme.BadgeTeal(u).Alpha(0.35)
				if userTookOver {
					lbl = i18n.T("gotta.browser.hand_back")
					tip = i18n.T("gotta.browser.hand_back_tip")
					dotCol = theme.StatusBlocked(u)
					bgCol = theme.StatusBlocked(u).Alpha(0.16)
					fgCol = theme.StatusBlocked(u)
					bdCol = theme.StatusBlocked(u).Alpha(0.4)
				}
				ctl := ui.Row(c).Height(24).Padding(0, 8).Gap(5).Radius(6).
					Background(bgCol).Border(1, bdCol).
					AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
					Tooltip(tip).Label(lbl).
					OnClick(func() {
						if userTookOver {
							p.HandBack()
						} else {
							p.TakeOver("")
						}
					})
				ctl.Children(func() {
					ui.Box(c).Size(6, 6).Radius(3).Background(dotCol)
					ui.Text(c, lbl).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
						TextColor(fgCol).SingleLine()
				})
			} else {
				ui.Box(c).Size(0, 0)
			}

			// Overflow menu keeps the bar clean and icon-first.
			moreBtn := ui.Box(c).Size(24, 24).Radius(5).Center().Cursor(ui.CursorPointer).Shrink(0).
				Tooltip(i18n.T("gotta.browser.more")).Label(i18n.T("gotta.browser.more"))
			if moreBtn.Hovered() {
				moreBtn = moreBtn.Background(theme.PillHover(u))
			}
			moreBtn.PopoverMenuButton(func(m *ui.Menu) {
				hasURL := curURL != "" && curURL != "about:blank"
				if m.Item(i18n.T("gotta.browser.open_external")).Disabled(!hasURL || p.onOpen == nil).Chosen() {
					p.onOpen(curURL)
				}
				if m.Item(i18n.T("gotta.browser.copy_url")).Disabled(!hasURL || p.copyFn == nil).Chosen() {
					p.setClip(curURL)
				}
				m.Separator()
				if m.Item(i18n.T("gotta.browser.devtools")).Disabled(!p.HasWebView()).Chosen() {
					p.wv.Page().OpenDevTools()
				}
				if m.Item(i18n.T("gotta.browser.unload")).Disabled(!p.HasWebView()).Chosen() {
					p.Unload()
				}
			}, ui.PopoverMenuButtonOptions{
				At:   ui.AnchorBottomEnd,
				Self: ui.AnchorTopEnd,
			}).Children(func() {
				col := u.TextMuted
				if moreBtn.Hovered() {
					col = u.Text
				}
				ui.Icon(c, icons.More).Size(13, 13).TextColor(col)
			})
		})
		ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))

		// Subtle banner only when the agent specifically asked the user to take over.
		if agentAttached && userTookOver && takeoverReason != "" {
			ui.Row(c).FillWidth().Padding(5, 10).Gap(8).
				Background(theme.StatusBlocked(u).Alpha(0.12)).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(6, 6).Radius(3).Background(theme.StatusBlocked(u)).Shrink(0)
				ui.Text(c, takeoverReason).FontSize(fonts.Scale(fonts.SizeCaption)).
					TextColor(u.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				ui.Button(c, i18n.T("gotta.browser.hand_back")).OnClick(func() { p.HandBack() })
			})
			ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))
		} else {
			ui.Box(c).Size(0, 0)
			ui.Box(c).Size(0, 0)
		}

		// Body: zero-overhead start page, unloaded placeholder, error, or live WebView.
		switch {
		case curURL == "" || curURL == "about:blank":
			p.renderStartPage(c, u)
		case unloaded:
			p.renderPlaceholder(c, u, i18n.T("gotta.browser.unloaded"), curURL, icons.Globe, i18n.T("gotta.browser.reload"), func() {
				p.Navigate(curURL)
			})
		case errMsg != "":
			btnLabel := ""
			var btnFn func()
			if p.onOpen != nil && IsSafeBrowserURL(curURL) {
				btnLabel = i18n.T("gotta.browser.open_external")
				btnFn = func() { p.onOpen(curURL) }
			}
			p.renderPlaceholder(c, u, errMsg, curURL, icons.Globe, btnLabel, btnFn)
		case wv != nil && !wv.IsDestroyed():
			ui.WebView(c, wv).Grow(1).FillWidth()
		default:
			p.renderPlaceholder(c, u, i18n.T("gotta.browser.loading"), curURL, icons.Globe, "", nil)
		}
	})
}

func (p *Pane) renderStartPage(c *ui.Context, u *ui.Theme) {
	ui.Box(c).Grow(1).FillWidth().Center().Padding(24).Children(func() {
		ui.Column(c).MaxWidth(420).FillWidth().Gap(14).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.Globe).Size(28, 28).TextColor(u.TextMuted.Alpha(0.7))
			ui.Text(c, i18n.T("gotta.browser.zero_hint")).
				FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted)
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				for _, target := range []string{"http://localhost:3000", "http://localhost:5173", "http://localhost:8080"} {
					target := target
					chip := ui.Row(c).Height(26).Padding(0, 10).Radius(6).
						Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
						AlignItems(ui.Center).Cursor(ui.CursorPointer)
					if chip.Hovered() {
						chip = chip.Background(theme.PillHover(u))
					}
					chip.OnClick(func() { p.Navigate(target) }).Children(func() {
						ui.Text(c, strings.TrimPrefix(target, "http://")).
							Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.Text)
					})
				}
			})
		})
	})
}

func (p *Pane) renderPlaceholder(c *ui.Context, u *ui.Theme, msg, sub string, ic *ui.SVG, cta string, fn func()) {
	ui.Box(c).Grow(1).FillWidth().Center().Padding(24).Children(func() {
		ui.Column(c).MaxWidth(420).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, ic).Size(24, 24).TextColor(u.TextMuted)
			ui.Text(c, msg).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(u.Text)
			if sub != "" {
				ui.Text(c, sub).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
					TextColor(u.TextMuted).SingleLine().Ellipsis("…")
			}
			if cta != "" && fn != nil {
				ui.Button(c, cta).OnClick(fn)
			}
		})
	})
}

func (p *Pane) navBtn(c *ui.Context, u *ui.Theme, svg *ui.SVG, tip string, enabled bool, fn func()) {
	btn := ui.Box(c).Size(24, 24).Radius(5).Center().Shrink(0).Tooltip(tip).Label(tip)
	if enabled {
		btn = btn.Cursor(ui.CursorPointer).OnClick(fn)
		if btn.Hovered() {
			btn = btn.Background(theme.PillHover(u))
		}
	}
	col := u.TextMuted.Alpha(0.32)
	if enabled {
		col = u.TextMuted
		if btn.Hovered() {
			col = u.Text
		}
	}
	btn.Children(func() {
		if svg != nil {
			ui.Icon(c, svg).Size(13, 13).TextColor(col)
		}
	})
}
