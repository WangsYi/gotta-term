package agentproto

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Whitelisted Generative UI widget node types.
const (
	WidgetCard          = "card"
	WidgetMetricRow     = "metric_row"
	WidgetKVGrid        = "kv_grid"
	WidgetTable         = "table"
	WidgetChecklist     = "checklist"
	WidgetForm          = "form"
	WidgetProgressSteps = "progress_steps"
	WidgetActionBar     = "action_bar"
)

var allowedWidgetTypes = map[string]bool{
	WidgetCard:          true,
	WidgetMetricRow:     true,
	WidgetKVGrid:        true,
	WidgetTable:         true,
	WidgetChecklist:     true,
	WidgetForm:          true,
	WidgetProgressSteps: true,
	WidgetActionBar:     true,
}

// WidgetSpec is a declarative, whitelisted Generative UI card rendered by
// MyGo native widgets inside AgentSessionPane.
type WidgetSpec struct {
	ID          string         `json:"id"`
	Title       string         `json:"title,omitempty"`
	Subtitle    string         `json:"subtitle,omitempty"`
	Tone        string         `json:"tone,omitempty"` // "info" | "success" | "warn" | "error"
	Collapsible bool           `json:"collapsible,omitempty"`
	Status      string         `json:"status,omitempty"` // "active" | "submitted" | "dismissed"
	Blocking    bool           `json:"blocking,omitempty"`
	Nodes       []WidgetNode   `json:"nodes,omitempty"`
	Result      map[string]any `json:"result,omitempty"`
}

// WidgetNode is one typed node inside a WidgetSpec tree.
type WidgetNode struct {
	ID          string              `json:"id,omitempty"`
	Type        string              `json:"type"`
	Title       string              `json:"title,omitempty"`
	Subtitle    string              `json:"subtitle,omitempty"`
	Tone        string              `json:"tone,omitempty"`
	Bind        string              `json:"bind,omitempty"` // optional JSON Pointer into SharedState
	Metrics     []WidgetMetric      `json:"metrics,omitempty"`
	Items       []WidgetKV          `json:"items,omitempty"`
	Columns     []WidgetColumn      `json:"columns,omitempty"`
	Rows        []map[string]string `json:"rows,omitempty"`
	CheckItems  []WidgetCheckItem   `json:"check_items,omitempty"`
	Fields      []WidgetField       `json:"fields,omitempty"`
	SubmitLabel string              `json:"submit_label,omitempty"`
	CancelLabel string              `json:"cancel_label,omitempty"`
	Steps       []WidgetStep        `json:"steps,omitempty"`
	Actions     []WidgetAction      `json:"actions,omitempty"`
	Children    []WidgetNode        `json:"children,omitempty"`
}

// WidgetMetric displays one KPI metric tile inside a metric_row node.
type WidgetMetric struct {
	Label string `json:"label"`
	Value string `json:"value"`
	Delta string `json:"delta,omitempty"`
	Tone  string `json:"tone,omitempty"` // "info" | "success" | "warn" | "error"
}

// WidgetKV is one label/value entry inside a kv_grid node.
type WidgetKV struct {
	Label string `json:"label"`
	Value string `json:"value"`
	Copy  bool   `json:"copy,omitempty"`
}

// WidgetColumn defines one column header inside a table node.
type WidgetColumn struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Kind  string `json:"kind,omitempty"` // "" | "badge" | "file" | "mono"
}

// WidgetCheckItem represents one checkable item inside a checklist node.
type WidgetCheckItem struct {
	ID      string `json:"id,omitempty"`
	Label   string `json:"label"`
	Checked bool   `json:"checked"`
}

// WidgetField describes one input control inside a form node.
type WidgetField struct {
	Name        string   `json:"name"`
	Label       string   `json:"label"`
	Kind        string   `json:"kind,omitempty"` // "text" | "textarea" | "select" | "radio" | "checkbox"
	Placeholder string   `json:"placeholder,omitempty"`
	Default     string   `json:"default,omitempty"`
	Options     []string `json:"options,omitempty"`
	Required    bool     `json:"required,omitempty"`
}

