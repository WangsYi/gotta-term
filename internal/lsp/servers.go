package lsp

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// CSharpServerSpec returns Gotta's built-in first-class C# language server
// specification supporting csharp-ls, Roslyn (Microsoft.CodeAnalysis.LanguageServer),
// and OmniSharp.
func CSharpServerSpec() ServerSpec {
	return ServerSpec{
		ID:          "csharp",
		Name:        "C#",
		LanguageIDs: []string{"csharp"},
		Extensions:  []string{".cs", ".csx", ".cake"},
		RootMarkers: []string{"*.sln", "*.slnx", "*.csproj", "global.json"},
		Commands: []CommandCandidate{
			{Command: "csharp-ls"},
			{Command: "Microsoft.CodeAnalysis.LanguageServer", Args: []string{"--stdio", "--logLevel=Information"}},
			{Command: "OmniSharp", Args: []string{"-lsp"}},
			{Command: "omnisharp", Args: []string{"-lsp"}},
		},
		InitOptions: map[string]any{
			"AutomaticWorkspaceInit": true,
		},
		InstallHint: "dotnet tool install --global csharp-ls",
		Installers:  csharpInstallStrategies(),
		FindRoot: func(filePath string) string {
			return FindRootByMarkerTiers(filePath, [][]string{
				{"*.sln", "*.slnx"},
				{"*.csproj"},
				{"global.json"},
			})
		},
		PrepareLaunch: prepareCSharpLaunch,
	}
}

// FindCSharpTargets discovers .sln/.slnx solutions and .csproj project files
// inside rootPath (checking rootPath and 1 subdirectory level for projects).
func FindCSharpTargets(rootPath string) (solution string, projects []string) {
	if rootPath == "" {
		return "", nil
	}
	entries, err := os.ReadDir(rootPath)
	if err != nil {
		return "", nil
	}

	var slns, slnxs, csprojs []string
	var subdirs []string
	for _, e := range entries {
		name := e.Name()
		full := filepath.Join(rootPath, name)
		if e.IsDir() {
			if name != ".git" && name != "bin" && name != "obj" && !strings.HasPrefix(name, ".") {
				subdirs = append(subdirs, full)
			}
			continue
		}
		switch strings.ToLower(filepath.Ext(name)) {
		case ".sln":
			slns = append(slns, full)
		case ".slnx":
			slnxs = append(slnxs, full)
		case ".csproj":
			csprojs = append(csprojs, full)
		}
	}
	sort.Strings(slns)
	sort.Strings(slnxs)
	sort.Strings(csprojs)

	if len(slns) > 0 {
		solution = slns[0]
	} else if len(slnxs) > 0 {
		solution = slnxs[0]
	}

	// If no solution and no root csproj, inspect immediate subdirectories.
	if solution == "" && len(csprojs) == 0 {
		sort.Strings(subdirs)
		for _, sub := range subdirs {
			subEntries, err := os.ReadDir(sub)
			if err != nil {
				continue
			}
			for _, se := range subEntries {
				if !se.IsDir() && strings.EqualFold(filepath.Ext(se.Name()), ".csproj") {
					csprojs = append(csprojs, filepath.Join(sub, se.Name()))
				}
			}
		}
		sort.Strings(csprojs)
	}
	return solution, csprojs
}

func isRoslynCommand(cmd string) bool {
	base := strings.ToLower(filepath.Base(cmd))
	base = strings.TrimSuffix(base, ".exe")
	base = strings.TrimSuffix(base, ".cmd")
	base = strings.TrimSuffix(base, ".bat")
	return base == "microsoft.codeanalysis.languageserver"
}

