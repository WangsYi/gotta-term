package workspace

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/settings"
	"gotta/internal/sshconfig"
	"gotta/internal/sysmon"
	"gotta/internal/theme"
)

const perfPollInterval = 2 * time.Second

type perfPanel struct {
	ws            *Workspace
	targetID      string
	pinned        bool
	paused        bool
	sortBy        string // "cpu" | "mem" | "pid"
	gen           uint64
	polling       bool
	timer         *time.Timer
	snap          sysmon.Snapshot
	hasSnap       bool
	delta         *sysmon.DeltaState
	hist          *sysmon.History
	scroll        ui.ScrollState
	coresExpanded bool
	demoMode      bool
}

func (w *Workspace) perfPanelFor() *perfPanel {
	if w.perf == nil {
		tID, _ := w.focusedEnvAndCwd()
		if tID == "" {
			tID = "local"
		}
		w.perf = &perfPanel{
			ws:            w,
			targetID:      tID,
			sortBy:        "cpu",
			delta:         sysmon.NewDeltaState(),
			hist:          sysmon.NewHistory(36),
			coresExpanded: true,
		}
	}
	return w.perf
}

func (p *perfPanel) stopTimer() {
	if p.timer != nil {
		p.timer.Stop()
		p.timer = nil
	}
}

func (p *perfPanel) close() {
	p.stopTimer()
	p.gen++
}

func (p *perfPanel) setTarget(targetID string, pinned bool) {
	targetID = strings.TrimSpace(targetID)
	if targetID == "" {
		targetID = "local"
	}
	p.pinned = pinned
	if p.targetID == targetID && p.hasSnap && !p.demoMode {
		return
	}
	p.demoMode = false
	p.targetID = targetID
	p.gen++
	p.polling = false
	p.hasSnap = false
	p.snap = sysmon.Snapshot{TargetID: targetID}
	p.delta = sysmon.NewDeltaState()
	p.hist = sysmon.NewHistory(36)
	p.stopTimer()
	p.triggerNow()
}

func (p *perfPanel) followFocusedIfUnpinned() {
	if p.pinned || p.demoMode || p.ws == nil {
		return
	}
	var foc *PaneNode
	if at := p.ws.ActiveTab(); at != nil {
		foc = at.Focused
	}
	tID, _ := p.ws.activeProjectTargetAndDir(foc)
	if tID == "" {
		tID = "local"
	}
	if tID != p.targetID {
		p.setTarget(tID, false)
	}
}

func (p *perfPanel) triggerNow() {
	if p.demoMode || p.ws == nil || !p.ws.rightOpen || p.ws.rightPage != rightPerf {
		return
	}
	if p.polling {
		return
	}
	p.stopTimer()
	p.polling = true
	reqGen := p.gen
	targetID := p.targetID
	delta := p.delta
	w := p.ws
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var snap sysmon.Snapshot
		switch {
		case targetID == "local":
			snap = sysmon.CollectLocal(ctx, delta)
		case strings.HasPrefix(targetID, "wsl:"):
			snap = sysmon.CollectWSL(ctx, strings.TrimPrefix(targetID, "wsl:"), delta)
		case strings.HasPrefix(targetID, "ssh:"):
			host := strings.TrimPrefix(targetID, "ssh:")
			sc, reused := w.pool().Acquire(host, "", nil)
			if reused && !sc.Connecting() && (!sc.Alive() || sc.Err() != nil) {
				_ = sc.Close()
				sc, _ = w.pool().Acquire(host, "", nil)
			}
			if err := sc.Dial(ctx, nil); err != nil {
				snap = sysmon.Snapshot{TargetID: targetID, Host: host, CollectedAt: time.Now(), Err: err.Error()}
			} else {
				snap = sysmon.CollectSSH(ctx, sc, host, delta)
			}
		default:
			snap = sysmon.CollectLocal(ctx, delta)
		}
		w.post(func() {
			if reqGen != p.gen {
				return
			}
			p.polling = false
			p.snap = snap
			p.hasSnap = true
			if snap.Err == "" {
				p.hist.Push(snap)
			}
			p.armNext()
			w.changed()
		})
	}()
}

func (p *perfPanel) armNext() {
	p.stopTimer()
	if p.paused || p.demoMode || p.ws == nil || !p.ws.rightOpen || p.ws.rightPage != rightPerf {
		return
	}
	w := p.ws
	reqGen := p.gen
	p.timer = time.AfterFunc(perfPollInterval, func() {
		w.post(func() {
			if reqGen != p.gen || p.paused || p.demoMode || !w.rightOpen || w.rightPage != rightPerf {
				return
			}
			p.triggerNow()
		})
	})
}

