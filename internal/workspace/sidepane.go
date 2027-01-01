package workspace

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/theme"
)

var subagentPollInterval = 3 * time.Second

func (w *Workspace) isPaneVisible(leaf PaneContent) bool {
	if w == nil || leaf == nil {
		return false
	}
	at := w.ActiveTab()
	if at == nil {
		return false
	}
	for _, n := range at.Leaves() {
		if n.Leaf == leaf {
			return true
		}
	}
	return false
}

func sideThreadSig(ts agentproto.SideThreadState) string {
	lastID := ""
	lastLen := 0
	if n := len(ts.Messages); n > 0 {
		lastID = ts.Messages[n-1].ID
		lastLen = len(ts.Messages[n-1].Text)
	}
	return fmt.Sprintf("%s|%d|%s|%d|%d|%d", ts.Status, len(ts.Messages), lastID, lastLen, len(ts.Streaming), len(ts.Err))
}

func updateSideScroll(sc *ui.ScrollState, sticky *bool, prevMaxY *float32, lastSig *string, sig string) bool {
	if sc == nil || sticky == nil || prevMaxY == nil || lastSig == nil {
		return false
	}
	if sc.Y > sc.MaxY {
		sc.Y = sc.MaxY
	}
	userScrolledUp := sc.MaxY > 24 &&
		sc.Y < sc.MaxY-28 &&
		(*prevMaxY <= 0 || sc.Y < *prevMaxY-28)
	if !sc.Scrolling() && userScrolledUp {
		*sticky = false
	}
	sigChanged := sig != *lastSig
	maxChanged := sc.MaxY != *prevMaxY
	snapNow := false
	if sigChanged || maxChanged {
		*lastSig = sig
		*prevMaxY = sc.MaxY
		if *sticky && !sc.Scrolling() {
			sc.Y = sc.MaxY
			snapNow = true
		}
	} else if sc.MaxY > 0 && sc.Y >= sc.MaxY-12 && !sc.Scrolling() {
		*sticky = true
		sc.Y = sc.MaxY
	}
	return snapNow
}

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

	drafts        map[string]*string
	sending       map[string]bool
	pendingText   map[string]string
	expanded      map[string]bool
	scroll        ui.ScrollState
	stickyBottom  bool
	prevMaxY      float32
	lastSig       string
	wantFocus     bool
	refreshing    atomic.Bool
	pollTimer     *time.Timer
	closed        bool
	refreshedOnce bool
	lastStatus    string
	cachedSess    *agentproto.Session
	cachedRev     uint64
	cachedKey     string
	cachedTS      agentproto.SideThreadState
	cachedOK      bool
	cachedBlocks  []sideTimelineBlock
}

func NewSideThreadPane(w *Workspace, parent *AgentSessionPane, threadKey string) *SideThreadPane {
	var sess *agentproto.Session
	if parent != nil {
		sess = parent.Sess
	}
	return &SideThreadPane{
		W:            w,
		Parent:       parent,
		Sess:         sess,
		ThreadKey:    threadKey,
		drafts:       map[string]*string{},
		sending:      map[string]bool{},
		pendingText:  map[string]string{},
		expanded:     map[string]bool{},
		stickyBottom: true,
		wantFocus:    true,
	}
}

func (p *SideThreadPane) viewSideThread(sess *agentproto.Session) (agentproto.SideThreadState, []sideTimelineBlock, bool) {
	if sess == nil {
		return agentproto.SideThreadState{}, nil, false
	}
	rev := sess.Rev()
	if rev != 0 && p.cachedSess == sess && p.cachedRev == rev && p.cachedKey == p.ThreadKey {
		return p.cachedTS, p.cachedBlocks, p.cachedOK
	}
	ts, ok := sess.SideThread(p.ThreadKey)
	var blocks []sideTimelineBlock
	if ok {
		blocks = groupSideMessages(ts.Messages)
	}
	p.cachedSess = sess
	p.cachedRev = rev
	p.cachedKey = p.ThreadKey
	p.cachedTS = ts
	p.cachedOK = ok
	p.cachedBlocks = blocks
	return ts, blocks, ok
}

func (p *SideThreadPane) sess() *agentproto.Session {
	if p.Parent != nil && p.Parent.Sess != nil {
		return p.Parent.Sess
	}
	return p.Sess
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
	if sess := p.sess(); sess != nil {
		if st, ok := sess.SideThread(p.ThreadKey); ok {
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

func (p *SideThreadPane) stopPollTimer() {
	if p.pollTimer != nil {
		p.pollTimer.Stop()
		p.pollTimer = nil
	}
}

func (p *SideThreadPane) Close() {
	p.closed = true
	p.stopPollTimer()
	sess := p.sess()
	if sess == nil || !strings.HasPrefix(p.ThreadKey, "btw-") {
		return
	}
	// Do not tear down the backend BTW thread if another split pane still shows it.
	if p.W != nil {
		for _, tb := range p.W.Tabs {
			if tb == nil {
				continue
			}
			for _, n := range tb.Leaves() {
				if sp, ok := n.Leaf.(*SideThreadPane); ok && sp != p && sp.sess() == sess && sp.ThreadKey == p.ThreadKey {
					return
				}
			}
		}
	}
	sess.CloseSideThread(p.ThreadKey)
}

func (p *SideThreadPane) Exited() bool  { return false }
func (p *SideThreadPane) OnExit(func()) {}

func (p *SideThreadPane) sendDraft() {
	dp := p.draftPtr(p.ThreadKey)
	msg := strings.TrimSpace(*dp)
	sess := p.sess()
	if msg == "" || sess == nil {
		return
	}
	st, ok := sess.SideThread(p.ThreadKey)
	if !ok || !st.CanSend || st.Status == "working" || p.sending[p.ThreadKey] {
		return
	}
	*dp = ""
	key := p.ThreadKey
	kind := st.Kind
	if p.sending == nil {
		p.sending = map[string]bool{}
	}
	if p.pendingText == nil {
		p.pendingText = map[string]string{}
	}
	p.sending[key] = true
	p.pendingText[key] = msg
	w := p.W
	if w != nil {
		w.changed()
	}
	go func() {
		var err error
		if kind == "btw" {
			err = sess.SendBTWMessage(context.Background(), key, msg)
		} else {
			err = sess.SendSubagentMessage(context.Background(), key, msg)
		}
		if w != nil {
			w.post(func() {
				delete(p.sending, key)
				delete(p.pendingText, key)
				if err != nil {
					w.say(err.Error())
				}
				w.changed()
			})
		} else {
			delete(p.sending, key)
			delete(p.pendingText, key)
		}
	}()
}

func (p *SideThreadPane) closeBTWTab(id string, remaining []agentproto.SideThreadState) {
	sess := p.sess()
	if sess == nil || id == "" {
		return
	}
	sess.CloseSideThread(id)
	if p.W != nil {
		for _, tb := range p.W.Tabs {
			if tb == nil {
				continue
			}
			for _, n := range tb.Leaves() {
				if sp, ok := n.Leaf.(*SideThreadPane); ok && sp != p && sp.sess() == sess && sp.ThreadKey == id {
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
	sess := p.sess()
	if sess == nil || !p.refreshing.CompareAndSwap(false, true) {
		return
	}
	if p.W != nil {
		p.W.changed()
	}
	key := p.ThreadKey
	w := p.W
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		_ = sess.RefreshSubagentThread(ctx, key)
		cancel()
		p.refreshing.Store(false)
		if w != nil {
			w.post(func() {
				w.changed()
			})
		}
	}()
}

func (p *SideThreadPane) ensureSubagentAutoRefresh(ts agentproto.SideThreadState) {
	sess := p.sess()
	if ts.Kind != "subagent" || ts.ThreadID == "" || p.closed || sess == nil || sess.Exited() {
		p.stopPollTimer()
		return
	}
	needImmediate := !p.refreshedOnce || (p.lastStatus == "working" && ts.Status != "working")
	p.refreshedOnce = true
	p.lastStatus = ts.Status
	if needImmediate {
		p.refreshTranscript()
	}
	if ts.Status == "working" {
		if p.pollTimer == nil && p.W != nil {
			w := p.W
			p.pollTimer = time.AfterFunc(subagentPollInterval, func() {
				w.post(func() {
					p.pollTimer = nil
					if p.closed || !w.isPaneVisible(p) {
						return
					}
					p.refreshTranscript()
					w.changed()
				})
			})
		}
	} else {
		p.stopPollTimer()
	}
}

func (p *SideThreadPane) View(c *ui.Context) ui.Element {
	u := c.Theme()
	st := theme.CurrentStyle()
	sess := p.sess()
	if sess == nil {
		p.stopPollTimer()
		return ui.Box(c).Fill().Center().Background(theme.PaneCardBg(u)).Children(func() {
			ui.Text(c, i18n.T("gotta.activity.board_empty")).TextColor(u.TextMuted)
		})
	}
	ts, blocks, ok := p.viewSideThread(sess)
	if !ok {
		p.stopPollTimer()
		return ui.Box(c).Fill().Center().Background(theme.PaneCardBg(u)).Children(func() {
			ui.Text(c, i18n.T("gotta.activity.board_empty")).TextColor(u.TextMuted)
		})
	}

	isBTW := ts.Kind == "btw"
	if !isBTW {
		p.ensureSubagentAutoRefresh(ts)
	} else {
		p.stopPollTimer()
	}
	var btwList []agentproto.SideThreadState
	if isBTW {
		btwList = sess.BTWThreads()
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
					pb := ui.Row(c).Size(22, 22).Radius(st.ControlRadius).
						Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).Tooltip(i18n.T("gotta.activity.back_parent"))
					if pb.Hovered() {
						pb = pb.Background(theme.PillHover(u))
					}
					pb.OnClick(func() { p.W.focusPaneLeaf(p.Parent) }).Children(func() {
						ui.Icon(c, icons.ChevStart).Size(12, 12).TextColor(u.TextMuted)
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
					if p.refreshing.Load() {
						ui.Spinner(c).Size(12, 12).TextColor(u.TextMuted)
					} else {
						ui.Icon(c, icons.Refresh).Size(12, 12).TextColor(u.TextMuted)
					}
				})
			}
			if p.W != nil && p.Parent != nil {
				bb := ui.Row(c).Size(24, 24).Radius(st.ControlRadius).
					Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).Tooltip(i18n.T("gotta.activity.open_board"))
				if bb.Hovered() {
					bb = bb.Background(theme.PillHover(u))
				}
				bb.OnClick(func() { p.W.OpenSubagentsBoardPane(p.Parent, false) }).Children(func() {
					ui.Icon(c, icons.ListTree).Size(12, 12).TextColor(u.TextMuted)
				})
			}
			if p.Parent != nil && p.W != nil {
				pb := ui.Row(c).Size(24, 24).Radius(st.ControlRadius).
					Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).Tooltip(i18n.T("gotta.activity.back_parent"))
				if pb.Hovered() {
					pb = pb.Background(theme.PillHover(u))
				}
				pb.OnClick(func() { p.W.focusPaneLeaf(p.Parent) }).Children(func() {
					ui.Icon(c, icons.ChevStart).Size(12, 12).TextColor(u.TextMuted)
				})
			}
		})
		ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))

		// Conversation body
		if p.expanded == nil {
			p.expanded = map[string]bool{}
		}
		snapNow := updateSideScroll(&p.scroll, &p.stickyBottom, &p.prevMaxY, &p.lastSig, sideThreadSig(ts))
		ui.Scroll(c).TrackScroll(&p.scroll).Grow(1).Shrink(1).MinHeight(0).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Padding(14, 16, 18, 16).Gap(8).Selectable().SelectionColor(u.Accent.Alpha(0.32)).Children(func() {
				if len(ts.Messages) == 0 && ts.Streaming == "" && ts.Err == "" {
					hint := i18n.T("gotta.activity.btw_empty")
					if !isBTW {
						hint = i18n.T("gotta.activity.board_empty")
					}
					ui.Text(c, hint).FontSize(fonts.ChatScale(fonts.SizeCaption)).TextColor(u.TextMuted).Wrap()
				}
				renderSideTimeline(c, u, st, p.ThreadKey, ts, blocks, p.expanded, badgeFg, !isBTW, false, p.W)
				if ts.Streaming != "" {
					ui.Column(c).FillWidth().Gap(4).Children(func() {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Spinner(c).Size(10, 10).TextColor(badgeFg)
							ui.Text(c, badgeLbl).FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).TextColor(badgeFg).SingleLine()
						})
						renderMarkdown(c, u, ts.Streaming, nil, mdCallbacks{w: p.W})
					})
				} else if p.sending[ts.ID] || ts.Status == "working" {
					ui.Column(c).FillWidth().Gap(6).Children(func() {
						if pt := strings.TrimSpace(p.pendingText[ts.ID]); pt != "" && p.sending[ts.ID] {
							renderSideMessage(c, u, st, agentproto.SideMessage{Role: "user", Text: pt}, badgeFg)
						}
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Spinner(c).Size(10, 10).TextColor(badgeFg)
							ui.Text(c, i18n.T("gotta.proto.waiting_active")).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
								TextColor(u.TextMuted).SingleLine()
						})
					})
				}
				if ts.Err != "" {
					ui.Row(c).FillWidth().Padding(8, 10).Radius(st.ControlRadius).
						Background(theme.RiskDestructiveBg(u)).Border(1, theme.StatusError(u).Alpha(0.35)).Children(func() {
						ui.Text(c, ts.Err).FontSize(fonts.ChatScale(fonts.SizeCaption)).TextColor(theme.StatusError(u)).Wrap()
					})
				}
				bottom := ui.Box(c).Size(0, 0)
				if snapNow {
					bottom.ScrollIntoView(ui.ScrollIntoViewOptions{Block: ui.ScrollEnd})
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

type sideToolGroup struct {
	id          string
	msgs        []agentproto.SideMessage
	leadPreview string
	hasRunning  bool
}

type sideTimelineBlock struct {
	group           *sideToolGroup
	msg             *agentproto.SideMessage
	isLastAssistant bool
}

func groupSideMessages(msgs []agentproto.SideMessage) []sideTimelineBlock {
	if len(msgs) == 0 {
		return nil
	}
	lastAstIdx := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role != "user" && msgs[i].Role != "tool" && msgs[i].Role != "system" {
			lastAstIdx = i
			break
		}
	}
	var out []sideTimelineBlock
	for i := 0; i < len(msgs); {
		m := msgs[i]
		if m.Role == "tool" || m.Role == "system" {
			j := i
			hasRunning := false
			lead := ""
			for j < len(msgs) && (msgs[j].Role == "tool" || msgs[j].Role == "system") {
				if strings.EqualFold(msgs[j].Status, "running") || strings.EqualFold(msgs[j].Status, "in_progress") {
					hasRunning = true
				}
				if lead == "" {
					cand := strings.TrimSpace(msgs[j].ToolName)
					if cand == "" {
						cand = singleLinePreview(msgs[j].Text, 72)
					} else if prev := singleLinePreview(msgs[j].Text, 56); prev != "" && prev != cand {
						cand += " · " + prev
					}
					lead = singleLinePreview(cand, 80)
				}
				j++
			}
			gid := fmt.Sprintf("tg-%s", m.ID)
			if m.ID == "" {
				gid = fmt.Sprintf("tg-%d", i)
			}
			grp := &sideToolGroup{
				id:          gid,
				msgs:        append([]agentproto.SideMessage(nil), msgs[i:j]...),
				leadPreview: lead,
				hasRunning:  hasRunning,
			}
			out = append(out, sideTimelineBlock{group: grp})
			i = j
			continue
		}
		cp := m
		out = append(out, sideTimelineBlock{
			msg:             &cp,
			isLastAssistant: i == lastAstIdx,
		})
		i++
	}
	return out
}

