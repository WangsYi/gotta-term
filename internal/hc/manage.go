package hc

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/netproxy"
)

// DefaultManifestURL points to the official herdr-core release manifest.
const DefaultManifestURL = "https://releases.herdr.dev/core/latest.json"

const (
	maxManifestSize = 2 << 20   // 2 MiB
	maxArchiveSize  = 256 << 20 // 256 MiB
	maxBinarySize   = 256 << 20 // 256 MiB
	maxNoticeSize   = 4 << 20   // 4 MiB
)

// ReleaseTarget describes one OS/architecture download entry in latest.json.
type ReleaseTarget struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
}

// ReleaseManifest describes the latest published herdr-core release.
type ReleaseManifest struct {
	Version    string                   `json:"version"`
	Generation int                      `json:"generation"`
	Notes      string                   `json:"notes"`
	Targets    map[string]ReleaseTarget `json:"targets"`
}

// BinaryInfo captures the discovered state of one candidate hc binary.
type BinaryInfo struct {
	Path    string
	Version string
	Source  string
	Exists  bool
	Err     string
}

// Inspection summarizes all detected local hc binaries and the active choice
// under Mode / CustomCfg.
type Inspection struct {
	Mode      string
	CustomCfg string
	Active    BinaryInfo
	System    BinaryInfo
	Default   BinaryInfo
	Managed   BinaryInfo
	Bundled   BinaryInfo
	Custom    BinaryInfo
	CheckedAt time.Time
}

// CoreStatus describes the herdr-core manager lifecycle state.
type CoreStatus string

const (
	CoreStatusIdle        CoreStatus = "idle"
	CoreStatusChecking    CoreStatus = "checking"
	CoreStatusUpToDate    CoreStatus = "up_to_date"
	CoreStatusAvailable   CoreStatus = "available"
	CoreStatusDownloading CoreStatus = "downloading"
	CoreStatusVerifying   CoreStatus = "verifying"
	CoreStatusInstalling  CoreStatus = "installing"
	CoreStatusInstalled   CoreStatus = "installed"
	CoreStatusError       CoreStatus = "error"
)

// ManagerSnapshot is an immutable snapshot of CoreManager state for UI rendering.
type ManagerSnapshot struct {
	Inspecting bool
	Inspection Inspection
	Status     CoreStatus
	Latest     *ReleaseManifest
	TargetKey  string
	Downloaded int64
	Total      int64
	LastCheck  time.Time
	Err        string
}

// ValidateDownloadURL rejects untrusted download schemes or hosts outside tests.
func ValidateDownloadURL(rawURL string, allowTestHTTP bool) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return fmt.Errorf("hc: invalid url: %w", err)
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return errors.New("hc: download url missing host")
	}
	if allowTestHTTP {
		if !strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https") {
			return fmt.Errorf("hc: unsupported url scheme %q", u.Scheme)
		}
		return nil
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return fmt.Errorf("hc: url must use https: %q", u.Scheme)
	}
	if host == "releases.herdr.dev" || host == "herdr.dev" || strings.HasSuffix(host, ".herdr.dev") {
		return nil
	}
	return fmt.Errorf("hc: untrusted download host %q", host)
}

// HostTargetKey returns the herdr-core release target key for goos/goarch.
func HostTargetKey(goos, goarch string) string {
	switch goos {
	case "windows":
		if goarch == "arm64" {
			return "windows-aarch64"
		}
		return "windows-x86_64"
	case "linux":
		if goarch == "arm64" {
			return "linux-aarch64"
		}
		return "linux-x86_64"
	case "darwin":
		if goarch == "arm64" {
			return "macos-aarch64"
		}
		return "macos-x86_64"
	default:
		return goos + "-" + goarch
	}
}

func selectManifestTarget(m *ReleaseManifest, goos, goarch string) (string, ReleaseTarget, bool) {
	if m == nil || len(m.Targets) == 0 {
		return "", ReleaseTarget{}, false
	}
	key := HostTargetKey(goos, goarch)
	if t, ok := m.Targets[key]; ok && strings.TrimSpace(t.URL) != "" {
		return key, t, true
	}
	// Windows on ARM64 runs x86_64 binaries via Windows emulation when a native
	// ARM64 build is not yet published in latest.json.
	if goos == "windows" && goarch == "arm64" {
		if t, ok := m.Targets["windows-x86_64"]; ok && strings.TrimSpace(t.URL) != "" {
			return "windows-x86_64", t, true
		}
	}
	return key, ReleaseTarget{}, false
}

