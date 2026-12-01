package termview

// Pasting into the pane: copied files insert or send their shell-quoted
// paths; an image or a virtual file (one the source streams rather than
// a path on disk — attachments, files inside archives, remote shares)
// is materialized under the session's temp dir and its path pasted, as
// Warp does — for remote shells (WSL, SSH) under the remote's /tmp.

import (
	"fmt"
	"os"
	pathpkg "path"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/session"
	"gotta/internal/vfs"
)

type pasteState struct {
	active   bool
	isImage  bool
	count    int
	label    string
	bytes    int64
	destShow string
	started  time.Time
	dupHit   time.Time
	done     bool
	doneAt   time.Time
	err      string
	errAt    time.Time
}

var pasteSpinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

const (
	pasteDupWarnTTL = 1500 * time.Millisecond
	pasteDoneTTL    = 900 * time.Millisecond
	pasteErrTTL     = 4 * time.Second
)

// clipRead pulls non-text content off the clipboard through MyGo's
// clipboard module. A variable so tests stub it: the module needs a
// running App, which headless testers lack.
var clipRead = func() (paths []string, files []clipFile) {
	defer func() { _ = recover() }()
	paths, _ = mygo.Clipboard.ReadFiles()
	if len(paths) > 0 {
		return paths, nil
	}
	if d, err := mygo.Clipboard.Read(transfer.PNG); err == nil {
		if b, e := d.Read(transfer.PNG); e == nil && len(b) > 0 {
			return nil, []clipFile{{name: "pasted.png", data: b}}
		}
	}
	if d, err := mygo.Clipboard.Read("FileGroupDescriptorW", "FileContents"); err == nil {
		if b, e := d.Read("FileContents"); e == nil && len(b) > 0 {
			return nil, []clipFile{{name: descriptorName(d), data: b}}
		}
	}
	return nil, nil
}

// clipFile is clipboard content with no path of its own, saved to a
// temp file before its path goes into the input.
type clipFile struct {
	name string
	data []byte
}

// onPaste is the terminals' OnPaste hook: copied files and clipboard
// images are materialized where the pane's shell can read them — the
// local temp dir, a WSL distro's /tmp through //wsl.localhost, or an
// SSH host's /tmp — and their paths paste; plain text goes on.
func (p *Pane) onPaste(d transfer.Data, paste func(string)) bool {
	paths, _ := d.Files()
	var files []clipFile
	// Clipboard owners (screenshot tools, browsers, chat apps) frequently
	// populate both FileList (CF_HDROP) and PNG/DIB, or PNG and FileContents,
	// for the same item. Keep one mutually exclusive priority order matching
	// clipRead so a single Ctrl+V never uploads/pastes twice.
	if len(paths) == 0 {
		if b, err := d.Read(transfer.PNG); err == nil && len(b) > 0 {
			files = append(files, clipFile{name: "pasted.png", data: b})
		} else if b, err := d.Read("FileContents"); err == nil && len(b) > 0 {
			files = append(files, clipFile{name: descriptorName(d), data: b})
		}
	}
	if len(paths)+len(files) == 0 {
		return false
	}
	return p.dispatchRichPaste(paths, files, p.Sess.PasteDest, paste)
}

func (p *Pane) dispatchRichPaste(paths []string, files []clipFile, dest *session.PasteDest, paste func(string)) bool {
	p.pasteMu.Lock()
	if p.pasteSt.active {
		p.pasteSt.dupHit = time.Now()
		p.pasteMu.Unlock()
		p.invalidate()
		return true
	}
	if dest != nil && dest.Async {
		isImage, count, label, totalBytes := pasteMeta(paths, files)
		p.pasteSt = pasteState{
			active:   true,
			isImage:  isImage,
			count:    count,
			label:    label,
			bytes:    totalBytes,
			destShow: dest.Show,
			started:  time.Now(),
		}
		p.pasteMu.Unlock()
		p.invalidate()
		go func() {
			text, err := p.resolvePaste(paths, files, dest)
			p.pasteMu.Lock()
			p.pasteSt.active = false
			p.pasteSt.dupHit = time.Time{}
			now := time.Now()
			switch {
			case err != nil:
				p.pasteSt.err = err.Error()
				p.pasteSt.errAt = now
			case text != "":
				p.pasteSt.done = true
				p.pasteSt.doneAt = now
			}
			p.pasteMu.Unlock()
			p.invalidate()
			if err == nil && text != "" {
				paste(text)
			}
		}()
		return true
	}
	p.pasteSt.done = false
	p.pasteSt.err = ""
	p.pasteMu.Unlock()

	text, err := p.resolvePaste(paths, files, dest)
	if err != nil {
		p.pasteMu.Lock()
		p.pasteSt.err = err.Error()
		p.pasteSt.errAt = time.Now()
		p.pasteMu.Unlock()
		p.invalidate()
		return true
	}
	if text != "" {
		paste(text)
	}
	return true
}

