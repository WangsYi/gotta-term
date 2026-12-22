package agentcli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// LatestInfo holds the result of checking a package registry or GitHub release
// for the newest available version of an agent CLI.
type LatestInfo struct {
	Version   string    `json:"version,omitempty"`
	Source    string    `json:"source,omitempty"` // "npm", "pypi", "github"
	Package   string    `json:"package,omitempty"`
	CheckedAt time.Time `json:"checked_at,omitempty"`
	Err       string    `json:"err,omitempty"`
}

const latestCacheTTL = 30 * time.Minute

var (
	npmRegistryBase  = "https://registry.npmjs.org"
	pypiBase         = "https://pypi.org"
	githubAPIBase    = "https://api.github.com"
	latestHTTPClient = &http.Client{Timeout: 5 * time.Second}

	semverTagRe = regexp.MustCompile(`(\d+\.\d+(?:\.\d+)?(?:-[0-9A-Za-z.+-]+)?)`)

	latestCacheMu sync.Mutex
	latestCache   = map[string]LatestInfo{}
)

func extractSemver(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if m := semverTagRe.FindString(s); m != "" {
		return m
	}
	return strings.TrimPrefix(strings.TrimPrefix(s, "v"), "V")
}

// LatestCacheKey returns a deterministic cache key for an agent's latest-version lookup.
func LatestCacheKey(ag DetectedAgent) string {
	return ag.Preset.ID + "|" + ag.InstallMethod + "|" + ag.InstallPackage
}

type parsedSemver struct {
	major, minor, patch int
	pre                 string
}

func parseSemver(raw string) (parsedSemver, bool) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(strings.TrimPrefix(s, "v"), "V")
	if s == "" {
		return parsedSemver{}, false
	}
	if i := strings.IndexByte(s, '+'); i >= 0 {
		s = s[:i]
	}
	var pre string
	if i := strings.IndexByte(s, '-'); i >= 0 {
		pre = s[i+1:]
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return parsedSemver{}, false
	}
	nums := [3]int{}
	for i, part := range parts {
		if part == "" {
			return parsedSemver{}, false
		}
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return parsedSemver{}, false
		}
		nums[i] = n
	}
	return parsedSemver{major: nums[0], minor: nums[1], patch: nums[2], pre: pre}, true
}

// CompareSemver compares two semver strings, returning -1 if a < b, 0 if equal,
// and +1 if a > b. Unparseable inputs return 0.
func CompareSemver(a, b string) int {
	pa, oka := parseSemver(a)
	pb, okb := parseSemver(b)
	if !oka || !okb {
		return 0
	}
	if pa.major != pb.major {
		return cmpInt(pa.major, pb.major)
	}
	if pa.minor != pb.minor {
		return cmpInt(pa.minor, pb.minor)
	}
	if pa.patch != pb.patch {
		return cmpInt(pa.patch, pb.patch)
	}
	if pa.pre == pb.pre {
		return 0
	}
	// Stable release outranks prerelease.
	if pa.pre == "" {
		return 1
	}
	if pb.pre == "" {
		return -1
	}
	return comparePrerelease(pa.pre, pb.pre)
}

func comparePrerelease(a, b string) int {
	pa := strings.Split(a, ".")
	pb := strings.Split(b, ".")
	n := min(len(pa), len(pb))
	for i := 0; i < n; i++ {
		if pa[i] == pb[i] {
			continue
		}
		na, erra := strconv.Atoi(pa[i])
		nb, errb := strconv.Atoi(pb[i])
		switch {
		case erra == nil && errb == nil:
			return cmpInt(na, nb)
		case erra == nil:
			return -1
		case errb == nil:
			return 1
		default:
			if pa[i] < pb[i] {
				return -1
			}
			return 1
		}
	}
	return cmpInt(len(pa), len(pb))
}

func cmpInt(a, b int) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

// IsNewerVersion reports whether latest is strictly newer than current using
// semantic version comparison.
func IsNewerVersion(latest, current string) bool {
	if strings.TrimSpace(latest) == "" || strings.TrimSpace(current) == "" {
		return false
	}
	return CompareSemver(latest, current) > 0
}

