package lsp

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// CommandCandidate describes one server executable and argument list to probe.
type CommandCandidate struct {
	Command string
	Args    []string
}

// LaunchAdjustment holds mutable launch parameters that a ServerSpec's
// PrepareLaunch hook may enrich per workspace (e.g. Python virtualenv path or
// Roslyn solution/open PostInit hook).
type LaunchAdjustment struct {
	Command         CommandCandidate
	Dir             string
	WorkspaceTarget string
	Env             map[string]string
	InitOptions     map[string]any
	Settings        map[string]any
	PostInit        PostInitFunc
}

// ServerSpec declaratively describes a language server integration.
// Adding a new language requires only registering a ServerSpec (in Go or via
// lsp.toml) with zero changes to the LSP core.
type ServerSpec struct {
	ID          string
	Name        string
	LanguageIDs []string
	// Extensions matches either file extensions (".go", ".cs") or exact file
	// basenames ("go.mod", "go.work").
	Extensions []string
	// RootMarkers are filenames or filepath.Match globs ("*.sln", "go.work",
	// "pyproject.toml") evaluated in priority order while walking up ancestors.
	RootMarkers []string
	Commands    []CommandCandidate
	Env         map[string]string
	InitOptions map[string]any
	Settings    map[string]any
	InstallHint string
	Installers  []InstallStrategy
	Disabled    bool

	// Optional hooks for language-specific workspace intelligence and binary
	// verification (e.g. rejecting rustup proxy shims when a component is missing).
	Verify            func(resolvedCmd string) bool
	FindRoot          func(filePath string) string
	LanguageIDForFile func(filePath string) string
	PrepareLaunch     func(rootPath string, resolved CommandCandidate, base LaunchAdjustment) LaunchAdjustment
}

// Clone returns a deep copy of ServerSpec.
func (s ServerSpec) Clone() ServerSpec {
	cp := s
	cp.LanguageIDs = append([]string(nil), s.LanguageIDs...)
	cp.Extensions = append([]string(nil), s.Extensions...)
	cp.RootMarkers = append([]string(nil), s.RootMarkers...)
	if len(s.Commands) > 0 {
		cp.Commands = make([]CommandCandidate, len(s.Commands))
		for i, c := range s.Commands {
			cp.Commands[i] = CommandCandidate{
				Command: c.Command,
				Args:    append([]string(nil), c.Args...),
			}
		}
	}
	if len(s.Env) > 0 {
		cp.Env = make(map[string]string, len(s.Env))
		for k, v := range s.Env {
			cp.Env[k] = v
		}
	}
	cp.InitOptions = cloneMapAny(s.InitOptions)
	cp.Settings = cloneMapAny(s.Settings)
	if len(s.Installers) > 0 {
		cp.Installers = make([]InstallStrategy, len(s.Installers))
		for i, st := range s.Installers {
			cp.Installers[i] = st.Clone()
		}
	}
	return cp
}

// MatchesFile reports whether this ServerSpec handles filePath.
func (s ServerSpec) MatchesFile(filePath string) bool {
	if s.Disabled || filePath == "" {
		return false
	}
	base := filepath.Base(filePath)
	ext := strings.ToLower(filepath.Ext(base))
	for _, pat := range s.Extensions {
		if pat == "" {
			continue
		}
		if strings.HasPrefix(pat, ".") {
			if strings.EqualFold(ext, pat) {
				return true
			}
		} else if strings.EqualFold(base, pat) {
			return true
		}
	}
	return false
}

func (s ServerSpec) matchesExactFilename(filePath string) bool {
	if s.Disabled || filePath == "" {
		return false
	}
	base := filepath.Base(filePath)
	for _, pat := range s.Extensions {
		if pat != "" && !strings.HasPrefix(pat, ".") && strings.EqualFold(base, pat) {
			return true
		}
	}
	return false
}

