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
	sumB := strings.Repeat("B", 64)
	sumC := strings.Repeat("c", 64)
	text := "# comment\n" +
		sumB + "  build/release/gotta-setup-0.1.6-amd64.exe\n" +
		"not-a-hash  ignored.exe\n" +
		sumC + "  gotta.exe\n"
	got := ParseSHA256Sums(text)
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
					{Name: "gotta-setup-0.2.0-amd64.exe", Size: 100, BrowserDownloadURL: srv.URL + "/dl/setup.exe"},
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
	rel, err = cl.CheckLatest(context.Background(), "0.1.5", ModeInstallerStandalone, false)
	if err != nil || rel == nil {
		t.Fatalf("CheckLatest err=%v rel=%+v", err, rel)
	}
	if rel.Version != "0.2.0" || rel.Asset.Name != "gotta-setup-0.2.0-amd64.exe" {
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

func TestChannelHelpers(t *testing.T) {
	if !IsPrerelease("0.2.0-beta.1") || !IsPrerelease("v1.0.0-rc.1") || IsPrerelease("0.1.15") || IsPrerelease("0.1.15+build.1") {
		t.Fatal("IsPrerelease classification mismatch")
	}
	if got := DefaultChannelForVersion("0.1.15"); got != ChannelStable {
		t.Fatalf("DefaultChannelForVersion(0.1.15) = %q, want stable", got)
	}
	if got := DefaultChannelForVersion("0.2.0-beta.1"); got != ChannelBeta {
		t.Fatalf("DefaultChannelForVersion(0.2.0-beta.1) = %q, want beta", got)
	}
	if got := EffectiveChannel("beta", "0.1.15"); got != ChannelBeta {
		t.Fatalf("explicit beta override = %q", got)
	}
	if got := EffectiveChannel("stable", "0.2.0-beta.1"); got != ChannelStable {
		t.Fatalf("explicit stable override = %q", got)
	}
	if got := EffectiveChannel("", "0.2.0-beta.1"); got != ChannelBeta {
		t.Fatalf("auto beta = %q", got)
	}
}

func TestBetaChannelSkipsIncompleteAndAtomFallbackAndETag(t *testing.T) {
	var rateLimited bool
	var apiHits, notModified int
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/WangsYi/gotta-term/releases/latest":
			// Prerelease mistakenly returned by latest must be ignored on stable.
			_ = json.NewEncoder(w).Encode(ghRelease{
				TagName:    "v0.2.0-beta.3",
				Prerelease: true,
				Assets: []ghAsset{
					{Name: "SHA256SUMS.txt", BrowserDownloadURL: srv.URL + "/sums"},
					{Name: "gotta.exe", BrowserDownloadURL: srv.URL + "/gotta.exe"},
				},
			})
		case "/repos/WangsYi/gotta-term/releases":
			apiHits++
			if rateLimited {
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			const etag = `"rel-etag-1"`
			if r.Header.Get("If-None-Match") == etag {
				notModified++
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", etag)
			_ = json.NewEncoder(w).Encode([]ghRelease{
				// Newer beta missing SHA256SUMS.txt must be skipped cleanly!
				{
					TagName:    "v0.2.0-beta.5",
					Prerelease: true,
					Assets:     []ghAsset{{Name: "gotta.exe", BrowserDownloadURL: srv.URL + "/gotta.exe"}},
				},
				{
					TagName:    "v0.2.0-beta.2",
					Prerelease: true,
					Body:       "Beta 2 notes",
					HTMLURL:    srv.URL + "/tag/v0.2.0-beta.2",
					Assets: []ghAsset{
						{Name: "SHA256SUMS.txt", BrowserDownloadURL: srv.URL + "/sums"},
						{Name: "gotta-setup-0.2.0-beta.2-amd64.exe", Size: 200, BrowserDownloadURL: srv.URL + "/setup.exe"},
						{Name: "gotta.exe", Size: 100, BrowserDownloadURL: srv.URL + "/gotta.exe"},
					},
				},
				{
					TagName:    "v0.2.0-beta.1",
					Prerelease: true,
					Assets: []ghAsset{
						{Name: "SHA256SUMS.txt", BrowserDownloadURL: srv.URL + "/sums"},
						{Name: "gotta.exe", Size: 100, BrowserDownloadURL: srv.URL + "/gotta.exe"},
					},
				},
			})
		case "/WangsYi/gotta-term/releases.atom":
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<feed xmlns="http://www.w3.org/2005/Atom">
  <entry>
    <id>tag:github.com,2008:Repository/1/v0.2.0-beta.4</id>
    <updated>2026-12-20T12:00:00Z</updated>
    <link rel="alternate" type="text/html" href="` + srv.URL + `/WangsYi/gotta-term/releases/tag/v0.2.0-beta.4"/>
    <title>v0.2.0-beta.4</title>
  </entry>
  <entry>
    <id>tag:github.com,2008:Repository/1/v0.2.0-beta.1</id>
    <updated>2026-12-19T12:00:00Z</updated>
    <link rel="alternate" type="text/html" href="` + srv.URL + `/WangsYi/gotta-term/releases/tag/v0.2.0-beta.1"/>
    <title>v0.2.0-beta.1</title>
  </entry>
</feed>`))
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

	// Stable ignores prerelease.
	if rel, err := cl.CheckChannel(context.Background(), "0.1.15", ModePortable, ChannelStable); err != nil || rel != nil {
		t.Fatalf("stable returned prerelease: rel=%+v err=%v", rel, err)
	}

	// Beta skips incomplete v0.2.0-beta.5 and selects v0.2.0-beta.2.
	rel, err := cl.CheckChannel(context.Background(), "0.1.15", ModeInstallerStandalone, ChannelBeta)
	if err != nil || rel == nil || rel.Version != "0.2.0-beta.2" || !rel.Prerelease {
		t.Fatalf("beta check got rel=%+v err=%v", rel, err)
	}

	// Second call sends If-None-Match and reuses cached body on 304.
	rel, err = cl.CheckChannel(context.Background(), "0.2.0-beta.1", ModePortable, ChannelBeta)
	if err != nil || rel == nil || rel.Version != "0.2.0-beta.2" {
		t.Fatalf("ETag cached beta check got rel=%+v err=%v", rel, err)
	}
	if apiHits != 2 || notModified != 1 {
		t.Fatalf("expected apiHits=2 notModified=1, got %d / %d", apiHits, notModified)
	}

	// 429 triggers Atom feed fallback for Beta channel.
	rateLimited = true
	rel, err = cl.CheckChannel(context.Background(), "0.2.0-beta.1", ModePortable, ChannelBeta)
	if err != nil || rel == nil || rel.Version != "0.2.0-beta.4" || !rel.Prerelease {
		t.Fatalf("atom fallback got rel=%+v err=%v", rel, err)
	}
}

func TestDownloadResumableMirrorAndCacheHit(t *testing.T) {
	payload := []byte(strings.Repeat("0123456789abcdef", 64)) // 1024 bytes
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])

	var assetHits int
	var sawRange bool
	var mirrorHits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/sums":
			_, _ = w.Write([]byte(hexSum + "  gotta.exe\n"))
		case r.URL.Path == "/gotta.exe":
			assetHits++
			rng := r.Header.Get("Range")
			if rng == "" {
				// Return first half with Content-Length larger than body? Send 200 with full bytes.
				_, _ = w.Write(payload)
				return
			}
			sawRange = true
			var start int
			if _, err := strings.CutPrefix(rng, "bytes="); err {
				raw := strings.TrimSuffix(strings.TrimPrefix(rng, "bytes="), "-")
				for _, ch := range raw {
					start = start*10 + int(ch-'0')
				}
			}
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(payload[start:])
		case strings.HasPrefix(r.URL.Path, "/mirror/"):
			mirrorHits++
			orig := strings.TrimPrefix(r.URL.Path, "/mirror/")
			if strings.HasSuffix(orig, "/sums") {
				_, _ = w.Write([]byte(hexSum + "  gotta.exe\n"))
			} else {
				_, _ = w.Write(payload)
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// Seed a half-downloaded .part file to verify HTTP Range resumption.
	dir := t.TempDir()
	partPath := filepath.Join(dir, "gotta.exe.part")
	if err := os.WriteFile(partPath, payload[:512], 0o644); err != nil {
		t.Fatal(err)
	}
	cl := &Client{HTTP: srv.Client(), AllowInsecureTestURLs: true}
	rel := Release{
		Tag:          "v0.2.0-beta.2",
		Version:      "0.2.0-beta.2",
		Asset:        Asset{Name: "gotta.exe", URL: srv.URL + "/gotta.exe", Size: int64(len(payload))},
		ChecksumsURL: srv.URL + "/sums",
	}
	gotPath, err := cl.DownloadAndVerify(context.Background(), rel, dir, nil)
	if err != nil {
		t.Fatalf("resumable DownloadAndVerify err=%v", err)
	}
	if !sawRange {
		t.Fatal("expected HTTP Range header when .part exists")
	}
	if b, _ := os.ReadFile(gotPath); string(b) != string(payload) {
		t.Fatalf("resumed content mismatch (len=%d)", len(b))
	}

	// Second call hits verified cache without hitting /gotta.exe again.
	hitsBefore := assetHits
	if _, err := cl.DownloadAndVerify(context.Background(), rel, dir, nil); err != nil {
		t.Fatalf("cached DownloadAndVerify err=%v", err)
	}
	if assetHits != hitsBefore {
		t.Fatalf("cache hit still requested asset: %d -> %d", hitsBefore, assetHits)
	}

	// Mirror rewriting routes downloads through mirror prefix and still verifies SHA-256.
	mirrorDir := t.TempDir()
	mcl := &Client{HTTP: srv.Client(), Mirror: srv.URL + "/mirror", AllowInsecureTestURLs: true}
	if _, err := mcl.DownloadAndVerify(context.Background(), rel, mirrorDir, nil); err != nil {
		t.Fatalf("mirrored DownloadAndVerify err=%v", err)
	}
	if mirrorHits < 2 {
		t.Fatalf("expected mirror to serve sums+asset, got %d hits", mirrorHits)
	}

	// Mirror validation rejects non-HTTPS outside tests.
	if _, err := ApplyMirrorURL("https://github.com/a/b", "http://mirror.example.com/", false); err == nil {
		t.Fatal("expected http mirror rejection outside tests")
	}
	if err := ValidateDownloadURLWithMirror("https://mirror.example.com/github.com/a/b", "https://mirror.example.com/", false); err != nil {
		t.Fatalf("expected configured https mirror host to pass: %v", err)
	}
	if err := ValidateDownloadURLWithMirror("https://evil.example.com/a/b", "https://mirror.example.com/", false); err == nil {
		t.Fatal("expected unrelated host rejection even with mirror configured")
	}
}

func TestManagerTwoStageDownloadReadyAndApply(t *testing.T) {
	payload := []byte("two-stage-beta-binary")
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/WangsYi/gotta-term/releases":
			_ = json.NewEncoder(w).Encode([]ghRelease{{
				TagName:    "v0.2.0-beta.2",
				Prerelease: true,
				Body:       "Two-stage beta",
				Assets: []ghAsset{
					{Name: "SHA256SUMS.txt", BrowserDownloadURL: srv.URL + "/sums"},
					{Name: "gotta.exe", Size: int64(len(payload)), BrowserDownloadURL: srv.URL + "/gotta.exe"},
				},
			}})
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
	restarted := make(chan bool, 1)

	m := NewManager(ManagerConfig{
		Client: &Client{
			Repo:                  "WangsYi/gotta-term",
			APIBase:               srv.URL,
			WebBase:               srv.URL,
			HTTP:                  srv.Client(),
			AllowInsecureTestURLs: true,
		},
		CurrentVersion: func() string { return "0.2.0-beta.1" },
		ExePath:        func() (string, error) { return fakeExe, nil },
		DetectMode:     func(string) InstallMode { return ModePortable },
		Apply: func(mode InstallMode, exePath, downloadedPath, workDir, version string) (bool, error) {
			return true, nil
		},
	})
	m.SetOnBeforeRestart(func(portable bool) { restarted <- portable })

	waitFor := func(cond func(Snapshot) bool) Snapshot {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			s := m.Snapshot()
			if cond(s) {
				return s
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for state, got %+v", m.Snapshot())
		return Snapshot{}
	}

	m.Check(true)
	waitFor(func(s Snapshot) bool { return s.Status == StatusAvailable && s.Channel == ChannelBeta })

	// Download() stops cleanly in StatusReady without invoking restart.
	m.Download()
	s := waitFor(func(s Snapshot) bool { return s.Status == StatusReady })
	if s.StagedPath == "" {
		t.Fatal("expected StagedPath populated in StatusReady")
	}
	select {
	case <-restarted:
		t.Fatal("Download() must not restart automatically")
	case <-time.After(150 * time.Millisecond):
	}

	// ApplyReady() triggers apply and restart.
	m.ApplyReady()
	select {
	case portable := <-restarted:
		if !portable {
			t.Fatal("expected portable relaunch")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for ApplyReady restart")
	}
}