// CompareVersions compares two semver strings ("0.1.22", "v0.1.17",
// "0.2.0-rc.1"): returns 1 if a > b, -1 if a < b, 0 if equal.
func CompareVersions(a, b string) int {
	a = strings.TrimSpace(strings.TrimPrefix(a, "v"))
	b = strings.TrimSpace(strings.TrimPrefix(b, "v"))
	a, _, _ = strings.Cut(a, "+")
	b, _, _ = strings.Cut(b, "+")
	if a == b {
		return 0
	}
	if a == "" {
		return -1
	}
	if b == "" {
		return 1
	}
	ar, apre, _ := strings.Cut(a, "-")
	br, bpre, _ := strings.Cut(b, "-")
	if c := compareCoreFields(ar, br); c != 0 {
		return c
	}
	switch {
	case apre == bpre:
		return 0
	case apre == "":
		return 1
	case bpre == "":
		return -1
	}
	return comparePreFields(apre, bpre)
}

func compareCoreFields(a, b string) int {
	af, bf := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(af) || i < len(bf); i++ {
		x, y := "0", "0"
		if i < len(af) && af[i] != "" {
			x = af[i]
		}
		if i < len(bf) && bf[i] != "" {
			y = bf[i]
		}
		if c := compareIdent(x, y); c != 0 {
			return c
		}
	}
	return 0
}

func comparePreFields(a, b string) int {
	af, bf := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(af) || i < len(bf); i++ {
		var x, y string
		if i < len(af) {
			x = af[i]
		}
		if i < len(bf) {
			y = bf[i]
		}
		if x == y {
			continue
		}
		if x == "" {
			return -1
		}
		if y == "" {
			return 1
		}
		if c := compareIdent(x, y); c != 0 {
			return c
		}
	}
	return 0
}

func compareIdent(x, y string) int {
	if x == y {
		return 0
	}
	xn, xerr := strconv.Atoi(x)
	yn, yerr := strconv.Atoi(y)
	switch {
	case xerr == nil && yerr == nil:
		if xn < yn {
			return -1
		}
		if xn > yn {
			return 1
		}
		return 0
	case xerr == nil:
		return -1
	case yerr == nil:
		return 1
	default:
		return strings.Compare(x, y)
	}
}

// Inspect probes all candidate hc locations and computes the active binary
// resolved under cfg, caching --version probes across matching paths.
func Inspect(ctx context.Context, cfg Config) Inspection {
	cfg.Mode = NormalizeMode(cfg.Mode)
	cfg.CustomPath = cleanBinaryPath(cfg.CustomPath)

	verCache := map[string]string{}
	versionOf := func(p string) string {
		if p == "" {
			return ""
		}
		if v, ok := verCache[p]; ok {
			return v
		}
		v := Version(ctx, p)
		verCache[p] = v
		return v
	}
	probe := func(p, src string) BinaryInfo {
		if !isRegularFile(p) {
			return BinaryInfo{Source: src}
		}
		return BinaryInfo{
			Path:    p,
			Version: versionOf(p),
			Source:  src,
			Exists:  true,
		}
	}

	ins := Inspection{
		Mode:      cfg.Mode,
		CustomCfg: cfg.CustomPath,
		System:    probe(lookPath(), SourcePath),
		Default:   probe(installDirBin(), SourceDefault),
		Managed:   probe(ManagedBin(), SourceManaged),
		Bundled:   probe(BundledBin(), SourceBundled),
		CheckedAt: time.Now(),
	}
	if cfg.CustomPath != "" {
		st, err := os.Stat(cfg.CustomPath)
		switch {
		case err != nil:
			ins.Custom = BinaryInfo{Path: cfg.CustomPath, Source: SourceCustom, Err: err.Error()}
		case st.IsDir():
			ins.Custom = BinaryInfo{Path: cfg.CustomPath, Source: SourceCustom, Err: fmt.Sprintf("%s is a directory", cfg.CustomPath)}
		default:
			ins.Custom = BinaryInfo{
				Path:    cfg.CustomPath,
				Version: versionOf(cfg.CustomPath),
				Source:  SourceCustom,
				Exists:  true,
			}
		}
	}

	switch cfg.Mode {
	case ModeCustom:
		if ins.Custom.Exists {
			ins.Active = ins.Custom
		} else if cfg.CustomPath == "" {
			ins.Active = BinaryInfo{Source: SourceCustom, Err: ErrCustomPathEmpty.Error()}
		} else {
			ins.Active = BinaryInfo{Path: cfg.CustomPath, Source: SourceCustom, Err: ins.Custom.Err}
		}
	case ModeSystem:
		if ins.System.Exists {
			ins.Active = ins.System
		} else {
			ins.Active = BinaryInfo{Source: SourcePath, Err: ErrNotInPath.Error()}
		}
	case ModeManaged:
		switch {
		case ins.Managed.Exists:
			ins.Active = ins.Managed
		case ins.Bundled.Exists:
			ins.Active = ins.Bundled
		default:
			ins.Active = BinaryInfo{Source: SourceManaged, Err: ErrNoBin.Error()}
		}
	default: // ModeAuto
		switch {
		case ins.System.Exists:
			ins.Active = ins.System
		case ins.Default.Exists:
			ins.Active = ins.Default
		case ins.Managed.Exists:
			ins.Active = ins.Managed
		case ins.Bundled.Exists:
			ins.Active = ins.Bundled
		default:
			ins.Active = BinaryInfo{Err: ErrNoBin.Error()}
		}
	}
	return ins
}

