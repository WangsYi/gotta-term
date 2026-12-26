package workspace

import (
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/icons"
	"gotta/internal/theme"
	"gotta/internal/vfs"
)

type atPathItem struct {
	Rel   string // forward-slash relative path from cwd; dirs end without trailing slash
	Name  string // basename
	Dir   string // parent relative dir ("" for root)
	IsDir bool
}

var atSkipDirs = map[string]bool{
	".git":           true,
	"node_modules":   true,
	"build":          true,
	"dist":           true,
	"target":         true,
	".venv":          true,
	"__pycache__":    true,
	"test-artifacts": true,
	".next":          true,
	".cache":         true,
	"vendor":         true,
	".idea":          true,
}

// atTokenAtEnd extracts a trailing @path token from composer text (at start or
// preceded by whitespace or punctuation). Email addresses like a@b.com are ignored.
func atTokenAtEnd(text string) (startByte int, query string, ok bool) {
	if text == "" {
		return 0, "", false
	}
	trimmedStart := strings.TrimLeft(text, " \t")
	if strings.HasPrefix(trimmedStart, "/") && !strings.Contains(trimmedStart, " ") {
		return 0, "", false
	}
	i := len(text)
	for i > 0 {
		r, sz := utf8.DecodeLastRuneInString(text[:i])
		if r == '@' {
			atPos := i - sz
			if atPos == 0 {
				return atPos, strings.ReplaceAll(text[i:], "\\", "/"), true
			}
			prev, _ := utf8.DecodeLastRuneInString(text[:atPos])
			if prev == ' ' || prev == '\t' || prev == '\n' || prev == '\r' ||
				prev == '(' || prev == '[' || prev == '{' || prev == ',' || prev == ':' ||
				prev == '，' || prev == '。' || prev == '：' || prev == '（' || prev == '、' {
				return atPos, strings.ReplaceAll(text[i:], "\\", "/"), true
			}
			return 0, "", false
		}
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' ||
			r == '(' || r == '[' || r == '{' || r == ',' ||
			r == '，' || r == '。' || r == '（' || r == '、' {
			return 0, "", false
		}
		i -= sz
	}
	return 0, "", false
}

func (p *AgentSessionPane) ensureAtIndex(query string) {
	if p.W == nil {
		return
	}
	cwd := strings.TrimSpace(p.CWD())
	if cwd == "" {
		return
	}
	isSSH := strings.HasPrefix(p.TargetID, "ssh:")
	subDir := ""
	if idx := strings.LastIndex(query, "/"); idx >= 0 {
		subDir = strings.TrimPrefix(query[:idx], "./")
		subDir = strings.TrimSuffix(subDir, "/")
	}
	cacheKey := p.TargetID + "|" + cwd
	if isSSH {
		cacheKey += "|" + subDir
	}
	if p.atCacheKey == cacheKey && !p.atCacheAt.IsZero() && time.Since(p.atCacheAt) < 15*time.Second {
		return
	}
	if p.atFetching {
		return
	}
	p.atFetching = true
	p.atCacheKey = cacheKey
	w := p.W
	targetID := p.TargetID
	go func() {
		var items []atPathItem
		if isSSH {
			host := strings.TrimPrefix(targetID, "ssh:")
			if sh := w.sshFSFor(host, nil, nil); sh != nil {
				dir := cwd
				if subDir != "" {
					dir = path.Join(cwd, subDir)
				}
				if ents, err := sh.ReadDir(dir); err == nil {
					items = entriesToAtItems(subDir, ents)
				}
			}
		} else {
			root := cwd
			if strings.HasPrefix(targetID, "wsl:") && strings.HasPrefix(cwd, "/") {
				distro := strings.TrimPrefix(targetID, "wsl:")
				root = "//wsl.localhost/" + distro + cwd
			}
			items = walkLocalAtPaths(root, 600, 4)
		}
		w.post(func() {
			p.atFetching = false
			if p.atCacheKey == cacheKey {
				p.atCache = items
				p.atCacheAt = time.Now()
				w.changed()
			}
		})
	}()
}

func entriesToAtItems(relDir string, ents []vfs.Entry) []atPathItem {
	out := make([]atPathItem, 0, len(ents))
	for _, e := range ents {
		if strings.HasPrefix(e.Name, ".") && e.Name != ".env" && e.Name != ".github" {
			continue
		}
		rel := e.Name
		if relDir != "" {
			rel = relDir + "/" + e.Name
		}
		out = append(out, atPathItem{
			Rel:   rel,
			Name:  e.Name,
			Dir:   relDir,
			IsDir: e.Dir,
		})
		if len(out) >= 120 {
			break
		}
	}
	return out
}

func walkLocalAtPaths(root string, maxItems, maxDepth int) []atPathItem {
	var out []atPathItem
	var walk func(abs, rel string, depth int)
	walk = func(abs, rel string, depth int) {
		if depth > maxDepth || len(out) >= maxItems {
			return
		}
		ents, err := os.ReadDir(abs)
		if err != nil {
			return
		}
		var subDirs []struct{ abs, rel string }
		for _, e := range ents {
			if len(out) >= maxItems {
				return
			}
			name := e.Name()
			if e.IsDir() && atSkipDirs[name] {
				continue
			}
			if strings.HasPrefix(name, ".") && name != ".env" && name != ".github" && name != ".agents" {
				continue
			}
			childRel := name
			if rel != "" {
				childRel = rel + "/" + name
			}
			out = append(out, atPathItem{
				Rel:   childRel,
				Name:  name,
				Dir:   rel,
				IsDir: e.IsDir(),
			})
			if e.IsDir() && depth < maxDepth {
				subDirs = append(subDirs, struct{ abs, rel string }{
					abs: filepath.Join(abs, name),
					rel: childRel,
				})
			}
		}
		for _, sd := range subDirs {
			walk(sd.abs, sd.rel, depth+1)
			if len(out) >= maxItems {
				return
			}
		}
	}
	walk(root, "", 0)
	return out
}

