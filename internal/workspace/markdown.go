package workspace

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/theme"
)

type cachedImageEntry struct {
	src     ui.ImageSource
	loading bool
	err     string
}

type mdImageCache struct {
	mu      sync.Mutex
	entries map[string]*cachedImageEntry
}

func newMDImageCache() *mdImageCache {
	return &mdImageCache{entries: map[string]*cachedImageEntry{}}
}

func imageBlockKey(ib agentproto.ImageBlock, cwd string) string {
	if ib.DataBase64 != "" {
		sum := sha256.Sum256([]byte(ib.DataBase64))
		return "b64:" + hex.EncodeToString(sum[:12])
	}
	if ib.Path != "" {
		return "path:" + cwd + "|" + ib.Path
	}
	return "url:" + cwd + "|" + ib.URL
}

func (mc *mdImageCache) resolve(ib agentproto.ImageBlock, cwd string, notify func()) *cachedImageEntry {
	if mc == nil {
		return nil
	}
	key := imageBlockKey(ib, cwd)
	mc.mu.Lock()
	if ent, ok := mc.entries[key]; ok {
		cp := *ent
		mc.mu.Unlock()
		return &cp
	}

	// Inline data URL in URL field? Convert to DataBase64 cleanly.
	b64 := strings.TrimSpace(ib.DataBase64)
	if b64 == "" && strings.HasPrefix(strings.ToLower(strings.TrimSpace(ib.URL)), "data:") {
		if _, after, ok := strings.Cut(ib.URL, ";base64,"); ok {
			b64 = strings.TrimSpace(after)
		}
	}
	if b64 != "" {
		raw, err := decodeBase64Flex(b64)
		ent := &cachedImageEntry{}
		if err != nil {
			ent.err = err.Error()
		} else {
			src, derr := ui.DecodeImage(raw)
			if derr != nil {
				ent.err = derr.Error()
			} else {
				ent.src = src
			}
		}
		mc.entries[key] = ent
		cp := *ent
		mc.mu.Unlock()
		return &cp
	}

	ent := &cachedImageEntry{loading: true}
	mc.entries[key] = ent
	mc.mu.Unlock()

	ref := strings.TrimSpace(ib.Path)
	if ref == "" {
		ref = strings.TrimSpace(ib.URL)
	}
	go func() {
		raw, err := loadImageBytes(ref, cwd)
		var src ui.ImageSource
		if err == nil {
			src, err = ui.DecodeImage(raw)
		}
		mc.mu.Lock()
		if err != nil {
			mc.entries[key] = &cachedImageEntry{err: err.Error()}
		} else {
			mc.entries[key] = &cachedImageEntry{src: src}
		}
		mc.mu.Unlock()
		if notify != nil {
			notify()
		}
	}()

	return &cachedImageEntry{loading: true}
}

func decodeBase64Flex(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if idx := strings.Index(s, ";base64,"); idx >= 0 {
		s = s[idx+8:]
	}
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.RawStdEncoding.DecodeString(s)
}

func loadImageBytes(ref, cwd string) ([]byte, error) {
	if ref == "" {
		return nil, fmt.Errorf("empty image source")
	}
	lower := strings.ToLower(ref)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		cli := &http.Client{Timeout: 8 * time.Second}
		resp, err := cli.Get(ref)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 400 {
			return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		return io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	}
	p := strings.TrimPrefix(ref, "file:///")
	p = strings.TrimPrefix(p, "file://")
	if !filepath.IsAbs(p) && cwd != "" {
		p = filepath.Join(cwd, p)
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, 16<<20))
}