func pasteMeta(paths []string, files []clipFile) (isImage bool, count int, label string, totalBytes int64) {
	if len(paths) > 0 {
		count = len(paths)
		label = filepath.Base(paths[0])
		for _, f := range paths {
			if fi, err := os.Stat(f); err == nil {
				totalBytes += fi.Size()
			}
		}
		return false, count, label, totalBytes
	}
	if len(files) > 0 {
		count = len(files)
		label = files[0].name
		for _, f := range files {
			totalBytes += int64(len(f.data))
		}
		ext := strings.ToLower(pathpkg.Ext(label))
		switch ext {
		case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp":
			isImage = true
		}
	}
	return isImage, count, label, totalBytes
}

func formatPasteBytes(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	default:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	}
}

// SetPastePreview populates an active paste-upload state for scene previews.
func (p *Pane) SetPastePreview(label string, size int64, destShow string, dup bool) {
	p.pasteMu.Lock()
	p.pasteSt = pasteState{
		active:   true,
		isImage:  true,
		count:    1,
		label:    label,
		bytes:    size,
		destShow: destShow,
		started:  time.Now().Add(-2 * time.Second),
	}
	if dup {
		p.pasteSt.dupHit = time.Now()
	}
	p.pasteMu.Unlock()
	p.invalidate()
}

func (p *Pane) pasteOverlay(c *ui.Context, t *ui.Theme) {
	now := time.Now()
	p.pasteMu.Lock()
	if !p.pasteSt.active {
		if p.pasteSt.done && now.Sub(p.pasteSt.doneAt) >= pasteDoneTTL {
			p.pasteSt.done = false
		}
		if p.pasteSt.err != "" && now.Sub(p.pasteSt.errAt) >= pasteErrTTL {
			p.pasteSt.err = ""
		}
	}
	st := p.pasteSt
	p.pasteMu.Unlock()

	if !st.active && !st.done && st.err == "" {
		ui.Box(c).Size(0, 0)
		return
	}

	shadowAlpha := float32(0.45)
	if !t.Dark {
		shadowAlpha = 0.18
	}
	shadowCol := ui.Hex("#000000").Alpha(shadowAlpha)

	ui.Row(c).Absolute().Top(16).Left(0).Right(0).Justify(ui.Center).PassThrough().Children(func() {
		switch {
		case st.active:
			c.After(100 * time.Millisecond)
			dupRecent := !st.dupHit.IsZero() && now.Sub(st.dupHit) < pasteDupWarnTTL
			accentCol := t.Accent
			if dupRecent {
				accentCol = ui.Hex("#E5B567")
			}
			borderCol := accentCol.Alpha(0.85)
			title := i18n.T("gotta.paste.uploading_file")
			if st.isImage {
				title = i18n.T("gotta.paste.uploading_image")
			} else if st.count > 1 {
				title = i18n.T("gotta.paste.uploading_files", st.count)
			}
			var metaParts []string
			if st.label != "" {
				metaParts = append(metaParts, st.label)
			}
			if st.bytes > 0 {
				metaParts = append(metaParts, formatPasteBytes(st.bytes))
			}
			if sec := int(now.Sub(st.started) / time.Second); sec >= 1 {
				metaParts = append(metaParts, fmt.Sprintf("%ds", sec))
			}
			meta := strings.Join(metaParts, " · ")

			sub := ""
			subCol := t.TextMuted
			subWeight := 400
			if dupRecent {
				sub = i18n.T("gotta.paste.already_active")
				subCol = ui.Hex("#E5B567")
				subWeight = 500
			} else if st.destShow != "" {
				sub = i18n.T("gotta.paste.uploading_hint", st.destShow)
			}

			frame := pasteSpinnerFrames[int(now.Sub(st.started)/(100*time.Millisecond))%len(pasteSpinnerFrames)]

			ui.Row(c).Radius(10).Padding(10, 16).Gap(10).AlignItems(ui.Center).
				Background(t.Surface).Border(1.5, borderCol).Shadow(0, 8, 24, 0, shadowCol).
				Children(func() {
					ui.Row(c).Size(26, 26).Radius(13).Justify(ui.Center).AlignItems(ui.Center).
						Background(accentCol.Alpha(0.18)).Children(func() {
						ui.Text(c, frame).FontSize(fonts.SizeBody).FontWeight(700).TextColor(accentCol).SingleLine()
					})
					ui.Column(c).Gap(2).Children(func() {
						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Text(c, title).FontSize(fonts.SizeBody).FontWeight(600).TextColor(t.Text).SingleLine()
							if meta != "" {
								ui.Text(c, meta).FontSize(fonts.SizeCaption).TextColor(t.TextMuted).SingleLine().Ellipsis("…").MaxWidth(240)
							}
						})
						if sub != "" {
							ui.Text(c, sub).FontSize(fonts.SizeCaption).FontWeight(subWeight).TextColor(subCol).SingleLine().Ellipsis("…").MaxWidth(360)
						}
					})
				})

		case st.done:
			if rem := pasteDoneTTL - now.Sub(st.doneAt); rem > 0 {
				c.After(rem)
			}
			okCol := ui.Hex("#4ea86b")
			msg := i18n.T("gotta.paste.done_file")
			if st.isImage {
				msg = i18n.T("gotta.paste.done_image")
			}
			ui.Row(c).Radius(10).Padding(8, 14).Gap(8).AlignItems(ui.Center).
				Background(t.Surface).Border(1.5, okCol.Alpha(0.8)).Shadow(0, 6, 18, 0, shadowCol).
				Children(func() {
					ui.Row(c).Size(20, 20).Radius(10).Justify(ui.Center).AlignItems(ui.Center).
						Background(okCol.Alpha(0.18)).Children(func() {
						ui.Text(c, "✓").FontSize(fonts.SizeCaption).FontWeight(700).TextColor(okCol).SingleLine()
					})
					ui.Text(c, msg).FontSize(fonts.SizeItem).FontWeight(600).TextColor(t.Text).SingleLine()
				})

		default:
			if rem := pasteErrTTL - now.Sub(st.errAt); rem > 0 {
				c.After(rem)
			}
			errCol := ui.Hex("#e05561")
			ui.Row(c).Radius(10).Padding(8, 14).Gap(8).AlignItems(ui.Center).
				Background(t.Surface).Border(1.5, errCol.Alpha(0.85)).Shadow(0, 6, 18, 0, shadowCol).
				Children(func() {
					ui.Row(c).Size(20, 20).Radius(10).Justify(ui.Center).AlignItems(ui.Center).
						Background(errCol.Alpha(0.18)).Children(func() {
						ui.Text(c, "!").FontSize(fonts.SizeCaption).FontWeight(700).TextColor(errCol).SingleLine()
					})
					ui.Text(c, i18n.T("gotta.paste.failed", st.err)).FontSize(fonts.SizeItem).FontWeight(500).
						TextColor(t.Text).SingleLine().Ellipsis("…").MaxWidth(420)
				})
		}
	})
}

