// Package updater checks GitHub Releases for newer Gotta builds, verifies
// downloaded installers or binaries against SHA256SUMS.txt, and applies them.
package updater

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/netproxy"

	"gotta/internal/config"
)

// Channel selects which GitHub Releases stream the updater tracks.
type Channel string

const (
	ChannelStable Channel = "stable"
	ChannelBeta   Channel = "beta"
)

// IsPrerelease reports whether a semver string carries a prerelease suffix
// (e.g. "0.2.0-beta.1", "v1.0.0-rc.1"). Build metadata ("+...") is ignored.
func IsPrerelease(ver string) bool {
	ver = strings.TrimSpace(strings.TrimPrefix(ver, "v"))
	ver, _, _ = strings.Cut(ver, "+")
	return strings.Contains(ver, "-")
}

// NormalizeChannel parses a configured channel string, returning "" when unset
// or unrecognized so callers fall back to DefaultChannelForVersion.
func NormalizeChannel(s string) Channel {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "beta", "prerelease", "pre":
		return ChannelBeta
	case "stable", "release":
		return ChannelStable
	default:
		return ""
	}
}

// DefaultChannelForVersion picks Beta for prerelease builds and Stable otherwise.
func DefaultChannelForVersion(ver string) Channel {
	if IsPrerelease(ver) {
		return ChannelBeta
	}
	return ChannelStable
}

// EffectiveChannel resolves the active update channel from user preference and
// the currently running version.
func EffectiveChannel(configured, currentVersion string) Channel {
	if ch := NormalizeChannel(configured); ch != "" {
		return ch
	}
	return DefaultChannelForVersion(currentVersion)
}

// InstallMode identifies how this Gotta copy was distributed on disk so
// auto-updates select the matching release asset and apply strategy.
type InstallMode int

const (
	ModeInstallerStandalone InstallMode = iota
	ModePortable
)

