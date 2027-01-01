package lsp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestDefaultRegistry_BuiltInSpecs(t *testing.T) {
	reg := DefaultRegistry()

	cases := []struct {
		file   string
		wantID string
		langID string
	}{
		{"E:\\repo\\Program.cs", "csharp", "csharp"},
		{"E:\\repo\\build.cake", "csharp", "csharp"},
		{"E:\\repo\\script.csx", "csharp", "csharp"},
		{"E:\\repo\\app.py", "python", "python"},
		{"E:\\repo\\types.pyi", "python", "python"},
		{"E:\\repo\\main.go", "go", "go"},
		{"E:\\repo\\go.mod", "go", "gomod"},
		{"E:\\repo\\go.work", "go", "gowork"},
		{"E:\\repo\\src\\lib.rs", "rust", "rust"},
	}

	for _, tc := range cases {
		spec, ok := reg.MatchFile(tc.file)
		if !ok {
			t.Fatalf("MatchFile(%q) returned false", tc.file)
		}
		if spec.ID != tc.wantID {
			t.Errorf("MatchFile(%q).ID = %q, want %q", tc.file, spec.ID, tc.wantID)
		}
		if gotLang := reg.LanguageID(tc.file); gotLang != tc.langID {
			t.Errorf("LanguageID(%q) = %q, want %q", tc.file, gotLang, tc.langID)
		}
		if spec.InstallHint == "" {
			t.Errorf("spec %q has empty InstallHint", spec.ID)
		}
	}

	// Verify rich Go gopls inlay hint defaults.
	goSpec, _ := reg.Get("go")
	goplsCfg, _ := goSpec.Settings["gopls"].(map[string]any)
	hints, _ := goplsCfg["hints"].(map[string]any)
	for _, k := range []string{
		"assignVariableTypes", "compositeLiteralFields", "constantValues",
		"functionTypeParameters", "parameterNames", "rangeVariableTypes",
	} {
		if hints[k] != true {
			t.Errorf("gopls hint %q = %v, want true", k, hints[k])
		}
	}
	if goplsCfg["staticcheck"] != true || goplsCfg["completeUnimported"] != true {
		t.Errorf("gopls defaults missing staticcheck/completeUnimported: %+v", goplsCfg)
	}
}