// WidgetStep represents one step inside a progress_steps node or ActivityCard.
type WidgetStep struct {
	Title  string `json:"title"`
	Status string `json:"status"` // "pending" | "running" | "done" | "failed"
	Detail string `json:"detail,omitempty"`
}

// WidgetAction represents one button inside an action_bar node.
type WidgetAction struct {
	ID         string `json:"id"`
	Label      string `json:"label"`
	Style      string `json:"style,omitempty"`       // "primary" | "secondary" | "danger"
	HostAction string `json:"host_action,omitempty"` // "" | "open_file" | "run_command" | "copy"
	Target     string `json:"target,omitempty"`
}

// ActivityCard represents an updatable inline step, progress, review, hook,
// side-question (BTW), or subagent card.
type ActivityCard struct {
	ID        string       `json:"id"`
	Kind      string       `json:"kind,omitempty"`   // "step"|"subagent"|"progress"|"btw"|"review"|"hook"
	Title     string       `json:"title"`
	Status    string       `json:"status,omitempty"` // "running"|"done"|"error"
	Detail    string       `json:"detail,omitempty"`
	Role      string       `json:"role,omitempty"`
	Model     string       `json:"model,omitempty"`
	Effort    string       `json:"effort,omitempty"`
	Prompt    string       `json:"prompt,omitempty"`
	Output    string       `json:"output,omitempty"`
	ThreadIDs []string     `json:"thread_ids,omitempty"`
	Dismissed bool         `json:"dismissed,omitempty"`
	Steps     []WidgetStep `json:"steps,omitempty"`
	StartedAt time.Time    `json:"started_at,omitempty"`
	UpdatedAt time.Time    `json:"updated_at,omitempty"`
}

// JSONPatchOp is one RFC 6902 patch operation used for AG-UI SharedState sync.
type JSONPatchOp struct {
	Op    string `json:"op"` // "add" | "replace" | "remove"
	Path  string `json:"path"`
	Value any    `json:"value,omitempty"`
}

// StateChange records one applied change to SharedState for diff display.
type StateChange struct {
	Path     string `json:"path"`
	Op       string `json:"op"` // "add" | "replace" | "remove"
	OldValue any    `json:"old_value,omitempty"`
	NewValue any    `json:"new_value,omitempty"`
}

// NormalizeWidgetSpec validates node types against the native whitelist, fills
// deterministic fallback IDs, defaults Status to "active", and deep-clones data.
func NormalizeWidgetSpec(spec WidgetSpec) WidgetSpec {
	out := spec
	out.ID = strings.TrimSpace(out.ID)
	if out.ID == "" {
		out.ID = "widget"
	}
	out.Title = strings.TrimSpace(out.Title)
	out.Subtitle = strings.TrimSpace(out.Subtitle)
	out.Tone = normalizeWidgetTone(out.Tone)
	switch strings.ToLower(strings.TrimSpace(out.Status)) {
	case "submitted", "dismissed":
		out.Status = strings.ToLower(strings.TrimSpace(out.Status))
	default:
		out.Status = "active"
	}
	out.Nodes = normalizeWidgetNodes(out.ID, out.Nodes)
	if spec.Result != nil {
		out.Result = DeepCloneJSONMap(spec.Result)
	}
	return out
}

func normalizeWidgetTone(t string) string {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "success", "warn", "warning", "error", "danger":
		if strings.EqualFold(t, "warning") {
			return "warn"
		}
		if strings.EqualFold(t, "danger") {
			return "error"
		}
		return strings.ToLower(strings.TrimSpace(t))
	default:
		return "info"
	}
}

