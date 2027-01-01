package workspace

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/theme"
)

var (
	railChevUpSVG   = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="12" height="12" viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"><path d="M3 7.5L6 4.5L9 7.5"/></svg>`))
	railChevDownSVG = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="12" height="12" viewBox="0 0 12 12" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"><path d="M3 4.5L6 7.5L9 4.5"/></svg>`))
)

type railTurn struct {
	entryID string
	turnNum int // 1-based user turn number
	text    string
	ts      time.Time
}

type railSegment struct {
	id      string
	isGroup bool
	title   string
	turns   []railTurn
	startTS time.Time
	endTS   time.Time
}

const (
	railGroupThreshold = 12
	railRecentDots     = 10
	railMaxPerGroup    = 8
	railGapDuration    = 45 * time.Minute
	railPillSlotH      = float32(18)
	railDotSlotH       = float32(12)
)

func buildRailSegments(entries []agentproto.Entry) []railSegment {
	var turns []railTurn
	for _, ent := range entries {
		if ent.Kind != agentproto.EntryUser {
			continue
		}
		txt := singleLinePreview(stripInlineBackticks(ent.Text), 80)
		if txt == "" && len(ent.Images) > 0 {
			txt = "[image]"
		}
		if txt == "" {
			continue
		}
		turns = append(turns, railTurn{
			entryID: ent.ID,
			turnNum: len(turns) + 1,
			text:    txt,
			ts:      ent.Timestamp,
		})
	}
	if len(turns) == 0 {
		return nil
	}
	if len(turns) <= railGroupThreshold {
		segs := make([]railSegment, 0, len(turns))
		for _, t := range turns {
			segs = append(segs, singleRailSegment(t))
		}
		return segs
	}

	splitAt := len(turns) - railRecentDots
	older := turns[:splitAt]
	recent := turns[splitAt:]

	var segs []railSegment
	var cur []railTurn
	flush := func() {
		if len(cur) == 0 {
			return
		}
		if len(cur) == 1 {
			segs = append(segs, singleRailSegment(cur[0]))
		} else {
			segs = append(segs, groupedRailSegment(cur))
		}
		cur = nil
	}

	for _, t := range older {
		if len(cur) >= railMaxPerGroup {
			flush()
		} else if len(cur) >= 2 {
			prev := cur[len(cur)-1]
			if !prev.ts.IsZero() && !t.ts.IsZero() {
				pl, tl := prev.ts.Local(), t.ts.Local()
				py, pm, pd := pl.Date()
				ty, tm, td := tl.Date()
				if py != ty || pm != tm || pd != td || t.ts.Sub(prev.ts) >= railGapDuration {
					flush()
				}
			}
		}
		cur = append(cur, t)
	}
	flush()

	for _, t := range recent {
		segs = append(segs, singleRailSegment(t))
	}
	return segs
}

func singleRailSegment(t railTurn) railSegment {
	id := t.entryID
	if id == "" {
		id = fmt.Sprintf("turn-%d", t.turnNum)
	}
	return railSegment{
		id:      "s-" + id,
		isGroup: false,
		title:   truncRunes(t.text, 64),
		turns:   []railTurn{t},
		startTS: t.ts,
		endTS:   t.ts,
	}
}

func groupedRailSegment(turns []railTurn) railSegment {
	title := turns[0].text
	for _, t := range turns {
		if len([]rune(t.text)) >= 6 {
			title = t.text
			break
		}
	}
	var startTS, endTS time.Time
	for _, t := range turns {
		if !t.ts.IsZero() {
			if startTS.IsZero() {
				startTS = t.ts
			}
			endTS = t.ts
		}
	}
	firstID := turns[0].entryID
	if firstID == "" {
		firstID = fmt.Sprintf("t%d", turns[0].turnNum)
	}
	return railSegment{
		id:      fmt.Sprintf("g-%s-%d", firstID, len(turns)),
		isGroup: true,
		title:   truncRunes(title, 44),
		turns:   append([]railTurn(nil), turns...),
		startTS: startTS,
		endTS:   endTS,
	}
}

