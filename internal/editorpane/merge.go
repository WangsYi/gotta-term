package editorpane

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/theme"
	"gotta/internal/vfs"
)

// A merge tab resolves one file's conflict markers — IDEA's "Merge
// Revisions" dialog folded into a column: the worktree's conflict
// blocks become cards offering ours/theirs/both (and a manual edit);
// everything outside markers already merged cleanly and passes
// through untouched.

type mergeDoc struct {
	segs []mergeSeg
}

type mergeSeg struct {
	text    string   // common (already-merged) text
	conflict bool
	ours, base, theirs string
	oursLbl, baseLbl, theirsLbl string // marker labels (e.g. "HEAD", "base", "feature")
	choice   int      // 0 undecided, 1 ours, 2 theirs, 3 both, 4 custom
	custom   string
	editing  bool
	editBuf  string
}

const (
	chOurs = iota + 1
	chTheirs
	chBoth
	chCustom
)

// conflicts counts the unresolved/total hunks.
func (d *mergeDoc) progress() (done, total int) {
	for _, s := range d.segs {
		if s.conflict {
			total++
			if s.choice != 0 {
				done++
			}
		}
	}
	return
}

// result assembles the file from decisions; undecided hunks keep their
// original marker block so a partial save loses nothing.
func (d *mergeDoc) result() string {
	var b strings.Builder
	for _, s := range d.segs {
		if !s.conflict {
			b.WriteString(s.text)
			continue
		}
		switch s.choice {
		case chOurs:
			b.WriteString(s.ours)
		case chTheirs:
			b.WriteString(s.theirs)
		case chBoth:
			b.WriteString(s.ours)
			b.WriteString(s.theirs)
		case chCustom:
			b.WriteString(s.custom)
		default:
			mark := func(tag, lbl string) string {
				if lbl == "" {
					return tag + "\n"
				}
				return tag + " " + lbl + "\n"
			}
			out := mark("<<<<<<<", s.oursLbl) + s.ours
			if s.base != "" || s.baseLbl != "" {
				out += mark("|||||||", s.baseLbl) + s.base
			}
			b.WriteString(out + mark("=======", "") + s.theirs + mark(">>>>>>>", s.theirsLbl))
		}
	}
	return b.String()
}

func isMarker(l, tag string) bool { return strings.HasPrefix(l, tag) }

// parseConflicts splits a conflicted worktree file at <<<<<<< … |||||||
// (diff3 base) … ======= … >>>>>>> markers into text and conflict
// segments. Label text after the markers is kept for display.
func parseConflicts(text string) *mergeDoc {
	lines := strings.SplitAfter(text, "\n")
	d := &mergeDoc{}
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			d.segs = append(d.segs, mergeSeg{text: cur.String()})
			cur.Reset()
		}
	}
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		if !isMarker(l, "<<<<<<<") {
			cur.WriteString(l)
			continue
		}
		flush()
		seg := mergeSeg{conflict: true, oursLbl: strings.TrimSpace(l[7:])}
		i++
		for ; i < len(lines) && !isMarker(lines[i], "=======") && !isMarker(lines[i], "|||||||"); i++ {
			seg.ours += lines[i]
		}
		if i < len(lines) && isMarker(lines[i], "|||||||") { // diff3 base block
			seg.baseLbl = strings.TrimSpace(lines[i][7:])
			i++
			for ; i < len(lines) && !isMarker(lines[i], "======="); i++ {
				seg.base += lines[i]
			}
		}
		if i < len(lines) && isMarker(lines[i], "=======") {
			i++
			for ; i < len(lines) && !isMarker(lines[i], ">>>>>>>"); i++ {
				seg.theirs += lines[i]
			}
		}
		if i < len(lines) {
			seg.theirsLbl = strings.TrimSpace(lines[i][7:])
		}
		d.segs = append(d.segs, seg)
	}
	flush()
	return d
}