func (p *AgentSessionPane) atPathHits(query string) []atPathItem {
	p.ensureAtIndex(query)
	if len(p.atCache) == 0 {
		return nil
	}
	q := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(query), "./"))
	isSSH := strings.HasPrefix(p.TargetID, "ssh:")
	if isSSH {
		if idx := strings.LastIndex(q, "/"); idx >= 0 {
			q = q[idx+1:]
		}
	}
	type scored struct {
		it    atPathItem
		score int
	}
	var hits []scored
	for _, it := range p.atCache {
		if q == "" {
			// At bare "@", show root entries first (keeps popup crisp and scannable).
			if it.Dir == "" {
				hits = append(hits, scored{it: it, score: 4})
			}
			continue
		}
		if strings.HasSuffix(q, "/") {
			dirQ := strings.TrimSuffix(q, "/")
			if strings.EqualFold(it.Dir, dirQ) {
				hits = append(hits, scored{it: it, score: 5})
			}
			continue
		}
		relLow := strings.ToLower(it.Rel)
		nameLow := strings.ToLower(it.Name)
		switch {
		case strings.HasPrefix(nameLow, q):
			hits = append(hits, scored{it: it, score: 4})
		case strings.Contains(nameLow, q):
			hits = append(hits, scored{it: it, score: 3})
		case strings.HasPrefix(relLow, q):
			hits = append(hits, scored{it: it, score: 2})
		case strings.Contains(relLow, q):
			hits = append(hits, scored{it: it, score: 1})
		case fuzzySubseq(relLow, q):
			hits = append(hits, scored{it: it, score: 0})
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		if hits[i].it.IsDir != hits[j].it.IsDir {
			return hits[i].it.IsDir
		}
		if len(hits[i].it.Rel) != len(hits[j].it.Rel) {
			return len(hits[i].it.Rel) < len(hits[j].it.Rel)
		}
		return hits[i].it.Rel < hits[j].it.Rel
	})
	limit := min(40, len(hits))
	out := make([]atPathItem, limit)
	for i := 0; i < limit; i++ {
		out[i] = hits[i].it
	}
	return out
}

func fuzzySubseq(haystack, needle string) bool {
	if needle == "" {
		return true
	}
	ni := 0
	for i := 0; i < len(haystack) && ni < len(needle); i++ {
		if haystack[i] == needle[ni] {
			ni++
		}
	}
	return ni == len(needle)
}

func (p *AgentSessionPane) applyAtPath(startByte int, it atPathItem) {
	if startByte < 0 || startByte > len(p.Prompt) {
		startByte = len(p.Prompt)
	}
	insert := "@" + it.Rel
	if it.IsDir {
		insert += "/"
	} else {
		insert += " "
	}
	p.Prompt = p.Prompt[:startByte] + insert
	p.atIdx = 0
	p.atScroll.Y = 0
	p.wantFocus = true
	p.wantCaretEnd = true
	if p.W != nil {
		p.W.changed()
	}
}

func (p *AgentSessionPane) renderAtPathPopup(c *ui.Context, u *ui.Theme, filter string) {
	if filter != p.lastAtFilter {
		p.lastAtFilter = filter
		p.atIdx = 0
		p.atScroll.Y = 0
	}
	hits := p.atPathHits(filter)
	if len(hits) == 0 {
		ui.Box(c).Size(0, 0)
		return
	}
	if p.atIdx < 0 || p.atIdx >= len(hits) {
		p.atIdx = 0
	}
	startIdx, _, _ := atTokenAtEnd(p.Prompt)
	applyChatWidth(ui.Column(c).Key("at-path-popup").FillWidth(), chatMaxWidth()).Margin(0, 0, 6, 0).Padding(6, 6).Gap(2).Radius(10).
		Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).
		Transition(popSheetTransition()).Children(func() {
		ui.Scroll(c).TrackScroll(&p.atScroll).FillWidth().MaxHeight(240).Children(func() {
			ui.Column(c).FillWidth().Gap(2).Padding(0, 2).Children(func() {
				for i, it := range hits {
					i, it := i, it
					row := ui.Row(c).Key("at:" + it.Rel).FillWidth().Height(28).Padding(0, 8).Gap(7).Radius(6).
						AlignItems(ui.Center).Cursor(ui.CursorPointer)
					rBg := ui.Transparent
					if i == p.atIdx {
						rBg = theme.PillActive(u)
					} else if row.Hovered() {
						rBg = theme.PillHover(u)
					}
					animHoverBg(row, "bg", rBg).OnClick(func() { p.applyAtPath(startIdx, it) }).Children(func() {
						if svg, colored := icons.ForFile(it.Name, it.IsDir, false); svg != nil {
							if colored {
								ui.Image(c, svg).Size(14, 14).Shrink(0)
							} else {
								col := u.TextMuted
								if it.IsDir {
									col = u.Accent
								}
								ui.Icon(c, svg).Size(14, 14).TextColor(col).Shrink(0)
							}
						}
						lbl := it.Name
						if it.IsDir {
							lbl += "/"
						}
						ui.Text(c, lbl).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
							FontWeight(600).TextColor(u.Text).SingleLine().Shrink(0)
						if it.Dir != "" {
							ui.Text(c, it.Dir).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
								TextColor(u.TextMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						} else {
							ui.Spacer(c)
						}
					})
				}
			})
		})
	})
}
