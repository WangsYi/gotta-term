package workspace

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/gitcmd"
	"gotta/internal/theme"
)

func cm(sha string, parents ...string) gitcmd.Commit {
	return gitcmd.Commit{SHA: sha, Short: sha[:1], Subject: "s", Parents: parents}
}

// TestGraphLinear: a straight history is one lane, one edge each.
func TestGraphLinear(t *testing.T) {
	rows := layoutGraph([]gitcmd.Commit{cm("A", "B"), cm("B", "C"), cm("C")})
	if len(rows) != 3 {
		t.Fatal(len(rows))
	}
	for i, r := range rows {
		if r.node != 0 || r.n != 1 {
			t.Fatalf("row %d: %+v", i, r)
		}
	}
	if len(rows[0].to) != 1 || len(rows[2].to) != 0 {
		t.Fatalf("edges %+v %+v", rows[0].to, rows[2].to)
	}
}

// TestGraphMerge: a merge commit's second parent occupies its own
// lane; the graph shows a converging edge.
func TestGraphMerge(t *testing.T) {
	// newest first: M merges F into A's line; F and A are its parents.
	rows := layoutGraph([]gitcmd.Commit{
		cm("M", "A", "F"), cm("F", "G"), cm("A", "G"), cm("G"),
	})
	if rows[0].node != 0 {
		t.Fatalf("merge node %+v", rows[0])
	}
	if len(rows[0].to) != 2 {
		t.Fatalf("merge edges %+v", rows[0].to)
	}
	// F wasn't expected yet → it gets a second column.
	if rows[1].node != 1 || rows[1].n < 2 {
		t.Fatalf("F lane %+v", rows[1])
	}
	// A continues on the first column.
	if rows[2].node != 0 {
		t.Fatalf("A lane %+v", rows[2])
	}
	// both parents funnel into G: last row is a single lane again.
	if rows[3].n != 1 {
		t.Fatalf("converged %+v", rows[3])
	}
}

// TestGraphFork: a commit spawning a second head keeps two lanes.
func TestGraphFork(t *testing.T) {
	rows := layoutGraph([]gitcmd.Commit{
		cm("X", "B"), cm("Y", "B"), cm("B"),
	})
	if rows[0].node != 0 || rows[1].node != 1 {
		t.Fatalf("fork lanes %+v %+v", rows[0], rows[1])
	}
	// both X and Y edge down onto B's column 0.
	if rows[0].to[0] != 0 || rows[1].to[0] != 0 {
		t.Fatalf("converge edges %+v %+v", rows[0].to, rows[1].to)
	}
}

// TestGraphLaneShift: a lane that outlives the column left of it moves
// left at that row — the pass-through records both columns so the strip
// connects the halves instead of leaving the vertical stranded in a
// dead column (the line ended one column off, in the next column's
// colour, from that row down).
func TestGraphLaneShift(t *testing.T) {
	// A→B→R is the walked agent chain ending at root R; S is a second
	// head whose history P… starts below R, the gotta master-over-
	// agent-branches shape.
	rows := layoutGraph([]gitcmd.Commit{
		cm("A", "B"), cm("S", "P"), cm("B", "R"), cm("R"), cm("P", "Q"),
	})
	if rows[1].node != 1 {
		t.Fatalf("S starts the second lane %+v", rows[1])
	}
	// R is the root: its column dies and the surviving lane moves 1→0.
	if rows[3].node != 0 || len(rows[3].to) != 0 {
		t.Fatalf("root row %+v", rows[3])
	}
	want := [][2]int{{1, 0}}
	if len(rows[3].through) != 1 || rows[3].through[0] != want[0] {
		t.Fatalf("the pass-through did not record the shift: %+v", rows[3].through)
	}
	// P lands where the shifted lane actually sits.
	if rows[4].node != 0 || !rows[4].nodeAbove {
		t.Fatalf("P's row %+v", rows[4])
	}
}

func TestGraphStripClampsOutOfRangeNode(t *testing.T) {
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Row(c).Height(laneH).Children(func() {
			graphStrip(c, theme.Dark.UI(), graphRow{n: 2, node: 5, nodeAbove: true, to: []int{0}})
			graphStrip(c, theme.Light.UI(), graphRow{n: 1, node: -1, to: []int{0}})
			graphStrip(c, theme.Light.UI(), graphRow{n: 2, node: 2, nodeAbove: true})
		})
	}, 200, 80)
	tt.Frame()
}