// String returns a short identifier for the install mode.
func (m InstallMode) String() string {
	switch m {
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
	StatusReady       Status = "ready"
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
	Status           Status
	CurrentVersion   string
	Channel          Channel
	Mode             InstallMode
	Release          *Release
	Downloaded       int64
	Total            int64
	SpeedBytesPerSec int64
	StagedPath       string
	LastCheck        time.Time
	Err              string
	Manual           bool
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
	isStandalone := func(a Asset) bool {
		return strings.Contains(a.Name, "-setup-") && strings.HasSuffix(a.Name, ".exe") && !strings.HasSuffix(a.Name, "-with-hc.exe")
	}
	isPortable := func(a Asset) bool {
		return strings.EqualFold(a.Name, "gotta.exe")
	}

	switch mode {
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

// ApplyMirrorURL rewrites rawURL through an optional HTTPS mirror prefix.
// If mirror contains "{url}", it is replaced with rawURL; otherwise rawURL is
// appended after a single slash.
func ApplyMirrorURL(rawURL, mirror string, allowTestHTTP bool) (string, error) {
	mirror = strings.TrimSpace(mirror)
	if mirror == "" {
		return rawURL, nil
	}
	mu, err := url.Parse(mirror)
	if err != nil {
		return "", fmt.Errorf("invalid mirror url: %w", err)
	}
	if strings.TrimSpace(mu.Hostname()) == "" {
		return "", errors.New("mirror url missing host")
	}
	if allowTestHTTP {
		if mu.Scheme != "http" && mu.Scheme != "https" {
			return "", fmt.Errorf("unsupported mirror url scheme %q", mu.Scheme)
		}
	} else if !strings.EqualFold(mu.Scheme, "https") {
		return "", fmt.Errorf("mirror url must use https: %q", mu.Scheme)
	}
	if strings.Contains(mirror, "{url}") {
		return strings.ReplaceAll(mirror, "{url}", rawURL), nil
	}
	return strings.TrimRight(mirror, "/") + "/" + rawURL, nil
}

// ValidateDownloadURL rejects non-HTTPS URLs and untrusted hosts outside tests.
func ValidateDownloadURL(rawURL string, allowTestHTTP bool) error {
	return ValidateDownloadURLWithMirror(rawURL, "", allowTestHTTP)
}

// ValidateDownloadURLWithMirror validates rawURL against trusted GitHub hosts
// plus the exact hostname of an optional configured HTTPS mirror.
func ValidateDownloadURLWithMirror(rawURL, mirror string, allowTestHTTP bool) error {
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
	if m := strings.TrimSpace(mirror); m != "" {
		if mu, err := url.Parse(m); err == nil && strings.EqualFold(mu.Scheme, "https") && strings.EqualFold(mu.Hostname(), host) {
			return nil
		}
	}
	return fmt.Errorf("untrusted download host %q", host)
}

type cachedResponse struct {
	etag string
	body []byte
}

// Client talks to GitHub Releases to check and download verified updates.
type Client struct {
	Repo                  string
	APIBase               string
	WebBase               string
	Mirror                string
	HTTP                  *http.Client
	AllowInsecureTestURLs bool

	mu        sync.Mutex
	etagCache map[string]cachedResponse
}

func (c *Client) mirror() string {
	if c != nil {
		if m := strings.TrimSpace(c.Mirror); m != "" {
			return m
		}
	}
	return strings.TrimSpace(os.Getenv("GOTTA_UPDATE_MIRROR"))
}

func (c *Client) getCached(endpoint string) (etag string, body []byte, ok bool) {
	if c == nil {
		return "", nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	ent, ok := c.etagCache[endpoint]
	if !ok {
		return "", nil, false
	}
	return ent.etag, ent.body, true
}

func (c *Client) putCached(endpoint, etag string, body []byte) {
	if c == nil || etag == "" || len(body) == 0 {
		return
	}
	c.mu.Lock()
	if c.etagCache == nil {
		c.etagCache = map[string]cachedResponse{}
	}
	cp := make([]byte, len(body))
	copy(cp, body)
	c.etagCache[endpoint] = cachedResponse{etag: etag, body: cp}
	c.mu.Unlock()
}

func (c *Client) getJSONWithETag(ctx context.Context, endpoint, userAgent string, maxBytes int64) (status int, body []byte, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", userAgent)
	if etag, _, ok := c.getCached(endpoint); ok && etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified {
		if _, cached, ok := c.getCached(endpoint); ok {
			return http.StatusOK, cached, nil
		}
		return resp.StatusCode, nil, errors.New("unexpected 304 without cached body")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	if resp.StatusCode == http.StatusOK {
		if etag := strings.TrimSpace(resp.Header.Get("ETag")); etag != "" {
			c.putCached(endpoint, etag, data)
		}
	}
	return resp.StatusCode, data, nil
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
	ch := ChannelStable
	if includePrereleases {
		ch = ChannelBeta
	}
	return c.CheckChannel(ctx, currentVersion, mode, ch)
}

// CheckChannel checks GitHub Releases according to ch:
//   - ChannelStable queries /releases/latest (web redirect fallback on 403/429).
//   - ChannelBeta queries /releases?per_page=30, skipping incomplete newer
//     releases missing SHA256SUMS.txt or a matching asset, with releases.atom
//     fallback on 403/429.
//
// Both endpoints send If-None-Match ETags to avoid consuming API quota.
func (c *Client) CheckChannel(ctx context.Context, currentVersion string, mode InstallMode, ch Channel) (*Release, error) {
	if ch == ChannelBeta {
		return c.checkPrereleases(ctx, currentVersion, mode)
	}
	endpoint := fmt.Sprintf("%s/repos/%s/releases/latest", c.apiBase(), c.repo())
	status, data, err := c.getJSONWithETag(ctx, endpoint, "gotta-term/"+currentVersion, 4<<20)
	if err != nil {
		return nil, err
	}
	if status == http.StatusForbidden || status == http.StatusTooManyRequests {
		return c.checkViaWebRedirect(ctx, currentVersion, mode)
	}
	if status == http.StatusNotFound {
		return nil, nil
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("github releases check failed: HTTP %d", status)
	}
	var gr ghRelease
	if err := json.Unmarshal(data, &gr); err != nil {
		return nil, fmt.Errorf("decode release metadata: %w", err)
	}
	if gr.Prerelease || IsPrerelease(gr.TagName) {
		return nil, nil
	}
	return c.releaseFromGH(gr, currentVersion, mode)
}

func (c *Client) checkPrereleases(ctx context.Context, currentVersion string, mode InstallMode) (*Release, error) {
	endpoint := fmt.Sprintf("%s/repos/%s/releases?per_page=30", c.apiBase(), c.repo())
	status, data, err := c.getJSONWithETag(ctx, endpoint, "gotta-term/"+currentVersion, 8<<20)
	if err != nil {
		return nil, err
	}
	if status == http.StatusForbidden || status == http.StatusTooManyRequests {
		return c.checkBetaViaAtomFeed(ctx, currentVersion, mode)
	}
	if status == http.StatusNotFound {
		return nil, nil
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("github releases check failed: HTTP %d", status)
	}

	var list []ghRelease
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, fmt.Errorf("decode releases list: %w", err)
	}
	var candidates []ghRelease
	for _, gr := range list {
		if gr.Draft || gr.TagName == "" {
			continue
		}
		if CompareVersions(strings.TrimPrefix(gr.TagName, "v"), currentVersion) > 0 {
			candidates = append(candidates, gr)
		}
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	sort.Slice(candidates, func(i, j int) bool {
		return CompareVersions(candidates[i].TagName, candidates[j].TagName) > 0
	})
	var lastErr error
	for _, gr := range candidates {
		rel, err := c.releaseFromGH(gr, currentVersion, mode)
		if err != nil {
			lastErr = err
			continue
		}
		if rel != nil {
			return rel, nil
		}
	}
	return nil, lastErr
}

type atomFeed struct {
	Entries []atomEntry `xml:"entry"`
}

type atomEntry struct {
	Title   string     `xml:"title"`
	Updated string     `xml:"updated"`
	Links   []atomLink `xml:"link"`
	ID      string     `xml:"id"`
}

type atomLink struct {
	Href string `xml:"href,attr"`
}

// checkBetaViaAtomFeed falls back to https://github.com/<repo>/releases.atom
// when the GitHub API is rate-limited on the Beta channel.
func (c *Client) checkBetaViaAtomFeed(ctx context.Context, currentVersion string, mode InstallMode) (*Release, error) {
	feedURL := fmt.Sprintf("%s/%s/releases.atom", c.webBase(), c.repo())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, feedURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "gotta-term/"+currentVersion)
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("release atom fallback failed: HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	var feed atomFeed
	if err := xml.Unmarshal(raw, &feed); err != nil {
		return nil, fmt.Errorf("parse releases atom feed: %w", err)
	}
	var bestTag, bestURL string
	var bestTime time.Time
	for _, e := range feed.Entries {
		tag := ""
		htmlURL := ""
		for _, ln := range e.Links {
			if idx := strings.LastIndex(ln.Href, "/releases/tag/"); idx >= 0 {
				cand := strings.Trim(ln.Href[idx+len("/releases/tag/"):], "/")
				if cand != "" && !strings.Contains(cand, "/") {
					tag = cand
					htmlURL = ln.Href
					break
				}
			}
		}
		if tag == "" {
			if idx := strings.LastIndex(e.ID, "/"); idx >= 0 && idx+1 < len(e.ID) {
				tag = strings.TrimSpace(e.ID[idx+1:])
			}
		}
		if tag == "" {
			continue
		}
		ver := strings.TrimPrefix(tag, "v")
		if CompareVersions(ver, currentVersion) <= 0 {
			continue
		}
		if bestTag == "" || CompareVersions(ver, strings.TrimPrefix(bestTag, "v")) > 0 {
			bestTag = tag
			bestURL = htmlURL
			if ts, terr := time.Parse(time.RFC3339, strings.TrimSpace(e.Updated)); terr == nil {
				bestTime = ts
			}
		}
	}
	if bestTag == "" {
		return nil, nil
	}
	ver := strings.TrimPrefix(bestTag, "v")
	name := defaultAssetName(ver, mode)
	dlBase := fmt.Sprintf("%s/%s/releases/download/%s", c.webBase(), c.repo(), bestTag)
	if bestURL == "" {
		bestURL = fmt.Sprintf("%s/%s/releases/tag/%s", c.webBase(), c.repo(), bestTag)
	}
	return &Release{
		Tag:          bestTag,
		Version:      ver,
		HTMLURL:      bestURL,
		PublishedAt:  bestTime,
		Prerelease:   IsPrerelease(ver),
		Asset:        Asset{Name: name, URL: dlBase + "/" + name},
		ChecksumsURL: dlBase + "/SHA256SUMS.txt",
	}, nil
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
	case ModeInstallerStandalone:
		return fmt.Sprintf("gotta-setup-%s-%s.exe", ver, arch)
	default:
		return "gotta.exe"
	}
}

// DownloadAndVerify downloads SHA256SUMS.txt and the target release asset into
// destDir, resuming partial downloads via HTTP Range requests, retrying
// transient failures, reusing already-verified cached files, and verifying the
// exact SHA-256 checksum before returning the file path.
func (c *Client) DownloadAndVerify(ctx context.Context, rel Release, destDir string, onProgress func(downloaded, total int64)) (string, error) {
	if rel.ChecksumsURL == "" {
		return "", errors.New("release missing checksums URL")
	}
	allowHTTP := c != nil && c.AllowInsecureTestURLs
	mirror := c.mirror()
	sumsURL, err := ApplyMirrorURL(rel.ChecksumsURL, mirror, allowHTTP)
	if err != nil {
		return "", fmt.Errorf("checksums mirror rejected: %w", err)
	}
	assetURL, err := ApplyMirrorURL(rel.Asset.URL, mirror, allowHTTP)
	if err != nil {
		return "", fmt.Errorf("asset mirror rejected: %w", err)
	}
	if err := ValidateDownloadURLWithMirror(sumsURL, mirror, allowHTTP); err != nil {
		return "", fmt.Errorf("checksums URL rejected: %w", err)
	}
	if err := ValidateDownloadURLWithMirror(assetURL, mirror, allowHTTP); err != nil {
		return "", fmt.Errorf("asset URL rejected: %w", err)
	}

	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return "", err
	}

	sumsBody, err := c.fetchSmallWithRetry(ctx, sumsURL, maxChecksumsSize, "SHA256SUMS.txt", mirror, allowHTTP)
	if err != nil {
		return "", err
	}
	sums := ParseSHA256Sums(string(sumsBody))
	wantSum, ok := sums[filepath.Base(rel.Asset.Name)]
	if !ok {
		return "", fmt.Errorf("checksum missing for %s", rel.Asset.Name)
	}

	dstPath := filepath.Join(destDir, filepath.Base(rel.Asset.Name))
	if st, serr := os.Stat(dstPath); serr == nil && !st.IsDir() {
		if sum, herr := sha256File(dstPath); herr == nil && strings.EqualFold(sum, wantSum) {
			if onProgress != nil {
				onProgress(st.Size(), st.Size())
			}
			return dstPath, nil
		}
		_ = os.Remove(dstPath)
	}

	partPath := dstPath + ".part"
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			wait := time.Duration(attempt) * time.Second
			t := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				t.Stop()
				return "", ctx.Err()
			case <-t.C:
			}
		}
		retry, derr := c.downloadPartAttempt(ctx, assetURL, partPath, rel.Asset.Name, rel.Asset.Size, mirror, allowHTTP, onProgress)
		if derr == nil {
			lastErr = nil
			break
		}
		lastErr = derr
		if !retry || ctx.Err() != nil {
			return "", derr
		}
	}
	if lastErr != nil {
		return "", lastErr
	}

	gotSum, err := sha256File(partPath)
	if err != nil {
		_ = os.Remove(partPath)
		return "", err
	}
	if !strings.EqualFold(gotSum, wantSum) {
		_ = os.Remove(partPath)
		return "", fmt.Errorf("sha256 mismatch for %s: got %s, want %s", rel.Asset.Name, gotSum, wantSum)
	}
	if err := os.Rename(partPath, dstPath); err != nil {
		_ = os.Remove(dstPath)
		if rerr := os.Rename(partPath, dstPath); rerr != nil {
			return "", rerr
		}
	}
	return dstPath, nil
}