func perfTargetLabel(targetID string) string {
	switch {
	case targetID == "" || targetID == "local":
		return i18n.T("gotta.env.local_name")
	case strings.HasPrefix(targetID, "wsl:"):
		return strings.TrimPrefix(targetID, "wsl:")
	case strings.HasPrefix(targetID, "ssh:"):
		return "@" + strings.TrimPrefix(targetID, "ssh:")
	default:
		return targetID
	}
}

func perfMetricColor(u *ui.Theme, pct float64) ui.Color {
	switch {
	case pct >= 85:
		return theme.StatusError(u)
	case pct >= 60:
		return theme.StatusBlocked(u)
	default:
		return theme.StatusDone(u)
	}
}

func (w *Workspace) perfView(c *ui.Context, u *ui.Theme) {
	p := w.perfPanelFor()
	p.followFocusedIfUnpinned()
	if !p.hasSnap && !p.polling && !p.paused && !p.demoMode {
		p.triggerNow()
	} else if !p.polling && p.timer == nil && !p.paused && !p.demoMode {
		p.armNext()
	}
	mono := fonts.MonoStack(settings.Current().Values().FontName)

	ui.Column(c).Fill().MinHeight(0).Children(func() {
		// Compact toolbar: target switcher + follow + pause/resume + refresh
		ui.Row(c).FillWidth().Height(30).Padding(0, 8).Gap(4).AlignItems(ui.Center).Children(func() {
			tLabel := perfTargetLabel(p.targetID)
			tIcon := icons.Monitor
			if strings.HasPrefix(p.targetID, "ssh:") {
				tIcon = icons.Globe
			} else if strings.HasPrefix(p.targetID, "wsl:") {
				tIcon = icons.Terminal
			}
			picker := ui.Row(c).Height(22).Padding(0, 6).Gap(4).Radius(theme.CurrentStyle().ControlRadius).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(1).MinWidth(0)
			if picker.Hovered() {
				picker = picker.Background(theme.PillHover(u))
			}
			picker.PopoverMenuButton(func(m *ui.Menu) {
				if m.Item(i18n.T("gotta.env.local_name")).Checked(p.targetID == "local").Chosen() {
					p.setTarget("local", true)
				}
				hosts := sshconfig.Hosts(sshconfig.ConfigFile())
				if len(hosts) > 0 {
					m.Separator()
					for _, h := range hosts {
						h := h
						tid := "ssh:" + h.Alias
						if m.Item("@" + h.Alias).Checked(p.targetID == tid).Chosen() {
							p.setTarget(tid, true)
						}
					}
				}
				if w.daemon != nil {
					seen := map[string]bool{}
					for _, h := range hosts {
						seen[h.Alias] = true
					}
					for _, h := range w.daemon.hosts {
						if h == "" || h == "local" || seen[h] {
							continue
						}
						tid := "ssh:" + h
						if m.Item("@" + h).Checked(p.targetID == tid).Chosen() {
							p.setTarget(tid, true)
						}
					}
				}
			}).Children(func() {
				ui.Icon(c, tIcon).Size(11, 11).TextColor(u.Accent).Shrink(0)
				ui.Text(c, tLabel).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(600).
					TextColor(u.Text).SingleLine().Ellipsis("…")
				ui.Icon(c, icons.ChevDown).Size(10, 10).TextColor(u.TextMuted).Shrink(0)
			})
			ui.Spacer(c)
			// Follow button
			locBtn := ui.Row(c).Size(20, 20).Radius(theme.CurrentStyle().ControlRadius).Justify(ui.Center).AlignItems(ui.Center).
				Cursor(ui.CursorPointer).Shrink(0).Tooltip(i18n.T("gotta.perf.follow"))
			locFg := u.TextMuted
			if !p.pinned {
				locFg = u.Accent
			}
			if locBtn.Hovered() {
				locBtn = locBtn.Background(theme.PillHover(u))
			}
			locBtn.OnClick(func() {
				p.pinned = false
				p.demoMode = false
				p.followFocusedIfUnpinned()
				w.changed()
			}).Children(func() {
				ui.Icon(c, icons.Locate).Size(11, 11).TextColor(locFg)
			})
			// Live / Pause pill
			liveTip := i18n.T("gotta.perf.pause")
			liveCol := theme.StatusDone(u)
			liveText := "2s"
			if p.paused {
				liveTip = i18n.T("gotta.perf.resume")
				liveCol = theme.StatusBlocked(u)
				liveText = "II"
			}
			liveBtn := ui.Row(c).Height(18).Padding(0, 6).Gap(4).Radius(9).
				Background(liveCol.Alpha(0.14)).AlignItems(ui.Center).Cursor(ui.CursorPointer).
				Shrink(0).Tooltip(liveTip)
			if liveBtn.Hovered() {
				liveBtn = liveBtn.Background(liveCol.Alpha(0.24))
			}
			liveBtn.OnClick(func() {
				p.paused = !p.paused
				if p.paused {
					p.stopTimer()
				} else {
					p.triggerNow()
				}
				w.changed()
			}).Children(func() {
				ui.Box(c).Size(5, 5).Radius(3).Background(liveCol).Shrink(0)
				ui.Text(c, liveText).Font(mono).FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).
					TextColor(liveCol).SingleLine()
			})
			// Refresh icon button
			refBtn := ui.Row(c).Size(20, 20).Radius(theme.CurrentStyle().ControlRadius).Justify(ui.Center).AlignItems(ui.Center).
				Cursor(ui.CursorPointer).Shrink(0).Tooltip(i18n.T("gotta.perf.refresh"))
			refFg := u.TextMuted
			if refBtn.Hovered() {
				refBtn = refBtn.Background(theme.PillHover(u))
				refFg = u.Text
			}
			refBtn.OnClick(func() {
				p.demoMode = false
				p.triggerNow()
				w.changed()
			}).Children(func() {
				ui.Icon(c, icons.Refresh).Size(11, 11).TextColor(refFg)
			})
		})
		ui.Box(c).Height(1).FillWidth().Background(theme.ChromeDivider(u))

		ui.Scroll(c).TrackScroll(&p.scroll).Grow(1).Shrink(1).MinHeight(0).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Padding(8, 8, 16, 8).Gap(8).Children(func() {
				if !p.hasSnap {
					ui.Row(c).FillWidth().Padding(16, 8).Justify(ui.Center).Children(func() {
						ui.Text(c, i18n.T("gotta.perf.loading")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted)
					})
					return
				}
				if p.snap.Err != "" {
					ui.Row(c).FillWidth().Padding(8, 10).Radius(6).Background(theme.RiskDestructiveBg(u)).Children(func() {
						ui.Text(c, p.snap.Err).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(theme.RiskDestructiveFg(u))
					})
				} else {
					ui.Box(c).Size(0, 0)
				}
				// Host metadata ribbon
				p.renderMetaStrip(c, u, mono)
				// CPU card
				p.renderCPUCard(c, u, mono)
				// Memory & Swap card
				p.renderMemCard(c, u, mono)
				// GPU cards (when present)
				if len(p.snap.GPUs) > 0 {
					p.renderGPUCard(c, u, mono)
				} else {
					ui.Box(c).Size(0, 0)
				}
				// Network & Disk card
				p.renderNetDiskCard(c, u, mono)
				// Processes card
				p.renderProcsCard(c, u, mono)
			})
		})
	})
}

