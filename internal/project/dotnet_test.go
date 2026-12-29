package project

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"gotta/internal/vfs"
)

func TestDotNetAnalyzer_SlnAndCSProj_MemFS(t *testing.T) {
	fsys := vfs.NewMemFS()
	root := "/repo/Acme"
	fsys.AddDir(root,
		vfs.Entry{Name: "src", Dir: true},
		vfs.Entry{Name: "tests", Dir: true},
	)
	fsys.AddDir(root+"/src",
		vfs.Entry{Name: "Acme.Cli", Dir: true},
		vfs.Entry{Name: "Acme.Web", Dir: true},
		vfs.Entry{Name: "Acme.Core", Dir: true},
	)
	fsys.AddDir(root + "/src/Acme.Cli")
	fsys.AddDir(root + "/src/Acme.Web")
	fsys.AddDir(root + "/src/Acme.Core")
	fsys.AddDir(root+"/tests",
		vfs.Entry{Name: "Acme.Tests", Dir: true},
	)
	fsys.AddDir(root + "/tests/Acme.Tests")

	slnContent := "\xef\xbb\xbfMicrosoft Visual Studio Solution File, Format Version 12.00\r\n" +
		"# Visual Studio Version 17\r\n" +
		`Project("{FAE04EC0-301F-11D3-BF4B-00C04F79EFBC}") = "Acme.Cli", "src\Acme.Cli\Acme.Cli.csproj", "{11111111-1111-1111-1111-111111111111}"` + "\r\n" +
		"EndProject\r\n" +
		`Project("{9A19103F-16F7-4668-BE54-9A1E7A4F7556}") = "Acme.Web", "src\Acme.Web\Acme.Web.csproj", "{22222222-2222-2222-2222-222222222222}"` + "\r\n" +
		"EndProject\r\n" +
		`Project("{FAE04EC0-301F-11D3-BF4B-00C04F79EFBC}") = "Acme.Core", "src\Acme.Core\Acme.Core.csproj", "{33333333-3333-3333-3333-333333333333}"` + "\r\n" +
		"EndProject\r\n" +
		`Project("{FAE04EC0-301F-11D3-BF4B-00C04F79EFBC}") = "Acme.Tests", "tests\Acme.Tests\Acme.Tests.csproj", "{44444444-4444-4444-4444-444444444444}"` + "\r\n" +
		"EndProject\r\n" +
		`Project("{2150E333-8FDC-42A3-9474-1A3956D46DE8}") = "Solution Items", "Solution Items", "{55555555-5555-5555-5555-555555555555}"` + "\r\n" +
		"\tProjectSection(SolutionItems) = preProject\r\n" +
		"\t\tREADME.md = README.md\r\n" +
		"\tEndProjectSection\r\n" +
		"EndProject\r\n"
	fsys.AddFile(root+"/Acme.sln", slnContent)

	fsys.AddFile(root+"/src/Acme.Cli/Acme.Cli.csproj", `<Project Sdk="Microsoft.NET.Sdk">
  <PropertyGroup>
    <OutputType>Exe</OutputType>
    <TargetFramework>net9.0</TargetFramework>
    <Version>2.1.0</Version>
  </PropertyGroup>
  <ItemGroup>
    <PackageReference Include="Spectre.Console" Version="0.49.1" />
    <ProjectReference Include="..\Acme.Core\Acme.Core.csproj" />
  </ItemGroup>
</Project>`)

	fsys.AddFile(root+"/src/Acme.Web/Acme.Web.csproj", `<Project Sdk="Microsoft.NET.Sdk.Web">
  <PropertyGroup>
    <TargetFramework>net9.0</TargetFramework>
  </PropertyGroup>
  <ItemGroup>
    <ProjectReference Include="..\Acme.Core\Acme.Core.csproj" />
  </ItemGroup>
</Project>`)

	fsys.AddFile(root+"/src/Acme.Core/Acme.Core.csproj", `<Project Sdk="Microsoft.NET.Sdk">
  <PropertyGroup>
    <TargetFrameworks>net8.0;net9.0</TargetFrameworks>
  </PropertyGroup>
  <ItemGroup>
    <PackageReference Include="Newtonsoft.Json">
      <Version>13.0.3</Version>
    </PackageReference>
  </ItemGroup>
</Project>`)

	fsys.AddFile(root+"/tests/Acme.Tests/Acme.Tests.csproj", `<Project Sdk="Microsoft.NET.Sdk">
  <PropertyGroup>
    <TargetFramework>net9.0</TargetFramework>
    <IsTestProject>true</IsTestProject>
  </PropertyGroup>
  <ItemGroup>
    <PackageReference Include="Microsoft.NET.Test.Sdk" Version="17.11.1" />
    <PackageReference Include="xunit" Version="2.9.2" />
    <ProjectReference Include="..\..\src\Acme.Core\Acme.Core.csproj" />
  </ItemGroup>
</Project>`)

	reg := DefaultRegistry()
	a := reg.Analyze(context.Background(), fsys, root)
	if a.Kind != KindCSharp {
		t.Fatalf("expected kind %q, got %q", KindCSharp, a.Kind)
	}
	if a.Name != "Acme" {
		t.Errorf("expected name Acme, got %q", a.Name)
	}
	if a.SolutionFile != "Acme.sln" {
		t.Errorf("expected SolutionFile Acme.sln, got %q", a.SolutionFile)
	}
	// Solution folder must be filtered out: exactly 4 real projects.
	if len(a.SubProjects) != 4 {
		t.Fatalf("expected 4 subprojects (solution folder filtered), got %d: %+v", len(a.SubProjects), a.SubProjects)
	}

	byName := map[string]SubProject{}
	for _, sp := range a.SubProjects {
		byName[sp.Name] = sp
	}

	cli := byName["Acme.Cli"]
	if cli.OutputType != "Exe" || cli.TargetFramework != "net9.0" || cli.Version != "2.1.0" {
		t.Errorf("unexpected Acme.Cli: %+v", cli)
	}
	if !slices.Contains(cli.Dependencies, "Spectre.Console@0.49.1") {
		t.Errorf("expected Spectre.Console dep, got %v", cli.Dependencies)
	}
	if !slices.Contains(cli.ProjectRefs, "src/Acme.Core/Acme.Core.csproj") {
		t.Errorf("expected resolved ProjectRef to Acme.Core, got %v", cli.ProjectRefs)
	}

	web := byName["Acme.Web"]
	if web.OutputType != "Exe" {
		t.Errorf("expected Microsoft.NET.Sdk.Web project to be classified Exe, got %q", web.OutputType)
	}

	core := byName["Acme.Core"]
	if core.OutputType != "Library" || core.TargetFramework != "net8.0;net9.0" {
		t.Errorf("unexpected Acme.Core: %+v", core)
	}
	if !slices.Contains(core.Dependencies, "Newtonsoft.Json@13.0.3") {
		t.Errorf("expected nested Version PackageReference parsed, got %v", core.Dependencies)
	}

	tests := byName["Acme.Tests"]
	if tests.OutputType != "Test" {
		t.Errorf("expected Acme.Tests OutputType Test, got %q", tests.OutputType)
	}
	if !slices.Contains(tests.ProjectRefs, "src/Acme.Core/Acme.Core.csproj") {
		t.Errorf("expected resolved ../../src ProjectRef, got %v", tests.ProjectRefs)
	}

	// Check TFMs collected as Environments.
	var envNames []string
	for _, e := range a.Environments {
		envNames = append(envNames, e.Name)
	}
	if !slices.Contains(envNames, "net9.0") || !slices.Contains(envNames, "net8.0") {
		t.Errorf("expected net8.0 and net9.0 environments, got %v", envNames)
	}

	// Verify generated tasks.
	taskCmds := map[string]string{}
	for _, tk := range a.Tasks {
		taskCmds[tk.ID] = tk.CommandLine()
	}
	wantTasks := map[string]string{
		"dotnet:build":           "dotnet build Acme.sln",
		"dotnet:test":            "dotnet test Acme.sln",
		"dotnet:restore":         "dotnet restore Acme.sln",
		"dotnet:clean":           "dotnet clean Acme.sln",
		"dotnet:format":          "dotnet format Acme.sln",
		"dotnet:run:Acme.Cli":    "dotnet run --project src/Acme.Cli/Acme.Cli.csproj",
		"dotnet:run:Acme.Web":    "dotnet run --project src/Acme.Web/Acme.Web.csproj",
		"dotnet:test:Acme.Tests": "dotnet test tests/Acme.Tests/Acme.Tests.csproj",
	}
	for id, want := range wantTasks {
		if got := taskCmds[id]; got != want {
			t.Errorf("task %s: got %q, want %q", id, got, want)
		}
	}
}

