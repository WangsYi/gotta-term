package lsp

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestInstallerHelperProcess is a subprocess entrypoint invoked by command
// installer tests via os.Args[0] -test.run=^TestInstallerHelperProcess$.
func TestInstallerHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_LSP_INSTALLER_HELPER") != "1" {
		return
	}
	args := os.Args
	sep := -1
	for i, a := range args {
		if a == "--" {
			sep = i
			break
		}
	}
	if sep < 0 || sep+1 >= len(args) {
		os.Exit(2)
	}
	mode := args[sep+1]
	rest := args[sep+2:]

	switch mode {
	case "stream-and-create":
		// Args: <targetBinaryPath> <lineCount>
		if len(rest) < 2 {
			os.Exit(2)
		}
		target := rest[0]
		var n int
		_, _ = fmt.Sscanf(rest[1], "%d", &n)
		for i := 1; i <= n; i++ {
			if i%2 == 0 {
				fmt.Fprintf(os.Stderr, "stderr-line-%03d\n", i)
			} else {
				fmt.Fprintf(os.Stdout, "stdout-line-%03d\n", i)
			}
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if err := os.WriteFile(target, []byte("installed-binary"), 0o755); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)

	case "sleep":
		// Prints a marker line immediately, then blocks until cancelled.
		fmt.Fprintln(os.Stdout, "helper-started")
		_ = os.Stdout.Sync()
		time.Sleep(30 * time.Second)
		os.Exit(0)

	case "fail":
		fmt.Fprintln(os.Stderr, "simulated installer failure")
		os.Exit(1)

	default:
		os.Exit(2)
	}
}

// isolateToolEnv clears user/system tool environment variables and points them
// at isolated temp directories so strategy selection and detection tests are
// 100% deterministic regardless of tools installed on the host machine.
func isolateToolEnv(t *testing.T, pathDirs ...string) (cfgDir, managedBin string) {
	t.Helper()
	fakeHome := t.TempDir()
	cfgDir = filepath.Join(fakeHome, "config")
	mustMkdirAll(t, cfgDir)
	managedBin = filepath.Join(cfgDir, "lsp-bin")

	t.Setenv("GOTTA_CONFIG_DIR", cfgDir)
	t.Setenv("USERPROFILE", fakeHome)
	t.Setenv("HOME", fakeHome)
	t.Setenv("APPDATA", filepath.Join(fakeHome, "AppData", "Roaming"))
	t.Setenv("LOCALAPPDATA", filepath.Join(fakeHome, "AppData", "Local"))
	t.Setenv("GOPATH", filepath.Join(fakeHome, "gopath"))
	t.Setenv("GOBIN", "")
	t.Setenv("CARGO_HOME", "")
	t.Setenv("VIRTUAL_ENV", "")
	t.Setenv("CONDA_PREFIX", "")
	t.Setenv("PATH", strings.Join(pathDirs, string(os.PathListSeparator)))
	return cfgDir, managedBin
}

func exeName(base string) string {
	if runtime.GOOS == "windows" {
		return base + ".exe"
	}
	return base
}