func perfCard(c *ui.Context, u *ui.Theme, build func()) {
	st := theme.CurrentStyle()
	card := ui.Column(c).FillWidth().Padding(8, 10).Gap(6).Radius(st.CardRadius).Background(u.Surface)
	if st.CardBorderWidth > 0 {
		card = card.Border(st.CardBorderWidth, theme.CardBorder(u))
	}
	card.Children(build)
}

func (p *perfPanel) renderMetaStrip(c *ui.Context, u *ui.Theme, mono string) {
	s := p.snap
	var parts []string
	if s.OS != "" || s.Arch != "" {
		parts = append(parts, strings.TrimSpace(s.OS+" "+s.Arch))
	}
	if s.UptimeSec > 0 {
		parts = append(parts, "up "+sysmon.FormatUptime(s.UptimeSec))
	}
	if len(parts) == 0 {
		ui.Box(c).Size(0, 0)
		return
	}
	ui.Row(c).FillWidth().Padding(0, 2).Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Text(c, strings.Join(parts, " · ")).Font(mono).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
			TextColor(u.TextMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
	})
}

func (p *perfPanel) renderCPUCard(c *ui.Context, u *ui.Theme, mono string) {
	cpu := p.snap.CPU
	col := perfMetricColor(u, cpu.TotalPct)
	perfCard(c, u, func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("gotta.perf.cpu")).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(700).
				TextColor(u.TextMuted).SingleLine()
			if cpu.Cores > 0 {
				ui.Text(c, fmt.Sprintf("%dC", cpu.Cores)).Font(mono).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
					TextColor(u.TextMuted.Alpha(0.75)).SingleLine()
			}
			if cpu.HasTemp {
				tc := perfMetricColor(u, (cpu.TempC-30)*1.5)
				ui.Row(c).Padding(0, 4).Radius(4).Background(tc.Alpha(0.14)).Shrink(0).Children(func() {
					ui.Text(c, fmt.Sprintf("%.0f°C", cpu.TempC)).Font(mono).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
						FontWeight(600).TextColor(tc).SingleLine()
				})
			} else {
				ui.Box(c).Size(0, 0)
			}
			ui.Spacer(c)
			ui.Text(c, fmt.Sprintf("%.1f%%", cpu.TotalPct)).Font(mono).FontSize(fonts.Scale(fonts.SizeItem)).
				FontWeight(700).TextColor(col).SingleLine()
		})
		// Vertical btop-style sparkline
		renderSparkline(c, u, p.hist.CPU, 100, 36, col)
		// Sub-metrics: usr / sys / io / load
		var meta []string
		meta = append(meta, fmt.Sprintf("u:%.0f%%", cpu.UserPct), fmt.Sprintf("s:%.0f%%", cpu.SysPct))
		if cpu.IOWaitPct > 0.1 {
			meta = append(meta, fmt.Sprintf("io:%.0f%%", cpu.IOWaitPct))
		}
		if p.snap.Load1 > 0 || p.snap.Load5 > 0 {
			meta = append(meta, fmt.Sprintf("ld %.2f %.2f", p.snap.Load1, p.snap.Load5))
		}
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, strings.Join(meta, "  ")).Font(mono).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
				TextColor(u.TextMuted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			if len(cpu.PerCore) > 0 {
				toggleTip := fmt.Sprintf("%d cores", len(cpu.PerCore))
				tb := ui.Row(c).Padding(0, 4).Radius(4).Cursor(ui.CursorPointer).Shrink(0).Tooltip(toggleTip)
				if tb.Hovered() {
					tb = tb.Background(theme.PillHover(u))
				}
				tb.OnClick(func() {
					p.coresExpanded = !p.coresExpanded
					p.ws.changed()
				}).Children(func() {
					ic := icons.Chevron
					if p.coresExpanded {
						ic = icons.ChevDown
					}
					ui.Icon(c, ic).Size(10, 10).TextColor(u.TextMuted)
				})
			} else {
				ui.Box(c).Size(0, 0)
			}
		})
		// Compact 4-column per-core micro-bars
		if p.coresExpanded && len(cpu.PerCore) > 0 {
			maxCores := min(len(cpu.PerCore), 32)
			const cols = 4
			ui.Column(c).FillWidth().Gap(3).Children(func() {
				for off := 0; off < maxCores; off += cols {
					end := min(off+cols, maxCores)
					ui.Row(c).FillWidth().Gap(6).Children(func() {
						for i := off; i < end; i++ {
							pct := cpu.PerCore[i]
							cc := perfMetricColor(u, pct)
							ui.Row(c).Grow(1).Shrink(1).MinWidth(0).Gap(3).AlignItems(ui.Center).Children(func() {
								ui.Text(c, fmt.Sprintf("%d", i)).Font(mono).FontSize(fonts.Scale(fonts.SizeBadge - 2)).
									TextColor(u.TextMuted.Alpha(0.7)).Width(14).SingleLine().Shrink(0)
								renderMiniBar(c, u, pct, 4, cc)
							})
						}
						for pad := end - off; pad < cols; pad++ {
							ui.Box(c).Grow(1).MinWidth(0)
						}
					})
				}
			})
		} else {
			ui.Box(c).Size(0, 0)
		}
	})
}

