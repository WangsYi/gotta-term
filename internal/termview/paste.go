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
	"github.com/egoist/mygo/ui/editor"

	"gotta/internal/session"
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
	if b, err := d.Read(transfer.PNG); err == nil && len(b) > 0 {
		files = append(files, clipFile{name: "pasted.png", data: b})
	}
	if b, err := d.Read("FileContents"); err == nil && len(b) > 0 {
		files = append(files, clipFile{name: descriptorName(d), data: b})
	}
	if len(paths)+len(files) == 0 {
		return false
	}
	dest := p.Sess.PasteDest
	if dest != nil && dest.Async {
		go func() { paste(p.resolvePaste(paths, files, dest)) }()
		return true
	}
	paste(p.resolvePaste(paths, files, dest))
	return true
}

// resolvePaste turns clipboard items into the paths a paste types:
// local files stay paths for a local/WSL shell (Warp maps drives to
// /mnt) but upload over SSH; clipboard images always materialize — in
// %TEMP% locally, in the remote's /tmp on WSL and SSH.
func (p *Pane) resolvePaste(paths []string, files []clipFile, dest *session.PasteDest) string {
	var out []string
	for _, f := range paths {
		if dest == nil || dest.FS == nil || !dest.Upload {
			out = append(out, p.quotePath(f))
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		if s, err := putPaste(dest, filepath.Base(f), b); err == nil {
			out = append(out, s)
		}
	}
	for _, f := range files {
		if dest == nil || dest.FS == nil {
			if s, err := materialize(f.name, f.data); err == nil {
				out = append(out, p.quotePath(s))
			}
			continue
		}
		if s, err := putPaste(dest, f.name, f.data); err == nil {
			out = append(out, s)
		}
	}
	return strings.Join(out, " ")
}

// putPaste writes clipboard bytes under the destination's dir and
// returns the shell-quoted path the program pastes.
func putPaste(dest *session.PasteDest, name string, b []byte) (string, error) {
	base := pathpkg.Base(name)
	if base == "." || base == "" {
		base = "pasted.bin"
	}
	dir := dest.FS.Join(dest.Dir, "gotta-paste")
	if err := dest.FS.MkdirAll(dir); err != nil {
		return "", err
	}
	fsPath := dest.FS.Join(dir, fmt.Sprintf("%d-%s", time.Now().UnixMilli(), base))
	if err := dest.FS.Write(fsPath, b); err != nil {
		return "", err
	}
	show := dest.Show + "/" + strings.TrimPrefix(fsPath, dest.Dir+"/")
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
