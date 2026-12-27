package lsp

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"gotta/internal/config"
)

// DetectedServer reports whether a language server binary was found locally
// along with the resolved command, args, install instructions, and live
// one-click installer metadata.
type DetectedServer struct {
	Spec            ServerSpec
	Found           bool
	Command         string
	Args            []string
	InstallHint     string
	CanInstall      bool
	InstallMethod   string
	InstallProgress *InstallProgress
}

// ManagedBinDir returns Gotta's managed LSP binary root directory
// (<configDir>/lsp-bin).
func ManagedBinDir() (string, error) {
	cfgDir, err := config.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cfgDir, "lsp-bin"), nil
}

func managedBinSubdirs(baseDir string) []string {
	baseDir = strings.TrimSpace(baseDir)
	if baseDir == "" {
		return nil
	}
	dirs := []string{baseDir}
	entries, err := os.ReadDir(baseDir)
	if err != nil {
		return dirs
	}
	for _, e := range entries {
		if e.IsDir() {
			dirs = append(dirs, filepath.Join(baseDir, e.Name()))
		}
	}
	return dirs
}

// DetectServer probes spec.Commands in priority order across extraDirs, PATH,
// and standard language tool installation directories (including ManagedBinDir).
func DetectServer(spec ServerSpec, extraDirs ...string) DetectedServer {
	res := DetectedServer{
		Spec:        spec.Clone(),
		InstallHint: spec.InstallHint,
	}
	toolDirs := StandardToolDirs()
	for _, cand := range spec.Commands {
		if strings.TrimSpace(cand.Command) == "" {
			continue
		}
		if resolved, ok := resolveCommand(cand.Command, extraDirs, toolDirs, spec.Verify); ok {
			res.Found = true
			res.Command = resolved
			res.Args = append([]string(nil), cand.Args...)
			return res
		}
	}
	return res
}

// DetectServerForRoot probes spec.Commands with workspace-local tool paths
// (such as a Python project's .venv/Scripts or .venv/bin) prioritized.
func DetectServerForRoot(spec ServerSpec, rootPath string) DetectedServer {
	return detectServerForRootWithExtra(spec, rootPath)
}

func detectServerForRootWithExtra(spec ServerSpec, rootPath string, extraDirs ...string) DetectedServer {
	var extra []string
	if rootPath != "" {
		for _, venvName := range []string{".venv", "venv", "env"} {
			vdir := filepath.Join(rootPath, venvName)
			extra = append(extra,
				filepath.Join(vdir, "Scripts"),
				filepath.Join(vdir, "bin"),
			)
		}
		extra = append(extra, filepath.Join(rootPath, "node_modules", ".bin"))
	}
	extra = append(extra, extraDirs...)
	return DetectServer(spec, extra...)
}

// StandardToolDirs returns well-known user tool installation directories probed
// in addition to PATH (Gotta's managed lsp-bin and its server subdirectories,
// dotnet tools, GOBIN, GOPATH/bin, ~/go/bin, cargo/bin, ~/.local/bin,
// %APPDATA%/npm, user Python Scripts, and active Python virtualenvs / Conda envs).
func StandardToolDirs() []string {
	var raw []string

	// Active virtualenvs / conda environments first.
	for _, envVar := range []string{"VIRTUAL_ENV", "CONDA_PREFIX"} {
		if v := strings.TrimSpace(os.Getenv(envVar)); v != "" {
			raw = append(raw,
				filepath.Join(v, "Scripts"),
				filepath.Join(v, "bin"),
				v,
			)
		}
	}

	// Gotta's managed LSP binary directory and immediate server subdirectories.
	if binDir, err := ManagedBinDir(); err == nil && binDir != "" {
		raw = append(raw, managedBinSubdirs(binDir)...)
	}

	if gobin := strings.TrimSpace(os.Getenv("GOBIN")); gobin != "" {
		raw = append(raw, gobin)
	}
	if cargoHome := strings.TrimSpace(os.Getenv("CARGO_HOME")); cargoHome != "" {
		raw = append(raw, filepath.Join(cargoHome, "bin"))
	}

	home, _ := os.UserHomeDir()
	if home != "" {
		raw = append(raw,
			filepath.Join(home, ".dotnet", "tools"),
			filepath.Join(home, "go", "bin"),
			filepath.Join(home, ".cargo", "bin"),
			filepath.Join(home, ".local", "bin"),
		)
	}

	if gopath := strings.TrimSpace(os.Getenv("GOPATH")); gopath != "" {
		for _, entry := range filepath.SplitList(gopath) {
			if entry != "" {
				raw = append(raw, filepath.Join(entry, "bin"))
			}
		}
	}

	if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
		raw = append(raw, filepath.Join(appData, "npm"))
		// Windows `pip install --user` installs console scripts under
		// %APPDATA%\Python\Python3XX\Scripts.
		if pyBase := filepath.Join(appData, "Python"); pyBase != "" {
			if entries, err := os.ReadDir(pyBase); err == nil {
				for _, e := range entries {
					if e.IsDir() {
						raw = append(raw, filepath.Join(pyBase, e.Name(), "Scripts"))
					}
				}
			}
		}
	}
	if home != "" {
		raw = append(raw, filepath.Join(home, ".npm-global", "bin"))
	}

	return dedupDirs(raw)
}