func (p *perfPanel) renderMemCard(c *ui.Context, u *ui.Theme, mono string) {
	m := p.snap.Mem
	col := perfMetricColor(u, m.UsedPct)
	perfCard(c, u, func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("gotta.perf.mem")).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(700).
				TextColor(u.TextMuted).SingleLine()
			ui.Text(c, fmt.Sprintf("%s / %s", sysmon.FormatBytes(m.UsedBytes), sysmon.FormatBytes(m.TotalBytes))).
				Font(mono).FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).SingleLine()
			ui.Spacer(c)
			ui.Text(c, fmt.Sprintf("%.1f%%", m.UsedPct)).Font(mono).FontSize(fonts.Scale(fonts.SizeItem)).
				FontWeight(700).TextColor(col).SingleLine()
		})
		// Segmented bar (used + cached)
		cachePct := float64(0)
		if m.TotalBytes > 0 && m.CachedBytes > 0 {
			cachePct = float64(m.CachedBytes) / float64(m.TotalBytes) * 100
		}
		if m.UsedPct+cachePct > 100 {
			cachePct = max(0, 100-m.UsedPct)
		}
		ui.Row(c).FillWidth().Height(7).Radius(3).Background(theme.InputBg(u)).Clip().Children(func() {
			if m.UsedPct > 0.5 {
				ui.Box(c).FillHeight().Grow(float32(m.UsedPct)).Shrink(1).Background(col)
			}
			if cachePct > 0.5 {
				ui.Box(c).FillHeight().Grow(float32(cachePct)).Shrink(1).Background(theme.StatusWorking(u).Alpha(0.55))
			}
			if rem := 100 - m.UsedPct - cachePct; rem > 0.5 {
				ui.Box(c).FillHeight().Grow(float32(rem)).Shrink(1)
			}
		})
		// Compact avail / cache line
		var meta []string
		meta = append(meta, "free "+sysmon.FormatBytes(m.AvailBytes))
		if m.CachedBytes > 0 {
			meta = append(meta, "cache "+sysmon.FormatBytes(m.CachedBytes))
		}
		ui.Text(c, strings.Join(meta, "  ·  ")).Font(mono).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
			TextColor(u.TextMuted).SingleLine()
		// Swap bar when present
		if m.SwapTotalBytes > 0 {
			sc := perfMetricColor(u, m.SwapPct)
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "SWP").Font(mono).FontSize(fonts.Scale(fonts.SizeBadge - 2)).
					TextColor(u.TextMuted.Alpha(0.8)).Width(26).SingleLine().Shrink(0)
				renderMiniBar(c, u, m.SwapPct, 4, sc)
				ui.Text(c, fmt.Sprintf("%s/%s", sysmon.FormatBytes(m.SwapUsedBytes), sysmon.FormatBytes(m.SwapTotalBytes))).
					Font(mono).FontSize(fonts.Scale(fonts.SizeBadge - 2)).TextColor(u.TextMuted).SingleLine().Shrink(0)
			})
		} else {
			ui.Box(c).Size(0, 0)
		}
	})
}

