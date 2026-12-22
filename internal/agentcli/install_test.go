package agentcli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestDetectInstallMethod(t *testing.T) {
	opencode, _ := FindPreset("opencode")
	pi, _ := FindPreset("pi")
	agy, _ := FindPreset("agy")
	claude, _ := FindPreset("claude")
	aider, _ := FindPreset("aider")
	codex, _ := FindPreset("codex")
	crush, _ := FindPreset("crush")

	cases := []struct {
		name       string
		preset     Preset
		binPath    string
		realPath   string
		wrapper    string
		pkgName    string
		wantMethod string
		wantPkg    string
	}{
		{
			name:       "scoop nodejs npm wrapper (opencode.ps1)",
			preset:     opencode,
			binPath:    `C:\Users\wangs\scoop\apps\nodejs\current\bin\opencode.ps1`,
			realPath:   `C:\Users\wangs\scoop\apps\nodejs\current\bin\opencode.ps1`,
			wrapper:    `& "$basedir/node_modules/@opencode/cli/bin/opencode.exe" $args`,
			wantMethod: InstallNPM,
			wantPkg:    "@opencode/cli",
		},
		{
			name:       "scoop nodejs without wrapper text",
			preset:     opencode,
			binPath:    `C:\Users\wangs\scoop\apps\nodejs\current\bin\opencode.cmd`,
			realPath:   `C:\Users\wangs\scoop\apps\nodejs\current\bin\opencode.cmd`,
			wantMethod: InstallNPM,
			wantPkg:    "@opencode/cli",
		},
		{
			name:       "managed pi launcher",
			preset:     pi,
			binPath:    `C:\Users\wangs\.pi\agent\bin\pi.ps1`,
			realPath:   `C:\Users\wangs\.pi\agent\bin\pi.ps1`,
			wrapper:    `const packageName = "@earendil-works/pi-coding-agent"; // pi-launcher.js`,
			wantMethod: InstallNative,
			wantPkg:    "@earendil-works/pi-coding-agent",
		},
		{
			name:       "native agy exe",
			preset:     agy,
			binPath:    `C:\Users\wangs\AppData\Local\agy\bin\agy.exe`,
			realPath:   `C:\Users\wangs\AppData\Local\agy\bin\agy.exe`,
			wantMethod: InstallNative,
			wantPkg:    "",
		},
		{
			name:       "pnpm global symlink",
			preset:     codex,
			binPath:    `/home/u/.local/share/pnpm/codex`,
			realPath:   `/home/u/.local/share/pnpm/global/5/.pnpm/@openai+codex@1.0.0/node_modules/@openai/codex/bin/codex.js`,
			wantMethod: InstallPNPM,
			wantPkg:    "@openai/codex",
		},
		{
			name:       "bun global bin",
			preset:     claude,
			binPath:    `/home/u/.bun/bin/claude`,
			realPath:   `/home/u/.bun/install/global/node_modules/@anthropic-ai/claude-code/cli.js`,
			wantMethod: InstallBun,
			wantPkg:    "@anthropic-ai/claude-code",
		},
		{
			name:       "yarn global",
			preset:     codex,
			binPath:    `/home/u/.yarn/bin/codex`,
			realPath:   `/home/u/.yarn/bin/codex`,
			wantMethod: InstallYarn,
			wantPkg:    "@openai/codex",
		},
		{
			name:       "homebrew cellar",
			preset:     opencode,
			binPath:    `/opt/homebrew/bin/opencode`,
			realPath:   `/opt/homebrew/Cellar/opencode/1.2.3/bin/opencode`,
			wantMethod: InstallBrew,
			wantPkg:    "opencode",
		},
		{
			name:       "scoop standalone app",
			preset:     opencode,
			binPath:    `C:\Users\wangs\scoop\shims\opencode.exe`,
			realPath:   `C:\Users\wangs\scoop\apps\opencode\current\opencode.exe`,
			wantMethod: InstallScoop,
			wantPkg:    "opencode",
		},
		{
			name:       "uv tool",
			preset:     aider,
			binPath:    `/home/u/.local/bin/aider`,
			realPath:   `/home/u/.local/share/uv/tools/aider-chat/bin/aider`,
			wantMethod: InstallUV,
			wantPkg:    "aider-chat",
		},
		{
			name:       "pipx venv",
			preset:     aider,
			binPath:    `/home/u/.local/bin/aider`,
			realPath:   `/home/u/.local/pipx/venvs/aider-chat/bin/aider`,
			wantMethod: InstallPipx,
			wantPkg:    "aider-chat",
		},
		{
			name:       "pip site-packages",
			preset:     aider,
			binPath:    `C:\Python312\Scripts\aider.exe`,
			realPath:   `C:\Python312\Scripts\aider.exe`,
			wantMethod: InstallPip,
			wantPkg:    "aider-chat",
		},
		{
			name:       "cargo bin",
			preset:     crush,
			binPath:    `/home/u/.cargo/bin/crush`,
			realPath:   `/home/u/.cargo/bin/crush`,
			wantMethod: InstallCargo,
			wantPkg:    "crush",
		},
		{
			name:       "manual custom binary",
			preset:     Preset{ID: "custom", Name: "Custom", Binaries: []string{"mycli"}},
			binPath:    `/opt/custom/mycli`,
			realPath:   `/opt/custom/mycli`,
			wantMethod: InstallManual,
			wantPkg:    "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, pkg := DetectInstallMethod(tc.preset, tc.binPath, tc.realPath, tc.wrapper, tc.pkgName)
			if m != tc.wantMethod || pkg != tc.wantPkg {
				t.Fatalf("got (%q, %q), want (%q, %q)", m, pkg, tc.wantMethod, tc.wantPkg)
			}
		})
	}
}

