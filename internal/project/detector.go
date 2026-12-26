package project

import (
	"context"
	"path"
	"sort"
	"strings"
	"sync"

	"gotta/internal/vfs"
)

// Analyzer inspects a project root on a vfs.FS and produces a structured
// Analysis when it recognizes the project ecosystem.
type Analyzer interface {
	ID() string
	Priority() int
	Analyze(ctx context.Context, fsys vfs.FS, root string) (*Analysis, bool)
}

// Registry maintains a priority-ordered set of project Analyzers. Future
// ecosystems (Node/TS, CMake, Maven/Gradle, etc.) register via Register.
type Registry struct {
	mu        sync.RWMutex
	analyzers []Analyzer
}

// NewRegistry builds a Registry with the given analyzers sorted by descending Priority.
func NewRegistry(analyzers ...Analyzer) *Registry {
	r := &Registry{}
	for _, a := range analyzers {
		r.Register(a)
	}
	return r
}

// DefaultRegistry returns a new Registry pre-populated with Gotta's built-in
// C#/.NET, Rust, Go, and Python analyzers.
func DefaultRegistry() *Registry {
	return NewRegistry(
		DotNetAnalyzer{},
		RustAnalyzer{},
		GoAnalyzer{},
		PythonAnalyzer{},
	)
}

// Register adds or replaces an Analyzer by ID and keeps the list sorted by
// descending Priority (tie-broken by ascending ID).
func (r *Registry) Register(a Analyzer) {
	if a == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	id := a.ID()
	replaced := false
	for i, existing := range r.analyzers {
		if existing.ID() == id {
			r.analyzers[i] = a
			replaced = true
			break
		}
	}
	if !replaced {
		r.analyzers = append(r.analyzers, a)
	}
	sort.SliceStable(r.analyzers, func(i, j int) bool {
		if r.analyzers[i].Priority() != r.analyzers[j].Priority() {
			return r.analyzers[i].Priority() > r.analyzers[j].Priority()
		}
		return r.analyzers[i].ID() < r.analyzers[j].ID()
	})
}

// Unregister removes an Analyzer by ID.
func (r *Registry) Unregister(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, a := range r.analyzers {
		if a.ID() == id {
			r.analyzers = append(r.analyzers[:i], r.analyzers[i+1:]...)
			return
		}
	}
}

// Analyzers returns a snapshot of the registered analyzers in priority order.
func (r *Registry) Analyzers() []Analyzer {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Analyzer, len(r.analyzers))
	copy(out, r.analyzers)
	return out
}

// Analyze runs registered analyzers in priority order and returns the highest-priority
// match. If no analyzer recognizes the directory, it returns a Generic Analysis.
func (r *Registry) Analyze(ctx context.Context, fsys vfs.FS, root string) *Analysis {
	if ctx == nil {
		ctx = context.Background()
	}
	if fsys == nil {
		fsys = vfs.Local
	}
	root = fsys.Clean(root)
	for _, a := range r.Analyzers() {
		if ctx.Err() != nil {
			break
		}
		if res, ok := a.Analyze(ctx, fsys, root); ok && res != nil {
			if res.Name == "" {
				res.Name = fallbackProjectName(fsys, root)
			}
			if res.Kind == "" {
				res.Kind = KindGeneric
			}
			if res.KindLabel == "" {
				res.KindLabel = res.Kind.Label()
			}
			return res
		}
	}
	return &Analysis{
		Kind:      KindGeneric,
		KindLabel: KindGeneric.Label(),
		Name:      fallbackProjectName(fsys, root),
	}
}

// AnalyzeAll runs every registered analyzer against root and returns all
// matching analyses in priority order (useful for polyglot repositories).
func (r *Registry) AnalyzeAll(ctx context.Context, fsys vfs.FS, root string) []*Analysis {
	if ctx == nil {
		ctx = context.Background()
	}
	if fsys == nil {
		fsys = vfs.Local
	}
	root = fsys.Clean(root)
	var out []*Analysis
	for _, a := range r.Analyzers() {
		if ctx.Err() != nil {
			break
		}
		if res, ok := a.Analyze(ctx, fsys, root); ok && res != nil {
			if res.Name == "" {
				res.Name = fallbackProjectName(fsys, root)
			}
			if res.KindLabel == "" {
				res.KindLabel = res.Kind.Label()
			}
			out = append(out, res)
		}
	}
	return out
}

func fallbackProjectName(fsys vfs.FS, root string) string {
	base := fsys.Base(root)
	if base == "" || base == "." || base == "/" || base == `\` {
		return root
	}
	return base
}

// Shared VFS helpers used by built-in analyzers.

func stripBOM(s string) string {
	return strings.TrimPrefix(s, "\xef\xbb\xbf")
}

func readTextFile(fsys vfs.FS, p string) (string, bool) {
	b, err := fsys.Read(p)
	if err != nil {
		return "", false
	}
	return stripBOM(string(b)), true
}

func statExists(fsys vfs.FS, p string) (vfs.Entry, bool) {
	e, err := fsys.Stat(p)
	if err != nil {
		return vfs.Entry{}, false
	}
	return e, true
}

// joinRel splits rel on both '/' and '\' and joins onto root using fsys.Join,
// ensuring Windows-style relative paths (e.g. from .sln/.csproj) resolve on
// POSIX, WSL, SSH, and MemFS filesystems alike.
func joinRel(fsys vfs.FS, root, rel string) string {
	rel = strings.ReplaceAll(rel, `\`, "/")
	rel = path.Clean(rel)
	if rel == "." || rel == "" {
		return fsys.Clean(root)
	}
	parts := strings.Split(rel, "/")
	elems := make([]string, 0, 1+len(parts))
	elems = append(elems, root)
	for _, seg := range parts {
		if seg == "" || seg == "." {
			continue
		}
		elems = append(elems, seg)
	}
	return fsys.Join(elems...)
}

func cleanRelSlash(p string) string {
	p = strings.ReplaceAll(strings.TrimSpace(p), `\`, "/")
	c := path.Clean(p)
	c = strings.TrimPrefix(c, "./")
	if c == "" {
		return "."
	}
	return c
}

// defaultSkipDirs are VCS, dependency, and build output directories ignored by
// analyzers and project search.
var defaultSkipDirs = map[string]bool{
	".git":          true,
	".hg":           true,
	".svn":          true,
	"bin":           true,
	"obj":           true,
	"target":        true,
	"node_modules":  true,
	".venv":         true,
	"venv":          true,
	"env":           true,
	"__pycache__":   true,
	".vs":           true,
	".idea":         true,
	".pytest_cache": true,
	".mypy_cache":   true,
	".ruff_cache":   true,
}

func isDefaultSkipDir(name string) bool {
	return defaultSkipDirs[strings.ToLower(name)]
}

func hasCompetingRootMarker(entries []vfs.Entry) bool {
	for _, e := range entries {
		if e.Dir {
			continue
		}
		switch strings.ToLower(e.Name) {
		case "go.mod", "go.work", "cargo.toml", "pyproject.toml", "requirements.txt", "setup.py", "pipfile", "package.json":
			return true
		}
	}
	return false
}
