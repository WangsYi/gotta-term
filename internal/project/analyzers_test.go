package project

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gotta/internal/vfs"
)

func TestGoAnalyzer_GoModAndCmd(t *testing.T) {
	fsys := vfs.NewMemFS()
	root := "/repo/gotta"
	fsys.AddDir(root, vfs.Entry{Name: "cmd", Dir: true})
	fsys.AddDir(root+"/cmd",
		vfs.Entry{Name: "gotta", Dir: true},
		vfs.Entry{Name: "gottad", Dir: true},
	)
	fsys.AddDir(root + "/cmd/gotta")
	fsys.AddDir(root + "/cmd/gottad")
	fsys.AddFile(root+"/go.mod", `module github.com/acme/gotta

go 1.27.3

toolchain go1.27.3

require (
	github.com/pkg/sftp v1.13.12
	golang.org/x/crypto v0.59.0
)

require (
	github.com/kr/fs v0.1.0 // indirect
)
`)
	fsys.AddFile(root+"/cmd/gotta/main.go", "package main\nfunc main() {}\n")
	fsys.AddFile(root+"/cmd/gottad/main.go", "package main\nfunc main() {}\n")

	a := DefaultRegistry().Analyze(context.Background(), fsys, root)
	if a.Kind != KindGo {
		t.Fatalf("expected kind go, got %q", a.Kind)
	}
	if a.Name != "gotta" {
		t.Errorf("expected name gotta, got %q", a.Name)
	}
	if len(a.SubProjects) != 3 {
		t.Fatalf("expected 3 subprojects (root gomod + 2 cmd bins), got %d: %+v", len(a.SubProjects), a.SubProjects)
	}
	rootMod := a.SubProjects[0]
	if rootMod.Kind != SubProjectGoMod || rootMod.Version != "1.27.3" {
		t.Errorf("unexpected root gomod: %+v", rootMod)
	}
	if !slices.Contains(rootMod.Dependencies, "github.com/pkg/sftp@v1.13.12") {
		t.Errorf("missing direct dep in %v", rootMod.Dependencies)
	}
	for _, d := range rootMod.Dependencies {
		if strings.Contains(d, "kr/fs") {
			t.Errorf("indirect dep should be skipped, got %v", rootMod.Dependencies)
		}
	}

	taskCmds := map[string]string{}
	for _, tk := range a.Tasks {
		taskCmds[tk.ID] = tk.CommandLine()
	}
	for id, want := range map[string]string{
		"go:build":      "go build ./...",
		"go:test":       "go test ./...",
		"go:vet":        "go vet ./...",
		"go:run:gotta":  "go run ./cmd/gotta",
		"go:run:gottad": "go run ./cmd/gottad",
	} {
		if got := taskCmds[id]; got != want {
			t.Errorf("task %s: got %q, want %q", id, got, want)
		}
	}
}