func renderImageBlock(c *ui.Context, u *ui.Theme, cache *mdImageCache, cwd string, ib agentproto.ImageBlock, w *Workspace) {
	if cache == nil {
		cache = newMDImageCache()
	}
	var notify func()
	if w != nil {
		notify = func() { w.post(func() { w.changed() }) }
	}
	ent := cache.resolve(ib, cwd, notify)
	if ent == nil {
		return
	}
	if ent.loading {
		ui.Row(c).Padding(8, 12).Gap(8).Radius(8).Background(theme.InputBg(u)).
			Border(1, theme.CardBorder(u)).AlignItems(ui.Center).Children(func() {
			ui.Spinner(c).Size(13, 13).TextColor(u.TextMuted)
			lbl := strings.TrimSpace(ib.Alt)
			if lbl == "" {
				lbl = "Loading image…"
			}
			ui.Text(c, lbl).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine()
		})
		return
	}
	if ent.err != "" || ent.src == nil {
		msg := ent.err
		if ib.Alt != "" {
			msg = ib.Alt + " (" + msg + ")"
		}
		ui.Row(c).Padding(6, 10).Radius(6).Background(theme.InputBg(u)).
			Border(1, theme.CardBorder(u)).Children(func() {
			ui.Text(c, msg).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).Wrap()
		})
		return
	}

	iw, ih := ui.ImageSize(ent.src)
	if iw <= 0 || ih <= 0 {
		iw, ih = 320, 180
	}
	const maxW = float32(460)
	const maxH = float32(280)
	scale := float32(1)
	if iw > maxW {
		scale = maxW / iw
	}
	if ih*scale > maxH {
		scale = maxH / ih
	}
	dw, dh := iw*scale, ih*scale
	if dw < 24 {
		dw = 24
	}
	if dh < 24 {
		dh = 24
	}
	ui.Column(c).Gap(4).Children(func() {
		ui.Box(c).Padding(4, 4).Radius(8).Background(theme.InputBg(u)).
			Border(1, theme.CardBorder(u)).Clip().Children(func() {
			ui.Image(c, ent.src).Size(dw, dh).Radius(5)
		})
		if alt := strings.TrimSpace(ib.Alt); alt != "" {
			ui.Text(c, alt).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).Wrap()
		}
	})
}

type mdBlockKind int

const (
	mdParagraph mdBlockKind = iota
	mdHeading
	mdCode
	mdQuote
	mdListItem
	mdTable
	mdHR
	mdImage
)

type mdBlock struct {
	kind    mdBlockKind
	level   int
	ordered bool
	ordIdx  string
	checked *bool
	lang    string
	text    string
	rows    [][]string
	img     agentproto.ImageBlock
}

func renderMarkdown(c *ui.Context, u *ui.Theme, text string, cache *mdImageCache, cwd string, onCopy func(string), w *Workspace) {
	blocks := parseMarkdownBlocks(text)
	if len(blocks) == 0 {
		return
	}
	ui.Column(c).FillWidth().Gap(8).Children(func() {
		for _, blk := range blocks {
			blk := blk
			switch blk.kind {
			case mdHeading:
				sz := fonts.SizeItem
				switch blk.level {
				case 1:
					sz = 19
				case 2:
					sz = 17
				case 3:
					sz = 15
				default:
					sz = 14
				}
				renderInlineMarkdown(c, u, blk.text, fonts.Scale(sz), 700, u.Text)

			case mdCode:
				ui.Column(c).FillWidth().Radius(8).Background(theme.InputBg(u)).
					Border(1, theme.CardBorder(u)).Children(func() {
					ui.Row(c).FillWidth().Height(26).Padding(0, 10).
						Background(u.Text.Alpha(0.03)).AlignItems(ui.Center).Children(func() {
						lang := blk.lang
						if lang == "" {
							lang = "code"
						}
						ui.Text(c, lang).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
							TextColor(u.TextMuted).SingleLine()
						ui.Spacer(c)
						cb := ui.Row(c).Height(20).Padding(0, 6).Gap(4).Radius(4).
							AlignItems(ui.Center).Cursor(ui.CursorPointer)
						if cb.Hovered() {
							cb = cb.Background(theme.PillHover(u))
						}
						cb.OnClick(func() {
							if onCopy != nil {
								onCopy(blk.text)
							}
						}).Children(func() {
							ui.Icon(c, icons.Copy).Size(11, 11).TextColor(u.TextMuted)
							ui.Text(c, i18n.T("gotta.proto.copy")).FontSize(fonts.Scale(fonts.SizeBadge)).
								TextColor(u.TextMuted).SingleLine()
						})
					})
					ui.Column(c).FillWidth().Padding(8, 12, 10, 12).Children(func() {
						ui.Text(c, blk.text).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeCaption)).
							TextColor(u.Text).Wrap()
					})
				})

			case mdHR:
				ui.Box(c).FillWidth().Height(1).Margin(4, 0).Background(theme.ChromeDivider(u))

			case mdImage:
				renderImageBlock(c, u, cache, cwd, blk.img, w)

			case mdQuote:
				ui.Row(c).FillWidth().Gap(10).Padding(2, 0).Children(func() {
					ui.Box(c).Width(3).FillHeight().Radius(1.5).Background(u.Accent.Alpha(0.45))
					ui.Column(c).Grow(1).Children(func() {
						renderInlineMarkdown(c, u, blk.text, fonts.Scale(fonts.SizeCaption), 400, u.TextMuted)
					})
				})

			case mdListItem:
				ui.Row(c).FillWidth().Gap(8).PaddingStart(6).AlignItems(ui.Start).Children(func() {
					switch {
					case blk.checked != nil:
						boxCol := u.TextMuted.Alpha(0.45)
						bg := ui.Transparent
						if *blk.checked {
							boxCol = theme.StatusDone(u)
							bg = boxCol.Alpha(0.16)
						}
						ui.Row(c).Size(15, 15).Margin(2, 0, 0, 0).Radius(4).Background(bg).
							Border(1, boxCol).Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Children(func() {
							if *blk.checked {
								ui.Icon(c, icons.Check).Size(10, 10).TextColor(boxCol)
							}
						})
					case blk.ordered:
						ui.Text(c, blk.ordIdx).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(600).
							TextColor(u.TextMuted).MinWidth(18).SingleLine().Shrink(0)
					default:
						ui.Box(c).Size(5, 5).Margin(7, 4, 0, 4).Radius(2.5).Background(u.TextMuted.Alpha(0.75)).Shrink(0)
					}
					ui.Column(c).Grow(1).Children(func() {
						renderInlineMarkdown(c, u, blk.text, fonts.Scale(fonts.SizeItem), 400, u.Text)
					})
				})

			case mdTable:
				ui.Column(c).FillWidth().Radius(7).Background(theme.InputBg(u).Alpha(0.55)).
					Border(1, theme.CardBorder(u)).Clip().Children(func() {
					for rIdx, row := range blk.rows {
						rowBg := ui.Transparent
						weight := 400
						fg := u.Text
						if rIdx == 0 {
							rowBg = u.Text.Alpha(0.05)
							weight = 600
						} else if rIdx%2 == 0 {
							rowBg = u.Text.Alpha(0.02)
						}
						ui.Row(c).FillWidth().Background(rowBg).Padding(6, 10).Gap(8).AlignItems(ui.Start).Children(func() {
							for _, cell := range row {
								cell := cell
								ui.Column(c).Grow(1).MinWidth(40).Children(func() {
									renderInlineMarkdown(c, u, cell, fonts.Scale(fonts.SizeCaption), weight, fg)
								})
							}
						})
						if rIdx < len(blk.rows)-1 {
							ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))
						}
					}
				})

			default:
				renderInlineMarkdown(c, u, blk.text, fonts.Scale(fonts.SizeItem), 400, u.Text)
			}
		}
	})
}

