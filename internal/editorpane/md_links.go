package editorpane

import (
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"gotta/internal/i18n"
	"gotta/internal/vfs"
)

// Crisp Lucide inline SVG icons for editor preview, CSV table editing, and
// streaming large-file controls.
var (
	iconEye = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M2.062 12.348a1 1 0 0 1 0-.696 10.75 10.75 0 0 1 19.876 0 1 1 0 0 1 0 .696 10.75 10.75 0 0 1-19.876 0"/><circle cx="12" cy="12" r="3"/></svg>`))

	iconCode = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><polyline points="16 18 22 12 16 6"/><polyline points="8 6 2 12 8 18"/></svg>`))

	iconTable = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 3v18"/><rect width="18" height="18" x="3" y="3" rx="2"/><path d="M3 9h18"/><path d="M3 15h18"/></svg>`))

	iconColPlus = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect width="6" height="18" x="3" y="3" rx="1"/><path d="M16 12h6"/><path d="M19 9v6"/></svg>`))

	iconEditPencil = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 20h9"/><path d="M16.376 3.622a1 1 0 0 1 3.002 3.002L7.368 18.635a2 2 0 0 1-.855.506l-2.872.838a.5.5 0 0 1-.62-.62l.838-2.872a2 2 0 0 1 .506-.854z"/></svg>`))

	iconJumpTop = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M5 4h14"/><path d="M12 20V8"/><path d="m7 13 5-5 5 5"/></svg>`))

	iconJumpEnd = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M5 20h14"/><path d="M12 4v12"/><path d="m7 11 5 5 5-5"/></svg>`))

	iconExternalLink = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M15 3h6v6"/><path d="M10 14 21 3"/><path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6"/></svg>`))
)

var (
	mdLineFragRe  = regexp.MustCompile(`(?i)^L(\d+)(?:C(\d+))?(?:-L?\d+(?:C\d+)?)?$`)
	mdTrailLocRe  = regexp.MustCompile(`^(.*?):(\d+)(?::(\d+))?$`)
	winDriveRe    = regexp.MustCompile(`^[A-Za-z]:[/\\]`)
	winURLDriveRe = regexp.MustCompile(`^/[A-Za-z]:/`)
)

// hasPreviewMode reports whether f offers a Preview/Source toggle icon button
// in the editor's top-right toolbar.
func hasPreviewMode(f *File) bool {
	if f == nil || f.Kind != fileText || f.Buf == nil || f.DiffTitle != "" {
		return false
	}
	name := f.Name()
	return isMarkdown(name) || isSVG(name) || isHTML(name) || isCSV(name)
}

// parseMarkdownFileTarget resolves a Markdown link destination into a local or
// VFS file path with optional line and column coordinates.
func parseMarkdownFileTarget(raw string, fsys vfs.FS, baseDir string) (absPath string, line, col int, isLocal bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.HasPrefix(s, "#") {
		return "", 0, 0, false
	}
	low := strings.ToLower(s)
	if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") ||
		strings.HasPrefix(low, "mailto:") || strings.HasPrefix(low, "data:") ||
		strings.HasPrefix(low, "javascript:") || strings.HasPrefix(low, "tel:") {
		return "", 0, 0, false
	}
	if fsys == nil {
		fsys = vfs.Local
	}

	var pathPart, frag string
	isFileURL := strings.HasPrefix(low, "file://")
	if isFileURL {
		if u, err := url.Parse(s); err == nil {
			frag = u.Fragment
			p := u.Path
			if u.Host != "" && !strings.EqualFold(u.Host, "localhost") && strings.HasPrefix(p, "/") {
				p = "//" + u.Host + p
			} else if fsys.Local() && winURLDriveRe.MatchString(p) {
				p = p[1:]
			}
			pathPart = p
		} else {
			pathPart = strings.TrimPrefix(s, "file://")
			pathPart = strings.TrimPrefix(pathPart, "localhost")
			if fsys.Local() && winURLDriveRe.MatchString(pathPart) {
				pathPart = pathPart[1:]
			}
		}
	} else {
		// Split #fragment and ?query before path parsing.
		if idx := strings.IndexByte(s, '#'); idx >= 0 {
			frag = s[idx+1:]
			s = s[:idx]
		}
		if idx := strings.IndexByte(s, '?'); idx >= 0 {
			s = s[:idx]
		}
		if unesc, err := url.PathUnescape(s); err == nil {
			s = unesc
		}
		pathPart = s
	}

	// Parse GitHub/VS Code style #L12, #L12-L20, #L12C4.
	if frag != "" {
		if m := mdLineFragRe.FindStringSubmatch(frag); len(m) > 0 {
			if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
				line = n
			}
			if m[2] != "" {
				if n, err := strconv.Atoi(m[2]); err == nil && n > 0 {
					col = n
				}
			}
		}
	}

	// Extract optional trailing :line or :line:col while preserving Windows drive letters.
	if !isFileURL {
		drivePrefix := ""
		rest := pathPart
		if winDriveRe.MatchString(pathPart) {
			drivePrefix = pathPart[:2]
			rest = pathPart[2:]
		}
		if m := mdTrailLocRe.FindStringSubmatch(rest); len(m) > 0 && m[1] != "" {
			rest = m[1]
			if line == 0 {
				if n, err := strconv.Atoi(m[2]); err == nil && n > 0 {
					line = n
				}
				if m[3] != "" {
					if n, err := strconv.Atoi(m[3]); err == nil && n > 0 {
						col = n
					}
				}
			}
		}
		pathPart = drivePrefix + rest
	}

	pathPart = strings.TrimSpace(pathPart)
	if pathPart == "" {
		return "", 0, 0, false
	}

	if fsys.Local() && !strings.HasPrefix(pathPart, "//") {
		pathPart = filepath.FromSlash(pathPart)
	}
	if fsys.IsAbs(pathPart) || winDriveRe.MatchString(pathPart) {
		return fsys.Clean(pathPart), line, col, true
	}
	if baseDir == "" {
		return fsys.Clean(pathPart), line, col, true
	}
	return fsys.Clean(fsys.Join(baseDir, pathPart)), line, col, true
}

func (p *Pane) mdLinkHandler(f *File) func(string) {
	return func(raw string) {
		s := strings.TrimSpace(raw)
		if s == "" || strings.HasPrefix(s, "#") {
			return
		}
		low := strings.ToLower(s)
		if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") || strings.HasPrefix(low, "mailto:") {
			if p.onOpenURL != nil {
				p.onOpenURL(s)
			} else if p.svc != (ui.Services{}) {
				p.svc.OpenURL(s)
			}
			return
		}
		if f == nil {
			return
		}
		fsys := f.fs()
		abs, line, col, ok := parseMarkdownFileTarget(s, fsys, fsys.Dir(f.Path))
		if !ok || abs == "" {
			return
		}
		if fsys.Local() && isLocalDir(abs) {
			if p.onRevealLocalPath != nil {
				p.onRevealLocalPath(abs)
			}
			return
		}
		if err := p.OpenFileFS(fsys, abs, line, col); err != nil {
			p.SetError(err.Error())
		}
	}
}

func isLocalDir(absPath string) bool {
	fi, err := os.Stat(absPath)
	return err == nil && fi.IsDir()
}

func (p *Pane) mdLinkMenu(f *File) func(m *ui.Menu, raw string) {
	return func(m *ui.Menu, raw string) {
		s := strings.TrimSpace(raw)
		if s == "" || strings.HasPrefix(s, "#") {
			m.EditItems()
			return
		}
		low := strings.ToLower(s)
		if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") || strings.HasPrefix(low, "mailto:") {
			if m.Item(i18n.T("gotta.chat.open_link")).Chosen() {
				if p.onOpenURL != nil {
					p.onOpenURL(s)
				} else if p.svc != (ui.Services{}) {
					p.svc.OpenURL(s)
				}
			}
			if p.svc != (ui.Services{}) && m.Item(i18n.T("gotta.chat.copy_link")).Chosen() {
				p.svc.WriteClipboard(s)
			}
			m.Separator()
			m.EditItems()
			return
		}
		if f == nil {
			m.EditItems()
			return
		}
		fsys := f.fs()
		abs, _, _, ok := parseMarkdownFileTarget(s, fsys, fsys.Dir(f.Path))
		if !ok || abs == "" {
			m.EditItems()
			return
		}
		isDir := fsys.Local() && isLocalDir(abs)
		if !isDir {
			if m.Item(i18n.T("gotta.chat.open_file")).Chosen() {
				p.mdLinkHandler(f)(s)
			}
		}
		if p.onLocateInExplorer != nil {
			if m.Item(i18n.T("gotta.chat.locate_in_files")).Chosen() {
				p.onLocateInExplorer(fsys, abs)
			}
		}
		if fsys.Local() && p.onRevealLocalPath != nil {
			if m.Item(i18n.T("gotta.chat.open_path")).Chosen() {
				p.onRevealLocalPath(abs)
			}
		}
		if p.svc != (ui.Services{}) && m.Item(i18n.T("gotta.chat.copy_path")).Chosen() {
			p.svc.WriteClipboard(abs)
		}
		m.Separator()
		m.EditItems()
	}
}