func TestGoAnalyzer_GoWorkMultiModule(t *testing.T) {
	fsys := vfs.NewMemFS()
	root := "/repo/monogo"
	fsys.AddDir(root,
		vfs.Entry{Name: "api", Dir: true},
		vfs.Entry{Name: "cli", Dir: true},
	)
	fsys.AddDir(root + "/api")
	fsys.AddDir(root+"/cli", vfs.Entry{Name: "cmd", Dir: true})
	fsys.AddDir(root+"/cli/cmd", vfs.Entry{Name: "tool", Dir: true})
	fsys.AddDir(root + "/cli/cmd/tool")

	fsys.AddFile(root+"/go.work", `go 1.24.0

use (
	./api // backend service
	./cli
)
`)
	fsys.AddFile(root+"/api/go.mod", "module example.com/acme/api\n\ngo 1.24.0\n")
	fsys.AddFile(root+"/cli/go.mod", "module example.com/acme/cli\n\ngo 1.24.0\n")
	fsys.AddFile(root+"/cli/cmd/tool/main.go", "package main\nfunc main() {}\n")

	a := DefaultRegistry().Analyze(context.Background(), fsys, root)
	if a.Kind != KindGo {
		t.Fatalf("expected go, got %q", a.Kind)
	}
	if a.SolutionFile != "go.work" {
		t.Errorf("expected SolutionFile go.work, got %q", a.SolutionFile)
	}

	subByID := map[string]SubProject{}
	for _, sp := range a.SubProjects {
		subByID[sp.ID] = sp
	}
	if _, ok := subByID["gomod:api"]; !ok {
		t.Errorf("missing gomod:api in %+v", a.SubProjects)
	}
	if _, ok := subByID["gomod:cli"]; !ok {
		t.Errorf("missing gomod:cli in %+v", a.SubProjects)
	}
	if _, ok := subByID["cmd:cli/cmd/tool"]; !ok {
		t.Errorf("missing cmd:cli/cmd/tool in %+v", a.SubProjects)
	}

	var foundToolRun bool
	for _, tk := range a.Tasks {
		if tk.ID == "go:run:tool" && tk.Cwd == "cli" && tk.CommandLine() == "go run ./cmd/tool" {
			foundToolRun = true
		}
	}
	if !foundToolRun {
		t.Errorf("expected sub-module cmd run task with Cwd=cli, got %+v", a.Tasks)
	}
}

func TestRustAnalyzer_WorkspaceGlobsAndBins(t *testing.T) {
	fsys := vfs.NewMemFS()
	root := "/repo/ferris"
	fsys.AddDir(root, vfs.Entry{Name: "crates", Dir: true})
	fsys.AddDir(root+"/crates",
		vfs.Entry{Name: "core", Dir: true},
		vfs.Entry{Name: "cli", Dir: true},
		vfs.Entry{Name: "scratch", Dir: true},
	)
	fsys.AddDir(root+"/crates/core", vfs.Entry{Name: "src", Dir: true})
	fsys.AddDir(root + "/crates/core/src")
	fsys.AddDir(root+"/crates/cli", vfs.Entry{Name: "src", Dir: true})
	fsys.AddDir(root + "/crates/cli/src")
	fsys.AddDir(root + "/crates/scratch")

	fsys.AddFile(root+"/Cargo.toml", `[workspace]
resolver = "2"
members = [
    "crates/*", # glob member
]
exclude = ["crates/scratch"]

[workspace.package]
version = "0.4.0"
edition = "2024"

[profile.dist]
inherits = "release"
lto = true
`)
	fsys.AddFile(root+"/crates/core/Cargo.toml", `[package]
name = "ferris-core"
version.workspace = true
edition.workspace = true

[dependencies]
serde = { version = "1.0", features = ["derive"] }
`)
	fsys.AddFile(root+"/crates/core/src/lib.rs", "pub fn hi() {}\n")

	fsys.AddFile(root+"/crates/cli/Cargo.toml", `[package]
name = "ferris-cli"
version.workspace = true
edition.workspace = true

[[bin]]
name = "ferris"
path = "src/main.rs"

[dependencies]
ferris-core = { path = "../core" }
clap = "4.5"
`)
	fsys.AddFile(root+"/crates/cli/src/main.rs", "fn main() {}\n")
	fsys.AddFile(root+"/crates/scratch/Cargo.toml", `[package]
name = "scratch"
version = "0.1.0"
`)

	a := DefaultRegistry().Analyze(context.Background(), fsys, root)
	if a.Kind != KindRust {
		t.Fatalf("expected rust, got %q", a.Kind)
	}
	if a.SolutionFile != "Cargo.toml" {
		t.Errorf("expected workspace SolutionFile Cargo.toml, got %q", a.SolutionFile)
	}
	if len(a.SubProjects) != 2 {
		t.Fatalf("expected 2 workspace members (scratch excluded), got %d: %+v", len(a.SubProjects), a.SubProjects)
	}

	byName := map[string]SubProject{}
	for _, sp := range a.SubProjects {
		byName[sp.Name] = sp
	}
	cli := byName["ferris-cli"]
	if cli.Version != "0.4.0" || cli.TargetFramework != "edition 2024" || cli.OutputType != "Exe" {
		t.Errorf("unexpected ferris-cli: %+v", cli)
	}
	if !slices.Contains(cli.ProjectRefs, "crates/core") {
		t.Errorf("expected path dep ProjectRef crates/core, got %v", cli.ProjectRefs)
	}
	if !slices.Contains(cli.Dependencies, "clap@4.5") {
		t.Errorf("expected clap@4.5 dep, got %v", cli.Dependencies)
	}

	core := byName["ferris-core"]
	if core.OutputType != "Library" || !slices.Contains(core.Dependencies, "serde@1.0") {
		t.Errorf("unexpected ferris-core: %+v", core)
	}

	// Custom cargo profile discovered alongside dev/release.
	var envNames []string
	for _, e := range a.Environments {
		envNames = append(envNames, e.Name)
	}
	if !slices.Contains(envNames, "dev") || !slices.Contains(envNames, "release") || !slices.Contains(envNames, "dist") {
		t.Errorf("expected dev/release/dist profiles, got %v", envNames)
	}

	taskCmds := map[string]string{}
	for _, tk := range a.Tasks {
		taskCmds[tk.ID] = tk.CommandLine()
	}
	for id, want := range map[string]string{
		"cargo:check":            "cargo check",
		"cargo:build":            "cargo build",
		"cargo:test":             "cargo test",
		"cargo:clippy":           "cargo clippy",
		"cargo:fmt":              "cargo fmt",
		"cargo:run:ferris":       "cargo run --bin ferris",
		"cargo:test:ferris-core": "cargo test -p ferris-core",
		"cargo:test:ferris-cli":  "cargo test -p ferris-cli",
	} {
		if got := taskCmds[id]; got != want {
			t.Errorf("task %s: got %q, want %q", id, got, want)
		}
	}
}