func (p *perfPanel) renderGPUCard(c *ui.Context, u *ui.Theme, mono string) {
	g := p.snap.GPUs[0]
	col := perfMetricColor(u, g.UtilPct)
	perfCard(c, u, func() {
		ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("gotta.perf.gpu")).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(700).
				TextColor(u.TextMuted).SingleLine().Shrink(0)
			ui.Text(c, g.Name).FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).
				SingleLine().Ellipsis("…").Grow(1).MinWidth(24)
			if g.HasUtil {
				ui.Text(c, fmt.Sprintf("%.0f%%", g.UtilPct)).Font(mono).FontSize(fonts.Scale(fonts.SizeItem)).
					FontWeight(700).TextColor(col).SingleLine().Shrink(0)
			} else {
				ui.Box(c).Size(0, 0)
			}
		})
		if len(p.hist.GPU) > 0 {
			renderSparkline(c, u, p.hist.GPU, 100, 26, theme.BadgeTeal(u))
		} else {
			ui.Box(c).Size(0, 0)
		}
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			if g.HasMem && g.MemTotalMB > 0 {
				vPct := g.MemUsedMB / g.MemTotalMB * 100
				renderMiniBar(c, u, vPct, 5, perfMetricColor(u, vPct))
				ui.Text(c, fmt.Sprintf("%.0f/%.0fM", g.MemUsedMB, g.MemTotalMB)).Font(mono).
					FontSize(fonts.Scale(fonts.SizeBadge - 2)).TextColor(u.TextMuted).SingleLine().Shrink(0)
			} else {
				ui.Row(c).Padding(0, 5).Radius(4).Background(theme.BadgeTeal(u).Alpha(0.14)).Shrink(0).Children(func() {
					ui.Text(c, i18n.T("gotta.perf.unified_mem")).FontSize(fonts.Scale(fonts.SizeBadge - 2)).
						FontWeight(600).TextColor(theme.BadgeTeal(u)).SingleLine()
				})
				ui.Spacer(c)
			}
			if g.HasTemp {
				ui.Text(c, fmt.Sprintf("%.0f°C", g.TempC)).Font(mono).FontSize(fonts.Scale(fonts.SizeBadge - 2)).
					TextColor(u.TextMuted).SingleLine().Shrink(0)
			} else {
				ui.Box(c).Size(0, 0)
			}
			if g.HasPower {
				pw := fmt.Sprintf("%.1fW", g.PowerW)
				if g.PowerLimitW > 0 {
					pw = fmt.Sprintf("%.0f/%.0fW", g.PowerW, g.PowerLimitW)
				}
				ui.Text(c, pw).Font(mono).FontSize(fonts.Scale(fonts.SizeBadge - 2)).
					TextColor(u.TextMuted).SingleLine().Shrink(0)
			} else {
				ui.Box(c).Size(0, 0)
			}
		})
	})
}