// OpenMerge opens a conflict-resolution tab; saving writes through
// fsys and the workspace's OnMerged hook runs `git add`.
func (p *Pane) OpenMerge(fsys vfs.FS, path, rel, text string) {
	d := parseConflicts(text)
	f := &File{Path: path, FS: fsys, Kind: fileMerge, ReadOnly: true,
		Merge: d, DiffTitle: rel}
	for i, of := range p.files {
		if of.Kind == fileMerge && of.DiffTitle == rel {
			p.files[i] = f
			p.active = i
			p.invalidate()
			return
		}
	}
	p.files = append(p.files, f)
	p.active = len(p.files) - 1
	p.invalidate()
}

// saveMerge writes the assembled result; mark also runs the host's
// OnMerged (git add) — enabled once every hunk is decided.
func (p *Pane) saveMerge(f *File, mark bool) {
	if f.Merge == nil {
		return
	}
	if err := f.fs().Write(f.Path, []byte(f.Merge.result())); err != nil {
		p.SetError(err.Error())
		return
	}
	if mark && p.OnMerged != nil {
		p.OnMerged(f.fs(), f.Path)
	}
	p.invalidate()
}

// mergeBody renders the merge tab.
func (p *Pane) mergeBody(c *ui.Context, u *ui.Theme, f *File) {
	d := f.Merge
	done, total := d.progress()
	mono, sz := p.monoFamily(), p.codeFontSize()
	ui.Row(c).Padding(5, 12).Gap(10).Background(u.Surface).AlignItems(ui.Center).Children(func() {
		ui.Text(c, i18n.T("gotta.git.merge_title")).Bold().FontSize(fonts.Scale(fonts.SizeItem))
		ui.Text(c, f.DiffTitle).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption)).SingleLine().Ellipsis("…").Grow(1)
		ui.Text(c, fmt.Sprintf(i18n.T("gotta.git.resolved_n"), done, total)).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption))
	})
	ui.Scroll(c).Grow(1).ClipY().Children(func() {
		ui.Column(c).Padding(6, 8).Children(func() {
			ci := 0
			for i := range d.segs {
				s := &d.segs[i]
				if s.conflict {
					ci++
					p.mergeCard(c, u, f, s, ci)
					continue
				}
				if s.text != "" {
					ui.Text(c, s.text).Font(mono).FontSize(sz).TextColor(u.TextMuted)
				}
			}
		})
	})
	ui.Box(c).Height(1).FillWidth().Background(theme.ChromeDivider(u))
	ui.Row(c).Padding(6, 12).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Button(c, i18n.T("gotta.git.accept_ours")).OnClick(func() {
			for i := range d.segs {
				if d.segs[i].conflict && d.segs[i].choice == 0 {
					d.segs[i].choice = chOurs
				}
			}
			p.invalidate()
		})
		ui.Button(c, i18n.T("gotta.git.accept_theirs")).OnClick(func() {
			for i := range d.segs {
				if d.segs[i].conflict && d.segs[i].choice == 0 {
					d.segs[i].choice = chTheirs
				}
			}
			p.invalidate()
		})
		ui.Box(c).Grow(1)
		ui.Button(c, i18n.T("gotta.git.save")).OnClick(func() { p.saveMerge(f, false) })
		ui.PrimaryButton(c, i18n.T("gotta.git.save_resolve")).
			Disabled(done < total).OnClick(func() { p.saveMerge(f, true) })
	})
}

