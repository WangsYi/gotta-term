package workspace

import (
	"archive/zip"
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/i18n"
	"gotta/internal/lsp"
	"gotta/internal/project"
	"gotta/internal/settings"
	"gotta/internal/vfs"
)

// fakeLSPEditor implements lspCapableEditor and demoLSPCapableEditor to verify
// the decoupled workspace <-> editorpane LSP wiring contract independently.
type fakeLSPEditor struct {
	mu           sync.Mutex
	mgr          *lsp.Manager
	enabled      bool
	inlayHints   bool
	formatOnSave bool
	autoStart    bool
	onOpenLoc    func(path string, line, col int)
	onOpenCfg    func(path string)
	onCopyText   func(text string)
	calls        []string
	demoStatus   lsp.ServerStatus
	demoDiags    []lsp.Diagnostic
}

func (f *fakeLSPEditor) SetLSPManager(m *lsp.Manager) {
	f.mu.Lock()
	f.mgr = m
	f.mu.Unlock()
}

func (f *fakeLSPEditor) SetLSPConfig(enabled, inlayHints, formatOnSave bool) {
	f.mu.Lock()
	f.enabled, f.inlayHints, f.formatOnSave = enabled, inlayHints, formatOnSave
	f.mu.Unlock()
}

func (f *fakeLSPEditor) SetLSPAutoStart(autoStart bool) {
	f.mu.Lock()
	f.autoStart = autoStart
	f.mu.Unlock()
}

func (f *fakeLSPEditor) SetOnOpenLocation(fn func(path string, line, col int)) { f.onOpenLoc = fn }
func (f *fakeLSPEditor) SetOnOpenConfig(fn func(path string))                  { f.onOpenCfg = fn }
func (f *fakeLSPEditor) SetOnCopyText(fn func(text string))                    { f.onCopyText = fn }

func (f *fakeLSPEditor) record(name string) {
	f.mu.Lock()
	f.calls = append(f.calls, name)
	f.mu.Unlock()
}

func (f *fakeLSPEditor) GotoDefinition()      { f.record("GotoDefinition") }
func (f *fakeLSPEditor) GotoTypeDefinition()  { f.record("GotoTypeDefinition") }
func (f *fakeLSPEditor) GotoImplementation()  { f.record("GotoImplementation") }
func (f *fakeLSPEditor) FindReferences()      { f.record("FindReferences") }
func (f *fakeLSPEditor) StartRename()         { f.record("StartRename") }
func (f *fakeLSPEditor) OpenCodeActions()     { f.record("OpenCodeActions") }
func (f *fakeLSPEditor) FormatDocument()      { f.record("FormatDocument") }
func (f *fakeLSPEditor) OpenDocumentSymbols() { f.record("OpenDocumentSymbols") }
func (f *fakeLSPEditor) NextDiagnostic()      { f.record("NextDiagnostic") }
func (f *fakeLSPEditor) PrevDiagnostic()      { f.record("PrevDiagnostic") }
func (f *fakeLSPEditor) RestartLSP()          { f.record("RestartLSP") }
func (f *fakeLSPEditor) InstallLSP()          { f.record("InstallLSP") }
func (f *fakeLSPEditor) ToggleInlayHints()    { f.record("ToggleInlayHints") }
func (f *fakeLSPEditor) ToggleProblemsPanel() { f.record("ToggleProblemsPanel") }
func (f *fakeLSPEditor) ToggleOutlinePanel()  { f.record("ToggleOutlinePanel") }

func (f *fakeLSPEditor) ApplyDemoLSPState(status lsp.ServerStatus, diags []lsp.Diagnostic, _ []lsp.DocumentSymbol, _ []lsp.Location, _ []lsp.InlayHint) {
	f.mu.Lock()
	f.demoStatus = status
	f.demoDiags = diags
	f.mu.Unlock()
}

var _ lspCapableEditor = (*fakeLSPEditor)(nil)
var _ lspAutoStartEditor = (*fakeLSPEditor)(nil)
var _ demoLSPCapableEditor = (*fakeLSPEditor)(nil)

func pumpUntil(t *testing.T, tt *ui.Tester, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		tt.Advance(25 * time.Millisecond)
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	tt.Advance(25 * time.Millisecond)
	if !cond() {
		t.Fatalf("condition not met within %s", timeout)
	}
}