func prepareCSharpLaunch(rootPath string, resolved CommandCandidate, base LaunchAdjustment) LaunchAdjustment {
	if base.InitOptions == nil {
		base.InitOptions = map[string]any{}
	}
	if _, ok := base.InitOptions["AutomaticWorkspaceInit"]; !ok {
		base.InitOptions["AutomaticWorkspaceInit"] = true
	}

	if isRoslynCommand(resolved.Command) {
		hasStdio := false
		hasExtLogDir := false
		for _, a := range base.Command.Args {
			if a == "--stdio" {
				hasStdio = true
			}
			if strings.HasPrefix(a, "--extensionLogDirectory") {
				hasExtLogDir = true
			}
		}
		if !hasStdio {
			base.Command.Args = append(base.Command.Args, "--stdio")
		}
		if !hasExtLogDir {
			logDir := filepath.Join(os.TempDir(), "gotta-roslyn-logs")
			_ = os.MkdirAll(logDir, 0o755)
			base.Command.Args = append(base.Command.Args, "--extensionLogDirectory="+logDir)
		}

		// Roslyn LS requires explicit solution/open or project/open notifications
		// after initialize/initialized.
		sln, projects := FindCSharpTargets(rootPath)
		prevPostInit := base.PostInit
		base.PostInit = func(ctx context.Context, c *Client) error {
			if prevPostInit != nil {
				if err := prevPostInit(ctx, c); err != nil {
					return err
				}
			}
			if sln != "" {
				return c.NotifyRaw("solution/open", map[string]any{
					"solution": PathToURI(sln),
				})
			}
			if len(projects) > 0 {
				uris := make([]string, len(projects))
				for i, p := range projects {
					uris[i] = PathToURI(p)
				}
				return c.NotifyRaw("project/open", map[string]any{
					"projects": uris,
				})
			}
			return nil
		}
	}

	return base
}

// PythonServerSpec returns Gotta's built-in first-class Python language server
// specification supporting basedpyright, pyright, and pylsp with automatic
// virtualenv detection.
func PythonServerSpec() ServerSpec {
	return ServerSpec{
		ID:          "python",
		Name:        "Python",
		LanguageIDs: []string{"python"},
		Extensions:  []string{".py", ".pyi"},
		RootMarkers: []string{
			"pyproject.toml",
			"pyrightconfig.json",
			"setup.py",
			"setup.cfg",
			"requirements.txt",
			".git",
		},
		Commands: []CommandCandidate{
			{Command: "basedpyright-langserver", Args: []string{"--stdio"}},
			{Command: "pyright-langserver", Args: []string{"--stdio"}},
			{Command: "pylsp"},
		},
		Settings: map[string]any{
			"python": map[string]any{
				"analysis": map[string]any{
					"autoSearchPaths":        true,
					"useLibraryCodeForTypes": true,
					"diagnosticMode":         "openFilesOnly",
					"inlayHints": map[string]any{
						"variableTypes":       true,
						"functionReturnTypes": true,
						"callArgumentNames":   true,
					},
				},
			},
		},
		InstallHint: "pip install basedpyright (or: npm i -g pyright)",
		Installers:  pythonInstallStrategies(),
		FindRoot: func(filePath string) string {
			return FindRootByMarkerTiers(filePath, [][]string{
				{"pyproject.toml", "pyrightconfig.json", "setup.py", "setup.cfg", "requirements.txt"},
				{".git"},
			})
		},
		PrepareLaunch: preparePythonLaunch,
	}
}

// DetectPythonVenv locates a project-local (.venv, venv, env) or active
// environment (VIRTUAL_ENV, CONDA_PREFIX) Python interpreter and returns
// (pythonExecutablePath, venvRootDir).
func DetectPythonVenv(rootPath string) (pythonPath string, venvDir string) {
	candidates := make([]string, 0, 5)
	if rootPath != "" {
		candidates = append(candidates,
			filepath.Join(rootPath, ".venv"),
			filepath.Join(rootPath, "venv"),
			filepath.Join(rootPath, "env"),
		)
	}
	if v := strings.TrimSpace(os.Getenv("VIRTUAL_ENV")); v != "" {
		candidates = append(candidates, v)
	}
	if v := strings.TrimSpace(os.Getenv("CONDA_PREFIX")); v != "" {
		candidates = append(candidates, v)
	}

	relBins := []string{
		filepath.Join("Scripts", "python.exe"),
		filepath.Join("bin", "python"),
		filepath.Join("bin", "python3"),
		"python.exe",
	}
	for _, dir := range candidates {
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			continue
		}
		for _, rel := range relBins {
			p := filepath.Join(dir, rel)
			if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
				if abs, err := filepath.Abs(p); err == nil {
					p = abs
				}
				if absDir, err := filepath.Abs(dir); err == nil {
					dir = absDir
				}
				return p, dir
			}
		}
	}
	return "", ""
}

func preparePythonLaunch(rootPath string, _ CommandCandidate, base LaunchAdjustment) LaunchAdjustment {
	pyPath, venvDir := DetectPythonVenv(rootPath)
	if pyPath == "" {
		return base
	}

	pySettings := map[string]any{
		"pythonPath":             pyPath,
		"defaultInterpreterPath": pyPath,
	}
	if venvDir != "" {
		pySettings["venvPath"] = filepath.Dir(venvDir)
		pySettings["venv"] = filepath.Base(venvDir)
	}

	// Only fill defaults without overriding explicit user pythonPath config.
	if existingPy, ok := base.Settings["python"].(map[string]any); ok {
		if _, hasExplicit := existingPy["pythonPath"]; hasExplicit {
			return base
		}
	}

	overlay := map[string]any{"python": pySettings}
	base.Settings = deepMergeMap(base.Settings, overlay)
	base.InitOptions = deepMergeMap(base.InitOptions, overlay)
	return base
}

