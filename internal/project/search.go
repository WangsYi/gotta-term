package project

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"path"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"
	"unicode/utf8"

	"gotta/internal/filetree"
	"gotta/internal/vfs"
)

const (
	defaultSearchMaxResults  = 500
	defaultSearchMaxFileSize = 2 << 20 // 2 MiB
	binaryProbeBytes         = 8 << 10 // 8 KiB
	maxLineTextRunes         = 500
)

// SearchOptions configures a project-wide text search.
type SearchOptions struct {
	Query            string
	CaseSensitive    bool
	Regex            bool
	WholeWord        bool
	Include          []string // glob patterns to include (e.g. "*.go", "src/**/*.cs")
	Exclude          []string // glob patterns to exclude (e.g. "*_test.go", "vendor/**")
	SkipGitIgnore    bool     // false (default) = respect .gitignore rules
	IncludeBuildDirs bool     // false (default) = skip .git, bin, obj, target, node_modules, .venv, __pycache__, .vs
	MaxResults       int      // max total LineMatch results (default 500)
	MaxFileSize      int64    // skip files larger than this in bytes (default 2 MiB)
	Workers          int      // concurrent file scanner workers (default min(NumCPU, 8))
}

// LineMatch is a single match occurrence within a file.
// Line is 1-based; Col (inclusive) and EndCol (exclusive) are 1-based UTF-8 rune columns.
type LineMatch struct {
	Line     int    `json:"line"`
	Col      int    `json:"col"`
	EndCol   int    `json:"end_col"`
	LineText string `json:"line_text"`
}

// FileMatch groups all line matches for one file.
type FileMatch struct {
	RelPath string      `json:"rel_path"` // forward-slash path relative to project root
	Path    string      `json:"path"`     // FS-native full path
	Matches []LineMatch `json:"matches"`
}

// SearchResult aggregates matches across the project.
type SearchResult struct {
	Query        string      `json:"query"`
	Files        []FileMatch `json:"files"`
	TotalMatches int         `json:"total_matches"`
	FilesScanned int         `json:"files_scanned"`
	Truncated    bool        `json:"truncated"`
}