func (c *Client) fetchSmallWithRetry(ctx context.Context, targetURL string, maxBytes int64, label, mirror string, allowHTTP bool) ([]byte, error) {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			wait := time.Duration(attempt) * time.Second
			t := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				t.Stop()
				return nil, ctx.Err()
			case <-t.C:
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "gotta-term/"+config.CurrentVersion())
		resp, err := c.httpClient().Do(req)
		if err != nil {
			lastErr = fmt.Errorf("download %s: %w", label, err)
			continue
		}
		body, rerr := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
		resp.Body.Close()
		if resp.Request != nil && resp.Request.URL != nil {
			if ValidateDownloadURLWithMirror(resp.Request.URL.String(), mirror, allowHTTP) != nil {
				return nil, fmt.Errorf("redirect target rejected: %s", resp.Request.URL.Redacted())
			}
		}
		if rerr != nil {
			lastErr = fmt.Errorf("read %s: %w", label, rerr)
			continue
		}
		if resp.StatusCode == http.StatusOK {
			return body, nil
		}
		lastErr = fmt.Errorf("download %s: HTTP %d", label, resp.StatusCode)
		if resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests {
			return nil, lastErr
		}
	}
	return nil, lastErr
}

func (c *Client) downloadPartAttempt(
	ctx context.Context,
	assetURL, partPath, assetName string,
	knownSize int64,
	mirror string,
	allowHTTP bool,
	onProgress func(downloaded, total int64),
) (retry bool, err error) {
	var offset int64
	if st, serr := os.Stat(partPath); serr == nil && !st.IsDir() {
		if st.Size() > 0 && st.Size() < maxAssetSize {
			offset = st.Size()
		} else if st.Size() >= maxAssetSize {
			_ = os.Remove(partPath)
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, assetURL, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("User-Agent", "gotta-term/"+config.CurrentVersion())
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return true, fmt.Errorf("download %s: %w", assetName, err)
	}
	defer resp.Body.Close()

	if resp.Request != nil && resp.Request.URL != nil {
		if ValidateDownloadURLWithMirror(resp.Request.URL.String(), mirror, allowHTTP) != nil {
			return false, fmt.Errorf("redirect target rejected: %s", resp.Request.URL.Redacted())
		}
	}
	if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable {
		_ = os.Remove(partPath)
		return true, fmt.Errorf("download %s: range reset (HTTP 416)", assetName)
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		retriable := resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests
		return retriable, fmt.Errorf("download %s: HTTP %d", assetName, resp.StatusCode)
	}

	appendMode := resp.StatusCode == http.StatusPartialContent && offset > 0
	var f *os.File
	var downloaded int64
	if appendMode {
		f, err = os.OpenFile(partPath, os.O_WRONLY|os.O_APPEND, 0o644)
		downloaded = offset
	} else {
		f, err = os.OpenFile(partPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		downloaded = 0
	}
	if err != nil {
		return false, err
	}

	total := knownSize
	if appendMode && resp.ContentLength > 0 {
		total = offset + resp.ContentLength
	} else if !appendMode && resp.ContentLength > 0 {
		total = resp.ContentLength
	}
	if total > maxAssetSize {
		_ = f.Close()
		_ = os.Remove(partPath)
		return false, fmt.Errorf("asset exceeds maximum allowed size (%d bytes)", total)
	}

	lastReported := downloaded
	lastTick := time.Now()
	if onProgress != nil {
		onProgress(downloaded, total)
	}

	buf := make([]byte, 64*1024)
	remaining := maxAssetSize + 1 - downloaded
	if remaining < 0 {
		remaining = 0
	}
	limited := io.LimitReader(resp.Body, remaining)
	for {
		n, rerr := limited.Read(buf)
		if n > 0 {
			downloaded += int64(n)
			if downloaded > maxAssetSize {
				_ = f.Close()
				_ = os.Remove(partPath)
				return false, fmt.Errorf("asset exceeds maximum allowed size")
			}
			if _, werr := f.Write(buf[:n]); werr != nil {
				_ = f.Close()
				return false, werr
			}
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
			return true, fmt.Errorf("download %s: %w", assetName, rerr)
		}
	}
	if err := f.Close(); err != nil {
		return false, err
	}
	if onProgress != nil {
		onProgress(downloaded, total)
	}
	return false, nil
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func sanitizeTag(tag string) string {
	tag = strings.TrimSpace(tag)
	if tag == "" {
		return "unknown"
	}
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			return r
		default:
			return '_'
		}
	}, tag)
}

