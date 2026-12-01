// Package updater checks GitHub Releases for newer Gotta builds, verifies
// downloaded installers or binaries against SHA256SUMS.txt, and applies them.
package updater

import (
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
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/netproxy"

	"gotta/internal/config"
)

// InstallMode identifies how this Gotta copy was distributed on disk so
// auto-updates select the matching release asset and apply strategy.
type InstallMode int

const (
	ModeInstallerWithHC InstallMode = iota
	ModeInstallerStandalone
	ModePortable
)

// String returns a short identifier for the install mode.
func (m InstallMode) String() string {
	switch m {
	case ModeInstallerWithHC:
		return "installer-with-hc"
	case ModeInstallerStandalone:
		return "installer-standalone"
	case ModePortable:
		return "portable"
	default:
		return "unknown"
	}
}

// Status is the current auto-updater lifecycle state.
type Status string

const (
	StatusIdle        Status = "idle"
	StatusChecking    Status = "checking"
	StatusUpToDate    Status = "up_to_date"
	StatusAvailable   Status = "available"
	StatusDownloading Status = "downloading"
	StatusVerifying   Status = "verifying"
	StatusApplying    Status = "applying"
	StatusError       Status = "error"
)

// Asset describes one downloadable release file.
type Asset struct {
	Name string
	URL  string
	Size int64
}

// Release describes a newer GitHub Release eligible for this install mode.
type Release struct {
	Tag          string
	Version      string
	Notes        string
	HTMLURL      string
	PublishedAt  time.Time
	Prerelease   bool
	Asset        Asset
	ChecksumsURL string
}

// Snapshot is an immutable view of the updater state for the UI.
type Snapshot struct {
	Status         Status
	CurrentVersion string
	Mode           InstallMode
	Release        *Release
	Downloaded     int64
	Total          int64
	LastCheck      time.Time
	Err            string
	Manual         bool
}

const (
	maxChecksumsSize = 2 << 20   // 2 MiB
	maxAssetSize     = 256 << 20 // 256 MiB
)

var trustedDownloadHosts = map[string]bool{
	"github.com":                            true,
	"api.github.com":                        true,
	"objects.githubusercontent.com":         true,
	"release-assets.githubusercontent.com":  true,
	"github-releases.githubusercontent.com": true,
}

// CompareVersions compares two semver-style strings ("0.1.6", "v0.1.5",
// "0.2.0-beta.1"): returns 1 if a > b, -1 if a < b, 0 if equal.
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