func renderSideTimeline(c *ui.Context, u *ui.Theme, st theme.Style, scopeID string, ts agentproto.SideThreadState, blocks []sideTimelineBlock, expanded map[string]bool, accentCol ui.Color, compactSubagent, isGridCard bool, w *Workspace) {
	toggle := func(k string) {
		expanded[k] = !expanded[k]
		if w != nil {
			w.changed()
		}
	}
	for idx, blk := range blocks {
		if blk.group != nil {
			grp := blk.group
			gk := scopeID + ":" + grp.id
			open := expanded[gk]
			ui.Column(c).Key(gk).FillWidth().Gap(3).Children(func() {
				hdr := ui.Row(c).Key(gk + ":hdr").FillWidth().Gap(6).Padding(4, 8).Radius(st.ControlRadius).
					Background(theme.InputBg(u)).AlignItems(ui.Center).Cursor(ui.CursorPointer).Unselectable()
				if hdr.Hovered() {
					hdr = hdr.Background(theme.PillHover(u))
				}
				hdr.OnClick(func() { toggle(gk) }).Children(func() {
					if grp.hasRunning {
						ui.Spinner(c).Size(10, 10).TextColor(theme.StatusWorking(u))
					} else {
						ui.Icon(c, icons.Terminal).Size(11, 11).TextColor(u.TextMuted).Shrink(0)
					}
					ui.Text(c, i18n.T("gotta.proto.steps_count", len(grp.msgs))).
						FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).
						TextColor(u.TextMuted).SingleLine().Shrink(0)
					if grp.leadPreview != "" {
						ui.Text(c, grp.leadPreview).Font(fonts.Family).
							FontSize(fonts.Scale(fonts.SizeBadge - 1)).
							TextColor(u.TextMuted.Alpha(0.76)).Grow(1).MinWidth(24).SingleLine().Ellipsis("…")
					} else {
						ui.Spacer(c)
					}
					chev := icons.Chevron
					if open {
						chev = icons.ChevDown
					}
					ui.Icon(c, chev).Size(10, 10).TextColor(u.TextMuted.Alpha(0.7)).Shrink(0)
				})
				if !open {
					return
				}
				ui.Row(c).FillWidth().PaddingStart(8).Gap(8).Children(func() {
					ui.Box(c).Width(2).FillHeight().Radius(1).Background(u.Text.Alpha(0.12))
					ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
						for sIdx, sm := range grp.msgs {
							sm := sm
							sk := fmt.Sprintf("%s:s%d", gk, sIdx)
							if sm.ID != "" {
								sk = gk + ":" + sm.ID
							}
							sOpen := expanded[sk]
							stepTitle := singleLinePreview(sm.ToolName, 64)
							stepPrev := singleLinePreview(sm.Text, 72)
							if stepTitle == "" {
								stepTitle = stepPrev
								stepPrev = ""
							} else if stepPrev == stepTitle {
								stepPrev = ""
							}
							hasDet := strings.TrimSpace(sm.Text) != ""
							ui.Column(c).Key(sk).FillWidth().Gap(3).Children(func() {
								sRow := ui.Row(c).Key(sk + ":hdr").FillWidth().Gap(6).Padding(2, 6).Radius(5).
									AlignItems(ui.Center).Unselectable()
								if hasDet {
									if sRow.Hovered() {
										sRow = sRow.Background(theme.PillHover(u))
									}
									sRow = sRow.Cursor(ui.CursorPointer).OnClick(func() { toggle(sk) })
								}
								sRow.Children(func() {
									dotCol := u.TextMuted.Alpha(0.55)
									switch strings.ToLower(sm.Status) {
									case "running", "in_progress":
										dotCol = theme.StatusWorking(u)
									case "done", "completed":
										dotCol = theme.StatusDone(u)
									case "failed", "error":
										dotCol = theme.StatusError(u)
									}
									if strings.EqualFold(sm.Status, "running") || strings.EqualFold(sm.Status, "in_progress") {
										ui.Spinner(c).Size(9, 9).TextColor(dotCol)
									} else {
										ui.Box(c).Size(5, 5).Radius(3).Background(dotCol).Shrink(0)
									}
									if stepPrev != "" {
										ui.Text(c, stepTitle).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
											FontWeight(500).TextColor(u.TextMuted).SingleLine().Ellipsis("…").Shrink(1).MinWidth(24)
										ui.Text(c, stepPrev).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
											TextColor(u.TextMuted.Alpha(0.68)).Grow(1).MinWidth(24).SingleLine().Ellipsis("…")
									} else {
										ui.Text(c, stepTitle).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
											TextColor(u.TextMuted).Grow(1).MinWidth(24).SingleLine().Ellipsis("…")
									}
									if hasDet {
										sc := icons.Chevron
										if sOpen {
											sc = icons.ChevDown
										}
										ui.Icon(c, sc).Size(9, 9).TextColor(u.TextMuted.Alpha(0.65)).Shrink(0)
									} else {
										ui.Box(c).Size(0, 0)
									}
								})
								if sOpen && hasDet {
									ui.Column(c).FillWidth().Padding(6, 9).Radius(st.ControlRadius).
										Background(theme.InputBg(u)).Border(st.ControlBorderW, theme.CardBorder(u)).Children(func() {
										ui.Text(c, trimToolOutput(sm.Text, 1000)).Font(fonts.Family).
											FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).Wrap()
									})
								}
							})
						}
					})
				})
			})
			continue
		}
		if blk.msg == nil {
			continue
		}
		m := *blk.msg
		mk := fmt.Sprintf("%s:m%d", scopeID, idx)
		if m.ID != "" {
			mk = scopeID + ":" + m.ID
		}
		if m.Role == "user" {
			if !compactSubagent {
				renderSideMessage(c, u, st, m, accentCol)
				continue
			}
			mOpen := expanded[mk]
			firstLine := strings.SplitN(strings.TrimSpace(m.Text), "\n", 2)[0]
			prev := singleLinePreview(firstLine, 120)
			ui.Column(c).Key(mk).FillWidth().Gap(3).Children(func() {
				hdr := ui.Row(c).Key(mk + ":hdr").FillWidth().Gap(7).Padding(5, 9).Radius(st.ControlRadius).
					Background(u.Accent.Alpha(0.09)).AlignItems(ui.Center).Cursor(ui.CursorPointer).Unselectable()
				if st.ControlBorderW > 0 {
					hdr = hdr.Border(st.ControlBorderW, u.Accent.Alpha(0.20))
				}
				if hdr.Hovered() {
					hdr = hdr.Background(u.Accent.Alpha(0.15))
				}
				hdr.OnClick(func() { toggle(mk) }).Children(func() {
					ui.Row(c).Size(16, 16).Radius(4).Background(u.Accent.Alpha(0.18)).
						Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Children(func() {
						ui.Text(c, "Y").FontSize(9).FontWeight(700).TextColor(u.Accent).SingleLine()
					})
					ui.Text(c, prev).FontSize(fonts.Scale(fonts.SizeBadge)).
						TextColor(u.Text).Grow(1).MinWidth(24).SingleLine().Ellipsis("…")
					chev := icons.Chevron
					if mOpen {
						chev = icons.ChevDown
					}
					ui.Icon(c, chev).Size(10, 10).TextColor(u.TextMuted.Alpha(0.75)).Shrink(0)
				})
				if mOpen {
					ui.Column(c).FillWidth().Padding(8, 10).Radius(st.ControlRadius).
						Background(u.Accent.Alpha(0.06)).Children(func() {
						ui.Text(c, m.Text).FontSize(fonts.ChatScale(fonts.SizeCaption)).TextColor(u.Text).Wrap()
					})
				}
			})
			continue
		}
		// Assistant message
		if compactSubagent && !blk.isLastAssistant {
			mOpen := expanded[mk]
			firstLine := strings.SplitN(strings.TrimSpace(m.Text), "\n", 2)[0]
			prev := singleLinePreview(firstLine, 120)
			ui.Column(c).Key(mk).FillWidth().Gap(3).Children(func() {
				hdr := ui.Row(c).Key(mk + ":hdr").FillWidth().Gap(6).Padding(4, 8).Radius(st.ControlRadius).
					Background(u.Text.Alpha(0.03)).AlignItems(ui.Center).Cursor(ui.CursorPointer).Unselectable()
				if hdr.Hovered() {
					hdr = hdr.Background(theme.PillHover(u))
				}
				hdr.OnClick(func() { toggle(mk) }).Children(func() {
					ui.Box(c).Size(5, 5).Radius(3).Background(accentCol.Alpha(0.75)).Shrink(0)
					ui.Text(c, prev).FontSize(fonts.Scale(fonts.SizeBadge)).
						TextColor(u.TextMuted).Grow(1).MinWidth(24).SingleLine().Ellipsis("…")
					chev := icons.Chevron
					if mOpen {
						chev = icons.ChevDown
					}
					ui.Icon(c, chev).Size(10, 10).TextColor(u.TextMuted.Alpha(0.7)).Shrink(0)
				})
				if mOpen {
					ui.Column(c).FillWidth().PaddingStart(10).Gap(4).Children(func() {
						renderMarkdown(c, u, m.Text, nil, mdCallbacks{})
					})
				}
			})
			continue
		}
		if compactSubagent && isGridCard {
			rs := []rune(m.Text)
			if len(rs) > 500 && !expanded[mk] {
				trunc := strings.TrimSpace(string(rs[:500])) + "…"
				ui.Column(c).Key(mk).FillWidth().Gap(4).Children(func() {
					ui.Text(c, trunc).FontSize(fonts.ChatScale(fonts.SizeCaption)).TextColor(u.Text).Wrap()
					more := ui.Row(c).Height(20).Padding(0, 6).Radius(4).AlignItems(ui.Center).Cursor(ui.CursorPointer).Unselectable()
					if more.Hovered() {
						more = more.Background(theme.PillHover(u))
					}
					more.OnClick(func() { toggle(mk) }).Children(func() {
						ui.Text(c, i18n.T("gotta.agent.expand_detail")).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
							FontWeight(600).TextColor(u.Accent).SingleLine()
					})
				})
				continue
			}
		}
		ui.Column(c).Key(mk).FillWidth().Gap(4).Children(func() {
			renderMarkdown(c, u, m.Text, nil, mdCallbacks{})
		})
	}
	_ = ts
}