func normalizeWidgetNodes(prefix string, nodes []WidgetNode) []WidgetNode {
	if len(nodes) == 0 {
		return nil
	}
	out := make([]WidgetNode, 0, len(nodes))
	for i, n := range nodes {
		typ := strings.ToLower(strings.TrimSpace(n.Type))
		if !allowedWidgetTypes[typ] {
			continue
		}
		cp := n
		cp.Type = typ
		if strings.TrimSpace(cp.ID) == "" {
			cp.ID = fmt.Sprintf("%s-n%d", prefix, i)
		}
		if n.Tone != "" {
			cp.Tone = normalizeWidgetTone(n.Tone)
		}
		if len(n.Metrics) > 0 {
			cp.Metrics = make([]WidgetMetric, len(n.Metrics))
			for j, m := range n.Metrics {
				if m.Tone != "" {
					m.Tone = normalizeWidgetTone(m.Tone)
				}
				cp.Metrics[j] = m
			}
		}
		if len(n.Items) > 0 {
			cp.Items = append([]WidgetKV(nil), n.Items...)
		}
		if len(n.Columns) > 0 {
			cp.Columns = append([]WidgetColumn(nil), n.Columns...)
		}
		if len(n.Rows) > 0 {
			cp.Rows = make([]map[string]string, len(n.Rows))
			for j, r := range n.Rows {
				rm := make(map[string]string, len(r))
				for k, v := range r {
					rm[k] = v
				}
				cp.Rows[j] = rm
			}
		}
		if len(n.CheckItems) > 0 {
			cp.CheckItems = make([]WidgetCheckItem, len(n.CheckItems))
			for j, ci := range n.CheckItems {
				if strings.TrimSpace(ci.ID) == "" {
					ci.ID = fmt.Sprintf("c%d", j)
				}
				cp.CheckItems[j] = ci
			}
		}
		if len(n.Fields) > 0 {
			cp.Fields = make([]WidgetField, len(n.Fields))
			for j, f := range n.Fields {
				fk := strings.ToLower(strings.TrimSpace(f.Kind))
				switch fk {
				case "textarea", "select", "radio", "checkbox":
					f.Kind = fk
				default:
					f.Kind = "text"
				}
				if strings.TrimSpace(f.Name) == "" {
					f.Name = fmt.Sprintf("field_%d", j)
				}
				if strings.TrimSpace(f.Label) == "" {
					f.Label = f.Name
				}
				if len(f.Options) > 0 {
					f.Options = append([]string(nil), f.Options...)
				}
				cp.Fields[j] = f
			}
		}
		if len(n.Steps) > 0 {
			cp.Steps = append([]WidgetStep(nil), n.Steps...)
		}
		if len(n.Actions) > 0 {
			cp.Actions = append([]WidgetAction(nil), n.Actions...)
		}
		if len(n.Children) > 0 {
			cp.Children = normalizeWidgetNodes(cp.ID, n.Children)
		}
		out = append(out, cp)
	}
	return out
}

func cloneWidgetSpec(w *WidgetSpec) *WidgetSpec {
	if w == nil {
		return nil
	}
	cp := NormalizeWidgetSpec(*w)
	return &cp
}

func cloneActivityCard(a *ActivityCard) *ActivityCard {
	if a == nil {
		return nil
	}
	cp := *a
	if len(a.Steps) > 0 {
		cp.Steps = append([]WidgetStep(nil), a.Steps...)
	}
	if len(a.ThreadIDs) > 0 {
		cp.ThreadIDs = append([]string(nil), a.ThreadIDs...)
	}
	return &cp
}

// DeepCloneJSONMap returns a deep copy of a JSON-compatible map.
func DeepCloneJSONMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = deepCloneJSONValue(v)
	}
	return out
}

func deepCloneJSONValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		return DeepCloneJSONMap(t)
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = deepCloneJSONValue(item)
		}
		return out
	case []map[string]any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = DeepCloneJSONMap(item)
		}
		return out
	default:
		return v
	}
}

func decodePointerSegment(seg string) string {
	seg = strings.ReplaceAll(seg, "~1", "/")
	seg = strings.ReplaceAll(seg, "~0", "~")
	return seg
}

// EscapeJSONPointer encodes one RFC 6901 pointer segment.
func EscapeJSONPointer(seg string) string {
	seg = strings.ReplaceAll(seg, "~", "~0")
	seg = strings.ReplaceAll(seg, "/", "~1")
	return seg
}

func splitJSONPointer(ptr string) ([]string, error) {
	ptr = strings.TrimSpace(ptr)
	if ptr == "" {
		return nil, nil
	}
	if !strings.HasPrefix(ptr, "/") {
		return nil, fmt.Errorf("invalid JSON pointer %q: must start with '/'", ptr)
	}
	raw := strings.Split(ptr[1:], "/")
	out := make([]string, len(raw))
	for i, s := range raw {
		out[i] = decodePointerSegment(s)
	}
	return out, nil
}