// ParseSHA256Sums parses a sha256sum file into filename-basename -> hex digest.
func ParseSHA256Sums(text string) map[string]string {
	out := map[string]string{}
	for _, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		sep := strings.IndexAny(line, " \t")
		if sep <= 0 {
			continue
		}
		sum := strings.ToLower(strings.TrimSpace(line[:sep]))
		if !isHex64(sum) {
			continue
		}
		name := strings.TrimSpace(line[sep:])
		name = strings.TrimPrefix(name, "*")
		name = strings.ReplaceAll(name, `\`, "/")
		base := filepath.Base(name)
		if base == "" || base == "." {
			continue
		}
		out[base] = sum
	}
	return out
}

func isHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// SelectAsset picks the matching release asset for mode.
func SelectAsset(assets []Asset, mode InstallMode) (Asset, error) {
	find := func(pred func(Asset) bool) (Asset, bool) {
		for _, a := range assets {
			if pred(a) {
				return a, true
			}
		}
		return Asset{}, false
	}
	isWithHC := func(a Asset) bool {
		return strings.HasSuffix(a.Name, "-with-hc.exe")
	}
	isStandalone := func(a Asset) bool {
		return strings.Contains(a.Name, "-setup-") && strings.HasSuffix(a.Name, ".exe") && !strings.HasSuffix(a.Name, "-with-hc.exe")
	}
	isPortable := func(a Asset) bool {
		return strings.EqualFold(a.Name, "gotta.exe")
	}

	switch mode {
	case ModeInstallerWithHC:
		if a, ok := find(isWithHC); ok {
			return a, nil
		}
		if a, ok := find(isStandalone); ok {
			return a, nil
		}
		if a, ok := find(isPortable); ok {
			return a, nil
		}
	case ModeInstallerStandalone:
		if a, ok := find(isStandalone); ok {
			return a, nil
		}
		if a, ok := find(isPortable); ok {
			return a, nil
		}
	case ModePortable:
		if a, ok := find(isPortable); ok {
			return a, nil
		}
	}
	return Asset{}, fmt.Errorf("updater: no matching asset found for mode %s", mode)
}

// ValidateDownloadURL rejects non-HTTPS URLs and untrusted hosts outside tests.
func ValidateDownloadURL(rawURL string, allowTestHTTP bool) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return fmt.Errorf("invalid url: %w", err)
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return errors.New("download url missing host")
	}
	if allowTestHTTP {
		if u.Scheme != "http" && u.Scheme != "https" {
			return fmt.Errorf("unsupported url scheme %q", u.Scheme)
		}
		return nil
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return fmt.Errorf("download url must use https: %q", u.Scheme)
	}
	if trustedDownloadHosts[host] || strings.HasSuffix(host, ".githubusercontent.com") {
		return nil
	}
	return fmt.Errorf("untrusted download host %q", host)
}

// Client talks to GitHub Releases to check and download verified updates.
type Client struct {
	Repo                  string
	APIBase               string
	WebBase               string
	HTTP                  *http.Client
	AllowInsecureTestURLs bool
}

func (c *Client) repo() string {
	if c != nil && c.Repo != "" {
		return c.Repo
	}
	return config.Repo
}

func (c *Client) apiBase() string {
	if c != nil && c.APIBase != "" {
		return strings.TrimRight(c.APIBase, "/")
	}
	return "https://api.github.com"
}

func (c *Client) webBase() string {
	if c != nil && c.WebBase != "" {
		return strings.TrimRight(c.WebBase, "/")
	}
	return "https://github.com"
}

func (c *Client) httpClient() *http.Client {
	if c != nil && c.HTTP != nil {
		return c.HTTP
	}
	tr := netproxy.Transport()
	tr.ResponseHeaderTimeout = 30 * time.Second
	return &http.Client{Transport: tr}
}

type ghRelease struct {
	TagName     string    `json:"tag_name"`
	Name        string    `json:"name"`
	Body        string    `json:"body"`
	HTMLURL     string    `json:"html_url"`
	Draft       bool      `json:"draft"`
	Prerelease  bool      `json:"prerelease"`
	PublishedAt time.Time `json:"published_at"`
	Assets      []ghAsset `json:"assets"`
}

type ghAsset struct {
	Name               string `json:"name"`
	Size               int64  `json:"size"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

// CheckLatest checks GitHub Releases for a release newer than currentVersion.
// Returns (nil, nil) when the running build is already up to date.
func (c *Client) CheckLatest(ctx context.Context, currentVersion string, mode InstallMode, includePrereleases bool) (*Release, error) {
	if includePrereleases {
		return c.checkPrereleases(ctx, currentVersion, mode)
	}
	endpoint := fmt.Sprintf("%s/repos/%s/releases/latest", c.apiBase(), c.repo())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "gotta-term/"+currentVersion)

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
		return c.checkViaWebRedirect(ctx, currentVersion, mode)
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("github releases check failed: HTTP %d", resp.StatusCode)
	}

	var gr ghRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&gr); err != nil {
		return nil, fmt.Errorf("decode release metadata: %w", err)
	}
	return c.releaseFromGH(gr, currentVersion, mode)
}

func (c *Client) checkPrereleases(ctx context.Context, currentVersion string, mode InstallMode) (*Release, error) {
	endpoint := fmt.Sprintf("%s/repos/%s/releases?per_page=10", c.apiBase(), c.repo())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "gotta-term/"+currentVersion)

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("github releases check failed: HTTP %d", resp.StatusCode)
	}

	var list []ghRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&list); err != nil {
		return nil, fmt.Errorf("decode releases list: %w", err)
	}
	var best *ghRelease
	for i := range list {
		gr := &list[i]
		if gr.Draft {
			continue
		}
		if best == nil || CompareVersions(gr.TagName, best.TagName) > 0 {
			best = gr
		}
	}
	if best == nil {
		return nil, nil
	}
	return c.releaseFromGH(*best, currentVersion, mode)
}