// ReleaseClient fetches herdr-core manifests and downloads verified archives.
type ReleaseClient struct {
	ManifestURL           string
	HTTP                  *http.Client
	AllowInsecureTestURLs bool
}

func (c *ReleaseClient) manifestURL() string {
	if c != nil && strings.TrimSpace(c.ManifestURL) != "" {
		return strings.TrimSpace(c.ManifestURL)
	}
	return DefaultManifestURL
}

func (c *ReleaseClient) httpClient() *http.Client {
	allowTest := c != nil && c.AllowInsecureTestURLs
	redirectCheck := func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("hc: too many redirects")
		}
		return ValidateDownloadURL(req.URL.String(), allowTest)
	}
	if c != nil && c.HTTP != nil {
		cl := *c.HTTP
		cl.CheckRedirect = redirectCheck
		return &cl
	}
	tr := netproxy.Transport()
	tr.ResponseHeaderTimeout = 30 * time.Second
	return &http.Client{
		Transport:     tr,
		CheckRedirect: redirectCheck,
	}
}

// FetchLatest downloads and decodes latest.json.
func (c *ReleaseClient) FetchLatest(ctx context.Context) (*ReleaseManifest, error) {
	rawURL := c.manifestURL()
	if err := ValidateDownloadURL(rawURL, c != nil && c.AllowInsecureTestURLs); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "gotta-term")

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("hc: release manifest HTTP %d", resp.StatusCode)
	}
	var m ReleaseManifest
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxManifestSize)).Decode(&m); err != nil {
		return nil, fmt.Errorf("hc: decode release manifest: %w", err)
	}
	m.Version = strings.TrimSpace(strings.TrimPrefix(m.Version, "v"))
	if m.Version == "" {
		return nil, errors.New("hc: release manifest missing version")
	}
	return &m, nil
}