func TestPythonAnalyzer_PyprojectUvAndVenv_MemFS(t *testing.T) {
	fsys := vfs.NewMemFS()
	root := "/repo/mlkit"
	fsys.AddDir(root, vfs.Entry{Name: ".venv", Dir: true})
	fsys.AddDir(root+"/.venv", vfs.Entry{Name: "bin", Dir: true})
	fsys.AddDir(root + "/.venv/bin")
	fsys.AddFile(root+"/.venv/bin/python", "")
	fsys.AddFile(root+"/.venv/pyvenv.cfg", "home = /usr/bin\nversion = 3.12.7\n")
	fsys.AddFile(root+"/uv.lock", "version = 1\n")
	fsys.AddFile(root+"/pyproject.toml", `[project]
name = "mlkit"
version = "0.2.0"
requires-python = ">=3.11"
dependencies = [
    "httpx>=0.27",
    "pydantic>=2.0",
]

[project.optional-dependencies]
dev = ["pytest>=8.0", "ruff>=0.6"]

[project.scripts]
mlkit = "mlkit.cli:main"

[tool.ruff]
line-length = 100
`)

	a := DefaultRegistry().Analyze(context.Background(), fsys, root)
	if a.Kind != KindPython {
		t.Fatalf("expected python, got %q", a.Kind)
	}
	if a.Name != "mlkit" {
		t.Errorf("expected name mlkit, got %q", a.Name)
	}
	if len(a.Environments) != 1 {
		t.Fatalf("expected 1 venv environment, got %+v", a.Environments)
	}
	env := a.Environments[0]
	if env.Path != "/repo/mlkit/.venv/bin/python" || env.Version != "3.12.7" || env.Env["VIRTUAL_ENV"] != "/repo/mlkit/.venv" {
		t.Errorf("unexpected venv env: %+v", env)
	}

	taskCmds := map[string]string{}
	for _, tk := range a.Tasks {
		taskCmds[tk.ID] = tk.CommandLine()
	}
	for id, want := range map[string]string{
		"python:uv-sync":     "uv sync",
		"python:pytest":      "pytest",
		"python:ruff-check":  "ruff check .",
		"python:ruff-format": "ruff format .",
		"python:run:mlkit":   "uv run mlkit",
	} {
		if got := taskCmds[id]; got != want {
			t.Errorf("task %s: got %q, want %q", id, got, want)
		}
	}
}