func stageDirForRelease(tag string) (string, error) {
	dir := filepath.Join(os.TempDir(), "gotta-update-cache", sanitizeTag(tag))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

func copyFileSimple(srcPath, dstPath string) error {
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		_ = os.Remove(dstPath)
		return err
	}
	if err := dst.Sync(); err != nil {
		_ = dst.Close()
		_ = os.Remove(dstPath)
		return err
	}
	return dst.Close()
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
	mu                 sync.Mutex
	client             *Client
	currentVersion     func() string
	exePath            func() (string, error)
	detectMode         func(string) InstallMode
	applyFn            func(InstallMode, string, string, string, string) (bool, error)
	onBeforeRestart    func(portableRelaunch bool)
	skippedVersion     func() string
	setSkippedVersion  func(string)
	channelHook        func() Channel
	mirrorHook         func() string
	applyAfterDownload bool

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
			Channel:        DefaultChannelForVersion(cfg.CurrentVersion()),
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

// SetChannelHook binds the active update channel resolver.
func (m *Manager) SetChannelHook(get func() Channel) {
	m.mu.Lock()
	m.channelHook = get
	if get != nil {
		m.snap.Channel = get()
	}
	m.mu.Unlock()
}

// SetMirrorHook binds the optional HTTPS download mirror prefix resolver.
func (m *Manager) SetMirrorHook(get func() string) {
	m.mu.Lock()
	m.mirrorHook = get
	m.mu.Unlock()
}

// Channel returns the effective update channel for this Manager.
func (m *Manager) Channel() Channel {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.channelLocked()
}

func (m *Manager) channelLocked() Channel {
	if m.channelHook != nil {
		if ch := m.channelHook(); ch == ChannelStable || ch == ChannelBeta {
			return ch
		}
	}
	return DefaultChannelForVersion(m.currentVersion())
}

func (m *Manager) clientWithMirrorLocked() *Client {
	base := m.client
	if base == nil {
		base = &Client{}
	}
	if m.mirrorHook == nil {
		return base
	}
	mirror := strings.TrimSpace(m.mirrorHook())
	if mirror == strings.TrimSpace(base.Mirror) {
		return base
	}
	return &Client{
		Repo:                  base.Repo,
		APIBase:               base.APIBase,
		WebBase:               base.WebBase,
		Mirror:                mirror,
		HTTP:                  base.HTTP,
		AllowInsecureTestURLs: base.AllowInsecureTestURLs,
	}
}

// NotifyConfigChanged refreshes channel/mirror state after settings change.
// Switching channels while not actively downloading/applying clears any cached
// release from the previous channel so the next check fetches fresh.
func (m *Manager) NotifyConfigChanged() {
	m.mu.Lock()
	ch := m.channelLocked()
	prevCh := m.snap.Channel
	m.snap.Channel = ch
	switch m.snap.Status {
	case StatusDownloading, StatusVerifying, StatusApplying:
		m.emitLocked()
		m.mu.Unlock()
		return
	case StatusChecking:
		if ch != prevCh && m.cancel != nil {
			m.cancel()
			m.cancel = nil
			m.snap.Status = StatusIdle
			m.snap.Release = nil
			m.snap.StagedPath = ""
			m.snap.Err = ""
		}
	default:
		if ch != prevCh {
			m.snap.Status = StatusIdle
			m.snap.Release = nil
			m.snap.StagedPath = ""
			m.snap.Downloaded = 0
			m.snap.Total = 0
			m.snap.SpeedBytesPerSec = 0
			m.snap.Err = ""
		}
	}
	m.emitLocked()
	m.mu.Unlock()
}

// SetSnapshotForScene injects a preview snapshot (used by -tags scenes only).
func (m *Manager) SetSnapshotForScene(s Snapshot) {
	m.mu.Lock()
	if s.CurrentVersion == "" {
		s.CurrentVersion = m.currentVersion()
	}
	if s.Channel == "" {
		s.Channel = m.channelLocked()
	}
	if s.Mode == 0 {
		s.Mode = m.snap.Mode
	}
	m.snap = s
	m.emitLocked()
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
	ch := m.channelLocked()
	mode := m.snap.Mode
	if exe, err := m.exePath(); err == nil && exe != "" {
		mode = m.detectMode(exe)
		m.snap.Mode = mode
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.snap.CurrentVersion = ver
	m.snap.Channel = ch
	m.snap.Status = StatusChecking
	m.snap.Err = ""
	m.snap.Downloaded = 0
	m.snap.Total = 0
	m.snap.SpeedBytesPerSec = 0
	m.snap.Manual = manual
	m.emitLocked()
	client := m.clientWithMirrorLocked()
	skipFn := m.skippedVersion
	m.mu.Unlock()

	go func() {
		rel, err := client.CheckChannel(ctx, ver, mode, ch)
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
			m.snap.StagedPath = ""
			m.snap.Status = StatusUpToDate
			m.emitLocked()
			return
		}
		if !manual && skipFn != nil {
			if sk := strings.TrimSpace(skipFn()); sk != "" && CompareVersions(rel.Version, sk) == 0 {
				m.snap.Release = nil
				m.snap.StagedPath = ""
				m.snap.Status = StatusUpToDate
				m.emitLocked()
				return
			}
		}
		if m.snap.Release == nil || m.snap.Release.Tag != rel.Tag {
			m.snap.StagedPath = ""
		}
		m.snap.Release = rel
		m.snap.Status = StatusAvailable
		m.snap.Total = rel.Asset.Size
		m.emitLocked()
	}()
}

// Download fetches and verifies the available release in the background and
// stops at StatusReady without restarting the running app.
func (m *Manager) Download() {
	m.startDownload(false)
}

// DownloadInBackground switches an in-flight download-and-apply into
// download-only mode so completion lands cleanly in StatusReady.
func (m *Manager) DownloadInBackground() {
	m.mu.Lock()
	if m.snap.Status == StatusDownloading || m.snap.Status == StatusVerifying {
		m.applyAfterDownload = false
	}
	m.mu.Unlock()
}

// DownloadAndApply downloads the available release, verifies SHA-256, applies
// the update, and invokes OnBeforeRestart. If the release is already staged in
// StatusReady, it applies immediately.
func (m *Manager) DownloadAndApply() {
	m.mu.Lock()
	if m.snap.Status == StatusReady && m.snap.StagedPath != "" && m.snap.Release != nil {
		m.mu.Unlock()
		m.ApplyReady()
		return
	}
	m.mu.Unlock()
	m.startDownload(true)
}

func (m *Manager) startDownload(applyWhenDone bool) {
	m.mu.Lock()
	if m.snap.Release == nil {
		m.mu.Unlock()
		return
	}
	switch m.snap.Status {
	case StatusDownloading, StatusVerifying, StatusApplying, StatusChecking:
		if applyWhenDone {
			m.applyAfterDownload = true
		}
		m.mu.Unlock()
		return
	}
	rel := *m.snap.Release
	mode := m.snap.Mode
	if exe, exeErr := m.exePath(); exeErr == nil && exe != "" {
		mode = m.detectMode(exe)
		m.snap.Mode = mode
	}

	stageDir, derr := stageDirForRelease(rel.Tag)
	if derr != nil {
		m.snap.Status = StatusError
		m.snap.Err = derr.Error()
		m.emitLocked()
		m.mu.Unlock()
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.applyAfterDownload = applyWhenDone
	m.snap.Status = StatusDownloading
	m.snap.Downloaded = 0
	m.snap.Total = rel.Asset.Size
	m.snap.SpeedBytesPerSec = 0
	m.snap.Err = ""
	m.emitLocked()

	client := m.clientWithMirrorLocked()
	m.mu.Unlock()

	go func() {
		startTime := time.Now()
		var lastBytes int64
		lastSample := startTime
		var smoothedSpeed float64

		downloadedPath, err := client.DownloadAndVerify(ctx, rel, stageDir, func(done, total int64) {
			now := time.Now()
			dt := now.Sub(lastSample).Seconds()
			if dt >= 0.2 && done >= lastBytes {
				inst := float64(done-lastBytes) / dt
				if smoothedSpeed <= 0 {
					smoothedSpeed = inst
				} else {
					smoothedSpeed = smoothedSpeed*0.7 + inst*0.3
				}
				lastBytes = done
				lastSample = now
			}
			m.mu.Lock()
			if m.snap.Status == StatusDownloading || m.snap.Status == StatusVerifying {
				m.snap.Downloaded = done
				if total > 0 {
					m.snap.Total = total
				}
				m.snap.SpeedBytesPerSec = int64(smoothedSpeed)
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
				m.applyAfterDownload = false
				m.snap.Status = StatusError
				m.snap.SpeedBytesPerSec = 0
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
		m.cancel = nil
		shouldApply := m.applyAfterDownload
		m.applyAfterDownload = false
		m.snap.StagedPath = downloadedPath
		m.snap.SpeedBytesPerSec = 0
		m.snap.Status = StatusReady
		m.emitLocked()
		m.mu.Unlock()

		if shouldApply {
			m.ApplyReady()
		}
	}()
}

// ApplyReady installs a previously downloaded and SHA-256-verified release in
// StatusReady and invokes OnBeforeRestart.
func (m *Manager) ApplyReady() {
	m.mu.Lock()
	if m.snap.Release == nil || m.snap.StagedPath == "" {
		m.mu.Unlock()
		return
	}
	if m.snap.Status != StatusReady && m.snap.Status != StatusError {
		m.mu.Unlock()
		return
	}
	rel := *m.snap.Release
	stagedPath := m.snap.StagedPath
	mode := m.snap.Mode
	exe, exeErr := m.exePath()
	if exeErr == nil && exe != "" {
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
	if _, err := os.Stat(stagedPath); err != nil {
		m.snap.StagedPath = ""
		m.snap.Status = StatusAvailable
		m.snap.Err = fmt.Sprintf("staged update missing: %v", err)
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

	m.snap.Status = StatusApplying
	m.snap.Err = ""
	m.emitLocked()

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

		applyPath := stagedPath
		if mode != ModePortable {
			// Copy installer into the disposable workDir so the helper cleans
			// up its own script/log/installer without touching the cache dir.
			instCopy := filepath.Join(workDir, filepath.Base(stagedPath))
			if err := copyFileSimple(stagedPath, instCopy); err == nil {
				applyPath = instCopy
			}
		}

		relaunchSelf, err := applyFn(mode, exe, applyPath, workDir, rel.Version)
		if err != nil {
			m.mu.Lock()
			m.snap.Status = StatusError
			m.snap.Err = err.Error()
			m.emitLocked()
			m.mu.Unlock()
			return
		}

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
	m.snap.SpeedBytesPerSec = 0
	m.applyAfterDownload = false
	if m.snap.Release != nil {
		if m.snap.StagedPath != "" {
			if _, err := os.Stat(m.snap.StagedPath); err == nil {
				m.snap.Status = StatusReady
			} else {
				m.snap.StagedPath = ""
				m.snap.Status = StatusAvailable
			}
		} else {
			m.snap.Status = StatusAvailable
		}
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
	m.snap.StagedPath = ""
	m.snap.Status = StatusIdle
	m.snap.Err = ""
	m.snap.Downloaded = 0
	m.snap.Total = 0
	m.snap.SpeedBytesPerSec = 0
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
		m.snap.SpeedBytesPerSec = 0
		if m.snap.Release != nil {
			if m.snap.StagedPath != "" {
				m.snap.Status = StatusReady
			} else {
				m.snap.Status = StatusAvailable
			}
			m.snap.Total = m.snap.Release.Asset.Size
		} else {
			m.snap.Status = StatusIdle
		}
		m.emitLocked()
	}
	m.mu.Unlock()
}