func parseMarkdownBlocks(text string) []mdBlock {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	var out []mdBlock
	var para []string
	flushPara := func() {
		if len(para) == 0 {
			return
		}
		joined := strings.TrimSpace(strings.Join(para, " "))
		if joined != "" {
			out = append(out, mdBlock{kind: mdParagraph, text: joined})
		}
		para = nil
	}

	for i := 0; i < len(lines); i++ {
		ln := lines[i]
		tr := strings.TrimSpace(ln)

		// Fenced code block
		if strings.HasPrefix(tr, "```") {
			flushPara()
			lang := strings.TrimSpace(strings.TrimPrefix(tr, "```"))
			var codeLines []string
			i++
			for i < len(lines) {
				if strings.HasPrefix(strings.TrimSpace(lines[i]), "```") {
					break
				}
				codeLines = append(codeLines, lines[i])
				i++
			}
			out = append(out, mdBlock{kind: mdCode, lang: lang, text: strings.Join(codeLines, "\n")})
			continue
		}

		if tr == "" {
			flushPara()
			continue
		}

		// Horizontal rule
		if isHRLine(tr) {
			flushPara()
			out = append(out, mdBlock{kind: mdHR})
			continue
		}

		// Heading #..####
		if lvl, htxt, ok := parseHeadingLine(tr); ok {
			flushPara()
			out = append(out, mdBlock{kind: mdHeading, level: lvl, text: htxt})
			continue
		}

		// Standalone markdown image line ![alt](src)
		if ib, ok := parseStandaloneImage(tr); ok {
			flushPara()
			out = append(out, mdBlock{kind: mdImage, img: ib})
			continue
		}

		// Markdown table header + separator row
		if strings.HasPrefix(tr, "|") && i+1 < len(lines) && isTableSepLine(strings.TrimSpace(lines[i+1])) {
			flushPara()
			var rows [][]string
			rows = append(rows, parseTableRow(tr))
			i += 2
			for i < len(lines) {
				rt := strings.TrimSpace(lines[i])
				if !strings.HasPrefix(rt, "|") {
					i--
					break
				}
				rows = append(rows, parseTableRow(rt))
				i++
			}
			out = append(out, mdBlock{kind: mdTable, rows: rows})
			continue
		}

		// Blockquote >
		if strings.HasPrefix(tr, ">") {
			flushPara()
			var qLines []string
			for i < len(lines) {
				qt := strings.TrimSpace(lines[i])
				if !strings.HasPrefix(qt, ">") {
					i--
					break
				}
				qLines = append(qLines, strings.TrimSpace(strings.TrimPrefix(qt, ">")))
				i++
			}
			out = append(out, mdBlock{kind: mdQuote, text: strings.Join(qLines, " ")})
			continue
		}

		// List item / task checklist
		if li, ok := parseListItemLine(tr); ok {
			flushPara()
			out = append(out, li)
			continue
		}

		para = append(para, tr)
	}
	flushPara()
	return out
}

