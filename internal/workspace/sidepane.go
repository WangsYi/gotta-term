package workspace

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/theme"
)

// SideThreadPane is a focused, limited-function conversation pane for a
// detached BTW side thread or an individual subagent thread.
// When the agent backend supports direct messaging (CanSend), it provides a
// lightweight follow-up composer; otherwise it presents a clean read-only view
// of the subagent's prompt, steps, tool calls, and output.
type SideThreadPane struct {
	W         *Workspace
	Parent    *AgentSessionPane
	Sess      *agentproto.Session
	ThreadKey string

	drafts     map[string]*string
	scroll     ui.ScrollState
	wantFocus  bool
	refreshing atomic.Bool
}

func NewSideThreadPane(w *Workspace, parent *AgentSessionPane, threadKey string) *SideThreadPane {
	var sess *agentproto.Session
	if parent != nil {
		sess = parent.Sess
	}
	return &SideThreadPane{
		W:         w,
		Parent:    parent,
		Sess:      sess,
		ThreadKey: threadKey,
		drafts:    map[string]*string{},
		wantFocus: true,
	}
}

func (p *SideThreadPane) draftPtr(key string) *string {
	if p.drafts == nil {
		p.drafts = map[string]*string{}
	}
	if ptr, ok := p.drafts[key]; ok {
		return ptr
	}
	s := ""
	p.drafts[key] = &s
	return &s
}

func (p *SideThreadPane) Title() string {
	if p.Sess != nil {
		if st, ok := p.Sess.SideThread(p.ThreadKey); ok {
			if strings.TrimSpace(st.Title) != "" {
				return st.Title
			}
			if st.Kind == "btw" {
				return i18n.T("gotta.activity.btw")
			}
			return i18n.T("gotta.activity.subagent")
		}
	}
	return i18n.T("gotta.activity.subagent")
}

func (p *SideThreadPane) CWD() string {
	if p.Parent != nil {
		return p.Parent.CWD()
	}
	return ""
}

func (p *SideThreadPane) Close() {
	if p.Sess == nil || !strings.HasPrefix(p.ThreadKey, "btw-") {
		return
	}
	// Do not tear down the backend BTW thread if another split pane still shows it.
	if p.W != nil {
		for _, tb := range p.W.Tabs {
			if tb == nil {
				continue
			}
			for _, n := range tb.Leaves() {
				if sp, ok := n.Leaf.(*SideThreadPane); ok && sp != p && sp.Sess == p.Sess && sp.ThreadKey == p.ThreadKey {
					return
				}
			}
		}
	}
	p.Sess.CloseSideThread(p.ThreadKey)
}

func (p *SideThreadPane) Exited() bool  { return false }
func (p *SideThreadPane) OnExit(func()) {}

func (p *SideThreadPane) sendDraft() {
	dp := p.draftPtr(p.ThreadKey)
	msg := strings.TrimSpace(*dp)
	if msg == "" || p.Sess == nil {
		return
	}
	st, ok := p.Sess.SideThread(p.ThreadKey)
	if !ok || !st.CanSend || st.Status == "working" {
		return
	}
	*dp = ""
	if p.W != nil {
		p.W.changed()
	}
	key := p.ThreadKey
	kind := st.Kind
	sess := p.Sess
	go func() {
		if kind == "btw" {
			_ = sess.SendBTWMessage(context.Background(), key, msg)
		} else {
			_ = sess.SendSubagentMessage(context.Background(), key, msg)
		}
	}()
}

func (p *SideThreadPane) closeBTWTab(id string, remaining []agentproto.SideThreadState) {
	if p.Sess == nil || id == "" {
		return
	}
	p.Sess.CloseSideThread(id)
	if p.W != nil {
		for _, tb := range p.W.Tabs {
			if tb == nil {
				continue
			}
			for _, n := range tb.Leaves() {
				if sp, ok := n.Leaf.(*SideThreadPane); ok && sp != p && sp.Sess == p.Sess && sp.ThreadKey == id {
					p.W.closePaneLeaf(sp)
				}
			}
		}
	}
	if p.ThreadKey == id {
		next := ""
		for _, bt := range remaining {
			if bt.ID != id {
				next = bt.ID
				break
			}
		}
		if next != "" {
			p.ThreadKey = next
			p.wantFocus = true
		} else if p.W != nil {
			p.W.closePaneLeaf(p)
			return
		}
	}
	if p.W != nil {
		p.W.changed()
	}
}

func (p *SideThreadPane) refreshTranscript() {
	if p.Sess == nil || !p.refreshing.CompareAndSwap(false, true) {
		return
	}
	if p.W != nil {
		p.W.changed()
	}
	sess := p.Sess
	key := p.ThreadKey
	go func() {
		_ = sess.RefreshSubagentThread(context.Background(), key)
		p.refreshing.Store(false)
		if p.W != nil {
			p.W.changed()
		}
	}()
}