// FetchLatestVersion checks the appropriate registry (npm, PyPI, or GitHub
// Releases) for the newest version of ag, using an in-memory 30-minute TTL
// cache unless force is true.
func FetchLatestVersion(ctx context.Context, ag DetectedAgent, force bool) LatestInfo {
	key := LatestCacheKey(ag)
	if !force {
		latestCacheMu.Lock()
		if cached, ok := latestCache[key]; ok && time.Since(cached.CheckedAt) < latestCacheTTL {
			latestCacheMu.Unlock()
			return cached
		}
		latestCacheMu.Unlock()
	}

	if ctx == nil {
		ctx = context.Background()
	}
	rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	info := fetchLatestUncached(rctx, ag)
	info.CheckedAt = time.Now()

	// Only cache successful results or definitive "no source" lookups so transient
	// offline errors can be retried cleanly on the next check.
	if info.Err == "" {
		latestCacheMu.Lock()
		latestCache[key] = info
		latestCacheMu.Unlock()
	}
	return info
}

func fetchLatestUncached(ctx context.Context, ag DetectedAgent) LatestInfo {
	method := ag.InstallMethod
	pkg := strings.TrimSpace(ag.InstallPackage)

	switch method {
	case InstallNPM, InstallPNPM, InstallYarn, InstallBun:
		target := firstNonEmpty(pkg, ag.Preset.Install.NpmPkg)
		if target != "" {
			info := fetchNPMLatest(ctx, target)
			if info.Err == "" || ag.Preset.Install.GitHubRepo == "" {
				return info
			}
			if gh := fetchGitHubLatest(ctx, ag.Preset.Install.GitHubRepo); gh.Err == "" {
				return gh
			}
			return info
		}
	case InstallNative:
		target := firstNonEmpty(pkg, ag.Preset.Install.NpmPkg)
		if target != "" {
			info := fetchNPMLatest(ctx, target)
			if info.Err == "" || ag.Preset.Install.GitHubRepo == "" {
				return info
			}
			if gh := fetchGitHubLatest(ctx, ag.Preset.Install.GitHubRepo); gh.Err == "" {
				return gh
			}
			return info
		}
		if ag.Preset.ID == "kimi" {
			return LatestInfo{}
		}
	case InstallUV, InstallPipx, InstallPip:
		target := firstNonEmpty(pkg, ag.Preset.Install.PyPIPkg)
		if target != "" {
			return fetchPyPILatest(ctx, target)
		}
	}

	// Prefer npm before GitHub Releases to avoid unauthenticated 60/hr GitHub rate limits.
	if npmPkg := strings.TrimSpace(ag.Preset.Install.NpmPkg); npmPkg != "" {
		info := fetchNPMLatest(ctx, npmPkg)
		if info.Err == "" || ag.Preset.Install.GitHubRepo == "" {
			return info
		}
	}
	if repo := strings.TrimSpace(ag.Preset.Install.GitHubRepo); repo != "" {
		return fetchGitHubLatest(ctx, repo)
	}
	if pypiPkg := strings.TrimSpace(ag.Preset.Install.PyPIPkg); pypiPkg != "" {
		return fetchPyPILatest(ctx, pypiPkg)
	}
	return LatestInfo{}
}

func fetchNPMLatest(ctx context.Context, pkg string) LatestInfo {
	endpoint := strings.TrimRight(npmRegistryBase, "/") + "/" + url.PathEscape(pkg) + "/latest"
	info := LatestInfo{Source: "npm", Package: pkg}
	var payload struct {
		Version string `json:"version"`
	}
	if err := getJSON(ctx, endpoint, &payload); err != nil {
		info.Err = err.Error()
		return info
	}
	info.Version = strings.TrimPrefix(strings.TrimSpace(payload.Version), "v")
	return info
}

func fetchPyPILatest(ctx context.Context, pkg string) LatestInfo {
	endpoint := strings.TrimRight(pypiBase, "/") + "/pypi/" + url.PathEscape(pkg) + "/json"
	info := LatestInfo{Source: "pypi", Package: pkg}
	var payload struct {
		Info struct {
			Version string `json:"version"`
		} `json:"info"`
	}
	if err := getJSON(ctx, endpoint, &payload); err != nil {
		info.Err = err.Error()
		return info
	}
	info.Version = strings.TrimPrefix(strings.TrimSpace(payload.Info.Version), "v")
	return info
}

func fetchGitHubLatest(ctx context.Context, repo string) LatestInfo {
	endpoint := strings.TrimRight(githubAPIBase, "/") + "/repos/" + repo + "/releases/latest"
	info := LatestInfo{Source: "github", Package: repo}
	var payload struct {
		TagName string `json:"tag_name"`
	}
	if err := getJSON(ctx, endpoint, &payload); err != nil {
		info.Err = err.Error()
		return info
	}
	info.Version = extractSemver(payload.TagName)
	return info
}

func getJSON(ctx context.Context, endpoint string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "gotta-term")

	resp, err := latestHTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("http %d", resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(dst)
}