func (c *Client) releaseFromGH(gr ghRelease, currentVersion string, mode InstallMode) (*Release, error) {
	if gr.Draft || gr.TagName == "" {
		return nil, nil
	}
	ver := strings.TrimPrefix(gr.TagName, "v")
	if CompareVersions(ver, currentVersion) <= 0 {
		return nil, nil
	}
	assets := make([]Asset, 0, len(gr.Assets))
	var sumsURL string
	for _, a := range gr.Assets {
		if a.Name == "SHA256SUMS.txt" {
			sumsURL = a.BrowserDownloadURL
		}
		assets = append(assets, Asset{Name: a.Name, URL: a.BrowserDownloadURL, Size: a.Size})
	}
	if sumsURL == "" {
		return nil, errors.New("release is missing SHA256SUMS.txt")
	}
	chosen, err := SelectAsset(assets, mode)
	if err != nil {
		return nil, err
	}
	return &Release{
		Tag:          gr.TagName,
		Version:      ver,
		Notes:        strings.TrimSpace(gr.Body),
		HTMLURL:      gr.HTMLURL,
		PublishedAt:  gr.PublishedAt,
		Prerelease:   gr.Prerelease,
		Asset:        chosen,
		ChecksumsURL: sumsURL,
	}, nil
}

// checkViaWebRedirect falls back to https://github.com/<repo>/releases/latest
// redirect target when the GitHub API is rate-limited (HTTP 403/429).
func (c *Client) checkViaWebRedirect(ctx context.Context, currentVersion string, mode InstallMode) (*Release, error) {
	latestURL := fmt.Sprintf("%s/%s/releases/latest", c.webBase(), c.repo())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, latestURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "gotta-term/"+currentVersion)

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("release redirect fallback failed: HTTP %d", resp.StatusCode)
	}
	finalURL := ""
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}
	idx := strings.LastIndex(finalURL, "/releases/tag/")
	if idx < 0 {
		return nil, errors.New("could not resolve latest release tag from GitHub")
	}
	tag := strings.Trim(finalURL[idx+len("/releases/tag/"):], "/")
	if tag == "" || strings.Contains(tag, "/") {
		return nil, fmt.Errorf("invalid resolved release tag %q", tag)
	}
	ver := strings.TrimPrefix(tag, "v")
	if CompareVersions(ver, currentVersion) <= 0 {
		return nil, nil
	}
	name := defaultAssetName(ver, mode)
	dlBase := fmt.Sprintf("%s/%s/releases/download/%s", c.webBase(), c.repo(), tag)
	return &Release{
		Tag:          tag,
		Version:      ver,
		HTMLURL:      finalURL,
		Asset:        Asset{Name: name, URL: dlBase + "/" + name},
		ChecksumsURL: dlBase + "/SHA256SUMS.txt",
	}, nil
}

func defaultAssetName(ver string, mode InstallMode) string {
	arch := runtime.GOARCH
	if arch != "amd64" && arch != "arm64" {
		arch = "amd64"
	}
	switch mode {
	case ModeInstallerWithHC:
		return fmt.Sprintf("gotta-setup-%s-%s-with-hc.exe", ver, arch)
	case ModeInstallerStandalone:
		return fmt.Sprintf("gotta-setup-%s-%s.exe", ver, arch)
	default:
		return "gotta.exe"
	}
}