func (p *SideThreadPane) View(c *ui.Context) ui.Element {
	u := c.Theme()
	st := theme.CurrentStyle()
	if p.Sess == nil {
		return ui.Box(c).Fill().Center().Background(theme.PaneCardBg(u)).Children(func() {
			ui.Text(c, i18n.T("gotta.activity.board_empty")).TextColor(u.TextMuted)
		})
	}
	ts, ok := p.Sess.SideThread(p.ThreadKey)
	if !ok {
		return ui.Box(c).Fill().Center().Background(theme.PaneCardBg(u)).Children(func() {
			ui.Text(c, i18n.T("gotta.activity.board_empty")).TextColor(u.TextMuted)
		})
	}

	isBTW := ts.Kind == "btw"
	var btwList []agentproto.SideThreadState
	if isBTW && p.Sess != nil {
		btwList = p.Sess.BTWThreads()
	}
	badgeBg := u.Accent.Alpha(0.14)
	badgeFg := u.Accent
	badgeLbl := i18n.T("gotta.activity.subagent")
	headIcon := icons.GitBranch
	if isBTW {
		teal := theme.BadgeTeal(u)
		badgeBg = teal.Alpha(0.16)
		badgeFg = teal
		badgeLbl = i18n.T("gotta.activity.btw")
		headIcon = icons.Sparkles
	}

	return ui.Column(c).Fill().Background(theme.PaneCardBg(u)).Children(func() {
		// Compact header (for BTW sessions, the tab switcher lives directly inside
		// this single row so the active title is never shown twice).
		ui.Row(c).FillWidth().Height(36).Padding(0, 10).Gap(6).
			Background(theme.ChromeBg(u)).AlignItems(ui.Center).Children(func() {
			if isBTW {
				teal := theme.BadgeTeal(u)
				iconWrap := ui.Row(c).Size(20, 20).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).
					Tooltip(i18n.T("gotta.activity.btw"))
				iconWrap.Children(func() {
					if ts.Status == "working" {
						ui.Spinner(c).Size(12, 12).TextColor(teal)
					} else {
						ui.Icon(c, headIcon).Size(13, 13).TextColor(teal)
					}
				})
				ui.ScrollHorizontal(c).Grow(1).Shrink(1).MinWidth(0).AlignItems(ui.Center).Children(func() {
					ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
						for idx, bt := range btwList {
							bt := bt
							active := bt.ID == p.ThreadKey
							lbl := strings.TrimSpace(bt.Title)
							if lbl == "" || lbl == "BTW" {
								lbl = fmt.Sprintf("BTW %d", idx+1)
							}
							chip := ui.Row(c).Key("btwtab:"+bt.ID).Height(24).Padding(0, 3, 0, 7).Gap(4).
								Radius(st.BadgeRadius).AlignItems(ui.Center).Shrink(0)
							fg := u.TextMuted
							wgt := 400
							if active {
								chip = chip.Background(teal.Alpha(0.16))
								if st.ControlBorderW > 0 {
									chip = chip.Border(st.ControlBorderW, teal.Alpha(0.45))
								}
								fg = u.Text
								wgt = 600
							} else {
								chip = chip.Background(u.Text.Alpha(0.04))
								if chip.Hovered() {
									chip = chip.Background(theme.PillHover(u))
									fg = u.Text
								}
							}
							chip.Children(func() {
								hit := ui.Row(c).Gap(5).AlignItems(ui.Center).Cursor(ui.CursorPointer).Tooltip(lbl)
								hit.OnClick(func() {
									p.ThreadKey = bt.ID
									p.wantFocus = true
									if p.W != nil {
										p.W.changed()
									}
								}).Children(func() {
									if bt.Status == "working" {
										ui.Spinner(c).Size(9, 9).TextColor(teal)
									} else if bt.Status == "error" {
										ui.Box(c).Size(5, 5).Radius(3).Background(theme.StatusError(u)).Shrink(0)
									} else if active {
										ui.Box(c).Size(5, 5).Radius(3).Background(teal).Shrink(0)
									}
									ui.Text(c, lbl).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
										FontWeight(wgt).TextColor(fg).MaxWidth(156).SingleLine().Ellipsis("…")
								})
								cb := ui.Row(c).Size(16, 16).Radius(st.BadgeRadius).Justify(ui.Center).AlignItems(ui.Center).
									Cursor(ui.CursorPointer).Shrink(0).Tooltip(i18n.T("gotta.activity.btw_close"))
								if cb.Hovered() {
									cb = cb.Background(u.Text.Alpha(0.12))
								}
								cb.OnClick(func() { p.closeBTWTab(bt.ID, btwList) }).Children(func() {
									ui.Icon(c, icons.Close).Size(9, 9).TextColor(u.TextMuted)
								})
							})
						}
					})
				})
				if !ts.CanSend {
					ui.Row(c).Padding(1, 5).Radius(st.BadgeRadius).Background(u.Text.Alpha(0.06)).Shrink(0).Children(func() {
						ui.Text(c, i18n.T("gotta.activity.read_only")).FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).SingleLine()
					})
				}
				if p.W != nil && p.Parent != nil {
					nb := ui.Row(c).Size(22, 22).Radius(st.ControlRadius).Justify(ui.Center).AlignItems(ui.Center).
						Cursor(ui.CursorPointer).Shrink(0).Tooltip(i18n.T("gotta.activity.btw_new"))
					if nb.Hovered() {
						nb = nb.Background(theme.PillHover(u))
					}
					nb.OnClick(func() { p.W.OpenBTWChat(p.Parent, "") }).Children(func() {
						ui.Icon(c, icons.Plus).Size(12, 12).TextColor(u.TextMuted)
					})
					if len(btwList) > 1 {
						sb := ui.Row(c).Size(22, 22).Radius(st.ControlRadius).Justify(ui.Center).AlignItems(ui.Center).
							Cursor(ui.CursorPointer).Shrink(0).Tooltip(i18n.T("gotta.activity.btw_popout"))
						if sb.Hovered() {
							sb = sb.Background(theme.PillHover(u))
						}
						sb.OnClick(func() {
							popKey := ts.ID
							for _, bt := range btwList {
								if bt.ID != popKey {
									p.ThreadKey = bt.ID
									break
								}
							}
							p.W.OpenSideThreadPaneSplit(p.Parent, popKey)
						}).Children(func() {
							ui.Icon(c, icons.PiP).Size(11, 11).TextColor(u.TextMuted)
						})
					}
				}
				if p.Parent != nil && p.W != nil {
					pb := ui.Row(c).Height(22).Padding(0, 6).Radius(st.ControlRadius).
						AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).Tooltip(i18n.T("gotta.activity.back_parent"))
					if pb.Hovered() {
						pb = pb.Background(theme.PillHover(u))
					}
					pb.OnClick(func() { p.W.focusPaneLeaf(p.Parent) }).Children(func() {
						ui.Text(c, i18n.T("gotta.activity.back_parent")).FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).SingleLine()
					})
				}
				return
			}

			if ts.Status == "working" {
				ui.Spinner(c).Size(12, 12).TextColor(badgeFg)
			} else {
				ui.Icon(c, headIcon).Size(13, 13).TextColor(badgeFg).Shrink(0)
			}
			ui.Row(c).Padding(1, 6).Radius(st.BadgeRadius).Background(badgeBg).Shrink(0).Children(func() {
				ui.Text(c, badgeLbl).FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(700).TextColor(badgeFg).SingleLine()
			})
			ui.Text(c, ts.Title).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(600).
				TextColor(u.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(48)
			if !ts.CanSend {
				ui.Row(c).Padding(1, 6).Radius(st.BadgeRadius).Background(u.Text.Alpha(0.06)).Shrink(0).Children(func() {
					ui.Text(c, i18n.T("gotta.activity.read_only")).FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).SingleLine()
				})
			}
			if ts.Model != "" || ts.Effort != "" {
				me := ts.Model
				if ts.Effort != "" {
					if me != "" {
						me += " · " + ts.Effort
					} else {
						me = ts.Effort
					}
				}
				ui.Row(c).Padding(1, 6).Radius(st.BadgeRadius).Background(u.Text.Alpha(0.06)).Shrink(0).Children(func() {
					ui.Text(c, me).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).SingleLine()
				})
			}
			if ts.ThreadID != "" {
				rb := ui.Row(c).Size(24, 24).Radius(st.ControlRadius).Justify(ui.Center).AlignItems(ui.Center).
					Cursor(ui.CursorPointer).Tooltip(i18n.T("gotta.activity.refresh_thread"))
				if rb.Hovered() {
					rb = rb.Background(theme.PillHover(u))
				}
				rb.OnClick(func() { p.refreshTranscript() }).Children(func() {
					ui.Icon(c, icons.Refresh).Size(12, 12).TextColor(u.TextMuted)
				})
			}
			if p.W != nil && p.Parent != nil {
				bb := ui.Row(c).Height(24).Padding(0, 7).Gap(4).Radius(st.ControlRadius).
					AlignItems(ui.Center).Cursor(ui.CursorPointer).Tooltip(i18n.T("gotta.activity.open_board"))
				if bb.Hovered() {
					bb = bb.Background(theme.PillHover(u))
				}
				bb.OnClick(func() { p.W.OpenSubagentsBoardPane(p.Parent, false) }).Children(func() {
					ui.Icon(c, icons.ListTree).Size(11, 11).TextColor(u.TextMuted)
				})
			}
			if p.Parent != nil && p.W != nil {
				pb := ui.Row(c).Height(24).Padding(0, 7).Gap(4).Radius(st.ControlRadius).
					AlignItems(ui.Center).Cursor(ui.CursorPointer).Tooltip(i18n.T("gotta.activity.back_parent"))
				if pb.Hovered() {
					pb = pb.Background(theme.PillHover(u))
				}
				pb.OnClick(func() { p.W.focusPaneLeaf(p.Parent) }).Children(func() {
					ui.Text(c, i18n.T("gotta.activity.back_parent")).FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).SingleLine()
				})
			}
		})
		ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))

		// Conversation body
		ui.Scroll(c).TrackScroll(&p.scroll).Grow(1).Shrink(1).MinHeight(0).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Padding(14, 16, 18, 16).Gap(10).Selectable().SelectionColor(u.Accent.Alpha(0.32)).Children(func() {
				if len(ts.Messages) == 0 && ts.Streaming == "" && ts.Err == "" {
					hint := i18n.T("gotta.activity.btw_empty")
					if !isBTW {
						hint = i18n.T("gotta.activity.board_empty")
					}
					ui.Text(c, hint).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted).Wrap()
				}
				for _, m := range ts.Messages {
					renderSideMessage(c, u, st, m, badgeFg)
				}
				if ts.Streaming != "" {
					ui.Column(c).FillWidth().Gap(4).Children(func() {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Spinner(c).Size(10, 10).TextColor(badgeFg)
							ui.Text(c, badgeLbl).FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).TextColor(badgeFg).SingleLine()
						})
						renderMarkdown(c, u, ts.Streaming, nil, mdCallbacks{w: p.W})
					})
				}
				if ts.Err != "" {
					ui.Row(c).FillWidth().Padding(8, 10).Radius(st.ControlRadius).
						Background(theme.RiskDestructiveBg(u)).Border(1, theme.StatusError(u).Alpha(0.35)).Children(func() {
						ui.Text(c, ts.Err).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(theme.StatusError(u)).Wrap()
					})
				}
			})
		})

		ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))

		// Capability-gated footer composer or read-only notice.
		if ts.CanSend {
			draftPtr := p.draftPtr(p.ThreadKey)
			hint := i18n.T("gotta.activity.sub_input_hint")
			if isBTW {
				hint = i18n.T("gotta.activity.side_input_hint")
			}
			ui.Row(c).FillWidth().Padding(8, 12).Gap(8).AlignItems(ui.Center).Background(theme.ChromeBg(u)).Children(func() {
				inpBox := ui.Row(c).Grow(1).Shrink(1).MinWidth(0).Height(32).Padding(0, 10).AlignItems(ui.Center)
				inpBox = applyControlChrome(inpBox, u, st, theme.InputBg(u), theme.CardBorder(u))
				inpBox.Children(func() {
					ti := ui.TextInput(c.Key("side-input-"+p.ThreadKey), draftPtr).Grow(1).FillHeight().
						Placeholder(hint).FontSize(fonts.Scale(fonts.SizeCaption)).
						Background(ui.Transparent).Border(0, ui.Transparent).
						OnSubmit(func() { p.sendDraft() })
					if p.wantFocus {
						ti.Focus()
						p.wantFocus = false
					}
				})
				canGo := strings.TrimSpace(*draftPtr) != "" && ts.Status != "working"
				sb := ui.Row(c).Height(32).Padding(0, 12).Gap(5).Radius(st.ControlRadius).
					Justify(ui.Center).AlignItems(ui.Center).Shrink(0)
				fg := u.TextMuted
				if canGo {
					sb = sb.Background(u.Accent).Cursor(ui.CursorPointer)
					fg = u.AccentText
					if sb.Hovered() {
						sb = sb.Background(u.Accent.Alpha(0.88))
					}
					sb.OnClick(func() { p.sendDraft() })
				} else {
					sb = sb.Background(theme.InputBg(u))
				}
				sb.Children(func() {
					if ts.Status == "working" {
						ui.Spinner(c).Size(12, 12).TextColor(fg)
					} else {
						ui.Icon(c, icons.ArrowUp).Size(12, 12).TextColor(fg)
					}
					ui.Text(c, i18n.T("gotta.activity.send")).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).TextColor(fg).SingleLine()
				})
			})
		} else {
			roHint := i18n.T("gotta.activity.read_only_hint")
			if isBTW {
				roHint = i18n.T("gotta.activity.btw_read_only_hint")
			}
			ui.Row(c).FillWidth().Padding(8, 14).Gap(6).AlignItems(ui.Center).Background(theme.ChromeBg(u)).Children(func() {
				ui.Icon(c, icons.Lock).Size(11, 11).TextColor(u.TextMuted).Shrink(0)
				ui.Text(c, roHint).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).Wrap()
			})
		}
	})
}