func renderSideMessage(c *ui.Context, u *ui.Theme, st theme.Style, m agentproto.SideMessage, accentCol ui.Color) {
	switch m.Role {
	case "user":
		card := ui.Column(c).FillWidth().Padding(8, 11).Radius(st.ControlRadius).Background(u.Accent.Alpha(0.10))
		if st.ControlBorderW > 0 {
			card = card.Border(st.ControlBorderW, u.Accent.Alpha(0.24))
		}
		card.Children(func() {
			ui.Text(c, m.Text).FontSize(fonts.ChatScale(fonts.SizeCaption)).TextColor(u.Text).Wrap()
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
			ui.Text(c, m.Text).Font(fonts.Family).FontSize(fonts.ChatScale(fonts.SizeBadge)).TextColor(u.TextMuted).Grow(1).MinWidth(0).Wrap()
		})
	case "system":
		ui.Text(c, m.Text).FontSize(fonts.ChatScale(fonts.SizeBadge)).TextColor(u.TextMuted).Wrap()
	default:
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			renderMarkdown(c, u, m.Text, nil, mdCallbacks{})
		})
	}
}

// SubagentsBoardPane shows multiple subagents concurrently in either a focused
// sub-tabs view ("tabs") or a responsive multi-card tiled grid ("grid"), and
// auto-refreshes running subagent transcripts without manual clicks.
type SubagentsBoardPane struct {
	W      *Workspace
	Parent *AgentSessionPane
	Sess   *agentproto.Session

	viewMode       string // "swarm" | "tabs" | "grid"
	viewModeManual bool
	activeID       string
	filter         string // "" | "working" | "done" | "error"
	drafts         map[string]*string
	scrolls        map[string]*ui.ScrollState
	sticky         map[string]bool
	prevMaxY       map[string]float32
	lastSig        map[string]string
	expanded       map[string]bool
	wantFocus      bool

	swarmScroll    ui.ScrollState
	swarmSticky    bool
	swarmPrevMaxY  float32
	swarmLastSig   string
	swarmDraft     string
	swarmSending   bool
	swarmErr       string
	swarmWantFocus bool

	gridHnd ui.Handle
	scroll  ui.ScrollState

	refreshing    atomic.Bool
	pollTimer     *time.Timer
	closed        bool
	refreshedOnce map[string]bool
	lastStatus    map[string]string
	cachedSess    *agentproto.Session
	cachedRev     uint64
	cachedAll     []agentproto.SideThreadState
	cachedBlocks  map[string][]sideTimelineBlock
}

func NewSubagentsBoardPane(w *Workspace, parent *AgentSessionPane) *SubagentsBoardPane {
	var sess *agentproto.Session
	if parent != nil {
		sess = parent.Sess
	}
	mode := "tabs"
	if sess != nil && sess.HasSwarm() {
		mode = "swarm"
	} else if w != nil && (w.subagentsViewMode == "tabs" || w.subagentsViewMode == "grid") {
		mode = w.subagentsViewMode
	}
	return &SubagentsBoardPane{
		W:             w,
		Parent:        parent,
		Sess:          sess,
		viewMode:      mode,
		swarmSticky:   true,
		drafts:        map[string]*string{},
		scrolls:       map[string]*ui.ScrollState{},
		sticky:        map[string]bool{},
		prevMaxY:      map[string]float32{},
		lastSig:       map[string]string{},
		expanded:      map[string]bool{},
		refreshedOnce: map[string]bool{},
		lastStatus:    map[string]string{},
		cachedBlocks:  map[string][]sideTimelineBlock{},
	}
}

func (b *SubagentsBoardPane) viewSubagents(sess *agentproto.Session) ([]agentproto.SideThreadState, map[string][]sideTimelineBlock) {
	if sess == nil {
		return nil, nil
	}
	rev := sess.Rev()
	if rev != 0 && b.cachedSess == sess && b.cachedRev == rev && b.cachedBlocks != nil {
		return b.cachedAll, b.cachedBlocks
	}
	all := sess.SubagentThreads()
	blocks := make(map[string][]sideTimelineBlock, len(all))
	for _, ts := range all {
		blocks[ts.ID] = groupSideMessages(ts.Messages)
	}
	b.cachedSess = sess
	b.cachedRev = rev
	b.cachedAll = all
	b.cachedBlocks = blocks
	return all, blocks
}