// ResolveLanguageID returns the LSP languageId for filePath under this spec.
func (s ServerSpec) ResolveLanguageID(filePath string) string {
	if s.LanguageIDForFile != nil {
		if id := s.LanguageIDForFile(filePath); id != "" {
			return id
		}
	}
	if len(s.LanguageIDs) > 0 {
		return s.LanguageIDs[0]
	}
	return s.ID
}

// Registry is a thread-safe collection of ServerSpecs.
type Registry struct {
	mu    sync.RWMutex
	specs map[string]ServerSpec
}

// NewRegistry creates an empty Registry.
func NewRegistry() *Registry {
	return &Registry{
		specs: make(map[string]ServerSpec),
	}
}

// DefaultRegistry creates a Registry pre-populated with Gotta's built-in
// first-class language servers: C#, Python, Go, and Rust.
func DefaultRegistry() *Registry {
	r := NewRegistry()
	r.Register(CSharpServerSpec())
	r.Register(PythonServerSpec())
	r.Register(GoServerSpec())
	r.Register(RustServerSpec())
	return r
}

// DefaultRegistryWithUserConfig loads DefaultRegistry and applies user
// overrides/additions from lsp.toml (via internal/config.Dir()) if present.
// If lsp.toml does not exist, it returns the default registry and a nil error.
func DefaultRegistryWithUserConfig() (*Registry, error) {
	r := DefaultRegistry()
	cfg, err := LoadUserConfig()
	if err != nil {
		return r, err
	}
	if cfg != nil {
		cfg.ApplyToRegistry(r)
	}
	return r, nil
}

// Register adds or replaces a ServerSpec keyed by spec.ID.
func (r *Registry) Register(spec ServerSpec) {
	if spec.ID == "" {
		return
	}
	r.mu.Lock()
	r.specs[spec.ID] = spec.Clone()
	r.mu.Unlock()
}

// Unregister removes a ServerSpec by ID.
func (r *Registry) Unregister(id string) {
	r.mu.Lock()
	delete(r.specs, id)
	r.mu.Unlock()
}

// Get retrieves a copy of the ServerSpec with the given ID.
func (r *Registry) Get(id string) (ServerSpec, bool) {
	r.mu.RLock()
	spec, ok := r.specs[id]
	r.mu.RUnlock()
	if !ok {
		return ServerSpec{}, false
	}
	return spec.Clone(), true
}

// All returns all registered ServerSpecs sorted deterministically by ID.
func (r *Registry) All() []ServerSpec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	keys := sortedMapKeys(r.specs)
	out := make([]ServerSpec, 0, len(keys))
	for _, k := range keys {
		out = append(out, r.specs[k].Clone())
	}
	return out
}

// MatchFile finds the first enabled ServerSpec matching filePath, preferring
// exact basename matches (e.g. "go.mod") over extension matches.
func (r *Registry) MatchFile(filePath string) (ServerSpec, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	keys := sortedMapKeys(r.specs)
	// Pass 1: exact filename matches.
	for _, k := range keys {
		spec := r.specs[k]
		if spec.matchesExactFilename(filePath) {
			return spec.Clone(), true
		}
	}
	// Pass 2: extension matches.
	for _, k := range keys {
		spec := r.specs[k]
		if spec.MatchesFile(filePath) {
			return spec.Clone(), true
		}
	}
	return ServerSpec{}, false
}

// MatchLanguage finds an enabled ServerSpec advertising langID.
func (r *Registry) MatchLanguage(langID string) (ServerSpec, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	keys := sortedMapKeys(r.specs)
	for _, k := range keys {
		spec := r.specs[k]
		if spec.Disabled {
			continue
		}
		if strings.EqualFold(spec.ID, langID) {
			return spec.Clone(), true
		}
		for _, lid := range spec.LanguageIDs {
			if strings.EqualFold(lid, langID) {
				return spec.Clone(), true
			}
		}
	}
	return ServerSpec{}, false
}

// LanguageID returns the LSP languageId for filePath, consulting registered
// specs first and falling back to common language mappings.
func (r *Registry) LanguageID(filePath string) string {
	if spec, ok := r.MatchFile(filePath); ok {
		return spec.ResolveLanguageID(filePath)
	}
	return fallbackLanguageID(filePath)
}