func (p *perfPanel) renderNetDiskCard(c *ui.Context, u *ui.Theme, mono string) {
	rxCol := theme.StatusDone(u)
	txCol := theme.StatusWorking(u)
	perfCard(c, u, func() {
		// Network rates + dual sparklines
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("gotta.perf.net")).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(700).
				TextColor(u.TextMuted).SingleLine()
			ui.Spacer(c)
			ui.Text(c, "↓"+sysmon.FormatRate(p.snap.TotalNetRx)).Font(mono).
				FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).TextColor(rxCol).SingleLine()
			ui.Text(c, "↑"+sysmon.FormatRate(p.snap.TotalNetTx)).Font(mono).
				FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).TextColor(txCol).SingleLine()
		})
		netMax := maxSeriesVal(p.hist.NetRx, p.hist.NetTx, 1024)
		ui.Row(c).FillWidth().Gap(6).Children(func() {
			ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				renderSparkline(c, u, p.hist.NetRx, netMax, 18, rxCol)
			})
			ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				renderSparkline(c, u, p.hist.NetTx, netMax, 18, txCol)
			})
		})
		// Disk rows
		if len(p.snap.Disks) > 0 {
			ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))
			ui.Text(c, i18n.T("gotta.perf.disk")).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(700).
				TextColor(u.TextMuted).SingleLine()
			for _, d := range p.snap.Disks {
				dc := perfMetricColor(u, d.UsedPct)
				tip := fmt.Sprintf("%s (%s) · %s / %s", d.Mount, d.FS, sysmon.FormatBytes(d.UsedBytes), sysmon.FormatBytes(d.TotalBytes))
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Tooltip(tip).Children(func() {
					ui.Text(c, d.Mount).Font(mono).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
						TextColor(u.Text).Width(42).SingleLine().Ellipsis("…").Shrink(0)
					renderMiniBar(c, u, d.UsedPct, 5, dc)
					ui.Text(c, fmt.Sprintf("%.0f%%", d.UsedPct)).Font(mono).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
						FontWeight(600).TextColor(dc).Width(30).SingleLine().Shrink(0)
				})
			}
		} else {
			ui.Box(c).Size(0, 0)
		}
	})
}

