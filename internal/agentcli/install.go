package agentcli

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

const (
	InstallNPM    = "npm"
	InstallPNPM   = "pnpm"
	InstallYarn   = "yarn"
	InstallBun    = "bun"
	InstallScoop  = "scoop"
	InstallBrew   = "brew"
	InstallUV     = "uv"
	InstallPipx   = "pipx"
	InstallPip    = "pip"
	InstallCargo  = "cargo"
	InstallNative = "native"
	InstallManual = "manual"
)

var (
	nodeModulesPkgRe = regexp.MustCompile(`node_modules[/\\](@[^/\\\s"'` + "`" + `]+[/\\][^/\\\s"'` + "`" + `]+|[^/\\\s"'` + "`" + `]+)`)
	piPackageNameRe  = regexp.MustCompile(`packageName\s*=\s*["']([^"']+)["']`)
	scoopAppRe       = regexp.MustCompile(`/scoop/apps/([^/]+)/`)
	brewCellarRe     = regexp.MustCompile(`/cellar/([^/]+)/`)
	uvToolRe         = regexp.MustCompile(`/uv/tools/([^/]+)/`)
	pipxVenvRe       = regexp.MustCompile(`/pipx/venvs/([^/]+)/`)
)

// InstallMethodLabel returns a short badge label for an install method.
func InstallMethodLabel(method string) string {
	switch method {
	case InstallNPM, InstallPNPM, InstallYarn, InstallBun,
		InstallScoop, InstallBrew, InstallUV, InstallPipx,
		InstallPip, InstallCargo, InstallNative, InstallManual:
		return method
	default:
		return InstallManual
	}
}