// DownloadAndVerify downloads SHA256SUMS.txt and the target release asset into
// destDir, verifying the exact SHA-256 checksum before returning the file path.
func (c *Client) DownloadAndVerify(ctx context.Context, rel Release, destDir string, onProgress func(downloaded, total int64)) (string, error) {
	if rel.ChecksumsURL == "" {
		return "", errors.New("release missing checksums URL")
	}
	allowHTTP := c != nil && c.AllowInsecureTestURLs
	if err := ValidateDownloadURL(rel.ChecksumsURL, allowHTTP); err != nil {
		return "", fmt.Errorf("checksums URL rejected: %w", err)
	}
	if err := ValidateDownloadURL(rel.Asset.URL, allowHTTP); err != nil {
		return "", fmt.Errorf("asset URL rejected: %w", err)
	}

	sumsReq, err := http.NewRequestWithContext(ctx, http.MethodGet, rel.ChecksumsURL, nil)
	if err != nil {
		return "", err
	}
	sumsReq.Header.Set("User-Agent", "gotta-term/"+config.CurrentVersion())
	sumsResp, err := c.httpClient().Do(sumsReq)
	if err != nil {
		return "", fmt.Errorf("download SHA256SUMS.txt: %w", err)
	}
	sumsBody, err := io.ReadAll(io.LimitReader(sumsResp.Body, maxChecksumsSize))
	sumsResp.Body.Close()
	if err != nil {
		return "", fmt.Errorf("read SHA256SUMS.txt: %w", err)
	}
	if sumsResp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download SHA256SUMS.txt: HTTP %d", sumsResp.StatusCode)
	}
	sums := ParseSHA256Sums(string(sumsBody))
	wantSum, ok := sums[filepath.Base(rel.Asset.Name)]
	if !ok {
		return "", fmt.Errorf("checksum missing for %s", rel.Asset.Name)
	}

	assetReq, err := http.NewRequestWithContext(ctx, http.MethodGet, rel.Asset.URL, nil)
	if err != nil {
		return "", err
	}
	assetReq.Header.Set("User-Agent", "gotta-term/"+config.CurrentVersion())
	assetResp, err := c.httpClient().Do(assetReq)
	if err != nil {
		return "", fmt.Errorf("download %s: %w", rel.Asset.Name, err)
	}
	defer assetResp.Body.Close()
	if assetResp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download %s: HTTP %d", rel.Asset.Name, assetResp.StatusCode)
	}
	if ValidateDownloadURL(assetResp.Request.URL.String(), allowHTTP) != nil {
		return "", fmt.Errorf("redirect target rejected: %s", assetResp.Request.URL.Redacted())
	}

	total := rel.Asset.Size
	if assetResp.ContentLength > 0 {
		total = assetResp.ContentLength
	}
	if total > maxAssetSize {
		return "", fmt.Errorf("asset exceeds maximum allowed size (%d bytes)", total)
	}

	dstPath := filepath.Join(destDir, filepath.Base(rel.Asset.Name))
	f, err := os.Create(dstPath)
	if err != nil {
		return "", err
	}

	hasher := sha256.New()
	var downloaded int64
	var lastReported int64
	lastTick := time.Now()
	if onProgress != nil {
		onProgress(0, total)
	}

	buf := make([]byte, 64*1024)
	limited := io.LimitReader(assetResp.Body, maxAssetSize+1)
	for {
		n, rerr := limited.Read(buf)
		if n > 0 {
			downloaded += int64(n)
			if downloaded > maxAssetSize {
				_ = f.Close()
				_ = os.Remove(dstPath)
				return "", fmt.Errorf("asset exceeds maximum allowed size")
			}
			if _, werr := f.Write(buf[:n]); werr != nil {
				_ = f.Close()
				_ = os.Remove(dstPath)
				return "", werr
			}
			_, _ = hasher.Write(buf[:n])
			if onProgress != nil && (downloaded-lastReported >= 256*1024 || time.Since(lastTick) >= 100*time.Millisecond) {
				onProgress(downloaded, total)
				lastReported = downloaded
				lastTick = time.Now()
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			_ = f.Close()
			_ = os.Remove(dstPath)
			return "", fmt.Errorf("download %s: %w", rel.Asset.Name, rerr)
		}
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(dstPath)
		return "", err
	}
	if onProgress != nil {
		onProgress(downloaded, total)
	}

	gotSum := hex.EncodeToString(hasher.Sum(nil))
	if !strings.EqualFold(gotSum, wantSum) {
		_ = os.Remove(dstPath)
		return "", fmt.Errorf("sha256 mismatch for %s: got %s, want %s", rel.Asset.Name, gotSum, wantSum)
	}
	return dstPath, nil
}

