package workspace

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/config"
	"gotta/internal/i18n"
	"gotta/internal/settings"
	"gotta/internal/updater"
)

func TestUpdateBadgeAndModalFlow(t *testing.T) {
	testStore(t)

	payload := []byte("gotta-v0.2.0-exe")
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/WangsYi/gotta-term/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v0.2.0",
				"body":     "Changelog for 0.2.0",
				"html_url": srv.URL + "/tag/v0.2.0",
				"assets": []map[string]any{
					{"name": "SHA256SUMS.txt", "browser_download_url": srv.URL + "/sums"},
					{"name": "gotta.exe", "size": len(payload), "browser_download_url": srv.URL + "/gotta.exe"},
				},
			})
		case "/sums":
			_, _ = w.Write([]byte(hexSum + "  gotta.exe\n"))
		case "/gotta.exe":
			_, _ = w.Write(payload)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	exeDir := t.TempDir()
	fakeExe := filepath.Join(exeDir, "gotta.exe")
	_ = os.WriteFile(fakeExe, []byte("old"), 0o755)

	mgr := updater.NewManager(updater.ManagerConfig{
		Client: &updater.Client{
			Repo:                  "WangsYi/gotta-term",
			APIBase:               srv.URL,
			WebBase:               srv.URL,
			HTTP:                  srv.Client(),
			AllowInsecureTestURLs: true,
		},
		CurrentVersion: func() string { return "0.1.5" },
		ExePath:        func() (string, error) { return fakeExe, nil },
		DetectMode:     func(string) updater.InstallMode { return updater.ModePortable },
	})
	mgr.SetSkippedHooks(
		func() string { return settings.Current().Values().SkippedUpdateVersion },
		func(v string) { settings.Current().Set(func(s *settings.Values) { s.SkippedUpdateVersion = v }) },
	)
	prev := updater.SetDefault(mgr)
	t.Cleanup(func() { updater.SetDefault(prev) })

	w := realWS(t)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 960, 600)
	const captionRight = float32(138)
	tt.SetTitleBar(ui.TitleBar{Height: TabBarHeight, Right: captionRight})
	tt.Frame()

	mgr.Check(true)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if mgr.Snapshot().Status == updater.StatusAvailable {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if mgr.Snapshot().Status != updater.StatusAvailable {
		t.Fatalf("updater status = %v, want available", mgr.Snapshot().Status)
	}

	tt.Frame()
	if !tt.HasText("↑ v0.2.0") {
		t.Fatalf("tab bar badge missing: %v", tt.Texts())
	}

	// Badge must keep menuButton aligned cleanly left of window caption controls.
	menuRect, ok := tt.Find(i18n.T("gotta.menu.main_menu"))
	if !ok {
		t.Fatalf("menu button missing: %v", tt.Texts())
	}
	wantRight := float32(960) - captionRight - 6
	if math.Abs(float64(menuRect.X+menuRect.W-wantRight)) > 1.5 {
		t.Fatalf("menu right edge shifted with badge = %.2f, want %.2f", menuRect.X+menuRect.W, wantRight)
	}

	if err := tt.Click("↑ v0.2.0"); err != nil {
		t.Fatalf("click update badge: %v", err)
	}
	tt.Frame()
	if !w.updateModalOpen {
		t.Fatal("update modal did not open on badge click")
	}
	if !tt.HasText(i18n.T("gotta.update.available_title", "0.2.0")) {
		t.Fatalf("modal missing available title: %v", tt.Texts())
	}
	if !tt.HasText("Changelog for 0.2.0") {
		t.Fatalf("modal missing release notes: %v", tt.Texts())
	}

	// Skip hides badge and persists skipped version.
	if err := tt.Click(i18n.T("gotta.update.skip")); err != nil {
		t.Fatalf("click skip: %v", err)
	}
	tt.Frame()
	if w.updateModalOpen {
		t.Fatal("modal remained open after Skip")
	}
	if tt.HasText("↑ v0.2.0") {
		t.Fatalf("badge still visible after Skip: %v", tt.Texts())
	}
	if got := settings.Current().Values().SkippedUpdateVersion; got != "0.2.0" {
		t.Fatalf("SkippedUpdateVersion = %q, want %q", got, "0.2.0")
	}
}

func TestAppMenuAndAboutHaveUpdateCheck(t *testing.T) {
	testStore(t)
	mgr := updater.NewManager(updater.ManagerConfig{
		CurrentVersion: func() string { return "0.1.5" },
		DetectMode:     func(string) updater.InstallMode { return updater.ModePortable },
	})
	prev := updater.SetDefault(mgr)
	t.Cleanup(func() { updater.SetDefault(prev) })

	w := realWS(t)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	if err := tt.Click(i18n.T("gotta.menu.main_menu")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.update.check")) {
		t.Fatalf("app menu missing update check: %v", tt.Texts())
	}

	s := NewSettingsPane(w, "About")
	ts := ui.NewTester(func(c *ui.Context) { s.View(c) }, 900, 700)
	ts.Frame()
	if !ts.HasText("Version "+config.CurrentVersion()) || !ts.HasText(i18n.T("gotta.update.auto_check")) || !ts.HasText(i18n.T("gotta.update.check")) {
		t.Fatalf("About page missing version/update controls: %v", ts.Texts())
	}
}
