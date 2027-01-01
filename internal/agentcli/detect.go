package agentcli

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// DetectedAgent holds one catalog entry alongside its local/remote detection
// state, probed CLI version, and Gotta skill installation status.
type DetectedAgent struct {
	Preset         Preset `json:"preset"`
	Installed      bool   `json:"installed"`
	Path           string `json:"path,omitempty"`
	RealPath       string `json:"real_path,omitempty"`
	Version        string `json:"version,omitempty"`
	InstallMethod  string `json:"install_method,omitempty"`
	InstallPackage string `json:"install_package,omitempty"`
	SkillInstalled bool   `json:"skill_installed,omitempty"`
	SkillCurrent   bool   `json:"skill_current,omitempty"`
}

// DetectLocal scans PATH and common user/npm/scoop/cargo bin directories for
// installed coding-agent CLIs without spawning external subprocesses.
func DetectLocal(ctx context.Context) []DetectedAgent {
	return DetectInDirs(ctx, searchDirs())
}

// DetectInDirs detects catalog presets using explicit search directories
// (intended for deterministic unit tests as well as DetectLocal).
func DetectInDirs(ctx context.Context, dirs []string) []DetectedAgent {
	cat := Catalog()
	out := make([]DetectedAgent, 0, len(cat))
	for _, p := range cat {
		if ctx != nil && ctx.Err() != nil {
			break
		}
		found := findBinary(dirs, p.Binaries)
		out = append(out, DetectedAgent{
			Preset:    p,
			Installed: found != "",
			Path:      found,
		})
	}
	return out
}

// ResolvePreset finds a preset by id and locates its executable if installed.
func ResolvePreset(id string) (DetectedAgent, bool) {
	p, ok := FindPreset(strings.ToLower(strings.TrimSpace(id)))
	if !ok {
		return DetectedAgent{}, false
	}
	path := findBinary(searchDirs(), p.Binaries)
	return DetectedAgent{
		Preset:    p,
		Installed: path != "",
		Path:      path,
	}, true
}

func searchDirs() []string {
	seen := map[string]struct{}{}
	var dirs []string
	add := func(d string) {
		d = strings.TrimSpace(d)
		if d == "" {
			return
		}
		key := d
		if runtime.GOOS == "windows" {
			key = strings.ToLower(d)
		}
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		dirs = append(dirs, d)
	}

	for _, d := range filepath.SplitList(os.Getenv("PATH")) {
		add(d)
	}
	home, _ := os.UserHomeDir()
	if runtime.GOOS == "windows" {
		if app := os.Getenv("APPDATA"); app != "" {
			add(filepath.Join(app, "npm"))
		}
		if lad := os.Getenv("LOCALAPPDATA"); lad != "" {
			add(filepath.Join(lad, "pnpm"))
			add(filepath.Join(lad, "agy", "bin"))
			add(filepath.Join(lad, "Tern", "omp", "bin"))
		}
		if home != "" {
			add(filepath.Join(home, ".pi", "agent", "bin"))
			add(filepath.Join(home, ".omp", "bin"))
			add(filepath.Join(home, ".kimi-code", "bin"))
			add(filepath.Join(home, ".opencode", "bin"))
			add(filepath.Join(home, ".claude", "local"))
			add(filepath.Join(home, ".minimax", "bin"))
			add(filepath.Join(home, ".minimax-code"))
			add(filepath.Join(home, ".bun", "bin"))
			add(filepath.Join(home, ".local", "bin"))
			add(filepath.Join(home, ".cargo", "bin"))
			add(filepath.Join(home, "scoop", "shims"))
		}
	} else {
		if home != "" {
			add(filepath.Join(home, ".local", "bin"))
			add(filepath.Join(home, ".npm-global", "bin"))
			add(filepath.Join(home, ".cargo", "bin"))
			add(filepath.Join(home, ".agy", "bin"))
			add(filepath.Join(home, ".kimi-code", "bin"))
			add(filepath.Join(home, ".omp", "bin"))
			add(filepath.Join(home, ".minimax", "bin"))
		}
		add("/opt/homebrew/bin")
		add("/usr/local/bin")
	}
	return dirs
}

func findBinary(dirs, names []string) string {
	var exts []string
	if runtime.GOOS == "windows" {
		exts = []string{".exe", ".cmd", ".bat", ""}
	} else {
		exts = []string{""}
	}
	for _, name := range names {
		for _, dir := range dirs {
			for _, ext := range exts {
				cand := filepath.Join(dir, name+ext)
				st, err := os.Stat(cand)
				if err != nil || st.IsDir() {
					continue
				}
				if runtime.GOOS != "windows" && st.Mode()&0o111 == 0 {
					continue
				}
				return cand
			}
		}
	}
	return ""
}