func writeDummyTool(t *testing.T, dir, base string) string {
	t.Helper()
	mustMkdirAll(t, dir)
	full := filepath.Join(dir, exeName(base))
	if err := os.WriteFile(full, []byte("stub-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	return full
}

// writeScriptTool writes a tiny cross-platform executable script (.cmd on
// Windows, #!/bin/sh on Unix) that prints stdoutLines and exits with exitCode.
func writeScriptTool(t *testing.T, dir, base string, exitCode int, stdoutLines ...string) string {
	t.Helper()
	mustMkdirAll(t, dir)
	if runtime.GOOS == "windows" {
		full := filepath.Join(dir, base+".cmd")
		var b strings.Builder
		b.WriteString("@echo off\r\n")
		for _, line := range stdoutLines {
			b.WriteString("echo " + line + "\r\n")
		}
		fmt.Fprintf(&b, "exit /b %d\r\n", exitCode)
		if err := os.WriteFile(full, []byte(b.String()), 0o755); err != nil {
			t.Fatal(err)
		}
		return full
	}
	full := filepath.Join(dir, base)
	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	for _, line := range stdoutLines {
		b.WriteString("printf '%s\\n' '" + strings.ReplaceAll(line, "'", "'\\''") + "'\n")
	}
	fmt.Fprintf(&b, "exit %d\n", exitCode)
	if err := os.WriteFile(full, []byte(b.String()), 0o755); err != nil {
		t.Fatal(err)
	}
	return full
}

func makeZipBytes(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		hdr := &zip.FileHeader{
			Name:   name,
			Method: zip.Deflate,
		}
		hdr.SetMode(0o755)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeTarGzBytes(t *testing.T, files map[string][]byte, symlinks map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gzw)
	for name, content := range files {
		hdr := &tar.Header{
			Name:     name,
			Mode:     0o755,
			Size:     int64(len(content)),
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	for name, target := range symlinks {
		hdr := &tar.Header{
			Name:     name,
			Mode:     0o777,
			Typeflag: tar.TypeSymlink,
			Linkname: target,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gzw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeGzBytes(t *testing.T, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	if _, err := gzw.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := gzw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type redirectTransport struct {
	target *url.URL
	base   http.RoundTripper
}

func (rt *redirectTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.URL.Scheme = rt.target.Scheme
	clone.URL.Host = rt.target.Host
	return rt.base.RoundTrip(clone)
}

// ---------------------------------------------------------------------------
// 1. ManagedBinDir & Rustup Shim False-Positive Fix
// ---------------------------------------------------------------------------

func TestManagedBinDirAndStandardToolDirs(t *testing.T) {
	cfgDir, wantBin := isolateToolEnv(t)

	gotBin, err := ManagedBinDir()
	if err != nil {
		t.Fatalf("ManagedBinDir: %v", err)
	}
	if NormalizePath(gotBin) != NormalizePath(wantBin) {
		t.Fatalf("ManagedBinDir = %q, want %q (cfgDir=%q)", gotBin, wantBin, cfgDir)
	}

	rustSub := filepath.Join(wantBin, "rust")
	csharpSub := filepath.Join(wantBin, "csharp")
	mustMkdirAll(t, rustSub)
	mustMkdirAll(t, csharpSub)

	toolDirs := StandardToolDirs()
	hasDir := func(target string) bool {
		want := NormalizePath(target)
		for _, d := range toolDirs {
			if NormalizePath(d) == want {
				return true
			}
		}
		return false
	}
	for _, d := range []string{wantBin, rustSub, csharpSub} {
		if !hasDir(d) {
			t.Errorf("StandardToolDirs() missing %q; got %v", d, toolDirs)
		}
	}
}

func TestRustAnalyzer_VerifyHookRejectsBrokenShimAndFallsBack(t *testing.T) {
	cargoBin := filepath.Join(t.TempDir(), ".cargo", "bin")
	_, managedBin := isolateToolEnv(t, cargoBin)
	// Also keep system cmd.exe/sh reachable for running our test script tool.
	if runtime.GOOS == "windows" {
		sysRoot := os.Getenv("SystemRoot")
		if sysRoot == "" {
			sysRoot = `C:\Windows`
		}
		t.Setenv("PATH", cargoBin+string(os.PathListSeparator)+filepath.Join(sysRoot, "System32"))
	} else {
		t.Setenv("PATH", cargoBin+string(os.PathListSeparator)+"/bin"+string(os.PathListSeparator)+"/usr/bin")
	}

	// Put a broken rustup proxy shim in .cargo/bin alongside a rustup that exits 1.
	writeDummyTool(t, cargoBin, "rust-analyzer")
	writeScriptTool(t, cargoBin, "rustup", 1, "error: component rust-analyzer not installed")

	spec := RustServerSpec()

	// Case 1: Only broken shim exists -> must report Found=false!
	det := DetectServer(spec)
	if det.Found {
		t.Fatalf("expected broken rustup shim to be rejected, but DetectServer found %q", det.Command)
	}

	// Case 2: Place a real rust-analyzer inside ManagedBinDir/rust -> must skip
	// broken shim on PATH and resolve lsp-bin/rust/rust-analyzer!
	managedRust := writeDummyTool(t, filepath.Join(managedBin, "rust"), "rust-analyzer")
	det2 := DetectServer(spec)
	if !det2.Found {
		t.Fatal("expected DetectServer to fall back to ManagedBinDir/rust/rust-analyzer")
	}
	if NormalizePath(det2.Command) != NormalizePath(managedRust) {
		t.Fatalf("resolved command = %q, want %q", det2.Command, managedRust)
	}

	// Case 3: When rustup reports rust-analyzer IS installed (exit 0), .cargo/bin
	// shim is accepted!
	writeScriptTool(t, cargoBin, "rustup", 0, "/toolchains/stable/bin/rust-analyzer")
	det3 := DetectServer(spec)
	if !det3.Found {
		t.Fatal("expected DetectServer to accept valid rustup rust-analyzer")
	}
	wantShim := filepath.Join(cargoBin, exeName("rust-analyzer"))
	if NormalizePath(det3.Command) != NormalizePath(wantShim) {
		t.Fatalf("resolved command = %q, want %q", det3.Command, wantShim)
	}
}

// ---------------------------------------------------------------------------
// 2. Strategy Selection Priority
// ---------------------------------------------------------------------------

func TestSelectInstallStrategy_Priority(t *testing.T) {
	ctx := context.Background()

	// --- Python: uv > python (pip) > python3 (pip3) > npm ---
	t.Run("Python priority uv > pip > npm", func(t *testing.T) {
		binDir := t.TempDir()
		isolateToolEnv(t, binDir)
		pySpec := PythonServerSpec()

		// None available.
		if strat, ok := SelectInstallStrategy(ctx, pySpec); ok {
			t.Fatalf("expected no Python strategy when no tools exist, got %+v", strat)
		}

		// Only npm -> npm-pyright.
		writeDummyTool(t, binDir, "npm")
		strat, ok := SelectInstallStrategy(ctx, pySpec)
		if !ok || strat.ID != "npm-pyright" {
			t.Fatalf("expected npm-pyright, got %+v (ok=%v)", strat, ok)
		}

		// Add python3 -> pip3-basedpyright beats npm.
		writeDummyTool(t, binDir, "python3")
		strat, ok = SelectInstallStrategy(ctx, pySpec)
		if !ok || strat.ID != "pip3-basedpyright" {
			t.Fatalf("expected pip3-basedpyright, got %+v (ok=%v)", strat, ok)
		}

		// Add python -> pip-basedpyright beats python3 & npm.
		writeDummyTool(t, binDir, "python")
		strat, ok = SelectInstallStrategy(ctx, pySpec)
		if !ok || strat.ID != "pip-basedpyright" {
			t.Fatalf("expected pip-basedpyright, got %+v (ok=%v)", strat, ok)
		}

		// Add uv -> uv-basedpyright beats pip & npm.
		writeDummyTool(t, binDir, "uv")
		strat, ok = SelectInstallStrategy(ctx, pySpec)
		if !ok || strat.ID != "uv-basedpyright" {
			t.Fatalf("expected uv-basedpyright, got %+v (ok=%v)", strat, ok)
		}
	})

	// --- C#: dotnet with SDK > standalone OmniSharp archive ---
	t.Run("CSharp priority dotnet SDK > OmniSharp archive", func(t *testing.T) {
		binDir := t.TempDir()
		isolateToolEnv(t, binDir)
		if runtime.GOOS == "windows" {
			sysRoot := os.Getenv("SystemRoot")
			if sysRoot == "" {
				sysRoot = `C:\Windows`
			}
			t.Setenv("PATH", binDir+string(os.PathListSeparator)+filepath.Join(sysRoot, "System32"))
		} else {
			t.Setenv("PATH", binDir+string(os.PathListSeparator)+"/bin"+string(os.PathListSeparator)+"/usr/bin")
		}
		csSpec := CSharpServerSpec()

		// No dotnet -> standalone OmniSharp archive fallback.
		strat, ok := SelectInstallStrategy(ctx, csSpec)
		if !ok || strat.ID != "github-omnisharp" || strat.Kind != InstallKindArchive {
			t.Fatalf("expected github-omnisharp fallback without dotnet, got %+v (ok=%v)", strat, ok)
		}

		// dotnet present but `dotnet --list-sdks` outputs no SDKs -> still OmniSharp!
		writeScriptTool(t, binDir, "dotnet", 0)
		strat, ok = SelectInstallStrategy(ctx, csSpec)
		if !ok || strat.ID != "github-omnisharp" {
			t.Fatalf("expected github-omnisharp when dotnet has 0 SDKs, got %+v (ok=%v)", strat, ok)
		}

		// dotnet present WITH an installed SDK -> dotnet-csharp-ls!
		writeScriptTool(t, binDir, "dotnet", 0, "8.0.404 [C:\\Program Files\\dotnet\\sdk]")
		strat, ok = SelectInstallStrategy(ctx, csSpec)
		if !ok || strat.ID != "dotnet-csharp-ls" || strat.Kind != InstallKindCommand {
			t.Fatalf("expected dotnet-csharp-ls when dotnet SDK installed, got %+v (ok=%v)", strat, ok)
		}
	})

	// --- Rust: rustup > GitHub release archive ---
	t.Run("Rust priority rustup > GitHub release archive", func(t *testing.T) {
		binDir := t.TempDir()
		isolateToolEnv(t, binDir)
		rsSpec := RustServerSpec()

		// No rustup -> github-rust-analyzer archive fallback.
		strat, ok := SelectInstallStrategy(ctx, rsSpec)
		if !ok || strat.ID != "github-rust-analyzer" || strat.Kind != InstallKindArchive {
			t.Fatalf("expected github-rust-analyzer fallback without rustup, got %+v (ok=%v)", strat, ok)
		}

		// Add rustup -> rustup-rust-analyzer takes priority.
		writeDummyTool(t, binDir, "rustup")
		strat, ok = SelectInstallStrategy(ctx, rsSpec)
		if !ok || strat.ID != "rustup-rust-analyzer" || strat.Kind != InstallKindCommand {
			t.Fatalf("expected rustup-rust-analyzer when rustup exists, got %+v (ok=%v)", strat, ok)
		}
	})

	// --- Go: go tool required ---
	t.Run("Go requires go binary", func(t *testing.T) {
		binDir := t.TempDir()
		isolateToolEnv(t, binDir)
		goSpec := GoServerSpec()

		if strat, ok := SelectInstallStrategy(ctx, goSpec); ok {
			t.Fatalf("expected no Go strategy without go binary, got %+v", strat)
		}
		writeDummyTool(t, binDir, "go")
		strat, ok := SelectInstallStrategy(ctx, goSpec)
		if !ok || strat.ID != "go-install" {
			t.Fatalf("expected go-install, got %+v (ok=%v)", strat, ok)
		}
	})
}

// ---------------------------------------------------------------------------
// 3. Offline Archive Download & Extraction (.zip, .tar.gz, .gz) + Zip-Slip Guard
// ---------------------------------------------------------------------------

func TestArchiveInstall_ZipTarGzGzAndZipSlipGuard(t *testing.T) {
	_, _ = isolateToolEnv(t)

	zipBinName := exeName("zip-lsp")
	tarBinName := exeName("targz-lsp")
	gzBinName := exeName("gz-lsp")

	zipPayload := makeZipBytes(t, map[string][]byte{
		zipBinName:       []byte("zip-binary-payload-" + strings.Repeat("A", 8192)),
		"support/lib.so": []byte("helper-lib"),
	})
	tarGzPayload := makeTarGzBytes(t, map[string][]byte{
		"bin/" + tarBinName: []byte("targz-binary-payload-" + strings.Repeat("B", 8192)),
		"README.txt":        []byte("hello"),
	}, nil)
	gzPayload := makeGzBytes(t, []byte("gz-binary-payload-"+strings.Repeat("C", 8192)))

	evilZipPayload := makeZipBytes(t, map[string][]byte{
		"../escaped.txt": []byte("pwned"),
	})
	evilTarGzPayload := makeTarGzBytes(t, map[string][]byte{
		"sub/../../escaped-tar.txt": []byte("pwned"),
	}, nil)
	evilTarSymlinkPayload := makeTarGzBytes(t, map[string][]byte{
		"ok.txt": []byte("ok"),
	}, map[string]string{
		"badlink": "../../../outside",
	})

	var gotUserAgent atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUserAgent.Store(r.Header.Get("User-Agent"))
		switch r.URL.Path {
		case "/good.zip":
			w.Header().Set("Content-Length", fmt.Sprint(len(zipPayload)))
			_, _ = w.Write(zipPayload)
		case "/good.tar.gz":
			w.Header().Set("Content-Length", fmt.Sprint(len(tarGzPayload)))
			_, _ = w.Write(tarGzPayload)
		case "/good.gz":
			w.Header().Set("Content-Length", fmt.Sprint(len(gzPayload)))
			_, _ = w.Write(gzPayload)
		case "/evil.zip":
			_, _ = w.Write(evilZipPayload)
		case "/evil.tar.gz":
			_, _ = w.Write(evilTarGzPayload)
		case "/evil-symlink.tar.gz":
			_, _ = w.Write(evilTarSymlinkPayload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	managedDir := t.TempDir()
	reg := NewRegistry()
	reg.Register(ServerSpec{
		ID:       "ziplang",
		Name:     "ZipLang",
		Commands: []CommandCandidate{{Command: "zip-lsp"}},
		Installers: []InstallStrategy{{
			ID:    "zip-dl",
			Label: "Download zip-lsp",
			Kind:  InstallKindArchive,
			ResolveArchive: func(_ context.Context, _, _ string) (ArchiveDownload, error) {
				return ArchiveDownload{
					URL:        srv.URL + "/good.zip",
					Format:     "zip",
					BinaryName: zipBinName,
				}, nil
			},
		}},
	})
	reg.Register(ServerSpec{
		ID:       "targzlang",
		Name:     "TarGzLang",
		Commands: []CommandCandidate{{Command: "targz-lsp"}},
		Installers: []InstallStrategy{{
			ID:    "targz-dl",
			Label: "Download targz-lsp",
			Kind:  InstallKindArchive,
			ResolveArchive: func(_ context.Context, _, _ string) (ArchiveDownload, error) {
				return ArchiveDownload{
					URL:           srv.URL + "/good.tar.gz",
					Format:        "tar.gz",
					BinaryRelPath: "bin/" + tarBinName,
					BinaryName:    tarBinName,
				}, nil
			},
		}},
	})
	reg.Register(ServerSpec{
		ID:       "gzlang",
		Name:     "GzLang",
		Commands: []CommandCandidate{{Command: "gz-lsp"}},
		Installers: []InstallStrategy{{
			ID:    "gz-dl",
			Label: "Download gz-lsp",
			Kind:  InstallKindArchive,
			ResolveArchive: func(_ context.Context, _, _ string) (ArchiveDownload, error) {
				return ArchiveDownload{
					URL:        srv.URL + "/good.gz",
					Format:     "gz",
					BinaryName: gzBinName,
				}, nil
			},
		}},
	})
	reg.Register(ServerSpec{
		ID:       "evilzip",
		Name:     "EvilZip",
		Commands: []CommandCandidate{{Command: "evil"}},
		Installers: []InstallStrategy{{
			ID:    "evil-zip",
			Label: "Evil Zip",
			Kind:  InstallKindArchive,
			ResolveArchive: func(_ context.Context, _, _ string) (ArchiveDownload, error) {
				return ArchiveDownload{URL: srv.URL + "/evil.zip", Format: "zip", BinaryName: "evil"}, nil
			},
		}},
	})
	reg.Register(ServerSpec{
		ID:       "eviltar",
		Name:     "EvilTar",
		Commands: []CommandCandidate{{Command: "evil"}},
		Installers: []InstallStrategy{{
			ID:    "evil-tar",
			Label: "Evil Tar",
			Kind:  InstallKindArchive,
			ResolveArchive: func(_ context.Context, _, _ string) (ArchiveDownload, error) {
				return ArchiveDownload{URL: srv.URL + "/evil.tar.gz", Format: "tar.gz", BinaryName: "evil"}, nil
			},
		}},
	})
	reg.Register(ServerSpec{
		ID:       "evilsymlink",
		Name:     "EvilSymlink",
		Commands: []CommandCandidate{{Command: "evil"}},
		Installers: []InstallStrategy{{
			ID:    "evil-symlink",
			Label: "Evil Symlink",
			Kind:  InstallKindArchive,
			ResolveArchive: func(_ context.Context, _, _ string) (ArchiveDownload, error) {
				return ArchiveDownload{URL: srv.URL + "/evil-symlink.tar.gz", Format: "tar.gz", BinaryName: "evil"}, nil
			},
		}},
	})

	mgr := NewManager(ManagerOptions{
		Registry:      reg,
		ManagedBinDir: managedDir,
		HTTPClient:    srv.Client(),
	})
	defer mgr.StopAll(context.Background())

	ctx := context.Background()

	// 1. .zip install + progress percentages + DetectServer verification.
	var sawPercent bool
	prog, err := mgr.InstallServer(ctx, "ziplang", func(p InstallProgress) {
		if p.Percent >= 0 && p.Percent <= 100 {
			sawPercent = true
		}
	})
	if err != nil {
		t.Fatalf("InstallServer(ziplang): %v", err)
	}
	if prog.State != InstallDone || prog.Percent != 100 {
		t.Fatalf("ziplang progress = %+v, want InstallDone/100", prog)
	}
	wantZipPath := filepath.Join(managedDir, "ziplang", zipBinName)
	if NormalizePath(prog.ResolvedPath) != NormalizePath(wantZipPath) {
		t.Fatalf("ziplang ResolvedPath = %q, want %q", prog.ResolvedPath, wantZipPath)
	}
	if !sawPercent {
		t.Error("expected archive install to emit download percentage")
	}
	if ua, _ := gotUserAgent.Load().(string); ua != installUserAgent {
		t.Errorf("User-Agent = %q, want %q", ua, installUserAgent)
	}
	// Verify sibling support file preserved alongside binary.
	if _, err := os.Stat(filepath.Join(managedDir, "ziplang", "support", "lib.so")); err != nil {
		t.Errorf("expected sibling file in zip to be extracted: %v", err)
	}

	// 2. .tar.gz install (nested BinaryRelPath promoted to root BinaryName).
	progTar, err := mgr.InstallServer(ctx, "targzlang", nil)
	if err != nil {
		t.Fatalf("InstallServer(targzlang): %v", err)
	}
	wantTarPath := filepath.Join(managedDir, "targzlang", tarBinName)
	if progTar.State != InstallDone || NormalizePath(progTar.ResolvedPath) != NormalizePath(wantTarPath) {
		t.Fatalf("targzlang progress = %+v, want ResolvedPath=%q", progTar, wantTarPath)
	}

	// 3. .gz single-binary decompression.
	progGz, err := mgr.InstallServer(ctx, "gzlang", nil)
	if err != nil {
		t.Fatalf("InstallServer(gzlang): %v", err)
	}
	wantGzPath := filepath.Join(managedDir, "gzlang", gzBinName)
	if progGz.State != InstallDone || NormalizePath(progGz.ResolvedPath) != NormalizePath(wantGzPath) {
		t.Fatalf("gzlang progress = %+v, want ResolvedPath=%q", progGz, wantGzPath)
	}
	if data, err := os.ReadFile(wantGzPath); err != nil || !strings.HasPrefix(string(data), "gz-binary-payload-") {
		t.Fatalf("decompressed gz binary mismatch: err=%v len=%d", err, len(data))
	}

	// 4. Zip-slip guards on .zip, .tar.gz, and tar symlinks must reject!
	for _, id := range []string{"evilzip", "eviltar", "evilsymlink"} {
		badProg, err := mgr.InstallServer(ctx, id, nil)
		if err == nil {
			t.Fatalf("expected zip-slip error for %s, got nil (prog=%+v)", id, badProg)
		}
		if badProg.State != InstallError {
			t.Errorf("%s state = %v, want InstallError", id, badProg.State)
		}
	}
	for _, escaped := range []string{
		filepath.Join(managedDir, "escaped.txt"),
		filepath.Join(managedDir, "escaped-tar.txt"),
	} {
		if _, err := os.Stat(escaped); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("zip-slip guard failed: escaped file exists at %s", escaped)
		}
	}
}

func TestBuiltInArchiveStrategies_OmniSharpAndRustAnalyzerOffline(t *testing.T) {
	isolateToolEnv(t)

	omniSpec, ok := omnisharpAssetSpec(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Skipf("platform %s/%s not supported by built-in OmniSharp spec", runtime.GOOS, runtime.GOARCH)
	}
	raSpec, ok := rustAnalyzerAssetSpec(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Skipf("platform %s/%s not supported by built-in rust-analyzer spec", runtime.GOOS, runtime.GOARCH)
	}

	var omniArchive []byte
	if omniSpec.format == "zip" {
		omniArchive = makeZipBytes(t, map[string][]byte{
			omniSpec.binaryName: []byte("omnisharp-binary"),
			"OmniSharp.dll":     []byte("roslyn-dll"),
		})
	} else {
		omniArchive = makeTarGzBytes(t, map[string][]byte{
			omniSpec.binaryName: []byte("omnisharp-binary"),
			"OmniSharp.dll":     []byte("roslyn-dll"),
		}, nil)
	}

	var raArchive []byte
	if raSpec.format == "zip" {
		raArchive = makeZipBytes(t, map[string][]byte{
			raSpec.binaryName: []byte("rust-analyzer-binary"),
		})
	} else {
		raArchive = makeGzBytes(t, []byte("rust-analyzer-binary"))
	}

	var apiUA atomic.Value
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/OmniSharp/omnisharp-roslyn/releases/latest":
			apiUA.Store(r.Header.Get("User-Agent"))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v1.39.13",
				"assets": []map[string]any{
					{
						"name":                 omniSpec.assetName,
						"browser_download_url": srvURL + "/download/" + omniSpec.assetName,
					},
				},
			})
		case "/download/" + omniSpec.assetName:
			w.Header().Set("Content-Length", fmt.Sprint(len(omniArchive)))
			_, _ = w.Write(omniArchive)
		case "/rust-lang/rust-analyzer/releases/latest/download/" + raSpec.assetName:
			w.Header().Set("Content-Length", fmt.Sprint(len(raArchive)))
			_, _ = w.Write(raArchive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	parsedSrv, _ := url.Parse(srv.URL)
	offlineClient := &http.Client{
		Transport: &redirectTransport{
			target: parsedSrv,
			base:   srv.Client().Transport,
		},
	}

	managedDir := t.TempDir()
	mgr := NewManager(ManagerOptions{
		Registry:      DefaultRegistry(),
		ManagedBinDir: managedDir,
		HTTPClient:    offlineClient,
	})
	defer mgr.StopAll(context.Background())

	// AvailableServers should advertise standalone install methods before install.
	before := mgr.AvailableServers()
	byID := make(map[string]DetectedServer, len(before))
	for _, d := range before {
		byID[d.Spec.ID] = d
	}
	if byID["csharp"].Found || !byID["csharp"].CanInstall || !strings.Contains(byID["csharp"].InstallMethod, "OmniSharp") {
		t.Fatalf("unexpected csharp pre-install detection: %+v", byID["csharp"])
	}
	if byID["rust"].Found || !byID["rust"].CanInstall || !strings.Contains(byID["rust"].InstallMethod, "rust-analyzer") {
		t.Fatalf("unexpected rust pre-install detection: %+v", byID["rust"])
	}

	// Install C# (standalone OmniSharp) offline.
	csProg, err := mgr.InstallServer(context.Background(), "csharp", nil)
	if err != nil {
		t.Fatalf("InstallServer(csharp): %v", err)
	}
	wantOmni := filepath.Join(managedDir, "csharp", omniSpec.binaryName)
	if csProg.State != InstallDone || NormalizePath(csProg.ResolvedPath) != NormalizePath(wantOmni) {
		t.Fatalf("csharp install progress = %+v, want ResolvedPath=%q", csProg, wantOmni)
	}
	if ua, _ := apiUA.Load().(string); ua != installUserAgent {
		t.Errorf("GitHub API User-Agent = %q, want %q", ua, installUserAgent)
	}

	// Install Rust (GitHub release archive) offline.
	rsProg, err := mgr.InstallServer(context.Background(), "rust", nil)
	if err != nil {
		t.Fatalf("InstallServer(rust): %v", err)
	}
	wantRA := filepath.Join(managedDir, "rust", raSpec.binaryName)
	if rsProg.State != InstallDone || NormalizePath(rsProg.ResolvedPath) != NormalizePath(wantRA) {
		t.Fatalf("rust install progress = %+v, want ResolvedPath=%q", rsProg, wantRA)
	}

	// AvailableServers now reports both Found=true and InstallProgress=InstallDone!
	after := mgr.AvailableServers()
	for _, d := range after {
		if d.Spec.ID == "csharp" {
			if !d.Found || NormalizePath(d.Command) != NormalizePath(wantOmni) || len(d.Args) != 1 || d.Args[0] != "-lsp" {
				t.Errorf("post-install csharp DetectedServer = %+v", d)
			}
			if d.InstallProgress == nil || d.InstallProgress.State != InstallDone {
				t.Errorf("post-install csharp InstallProgress = %+v", d.InstallProgress)
			}
		}
		if d.Spec.ID == "rust" {
			if !d.Found || NormalizePath(d.Command) != NormalizePath(wantRA) {
				t.Errorf("post-install rust DetectedServer = %+v", d)
			}
		}
	}
}

// ---------------------------------------------------------------------------
// 4. Command Installer: Streaming, Rolling Log Cap, Duplicate Guard, Cancellation
// ---------------------------------------------------------------------------

func TestCommandInstall_StreamingLogCapDuplicateAndCancel(t *testing.T) {
	isolateToolEnv(t)
	t.Setenv("GO_WANT_LSP_INSTALLER_HELPER", "1")

	managedDir := t.TempDir()
	targetBin := filepath.Join(managedDir, "cmdlang", exeName("cmd-lsp"))

	reg := NewRegistry()
	reg.Register(ServerSpec{
		ID:       "cmdlang",
		Name:     "CmdLang",
		Commands: []CommandCandidate{{Command: "cmd-lsp"}},
		Installers: []InstallStrategy{{
			ID:      "helper-stream",
			Label:   "Helper Stream Installer",
			Kind:    InstallKindCommand,
			Command: os.Args[0],
			Args:    []string{"-test.run=^TestInstallerHelperProcess$", "--", "stream-and-create", targetBin, "110"},
			Check:   func(context.Context) bool { return true },
		}},
	})
	reg.Register(ServerSpec{
		ID:       "slowlang",
		Name:     "SlowLang",
		Commands: []CommandCandidate{{Command: "slow-lsp"}},
		Installers: []InstallStrategy{{
			ID:      "helper-sleep",
			Label:   "Slow Command Installer",
			Kind:    InstallKindCommand,
			Command: os.Args[0],
			Args:    []string{"-test.run=^TestInstallerHelperProcess$", "--", "sleep"},
			Check:   func(context.Context) bool { return true },
		}},
	})

	mgr := NewManager(ManagerOptions{
		Registry:      reg,
		ManagedBinDir: managedDir,
	})
	defer mgr.StopAll(context.Background())

	var subHits atomic.Int32
	unsub := mgr.Subscribe(func() { subHits.Add(1) })
	defer unsub()

	// 1. Streaming stdout/stderr + rolling 80-line log cap.
	var sawStdout, sawStderr bool
	prog, err := mgr.InstallServer(context.Background(), "cmdlang", func(p InstallProgress) {
		if strings.HasPrefix(p.LogLine, "stdout-line-") {
			sawStdout = true
		}
		if strings.HasPrefix(p.LogLine, "stderr-line-") {
			sawStderr = true
		}
	})
	if err != nil {
		t.Fatalf("InstallServer(cmdlang): %v", err)
	}
	if prog.State != InstallDone || NormalizePath(prog.ResolvedPath) != NormalizePath(targetBin) {
		t.Fatalf("cmdlang progress = %+v", prog)
	}
	if !sawStdout || !sawStderr {
		t.Errorf("expected both stdout (%v) and stderr (%v) lines to stream", sawStdout, sawStderr)
	}
	if len(prog.Logs) > maxInstallLogLines {
		t.Errorf("rolling log cap exceeded: got %d lines, max %d", len(prog.Logs), maxInstallLogLines)
	}
	if len(prog.Logs) != maxInstallLogLines {
		t.Errorf("expected exactly %d rolling log lines after 110+ emitted lines, got %d", maxInstallLogLines, len(prog.Logs))
	}
	if subHits.Load() == 0 {
		t.Error("expected Manager subscribers to be notified during install")
	}

	// Verify InstallStatus & AllInstallStatuses snapshots.
	st := mgr.InstallStatus("cmdlang")
	if st.State != InstallDone || NormalizePath(st.ResolvedPath) != NormalizePath(targetBin) {
		t.Fatalf("InstallStatus(cmdlang) = %+v", st)
	}
	if idle := mgr.InstallStatus("never-installed"); idle.State != InstallIdle {
		t.Fatalf("InstallStatus(never-installed) = %+v, want InstallIdle", idle)
	}
	all := mgr.AllInstallStatuses()
	if len(all) != 1 || all["cmdlang"].State != InstallDone {
		t.Fatalf("AllInstallStatuses = %+v", all)
	}

	// 2. Duplicate-install protection + CancelInstall.
	startedCh := make(chan struct{})
	var startOnce sync.Once
	doneCh := make(chan struct {
		prog InstallProgress
		err  error
	}, 1)

	go func() {
		p, e := mgr.InstallServer(context.Background(), "slowlang", func(up InstallProgress) {
			if strings.Contains(up.LogLine, "helper-started") {
				startOnce.Do(func() { close(startedCh) })
			}
		})
		doneCh <- struct {
			prog InstallProgress
			err  error
		}{p, e}
	}()

	select {
	case <-startedCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for slow installer subprocess to start")
	}

	// Second concurrent install for the same serverID must be rejected cleanly!
	dupProg, dupErr := mgr.InstallServer(context.Background(), "slowlang", nil)
	if !errors.Is(dupErr, ErrInstallInProgress) {
		t.Fatalf("expected ErrInstallInProgress on duplicate install, got err=%v prog=%+v", dupErr, dupProg)
	}
	if dupProg.State != InstallRunning {
		t.Fatalf("duplicate call returned state %v, want InstallRunning", dupProg.State)
	}

	// CancelInstall must terminate the active install promptly.
	mgr.CancelInstall("slowlang")

	select {
	case res := <-doneCh:
		if res.err == nil {
			t.Fatalf("expected cancellation error, got nil (prog=%+v)", res.prog)
		}
		if res.prog.State != InstallError {
			t.Errorf("cancelled state = %v, want InstallError", res.prog.State)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for CancelInstall to terminate installer")
	}
}

// ---------------------------------------------------------------------------
// 5. lsp.toml Custom install_cmd One-Click Installer
// ---------------------------------------------------------------------------

func TestUserConfigTOML_CustomInstallCmd(t *testing.T) {
	cfgDir, managedBin := isolateToolEnv(t)
	t.Setenv("GO_WANT_LSP_INSTALLER_HELPER", "1")

	targetZLS := filepath.Join(managedBin, "zig", exeName("zls"))
	installCmd := fmt.Sprintf(`"%s" -test.run=^TestInstallerHelperProcess$ -- stream-and-create "%s" 4`, os.Args[0], targetZLS)

	tomlDoc := fmt.Sprintf(`
[servers.zig]
name = "Zig (zls)"
language_ids = ["zig"]
extensions = [".zig"]
root_markers = ["build.zig"]
command = "zls"
args = ["--stdio"]
install_cmd = '%s'
`, installCmd)

	mustWriteFile(t, filepath.Join(cfgDir, ConfigFileName), tomlDoc)

	reg, err := DefaultRegistryWithUserConfig()
	if err != nil {
		t.Fatalf("DefaultRegistryWithUserConfig: %v", err)
	}

	zigSpec, ok := reg.Get("zig")
	if !ok {
		t.Fatal("expected custom zig server in registry")
	}
	if len(zigSpec.Installers) != 1 || zigSpec.Installers[0].Kind != InstallKindCommand {
		t.Fatalf("expected 1 command installer from install_cmd, got %+v", zigSpec.Installers)
	}
	if zigSpec.InstallHint == "" {
		t.Error("expected InstallHint to default to install_cmd when omitted")
	}

	mgr := NewManager(ManagerOptions{Registry: reg})
	defer mgr.StopAll(context.Background())

	// AvailableServers reports zig as missing & installable.
	var foundZig bool
	for _, d := range mgr.AvailableServers() {
		if d.Spec.ID == "zig" {
			foundZig = true
			if d.Found || !d.CanInstall || d.InstallMethod == "" {
				t.Fatalf("pre-install zig DetectedServer = %+v", d)
			}
		}
	}
	if !foundZig {
		t.Fatal("zig missing from AvailableServers")
	}

	// Execute one-click install from lsp.toml install_cmd!
	prog, err := mgr.InstallServer(context.Background(), "zig", nil)
	if err != nil {
		t.Fatalf("InstallServer(zig): %v", err)
	}
	if prog.State != InstallDone || NormalizePath(prog.ResolvedPath) != NormalizePath(targetZLS) {
		t.Fatalf("zig InstallServer result = %+v, want ResolvedPath=%q", prog, targetZLS)
	}

	// Verify splitCommandLine preserves Windows backslashes and shell operator detection.
	parts := splitCommandLine(`"C:\Program Files\tool\inst.exe" --out C:\tmp\bin 'arg with spaces'`)
	if len(parts) != 4 || parts[0] != `C:\Program Files\tool\inst.exe` || parts[2] != `C:\tmp\bin` || parts[3] != "arg with spaces" {
		t.Fatalf("splitCommandLine unexpected result: %#v", parts)
	}
	shellStrat, ok := customCommandInstallStrategy("demo", "echo step1 && echo step2")
	if !ok || shellStrat.Kind != InstallKindCommand {
		t.Fatalf("expected shell install strategy, got %+v (ok=%v)", shellStrat, ok)
	}
	if runtime.GOOS == "windows" && shellStrat.Command != "cmd" {
		t.Errorf("expected cmd wrapper on Windows for &&, got %q", shellStrat.Command)
	}
	if runtime.GOOS != "windows" && shellStrat.Command != "sh" {
		t.Errorf("expected sh wrapper on Unix for &&, got %q", shellStrat.Command)
	}
}

// ---------------------------------------------------------------------------
// 6. Post-Install Auto-Verification & Automatic Workspace Restart / Doc Reopen
// ---------------------------------------------------------------------------

func TestManager_InstallServerAutoRestartsAndReopensTrackedDocs(t *testing.T) {
	isolateToolEnv(t)

	omniSpec, ok := omnisharpAssetSpec(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Skipf("platform %s/%s not supported", runtime.GOOS, runtime.GOARCH)
	}

	var archive []byte
	if omniSpec.format == "zip" {
		archive = makeZipBytes(t, map[string][]byte{
			omniSpec.binaryName: []byte("omnisharp-binary"),
		})
	} else {
		archive = makeTarGzBytes(t, map[string][]byte{
			omniSpec.binaryName: []byte("omnisharp-binary"),
		}, nil)
	}

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/OmniSharp/omnisharp-roslyn/releases/latest":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v1.39.13",
				"assets": []map[string]any{
					{
						"name":                 omniSpec.assetName,
						"browser_download_url": srvURL + "/download/" + omniSpec.assetName,
					},
				},
			})
		case "/download/" + omniSpec.assetName:
			w.Header().Set("Content-Length", fmt.Sprint(len(archive)))
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	parsedSrv, _ := url.Parse(srv.URL)
	offlineClient := &http.Client{
		Transport: &redirectTransport{
			target: parsedSrv,
			base:   srv.Client().Transport,
		},
	}

	// Create two C# workspaces with open documents before installation.
	ws1 := t.TempDir()
	ws2 := t.TempDir()
	mustWriteFile(t, filepath.Join(ws1, "App1.sln"), "")
	mustWriteFile(t, filepath.Join(ws2, "App2.sln"), "")
	cs1 := filepath.Join(ws1, "Program.cs")
	cs2 := filepath.Join(ws2, "Helper.cs")
	cs1Text := "class App1 { static void Main() {} }\n"
	cs2Text := "class App2 { public int X => 42; }\n"
	mustWriteFile(t, cs1, cs1Text)
	mustWriteFile(t, cs2, cs2Text)

	var (
		mu          sync.Mutex
		launched    []LaunchConfig
		mockServers []*mockLSPServer
	)

	managedDir := t.TempDir()
	mgr := NewManager(ManagerOptions{
		Registry:      DefaultRegistry(),
		ManagedBinDir: managedDir,
		HTTPClient:    offlineClient,
		TransportFactory: TransportFactoryFunc(func(ctx context.Context, cfg LaunchConfig) (Transport, error) {
			cEnd, sEnd := NewPipePair()
			ms := newMockLSPServer(sEnd, SyncIncremental)
			mu.Lock()
			launched = append(launched, cfg)
			mockServers = append(mockServers, ms)
			mu.Unlock()
			return NewStreamTransport(cEnd, nil), nil
		}),
	})
	defer func() {
		_ = mgr.StopAll(context.Background())
		mu.Lock()
		for _, ms := range mockServers {
			ms.Close()
		}
		mu.Unlock()
	}()

	ctx := context.Background()

	// Step 1: Open documents while C# server is missing -> ServerMissingError & StateMissing!
	for _, tc := range []struct {
		file, text string
	}{
		{cs1, cs1Text},
		{cs2, cs2Text},
	} {
		_, err := mgr.OpenDocument(ctx, tc.file, tc.text, 1)
		var missErr *ServerMissingError
		if !errors.As(err, &missErr) {
			t.Fatalf("OpenDocument(%s) expected *ServerMissingError, got %v", tc.file, err)
		}
	}
	preStatuses := mgr.Statuses()
	if len(preStatuses) != 2 {
		t.Fatalf("expected 2 missing workspace entries, got %+v", preStatuses)
	}
	for _, st := range preStatuses {
		if st.State != StateMissing {
			t.Fatalf("pre-install status = %+v, want StateMissing", st)
		}
	}

	// Step 2: Run one-click InstallServer("csharp")!
	// It downloads OmniSharp, extracts it, verifies detection, clears StateMissing,
	// starts BOTH open C# workspaces, and re-opens Program.cs & Helper.cs!
	prog, err := mgr.InstallServer(ctx, "csharp", nil)
	if err != nil {
		t.Fatalf("InstallServer(csharp): %v", err)
	}
	wantOmni := filepath.Join(managedDir, "csharp", omniSpec.binaryName)
	if prog.State != InstallDone || NormalizePath(prog.ResolvedPath) != NormalizePath(wantOmni) {
		t.Fatalf("InstallServer result = %+v, want ResolvedPath=%q", prog, wantOmni)
	}

	// Step 3: Verify BOTH workspaces are now StateReady using the installed binary.
	postStatuses := mgr.Statuses()
	if len(postStatuses) != 2 {
		t.Fatalf("post-install Statuses len = %d, want 2", len(postStatuses))
	}
	for _, st := range postStatuses {
		if st.State != StateReady {
			t.Errorf("post-install status %s (%s) = %v, want StateReady", st.ServerID, st.RootPath, st.State)
		}
	}

	mu.Lock()
	launchCopy := append([]LaunchConfig(nil), launched...)
	srvsCopy := append([]*mockLSPServer(nil), mockServers...)
	mu.Unlock()

	if len(launchCopy) != 2 {
		t.Fatalf("expected 2 auto-started LSP servers across 2 workspaces, got %d", len(launchCopy))
	}
	for _, cfg := range launchCopy {
		if NormalizePath(cfg.Command) != NormalizePath(wantOmni) {
			t.Errorf("launched command = %q, want %q", cfg.Command, wantOmni)
		}
		if len(cfg.Args) != 3 || cfg.Args[0] != "-lsp" || cfg.Args[1] != "-s" || !strings.HasSuffix(strings.ToLower(cfg.Args[2]), ".sln") {
			t.Errorf("launched args = %v, want [-lsp -s *.sln]", cfg.Args)
		}
	}

	// Step 4: Verify tracked documents were automatically re-opened on the freshly
	// started clients!
	c1, ok1 := mgr.ClientForFile(cs1)
	c2, ok2 := mgr.ClientForFile(cs2)
	if !ok1 || !ok2 || c1 == nil || c2 == nil {
		t.Fatalf("expected active clients for both files after install: ok1=%v ok2=%v", ok1, ok2)
	}
	// Sync barrier via Hover on both clients to ensure didOpen notifications are processed.
	if _, err := c1.Hover(ctx, PathToURI(cs1), Position{0, 6}); err != nil {
		t.Fatalf("Hover on ws1 after install: %v", err)
	}
	if _, err := c2.Hover(ctx, PathToURI(cs2), Position{0, 6}); err != nil {
		t.Fatalf("Hover on ws2 after install: %v", err)
	}

	got1 := srvsCopy[0].docText(PathToURI(cs1))
	if got1 == "" {
		got1 = srvsCopy[1].docText(PathToURI(cs1))
	}
	got2 := srvsCopy[0].docText(PathToURI(cs2))
	if got2 == "" {
		got2 = srvsCopy[1].docText(PathToURI(cs2))
	}
	if got1 != cs1Text {
		t.Errorf("reopened ws1 doc text = %q, want %q", got1, cs1Text)
	}
	if got2 != cs2Text {
		t.Errorf("reopened ws2 doc text = %q, want %q", got2, cs2Text)
	}

	// Step 5: Direct RestartServersByID restarts both workspaces cleanly.
	if err := mgr.RestartServersByID(ctx, "csharp"); err != nil {
		t.Fatalf("RestartServersByID: %v", err)
	}
	mu.Lock()
	totalLaunches := len(launched)
	mu.Unlock()
	if totalLaunches != 4 {
		t.Fatalf("expected 4 total launches after RestartServersByID, got %d", totalLaunches)
	}
}
