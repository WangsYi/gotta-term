package lsp

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	installUserAgent   = "gotta-term"
	maxInstallLogLines = 80
)

// ErrInstallInProgress is returned by Manager.InstallServer when an
// installation for the same serverID is already running.
var ErrInstallInProgress = errors.New("lsp: server installation already in progress")

// ErrNoInstallStrategy is returned when no viable InstallStrategy is available
// for the requested language server in the current environment.
var ErrNoInstallStrategy = errors.New("lsp: no viable installation strategy available")

// InstallKind identifies how an InstallStrategy installs a language server.
type InstallKind string

const (
	// InstallKindCommand executes a CLI tool (e.g. go install, uv, pip, npm, rustup, dotnet).
	InstallKindCommand InstallKind = "command"
	// InstallKindArchive downloads and extracts a release archive into ManagedBinDir/<serverID>/.
	InstallKindArchive InstallKind = "archive"
)

// ArchiveDownload describes a single archive or compressed binary download.
type ArchiveDownload struct {
	URL           string
	Format        string // "zip", "tar.gz", or "gz"
	BinaryRelPath string
	BinaryName    string
}

// InstallStrategy declaratively describes one method to install a language server.
type InstallStrategy struct {
	ID             string
	Label          string
	Kind           InstallKind
	Command        string
	Args           []string
	Requires       []string
	Check          func(ctx context.Context) bool
	ResolveArchive func(ctx context.Context, goos, goarch string) (ArchiveDownload, error)
}

// Clone returns a deep copy of InstallStrategy.
func (s InstallStrategy) Clone() InstallStrategy {
	cp := s
	cp.Args = append([]string(nil), s.Args...)
	cp.Requires = append([]string(nil), s.Requires...)
	return cp
}

// InstallState represents the lifecycle state of a server installation.
type InstallState string

const (
	InstallIdle    InstallState = "idle"
	InstallRunning InstallState = "running"
	InstallDone    InstallState = "done"
	InstallError   InstallState = "error"
)

func (s InstallState) String() string { return string(s) }

// InstallProgress captures live status, percentage, and rolling log output for
// one language server installation.
type InstallProgress struct {
	ServerID      string
	StrategyID    string
	StrategyLabel string
	State         InstallState
	Step          string
	Percent       int
	LogLine       string
	Logs          []string
	ResolvedPath  string
	Err           string
	UpdatedAt     time.Time
}

// Clone returns a deep copy of InstallProgress with an independent Logs slice.
func (p InstallProgress) Clone() InstallProgress {
	cp := p
	if len(p.Logs) > 0 {
		cp.Logs = append([]string(nil), p.Logs...)
	}
	return cp
}

func (p *InstallProgress) appendLog(line string) {
	line = strings.TrimRight(line, "\r\n")
	if strings.TrimSpace(line) == "" {
		return
	}
	p.LogLine = line
	p.Logs = append(p.Logs, line)
	if len(p.Logs) > maxInstallLogLines {
		trimmed := make([]string, maxInstallLogLines)
		copy(trimmed, p.Logs[len(p.Logs)-maxInstallLogLines:])
		p.Logs = trimmed
	}
}

// SelectInstallStrategy evaluates spec.Installers in declaration order and
// returns the first strategy whose prerequisites and Check hook succeed.
func SelectInstallStrategy(ctx context.Context, spec ServerSpec) (*InstallStrategy, bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	for _, strat := range spec.Installers {
		if ctx.Err() != nil {
			return nil, false
		}
		if !strategyViable(ctx, strat) {
			continue
		}
		cp := strat.Clone()
		return &cp, true
	}
	return nil, false
}

func strategyViable(ctx context.Context, strat InstallStrategy) bool {
	switch strat.Kind {
	case InstallKindCommand:
		if strings.TrimSpace(strat.Command) == "" {
			return false
		}
	case InstallKindArchive:
		if strat.ResolveArchive == nil {
			return false
		}
	default:
		return false
	}

	for _, req := range strat.Requires {
		if strings.TrimSpace(req) == "" {
			continue
		}
		if !hasTool(req) {
			return false
		}
	}
	if strat.Kind == InstallKindCommand && len(strat.Requires) == 0 && strat.Check == nil {
		if !hasTool(strat.Command) {
			return false
		}
	}
	if strat.Check != nil && !strat.Check(ctx) {
		return false
	}
	return true
}

func hasTool(name string) bool {
	_, ok := resolveTool(name)
	return ok
}

// ---------------------------------------------------------------------------
// Context HTTP client injection (used by ResolveArchive & tests)
// ---------------------------------------------------------------------------

