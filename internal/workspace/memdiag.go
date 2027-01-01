package workspace

import (
	"fmt"
	"math"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcfg"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/theme"
)

// MemProfileSite summarizes live Go heap allocations attributed to one function.
type MemProfileSite struct {
	FuncName string
	InUse    int64
	Objects  int64
}

var (
	resolvedRenderMu    sync.RWMutex
	resolvedRenderMode  string
	resolvedAdapterName string
)

// SetResolvedRenderer records the renderer mode and adapter name chosen at startup.
func SetResolvedRenderer(mode, adapterName string) {
	resolvedRenderMu.Lock()
	resolvedRenderMode = mode
	resolvedAdapterName = adapterName
	resolvedRenderMu.Unlock()
}

func getResolvedRenderer() (mode, adapterName string) {
	resolvedRenderMu.RLock()
	mode, adapterName = resolvedRenderMode, resolvedAdapterName
	resolvedRenderMu.RUnlock()
	return mode, adapterName
}

// MemoryReport captures process, Go runtime, renderer, and workspace cache usage.
type MemoryReport struct {
	WorkingSetBytes    uint64
	PrivateBytes       uint64
	GoHeapAlloc        uint64
	GoHeapInuse        uint64
	GoHeapIdle         uint64
	GoHeapSys          uint64
	GoStackInuse       uint64
	GoNumGC            uint32
	NumGoroutine       int
	NativeEstBytes     uint64
	WARPLoaded         bool
	RenderMode         string // "gpu" | "warp" | "cpu"
	AdapterName        string
	TabCount           int
	AgentActiveCount   int
	AgentSleepingCount int
	TerminalCount      int
	TotalEntries       int
	ImageCacheCount    int
	ImageCacheBytes    int64
	CatalogLoaded      bool
	TopHeapSites       []MemProfileSite
	CapturedAt         time.Time
}

func formatMB(b uint64) string {
	return fmt.Sprintf("%.1f MB", float64(b)/(1024*1024))
}