func (b *SubagentsBoardPane) sess() *agentproto.Session {
	if b.Parent != nil && b.Parent.Sess != nil {
		return b.Parent.Sess
	}
	return b.Sess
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

func (b *SubagentsBoardPane) scrollPtr(key string) *ui.ScrollState {
	if b.scrolls == nil {
		b.scrolls = map[string]*ui.ScrollState{}
	}
	if s, ok := b.scrolls[key]; ok {
		return s
	}
	s := &ui.ScrollState{}
	b.scrolls[key] = s
	return s
}

func (b *SubagentsBoardPane) updateCardScroll(ts agentproto.SideThreadState) bool {
	if b.sticky == nil {
		b.sticky = map[string]bool{}
	}
	if b.prevMaxY == nil {
		b.prevMaxY = map[string]float32{}
	}
	if b.lastSig == nil {
		b.lastSig = map[string]string{}
	}
	sticky, ok := b.sticky[ts.ID]
	if !ok {
		sticky = true
	}
	prevMax := b.prevMaxY[ts.ID]
	lastSig := b.lastSig[ts.ID]
	snapNow := updateSideScroll(b.scrollPtr(ts.ID), &sticky, &prevMax, &lastSig, sideThreadSig(ts))
	b.sticky[ts.ID] = sticky
	b.prevMaxY[ts.ID] = prevMax
	b.lastSig[ts.ID] = lastSig
	return snapNow
}

func (b *SubagentsBoardPane) stopPollTimer() {
	if b.pollTimer != nil {
		b.pollTimer.Stop()
		b.pollTimer = nil
	}
}

func (b *SubagentsBoardPane) refreshSubagents(keys []string) {
	sess := b.sess()
	if sess == nil || len(keys) == 0 {
		return
	}
	seen := make(map[string]bool, len(keys))
	var dedup []string
	for _, k := range keys {
		if k != "" && !seen[k] {
			seen[k] = true
			dedup = append(dedup, k)
		}
	}
	if len(dedup) == 0 || !b.refreshing.CompareAndSwap(false, true) {
		return
	}
	if b.W != nil {
		b.W.changed()
	}
	w := b.W
	go func() {
		for _, k := range dedup {
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			_ = sess.RefreshSubagentThread(ctx, k)
			cancel()
		}
		b.refreshing.Store(false)
		if w != nil {
			w.post(func() {
				w.changed()
			})
		}
	}()
}

func (b *SubagentsBoardPane) ensureAutoRefresh(all []agentproto.SideThreadState) {
	sess := b.sess()
	if b.closed || sess == nil || sess.Exited() {
		b.stopPollTimer()
		return
	}
	if b.refreshedOnce == nil {
		b.refreshedOnce = map[string]bool{}
	}
	if b.lastStatus == nil {
		b.lastStatus = map[string]string{}
	}
	var immediate []string
	anyWorking := false
	for _, ts := range all {
		if ts.Status == "working" {
			anyWorking = true
		}
		if ts.ThreadID != "" {
			if !b.refreshedOnce[ts.ID] || (b.lastStatus[ts.ID] == "working" && ts.Status != "working") {
				immediate = append(immediate, ts.ID)
			}
			b.refreshedOnce[ts.ID] = true
		}
		b.lastStatus[ts.ID] = ts.Status
	}
	if len(immediate) > 0 {
		b.refreshSubagents(immediate)
	}
	if anyWorking == false {
		if sw := sess.SwarmSnapshot(); sw != nil {
			for _, m := range sw.Members {
				if m.Status == "working" {
					anyWorking = true
					break
				}
			}
		}
	}
	if anyWorking && b.W != nil {
		if b.pollTimer == nil {
			w := b.W
			b.pollTimer = time.AfterFunc(subagentPollInterval, func() {
				w.post(func() {
					b.pollTimer = nil
					if b.closed || !w.isPaneVisible(b) {
						return
					}
					curSess := b.sess()
					if curSess == nil || curSess.Exited() {
						return
					}
					var workingKeys []string
					for _, ts := range curSess.SubagentThreads() {
						if ts.Status == "working" && ts.ThreadID != "" {
							workingKeys = append(workingKeys, ts.ID)
						}
					}
					if len(workingKeys) > 0 {
						b.refreshSubagents(workingKeys)
					}
					w.changed()
				})
			})
		}
	} else {
		b.stopPollTimer()
	}
}

func (b *SubagentsBoardPane) Title() string {
	if sess := b.sess(); sess != nil {
		if sw := sess.SwarmSnapshot(); sw != nil {
			t := strings.TrimSpace(sw.Title)
			if t == "" {
				t = strings.TrimSpace(sw.GoalTitle)
			}
			if t != "" {
				r := []rune(t)
				if len(r) > 22 {
					t = string(r[:22]) + "…"
				}
				return "Swarm · " + t
			}
			return i18n.T("gotta.swarm.title")
		}
	}
	return i18n.T("gotta.activity.board_title")
}
func (b *SubagentsBoardPane) CWD() string {
	if b.Parent != nil {
		return b.Parent.CWD()
	}
	return ""
}
func (b *SubagentsBoardPane) Close() {
	b.closed = true
	b.stopPollTimer()
}
func (b *SubagentsBoardPane) Exited() bool  { return false }
func (b *SubagentsBoardPane) OnExit(func()) {}

func (b *SubagentsBoardPane) View(c *ui.Context) ui.Element {
	u := c.Theme()
	st := theme.CurrentStyle()
	var swarm *agentproto.SwarmState
	if sess := b.sess(); sess != nil {
		swarm = sess.SwarmSnapshot()
	}
	if swarm != nil && !b.viewModeManual && b.viewMode != "swarm" {
		b.viewMode = "swarm"
	} else if b.viewMode != "swarm" && b.viewMode != "tabs" && b.viewMode != "grid" {
		if swarm != nil {
			b.viewMode = "swarm"
		} else if b.W != nil && (b.W.subagentsViewMode == "tabs" || b.W.subagentsViewMode == "grid") {
			b.viewMode = b.W.subagentsViewMode
		} else {
			b.viewMode = "tabs"
		}
	} else if b.viewMode == "swarm" && swarm == nil {
		b.viewMode = "tabs"
	}
	var all []agentproto.SideThreadState
	var blocksByID map[string][]sideTimelineBlock
	var items []agentproto.SideThreadState
	if sess := b.sess(); sess != nil {
		all, blocksByID = b.viewSubagents(sess)
		b.ensureAutoRefresh(all)
		for _, ts := range all {
			if b.filter != "" && ts.Status != b.filter {
				continue
			}
			items = append(items, ts)
		}
	} else {
		b.stopPollTimer()
	}
	if b.expanded == nil {
		b.expanded = map[string]bool{}
	}

	headerIcon := icons.ListTree
	headerTitle := i18n.T("gotta.activity.board_title")
	headerCount := fmt.Sprintf("%d", len(items))
	if b.viewMode == "swarm" && swarm != nil {
		headerIcon = icons.Activity
		headerTitle = i18n.T("gotta.swarm.title")
		headerCount = fmt.Sprintf("%d", len(swarm.Members))
	}

	return ui.Column(c).Fill().Background(theme.PaneCardBg(u)).Children(func() {
		ui.Row(c).FillWidth().Height(36).Padding(0, 10).Gap(6).
			Background(theme.ChromeBg(u)).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, headerIcon).Size(13, 13).TextColor(u.Accent).Shrink(0)
			ui.Text(c, headerTitle).FontSize(fonts.Scale(fonts.SizeCaption)).
				FontWeight(600).TextColor(u.Text).SingleLine()
			ui.Text(c, headerCount).FontSize(fonts.Scale(fonts.SizeBadge)).
				TextColor(u.TextMuted).SingleLine()
			ui.Spacer(c)
			if b.viewMode != "swarm" {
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
					pill := ui.Row(c).Height(22).Padding(0, 7).Radius(st.BadgeRadius).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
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
				ui.Box(c).Width(1).Height(14).Background(theme.ChromeDivider(u)).Shrink(0)
			} else {
				ui.Box(c).Size(0, 0)
			}

			// Icon-first segmented view-mode switcher ([Swarm] | Sub-tabs | Tiled grid)
			seg := ui.Row(c).Padding(1, 1).Gap(1).Radius(st.ControlRadius).Background(theme.InputBg(u)).AlignItems(ui.Center).Shrink(0)
			seg.Children(func() {
				if swarm != nil {
					swBtn := ui.Row(c).Size(22, 22).Radius(max(2, st.ControlRadius-1)).Justify(ui.Center).AlignItems(ui.Center).
						Cursor(ui.CursorPointer).Label("subagents-view-swarm").Tooltip(i18n.T("gotta.swarm.view_swarm"))
					swCol := u.TextMuted
					if b.viewMode == "swarm" {
						swBtn = swBtn.Background(theme.PillActive(u))
						swCol = u.Accent
					} else if swBtn.Hovered() {
						swBtn = swBtn.Background(theme.PillHover(u))
						swCol = u.Text
					}
					swBtn.OnClick(func() {
						b.viewMode = "swarm"
						b.viewModeManual = true
						if b.W != nil {
							b.W.changed()
						}
					}).Children(func() {
						ui.Icon(c, icons.Activity).Size(12, 12).TextColor(swCol)
					})
				} else {
					ui.Box(c).Size(0, 0)
				}

				tabsBtn := ui.Row(c).Size(22, 22).Radius(max(2, st.ControlRadius-1)).Justify(ui.Center).AlignItems(ui.Center).
					Cursor(ui.CursorPointer).Label("subagents-view-tabs").Tooltip(i18n.T("gotta.activity.view_tabs"))
				tabsCol := u.TextMuted
				if b.viewMode == "tabs" {
					tabsBtn = tabsBtn.Background(theme.PillActive(u))
					tabsCol = u.Accent
				} else if tabsBtn.Hovered() {
					tabsBtn = tabsBtn.Background(theme.PillHover(u))
					tabsCol = u.Text
				}
				tabsBtn.OnClick(func() {
					b.viewMode = "tabs"
					b.viewModeManual = true
					if b.W != nil {
						b.W.subagentsViewMode = "tabs"
						b.W.changed()
					}
				}).Children(func() {
					ui.Icon(c, icons.PanelTop).Size(12, 12).TextColor(tabsCol)
				})

				gridBtn := ui.Row(c).Size(22, 22).Radius(max(2, st.ControlRadius-1)).Justify(ui.Center).AlignItems(ui.Center).
					Cursor(ui.CursorPointer).Label("subagents-view-grid").Tooltip(i18n.T("gotta.activity.view_grid"))
				gridCol := u.TextMuted
				if b.viewMode == "grid" {
					gridBtn = gridBtn.Background(theme.PillActive(u))
					gridCol = u.Accent
				} else if gridBtn.Hovered() {
					gridBtn = gridBtn.Background(theme.PillHover(u))
					gridCol = u.Text
				}
				gridBtn.OnClick(func() {
					b.viewMode = "grid"
					b.viewModeManual = true
					if b.W != nil {
						b.W.subagentsViewMode = "grid"
						b.W.changed()
					}
				}).Children(func() {
					ui.Icon(c, icons.LayoutGrid).Size(12, 12).TextColor(gridCol)
				})
			})

			isSwarmView := b.viewMode == "swarm" && swarm != nil
			rbLabel := i18n.T("gotta.activity.refresh_thread")
			rbTip := i18n.T("gotta.activity.refresh_all")
			if isSwarmView {
				rbLabel = "swarm-refresh"
				rbTip = i18n.T("gotta.swarm.refresh")
			}
			rb := ui.Row(c).Size(22, 22).Radius(st.ControlRadius).Justify(ui.Center).AlignItems(ui.Center).
				Cursor(ui.CursorPointer).Shrink(0).
				Label(rbLabel).Tooltip(rbTip)
			if rb.Hovered() {
				rb = rb.Background(theme.PillHover(u))
			}
			rb.OnClick(func() {
				if isSwarmView {
					b.refreshSwarm(all)
					return
				}
				var keys []string
				for _, ts := range all {
					if ts.ThreadID != "" {
						keys = append(keys, ts.ID)
					}
				}
				b.refreshSubagents(keys)
			}).Children(func() {
				if b.refreshing.Load() {
					ui.Spinner(c).Size(12, 12).TextColor(u.TextMuted)
				} else {
					ui.Icon(c, icons.Refresh).Size(12, 12).TextColor(u.TextMuted)
				}
			})

			if b.Parent != nil && b.W != nil {
				pb := ui.Row(c).Size(22, 22).Radius(st.ControlRadius).Justify(ui.Center).AlignItems(ui.Center).
					Cursor(ui.CursorPointer).Shrink(0).Tooltip(i18n.T("gotta.activity.back_parent"))
				if pb.Hovered() {
					pb = pb.Background(theme.PillHover(u))
				}
				pb.OnClick(func() { b.W.focusPaneLeaf(b.Parent) }).Children(func() {
					ui.Icon(c, icons.ChevStart).Size(12, 12).TextColor(u.TextMuted)
				})
			} else {
				ui.Box(c).Size(0, 0)
			}
		})
		ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))

		if b.viewMode == "swarm" && swarm != nil {
			b.renderSwarmPanel(c, u, st, swarm, all)
			return
		}

		if len(items) == 0 {
			ui.Box(c).Grow(1).FillWidth().Center().Children(func() {
				ui.Text(c, i18n.T("gotta.activity.board_empty")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted)
			})
			return
		}

		if b.viewMode == "tabs" {
			b.renderSubagentTabsView(c, u, st, items, blocksByID)
			return
		}

		sc := ui.Scroll(c).TrackScroll(&b.scroll).Grow(1).Shrink(1).MinHeight(0).FillWidth().Bind(&b.gridHnd)
		availW := b.gridHnd.Bounds(c).W
		cols := 2
		if availW > 0 && availW < 640 {
			cols = 1
		} else if availW >= 1120 {
			cols = 3
		}
		sc.Children(func() {
			ui.Column(c).FillWidth().Padding(14).Gap(12).Children(func() {
				for off := 0; off < len(items); off += cols {
					end := min(off+cols, len(items))
					ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Stretch).Children(func() {
						for _, ts := range items[off:end] {
							b.renderSubagentBoardCard(c, u, st, ts, blocksByID[ts.ID])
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

func swarmAgentColor(u *ui.Theme, name string) ui.Color {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "coordinator":
		return u.Accent
	case "monitor":
		return theme.StatusBlocked(u)
	}
	palette := []ui.Color{
		theme.StatusWorking(u),
		theme.StatusDone(u),
		ui.Hex("#A78BFA"),
		ui.Hex("#38BDF8"),
		ui.Hex("#FB923C"),
		ui.Hex("#F472B6"),
	}
	var h uint32
	for i := 0; i < len(name); i++ {
		h = h*31 + uint32(name[i])
	}
	return palette[int(h)%len(palette)]
}

func swarmMemberStatusColor(u *ui.Theme, status string) ui.Color {
	switch status {
	case "working":
		return theme.StatusWorking(u)
	case "killed", "stopped":
		return u.TextMuted.Alpha(0.6)
	default:
		return theme.StatusDone(u)
	}
}

func swarmMemberStatusLabel(status string) string {
	switch status {
	case "working":
		return i18n.T("gotta.swarm.status_working")
	case "stopped":
		return i18n.T("gotta.swarm.status_stopped")
	case "killed":
		return i18n.T("gotta.swarm.status_killed")
	default:
		return i18n.T("gotta.swarm.status_waiting")
	}
}

func (b *SubagentsBoardPane) openSwarmWorkerTranscript(convID string, members []agentproto.SwarmMember, allSubs []agentproto.SideThreadState) {
	if convID == "" {
		return
	}
	key := "sub:" + convID
	found := false
	for _, ts := range allSubs {
		if ts.ID == key || ts.ThreadID == convID {
			key = ts.ID
			found = true
			break
		}
	}
	if !found {
		if sess := b.sess(); sess != nil {
			title := shortThreadIDLocal(convID)
			role := "worker"
			model := ""
			prompt := ""
			status := "done"
			for _, m := range members {
				if m.ConversationID == convID {
					title = m.Name
					if m.Role != "" {
						role = m.Role
					}
					model = m.Model
					prompt = m.Task
					if m.Status == "working" {
						status = "running"
					}
					break
				}
			}
			ts := sess.OpenSubagentView(agentproto.ActivityCard{
				ID:        "agy-sub-" + convID,
				Kind:      "subagent",
				Title:     title,
				Role:      role,
				Model:     model,
				Prompt:    prompt,
				Status:    status,
				ThreadIDs: []string{convID},
			}, convID)
			if ts.ID != "" {
				key = ts.ID
			}
		}
	}
	b.viewMode = "tabs"
	b.viewModeManual = true
	b.activeID = key
	b.wantFocus = true
	b.refreshSubagents([]string{key})
	if b.W != nil {
		b.W.changed()
	}
}

func (b *SubagentsBoardPane) refreshSwarm(all []agentproto.SideThreadState) {
	b.cachedRev = 0
	b.swarmLastSig = ""
	var keys []string
	for _, ts := range all {
		if ts.ThreadID != "" {
			keys = append(keys, ts.ID)
		}
	}
	if len(keys) > 0 {
		b.refreshSubagents(keys)
	}
	if b.W != nil {
		b.W.changed()
	}
}

func (b *SubagentsBoardPane) insertSwarmMention(name string) {
	name = strings.TrimPrefix(strings.TrimSpace(name), "@")
	if name == "" {
		return
	}
	mention := "@" + name
	for _, tok := range strings.Fields(b.swarmDraft) {
		if strings.EqualFold(strings.TrimRight(tok, ":,;"), mention) {
			b.swarmWantFocus = true
			if b.W != nil {
				b.W.changed()
			}
			return
		}
	}
	if strings.TrimSpace(b.swarmDraft) == "" {
		b.swarmDraft = mention + " "
	} else {
		b.swarmDraft = mention + " " + strings.TrimLeft(b.swarmDraft, " ")
	}
	b.swarmWantFocus = true
	if b.W != nil {
		b.W.changed()
	}
}

func (b *SubagentsBoardPane) sendSwarmMessage() {
	msg := strings.TrimSpace(b.swarmDraft)
	sess := b.sess()
	if msg == "" || sess == nil || b.swarmSending {
		return
	}
	b.swarmDraft = ""
	b.swarmSending = true
	b.swarmErr = ""
	w := b.W
	if w != nil {
		w.changed()
	}
	go func() {
		err := sess.SendPrompt(context.Background(), msg)
		finish := func() {
			b.swarmSending = false
			if err != nil {
				b.swarmErr = err.Error()
				if strings.TrimSpace(b.swarmDraft) == "" {
					b.swarmDraft = msg
				}
				if w != nil {
					w.say(err.Error())
				}
			}
			if w != nil {
				w.changed()
			}
		}
		if w != nil {
			w.post(finish)
		} else {
			finish()
		}
	}()
}

func shortThreadIDLocal(id string) string {
	id = strings.TrimSpace(id)
	if len(id) <= 8 {
		return id
	}
	return id[len(id)-8:]
}

func (b *SubagentsBoardPane) renderSwarmPanel(c *ui.Context, u *ui.Theme, st theme.Style, swarm *agentproto.SwarmState, allSubs []agentproto.SideThreadState) {
	workingCnt := 0
	waitingCnt := 0
	memberByName := map[string]agentproto.SwarmMember{}
	for _, m := range swarm.Members {
		memberByName[m.Name] = m
		switch m.Status {
		case "working":
			workingCnt++
		case "waiting":
			waitingCnt++
		}
	}
	sig := fmt.Sprintf("sw|%d|%d|%d|%d", len(swarm.Members), workingCnt, waitingCnt, len(swarm.Messages))
	if n := len(swarm.Messages); n > 0 {
		sig += fmt.Sprintf("|%d:%d", swarm.Messages[n-1].Seq, len(swarm.Messages[n-1].Text))
	}
	snapNow := updateSideScroll(&b.swarmScroll, &b.swarmSticky, &b.swarmPrevMaxY, &b.swarmLastSig, sig)

	ui.Scroll(c).TrackScroll(&b.swarmScroll).Grow(1).Shrink(1).MinHeight(0).FillWidth().Children(func() {
		ui.Column(c).FillWidth().Padding(14).Gap(14).Selectable().SelectionColor(u.Accent.Alpha(0.28)).Children(func() {
			// 1. Goal / Overview Card
			goalTitle := strings.TrimSpace(swarm.GoalTitle)
			if goalTitle == "" {
				goalTitle = strings.TrimSpace(swarm.Title)
			}
			if goalTitle == "" {
				goalTitle = i18n.T("gotta.swarm.title")
			}
			ov := ui.Column(c).FillWidth().Padding(12, 14).Gap(6)
			ov = applyCardChrome(ov, u, st, theme.ComposerBg(u))
			ov.Children(func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, goalTitle).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(600).
						TextColor(u.Text).Grow(1).MinWidth(0).Wrap()
					if workingCnt > 0 {
						wc := theme.StatusWorking(u)
						ui.Row(c).Height(20).Padding(0, 7).Gap(4).Radius(st.BadgeRadius).Background(wc.Alpha(0.14)).AlignItems(ui.Center).Shrink(0).Children(func() {
							ui.Spinner(c).Size(9, 9).TextColor(wc)
							ui.Text(c, fmt.Sprintf("%d %s", workingCnt, i18n.T("gotta.swarm.status_working"))).
								FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).TextColor(wc).SingleLine()
						})
					}
					if waitingCnt > 0 {
						dc := theme.StatusDone(u)
						ui.Row(c).Height(20).Padding(0, 7).Gap(4).Radius(st.BadgeRadius).Background(dc.Alpha(0.12)).AlignItems(ui.Center).Shrink(0).Children(func() {
							ui.Box(c).Size(6, 6).Radius(3).Background(dc)
							ui.Text(c, fmt.Sprintf("%d %s", waitingCnt, i18n.T("gotta.swarm.status_waiting"))).
								FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).TextColor(dc).SingleLine()
						})
					}
					ui.Row(c).Height(20).Padding(0, 7).Radius(st.BadgeRadius).Background(u.Text.Alpha(0.06)).AlignItems(ui.Center).Shrink(0).Children(func() {
						ui.Text(c, i18n.T("gotta.swarm.msgs_count", len(swarm.Messages))).
							FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).SingleLine()
					})
				})
				if gl := strings.TrimSpace(swarm.GoalLine); gl != "" {
					ui.Text(c, gl).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted).Wrap()
				}
			})

			// 2. Workstreams (from plan.json threads)
			if len(swarm.Threads) > 0 {
				ui.Column(c).FillWidth().Gap(8).Children(func() {
					ui.Text(c, i18n.T("gotta.swarm.threads")).FontSize(fonts.Scale(fonts.SizeBadge)).
						FontWeight(600).TextColor(u.TextMuted).SingleLine()
					for _, th := range swarm.Threads {
						th := th
						tc := ui.Column(c).Key("sw-th:"+th.ID).FillWidth().Padding(10, 12).Gap(5)
						tc = applyCardChrome(tc, u, st, theme.ComposerBg(u))
						tc.Children(func() {
							ui.Text(c, th.Title).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(600).TextColor(u.Text).Wrap()
							if th.Goal != "" {
								ui.Text(c, th.Goal).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).Wrap()
							}
							if len(th.Tasks) > 0 {
								ui.Row(c).FillWidth().Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
									for _, name := range th.Tasks {
										name := name
										m, hasM := memberByName[name]
										col := swarmMemberStatusColor(u, m.Status)
										chip := ui.Row(c).Height(22).Padding(0, 7).Gap(4).Radius(st.BadgeRadius).
											Background(u.Text.Alpha(0.05)).AlignItems(ui.Center).Shrink(0)
										if hasM && m.ConversationID != "" && !strings.EqualFold(m.Role, "coordinator") {
											chip = chip.Cursor(ui.CursorPointer)
											if chip.Hovered() {
												chip = chip.Background(theme.PillHover(u))
											}
											chip.OnClick(func() {
												b.openSwarmWorkerTranscript(m.ConversationID, swarm.Members, allSubs)
											})
										}
										if hasM && m.Task != "" {
											chip = chip.Tooltip(m.Task)
										}
										chip.Children(func() {
											if m.Status == "working" {
												ui.Spinner(c).Size(8, 8).TextColor(col)
											} else {
												ui.Box(c).Size(5, 5).Radius(3).Background(col).Shrink(0)
											}
											ui.Text(c, name).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
												FontWeight(600).TextColor(u.Text).SingleLine()
										})
									}
								})
							}
						})
					}
				})
			}

			// 3. Worker Roster
			if len(swarm.Members) > 0 {
				ui.Column(c).FillWidth().Gap(8).Children(func() {
					ui.Text(c, i18n.T("gotta.swarm.roster")).FontSize(fonts.Scale(fonts.SizeBadge)).
						FontWeight(600).TextColor(u.TextMuted).SingleLine()
					ui.Row(c).FillWidth().Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
						for _, m := range swarm.Members {
							m := m
							sc := swarmMemberStatusColor(u, m.Status)
							isCoord := strings.EqualFold(m.Role, "coordinator")
							tip := swarmMemberStatusLabel(m.Status)
							if m.Task != "" {
								tip += " · " + m.Task
							}
							if m.Model != "" {
								tip += " (" + m.Model + ")"
							}
							chip := ui.Row(c).Key("sw-m:"+m.Name).Height(26).Padding(0, 9).Gap(5).Radius(st.ControlRadius).
								Background(theme.ComposerBg(u)).Border(st.ControlBorderW, theme.CardBorder(u)).
								AlignItems(ui.Center).Shrink(0).Tooltip(tip)
							if !isCoord && m.ConversationID != "" {
								chip = chip.Cursor(ui.CursorPointer)
								if chip.Hovered() {
									chip = chip.Background(theme.PillHover(u)).Border(st.ControlBorderW, u.Accent.Alpha(0.45))
								}
								chip.OnClick(func() {
									b.openSwarmWorkerTranscript(m.ConversationID, swarm.Members, allSubs)
								})
							}
							chip.Children(func() {
								if m.Status == "working" {
									ui.Spinner(c).Size(9, 9).TextColor(sc)
								} else {
									ui.Box(c).Size(6, 6).Radius(3).Background(sc).Shrink(0)
								}
								ui.Text(c, m.Name).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
									TextColor(u.Text).SingleLine()
								if m.Model != "" {
									shortM := m.Model
									if _, after, ok := strings.Cut(shortM, "/"); ok && after != "" {
										shortM = after
									}
									ui.Text(c, shortM).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 2)).
										TextColor(u.TextMuted).SingleLine()
								}
								if m.WorkspaceMode != "" && m.WorkspaceMode != "inherit" {
									ui.Row(c).Padding(0, 4).Radius(3).Background(u.Accent.Alpha(0.12)).Shrink(0).Children(func() {
										ui.Text(c, m.WorkspaceMode).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 2)).
											TextColor(u.Accent).SingleLine()
									})
								}
							})
						}
					})
				})
			}

			// 4. Shared Message Board
			ui.Column(c).FillWidth().Gap(8).Children(func() {
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, i18n.T("gotta.swarm.board")).FontSize(fonts.Scale(fonts.SizeBadge)).
						FontWeight(600).TextColor(u.TextMuted).SingleLine()
					ui.Text(c, fmt.Sprintf("%d", len(swarm.Messages))).Font(fonts.Family).
						FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted.Alpha(0.7)).SingleLine()
				})
				if len(swarm.Messages) == 0 {
					ui.Row(c).FillWidth().Padding(14).Radius(st.ControlRadius).Background(theme.ComposerBg(u)).
						Border(st.ControlBorderW, theme.ChromeDivider(u)).Center().Children(func() {
						ui.Text(c, i18n.T("gotta.swarm.board_empty")).FontSize(fonts.Scale(fonts.SizeCaption)).
							TextColor(u.TextMuted)
					})
				} else {
					for _, msg := range swarm.Messages {
						msg := msg
						agCol := swarmAgentColor(u, msg.Agent)
						card := ui.Column(c).Key(fmt.Sprintf("sw-msg-%d", msg.Seq)).FillWidth().Padding(10, 12).Gap(5)
						card = applyCardChrome(card, u, st, theme.ComposerBg(u))
						card.Children(func() {
							ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
								ui.Text(c, fmt.Sprintf("#%d", msg.Seq)).Font(fonts.Family).
									FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted.Alpha(0.75)).SingleLine().Shrink(0)
								ui.Row(c).Padding(1, 6).Radius(st.BadgeRadius).Background(agCol.Alpha(0.14)).Shrink(0).Children(func() {
									ui.Text(c, "@"+msg.Agent).Font(fonts.Family).
										FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).TextColor(agCol).SingleLine()
								})
								if strings.EqualFold(msg.Kind, "brief") {
									ui.Row(c).Padding(1, 5).Radius(st.BadgeRadius).Background(u.Accent.Alpha(0.1)).Shrink(0).Children(func() {
										ui.Text(c, i18n.T("gotta.swarm.brief")).
											FontSize(fonts.Scale(fonts.SizeBadge - 2)).FontWeight(600).TextColor(u.Accent).SingleLine()
									})
								}
								ui.Spacer(c)
								if msg.Time != "" {
									ui.Text(c, msg.Time).Font(fonts.Family).
										FontSize(fonts.Scale(fonts.SizeBadge - 2)).TextColor(u.TextMuted.Alpha(0.7)).SingleLine().Shrink(0)
								}
							})
							renderMarkdown(c, u, msg.Text, nil, mdCallbacks{w: b.W})
						})
					}
				}
			})

			bottom := ui.Box(c).Size(0, 0)
			if snapNow {
				bottom.ScrollIntoView(ui.ScrollIntoViewOptions{Block: ui.ScrollEnd})
			}
		})
	})

	ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))

	var activeMembers []agentproto.SwarmMember
	for _, m := range swarm.Members {
		if m.Killed || strings.EqualFold(m.Status, "killed") {
			continue
		}
		activeMembers = append(activeMembers, m)
	}
	ui.Column(c).FillWidth().Padding(8, 12).Gap(6).Background(theme.ChromeBg(u)).Children(func() {
		if len(activeMembers) > 0 {
			ui.ScrollHorizontal(c).FillWidth().AlignItems(ui.Center).Children(func() {
				ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
					for _, m := range activeMembers {
						m := m
						agCol := swarmAgentColor(u, m.Name)
						stCol := swarmMemberStatusColor(u, m.Status)
						chip := ui.Row(c).Key("sw-mention:"+m.Name).Height(20).Padding(0, 7).Gap(4).
							Radius(st.BadgeRadius).Background(agCol.Alpha(0.11)).AlignItems(ui.Center).
							Cursor(ui.CursorPointer).Shrink(0).
							Label("swarm-mention-"+m.Name).Tooltip(i18n.T("gotta.swarm.mention_tip", m.Name))
						if chip.Hovered() {
							chip = chip.Background(agCol.Alpha(0.22))
						}
						chip.OnClick(func() { b.insertSwarmMention(m.Name) }).Children(func() {
							if m.Status == "working" {
								ui.Spinner(c).Size(8, 8).TextColor(stCol)
							} else {
								ui.Box(c).Size(5, 5).Radius(3).Background(stCol).Shrink(0)
							}
							ui.Text(c, "@"+m.Name).Font(fonts.Family).
								FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).
								TextColor(agCol).SingleLine()
						})
					}
					if len(activeMembers) >= 2 {
						allName := i18n.T("gotta.swarm.mention_all")
						allChip := ui.Row(c).Key("sw-mention:all").Height(20).Padding(0, 7).Gap(4).
							Radius(st.BadgeRadius).Background(u.Text.Alpha(0.06)).AlignItems(ui.Center).
							Cursor(ui.CursorPointer).Shrink(0).
							Label("swarm-mention-all").Tooltip(i18n.T("gotta.swarm.mention_tip", allName))
						if allChip.Hovered() {
							allChip = allChip.Background(theme.PillHover(u))
						}
						allChip.OnClick(func() { b.insertSwarmMention(allName) }).Children(func() {
							ui.Text(c, "@"+allName).Font(fonts.Family).
								FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).
								TextColor(u.TextMuted).SingleLine()
						})
					}
				})
			})
		}
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			inpBox := ui.Row(c).Grow(1).Shrink(1).MinWidth(0).Height(30).Padding(0, 10).AlignItems(ui.Center)
			inpBox = applyControlChrome(inpBox, u, st, theme.InputBg(u), theme.CardBorder(u))
			inpBox.Children(func() {
				ti := ui.TextInput(c.Key("swarm-composer-"+swarm.ID), &b.swarmDraft).Grow(1).FillHeight().
					Placeholder(i18n.T("gotta.swarm.composer_hint")).
					FontSize(fonts.Scale(fonts.SizeCaption)).
					Background(ui.Transparent).Border(0, ui.Transparent).
					OnSubmit(func() { b.sendSwarmMessage() })
				if b.swarmWantFocus {
					ti.Focus()
					b.swarmWantFocus = false
				}
			})
			canSend := strings.TrimSpace(b.swarmDraft) != "" && !b.swarmSending && b.sess() != nil
			sb := ui.Row(c).Size(30, 30).Radius(st.ControlRadius).
				Justify(ui.Center).AlignItems(ui.Center).Shrink(0).
				Label("swarm-send").Tooltip(i18n.T("gotta.swarm.send"))
			fg := u.TextMuted
			if canSend {
				sb = sb.Background(u.Accent).Cursor(ui.CursorPointer)
				fg = u.AccentText
				if sb.Hovered() {
					sb = sb.Background(u.Accent.Alpha(0.88))
				}
				sb.OnClick(func() { b.sendSwarmMessage() })
			} else {
				sb = sb.Background(theme.InputBg(u))
			}
			sb.Children(func() {
				if b.swarmSending {
					ui.Spinner(c).Size(12, 12).TextColor(fg)
				} else {
					ui.Icon(c, icons.ArrowUp).Size(13, 13).TextColor(fg)
				}
			})
		})
		if b.swarmErr != "" {
			ui.Text(c, i18n.T("gotta.swarm.send_failed", b.swarmErr)).
				FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(theme.StatusError(u)).
				SingleLine().Ellipsis("…")
		}
	})
}

