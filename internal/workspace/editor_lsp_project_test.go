package workspace

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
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
	if !strings.Contains(string(raw), "[servers.typescript]") {
		t.Fatalf("lsp.toml missing starter template comments: %s", raw)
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