func TestDotNetAnalyzer_SlnxXML(t *testing.T) {
	fsys := vfs.NewMemFS()
	root := "/repo/ModernApp"
	fsys.AddDir(root, vfs.Entry{Name: "App", Dir: true}, vfs.Entry{Name: "App.Tests", Dir: true})
	fsys.AddDir(root + "/App")
	fsys.AddDir(root + "/App.Tests")

	fsys.AddFile(root+"/ModernApp.slnx", `<Solution>
  <Folder Name="/src/">
    <Project Path="App/App.csproj" />
  </Folder>
  <Project Path="App.Tests/App.Tests.csproj" />
</Solution>`)
	fsys.AddFile(root+"/App/App.csproj", `<Project Sdk="Microsoft.NET.Sdk">
  <PropertyGroup>
    <OutputType>Exe</OutputType>
    <TargetFramework>net9.0</TargetFramework>
  </PropertyGroup>
</Project>`)
	// Test project identified solely by xunit PackageReference (without IsTestProject).
	fsys.AddFile(root+"/App.Tests/App.Tests.csproj", `<Project Sdk="Microsoft.NET.Sdk">
  <PropertyGroup>
    <TargetFramework>net9.0</TargetFramework>
  </PropertyGroup>
  <ItemGroup>
    <PackageReference Include="xunit" Version="2.9.0" />
  </ItemGroup>
</Project>`)

	a, ok := (DotNetAnalyzer{}).Analyze(context.Background(), fsys, root)
	if !ok {
		t.Fatal("expected DotNetAnalyzer to match .slnx")
	}
	if a.SolutionFile != "ModernApp.slnx" {
		t.Errorf("expected ModernApp.slnx, got %q", a.SolutionFile)
	}
	if len(a.SubProjects) != 2 {
		t.Fatalf("expected 2 subprojects, got %d", len(a.SubProjects))
	}
	if a.SubProjects[0].OutputType != "Exe" || a.SubProjects[1].OutputType != "Test" {
		t.Errorf("unexpected subproject output types: %+v", a.SubProjects)
	}
}

