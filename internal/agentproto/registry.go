package agentproto

import (
	"slices"
	"strings"
	"sync"
)

// PermissionStyle describes how an agent exposes tool approval / YOLO control
// in Gotta's UI and slash commands.
type PermissionStyle string

const (
	// PermissionNone hides approval/YOLO toggles and rejects /yolo (e.g. Pi RPC).
	PermissionNone PermissionStyle = "none"
	// PermissionToggle shows an independent Ask / YOLO lock pill alongside any modes (e.g. ACP).
	PermissionToggle PermissionStyle = "toggle"
	// PermissionUnifiedMode unifies permission levels inside AvailableModes with a lock icon (e.g. Codex, Claude).
	PermissionUnifiedMode PermissionStyle = "unified_mode"
)

// Capabilities declares the protocol-independent feature set supported by a
// structured agent driver or snapshot.
type Capabilities struct {
	Permission          PermissionStyle `json:"permission,omitempty"`
	Models              bool            `json:"models,omitempty"`
	Thinking            bool            `json:"thinking,omitempty"`
	Modes               bool            `json:"modes,omitempty"`
	FastMode            bool            `json:"fast_mode,omitempty"`
	MultimodalImage     bool            `json:"multimodal_image,omitempty"`
	Compact             bool            `json:"compact,omitempty"`
	Clear               bool            `json:"clear,omitempty"`
	ListSessions        bool            `json:"list_sessions,omitempty"`
	Resume              bool            `json:"resume,omitempty"`
	ModelsTrackThinking bool            `json:"models_track_thinking,omitempty"`
	Steer               bool            `json:"steer,omitempty"`
	SharedState         bool            `json:"shared_state,omitempty"`
	GenerativeUI        bool            `json:"generative_ui,omitempty"`
	FrontendTools       bool            `json:"frontend_tools,omitempty"`
	Subagents           bool            `json:"subagents,omitempty"`
	SubagentInspect     bool            `json:"subagent_inspect,omitempty"`
	SubagentChat        bool            `json:"subagent_chat,omitempty"`
	Fork                bool            `json:"fork,omitempty"`
	Review              bool            `json:"review,omitempty"`
	Goal                bool            `json:"goal,omitempty"`
	Revert              bool            `json:"revert,omitempty"`
	ShellCmd            bool            `json:"shell_cmd,omitempty"`
	SideQuestion        bool            `json:"side_question,omitempty"`
	SideChat            bool            `json:"side_chat,omitempty"`
	Rename              bool            `json:"rename,omitempty"`
	Skills              bool            `json:"skills,omitempty"`
	Plugins             bool            `json:"plugins,omitempty"`
}

func (c Capabilities) isZero() bool {
	return c == (Capabilities{})
}

// CapableDriver is an optional interface implemented by Driver implementations
// to declare their baseline Capabilities dynamically.
type CapableDriver interface {
	Capabilities() Capabilities
}

// ProtocolSpec registers a structured wire protocol implementation and its
// default capabilities, badge label, and driver constructor.
type ProtocolSpec struct {
	ID           string
	Badge        string
	Capabilities Capabilities
	NewDriver    func() Driver
	BuildArgv    func(opts SessionOpts) []string
}

// SessionScanner discovers resumable local sessions for a specific agent ID.
type SessionScanner func(home string) []SavedSession

type registeredScanner struct {
	agentID string
	fn      SessionScanner
}

var (
	regMu      sync.RWMutex
	protocols  = map[string]ProtocolSpec{}
	protoOrder []string
	scanners   []registeredScanner
)

// RegisterProtocol registers (or replaces) a structured protocol driver spec.
// Typical drivers call this from init(); tests and plugins may also register
// custom protocols at runtime.
func RegisterProtocol(spec ProtocolSpec) {
	id := strings.ToLower(strings.TrimSpace(spec.ID))
	if id == "" {
		return
	}
	spec.ID = id
	regMu.Lock()
	defer regMu.Unlock()
	if _, exists := protocols[id]; !exists {
		protoOrder = append(protoOrder, id)
	}
	protocols[id] = spec
}

// LookupProtocol finds a registered ProtocolSpec by protocol ID or display Badge
// (case-insensitive).
func LookupProtocol(idOrBadge string) (ProtocolSpec, bool) {
	q := strings.ToLower(strings.TrimSpace(idOrBadge))
	if q == "" {
		return ProtocolSpec{}, false
	}
	regMu.RLock()
	defer regMu.RUnlock()
	if spec, ok := protocols[q]; ok {
		return spec, true
	}
	for _, id := range protoOrder {
		if spec := protocols[id]; strings.EqualFold(spec.Badge, q) {
			return spec, true
		}
	}
	return ProtocolSpec{}, false
}

// ProtocolBadge returns the display badge for a registered protocol ID or Badge,
// falling back cleanly to the trimmed input (or "RPC" when empty).
func ProtocolBadge(idOrBadge string) string {
	if spec, ok := LookupProtocol(idOrBadge); ok && spec.Badge != "" {
		return spec.Badge
	}
	if tr := strings.TrimSpace(idOrBadge); tr != "" {
		return tr
	}
	return "RPC"
}

// RegisteredProtocols returns a snapshot of all registered ProtocolSpecs.
func RegisteredProtocols() []ProtocolSpec {
	regMu.RLock()
	defer regMu.RUnlock()
	out := make([]ProtocolSpec, 0, len(protoOrder))
	for _, id := range protoOrder {
		out = append(out, protocols[id])
	}
	return out
}

// RegisterSessionScanner registers a local history directory scanner for
// agentID (replacing any earlier scanner for the same agentID).
func RegisterSessionScanner(agentID string, fn SessionScanner) {
	aid := strings.ToLower(strings.TrimSpace(agentID))
	if aid == "" || fn == nil {
		return
	}
	regMu.Lock()
	defer regMu.Unlock()
	for i := range scanners {
		if scanners[i].agentID == aid {
			scanners[i].fn = fn
			return
		}
	}
	scanners = append(scanners, registeredScanner{agentID: aid, fn: fn})
}

func runSessionScanners(agentID, home string) []SavedSession {
	if home == "" {
		return nil
	}
	regMu.RLock()
	list := slices.Clone(scanners)
	regMu.RUnlock()

	var out []SavedSession
	for _, sc := range list {
		if agentID != "" && !strings.EqualFold(sc.agentID, agentID) {
			continue
		}
		out = append(out, sc.fn(home)...)
	}
	return out
}