func isHRLine(tr string) bool {
	if len(tr) < 3 {
		return false
	}
	ch := tr[0]
	if ch != '-' && ch != '*' && ch != '_' {
		return false
	}
	for i := 0; i < len(tr); i++ {
		if tr[i] != ch && tr[i] != ' ' {
			return false
		}
	}
	return true
}

func parseHeadingLine(tr string) (int, string, bool) {
	lvl := 0
	for lvl < len(tr) && tr[lvl] == '#' {
		lvl++
	}
	if lvl >= 1 && lvl <= 4 && len(tr) > lvl && tr[lvl] == ' ' {
		return lvl, strings.TrimSpace(tr[lvl+1:]), true
	}
	return 0, "", false
}

func parseStandaloneImage(tr string) (agentproto.ImageBlock, bool) {
	if !strings.HasPrefix(tr, "![") {
		return agentproto.ImageBlock{}, false
	}
	closeBr := strings.Index(tr, "](")
	if closeBr < 0 || !strings.HasSuffix(tr, ")") {
		return agentproto.ImageBlock{}, false
	}
	alt := tr[2:closeBr]
	src := strings.TrimSpace(tr[closeBr+2 : len(tr)-1])
	if src == "" {
		return agentproto.ImageBlock{}, false
	}
	ib := agentproto.ImageBlock{Alt: alt}
	low := strings.ToLower(src)
	if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") || strings.HasPrefix(low, "data:") {
		ib.URL = src
	} else {
		ib.Path = src
	}
	return ib, true
}

func isTableSepLine(tr string) bool {
	if !strings.HasPrefix(tr, "|") || !strings.Contains(tr, "-") {
		return false
	}
	for _, r := range tr {
		if r != '|' && r != '-' && r != ':' && r != ' ' {
			return false
		}
	}
	return true
}

func parseTableRow(tr string) []string {
	tr = strings.Trim(tr, "|")
	parts := strings.Split(tr, "|")
	out := make([]string, len(parts))
	for i, p := range parts {
		out[i] = strings.TrimSpace(p)
	}
	return out
}

func parseListItemLine(tr string) (mdBlock, bool) {
	for _, prefix := range []string{"- ", "* ", "+ "} {
		if strings.HasPrefix(tr, prefix) {
			rest := strings.TrimSpace(tr[len(prefix):])
			if strings.HasPrefix(rest, "[x] ") || strings.HasPrefix(rest, "[X] ") {
				b := true
				return mdBlock{kind: mdListItem, checked: &b, text: strings.TrimSpace(rest[4:])}, true
			}
			if strings.HasPrefix(rest, "[ ] ") {
				b := false
				return mdBlock{kind: mdListItem, checked: &b, text: strings.TrimSpace(rest[4:])}, true
			}
			return mdBlock{kind: mdListItem, text: rest}, true
		}
	}
	// Ordered list: 1. item
	dot := strings.Index(tr, ". ")
	if dot > 0 && dot <= 3 {
		allDigit := true
		for _, r := range tr[:dot] {
			if !unicode.IsDigit(r) {
				allDigit = false
				break
			}
		}
		if allDigit {
			return mdBlock{
				kind:    mdListItem,
				ordered: true,
				ordIdx:  tr[:dot+1],
				text:    strings.TrimSpace(tr[dot+2:]),
			}, true
		}
	}
	return mdBlock{}, false
}