type installHTTPClientKey struct{}

func withInstallHTTPClient(ctx context.Context, client *http.Client) context.Context {
	if client == nil {
		return ctx
	}
	return context.WithValue(ctx, installHTTPClientKey{}, client)
}

func installHTTPClient(ctx context.Context) *http.Client {
	if ctx != nil {
		if c, ok := ctx.Value(installHTTPClientKey{}).(*http.Client); ok && c != nil {
			return c
		}
	}
	return http.DefaultClient
}

// ---------------------------------------------------------------------------
// Built-in server strategies & verification hooks
// ---------------------------------------------------------------------------

var (
	rustAnalyzerReleaseBaseURL = "https://github.com/rust-lang/rust-analyzer/releases/latest/download"
	omnisharpLatestReleaseAPI  = "https://api.github.com/repos/OmniSharp/omnisharp-roslyn/releases/latest"
)

func goInstallStrategies() []InstallStrategy {
	return []InstallStrategy{
		{
			ID:       "go-install",
			Label:    "go install gopls",
			Kind:     InstallKindCommand,
			Command:  "go",
			Args:     []string{"install", "golang.org/x/tools/gopls@latest"},
			Requires: []string{"go"},
		},
	}
}

func pythonInstallStrategies() []InstallStrategy {
	return []InstallStrategy{
		{
			ID:       "uv-basedpyright",
			Label:    "uv tool install basedpyright",
			Kind:     InstallKindCommand,
			Command:  "uv",
			Args:     []string{"tool", "install", "basedpyright"},
			Requires: []string{"uv"},
		},
		{
			ID:       "pip-basedpyright",
			Label:    "python -m pip install --user basedpyright",
			Kind:     InstallKindCommand,
			Command:  "python",
			Args:     []string{"-m", "pip", "install", "--user", "basedpyright"},
			Requires: []string{"python"},
		},
		{
			ID:       "pip3-basedpyright",
			Label:    "python3 -m pip install --user basedpyright",
			Kind:     InstallKindCommand,
			Command:  "python3",
			Args:     []string{"-m", "pip", "install", "--user", "basedpyright"},
			Requires: []string{"python3"},
		},
		{
			ID:       "npm-pyright",
			Label:    "npm install -g pyright",
			Kind:     InstallKindCommand,
			Command:  "npm",
			Args:     []string{"install", "-g", "pyright"},
			Requires: []string{"npm"},
		},
	}
}

func rustInstallStrategies() []InstallStrategy {
	return []InstallStrategy{
		{
			ID:       "rustup-rust-analyzer",
			Label:    "rustup component add rust-analyzer",
			Kind:     InstallKindCommand,
			Command:  "rustup",
			Args:     []string{"component", "add", "rust-analyzer"},
			Requires: []string{"rustup"},
		},
		{
			ID:    "github-rust-analyzer",
			Label: "Download rust-analyzer (GitHub Release)",
			Kind:  InstallKindArchive,
			Check: func(context.Context) bool {
				_, ok := rustAnalyzerAssetSpec(runtime.GOOS, runtime.GOARCH)
				return ok
			},
			ResolveArchive: resolveRustAnalyzerArchive,
		},
	}
}

func csharpInstallStrategies() []InstallStrategy {
	return []InstallStrategy{
		{
			ID:       "dotnet-csharp-ls",
			Label:    "dotnet tool install --global csharp-ls",
			Kind:     InstallKindCommand,
			Command:  "dotnet",
			Args:     []string{"tool", "install", "--global", "csharp-ls"},
			Requires: []string{"dotnet"},
			Check:    hasDotnetSDK,
		},
		{
			ID:    "github-omnisharp",
			Label: "Download OmniSharp (standalone)",
			Kind:  InstallKindArchive,
			Check: func(context.Context) bool {
				_, ok := omnisharpAssetSpec(runtime.GOOS, runtime.GOARCH)
				return ok
			},
			ResolveArchive: resolveOmniSharpArchive,
		},
	}
}

type archiveAssetSpec struct {
	assetName  string
	format     string
	binaryRel  string
	binaryName string
}