// resolvePaste turns clipboard items into the paths a paste types:
// local files stay paths for a local/WSL shell (Warp maps drives to
// /mnt) but upload over SSH; clipboard images always materialize — in
// %TEMP% locally, in the remote's /tmp on WSL and SSH.
func (p *Pane) resolvePaste(paths []string, files []clipFile, dest *session.PasteDest) (string, error) {
	var out []string
	var firstErr error
	for _, f := range paths {
		if dest == nil || dest.FS == nil || !dest.Upload {
			out = append(out, p.quotePath(f))
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		s, err := putPaste(dest, filepath.Base(f), b)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		out = append(out, s)
	}
	for _, f := range files {
		if dest == nil || dest.FS == nil {
			s, err := materialize(f.name, f.data)
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			out = append(out, p.quotePath(s))
			continue
		}
		s, err := putPaste(dest, f.name, f.data)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		out = append(out, s)
	}
	if len(out) == 0 && firstErr != nil {
		return "", firstErr
	}
	return strings.Join(out, " "), nil
}

// putPaste writes clipboard bytes under the destination's dir and
// returns the shell-quoted path the program pastes. For un-pooled
// SSHFS, mkdir and write run in a single SSH invocation to halve
// upload latency.
func putPaste(dest *session.PasteDest, name string, b []byte) (string, error) {
	base := pathpkg.Base(name)
	if base == "." || base == "" {
		base = "pasted.bin"
	}
	dir := dest.FS.Join(dest.Dir, "gotta-paste")
	fsPath := dest.FS.Join(dir, fmt.Sprintf("%d-%s", time.Now().UnixMilli(), base))
	if sh, ok := dest.FS.(*vfs.SSHFS); ok && sh.Backend == nil {
		qDir := "'" + strings.ReplaceAll(dir, "'", `'\''`) + "'"
		qPath := "'" + strings.ReplaceAll(fsPath, "'", `'\''`) + "'"
		if _, err := sh.ExecStdin("mkdir -p -- "+qDir+" && cat > "+qPath, b, 30*time.Second); err != nil {
			return "", err
		}
	} else {
		if err := dest.FS.MkdirAll(dir); err != nil {
			return "", err
		}
		if err := dest.FS.Write(fsPath, b); err != nil {
			return "", err
		}
	}
	root := strings.TrimRight(dest.FS.Clean(dest.Dir), "/")
	rel := strings.TrimPrefix(fsPath, root+"/")
	show := strings.TrimRight(dest.Show, "/") + "/" + rel
	return "'" + strings.ReplaceAll(show, "'", `'\''`) + "'", nil
}

// clipboardPayload resolves the clipboard to the text a paste inserts:
// quoted paths for files, a materialized temp path for content, or ""
// when the clipboard holds plain text (the caller falls back).
func (p *Pane) clipboardPayload() (string, bool) {
	paths, files := clipRead()
	switch {
	case len(paths) > 0:
		return p.joinPaths(paths), true
	case len(files) > 0:
		var out []string
		for _, f := range files {
			if path, err := materialize(f.name, f.data); err == nil {
				out = append(out, path)
			}
		}
		return p.joinPaths(out), len(out) > 0
	}
	return "", false
}

// insertInput puts text at the caret, replacing any selection.
func (p *Pane) insertInput(text string) {
	buf := p.ed.Buffer.String()
	lo, hi := len(buf), len(buf)
	if sel := p.ed.Selections(); len(sel) > 0 {
		lo, hi = min(sel[0].Anchor, sel[0].Head), max(sel[0].Anchor, sel[0].Head)
	}
	p.ed.Buffer.Edit(editor.Edit{Start: lo, End: hi, Text: text})
	p.ed.Select(lo+len(text), lo+len(text))
	p.inputH.Focus()
}

// joinPaths quotes each path for the session's shell and joins them.
func (p *Pane) joinPaths(paths []string) string {
	q := make([]string, len(paths))
	for i, f := range paths {
		q[i] = p.quotePath(f)
	}
	return strings.Join(q, " ")
}

// quotePath shell-quotes a Windows path for the pane's shell.
func (p *Pane) quotePath(path string) string { return quotePathFor(p.Sess.ShellID(), path) }

// quotePathFor shell-quotes a Windows path for a shell name, mapping
// drives to /mnt or / roots for WSL and Git Bash.
func quotePathFor(sh, path string) string {
	switch {
	case strings.HasPrefix(sh, "wsl:"):
		return "'" + strings.ReplaceAll(slashPath(path, "/mnt/"), "'", `'\''`) + "'"
	case sh == "gitbash":
		return "'" + strings.ReplaceAll(slashPath(path, "/"), "'", `'\''`) + "'"
	default:
		return "'" + strings.ReplaceAll(path, "'", "''") + "'"
	}
}

// slashPath turns C:\dir\f into root+c/dir/f (root "/mnt/" or "/").
func slashPath(path, root string) string {
	p := filepath.ToSlash(path)
	if len(p) > 1 && p[1] == ':' {
		p = root + strings.ToLower(p[:1]) + p[2:]
	}
	return p
}

// materialize writes clipboard contents to %TEMP%\gotta so a path can
// stand in for them; the file outlives the command that reads it.
func materialize(name string, b []byte) (string, error) {
	dir := filepath.Join(os.TempDir(), "gotta")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	base := filepath.Base(name)
	if base == "." || base == "" {
		base = "pasted.bin"
	}
	path := filepath.Join(dir, fmt.Sprintf("%d-%s", time.Now().UnixMilli(), base))
	return path, os.WriteFile(path, b, 0o644)
}

// descriptorName reads the first file name out of a FileGroupDescriptorW:
// cItems (4 bytes), then 560-byte FILEDESCRIPTORWs whose cFileName is a
// 260-char UTF-16 string at offset 40.
func descriptorName(d transfer.Data) string {
	b, err := d.Read("FileGroupDescriptorW")
	if err != nil || len(b) < 44+4 {
		return "pasted.bin"
	}
	raw := b[44:]
	if len(raw) > 520 {
		raw = raw[:520]
	}
	u16 := make([]uint16, 0, len(raw)/2)
	for i := 0; i+1 < len(raw); i += 2 {
		c := uint16(raw[i]) | uint16(raw[i+1])<<8
		if c == 0 {
			break
		}
		u16 = append(u16, c)
	}
	if len(u16) == 0 {
		return "pasted.bin"
	}
	return string(utf16.Decode(u16))
}