func truncRunes(s string, max int) string {
	r := []rune(strings.TrimSpace(s))
	if max <= 0 || len(r) <= max {
		return string(r)
	}
	return string(r[:max]) + "…"
}

func zhWeekday(wd time.Weekday) string {
	switch wd {
	case time.Sunday:
		return "周日"
	case time.Monday:
		return "周一"
	case time.Tuesday:
		return "周二"
	case time.Wednesday:
		return "周三"
	case time.Thursday:
		return "周四"
	case time.Friday:
		return "周五"
	case time.Saturday:
		return "周六"
	default:
		return ""
	}
}

func formatRailDateWeekday(t time.Time) string {
	lt := t.Local()
	if i18n.Current() == i18n.LangZH {
		return fmt.Sprintf("%d月%d日%s", int(lt.Month()), lt.Day(), zhWeekday(lt.Weekday()))
	}
	return fmt.Sprintf("%s %d %s", lt.Format("Jan"), lt.Day(), lt.Format("Mon"))
}

func formatRailClusterMeta(seg railSegment) string {
	turnsLbl := i18n.T("gotta.timeline.turns", len(seg.turns))
	if !seg.startTS.IsZero() {
		sl := seg.startTS.Local()
		el := seg.endTS.Local()
		if el.IsZero() {
			el = sl
		}
		sy, sm, sd := sl.Date()
		ey, em, ed := el.Date()
		if sy == ey && sm == em && sd == ed {
			sClock := sl.Format("15:04")
			eClock := el.Format("15:04")
			if sClock == eClock {
				return fmt.Sprintf("%s, %s · %s", formatRailDateWeekday(sl), sClock, turnsLbl)
			}
			return fmt.Sprintf("%s, %s – %s · %s", formatRailDateWeekday(sl), sClock, eClock, turnsLbl)
		}
		return fmt.Sprintf("%s %s – %s %s · %s",
			formatRailDateWeekday(sl), sl.Format("15:04"),
			formatRailDateWeekday(el), el.Format("15:04"),
			turnsLbl)
	}
	if len(seg.turns) == 0 {
		return turnsLbl
	}
	first := seg.turns[0].turnNum
	last := seg.turns[len(seg.turns)-1].turnNum
	return fmt.Sprintf("%s · %s", i18n.T("gotta.timeline.turn_range", first, last), turnsLbl)
}

func formatRailSingleMeta(t railTurn) string {
	if !t.ts.IsZero() {
		tl := t.ts.Local()
		return fmt.Sprintf("%s, %s · #%d", formatRailDateWeekday(tl), tl.Format("15:04"), t.turnNum)
	}
	return i18n.T("gotta.timeline.turn_n", t.turnNum)
}

func formatRailRowTime(t railTurn) string {
	if !t.ts.IsZero() {
		return t.ts.Local().Format("15:04")
	}
	return fmt.Sprintf("#%d", t.turnNum)
}

func segmentSlotHeight(seg railSegment) float32 {
	if seg.isGroup {
		return railPillSlotH
	}
	return railDotSlotH
}

func segmentContainsEntry(seg railSegment, entryID string) bool {
	if entryID == "" {
		return false
	}
	for _, t := range seg.turns {
		if t.entryID == entryID {
			return true
		}
	}
	return false
}

func railItemLabel(seg railSegment) string {
	if seg.isGroup {
		return fmt.Sprintf("%s (%s)", seg.title, i18n.T("gotta.timeline.turns", len(seg.turns)))
	}
	return seg.title
}

func (p *AgentSessionPane) railSegmentsFor(snap agentproto.Snapshot) []railSegment {
	var rev uint64
	if p.Sess != nil {
		rev = p.Sess.Rev()
	}
	n := len(snap.Entries)
	if n == 0 {
		p.railCacheSess = p.Sess
		p.railCacheRev = 0
		p.railCacheLen = 0
		p.railCacheSegs = nil
		return nil
	}
	if p.railCacheSegs != nil && p.railCacheLen == n &&
		(p.Sess == nil || (rev != 0 && p.railCacheSess == p.Sess && p.railCacheRev == rev)) {
		return p.railCacheSegs
	}
	segs := buildRailSegments(snap.Entries)
	p.railCacheSess = p.Sess
	p.railCacheRev = rev
	p.railCacheLen = n
	p.railCacheSegs = segs
	return segs
}