func rustAnalyzerAssetSpec(goos, goarch string) (archiveAssetSpec, bool) {
	switch goos + "/" + goarch {
	case "windows/amd64":
		return archiveAssetSpec{
			assetName:  "rust-analyzer-x86_64-pc-windows-msvc.zip",
			format:     "zip",
			binaryRel:  "rust-analyzer.exe",
			binaryName: "rust-analyzer.exe",
		}, true
	case "windows/arm64":
		return archiveAssetSpec{
			assetName:  "rust-analyzer-aarch64-pc-windows-msvc.zip",
			format:     "zip",
			binaryRel:  "rust-analyzer.exe",
			binaryName: "rust-analyzer.exe",
		}, true
	case "linux/amd64":
		return archiveAssetSpec{
			assetName:  "rust-analyzer-x86_64-unknown-linux-gnu.gz",
			format:     "gz",
			binaryName: "rust-analyzer",
		}, true
	case "linux/arm64":
		return archiveAssetSpec{
			assetName:  "rust-analyzer-aarch64-unknown-linux-gnu.gz",
			format:     "gz",
			binaryName: "rust-analyzer",
		}, true
	case "darwin/amd64":
		return archiveAssetSpec{
			assetName:  "rust-analyzer-x86_64-apple-darwin.gz",
			format:     "gz",
			binaryName: "rust-analyzer",
		}, true
	case "darwin/arm64":
		return archiveAssetSpec{
			assetName:  "rust-analyzer-aarch64-apple-darwin.gz",
			format:     "gz",
			binaryName: "rust-analyzer",
		}, true
	default:
		return archiveAssetSpec{}, false
	}
}

func resolveRustAnalyzerArchive(_ context.Context, goos, goarch string) (ArchiveDownload, error) {
	spec, ok := rustAnalyzerAssetSpec(goos, goarch)
	if !ok {
		return ArchiveDownload{}, fmt.Errorf("lsp: unsupported platform %s/%s for rust-analyzer download", goos, goarch)
	}
	base := strings.TrimRight(rustAnalyzerReleaseBaseURL, "/")
	return ArchiveDownload{
		URL:           base + "/" + spec.assetName,
		Format:        spec.format,
		BinaryRelPath: spec.binaryRel,
		BinaryName:    spec.binaryName,
	}, nil
}

func omnisharpAssetSpec(goos, goarch string) (archiveAssetSpec, bool) {
	switch goos + "/" + goarch {
	case "windows/amd64":
		return archiveAssetSpec{
			assetName:  "omnisharp-win-x64-net6.0.zip",
			format:     "zip",
			binaryRel:  "OmniSharp.exe",
			binaryName: "OmniSharp.exe",
		}, true
	case "windows/arm64":
		return archiveAssetSpec{
			assetName:  "omnisharp-win-arm64-net6.0.zip",
			format:     "zip",
			binaryRel:  "OmniSharp.exe",
			binaryName: "OmniSharp.exe",
		}, true
	case "linux/amd64":
		return archiveAssetSpec{
			assetName:  "omnisharp-linux-x64-net6.0.tar.gz",
			format:     "tar.gz",
			binaryRel:  "OmniSharp",
			binaryName: "OmniSharp",
		}, true
	case "darwin/arm64":
		return archiveAssetSpec{
			assetName:  "omnisharp-osx-arm64-net6.0.tar.gz",
			format:     "tar.gz",
			binaryRel:  "OmniSharp",
			binaryName: "OmniSharp",
		}, true
	case "darwin/amd64":
		return archiveAssetSpec{
			assetName:  "omnisharp-osx-x64-net6.0.tar.gz",
			format:     "tar.gz",
			binaryRel:  "OmniSharp",
			binaryName: "OmniSharp",
		}, true
	default:
		return archiveAssetSpec{}, false
	}
}

type githubReleaseResponse struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

func resolveOmniSharpArchive(ctx context.Context, goos, goarch string) (ArchiveDownload, error) {
	spec, ok := omnisharpAssetSpec(goos, goarch)
	if !ok {
		return ArchiveDownload{}, fmt.Errorf("lsp: unsupported platform %s/%s for OmniSharp download", goos, goarch)
	}

	reqCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		reqCtx, cancel = context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
	}

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, omnisharpLatestReleaseAPI, nil)
	if err != nil {
		return ArchiveDownload{}, fmt.Errorf("lsp: build OmniSharp release request: %w", err)
	}
	req.Header.Set("User-Agent", installUserAgent)
	req.Header.Set("Accept", "application/vnd.github+json")

	resp, err := installHTTPClient(ctx).Do(req)
	if err != nil {
		return ArchiveDownload{}, fmt.Errorf("lsp: query OmniSharp latest release: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ArchiveDownload{}, fmt.Errorf("lsp: GitHub releases API returned HTTP %d", resp.StatusCode)
	}

	var rel githubReleaseResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&rel); err != nil {
		return ArchiveDownload{}, fmt.Errorf("lsp: decode OmniSharp release metadata: %w", err)
	}

	var downloadURL string
	for _, a := range rel.Assets {
		if strings.EqualFold(a.Name, spec.assetName) && a.BrowserDownloadURL != "" {
			downloadURL = a.BrowserDownloadURL
			break
		}
	}
	if downloadURL == "" {
		// Fallback to non-net6.0 asset name if GitHub release renames the suffix.
		fallbackName := strings.Replace(spec.assetName, "-net6.0", "", 1)
		for _, a := range rel.Assets {
			if strings.EqualFold(a.Name, fallbackName) && a.BrowserDownloadURL != "" {
				downloadURL = a.BrowserDownloadURL
				break
			}
		}
	}
	if downloadURL == "" {
		return ArchiveDownload{}, fmt.Errorf("lsp: OmniSharp release %q has no asset matching %q", rel.TagName, spec.assetName)
	}

	return ArchiveDownload{
		URL:           downloadURL,
		Format:        spec.format,
		BinaryRelPath: spec.binaryRel,
		BinaryName:    spec.binaryName,
	}, nil
}

