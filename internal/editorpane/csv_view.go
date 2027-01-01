package editorpane

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/theme"
)

// isCSV reports whether the filename is a delimited table file (.csv or .tsv).
func isCSV(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".csv" || ext == ".tsv"
}

// detectCSVDelimiter picks the field separator for a CSV/TSV file: tab for
// .tsv, otherwise the most frequent separator among ',', ';', '\t' on the
// first non-empty line outside double quotes.
func detectCSVDelimiter(name, text string) rune {
	if strings.EqualFold(filepath.Ext(name), ".tsv") {
		return '\t'
	}
	first := ""
	for _, ln := range strings.Split(text, "\n") {
		ln = strings.TrimSpace(strings.TrimSuffix(ln, "\r"))
		if ln != "" {
			first = ln
			break
		}
	}
	if first == "" {
		return ','
	}
	var commas, semis, tabs int
	inQuote := false
	for i := 0; i < len(first); i++ {
		ch := first[i]
		if ch == '"' {
			inQuote = !inQuote
			continue
		}
		if inQuote {
			continue
		}
		switch ch {
		case ',':
			commas++
		case ';':
			semis++
		case '\t':
			tabs++
		}
	}
	switch {
	case tabs > commas && tabs >= semis && tabs > 0:
		return '\t'
	case semis > commas && semis > 0:
		return ';'
	default:
		return ','
	}
}

func delimBadge(delim rune) string {
	switch delim {
	case '\t':
		return "TAB"
	case ';':
		return ";"
	default:
		return ","
	}
}

// csvDoc holds parsed spreadsheet state synchronized bidirectionally with
// File.Buf so edits participate in Gotta's Dirty/Undo/Save flow.
type csvDoc struct {
	delim   rune
	headers []string
	rows    [][]string
	bufVer  uint64

	filter     string
	filterHnd  ui.Handle
	viewIdx    []int
	viewDirty  bool
	lastFilter string
	lastSort   ui.SortOrder

	table     ui.ListState
	selRow    int
	selection ui.Selection[any]
	sort      ui.SortOrder

	// Inline cell edit state (editRow < 0 means inactive).
	editRow       int
	editCol       int
	editBuf       string
	editHnd       ui.Handle
	editWantFocus bool
	editHadFocus  bool

	// Header rename bar state (renCol < 0 means inactive).
	renCol       int
	renBuf       string
	renHnd       ui.Handle
	renWantFocus bool
}

func parseCSVRecords(name, text string, delim rune) (headers []string, rows [][]string, maxCols int) {
	if delim == 0 {
		delim = detectCSVDelimiter(name, text)
	}
	// Strip UTF-8 BOM if present so the first header name stays clean.
	text = strings.TrimPrefix(text, "\xef\xbb\xbf")
	r := csv.NewReader(strings.NewReader(text))
	r.Comma = delim
	r.LazyQuotes = true
	r.FieldsPerRecord = -1

	var all [][]string
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			// Skip unrecoverable lines while retaining parsed rows.
			continue
		}
		if len(rec) > maxCols {
			maxCols = len(rec)
		}
		all = append(all, rec)
	}
	if maxCols == 0 {
		maxCols = 1
	}
	if len(all) == 0 {
		return []string{"Column 1"}, nil, 1
	}
	headers = make([]string, maxCols)
	for i := 0; i < maxCols; i++ {
		if i < len(all[0]) {
			headers[i] = all[0][i]
		}
		if strings.TrimSpace(headers[i]) == "" {
			headers[i] = fmt.Sprintf("Column %d", i+1)
		}
	}
	if len(all) > 1 {
		rows = make([][]string, len(all)-1)
		for i, rec := range all[1:] {
			row := make([]string, maxCols)
			copy(row, rec)
			rows[i] = row
		}
	}
	return headers, rows, maxCols
}