func renderSideMessage(c *ui.Context, u *ui.Theme, st theme.Style, m agentproto.SideMessage, accentCol ui.Color) {
	switch m.Role {
	case "user":
		card := ui.Column(c).FillWidth().Padding(8, 11).Radius(st.ControlRadius).Background(u.Accent.Alpha(0.10))
		if st.ControlBorderW > 0 {
			card = card.Border(st.ControlBorderW, u.Accent.Alpha(0.24))
		}
		card.Children(func() {
			ui.Text(c, m.Text).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.Text).Wrap()
		})
	case "tool":
		dotCol := u.TextMuted.Alpha(0.55)
		switch strings.ToLower(m.Status) {
		case "running", "in_progress":
			dotCol = theme.StatusWorking(u)
		case "done", "completed":
			dotCol = theme.StatusDone(u)
		case "failed", "error":
			dotCol = theme.StatusError(u)
		}
		ui.Row(c).FillWidth().Padding(5, 9).Gap(7).Radius(st.ControlRadius).Background(theme.InputBg(u)).AlignItems(ui.Start).Children(func() {
			if strings.EqualFold(m.Status, "running") || strings.EqualFold(m.Status, "in_progress") {
				ui.Spinner(c).Size(10, 10).TextColor(dotCol)
			} else {
				ui.Box(c).Size(6, 6).Margin(4, 0, 0, 0).Radius(3).Background(dotCol).Shrink(0)
			}
			ui.Text(c, m.Text).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).Grow(1).MinWidth(0).Wrap()
		})
	case "system":
		ui.Text(c, m.Text).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).Wrap()
	default:
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			renderMarkdown(c, u, m.Text, nil, mdCallbacks{})
		})
	}
}