func (p *perfPanel) renderProcsCard(c *ui.Context, u *ui.Theme, mono string) {
	procs := make([]sysmon.ProcStats, len(p.snap.Procs))
	copy(procs, p.snap.Procs)
	switch p.sortBy {
	case "mem":
		sort.SliceStable(procs, func(i, j int) bool { return procs[i].RSSBytes > procs[j].RSSBytes })
	case "pid":
		sort.SliceStable(procs, func(i, j int) bool { return procs[i].PID < procs[j].PID })
	default:
		sort.SliceStable(procs, func(i, j int) bool {
			if procs[i].CPUPct != procs[j].CPUPct {
				return procs[i].CPUPct > procs[j].CPUPct
			}
			return procs[i].RSSBytes > procs[j].RSSBytes
		})
	}
	if len(procs) > 12 {
		procs = procs[:12]
	}

	perfCard(c, u, func() {
		ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("gotta.perf.procs")).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(700).
				TextColor(u.TextMuted).SingleLine()
			ui.Text(c, fmt.Sprintf("%d", len(p.snap.Procs))).Font(mono).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
				TextColor(u.TextMuted.Alpha(0.75)).SingleLine()
			ui.Spacer(c)
			for _, sk := range []struct {
				key   string
				label string
			}{{"cpu", "CPU"}, {"mem", "MEM"}, {"pid", "PID"}} {
				sk := sk
				active := p.sortBy == sk.key
				bg := ui.Transparent
				fg := u.TextMuted
				if active {
					bg = theme.PillActive(u)
					fg = u.Accent
				}
				sb := ui.Row(c).Padding(1, 5).Radius(4).Background(bg).Cursor(ui.CursorPointer).Shrink(0).
					Label("sort-" + sk.key)
				if !active && sb.Hovered() {
					sb = sb.Background(theme.PillHover(u))
					fg = u.Text
				}
				sb.OnClick(func() {
					p.sortBy = sk.key
					p.ws.changed()
				}).Children(func() {
					ui.Text(c, sk.label).Font(mono).FontSize(fonts.Scale(fonts.SizeBadge - 2)).FontWeight(600).
						TextColor(fg).SingleLine()
				})
			}
		})
		for _, pr := range procs {
			pc := perfMetricColor(u, pr.CPUPct)
			if pr.CPUPct < 5 {
				pc = u.TextMuted
			}
			tip := fmt.Sprintf("PID %d · %s · %.1f%% CPU · %s", pr.PID, pr.User, pr.CPUPct, sysmon.FormatBytes(pr.RSSBytes))
			ui.Row(c).FillWidth().Height(18).Gap(4).AlignItems(ui.Center).Tooltip(tip).Children(func() {
				ui.Text(c, fmt.Sprintf("%d", pr.PID)).Font(mono).FontSize(fonts.Scale(fonts.SizeBadge - 2)).
					TextColor(u.TextMuted.Alpha(0.7)).Width(42).SingleLine().Shrink(0)
				ui.Text(c, pr.Name).FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.Text).
					SingleLine().Ellipsis("…").Grow(1).MinWidth(24)
				ui.Text(c, fmt.Sprintf("%.1f%%", pr.CPUPct)).Font(mono).FontSize(fonts.Scale(fonts.SizeBadge - 2)).
					FontWeight(600).TextColor(pc).Width(38).SingleLine().Shrink(0)
				ui.Text(c, sysmon.FormatBytes(pr.RSSBytes)).Font(mono).FontSize(fonts.Scale(fonts.SizeBadge - 2)).
					TextColor(u.TextMuted).Width(38).SingleLine().Shrink(0)
			})
		}
	})
}

func renderSparkline(c *ui.Context, u *ui.Theme, data []float64, maxVal float64, height float32, color ui.Color) {
	const slots = 28
	if maxVal <= 0 {
		maxVal = 100
	}
	vals := make([]float64, slots)
	if len(data) > 0 {
		start := 0
		if len(data) > slots {
			start = len(data) - slots
		}
		tail := data[start:]
		offset := slots - len(tail)
		copy(vals[offset:], tail)
	}
	ui.Row(c).FillWidth().Height(height).Gap(1.5).AlignItems(ui.End).
		Padding(2, 2, 0, 2).Radius(4).Background(theme.InputBg(u)).Clip().Children(func() {
		for _, v := range vals {
			ratio := 0.0
			if maxVal > 0 && !math.IsNaN(v) && v > 0 {
				ratio = v / maxVal
				if ratio > 1 {
					ratio = 1
				}
			}
			barH := float32(ratio) * (height - 4)
			if barH < 1 {
				barH = 1
			}
			bc := color.Alpha(0.35 + float32(ratio)*0.65)
			if ratio <= 0.001 {
				bc = u.TextMuted.Alpha(0.14)
			}
			ui.Box(c).Grow(1).Shrink(1).MinWidth(1).Height(barH).Radius(1).Background(bc)
		}
	})
}

func renderMiniBar(c *ui.Context, u *ui.Theme, pct float64, height float32, color ui.Color) {
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	ui.Row(c).Grow(1).Shrink(1).MinWidth(16).Height(height).Radius(height / 2).
		Background(theme.InputBg(u)).Clip().Children(func() {
		if pct > 0.5 {
			ui.Box(c).FillHeight().Grow(float32(pct)).Shrink(1).Background(color)
		}
		if rem := 100 - pct; rem > 0.5 {
			ui.Box(c).FillHeight().Grow(float32(rem)).Shrink(1)
		}
	})
}

func maxSeriesVal(a, b []float64, floor float64) float64 {
	m := floor
	for _, v := range a {
		if v > m {
			m = v
		}
	}
	for _, v := range b {
		if v > m {
			m = v
		}
	}
	return m
}

