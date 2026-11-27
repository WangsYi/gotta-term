package herdr

import "testing"

// snapshotJSON is a real `herdr api snapshot` from 0.9.5: one
// workspace, one tab, one full-size pane.
const snapshotJSON = `{"id":"cli:api:snapshot","result":{"snapshot":{"agents":[],"focused_pane_id":"w1:p1","focused_tab_id":"w1:t1","focused_workspace_id":"w1","layouts":[{"area":{"height":40,"width":120,"x":0,"y":0},"focused_pane_id":"w1:p1","panes":[{"focused":true,"pane_id":"w1:p1","rect":{"height":40,"width":120,"x":0,"y":0}}],"splits":[],"tab_id":"w1:t1","workspace_id":"w1","zoomed":false}],"panes":[{"agent_status":"unknown","cwd":"/home/dev","focused":true,"foreground_cwd":"/home/dev","pane_id":"w1:p1","revision":1,"scroll":{"max_offset_from_bottom":0,"offset_from_bottom":0,"viewport_rows":40},"tab_id":"w1:t1","terminal_id":"term_65f577272dcd71","terminal_title":"dev@dev-ubuntu: ~","terminal_title_stripped":"dev@dev-ubuntu: ~","workspace_id":"w1"}],"protocol":22,"tabs":[{"agent_status":"unknown","focused":true,"label":"1","number":1,"pane_count":1,"tab_id":"w1:t1","workspace_id":"w1"}],"version":"0.9.5","workspaces":[{"active_tab_id":"w1:t1","agent_status":"unknown","focused":true,"label":"demo","number":1,"pane_count":1,"tab_count":1,"workspace_id":"w1"}]},"type":"session_snapshot"}}`

func TestParseSnapshotFromCLI(t *testing.T) {
	s, err := ParseSnapshot([]byte(snapshotJSON))
	if err != nil {
		t.Fatal(err)
	}
	if s.Version != "0.9.5" || s.Protocol != 22 {
		t.Fatalf("version %q protocol %d", s.Version, s.Protocol)
	}
	if s.FocusedWorkspaceID != "w1" || s.FocusedTabID != "w1:t1" || s.FocusedPaneID != "w1:p1" {
		t.Fatalf("focused = %q/%q/%q", s.FocusedWorkspaceID, s.FocusedTabID, s.FocusedPaneID)
	}
	ws := s.Workspace("w1")
	if ws == nil {
		t.Fatal("workspace w1 missing")
	}
	if ws.Label != "demo" || ws.ActiveTabID != "w1:t1" || ws.TabCount != 1 || ws.PaneCount != 1 {
		t.Fatalf("workspace = %+v", *ws)
	}

	tabs := s.TabsOf("w1")
	if len(tabs) != 1 || tabs[0].ID != "w1:t1" || tabs[0].Label != "1" || !tabs[0].Focused {
		t.Fatalf("tabs = %+v", tabs)
	}

	panes := s.PanesOf("w1:t1")
	if len(panes) != 1 {
		t.Fatalf("panes = %+v", panes)
	}
	p := panes[0]
	if p.ID != "w1:p1" || p.TerminalID != "term_65f577272dcd71" {
		t.Fatalf("pane = %+v", p)
	}
	if p.Title != "dev@dev-ubuntu: ~" || p.Cwd != "/home/dev" {
		t.Fatalf("title/cwd = %q %q", p.Title, p.Cwd)
	}
	if p.Scroll.ViewportRows != 40 {
		t.Fatalf("scroll = %+v", p.Scroll)
	}

	lay := s.LayoutOf("w1:t1")
	if lay == nil {
		t.Fatal("layout missing")
	}
	if lay.Area != (Rect{X: 0, Y: 0, Width: 120, Height: 40}) {
		t.Fatalf("area = %+v", lay.Area)
	}
	if len(lay.Panes) != 1 || lay.Panes[0].Rect != lay.Area || lay.Panes[0].PaneID != "w1:p1" {
		t.Fatalf("layout panes = %+v", lay.Panes)
	}
	if s.Empty() {
		t.Fatal("a snapshot with a workspace is not empty")
	}
}

// A server with no sessions answers with empty arrays, not an error:
// the client must tell "nothing there" apart from "protocol broken".
func TestParseSnapshotEmptyServer(t *testing.T) {
	const empty = `{"id":"cli:api:snapshot","result":{"snapshot":{"agents":[],"layouts":[],"panes":[],"protocol":22,"tabs":[],"version":"0.9.5","workspaces":[]},"type":"session_snapshot"}}`
	s, err := ParseSnapshot([]byte(empty))
	if err != nil {
		t.Fatal(err)
	}
	if !s.Empty() {
		t.Fatalf("workspaces = %+v", s.Workspaces)
	}
	if s.FocusedPaneID != "" {
		t.Fatalf("focused pane %q on an empty server", s.FocusedPaneID)
	}
}

// A bare snapshot (no CLI envelope) parses too: the socket API answers
// with the snapshot itself.
func TestParseSnapshotWithoutEnvelope(t *testing.T) {
	s, err := ParseSnapshot([]byte(`{"protocol":22,"workspaces":[{"workspace_id":"w9","label":"bare"}]}`))
	if err != nil || s.Protocol != 22 || len(s.Workspaces) != 1 || s.Workspaces[0].Label != "bare" {
		t.Fatalf("got %+v err=%v", s, err)
	}
}

func TestParseSnapshotRejectsJunk(t *testing.T) {
	if _, err := ParseSnapshot(nil); err == nil {
		t.Fatal("empty input accepted")
	}
	if _, err := ParseSnapshot([]byte(`{"id":"x"}`)); err == nil {
		t.Fatal("envelope without a snapshot accepted")
	}
}
