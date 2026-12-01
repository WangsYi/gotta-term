package updater

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"0.1.6", "0.1.5", 1},
		{"v0.1.6", "0.1.5", 1},
		{"0.1.5", "0.1.5", 0},
		{"v0.1.5", "0.1.5", 0},
		{"0.1.4", "0.1.5", -1},
		{"0.10.0", "0.2.9", 1},
		{"1.0.0", "1.0.0-beta.1", 1},
		{"1.0.0-beta.2", "1.0.0-beta.10", -1},
		{"1.0.0-rc.1", "1.0.0-beta.9", 1},
	}
	for _, tc := range cases {
		if got := CompareVersions(tc.a, tc.b); got != tc.want {
			t.Errorf("CompareVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestParseSHA256Sums(t *testing.T) {
	sumA := strings.Repeat("a", 64)
	sumB := strings.Repeat("B", 64)
	sumC := strings.Repeat("c", 64)
	text := "# comment\n" +
		sumA + " *gotta-setup-0.1.6-amd64-with-hc.exe\r\n" +
		sumB + "  build/release/gotta-setup-0.1.6-amd64.exe\n" +
		"not-a-hash  ignored.exe\n" +
		sumC + "  gotta.exe\n"
	got := ParseSHA256Sums(text)
	if got["gotta-setup-0.1.6-amd64-with-hc.exe"] != sumA {
		t.Fatalf("with-hc hash = %q", got["gotta-setup-0.1.6-amd64-with-hc.exe"])
	}
	if got["gotta-setup-0.1.6-amd64.exe"] != strings.ToLower(sumB) {
		t.Fatalf("standalone hash = %q", got["gotta-setup-0.1.6-amd64.exe"])
	}
	if got["gotta.exe"] != sumC {
		t.Fatalf("portable hash = %q", got["gotta.exe"])
	}
	if _, ok := got["ignored.exe"]; ok {
		t.Fatal("invalid hash line should not be parsed")
	}
}

func TestSelectAsset(t *testing.T) {
	assets := []Asset{
		{Name: "SHA256SUMS.txt", URL: "https://github.com/a/b/SHA256SUMS.txt"},
		{Name: "gotta.exe", URL: "https://github.com/a/b/gotta.exe"},
		{Name: "gotta-setup-0.2.0-amd64.exe", URL: "https://github.com/a/b/gotta-setup-0.2.0-amd64.exe"},
		{Name: "gotta-setup-0.2.0-amd64-with-hc.exe", URL: "https://github.com/a/b/gotta-setup-0.2.0-amd64-with-hc.exe"},
	}

	if a, err := SelectAsset(assets, ModeInstallerWithHC); err != nil || a.Name != "gotta-setup-0.2.0-amd64-with-hc.exe" {
		t.Fatalf("with-hc got %+v err=%v", a, err)
	}
	if a, err := SelectAsset(assets, ModeInstallerStandalone); err != nil || a.Name != "gotta-setup-0.2.0-amd64.exe" {
		t.Fatalf("standalone got %+v err=%v", a, err)
	}
	if a, err := SelectAsset(assets, ModePortable); err != nil || a.Name != "gotta.exe" {
		t.Fatalf("portable got %+v err=%v", a, err)
	}
	if _, err := SelectAsset(assets[:1], ModePortable); err == nil {
		t.Fatal("expected error when portable asset missing")
	}
}

func TestValidateDownloadURL(t *testing.T) {
	good := []string{
		"https://github.com/WangsYi/gotta-term/releases/download/v0.1.5/gotta.exe",
		"https://objects.githubusercontent.com/github-production-release-asset/123",
		"https://release-assets.githubusercontent.com/abc",
	}
	for _, u := range good {
		if err := ValidateDownloadURL(u, false); err != nil {
			t.Errorf("ValidateDownloadURL(%q) unexpected error: %v", u, err)
		}
	}
	bad := []string{
		"http://github.com/WangsYi/gotta-term/releases/download/v0.1.5/gotta.exe",
		"https://evil.example.com/gotta.exe",
		"ftp://github.com/gotta.exe",
	}
	for _, u := range bad {
		if err := ValidateDownloadURL(u, false); err == nil {
			t.Errorf("ValidateDownloadURL(%q) expected rejection", u)
		}
	}
	if err := ValidateDownloadURL("http://127.0.0.1:12345/gotta.exe", true); err != nil {
		t.Errorf("allowTestHTTP rejected loopback http: %v", err)
	}
}

func TestClientCheckLatestAndRateLimitFallback(t *testing.T) {
	var rateLimited bool
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/WangsYi/gotta-term/releases/latest":
			if rateLimited {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			_ = json.NewEncoder(w).Encode(ghRelease{
				TagName: "v0.2.0",
				Body:    "New features",
				HTMLURL: srv.URL + "/WangsYi/gotta-term/releases/tag/v0.2.0",
				Assets: []ghAsset{
					{Name: "SHA256SUMS.txt", BrowserDownloadURL: srv.URL + "/dl/SHA256SUMS.txt"},
					{Name: "gotta-setup-0.2.0-amd64-with-hc.exe", Size: 100, BrowserDownloadURL: srv.URL + "/dl/with-hc.exe"},
					{Name: "gotta.exe", Size: 50, BrowserDownloadURL: srv.URL + "/dl/gotta.exe"},
				},
			})
		case "/WangsYi/gotta-term/releases/latest":
			http.Redirect(w, r, "/WangsYi/gotta-term/releases/tag/v0.2.1", http.StatusFound)
		case "/WangsYi/gotta-term/releases/tag/v0.2.1":
			_, _ = w.Write([]byte("ok"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cl := &Client{
		Repo:                  "WangsYi/gotta-term",
		APIBase:               srv.URL,
		WebBase:               srv.URL,
		HTTP:                  srv.Client(),
		AllowInsecureTestURLs: true,
	}

	// Up-to-date returns nil, nil.
	rel, err := cl.CheckLatest(context.Background(), "0.2.0", ModePortable, false)
	if err != nil || rel != nil {
		t.Fatalf("up-to-date = (%+v, %v), want (nil, nil)", rel, err)
	}

	// Newer version resolves matching asset.
	rel, err = cl.CheckLatest(context.Background(), "0.1.5", ModeInstallerWithHC, false)
	if err != nil || rel == nil {
		t.Fatalf("CheckLatest err=%v rel=%+v", err, rel)
	}
	if rel.Version != "0.2.0" || rel.Asset.Name != "gotta-setup-0.2.0-amd64-with-hc.exe" {
		t.Fatalf("unexpected release: %+v", rel)
	}

	// API 403 triggers web redirect fallback.
	rateLimited = true
	rel, err = cl.CheckLatest(context.Background(), "0.1.5", ModePortable, false)
	if err != nil || rel == nil {
		t.Fatalf("fallback CheckLatest err=%v rel=%+v", err, rel)
	}
	if rel.Version != "0.2.1" || rel.Asset.Name != "gotta.exe" || !strings.HasSuffix(rel.ChecksumsURL, "/v0.2.1/SHA256SUMS.txt") {
		t.Fatalf("unexpected fallback release: %+v", rel)
	}
}

func TestClientDownloadAndVerify(t *testing.T) {
	payload := []byte("gotta-portable-binary-payload-0.2.0")
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])

	var badChecksum bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sums":
			s := hexSum
			if badChecksum {
				s = strings.Repeat("0", 64)
			}
			_, _ = w.Write([]byte(s + "  gotta.exe\n"))
		case "/gotta.exe":
			_, _ = w.Write(payload)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cl := &Client{
		HTTP:                  srv.Client(),
		AllowInsecureTestURLs: true,
	}
	rel := Release{
		Tag:          "v0.2.0",
		Version:      "0.2.0",
		Asset:        Asset{Name: "gotta.exe", URL: srv.URL + "/gotta.exe", Size: int64(len(payload))},
		ChecksumsURL: srv.URL + "/sums",
	}

	dir := t.TempDir()
	var lastDone int64
	path, err := cl.DownloadAndVerify(context.Background(), rel, dir, func(done, total int64) {
		lastDone = done
	})
	if err != nil {
		t.Fatalf("DownloadAndVerify err=%v", err)
	}
	if lastDone != int64(len(payload)) {
		t.Fatalf("progress lastDone = %d, want %d", lastDone, len(payload))
	}
	gotBytes, err := os.ReadFile(path)
	if err != nil || string(gotBytes) != string(payload) {
		t.Fatalf("downloaded content mismatch: %q err=%v", gotBytes, err)
	}

	// Checksum mismatch fails and deletes partial file.
	badChecksum = true
	dir2 := t.TempDir()
	if _, err := cl.DownloadAndVerify(context.Background(), rel, dir2, nil); err == nil {
		t.Fatal("expected sha256 mismatch error")
	}
	if _, err := os.Stat(filepath.Join(dir2, "gotta.exe")); !os.IsNotExist(err) {
		t.Fatalf("mismatch file was not removed: err=%v", err)
	}
}

func TestManagerFlowSkipCancelAndApply(t *testing.T) {
	payload := []byte("new-gotta-binary")
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/WangsYi/gotta-term/releases/latest":
			_ = json.NewEncoder(w).Encode(ghRelease{
				TagName: "v0.2.0",
				Body:    "Release body",
				HTMLURL: srv.URL + "/tag/v0.2.0",
				Assets: []ghAsset{
					{Name: "SHA256SUMS.txt", BrowserDownloadURL: srv.URL + "/sums"},
					{Name: "gotta.exe", Size: int64(len(payload)), BrowserDownloadURL: srv.URL + "/gotta.exe"},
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

	var mu sync.Mutex
	skipped := ""
	restarted := make(chan bool, 1)
	applied := ""

	exeDir := t.TempDir()
	fakeExe := filepath.Join(exeDir, "gotta.exe")
	_ = os.WriteFile(fakeExe, []byte("old"), 0o755)

	m := NewManager(ManagerConfig{
		Client: &Client{
			Repo:                  "WangsYi/gotta-term",
			APIBase:               srv.URL,
			WebBase:               srv.URL,
			HTTP:                  srv.Client(),
			AllowInsecureTestURLs: true,
		},
		CurrentVersion: func() string { return "0.1.5" },
		ExePath:        func() (string, error) { return fakeExe, nil },
		DetectMode:     func(string) InstallMode { return ModePortable },
		Apply: func(mode InstallMode, exePath, downloadedPath, workDir, version string) (bool, error) {
			data, _ := os.ReadFile(downloadedPath)
			mu.Lock()
			applied = string(data)
			mu.Unlock()
			return true, nil
		},
	})
	m.SetSkippedHooks(
		func() string { mu.Lock(); defer mu.Unlock(); return skipped },
		func(v string) { mu.Lock(); skipped = v; mu.Unlock() },
	)
	m.SetOnBeforeRestart(func(portable bool) {
		restarted <- portable
	})

	waitUntil := func(cond func(Snapshot) bool) Snapshot {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			s := m.Snapshot()
			if cond(s) {
				return s
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for manager state, got %+v", m.Snapshot())
		return Snapshot{}
	}

	m.Check(true)
	s := waitUntil(func(s Snapshot) bool { return s.Status == StatusAvailable })
	if s.Release == nil || s.Release.Version != "0.2.0" {
		t.Fatalf("unexpected available release: %+v", s)
	}

	// Skip hides it from background checks.
	m.SkipAvailable()
	if s := m.Snapshot(); s.Status != StatusIdle || s.Release != nil {
		t.Fatalf("expected idle after SkipAvailable, got %+v", s)
	}
	m.Check(false)
	s = waitUntil(func(s Snapshot) bool { return s.Status == StatusUpToDate })
	if s.Release != nil {
		t.Fatalf("skipped release resurfaced on background check: %+v", s)
	}

	// Manual check still surfaces skipped release.
	m.Check(true)
	waitUntil(func(s Snapshot) bool { return s.Status == StatusAvailable })

	// Download & apply runs applyFn and restarts.
	m.DownloadAndApply()
	select {
	case portable := <-restarted:
		if !portable {
			t.Fatal("expected portableRelaunch = true")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for onBeforeRestart")
	}
	mu.Lock()
	defer mu.Unlock()
	if applied != string(payload) {
		t.Fatalf("applied payload = %q, want %q", applied, payload)
	}
	if skipped != "" {
		t.Fatalf("skipped = %q after apply, want empty", skipped)
	}
}