// FormatText returns a plain-text report suitable for clipboard export or logs.
func (r MemoryReport) FormatText() string {
	renderer := "GPU (hardware)"
	switch r.RenderMode {
	case "cpu":
		renderer = "Light CPU (GDI)"
	case "warp":
		renderer = "WARP (software)"
	default:
		if r.WARPLoaded {
			renderer = "WARP (software)"
		}
	}
	cat := "idle/unloaded"
	if r.CatalogLoaded {
		cat = "loaded"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Gotta Memory Report (%s)\n", r.CapturedAt.Format("2006-01-02 15:04:05"))
	fmt.Fprintf(&b, "Renderer: %s\n", renderer)
	if r.AdapterName != "" {
		fmt.Fprintf(&b, "Adapter: %s\n", r.AdapterName)
	}
	fmt.Fprintf(&b, "Process Private: %s | WorkingSet: %s\n", formatMB(r.PrivateBytes), formatMB(r.WorkingSetBytes))
	fmt.Fprintf(&b, "Go HeapAlloc: %s | HeapInuse: %s | HeapIdle: %s | HeapSys: %s | Stack: %s | GC: %d\n",
		formatMB(r.GoHeapAlloc), formatMB(r.GoHeapInuse), formatMB(r.GoHeapIdle),
		formatMB(r.GoHeapSys), formatMB(r.GoStackInuse), r.GoNumGC)
	fmt.Fprintf(&b, "Native/Renderer Est (Private - HeapSys): %s\n", formatMB(r.NativeEstBytes))
	fmt.Fprintf(&b, "Goroutines: %d\n", r.NumGoroutine)
	fmt.Fprintf(&b, "Tabs: %d | Agents: %d active, %d sleeping | Terminals: %d | Entries: %d\n",
		r.TabCount, r.AgentActiveCount, r.AgentSleepingCount, r.TerminalCount, r.TotalEntries)
	fmt.Fprintf(&b, "Image Cache: %d item(s), %s | Provider Catalog: %s",
		r.ImageCacheCount, formatMB(uint64(max(r.ImageCacheBytes, int64(0)))), cat)
	if len(r.TopHeapSites) > 0 {
		b.WriteString("\nTop Go Heap Allocations:\n")
		for i, site := range r.TopHeapSites {
			if i >= 8 {
				break
			}
			fmt.Fprintf(&b, "  %d. %s — %s (%d obj)\n",
				i+1, site.FuncName, formatMB(uint64(max(site.InUse, int64(0)))), site.Objects)
		}
	}
	return b.String()
}

func shortFuncName(fn string) string {
	if fn == "" {
		return "unknown"
	}
	fn = strings.TrimPrefix(fn, "gotta/")
	fn = strings.TrimPrefix(fn, "github.com/egoist/mygo/")
	if len(fn) > 48 {
		if idx := strings.LastIndex(fn, "/"); idx >= 0 && idx+1 < len(fn) {
			return fn[idx+1:]
		}
	}
	return fn
}

func scaleHeapSample(count, bytes, rate int64) (scaledCount, scaledBytes int64) {
	if count <= 0 || bytes <= 0 {
		return 0, 0
	}
	if rate <= 1 {
		return count, bytes
	}
	avgSize := float64(bytes) / float64(count)
	if avgSize < 1 {
		avgSize = 1
	}
	scale := 1.0 / (1.0 - math.Exp(-avgSize/float64(rate)))
	return int64(float64(count) * scale), int64(float64(bytes) * scale)
}

func isStdlibHelperFrame(fn string) bool {
	for _, p := range []string{
		"encoding/json",
		"reflect.",
		"slices.",
		"strings.",
		"bytes.",
		"fmt.",
		"bufio.",
		"strconv.",
		"maps.",
		"io.",
	} {
		if strings.HasPrefix(fn, p) {
			return true
		}
	}
	return false
}

func collectTopHeapSites(limit int) []MemProfileSite {
	if limit <= 0 {
		return nil
	}
	n, _ := runtime.MemProfile(nil, false)
	if n <= 0 {
		return nil
	}
	var recs []runtime.MemProfileRecord
	for {
		recs = make([]runtime.MemProfileRecord, n+50)
		var ok bool
		n, ok = runtime.MemProfile(recs, false)
		if ok {
			recs = recs[:n]
			break
		}
	}
	rate := int64(runtime.MemProfileRate)
	agg := make(map[string]*MemProfileSite, 64)
	for i := range recs {
		r := &recs[i]
		inUse := r.InUseBytes()
		if inUse <= 0 {
			continue
		}
		scaledObjs, scaledBytes := scaleHeapSample(r.InUseObjects(), inUse, rate)
		if scaledBytes <= 0 {
			continue
		}
		stk := r.Stack()
		if len(stk) == 0 {
			continue
		}
		frames := runtime.CallersFrames(stk)
		var firstFunc, leaf, owner string
		for {
			f, more := frames.Next()
			if f.Function != "" {
				if firstFunc == "" {
					firstFunc = f.Function
				}
				if leaf == "" && !strings.HasPrefix(f.Function, "runtime.") && !strings.HasPrefix(f.Function, "internal/runtime") {
					leaf = f.Function
				}
				if owner == "" && (strings.HasPrefix(f.Function, "gotta/") || strings.HasPrefix(f.Function, "github.com/egoist/mygo/")) {
					owner = f.Function
				}
				if leaf != "" && owner != "" {
					break
				}
			}
			if !more {
				break
			}
		}
		chosen := leaf
		if chosen == "" {
			chosen = firstFunc
		}
		if owner != "" && owner != leaf && isStdlibHelperFrame(leaf) {
			chosen = owner
		}
		name := shortFuncName(chosen)
		if cur, ok := agg[name]; ok {
			cur.InUse += scaledBytes
			cur.Objects += scaledObjs
		} else {
			agg[name] = &MemProfileSite{
				FuncName: name,
				InUse:    scaledBytes,
				Objects:  scaledObjs,
			}
		}
	}
	out := make([]MemProfileSite, 0, len(agg))
	for _, s := range agg {
		out = append(out, *s)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].InUse != out[j].InUse {
			return out[i].InUse > out[j].InUse
		}
		return out[i].FuncName < out[j].FuncName
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// CollectMemoryReport gathers live OS, Go runtime, and workspace memory counters.
func CollectMemoryReport(w *Workspace) MemoryReport {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	wsBytes, privBytes := readProcessMemory()
	var nativeEst uint64
	if privBytes > ms.HeapSys {
		nativeEst = privBytes - ms.HeapSys
	}
	_, adapter := getResolvedRenderer()
	rep := MemoryReport{
		WorkingSetBytes: wsBytes,
		PrivateBytes:    privBytes,
		GoHeapAlloc:     ms.HeapAlloc,
		GoHeapInuse:     ms.HeapInuse,
		GoHeapIdle:      ms.HeapIdle,
		GoHeapSys:       ms.HeapSys,
		GoStackInuse:    ms.StackInuse,
		GoNumGC:         ms.NumGC,
		NumGoroutine:    runtime.NumGoroutine(),
		NativeEstBytes:  nativeEst,
		WARPLoaded:      isWARPRendererLoaded(),
		RenderMode:      detectRendererMode(),
		AdapterName:     adapter,
		CatalogLoaded:   agentcfg.CatalogLoaded(),
		TopHeapSites:    collectTopHeapSites(8),
		CapturedAt:      time.Now(),
	}
	if w != nil {
		rep.TabCount = len(w.Tabs)
		for _, tb := range w.Tabs {
			if tb == nil {
				continue
			}
			for _, n := range tb.Leaves() {
				switch lf := n.Leaf.(type) {
				case *AgentSessionPane:
					if lf.IsSleeping() {
						rep.AgentSleepingCount++
					} else {
						rep.AgentActiveCount++
					}
					if lf.Sess != nil {
						rep.TotalEntries += lf.Sess.EntryCount()
					}
					if lf.imgCache != nil {
						cnt, by := lf.imgCache.Stats()
						rep.ImageCacheCount += cnt
						rep.ImageCacheBytes += by
					}
				default:
					if lf != nil {
						rep.TerminalCount++
					}
				}
			}
		}
	}
	return rep
}

func (w *Workspace) releaseInactiveViewCaches() {
	if w == nil {
		return
	}
	active := w.ActiveTab()
	for _, tb := range w.Tabs {
		if tb == nil || tb == active {
			continue
		}
		for _, n := range tb.Leaves() {
			if ap, ok := n.Leaf.(*AgentSessionPane); ok && ap != nil {
				ap.releaseViewCaches()
			}
		}
	}
}

// TrimBackgroundMemory releases inactive image/directory caches, parsed
// Markdown caches, and the models.dev provider catalog, then runs GC and
// returns idle heap pages to the OS.
func (w *Workspace) TrimBackgroundMemory() (before, after MemoryReport) {
	before = CollectMemoryReport(w)
	w.releaseInactiveViewCaches()
	ClearMarkdownCaches()
	agentcfg.ReleaseCatalogCache()
	runtime.GC()
	debug.FreeOSMemory()
	after = CollectMemoryReport(w)
	if w != nil && w.memDiagOpen {
		w.memDiagReport = after
		w.memDiagNote = i18n.T("gotta.memdiag.freed",
			formatMB(before.PrivateBytes), formatMB(after.PrivateBytes),
			formatMB(before.GoHeapAlloc), formatMB(after.GoHeapAlloc))
	}
	if w != nil {
		w.changed()
	}
	return before, after
}

// TrimBackgroundMemoryAsync schedules TrimBackgroundMemory on the workspace UI thread.
func (w *Workspace) TrimBackgroundMemoryAsync() {
	if w == nil {
		return
	}
	w.post(func() {
		_, _ = w.TrimBackgroundMemory()
	})
}

// OpenMemoryDiagnostics opens the floating Memory Diagnostics modal.
func (w *Workspace) OpenMemoryDiagnostics() {
	if w == nil {
		return
	}
	w.memDiagOpen = true
	w.memDiagNote = ""
	w.memDiagReport = CollectMemoryReport(w)
	w.changed()
}

// CloseMemoryDiagnostics dismisses the Memory Diagnostics modal.
func (w *Workspace) CloseMemoryDiagnostics() {
	if w == nil {
		return
	}
	w.memDiagOpen = false
	w.changed()
}

func (w *Workspace) memDiagDialog(c *ui.Context) {
	if w == nil || !w.memDiagOpen {
		return
	}
	u := c.Theme()
	rep := w.memDiagReport
	c.OnShortcut(0, ui.KeyEscape, func() { w.CloseMemoryDiagnostics() })
	ui.Overlay(c, func() {
		modalBackdrop(c, func() {
			ui.Box(c).Absolute().Top(0).Bottom(0).Left(0).Right(0).
				Background(ui.RGBA(0, 0, 0, modalScrimAlpha(0.40))).
				HandleInput(func(ev ui.InputEvent) bool {
					if ev.Kind == ui.InputPointerDown {
						w.CloseMemoryDiagnostics()
						return true
					}
					return false
				})
			ui.Row(c).Absolute().Top(0).Bottom(0).Left(0).Right(0).
				AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				ui.Column(c).Width(560).Padding(18, 20).Gap(12).Radius(12).
					Background(theme.PaneCardBg(u)).Border(1, theme.CardBorder(u)).
					Shadow(0, 12, 36, 0, ui.RGBA(0, 0, 0, 0.35)).Children(func() {
					// Header row
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, icons.Activity).Size(15, 15).TextColor(u.Accent).Shrink(0)
						ui.Text(c, i18n.T("gotta.memdiag.title")).
							FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(700).TextColor(u.Text).SingleLine()
						badgeLbl := i18n.T("gotta.memdiag.renderer_gpu")
						badgeBg := theme.StatusDone(u).Alpha(0.15)
						badgeFg := theme.StatusDone(u)
						switch rep.RenderMode {
						case "cpu":
							badgeLbl = i18n.T("gotta.memdiag.renderer_cpu")
							badgeBg = u.Accent.Alpha(0.15)
							badgeFg = u.Accent
						case "warp":
							badgeLbl = i18n.T("gotta.memdiag.renderer_warp")
							badgeBg = theme.RiskCautionBg(u)
							badgeFg = theme.RiskCautionFg(u)
						default:
							if rep.WARPLoaded {
								badgeLbl = i18n.T("gotta.memdiag.renderer_warp")
								badgeBg = theme.RiskCautionBg(u)
								badgeFg = theme.RiskCautionFg(u)
							}
						}
						ui.Row(c).Height(20).Padding(0, 8).Radius(5).Background(badgeBg).
							AlignItems(ui.Center).Shrink(0).Children(func() {
							ui.Text(c, badgeLbl).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
								FontWeight(600).TextColor(badgeFg).SingleLine()
						})
						ui.Spacer(c)
						cls := ui.Box(c).Size(24, 24).Radius(6).Center().Cursor(ui.CursorPointer)
						if cls.Hovered() {
							cls = cls.Background(theme.PillHover(u))
						}
						cls.OnClick(func() { w.CloseMemoryDiagnostics() }).Children(func() {
							ui.Icon(c, icons.Close).Size(13, 13).TextColor(u.TextMuted)
						})
					})

					// 3 summary metric tiles
					ui.Row(c).FillWidth().Gap(10).Children(func() {
						memMetricTile(c, u, i18n.T("gotta.memdiag.process_private"),
							formatMB(rep.PrivateBytes),
							fmt.Sprintf("WS %s", formatMB(rep.WorkingSetBytes)), u.Text)
						memMetricTile(c, u, i18n.T("gotta.memdiag.go_heap"),
							formatMB(rep.GoHeapAlloc),
							fmt.Sprintf("Sys %s", formatMB(rep.GoHeapSys)), u.Accent)
						nativeCol := u.Text
						if rep.WARPLoaded {
							nativeCol = theme.RiskCautionFg(u)
						}
						memMetricTile(c, u, i18n.T("gotta.memdiag.native_est"),
							formatMB(rep.NativeEstBytes),
							fmt.Sprintf("GC #%d · %dg", rep.GoNumGC, rep.NumGoroutine), nativeCol)
					})

					// Breakdown card
					catStatus := i18n.T("gotta.memdiag.unloaded")
					if rep.CatalogLoaded {
						catStatus = i18n.T("gotta.memdiag.loaded")
					}
					ui.Column(c).FillWidth().Padding(10, 12).Gap(6).Radius(8).
						Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
						if rep.AdapterName != "" {
							memDetailRow(c, u, i18n.T("gotta.memdiag.row_adapter"), rep.AdapterName)
						} else {
							ui.Box(c).Size(0, 0)
						}
						memDetailRow(c, u, i18n.T("gotta.memdiag.row_tabs"),
							fmt.Sprintf("%d", rep.TabCount))
						memDetailRow(c, u, i18n.T("gotta.memdiag.row_agents"),
							fmt.Sprintf("%d / %d", rep.AgentActiveCount, rep.AgentSleepingCount))
						memDetailRow(c, u, i18n.T("gotta.memdiag.row_terminals"),
							fmt.Sprintf("%d", rep.TerminalCount))
						memDetailRow(c, u, i18n.T("gotta.memdiag.row_entries"),
							fmt.Sprintf("%d", rep.TotalEntries))
						memDetailRow(c, u, i18n.T("gotta.memdiag.row_images"),
							fmt.Sprintf("%d (%s)", rep.ImageCacheCount, formatMB(uint64(max(rep.ImageCacheBytes, int64(0))))))
						memDetailRow(c, u, i18n.T("gotta.memdiag.row_catalog"), catStatus)
					})

					// Top Go heap allocation hotspots (always mounted slot for stable sibling IDs)
					if len(rep.TopHeapSites) > 0 {
						ui.Column(c).FillWidth().Padding(9, 12).Gap(5).Radius(8).
							Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
							ui.Text(c, i18n.T("gotta.memdiag.top_heap")).
								FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).
								TextColor(u.TextMuted).SingleLine()
							maxShow := min(len(rep.TopHeapSites), 5)
							for i := 0; i < maxShow; i++ {
								site := rep.TopHeapSites[i]
								ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
									ui.Text(c, site.FuncName).Font(fonts.Family).
										FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).
										SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
									ui.Text(c, formatMB(uint64(max(site.InUse, int64(0))))).
										Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
										FontWeight(600).TextColor(u.Text).SingleLine().Shrink(0)
								})
							}
						})
					} else {
						ui.Box(c).Size(0, 0)
					}

					// Unconditional status note slot
					if w.memDiagNote != "" {
						okCol := theme.StatusDone(u)
						ui.Row(c).FillWidth().Padding(6, 10).Gap(6).Radius(6).
							Background(okCol.Alpha(0.12)).Border(1, okCol.Alpha(0.40)).
							AlignItems(ui.Center).Children(func() {
							ui.Icon(c, icons.Check).Size(11, 11).TextColor(okCol).Shrink(0)
							ui.Text(c, w.memDiagNote).FontSize(fonts.Scale(fonts.SizeBadge)).
								TextColor(okCol).Wrap()
						})
					} else {
						ui.Box(c).Size(0, 0)
					}

					// Action bar
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						trimBtn := ui.Row(c).Height(28).Padding(0, 14).Gap(5).Radius(7).
							Background(u.Accent).Border(1, u.Accent).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
						if trimBtn.Hovered() {
							trimBtn = trimBtn.Background(u.Accent.Alpha(0.86))
						}
						trimBtn.OnClick(func() {
							_, _ = w.TrimBackgroundMemory()
						}).Children(func() {
							ui.Text(c, i18n.T("gotta.memdiag.trim")).FontSize(fonts.Scale(fonts.SizeBadge)).
								FontWeight(600).TextColor(u.AccentText).SingleLine()
						})

						refBtn := ui.Row(c).Height(28).Padding(0, 12).Gap(4).Radius(7).
							Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
							AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
						if refBtn.Hovered() {
							refBtn = refBtn.Background(theme.PillHover(u))
						}
						refBtn.OnClick(func() {
							w.memDiagReport = CollectMemoryReport(w)
							w.changed()
						}).Children(func() {
							ui.Icon(c, icons.Refresh).Size(11, 11).TextColor(u.TextMuted).Shrink(0)
							ui.Text(c, i18n.T("gotta.memdiag.refresh")).FontSize(fonts.Scale(fonts.SizeBadge)).
								TextColor(u.Text).SingleLine()
						})

						cpBtn := ui.Row(c).Height(28).Padding(0, 12).Gap(4).Radius(7).
							Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
							AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
						if cpBtn.Hovered() {
							cpBtn = cpBtn.Background(theme.PillHover(u))
						}
						cpBtn.OnClick(func() {
							w.writeClip(w.memDiagReport.FormatText())
							w.say(i18n.T("gotta.memdiag.copied"))
						}).Children(func() {
							ui.Icon(c, icons.Copy).Size(11, 11).TextColor(u.TextMuted).Shrink(0)
							ui.Text(c, i18n.T("gotta.memdiag.copy")).FontSize(fonts.Scale(fonts.SizeBadge)).
								TextColor(u.Text).SingleLine()
						})

						ui.Spacer(c)

						closeBtn := ui.Row(c).Height(28).Padding(0, 12).Radius(7).
							Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
							AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
						if closeBtn.Hovered() {
							closeBtn = closeBtn.Background(theme.PillHover(u))
						}
						closeBtn.OnClick(func() { w.CloseMemoryDiagnostics() }).Children(func() {
							ui.Text(c, i18n.T("gotta.memdiag.close")).FontSize(fonts.Scale(fonts.SizeBadge)).
								TextColor(u.TextMuted).SingleLine()
						})
					})
				})
			})
		})
	})
}

func memMetricTile(c *ui.Context, u *ui.Theme, label, value, sub string, valCol ui.Color) {
	ui.Column(c).Grow(1).MinWidth(0).Padding(10, 12).Gap(3).Radius(8).
		Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
		ui.Text(c, label).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
			TextColor(u.TextMuted).SingleLine().Ellipsis("…")
		ui.Text(c, value).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeItem)).
			FontWeight(700).TextColor(valCol).SingleLine()
		ui.Text(c, sub).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
			TextColor(u.TextMuted).SingleLine()
	})
}

func memDetailRow(c *ui.Context, u *ui.Theme, label, value string) {
	ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine().Shrink(0)
		ui.Spacer(c)
		ui.Text(c, value).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
			FontWeight(600).TextColor(u.Text).SingleLine().Ellipsis("…").MinWidth(0)
	})
}