// SubagentsBoardPane shows multiple subagents concurrently in a responsive
// multi-card grid so the user can monitor details and message capable subagents
// side-by-side without cluttering the main conversation timeline.
type SubagentsBoardPane struct {
	W      *Workspace
	Parent *AgentSessionPane
	Sess   *agentproto.Session

	filter  string // "" | "working" | "done" | "error"
	drafts  map[string]*string
	gridHnd ui.Handle
	scroll  ui.ScrollState
}

func NewSubagentsBoardPane(w *Workspace, parent *AgentSessionPane) *SubagentsBoardPane {
	var sess *agentproto.Session
	if parent != nil {
		sess = parent.Sess
	}
	return &SubagentsBoardPane{
		W:      w,
		Parent: parent,
		Sess:   sess,
		drafts: map[string]*string{},
	}
}

func (b *SubagentsBoardPane) draftPtr(key string) *string {
	if b.drafts == nil {
		b.drafts = map[string]*string{}
	}
	if p, ok := b.drafts[key]; ok {
		return p
	}
	s := ""
	b.drafts[key] = &s
	return &s
}

func (b *SubagentsBoardPane) Title() string { return i18n.T("gotta.activity.board_title") }
func (b *SubagentsBoardPane) CWD() string {
	if b.Parent != nil {
		return b.Parent.CWD()
	}
	return ""
}
func (b *SubagentsBoardPane) Close()        {}
func (b *SubagentsBoardPane) Exited() bool  { return false }
func (b *SubagentsBoardPane) OnExit(func()) {}