func (b *SubagentsBoardPane) renderSubagentTabsView(c *ui.Context, u *ui.Theme, st theme.Style, items []agentproto.SideThreadState, blocksByID map[string][]sideTimelineBlock) {
	activeIdx := 0
	for i, ts := range items {
		if ts.ID == b.activeID {
			activeIdx = i
			break
		}
	}
	active := items[activeIdx]
	b.activeID = active.ID

	// Horizontal sub-tab strip
	ui.ScrollHorizontal(c).FillWidth().Height(34).Padding(0, 10).Background(theme.ChromeBg(u)).AlignItems(ui.Center).Children(func() {
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			for _, ts := range items {
				ts := ts
				isCur := ts.ID == active.ID
				dotCol := theme.StatusDone(u)
				switch ts.Status {
				case "working":
					dotCol = theme.StatusWorking(u)
				case "error":
					dotCol = theme.StatusError(u)
				}
				chip := ui.Row(c).Key("subtab:"+ts.ID).Height(24).Padding(0, 8).Gap(5).
					Radius(st.BadgeRadius).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).Tooltip(ts.Title)
				fg := u.TextMuted
				wgt := 400
				if isCur {
					chip = chip.Background(u.Accent.Alpha(0.14))
					if st.ControlBorderW > 0 {
						chip = chip.Border(st.ControlBorderW, u.Accent.Alpha(0.42))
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
				chip.OnClick(func() {
					b.activeID = ts.ID
					b.wantFocus = true
					if b.W != nil {
						b.W.changed()
					}
				}).Children(func() {
					if ts.Status == "working" {
						ui.Spinner(c).Size(9, 9).TextColor(dotCol)
					} else {
						ui.Box(c).Size(6, 6).Radius(3).Background(dotCol).Shrink(0)
					}
					ui.Text(c, ts.Title).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
						FontWeight(wgt).TextColor(fg).MaxWidth(160).SingleLine().Ellipsis("…")
					if isCur && ts.Role != "" {
						ui.Text(c, ts.Role).FontSize(fonts.Scale(fonts.SizeBadge - 2)).
							FontWeight(600).TextColor(u.Accent).SingleLine().Shrink(0)
					}
				})
			}
		})
	})
	ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))

	// Compact metadata strip for active subagent
	ui.Row(c).FillWidth().Height(28).Padding(0, 12).Gap(6).AlignItems(ui.Center).Children(func() {
		if active.Role != "" {
			ui.Row(c).Padding(1, 6).Radius(st.BadgeRadius).Background(u.Accent.Alpha(0.12)).Shrink(0).Children(func() {
				ui.Text(c, active.Role).FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).TextColor(u.Accent).SingleLine()
			})
		}
		if active.Model != "" || active.Effort != "" {
			me := active.Model
			if active.Effort != "" {
				if me != "" {
					me += " · " + active.Effort
				} else {
					me = active.Effort
				}
			}
			ui.Row(c).Padding(1, 6).Radius(st.BadgeRadius).Background(u.Text.Alpha(0.06)).Shrink(0).Children(func() {
				ui.Text(c, me).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).SingleLine()
			})
		}
		if !active.CanSend {
			ui.Row(c).Padding(1, 6).Radius(st.BadgeRadius).Background(u.Text.Alpha(0.06)).Shrink(0).Children(func() {
				ui.Text(c, i18n.T("gotta.activity.read_only")).FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).SingleLine()
			})
		}
		ui.Spacer(c)
		if b.W != nil && b.Parent != nil {
			popBtn := ui.Row(c).Size(22, 22).Radius(st.ControlRadius).Justify(ui.Center).AlignItems(ui.Center).
				Cursor(ui.CursorPointer).Shrink(0).Tooltip(i18n.T("gotta.activity.btw_popout"))
			if popBtn.Hovered() {
				popBtn = popBtn.Background(theme.PillHover(u))
			}
			popBtn.OnClick(func() {
				b.W.OpenSideThreadPaneSplit(b.Parent, active.ID)
			}).Children(func() {
				ui.Icon(c, icons.PiP).Size(11, 11).TextColor(u.TextMuted)
			})
		}
	})
	ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))

	// Active subagent transcript
	statusCol := theme.StatusDone(u)
	switch active.Status {
	case "working":
		statusCol = theme.StatusWorking(u)
	case "error":
		statusCol = theme.StatusError(u)
	}
	snapNow := b.updateCardScroll(active)
	ui.Scroll(c).TrackScroll(b.scrollPtr(active.ID)).Grow(1).Shrink(1).MinHeight(0).FillWidth().Children(func() {
		ui.Column(c).FillWidth().Padding(14, 16, 18, 16).Gap(10).Selectable().SelectionColor(u.Accent.Alpha(0.32)).Children(func() {
			if len(active.Messages) == 0 && active.Streaming == "" && active.Err == "" {
				ui.Text(c, i18n.T("gotta.activity.board_empty")).FontSize(fonts.ChatScale(fonts.SizeCaption)).TextColor(u.TextMuted).Wrap()
			}
			renderSideTimeline(c, u, st, "bt:"+active.ID, active, blocksByID[active.ID], b.expanded, statusCol, true, false, b.W)
			if active.Streaming != "" {
				ui.Column(c).FillWidth().Gap(4).Children(func() {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Spinner(c).Size(10, 10).TextColor(statusCol)
						ui.Text(c, i18n.T("gotta.activity.subagent")).FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).TextColor(statusCol).SingleLine()
					})
					renderMarkdown(c, u, active.Streaming, nil, mdCallbacks{w: b.W})
				})
			}
			if active.Err != "" {
				ui.Row(c).FillWidth().Padding(8, 10).Radius(st.ControlRadius).
					Background(theme.RiskDestructiveBg(u)).Border(1, theme.StatusError(u).Alpha(0.35)).Children(func() {
					ui.Text(c, active.Err).FontSize(fonts.ChatScale(fonts.SizeCaption)).TextColor(theme.StatusError(u)).Wrap()
				})
			}
			bottom := ui.Box(c).Size(0, 0)
			if snapNow {
				bottom.ScrollIntoView(ui.ScrollIntoViewOptions{Block: ui.ScrollEnd})
			}
		})
	})

	ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))

	// Capability-gated footer composer
	if active.CanSend {
		draftPtr := b.draftPtr(active.ID)
		key := active.ID
		sendFn := func() {
			msg := strings.TrimSpace(*draftPtr)
			sess := b.sess()
			if msg == "" || sess == nil || active.Status == "working" {
				return
			}
			*draftPtr = ""
			if b.W != nil {
				b.W.changed()
			}
			go func() { _ = sess.SendSubagentMessage(context.Background(), key, msg) }()
		}
		ui.Row(c).FillWidth().Padding(8, 12).Gap(8).AlignItems(ui.Center).Background(theme.ChromeBg(u)).Children(func() {
			inpBox := ui.Row(c).Grow(1).Shrink(1).MinWidth(0).Height(32).Padding(0, 10).AlignItems(ui.Center)
			inpBox = applyControlChrome(inpBox, u, st, theme.InputBg(u), theme.CardBorder(u))
			inpBox.Children(func() {
				ti := ui.TextInput(c.Key("board-tab-in-"+active.ID), draftPtr).Grow(1).FillHeight().
					Placeholder(i18n.T("gotta.activity.sub_input_hint")).
					FontSize(fonts.Scale(fonts.SizeCaption)).
					Background(ui.Transparent).Border(0, ui.Transparent).
					OnSubmit(sendFn)
				if b.wantFocus {
					ti.Focus()
					b.wantFocus = false
				}
			})
			canGo := strings.TrimSpace(*draftPtr) != "" && active.Status != "working"
			sb := ui.Row(c).Size(32, 32).Radius(st.ControlRadius).
				Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Tooltip(i18n.T("gotta.activity.send"))
			fg := u.TextMuted
			if canGo {
				sb = sb.Background(u.Accent).Cursor(ui.CursorPointer)
				fg = u.AccentText
				if sb.Hovered() {
					sb = sb.Background(u.Accent.Alpha(0.88))
				}
				sb.OnClick(sendFn)
			} else {
				sb = sb.Background(theme.InputBg(u))
			}
			sb.Children(func() {
				if active.Status == "working" {
					ui.Spinner(c).Size(12, 12).TextColor(fg)
				} else {
					ui.Icon(c, icons.ArrowUp).Size(13, 13).TextColor(fg)
				}
			})
		})
	} else {
		ui.Row(c).FillWidth().Padding(8, 14).Gap(6).AlignItems(ui.Center).Background(theme.ChromeBg(u)).Children(func() {
			ui.Icon(c, icons.Lock).Size(11, 11).TextColor(u.TextMuted).Shrink(0)
			ui.Text(c, i18n.T("gotta.activity.read_only_hint")).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).Wrap()
		})
	}
}