type inlineRun struct {
	text   string
	bold   bool
	italic bool
	code   bool
	strike bool
	url    string
}

func parseInlineRuns(s string) []inlineRun {
	var runs []inlineRun
	flushPlain := func(p string) {
		if p != "" {
			runs = append(runs, inlineRun{text: p})
		}
	}
	i := 0
	plainStart := 0
	for i < len(s) {
		// Inline code `...`
		if s[i] == '`' {
			if end := strings.IndexByte(s[i+1:], '`'); end >= 0 {
				flushPlain(s[plainStart:i])
				runs = append(runs, inlineRun{text: s[i+1 : i+1+end], code: true})
				i = i + 1 + end + 1
				plainStart = i
				continue
			}
		}
		// Bold **...**
		if strings.HasPrefix(s[i:], "**") {
			if end := strings.Index(s[i+2:], "**"); end > 0 {
				flushPlain(s[plainStart:i])
				runs = append(runs, inlineRun{text: s[i+2 : i+2+end], bold: true})
				i = i + 2 + end + 2
				plainStart = i
				continue
			}
		}
		// Strikethrough ~~...~~
		if strings.HasPrefix(s[i:], "~~") {
			if end := strings.Index(s[i+2:], "~~"); end > 0 {
				flushPlain(s[plainStart:i])
				runs = append(runs, inlineRun{text: s[i+2 : i+2+end], strike: true})
				i = i + 2 + end + 2
				plainStart = i
				continue
			}
		}
		// Link [label](url)
		if s[i] == '[' {
			if mid := strings.Index(s[i+1:], "]("); mid > 0 {
				restIdx := i + 1 + mid + 2
				if closeParen := strings.IndexByte(s[restIdx:], ')'); closeParen > 0 {
					flushPlain(s[plainStart:i])
					runs = append(runs, inlineRun{
						text: s[i+1 : i+1+mid],
						url:  strings.TrimSpace(s[restIdx : restIdx+closeParen]),
					})
					i = restIdx + closeParen + 1
					plainStart = i
					continue
				}
			}
		}
		// Italic *...* (single asterisk not preceded/followed by *)
		if s[i] == '*' && !strings.HasPrefix(s[i:], "**") {
			if end := strings.IndexByte(s[i+1:], '*'); end > 0 {
				flushPlain(s[plainStart:i])
				runs = append(runs, inlineRun{text: s[i+1 : i+1+end], italic: true})
				i = i + 1 + end + 1
				plainStart = i
				continue
			}
		}
		i++
	}
	flushPlain(s[plainStart:])
	return runs
}

func renderInlineMarkdown(c *ui.Context, u *ui.Theme, text string, size float32, baseWeight int, baseCol ui.Color) {
	runs := parseInlineRuns(text)
	if len(runs) == 0 {
		return
	}
	hasLink := false
	for _, r := range runs {
		if r.url != "" {
			hasLink = true
			break
		}
	}
	if !hasLink {
		spans := make([]ui.Span, len(runs))
		for i, r := range runs {
			sp := ui.Span{
				Text:   r.text,
				Size:   size,
				Weight: baseWeight,
				Color:  baseCol,
			}
			if r.bold {
				sp.Weight = 700
			}
			if r.italic {
				sp.Italic = true
			}
			if r.strike {
				sp.Strikethrough = true
				sp.Color = u.TextMuted
			}
			if r.code {
				sp.Font = fonts.Family
				sp.Background = theme.InputBg(u)
				sp.Radius = 4
				sp.Color = u.Accent
				sp.Weight = 500
			}
			spans[i] = sp
		}
		ui.RichText(c, spans...).FontSize(size).FontWeight(baseWeight).TextColor(baseCol).Wrap()
		return
	}

	ui.RichText(c).FontSize(size).FontWeight(baseWeight).TextColor(baseCol).Wrap().Children(func() {
		for _, r := range runs {
			r := r
			if r.url != "" {
				ui.Link(c, r.text, r.url).FontSize(size).TextColor(u.Accent)
				continue
			}
			el := ui.Text(c, r.text).FontSize(size)
			if r.bold {
				el = el.FontWeight(700)
			}
			if r.italic {
				// Fallback slight muted/emphasis when italic span is inside Children.
				el = el.TextColor(baseCol.Alpha(0.9))
			}
			if r.code {
				el = el.Font(fonts.Family).Background(theme.InputBg(u)).Radius(4).TextColor(u.Accent)
			}
		}
	})
}