// PerfDemo populates realistic DGX GB10 unified-memory metrics and opens the
// right Performance drawer (used for deterministic scene/GUI verification).
func (w *Workspace) PerfDemo() {
	p := w.perfPanelFor()
	p.stopTimer()
	p.gen++
	p.polling = false
	p.demoMode = true
	p.pinned = true
	p.targetID = "ssh:dgx-head"
	p.hasSnap = true
	p.coresExpanded = true
	p.hist = sysmon.NewHistory(36)
	p.hist.CPU = []float64{18, 22, 24, 31, 45, 52, 48, 39, 41, 44, 56, 62, 58, 49, 42, 38, 44, 51, 55, 61, 67, 64, 53, 47, 42, 46, 52, 49}
	p.hist.Mem = []float64{68, 68, 69, 70, 72, 74, 74, 75, 75, 75, 75, 75}
	p.hist.GPU = []float64{0, 12, 34, 65, 82, 78, 71, 64, 88, 92, 85, 76, 68, 54, 48, 61, 74, 83, 79, 68, 52, 44, 58, 66, 72, 69, 64, 58}
	p.hist.NetRx = []float64{4e5, 8e5, 1.4e6, 2.1e6, 1.8e6, 9e5, 6e5, 3.2e6, 4.5e6, 2.8e6, 1.9e6, 1.2e6, 8e5, 1.6e6, 2.4e6, 1.9e6}
	p.hist.NetTx = []float64{1e5, 2e5, 3e5, 5e5, 4e5, 2e5, 3e5, 9e5, 1.1e6, 7e5, 5e5, 3e5, 2e5, 4e5, 6e5, 4.5e5}
	p.snap = sysmon.Snapshot{
		TargetID:  "ssh:dgx-head",
		Host:      "dgx-1",
		OS:        "Linux",
		Arch:      "aarch64",
		UptimeSec: 3*86400 + 14*3600 + 22*60,
		Load1:     2.41,
		Load5:     1.88,
		Load15:    1.42,
		CPU: sysmon.CPUStats{
			Model:     "ARM Neoverse",
			Cores:     20,
			TotalPct:  49.2,
			UserPct:   41.5,
			SysPct:    6.8,
			IOWaitPct: 0.9,
			TempC:     47,
			HasTemp:   true,
			PerCore:   []float64{72, 64, 38, 22, 85, 56, 41, 18, 67, 49, 29, 15, 78, 52, 33, 24, 61, 44, 27, 12},
		},
		Mem: sysmon.MemStats{
			TotalBytes:     130594156544,
			UsedBytes:      98475720704,
			AvailBytes:     32118435840,
			CachedBytes:    6657409024,
			UsedPct:        75.4,
			SwapTotalBytes: 17179865088,
			SwapUsedBytes:  2389803008,
			SwapPct:        13.9,
		},
		GPUs: []sysmon.GPUStats{
			{
				Index:    0,
				Name:     "NVIDIA GB10",
				UtilPct:  58,
				HasUtil:  true,
				HasMem:   false,
				TempC:    47,
				HasTemp:  true,
				PowerW:   11.0,
				HasPower: true,
			},
		},
		TotalNetRx: 1.9 * 1024 * 1024,
		TotalNetTx: 460 * 1024,
		Disks: []sysmon.DiskStats{
			{Mount: "/", FS: "/dev/nvme0n1p2", TotalBytes: 512 << 30, UsedBytes: 194 << 30, UsedPct: 38},
			{Mount: "/home", FS: "/dev/nvme0n1p3", TotalBytes: 1 << 40, UsedBytes: 710 << 30, UsedPct: 69},
		},
		Procs: []sysmon.ProcStats{
			{PID: 48210, User: "wangs", Name: "vllm", CPUPct: 142.5, RSSBytes: 64 << 30},
			{PID: 2335488, User: "wangs", Name: "gotta-daemon", CPUPct: 8.4, RSSBytes: 142 << 20},
			{PID: 3084175, User: "wangs", Name: "opencode", CPUPct: 6.2, RSSBytes: 512 << 20},
			{PID: 21592, User: "wangs", Name: "pi-coding-agent", CPUPct: 4.1, RSSBytes: 380 << 20},
			{PID: 1204, User: "root", Name: "containerd", CPUPct: 1.9, RSSBytes: 224 << 20},
			{PID: 988, User: "root", Name: "sshd", CPUPct: 0.4, RSSBytes: 28 << 20},
		},
		CollectedAt: time.Now(),
	}
	w.rightPage = rightPerf
	w.rightOpen = true
	w.changed()
}