func estimateColWidths(headers []string, rows [][]string) map[string]float32 {
	widths := make(map[string]float32, len(headers))
	sample := min(len(rows), 100)
	for j, h := range headers {
		maxRunes := utf8.RuneCountInString(h)
		for i := 0; i < sample; i++ {
			if j < len(rows[i]) {
				if n := utf8.RuneCountInString(rows[i][j]); n > maxRunes {
					maxRunes = n
				}
			}
		}
		w := float32(maxRunes)*8.0 + 26
		if w < 88 {
			w = 88
		}
		if w > 260 {
			w = 260
		}
		widths[fmt.Sprintf("c%d", j)] = w
	}
	return widths
}

func parseCSVDoc(name, text string) *csvDoc {
	delim := detectCSVDelimiter(name, text)
	headers, rows, _ := parseCSVRecords(name, text, delim)
	d := &csvDoc{
		delim:     delim,
		headers:   headers,
		rows:      rows,
		viewDirty: true,
		selRow:    -1,
		editRow:   -1,
		editCol:   -1,
		renCol:    -1,
	}
	d.table.Columns = ui.TableLayout{
		Widths: estimateColWidths(headers, rows),
	}
	d.table.Selected = &d.selRow
	d.table.Selection = &d.selection
	d.table.CellSelect = true
	d.table.Sort = &d.sort
	d.rebuildView()
	return d
}

// serialize writes headers and rows using LF line endings (f.Buf stores LF
// internally and restores CRLF on Save via WriteTo).
func (d *csvDoc) serialize() string {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	w.Comma = d.delim
	if w.Comma == 0 {
		w.Comma = ','
	}
	w.UseCRLF = false
	_ = w.Write(d.headers)
	for _, row := range d.rows {
		norm := row
		if len(norm) < len(d.headers) {
			norm = make([]string, len(d.headers))
			copy(norm, row)
		}
		_ = w.Write(norm[:len(d.headers)])
	}
	w.Flush()
	return buf.String()
}

func (d *csvDoc) syncToBuffer(f *File) {
	if f == nil || f.Buf == nil {
		return
	}
	f.Buf.Set(d.serialize())
	d.bufVer = f.Buf.Version()
	d.viewDirty = true
}

func (d *csvDoc) ensureView() {
	if !d.viewDirty && d.filter == d.lastFilter && d.sort == d.lastSort {
		return
	}
	d.rebuildView()
}

func (d *csvDoc) rebuildView() {
	d.lastFilter = d.filter
	d.lastSort = d.sort
	d.viewDirty = false

	q := strings.ToLower(strings.TrimSpace(d.filter))
	idx := d.viewIdx[:0]
	for i, row := range d.rows {
		if q == "" {
			idx = append(idx, i)
			continue
		}
		hit := false
		for _, cell := range row {
			if strings.Contains(strings.ToLower(cell), q) {
				hit = true
				break
			}
		}
		if hit {
			idx = append(idx, i)
		}
	}
	d.viewIdx = idx

	if d.sort.Column != "" {
		col := -1
		if after, ok := strings.CutPrefix(d.sort.Column, "c"); ok {
			if n, err := strconv.Atoi(after); err == nil && n >= 0 && n < len(d.headers) {
				col = n
			}
		}
		if col >= 0 {
			desc := d.sort.Descending
			sort.SliceStable(d.viewIdx, func(a, b int) bool {
				ra, rb := d.rows[d.viewIdx[a]], d.rows[d.viewIdx[b]]
				sa, sb := "", ""
				if col < len(ra) {
					sa = ra[col]
				}
				if col < len(rb) {
					sb = rb[col]
				}
				ta, tb := strings.TrimSpace(sa), strings.TrimSpace(sb)
				if ta != "" && tb != "" {
					fa, ea := strconv.ParseFloat(ta, 64)
					fb, eb := strconv.ParseFloat(tb, 64)
					if ea == nil && eb == nil {
						if fa != fb {
							if desc {
								return fa > fb
							}
							return fa < fb
						}
						return false
					}
				}
				la, lb := strings.ToLower(sa), strings.ToLower(sb)
				if la == lb {
					return false
				}
				if desc {
					return la > lb
				}
				return la < lb
			})
		}
	}
	if d.selRow >= len(d.viewIdx) {
		d.selRow = len(d.viewIdx) - 1
	}
}