func TestInspectLocalInstallReadsWrapperAndPackageJSON(t *testing.T) {
	dir := t.TempDir()
	binDir := filepath.Join(dir, "scoop", "apps", "nodejs", "current", "bin")
	pkgDir := filepath.Join(binDir, "node_modules", "@opencode", "cli")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cmdPath := filepath.Join(binDir, "opencode.cmd")
	ps1Path := filepath.Join(binDir, "opencode.ps1")
	if err := os.WriteFile(cmdPath, []byte(`@echo off`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ps1Path, []byte(`& "$basedir/node_modules/@opencode/cli/bin/opencode.exe" $args`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "package.json"), []byte(`{"name":"@opencode/cli","version":"1.0.0"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	p, _ := FindPreset("opencode")
	m, pkg, _ := InspectLocalInstall(p, cmdPath)
	if m != InstallNPM || pkg != "@opencode/cli" {
		t.Fatalf("InspectLocalInstall got (%q, %q), want (%q, %q)", m, pkg, InstallNPM, "@opencode/cli")
	}
}

func TestParsePosixProbeOutputBackwardCompatAndExtended(t *testing.T) {
	raw := strings.Join([]string{
		"META\t/home/u\tLinux\tx86_64",
		// Legacy 5-column row
		"AGENT\tclaude\t/home/u/.nvm/versions/node/v22.0.0/bin/claude\tok\t1.0.50",
		// Extended 7-column row
		"AGENT\topencode\t/usr/local/bin/opencode\tnone\t1.2.3\t/opt/homebrew/Cellar/opencode/1.2.3/bin/opencode\t",
		"AGENT\tpi\t/home/u/.pi/agent/bin/pi\tok\t0.41.2\t/home/u/.pi/agent/bin/pi\t@earendil-works/pi-coding-agent",
	}, "\n")

	res := ParsePosixProbeOutput(raw)
	byID := map[string]DetectedAgent{}
	for _, a := range res.Agents {
		byID[a.Preset.ID] = a
	}
	if byID["claude"].InstallMethod != InstallNPM || byID["claude"].InstallPackage != "@anthropic-ai/claude-code" {
		t.Fatalf("unexpected claude install: %+v", byID["claude"])
	}
	if byID["opencode"].InstallMethod != InstallBrew || byID["opencode"].InstallPackage != "opencode" {
		t.Fatalf("unexpected opencode install: %+v", byID["opencode"])
	}
	if byID["pi"].InstallMethod != InstallNative || byID["pi"].InstallPackage != "@earendil-works/pi-coding-agent" {
		t.Fatalf("unexpected pi install: %+v", byID["pi"])
	}
}

func TestKimiCodeCLINativeInstallAndUpgrade(t *testing.T) {
	kimi, ok := FindPreset("kimi")
	if !ok {
		t.Fatal("kimi preset missing")
	}
	method, _ := DetectInstallMethod(kimi, "/home/wangs/.kimi-code/bin/kimi", "/home/wangs/.kimi-code/bin/kimi", "", "")
	if method != InstallNative {
		t.Fatalf("kimi native binary method = %q, want %q", method, InstallNative)
	}
	if kimi.Install.NpmPkg != "@moonshot-ai/kimi-code" {
		t.Fatalf("kimi NpmPkg = %q, want @moonshot-ai/kimi-code", kimi.Install.NpmPkg)
	}
	plan := BuildUpgradePlan(DetectedAgent{
		Preset:        kimi,
		Installed:     true,
		Path:          "/home/wangs/.kimi-code/bin/kimi",
		InstallMethod: method,
	})
	if !plan.Supported || plan.DisplayCmd != "/home/wangs/.kimi-code/bin/kimi upgrade --yes" {
		t.Fatalf("unexpected kimi upgrade plan: %+v", plan)
	}
	// Legacy uv/pipx/pip installs still classify as Python package installs.
	uvMethod, uvPkg := DetectInstallMethod(kimi, "/home/u/.local/share/uv/tools/kimi-cli/bin/kimi", "/home/u/.local/share/uv/tools/kimi-cli/bin/kimi", "", "")
	if uvMethod != InstallUV || uvPkg != "kimi-cli" {
		t.Fatalf("legacy uv kimi = (%q, %q), want (uv, kimi-cli)", uvMethod, uvPkg)
	}

	// Verify modern package names & self-update metadata for pi, opencode, droid, qoder.
	pi, _ := FindPreset("pi")
	if pi.Install.NpmPkg != "@earendil-works/pi-coding-agent" {
		t.Fatalf("pi NpmPkg = %q, want @earendil-works/pi-coding-agent", pi.Install.NpmPkg)
	}
	oc, _ := FindPreset("opencode")
	if oc.Install.NpmPkg != "@opencode/cli" {
		t.Fatalf("opencode NpmPkg = %q, want @opencode/cli", oc.Install.NpmPkg)
	}
	droid, _ := FindPreset("factory-droid")
	if droid.Install.NpmPkg != "@factory/cli" || len(droid.Install.NativeUpdateArgs) == 0 {
		t.Fatalf("unexpected factory-droid install spec: %+v", droid.Install)
	}
	qoder, _ := FindPreset("qoder")
	if qoder.Install.NpmPkg != "@qoder-ai/qodercli" {
		t.Fatalf("qoder NpmPkg = %q, want @qoder-ai/qodercli", qoder.Install.NpmPkg)
	}
	roo, _ := FindPreset("roo")
	if roo.Install.NpmPkg != "" {
		t.Fatalf("roo NpmPkg = %q, want empty", roo.Install.NpmPkg)
	}
	junie, _ := FindPreset("junie")
	if junie.Install.NpmPkg != "@jetbrains/junie-cli" {
		t.Fatalf("junie NpmPkg = %q, want @jetbrains/junie-cli", junie.Install.NpmPkg)
	}
	codebuddy, _ := FindPreset("codebuddy")
	if codebuddy.Install.NpmPkg != "@tencent-ai/codebuddy-code" {
		t.Fatalf("codebuddy NpmPkg = %q, want @tencent-ai/codebuddy-code", codebuddy.Install.NpmPkg)
	}
	cody, _ := FindPreset("cody")
	if cody.Install.NpmPkg != "@sourcegraph/cody" {
		t.Fatalf("cody NpmPkg = %q, want @sourcegraph/cody", cody.Install.NpmPkg)
	}
	blackbox, _ := FindPreset("blackbox")
	if blackbox.Install.NpmPkg != "blackbox-cli" {
		t.Fatalf("blackbox NpmPkg = %q, want blackbox-cli", blackbox.Install.NpmPkg)
	}
	plandex, _ := FindPreset("plandex")
	if plandex.Install.GitHubRepo != "plandex-ai/plandex" {
		t.Fatalf("plandex GitHubRepo = %q, want plandex-ai/plandex", plandex.Install.GitHubRepo)
	}

	// Guard against duplicate NpmPkg copy-paste across distinct presets.
	seenNpm := map[string]string{}
	for _, p := range Catalog() {
		if p.Install.NpmPkg == "" {
			continue
		}
		if prev, dup := seenNpm[p.Install.NpmPkg]; dup {
			t.Fatalf("duplicate NpmPkg %q on presets %q and %q", p.Install.NpmPkg, prev, p.ID)
		}
		seenNpm[p.Install.NpmPkg] = p.ID
	}

	// Verify prefixed GitHub release tags (e.g. openai/codex rust-v0.179.0, plandex cli/v2.2.1).
	for raw, want := range map[string]string{
		"rust-v0.179.0":  "0.179.0",
		"cli/v2.2.1":     "2.2.1",
		"v2.6.6":         "2.6.6",
		"cli-v1.2.3-rc1": "1.2.3-rc1",
		"1.52.0":         "1.52.0",
	} {
		if got := extractSemver(raw); got != want {
			t.Fatalf("extractSemver(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestBuildUpgradePlan(t *testing.T) {
	claude, _ := FindPreset("claude")
	agy, _ := FindPreset("agy")
	aider, _ := FindPreset("aider")
	opencode, _ := FindPreset("opencode")

	cases := []struct {
		name      string
		ag        DetectedAgent
		wantOK    bool
		wantCmd   string
		wantShell string
	}{
		{
			name:    "npm",
			ag:      DetectedAgent{Preset: opencode, Installed: true, InstallMethod: InstallNPM, InstallPackage: "@opencode/cli"},
			wantOK:  true,
			wantCmd: "npm install -g @opencode/cli@latest",
		},
		{
			name:    "pnpm",
			ag:      DetectedAgent{Preset: claude, Installed: true, InstallMethod: InstallPNPM, InstallPackage: "@anthropic-ai/claude-code"},
			wantOK:  true,
			wantCmd: "pnpm add -g @anthropic-ai/claude-code@latest",
		},
		{
			name:    "yarn",
			ag:      DetectedAgent{Preset: claude, Installed: true, InstallMethod: InstallYarn, InstallPackage: "@anthropic-ai/claude-code"},
			wantOK:  true,
			wantCmd: "yarn global add @anthropic-ai/claude-code@latest",
		},
		{
			name:    "bun",
			ag:      DetectedAgent{Preset: claude, Installed: true, InstallMethod: InstallBun, InstallPackage: "@anthropic-ai/claude-code"},
			wantOK:  true,
			wantCmd: "bun add -g @anthropic-ai/claude-code@latest",
		},
		{
			name:    "scoop",
			ag:      DetectedAgent{Preset: opencode, Installed: true, InstallMethod: InstallScoop, InstallPackage: "opencode"},
			wantOK:  true,
			wantCmd: "scoop update opencode",
		},
		{
			name:    "brew",
			ag:      DetectedAgent{Preset: opencode, Installed: true, InstallMethod: InstallBrew, InstallPackage: "opencode"},
			wantOK:  true,
			wantCmd: "brew upgrade opencode",
		},
		{
			name:    "uv",
			ag:      DetectedAgent{Preset: aider, Installed: true, InstallMethod: InstallUV, InstallPackage: "aider-chat"},
			wantOK:  true,
			wantCmd: "uv tool upgrade aider-chat",
		},
		{
			name:    "pipx",
			ag:      DetectedAgent{Preset: aider, Installed: true, InstallMethod: InstallPipx, InstallPackage: "aider-chat"},
			wantOK:  true,
			wantCmd: "pipx upgrade aider-chat",
		},
		{
			name:    "pip",
			ag:      DetectedAgent{Preset: aider, Installed: true, InstallMethod: InstallPip, InstallPackage: "aider-chat"},
			wantOK:  true,
			wantCmd: "pip install -U aider-chat",
		},
		{
			name:    "cargo",
			ag:      DetectedAgent{Preset: Preset{ID: "foo", Binaries: []string{"foo"}}, Installed: true, InstallMethod: InstallCargo, InstallPackage: "foo-cli"},
			wantOK:  true,
			wantCmd: "cargo install foo-cli",
		},
		{
			name:    "native with space path",
			ag:      DetectedAgent{Preset: agy, Installed: true, Path: `C:\Program Files\agy\agy.exe`, InstallMethod: InstallNative},
			wantOK:  true,
			wantCmd: `"C:\Program Files\agy\agy.exe" update`,
		},
		{
			name:   "manual unsupported",
			ag:     DetectedAgent{Preset: Preset{ID: "x", Binaries: []string{"x"}}, Installed: true, Path: "/tmp/x", InstallMethod: InstallManual},
			wantOK: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plan := BuildUpgradePlan(tc.ag)
			if plan.Supported != tc.wantOK {
				t.Fatalf("Supported=%v, want %v (reason=%q)", plan.Supported, tc.wantOK, plan.Reason)
			}
			if tc.wantOK && plan.DisplayCmd != tc.wantCmd {
				t.Fatalf("DisplayCmd=%q, want %q", plan.DisplayCmd, tc.wantCmd)
			}
		})
	}
}

func TestCompareSemverAndIsNewerVersion(t *testing.T) {
	if !IsNewerVersion("1.11.0", "1.10.0") {
		t.Fatal("expected 1.11.0 > 1.10.0")
	}
	if !IsNewerVersion("v2.0.0", "1.9.9") {
		t.Fatal("expected v2.0.0 > 1.9.9")
	}
	if !IsNewerVersion("1.2.0", "1.2.0-beta.1") {
		t.Fatal("expected stable > prerelease")
	}
	if IsNewerVersion("1.2.0", "1.2.0") {
		t.Fatal("equal versions must not be newer")
	}
	if IsNewerVersion("1.1.0", "1.2.0") {
		t.Fatal("older version must not be newer")
	}
	if IsNewerVersion("not-a-ver", "1.0.0") || IsNewerVersion("1.0.0", "") {
		t.Fatal("unparseable or empty version must not be newer")
	}
}

func TestFetchLatestVersionRegistriesAndCache(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch {
		case strings.HasPrefix(r.URL.EscapedPath(), "/@opencode%2Fcli/latest"):
			_ = json.NewEncoder(w).Encode(map[string]string{"version": "1.12.0"})
		case r.URL.Path == "/pypi/aider-chat/json":
			_ = json.NewEncoder(w).Encode(map[string]any{"info": map[string]string{"version": "0.85.1"}})
		case r.URL.Path == "/repos/block/goose/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]string{"tag_name": "v1.4.2"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	oldNPM, oldPyPI, oldGH := npmRegistryBase, pypiBase, githubAPIBase
	npmRegistryBase, pypiBase, githubAPIBase = srv.URL, srv.URL, srv.URL
	defer func() {
		npmRegistryBase, pypiBase, githubAPIBase = oldNPM, oldPyPI, oldGH
		latestCacheMu.Lock()
		latestCache = map[string]LatestInfo{}
		latestCacheMu.Unlock()
	}()

	latestCacheMu.Lock()
	latestCache = map[string]LatestInfo{}
	latestCacheMu.Unlock()

	opencode, _ := FindPreset("opencode")
	agNPM := DetectedAgent{Preset: opencode, Installed: true, InstallMethod: InstallNPM, InstallPackage: "@opencode/cli"}
	info := FetchLatestVersion(context.Background(), agNPM, false)
	if info.Err != "" || info.Source != "npm" || info.Version != "1.12.0" {
		t.Fatalf("unexpected npm latest: %+v", info)
	}
	// Cached hit should not increment HTTP hits.
	_ = FetchLatestVersion(context.Background(), agNPM, false)
	if hits.Load() != 1 {
		t.Fatalf("expected cache hit (1 request), got %d", hits.Load())
	}
	// force=true bypasses cache.
	_ = FetchLatestVersion(context.Background(), agNPM, true)
	if hits.Load() != 2 {
		t.Fatalf("expected force refresh (2 requests), got %d", hits.Load())
	}

	aider, _ := FindPreset("aider")
	agPy := DetectedAgent{Preset: aider, Installed: true, InstallMethod: InstallUV, InstallPackage: "aider-chat"}
	infoPy := FetchLatestVersion(context.Background(), agPy, false)
	if infoPy.Err != "" || infoPy.Source != "pypi" || infoPy.Version != "0.85.1" {
		t.Fatalf("unexpected pypi latest: %+v", infoPy)
	}

	goose, _ := FindPreset("goose")
	agGH := DetectedAgent{Preset: goose, Installed: true, InstallMethod: InstallBrew}
	infoGH := FetchLatestVersion(context.Background(), agGH, false)
	if infoGH.Err != "" || infoGH.Source != "github" || infoGH.Version != "1.4.2" {
		t.Fatalf("unexpected github latest: %+v", infoGH)
	}
}
