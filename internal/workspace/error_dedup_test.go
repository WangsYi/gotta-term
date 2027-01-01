package workspace

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
)

func TestChatTimelineDeduplicatesTrailingSystemErrorMatchingBanner(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()
	errMsg := "Internal error: BYOK provider custom_provider:gotta-gateway upstream error: 401"
	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:  "minimax",
		Protocol: "acp",
		TargetID: "local",
		State:    agentproto.StateError,
		Err:      errMsg,
		Entries: []agentproto.Entry{
			{ID: "u-1", Kind: agentproto.EntryUser, Text: "fix bug"},
			{ID: "s-1", Kind: agentproto.EntrySystem, Text: errMsg},
		},
	})
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "minimax"})
	w.pushTabIn(pane, "MiniMax", w.curSpaceKey())

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1200, 760)
	tt.Frame()

	texts := tt.Texts()
	if !tt.HasText("Ask") {
		t.Fatalf("expected dedicated Ask/YOLO toggle visible for MiniMax Code, texts=%v", texts)
	}
	inTimeline := false
	timelineCount := 0
	for _, txt := range texts {
		if txt == "fix bug" {
			inTimeline = true
			continue
		}
		if txt == "Attach file / @mention" {
			break
		}
		if inTimeline && txt == errMsg {
			timelineCount++
		}
	}
	if timelineCount != 1 {
		t.Fatalf("expected error text rendered once in chat timeline (deduplicated with banner), got %d times: %v", timelineCount, texts)
	}
}