// Search performs a concurrent, cancellable, .gitignore-aware project-wide search
// over any vfs.FS (local, WSL, SSH, or MemFS).
func Search(ctx context.Context, fsys vfs.FS, root string, opts SearchOptions) (SearchResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if fsys == nil {
		fsys = vfs.Local
	}
	res := SearchResult{Query: opts.Query}
	if opts.Query == "" {
		return res, nil
	}

	matcher, err := compileSearchMatcher(opts)
	if err != nil {
		return res, err
	}

	maxResults := opts.MaxResults
	if maxResults <= 0 {
		maxResults = defaultSearchMaxResults
	}
	maxFileSize := opts.MaxFileSize
	if maxFileSize <= 0 {
		maxFileSize = defaultSearchMaxFileSize
	}
	workers := opts.Workers
	if workers <= 0 {
		workers = runtime.NumCPU()
		if workers < 1 {
			workers = 1
		}
		if workers > 8 {
			workers = 8
		}
	}

	root = fsys.Clean(root)
	var rootIgnore *filetree.Matcher
	if !opts.SkipGitIgnore {
		rootIgnore = filetree.LoadIgnoresFS(fsys, root)
	}

	includePats := normalizeGlobList(opts.Include)
	excludePats := normalizeGlobList(opts.Exclude)

	searchCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	type candidate struct {
		fullPath string
		relPath  string
		size     int64
	}

	jobs := make(chan candidate, workers*4)

	var (
		mu           sync.Mutex
		files        []FileMatch
		totalMatches int
		truncated    bool
		filesScanned atomic.Int64
	)

	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range jobs {
				if searchCtx.Err() != nil {
					continue
				}
				if job.size > maxFileSize {
					continue
				}
				data, err := fsys.Read(job.fullPath)
				if err != nil {
					continue
				}
				if int64(len(data)) > maxFileSize || isBinaryContent(data) {
					continue
				}
				filesScanned.Add(1)

				matches := scanFileContent(data, matcher, maxResults+1)
				if len(matches) == 0 {
					continue
				}

				mu.Lock()
				remaining := maxResults - totalMatches
				if remaining <= 0 {
					truncated = true
					cancel()
					mu.Unlock()
					continue
				}
				if len(matches) > remaining {
					matches = matches[:remaining]
					truncated = true
					cancel()
				}
				totalMatches += len(matches)
				files = append(files, FileMatch{
					RelPath: job.relPath,
					Path:    job.fullPath,
					Matches: matches,
				})
				mu.Unlock()
			}
		}()
	}

	// Directory walker feeding candidate files to the worker pool.
	var walk func(dirFull, dirRel string, nestedIgnores []*scopedIgnore)
	walk = func(dirFull, dirRel string, nestedIgnores []*scopedIgnore) {
		if searchCtx.Err() != nil {
			return
		}
		entries, err := fsys.ReadDir(dirFull)
		if err != nil {
			return
		}

		// Load nested .gitignore if present in a subdirectory (zero extra I/O when absent).
		if !opts.SkipGitIgnore && dirRel != "" {
			for _, e := range entries {
				if !e.Dir && e.Name == ".gitignore" {
					if ig := loadScopedIgnore(fsys, fsys.Join(dirFull, e.Name), dirRel); ig != nil {
						nestedIgnores = append(append([]*scopedIgnore(nil), nestedIgnores...), ig)
					}
					break
				}
			}
		}

		sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })

		for _, e := range entries {
			if searchCtx.Err() != nil {
				return
			}
			full := fsys.Join(dirFull, e.Name)
			rel := e.Name
			if dirRel != "" {
				rel = dirRel + "/" + e.Name
			}

			if e.Dir {
				if !opts.IncludeBuildDirs && isDefaultSkipDir(e.Name) {
					continue
				}
				if !opts.SkipGitIgnore && isPathIgnored(rootIgnore, nestedIgnores, full, rel, true) {
					continue
				}
				if len(excludePats) > 0 && matchesGlobFilter(excludePats, rel, e.Name, true) {
					continue
				}
				walk(full, rel, nestedIgnores)
				continue
			}

			if isBinaryExt(e.Name) {
				continue
			}
			if !opts.SkipGitIgnore && isPathIgnored(rootIgnore, nestedIgnores, full, rel, false) {
				continue
			}
			if len(excludePats) > 0 && matchesGlobFilter(excludePats, rel, e.Name, false) {
				continue
			}
			if len(includePats) > 0 && !matchesGlobFilter(includePats, rel, e.Name, false) {
				continue
			}
			if e.Size > maxFileSize {
				continue
			}

			select {
			case jobs <- candidate{fullPath: full, relPath: rel, size: e.Size}:
			case <-searchCtx.Done():
				return
			}
		}
	}

	walk(root, "", nil)
	close(jobs)
	wg.Wait()

	sort.Slice(files, func(i, j int) bool { return files[i].RelPath < files[j].RelPath })

	res.Files = files
	res.TotalMatches = totalMatches
	res.FilesScanned = int(filesScanned.Load())
	res.Truncated = truncated

	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	return res, nil
}

// lineMatcher finds all [byteStart, byteEnd] matches on a single line.
type lineMatcher struct {
	re            *regexp.Regexp
	plain         string
	caseSensitive bool
	wholeWord     bool
}

func compileSearchMatcher(opts SearchOptions) (*lineMatcher, error) {
	if opts.Regex {
		pattern := opts.Query
		if opts.WholeWord {
			pattern = `\b(?:` + pattern + `)\b`
		}
		if !opts.CaseSensitive {
			pattern = `(?i)` + pattern
		}
		re, err := regexp.Compile(pattern)
		if err != nil {
			return nil, fmt.Errorf("project search: invalid regex %q: %w", opts.Query, err)
		}
		return &lineMatcher{re: re}, nil
	}

	if !opts.CaseSensitive && !isASCII(opts.Query) {
		pattern := `(?i)` + regexp.QuoteMeta(opts.Query)
		re, err := regexp.Compile(pattern)
		if err != nil {
			return nil, err
		}
		return &lineMatcher{re: re, wholeWord: opts.WholeWord}, nil
	}

	needle := opts.Query
	if !opts.CaseSensitive {
		needle = asciiLower(needle)
	}
	return &lineMatcher{
		plain:         needle,
		caseSensitive: opts.CaseSensitive,
		wholeWord:     opts.WholeWord,
	}, nil
}

func (m *lineMatcher) findAll(line string) [][2]int {
	if m.re != nil {
		raw := m.re.FindAllStringIndex(line, -1)
		if len(raw) == 0 {
			return nil
		}
		out := make([][2]int, 0, len(raw))
		for _, span := range raw {
			if span[0] == span[1] {
				continue
			}
			if m.wholeWord && !hasWordBoundaries(line, span[0], span[1]) {
				continue
			}
			out = append(out, [2]int{span[0], span[1]})
		}
		return out
	}

	hay := line
	if !m.caseSensitive {
		hay = asciiLower(line)
	}
	needle := m.plain
	if needle == "" {
		return nil
	}
	var out [][2]int
	off := 0
	for off <= len(hay)-len(needle) {
		idx := strings.Index(hay[off:], needle)
		if idx < 0 {
			break
		}
		start := off + idx
		end := start + len(needle)
		if !m.wholeWord || hasWordBoundaries(line, start, end) {
			out = append(out, [2]int{start, end})
			off = end
		} else {
			off = start + 1
		}
	}
	return out
}