func (b *SubagentsBoardPane) View(c *ui.Context) ui.Element {
	u := c.Theme()
	st := theme.CurrentStyle()
	var items []agentproto.SideThreadState
	if b.Sess != nil {
		for _, ts := range b.Sess.SideThreads() {
			if ts.Kind != "subagent" {
				continue
			}
			if b.filter != "" && ts.Status != b.filter {
				continue
			}
			items = append(items, ts)
		}
	}

	return ui.Column(c).Fill().Background(theme.PaneCardBg(u)).Children(func() {
		ui.Row(c).FillWidth().Height(36).Padding(0, 12).Gap(8).
			Background(theme.ChromeBg(u)).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.ListTree).Size(13, 13).TextColor(u.Accent).Shrink(0)
			ui.Text(c, i18n.T("gotta.activity.board_title")).FontSize(fonts.Scale(fonts.SizeCaption)).
				FontWeight(600).TextColor(u.Text).SingleLine()
			ui.Text(c, fmt.Sprintf("%d", len(items))).FontSize(fonts.Scale(fonts.SizeBadge)).
				TextColor(u.TextMuted).SingleLine()
			ui.Spacer(c)
			filters := []struct {
				id, lbl string
			}{
				{"", i18n.T("gotta.activity.filter_all")},
				{"working", i18n.T("gotta.activity.filter_running")},
				{"done", i18n.T("gotta.activity.filter_done")},
				{"error", i18n.T("gotta.activity.filter_error")},
			}
			for _, f := range filters {
				f := f
				active := b.filter == f.id
				pill := ui.Row(c).Height(22).Padding(0, 8).Radius(st.BadgeRadius).AlignItems(ui.Center).Cursor(ui.CursorPointer)
				fg := u.TextMuted
				if active {
					pill = pill.Background(theme.PillActive(u))
					fg = u.Accent
				} else if pill.Hovered() {
					pill = pill.Background(theme.PillHover(u))
					fg = u.Text
				}
				pill.OnClick(func() {
					b.filter = f.id
					if b.W != nil {
						b.W.changed()
					}
				}).Children(func() {
					ui.Text(c, f.lbl).FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).TextColor(fg).SingleLine()
				})
			}
		})
		ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))

		sc := ui.Scroll(c).TrackScroll(&b.scroll).Grow(1).Shrink(1).MinHeight(0).FillWidth().Bind(&b.gridHnd)
		availW := b.gridHnd.Bounds(c).W
		cols := 2
		if availW > 0 && availW < 640 {
			cols = 1
		}
		sc.Children(func() {
			ui.Column(c).FillWidth().Padding(14).Gap(12).Children(func() {
				if len(items) == 0 {
					ui.Text(c, i18n.T("gotta.activity.board_empty")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted)
					return
				}
				for off := 0; off < len(items); off += cols {
					end := min(off+cols, len(items))
					ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Stretch).Children(func() {
						for _, ts := range items[off:end] {
							b.renderSubagentBoardCard(c, u, st, ts)
						}
						for pad := end - off; pad < cols; pad++ {
							ui.Box(c).Grow(1).MinWidth(0)
						}
					})
				}
			})
		})
	})
}