func normSlash(p string) string {
	return strings.ReplaceAll(strings.TrimSpace(p), `\`, "/")
}

func extractNodeModulesPkg(s string) string {
	m := nodeModulesPkgRe.FindStringSubmatch(s)
	if len(m) < 2 {
		return ""
	}
	pkg := strings.ReplaceAll(m[1], `\`, "/")
	// Strip trailing quote/paren/var artifacts from wrapper scripts.
	pkg = strings.TrimRight(pkg, `"'();,`)
	if pkg == "" || strings.Contains(pkg, "$") {
		return ""
	}
	return pkg
}

func chooseNodePM(combinedLower string) string {
	switch {
	case strings.Contains(combinedLower, "/.pnpm/") || strings.Contains(combinedLower, "/pnpm/"):
		return InstallPNPM
	case strings.Contains(combinedLower, "/.bun/") || strings.Contains(combinedLower, "/bun/"):
		return InstallBun
	case strings.Contains(combinedLower, "/.yarn/") || strings.Contains(combinedLower, "/yarn/"):
		return InstallYarn
	default:
		return InstallNPM
	}
}

func isNodeRuntimeScoopApp(app string) bool {
	switch strings.ToLower(strings.TrimSpace(app)) {
	case "nodejs", "nodejs-lts", "node", "nvm", "fnm", "volta":
		return true
	default:
		return false
	}
}

// DetectInstallMethod classifies how a coding-agent CLI binary was installed
// and returns (method, packageName). Wrapper inspection runs before Scoop path
// checks so npm globals installed inside Scoop's Node.js are classified as npm
// rather than scoop.
func DetectInstallMethod(p Preset, binPath, realPath, wrapperText, pkgName string) (method, pkg string) {
	nb := normSlash(binPath)
	nr := normSlash(realPath)
	nbLower := strings.ToLower(nb)
	nrLower := strings.ToLower(nr)
	wrapLower := strings.ToLower(wrapperText)
	combinedLower := nbLower + "\n" + nrLower + "\n" + wrapLower

	pkgName = strings.TrimSpace(pkgName)

	// Priority 1: Managed Pi launcher (self-updating installer carrying an npm package name).
	if strings.Contains(wrapLower, "pi-launcher.js") ||
		strings.Contains(nbLower, "/.pi/agent/bin/") ||
		strings.Contains(nrLower, "/.pi/agent/bin/") {
		if m := piPackageNameRe.FindStringSubmatch(wrapperText); len(m) >= 2 && strings.TrimSpace(m[1]) != "" {
			return InstallNative, strings.TrimSpace(m[1])
		}
		if pkgName != "" {
			return InstallNative, pkgName
		}
		return InstallNative, p.Install.NpmPkg
	}

	// Priority 1b: Wrapper / realpath pointing into node_modules/<pkg>.
	if nmPkg := firstNonEmpty(
		extractNodeModulesPkg(wrapperText),
		extractNodeModulesPkg(nr),
		extractNodeModulesPkg(nb),
	); nmPkg != "" {
		pm := chooseNodePM(combinedLower)
		return pm, firstNonEmpty(pkgName, nmPkg, p.Install.NpmPkg)
	}

	// Priority 2: Package manager path heuristics.
	if strings.Contains(nrLower, "/opt/homebrew/") ||
		strings.Contains(nrLower, "/home/linuxbrew/") ||
		strings.Contains(nrLower, "/cellar/") ||
		strings.Contains(nbLower, "/opt/homebrew/") ||
		strings.Contains(nbLower, "/home/linuxbrew/") ||
		strings.Contains(nbLower, "/cellar/") {
		formula := ""
		if m := brewCellarRe.FindStringSubmatch(nrLower); len(m) >= 2 {
			formula = m[1]
		} else if m := brewCellarRe.FindStringSubmatch(nbLower); len(m) >= 2 {
			formula = m[1]
		}
		return InstallBrew, firstNonEmpty(p.Install.BrewFormula, formula, pkgName)
	}

	if m := scoopAppRe.FindStringSubmatch(nrLower); len(m) >= 2 {
		app := m[1]
		if isNodeRuntimeScoopApp(app) {
			return InstallNPM, firstNonEmpty(pkgName, p.Install.NpmPkg)
		}
		return InstallScoop, firstNonEmpty(p.Install.ScoopApp, app)
	}
	if m := scoopAppRe.FindStringSubmatch(nbLower); len(m) >= 2 {
		app := m[1]
		if isNodeRuntimeScoopApp(app) {
			return InstallNPM, firstNonEmpty(pkgName, p.Install.NpmPkg)
		}
		return InstallScoop, firstNonEmpty(p.Install.ScoopApp, app)
	}
	if strings.Contains(nbLower, "/scoop/shims/") {
		return InstallScoop, firstNonEmpty(p.Install.ScoopApp, firstBinary(p))
	}

	if m := uvToolRe.FindStringSubmatch(combinedLower); len(m) >= 2 {
		return InstallUV, firstNonEmpty(m[1], p.Install.PyPIPkg, pkgName)
	}
	if m := pipxVenvRe.FindStringSubmatch(combinedLower); len(m) >= 2 {
		return InstallPipx, firstNonEmpty(m[1], p.Install.PyPIPkg, pkgName)
	}
	if strings.Contains(nrLower, "/.cargo/bin/") || strings.Contains(nbLower, "/.cargo/bin/") {
		return InstallCargo, firstNonEmpty(p.Install.CargoCrate, firstBinary(p))
	}

	// Node global bin directories without explicit node_modules segment in the path.
	if strings.Contains(combinedLower, "appdata/local/pnpm") ||
		strings.Contains(combinedLower, ".local/share/pnpm") {
		return InstallPNPM, firstNonEmpty(pkgName, p.Install.NpmPkg)
	}
	if strings.Contains(combinedLower, "/.bun/bin/") {
		return InstallBun, firstNonEmpty(pkgName, p.Install.NpmPkg)
	}
	if strings.Contains(combinedLower, "/yarn/bin") || strings.Contains(combinedLower, "/.yarn/bin") {
		return InstallYarn, firstNonEmpty(pkgName, p.Install.NpmPkg)
	}
	if strings.Contains(combinedLower, "appdata/roaming/npm") ||
		strings.Contains(combinedLower, ".npm-global/bin") ||
		strings.Contains(combinedLower, ".nvm/versions/node/") ||
		strings.Contains(combinedLower, "/fnm/") ||
		strings.Contains(combinedLower, "/.volta/") {
		return InstallNPM, firstNonEmpty(pkgName, p.Install.NpmPkg)
	}

	// Python / pip installs.
	if strings.Contains(combinedLower, "/site-packages/") ||
		(p.Install.PyPIPkg != "" && (strings.Contains(combinedLower, "/python") || strings.Contains(combinedLower, "/scripts/"))) ||
		(strings.HasPrefix(wrapLower, "#!") && strings.Contains(wrapLower, "python")) {
		return InstallPip, firstNonEmpty(pkgName, p.Install.PyPIPkg)
	}

	// Priority 3: Known native self-updating installer.
	if len(p.Install.NativeUpdateArgs) > 0 {
		return InstallNative, firstNonEmpty(pkgName, p.Install.NpmPkg)
	}

	return InstallManual, pkgName
}

// InspectLocalInstall resolves symlinks, reads small script wrappers (plus
// sibling .ps1/.cmd shims on Windows and pi-launcher.js if present), checks
// adjacent package.json inside node_modules, and classifies the install method.
func InspectLocalInstall(p Preset, binPath string) (method, pkg, realPath string) {
	binPath = strings.TrimSpace(binPath)
	if binPath == "" {
		return "", "", ""
	}
	realPath = binPath
	if rp, err := filepath.EvalSymlinks(binPath); err == nil && rp != "" {
		realPath = rp
	}

	var wrapBuf strings.Builder
	appendFileHead := func(path string, maxBytes int64) {
		data := readFileHead(path, maxBytes)
		if len(data) == 0 {
			return
		}
		if wrapBuf.Len() > 0 {
			wrapBuf.WriteByte('\n')
		}
		wrapBuf.Write(data)
	}

	lower := strings.ToLower(binPath)
	isWinScript := runtime.GOOS == "windows" && (strings.HasSuffix(lower, ".cmd") || strings.HasSuffix(lower, ".bat") || strings.HasSuffix(lower, ".ps1"))
	if isWinScript {
		appendFileHead(binPath, 8192)
		ext := filepath.Ext(binPath)
		base := strings.TrimSuffix(binPath, ext)
		for _, sibExt := range []string{".ps1", ".cmd"} {
			if strings.EqualFold(sibExt, ext) {
				continue
			}
			appendFileHead(base+sibExt, 8192)
		}
	} else {
		head := readFileHead(binPath, 8192)
		if strings.HasPrefix(string(head), "#!") {
			wrapBuf.Write(head)
		}
	}

	if strings.Contains(strings.ToLower(wrapBuf.String()), "pi-launcher.js") {
		launcherPath := filepath.Join(filepath.Dir(binPath), "pi-launcher.js")
		appendFileHead(launcherPath, 4096)
	}

	wrapperText := wrapBuf.String()
	pkgName := ""
	if nmPkg := firstNonEmpty(extractNodeModulesPkg(wrapperText), extractNodeModulesPkg(realPath), extractNodeModulesPkg(binPath)); nmPkg != "" {
		pkgName = readNodeModulePackageName(filepath.Dir(binPath), realPath, nmPkg)
	}

	method, pkg = DetectInstallMethod(p, binPath, realPath, wrapperText, pkgName)
	return method, pkg, realPath
}

func readFileHead(path string, maxBytes int64) []byte {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	buf := make([]byte, maxBytes)
	n, err := io.ReadFull(f, buf)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return nil
	}
	return buf[:n]
}

func readNodeModulePackageName(binDir, realPath, nmPkg string) string {
	candidates := []string{
		filepath.Join(binDir, "node_modules", filepath.FromSlash(nmPkg), "package.json"),
	}
	if idx := strings.Index(strings.ToLower(normSlash(realPath)), "/node_modules/"); idx >= 0 {
		root := realPath[:idx]
		candidates = append(candidates, filepath.Join(root, "node_modules", filepath.FromSlash(nmPkg), "package.json"))
	}
	for _, pj := range candidates {
		data, err := os.ReadFile(pj)
		if err != nil || len(data) == 0 {
			continue
		}
		var meta struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(data, &meta) == nil && strings.TrimSpace(meta.Name) != "" {
			return strings.TrimSpace(meta.Name)
		}
	}
	return ""
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func firstBinary(p Preset) string {
	if len(p.Binaries) > 0 {
		return p.Binaries[0]
	}
	return p.ID
}
