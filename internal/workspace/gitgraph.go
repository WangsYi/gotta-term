package workspace

import (
	"github.com/egoist/mygo/ui"

	"gotta/internal/gitcmd"
)

// Commit lanes for the log's graph strip, à la `git log --graph`: each
// commit owns a column; parents continue into the node's column (a
// straight line) or converge into an existing lane (merge) or spawn
// fresh lanes to the right (a split's extra parents).
type graphRow struct {
	n         int      // columns the strip occupies
	node      int      // the commit's column
	nodeAbove bool     // a lane enters the node's column (upper half-line)
	through   [][2]int // pass-through lanes {entering column, continuing column}; a lane the row's compaction moved draws its two halves in different columns
	to        []int    // columns the node's edges leave downward on
}

// layoutGraph walks the (already git-ordered) commits top-down keeping
// one "expected sha" per lane; a commit must land on the lane
// expecting it. Runs O(n·lanes) — trivial at 400 rows.
func layoutGraph(commits []gitcmd.Commit) []graphRow {
	var lanes []string // expected sha per column; "" = free
	rows := make([]graphRow, len(commits))
	free := func() int {
		for i, l := range lanes {
			if l == "" {
				return i
			}
		}
		return len(lanes)
	}
	index := func(sha string) int {
		for i, l := range lanes {
			if l == sha {
				return i
			}
		}
		return -1
	}
	for i, cm := range commits {
		col := index(cm.SHA)
		if col < 0 {
			col = free()
			if col == len(lanes) {
				lanes = append(lanes, "")
			}
		}
		nodeAbove := lanes[col] != ""
		entering := make([]bool, len(lanes))
		for j, l := range lanes {
			entering[j] = l != ""
		}
		lanes[col] = "" // the node consumes its lane
		var toPre []int
		for k, p := range cm.Parents {
			pc := index(p)
			switch {
			case pc >= 0:
				toPre = append(toPre, pc) // converges onto an existing lane
			case k == 0:
				lanes[col] = p
				toPre = append(toPre, col)
			default:
				f := free()
				if f == len(lanes) {
					lanes = append(lanes, p)
				} else {
					lanes[f] = p
				}
				toPre = append(toPre, f)
			}
		}
		// Compact dead lanes leftward; edge targets and pass-through
		// lanes re-map to the post-compaction columns, so both the
		// diagonals and the verticals meet the lanes where they next
		// row actually sits.
		mapping := map[int]int{}
		nn := 0
		for j, l := range lanes {
			if l != "" {
				lanes[nn] = l
				mapping[j] = nn
				nn++
			}
		}
		lanes = lanes[:nn]
		var through [][2]int
		for j, alive := range entering {
			if alive && j != col {
				through = append(through, [2]int{j, mapping[j]})
			}
		}
		seen := map[int]bool{}
		var to []int
		for _, t := range toPre {
			if !seen[t] {
				seen[t] = true
				to = append(to, mapping[t])
			}
		}
		n := nn
		if len(entering) > n {
			n = len(entering)
		}
		rows[i] = graphRow{n: max(n, 1), node: col, nodeAbove: nodeAbove, through: through, to: to}
	}
	return rows
}

var graphCols = []ui.Color{
	ui.Hex("#61afef"), ui.Hex("#98c379"), ui.Hex("#e5c07b"),
	ui.Hex("#c678dd"), ui.Hex("#56b6c2"), ui.Hex("#d19a66"),
}

func laneCol(j int) ui.Color { return graphCols[j%len(graphCols)] }

const (
	laneW = float32(9)
	laneH = float32(34) // the collapsed commit row's height: the node rides at its middle
)

// graphStrip paints one row's slice of the lane graph: pass-through
// lanes as verticals (a lane a compaction moved rides its old column
// into the row and leaves in its new one), the node as a dot on the
// collapsed row's middle, edges to parent lanes as diagonals. The box
// fills the row as laid out, so expanded rows carry the lanes through
// their whole height.
func graphStrip(c *ui.Context, gr graphRow) ui.Element {
	w := laneW * float32(gr.n)
	if w < laneW {
		w = laneW
	}
	return ui.Box(c).Width(w).Draw(func(p *ui.Painter, r ui.Rect) {
		mid := r.Y + laneH/2
		bottom := r.Y + r.H
		x := func(j int) float32 { return r.X + float32(j)*laneW + laneW/2 }
		for _, t := range gr.through {
			col := laneCol(t[1])
			if t[0] == t[1] {
				p.Line(x(t[0]), r.Y, x(t[0]), bottom, 1.2, col)
			} else {
				p.Line(x(t[0]), r.Y, x(t[0]), mid, 1.2, col)
				p.Line(x(t[0]), mid, x(t[1]), mid, 1.2, col)
				p.Line(x(t[1]), mid, x(t[1]), bottom, 1.2, col)
			}
		}
		if gr.nodeAbove {
			p.Line(x(gr.node), r.Y, x(gr.node), mid, 1.4, laneCol(gr.node))
		}
		for _, t := range gr.to {
			p.Line(x(gr.node), mid, x(t), bottom, 1.4, laneCol(t))
		}
		if gr.node > gr.n {
			gr.node = gr.n
		}
		p.Fill(ui.Rect{X: x(gr.node) - 3.5, Y: mid - 3.5, W: 7, H: 7}, laneCol(gr.node), 3.5)
	})
}
