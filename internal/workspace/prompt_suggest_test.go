package workspace

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
	"gotta/internal/i18n"
	"gotta/internal/settings"
)

func TestPromptSuggestionsPriorityRulesAndAcceptDismiss(t *testing.T) {
	testStore(t)
	settings.Current().Set(func(v *settings.Values) { v.PromptSuggestions = "auto" })

	p := &AgentSessionPane{
		Prompt: "",
	}

	// 1. Native agent suggestion outranks local heuristics.
	snapNative := agentproto.Snapshot{
		State:            agentproto.StateIdle,
		PromptSuggestion: "Run the integration tests next",
		Entries: []agentproto.Entry{
			{ID: "u1", Kind: agentproto.EntryUser, Text: "edit auth.go"},
			{ID: "t1", Kind: agentproto.EntryToolCall, ToolName: "Edit", ToolStatus: "completed", DiffText: "+x"},
		},
	}
	if got := p.activePromptSuggestion(snapNative); got != "Run the integration tests next" {
		t.Fatalf("native suggestion = %q, want native string", got)
	}

	// 2. Local heuristic fallback rules (zero extra tokens).
	cases := []struct {
		name string
		snap agentproto.Snapshot
		want string
	}{
		{
			name: "error",
			snap: agentproto.Snapshot{
				State:   agentproto.StateError,
				Err:     "compile failed",
				Entries: []agentproto.Entry{{ID: "u1", Kind: agentproto.EntryUser, Text: "build"}},
			},
			want: i18n.T("gotta.suggest.fix_error"),
		},
		{
			name: "edited_without_tests",
			snap: agentproto.Snapshot{
				State: agentproto.StateIdle,
				Entries: []agentproto.Entry{
					{ID: "u1", Kind: agentproto.EntryUser, Text: "fix bug"},
					{ID: "t1", Kind: agentproto.EntryToolCall, ToolName: "edit_file", ToolStatus: "completed"},
				},
			},
			want: i18n.T("gotta.suggest.run_tests"),
		},
		{
			name: "tests_passed",
			snap: agentproto.Snapshot{
				State: agentproto.StateIdle,
				Entries: []agentproto.Entry{
					{ID: "u1", Kind: agentproto.EntryUser, Text: "test it"},
					{ID: "t1", Kind: agentproto.EntryToolCall, ToolName: "bash", Command: "go test ./...", ToolStatus: "completed"},
				},
			},
			want: i18n.T("gotta.suggest.review_diff"),
		},
		{
			name: "pending_plan",
			snap: agentproto.Snapshot{
				State: agentproto.StateIdle,
				Entries: []agentproto.Entry{
					{ID: "u1", Kind: agentproto.EntryUser, Text: "plan"},
					{ID: "p1", Kind: agentproto.EntryPlan, PlanSteps: []agentproto.PlanStep{{Title: "step 2", Status: "pending"}}},
				},
			},
			want: i18n.T("gotta.suggest.next_step"),
		},
		{
			name: "assistant_question",
			snap: agentproto.Snapshot{
				State: agentproto.StateIdle,
				Entries: []agentproto.Entry{
					{ID: "u1", Kind: agentproto.EntryUser, Text: "options?"},
					{ID: "a1", Kind: agentproto.EntryAssistant, Text: "Should I proceed with option A?"},
				},
			},
			want: i18n.T("gotta.suggest.proceed"),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := p.activePromptSuggestion(tc.snap); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}

	// 3. Working / non-empty draft / "off" mode hide suggestions.
	workingSnap := snapNative
	workingSnap.State = agentproto.StateWorking
	if got := p.activePromptSuggestion(workingSnap); got != "" {
		t.Fatalf("working state leaked suggestion %q", got)
	}
	p.Prompt = "draft"
	if got := p.activePromptSuggestion(snapNative); got != "" {
		t.Fatalf("non-empty prompt leaked suggestion %q", got)
	}
	p.Prompt = ""
	settings.Current().Set(func(v *settings.Values) { v.PromptSuggestions = "off" })
	if got := p.activePromptSuggestion(snapNative); got != "" {
		t.Fatalf("off mode leaked suggestion %q", got)
	}
	settings.Current().Set(func(v *settings.Values) { v.PromptSuggestions = "auto" })

	// 4. Dismissal hides only the current turn.
	p.suggestDismissedKey = p.currentSuggestTurnKey(snapNative)
	if got := p.activePromptSuggestion(snapNative); got != "" {
		t.Fatalf("dismissed turn leaked suggestion %q", got)
	}
	nextTurn := snapNative
	nextTurn.Entries = append(append([]agentproto.Entry(nil), snapNative.Entries...), agentproto.Entry{ID: "a2", Kind: agentproto.EntryAssistant, Text: "done"})
	if got := p.activePromptSuggestion(nextTurn); got != snapNative.PromptSuggestion {
		t.Fatalf("next turn suggestion = %q, want %q", got, snapNative.PromptSuggestion)
	}

	// 5. Real composer Tab acceptance & Escape dismissal inside AgentSessionPane.
	w := newWS(t)
	defer w.CloseSources()
	w.OpenAgentDemo()
	ap, ok := w.ActiveTab().Focused.Leaf.(*AgentSessionPane)
	if !ok {
		t.Fatal("expected *AgentSessionPane")
	}
	ap.Sess = agentproto.NewDemoSession(agentproto.Snapshot{
		State:            agentproto.StateIdle,
		PromptSuggestion: "Run go test now",
		Entries: []agentproto.Entry{
			{ID: "u1", Kind: agentproto.EntryUser, Text: "edit foo.go"},
			{ID: "a1", Kind: agentproto.EntryAssistant, Text: "Updated foo.go."},
		},
	})
	ap.Prompt = ""
	ap.wantFocus = true
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()
	wantSug := "Run go test now"
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if got := ap.activePromptSuggestion(ap.Sess.Snapshot()); got != "" {
		t.Fatalf("Escape did not dismiss suggestion: got %q", got)
	}
	// Reset dismissal and test Tab acceptance into composer.
	ap.suggestDismissedKey = ""
	ap.wantFocus = true
	tt.Frame()
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if ap.Prompt != wantSug {
		t.Fatalf("Tab did not accept suggestion: Prompt=%q want=%q", ap.Prompt, wantSug)
	}
}