// JSONPointerGet reads a value at an RFC 6901 pointer from doc.
func JSONPointerGet(doc map[string]any, ptr string) (any, bool) {
	if doc == nil {
		return nil, false
	}
	segs, err := splitJSONPointer(ptr)
	if err != nil {
		return nil, false
	}
	var cur any = doc
	for _, seg := range segs {
		switch node := cur.(type) {
		case map[string]any:
			next, ok := node[seg]
			if !ok {
				return nil, false
			}
			cur = next
		case []any:
			idx, err := strconv.Atoi(seg)
			if err != nil || idx < 0 || idx >= len(node) {
				return nil, false
			}
			cur = node[idx]
		default:
			return nil, false
		}
	}
	return cur, true
}

// ApplyJSONPatch applies a slice of RFC 6902 add/replace/remove operations to a
// deep clone of doc, returning the updated document and recorded StateChanges.
func ApplyJSONPatch(doc map[string]any, ops []JSONPatchOp) (map[string]any, []StateChange, error) {
	next := DeepCloneJSONMap(doc)
	if next == nil {
		next = map[string]any{}
	}
	changes := make([]StateChange, 0, len(ops))

	for _, op := range ops {
		kind := strings.ToLower(strings.TrimSpace(op.Op))
		if kind == "" {
			kind = "replace"
		}
		segs, err := splitJSONPointer(op.Path)
		if err != nil {
			return nil, nil, err
		}
		if len(segs) == 0 {
			if kind == "remove" {
				next = map[string]any{}
				changes = append(changes, StateChange{Path: "/", Op: "remove", OldValue: doc})
				continue
			}
			if m, ok := op.Value.(map[string]any); ok {
				changes = append(changes, StateChange{Path: "/", Op: kind, OldValue: next, NewValue: DeepCloneJSONMap(m)})
				next = DeepCloneJSONMap(m)
				continue
			}
			return nil, nil, fmt.Errorf("root patch op %q requires an object value", kind)
		}

		// Navigate parent container, creating intermediate objects for add/replace.
		var cur any = next
		for i := 0; i < len(segs)-1; i++ {
			seg := segs[i]
			switch node := cur.(type) {
			case map[string]any:
				child, exists := node[seg]
				if !exists || child == nil {
					if kind == "remove" {
						cur = nil
						break
					}
					nm := map[string]any{}
					node[seg] = nm
					child = nm
				}
				cur = child
			case []any:
				idx, err := strconv.Atoi(seg)
				if err != nil || idx < 0 || idx >= len(node) {
					return nil, nil, fmt.Errorf("patch path %q: invalid array index %q", op.Path, seg)
				}
				cur = node[idx]
			default:
				return nil, nil, fmt.Errorf("patch path %q: parent segment %q is not a container", op.Path, seg)
			}
			if cur == nil && kind == "remove" {
				break
			}
		}
		if cur == nil && kind == "remove" {
			continue
		}

		leaf := segs[len(segs)-1]
		newVal := deepCloneJSONValue(op.Value)
		switch parent := cur.(type) {
		case map[string]any:
			oldVal, existed := parent[leaf]
			switch kind {
			case "add", "replace":
				parent[leaf] = newVal
				recOp := kind
				if kind == "replace" && !existed {
					recOp = "add"
				}
				changes = append(changes, StateChange{
					Path:     op.Path,
					Op:       recOp,
					OldValue: deepCloneJSONValue(oldVal),
					NewValue: deepCloneJSONValue(newVal),
				})
			case "remove":
				if existed {
					delete(parent, leaf)
					changes = append(changes, StateChange{
						Path:     op.Path,
						Op:       "remove",
						OldValue: deepCloneJSONValue(oldVal),
					})
				}
			default:
				return nil, nil, fmt.Errorf("unsupported JSON patch op %q", op.Op)
			}
		case []any:
			// Rebuild parent slice reference via helper by assigning back.
			updated, chg, err := applyArrayPatch(parent, leaf, kind, op.Path, newVal)
			if err != nil {
				return nil, nil, err
			}
			if err := assignJSONPointer(next, segs[:len(segs)-1], updated); err != nil {
				return nil, nil, err
			}
			if chg != nil {
				changes = append(changes, *chg)
			}
		default:
			return nil, nil, fmt.Errorf("patch path %q: target parent is not a map or array", op.Path)
		}
	}
	return next, changes, nil
}