// mergeCard is one conflict: undecided shows both variants side by
// side with a pick row; decided collapses to the chosen text with an
// undo; "Edit" swaps the chosen text for a textarea.
func (p *Pane) mergeCard(c *ui.Context, u *ui.Theme, f *File, s *mergeSeg, n int) {
	mono, sz := p.monoFamily(), p.codeFontSize()
	card := ui.Column(c).Margin(6, 0).Radius(4).BorderWidth(1).
		BorderColor(u.Border).Background(u.Surface)
	card.Children(func() {
		head := ui.Row(c).Padding(4, 8).Gap(6).AlignItems(ui.Center)
		head.Children(func() {
			ui.Text(c, fmt.Sprintf(i18n.T("gotta.git.conflict_n"), n)).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeBadge)).Bold()
			label := ""
			switch s.choice {
			case chOurs:
				label = i18n.T("gotta.git.ours")
			case chTheirs:
				label = i18n.T("gotta.git.theirs")
			case chBoth:
				label = i18n.T("gotta.git.both")
			case chCustom:
				label = i18n.T("gotta.git.edited")
			}
			if label != "" {
				ui.Text(c, "· "+label).TextColor(gitColAddU(u)).FontSize(fonts.Scale(fonts.SizeBadge))
			}
			ui.Box(c).Grow(1)
			if s.choice == 0 {
				pick := func(key string, ch int) ui.Element {
					b := ui.Row(c).Padding(1, 6).Radius(3).Cursor(ui.CursorPointer)
					if b.Hovered() {
						b = b.Background(u.Accent.Alpha(0.18))
					}
					return b.OnClick(func() {
						if ch < 0 {
							p.startEdit(s)
						} else {
							s.choice = ch
						}
						p.invalidate()
					}).
						Children(func() { ui.Text(c, i18n.T(key)).TextColor(u.Accent).FontSize(fonts.Scale(fonts.SizeBadge)) })
				}
				pick("gotta.git.ours", chOurs)
				pick("gotta.git.theirs", chTheirs)
				pick("gotta.git.both", chBoth)
				pick("gotta.git.edit", -1)
			} else {
				ui.Text(c, "✕").TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeBadge)).Cursor(ui.CursorPointer).
					Tooltip(i18n.T("gotta.git.undo")).OnClick(func() {
					s.choice, s.editing = 0, false
					p.invalidate()
				})
			}
		})
		if s.editing {
			ui.Box(c).Padding(4, 8).Children(func() {
				ui.TextArea(c, &s.editBuf).Height(110).Font(mono).FontSize(sz)
			})
			ui.Row(c).Padding(4, 8).Gap(8).Justify(ui.End).Children(func() {
				ui.Button(c, i18n.T("common.cancel")).OnClick(func() { s.editing = false; p.invalidate() })
				ui.PrimaryButton(c, i18n.T("gotta.git.apply")).OnClick(func() {
					s.custom, s.choice, s.editing = s.editBuf, chCustom, false
					p.invalidate()
				})
			})
			return
		}
		switch s.choice {
		case 0:
			ui.Row(c).Children(func() {
				p.mergeSide(c, u, s.ours, s.oursLbl, "#98c379", i18n.T("gotta.git.ours"))
				p.mergeSide(c, u, s.theirs, s.theirsLbl, "#61afef", i18n.T("gotta.git.theirs"))
			})
		case chOurs:
			ui.Text(c, s.ours).Font(mono).FontSize(sz).TextColor(u.Text).Padding(4, 8)
		case chTheirs:
			ui.Text(c, s.theirs).Font(mono).FontSize(sz).TextColor(u.Text).Padding(4, 8)
		case chBoth:
			ui.Text(c, s.ours+s.theirs).Font(mono).FontSize(sz).TextColor(u.Text).Padding(4, 8)
		case chCustom:
			ui.Text(c, s.custom).Font(mono).FontSize(sz).TextColor(u.Text).Padding(4, 8)
		}
	})
}

// mergeSide is one variant column of an undecided hunk.
func (p *Pane) mergeSide(c *ui.Context, u *ui.Theme, text, lbl, col, title string) {
	ui.Column(c).Grow(1).Basis(0).BorderWidth(0).Children(func() {
		cap := title
		if lbl != "" {
			cap += " · " + lbl
		}
		ui.Text(c, cap).FontSize(fonts.Scale(fonts.SizeBadge)).Bold().TextColor(ui.Hex(col)).Padding(3, 8)
		ui.Text(c, text).Font(p.monoFamily()).FontSize(p.codeFontSize()).TextColor(u.Text).Padding(2, 8)
	})
}

// pick(-1) → editing: prefill the edit box with the ours text.
func (p *Pane) startEdit(s *mergeSeg) {
	s.editBuf = s.ours
	s.editing = true
}

func gitColAddU(u *ui.Theme) ui.Color { return ui.Hex("#98c379") }
