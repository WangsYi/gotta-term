// Package icons provides the app's SVG icon set. Icons are grouped
// into packs under packs/<name>/; each pack is a directory of SVGs
// using the same semantic file names (close.svg, folder.svg, …), so
// swapping icon libraries is a matter of dropping a new pack dir and
// calling Use. The bundled pack is Lucide (ISC license,
// lucide-icons/lucide) plus Simple Icons brand glyphs for file types
// (CC0) and three Lucide fallbacks for brands Simple Icons lacks.
package icons

import (
	"embed"
	"path/filepath"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"
)

//go:embed packs/lucide packs/lucide/file_type packs/lucide/agent
var assets embed.FS

// glyphFiles maps each exported icon to its file inside a pack.
var glyphFiles = map[string]**ui.SVG{
	"gitbranch.svg":         &GitBranch,
	"completion-folder.svg": &Folder,
	"project-folder.svg":    &ProjectFolder,
	"overflow.svg":          &More,
	"search.svg":            &Search,
	"copy.svg":              &Copy,
	"check-thick.svg":       &Check,
	"history.svg":           &History,
	"plus.svg":              &Plus,
	"close.svg":             &Close,
	"chevron.svg":           &Chevron,
	"chevron-left.svg":      &ChevStart,
	"chevron-right.svg":     &ChevEnd,
	"bookmark.svg":          &Bookmark,
	"bookmark_filled.svg":   &BookmarkFill,
	"filter-funnel.svg":     &Filter,
	"arrow-narrow-down.svg": &JumpDown,
	"arrow-up.svg":          &ArrowUp,
	"lock-unlocked-01.svg":  &Lock,
	"hamburger.svg":         &Menu,
	"grip.svg":              &Grip,
	"grip-horizontal.svg":   &GripHorizontal,
	"chevron-down.svg":      &ChevDown,
	"refresh.svg":           &Refresh,
	"locate.svg":            &Locate,
	"picture-in-picture.svg": &PiP,
	"file.svg":              &File,
	"folder.svg":            &FolderOpen,
	"trash-2.svg":           &Trash,
	"panel-left-close.svg":  &PanelLeftClose,
	"panel-right.svg":       &PanelRight,
	"panel-bottom.svg":      &PanelBottom,
	"panel-left-open.svg":   &PanelLeftOpen,
	"list-tree.svg":         &ListTree,
	"terminal.svg":          &Terminal,
	"brain.svg":             &Brain,
	"monitor.svg":           &Monitor,
	"globe.svg":             &Globe,
	"settings.svg":          &Settings,
	"sparkles.svg":          &Sparkles,
	"sun.svg":               &Sun,
	"moon.svg":              &Moon,
	"mic.svg":               &Mic,
	"activity.svg":          &Activity,
	"panel-top.svg":         &PanelTop,
	"layout-grid.svg":       &LayoutGrid,
	"columns-2.svg":         &Columns2,
	"rows-2.svg":            &Rows2,
}

var (
	GitBranch     *ui.SVG
	Folder        *ui.SVG
	ProjectFolder *ui.SVG
	More         *ui.SVG
	Search       *ui.SVG
	Copy         *ui.SVG
	Check        *ui.SVG
	History      *ui.SVG
	Plus         *ui.SVG
	Close        *ui.SVG
	Chevron      *ui.SVG
	ChevStart    *ui.SVG
	ChevEnd      *ui.SVG
	Bookmark     *ui.SVG
	BookmarkFill *ui.SVG
	Filter       *ui.SVG
	JumpDown     *ui.SVG
	ArrowUp      *ui.SVG
	Lock         *ui.SVG
	Menu           *ui.SVG
	Grip           *ui.SVG
	GripHorizontal *ui.SVG
	ChevDown       *ui.SVG
	Refresh      *ui.SVG
	Locate       *ui.SVG
	PiP          *ui.SVG
	File         *ui.SVG
	FolderOpen   *ui.SVG
	Trash        *ui.SVG
	PanelLeftClose *ui.SVG
	PanelRight     *ui.SVG
	PanelBottom    *ui.SVG
	PanelLeftOpen  *ui.SVG
	ListTree       *ui.SVG
	Terminal       *ui.SVG
	Brain          *ui.SVG
	Monitor        *ui.SVG
	Globe          *ui.SVG
	Settings       *ui.SVG
	Sparkles       *ui.SVG
	Sun            *ui.SVG
	Moon           *ui.SVG
	Mic            *ui.SVG
	Activity       *ui.SVG
	PanelTop       *ui.SVG
	LayoutGrid     *ui.SVG
	Columns2       *ui.SVG
	Rows2          *ui.SVG
)

var parsed sync.Map // pack/name → *ui.SVG

func load(name string) *ui.SVG {
	key := pack + "/" + name
	if v, ok := parsed.Load(key); ok {
		return v.(*ui.SVG)
	}
	data, err := assets.ReadFile("packs/" + key)
	if err != nil {
		return nil
	}
	s := ui.MustParseSVG(data)
	v, _ := parsed.LoadOrStore(key, s)
	return v.(*ui.SVG)
}

var pack = "lucide"