func applyArrayPatch(arr []any, leaf, op, path string, val any) ([]any, *StateChange, error) {
	if leaf == "-" {
		if op != "add" {
			return nil, nil, fmt.Errorf("patch path %q: '-' only valid for add", path)
		}
		out := append(arr, val)
		return out, &StateChange{Path: path, Op: "add", NewValue: deepCloneJSONValue(val)}, nil
	}
	idx, err := strconv.Atoi(leaf)
	if err != nil || idx < 0 {
		return nil, nil, fmt.Errorf("patch path %q: invalid array index %q", path, leaf)
	}
	switch op {
	case "add":
		if idx > len(arr) {
			return nil, nil, fmt.Errorf("patch path %q: index %d out of range", path, idx)
		}
		out := make([]any, 0, len(arr)+1)
		out = append(out, arr[:idx]...)
		out = append(out, val)
		out = append(out, arr[idx:]...)
		return out, &StateChange{Path: path, Op: "add", NewValue: deepCloneJSONValue(val)}, nil
	case "replace":
		if idx >= len(arr) {
			return nil, nil, fmt.Errorf("patch path %q: index %d out of range", path, idx)
		}
		oldVal := arr[idx]
		out := append([]any(nil), arr...)
		out[idx] = val
		return out, &StateChange{Path: path, Op: "replace", OldValue: deepCloneJSONValue(oldVal), NewValue: deepCloneJSONValue(val)}, nil
	case "remove":
		if idx >= len(arr) {
			return arr, nil, nil
		}
		oldVal := arr[idx]
		out := make([]any, 0, len(arr)-1)
		out = append(out, arr[:idx]...)
		out = append(out, arr[idx+1:]...)
		return out, &StateChange{Path: path, Op: "remove", OldValue: deepCloneJSONValue(oldVal)}, nil
	default:
		return nil, nil, fmt.Errorf("unsupported JSON patch op %q", op)
	}
}

func assignJSONPointer(root map[string]any, segs []string, val any) error {
	if len(segs) == 0 {
		return fmt.Errorf("cannot assign array directly to root object")
	}
	var cur any = root
	for i := 0; i < len(segs)-1; i++ {
		seg := segs[i]
		switch node := cur.(type) {
		case map[string]any:
			cur = node[seg]
		case []any:
			idx, err := strconv.Atoi(seg)
			if err != nil || idx < 0 || idx >= len(node) {
				return fmt.Errorf("invalid intermediate index %q", seg)
			}
			cur = node[idx]
		default:
			return fmt.Errorf("invalid parent container at %q", seg)
		}
	}
	last := segs[len(segs)-1]
	switch node := cur.(type) {
	case map[string]any:
		node[last] = val
		return nil
	case []any:
		idx, err := strconv.Atoi(last)
		if err != nil || idx < 0 || idx >= len(node) {
			return fmt.Errorf("invalid target index %q", last)
		}
		node[idx] = val
		return nil
	default:
		return fmt.Errorf("invalid target parent at %q", last)
	}
}

// FormatStatePatchContext formats pending client-side JSON Patch ops into a
// concise block prepended to the user's next turn so the agent sees edits cleanly.
func FormatStatePatchContext(ops []JSONPatchOp, state map[string]any) string {
	if len(ops) == 0 {
		return ""
	}
	sorted := make([]JSONPatchOp, len(ops))
	copy(sorted, ops)
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].Path < sorted[j].Path
	})
	pb, _ := json.MarshalIndent(sorted, "", "  ")
	var b strings.Builder
	b.WriteString("<shared-state-update>\n")
	b.WriteString("The user updated the shared UI state (RFC 6902 patch):\n")
	b.Write(pb)
	if len(state) > 0 {
		if sb, err := json.Marshal(state); err == nil && len(sb) <= 2000 {
			b.WriteString("\nCurrent state: ")
			b.Write(sb)
		}
	}
	b.WriteString("\n</shared-state-update>")
	return b.String()
}
