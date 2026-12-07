package hc

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

func buildTestZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func buildTestTarGz(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	for name, data := range files {
		if err := tw.WriteHeader(&tar.Header{
			Name:     name,
			Mode:     0o755,
			Size:     int64(len(data)),
			Typeflag: tar.TypeReg,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func TestResolveWithModes(t *testing.T) {
	managedDir := t.TempDir()
	t.Setenv("GOTTA_HC_DIR", managedDir)
	managedBin := filepath.Join(managedDir, binName())
	if err := os.WriteFile(managedBin, []byte("managed-hc"), 0o755); err != nil {
		t.Fatal(err)
	}

	customDir := t.TempDir()
	customBin := filepath.Join(customDir, binName())
	if err := os.WriteFile(customBin, []byte("custom-hc"), 0o755); err != nil {
		t.Fatal(err)
	}

	explicitBin := filepath.Join(t.TempDir(), binName())
	if err := os.WriteFile(explicitBin, []byte("explicit-hc"), 0o755); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()

	// Quoted custom path (Explorer "Copy as path") resolves cleanly.
	r, err := ResolveWith(ctx, "", Config{Mode: ModeCustom, CustomPath: `"` + customBin + `"`})
	if err != nil {
		t.Fatalf("custom mode resolve failed: %v", err)
	}
	if r.Source != SourceCustom || r.Bin != customBin {
		t.Fatalf("custom resolve = %+v, want Bin=%q Source=%q", r, customBin, SourceCustom)
	}

	// Directory rejected as custom path.
	if _, err := ResolveWith(ctx, "", Config{Mode: ModeCustom, CustomPath: customDir}); err == nil {
		t.Fatal("directory resolved as custom hc binary")
	}

	// Empty / missing custom path fails cleanly.
	if _, err := ResolveWith(ctx, "", Config{Mode: ModeCustom, CustomPath: ""}); !errors.Is(err, ErrCustomPathEmpty) {
		t.Fatalf("empty custom err = %v, want ErrCustomPathEmpty", err)
	}
	if _, err := ResolveWith(ctx, "", Config{Mode: ModeCustom, CustomPath: filepath.Join(customDir, "missing")}); err == nil {
		t.Fatal("missing custom path resolved anyway")
	}

	// ModeManaged picks ManagedBin when present.
	r, err = ResolveWith(ctx, "", Config{Mode: ModeManaged})
	if err != nil {
		t.Fatalf("managed mode resolve failed: %v", err)
	}
	if r.Source != SourceManaged || r.Bin != managedBin {
		t.Fatalf("managed resolve = %+v, want Bin=%q Source=%q", r, managedBin, SourceManaged)
	}

	// Explicit connection bin always wins even under ModeCustom/ModeSystem.
	r, err = ResolveWith(ctx, explicitBin, Config{Mode: ModeCustom, CustomPath: customBin})
	if err != nil {
		t.Fatalf("explicit override resolve failed: %v", err)
	}
	if r.Source != SourceExplicit || r.Bin != explicitBin {
		t.Fatalf("explicit resolve = %+v", r)
	}

	// ModeSystem with empty PATH fails with ErrNotInPath.
	t.Setenv("PATH", t.TempDir())
	if _, err := ResolveWith(ctx, "", Config{Mode: ModeSystem}); !errors.Is(err, ErrNotInPath) {
		t.Fatalf("system mode on empty PATH err = %v, want ErrNotInPath", err)
	}
	// ModeSystem with an hc in PATH resolves SourcePath.
	sysDir := t.TempDir()
	sysBin := filepath.Join(sysDir, binName())
	if err := os.WriteFile(sysBin, []byte("sys-hc"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", sysDir)
	r, err = ResolveWith(ctx, "", Config{Mode: ModeSystem})
	if err != nil {
		t.Fatalf("system mode resolve failed: %v", err)
	}
	if r.Source != SourcePath || r.Bin != sysBin {
		t.Fatalf("system resolve = %+v, want Bin=%q Source=%q", r, sysBin, SourcePath)
	}
}

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"0.1.22", "0.1.17", 1},
		{"v0.1.22", "0.1.22", 0},
		{"0.1.9", "0.1.10", -1},
		{"0.2.0-rc.1", "0.2.0", -1},
		{"1.0.0", "0.99.99", 1},
	}
	for _, tc := range cases {
		if got := CompareVersions(tc.a, tc.b); got != tc.want {
			t.Errorf("CompareVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestDownloadAndInstallZipAndTarGz(t *testing.T) {
	wantExe := []byte("herdr-core-binary-v0.1.22")
	zipBytes := buildTestZip(t, map[string][]byte{
		"../../evil/" + binName(): wantExe, // verify basename-only safe extraction
		"LICENSE":                 []byte("Apache-2.0"),
	})
	tgzBytes := buildTestTarGz(t, map[string][]byte{
		"nested/bin/" + binName(): wantExe,
		"THIRD-PARTY-NOTICES":     []byte("Notices"),
	})

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/hc.zip":
			_, _ = w.Write(zipBytes)
		case "/hc.tar.gz":
			_, _ = w.Write(tgzBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cl := &ReleaseClient{HTTP: srv.Client(), AllowInsecureTestURLs: true}
	ctx := context.Background()

	// Valid ZIP extraction + SHA-256 verification.
	zipDest := t.TempDir()
	zipManifest := &ReleaseManifest{
		Version: "0.1.22",
		Targets: map[string]ReleaseTarget{
			"win": {URL: srv.URL + "/hc.zip", SHA256: sha256Hex(zipBytes)},
		},
	}
	gotPath, err := cl.DownloadAndInstall(ctx, zipManifest, "win", zipDest, nil, nil)
	if err != nil {
		t.Fatalf("zip DownloadAndInstall failed: %v", err)
	}
	gotData, err := os.ReadFile(gotPath)
	if err != nil || !bytes.Equal(gotData, wantExe) {
		t.Fatalf("installed zip binary mismatch: err=%v len=%d", err, len(gotData))
	}
	if _, err := os.Stat(filepath.Join(zipDest, "LICENSE")); err != nil {
		t.Fatalf("LICENSE notice not extracted: %v", err)
	}

	// Mismatched SHA-256 must fail before touching existing files.
	badManifest := &ReleaseManifest{
		Version: "0.1.22",
		Targets: map[string]ReleaseTarget{
			"win": {URL: srv.URL + "/hc.zip", SHA256: "0000000000000000000000000000000000000000000000000000000000000000"},
		},
	}
	if _, err := cl.DownloadAndInstall(ctx, badManifest, "win", t.TempDir(), nil, nil); err == nil {
		t.Fatal("expected checksum mismatch error, got nil")
	}

	// Valid tar.gz extraction + SHA-256 verification.
	tgzDest := t.TempDir()
	tgzManifest := &ReleaseManifest{
		Version: "0.1.22",
		Targets: map[string]ReleaseTarget{
			"unix": {URL: srv.URL + "/hc.tar.gz", SHA256: sha256Hex(tgzBytes)},
		},
	}
	gotTgzPath, err := cl.DownloadAndInstall(ctx, tgzManifest, "unix", tgzDest, nil, nil)
	if err != nil {
		t.Fatalf("tar.gz DownloadAndInstall failed: %v", err)
	}
	gotTgzData, err := os.ReadFile(gotTgzPath)
	if err != nil || !bytes.Equal(gotTgzData, wantExe) {
		t.Fatalf("installed tar.gz binary mismatch: err=%v len=%d", err, len(gotTgzData))
	}
}

func TestReplaceBinaryOverExistingAndCleanupLeftovers(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GOTTA_HC_DIR", dir)

	dst := filepath.Join(dir, binName())
	if err := os.WriteFile(dst, []byte("old-version"), 0o755); err != nil {
		t.Fatal(err)
	}
	staged := filepath.Join(dir, ".stage-new")
	if err := os.WriteFile(staged, []byte("new-version"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := replaceBinary(dst, staged); err != nil {
		t.Fatalf("replaceBinary failed: %v", err)
	}
	got, err := os.ReadFile(dst)
	if err != nil || string(got) != "new-version" {
		t.Fatalf("replaced binary = %q (err=%v), want new-version", string(got), err)
	}

	stale := filepath.Join(dir, "."+binName()+".old-99999-123")
	if err := os.WriteFile(stale, []byte("leftover"), 0o644); err != nil {
		t.Fatal(err)
	}
	CleanupManagedLeftovers()
	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale backup %q still exists after CleanupManagedLeftovers", stale)
	}
}

func TestCoreManagerCheckAndInstallFlow(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GOTTA_HC_DIR", dir)
	prevCfg := CurrentConfig()
	t.Cleanup(func() { SetConfig(prevCfg) })
	SetConfig(Config{Mode: ModeAuto})

	payload := []byte("fake-hc-0.1.22")
	zipBytes := buildTestZip(t, map[string][]byte{binName(): payload})
	targetKey := HostTargetKey(runtime.GOOS, runtime.GOARCH)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest.json":
			_ = json.NewEncoder(w).Encode(ReleaseManifest{
				Version: "0.1.22",
				Notes:   "Release notes 0.1.22",
				Targets: map[string]ReleaseTarget{
					targetKey: {URL: srv.URL + "/hc.zip", SHA256: sha256Hex(zipBytes)},
				},
			})
		case "/hc.zip":
			_, _ = w.Write(zipBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	mgr := NewCoreManager(CoreManagerConfig{
		Client: &ReleaseClient{
			ManifestURL:           srv.URL + "/latest.json",
			HTTP:                  srv.Client(),
			AllowInsecureTestURLs: true,
		},
		DestDir: func() string { return dir },
	})
	var installedCalled atomic.Bool
	mgr.SetOnInstalled(func(binPath, version string) {
		installedCalled.Store(true)
		SetConfig(Config{Mode: ModeManaged})
	})

	mgr.CheckLatest()
	waitCoreStatus(t, mgr, CoreStatusAvailable)

	mgr.DownloadAndInstall()
	waitCoreStatus(t, mgr, CoreStatusInstalled)

	if !installedCalled.Load() {
		t.Fatal("onInstalled callback was not invoked")
	}
	if got, err := os.ReadFile(filepath.Join(dir, binName())); err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("installed payload mismatch: err=%v", err)
	}
	if CurrentConfig().Mode != ModeManaged {
		t.Fatalf("Mode = %q, want managed after install", CurrentConfig().Mode)
	}
}

func waitCoreStatus(t *testing.T, mgr *CoreManager, want CoreStatus) ManagerSnapshot {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		s := mgr.Snapshot()
		if s.Status == want {
			return s
		}
		if s.Status == CoreStatusError && want != CoreStatusError {
			t.Fatalf("unexpected error status: %s", s.Err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	s := mgr.Snapshot()
	t.Fatalf("timed out waiting for status %q (got %q, err=%q)", want, s.Status, s.Err)
	return s
}

func TestDownloadAndInstallZipExtractsConPTYAndRejectsTraversal(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows zip layout test")
	}
	makeZip := func(ver string) []byte {
		return buildTestZip(t, map[string][]byte{
			"herdr-core.exe":             []byte("hc-" + ver),
			"conpty/conpty.dll":          []byte("conpty-dll-" + ver),
			"conpty/x64/OpenConsole.exe": []byte("openconsole-" + ver),
			"conpty/../../escape.dll":    []byte("evil"),
			"LICENSE":                    []byte("Apache-2.0"),
		})
	}
	z1 := makeZip("0.1.23")
	z2 := makeZip("0.1.24")
	var currentZip []byte = z1

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(currentZip)
	}))
	defer srv.Close()

	cl := &ReleaseClient{HTTP: srv.Client(), AllowInsecureTestURLs: true}
	parent := t.TempDir()
	destDir := filepath.Join(parent, "hc-managed")
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		t.Fatal(err)
	}

	install := func(ver string, z []byte) {
		t.Helper()
		currentZip = z
		manifest := &ReleaseManifest{
			Version: ver,
			Targets: map[string]ReleaseTarget{
				"windows-x86_64": {URL: srv.URL + "/hc.zip", SHA256: sha256Hex(z)},
			},
		}
		gotBin, err := cl.DownloadAndInstall(context.Background(), manifest, "windows-x86_64", destDir, nil, nil)
		if err != nil {
			t.Fatalf("DownloadAndInstall(%s): %v", ver, err)
		}
		checks := map[string]string{
			gotBin: "hc-" + ver,
			filepath.Join(destDir, "conpty", "conpty.dll"):          "conpty-dll-" + ver,
			filepath.Join(destDir, "conpty", "x64", "OpenConsole.exe"): "openconsole-" + ver,
			filepath.Join(destDir, "LICENSE"):                        "Apache-2.0",
		}
		for p, want := range checks {
			b, err := os.ReadFile(p)
			if err != nil || string(b) != want {
				t.Fatalf("%s = %q (err=%v), want %q", p, string(b), err, want)
			}
		}
	}

	install("0.1.23", z1)
	if _, err := os.Stat(filepath.Join(parent, "escape.dll")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("traversal entry escape.dll was written outside destDir: err=%v", err)
	}
	install("0.1.24", z2)
}
