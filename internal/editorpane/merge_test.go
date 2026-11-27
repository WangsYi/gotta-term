package editorpane

import (
	"strings"
	"testing"
)

const conflictFile = `line1
line2
<<<<<<< HEAD
ours a
ours b
=======
theirs a
>>>>>>> feature
tail
`

func TestParseConflicts(t *testing.T) {
	d := parseConflicts(conflictFile)
	if len(d.segs) != 3 {
		t.Fatalf("segs %d", len(d.segs))
	}
	seg := d.segs[1]
	if !seg.conflict || seg.ours != "ours a\nours b\n" || seg.theirs != "theirs a\n" {
		t.Fatalf("conflict %+v", seg)
	}
	if seg.oursLbl != "HEAD" || seg.theirsLbl != "feature" {
		t.Fatalf("labels %q %q", seg.oursLbl, seg.theirsLbl)
	}
	done, total := d.progress()
	if done != 0 || total != 1 {
		t.Fatalf("progress %d/%d", done, total)
	}
	// pick theirs, assemble, markers gone
	d.segs[1].choice = chTheirs
	got := d.result()
	if !strings.Contains(got, "theirs a") || strings.Contains(got, "ours a") || strings.Contains(got, "<<<<") {
		t.Fatalf("result %q", got)
	}
}

func TestParseConflictsBase(t *testing.T) {
	text := "a\n<<<<<<< ours\no\n||||||| base\nb\n=======\nt\n>>>>>>> theirs\nz\n"
	d := parseConflicts(text)
	if len(d.segs) != 3 || d.segs[1].base != "b\n" {
		t.Fatalf("base parse %+v", d.segs)
	}
	// undecided saves back the original marker block
	d2 := parseConflicts(text)
	if d2.result() != text {
		t.Fatalf("roundtrip drift:\n%s", d2.result())
	}
}

func TestMergeResultBoth(t *testing.T) {
	d := parseConflicts(conflictFile)
	d.segs[1].choice = chBoth
	got := d.result()
	if !strings.Contains(got, "ours b\ntheirs a") {
		t.Fatalf("both %q", got)
	}
}
