package herdr

import (
	"encoding/json"
	"errors"
)

// Snapshot is `herdr api snapshot` — one server's whole shape. The
// client renders tabs from it and asks for a new one whenever an event
// says its cache may be stale.
type Snapshot struct {
	Version  string `json:"version"`
	Protocol int    `json:"protocol"`

	FocusedWorkspaceID string `json:"focused_workspace_id"`
	FocusedTabID       string `json:"focused_tab_id"`
	FocusedPaneID      string `json:"focused_pane_id"`

	Workspaces []WorkspaceRecord `json:"workspaces"`
	Tabs       []TabRecord       `json:"tabs"`
	Panes      []PaneRecord      `json:"panes"`
	Layouts    []LayoutRecord    `json:"layouts"`
	Agents     []AgentRecord     `json:"agents"`
}

// WorkspaceRecord is a herdr workspace: a project, holding tabs.
type WorkspaceRecord struct {
	ID          string `json:"workspace_id"`
	Label       string `json:"label"`
	Number      int    `json:"number"`
	ActiveTabID string `json:"active_tab_id"`
	AgentStatus string `json:"agent_status"`
	Focused     bool   `json:"focused"`
	PaneCount   int    `json:"pane_count"`
	TabCount    int    `json:"tab_count"`
}

// TabRecord is a herdr tab inside a workspace.
type TabRecord struct {
	ID          string `json:"tab_id"`
	WorkspaceID string `json:"workspace_id"`
	Label       string `json:"label"`
	Number      int    `json:"number"`
	PaneCount   int    `json:"pane_count"`
	AgentStatus string `json:"agent_status"`
	Focused     bool   `json:"focused"`
}

// Scroll is a pane's position in its output.
type Scroll struct {
	OffsetFromBottom    int `json:"offset_from_bottom"`
	MaxOffsetFromBottom int `json:"max_offset_from_bottom"`
	ViewportRows        int `json:"viewport_rows"`
}

// PaneRecord is a real terminal on the server — the thing a bridge
// attaches to.
type PaneRecord struct {
	ID          string `json:"pane_id"`
	TabID       string `json:"tab_id"`
	WorkspaceID string `json:"workspace_id"`
	TerminalID  string `json:"terminal_id"`
	Title       string `json:"terminal_title"`
	TitlePlain  string `json:"terminal_title_stripped"`
	Cwd         string `json:"cwd"`
	FgCwd       string `json:"foreground_cwd"`
	AgentStatus string `json:"agent_status"`
	Focused     bool   `json:"focused"`
	Revision    int    `json:"revision"`
	Scroll      Scroll `json:"scroll"`
}

// Rect is a pane's cell rectangle inside its tab's area.
type Rect struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

// LayoutPane is one pane's place in a tab's split layout.
type LayoutPane struct {
	PaneID  string `json:"pane_id"`
	Focused bool   `json:"focused"`
	Rect    Rect   `json:"rect"`
}

// LayoutRecord is how a tab's panes are arranged: the client mirrors
// this instead of guessing a split tree.
type LayoutRecord struct {
	TabID         string       `json:"tab_id"`
	WorkspaceID   string       `json:"workspace_id"`
	FocusedPaneID string       `json:"focused_pane_id"`
	Zoomed        bool         `json:"zoomed"`
	Area          Rect         `json:"area"`
	Panes         []LayoutPane `json:"panes"`
}

// AgentRecord is a recognised agent process inside a pane.
type AgentRecord struct {
	Name   string `json:"name"`
	PaneID string `json:"pane_id"`
	State  string `json:"state"`
}

// ParseSnapshot reads the CLI envelope (`{"result":{"snapshot":…}}`)
// or a bare snapshot, whichever it was given.
func ParseSnapshot(b []byte) (*Snapshot, error) {
	if len(b) == 0 {
		return nil, errors.New("herdr: empty snapshot")
	}
	var env struct {
		Result struct {
			Snapshot *Snapshot `json:"snapshot"`
		} `json:"result"`
		Snapshot *Snapshot `json:"snapshot"`
	}
	if err := json.Unmarshal(b, &env); err != nil {
		return nil, err
	}
	s := env.Result.Snapshot
	if s == nil {
		s = env.Snapshot
	}
	if s == nil {
		// No envelope: the socket API answers with the snapshot
		// itself. It must still look like one, or a stray JSON object
		// would parse as an empty server.
		var direct Snapshot
		if err := json.Unmarshal(b, &direct); err != nil {
			return nil, err
		}
		if direct.Protocol == 0 && len(direct.Workspaces) == 0 && len(direct.Tabs) == 0 && len(direct.Panes) == 0 {
			return nil, errors.New("herdr: snapshot has no session data")
		}
		return &direct, nil
	}
	return s, nil
}

// Empty reports a server with nothing in it: no workspace means no
// pane to attach to, which reads as a broken client unless the client
// says so.
func (s *Snapshot) Empty() bool { return len(s.Workspaces) == 0 }

// Workspace finds one by id.
func (s *Snapshot) Workspace(id string) *WorkspaceRecord {
	for i := range s.Workspaces {
		if s.Workspaces[i].ID == id {
			return &s.Workspaces[i]
		}
	}
	return nil
}

// TabsOf lists a workspace's tabs in the server's order.
func (s *Snapshot) TabsOf(wsID string) []TabRecord {
	out := make([]TabRecord, 0, 2)
	for _, t := range s.Tabs {
		if t.WorkspaceID == wsID {
			out = append(out, t)
		}
	}
	return out
}

// PanesOf lists a tab's panes in the server's order.
func (s *Snapshot) PanesOf(tabID string) []PaneRecord {
	out := make([]PaneRecord, 0, 2)
	for _, p := range s.Panes {
		if p.TabID == tabID {
			out = append(out, p)
		}
	}
	return out
}

// Pane finds one by id.
func (s *Snapshot) Pane(id string) *PaneRecord {
	for i := range s.Panes {
		if s.Panes[i].ID == id {
			return &s.Panes[i]
		}
	}
	return nil
}

// LayoutOf is a tab's arrangement, nil when the server sent none.
func (s *Snapshot) LayoutOf(tabID string) *LayoutRecord {
	for i := range s.Layouts {
		if s.Layouts[i].TabID == tabID {
			return &s.Layouts[i]
		}
	}
	return nil
}
