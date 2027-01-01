package workspace

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcfg"
	"gotta/internal/agentproto"
	"gotta/internal/i18n"
)

func TestMDImageCacheLRUEviction(t *testing.T) {
	mc := newMDImageCache()
	// Insert more than maxMDImageCacheEntries.
	for i := 0; i < maxMDImageCacheEntries+10; i++ {
		mc.mu.Lock()
		mc.putLocked(fmt.Sprintf("k-%d", i), &cachedImageEntry{raw: []byte("abc")})
		// Touch k-0 early so it becomes newest among oldest batch.
		if i == 5 {
			if e, ok := mc.entries["k-0"]; ok {
				e.lastUsed = time.Now().Add(time.Minute)
			}
		}
		mc.mu.Unlock()
	}
	cnt, _ := mc.Stats()
	if cnt > maxMDImageCacheEntries {
		t.Fatalf("cache count = %d, want <= %d", cnt, maxMDImageCacheEntries)
	}
	mc.mu.Lock()
	_, kept := mc.entries["k-0"]
	mc.mu.Unlock()
	if !kept {
		t.Fatal("expected recently touched entry k-0 retained by LRU")
	}

	// Byte limit eviction.
	mc.Clear()
	big := make([]byte, (maxMDImageCacheBytes/2)+1024)
	mc.mu.Lock()
	mc.putLocked("big-1", &cachedImageEntry{raw: big})
	mc.putLocked("big-2", &cachedImageEntry{raw: big})
	mc.mu.Unlock()
	cnt, bytes := mc.Stats()
	if cnt != 1 || bytes > maxMDImageCacheBytes {
		t.Fatalf("after byte cap eviction: count=%d bytes=%d, want 1 <= %d", cnt, bytes, maxMDImageCacheBytes)
	}
}

func TestMemoryDiagnosticsReportTrimAndDialog(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	// Seed an inactive agent pane with cached image + dir entries + loaded catalog.
	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:   "codex",
		AgentName: "Codex",
		State:     agentproto.StateIdle,
		Entries:   []agentproto.Entry{{ID: "u1", Kind: agentproto.EntryUser, Text: "hi"}},
	})
	ap := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "codex"})
	ap.imgCache.mu.Lock()
	ap.imgCache.putLocked("img-1", &cachedImageEntry{raw: make([]byte, 2048)})
	ap.imgCache.mu.Unlock()
	ap.dirEntries = []string{"a.go", "b.go"}
	w.pushTabIn(ap, "Agent1", w.curSpaceKey())
	// Switch focus to a new tab so Agent1 is inactive.
	_ = w.AddTab("")
	_ = agentcfg.FilterProviderPresets("openai")
	if !agentcfg.CatalogLoaded() {
		t.Fatal("expected provider catalog loaded before trim")
	}

	rep := CollectMemoryReport(w)
	if rep.TabCount < 2 || rep.AgentActiveCount != 1 || rep.ImageCacheCount != 1 || !rep.CatalogLoaded {
		t.Fatalf("unexpected initial report: %+v", rep)
	}
	txt := rep.FormatText()
	if !strings.Contains(txt, "Gotta Memory Report") || !strings.Contains(txt, "Renderer:") {
		t.Fatalf("unexpected report text: %s", txt)
	}
	if len(rep.TopHeapSites) > 0 && !strings.Contains(txt, "Top Go Heap Allocations:") {
		t.Fatalf("expected Top Go Heap Allocations section in report text when sites present: %s", txt)
	}

	w.OpenMemoryDiagnostics()
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 860)
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.memdiag.title")) || !tt.HasText(i18n.T("gotta.memdiag.trim")) {
		t.Fatalf("expected memory diagnostics dialog rendered, texts=%v", tt.Texts())
	}

	tt.Click(i18n.T("gotta.memdiag.trim"))
	tt.Frame()
	if agentcfg.CatalogLoaded() {
		t.Fatal("expected TrimMemory to release provider catalog cache")
	}
	if cnt, _ := ap.imgCache.Stats(); cnt != 0 {
		t.Fatalf("expected inactive pane image cache cleared, got %d", cnt)
	}
	if w.memDiagNote == "" {
		t.Fatal("expected memDiagNote set after trim")
	}
}

func TestProbeHardwareGPUDoesNotPanic(t *testing.T) {
	ok, adapter := ProbeHardwareGPU()
	t.Logf("ProbeHardwareGPU: ok=%v adapter=%q", ok, adapter)

	prevMode, prevAdapter := getResolvedRenderer()
	t.Cleanup(func() { SetResolvedRenderer(prevMode, prevAdapter) })

	SetResolvedRenderer("cpu", "Test Adapter")
	rep := CollectMemoryReport(nil)
	if rep.RenderMode != "cpu" {
		t.Fatalf("RenderMode = %q, want cpu", rep.RenderMode)
	}
	if rep.AdapterName != "Test Adapter" {
		t.Fatalf("AdapterName = %q, want Test Adapter", rep.AdapterName)
	}
	txt := rep.FormatText()
	if !strings.Contains(txt, "Adapter: Test Adapter") {
		t.Fatalf("expected Adapter line in report text:\n%s", txt)
	}
}

func TestScaleHeapSampleAndInactiveCacheTrim(t *testing.T) {
	// Small objects sampled at rate=512 KiB must scale up dramatically vs large objects.
	const rate = int64(512 << 10)
	scObjs, scBytes := scaleHeapSample(10, 640, rate) // avgSize = 64 bytes
	if scBytes <= 640*100 || scObjs <= 10*100 {
		t.Fatalf("expected small object sample scaled up significantly, got objs=%d bytes=%d", scObjs, scBytes)
	}
	lgObjs, lgBytes := scaleHeapSample(4, 16<<20, rate) // avgSize = 4 MiB >> rate
	if lgObjs != 4 || lgBytes < 16<<20 || lgBytes > 17<<20 {
		t.Fatalf("expected large object sample near 1:1, got objs=%d bytes=%d", lgObjs, lgBytes)
	}
	if o, b := scaleHeapSample(3, 999, 1); o != 3 || b != 999 {
		t.Fatalf("rate=1 should not scale, got (%d, %d)", o, b)
	}

	// Verify TrimBackgroundMemory clears cachedSnap/cachedItems on inactive panes,
	// and CollectMemoryReport does not re-populate cachedSnap via EntryCount().
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:   "codex",
		AgentName: "Codex",
		State:     agentproto.StateIdle,
		Entries: []agentproto.Entry{
			{ID: "u1", Kind: agentproto.EntryUser, Text: "hello"},
			{ID: "a1", Kind: agentproto.EntryAssistant, Text: "world"},
		},
	})
	ap := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "codex"})
	// Prime view caches before switching away.
	snap := ap.viewSnapshot()
	ap.cachedItems = []timelineItem{{entry: &snap.Entries[0]}}
	ap.cachedItemsSess = sess
	ap.cachedItemsRev = sess.Rev()
	w.pushTabIn(ap, "Agent1", w.curSpaceKey())
	_ = w.AddTab("") // make Agent1 inactive

	_, after := w.TrimBackgroundMemory()
	if after.TotalEntries != 2 {
		t.Fatalf("after.TotalEntries = %d, want 2", after.TotalEntries)
	}
	if ap.cachedSnapSess != nil || len(ap.cachedSnap.Entries) != 0 {
		t.Fatalf("expected inactive pane cachedSnap cleared and NOT repopulated by CollectMemoryReport")
	}
	if ap.cachedItems != nil || ap.cachedItemsSess != nil {
		t.Fatalf("expected inactive pane cachedItems cleared by TrimBackgroundMemory")
	}
}