func resolveTool(cmd string, extraDirs ...string) (string, bool) {
	return resolveCommand(cmd, extraDirs, StandardToolDirs(), nil)
}

func resolveCommand(cmd string, extraDirs, toolDirs []string, verify func(string) bool) (string, bool) {
	seen := make(map[string]bool)
	accept := func(path string) (string, bool) {
		key := pathKey(path)
		if seen[key] {
			return "", false
		}
		seen[key] = true
		if verify != nil && !verify(path) {
			return "", false
		}
		return path, true
	}

	// Explicit path (absolute or relative with separator).
	if strings.ContainsAny(cmd, `/\`) {
		for _, found := range statExecutables(cmd) {
			if okPath, ok := accept(found); ok {
				return okPath, true
			}
		}
		return "", false
	}

	// 1. Extra workspace-local or caller-specified dirs (e.g. project .venv/Scripts).
	for _, dir := range extraDirs {
		for _, found := range lookInDirAll(dir, cmd) {
			if okPath, ok := accept(found); ok {
				return okPath, true
			}
		}
	}

	// 2. System PATH: check exec.LookPath first, then scan all PATH entries in
	// order so that if the first match fails verify (e.g. a rustup shim), later
	// PATH entries and toolDirs are still probed.
	if p, err := exec.LookPath(cmd); err == nil && p != "" {
		if !isWindowsStoreStubPath(p) {
			if abs, err := filepath.Abs(p); err == nil {
				p = abs
			}
			if okPath, ok := accept(p); ok {
				return okPath, true
			}
		}
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		for _, found := range lookInDirAll(dir, cmd) {
			if okPath, ok := accept(found); ok {
				return okPath, true
			}
		}
	}

	// 3. Standard tool installation directories (including ManagedBinDir).
	for _, dir := range toolDirs {
		for _, found := range lookInDirAll(dir, cmd) {
			if okPath, ok := accept(found); ok {
				return okPath, true
			}
		}
	}

	return "", false
}

func lookInDir(dir, name string) (string, bool) {
	all := lookInDirAll(dir, name)
	if len(all) == 0 {
		return "", false
	}
	return all[0], true
}

func lookInDirAll(dir, name string) []string {
	if strings.TrimSpace(dir) == "" {
		return nil
	}
	return statExecutables(filepath.Join(dir, name))
}

func statExecutable(basePath string) (string, bool) {
	all := statExecutables(basePath)
	if len(all) == 0 {
		return "", false
	}
	return all[0], true
}

func statExecutables(basePath string) []string {
	candidates := []string{basePath}
	if runtime.GOOS == "windows" {
		ext := strings.ToLower(filepath.Ext(basePath))
		if ext == "" {
			candidates = []string{
				basePath + ".exe",
				basePath + ".cmd",
				basePath + ".bat",
				basePath + ".com",
				basePath,
			}
		}
	}
	var out []string
	for _, cand := range candidates {
		info, err := os.Stat(cand)
		if err != nil || info.IsDir() {
			continue
		}
		if isWindowsStoreStub(cand, info) {
			continue
		}
		if runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0 {
			continue
		}
		if abs, err := filepath.Abs(cand); err == nil {
			cand = abs
		}
		out = append(out, cand)
	}
	return out
}

func isWindowsStoreStubPath(p string) bool {
	if runtime.GOOS != "windows" {
		return false
	}
	info, err := os.Stat(p)
	if err != nil {
		return false
	}
	return isWindowsStoreStub(p, info)
}

func isWindowsStoreStub(p string, info os.FileInfo) bool {
	if runtime.GOOS != "windows" || info == nil || info.Size() != 0 {
		return false
	}
	lower := strings.ToLower(filepath.Clean(p))
	return strings.Contains(lower, `\microsoft\windowsapps\`)
}

func pathKey(p string) string {
	clean := filepath.Clean(p)
	if runtime.GOOS == "windows" {
		return strings.ToLower(clean)
	}
	return clean
}

func dedupDirs(dirs []string) []string {
	out := make([]string, 0, len(dirs))
	seen := make(map[string]bool, len(dirs))
	for _, d := range dirs {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		clean := filepath.Clean(d)
		key := clean
		if runtime.GOOS == "windows" {
			key = strings.ToLower(clean)
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, clean)
	}
	return out
}