func (p *AgentSessionPane) timelineRailVisible(snap agentproto.Snapshot) bool {
	return len(p.railSegmentsFor(snap)) >= 2
}

func (p *AgentSessionPane) activeRailEntryID(segs []railSegment, vpH float32) string {
	if len(segs) == 0 {
		return ""
	}
	lastSeg := segs[len(segs)-1]
	lastID := lastSeg.turns[len(lastSeg.turns)-1].entryID
	if p.stickyBottom || p.scroll.MaxY <= 24 || p.scroll.Y >= p.scroll.MaxY-28 {
		return lastID
	}
	cutoff := p.scroll.Y + vpH*0.35
	active := segs[0].turns[0].entryID
	for _, seg := range segs {
		for _, t := range seg.turns {
			if y, ok := p.userEntryY[t.entryID]; ok && y <= cutoff {
				active = t.entryID
			}
		}
	}
	return active
}

func computeRailWindow(segs []railSegment, availH float32, offset int) (visStart, visEnd, clampedOff int) {
	n := len(segs)
	if n == 0 {
		return 0, 0, 0
	}
	if availH < railPillSlotH {
		availH = railPillSlotH
	}
	// Find max valid offset from bottom.
	maxOff := n - 1
	if offset < 0 {
		offset = 0
	}
	if offset > maxOff {
		offset = maxOff
	}
	visEnd = n - offset
	if visEnd < 1 {
		visEnd = 1
	}
	var sum float32
	visStart = visEnd
	for i := visEnd - 1; i >= 0; i-- {
		h := segmentSlotHeight(segs[i])
		if visStart < visEnd && sum+h > availH {
			break
		}
		sum += h
		visStart = i
	}
	// If there is spare room below when offset pushed too far, expand forward.
	for visEnd < n {
		h := segmentSlotHeight(segs[visEnd])
		if sum+h > availH {
			break
		}
		sum += h
		visEnd++
	}
	clampedOff = n - visEnd
	return visStart, visEnd, clampedOff
}