func (b *SubagentsBoardPane) renderSubagentBoardCard(c *ui.Context, u *ui.Theme, st theme.Style, ts agentproto.SideThreadState) {
	statusCol := theme.StatusDone(u)
	switch ts.Status {
	case "working":
		statusCol = theme.StatusWorking(u)
	case "error":
		statusCol = theme.StatusError(u)
	}
	card := ui.Column(c).Key("board:" + ts.ID).Grow(1).Shrink(1).MinWidth(0).Height(340).Padding(10, 12).Gap(8)
	card = applyCardChrome(card, u, st, theme.ComposerBg(u))
	card.Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			if ts.Status == "working" {
				ui.Spinner(c).Size(11, 11).TextColor(statusCol)
			} else {
				ui.Box(c).Size(7, 7).Radius(4).Background(statusCol).Shrink(0)
			}
			ui.Text(c, ts.Title).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(600).
				TextColor(u.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(40)
			if ts.Role != "" {
				ui.Row(c).Padding(1, 5).Radius(st.BadgeRadius).Background(u.Accent.Alpha(0.12)).Shrink(0).Children(func() {
					ui.Text(c, ts.Role).FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).TextColor(u.Accent).SingleLine()
				})
			}
			expBtn := ui.Row(c).Size(22, 22).Radius(st.ControlRadius).Justify(ui.Center).AlignItems(ui.Center).
				Cursor(ui.CursorPointer).Shrink(0).Tooltip(i18n.T("gotta.activity.open_details"))
			if expBtn.Hovered() {
				expBtn = expBtn.Background(theme.PillHover(u))
			}
			expBtn.OnClick(func() {
				if b.W != nil && b.Parent != nil {
					b.W.OpenSideThreadPane(b.Parent, ts.ID, false)
				}
			}).Children(func() {
				ui.Icon(c, icons.PiP).Size(11, 11).TextColor(u.TextMuted)
			})
		})
		ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))

		ui.Scroll(c).Grow(1).Shrink(1).MinHeight(0).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Gap(6).Selectable().SelectionColor(u.Accent.Alpha(0.28)).Children(func() {
				for _, m := range ts.Messages {
					renderSideMessage(c, u, st, m, statusCol)
				}
				if ts.Streaming != "" {
					renderMarkdown(c, u, ts.Streaming, nil, mdCallbacks{w: b.W})
				}
				if ts.Err != "" {
					ui.Text(c, ts.Err).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(theme.StatusError(u)).Wrap()
				}
			})
		})

		if ts.CanSend {
			draftPtr := b.draftPtr(ts.ID)
			key := ts.ID
			sendFn := func() {
				msg := strings.TrimSpace(*draftPtr)
				if msg == "" || b.Sess == nil {
					return
				}
				*draftPtr = ""
				if b.W != nil {
					b.W.changed()
				}
				sess := b.Sess
				go func() { _ = sess.SendSubagentMessage(context.Background(), key, msg) }()
			}
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				_ = ui.TextInput(c.Key("board-in-"+ts.ID), draftPtr).Grow(1).Height(26).
					Placeholder(i18n.T("gotta.activity.sub_input_hint")).
					FontSize(fonts.Scale(fonts.SizeBadge)).
					Radius(st.ControlRadius).Background(theme.InputBg(u)).Border(st.ControlBorderW, theme.CardBorder(u)).
					OnSubmit(sendFn)
			})
		} else {
			ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icons.Lock).Size(10, 10).TextColor(u.TextMuted.Alpha(0.7)).Shrink(0)
				ui.Text(c, i18n.T("gotta.activity.read_only")).FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted.Alpha(0.8)).SingleLine()
			})
		}
	})
}

// OpenSideThreadPane opens or focuses a SideThreadPane for threadKey.
// For BTW threads, if another BTW SideThreadPane already exists for the same
// session, it switches that pane to threadKey (with a multi-BTW tab strip) so
// opening multiple BTW conversations does not crush the main chat width.
func (w *Workspace) OpenSideThreadPane(parent *AgentSessionPane, threadKey string, splitRight bool) {
	w.openSideThreadPane(parent, threadKey, splitRight, false)
}

// OpenSideThreadPaneSplit always opens threadKey in its own split-right pane,
// allowing multiple BTW or subagent conversations to be viewed side-by-side.
func (w *Workspace) OpenSideThreadPaneSplit(parent *AgentSessionPane, threadKey string) {
	w.openSideThreadPane(parent, threadKey, true, true)
}

