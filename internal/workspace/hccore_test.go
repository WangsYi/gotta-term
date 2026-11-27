package workspace

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/hc"
	"gotta/internal/i18n"
	"gotta/internal/settings"
)

func hcTestBinName() string {
	if runtime.GOOS == "windows" {
		return "hc.exe"
	}
	return "hc"
}

func makeTestZipArchive(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range files {
		f, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestHCCoreSettingsAndMenuEntry(t *testing.T) {
	// Menu entry inside herdr submenu opens the herdr-core management modal.
	w, _, _, _ := newHCCore(t)
	mgr := hc.NewCoreManager(hc.CoreManagerConfig{
		DestDir: func() string { return os.Getenv("GOTTA_HC_DIR") },
	})
	prevMgr := hc.SetDefaultManager(mgr)
	t.Cleanup(func() { hc.SetDefaultManager(prevMgr) })

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1200, 760)
	tt.Frame()
	openHerdrMenu(t, tt)
	if !tt.HasText(i18n.T("gotta.hc.core_manage")) {
		t.Fatalf("herdr menu missing %q: %v", i18n.T("gotta.hc.core_manage"), tt.Texts())
	}
	if err := tt.Click(i18n.T("gotta.hc.core_manage")); err != nil {
		t.Fatalf("click manage herdr-core: %v", err)
	}
	tt.Frame()
	if !w.hcCoreModalOpen {
		t.Fatal("hcCoreModalOpen = false after clicking menu item")
	}

	// Settings -> Features also embeds the herdr-core management section.
	sp := NewSettingsPane(w, "Features")
	ts := ui.NewTester(func(c *ui.Context) { sp.View(c) }, 1000, 960)
	ts.Frame()
	for _, want := range []string{
		i18n.T("gotta.hc.core_title"),
		i18n.T("gotta.hc.core_mode_auto"),
		i18n.T("gotta.hc.core_mode_system"),
		i18n.T("gotta.hc.core_mode_managed"),
		i18n.T("gotta.hc.core_mode_custom"),
		i18n.T("gotta.hc.core_download"),
	} {
		if !ts.HasText(want) {
			t.Fatalf("Settings Features missing %q: %v", want, ts.Texts())
		}
	}
}

func TestHCCoreModeSwitchAndCustomPathPicker(t *testing.T) {
	testStore(t)
	mgr := hc.NewCoreManager(hc.CoreManagerConfig{
		DestDir: func() string { return os.Getenv("GOTTA_HC_DIR") },
	})
	prevMgr := hc.SetDefaultManager(mgr)
	t.Cleanup(func() { hc.SetDefaultManager(prevMgr) })

	customDir := t.TempDir()
	fakeBin := filepath.Join(customDir, hcTestBinName())
	if err := os.WriteFile(fakeBin, []byte("custom-hc-bin"), 0o755); err != nil {
		t.Fatal(err)
	}

	oldPick := hcPickBinaryFile
	t.Cleanup(func() { hcPickBinaryFile = oldPick })
	hcPickBinaryFile = func(string) (string, bool) {
		return fakeBin, true
	}

	w := realWS(t)
	w.OpenSettingsPage("Features")
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 1000)
	tt.Frame()

	// Switch to System PATH mode.
	if err := tt.Click(i18n.T("gotta.hc.core_mode_system")); err != nil {
		t.Fatalf("click system mode: %v", err)
	}
	tt.Frame()
	if got := settings.Current().Values().HerdrCoreMode; got != hc.ModeSystem {
		t.Fatalf("HerdrCoreMode = %q, want %q", got, hc.ModeSystem)
	}
	if got := hc.CurrentConfig().Mode; got != hc.ModeSystem {
		t.Fatalf("hc.CurrentConfig().Mode = %q, want %q", got, hc.ModeSystem)
	}

	// Switch to Custom Path mode and choose binary via file picker.
	if err := tt.Click(i18n.T("gotta.hc.core_mode_custom")); err != nil {
		t.Fatalf("click custom mode: %v", err)
	}
	tt.Frame()
	if got := settings.Current().Values().HerdrCoreMode; got != hc.ModeCustom {
		t.Fatalf("HerdrCoreMode = %q, want %q", got, hc.ModeCustom)
	}
	if err := tt.Click(i18n.T("gotta.hc.browse")); err != nil {
		t.Fatalf("click browse: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		w.drainWork()
		if settings.Current().Values().HerdrCorePath == fakeBin {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	tt.Frame()
	if got := settings.Current().Values().HerdrCorePath; got != fakeBin {
		t.Fatalf("HerdrCorePath = %q, want %q", got, fakeBin)
	}
	if got := hc.CurrentConfig().CustomPath; got != fakeBin {
		t.Fatalf("hc.CurrentConfig().CustomPath = %q, want %q", got, fakeBin)
	}
}

func TestHCCoreDownloadAndInstallFromModalAndNoBin(t *testing.T) {
	testStore(t)
	coreDir := filepath.Join(t.TempDir(), "managed-core")
	t.Setenv("GOTTA_HC_DIR", coreDir)

	payload := []byte("fake-hc-binary-v0.1.22")
	zipBytes := makeTestZipArchive(t, map[string][]byte{hcTestBinName(): payload})
	sum := sha256.Sum256(zipBytes)
	hexSum := hex.EncodeToString(sum[:])
	targetKey := hc.HostTargetKey(runtime.GOOS, runtime.GOARCH)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest.json":
			_ = json.NewEncoder(w).Encode(hc.ReleaseManifest{
				Version: "0.1.22",
				Notes:   "Test release 0.1.22",
				Targets: map[string]hc.ReleaseTarget{
					targetKey: {URL: srv.URL + "/hc.zip", SHA256: hexSum},
				},
			})
		case "/hc.zip":
			_, _ = w.Write(zipBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	mgr := hc.NewCoreManager(hc.CoreManagerConfig{
		Client: &hc.ReleaseClient{
			ManifestURL:           srv.URL + "/latest.json",
			HTTP:                  srv.Client(),
			AllowInsecureTestURLs: true,
		},
		DestDir: func() string { return coreDir },
	})
	prevMgr := hc.SetDefaultManager(mgr)
	t.Cleanup(func() { hc.SetDefaultManager(prevMgr) })

	w := realWS(t)
	retried := false
	w.noBinAsk = &hcNoBinAsk{
		open:  true,
		retry: func() { retried = true },
	}

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 820)
	tt.Frame()
	if err := tt.Click(i18n.T("gotta.hc.core_download")); err != nil {
		t.Fatalf("click download in noBin dialog: %v", err)
	}
	tt.Frame()
	if !w.hcCoreModalOpen {
		t.Fatal("hcCoreModalOpen = false after clicking download in noBin dialog")
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		w.drainWork()
		snap := mgr.Snapshot()
		if snap.Status == hc.CoreStatusInstalled {
			break
		}
		if snap.Status == hc.CoreStatusError {
			t.Fatalf("download failed: %s", snap.Err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if snap := mgr.Snapshot(); snap.Status != hc.CoreStatusInstalled {
		t.Fatalf("manager status = %q, want %q", snap.Status, hc.CoreStatusInstalled)
	}
	gotPayload, err := os.ReadFile(filepath.Join(coreDir, hcTestBinName()))
	if err != nil || !bytes.Equal(gotPayload, payload) {
		t.Fatalf("managed hc binary mismatch: err=%v len=%d", err, len(gotPayload))
	}
	if got := settings.Current().Values().HerdrCoreMode; got != hc.ModeManaged {
		t.Fatalf("HerdrCoreMode = %q, want %q after install", got, hc.ModeManaged)
	}

	tt.Frame()
	if err := tt.Click(i18n.T("gotta.hc.core_connect_now")); err != nil {
		t.Fatalf("click connect now: %v", err)
	}
	tt.Frame()
	if !retried {
		t.Fatal("Connect now did not invoke retry callback")
	}
	if w.hcCoreModalOpen {
		t.Fatal("hcCoreModalOpen remained true after Connect now")
	}
}