func (p *AgentSessionPane) renderTimelineRail(c *ui.Context, u *ui.Theme, snap agentproto.Snapshot) {
	segs := p.railSegmentsFor(snap)
	vp := p.timelineHnd.Bounds(c)
	show := len(segs) >= 2
	if !show {
		p.railHoverIdx = -1
		ui.Box(c).Key("timeline-rail").Size(0, 0)
		ui.Box(c).Key("timeline-rail-card").Size(0, 0)
		return
	}
	if p.railHoverIdx >= len(segs) {
		p.railHoverIdx = -1
	}

	availH := vp.H - 52
	if availH <= 0 {
		availH = 420
	}
	visStart, visEnd, clampedOff := computeRailWindow(segs, availH, p.railOffset)
	p.railOffset = clampedOff
	hasEarlier := visStart > 0
	hasLater := visEnd < len(segs)
	activeID := p.activeRailEntryID(segs, vp.H)

	anyRailHov := false
	cardHov := false

	// Slot 1: Slim left-edge interactive rail.
	railWrap := ui.Column(c).Key("timeline-rail").Absolute().Left(4).Top(8).Bottom(8).Width(20).
		AlignItems(ui.Center).Justify(ui.Start)
	railWrap.HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind == ui.InputScroll && (hasEarlier || hasLater) {
			if ev.DY < 0 {
				p.railOffset += 2
			} else if ev.DY > 0 && p.railOffset > 0 {
				p.railOffset -= 2
				if p.railOffset < 0 {
					p.railOffset = 0
				}
			}
			return true
		}
		return false
	})
	railWrap.Children(func() {
		// Top chevron (^).
		if hasEarlier {
			upBtn := ui.Row(c).Key("rail-up").Size(16, 16).Radius(4).
				Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).
				Tooltip(i18n.T("gotta.timeline.earlier")).Label(i18n.T("gotta.timeline.earlier"))
			col := u.TextMuted.Alpha(0.7)
			if upBtn.Hovered() {
				col = u.Text
			}
			upBtn.OnClick(func() {
				p.railOffset += 4
				p.railHoverIdx = -1
			}).Children(func() {
				ui.Icon(c, railChevUpSVG).Size(10, 10).TextColor(col)
			})
		} else {
			ui.Box(c).Key("rail-up").Size(16, 12)
		}

		var estY float32 = 24
		for idx := visStart; idx < visEnd; idx++ {
			seg := segs[idx]
			rel := idx - visStart
			hitH := segmentSlotHeight(seg)
			itemY := estY
			estY += hitH

			isActive := segmentContainsEntry(seg, activeID)
			isHov := p.railHoverIdx == idx

			edgeFade := float32(1)
			if hasEarlier {
				if rel == 0 {
					edgeFade = 0.30
				} else if rel == 1 {
					edgeFade = 0.62
				}
			}

			item := ui.Row(c).Key("rail-" + seg.id).Width(20).Height(hitH).
				Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).
				Label(railItemLabel(seg))
			hoveredNow := item.Hovered()
			if hoveredNow {
				anyRailHov = true
				p.railHoverIdx = idx
				isHov = true
				if b := item.Bounds(); b.H > 0 && vp.H > 0 {
					p.railHoverY = b.Y - vp.Y + b.H/2
				} else {
					p.railHoverY = itemY + hitH/2
				}
			} else if isHov && p.railPinnedPreview {
				if b := item.Bounds(); b.H > 0 && vp.H > 0 {
					p.railHoverY = b.Y - vp.Y + b.H/2
				} else if p.railHoverY <= 0 {
					p.railHoverY = itemY + hitH/2
				}
			}

			markCol := u.TextMuted.Alpha(0.45 * edgeFade)
			if isActive {
				markCol = u.Text
			} else if isHov {
				markCol = u.Text.Alpha(0.92)
			}

			item.OnClick(func() {
				if len(seg.turns) > 0 {
					p.jumpToEntry(seg.turns[0].entryID)
					p.railHoverIdx = -1
				}
			}).Children(func() {
				if seg.isGroup {
					w, h, rad := float32(4), float32(12), float32(2)
					if isActive || isHov {
						w, h, rad = 5, 13, 2.5
					}
					ui.Box(c).Size(w, h).Radius(rad).Background(markCol)
				} else {
					sz := float32(5)
					if isActive || isHov {
						sz = 6
					}
					ui.Box(c).Size(sz, sz).Radius(sz / 2).Background(markCol)
				}
			})
		}

		// Bottom chevron (v).
		if hasLater {
			dnBtn := ui.Row(c).Key("rail-dn").Size(16, 16).Radius(4).
				Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).
				Tooltip(i18n.T("gotta.timeline.later")).Label(i18n.T("gotta.timeline.later"))
			col := u.TextMuted.Alpha(0.7)
			if dnBtn.Hovered() {
				col = u.Text
			}
			dnBtn.OnClick(func() {
				p.railOffset -= 4
				if p.railOffset < 0 {
					p.railOffset = 0
				}
				p.railHoverIdx = -1
			}).Children(func() {
				ui.Icon(c, railChevDownSVG).Size(10, 10).TextColor(col)
			})
		} else {
			ui.Box(c).Key("rail-dn").Size(16, 12)
		}
	})

	// Slot 2: Floating elevated preview card anchored seamlessly to the rail.
	cardLayer := ui.Box(c).Key("timeline-rail-card").Absolute().Left(20).Top(0).Bottom(0).Right(0).PassThrough()
	cardLayer.Children(func() {
		hi := p.railHoverIdx
		if hi < 0 || hi >= len(segs) {
			return
		}
		seg := segs[hi]
		cardW := float32(300)
		if vp.W > 0 {
			maxW := vp.W - 56
			if maxW < 210 {
				maxW = 210
			}
			if cardW > maxW {
				cardW = maxW
			}
		}
		rows := len(seg.turns)
		if !seg.isGroup {
			rows = 1
		}
		estH := float32(62 + rows*24)
		if estH > 340 {
			estH = 340
		}
		if vp.H > 0 && estH > vp.H-16 {
			estH = max(80, vp.H-16)
		}
		cardTop := p.railHoverY - 36
		if cardTop < 8 {
			cardTop = 8
		}
		if vp.H > 0 && cardTop+estH > vp.H-8 {
			cardTop = max(8, vp.H-estH-8)
		}

		cardBg := u.Surface
		if u.Dark {
			cardBg = theme.ComposerBg(u)
		}
		bridge := ui.Box(c).Absolute().Left(0).Top(cardTop).Padding(0, 0, 0, 8)
		if bridge.Hovered() {
			cardHov = true
		}
		bridge.Children(func() {
			card := ui.Column(c).Width(cardW).Radius(10).Padding(12, 14).Gap(6).
				Background(cardBg).Border(1, theme.CardBorder(u)).
				Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.36))
			if !seg.isGroup && len(seg.turns) > 0 {
				t0 := seg.turns[0]
				card = card.Cursor(ui.CursorPointer).OnClick(func() {
					p.jumpToEntry(t0.entryID)
					p.railHoverIdx = -1
				})
			}
			card.Children(func() {
				// Header: title + localized timestamp/range subtitle.
				ui.Column(c).FillWidth().Gap(2).Children(func() {
					if seg.isGroup {
						ui.Text(c, seg.title).FontSize(fonts.Scale(fonts.SizeBody - 1)).FontWeight(600).
							TextColor(u.Text).SingleLine().Ellipsis("…")
						ui.Text(c, formatRailClusterMeta(seg)).FontSize(fonts.Scale(fonts.SizeBadge)).
							TextColor(u.TextMuted).SingleLine().Ellipsis("…")
					} else if len(seg.turns) > 0 {
						t0 := seg.turns[0]
						ui.Text(c, formatRailSingleMeta(t0)).FontSize(fonts.Scale(fonts.SizeBadge)).
							TextColor(u.TextMuted).SingleLine().Ellipsis("…")
						ui.Text(c, truncRunes(t0.text, 140)).FontSize(fonts.Scale(fonts.SizeCaption)).
							TextColor(u.Text).Wrap()
					}
				})

				// Turn rows for grouped cluster pills.
				if seg.isGroup {
					ui.Column(c).FillWidth().Gap(2).Padding(2, 0, 0, 0).Children(func() {
						for _, turn := range seg.turns {
							turn := turn
							isActRow := turn.entryID == activeID
							row := ui.Row(c).Key("rail-row-" + turn.entryID).FillWidth().
								Padding(4, 6).Gap(10).Radius(5).AlignItems(ui.Center).
								Cursor(ui.CursorPointer)
							rowBg := ui.Transparent
							rowCol := u.Text.Alpha(0.88)
							if isActRow {
								rowBg = u.Accent.Alpha(0.12)
								rowCol = u.Text
							}
							if row.Hovered() {
								rowBg = theme.PillHover(u)
								rowCol = u.Text
							}
							row.Background(rowBg).OnClick(func() {
								p.jumpToEntry(turn.entryID)
								p.railHoverIdx = -1
							}).Children(func() {
								ui.Text(c, formatRailRowTime(turn)).Font(fonts.Family).
									FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).
									Width(38).SingleLine().Shrink(0)
								ui.Text(c, turn.text).FontSize(fonts.Scale(fonts.SizeCaption)).
									TextColor(rowCol).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
							})
						}
					})
				}
			})
		})
	})

	if !anyRailHov && !cardHov && !p.railPinnedPreview {
		p.railHoverIdx = -1
	}
}

// PinTimelineRailPreview pins the hover preview card on segment idx (used by
// scene screenshot hooks). Passing idx < 0 unpins and closes it.
func (p *AgentSessionPane) PinTimelineRailPreview(idx int) {
	if p == nil {
		return
	}
	if idx < 0 {
		p.railPinnedPreview = false
		p.railHoverIdx = -1
		return
	}
	p.railPinnedPreview = true
	p.railHoverIdx = idx
}