func TestRootDetection_GoCSharpRustPython(t *testing.T) {
	reg := DefaultRegistry()

	// 1. Go: go.work takes precedence over inner go.mod.
	goRoot := t.TempDir()
	goSub := filepath.Join(goRoot, "svc", "cmd")
	mustMkdirAll(t, goSub)
	mustWriteFile(t, filepath.Join(goRoot, "go.work"), "go 1.24\nuse ./svc\n")
	mustWriteFile(t, filepath.Join(goRoot, "svc", "go.mod"), "module example.com/svc\n")
	goFile := filepath.Join(goSub, "main.go")
	mustWriteFile(t, goFile, "package main\n")

	goSpec, _ := reg.Get("go")
	if got := reg.FindRoot(goSpec, goFile); NormalizePath(got) != NormalizePath(goRoot) {
		t.Errorf("Go workspace root = %q, want %q", got, goRoot)
	}

	// 2. C#: .sln / .slnx takes precedence over nested .csproj.
	csRoot := t.TempDir()
	csApp := filepath.Join(csRoot, "src", "App")
	mustMkdirAll(t, csApp)
	mustWriteFile(t, filepath.Join(csRoot, "Suite.slnx"), "<Solution/>")
	mustWriteFile(t, filepath.Join(csApp, "App.csproj"), "<Project/>")
	csFile := filepath.Join(csApp, "Program.cs")
	mustWriteFile(t, csFile, "class Program {}")

	csSpec, _ := reg.Get("csharp")
	if got := reg.FindRoot(csSpec, csFile); NormalizePath(got) != NormalizePath(csRoot) {
		t.Errorf("C# solution root = %q, want %q", got, csRoot)
	}
	sln, _ := FindCSharpTargets(csRoot)
	if filepath.Base(sln) != "Suite.slnx" {
		t.Errorf("FindCSharpTargets solution = %q, want Suite.slnx", sln)
	}

	// 3. Rust: outer workspace Cargo.toml wins over member crate Cargo.toml.
	rsRoot := t.TempDir()
	rsCrate := filepath.Join(rsRoot, "crates", "core", "src")
	mustMkdirAll(t, rsCrate)
	mustWriteFile(t, filepath.Join(rsRoot, "Cargo.toml"), "[workspace]\nmembers = [\"crates/*\"]\n")
	mustWriteFile(t, filepath.Join(rsRoot, "crates", "core", "Cargo.toml"), "# [workspace]\n[package]\nname = \"core\"\n")
	rsFile := filepath.Join(rsCrate, "lib.rs")
	mustWriteFile(t, rsFile, "pub fn hi() {}")

	rsSpec, _ := reg.Get("rust")
	if got := reg.FindRoot(rsSpec, rsFile); NormalizePath(got) != NormalizePath(rsRoot) {
		t.Errorf("Rust workspace root = %q, want %q", got, rsRoot)
	}

	// 4. Python: pyproject.toml in subproject wins over outer .git, plus .venv auto-detection!
	pyRepo := t.TempDir()
	mustMkdirAll(t, filepath.Join(pyRepo, ".git"))
	pyProj := filepath.Join(pyRepo, "backend")
	pySrc := filepath.Join(pyProj, "app")
	mustMkdirAll(t, pySrc)
	mustWriteFile(t, filepath.Join(pyProj, "pyproject.toml"), "[project]\nname = \"backend\"\n")
	pyFile := filepath.Join(pySrc, "main.py")
	mustWriteFile(t, pyFile, "print('hi')\n")

	var venvPython string
	if runtime.GOOS == "windows" {
		venvPython = filepath.Join(pyProj, ".venv", "Scripts", "python.exe")
	} else {
		venvPython = filepath.Join(pyProj, ".venv", "bin", "python")
	}
	mustMkdirAll(t, filepath.Dir(venvPython))
	mustWriteFile(t, venvPython, "stub")

	pySpec, _ := reg.Get("python")
	if got := reg.FindRoot(pySpec, pyFile); NormalizePath(got) != NormalizePath(pyProj) {
		t.Errorf("Python root = %q, want %q", got, pyProj)
	}
	adj := pySpec.PrepareLaunch(pyProj, pySpec.Commands[0], LaunchAdjustment{
		Command:  pySpec.Commands[0],
		Settings: cloneMapAny(pySpec.Settings),
	})
	pyCfg, _ := adj.Settings["python"].(map[string]any)
	if NormalizePath(pyCfg["pythonPath"].(string)) != NormalizePath(venvPython) {
		t.Errorf("python.pythonPath = %v, want %q", pyCfg["pythonPath"], venvPython)
	}
}

func TestCSharpRoslynPostInit_SolutionAndProjectOpen(t *testing.T) {
	// Test Roslyn LS solution/open notification over mock LSP server.
	csRoot := t.TempDir()
	slnPath := filepath.Join(csRoot, "MyApp.sln")
	mustWriteFile(t, slnPath, "Microsoft Visual Studio Solution File")

	spec := CSharpServerSpec()
	roslynCand := CommandCandidate{
		Command: "Microsoft.CodeAnalysis.LanguageServer",
		Args:    []string{"--stdio", "--logLevel=Information"},
	}
	adj := spec.PrepareLaunch(csRoot, roslynCand, LaunchAdjustment{
		Command:     roslynCand,
		InitOptions: cloneMapAny(spec.InitOptions),
	})
	if adj.PostInit == nil {
		t.Fatal("expected Roslyn PostInit hook")
	}

	clientEnd, serverEnd := NewPipePair()
	server := newMockLSPServer(serverEnd, SyncIncremental)
	defer server.Close()

	client := NewClient(ClientOptions{
		ServerID:    "csharp",
		RootPath:    csRoot,
		InitOptions: adj.InitOptions,
		PostInit:    adj.PostInit,
		TransportFactory: TransportFactoryFunc(func(ctx context.Context, cfg LaunchConfig) (Transport, error) {
			return NewStreamTransport(clientEnd, nil), nil
		}),
	})
	if err := client.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer client.Shutdown(context.Background())

	// Sync barrier via Hover.
	_, _ = client.Hover(context.Background(), PathToURI(filepath.Join(csRoot, "Program.cs")), Position{0, 0})

	server.mu.Lock()
	notifs := server.customNotifs["solution/open"]
	server.mu.Unlock()
	if len(notifs) != 1 {
		t.Fatalf("expected 1 solution/open notification, got %d", len(notifs))
	}
	var payload map[string]string
	_ = json.Unmarshal(notifs[0], &payload)
	if payload["solution"] != PathToURI(slnPath) {
		t.Errorf("solution/open URI = %q, want %q", payload["solution"], PathToURI(slnPath))
	}

	// Test project/open when only .csproj exists (no .sln).
	csProjRoot := t.TempDir()
	csproj := filepath.Join(csProjRoot, "Solo.csproj")
	mustWriteFile(t, csproj, "<Project/>")
	adj2 := spec.PrepareLaunch(csProjRoot, roslynCand, LaunchAdjustment{Command: roslynCand})

	clientEnd2, serverEnd2 := NewPipePair()
	server2 := newMockLSPServer(serverEnd2, SyncIncremental)
	defer server2.Close()

	client2 := NewClient(ClientOptions{
		ServerID: "csharp",
		RootPath: csProjRoot,
		PostInit: adj2.PostInit,
		TransportFactory: TransportFactoryFunc(func(ctx context.Context, cfg LaunchConfig) (Transport, error) {
			return NewStreamTransport(clientEnd2, nil), nil
		}),
	})
	if err := client2.Start(context.Background()); err != nil {
		t.Fatalf("Start2: %v", err)
	}
	defer client2.Shutdown(context.Background())

	// Sync barrier.
	_, _ = client2.Hover(context.Background(), PathToURI(filepath.Join(csProjRoot, "Program.cs")), Position{0, 0})

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		server2.mu.Lock()
		n := len(server2.customNotifs["project/open"])
		server2.mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	server2.mu.Lock()
	pNotifs := server2.customNotifs["project/open"]
	server2.mu.Unlock()
	if len(pNotifs) != 1 {
		t.Fatalf("expected 1 project/open notification, got %d", len(pNotifs))
	}
}