func TestPythonAnalyzer_RequirementsAndWindowsVenv_LocalTempDir(t *testing.T) {
	dir := t.TempDir()
	scriptsDir := filepath.Join(dir, "venv", "Scripts")
	if err := os.MkdirAll(scriptsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	pyExe := filepath.Join(scriptsDir, "python.exe")
	if err := os.WriteFile(pyExe, []byte("fake"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "requirements.txt"), []byte("flask==3.0.0\n# dev\npytest>=8.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	a := DefaultRegistry().Analyze(context.Background(), vfs.Local, dir)
	if a.Kind != KindPython {
		t.Fatalf("expected python, got %q", a.Kind)
	}
	if len(a.Environments) != 1 || a.Environments[0].Path != pyExe {
		t.Fatalf("expected Windows venv interpreter %q, got %+v", pyExe, a.Environments)
	}
	var hasPipInstall, hasPytest bool
	for _, tk := range a.Tasks {
		if tk.CommandLine() == "pip install -r requirements.txt" {
			hasPipInstall = true
		}
		if tk.CommandLine() == "pytest" {
			hasPytest = true
		}
	}
	if !hasPipInstall || !hasPytest {
		t.Errorf("expected pip install and pytest tasks, got %+v", a.Tasks)
	}
}

type fakeNodeAnalyzer struct{}

func (fakeNodeAnalyzer) ID() string    { return "node" }
func (fakeNodeAnalyzer) Priority() int { return 95 }
func (fakeNodeAnalyzer) Analyze(_ context.Context, fsys vfs.FS, root string) (*Analysis, bool) {
	if _, ok := readTextFile(fsys, fsys.Join(root, "package.json")); !ok {
		return nil, false
	}
	return &Analysis{
		Kind:      Kind("typescript"),
		KindLabel: "TypeScript",
		Name:      "web-app",
	}, true
}

func TestRegistry_CustomAnalyzerAndGenericFallback(t *testing.T) {
	reg := DefaultRegistry()
	reg.Register(fakeNodeAnalyzer{})

	fsys := vfs.NewMemFS()
	fsys.AddDir("/poly")
	fsys.AddFile("/poly/package.json", `{"name":"web-app"}`)
	fsys.AddFile("/poly/go.mod", "module example.com/poly\n\ngo 1.24\n")

	// Priority 95 > Go Priority 85, so Node wins primary Analyze.
	primary := reg.Analyze(context.Background(), fsys, "/poly")
	if primary.Kind != Kind("typescript") || primary.KindLabel != "TypeScript" {
		t.Fatalf("expected custom analyzer to win by priority, got %+v", primary)
	}
	all := reg.AnalyzeAll(context.Background(), fsys, "/poly")
	if len(all) != 2 || all[0].Kind != Kind("typescript") || all[1].Kind != KindGo {
		t.Fatalf("expected AnalyzeAll to return both ecosystems, got %+v", all)
	}

	reg.Unregister("node")
	after := reg.Analyze(context.Background(), fsys, "/poly")
	if after.Kind != KindGo {
		t.Fatalf("expected Go after unregistering node, got %q", after.Kind)
	}

	// Empty directory falls back cleanly to Generic.
	fsys.AddDir("/empty-dir")
	gen := reg.Analyze(context.Background(), fsys, "/empty-dir")
	if gen.Kind != KindGeneric || gen.Name != "empty-dir" || gen.KindLabel != "Generic" {
		t.Fatalf("unexpected generic fallback: %+v", gen)
	}
}

func TestRustAnalyzer_SingleCrateImplicitBins(t *testing.T) {
	fsys := vfs.NewMemFS()
	root := "/repo/tool"
	fsys.AddDir(root, vfs.Entry{Name: "src", Dir: true})
	fsys.AddDir(root+"/src", vfs.Entry{Name: "bin", Dir: true})
	fsys.AddDir(root + "/src/bin")
	fsys.AddFile(root+"/Cargo.toml", `[package]
name = "mytool"
version = "1.0.0"
edition = "2021"

[dependencies]
anyhow = "1.0"
`)
	fsys.AddFile(root+"/src/main.rs", "fn main() {}\n")
	fsys.AddFile(root+"/src/bin/helper.rs", "fn main() {}\n")

	a := DefaultRegistry().Analyze(context.Background(), fsys, root)
	if a.Kind != KindRust || a.Name != "mytool" || a.SolutionFile != "" {
		t.Fatalf("unexpected single-crate rust analysis: %+v", a)
	}
	taskCmds := map[string]string{}
	for _, tk := range a.Tasks {
		taskCmds[tk.ID] = tk.CommandLine()
	}
	if taskCmds["cargo:run:mytool"] != "cargo run --bin mytool" {
		t.Errorf("missing implicit src/main.rs bin task: %+v", taskCmds)
	}
	if taskCmds["cargo:run:helper"] != "cargo run --bin helper" {
		t.Errorf("missing implicit src/bin/helper.rs bin task: %+v", taskCmds)
	}
}

func TestPythonAnalyzer_PoetryAndConda(t *testing.T) {
	fsys := vfs.NewMemFS()
	root := "/repo/papp"
	fsys.AddDir(root, vfs.Entry{Name: ".conda", Dir: true})
	fsys.AddDir(root+"/.conda", vfs.Entry{Name: "bin", Dir: true})
	fsys.AddDir(root + "/.conda/bin")
	fsys.AddFile(root+"/.conda/bin/python3", "")
	fsys.AddFile(root+"/poetry.lock", "")
	fsys.AddFile(root+"/pyproject.toml", `[tool.poetry]
name = "papp"
version = "0.3.0"

[tool.poetry.dependencies]
python = "^3.12"
requests = "^2.32"

[tool.poetry.scripts]
papp-cli = "papp.cli:main"
`)

	a := DefaultRegistry().Analyze(context.Background(), fsys, root)
	if a.Kind != KindPython || a.Name != "papp" {
		t.Fatalf("unexpected poetry analysis: %+v", a)
	}
	if len(a.Environments) != 1 || a.Environments[0].Kind != "conda" || a.Environments[0].Path != "/repo/papp/.conda/bin/python3" {
		t.Errorf("unexpected conda env: %+v", a.Environments)
	}
	var hasPoetryInstall, hasScript bool
	for _, tk := range a.Tasks {
		if tk.CommandLine() == "poetry install" {
			hasPoetryInstall = true
		}
		if tk.ID == "python:run:papp-cli" && tk.CommandLine() == "papp-cli" {
			hasScript = true
		}
	}
	if !hasPoetryInstall || !hasScript {
		t.Errorf("expected poetry install and script task, got %+v", a.Tasks)
	}
}

func TestGoAnalyzer_RootMainPackage(t *testing.T) {
	fsys := vfs.NewMemFS()
	root := "/repo/singlego"
	fsys.AddDir(root)
	fsys.AddFile(root+"/go.mod", "module example.com/singlego/v2\n\ngo 1.25.0\n")
	fsys.AddFile(root+"/main.go", "// entry\npackage main\nfunc main() {}\n")

	a := DefaultRegistry().Analyze(context.Background(), fsys, root)
	if a.Kind != KindGo || a.Name != "singlego" {
		t.Fatalf("expected semantic v2 suffix stripped to singlego, got %+v", a)
	}
	var hasRootRun bool
	for _, tk := range a.Tasks {
		if tk.CommandLine() == "go run ." {
			hasRootRun = true
		}
	}
	if !hasRootRun {
		t.Errorf("expected 'go run .' task for root package main, got %+v", a.Tasks)
	}
}