func (d *csvDoc) activeDataCol() int {
	cur := d.table.Cells.Cursor
	if after, ok := strings.CutPrefix(cur, "c"); ok {
		if n, err := strconv.Atoi(after); err == nil && n >= 0 && n < len(d.headers) {
			return n
		}
	}
	if len(d.headers) > 0 {
		return 0
	}
	return -1
}

func (d *csvDoc) cellValue(origRow, col int) string {
	if origRow < 0 || origRow >= len(d.rows) || col < 0 || col >= len(d.rows[origRow]) {
		return ""
	}
	return d.rows[origRow][col]
}

func (d *csvDoc) startEdit(viewRow, dataCol int) {
	if viewRow < 0 || viewRow >= len(d.viewIdx) || dataCol < 0 || dataCol >= len(d.headers) {
		return
	}
	orig := d.viewIdx[viewRow]
	d.editRow = orig
	d.editCol = dataCol
	d.editBuf = d.cellValue(orig, dataCol)
	d.editWantFocus = true
	d.editHadFocus = false
	d.selRow = viewRow
	colID := fmt.Sprintf("c%d", dataCol)
	d.table.Cells.Cursor = colID
	d.table.Cells.Anchor = colID
}

func (d *csvDoc) cancelEdit() {
	d.editRow = -1
	d.editCol = -1
	d.editWantFocus = false
	d.editHadFocus = false
}

func (d *csvDoc) commitEdit(f *File) {
	if d.editRow < 0 || d.editRow >= len(d.rows) || d.editCol < 0 || d.editCol >= len(d.headers) {
		d.cancelEdit()
		return
	}
	orig, col, val := d.editRow, d.editCol, d.editBuf
	d.cancelEdit()
	if f == nil || f.ReadOnly {
		return
	}
	if len(d.rows[orig]) < len(d.headers) {
		padded := make([]string, len(d.headers))
		copy(padded, d.rows[orig])
		d.rows[orig] = padded
	}
	if d.rows[orig][col] == val {
		return
	}
	d.rows[orig][col] = val
	d.syncToBuffer(f)
}

func (d *csvDoc) moveEdit(f *File, dRow, dCol int) {
	curOrig, curCol := d.editRow, d.editCol
	d.commitEdit(f)
	d.ensureView()
	viewRow := -1
	for i, orig := range d.viewIdx {
		if orig == curOrig {
			viewRow = i
			break
		}
	}
	if viewRow < 0 {
		return
	}
	nr := viewRow + dRow
	nc := curCol + dCol
	if nc < 0 {
		nc = len(d.headers) - 1
		nr--
	} else if nc >= len(d.headers) {
		nc = 0
		nr++
	}
	if nr < 0 || nr >= len(d.viewIdx) || nc < 0 || nc >= len(d.headers) {
		return
	}
	d.startEdit(nr, nc)
}

func (d *csvDoc) addRow(f *File, atOrig int) {
	if f == nil || f.ReadOnly {
		return
	}
	row := make([]string, len(d.headers))
	if atOrig < 0 || atOrig >= len(d.rows) {
		d.rows = append(d.rows, row)
		atOrig = len(d.rows) - 1
	} else {
		d.rows = append(d.rows, nil)
		copy(d.rows[atOrig+1:], d.rows[atOrig:])
		d.rows[atOrig] = row
	}
	d.syncToBuffer(f)
	d.ensureView()
	for i, orig := range d.viewIdx {
		if orig == atOrig {
			d.selRow = i
			break
		}
	}
}

func (d *csvDoc) duplicateRow(f *File, orig int) {
	if f == nil || f.ReadOnly || orig < 0 || orig >= len(d.rows) {
		return
	}
	cp := make([]string, len(d.headers))
	copy(cp, d.rows[orig])
	pos := orig + 1
	d.rows = append(d.rows, nil)
	copy(d.rows[pos+1:], d.rows[pos:])
	d.rows[pos] = cp
	d.syncToBuffer(f)
	d.ensureView()
}