// FindRoot determines the workspace root directory for filePath under spec.
func (r *Registry) FindRoot(spec ServerSpec, filePath string) string {
	if abs, err := filepath.Abs(filePath); err == nil {
		filePath = abs
	}
	if spec.FindRoot != nil {
		if root := spec.FindRoot(filePath); root != "" {
			return filepath.Clean(root)
		}
	}
	return FindRootByMarkers(filePath, spec.RootMarkers)
}

// FindRootByMarkers walks ancestor directories from filePath and returns the
// nearest ancestor matching the highest-priority marker in markers. Markers may
// be literal names ("go.work", ".git") or glob patterns ("*.sln", "*.csproj").
func FindRootByMarkers(filePath string, markers []string) string {
	tiers := make([][]string, 0, len(markers))
	for _, m := range markers {
		if m != "" {
			tiers = append(tiers, []string{m})
		}
	}
	return FindRootByMarkerTiers(filePath, tiers)
}

// FindRootByMarkerTiers evaluates marker tiers in priority order; within each
// tier it returns the nearest ancestor directory matching any marker in that tier.
func FindRootByMarkerTiers(filePath string, tiers [][]string) string {
	startDir := startDirForPath(filePath)
	if startDir == "" {
		return ""
	}
	ancestors := ancestorDirs(startDir)
	for _, tier := range tiers {
		for _, dir := range ancestors {
			for _, marker := range tier {
				if marker != "" && dirHasMarker(dir, marker) {
					return dir
				}
			}
		}
	}
	return startDir
}

func startDirForPath(filePath string) string {
	if filePath == "" {
		return ""
	}
	clean := filepath.Clean(filePath)
	if info, err := os.Stat(clean); err == nil && info.IsDir() {
		return clean
	}
	return filepath.Dir(clean)
}

func ancestorDirs(dir string) []string {
	var dirs []string
	cur := filepath.Clean(dir)
	for {
		dirs = append(dirs, cur)
		parent := filepath.Dir(cur)
		if parent == cur || parent == "" {
			break
		}
		cur = parent
	}
	return dirs
}

func dirHasMarker(dir, marker string) bool {
	if strings.ContainsAny(marker, "*?[") {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return false
		}
		// Match case-insensitively on extension globs (e.g. *.sln / *.SLN).
		patLower := strings.ToLower(marker)
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		sort.Strings(names)
		for _, name := range names {
			if matched, err := filepath.Match(patLower, strings.ToLower(name)); err == nil && matched {
				return true
			}
		}
		return false
	}
	_, err := os.Stat(filepath.Join(dir, marker))
	return err == nil
}

func fallbackLanguageID(filePath string) string {
	base := strings.ToLower(filepath.Base(filePath))
	switch base {
	case "go.mod":
		return "gomod"
	case "go.work":
		return "gowork"
	case "dockerfile":
		return "dockerfile"
	case "makefile":
		return "makefile"
	}
	switch strings.ToLower(filepath.Ext(base)) {
	case ".go":
		return "go"
	case ".rs":
		return "rust"
	case ".py", ".pyi":
		return "python"
	case ".cs", ".csx", ".cake":
		return "csharp"
	case ".ts":
		return "typescript"
	case ".tsx":
		return "typescriptreact"
	case ".js", ".mjs", ".cjs":
		return "javascript"
	case ".jsx":
		return "javascriptreact"
	case ".c", ".h":
		return "c"
	case ".cc", ".cpp", ".cxx", ".hpp", ".hh":
		return "cpp"
	case ".java":
		return "java"
	case ".zig":
		return "zig"
	case ".json", ".jsonc":
		return "json"
	case ".toml":
		return "toml"
	case ".yaml", ".yml":
		return "yaml"
	case ".md":
		return "markdown"
	case ".html", ".htm":
		return "html"
	case ".css":
		return "css"
	case ".sh", ".bash":
		return "shellscript"
	case ".ps1":
		return "powershell"
	default:
		return "plaintext"
	}
}