func (b *SubagentsBoardPane) renderSubagentBoardCard(c *ui.Context, u *ui.Theme, st theme.Style, ts agentproto.SideThreadState, blocks []sideTimelineBlock) {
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
		ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
			titleHit := ui.Row(c).Grow(1).Shrink(1).MinWidth(0).Gap(6).AlignItems(ui.Center).Cursor(ui.CursorPointer).
				Tooltip(i18n.T("gotta.activity.focus_tab"))
			titleHit.OnClick(func() {
				b.viewMode = "tabs"
				b.activeID = ts.ID
				b.wantFocus = true
				if b.W != nil {
					b.W.subagentsViewMode = "tabs"
					b.W.changed()
				}
			}).Children(func() {
				if ts.Status == "working" {
					ui.Spinner(c).Size(11, 11).TextColor(statusCol)
				} else {
					ui.Box(c).Size(7, 7).Radius(4).Background(statusCol).Shrink(0)
				}
				ui.Text(c, ts.Title).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(600).
					TextColor(u.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(40)
			})
			if ts.Role != "" {
				ui.Row(c).Padding(1, 5).Radius(st.BadgeRadius).Background(u.Accent.Alpha(0.12)).Shrink(0).Children(func() {
					ui.Text(c, ts.Role).FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).TextColor(u.Accent).SingleLine()
				})
			}
			if ts.ThreadID != "" {
				rb := ui.Row(c).Size(20, 20).Radius(st.ControlRadius).Justify(ui.Center).AlignItems(ui.Center).
					Cursor(ui.CursorPointer).Shrink(0).Tooltip(i18n.T("gotta.activity.refresh_thread"))
				if rb.Hovered() {
					rb = rb.Background(theme.PillHover(u))
				}
				rb.OnClick(func() { b.refreshSubagents([]string{ts.ID}) }).Children(func() {
					ui.Icon(c, icons.Refresh).Size(11, 11).TextColor(u.TextMuted)
				})
			}
			tabBtn := ui.Row(c).Size(20, 20).Radius(st.ControlRadius).Justify(ui.Center).AlignItems(ui.Center).
				Cursor(ui.CursorPointer).Shrink(0).Tooltip(i18n.T("gotta.activity.focus_tab"))
			if tabBtn.Hovered() {
				tabBtn = tabBtn.Background(theme.PillHover(u))
			}
			tabBtn.OnClick(func() {
				b.viewMode = "tabs"
				b.activeID = ts.ID
				b.wantFocus = true
				if b.W != nil {
					b.W.subagentsViewMode = "tabs"
					b.W.changed()
				}
			}).Children(func() {
				ui.Icon(c, icons.PanelTop).Size(11, 11).TextColor(u.TextMuted)
			})
			expBtn := ui.Row(c).Size(20, 20).Radius(st.ControlRadius).Justify(ui.Center).AlignItems(ui.Center).
				Cursor(ui.CursorPointer).Shrink(0).Tooltip(i18n.T("gotta.activity.btw_popout"))
			if expBtn.Hovered() {
				expBtn = expBtn.Background(theme.PillHover(u))
			}
			expBtn.OnClick(func() {
				if b.W != nil && b.Parent != nil {
					b.W.OpenSideThreadPaneSplit(b.Parent, ts.ID)
				}
			}).Children(func() {
				ui.Icon(c, icons.PiP).Size(11, 11).TextColor(u.TextMuted)
			})
		})
		ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))

		snapNow := b.updateCardScroll(ts)
		ui.Scroll(c).TrackScroll(b.scrollPtr(ts.ID)).Grow(1).Shrink(1).MinHeight(0).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Gap(6).Selectable().SelectionColor(u.Accent.Alpha(0.28)).Children(func() {
				renderSideTimeline(c, u, st, "bg:"+ts.ID, ts, blocks, b.expanded, statusCol, true, true, b.W)
				if ts.Streaming != "" {
					renderMarkdown(c, u, ts.Streaming, nil, mdCallbacks{w: b.W})
				}
				if ts.Err != "" {
					ui.Text(c, ts.Err).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(theme.StatusError(u)).Wrap()
				}
				bottom := ui.Box(c).Size(0, 0)
				if snapNow {
					bottom.ScrollIntoView(ui.ScrollIntoViewOptions{Block: ui.ScrollEnd})
				}
			})
		})

		if ts.CanSend {
			draftPtr := b.draftPtr(ts.ID)
			key := ts.ID
			sendFn := func() {
				msg := strings.TrimSpace(*draftPtr)
				sess := b.sess()
				if msg == "" || sess == nil || ts.Status == "working" {
					return
				}
				*draftPtr = ""
				if b.W != nil {
					b.W.changed()
				}
				go func() { _ = sess.SendSubagentMessage(context.Background(), key, msg) }()
			}
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				_ = ui.TextInput(c.Key("board-in-"+ts.ID), draftPtr).Grow(1).Height(26).
					Placeholder(i18n.T("gotta.activity.sub_input_hint")).
					FontSize(fonts.Scale(fonts.SizeBadge)).
					Radius(st.ControlRadius).Background(theme.InputBg(u)).Border(st.ControlBorderW, theme.CardBorder(u)).
					OnSubmit(sendFn)
				canGo := strings.TrimSpace(*draftPtr) != "" && ts.Status != "working"
				sb := ui.Row(c).Size(26, 26).Radius(st.ControlRadius).
					Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Tooltip(i18n.T("gotta.activity.send"))
				fg := u.TextMuted
				if canGo {
					sb = sb.Background(u.Accent).Cursor(ui.CursorPointer)
					fg = u.AccentText
					if sb.Hovered() {
						sb = sb.Background(u.Accent.Alpha(0.88))
					}
					sb.OnClick(sendFn)
				} else {
					sb = sb.Background(theme.InputBg(u))
				}
				sb.Children(func() {
					if ts.Status == "working" {
						ui.Spinner(c).Size(10, 10).TextColor(fg)
					} else {
						ui.Icon(c, icons.ArrowUp).Size(11, 11).TextColor(fg)
					}
				})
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
			if bp, ok := n.Leaf.(*SubagentsBoardPane); ok && bp.sess() == parent.Sess {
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
		w.subagentsViewMode = "tabs"
		w.OpenSubagentsBoardPane(pane, false)
	case "board-grid":
		w.subagentsViewMode = "grid"
		w.OpenSubagentsBoardPane(pane, false)
	default:
		w.OpenSideThreadPane(pane, s1.ID, true)
	}
	w.changed()
}