func (d *csvDoc) deleteRow(f *File, orig int) {
	if f == nil || f.ReadOnly || orig < 0 || orig >= len(d.rows) {
		return
	}
	d.rows = append(d.rows[:orig], d.rows[orig+1:]...)
	if d.editRow == orig {
		d.cancelEdit()
	}
	d.syncToBuffer(f)
	d.ensureView()
}

func (d *csvDoc) addCol(f *File, atCol int) {
	if f == nil || f.ReadOnly {
		return
	}
	name := fmt.Sprintf("Column %d", len(d.headers)+1)
	if atCol < 0 || atCol >= len(d.headers) {
		atCol = len(d.headers)
		d.headers = append(d.headers, name)
		for i := range d.rows {
			d.rows[i] = append(d.rows[i], "")
		}
	} else {
		d.headers = append(d.headers, "")
		copy(d.headers[atCol+1:], d.headers[atCol:])
		d.headers[atCol] = name
		for i := range d.rows {
			r := d.rows[i]
			if len(r) < len(d.headers)-1 {
				padded := make([]string, len(d.headers)-1)
				copy(padded, r)
				r = padded
			}
			r = append(r, "")
			copy(r[atCol+1:], r[atCol:])
			r[atCol] = ""
			d.rows[i] = r
		}
	}
	if d.table.Columns.Widths == nil {
		d.table.Columns.Widths = map[string]float32{}
	}
	d.table.Columns.Widths[fmt.Sprintf("c%d", atCol)] = 120
	d.table.Columns.Order = nil
	d.syncToBuffer(f)
	d.ensureView()
}

func (d *csvDoc) deleteCol(f *File, col int) {
	if f == nil || f.ReadOnly || len(d.headers) <= 1 || col < 0 || col >= len(d.headers) {
		return
	}
	d.headers = append(d.headers[:col], d.headers[col+1:]...)
	for i := range d.rows {
		if col < len(d.rows[i]) {
			d.rows[i] = append(d.rows[i][:col], d.rows[i][col+1:]...)
		}
	}
	d.cancelEdit()
	d.renCol = -1
	if d.sort.Column == fmt.Sprintf("c%d", col) {
		d.sort = ui.SortOrder{}
	}
	d.table.Columns.Order = nil
	d.table.Columns.Widths = estimateColWidths(d.headers, d.rows)
	d.syncToBuffer(f)
	d.ensureView()
}

func (d *csvDoc) renameCol(f *File, col int, name string) {
	if f == nil || f.ReadOnly || col < 0 || col >= len(d.headers) {
		return
	}
	name = strings.TrimSpace(name)
	if name == "" || d.headers[col] == name {
		d.renCol = -1
		return
	}
	d.headers[col] = name
	d.renCol = -1
	d.syncToBuffer(f)
	d.ensureView()
}

func (d *csvDoc) ensureDoc(f *File) {
	if f == nil || f.Buf == nil {
		return
	}
	ver := f.Buf.Version()
	if f.CSV == nil || f.CSV.bufVer != ver {
		next := parseCSVDoc(f.Name(), f.Buf.String())
		next.bufVer = ver
		if f.CSV != nil {
			next.filter = f.CSV.filter
			next.sort = f.CSV.sort
			next.ensureView()
		}
		f.CSV = next
	}
}