// DownloadAndInstall downloads targetKey from manifest, verifies SHA-256,
// extracts the hc executable, and atomically installs it into destDir.
func (c *ReleaseClient) DownloadAndInstall(
	ctx context.Context,
	manifest *ReleaseManifest,
	targetKey string,
	destDir string,
	onStage func(CoreStatus),
	onProgress func(downloaded, total int64),
) (string, error) {
	if manifest == nil {
		return "", errors.New("hc: missing release manifest")
	}
	target, ok := manifest.Targets[targetKey]
	if !ok || strings.TrimSpace(target.URL) == "" {
		return "", fmt.Errorf("hc: no release target %q", targetKey)
	}
	if err := ValidateDownloadURL(target.URL, c != nil && c.AllowInsecureTestURLs); err != nil {
		return "", err
	}
	if strings.TrimSpace(destDir) == "" {
		return "", errors.New("hc: empty target directory")
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return "", fmt.Errorf("hc: create target dir: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.URL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "gotta-term")

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("hc: download HTTP %d", resp.StatusCode)
	}

	archFile, err := os.CreateTemp(destDir, ".dl-*")
	if err != nil {
		return "", fmt.Errorf("hc: create archive temp file: %w", err)
	}
	archPath := archFile.Name()
	defer func() {
		_ = archFile.Close()
		_ = os.Remove(archPath)
	}()

	total := resp.ContentLength
	h := sha256.New()
	mw := io.MultiWriter(archFile, h)
	var downloaded int64
	buf := make([]byte, 64*1024)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			downloaded += int64(n)
			if downloaded > maxArchiveSize {
				return "", fmt.Errorf("hc: archive exceeds max allowed size (%d bytes)", maxArchiveSize)
			}
			if _, werr := mw.Write(buf[:n]); werr != nil {
				return "", fmt.Errorf("hc: write archive: %w", werr)
			}
			if onProgress != nil {
				onProgress(downloaded, total)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return "", fmt.Errorf("hc: read archive: %w", rerr)
		}
	}
	if err := archFile.Close(); err != nil {
		return "", err
	}

	if onStage != nil {
		onStage(CoreStatusVerifying)
	}
	wantSum := strings.ToLower(strings.TrimSpace(target.SHA256))
	if wantSum != "" {
		gotSum := hex.EncodeToString(h.Sum(nil))
		if gotSum != wantSum {
			return "", fmt.Errorf("hc: sha256 mismatch (got %s, want %s)", gotSum, wantSum)
		}
	}

	if onStage != nil {
		onStage(CoreStatusInstalling)
	}
	staged, err := extractArchive(archPath, target.URL, destDir)
	if err != nil {
		return "", err
	}
	cleanupStaged := func() {
		if staged.stagedBin != "" {
			_ = os.Remove(staged.stagedBin)
		}
		for _, p := range staged.sidecars {
			_ = os.Remove(p)
		}
	}
	dstPath := filepath.Join(destDir, binName())
	if err := replaceBinary(dstPath, staged.stagedBin); err != nil {
		staged.stagedBin = ""
		cleanupStaged()
		return "", err
	}
	staged.stagedBin = ""
	for relPath, stagedSidecar := range staged.sidecars {
		dstSidecar := filepath.Join(destDir, filepath.FromSlash(relPath))
		if err := replaceBinary(dstSidecar, stagedSidecar); err != nil {
			delete(staged.sidecars, relPath)
			cleanupStaged()
			return "", fmt.Errorf("install %s: %w", relPath, err)
		}
		delete(staged.sidecars, relPath)
	}
	for name, content := range staged.notices {
		_ = os.WriteFile(filepath.Join(destDir, name), content, 0o644)
	}
	return dstPath, nil
}

type extractedArchive struct {
	stagedBin string
	sidecars  map[string]string
	notices   map[string][]byte
}

func extractArchive(archPath, rawURL, destDir string) (extractedArchive, error) {
	urlPath := rawURL
	if u, perr := url.Parse(rawURL); perr == nil {
		urlPath = u.Path
	}
	lower := strings.ToLower(urlPath)
	isZip := strings.HasSuffix(lower, ".zip")
	isTarGz := strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz")
	if !isZip && !isTarGz {
		f, ferr := os.Open(archPath)
		if ferr != nil {
			return extractedArchive{}, ferr
		}
		var hdr [4]byte
		_, _ = io.ReadFull(f, hdr[:])
		_ = f.Close()
		switch {
		case hdr[0] == 'P' && hdr[1] == 'K':
			isZip = true
		case hdr[0] == 0x1f && hdr[1] == 0x8b:
			isTarGz = true
		}
	}
	switch {
	case isZip:
		return extractZipBinary(archPath, destDir)
	case isTarGz:
		return extractTarGzBinary(archPath, destDir)
	default:
		return extractedArchive{}, fmt.Errorf("hc: unsupported archive format for %q", rawURL)
	}
}

func candidateBinNames() []string {
	if runtime.GOOS == "windows" {
		return []string{"hc.exe", "herdr-core.exe"}
	}
	return []string{"hc", "herdr-core"}
}