// GoServerSpec returns Gotta's built-in first-class Go language server
// specification backed by gopls with rich inlay hints and staticcheck enabled.
func GoServerSpec() ServerSpec {
	goplsSettings := map[string]any{
		"staticcheck":        true,
		"completeUnimported": true,
		"usePlaceholders":    true,
		"hints": map[string]any{
			"assignVariableTypes":    true,
			"compositeLiteralFields": true,
			"constantValues":         true,
			"functionTypeParameters": true,
			"parameterNames":         true,
			"rangeVariableTypes":     true,
		},
	}
	return ServerSpec{
		ID:          "go",
		Name:        "Go",
		LanguageIDs: []string{"go", "gomod", "gowork"},
		Extensions:  []string{".go", "go.mod", "go.work"},
		RootMarkers: []string{"go.work", "go.mod"},
		Commands: []CommandCandidate{
			{Command: "gopls", Args: []string{"serve"}},
		},
		InitOptions: cloneMapAny(goplsSettings),
		Settings: map[string]any{
			"gopls": cloneMapAny(goplsSettings),
		},
		InstallHint: "go install golang.org/x/tools/gopls@latest",
		Installers:  goInstallStrategies(),
		LanguageIDForFile: func(filePath string) string {
			switch strings.ToLower(filepath.Base(filePath)) {
			case "go.mod":
				return "gomod"
			case "go.work":
				return "gowork"
			default:
				return "go"
			}
		},
	}
}

// RustServerSpec returns Gotta's built-in first-class Rust language server
// specification backed by rust-analyzer with Cargo workspace-root resolution.
func RustServerSpec() ServerSpec {
	raSettings := map[string]any{
		"check": map[string]any{
			"command": "check",
		},
		"procMacro": map[string]any{
			"enable": true,
		},
		"inlayHints": map[string]any{
			"bindingModeHints":     map[string]any{"enable": false},
			"chainingHints":        map[string]any{"enable": true},
			"closingBraceHints":    map[string]any{"enable": true},
			"parameterHints":       map[string]any{"enable": true},
			"typeHints":            map[string]any{"enable": true},
			"lifetimeElisionHints": map[string]any{"enable": "skip_trivial"},
			"renderColons":         true,
		},
	}
	return ServerSpec{
		ID:          "rust",
		Name:        "Rust",
		LanguageIDs: []string{"rust"},
		Extensions:  []string{".rs"},
		RootMarkers: []string{"Cargo.toml"},
		Commands: []CommandCandidate{
			{Command: "rust-analyzer"},
		},
		InitOptions: cloneMapAny(raSettings),
		Settings: map[string]any{
			"rust-analyzer": cloneMapAny(raSettings),
		},
		InstallHint: "rustup component add rust-analyzer",
		Installers:  rustInstallStrategies(),
		Verify:      verifyRustAnalyzer,
		FindRoot:    FindRustWorkspaceRoot,
	}
}

// FindRustWorkspaceRoot walks ancestor directories looking for Cargo.toml
// files, preferring the outermost ancestor whose Cargo.toml declares a
// [workspace] table, and otherwise returning the nearest Cargo.toml directory.
func FindRustWorkspaceRoot(filePath string) string {
	startDir := startDirForPath(filePath)
	if startDir == "" {
		return ""
	}
	ancestors := ancestorDirs(startDir)
	nearestCargo := ""
	outerWorkspace := ""
	for _, dir := range ancestors {
		cargoPath := filepath.Join(dir, "Cargo.toml")
		data, err := os.ReadFile(cargoPath)
		if err != nil {
			continue
		}
		if nearestCargo == "" {
			nearestCargo = dir
		}
		if cargoHasWorkspaceSection(string(data)) {
			outerWorkspace = dir
		}
	}
	if outerWorkspace != "" {
		return outerWorkspace
	}
	if nearestCargo != "" {
		return nearestCargo
	}
	return startDir
}

func cargoHasWorkspaceSection(text string) bool {
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(stripTOMLComment(raw))
		if line == "[workspace]" || strings.HasPrefix(line, "[workspace.") {
			return true
		}
	}
	return false
}
