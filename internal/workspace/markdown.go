package workspace

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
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

type mdCallbacks struct {
	cwd        string
	copyText   func(string)
	quoteText  func(string)
	openURL    func(string)
	openFile      func(path string, line, col int)
	locateInFiles func(absPath string)
	revealPath    func(absPath string)
	openImage     func(ib agentproto.ImageBlock, src ui.ImageSource)
	resolveRef func(raw string) (absPath string, line, col int, ok bool)
	w          *Workspace
}

const (
	maxMDImageCacheBytes   int64 = 24 << 20
	maxMDImageCacheEntries       = 48
)

type cachedImageEntry struct {
	src         ui.ImageSource
	raw         []byte
	isSVG       bool
	loading     bool
	err         string
	width       float32
	height      float32
	label       string
	lastUsed    time.Time
	approxBytes int64
}

type mdImageCache struct {
	mu             sync.Mutex
	entries        map[string]*cachedImageEntry
	copiedAt       map[string]time.Time
	diagramShowRaw map[string]bool
	expandedTables map[string]bool
	expandedBlocks map[string]bool
}

func newMDImageCache() *mdImageCache {
	return &mdImageCache{
		entries:        map[string]*cachedImageEntry{},
		copiedAt:       map[string]time.Time{},
		diagramShowRaw: map[string]bool{},
		expandedTables: map[string]bool{},
		expandedBlocks: map[string]bool{},
	}
}

func isMDTableExpanded(cache *mdImageCache, key string) bool {
	if cache == nil || key == "" {
		return false
	}
	cache.mu.Lock()
	v := cache.expandedTables[key]
	cache.mu.Unlock()
	return v
}

func toggleMDTableExpanded(cache *mdImageCache, key string, w *Workspace) {
	if cache == nil || key == "" {
		return
	}
	cache.mu.Lock()
	if cache.expandedTables == nil {
		cache.expandedTables = map[string]bool{}
	}
	cache.expandedTables[key] = !cache.expandedTables[key]
	cache.mu.Unlock()
	if w != nil {
		w.changed()
	}
}

func isMDBlocksExpanded(cache *mdImageCache, key string) bool {
	if cache == nil || key == "" {
		return false
	}
	cache.mu.Lock()
	v := cache.expandedBlocks[key]
	cache.mu.Unlock()
	return v
}

func toggleMDBlocksExpanded(cache *mdImageCache, key string, w *Workspace) {
	if cache == nil || key == "" {
		return
	}
	cache.mu.Lock()
	if cache.expandedBlocks == nil {
		cache.expandedBlocks = map[string]bool{}
	}
	cache.expandedBlocks[key] = !cache.expandedBlocks[key]
	cache.mu.Unlock()
	if w != nil {
		w.changed()
	}
}

func estimateImageEntryBytes(ent *cachedImageEntry) int64 {
	if ent == nil {
		return 0
	}
	n := int64(len(ent.raw))
	if ent.width > 0 && ent.height > 0 {
		n += int64(ent.width) * int64(ent.height) * 4
	} else if ent.src != nil {
		n += 512 << 10
	}
	return n
}

func (mc *mdImageCache) putLocked(key string, ent *cachedImageEntry) {
	if ent == nil {
		return
	}
	ent.lastUsed = time.Now()
	ent.approxBytes = estimateImageEntryBytes(ent)
	mc.entries[key] = ent
	mc.evictLocked()
}

func (mc *mdImageCache) evictLocked() {
	var total int64
	for _, ent := range mc.entries {
		total += ent.approxBytes
	}
	for len(mc.entries) > maxMDImageCacheEntries || total > maxMDImageCacheBytes {
		var oldestKey string
		var oldestTime time.Time
		for k, ent := range mc.entries {
			if ent.loading {
				continue
			}
			if oldestKey == "" || ent.lastUsed.Before(oldestTime) {
				oldestKey = k
				oldestTime = ent.lastUsed
			}
		}
		if oldestKey == "" {
			break
		}
		total -= mc.entries[oldestKey].approxBytes
		delete(mc.entries, oldestKey)
	}
}

func (mc *mdImageCache) Clear() {
	if mc == nil {
		return
	}
	mc.mu.Lock()
	clear(mc.entries)
	clear(mc.expandedTables)
	clear(mc.expandedBlocks)
	mc.mu.Unlock()
}

func (mc *mdImageCache) Stats() (count int, bytes int64) {
	if mc == nil {
		return 0, 0
	}
	mc.mu.Lock()
	count = len(mc.entries)
	for _, ent := range mc.entries {
		bytes += ent.approxBytes
	}
	mc.mu.Unlock()
	return count, bytes
}

var (
	mdCopyFallbackMu sync.Mutex
	mdCopyFallbackAt = map[string]time.Time{}
)

func codeBlockCopyKey(code string) string {
	sum := sha256.Sum256([]byte(code))
	return hex.EncodeToString(sum[:8])
}

func markCodeBlockCopied(cache *mdImageCache, code string, w *Workspace) {
	key := codeBlockCopyKey(code)
	now := time.Now()
	if cache != nil {
		cache.mu.Lock()
		if cache.copiedAt == nil {
			cache.copiedAt = map[string]time.Time{}
		}
		cache.copiedAt[key] = now
		cache.mu.Unlock()
	} else {
		mdCopyFallbackMu.Lock()
		mdCopyFallbackAt[key] = now
		mdCopyFallbackMu.Unlock()
	}
	if w != nil {
		w.changed()
		time.AfterFunc(1550*time.Millisecond, func() {
			w.post(func() { w.changed() })
		})
	}
}