func (w *Workspace) openSideThreadPane(parent *AgentSessionPane, threadKey string, splitRight, forceNewSplit bool) {
	if w == nil || parent == nil || parent.Sess == nil || threadKey == "" {
		return
	}
	for i, tb := range w.Tabs {
		if tb == nil {
			continue
		}
		for _, n := range tb.Leaves() {
			if sp, ok := n.Leaf.(*SideThreadPane); ok && sp.Sess == parent.Sess && sp.ThreadKey == threadKey {
				tb.Focused = n
				sp.wantFocus = true
				w.Activate(i)
				w.changed()
				return
			}
		}
	}
	ts, hasTS := parent.Sess.SideThread(threadKey)
	if !forceNewSplit && hasTS && ts.Kind == "btw" {
		for i, tb := range w.Tabs {
			if tb == nil {
				continue
			}
			for _, n := range tb.Leaves() {
				if sp, ok := n.Leaf.(*SideThreadPane); ok && sp.Sess == parent.Sess && strings.HasPrefix(sp.ThreadKey, "btw-") {
					sp.ThreadKey = threadKey
					sp.wantFocus = true
					tb.Focused = n
					w.Activate(i)
					w.changed()
					return
				}
			}
		}
	}
	sp := NewSideThreadPane(w, parent, threadKey)
	if hasTS && ts.Kind == "subagent" && ts.ThreadID != "" {
		go func() { _ = parent.Sess.RefreshSubagentThread(context.Background(), threadKey) }()
	}
	if splitRight {
		if tb, n := w.findTabNode(parent); tb != nil && n != nil {
			tb.Focused = n
			tb.SplitContent(w, DirH, sp, true)
			w.changed()
			return
		}
	}
	w.pushTabIn(sp, sp.Title(), w.curSpaceKey())
	w.changed()
}

func (w *Workspace) closePaneLeaf(leaf PaneContent) {
	for i, tb := range w.Tabs {
		if tb == nil {
			continue
		}
		for _, n := range tb.Leaves() {
			if n.Leaf == leaf {
				if len(tb.Leaves()) <= 1 {
					w.CloseTab(i)
				} else {
					tb.ClosePane(w, n)
				}
				w.changed()
				return
			}
		}
	}
}

// OpenSubagentsBoardPane opens or focuses the concurrent Multi-Subagent Board
// for parent's session.
func (w *Workspace) OpenSubagentsBoardPane(parent *AgentSessionPane, splitRight bool) {
	if w == nil || parent == nil || parent.Sess == nil {
		return
	}
	for i, tb := range w.Tabs {
		if tb == nil {
			continue
		}
		for _, n := range tb.Leaves() {
			if bp, ok := n.Leaf.(*SubagentsBoardPane); ok && bp.Sess == parent.Sess {
				tb.Focused = n
				w.Activate(i)
				w.changed()
				return
			}
		}
	}
	bp := NewSubagentsBoardPane(w, parent)
	if splitRight {
		if tb, n := w.findTabNode(parent); tb != nil && n != nil {
			tb.Focused = n
			tb.SplitContent(w, DirH, bp, true)
			w.changed()
			return
		}
	}
	w.pushTabIn(bp, bp.Title(), w.curSpaceKey())
	w.changed()
}

// OpenBTWChat creates a persistent multi-turn /btw thread (or falls back to
// opening a side thread backed by AskSideQuestion) and opens it split-right.
func (w *Workspace) OpenBTWChat(parent *AgentSessionPane, initialQ string) {
	if w == nil || parent == nil || parent.Sess == nil {
		return
	}
	sess := parent.Sess
	go func() {
		st, err := sess.OpenBTWThread(context.Background(), initialQ)
		if err != nil {
			msg := err.Error()
			w.post(func() { w.say(msg) })
			return
		}
		w.post(func() {
			w.OpenSideThreadPane(parent, st.ID, true)
		})
	}()
}

func (w *Workspace) findTabNode(leaf PaneContent) (*Tab, *PaneNode) {
	for _, tb := range w.Tabs {
		if tb == nil {
			continue
		}
		for _, n := range tb.Leaves() {
			if n.Leaf == leaf {
				return tb, n
			}
		}
	}
	return nil, nil
}

func (w *Workspace) focusPaneLeaf(leaf PaneContent) {
	for i, tb := range w.Tabs {
		if tb == nil {
			continue
		}
		for _, n := range tb.Leaves() {
			if n.Leaf == leaf {
				tb.Focused = n
				w.Activate(i)
				w.changed()
				return
			}
		}
	}
}