// ManagerConfig wires side effects into a Manager for app use or tests.
type ManagerConfig struct {
	Client         *Client
	CurrentVersion func() string
	ExePath        func() (string, error)
	DetectMode     func(exePath string) InstallMode
	Apply          func(mode InstallMode, exePath, downloadedPath, workDir, version string) (relaunchSelf bool, err error)
}

// Manager coordinates background checks, downloads, verification, and UI updates.
type Manager struct {
	mu                sync.Mutex
	client            *Client
	currentVersion    func() string
	exePath           func() (string, error)
	detectMode        func(string) InstallMode
	applyFn           func(InstallMode, string, string, string, string) (bool, error)
	onBeforeRestart   func(portableRelaunch bool)
	skippedVersion    func() string
	setSkippedVersion func(string)

	snap   Snapshot
	cancel context.CancelFunc
	subs   map[int]func(Snapshot)
	nextID int
	bgStop chan struct{}
}

// NewManager creates an isolated Manager with the provided configuration.
func NewManager(cfg ManagerConfig) *Manager {
	if cfg.Client == nil {
		cfg.Client = &Client{}
	}
	if cfg.CurrentVersion == nil {
		cfg.CurrentVersion = config.CurrentVersion
	}
	if cfg.ExePath == nil {
		cfg.ExePath = os.Executable
	}
	if cfg.DetectMode == nil {
		cfg.DetectMode = DetectInstallMode
	}
	if cfg.Apply == nil {
		cfg.Apply = ApplyDownloaded
	}
	mode := ModePortable
	if exe, err := cfg.ExePath(); err == nil && exe != "" {
		mode = cfg.DetectMode(exe)
	}
	return &Manager{
		client:         cfg.Client,
		currentVersion: cfg.CurrentVersion,
		exePath:        cfg.ExePath,
		detectMode:     cfg.DetectMode,
		applyFn:        cfg.Apply,
		snap: Snapshot{
			Status:         StatusIdle,
			CurrentVersion: cfg.CurrentVersion(),
			Mode:           mode,
		},
		subs: map[int]func(Snapshot){},
	}
}

var (
	defaultMu  sync.Mutex
	defaultMgr *Manager
)

// Default returns the process-wide updater Manager.
func Default() *Manager {
	defaultMu.Lock()
	defer defaultMu.Unlock()
	if defaultMgr == nil {
		defaultMgr = NewManager(ManagerConfig{})
	}
	return defaultMgr
}

// SetDefault overrides the process-wide Manager (tests) and returns the prior one.
func SetDefault(m *Manager) *Manager {
	defaultMu.Lock()
	defer defaultMu.Unlock()
	prev := defaultMgr
	defaultMgr = m
	return prev
}

// Snapshot returns a copy of the current updater state.
func (m *Manager) Snapshot() Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.snap
	if cur := m.currentVersion(); cur != "" {
		s.CurrentVersion = cur
	}
	if m.snap.Release != nil {
		cp := *m.snap.Release
		s.Release = &cp
	}
	return s
}

// Subscribe registers fn for state changes and returns an unsubscribe closure.
func (m *Manager) Subscribe(fn func(Snapshot)) func() {
	m.mu.Lock()
	m.nextID++
	id := m.nextID
	if m.subs == nil {
		m.subs = map[int]func(Snapshot){}
	}
	m.subs[id] = fn
	m.mu.Unlock()
	return func() {
		m.mu.Lock()
		delete(m.subs, id)
		m.mu.Unlock()
	}
}

func (m *Manager) emitLocked() Snapshot {
	s := m.snap
	if cur := m.currentVersion(); cur != "" {
		s.CurrentVersion = cur
	}
	if m.snap.Release != nil {
		cp := *m.snap.Release
		s.Release = &cp
	}
	fns := make([]func(Snapshot), 0, len(m.subs))
	for _, f := range m.subs {
		fns = append(fns, f)
	}
	go func() {
		for _, f := range fns {
			f(s)
		}
	}()
	return s
}