func scanFileContent(data []byte, m *lineMatcher, maxPerFile int) []LineMatch {
	var matches []LineMatch
	lineNum := 0
	pos := 0
	for pos <= len(data) {
		if pos == len(data) {
			break
		}
		lineNum++
		nl := bytes.IndexByte(data[pos:], '\n')
		var lineBytes []byte
		if nl < 0 {
			lineBytes = data[pos:]
			pos = len(data)
		} else {
			lineBytes = data[pos : pos+nl]
			pos += nl + 1
		}
		lineBytes = bytes.TrimSuffix(lineBytes, []byte{'\r'})
		if len(lineBytes) == 0 {
			continue
		}
		lineStr := string(lineBytes)
		spans := m.findAll(lineStr)
		if len(spans) == 0 {
			continue
		}
		displayLine := truncateRunes(lineStr, maxLineTextRunes)
		for _, span := range spans {
			col := utf8.RuneCountInString(lineStr[:span[0]]) + 1
			endCol := col + utf8.RuneCountInString(lineStr[span[0]:span[1]])
			matches = append(matches, LineMatch{
				Line:     lineNum,
				Col:      col,
				EndCol:   endCol,
				LineText: displayLine,
			})
			if len(matches) >= maxPerFile {
				return matches
			}
		}
	}
	return matches
}

func truncateRunes(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	count := 0
	for i := range s {
		if count == maxRunes {
			return s[:i]
		}
		count++
	}
	return s
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func asciiLower(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			if b.Len() == 0 {
				b.Grow(len(s))
				b.WriteString(s[:i])
			}
			b.WriteByte(c + ('a' - 'A'))
		} else if b.Len() > 0 {
			b.WriteByte(c)
		}
	}
	if b.Len() == 0 {
		return s
	}
	return b.String()
}

func isWordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

func hasWordBoundaries(s string, start, end int) bool {
	if start > 0 {
		prev, _ := utf8.DecodeLastRuneInString(s[:start])
		if isWordRune(prev) {
			return false
		}
	}
	if end < len(s) {
		next, _ := utf8.DecodeRuneInString(s[end:])
		if isWordRune(next) {
			return false
		}
	}
	return true
}

func isBinaryContent(data []byte) bool {
	n := len(data)
	if n > binaryProbeBytes {
		n = binaryProbeBytes
	}
	return bytes.IndexByte(data[:n], 0) >= 0
}

var binaryExtensions = map[string]bool{
	".exe": true, ".dll": true, ".pdb": true, ".so": true, ".dylib": true,
	".a": true, ".o": true, ".obj": true, ".lib": true, ".bin": true,
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true,
	".ico": true, ".bmp": true, ".tiff": true, ".psd": true,
	".pdf": true, ".zip": true, ".tar": true, ".gz": true, ".xz": true,
	".bz2": true, ".7z": true, ".rar": true, ".nupkg": true, ".whl": true,
	".wasm": true, ".pyc": true, ".pyo": true, ".class": true, ".jar": true,
	".ttf": true, ".otf": true, ".woff": true, ".woff2": true, ".eot": true,
	".mp3": true, ".mp4": true, ".wav": true, ".ogg": true, ".flac": true,
	".avi": true, ".mov": true, ".mkv": true, ".webm": true,
	".sqlite": true, ".sqlite3": true, ".db": true,
}

func isBinaryExt(name string) bool {
	ext := strings.ToLower(path.Ext(name))
	return binaryExtensions[ext]
}

// Nested .gitignore matcher for subdirectories.

type scopedIgnore struct {
	dirRel string
	rules  []ignoreRule
}

type ignoreRule struct {
	pat      string
	neg      bool
	dirOnly  bool
	anchored bool
	hasSlash bool
}