func TestDotNetAnalyzer_OneLevelDeepAndLocalTempDir(t *testing.T) {
	dir := t.TempDir()
	subDir := filepath.Join(dir, "ConsoleApp")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	csproj := `<Project Sdk="Microsoft.NET.Sdk">
  <PropertyGroup>
    <OutputType>Exe</OutputType>
    <TargetFramework>net8.0</TargetFramework>
  </PropertyGroup>
</Project>`
	if err := os.WriteFile(filepath.Join(subDir, "ConsoleApp.csproj"), []byte(csproj), 0o644); err != nil {
		t.Fatal(err)
	}

	a := DefaultRegistry().Analyze(context.Background(), vfs.Local, dir)
	if a.Kind != KindCSharp {
		t.Fatalf("expected 1-level-deep csproj detection, got %q", a.Kind)
	}
	if len(a.SubProjects) != 1 || a.SubProjects[0].Path != "ConsoleApp/ConsoleApp.csproj" {
		t.Fatalf("unexpected subprojects: %+v", a.SubProjects)
	}
}

func TestDotNetAnalyzer_DoesNotHijackGoRepoWithSubfolderCSProj(t *testing.T) {
	fsys := vfs.NewMemFS()
	root := "/repo/go-with-sample"
	fsys.AddDir(root, vfs.Entry{Name: "examples", Dir: true})
	fsys.AddDir(root + "/examples")
	fsys.AddFile(root+"/go.mod", "module example.com/mygo\n\ngo 1.24.0\n")
	fsys.AddFile(root+"/examples/Sample.csproj", `<Project Sdk="Microsoft.NET.Sdk"></Project>`)

	a := DefaultRegistry().Analyze(context.Background(), fsys, root)
	if a.Kind != KindGo {
		t.Fatalf("expected Go repo not to be hijacked by nested .csproj, got %q", a.Kind)
	}
}

func TestDotNetAnalyzer_MultipleNestedSolutionsAndSwitch(t *testing.T) {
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
	mk("Root.sln", `Project("{FAE04EC0-301F-11D3-BF4B-00C04F79EFBC}") = "RootApp", "src\RootApp\RootApp.csproj", "{11111111-1111-1111-1111-111111111111}"
EndProject
`)
	mk("nested/Sub.slnx", `<Solution>
  <Project Path="SubApp/SubApp.csproj" />
</Solution>`)
	mk("src/RootApp/RootApp.csproj", `<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><OutputType>Exe</OutputType><TargetFramework>net9.0</TargetFramework></PropertyGroup></Project>`)
	mk("nested/SubApp/SubApp.csproj", `<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><OutputType>Exe</OutputType><TargetFramework>net8.0</TargetFramework></PropertyGroup></Project>`)
	mk("bin/Fake.sln", "")

	mgr := NewInMemoryManager(nil)
	proj, err := mgr.Open(context.Background(), TargetLocal, dir, vfs.Local)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if len(proj.Solutions) != 2 || proj.Solutions[0] != "Root.sln" || proj.Solutions[1] != "nested/Sub.slnx" {
		t.Fatalf("Solutions = %v, want [Root.sln nested/Sub.slnx]", proj.Solutions)
	}
	if proj.SolutionFile != "Root.sln" {
		t.Fatalf("default SolutionFile = %q, want Root.sln", proj.SolutionFile)
	}

	updated, err := mgr.SetActiveSolution(context.Background(), proj.ID, "nested/Sub.slnx", vfs.Local)
	if err != nil {
		t.Fatalf("SetActiveSolution: %v", err)
	}
	if updated.SolutionFile != "nested/Sub.slnx" {
		t.Fatalf("updated SolutionFile = %q, want nested/Sub.slnx", updated.SolutionFile)
	}
	if len(updated.SubProjects) < 1 || updated.SubProjects[0].Path != "nested/SubApp/SubApp.csproj" {
		t.Fatalf("expected nested/SubApp first after switching to nested/Sub.slnx, got %+v", updated.SubProjects)
	}
	if len(updated.Solutions) != 2 {
		t.Fatalf("expected full Solutions list preserved, got %v", updated.Solutions)
	}
}