// SetOnBeforeRestart registers the shutdown/relaunch callback run after an
// update is staged cleanly.
func (m *Manager) SetOnBeforeRestart(fn func(portableRelaunch bool)) {
	m.mu.Lock()
	m.onBeforeRestart = fn
	m.mu.Unlock()
}

// SetSkippedHooks binds persistence for skipped release versions.
func (m *Manager) SetSkippedHooks(get func() string, set func(string)) {
	m.mu.Lock()
	m.skippedVersion = get
	m.setSkippedVersion = set
	m.mu.Unlock()
}

// StartBackground enables periodic update checks (an initial check after
// initialDelay, then every interval). Calling it again replaces prior timers.
func (m *Manager) StartBackground(initialDelay, interval time.Duration) {
	m.mu.Lock()
	if m.bgStop != nil {
		close(m.bgStop)
	}
	stop := make(chan struct{})
	m.bgStop = stop
	m.mu.Unlock()

	if initialDelay <= 0 {
		initialDelay = 8 * time.Second
	}
	if interval <= 0 {
		interval = 12 * time.Hour
	}
	go func() {
		t0 := time.NewTimer(initialDelay)
		defer t0.Stop()
		select {
		case <-stop:
			return
		case <-t0.C:
			m.Check(false)
		}
		tk := time.NewTicker(interval)
		defer tk.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tk.C:
				m.Check(false)
			}
		}
	}()
}

// StopBackground stops periodic background checks.
func (m *Manager) StopBackground() {
	m.mu.Lock()
	if m.bgStop != nil {
		close(m.bgStop)
		m.bgStop = nil
	}
	m.mu.Unlock()
}