func archiveEntryPriority(entryName string) int {
	base := path.Base(strings.ReplaceAll(entryName, `\`, "/"))
	for i, want := range candidateBinNames() {
		if strings.EqualFold(base, want) {
			return len(candidateBinNames()) - i
		}
	}
	return 0
}

func isNoticeEntry(entryName string) (string, bool) {
	base := path.Base(strings.ReplaceAll(entryName, `\`, "/"))
	switch strings.ToUpper(base) {
	case "LICENSE":
		return "LICENSE", true
	case "THIRD-PARTY-NOTICES":
		return "THIRD-PARTY-NOTICES", true
	default:
		return "", false
	}
}

func writeStagedFile(r io.Reader, destDir string) (string, error) {
	f, err := os.CreateTemp(destDir, ".stage-*")
	if err != nil {
		return "", err
	}
	p := f.Name()
	n, cerr := io.Copy(f, io.LimitReader(r, maxBinarySize+1))
	if cerr != nil {
		_ = f.Close()
		_ = os.Remove(p)
		return "", cerr
	}
	if n == 0 || n > maxBinarySize {
		_ = f.Close()
		_ = os.Remove(p)
		return "", fmt.Errorf("hc: invalid extracted binary size %d", n)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(p)
		return "", err
	}
	if err := f.Chmod(0o755); err != nil && runtime.GOOS != "windows" {
		_ = f.Close()
		_ = os.Remove(p)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(p)
		return "", err
	}
	return p, nil
}

// conptyRelPath validates an archive entry under conpty/ and returns its
// normalized slash-separated path relative to destDir, rejecting traversal or
// drive-letter segments.
func conptyRelPath(entryName string) (string, bool) {
	clean := strings.TrimPrefix(strings.ReplaceAll(entryName, `\`, "/"), "/")
	if clean == "" {
		return "", false
	}
	parts := strings.Split(clean, "/")
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." || strings.Contains(seg, ":") {
			return "", false
		}
	}
	switch {
	case len(parts) >= 2 && strings.EqualFold(parts[0], "conpty"):
		parts[0] = "conpty"
		return path.Join(parts...), true
	case len(parts) >= 3 && strings.EqualFold(parts[1], "conpty"):
		parts[1] = "conpty"
		return path.Join(parts[1:]...), true
	default:
		return "", false
	}
}

func extractZipEntryFile(f *zip.File, stageDir string) (string, error) {
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		return "", err
	}
	rc, err := f.Open()
	if err != nil {
		return "", err
	}
	defer rc.Close()
	return writeStagedFile(rc, stageDir)
}

func extractZipBinary(archPath, destDir string) (extractedArchive, error) {
	zr, err := zip.OpenReader(archPath)
	if err != nil {
		return extractedArchive{}, fmt.Errorf("hc: open zip archive: %w", err)
	}
	defer zr.Close()

	var best *zip.File
	bestPrio := 0
	notices := map[string][]byte{}
	sidecars := map[string]string{}
	cleanupSidecars := func() {
		for _, p := range sidecars {
			_ = os.Remove(p)
		}
	}
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if p := archiveEntryPriority(f.Name); p > bestPrio {
			best = f
			bestPrio = p
		} else if rel, ok := conptyRelPath(f.Name); ok && f.UncompressedSize64 <= maxBinarySize {
			dst := filepath.Join(destDir, filepath.FromSlash(rel))
			stagedSidecar, serr := extractZipEntryFile(f, filepath.Dir(dst))
			if serr != nil {
				cleanupSidecars()
				return extractedArchive{}, fmt.Errorf("extract %s: %w", rel, serr)
			}
			if prev, exists := sidecars[rel]; exists {
				_ = os.Remove(prev)
			}
			sidecars[rel] = stagedSidecar
		} else if nName, ok := isNoticeEntry(f.Name); ok && f.UncompressedSize64 <= maxNoticeSize {
			if rc, oerr := f.Open(); oerr == nil {
				if data, rerr := io.ReadAll(io.LimitReader(rc, maxNoticeSize)); rerr == nil && len(data) > 0 {
					notices[nName] = data
				}
				_ = rc.Close()
			}
		}
	}
	if best == nil {
		cleanupSidecars()
		return extractedArchive{}, errors.New("hc: executable not found inside zip archive")
	}
	staged, err := extractZipEntryFile(best, destDir)
	if err != nil {
		cleanupSidecars()
		return extractedArchive{}, err
	}
	return extractedArchive{stagedBin: staged, sidecars: sidecars, notices: notices}, nil
}

func extractTarGzBinary(archPath, destDir string) (extractedArchive, error) {
	f, err := os.Open(archPath)
	if err != nil {
		return extractedArchive{}, err
	}
	defer f.Close()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return extractedArchive{}, fmt.Errorf("hc: open tar.gz archive: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	staged := ""
	bestPrio := 0
	notices := map[string][]byte{}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			if staged != "" {
				_ = os.Remove(staged)
			}
			return extractedArchive{}, fmt.Errorf("hc: read tar.gz entry: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		if p := archiveEntryPriority(hdr.Name); p > bestPrio {
			nextStaged, werr := writeStagedFile(tr, destDir)
			if werr != nil {
				if staged != "" {
					_ = os.Remove(staged)
				}
				return extractedArchive{}, werr
			}
			if staged != "" {
				_ = os.Remove(staged)
			}
			staged = nextStaged
			bestPrio = p
		} else if nName, ok := isNoticeEntry(hdr.Name); ok && hdr.Size <= maxNoticeSize {
			if data, rerr := io.ReadAll(io.LimitReader(tr, maxNoticeSize)); rerr == nil && len(data) > 0 {
				notices[nName] = data
			}
		}
	}
	if staged == "" {
		return extractedArchive{}, errors.New("hc: executable not found inside tar.gz archive")
	}
	return extractedArchive{stagedBin: staged, notices: notices}, nil
}

// CoreManagerConfig configures a CoreManager instance.
type CoreManagerConfig struct {
	Client  *ReleaseClient
	DestDir func() string
	GOOS    string
	GOARCH  string
}

// CoreManager orchestrates async local inspection and herdr-core downloads/updates.
type CoreManager struct {
	client  *ReleaseClient
	destDir func() string
	goos    string
	goarch  string

	mu          sync.Mutex
	snap        ManagerSnapshot
	opCancel    context.CancelFunc
	opSeq       uint64
	subs        map[int]func(ManagerSnapshot)
	nextSub     int
	onInstalled func(binPath, version string)
}

var (
	defaultMgrMu sync.Mutex
	defaultMgr   = NewCoreManager(CoreManagerConfig{})
)

// NewCoreManager creates a new CoreManager with defaults for omitted fields.
func NewCoreManager(cfg CoreManagerConfig) *CoreManager {
	cl := cfg.Client
	if cl == nil {
		cl = &ReleaseClient{}
	}
	dest := cfg.DestDir
	if dest == nil {
		dest = ManagedDir
	}
	goos := cfg.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := cfg.GOARCH
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	return &CoreManager{
		client:  cl,
		destDir: dest,
		goos:    goos,
		goarch:  goarch,
		snap: ManagerSnapshot{
			Status: CoreStatusIdle,
			Inspection: Inspection{
				Mode:      CurrentConfig().Mode,
				CustomCfg: CurrentConfig().CustomPath,
			},
		},
		subs: map[int]func(ManagerSnapshot){},
	}
}

// DefaultManager returns the process-wide herdr-core manager.
func DefaultManager() *CoreManager {
	defaultMgrMu.Lock()
	defer defaultMgrMu.Unlock()
	return defaultMgr
}

// SetDefaultManager swaps the process-wide herdr-core manager (primarily for tests)
// and returns the previous instance.
func SetDefaultManager(m *CoreManager) *CoreManager {
	defaultMgrMu.Lock()
	defer defaultMgrMu.Unlock()
	prev := defaultMgr
	if m != nil {
		defaultMgr = m
	}
	return prev
}

// Snapshot returns a copy of the latest manager state.
func (m *CoreManager) Snapshot() ManagerSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.snap
	if s.Latest != nil {
		cp := *s.Latest
		s.Latest = &cp
	}
	return s
}

// Subscribe registers a listener notified whenever manager state changes.
func (m *CoreManager) Subscribe(fn func(ManagerSnapshot)) func() {
	m.mu.Lock()
	m.nextSub++
	id := m.nextSub
	m.subs[id] = fn
	m.mu.Unlock()
	return func() {
		m.mu.Lock()
		delete(m.subs, id)
		m.mu.Unlock()
	}
}

// SetOnInstalled sets a callback invoked after a managed binary is installed.
func (m *CoreManager) SetOnInstalled(fn func(binPath, version string)) {
	m.mu.Lock()
	m.onInstalled = fn
	m.mu.Unlock()
}

func (m *CoreManager) notify() {
	m.mu.Lock()
	snap := m.snap
	if snap.Latest != nil {
		cp := *snap.Latest
		snap.Latest = &cp
	}
	fns := make([]func(ManagerSnapshot), 0, len(m.subs))
	for _, fn := range m.subs {
		fns = append(fns, fn)
	}
	m.mu.Unlock()
	for _, fn := range fns {
		fn(snap)
	}
}

// InspectAsync probes local hc binaries off the caller goroutine.
func (m *CoreManager) InspectAsync() {
	m.mu.Lock()
	if m.snap.Inspecting {
		m.mu.Unlock()
		return
	}
	m.snap.Inspecting = true
	cfg := CurrentConfig()
	m.mu.Unlock()
	m.notify()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		ins := Inspect(ctx, cfg)
		m.mu.Lock()
		m.snap.Inspecting = false
		m.snap.Inspection = ins
		m.mu.Unlock()
		m.notify()
	}()
}

// CheckLatest inspects local installations and checks latest.json for updates.
func (m *CoreManager) CheckLatest() {
	m.mu.Lock()
	switch m.snap.Status {
	case CoreStatusChecking, CoreStatusDownloading, CoreStatusVerifying, CoreStatusInstalling:
		m.mu.Unlock()
		return
	}
	m.opSeq++
	seq := m.opSeq
	if m.opCancel != nil {
		m.opCancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	m.opCancel = cancel
	m.snap.Status = CoreStatusChecking
	m.snap.Inspecting = true
	m.snap.Err = ""
	cfg := CurrentConfig()
	m.mu.Unlock()
	m.notify()

	go func() {
		defer cancel()
		ins := Inspect(ctx, cfg)
		latest, err := m.client.FetchLatest(ctx)

		m.mu.Lock()
		if m.opSeq != seq {
			m.mu.Unlock()
			return
		}
		m.opCancel = nil
		m.snap.Inspecting = false
		m.snap.Inspection = ins
		m.snap.LastCheck = time.Now()
		if err != nil {
			if ctx.Err() == context.Canceled {
				if m.snap.Latest != nil {
					m.snap.Status = CoreStatusAvailable
				} else {
					m.snap.Status = CoreStatusIdle
				}
			} else {
				m.snap.Status = CoreStatusError
				m.snap.Err = err.Error()
			}
			m.mu.Unlock()
			m.notify()
			return
		}
		m.snap.Latest = latest
		if key, _, ok := selectManifestTarget(latest, m.goos, m.goarch); ok {
			m.snap.TargetKey = key
		} else {
			m.snap.TargetKey = HostTargetKey(m.goos, m.goarch)
		}
		cur := ins.Managed.Version
		if cur == "" {
			cur = ins.Bundled.Version
		}
		if cur != "" && CompareVersions(latest.Version, cur) <= 0 {
			m.snap.Status = CoreStatusUpToDate
		} else {
			m.snap.Status = CoreStatusAvailable
		}
		m.mu.Unlock()
		m.notify()
	}()
}

// DownloadAndInstall fetches the latest release archive (reusing a previously
// fetched manifest if already cached), verifies its SHA-256, and installs it
// into ManagedDir().
func (m *CoreManager) DownloadAndInstall() {
	m.mu.Lock()
	switch m.snap.Status {
	case CoreStatusChecking, CoreStatusDownloading, CoreStatusVerifying, CoreStatusInstalling:
		m.mu.Unlock()
		return
	}
	m.opSeq++
	seq := m.opSeq
	if m.opCancel != nil {
		m.opCancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	m.opCancel = cancel
	var cached *ReleaseManifest
	if m.snap.Latest != nil {
		cp := *m.snap.Latest
		cached = &cp
	}
	m.snap.Status = CoreStatusDownloading
	m.snap.Downloaded = 0
	m.snap.Total = 0
	m.snap.Err = ""
	m.mu.Unlock()
	m.notify()

	go func() {
		defer cancel()
		manifest := cached
		if manifest == nil {
			var err error
			manifest, err = m.client.FetchLatest(ctx)
			if err != nil {
				m.finishOpError(seq, ctx, err)
				return
			}
			m.mu.Lock()
			if m.opSeq != seq {
				m.mu.Unlock()
				return
			}
			m.snap.Latest = manifest
			m.snap.LastCheck = time.Now()
			m.mu.Unlock()
		}

		targetKey, _, ok := selectManifestTarget(manifest, m.goos, m.goarch)
		if !ok {
			m.finishOpError(seq, ctx, fmt.Errorf("hc: no herdr-core build published for %s/%s", m.goos, m.goarch))
			return
		}
		m.mu.Lock()
		if m.opSeq != seq {
			m.mu.Unlock()
			return
		}
		m.snap.TargetKey = targetKey
		m.mu.Unlock()

		destDir := m.destDir()
		installedPath, err := m.client.DownloadAndInstall(
			ctx,
			manifest,
			targetKey,
			destDir,
			func(stage CoreStatus) {
				m.mu.Lock()
				if m.opSeq != seq {
					m.mu.Unlock()
					return
				}
				m.snap.Status = stage
				m.mu.Unlock()
				m.notify()
			},
			func(downloaded, total int64) {
				m.mu.Lock()
				if m.opSeq != seq {
					m.mu.Unlock()
					return
				}
				m.snap.Downloaded = downloaded
				m.snap.Total = total
				m.mu.Unlock()
				m.notify()
			},
		)
		if err != nil {
			m.finishOpError(seq, ctx, err)
			return
		}

		m.mu.Lock()
		if m.opSeq != seq {
			m.mu.Unlock()
			return
		}
		cb := m.onInstalled
		ver := manifest.Version
		m.mu.Unlock()

		if cb != nil {
			cb(installedPath, ver)
		}

		ins := Inspect(ctx, CurrentConfig())
		m.mu.Lock()
		if m.opSeq != seq {
			m.mu.Unlock()
			return
		}
		m.opCancel = nil
		m.snap.Inspecting = false
		m.snap.Inspection = ins
		m.snap.Status = CoreStatusInstalled
		m.snap.Downloaded = 0
		m.snap.Total = 0
		m.snap.Err = ""
		m.mu.Unlock()
		m.notify()
	}()
}

func (m *CoreManager) finishOpError(seq uint64, ctx context.Context, err error) {
	m.mu.Lock()
	if m.opSeq != seq {
		m.mu.Unlock()
		return
	}
	m.opCancel = nil
	if ctx.Err() == context.Canceled || errors.Is(err, context.Canceled) {
		if m.snap.Latest != nil {
			m.snap.Status = CoreStatusAvailable
		} else {
			m.snap.Status = CoreStatusIdle
		}
		m.snap.Downloaded = 0
		m.snap.Total = 0
		m.snap.Err = ""
	} else {
		m.snap.Status = CoreStatusError
		m.snap.Err = err.Error()
	}
	m.mu.Unlock()
	m.notify()
}

// Cancel aborts any active check or download.
func (m *CoreManager) Cancel() {
	m.mu.Lock()
	m.opSeq++
	if m.opCancel != nil {
		m.opCancel()
		m.opCancel = nil
	}
	switch m.snap.Status {
	case CoreStatusChecking, CoreStatusDownloading, CoreStatusVerifying, CoreStatusInstalling:
		if m.snap.Latest != nil {
			m.snap.Status = CoreStatusAvailable
		} else {
			m.snap.Status = CoreStatusIdle
		}
		m.snap.Inspecting = false
		m.snap.Downloaded = 0
		m.snap.Total = 0
		m.snap.Err = ""
	}
	m.mu.Unlock()
	m.notify()
}

// ResetError clears a transient failure state back to Idle or Available.
func (m *CoreManager) ResetError() {
	m.mu.Lock()
	if m.snap.Status == CoreStatusError {
		if m.snap.Latest != nil {
			m.snap.Status = CoreStatusAvailable
		} else {
			m.snap.Status = CoreStatusIdle
		}
		m.snap.Err = ""
	}
	m.mu.Unlock()
	m.notify()
}