// OpenSidePaneDemo opens a demo Codex-style session showcasing compact inline
// BTW/subagent launch strips together with detached SideThreadPane or
// SubagentsBoardPane views (mode: "split" | "btw" | "board").
func (w *Workspace) OpenSidePaneDemo(mode string) {
	sub1 := &agentproto.ActivityCard{
		ID:        "sub-audit",
		Kind:      "subagent",
		Title:     "审计 driver_codex.go",
		Role:      "Reviewer",
		Model:     "gpt-5.4",
		Effort:    "high",
		Status:    "done",
		ThreadIDs: []string{"thr-audit-01"},
		Prompt:    "检查 thread/read 与 ephemeral fork 的错误处理与竞态风险。",
		Output:    "已核对完成，发现 2 处边界问题：\n\n| 模块 | 风险 | 结论 |\n| --- | --- | --- |\n| `driver_codex.go` | `sideStreams` 清理 | 已修复 |\n| `sidepane.go` | 异步刷新标志 | 已改用 atomic |",
		Steps: []agentproto.WidgetStep{
			{Title: "读取 driver_codex.go:430-660", Status: "done"},
			{Title: "运行 go test -race ./internal/agentproto", Status: "done"},
		},
	}
	sub2 := &agentproto.ActivityCard{
		ID:        "sub-tests",
		Kind:      "subagent",
		Title:     "执行多代理竞态测试",
		Role:      "Verifier",
		Model:     "gpt-5.4-mini",
		Effort:    "medium",
		Status:    "running",
		ThreadIDs: []string{"thr-verify-02"},
		Prompt:    "并行验证 ACP 与 Codex 持久 BTW 线程切换。",
		Steps: []agentproto.WidgetStep{
			{Title: "TestCodexPersistentBTWAndSubagentThread", Status: "done"},
			{Title: "TestACPPersistentBTWAndReadOnlySubagentGating", Status: "running"},
		},
	}
	sub3 := &agentproto.ActivityCard{
		ID:        "sub-claude",
		Kind:      "subagent",
		Title:     "扫描 Claude 权限规则",
		Role:      "Researcher",
		Model:     "sonnet-4.5",
		Status:    "error",
		ThreadIDs: []string{"thr-scan-03"},
		Prompt:    "检查只读子代理能力门控。",
		Detail:    "Claude 流协议不支持向子代理直发消息（仅可查看详情）。",
		Steps: []agentproto.WidgetStep{
			{Title: "扫描 driver_claude.go", Status: "done"},
			{Title: "尝试直发追问", Status: "failed"},
		},
	}
	btw1 := &agentproto.ActivityCard{
		ID:        "btw-demo-1",
		Kind:      "btw",
		Title:     "ephemeral fork 会落盘吗？",
		Prompt:    "Codex 的 ephemeral fork 会不会写入主会话历史？",
		Output:    "不会。传递 `ephemeral: true` 和 `excludeTurns: true` 后，侧聊只在内存中维持上下文，并在 `readOnly` 沙箱内运行；关闭侧窗格后释放句柄。",
		Status:    "done",
		ThreadIDs: []string{"thr-btw-01"},
	}
	btw2 := &agentproto.ActivityCard{
		ID:        "btw-demo-2",
		Kind:      "btw",
		Title:     "readOnly 沙箱允许什么？",
		Prompt:    "readOnly 沙箱下能不能读取仓库文件和运行只读检查？",
		Output:    "可以读取项目文件与查询代码上下文，但不能写入文件或修改主会话工作树；多个 BTW 会话各自拥有独立的 `threadId`。",
		Status:    "done",
		ThreadIDs: []string{"thr-btw-02"},
	}
	snap := agentproto.Snapshot{
		AgentID:      "codex",
		AgentName:    "Codex",
		Protocol:     "codex-rpc",
		TargetID:     "local",
		Cwd:          `E:\work\warp-go`,
		Usage: agentproto.Usage{
			Model: "gpt-5.4",
		},
		State:        agentproto.StateIdle,
		Capabilities: agentproto.Capabilities{
			Models:          true,
			Subagents:       true,
			SubagentInspect: true,
			SubagentChat:    true,
			SideQuestion:    true,
			SideChat:        true,
		},
		Entries: []agentproto.Entry{
			{ID: "u-1", Kind: agentproto.EntryUser, Text: "把 btw 和 subagent 从主时间线拆成独立对话窗格，并支持多子代理并发面板。"},
			{ID: "a-1", Kind: agentproto.EntryAssistant, Text: "已完成拆分：主时间线只保留紧凑的单行启动条，详情与持续对话都在独立窗格中打开。\n\n| 代理 | 子代理详情 | 子代理追问 | 持续 BTW |\n| --- | --- | --- | --- |\n| Codex | 支持 (`thread/read`) | 支持 | 支持 (`ephemeral`) |\n| ACP / AGY | 支持 | 只读 | 按 fork 能力 |\n| Claude / Pi | 支持 | 只读 | 不支持 |"},
			{ID: "e-sub1", Kind: agentproto.EntryActivity, Activity: sub1},
			{ID: "e-sub2", Kind: agentproto.EntryActivity, Activity: sub2},
			{ID: "e-sub3", Kind: agentproto.EntryActivity, Activity: sub3},
			{ID: "e-btw1", Kind: agentproto.EntryActivity, Activity: btw1},
			{ID: "e-btw2", Kind: agentproto.EntryActivity, Activity: btw2},
		},
	}
	sess := agentproto.NewDemoSession(snap)
	s1 := sess.OpenSubagentView(*sub1, "thr-audit-01")
	_ = sess.OpenSubagentView(*sub2, "thr-verify-02")
	_ = sess.OpenSubagentView(*sub3, "thr-scan-03")
	b1 := sess.OpenBTWView(*btw1)
	_ = sess.OpenBTWView(*btw2)

	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{
		TargetID: "local",
		AgentID:  "codex",
		Cwd:      `E:\work\warp-go`,
		Label:    "Codex",
	})
	w.pushTabIn(pane, "Codex · Side Panes", w.curSpaceKey())
	switch mode {
	case "btw":
		w.OpenSideThreadPane(pane, b1.ID, true)
	case "board":
		w.OpenSubagentsBoardPane(pane, false)
	default:
		w.OpenSideThreadPane(pane, s1.ID, true)
	}
	w.changed()
}