func loadScopedIgnore(fsys vfs.FS, filePath, dirRel string) *scopedIgnore {
	b, err := fsys.Read(filePath)
	if err != nil {
		return nil
	}
	var rules []ignoreRule
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		var r ignoreRule
		if strings.HasPrefix(line, "!") {
			r.neg = true
			line = line[1:]
		}
		if strings.HasSuffix(line, "/") {
			r.dirOnly = true
			line = strings.TrimSuffix(line, "/")
		}
		if strings.HasPrefix(line, "/") {
			r.anchored = true
			line = strings.TrimPrefix(line, "/")
		}
		r.hasSlash = strings.Contains(line, "/")
		r.pat = line
		if r.pat != "" {
			rules = append(rules, r)
		}
	}
	if len(rules) == 0 {
		return nil
	}
	return &scopedIgnore{dirRel: dirRel, rules: rules}
}

func (s *scopedIgnore) eval(rel string, isDir bool, current bool) bool {
	sub := rel
	if s.dirRel != "" {
		prefix := s.dirRel + "/"
		if !strings.HasPrefix(rel, prefix) {
			return current
		}
		sub = rel[len(prefix):]
	}
	ignored := current
	for _, r := range s.rules {
		if r.dirOnly && !isDir {
			continue
		}
		matched := false
		if r.anchored || r.hasSlash {
			matched = matchPathGlob(r.pat, sub)
		} else {
			matched = matchPathGlob(r.pat, path.Base(sub)) || matchPathGlob(r.pat, sub)
		}
		if matched {
			ignored = !r.neg
		}
	}
	return ignored
}

func isPathIgnored(rootIgnore *filetree.Matcher, nested []*scopedIgnore, fullPath, rel string, isDir bool) bool {
	ignored := false
	if rootIgnore != nil {
		ignored = rootIgnore.Match(fullPath, isDir)
	}
	for _, sc := range nested {
		ignored = sc.eval(rel, isDir, ignored)
	}
	return ignored
}

func normalizeGlobList(pats []string) []string {
	out := make([]string, 0, len(pats))
	for _, p := range pats {
		p = strings.TrimSpace(strings.ReplaceAll(p, `\`, "/"))
		p = strings.TrimPrefix(p, "./")
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func matchesGlobFilter(pats []string, rel, base string, isDir bool) bool {
	for _, p := range pats {
		dirOnly := strings.HasSuffix(p, "/")
		pat := strings.TrimSuffix(p, "/")
		if dirOnly && !isDir {
			continue
		}
		if strings.Contains(pat, "/") {
			if matchPathGlob(pat, rel) {
				return true
			}
			if isDir && strings.HasSuffix(pat, "/**") && matchPathGlob(strings.TrimSuffix(pat, "/**"), rel) {
				return true
			}
		} else {
			if matchPathGlob(pat, base) || matchPathGlob(pat, rel) {
				return true
			}
		}
	}
	return false
}

// matchPathGlob matches a slash-separated path against a glob supporting *, ?, and **.
func matchPathGlob(pat, s string) bool {
	if pat == s {
		return true
	}
	if pat == "" {
		return s == ""
	}
	if strings.HasPrefix(pat, "**/") {
		if matchPathGlob(pat[3:], s) {
			return true
		}
		for i := 0; i < len(s); i++ {
			if s[i] == '/' && matchPathGlob(pat, s[i+1:]) {
				return true
			}
		}
		return false
	}
	if strings.HasSuffix(pat, "/**") {
		prefix := pat[:len(pat)-3]
		return matchPathGlob(prefix, s) || strings.HasPrefix(s, prefix+"/")
	}
	if idx := strings.Index(pat, "/**/"); idx >= 0 {
		left := pat[:idx]
		right := pat[idx+4:]
		if matchPathGlob(left+"/"+right, s) {
			return true
		}
		for i := 0; i < len(s); i++ {
			if s[i] == '/' {
				if matchPathGlob(left, s[:i]) && matchPathGlob("**/"+right, s[i+1:]) {
					return true
				}
			}
		}
		return false
	}
	return matchSingleGlob(pat, s)
}

// matchSingleGlob matches * (not crossing '/') and ? (not crossing '/').
func matchSingleGlob(pat, s string) bool {
	pi, si := 0, 0
	starIdx, matchIdx := -1, 0
	for si < len(s) {
		if pi < len(pat) && (pat[pi] == '?' && s[si] != '/' || pat[pi] == s[si]) {
			pi++
			si++
		} else if pi < len(pat) && pat[pi] == '*' {
			starIdx = pi
			matchIdx = si
			pi++
		} else if starIdx != -1 && s[matchIdx] != '/' {
			pi = starIdx + 1
			matchIdx++
			si = matchIdx
		} else {
			return false
		}
	}
	for pi < len(pat) && pat[pi] == '*' {
		pi++
	}
	return pi == len(pat)
}