func TestDetectServer(t *testing.T) {
	binDir := t.TempDir()
	binName := "fake-lsp-probe-tool"
	fileName := binName
	if runtime.GOOS == "windows" {
		fileName += ".exe"
	}
	full := filepath.Join(binDir, fileName)
	if err := os.WriteFile(full, []byte("stub"), 0o755); err != nil {
		t.Fatal(err)
	}

	spec := ServerSpec{
		ID: "fake",
		Commands: []CommandCandidate{
			{Command: "definitely-nonexistent-lsp-xyz-999"},
			{Command: binName, Args: []string{"--stdio"}},
		},
		InstallHint: "install fake-lsp",
	}

	det := DetectServer(spec, binDir)
	if !det.Found {
		t.Fatal("expected DetectServer to find binary in extraDirs")
	}
	if NormalizePath(det.Command) != NormalizePath(full) {
		t.Errorf("resolved command = %q, want %q", det.Command, full)
	}
	if len(det.Args) != 1 || det.Args[0] != "--stdio" {
		t.Errorf("args = %v, want [--stdio]", det.Args)
	}

	missing := DetectServer(ServerSpec{
		ID:          "missing",
		Commands:    []CommandCandidate{{Command: "definitely-nonexistent-lsp-xyz-999"}},
		InstallHint: "brew install missing",
	})
	if missing.Found || missing.InstallHint != "brew install missing" {
		t.Errorf("missing detection = %+v", missing)
	}
}

func TestParseCSharpLSHelp(t *testing.T) {
	modern := `USAGE: csharp-ls [--help] [--version] [<subcommand> [<options>]]
SUBCOMMANDS:
    server    run the language server
    diagnose  load the solution in the current directory and report problems
`
	if got := parseCSharpLSHelp(modern); got != csharpLSStyleSubcommand {
		t.Fatalf("modern help = %v, want csharpLSStyleSubcommand", got)
	}
	legacy := `Usage: csharp-ls [options]
Options:
  -s, --solution <path>  Specify .sln file to load
`
	if got := parseCSharpLSHelp(legacy); got != csharpLSStyleRootFlags {
		t.Fatalf("legacy help = %v, want csharpLSStyleRootFlags", got)
	}
	if got := parseCSharpLSHelp("custom wrapper banner"); got != csharpLSStyleUnknown {
		t.Fatalf("unknown help = %v, want csharpLSStyleUnknown", got)
	}
}