func TestEditorLSPWireAndDispatch(t *testing.T) {
	if !lspFeatureEnabled {
		t.Skip("LSP temporarily disabled")
	}
	t.Setenv("GOTTA_CONFIG_DIR", t.TempDir())
	testStore(t)
	w := newWS(t)

	fe := &fakeLSPEditor{}
	w.wireEditorLSP(fe, func() vfs.FS { return vfs.Local })

	if fe.mgr == nil {
		t.Fatal("expected wireEditorLSP to inject non-nil *lsp.Manager")
	}
	if !fe.enabled || !fe.inlayHints || fe.formatOnSave || !fe.autoStart {
		t.Fatalf("unexpected initial LSP config: enabled=%v inlay=%v formatOnSave=%v autoStart=%v",
			fe.enabled, fe.inlayHints, fe.formatOnSave, fe.autoStart)
	}

	// Per-frame settings sync (including optional SetLSPAutoStart propagation)
	settings.Current().Set(func(v *settings.Values) {
		v.LSPEnabled = false
		v.LSPInlayHints = false
		v.LSPFormatOnSave = true
		v.LSPAutoStart = false
	})
	w.syncEditorLSPConfig(fe, settings.Current().Values())
	if fe.enabled || fe.inlayHints || !fe.formatOnSave || fe.autoStart {
		t.Fatalf("syncEditorLSPConfig did not propagate settings: enabled=%v inlay=%v formatOnSave=%v autoStart=%v",
			fe.enabled, fe.inlayHints, fe.formatOnSave, fe.autoStart)
	}

	// OnOpenLocation opens file at target path in editorpane
	dir := t.TempDir()
	sample := filepath.Join(dir, "hello.go")
	if err := os.WriteFile(sample, []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fe.onOpenLoc(sample, 2, 6)
	ep := w.focusedEditor()
	if ep == nil || ep.ActivePath() != sample {
		t.Fatalf("OnOpenLocation did not open %q (got pane=%v active=%q)", sample, ep, func() string {
			if ep == nil {
				return ""
			}
			return ep.ActivePath()
		}())
	}

	// OnOpenConfig creates lsp.toml starter template and opens it in editor
	cfgPath := filepath.Join(dir, "custom-lsp.toml")
	fe.onOpenCfg(cfgPath)
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("OnOpenConfig did not create lsp.toml: %v", err)
	}
	if !strings.Contains(string(raw), "[servers.typescript]") || !strings.Contains(string(raw), "install_cmd =") {
		t.Fatalf("lsp.toml missing starter template comments or install_cmd example: %s", raw)
	}
	if ep.ActivePath() != cfgPath {
		t.Fatalf("OnOpenConfig did not open %q (active=%q)", cfgPath, ep.ActivePath())
	}

	// OnCopyText surfaces feedback notice
	fe.onCopyText("go install golang.org/x/tools/gopls@latest")
	if w.notice != i18n.T("gotta.copymode.copied") {
		t.Fatalf("OnCopyText notice = %q, want %q", w.notice, i18n.T("gotta.copymode.copied"))
	}

	// All LSP actions dispatch cleanly to lspCapableEditor
	actions := []struct {
		action string
		method string
	}{
		{"editor:goto-definition", "GotoDefinition"},
		{"editor:goto-type-definition", "GotoTypeDefinition"},
		{"editor:goto-implementation", "GotoImplementation"},
		{"editor:find-references", "FindReferences"},
		{"editor:rename-symbol", "StartRename"},
		{"editor:code-actions", "OpenCodeActions"},
		{"editor:format", "FormatDocument"},
		{"editor:document-symbols", "OpenDocumentSymbols"},
		{"editor:next-diagnostic", "NextDiagnostic"},
		{"editor:prev-diagnostic", "PrevDiagnostic"},
		{"editor:toggle-problems", "ToggleProblemsPanel"},
		{"editor:toggle-outline", "ToggleOutlinePanel"},
		{"editor:toggle-inlay-hints", "ToggleInlayHints"},
		{"editor:restart-lsp", "RestartLSP"},
		{"editor:install-lsp", "InstallLSP"},
	}
	prevInlay := settings.Current().Values().LSPInlayHints
	for _, tc := range actions {
		if !w.runEditorLSPAction(fe, tc.action) {
			t.Fatalf("runEditorLSPAction(%q) returned false", tc.action)
		}
	}
	if len(fe.calls) != len(actions) {
		t.Fatalf("recorded %d calls (%v), want %d", len(fe.calls), fe.calls, len(actions))
	}
	for i, tc := range actions {
		if fe.calls[i] != tc.method {
			t.Fatalf("call[%d] = %q, want %q", i, fe.calls[i], tc.method)
		}
	}
	if settings.Current().Values().LSPInlayHints == prevInlay {
		t.Fatal("editor:toggle-inlay-hints did not toggle persisted LSPInlayHints setting")
	}

	// wireEditorPane wires real *editorpane.Pane cleanly and CloseSources stops LSP manager cleanly
	realPane := w.newEditorPane()
	if realPane == nil {
		t.Fatal("newEditorPane returned nil")
	}
	w.CloseSources()
}

func TestEditorLSPSettingsUIAndStatusTable(t *testing.T) {
	if !lspFeatureEnabled {
		t.Skip("LSP temporarily disabled")
	}
	cfgDir := t.TempDir()
	t.Setenv("GOTTA_CONFIG_DIR", cfgDir)
	testStore(t)
	w := newWS(t)

	reg := lsp.DefaultRegistry()
	reg.Register(lsp.ServerSpec{
		ID:          "typescript",
		Name:        "TypeScript",
		LanguageIDs: []string{"typescript"},
		Extensions:  []string{".ts"},
		InstallHint: "npm i -g typescript-language-server typescript",
	})
	mgr := lsp.NewManager(lsp.ManagerOptions{
		Registry: reg,
		DetectFunc: func(spec lsp.ServerSpec, _ string) lsp.DetectedServer {
			switch spec.ID {
			case "go":
				return lsp.DetectedServer{Spec: spec, Found: true, Command: `/mock/bin/gopls`, InstallHint: spec.InstallHint}
			case "csharp":
				return lsp.DetectedServer{Spec: spec, Found: true, Command: `/mock/bin/csharp-ls`, InstallHint: spec.InstallHint}
			default:
				return lsp.DetectedServer{Spec: spec, Found: false, InstallHint: spec.InstallHint}
			}
		},
	})
	w.SetLSPManager(mgr)

	w.OpenSettingsPage("Editor")
	sp := w.ActiveSettingsPane()
	if sp == nil {
		t.Fatal("expected active SettingsPane")
	}
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 1800)

	// Wait for off-thread server detection probe to populate SettingsPane
	pumpUntil(t, tt, 3*time.Second, func() bool {
		return len(sp.lspDetected) >= 5 && !sp.lspProbing
	})
	// Scroll Settings modal content pane down so the LSP card is inside the viewport
	tt.Scroll(750, 600, 0, 1600)
	tt.Advance(50 * time.Millisecond)

	for _, want := range []string{
		i18n.T("gotta.settings.cat_lsp"),
		i18n.T("gotta.lsp.enable"),
		i18n.T("gotta.lsp.inlay_hints"),
		i18n.T("gotta.lsp.format_on_save"),
		i18n.T("gotta.lsp.open_config"),
		"Go",
		"Python",
		"Rust",
		"TypeScript",
		"/mock/bin/gopls",
		i18n.T("gotta.lsp.status_installed"),
		i18n.T("gotta.lsp.status_missing"),
	} {
		if !tt.HasText(want) {
			t.Fatalf("Settings -> Editor missing %q; texts=%v", want, tt.Texts())
		}
	}

	// Click Format on Save toggle row and verify settings mutate
	if settings.Current().Values().LSPFormatOnSave {
		t.Fatal("expected LSPFormatOnSave default false")
	}
	if err := tt.Click(i18n.T("gotta.lsp.format_on_save")); err != nil {
		t.Fatalf("click format_on_save: %v", err)
	}
	tt.Frame()
	if !settings.Current().Values().LSPFormatOnSave {
		t.Fatal("expected LSPFormatOnSave to toggle true after click")
	}

	// Click Copy Install Command icon button
	if err := tt.Click(i18n.T("gotta.lsp.copy_install")); err != nil {
		t.Fatalf("click copy_install: %v", err)
	}
	tt.Frame()
	if w.notice != i18n.T("gotta.lsp.install_copied") {
		t.Fatalf("copy install notice = %q, want %q", w.notice, i18n.T("gotta.lsp.install_copied"))
	}

	// Click Edit lsp.toml button -> creates lsp.toml inside GOTTA_CONFIG_DIR and opens editor
	if err := tt.Click(i18n.T("gotta.lsp.open_config")); err != nil {
		t.Fatalf("click open_config: %v", err)
	}
	tt.Frame()
	wantCfg := filepath.Join(cfgDir, "lsp.toml")
	if _, err := os.Stat(wantCfg); err != nil {
		t.Fatalf("expected lsp.toml created at %s: %v", wantCfg, err)
	}
	if ep := w.focusedEditor(); ep == nil || ep.ActivePath() != wantCfg {
		t.Fatalf("expected lsp.toml opened in editor, got ep=%v", ep)
	}
}