// Check asynchronously queries GitHub Releases for a newer version.
func (m *Manager) Check(manual bool) {
	m.mu.Lock()
	switch m.snap.Status {
	case StatusChecking, StatusDownloading, StatusVerifying, StatusApplying:
		if manual {
			m.snap.Manual = true
			m.emitLocked()
		}
		m.mu.Unlock()
		return
	}
	ver := m.currentVersion()
	mode := m.snap.Mode
	if exe, err := m.exePath(); err == nil && exe != "" {
		mode = m.detectMode(exe)
		m.snap.Mode = mode
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.snap.CurrentVersion = ver
	m.snap.Status = StatusChecking
	m.snap.Err = ""
	m.snap.Downloaded = 0
	m.snap.Total = 0
	m.snap.Manual = manual
	m.emitLocked()
	client := m.client
	skipFn := m.skippedVersion
	m.mu.Unlock()

	go func() {
		rel, err := client.CheckLatest(ctx, ver, mode, false)
		m.mu.Lock()
		defer m.mu.Unlock()
		if ctx.Err() != nil {
			return
		}
		m.cancel = nil
		if err != nil {
			if manual {
				m.snap.Status = StatusError
				m.snap.Err = err.Error()
			} else {
				m.snap.Status = StatusIdle
				m.snap.Err = ""
			}
			m.emitLocked()
			return
		}
		m.snap.LastCheck = time.Now()
		m.snap.Err = ""
		if rel == nil {
			m.snap.Release = nil
			m.snap.Status = StatusUpToDate
			m.emitLocked()
			return
		}
		if !manual && skipFn != nil {
			if sk := strings.TrimSpace(skipFn()); sk != "" && CompareVersions(rel.Version, sk) == 0 {
				m.snap.Release = nil
				m.snap.Status = StatusUpToDate
				m.emitLocked()
				return
			}
		}
		m.snap.Release = rel
		m.snap.Status = StatusAvailable
		m.snap.Total = rel.Asset.Size
		m.emitLocked()
	}()
}

// DownloadAndApply downloads the available release, verifies SHA-256, applies
// the update, and invokes OnBeforeRestart.
func (m *Manager) DownloadAndApply() {
	m.mu.Lock()
	if m.snap.Release == nil {
		m.mu.Unlock()
		return
	}
	switch m.snap.Status {
	case StatusDownloading, StatusVerifying, StatusApplying, StatusChecking:
		m.mu.Unlock()
		return
	}
	rel := *m.snap.Release
	mode := m.snap.Mode
	exe := ""
	var exeErr error
	if exe, exeErr = m.exePath(); exeErr == nil && exe != "" {
		mode = m.detectMode(exe)
		m.snap.Mode = mode
	}
	if exeErr != nil || exe == "" {
		m.snap.Status = StatusError
		m.snap.Err = fmt.Sprintf("locate executable: %v", exeErr)
		m.emitLocked()
		m.mu.Unlock()
		return
	}

	workDir, werr := os.MkdirTemp("", "gotta-update-*")
	if werr != nil {
		m.snap.Status = StatusError
		m.snap.Err = werr.Error()
		m.emitLocked()
		m.mu.Unlock()
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.snap.Status = StatusDownloading
	m.snap.Downloaded = 0
	m.snap.Total = rel.Asset.Size
	m.snap.Err = ""
	m.emitLocked()

	client := m.client
	applyFn := m.applyFn
	setSkip := m.setSkippedVersion
	onRestart := m.onBeforeRestart
	m.mu.Unlock()

	go func() {
		keepWorkDir := false
		defer func() {
			if !keepWorkDir {
				_ = os.RemoveAll(workDir)
			}
		}()

		downloadedPath, err := client.DownloadAndVerify(ctx, rel, workDir, func(done, total int64) {
			m.mu.Lock()
			if m.snap.Status == StatusDownloading {
				m.snap.Downloaded = done
				if total > 0 {
					m.snap.Total = total
				}
				if total > 0 && done >= total {
					m.snap.Status = StatusVerifying
				}
				m.emitLocked()
			}
			m.mu.Unlock()
		})
		if err != nil {
			m.mu.Lock()
			if ctx.Err() == nil {
				m.cancel = nil
				m.snap.Status = StatusError
				m.snap.Err = err.Error()
				m.emitLocked()
			}
			m.mu.Unlock()
			return
		}

		m.mu.Lock()
		if ctx.Err() != nil {
			m.mu.Unlock()
			return
		}
		m.snap.Status = StatusApplying
		m.cancel = nil
		m.emitLocked()
		m.mu.Unlock()

		relaunchSelf, err := applyFn(mode, exe, downloadedPath, workDir, rel.Version)
		if err != nil {
			m.mu.Lock()
			m.snap.Status = StatusError
			m.snap.Err = err.Error()
			m.emitLocked()
			m.mu.Unlock()
			return
		}

		// Installer helpers clean workDir after the exited PID finishes updating.
		if !relaunchSelf && mode != ModePortable {
			keepWorkDir = true
		}
		if setSkip != nil {
			setSkip("")
		}
		if onRestart != nil {
			onRestart(relaunchSelf)
		}
	}()
}

// Cancel stops an active check or download cleanly.
func (m *Manager) Cancel() {
	m.mu.Lock()
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	m.snap.Err = ""
	m.snap.Downloaded = 0
	if m.snap.Release != nil {
		m.snap.Status = StatusAvailable
		m.snap.Total = m.snap.Release.Asset.Size
	} else {
		m.snap.Status = StatusIdle
		m.snap.Total = 0
	}
	m.emitLocked()
	m.mu.Unlock()
}

// SkipAvailable records the offered version as skipped and hides the update.
func (m *Manager) SkipAvailable() {
	m.mu.Lock()
	var ver string
	if m.snap.Release != nil {
		ver = m.snap.Release.Version
	}
	setSkip := m.setSkippedVersion
	m.snap.Release = nil
	m.snap.Status = StatusIdle
	m.snap.Err = ""
	m.snap.Downloaded = 0
	m.snap.Total = 0
	m.emitLocked()
	m.mu.Unlock()
	if ver != "" && setSkip != nil {
		setSkip(ver)
	}
}

// ResetError clears a transient error, keeping any previously discovered release.
func (m *Manager) ResetError() {
	m.mu.Lock()
	if m.snap.Status == StatusError {
		m.snap.Err = ""
		m.snap.Downloaded = 0
		if m.snap.Release != nil {
			m.snap.Status = StatusAvailable
			m.snap.Total = m.snap.Release.Asset.Size
		} else {
			m.snap.Status = StatusIdle
		}
		m.emitLocked()
	}
	m.mu.Unlock()
}