func isCodeBlockRecentlyCopied(cache *mdImageCache, code string) bool {
	key := codeBlockCopyKey(code)
	var at time.Time
	var ok bool
	if cache != nil {
		cache.mu.Lock()
		at, ok = cache.copiedAt[key]
		cache.mu.Unlock()
	} else {
		mdCopyFallbackMu.Lock()
		at, ok = mdCopyFallbackAt[key]
		mdCopyFallbackMu.Unlock()
	}
	return ok && time.Since(at) < 1500*time.Millisecond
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

func looksLikeSVG(raw []byte, mime, ref string) bool {
	if strings.Contains(strings.ToLower(mime), "svg") {
		return true
	}
	if strings.HasSuffix(strings.ToLower(strings.TrimSpace(ref)), ".svg") {
		return true
	}
	head := bytes.TrimSpace(raw)
	if len(head) > 512 {
		head = head[:512]
	}
	lh := bytes.ToLower(head)
	return bytes.Contains(lh, []byte("<svg"))
}

// rethemeSVGForTheme adapts known dark/neutral diagram SVG colors to the
// active ui.Theme using theme.Diagram* palette helpers so Light mode never
// shows a pitch-dark hardcoded diagram card.
func rethemeSVGForTheme(raw []byte, u *ui.Theme) []byte {
	if u == nil {
		return raw
	}
	s := string(raw)
	replacements := [][2]string{
		// Canvas / outer container backgrounds
		{"#182030", theme.HexOf(theme.DiagramBg(u))},
		{"#14171e", theme.HexOf(theme.DiagramBg(u))},
		{"#0f172a", theme.HexOf(theme.DiagramBg(u))},
		{"#111827", theme.HexOf(theme.DiagramBg(u))},
		// Inner node cards
		{"#1e293b", theme.HexOf(theme.DiagramNodeBg(u))},
		{"#222631", theme.HexOf(theme.DiagramNodeBg(u))},
		{"#1f2937", theme.HexOf(theme.DiagramNodeBg(u))},
		// Borders
		{"#334155", theme.HexOf(theme.DiagramBorder(u))},
		{"#2e3442", theme.HexOf(theme.DiagramBorder(u))},
		{"#475569", theme.HexOf(theme.DiagramNodeBorder(u))},
		// Primary & secondary text
		{"#e2e8f0", theme.HexOf(theme.DiagramText(u))},
		{"#f8fafc", theme.HexOf(theme.DiagramText(u))},
		{"#f1f5f9", theme.HexOf(theme.DiagramText(u))},
		{"#94a3b8", theme.HexOf(theme.DiagramSubtext(u))},
		{"#cbd5e1", theme.HexOf(theme.DiagramSubtext(u))},
	}
	// Replace both lowercase and uppercase hex spellings carefully.
	if !u.Dark {
		// On Light theme, darken bright cyan/green/blue diagram accents for readable contrast.
		replacements = append(replacements,
			[2]string{"#38bdf8", theme.HexOf(theme.BadgeTeal(u))},
			[2]string{"#34d399", theme.HexOf(theme.StatusDone(u))},
			[2]string{"#4d9bf5", theme.HexOf(theme.SyntaxFunc(u))},
			[2]string{"#60a5fa", theme.HexOf(theme.SyntaxFunc(u))},
		)
	}
	// Case-insensitive exact hex replacement.
	lower := strings.ToLower(s)
	var out strings.Builder
	out.Grow(len(s))
	i := 0
	for i < len(s) {
		if s[i] == '#' && i+7 <= len(s) {
			tok := lower[i : i+7]
			replaced := false
			for _, pair := range replacements {
				if tok == pair[0] {
					out.WriteString(pair[1])
					i += 7
					replaced = true
					break
				}
			}
			if replaced {
				continue
			}
		}
		out.WriteByte(s[i])
		i++
	}
	return []byte(out.String())
}

func (mc *mdImageCache) resolve(ib agentproto.ImageBlock, cwd string, u *ui.Theme, notify func()) *cachedImageEntry {
	if mc == nil {
		return nil
	}
	baseKey := imageBlockKey(ib, cwd)
	themeKey := "dark"
	if u != nil && !u.Dark {
		themeKey = "light"
	}
	key := baseKey + "|" + themeKey
	mc.mu.Lock()
	if ent, ok := mc.entries[key]; ok {
		ent.lastUsed = time.Now()
		cp := *ent
		mc.mu.Unlock()
		return &cp
	}

	// Inline data URL in URL field? Convert to DataBase64 cleanly.
	b64 := strings.TrimSpace(ib.DataBase64)
	mime := strings.TrimSpace(ib.MIMEType)
	if b64 == "" && strings.HasPrefix(strings.ToLower(strings.TrimSpace(ib.URL)), "data:") {
		if hdr, after, ok := strings.Cut(ib.URL, ";base64,"); ok {
			b64 = strings.TrimSpace(after)
			if mime == "" {
				mime = strings.TrimPrefix(strings.ToLower(hdr), "data:")
			}
		}
	}
	if b64 != "" {
		raw, err := decodeBase64Flex(b64)
		ent := &cachedImageEntry{}
		if err != nil {
			ent.err = err.Error()
		} else {
			isSVG := looksLikeSVG(raw, mime, ib.Path)
			decoded := raw
			if isSVG {
				decoded = rethemeSVGForTheme(raw, u)
			}
			src, derr := ui.DecodeImage(decoded)
			if derr != nil {
				ent.err = derr.Error()
			} else {
				ent.src = src
				ent.raw = raw
				ent.isSVG = isSVG
			}
		}
		mc.putLocked(key, ent)
		cp := *ent
		mc.mu.Unlock()
		return &cp
	}

	// Reuse already-loaded SVG raw bytes across theme switches instantaneously.
	otherKey := baseKey + "|dark"
	if themeKey == "dark" {
		otherKey = baseKey + "|light"
	}
	if other, ok := mc.entries[otherKey]; ok && other.isSVG && len(other.raw) > 0 {
		decoded := rethemeSVGForTheme(other.raw, u)
		src, derr := ui.DecodeImage(decoded)
		ent := &cachedImageEntry{raw: other.raw, isSVG: true}
		if derr != nil {
			ent.err = derr.Error()
		} else {
			ent.src = src
		}
		mc.putLocked(key, ent)
		cp := *ent
		mc.mu.Unlock()
		return &cp
	}

	ent := &cachedImageEntry{loading: true}
	mc.putLocked(key, ent)
	mc.mu.Unlock()

	ref := strings.TrimSpace(ib.Path)
	if ref == "" {
		ref = strings.TrimSpace(ib.URL)
	}
	go func() {
		raw, err := loadImageBytes(ref, cwd)
		var src ui.ImageSource
		var isSVG bool
		if err == nil {
			isSVG = looksLikeSVG(raw, mime, ref)
			decoded := raw
			if isSVG {
				decoded = rethemeSVGForTheme(raw, u)
			}
			src, err = ui.DecodeImage(decoded)
		}
		mc.mu.Lock()
		if err != nil {
			mc.putLocked(key, &cachedImageEntry{err: err.Error()})
		} else {
			mc.putLocked(key, &cachedImageEntry{src: src, raw: raw, isSVG: isSVG})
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

func renderImageBlock(c *ui.Context, u *ui.Theme, cache *mdImageCache, cb mdCallbacks, ib agentproto.ImageBlock) {
	if cache == nil {
		cache = newMDImageCache()
	}
	var notify func()
	if cb.w != nil {
		notify = func() { cb.w.post(func() { cb.w.changed() }) }
	}
	ent := cache.resolve(ib, cb.cwd, u, notify)
	if ent == nil {
		return
	}
	if ent.loading {
		ui.Row(c).Padding(8, 12).Gap(8).Radius(8).Background(theme.InputBg(u)).
			Border(1, theme.CardBorder(u)).AlignItems(ui.Center).Children(func() {
			ui.Spinner(c).Size(13, 13).TextColor(u.TextMuted)
			lbl := strings.TrimSpace(ib.Alt)
			if lbl == "" {
				lbl = "…"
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
		boxBg := theme.InputBg(u)
		boxBd := theme.CardBorder(u)
		if ent.isSVG {
			boxBg = theme.DiagramBg(u)
			boxBd = theme.DiagramBorder(u)
		}
		imgBox := ui.Box(c).Padding(4, 4).Radius(8).Background(boxBg).
			Border(1, boxBd).Clip().
			Cursor(ui.CursorPointer).Tooltip(i18n.T("gotta.chat.click_zoom"))
		if imgBox.Hovered() {
			imgBox = imgBox.Border(1, u.Accent.Alpha(0.60))
		}
		imgBox.OnClick(func() {
			if cb.openImage != nil {
				cb.openImage(ib, ent.src)
			}
		}).ContextMenu(func(m *ui.Menu) {
			if m.Item(i18n.T("gotta.chat.click_zoom")).Chosen() && cb.openImage != nil {
				cb.openImage(ib, ent.src)
			}
			srcRef := strings.TrimSpace(ib.Path)
			if srcRef == "" {
				srcRef = strings.TrimSpace(ib.URL)
			}
			if (cb.locateInFiles != nil || cb.revealPath != nil) && strings.TrimSpace(ib.Path) != "" {
				imgPath := strings.TrimSpace(ib.Path)
				low := strings.ToLower(imgPath)
				if !strings.HasPrefix(low, "http://") && !strings.HasPrefix(low, "https://") && !strings.HasPrefix(low, "data:") {
					p := strings.TrimPrefix(imgPath, "file:///")
					p = strings.TrimPrefix(p, "file://")
					if !filepath.IsAbs(p) && cb.cwd != "" {
						p = filepath.Join(cb.cwd, p)
					}
					cleanImg := filepath.Clean(p)
					if cb.locateInFiles != nil && m.Item(i18n.T("gotta.chat.locate_in_files")).Chosen() {
						cb.locateInFiles(cleanImg)
					}
					if cb.revealPath != nil && m.Item(i18n.T("gotta.chat.open_path")).Chosen() {
						cb.revealPath(cleanImg)
					}
				}
			}
			if srcRef != "" && cb.copyText != nil {
				if m.Item(i18n.T("gotta.chat.copy_path")).Chosen() {
					cb.copyText(srcRef)
				}
			}
			if ib.URL != "" && ui.SafeToOpen(ib.URL) && cb.openURL != nil {
				if m.Item(i18n.T("gotta.chat.open_external")).Chosen() {
					cb.openURL(ib.URL)
				}
			}
		}).Children(func() {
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

const (
	maxVisibleMDBlocks    = 64
	maxVisibleMDTableRows = 31 // 1 header row + 30 body rows
)

func renderMarkdown(c *ui.Context, u *ui.Theme, text string, cache *mdImageCache, cb mdCallbacks) {
	blocks := parseMarkdownBlocks(text)
	if len(blocks) == 0 {
		return
	}
	docKey := codeBlockCopyKey(text)
	visibleBlocks := blocks
	hiddenBlocks := 0
	if len(blocks) > maxVisibleMDBlocks && !isMDBlocksExpanded(cache, docKey) {
		visibleBlocks = blocks[:maxVisibleMDBlocks]
		hiddenBlocks = len(blocks) - maxVisibleMDBlocks
	}
	ui.Column(c).FillWidth().Gap(8).Children(func() {
		for bIdx, blk := range visibleBlocks {
			blk := blk
			bIdx := bIdx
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
				case 4:
					sz = 14
				case 5:
					sz = 13
				default:
					sz = 12
				}
				renderInlineMarkdown(c, u, blk.text, fonts.ChatScale(sz), 700, u.Text, cb)

			case mdCode:
				if isDiagramLang(blk.lang) {
					renderDiagramCard(c, u, cache, cb, blk.lang, blk.text)
					break
				}
				ui.Column(c).FillWidth().Radius(8).Background(theme.InputBg(u)).
					Border(1, theme.CardBorder(u)).Children(func() {
					ui.Row(c).FillWidth().Height(26).Padding(0, 10).
						Background(u.Text.Alpha(0.03)).AlignItems(ui.Center).Unselectable().Children(func() {
						lang := blk.lang
						if lang == "" {
							lang = "code"
						}
						ui.Text(c, lang).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
							TextColor(u.TextMuted).SingleLine()
						ui.Spacer(c)
						recentlyCopied := isCodeBlockRecentlyCopied(cache, blk.text)
						cpLbl := i18n.T("gotta.proto.copy")
						cpTip := cpLbl
						cpIcon := icons.Copy
						cpCol := u.TextMuted
						if recentlyCopied {
							cpTip = i18n.T("gotta.proto.copied")
							cpIcon = icons.Check
							cpCol = theme.StatusDone(u)
						}
						cbBtn := ui.Row(c).Size(22, 22).Radius(theme.CurrentStyle().ControlRadius).
							Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
							Tooltip(cpTip).Label(cpLbl)
						if cbBtn.Hovered() {
							cbBtn = cbBtn.Background(theme.PillHover(u))
							if !recentlyCopied {
								cpCol = u.Text
							}
						}
						cbBtn.OnClick(func() {
							if cb.copyText != nil {
								cb.copyText(blk.text)
							}
							markCodeBlockCopied(cache, blk.text, cb.w)
						}).Children(func() {
							ui.Icon(c, cpIcon).Size(12, 12).TextColor(cpCol)
						})
					})
					codeBody := ui.Column(c).FillWidth().Padding(8, 12, 10, 12).
						Selectable().SelectionColor(u.Accent.Alpha(0.32))
					codeBody.ContextMenu(func(m *ui.Menu) {
						if m.Item(i18n.T("gotta.chat.copy_code")).Chosen() && cb.copyText != nil {
							cb.copyText(blk.text)
						}
						if cb.quoteText != nil && m.Item(i18n.T("gotta.chat.quote")).Chosen() {
							cb.quoteText("```" + blk.lang + "\n" + blk.text + "\n```")
						}
						m.Separator()
						m.EditItems()
					}).Children(func() {
						renderHighlightedCode(c, u, blk.text, blk.lang)
					})
				})

			case mdHR:
				ui.Box(c).FillWidth().Height(1).Margin(4, 0).Background(theme.ChromeDivider(u))

			case mdImage:
				renderImageBlock(c, u, cache, cb, blk.img)

			case mdQuote:
				ui.Row(c).FillWidth().Gap(10).Padding(2, 0).Children(func() {
					ui.Box(c).Width(3).FillHeight().Radius(1.5).Background(u.Accent.Alpha(0.45))
					ui.Column(c).Grow(1).MinWidth(0).Children(func() {
						renderInlineMarkdown(c, u, blk.text, fonts.ChatScale(fonts.SizeCaption), 400, u.TextMuted, cb)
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
							Border(1, boxCol).Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Unselectable().Children(func() {
							if *blk.checked {
								ui.Icon(c, icons.Check).Size(10, 10).TextColor(boxCol)
							}
						})
					case blk.ordered:
						ui.Text(c, blk.ordIdx).FontSize(fonts.ChatScale(fonts.SizeItem)).FontWeight(600).
							TextColor(u.TextMuted).MinWidth(18).SingleLine().Shrink(0).Unselectable()
					default:
						ui.Box(c).Size(5, 5).Margin(7, 4, 0, 4).Radius(2.5).Background(u.TextMuted.Alpha(0.75)).Shrink(0)
					}
					ui.Column(c).Grow(1).MinWidth(0).Children(func() {
						renderInlineMarkdown(c, u, blk.text, fonts.ChatScale(fonts.SizeItem), 400, u.Text, cb)
					})
				})

			case mdTable:
				maxCols := 0
				for _, row := range blk.rows {
					if len(row) > maxCols {
						maxCols = len(row)
					}
				}
				if maxCols == 0 {
					break
				}
				tblKey := fmt.Sprintf("%s:t:%d", docKey, bIdx)
				visibleRows := blk.rows
				hiddenRows := 0
				if len(blk.rows) > maxVisibleMDTableRows && !isMDTableExpanded(cache, tblKey) {
					visibleRows = blk.rows[:maxVisibleMDTableRows]
					hiddenRows = len(blk.rows) - maxVisibleMDTableRows
				}
				cellSize := fonts.ChatScale(fonts.SizeCaption)
				padX := float32(10)
				padY := float32(7)
				minColW := float32(56)
				maxColW := float32(280)
				colWidths := make([]float32, maxCols)
				for rIdx, row := range visibleRows {
					weight := 400
					if rIdx == 0 {
						weight = 600
					}
					for k, cell := range row {
						if k >= maxCols {
							break
						}
						cw := mdCellNaturalWidth(c, cell, cellSize, weight) + 2*padX + 2
						if cw < minColW {
							cw = minColW
						}
						if cw > maxColW {
							cw = maxColW
						}
						if cw > colWidths[k] {
							colWidths[k] = cw
						}
					}
				}
				totalW := float32(0)
				for k, cw := range colWidths {
					totalW += cw
					if k > 0 {
						totalW++ // 1px vertical divider
					}
				}
				st := theme.CurrentStyle()
				tblRad := st.CardRadius
				if tblRad > 10 {
					tblRad = 10
				}
				ui.ScrollHorizontal(c).AlignSelf(ui.Stretch).AlignItems(ui.Start).Padding(0, 0, 2, 0).Children(func() {
					grid := ui.Column(c).Width(totalW).Radius(tblRad).
						Background(theme.InputBg(u).Alpha(0.55)).Shrink(0).Clip().Role(ui.RoleTable)
					if st.CardBorderWidth > 0 {
						grid = grid.Border(st.CardBorderWidth, theme.CardBorder(u))
					}
					grid.Children(func() {
						for rIdx, row := range visibleRows {
							rowBg := ui.Transparent
							weight := 400
							fg := u.Text
							if rIdx == 0 {
								rowBg = u.Text.Alpha(0.06)
								weight = 600
							} else if rIdx%2 == 0 {
								rowBg = u.Text.Alpha(0.025)
							}
							rowEl := ui.Row(c).Width(totalW).Background(rowBg).AlignItems(ui.Stretch).Role(ui.RoleRow)
							if rIdx > 0 {
								rowEl = rowEl.BorderWidth(1, 0, 0, 0).BorderColor(theme.ChromeDivider(u))
							}
							rowEl.Children(func() {
								for k := 0; k < maxCols; k++ {
									cell := ""
									if k < len(row) {
										cell = row[k]
									}
									cellBox := ui.Column(c).Width(colWidths[k]).Padding(padY, padX).Shrink(0)
									if k > 0 {
										cellBox = cellBox.BorderWidth(0, 0, 0, 1).BorderColor(theme.ChromeDivider(u))
									}
									cellBox.Children(func() {
										renderInlineMarkdown(c, u, cell, cellSize, weight, fg, cb)
									})
								}
							})
						}
						if hiddenRows > 0 {
							more := ui.Row(c).Width(totalW).Padding(6, 10).Gap(6).AlignItems(ui.Center).
								BorderWidth(1, 0, 0, 0).BorderColor(theme.ChromeDivider(u)).
								Background(u.Text.Alpha(0.03)).Cursor(ui.CursorPointer).Unselectable()
							if more.Hovered() {
								more = more.Background(theme.PillHover(u))
							}
							more.OnClick(func() { toggleMDTableExpanded(cache, tblKey, cb.w) }).Children(func() {
								ui.Icon(c, icons.ChevDown).Size(11, 11).TextColor(u.Accent)
								ui.Text(c, i18n.T("gotta.md.expand_table_rows", hiddenRows)).
									FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.Accent).SingleLine()
							})
						}
					})
				})

			default:
				renderInlineMarkdown(c, u, blk.text, fonts.ChatScale(fonts.SizeItem), 400, u.Text, cb)
			}
		}
		if hiddenBlocks > 0 {
			moreBtn := ui.Row(c).Padding(5, 10).Gap(6).Radius(6).AlignItems(ui.Center).
				Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
				Cursor(ui.CursorPointer).Unselectable()
			if moreBtn.Hovered() {
				moreBtn = moreBtn.Background(theme.PillHover(u))
			}
			moreBtn.OnClick(func() { toggleMDBlocksExpanded(cache, docKey, cb.w) }).Children(func() {
				ui.Icon(c, icons.ChevDown).Size(11, 11).TextColor(u.Accent)
				ui.Text(c, i18n.T("gotta.md.expand_blocks", hiddenBlocks)).
					FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.Accent).SingleLine()
			})
		}
	})
}

func mdCellNaturalWidth(c *ui.Context, cell string, size float32, weight int) float32 {
	runs := parseInlineRuns(cell)
	if len(runs) == 0 {
		return 0
	}
	spans := make([]ui.Span, len(runs))
	for i, r := range runs {
		sp := ui.Span{Text: r.text, Size: size, Weight: weight}
		if r.bold {
			sp.Weight = 700
		}
		if r.italic {
			sp.Italic = true
		}
		if r.code {
			sp.Font = fonts.Family
			sp.Weight = 500
		}
		spans[i] = sp
	}
	w, _ := c.MeasureText(0, spans...)
	return w
}

const maxMDBlockCacheEntries = 128

var (
	mdBlockCacheMu sync.Mutex
	mdBlockCache   = map[string][]mdBlock{}
	mdBlockOrder   []string
)

// ClearMarkdownCaches releases parsed Markdown block, inline run, syntax token,
// and copy-feedback caches so idle memory can be returned to the OS.
func ClearMarkdownCaches() {
	mdBlockCacheMu.Lock()
	clear(mdBlockCache)
	mdBlockOrder = nil
	mdBlockCacheMu.Unlock()

	inlineRunCacheMu.Lock()
	clear(inlineRunCache)
	inlineRunOrder = nil
	inlineRunCacheMu.Unlock()

	codeTokenCacheMu.Lock()
	clear(codeTokenCache)
	codeTokenOrder = nil
	codeTokenCacheMu.Unlock()

	mdCopyFallbackMu.Lock()
	clear(mdCopyFallbackAt)
	mdCopyFallbackMu.Unlock()
}

func parseMarkdownBlocks(text string) []mdBlock {
	if text == "" {
		return nil
	}
	mdBlockCacheMu.Lock()
	if cached, ok := mdBlockCache[text]; ok {
		mdBlockCacheMu.Unlock()
		return cached
	}
	mdBlockCacheMu.Unlock()

	parsed := parseMarkdownBlocksUncached(text)

	mdBlockCacheMu.Lock()
	if _, exists := mdBlockCache[text]; !exists {
		if len(mdBlockOrder) >= maxMDBlockCacheEntries {
			evict := mdBlockOrder[0]
			mdBlockOrder = mdBlockOrder[1:]
			delete(mdBlockCache, evict)
		}
		mdBlockOrder = append(mdBlockOrder, text)
		mdBlockCache[text] = parsed
	}
	mdBlockCacheMu.Unlock()
	return parsed
}

func parseMarkdownBlocksUncached(text string) []mdBlock {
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

		// Fenced code block (CommonMark-compliant backtick/tilde fence length matching)
		if ch, flen, lang, ok := parseFenceOpen(ln); ok {
			flushPara()
			var codeLines []string
			i++
			for i < len(lines) {
				if isFenceClose(lines[i], ch, flen) {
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

		// Markdown table header + separator row (supports outer-pipe-less GFM tables, \| escapes, and `a|b` code spans)
		if hasTablePipe(tr) && i+1 < len(lines) && isTableSepLine(strings.TrimSpace(lines[i+1])) {
			hdrCells := parseTableRow(tr)
			sepCells := parseTableRow(strings.TrimSpace(lines[i+1]))
			if len(hdrCells) > 0 && len(sepCells) == len(hdrCells) {
				flushPara()
				rows := [][]string{hdrCells}
				i += 2
				for i < len(lines) {
					rt := strings.TrimSpace(lines[i])
					if rt == "" || !hasTablePipe(rt) {
						i--
						break
					}
					if _, _, _, isFence := parseFenceOpen(lines[i]); isFence {
						i--
						break
					}
					if _, _, isH := parseHeadingLine(rt); isH {
						i--
						break
					}
					rows = append(rows, parseTableRow(rt))
					i++
				}
				out = append(out, mdBlock{kind: mdTable, rows: rows})
				continue
			}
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

		// Prevent an incomplete trailing line-start block marker (e.g. "#", "-",
		// "`", "``", "1.") during streaming from briefly gluing onto the end of
		// the previous paragraph and then jumping down once completed.
		if len(para) > 0 && i == len(lines)-1 && isPartialStreamingBlockPrefix(tr) {
			flushPara()
		}

		para = append(para, tr)
	}
	flushPara()
	return out
}

func isPartialStreamingBlockPrefix(tr string) bool {
	switch tr {
	case "-", "*", "+", "`", "``", ">":
		return true
	}
	if len(tr) >= 1 && len(tr) <= 6 {
		allHash := true
		for i := 0; i < len(tr); i++ {
			if tr[i] != '#' {
				allHash = false
				break
			}
		}
		if allHash {
			return true
		}
	}
	if len(tr) >= 2 && len(tr) <= 4 && tr[len(tr)-1] == '.' {
		allDigit := true
		for i := 0; i < len(tr)-1; i++ {
			if tr[i] < '0' || tr[i] > '9' {
				allDigit = false
				break
			}
		}
		if allDigit {
			return true
		}
	}
	return false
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
	if lvl >= 1 && lvl <= 6 && len(tr) > lvl && tr[lvl] == ' ' {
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

func parseFenceOpen(raw string) (ch byte, n int, info string, ok bool) {
	// CommonMark allows up to 3 leading spaces before a fence opener.
	spaces := 0
	for spaces < len(raw) && raw[spaces] == ' ' && spaces < 4 {
		spaces++
	}
	if spaces >= 4 || spaces >= len(raw) {
		return 0, 0, "", false
	}
	s := raw[spaces:]
	if s[0] != '`' && s[0] != '~' {
		return 0, 0, "", false
	}
	ch = s[0]
	for n < len(s) && s[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, "", false
	}
	info = strings.TrimSpace(s[n:])
	// Per CommonMark, a backtick fence info string cannot contain backticks
	// (so inline ```code``` on its own line is not a fence opener).
	if ch == '`' && strings.ContainsRune(info, '`') {
		return 0, 0, "", false
	}
	if sp := strings.IndexAny(info, " \t"); sp >= 0 {
		info = info[:sp]
	}
	return ch, n, info, true
}

func isFenceClose(raw string, ch byte, openLen int) bool {
	spaces := 0
	for spaces < len(raw) && raw[spaces] == ' ' && spaces < 4 {
		spaces++
	}
	if spaces >= 4 || spaces >= len(raw) {
		return false
	}
	s := raw[spaces:]
	n := 0
	for n < len(s) && s[n] == ch {
		n++
	}
	if n < openLen {
		return false
	}
	return strings.TrimSpace(s[n:]) == ""
}

func hasTablePipe(tr string) bool {
	inTick := 0
	for i := 0; i < len(tr); i++ {
		c := tr[i]
		if c == '\\' && i+1 < len(tr) {
			i++
			continue
		}
		if c == '`' {
			start := i
			for i < len(tr) && tr[i] == '`' {
				i++
			}
			run := i - start
			if inTick == 0 {
				inTick = run
			} else if inTick == run {
				inTick = 0
			}
			i--
			continue
		}
		if c == '|' && inTick == 0 {
			return true
		}
	}
	return false
}

func isTableSepLine(tr string) bool {
	if !hasTablePipe(tr) || !strings.Contains(tr, "-") {
		return false
	}
	cells := parseTableRow(tr)
	if len(cells) == 0 {
		return false
	}
	for _, cell := range cells {
		cell = strings.TrimSpace(cell)
		if cell == "" {
			return false
		}
		cell = strings.TrimPrefix(cell, ":")
		cell = strings.TrimSuffix(cell, ":")
		if len(cell) == 0 {
			return false
		}
		for i := 0; i < len(cell); i++ {
			if cell[i] != '-' {
				return false
			}
		}
	}
	return true
}

func parseTableRow(tr string) []string {
	s := strings.TrimSpace(tr)
	if strings.HasPrefix(s, "|") {
		s = s[1:]
	}
	if strings.HasSuffix(s, "|") && !strings.HasSuffix(s, `\|`) {
		s = s[:len(s)-1]
	}
	var out []string
	var cur strings.Builder
	inTick := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\\' && i+1 < len(s) && s[i+1] == '|' {
			cur.WriteByte('|')
			i++
			continue
		}
		if c == '`' {
			start := i
			for i < len(s) && s[i] == '`' {
				cur.WriteByte('`')
				i++
			}
			run := i - start
			if inTick == 0 {
				inTick = run
			} else if inTick == run {
				inTick = 0
			}
			i--
			continue
		}
		if c == '|' && inTick == 0 {
			out = append(out, strings.TrimSpace(cur.String()))
			cur.Reset()
			continue
		}
		cur.WriteByte(c)
	}
	out = append(out, strings.TrimSpace(cur.String()))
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

func isURLBoundaryByte(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '<' || b == '>' || b == '"' || b == '\'' || b == '`'
}

func isURLWordBefore(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func trimURLSuffix(raw string) string {
	for raw != "" {
		if strings.HasSuffix(raw, "…") {
			raw = strings.TrimSuffix(raw, "…")
			continue
		}
		last := raw[len(raw)-1]
		switch last {
		case '.', ',', ';', ':', '!', '?', ']':
			raw = raw[:len(raw)-1]
		case ')':
			if strings.Count(raw, "(") >= strings.Count(raw, ")") {
				return raw
			}
			raw = raw[:len(raw)-1]
		default:
			return raw
		}
	}
	return raw
}

func scanBareURL(s string, start int) (urlStr string, end int, ok bool) {
	if !strings.HasPrefix(s[start:], "https://") && !strings.HasPrefix(s[start:], "http://") {
		return "", start, false
	}
	if start > 0 && isURLWordBefore(s[start-1]) {
		return "", start, false
	}
	i := start
	for i < len(s) {
		r, w := rune(s[i]), 1
		if s[i] >= 0x80 {
			for _, rr := range s[i:] {
				r = rr
				w = len(string(rr))
				break
			}
			if strings.ContainsRune("，。；：！？（）【】「」》》、…", r) || unicode.IsSpace(r) {
				break
			}
			i += w
			continue
		}
		if isURLBoundaryByte(s[i]) {
			break
		}
		i++
	}
	u := trimURLSuffix(s[start:i])
	minLen := len("http://")
	if strings.HasPrefix(u, "https://") {
		minLen = len("https://")
	}
	if len(u) <= minLen {
		return "", start, false
	}
	return u, start + len(u), true
}

// scanInlineCodeURL recognizes an inline-code span whose content is a single
// safe http/https URL (optionally followed by truncation ellipsis or closing
// punctuation). It returns the trimmed URL to open.
func scanInlineCodeURL(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	u, end, ok := scanBareURL(trimmed, 0)
	if !ok || !ui.SafeToOpen(u) {
		return "", false
	}
	for _, r := range trimmed[end:] {
		switch r {
		case '.', ',', ';', ':', '!', '?', ']', ')', '…', '。', '，', '；', '：', '！', '？', '）', '】':
		default:
			return "", false
		}
	}
	return u, true
}

const (
	maxInlineRunCacheEntries = 256
	maxCodeTokenCacheEntries = 1024
)

var (
	inlineRunCacheMu sync.Mutex
	inlineRunCache   = map[string][]inlineRun{}
	inlineRunOrder   []string

	codeTokenCacheMu sync.Mutex
	codeTokenCache   = map[string][]codeTok{}
	codeTokenOrder   []string
)

func parseInlineRuns(s string) []inlineRun {
	if s == "" {
		return nil
	}
	inlineRunCacheMu.Lock()
	if cached, ok := inlineRunCache[s]; ok {
		inlineRunCacheMu.Unlock()
		return cached
	}
	inlineRunCacheMu.Unlock()

	runs := parseInlineRunsUncached(s)

	inlineRunCacheMu.Lock()
	if _, exists := inlineRunCache[s]; !exists {
		if len(inlineRunOrder) >= maxInlineRunCacheEntries {
			evict := inlineRunOrder[0]
			inlineRunOrder = inlineRunOrder[1:]
			delete(inlineRunCache, evict)
		}
		inlineRunOrder = append(inlineRunOrder, s)
		inlineRunCache[s] = runs
	}
	inlineRunCacheMu.Unlock()
	return runs
}

func parseInlineRunsUncached(s string) []inlineRun {
	return parseInlineRunsDepth(s, 0)
}

func scanMarkdownLink(s string, start int) (run inlineRun, end int, ok bool) {
	if start >= len(s) || s[start] != '[' {
		return inlineRun{}, start, false
	}
	// Scan [...] label with nested bracket depth and inline backtick awareness.
	depth := 1
	labelEnd := -1
	inTick := false
	for j := start + 1; j < len(s); j++ {
		ch := s[j]
		if ch == '\n' {
			return inlineRun{}, start, false
		}
		if ch == '\\' && !inTick && j+1 < len(s) {
			j++
			continue
		}
		if ch == '`' {
			inTick = !inTick
			continue
		}
		if inTick {
			continue
		}
		if ch == '[' {
			depth++
		} else if ch == ']' {
			depth--
			if depth == 0 {
				labelEnd = j
				break
			}
		}
	}
	if labelEnd < 0 || labelEnd+1 >= len(s) || s[labelEnd+1] != '(' {
		return inlineRun{}, start, false
	}
	label := s[start+1 : labelEnd]
	p := labelEnd + 2
	for p < len(s) && (s[p] == ' ' || s[p] == '\t') {
		p++
	}
	if p >= len(s) {
		return inlineRun{}, start, false
	}

	var dest string
	closeIdx := -1
	if s[p] == '<' {
		// Angle-bracket destination: <...> allows spaces and parentheses.
		// Do not treat backslashes inside a Windows drive path (<D:\foo\>) as escapes.
		isWinPath := p+3 < len(s) && unicode.IsLetter(rune(s[p+1])) && s[p+2] == ':' && s[p+3] == '\\'
		gt := -1
		for j := p + 1; j < len(s); j++ {
			ch := s[j]
			if ch == '\n' {
				return inlineRun{}, start, false
			}
			if !isWinPath && ch == '\\' && j+1 < len(s) {
				j++
				continue
			}
			if ch == '>' {
				gt = j
				break
			}
		}
		if gt < 0 {
			return inlineRun{}, start, false
		}
		dest = strings.TrimSpace(s[p+1 : gt])
		q := gt + 1
		for q < len(s) && (s[q] == ' ' || s[q] == '\t') {
			q++
		}
		// Optional quoted link title ("..." or '...') before closing ')'.
		if q < len(s) && (s[q] == '"' || s[q] == '\'') {
			quote := s[q]
			q++
			for q < len(s) && s[q] != quote {
				if s[q] == '\\' && q+1 < len(s) {
					q++
				}
				q++
			}
			if q >= len(s) {
				return inlineRun{}, start, false
			}
			q++
			for q < len(s) && (s[q] == ' ' || s[q] == '\t') {
				q++
			}
		}
		if q >= len(s) || s[q] != ')' {
			return inlineRun{}, start, false
		}
		closeIdx = q
	} else {
		// Bare destination: balance nested parentheses; stop on whitespace before optional title.
		// Do not treat backslashes inside a Windows drive path (D:\foo\) as escapes.
		isWinPath := p+2 < len(s) && unicode.IsLetter(rune(s[p])) && s[p+1] == ':' && s[p+2] == '\\'
		parenDepth := 0
		destEnd := -1
		for j := p; j < len(s); j++ {
			ch := s[j]
			if ch == '\n' {
				return inlineRun{}, start, false
			}
			if !isWinPath && ch == '\\' && j+1 < len(s) {
				j++
				continue
			}
			if ch == '(' {
				parenDepth++
				continue
			}
			if ch == ')' {
				if parenDepth == 0 {
					destEnd = j
					closeIdx = j
					break
				}
				parenDepth--
				continue
			}
			if ch == ' ' || ch == '\t' {
				destEnd = j
				q := j
				for q < len(s) && (s[q] == ' ' || s[q] == '\t') {
					q++
				}
				if q < len(s) && (s[q] == '"' || s[q] == '\'') {
					quote := s[q]
					q++
					for q < len(s) && s[q] != quote {
						if s[q] == '\\' && q+1 < len(s) {
							q++
						}
						q++
					}
					if q >= len(s) {
						return inlineRun{}, start, false
					}
					q++
					for q < len(s) && (s[q] == ' ' || s[q] == '\t') {
						q++
					}
				}
				if q < len(s) && s[q] == ')' {
					closeIdx = q
					break
				}
				return inlineRun{}, start, false
			}
		}
		if closeIdx < 0 || destEnd < p {
			return inlineRun{}, start, false
		}
		dest = strings.TrimSpace(s[p:destEnd])
	}

	if dest == "" {
		return inlineRun{}, start, false
	}

	var bold, italic, code bool
	// Unwrap single surrounding inline formatting markers inside link labels.
	if len(label) >= 2 && label[0] == '`' && label[len(label)-1] == '`' && !strings.ContainsRune(label[1:len(label)-1], '`') {
		label = label[1 : len(label)-1]
		code = true
	} else if len(label) >= 4 && strings.HasPrefix(label, "**") && strings.HasSuffix(label, "**") {
		inner := label[2 : len(label)-2]
		if inner != "" && !strings.Contains(inner, "**") {
			label = inner
			bold = true
		}
	} else if len(label) >= 2 && label[0] == '*' && label[len(label)-1] == '*' && !strings.HasPrefix(label, "**") {
		inner := label[1 : len(label)-1]
		if inner != "" && !strings.ContainsRune(inner, '*') {
			label = inner
			italic = true
		}
	}

	return inlineRun{text: label, url: dest, bold: bold, italic: italic, code: code}, closeIdx + 1, true
}

func isSpaceByte(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}

func parseInlineRunsDepth(s string, depth int) []inlineRun {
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
		// Bare web URLs http:// or https://
		if urlStr, urlEnd, ok := scanBareURL(s, i); ok {
			flushPlain(s[plainStart:i])
			runs = append(runs, inlineRun{text: urlStr, url: urlStr})
			i = urlEnd
			plainStart = i
			continue
		}
		// Bold **...** (recursively parses nested links/code/emphasis)
		if strings.HasPrefix(s[i:], "**") && i+2 < len(s) && !isSpaceByte(s[i+2]) {
			if end := strings.Index(s[i+2:], "**"); end > 0 && !isSpaceByte(s[i+2+end-1]) {
				flushPlain(s[plainStart:i])
				inner := s[i+2 : i+2+end]
				if depth < 4 {
					sub := parseInlineRunsDepth(inner, depth+1)
					for _, sr := range sub {
						sr.bold = true
						runs = append(runs, sr)
					}
				} else {
					runs = append(runs, inlineRun{text: inner, bold: true})
				}
				i = i + 2 + end + 2
				plainStart = i
				continue
			}
		}
		// Strikethrough ~~...~~ (recursively parses nested links/code/emphasis)
		if strings.HasPrefix(s[i:], "~~") {
			if end := strings.Index(s[i+2:], "~~"); end > 0 {
				flushPlain(s[plainStart:i])
				inner := s[i+2 : i+2+end]
				if depth < 4 {
					sub := parseInlineRunsDepth(inner, depth+1)
					for _, sr := range sub {
						sr.strike = true
						runs = append(runs, sr)
					}
				} else {
					runs = append(runs, inlineRun{text: inner, strike: true})
				}
				i = i + 2 + end + 2
				plainStart = i
				continue
			}
		}
		// Link [label](url) or [label](<url with spaces or parens>)
		if s[i] == '[' {
			if run, end, ok := scanMarkdownLink(s, i); ok {
				flushPlain(s[plainStart:i])
				runs = append(runs, run)
				i = end
				plainStart = i
				continue
			}
		}
		// Italic *...* (CommonMark-style flanking prevents stray math/bullet * from swallowing links)
		if s[i] == '*' && !strings.HasPrefix(s[i:], "**") && i+1 < len(s) && !isSpaceByte(s[i+1]) {
			if end := strings.IndexByte(s[i+1:], '*'); end > 0 && !isSpaceByte(s[i+1+end-1]) {
				flushPlain(s[plainStart:i])
				inner := s[i+1 : i+1+end]
				if depth < 4 {
					sub := parseInlineRunsDepth(inner, depth+1)
					for _, sr := range sub {
						sr.italic = true
						runs = append(runs, sr)
					}
				} else {
					runs = append(runs, inlineRun{text: inner, italic: true})
				}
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

// parseFileRef parses a path[:line[:col]] or path[:line-endLine] or file:// URL.
// Windows drive prefixes ("C:\...", "E:/...") are preserved. Angle-bracket
// destinations ("</path/with spaces.html>") allow spaces.
func parseFileRef(raw string) (path string, line, col int, ok bool) {
	trimmed := strings.TrimSpace(raw)
	hadAngle := strings.HasPrefix(trimmed, "<") && strings.HasSuffix(trimmed, ">")
	s := strings.Trim(trimmed, `"'<>()`)
	if s == "" || strings.ContainsAny(s, "\r\n\t") {
		return "", 0, 0, false
	}
	low := strings.ToLower(s)
	isFileURL := strings.HasPrefix(low, "file:///")
	if !hadAngle && !isFileURL && strings.ContainsRune(s, ' ') {
		return "", 0, 0, false
	}
	if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") ||
		strings.HasPrefix(low, "mailto:") || strings.HasPrefix(low, "data:") ||
		strings.HasPrefix(low, "javascript:") {
		return "", 0, 0, false
	}
	if strings.HasPrefix(s, "-") {
		return "", 0, 0, false
	}

	if isFileURL {
		s = strings.TrimPrefix(s[8:], "/")
		if len(s) >= 2 && unicode.IsLetter(rune(s[0])) && s[1] == ':' {
			// E:/foo -> keep as Windows path
		} else {
			s = "/" + s
		}
		if base, frag, hasFrag := strings.Cut(s, "#"); hasFrag {
			s = base
			frag = strings.TrimPrefix(strings.ToUpper(frag), "L")
			if rangeStart, _, hasDash := strings.Cut(frag, "-"); hasDash {
				frag = rangeStart
			}
			if lp, cp, hasCol := strings.Cut(frag, ":C"); hasCol {
				if n, err := strconv.Atoi(lp); err == nil && n > 0 {
					line = n
				}
				if n, err := strconv.Atoi(cp); err == nil && n > 0 {
					col = n
				}
			} else if n, err := strconv.Atoi(frag); err == nil && n > 0 {
				line = n
			}
		}
	}
	if (hadAngle || isFileURL) && strings.ContainsRune(s, '%') {
		if unesc, err := url.PathUnescape(s); err == nil {
			s = unesc
		}
	}
	// Strip leading slash before Windows drive letter (e.g. "/E:/work/foo.html").
	if len(s) >= 3 && s[0] == '/' && unicode.IsLetter(rune(s[1])) && s[2] == ':' {
		s = s[1:]
	}

	// Preserve Windows drive colon at index 1 ("C:\...") when stripping :line[:col].
	minColon := 0
	if len(s) >= 2 && unicode.IsLetter(rune(s[0])) && s[1] == ':' {
		minColon = 2
	}
	for strip := 0; strip < 2; strip++ {
		idx := strings.LastIndexByte(s, ':')
		if idx <= minColon {
			break
		}
		tail := s[idx+1:]
		if tail == "" {
			break
		}
		if startPart, endPart, hasDash := strings.Cut(tail, "-"); hasDash {
			n1, err1 := strconv.Atoi(startPart)
			_, err2 := strconv.Atoi(endPart)
			if err1 == nil && err2 == nil && n1 > 0 && line == 0 {
				line = n1
				s = s[:idx]
				continue
			}
			break
		}
		n, err := strconv.Atoi(tail)
		if err != nil || n <= 0 {
			break
		}
		if line == 0 {
			line = n
		} else if col == 0 {
			// Second strip moved left: previous value was col, this one is line.
			col = line
			line = n
		}
		s = s[:idx]
	}

	s = strings.TrimSpace(s)
	if s == "" {
		return "", 0, 0, false
	}
	hasSep := strings.ContainsAny(s, `/\`)
	hasExt := false
	base := filepath.Base(s)
	if dot := strings.LastIndexByte(base, '.'); dot > 0 && dot < len(base)-1 {
		ext := base[dot+1:]
		if len(ext) >= 1 && len(ext) <= 10 {
			hasExt = true
			hasLetter := false
			for _, r := range ext {
				if unicode.IsLetter(r) {
					hasLetter = true
				} else if !unicode.IsDigit(r) {
					hasExt = false
					break
				}
			}
			// Bare host:port / IP / numeric versions like "127.0.0.1:8080" are not files.
			if hasExt && !hasSep && !hasLetter {
				hasExt = false
			}
		}
	}
	if !hasSep && !hasExt {
		switch strings.ToLower(base) {
		case "makefile", "dockerfile", "agents.md", "go.mod", "go.sum", "license":
		default:
			return "", 0, 0, false
		}
	}
	return s, line, col, true
}

func renderInlineMarkdown(c *ui.Context, u *ui.Theme, text string, size float32, baseWeight int, baseCol ui.Color, cb mdCallbacks) {
	runs := parseInlineRuns(text)
	if len(runs) == 0 {
		return
	}

	type resolvedInline struct {
		run      inlineRun
		isWeb    bool
		webURL   string
		isFile   bool
		fileAbs  string
		fileLine int
		fileCol  int
	}

	resolved := make([]resolvedInline, len(runs))
	hasInteractive := false
	for i, r := range runs {
		ri := resolvedInline{run: r}
		if r.url != "" {
			if ui.SafeToOpen(r.url) {
				ri.isWeb = true
				ri.webURL = r.url
				hasInteractive = true
			} else if cb.resolveRef != nil {
				abs, ln, col, ok := cb.resolveRef(r.url)
				if !ok && strings.ContainsRune(r.url, ' ') {
					abs, ln, col, ok = cb.resolveRef("<" + r.url + ">")
				}
				if ok {
					ri.isFile = true
					ri.fileAbs = abs
					ri.fileLine = ln
					ri.fileCol = col
					hasInteractive = true
				}
			}
		} else if r.code {
			if u, ok := scanInlineCodeURL(r.text); ok {
				ri.isWeb = true
				ri.webURL = u
				hasInteractive = true
			} else if cb.resolveRef != nil {
				if abs, ln, col, ok := cb.resolveRef(r.text); ok {
					ri.isFile = true
					ri.fileAbs = abs
					ri.fileLine = ln
					ri.fileCol = col
					hasInteractive = true
				}
			}
		}
		resolved[i] = ri
	}

	if !hasInteractive {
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

	// Coalesce consecutive non-interactive runs with identical styles to avoid
	// allocating redundant child ui.Text nodes and ui.state structs.
	compact := make([]resolvedInline, 0, len(resolved))
	for _, ri := range resolved {
		if len(compact) > 0 {
			last := &compact[len(compact)-1]
			if !last.isWeb && !last.isFile && !ri.isWeb && !ri.isFile &&
				last.run.bold == ri.run.bold &&
				last.run.italic == ri.run.italic &&
				last.run.strike == ri.run.strike &&
				last.run.code == ri.run.code {
				last.run.text += ri.run.text
				continue
			}
		}
		compact = append(compact, ri)
	}

	ui.RichText(c).FontSize(size).FontWeight(baseWeight).TextColor(baseCol).Wrap().Children(func() {
		for _, ri := range compact {
			ri := ri
			r := ri.run
			if ri.isWeb {
				targetURL := ri.webURL
				lnk := ui.Text(c, r.text).FontSize(size).TextColor(u.Accent).
					Underline().Cursor(ui.CursorPointer).Tooltip(targetURL)
				if r.bold {
					lnk = lnk.FontWeight(700)
				}
				if r.italic {
					lnk = lnk.Italic()
				}
				if r.code {
					lnk = lnk.Font(fonts.Family).Background(theme.InputBg(u)).Radius(4)
				}
				if lnk.Hovered() {
					lnk = lnk.TextColor(u.Accent.Alpha(0.78))
				}
				lnk.OnClick(func() {
					if cb.openURL != nil {
						cb.openURL(targetURL)
					} else if cb.w != nil {
						cb.w.openExternalURL(targetURL)
					}
				}).ContextMenu(func(m *ui.Menu) {
					if m.Item(i18n.T("gotta.chat.open_link")).Chosen() {
						if cb.openURL != nil {
							cb.openURL(targetURL)
						} else if cb.w != nil {
							cb.w.openExternalURL(targetURL)
						}
					}
					if cb.copyText != nil && m.Item(i18n.T("gotta.chat.copy_link")).Chosen() {
						cb.copyText(targetURL)
					}
					m.Separator()
					m.EditItems()
				})
				continue
			}
			if ri.isFile {
				fEl := ui.Text(c, r.text).Font(fonts.Family).FontSize(size).
					Background(u.Accent.Alpha(0.11)).Radius(4).
					TextColor(u.Accent).Underline().Cursor(ui.CursorPointer).
					Tooltip(i18n.T("gotta.chat.open_file_tip", ri.fileAbs))
				if r.bold {
					fEl = fEl.FontWeight(700)
				}
				if fEl.Hovered() {
					fEl = fEl.Background(u.Accent.Alpha(0.22))
				}
				fEl.OnClick(func() {
					if cb.openFile != nil {
						cb.openFile(ri.fileAbs, ri.fileLine, ri.fileCol)
					}
				}).ContextMenu(func(m *ui.Menu) {
					if cb.openFile != nil && m.Item(i18n.T("gotta.chat.open_file")).Chosen() {
						cb.openFile(ri.fileAbs, ri.fileLine, ri.fileCol)
					}
					if cb.locateInFiles != nil && m.Item(i18n.T("gotta.chat.locate_in_files")).Chosen() {
						cb.locateInFiles(ri.fileAbs)
					}
					if cb.revealPath != nil && m.Item(i18n.T("gotta.chat.open_path")).Chosen() {
						cb.revealPath(ri.fileAbs)
					}
					if cb.copyText != nil && m.Item(i18n.T("gotta.chat.copy_path")).Chosen() {
						cb.copyText(ri.fileAbs)
					}
					m.Separator()
					m.EditItems()
				})
				continue
			}
			el := ui.Text(c, r.text).FontSize(size)
			if r.bold {
				el = el.FontWeight(700)
			}
			if r.italic {
				el = el.TextColor(baseCol.Alpha(0.9))
			}
			if r.strike {
				el = el.TextColor(u.TextMuted)
			}
			if r.code {
				el = el.Font(fonts.Family).Background(theme.InputBg(u)).Radius(4).TextColor(u.Accent)
			}
		}
	})
}

type codeTokKind uint8

const (
	tokPlain codeTokKind = iota
	tokKeyword
	tokString
	tokComment
	tokNumber
	tokType
	tokFunc
)

type codeTok struct {
	kind codeTokKind
	text string
}

func isDiagramLang(lang string) bool {
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "mermaid", "diagram", "flowchart":
		return true
	}
	return false
}

// renderDiagramBlock renders simple arrow/flowchart diagram blocks natively
// with theme.Diagram* palette helpers so Light and Dark themes both stay crisp.
func renderDiagramBlock(c *ui.Context, u *ui.Theme, src string) bool {
	type diagNode struct {
		title string
		sub   string
	}
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
	var chain []diagNode
	for _, raw := range lines {
		ln := strings.TrimSpace(raw)
		if ln == "" || strings.HasPrefix(strings.ToLower(ln), "flowchart") || strings.HasPrefix(strings.ToLower(ln), "graph ") {
			continue
		}
		sep := ""
		switch {
		case strings.Contains(ln, "-->"):
			sep = "-->"
		case strings.Contains(ln, "->"):
			sep = "->"
		case strings.Contains(ln, "→"):
			sep = "→"
		}
		if sep == "" {
			continue
		}
		parts := strings.Split(ln, sep)
		if len(parts) < 2 {
			continue
		}
		for _, p := range parts {
			lbl := strings.TrimSpace(p)
			// Strip bracket wrappers like A["Label (Sub)"] or [Label]
			if i := strings.IndexByte(lbl, '['); i >= 0 && strings.HasSuffix(lbl, "]") {
				lbl = strings.TrimSpace(lbl[i+1 : len(lbl)-1])
			}
			lbl = strings.Trim(lbl, `"`)
			if lbl == "" {
				continue
			}
			title, sub := lbl, ""
			if t, s, ok := strings.Cut(lbl, "|"); ok {
				title = strings.TrimSpace(t)
				sub = strings.TrimSpace(s)
			}
			if len(chain) == 0 || chain[len(chain)-1].title != title {
				chain = append(chain, diagNode{title: title, sub: sub})
			}
		}
	}
	if len(chain) < 2 {
		return false
	}
	ui.Box(c).FillWidth().Padding(14, 16).Radius(10).
		Background(theme.DiagramBg(u)).Border(1, theme.DiagramBorder(u)).Children(func() {
		ui.ScrollHorizontal(c).FillWidth().Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				for i, nd := range chain {
					nd := nd
					if i > 0 {
						ui.Row(c).Gap(2).AlignItems(ui.Center).Shrink(0).Children(func() {
							ui.Box(c).Width(20).Height(2).Background(theme.DiagramLine(u))
							ui.Text(c, "▸").FontSize(fonts.ChatScale(fonts.SizeBadge)).
								TextColor(theme.DiagramLine(u)).SingleLine()
						})
					}
					ui.Column(c).MinWidth(104).Padding(10, 14).Gap(2).Radius(8).
						Background(theme.DiagramNodeBg(u)).Border(1, theme.DiagramNodeBorder(u)).
						AlignItems(ui.Center).Shrink(0).Children(func() {
						ui.Text(c, nd.title).FontSize(fonts.ChatScale(fonts.SizeCaption)).FontWeight(600).
							TextColor(theme.DiagramText(u)).SingleLine()
						if nd.sub != "" {
							ui.Text(c, nd.sub).FontSize(fonts.ChatScale(fonts.SizeBadge - 1)).
								TextColor(theme.DiagramSubtext(u)).SingleLine()
						}
					})
				}
			})
		})
	})
	return true
}

// isUnifiedDiffText reports whether s looks like a unified diff snippet.
func isUnifiedDiffText(s string) bool {
	if s == "" {
		return false
	}
	hasHunk := false
	hasPlusMinus := false
	for _, ln := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(ln, "@@ ") || strings.HasPrefix(ln, "diff --git ") {
			hasHunk = true
		} else if (strings.HasPrefix(ln, "+") && !strings.HasPrefix(ln, "+++")) ||
			(strings.HasPrefix(ln, "-") && !strings.HasPrefix(ln, "---")) {
			hasPlusMinus = true
		}
		if hasHunk && hasPlusMinus {
			return true
		}
	}
	return false
}

// renderDiffLines renders unified diff lines with theme.DiffAdd*/DiffDel* tinting
// and accent hunk headers.
func renderDiffLines(c *ui.Context, u *ui.Theme, diffText string, maxRunes int) {
	shown := strings.ReplaceAll(diffText, "\r\n", "\n")
	if maxRunes > 0 {
		runes := []rune(shown)
		if len(runes) > maxRunes {
			shown = string(runes[:maxRunes]) + "\n…"
		}
	}
	sz := fonts.ChatScale(fonts.SizeBadge)
	lines := strings.Split(shown, "\n")
	const maxDiffLines = 250
	omitted := 0
	if len(lines) > maxDiffLines {
		omitted = len(lines) - maxDiffLines
		lines = lines[:maxDiffLines]
	}
	classify := func(ln string) (ui.Color, ui.Color, int) {
		switch {
		case strings.HasPrefix(ln, "+") && !strings.HasPrefix(ln, "+++"):
			return theme.DiffAddBg(u), theme.DiffAddFg(u), 400
		case strings.HasPrefix(ln, "-") && !strings.HasPrefix(ln, "---"):
			return theme.DiffDelBg(u), theme.DiffDelFg(u), 400
		case strings.HasPrefix(ln, "@@"):
			return u.Accent.Alpha(0.08), u.Accent, 600
		case strings.HasPrefix(ln, "diff --git") || strings.HasPrefix(ln, "+++") || strings.HasPrefix(ln, "---"):
			return ui.Transparent, u.Text, 600
		default:
			return ui.Transparent, u.TextMuted, 400
		}
	}
	ui.Column(c).FillWidth().Gap(1).Children(func() {
		var (
			curBg     ui.Color
			curFg     ui.Color
			curWeight int
			grp       []string
		)
		flush := func() {
			if len(grp) == 0 {
				return
			}
			display := strings.Join(grp, "\n")
			if len(grp) == 1 && grp[0] == "" {
				display = " "
			}
			bg, fg, w := curBg, curFg, curWeight
			ui.Row(c).FillWidth().Padding(1, 6).Radius(2).Background(bg).Children(func() {
				ui.Text(c, display).Font(fonts.Family).FontSize(sz).FontWeight(w).
					TextColor(fg).Wrap()
			})
			grp = grp[:0]
		}
		for _, ln := range lines {
			lnBg, lnFg, weight := classify(ln)
			if len(grp) > 0 && (lnBg != curBg || lnFg != curFg || weight != curWeight) {
				flush()
			}
			curBg, curFg, curWeight = lnBg, lnFg, weight
			grp = append(grp, ln)
		}
		flush()
		if omitted > 0 {
			ui.Row(c).FillWidth().Padding(1, 6).Radius(2).Children(func() {
				ui.Text(c, fmt.Sprintf("… (+%d lines omitted)", omitted)).
					Font(fonts.Family).FontSize(sz).TextColor(u.TextMuted).SingleLine()
			})
		}
	})
}

func renderHighlightedCode(c *ui.Context, u *ui.Theme, code, lang string) {
	normLang := normalizeCodeLang(lang)
	if normLang == "diff" || normLang == "patch" {
		renderDiffLines(c, u, code, 16000)
		return
	}
	sz := fonts.ChatScale(fonts.SizeCaption)
	lines := strings.Split(code, "\n")
	if len(lines) == 0 {
		return
	}
	const codeLinesPerRichText = 24
	ui.Column(c).FillWidth().Gap(0).Children(func() {
		for start := 0; start < len(lines); start += codeLinesPerRichText {
			end := min(start+codeLinesPerRichText, len(lines))
			spans := make([]ui.Span, 0, (end-start)*3)
			for li := start; li < end; li++ {
				if li > start {
					spans = append(spans, ui.Span{Text: "\n", Font: fonts.Family, Size: sz, Color: u.Text})
				}
				ln := lines[li]
				if ln == "" {
					if end-start == 1 {
						spans = append(spans, ui.Span{Text: " ", Font: fonts.Family, Size: sz, Color: u.Text})
					}
					continue
				}
				toks := tokenizeCodeLine(ln, normLang)
				if len(toks) == 0 {
					spans = append(spans, ui.Span{Text: ln, Font: fonts.Family, Size: sz, Color: u.Text})
					continue
				}
				for _, tk := range toks {
					col := u.Text
					switch tk.kind {
					case tokKeyword:
						col = theme.SyntaxKeyword(u)
					case tokString:
						col = theme.SyntaxString(u)
					case tokComment:
						col = theme.SyntaxComment(u)
					case tokNumber:
						col = theme.SyntaxNumber(u)
					case tokType:
						col = theme.SyntaxType(u)
					case tokFunc:
						col = theme.SyntaxFunc(u)
					}
					spans = append(spans, ui.Span{
						Text:  tk.text,
						Font:  fonts.Family,
						Size:  sz,
						Color: col,
					})
				}
			}
			if len(spans) == 0 {
				ui.Text(c, " ").Font(fonts.Family).FontSize(sz).SingleLine()
				continue
			}
			ui.RichText(c, spans...).Font(fonts.Family).FontSize(sz).TextColor(u.Text).Wrap()
		}
	})
}

func normalizeCodeLang(lang string) string {
	l := strings.ToLower(strings.TrimSpace(lang))
	switch l {
	case "golang":
		return "go"
	case "js", "jsx", "mjs", "cjs", "ts", "tsx":
		return "js"
	case "py":
		return "python"
	case "rs":
		return "rust"
	case "bash", "zsh", "shell", "ps1", "powershell", "pwsh":
		return "sh"
	case "yml":
		return "yaml"
	default:
		return l
	}
}

var codeKeywords = map[string]bool{
	"break": true, "case": true, "chan": true, "const": true, "continue": true,
	"default": true, "defer": true, "else": true, "fallthrough": true, "for": true,
	"func": true, "go": true, "goto": true, "if": true, "import": true,
	"interface": true, "map": true, "package": true, "range": true, "return": true,
	"select": true, "struct": true, "switch": true, "type": true, "var": true,
	"fn": true, "let": true, "mut": true, "pub": true, "impl": true, "match": true,
	"async": true, "await": true, "function": true, "class": true, "export": true,
	"from": true, "def": true, "elif": true, "except": true, "finally": true,
	"try": true, "with": true, "yield": true, "lambda": true, "pass": true,
	"true": true, "false": true, "nil": true, "null": true, "none": true,
	"undefined": true, "new": true, "this": true, "self": true, "in": true,
	"and": true, "or": true, "not": true, "as": true, "is": true,
	"SELECT": true, "FROM": true, "WHERE": true, "INSERT": true, "UPDATE": true,
	"DELETE": true, "CREATE": true, "TABLE": true, "JOIN": true, "ORDER": true,
	"GROUP": true, "BY": true, "LIMIT": true, "AND": true, "OR": true, "NOT": true,
}

var codeTypes = map[string]bool{
	"string": true, "bool": true, "byte": true, "rune": true, "error": true,
	"int": true, "int8": true, "int16": true, "int32": true, "int64": true,
	"uint": true, "uint8": true, "uint16": true, "uint32": true, "uint64": true,
	"float32": true, "float64": true, "any": true, "void": true, "number": true,
	"boolean": true, "object": true, "str": true, "dict": true, "list": true,
	"usize": true, "isize": true, "i32": true, "i64": true, "u32": true, "u64": true,
	"f32": true, "f64": true, "Result": true, "Option": true, "Vec": true, "String": true,
}

func isIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}

func isIdentPart(b byte) bool {
	return isIdentStart(b) || (b >= '0' && b <= '9')
}

func tokenizeCodeLine(line, lang string) []codeTok {
	if line == "" {
		return nil
	}
	key := lang + "\x00" + line
	codeTokenCacheMu.Lock()
	if cached, ok := codeTokenCache[key]; ok {
		codeTokenCacheMu.Unlock()
		return cached
	}
	codeTokenCacheMu.Unlock()

	out := tokenizeCodeLineUncached(line, lang)

	codeTokenCacheMu.Lock()
	if _, exists := codeTokenCache[key]; !exists {
		if len(codeTokenOrder) >= maxCodeTokenCacheEntries {
			evict := codeTokenOrder[0]
			codeTokenOrder = codeTokenOrder[1:]
			delete(codeTokenCache, evict)
		}
		codeTokenOrder = append(codeTokenOrder, key)
		codeTokenCache[key] = out
	}
	codeTokenCacheMu.Unlock()
	return out
}

func tokenizeCodeLineUncached(line, lang string) []codeTok {
	var out []codeTok
	n := len(line)
	i := 0
	hashComment := lang == "python" || lang == "sh" || lang == "yaml" || lang == "toml"
	dashComment := lang == "sql"
	for i < n {
		b := line[i]
		// Line comments
		if b == '/' && i+1 < n && (line[i+1] == '/' || line[i+1] == '*') {
			out = append(out, codeTok{kind: tokComment, text: line[i:]})
			break
		}
		if hashComment && b == '#' {
			out = append(out, codeTok{kind: tokComment, text: line[i:]})
			break
		}
		if dashComment && b == '-' && i+1 < n && line[i+1] == '-' {
			out = append(out, codeTok{kind: tokComment, text: line[i:]})
			break
		}
		// Strings
		if b == '"' || b == '\'' || b == '`' {
			q := b
			j := i + 1
			for j < n {
				if line[j] == '\\' && q != '`' && j+1 < n {
					j += 2
					continue
				}
				if line[j] == q {
					j++
					break
				}
				j++
			}
			out = append(out, codeTok{kind: tokString, text: line[i:j]})
			i = j
			continue
		}
		// Numbers
		if b >= '0' && b <= '9' {
			j := i + 1
			for j < n && ((line[j] >= '0' && line[j] <= '9') || line[j] == '.' || line[j] == '_' ||
				line[j] == 'x' || line[j] == 'X' || (line[j] >= 'a' && line[j] <= 'f') || (line[j] >= 'A' && line[j] <= 'F')) {
				j++
			}
			out = append(out, codeTok{kind: tokNumber, text: line[i:j]})
			i = j
			continue
		}
		// Identifiers, keywords, types, function calls
		if isIdentStart(b) {
			j := i + 1
			for j < n && isIdentPart(line[j]) {
				j++
			}
			word := line[i:j]
			kind := tokPlain
			switch {
			case codeKeywords[word]:
				kind = tokKeyword
			case codeTypes[word]:
				kind = tokType
			case j < n && line[j] == '(':
				kind = tokFunc
			case len(word) > 1 && word[0] >= 'A' && word[0] <= 'Z' && lang != "sh":
				kind = tokType
			}
			out = append(out, codeTok{kind: kind, text: word})
			i = j
			continue
		}
		// Punctuation / whitespace run
		j := i + 1
		for j < n {
			c := line[j]
			if c == '/' || c == '#' || c == '-' || c == '"' || c == '\'' || c == '`' || (c >= '0' && c <= '9') || isIdentStart(c) {
				break
			}
			j++
		}
		out = append(out, codeTok{kind: tokPlain, text: line[i:j]})
		i = j
	}
	return out
}