// verifyRustAnalyzer rejects ~/.cargo/bin/rust-analyzer(.exe) rustup proxy
// shims when the rust-analyzer rustup component is not actually installed.
func verifyRustAnalyzer(resolvedCmd string) bool {
	if !isCargoBinPath(resolvedCmd) {
		return true
	}
	rustupPath, ok := resolveTool("rustup", filepath.Dir(resolvedCmd))
	if !ok {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, rustupPath, "which", "rust-analyzer")
	applyHideWindow(cmd)
	cmd.WaitDelay = 1 * time.Second
	return cmd.Run() == nil
}

func isCargoBinPath(resolvedCmd string) bool {
	if strings.TrimSpace(resolvedCmd) == "" {
		return false
	}
	dir := filepath.Clean(filepath.Dir(resolvedCmd))
	if cargoHome := strings.TrimSpace(os.Getenv("CARGO_HOME")); cargoHome != "" {
		if pathKey(dir) == pathKey(filepath.Join(cargoHome, "bin")) {
			return true
		}
	}
	base := filepath.Base(dir)
	parent := filepath.Base(filepath.Dir(dir))
	return strings.EqualFold(base, "bin") && strings.EqualFold(parent, ".cargo")
}

func hasDotnetSDK(ctx context.Context) bool {
	dotnetPath, ok := resolveTool("dotnet")
	if !ok {
		return false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, dotnetPath, "--list-sdks")
	applyHideWindow(cmd)
	cmd.WaitDelay = 1 * time.Second
	out, err := cmd.Output()
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if len(line) > 0 && line[0] >= '0' && line[0] <= '9' {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Custom lsp.toml install_cmd strategy builder
// ---------------------------------------------------------------------------

func customCommandInstallStrategy(serverID, cmdLine string) (InstallStrategy, bool) {
	cmdLine = strings.TrimSpace(cmdLine)
	if cmdLine == "" {
		return InstallStrategy{}, false
	}
	id := "custom-cmd"
	if serverID != "" {
		id = "custom-" + serverID
	}

	if hasShellOperators(cmdLine) {
		if runtime.GOOS == "windows" {
			return InstallStrategy{
				ID:       id,
				Label:    cmdLine,
				Kind:     InstallKindCommand,
				Command:  "cmd",
				Args:     []string{"/C", cmdLine},
				Requires: []string{"cmd"},
			}, true
		}
		return InstallStrategy{
			ID:       id,
			Label:    cmdLine,
			Kind:     InstallKindCommand,
			Command:  "sh",
			Args:     []string{"-c", cmdLine},
			Requires: []string{"sh"},
		}, true
	}

	parts := splitCommandLine(cmdLine)
	if len(parts) == 0 {
		return InstallStrategy{}, false
	}
	return InstallStrategy{
		ID:       id,
		Label:    cmdLine,
		Kind:     InstallKindCommand,
		Command:  parts[0],
		Args:     parts[1:],
		Requires: []string{parts[0]},
	}, true
}

func hasShellOperators(s string) bool {
	inSingle := false
	inDouble := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inSingle {
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		if inDouble {
			if c == '\\' && i+1 < len(s) && s[i+1] == '"' {
				i++
				continue
			}
			if c == '"' {
				inDouble = false
			}
			continue
		}
		switch c {
		case '\'':
			inSingle = true
		case '"':
			inDouble = true
		case '|', '&', ';', '>', '<', '\n', '`':
			return true
		}
	}
	return false
}

func splitCommandLine(s string) []string {
	var args []string
	var cur strings.Builder
	inToken := false
	inSingle := false
	inDouble := false

	for i := 0; i < len(s); i++ {
		c := s[i]
		if inSingle {
			if c == '\'' {
				inSingle = false
			} else {
				cur.WriteByte(c)
			}
			continue
		}
		if inDouble {
			if c == '\\' && i+1 < len(s) && s[i+1] == '"' {
				cur.WriteByte('"')
				i++
				continue
			}
			if c == '"' {
				inDouble = false
			} else {
				cur.WriteByte(c)
			}
			continue
		}
		switch c {
		case ' ', '\t', '\r', '\n':
			if inToken {
				args = append(args, cur.String())
				cur.Reset()
				inToken = false
			}
		case '\'':
			inSingle = true
			inToken = true
		case '"':
			inDouble = true
			inToken = true
		default:
			cur.WriteByte(c)
			inToken = true
		}
	}
	if inToken {
		args = append(args, cur.String())
	}
	return args
}

// ---------------------------------------------------------------------------
// Command & Archive Strategy Executors
// ---------------------------------------------------------------------------

func runCommandInstall(ctx context.Context, strat InstallStrategy, onLine func(string)) error {
	cmdPath := strat.Command
	if !strings.ContainsAny(cmdPath, `/\`) {
		if resolved, ok := resolveTool(cmdPath); ok {
			cmdPath = resolved
		}
	}
	cmd := exec.CommandContext(ctx, cmdPath, strat.Args...)
	applyHideWindow(cmd)
	cmd.WaitDelay = 2 * time.Second

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("lsp: installer stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("lsp: installer stderr pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("lsp: start installer %q: %w", strat.Command, err)
	}

	var wg sync.WaitGroup
	var lineMu sync.Mutex
	scanPipe := func(r io.Reader) {
		defer wg.Done()
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, 4096), 256*1024)
		sc.Split(scanLinesOrCR)
		for sc.Scan() {
			if onLine != nil {
				lineMu.Lock()
				onLine(sc.Text())
				lineMu.Unlock()
			}
		}
	}

	wg.Add(2)
	go scanPipe(stdout)
	go scanPipe(stderr)

	wg.Wait()
	if err := cmd.Wait(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("lsp: installer %q failed: %w", strat.Label, err)
	}
	return nil
}

func scanLinesOrCR(data []byte, atEOF bool) (advance int, token []byte, err error) {
	if atEOF && len(data) == 0 {
		return 0, nil, nil
	}
	for i := 0; i < len(data); i++ {
		if data[i] == '\n' {
			return i + 1, bytes.TrimRight(data[:i], "\r"), nil
		}
		if data[i] == '\r' {
			if i+1 < len(data) && data[i+1] == '\n' {
				return i + 2, data[:i], nil
			}
			// If '\r' is at the very end of the buffer and not at EOF, wait to
			// see if '\n' follows.
			if i+1 == len(data) && !atEOF {
				return 0, nil, nil
			}
			return i + 1, data[:i], nil
		}
	}
	if atEOF {
		return len(data), bytes.TrimRight(data, "\r"), nil
	}
	return 0, nil, nil
}

func runArchiveInstall(
	ctx context.Context,
	serverID string,
	strat InstallStrategy,
	managedBinRoot string,
	httpClient *http.Client,
	onStep func(step string, percent int, logLine string),
) error {
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	report := func(step string, pct int, line string) {
		if onStep != nil {
			onStep(step, pct, line)
		}
	}

	report("Resolving download URL", 0, "Resolving release archive for "+runtime.GOOS+"/"+runtime.GOARCH)
	reqCtx := withInstallHTTPClient(ctx, httpClient)
	dl, err := strat.ResolveArchive(reqCtx, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return err
	}
	if strings.TrimSpace(dl.URL) == "" {
		return errors.New("lsp: archive resolver returned empty download URL")
	}

	if err := os.MkdirAll(managedBinRoot, 0o755); err != nil {
		return fmt.Errorf("lsp: create managed bin dir %s: %w", managedBinRoot, err)
	}

	tmpFile, err := os.CreateTemp(managedBinRoot, ".download-"+sanitizeFileToken(serverID)+"-*")
	if err != nil {
		return fmt.Errorf("lsp: create temp download file: %w", err)
	}
	tmpPath := tmpFile.Name()
	defer os.Remove(tmpPath)

	report("Downloading archive", 0, "Downloading "+dl.URL)
	if err := downloadToFile(ctx, httpClient, dl.URL, tmpFile, func(readBytes, totalBytes int64) {
		if totalBytes > 0 {
			pct := int((readBytes * 100) / totalBytes)
			if pct > 100 {
				pct = 100
			}
			report("Downloading archive", pct, "")
		} else {
			report("Downloading archive", -1, "")
		}
	}); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("lsp: close downloaded archive: %w", err)
	}

	if err := ctx.Err(); err != nil {
		return err
	}

	destDir := filepath.Join(managedBinRoot, serverID)
	format := strings.ToLower(strings.TrimSpace(dl.Format))
	report("Extracting archive", 100, fmt.Sprintf("Extracting %s into %s", format, destDir))

	switch format {
	case "zip":
		return extractZipArchive(tmpPath, destDir, dl)
	case "tar.gz", "tgz":
		return extractTarGzArchive(tmpPath, destDir, dl)
	case "gz":
		return extractGzBinary(tmpPath, destDir, dl)
	default:
		return fmt.Errorf("lsp: unsupported archive format %q", dl.Format)
	}
}

func downloadToFile(ctx context.Context, client *http.Client, url string, dst *os.File, onProgress func(readBytes, totalBytes int64)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("lsp: create download request: %w", err)
	}
	req.Header.Set("User-Agent", installUserAgent)

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("lsp: download %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("lsp: download %s returned HTTP %d", url, resp.StatusCode)
	}

	buf := make([]byte, 32*1024)
	var readBytes int64
	totalBytes := resp.ContentLength
	lastPct := -2
	lastEmit := time.Time{}

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return fmt.Errorf("lsp: write downloaded archive: %w", werr)
			}
			readBytes += int64(n)
			if onProgress != nil {
				now := time.Now()
				if totalBytes > 0 {
					pct := int((readBytes * 100) / totalBytes)
					if pct != lastPct && (pct == 100 || pct-lastPct >= 2 || now.Sub(lastEmit) >= 100*time.Millisecond) {
						lastPct = pct
						lastEmit = now
						onProgress(readBytes, totalBytes)
					}
				} else if now.Sub(lastEmit) >= 150*time.Millisecond {
					lastEmit = now
					onProgress(readBytes, totalBytes)
				}
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return fmt.Errorf("lsp: read download stream: %w", rerr)
		}
	}
	if onProgress != nil && totalBytes > 0 && lastPct != 100 {
		onProgress(totalBytes, totalBytes)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Pure-Go Archive Extraction with Zip-Slip Path Traversal Guard
// ---------------------------------------------------------------------------

func safeExtractPath(destDir, entryName string) (string, error) {
	if strings.TrimSpace(entryName) == "" {
		return "", errors.New("lsp: empty archive entry path")
	}
	normalized := strings.ReplaceAll(entryName, "\\", "/")
	if strings.HasPrefix(normalized, "/") {
		return "", fmt.Errorf("lsp: archive entry %q has absolute path", entryName)
	}
	if len(normalized) >= 2 && normalized[1] == ':' {
		return "", fmt.Errorf("lsp: archive entry %q has Windows drive prefix", entryName)
	}
	for _, seg := range strings.Split(normalized, "/") {
		if seg == ".." {
			return "", fmt.Errorf("lsp: archive entry %q escapes target directory (zip-slip)", entryName)
		}
	}
	cleanRel := filepath.Clean(filepath.FromSlash(normalized))
	if cleanRel == "." || cleanRel == "" {
		return filepath.Abs(destDir)
	}
	if filepath.IsAbs(cleanRel) || cleanRel == ".." || strings.HasPrefix(cleanRel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("lsp: archive entry %q escapes target directory (zip-slip)", entryName)
	}
	absDest, err := filepath.Abs(destDir)
	if err != nil {
		return "", err
	}
	target := filepath.Join(absDest, cleanRel)
	rel, err := filepath.Rel(absDest, target)
	if err != nil {
		return "", err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("lsp: archive entry %q escapes target directory (zip-slip)", entryName)
	}
	return target, nil
}

func validateLinkTarget(destDir, linkPath, linkTarget string) error {
	if linkTarget == "" {
		return errors.New("lsp: empty archive link target")
	}
	normalized := strings.ReplaceAll(linkTarget, "\\", "/")
	if strings.HasPrefix(normalized, "/") || (len(normalized) >= 2 && normalized[1] == ':') {
		return fmt.Errorf("lsp: archive symlink %q has absolute target %q", linkPath, linkTarget)
	}
	absDest, err := filepath.Abs(destDir)
	if err != nil {
		return err
	}
	resolved := filepath.Clean(filepath.Join(filepath.Dir(linkPath), filepath.FromSlash(normalized)))
	rel, err := filepath.Rel(absDest, resolved)
	if err != nil {
		return err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return fmt.Errorf("lsp: archive symlink %q target %q escapes target directory", linkPath, linkTarget)
	}
	return nil
}

func extractZipArchive(archivePath, destDir string, dl ArchiveDownload) error {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return fmt.Errorf("lsp: open zip archive: %w", err)
	}
	defer zr.Close()

	parentDir := filepath.Dir(destDir)
	if err := os.MkdirAll(parentDir, 0o755); err != nil {
		return err
	}
	stageDir, err := os.MkdirTemp(parentDir, ".stage-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stageDir)

	// Pre-validate every archive entry before writing any file to disk.
	targets := make([]string, len(zr.File))
	for i, f := range zr.File {
		t, err := safeExtractPath(stageDir, f.Name)
		if err != nil {
			return err
		}
		if f.Mode()&os.ModeSymlink != 0 {
			rc, err := f.Open()
			if err != nil {
				return err
			}
			linkBytes, rerr := io.ReadAll(io.LimitReader(rc, 4096))
			_ = rc.Close()
			if rerr != nil {
				return rerr
			}
			if err := validateLinkTarget(stageDir, t, string(linkBytes)); err != nil {
				return err
			}
		}
		targets[i] = t
	}

	for i, f := range zr.File {
		target := targets[i]
		if f.FileInfo().IsDir() || strings.HasSuffix(f.Name, "/") {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if f.Mode()&os.ModeSymlink != 0 {
			// Skip creating symlinks on Windows where privileges may be absent,
			// or create validated symlink on Unix.
			if runtime.GOOS != "windows" {
				if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
					return err
				}
				rc, err := f.Open()
				if err != nil {
					return err
				}
				linkBytes, rerr := io.ReadAll(io.LimitReader(rc, 4096))
				_ = rc.Close()
				if rerr != nil {
					return rerr
				}
				if err := os.Symlink(string(linkBytes), target); err != nil {
					return err
				}
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		mode := f.Mode().Perm()
		if mode == 0 {
			mode = 0o644
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		werr := writeFileFromReader(target, rc, mode)
		_ = rc.Close()
		if werr != nil {
			return werr
		}
	}

	if err := finalizeExtractedDir(stageDir, dl); err != nil {
		return err
	}
	return promoteStageDir(stageDir, destDir)
}

func extractTarGzArchive(archivePath, destDir string, dl ArchiveDownload) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("lsp: open tar.gz archive: %w", err)
	}
	defer f.Close()

	gzr, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("lsp: open gzip stream: %w", err)
	}
	defer gzr.Close()

	parentDir := filepath.Dir(destDir)
	if err := os.MkdirAll(parentDir, 0o755); err != nil {
		return err
	}
	stageDir, err := os.MkdirTemp(parentDir, ".stage-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stageDir)

	tr := tar.NewReader(gzr)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("lsp: read tar archive: %w", err)
		}
		if hdr.Typeflag == tar.TypeXGlobalHeader || hdr.Typeflag == tar.TypeXHeader {
			continue
		}
		target, err := safeExtractPath(stageDir, hdr.Name)
		if err != nil {
			return err
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg, 0:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			mode := os.FileMode(hdr.Mode).Perm()
			if mode == 0 {
				mode = 0o644
			}
			if err := writeFileFromReader(target, tr, mode); err != nil {
				return err
			}
		case tar.TypeSymlink:
			if err := validateLinkTarget(stageDir, target, hdr.Linkname); err != nil {
				return err
			}
			if runtime.GOOS != "windows" {
				if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
					return err
				}
				if err := os.Symlink(hdr.Linkname, target); err != nil {
					return err
				}
			}
		case tar.TypeLink:
			linkTarget, err := safeExtractPath(stageDir, hdr.Linkname)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			_ = os.Link(linkTarget, target)
		}
	}

	if err := finalizeExtractedDir(stageDir, dl); err != nil {
		return err
	}
	return promoteStageDir(stageDir, destDir)
}

func extractGzBinary(archivePath, destDir string, dl ArchiveDownload) error {
	targetName := strings.TrimSpace(dl.BinaryName)
	if targetName == "" && strings.TrimSpace(dl.BinaryRelPath) != "" {
		targetName = filepath.Base(dl.BinaryRelPath)
	}
	if targetName == "" || targetName == "." || targetName == "/" || targetName == "\\" {
		return errors.New("lsp: gz archive download missing BinaryName")
	}

	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return err
	}
	finalPath, err := safeExtractPath(destDir, targetName)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(finalPath), 0o755); err != nil {
		return err
	}

	f, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("lsp: open gz archive: %w", err)
	}
	defer f.Close()

	gzr, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("lsp: open gzip stream: %w", err)
	}
	defer gzr.Close()

	tmpOut, err := os.CreateTemp(filepath.Dir(finalPath), ".extract-*")
	if err != nil {
		return err
	}
	tmpOutPath := tmpOut.Name()
	defer os.Remove(tmpOutPath)

	if _, err := io.Copy(tmpOut, gzr); err != nil {
		_ = tmpOut.Close()
		return fmt.Errorf("lsp: decompress gz binary: %w", err)
	}
	if err := tmpOut.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpOutPath, 0o755); err != nil && runtime.GOOS != "windows" {
		return err
	}
	_ = os.Remove(finalPath)
	if err := os.Rename(tmpOutPath, finalPath); err != nil {
		return fmt.Errorf("lsp: install extracted binary %s: %w", finalPath, err)
	}
	return nil
}

func writeFileFromReader(dstPath string, r io.Reader, mode os.FileMode) error {
	out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, r); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(dstPath, mode)
	}
	return nil
}

func finalizeExtractedDir(stageDir string, dl ArchiveDownload) error {
	binName := strings.TrimSpace(dl.BinaryName)
	binRel := strings.TrimSpace(dl.BinaryRelPath)

	// If BinaryName is not directly at root and BinaryRelPath is empty, check
	// for a single top-level wrapper directory containing BinaryName and unwrap it.
	if binName != "" && binRel == "" {
		rootBin := filepath.Join(stageDir, binName)
		if _, err := os.Stat(rootBin); err != nil {
			entries, rerr := os.ReadDir(stageDir)
			if rerr == nil && len(entries) == 1 && entries[0].IsDir() {
				wrapper := filepath.Join(stageDir, entries[0].Name())
				if _, werr := os.Stat(filepath.Join(wrapper, binName)); werr == nil {
					inner, ierr := os.ReadDir(wrapper)
					if ierr == nil {
						for _, ie := range inner {
							_ = os.Rename(filepath.Join(wrapper, ie.Name()), filepath.Join(stageDir, ie.Name()))
						}
						_ = os.Remove(wrapper)
					}
				}
			}
		}
	}

	// Ensure executable permission on BinaryRelPath / BinaryName.
	if binRel != "" {
		relPath, err := safeExtractPath(stageDir, binRel)
		if err != nil {
			return err
		}
		if fi, err := os.Stat(relPath); err == nil && !fi.IsDir() {
			if runtime.GOOS != "windows" {
				_ = os.Chmod(relPath, 0o755)
			}
			// If BinaryName is distinct from BinaryRelPath and not yet at root,
			// copy the binary to root so DetectServer immediately discovers it in
			// ManagedBinDir/<serverID>/.
			if binName != "" {
				rootBin, err := safeExtractPath(stageDir, binName)
				if err != nil {
					return err
				}
				if pathKey(rootBin) != pathKey(relPath) {
					if _, err := os.Stat(rootBin); errors.Is(err, os.ErrNotExist) {
						if err := copyExecutable(relPath, rootBin); err != nil {
							return err
						}
					}
				}
			}
		}
	}

	if binName != "" {
		rootBin, err := safeExtractPath(stageDir, binName)
		if err != nil {
			return err
		}
		if fi, err := os.Stat(rootBin); err == nil && !fi.IsDir() && runtime.GOOS != "windows" {
			_ = os.Chmod(rootBin, 0o755)
		}
	}
	return nil
}

func copyExecutable(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	return writeFileFromReader(dst, in, 0o755)
}

func promoteStageDir(stageDir, destDir string) error {
	backupDir := ""
	if _, err := os.Stat(destDir); err == nil {
		backupDir = destDir + ".old-" + fmt.Sprint(time.Now().UnixNano())
		if err := os.Rename(destDir, backupDir); err != nil {
			if rerr := os.RemoveAll(destDir); rerr != nil {
				return fmt.Errorf("lsp: replace managed dir %s: %w", destDir, err)
			}
			backupDir = ""
		}
	}
	if err := os.Rename(stageDir, destDir); err != nil {
		if backupDir != "" {
			_ = os.Rename(backupDir, destDir)
		}
		return fmt.Errorf("lsp: move extracted server into %s: %w", destDir, err)
	}
	if backupDir != "" {
		_ = os.RemoveAll(backupDir)
	}
	return nil
}

func sanitizeFileToken(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "lsp"
	}
	return b.String()
}