func (p *Pane) csvBody(c *ui.Context, u *ui.Theme, f *File) {
	if f == nil || f.Buf == nil {
		ui.Box(c).Grow(1)
		return
	}
	f.CSV.ensureDoc(f)
	d := f.CSV
	d.ensureView()

	ui.Column(c).Key("csv-view").Grow(1).FillWidth().Children(func() {
		// Compact icon-first spreadsheet toolbar.
		ui.Row(c).FillWidth().Height(28).Padding(0, 8).Gap(6).
			Background(theme.ChromeBg(u)).AlignItems(ui.Center).Children(func() {
			ui.TextInput(c, &d.filter).Bind(&d.filterHnd).Width(180).Height(22).
				Padding(2, 7).Radius(5).FontSize(fonts.Scale(fonts.SizeBadge)).
				Placeholder(i18n.T("gotta.csv.filter")).
				Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u))
			if d.filter != "" {
				p.iconBtn(c, u, icons.Close, tr("Clear filter", "清除筛选"), false, func() {
					d.filter = ""
					d.viewDirty = true
					p.invalidate()
				})
			} else {
				ui.Box(c).Size(0, 0)
			}
			rowLbl := fmt.Sprintf("%d", len(d.rows))
			if len(d.viewIdx) != len(d.rows) {
				rowLbl = fmt.Sprintf("%d / %d", len(d.viewIdx), len(d.rows))
			}
			ui.Text(c, fmt.Sprintf("%s × %d", rowLbl, len(d.headers))).
				FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine().Shrink(0)
			ui.Row(c).Padding(1, 5).Radius(4).Background(theme.PillHover(u)).Shrink(0).Children(func() {
				ui.Text(c, delimBadge(d.delim)).Font(p.monoFamily()).
					FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).SingleLine()
			})
			ui.Spacer(c)
			if !f.ReadOnly {
				p.iconBtn(c, u, icons.Plus, i18n.T("gotta.csv.add_row"), false, func() {
					d.commitEdit(f)
					d.addRow(f, -1)
					p.invalidate()
				})
				canDel := d.selRow >= 0 && d.selRow < len(d.viewIdx)
				p.iconBtn(c, u, icons.Trash, i18n.T("gotta.csv.del_row"), false, func() {
					if !canDel {
						return
					}
					d.commitEdit(f)
					d.deleteRow(f, d.viewIdx[d.selRow])
					p.invalidate()
				})
				p.iconBtn(c, u, iconColPlus, i18n.T("gotta.csv.add_col"), false, func() {
					d.commitEdit(f)
					d.addCol(f, -1)
					p.invalidate()
				})
				p.iconBtn(c, u, iconEditPencil, i18n.T("gotta.csv.rename_col"), d.renCol >= 0, func() {
					col := d.activeDataCol()
					if col >= 0 && col < len(d.headers) {
						d.renCol = col
						d.renBuf = d.headers[col]
						d.renWantFocus = true
						p.invalidate()
					}
				})
			} else {
				ui.Box(c).Size(0, 0)
				ui.Box(c).Size(0, 0)
				ui.Box(c).Size(0, 0)
				ui.Box(c).Size(0, 0)
			}
		})
		ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))

		// Optional inline column-rename bar.
		if d.renCol >= 0 && d.renCol < len(d.headers) {
			ui.Row(c).Key("csv-rename-bar").FillWidth().Height(28).Padding(0, 8).Gap(6).
				Background(theme.DrawerBg(u)).AlignItems(ui.Center).Children(func() {
				ui.Text(c, fmt.Sprintf("%s #%d", i18n.T("gotta.csv.rename_col"), d.renCol+1)).
					FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine().Shrink(0)
				inp := ui.TextInput(c, &d.renBuf).Bind(&d.renHnd).Width(200).Height(22).
					Padding(2, 7).Radius(5).FontSize(fonts.Scale(fonts.SizeBadge)).
					Background(theme.InputBg(u)).Border(1, u.Accent).
					OnSubmit(func() {
						d.renameCol(f, d.renCol, d.renBuf)
						p.invalidate()
					})
				inp.HandleInput(func(ev ui.InputEvent) bool {
					if ev.Kind == ui.InputKeyDown && ev.Key == ui.KeyEscape {
						d.renCol = -1
						p.invalidate()
						return true
					}
					return false
				})
				if d.renWantFocus {
					d.renWantFocus = false
					inp.Focus()
				}
				p.iconBtn(c, u, icons.Check, tr("Apply", "确定"), true, func() {
					d.renameCol(f, d.renCol, d.renBuf)
					p.invalidate()
				})
				p.iconBtn(c, u, icons.Close, tr("Cancel", "取消"), false, func() {
					d.renCol = -1
					p.invalidate()
				})
			})
			ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))
		} else {
			ui.Box(c).Size(0, 0)
		}

		// Build Table columns: fixed row-number header + sortable data columns.
		cols := make([]ui.TableColumn, 0, len(d.headers)+1)
		cols = append(cols, ui.TableColumn{
			Title:     "#",
			ID:        "_row",
			Width:     52,
			Align:     ui.End,
			Fixed:     true,
			RowHeader: true,
		})
		for j, h := range d.headers {
			cols = append(cols, ui.TableColumn{
				Title:    h,
				ID:       fmt.Sprintf("c%d", j),
				Width:    128,
				MinWidth: 64,
				MaxWidth: 360,
				Sortable: true,
			})
		}

		d.table.Key = func(i int) any {
			if i >= 0 && i < len(d.viewIdx) {
				return d.viewIdx[i]
			}
			return i
		}
		d.table.HeaderMenu = func(m *ui.Menu, colIdx int) {
			if colIdx <= 0 || colIdx > len(d.headers) {
				return
			}
			dc := colIdx - 1
			colID := fmt.Sprintf("c%d", dc)
			if m.Item(tr("Sort A→Z", "升序排列")).Chosen() {
				d.sort = ui.SortOrder{Column: colID, Descending: false}
				d.viewDirty = true
				p.invalidate()
			}
			if m.Item(tr("Sort Z→A", "降序排列")).Chosen() {
				d.sort = ui.SortOrder{Column: colID, Descending: true}
				d.viewDirty = true
				p.invalidate()
			}
			if d.sort.Column != "" {
				if m.Item(i18n.T("gotta.csv.clear_sort")).Chosen() {
					d.sort = ui.SortOrder{}
					d.viewDirty = true
					p.invalidate()
				}
			}
			if !f.ReadOnly {
				m.Separator()
				if m.Item(i18n.T("gotta.csv.rename_col")).Chosen() {
					d.renCol = dc
					d.renBuf = d.headers[dc]
					d.renWantFocus = true
					p.invalidate()
				}
				if m.Item(i18n.T("gotta.csv.insert_col_left")).Chosen() {
					d.commitEdit(f)
					d.addCol(f, dc)
					p.invalidate()
				}
				if m.Item(i18n.T("gotta.csv.insert_col_right")).Chosen() {
					d.commitEdit(f)
					d.addCol(f, dc+1)
					p.invalidate()
				}
				if m.Item(i18n.T("gotta.csv.del_col")).Disabled(len(d.headers) <= 1).Chosen() {
					d.commitEdit(f)
					d.deleteCol(f, dc)
					p.invalidate()
				}
			}
		}
		d.table.CellMenu = func(m *ui.Menu, viewRow, colIdx int) {
			if viewRow < 0 || viewRow >= len(d.viewIdx) {
				return
			}
			orig := d.viewIdx[viewRow]
			dc := colIdx - 1
			if !f.ReadOnly && dc >= 0 && dc < len(d.headers) {
				if m.Item(tr("Edit cell", "编辑单元格")).Chosen() {
					d.startEdit(viewRow, dc)
					p.invalidate()
				}
			}
			if dc >= 0 && dc < len(d.headers) {
				if m.Item(i18n.T("gotta.csv.copy_cell")).Chosen() {
					p.svc.WriteClipboard(d.cellValue(orig, dc))
				}
			}
			if m.Item(i18n.T("gotta.csv.copy_row")).Chosen() {
				var b bytes.Buffer
				w := csv.NewWriter(&b)
				w.Comma = d.delim
				_ = w.Write(d.rows[orig])
				w.Flush()
				p.svc.WriteClipboard(strings.TrimSuffix(b.String(), "\n"))
			}
			if !f.ReadOnly {
				m.Separator()
				if m.Item(i18n.T("gotta.csv.insert_row_above")).Chosen() {
					d.commitEdit(f)
					d.addRow(f, orig)
					p.invalidate()
				}
				if m.Item(i18n.T("gotta.csv.insert_row_below")).Chosen() {
					d.commitEdit(f)
					d.addRow(f, orig+1)
					p.invalidate()
				}
				if m.Item(i18n.T("gotta.csv.duplicate_row")).Chosen() {
					d.commitEdit(f)
					d.duplicateRow(f, orig)
					p.invalidate()
				}
				if m.Item(i18n.T("gotta.csv.del_row")).Chosen() {
					d.commitEdit(f)
					d.deleteRow(f, orig)
					p.invalidate()
				}
			}
		}

		tbl := ui.Table(c, &d.table, cols, len(d.viewIdx), func(viewRow, colIdx int) {
			if viewRow < 0 || viewRow >= len(d.viewIdx) {
				return
			}
			orig := d.viewIdx[viewRow]
			if colIdx == 0 {
				ui.Text(c, strconv.Itoa(orig+1)).Font(p.monoFamily()).
					FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine()
				return
			}
			dc := colIdx - 1
			if !f.ReadOnly && d.editRow == orig && d.editCol == dc {
				inp := ui.TextInput(c, &d.editBuf).Bind(&d.editHnd).FillWidth().Height(22).
					Padding(1, 4).Radius(3).FontSize(p.codeFontSize()).Font(p.monoFamily()).
					Background(theme.InputBg(u)).Border(1, u.Accent).
					OnSubmit(func() {
						d.moveEdit(f, 1, 0)
						p.invalidate()
					})
				inp.HandleInput(func(ev ui.InputEvent) bool {
					if ev.Kind != ui.InputKeyDown {
						return false
					}
					switch ev.Key {
					case ui.KeyEscape:
						d.cancelEdit()
						p.invalidate()
						return true
					case ui.KeyTab:
						if ev.Mods&ui.Shift != 0 {
							d.moveEdit(f, 0, -1)
						} else {
							d.moveEdit(f, 0, 1)
						}
						p.invalidate()
						return true
					}
					return false
				})
				if d.editWantFocus {
					d.editWantFocus = false
					inp.Focus()
				} else if inp.Focused() {
					d.editHadFocus = true
				} else if d.editHadFocus {
					d.commitEdit(f)
					p.invalidate()
				}
				return
			}
			cell := ui.Text(c, d.cellValue(orig, dc)).Font(p.monoFamily()).
				FontSize(p.codeFontSize()).TextColor(u.Text).SingleLine().Ellipsis("…")
			if !f.ReadOnly && cell.DoubleClicked() {
				d.startEdit(viewRow, dc)
				p.invalidate()
			}
		}).Grow(1).FillWidth()
		if tbl.Submitted() && !f.ReadOnly && d.selRow >= 0 && d.selRow < len(d.viewIdx) {
			if dc := d.activeDataCol(); dc >= 0 {
				d.startEdit(d.selRow, dc)
				p.invalidate()
			}
		}
	})
}