// Packs lists the icon sets embedded in the binary.
func Packs() []string {
	dirs, _ := assets.ReadDir("packs")
	out := make([]string, 0, len(dirs))
	for _, d := range dirs {
		if d.IsDir() {
			out = append(out, d.Name())
		}
	}
	return out
}

// Pack is the active icon set's name.
func Pack() string { return pack }

// Use switches the icon set to packs/<name> (the dir must exist and
// follow the semantic file names) and refreshes every exported icon.
// Adding another pack is just a new directory under packs/.
func Use(name string) {
	if _, err := assets.ReadDir("packs/" + name); err != nil {
		return
	}
	pack = name
	for file, dst := range glyphFiles {
		*dst = load(file)
	}
}

func init() { Use("lucide") }

// fileTypes maps a file extension to a file_type glyph in the active
// pack; the + prefix names a pack-root glyph instead (the .sh terminal
// icon). file_type glyphs render their own colors via ui.Image —
// everything except markdown, which is tinted so it reads on any theme.
var fileTypes = map[string]string{
	"rs": "rust", "json": "json", "ts": "typescript", "tsx": "typescript",
	"js": "javascript", "jsx": "javascript", "py": "python",
	"cpp": "cpp", "hpp": "cpp", "go": "go", "md": "markdown",
	"sh": "+terminal", "kt": "kotlin", "kts": "kotlin", "php": "php",
	"pl": "perl", "pm": "perl", "c": "c", "h": "c",
	"pyx": "cython", "pxd": "cython", "swf": "flash", "wasm": "wasm",
	"zig": "zig", "sql": "sql", "ng": "angular", "ngml": "angular",
	"tf": "terraform", "tfvars": "terraform", "hcl": "terraform",
}

// ForFile returns a file-type SVG for known extensions, else the
// generic file icon; expanded picks the open folder for directories.
// Colored reports whether the SVG carries its own colors (ui.Image)
// or should be tinted (ui.Icon).
func ForFile(path string, dir, expanded bool) (s *ui.SVG, colored bool) {
	if dir {
		if expanded {
			return load("folder.svg"), false
		}
		return load("folder-closed.svg"), false
	}
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(path), "."))
	if name, ok := fileTypes[ext]; ok {
		if strings.HasPrefix(name, "+") {
			return load(name[1:] + ".svg"), false
		}
		// Near-black brand glyphs would disappear on dark themes.
		switch name {
		case "markdown", "json", "rust", "angular":
			return load("file_type/" + name + ".svg"), false
		}
		return load("file_type/" + name + ".svg"), true
	}
	return load("file.svg"), false
}

// ForAgent returns a monochrome SVG icon identifying an AI coding agent
// (Claude, Codex, Gemini, Pi, Cursor, Copilot, OpenCode, Kimi, Qwen, etc.),
// falling back to a generic agent glyph when no dedicated mark exists.
func ForAgent(name string) *ui.SVG {
	n := strings.ToLower(strings.TrimSpace(name))
	n = strings.TrimSuffix(n, ".exe")
	n = strings.TrimSuffix(n, ".cmd")
	n = strings.TrimSuffix(n, ".js")
	file := "default"
	switch {
	case n == "claude" || strings.HasPrefix(n, "claude"):
		file = "claude"
	case n == "codex" || strings.HasPrefix(n, "codex") || n == "openai":
		file = "codex"
	case n == "gemini" || strings.HasPrefix(n, "gemini"):
		file = "gemini"
	case n == "pi" || n == "π" || strings.HasPrefix(n, "pi-") || n == "omp" || strings.HasPrefix(n, "omp-") || n == "oh-my-pi":
		file = "pi"
	case n == "cursor" || strings.HasPrefix(n, "cursor"):
		file = "cursor"
	case strings.Contains(n, "copilot"):
		file = "github-copilot"
	case n == "opencode" || n == "open-code" || strings.HasPrefix(n, "opencode-"):
		file = "opencode"
	case n == "kimi" || strings.HasPrefix(n, "kimi"):
		file = "kimi"
	case n == "qwen" || strings.HasPrefix(n, "qwen"):
		file = "qwen"
	case n == "minimax" || n == "mcode" || strings.HasPrefix(n, "minimax") || strings.HasPrefix(n, "mcode-"):
		file = "minimax"
	case n == "cline" || strings.HasPrefix(n, "cline"):
		file = "cline"
	case n == "amp" || strings.HasPrefix(n, "amp-"):
		file = "amp"
	case n == "grok" || strings.HasPrefix(n, "grok"):
		file = "grok"
	case n == "kiro" || strings.HasPrefix(n, "kiro"):
		file = "kiro"
	case n == "devin" || strings.HasPrefix(n, "devin"):
		file = "devin"
	case n == "droid" || strings.HasPrefix(n, "droid"):
		file = "droid"
	case n == "agy" || strings.HasPrefix(n, "agy-") || n == "antigravity" || strings.HasPrefix(n, "antigravity"):
		file = "antigravity"
	}
	if s := load("agent/" + file + ".svg"); s != nil {
		return s
	}
	return load("agent/default.svg")
}
