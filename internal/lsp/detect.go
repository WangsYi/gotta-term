package lsp

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// DetectedServer reports whether a language server binary was found locally
// along with the resolved command, args, and install instructions.
type DetectedServer struct {
	Spec        ServerSpec
	Found       bool
	Command     string
	Args        []string
	InstallHint string
}

// DetectServer probes spec.Commands in priority order across extraDirs, PATH,
// and standard language tool installation directories.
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
		if resolved, ok := resolveCommand(cand.Command, extraDirs, toolDirs); ok {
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
	return DetectServer(spec, extra...)
}

// StandardToolDirs returns well-known user tool installation directories probed
// in addition to PATH (dotnet tools, GOPATH/bin, ~/go/bin, cargo/bin,
// ~/.local/bin, %APPDATA%/npm, and active Python virtualenvs / Conda envs).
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
	}
	if home != "" {
		raw = append(raw, filepath.Join(home, ".npm-global", "bin"))
	}

	return dedupDirs(raw)
}

func resolveCommand(cmd string, extraDirs, toolDirs []string) (string, bool) {
	// Explicit path (absolute or relative with separator).
	if strings.ContainsAny(cmd, `/\`) {
		if found, ok := statExecutable(cmd); ok {
			return found, true
		}
		return "", false
	}

	// 1. Extra workspace-local dirs (e.g. project .venv/Scripts).
	for _, dir := range extraDirs {
		if found, ok := lookInDir(dir, cmd); ok {
			return found, true
		}
	}

	// 2. System PATH via exec.LookPath.
	if p, err := exec.LookPath(cmd); err == nil && p != "" {
		if abs, err := filepath.Abs(p); err == nil {
			return abs, true
		}
		return p, true
	}

	// 3. Standard tool installation directories.
	for _, dir := range toolDirs {
		if found, ok := lookInDir(dir, cmd); ok {
			return found, true
		}
	}

	return "", false
}

func lookInDir(dir, name string) (string, bool) {
	if dir == "" {
		return "", false
	}
	return statExecutable(filepath.Join(dir, name))
}

func statExecutable(basePath string) (string, bool) {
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
	for _, cand := range candidates {
		info, err := os.Stat(cand)
		if err != nil || info.IsDir() {
			continue
		}
		if runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0 {
			continue
		}
		if abs, err := filepath.Abs(cand); err == nil {
			return abs, true
		}
		return cand, true
	}
	return "", false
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