// ---------------------------------------------------------------------------
// Streaming read-only CSV table preview for huge (>maxOpenSize) CSV/TSV files
// ---------------------------------------------------------------------------

func parseCSVLine(line string, delim rune) []string {
	if delim == 0 {
		delim = ','
	}
	r := csv.NewReader(strings.NewReader(strings.TrimPrefix(line, "\xef\xbb\xbf")))
	r.Comma = delim
	r.LazyQuotes = true
	r.FieldsPerRecord = -1
	rec, err := r.Read()
	if err != nil {
		return []string{line}
	}
	return rec
}

func (p *Pane) csvLogBody(c *ui.Context, u *ui.Theme, f *File) {
	lv := f.Log
	if lv == nil {
		return
	}
	delim := lv.csvDelim
	if delim == 0 {
		delim = detectCSVDelimiter(f.Name(), strings.Join(lv.lines[:min(len(lv.lines), 2)], "\n"))
		lv.csvDelim = delim
	}
	headers := lv.csvHeader
	if len(headers) == 0 && lv.off == 0 && len(lv.lines) > 0 {
		headers = parseCSVLine(lv.lines[0], delim)
		lv.csvHeader = headers
	}
	// Cache parsed rows for the current sliding window.
	if lv.csvCacheOff != lv.off || lv.csvCacheEnd != lv.end || lv.csvCacheLen != len(lv.lines) {
		startIdx := 0
		if lv.off == 0 && len(lv.lines) > 0 {
			startIdx = 1
		}
		rows := make([][]string, 0, max(len(lv.lines)-startIdx, 0))
		for i := startIdx; i < len(lv.lines); i++ {
			rows = append(rows, parseCSVLine(lv.lines[i], delim))
		}
		lv.csvRows = rows
		lv.csvCacheOff = lv.off
		lv.csvCacheEnd = lv.end
		lv.csvCacheLen = len(lv.lines)
		maxCols := len(headers)
		for _, r := range rows {
			if len(r) > maxCols {
				maxCols = len(r)
			}
		}
		if maxCols == 0 {
			maxCols = 1
		}
		if len(headers) < maxCols {
			padded := make([]string, maxCols)
			copy(padded, headers)
			for i := len(headers); i < maxCols; i++ {
				padded[i] = fmt.Sprintf("Column %d", i+1)
			}
			headers = padded
			lv.csvHeader = headers
		}
		lv.csvCols = make([]ui.TableColumn, 0, maxCols+1)
		lv.csvCols = append(lv.csvCols, ui.TableColumn{
			Title:     "#",
			ID:        "_row",
			Width:     64,
			Align:     ui.End,
			Fixed:     true,
			RowHeader: true,
		})
		widths := estimateColWidths(headers, rows)
		lv.list.Columns = ui.TableLayout{Widths: widths}
		for j, h := range headers {
			if strings.TrimSpace(h) == "" {
				h = fmt.Sprintf("Column %d", j+1)
			}
			lv.csvCols = append(lv.csvCols, ui.TableColumn{
				Title:    h,
				ID:       fmt.Sprintf("c%d", j),
				Width:    132,
				MinWidth: 64,
				MaxWidth: 360,
			})
		}
	}

	first, last := lv.list.Visible()
	lv.ensure(first, last)
	lv.list.Key = func(i int) any {
		idx := i
		if lv.off == 0 {
			idx = i + 1
		}
		if idx >= 0 && idx < len(lv.loffs) {
			return lv.loffs[idx]
		}
		return i
	}
	lv.list.FollowEnd = lv.follow
	if lv.scrollRow >= 0 {
		targetRow := lv.scrollRow
		if lv.off == 0 && targetRow > 0 {
			targetRow--
		}
		if first <= targetRow && targetRow <= last {
			lv.scrollRow = -1
		} else {
			lv.list.ScrollTo(targetRow, lv.scrollTo)
		}
	}

	cols := lv.csvCols
	if len(cols) == 0 {
		return
	}
	ui.Table(c, &lv.list, cols, len(lv.csvRows), func(rowIdx, colIdx int) {
		if rowIdx < 0 || rowIdx >= len(lv.csvRows) {
			return
		}
		if colIdx == 0 {
			num := "·"
			if lv.line0 >= 0 {
				num = strconv.FormatInt(lv.line0+int64(rowIdx)+1, 10)
			}
			ui.Text(c, num).Font(p.monoFamily()).FontSize(fonts.Scale(fonts.SizeBadge)).
				TextColor(u.TextMuted).SingleLine()
			return
		}
		dc := colIdx - 1
		val := ""
		if dc < len(lv.csvRows[rowIdx]) {
			val = lv.csvRows[rowIdx][dc]
		}
		ui.Text(c, val).Font(p.monoFamily()).FontSize(p.codeFontSize()).
			TextColor(u.Text).SingleLine().Ellipsis("…")
	}).Grow(1).FillWidth()
}