func TestCSharpPrepareLaunch_CSharpLSAndOmniSharpAndNestedSlnx(t *testing.T) {
	origProbe := probeCSharpLSCLIFunc
	t.Cleanup(func() { probeCSharpLSCLIFunc = origProbe })

	root := t.TempDir()
	nestedDir := filepath.Join(root, "tools")
	if err := os.MkdirAll(nestedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	rootSln := filepath.Join(root, "Main.sln")
	nestedSlnx := filepath.Join(nestedDir, "Tool.slnx")
	csproj := filepath.Join(nestedDir, "Tool.csproj")
	mustWriteFile(t, rootSln, "")
	mustWriteFile(t, nestedSlnx, "<Solution/>")
	mustWriteFile(t, csproj, "<Project/>")

	sols, projs := DiscoverCSharpTargets(root)
	if len(sols) != 2 || len(projs) != 1 {
		t.Fatalf("DiscoverCSharpTargets = sols:%v projs:%v, want 2 sols and 1 proj", sols, projs)
	}

	spec := CSharpServerSpec()
	assertSolutionCfg := func(t *testing.T, adj LaunchAdjustment, want string) {
		t.Helper()
		for name, m := range map[string]map[string]any{"InitOptions": adj.InitOptions, "Settings": adj.Settings} {
			cs, ok := m["csharp"].(map[string]any)
			if !ok || cs["solution"] != want || cs["solutionPathOverride"] != want {
				t.Fatalf("%s[csharp] = %v, want solution/solutionPathOverride=%q", name, m["csharp"], want)
			}
		}
	}

	// 1. Modern csharp-ls (subcommand style): server --stdio -s tools/Tool.slnx.
	probeCSharpLSCLIFunc = func(string) csharpLSCLIStyle { return csharpLSStyleSubcommand }
	adjSub := spec.PrepareLaunch(root, CommandCandidate{Command: "csharp-ls"}, LaunchAdjustment{
		Command:         CommandCandidate{Command: "csharp-ls"},
		WorkspaceTarget: nestedSlnx,
	})
	wantSub := []string{"server", "--stdio", "-s", "tools/Tool.slnx"}
	if !slicesEqual(adjSub.Command.Args, wantSub) {
		t.Fatalf("subcommand csharp-ls args = %v, want %v", adjSub.Command.Args, wantSub)
	}
	if adjSub.WorkspaceTarget != nestedSlnx {
		t.Fatalf("WorkspaceTarget = %q, want %q", adjSub.WorkspaceTarget, nestedSlnx)
	}
	assertSolutionCfg(t, adjSub, "tools/Tool.slnx")

	// 2. Legacy csharp-ls (root flags style): -s tools/Tool.slnx.
	probeCSharpLSCLIFunc = func(string) csharpLSCLIStyle { return csharpLSStyleRootFlags }
	adjLegacy := spec.PrepareLaunch(root, CommandCandidate{Command: "csharp-ls"}, LaunchAdjustment{
		Command:         CommandCandidate{Command: "csharp-ls"},
		WorkspaceTarget: nestedSlnx,
	})
	wantLegacy := []string{"-s", "tools/Tool.slnx"}
	if !slicesEqual(adjLegacy.Command.Args, wantLegacy) {
		t.Fatalf("legacy csharp-ls args = %v, want %v", adjLegacy.Command.Args, wantLegacy)
	}
	assertSolutionCfg(t, adjLegacy, "tools/Tool.slnx")

	// 3. Unknown CLI style: no extra CLI args, relies safely on InitOptions + Settings.
	probeCSharpLSCLIFunc = func(string) csharpLSCLIStyle { return csharpLSStyleUnknown }
	adjUnk := spec.PrepareLaunch(root, CommandCandidate{Command: "csharp-ls"}, LaunchAdjustment{
		Command:         CommandCandidate{Command: "csharp-ls"},
		WorkspaceTarget: nestedSlnx,
	})
	if len(adjUnk.Command.Args) != 0 {
		t.Fatalf("unknown csharp-ls args = %v, want []", adjUnk.Command.Args)
	}
	assertSolutionCfg(t, adjUnk, "tools/Tool.slnx")

	// csharp-ls with explicit .csproj sets Dir instead of -s.
	adjProj := spec.PrepareLaunch(root, CommandCandidate{Command: "csharp-ls"}, LaunchAdjustment{
		Command:         CommandCandidate{Command: "csharp-ls"},
		WorkspaceTarget: csproj,
	})
	if len(adjProj.Command.Args) != 0 {
		t.Fatalf("csharp-ls csproj should not pass -s, got %v", adjProj.Command.Args)
	}
	if NormalizePath(adjProj.Dir) != NormalizePath(nestedDir) {
		t.Fatalf("csharp-ls csproj Dir = %q, want %q", adjProj.Dir, nestedDir)
	}

	// OmniSharp with explicit .slnx passes -s <path>.
	adjOmni := spec.PrepareLaunch(root, CommandCandidate{Command: "OmniSharp", Args: []string{"-lsp"}}, LaunchAdjustment{
		Command:         CommandCandidate{Command: "OmniSharp", Args: []string{"-lsp"}},
		WorkspaceTarget: nestedSlnx,
	})
	if len(adjOmni.Command.Args) != 3 || adjOmni.Command.Args[1] != "-s" || adjOmni.Command.Args[2] != nestedSlnx {
		t.Fatalf("OmniSharp args = %v, want [-lsp -s %s]", adjOmni.Command.Args, nestedSlnx)
	}
}

func slicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestUserConfigTOML_ExtensibilityAndOverrides(t *testing.T) {
	tomlDoc := `
# Disable built-in python server
[servers.python]
disabled = true

# Override built-in Go server command, env, and nested gopls setting
[servers.go]
command = 'C:\custom\tools\gopls.exe'
args = ["serve", "-logfile=auto"]

[servers.go.env]
GOPROXY = "direct"

[servers.go.settings.gopls]
staticcheck = false
hints = { parameterNames = false, constantValues = true }

# Add a brand-new language server (Zig) with zero core edits!
[servers.zig]
name = "Zig (zls)"
language_ids = ["zig"]
extensions = [
	".zig",
	".zon",
]
root_markers = ["build.zig", ".git"]
command = "zls"
args = ["--enable-autofix"]
install_hint = "zig build -Doptimize=ReleaseSafe"

[servers.zig.init_options]
enable_inlay_hints = true
warn_style = true
`

	cfgDir := t.TempDir()
	t.Setenv("GOTTA_CONFIG_DIR", cfgDir)
	if err := os.WriteFile(filepath.Join(cfgDir, ConfigFileName), []byte(tomlDoc), 0o644); err != nil {
		t.Fatal(err)
	}

	reg, err := DefaultRegistryWithUserConfig()
	if err != nil {
		t.Fatalf("DefaultRegistryWithUserConfig: %v", err)
	}

	// 1. Python disabled -> MatchFile returns false.
	if _, ok := reg.MatchFile("main.py"); ok {
		t.Fatal("expected disabled python server not to match main.py")
	}

	// 2. Go command/args/env overridden and settings deep-merged (preserving untouched defaults!).
	goSpec, ok := reg.Get("go")
	if !ok {
		t.Fatal("go spec missing")
	}
	if len(goSpec.Commands) != 1 || goSpec.Commands[0].Command != `C:\custom\tools\gopls.exe` {
		t.Errorf("go command override = %+v", goSpec.Commands)
	}
	if len(goSpec.Commands[0].Args) != 2 || goSpec.Commands[0].Args[1] != "-logfile=auto" {
		t.Errorf("go args override = %+v", goSpec.Commands[0].Args)
	}
	if goSpec.Env["GOPROXY"] != "direct" {
		t.Errorf("go env = %+v", goSpec.Env)
	}
	goplsCfg := goSpec.Settings["gopls"].(map[string]any)
	if goplsCfg["staticcheck"] != false {
		t.Errorf("staticcheck override failed: %v", goplsCfg["staticcheck"])
	}
	if goplsCfg["completeUnimported"] != true {
		t.Errorf("deep merge lost untouched completeUnimported default: %+v", goplsCfg)
	}
	hints := goplsCfg["hints"].(map[string]any)
	if hints["parameterNames"] != false || hints["assignVariableTypes"] != true {
		t.Errorf("deep merge of hints failed: %+v", hints)
	}

	// 3. Custom Zig language registered cleanly!
	zigSpec, ok := reg.MatchFile(filepath.Join(cfgDir, "src", "main.zig"))
	if !ok || zigSpec.ID != "zig" || zigSpec.Name != "Zig (zls)" {
		t.Fatalf("custom zig spec match failed: %+v, ok=%v", zigSpec, ok)
	}
	if len(zigSpec.Commands) != 1 || zigSpec.Commands[0].Command != "zls" {
		t.Errorf("zig command = %+v", zigSpec.Commands)
	}
	if zigSpec.InitOptions["enable_inlay_hints"] != true {
		t.Errorf("zig init_options = %+v", zigSpec.InitOptions)
	}
	if !strings.Contains(zigSpec.InstallHint, "zig build") {
		t.Errorf("zig install_hint = %q", zigSpec.InstallHint)
	}
}

func mustMkdirAll(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
}

func mustWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