func makeTempCSharpProject(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	apiDir := filepath.Join(dir, "src", "Contoso.Api")
	testDir := filepath.Join(dir, "tests", "Contoso.Tests")
	if err := os.MkdirAll(apiDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(testDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sln := "Microsoft Visual Studio Solution File, Format Version 12.00\r\n" +
		`Project("{FAE04EC0-301F-11D3-BF4B-00C04F79EFBC}") = "Contoso.Api", "src\Contoso.Api\Contoso.Api.csproj", "{11111111-1111-1111-1111-111111111111}"` + "\r\nEndProject\r\n" +
		`Project("{FAE04EC0-301F-11D3-BF4B-00C04F79EFBC}") = "Contoso.Tests", "tests\Contoso.Tests\Contoso.Tests.csproj", "{22222222-2222-2222-2222-222222222222}"` + "\r\nEndProject\r\n"
	apiCSProj := `<Project Sdk="Microsoft.NET.Sdk.Web"><PropertyGroup><TargetFramework>net8.0</TargetFramework><OutputType>Exe</OutputType></PropertyGroup></Project>`
	testCSProj := `<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><TargetFramework>net8.0</TargetFramework></PropertyGroup><ItemGroup><PackageReference Include="xunit" Version="2.9.0" /></ItemGroup></Project>`
	if err := os.WriteFile(filepath.Join(dir, "Contoso.sln"), []byte(sln), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(apiDir, "Contoso.Api.csproj"), []byte(apiCSProj), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(testDir, "Contoso.Tests.csproj"), []byte(testCSProj), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(apiDir, "Program.cs"), []byte("public class OrderService {\n    public string ProcessOrder() => \"ok\";\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(testDir, "OrderTests.cs"), []byte("public class OrderTests {\n    OrderService svc = new OrderService();\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestProjectExplorerEcosystemsCSharpGoPythonRust(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.SetProjectManager(project.NewInMemoryManager(nil))
	w.OpenFilesDrawer()
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Advance(350 * time.Millisecond)

	// 1. C# (.sln + multiple .csproj)
	csDir := makeTempCSharpProject(t)
	w.AddProject(project.TargetLocal, csDir)
	w.ExplorerMount(vfs.Local, csDir, "")
	e := w.Explorer()
	pumpUntil(t, tt, 3*time.Second, func() bool {
		return e.Project() != nil && e.Project().Kind == project.KindCSharp
	})
	tt.Frame()
	if !tt.HasText("C#") {
		t.Fatalf("expected C# badge in Files drawer: %v", tt.Texts())
	}
	proj := e.Project()
	if proj.SolutionFile != "Contoso.sln" || len(proj.SubProjects) != 2 {
		t.Fatalf("unexpected C# project analysis: sln=%q subs=%+v", proj.SolutionFile, proj.SubProjects)
	}
	// Switch active sub-project and verify summary updates
	if err := w.ProjectManager().SetActiveSubProject(proj.ID, proj.SubProjects[1].ID); err != nil {
		t.Fatal(err)
	}
	updated, _ := w.ProjectManager().Get(proj.ID)
	e.projState().current = updated
	tt.Frame()
	if !tt.HasText("Contoso.Tests · net8.0") {
		t.Fatalf("expected active sub-project summary 'Contoso.Tests · net8.0': %v", tt.Texts())
	}

	// Verify left sidebar navProjectRow shows C# badge for registered project
	w.sideView = sideOutline
	w.explorerOpen = true
	e.frac = 1
	tt.Frame()
	if !tt.HasText("C#") {
		t.Fatalf("expected C# badge in sidebar project row: %v", tt.Texts())
	}

	// 2. Go (go.mod + cmd/*)
	goDir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(goDir, "cmd", "server"), 0o755)
	_ = os.WriteFile(filepath.Join(goDir, "go.mod"), []byte("module example.com/mygoapp\n\ngo 1.24\n"), 0o644)
	_ = os.WriteFile(filepath.Join(goDir, "cmd", "server", "main.go"), []byte("package main\nfunc main() {}\n"), 0o644)
	w.ExplorerMount(vfs.Local, goDir, "")
	pumpUntil(t, tt, 3*time.Second, func() bool {
		return e.Project() != nil && e.Project().Kind == project.KindGo
	})
	tt.Frame()
	if !tt.HasText("Go") {
		t.Fatalf("expected Go badge in Files drawer: %v", tt.Texts())
	}

	// 3. Python (pyproject.toml + .venv)
	pyDir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(pyDir, ".venv", "Scripts"), 0o755)
	_ = os.WriteFile(filepath.Join(pyDir, ".venv", "Scripts", "python.exe"), []byte(""), 0o644)
	_ = os.WriteFile(filepath.Join(pyDir, "pyproject.toml"), []byte("[project]\nname = \"demo-py\"\nversion = \"0.1.0\"\n"), 0o644)
	w.ExplorerMount(vfs.Local, pyDir, "")
	pumpUntil(t, tt, 3*time.Second, func() bool {
		return e.Project() != nil && e.Project().Kind == project.KindPython
	})
	tt.Frame()
	if !tt.HasText("Py") {
		t.Fatalf("expected Py badge in Files drawer: %v", tt.Texts())
	}
	if len(e.Project().Environments) == 0 {
		t.Fatalf("expected detected Python .venv environment, got none: %+v", e.Project())
	}

	// 4. Rust (Cargo.toml workspace with crates)
	rsDir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(rsDir, "crates", "core", "src"), 0o755)
	_ = os.WriteFile(filepath.Join(rsDir, "Cargo.toml"), []byte("[workspace]\nmembers = [\"crates/*\"]\n"), 0o644)
	_ = os.WriteFile(filepath.Join(rsDir, "crates", "core", "Cargo.toml"), []byte("[package]\nname = \"my-core\"\nversion = \"0.2.0\"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(rsDir, "crates", "core", "src", "lib.rs"), []byte("pub fn answer() -> i32 { 42 }\n"), 0o644)
	w.ExplorerMount(vfs.Local, rsDir, "")
	pumpUntil(t, tt, 3*time.Second, func() bool {
		return e.Project() != nil && e.Project().Kind == project.KindRust
	})
	tt.Frame()
	if !tt.HasText("Rs") {
		t.Fatalf("expected Rs badge in Files drawer: %v", tt.Texts())
	}
	if len(e.Project().SubProjects) == 0 {
		t.Fatalf("expected Rust workspace crate sub-project, got %+v", e.Project().SubProjects)
	}
}

func TestProjectExplorerSearchUIAndClickToOpen(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.SetProjectManager(project.NewInMemoryManager(nil))

	dir := makeTempCSharpProject(t)
	_ = os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("orderservice lowercase mention\n"), 0o644)

	w.OpenFilesDrawer()
	w.ExplorerMount(vfs.Local, dir, "")
	e := w.Explorer()
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Advance(350 * time.Millisecond)

	// Trigger project:search action -> opens inline search panel
	w.Run("project:search")
	tt.Frame()
	if !e.ProjectSearchOpen() {
		t.Fatal("expected project:search to open inline Project Search panel")
	}

	// Case-insensitive search finds all 3 files (Program.cs, OrderTests.cs, notes.txt)
	e.SetProjectSearch(true, "OrderService")
	pumpUntil(t, tt, 3*time.Second, func() bool {
		return !e.projState().searchRunning && e.ProjectSearchResult().TotalMatches >= 3
	})
	tt.Frame()
	if !tt.HasText("src/Contoso.Api/Program.cs") || !tt.HasText("notes.txt") {
		t.Fatalf("expected grouped search results for Program.cs and notes.txt: %v", tt.Texts())
	}

	// Toggle Case-Sensitive (Aa) -> excludes lowercase notes.txt
	if err := tt.Click(i18n.T("gotta.project.search_case")); err != nil {
		t.Fatalf("click Aa toggle: %v", err)
	}
	pumpUntil(t, tt, 3*time.Second, func() bool {
		return !e.projState().searchRunning && len(e.ProjectSearchResult().Files) == 2
	})
	tt.Frame()
	if tt.HasText("notes.txt") {
		t.Fatalf("case-sensitive search should exclude lowercase notes.txt: %v", tt.Texts())
	}

	// Toggle Regex (.*) and search regex pattern
	if err := tt.Click(i18n.T("gotta.project.search_regex")); err != nil {
		t.Fatalf("click .* toggle: %v", err)
	}
	e.SetProjectSearch(true, `Process[A-Z]\w+`)
	pumpUntil(t, tt, 3*time.Second, func() bool {
		return !e.projState().searchRunning && e.ProjectSearchResult().TotalMatches == 1
	})
	tt.Frame()

	// Click match row -> opens Program.cs in editor pane at line 2
	if err := tt.Click(`public string ProcessOrder() => "ok";`); err != nil {
		t.Fatalf("click search match row: %v (texts=%v)", err, tt.Texts())
	}
	tt.Frame()
	ep := w.focusedEditor()
	if ep == nil {
		t.Fatal("expected clicking search result to open file in editor pane")
	}
	wantPath := filepath.Join(dir, "src", "Contoso.Api", "Program.cs")
	if !strings.EqualFold(filepath.Clean(ep.ActivePath()), filepath.Clean(wantPath)) {
		t.Fatalf("opened path = %q, want %q", ep.ActivePath(), wantPath)
	}
}

func TestProjectExplorerTaskRunnerDispatch(t *testing.T) {
	testStore(t)
	w := newWS(t)
	mgr := project.NewInMemoryManager(nil)
	w.SetProjectManager(mgr)

	csDir := makeTempCSharpProject(t)
	w.OpenFilesDrawer()
	w.ExplorerMount(vfs.Local, csDir, "")
	e := w.Explorer()
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Advance(350 * time.Millisecond)
	pumpUntil(t, tt, 3*time.Second, func() bool {
		return e.Project() != nil && len(e.Project().Tasks) > 0
	})

	var ranProj *project.Project
	var ranTask project.Task
	var ranCwd, ranCmd string
	w.onRunTask = func(p *project.Project, tk project.Task, cwd, cmdLine string) {
		ranProj, ranTask, ranCwd, ranCmd = p, tk, cwd, cmdLine
	}

	// Trigger project:run-task (Ctrl+Shift+B) -> picks default build task
	w.Run("project:run-task")
	if ranProj == nil || ranTask.Command == "" {
		t.Fatalf("project:run-task did not dispatch a task (proj=%v task=%+v)", ranProj, ranTask)
	}
	if ranTask.Kind != project.TaskBuild {
		t.Fatalf("expected default task kind %q, got %q (%s)", project.TaskBuild, ranTask.Kind, ranTask.Name)
	}
	if !strings.Contains(ranCmd, "dotnet") {
		t.Fatalf("expected dotnet command, got %q", ranCmd)
	}
	if !strings.EqualFold(filepath.Clean(ranCwd), filepath.Clean(csDir)) {
		t.Fatalf("task cwd = %q, want %q", ranCwd, csDir)
	}

	// Verify active Environment env vars are injected for both Windows PowerShell and POSIX/SSH targets
	pyProj := &project.Project{
		ID:       "py-test",
		RootPath: csDir,
		TargetID: project.TargetLocal,
		ActiveEnv: "venv",
		Environments: []project.Environment{
			{ID: "venv", Name: ".venv", Env: map[string]string{"VIRTUAL_ENV": `C:\proj\.venv`}},
		},
	}
	pyTask := project.Task{Name: "Test", Kind: project.TaskTest, Command: "pytest", Args: []string{"-q"}, Cwd: "tests"}
	w.RunProjectTask(pyProj, pyTask)
	if !strings.Contains(ranCmd, `$env:VIRTUAL_ENV='C:\proj\.venv'; pytest -q`) {
		t.Fatalf("expected PowerShell env prefix, got %q", ranCmd)
	}
	if !strings.EqualFold(filepath.Clean(ranCwd), filepath.Clean(filepath.Join(csDir, "tests"))) {
		t.Fatalf("sub-cwd = %q, want %q", ranCwd, filepath.Join(csDir, "tests"))
	}

	sshProj := &project.Project{
		ID:       "ssh-test",
		RootPath: "/srv/app",
		TargetID: "ssh:devbox",
		ActiveEnv: "venv",
		Environments: []project.Environment{
			{ID: "venv", Name: ".venv", Env: map[string]string{"VIRTUAL_ENV": "/srv/app/.venv"}},
		},
	}
	w.RunProjectTask(sshProj, pyTask)
	if !strings.Contains(ranCmd, `VIRTUAL_ENV='/srv/app/.venv' pytest -q`) {
		t.Fatalf("expected POSIX env prefix for SSH project, got %q", ranCmd)
	}
	if ranCwd != "/srv/app/tests" {
		t.Fatalf("SSH sub-cwd = %q, want /srv/app/tests", ranCwd)
	}
}

func TestProjectExplorerFileCRUD(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.SetProjectManager(project.NewInMemoryManager(nil))

	dir := makeTempCSharpProject(t)
	w.OpenFilesDrawer()
	w.ExplorerMount(vfs.Local, dir, "")
	e := w.Explorer()
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	pumpUntil(t, tt, 3*time.Second, func() bool {
		return e.tree != nil && len(e.tree.Visible()) > 1 && e.Project() != nil
	})

	// 1. CreateFile via explorer createEntry
	e.createEntry(dir, "readme.md", false)
	pumpUntil(t, tt, 3*time.Second, func() bool {
		_, err := os.Stat(filepath.Join(dir, "readme.md"))
		return err == nil && e.errMsg == ""
	})

	// 2. CreateDir via explorer createEntry
	e.createEntry(dir, "docs", true)
	pumpUntil(t, tt, 3*time.Second, func() bool {
		fi, err := os.Stat(filepath.Join(dir, "docs"))
		return err == nil && fi.IsDir()
	})

	// 3. Invalid filename (path traversal) surfaces error in e.errMsg
	e.createEntry(dir, "../escape.txt", false)
	pumpUntil(t, tt, 3*time.Second, func() bool {
		return e.errMsg != ""
	})

	// 4. Rename via project.Rename and verify tree reloads the renamed entry
	notesPath := filepath.Join(dir, "NOTES.md")
	e.renameEntry(filepath.Join(dir, "readme.md"), "NOTES.md")
	pumpUntil(t, tt, 3*time.Second, func() bool {
		_, errNew := os.Stat(notesPath)
		_, errOld := os.Stat(filepath.Join(dir, "readme.md"))
		return errNew == nil && os.IsNotExist(errOld) && e.tree.Entry(notesPath) != nil
	})

	// 5. Duplicate via project.Duplicate
	e.duplicateEntry(e.tree.Entry(notesPath), w)
	pumpUntil(t, tt, 3*time.Second, func() bool {
		entries, _ := os.ReadDir(dir)
		for _, ent := range entries {
			if strings.HasPrefix(ent.Name(), "NOTES") && ent.Name() != "NOTES.md" {
				return true
			}
		}
		return false
	})

	// 6. Delete prompts w.ask confirmation before removing
	e.requestDeleteEntry(e.tree.Entry(notesPath), w)
	if w.ask == nil || !w.ask.open || !w.ask.danger {
		t.Fatalf("expected danger confirmation dialog on delete, got %+v", w.ask)
	}
	if _, err := os.Stat(notesPath); err != nil {
		t.Fatal("file should not be deleted before confirmation")
	}
	tt.Frame()
	if err := tt.Click(i18n.T("file_tree.delete")); err != nil {
		t.Fatalf("confirm delete click: %v", err)
	}
	pumpUntil(t, tt, 3*time.Second, func() bool {
		_, err := os.Stat(notesPath)
		return os.IsNotExist(err)
	})

	// 7. Sub-project manifest tasks helper for .csproj node
	csProjPath := filepath.Join(dir, "src", "Contoso.Api", "Contoso.Api.csproj")
	e.askReveal(csProjPath)
	pumpUntil(t, tt, 3*time.Second, func() bool {
		return e.tree.Entry(csProjPath) != nil
	})
	proj, tasks := w.projectTasksForEntry(e, e.tree.Entry(csProjPath))
	if proj == nil || len(tasks) == 0 {
		t.Fatalf("expected sub-project tasks for Contoso.Api.csproj, got proj=%v tasks=%+v", proj, tasks)
	}
}

func TestEditorLSPAndProjectCommandPalette(t *testing.T) {
	if !lspFeatureEnabled {
		t.Skip("LSP temporarily disabled")
	}
	testStore(t)
	w := newWS(t)
	mgr := project.NewInMemoryManager(nil)
	w.SetProjectManager(mgr)

	csDir := makeTempCSharpProject(t)
	if _, err := mgr.Open(context.Background(), project.TargetLocal, csDir, vfs.Local); err != nil {
		t.Fatal(err)
	}
	w.OpenProjectExplorerDemo(csDir, "")

	items := paletteItems(w)
	byID := map[string]paletteItem{}
	for _, it := range items {
		byID[it.ID] = it
	}
	for _, wantID := range []string{
		"editor:goto-definition",
		"editor:find-references",
		"editor:rename-symbol",
		"editor:code-actions",
		"editor:format",
		"editor:document-symbols",
		"editor:next-diagnostic",
		"editor:prev-diagnostic",
		"editor:toggle-problems",
		"editor:restart-lsp",
		"editor:install-lsp",
		"lsp:open-config",
		"project:search",
		"project:run-task",
		"project:refresh",
	} {
		if _, ok := byID[wantID]; !ok {
			t.Fatalf("command palette missing %q", wantID)
		}
	}
	hasProjTask := false
	for id := range byID {
		if strings.HasPrefix(id, "project-task:") {
			hasProjTask = true
			break
		}
	}
	if !hasProjTask {
		t.Fatal("command palette missing active project tasks")
	}
}

func TestProjectExplorerDemoAndEditorLSPDemo(t *testing.T) {
	t.Setenv("GOTTA_CONFIG_DIR", t.TempDir())
	testStore(t)
	w := newWS(t)
	w.SetProjectManager(project.NewInMemoryManager(nil))

	dir := makeTempCSharpProject(t)
	w.OpenProjectExplorerDemo(dir, "OrderService")
	e := w.Explorer()
	if e == nil || e.Project() == nil || e.Project().Kind != project.KindCSharp {
		t.Fatalf("OpenProjectExplorerDemo failed to analyze C# project: %+v", e)
	}
	if !e.ProjectSearchOpen() || e.ProjectSearchResult().TotalMatches == 0 {
		t.Fatalf("OpenProjectExplorerDemo missing search matches: open=%v res=%+v", e.ProjectSearchOpen(), e.ProjectSearchResult())
	}

	if err := w.OpenEditorLSPDemo(); err != nil {
		t.Fatalf("OpenEditorLSPDemo: %v", err)
	}
	ep := w.focusedEditor()
	if ep == nil || !strings.HasSuffix(ep.ActivePath(), "order_service.go") {
		t.Fatalf("OpenEditorLSPDemo did not open sample Go file: ep=%v", ep)
	}

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()
}

func makeLSPTestZip(t *testing.T, binaryName string, payload []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	hdr := &zip.FileHeader{
		Name:   binaryName,
		Method: zip.Deflate,
	}
	hdr.SetMode(0o755)
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestEditorLSPSettingsOneClickInstallProgressCancelAndRetry(t *testing.T) {
	if !lspFeatureEnabled {
		t.Skip("LSP temporarily disabled")
	}
	prevLang := i18n.Current()
	i18n.Set(i18n.LangEN)
	t.Cleanup(func() { i18n.Set(prevLang) })

	cfgDir := t.TempDir()
	t.Setenv("GOTTA_CONFIG_DIR", cfgDir)
	testStore(t)

	binSuffix := ""
	if runtime.GOOS == "windows" {
		binSuffix = ".exe"
	}
	alphaBin := "alpha-ls" + binSuffix
	betaBin := "beta-ls" + binSuffix
	gammaBin := "gamma-ls" + binSuffix

	alphaZip := makeLSPTestZip(t, alphaBin, bytes.Repeat([]byte("ALPHA"), 2048))
	betaZip := makeLSPTestZip(t, betaBin, bytes.Repeat([]byte("BETA"), 1024))
	gammaZip := makeLSPTestZip(t, gammaBin, bytes.Repeat([]byte("GAMMA"), 1024))

	alphaHalf := len(alphaZip) / 2
	alphaMidReached := make(chan struct{})
	alphaRelease := make(chan struct{})
	var alphaOnce sync.Once
	var betaFail atomic.Bool
	betaFail.Store(true)

	gammaStarted := make(chan struct{})
	var gammaOnce sync.Once
	var gammaBlock atomic.Bool
	gammaBlock.Store(true)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/alpha.zip":
			w.Header().Set("Content-Length", strconv.Itoa(len(alphaZip)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(alphaZip[:alphaHalf])
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			alphaOnce.Do(func() { close(alphaMidReached) })
			select {
			case <-alphaRelease:
				_, _ = w.Write(alphaZip[alphaHalf:])
			case <-r.Context().Done():
			}
		case "/beta.zip":
			if betaFail.Load() {
				http.Error(w, "simulated mirror outage", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Length", strconv.Itoa(len(betaZip)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(betaZip)
		case "/gamma.zip":
			w.Header().Set("Content-Length", strconv.Itoa(len(gammaZip)))
			w.WriteHeader(http.StatusOK)
			if gammaBlock.Load() {
				_, _ = w.Write(gammaZip[:16])
				if fl, ok := w.(http.Flusher); ok {
					fl.Flush()
				}
				gammaOnce.Do(func() { close(gammaStarted) })
				<-r.Context().Done()
				return
			}
			_, _ = w.Write(gammaZip)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	managedDir := t.TempDir()
	// Pre-install delta inside ManagedBinDir so it starts as Installed.
	deltaDir := filepath.Join(managedDir, "delta")
	if err := os.MkdirAll(deltaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	deltaBin := filepath.Join(deltaDir, "delta-ls"+binSuffix)
	if err := os.WriteFile(deltaBin, []byte("DELTA"), 0o755); err != nil {
		t.Fatal(err)
	}

	reg := lsp.NewRegistry()
	reg.Register(lsp.ServerSpec{
		ID:          "alpha",
		Name:        "AlphaLang",
		LanguageIDs: []string{"alpha"},
		Extensions:  []string{".alpha"},
		Commands:    []lsp.CommandCandidate{{Command: "alpha-ls"}},
		InstallHint: "install alpha-ls",
		Installers: []lsp.InstallStrategy{{
			ID:    "alpha-dl",
			Label: "Download Alpha",
			Kind:  lsp.InstallKindArchive,
			ResolveArchive: func(_ context.Context, _, _ string) (lsp.ArchiveDownload, error) {
				return lsp.ArchiveDownload{URL: srv.URL + "/alpha.zip", Format: "zip", BinaryRelPath: alphaBin, BinaryName: alphaBin}, nil
			},
		}},
	})
	reg.Register(lsp.ServerSpec{
		ID:          "beta",
		Name:        "BetaLang",
		LanguageIDs: []string{"beta"},
		Extensions:  []string{".beta"},
		Commands:    []lsp.CommandCandidate{{Command: "beta-ls"}},
		InstallHint: "install beta-ls",
		Installers: []lsp.InstallStrategy{{
			ID:    "beta-dl",
			Label: "Download Beta",
			Kind:  lsp.InstallKindArchive,
			ResolveArchive: func(_ context.Context, _, _ string) (lsp.ArchiveDownload, error) {
				return lsp.ArchiveDownload{URL: srv.URL + "/beta.zip", Format: "zip", BinaryRelPath: betaBin, BinaryName: betaBin}, nil
			},
		}},
	})
	reg.Register(lsp.ServerSpec{
		ID:          "gamma",
		Name:        "GammaLang",
		LanguageIDs: []string{"gamma"},
		Extensions:  []string{".gamma"},
		Commands:    []lsp.CommandCandidate{{Command: "gamma-ls"}},
		InstallHint: "install gamma-ls",
		Installers: []lsp.InstallStrategy{{
			ID:    "gamma-dl",
			Label: "Download Gamma",
			Kind:  lsp.InstallKindArchive,
			ResolveArchive: func(_ context.Context, _, _ string) (lsp.ArchiveDownload, error) {
				return lsp.ArchiveDownload{URL: srv.URL + "/gamma.zip", Format: "zip", BinaryRelPath: gammaBin, BinaryName: gammaBin}, nil
			},
		}},
	})
	reg.Register(lsp.ServerSpec{
		ID:          "delta",
		Name:        "DeltaLang",
		LanguageIDs: []string{"delta"},
		Extensions:  []string{".delta"},
		Commands:    []lsp.CommandCandidate{{Command: "delta-ls"}},
		InstallHint: "install delta-ls",
	})

	mgr := lsp.NewManager(lsp.ManagerOptions{
		Registry:      reg,
		ManagedBinDir: managedDir,
		HTTPClient:    srv.Client(),
	})

	w := newWS(t)
	w.SetLSPManager(mgr)
	w.OpenSettingsPage("Editor")
	sp := w.ActiveSettingsPane()
	if sp == nil {
		t.Fatal("expected active SettingsPane")
	}

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 1800)
	pumpUntil(t, tt, 4*time.Second, func() bool {
		return len(sp.lspDetected) == 4 && !sp.lspProbing
	})
	tt.Scroll(750, 600, 0, 1600)
	tt.Advance(50 * time.Millisecond)

	// 1. Alpha, Beta, Gamma are Missing + CanInstall; Delta is Installed with resolved path!
	if !sp.lspDetected["alpha"].CanInstall || sp.lspDetected["alpha"].Found {
		t.Fatalf("unexpected alpha detection: %+v", sp.lspDetected["alpha"])
	}
	if !sp.lspDetected["delta"].Found {
		t.Fatalf("expected delta pre-installed in ManagedBinDir: %+v", sp.lspDetected["delta"])
	}
	if !tt.HasText(deltaBin) {
		t.Fatalf("expected delta resolved binary path %q in Settings table; texts=%v", deltaBin, tt.Texts())
	}

	// 2. Click Alpha's Install icon button -> shows live InstallRunning progress + Cancel button -> completes to Installed!
	alphaInstallLabel := i18n.T("gotta.lsp.install_with", "Download Alpha")
	if err := tt.Click(alphaInstallLabel); err != nil {
		t.Fatalf("click alpha install button %q: %v", alphaInstallLabel, err)
	}
	select {
	case <-alphaMidReached:
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for alpha download midpoint")
	}
	pumpUntil(t, tt, 4*time.Second, func() bool {
		return mgr.InstallStatus("alpha").State == lsp.InstallRunning && mgr.InstallStatus("alpha").Percent >= 0
	})
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.lsp.installing_pct", mgr.InstallStatus("alpha").Percent)) {
		t.Fatalf("Settings row missing live installing percent; texts=%v", tt.Texts())
	}

	close(alphaRelease)
	pumpUntil(t, tt, 5*time.Second, func() bool {
		return sp.lspDetected["alpha"].Found && !sp.lspProbing
	})
	tt.Frame()
	wantAlphaPath := filepath.Join(managedDir, "alpha", alphaBin)
	if !strings.EqualFold(filepath.Clean(sp.lspDetected["alpha"].Command), filepath.Clean(wantAlphaPath)) {
		t.Fatalf("alpha Command = %q, want %q", sp.lspDetected["alpha"].Command, wantAlphaPath)
	}
	if !tt.HasText(sp.lspDetected["alpha"].Command) {
		t.Fatalf("Settings row missing installed alpha path %q; texts=%v", sp.lspDetected["alpha"].Command, tt.Texts())
	}

	// 3. Click Gamma's Install button -> click Cancel (×) button while running -> cancels cleanly!
	gammaInstallLabel := i18n.T("gotta.lsp.install_with", "Download Gamma")
	if err := tt.Click(gammaInstallLabel); err != nil {
		t.Fatalf("click gamma install button: %v", err)
	}
	select {
	case <-gammaStarted:
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for gamma download start")
	}
	pumpUntil(t, tt, 4*time.Second, func() bool {
		return mgr.InstallStatus("gamma").State == lsp.InstallRunning
	})
	tt.Frame()
	if err := tt.Click(i18n.T("gotta.lsp.install_cancel")); err != nil {
		t.Fatalf("click gamma cancel button: %v", err)
	}
	pumpUntil(t, tt, 4*time.Second, func() bool {
		return mgr.InstallStatus("gamma").State == lsp.InstallError
	})
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.lsp.status_install_error")) {
		t.Fatalf("cancelled gamma row missing Install error badge; texts=%v", tt.Texts())
	}

	// 4. Click Beta's Install button while HTTP 500 -> shows InstallError + Retry button -> flip to 200 & Retry!
	betaInstallLabel := i18n.T("gotta.lsp.install_with", "Download Beta")
	if err := tt.Click(betaInstallLabel); err != nil {
		t.Fatalf("click beta install button: %v", err)
	}
	pumpUntil(t, tt, 4*time.Second, func() bool {
		return mgr.InstallStatus("beta").State == lsp.InstallError
	})
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.lsp.status_install_error")) {
		t.Fatalf("failed beta row missing Install error badge; texts=%v", tt.Texts())
	}

	// Flip beta to succeed and click its Retry Install icon button!
	betaFail.Store(false)
	betaRetryLabel := i18n.T("gotta.lsp.install_retry", "Download Beta")
	if err := tt.Click(betaRetryLabel); err != nil {
		t.Fatalf("click beta retry install button %q: %v", betaRetryLabel, err)
	}
	pumpUntil(t, tt, 5*time.Second, func() bool {
		return sp.lspDetected["beta"].Found && !sp.lspProbing
	})
	tt.Frame()

	// Unblock gamma and click header Install Missing button to install remaining missing server!
	gammaBlock.Store(false)
	if err := tt.Click(i18n.T("gotta.lsp.install_missing")); err != nil {
		t.Fatalf("click Install Missing header button: %v", err)
	}
	pumpUntil(t, tt, 6*time.Second, func() bool {
		return sp.lspDetected["gamma"].Found && !w.lspBatchInstalling() && !sp.lspProbing
	})
	tt.Frame()

	// All 4 servers are now Installed — verify ZH localization renders cleanly too!
	i18n.Set(i18n.LangZH)
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.lsp.status_installed")) {
		t.Fatalf("ZH Settings table missing 已安装 badge; texts=%v", tt.Texts())
	}
}

func TestProjectExplorerMultiSolutionLoadsLSPTarget(t *testing.T) {
	if !lspFeatureEnabled {
		t.Skip("LSP temporarily disabled")
	}
	testStore(t)
	i18n.Set(i18n.LangEN)
	w := newWS(t)
	w.SetProjectManager(project.NewInMemoryManager(nil))

	// Use an offline LSP manager whose DetectFunc returns not found so we can
	// assert WorkspaceTarget gets recorded cleanly without spawning a real binary.
	lspMgr := lsp.NewManager(lsp.ManagerOptions{
		DetectFunc: func(spec lsp.ServerSpec, rootPath string) lsp.DetectedServer {
			return lsp.DetectedServer{Spec: spec, Found: false}
		},
	})
	w.SetLSPManager(lspMgr)

	dir := t.TempDir()
	mk := func(rel, body string) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mk("Main.sln", `Project("{FAE04EC0-301F-11D3-BF4B-00C04F79EFBC}") = "MainApp", "src\MainApp\MainApp.csproj", "{11111111-1111-1111-1111-111111111111}"
EndProject
`)
	mk("nested/Tools.slnx", `<Solution><Project Path="Tools/Tools.csproj" /></Solution>`)
	mk("src/MainApp/MainApp.csproj", `<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><OutputType>Exe</OutputType><TargetFramework>net9.0</TargetFramework></PropertyGroup></Project>`)
	mk("nested/Tools/Tools.csproj", `<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><OutputType>Exe</OutputType><TargetFramework>net8.0</TargetFramework></PropertyGroup></Project>`)

	w.OpenFilesDrawer()
	w.ExplorerMount(vfs.Local, dir, "")
	e := w.Explorer()
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	pumpUntil(t, tt, 3*time.Second, func() bool {
		return e.Project() != nil && len(e.Project().Solutions) == 2
	})
	tt.Frame()

	// Projects & Solutions section should auto-expand and display both solutions.
	if !tt.HasText(i18n.T("gotta.project.targets_title")) || !tt.HasText("Main.sln") || !tt.HasText("Tools.slnx") {
		t.Fatalf("expected Projects & Solutions section with Main.sln and Tools.slnx, texts=%v", tt.Texts())
	}

	// Clicking Tools.slnx loads it into projectManager & LSPManager instead of opening XML text!
	if err := tt.Click("Tools.slnx"); err != nil {
		t.Fatalf("click Tools.slnx: %v", err)
	}
	wantAbs := filepath.Join(dir, "nested", "Tools.slnx")
	pumpUntil(t, tt, 3*time.Second, func() bool {
		p := e.Project()
		return p != nil && p.SolutionFile == "nested/Tools.slnx" &&
			lsp.NormalizePath(lspMgr.WorkspaceTarget(dir, "csharp")) == lsp.NormalizePath(wantAbs)
	})
	if tb := w.ActiveTab(); tb != nil {
		if _, ep := tb.editorLeaf(); ep != nil && strings.HasSuffix(strings.ToLower(ep.ActivePath()), ".slnx") {
			t.Fatalf("clicking Tools.slnx in Projects & Solutions should load into LSP, not open XML editor: %s", ep.ActivePath())
		}
	}
}

func TestLSPDisabledHidesUIAndKeepsCommonEditorWorking(t *testing.T) {
	if lspFeatureEnabled {
		t.Skip("only applies when LSP feature is disabled")
	}
	prevLang := i18n.Current()
	i18n.Set(i18n.LangEN)
	t.Cleanup(func() { i18n.Set(prevLang) })

	testStore(t)
	// Even if a user's settings.toml previously enabled LSP, workspace forces it off.
	settings.Current().Set(func(v *settings.Values) {
		v.LSPEnabled = true
		v.LSPInlayHints = true
		v.LSPFormatOnSave = true
		v.LSPAutoStart = true
	})

	w := newWS(t)
	defer w.CloseSources()
	w.SetProjectManager(project.NewInMemoryManager(nil))

	// 1. wireEditorLSP injects nil manager and forces all LSP flags off.
	fe := &fakeLSPEditor{}
	w.wireEditorLSP(fe, func() vfs.FS { return vfs.Local })
	if fe.mgr != nil {
		t.Fatal("expected nil LSP manager when LSP feature is disabled")
	}
	if fe.enabled || fe.inlayHints || fe.formatOnSave || fe.autoStart {
		t.Fatalf("expected all LSP flags forced false, got enabled=%v inlay=%v formatOnSave=%v autoStart=%v",
			fe.enabled, fe.inlayHints, fe.formatOnSave, fe.autoStart)
	}

	// 2. LSP-only actions are ignored; non-LSP editor actions still dispatch.
	if !w.runEditorLSPAction(fe, "editor:goto-definition") || !w.runEditorLSPAction(fe, "editor:restart-lsp") {
		t.Fatal("expected LSP-only actions to be handled as no-ops")
	}
	if len(fe.calls) != 0 {
		t.Fatalf("expected zero calls for LSP-only actions, got %v", fe.calls)
	}
	for _, tc := range []struct {
		action string
		method string
	}{
		{"editor:format", "FormatDocument"},
		{"editor:document-symbols", "OpenDocumentSymbols"},
		{"editor:toggle-outline", "ToggleOutlinePanel"},
	} {
		if !w.runEditorLSPAction(fe, tc.action) {
			t.Fatalf("expected %q to be recognized", tc.action)
		}
	}
	if len(fe.calls) != 3 || fe.calls[0] != "FormatDocument" || fe.calls[1] != "OpenDocumentSymbols" || fe.calls[2] != "ToggleOutlinePanel" {
		t.Fatalf("unexpected non-LSP dispatch calls: %v", fe.calls)
	}

	// 3. Command palette omits LSP-only items and keeps non-LSP editor items.
	byID := map[string]bool{}
	for _, it := range paletteItems(w) {
		byID[it.ID] = true
	}
	for _, banned := range []string{"editor:goto-definition", "editor:find-references", "editor:rename-symbol", "editor:restart-lsp", "editor:install-lsp", "lsp:open-config"} {
		if byID[banned] {
			t.Fatalf("palette should hide %q when LSP is disabled", banned)
		}
	}
	for _, kept := range []string{"editor:format", "editor:document-symbols", "editor:toggle-outline", "editor:toggle-side-outline"} {
		if !byID[kept] {
			t.Fatalf("palette should keep %q when LSP is disabled", kept)
		}
	}

	// 4. OpenWorkspaceSymbolsPalette does nothing when disabled.
	w.OpenWorkspaceSymbolsPalette()
	if w.paletteOpen {
		t.Fatal("OpenWorkspaceSymbolsPalette should not open palette when LSP is disabled")
	}

	// 5. Explorer hides Projects & Solutions LSP targets section even for a multi-sln C# project.
	csDir := makeTempCSharpProject(t)
	w.OpenFilesDrawer()
	w.ExplorerMount(vfs.Local, csDir, "")
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	e := w.Explorer()
	pumpUntil(t, tt, 3*time.Second, func() bool {
		return e.Project() != nil && e.Project().Kind == project.KindCSharp
	})
	tt.Frame()
	if tt.HasText(i18n.T("gotta.project.targets_title")) {
		t.Fatalf("expected LSP targets panel hidden when LSP is disabled, texts=%v", tt.Texts())
	}

	// 6. Settings -> Editor hides Language Servers section.
	w.OpenSettingsPage("Editor")
	tt.Scroll(750, 600, 0, 1600)
	tt.Advance(50 * time.Millisecond)
	if tt.HasText(i18n.T("gotta.settings.cat_lsp")) {
		t.Fatalf("expected Settings -> Editor to hide LSP section when disabled, texts=%v", tt.Texts())
	}
}
