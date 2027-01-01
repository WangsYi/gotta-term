package workspace

import (
	"reflect"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
	"gotta/internal/i18n"
)

func TestQuestionCardRenderValidationSubmitAndCancel(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	active := agentproto.Entry{
		ID:         "q-ui-1",
		Kind:       agentproto.EntryApproval,
		Timestamp:  time.Now(),
		ApprovalID: "q-ui-1",
		ToolName:   "requestUserInput",
		Text:       "Rollout",
		RiskLevel:  agentproto.RiskLow,
		Questions: []agentproto.UserQuestion{
			{
				ID:         "strategy",
				Header:     "Rollout strategy",
				Question:   "Pick one approach",
				AllowOther: true,
				Options: []agentproto.QuestionOption{
					{ID: "Canary", Label: "Canary", Description: "5% traffic first"},
					{ID: "All", Label: "All at once", Description: "Immediate cutover"},
				},
			},
			{
				ID:       "secret",
				Header:   "API Token",
				Question: "Enter staging token",
				IsSecret: true,
			},
		},
	}
	activeCopy := active
	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:         "codex",
		AgentName:       "Codex",
		Protocol:        "codex-rpc",
		TargetID:        "local",
		Cwd:             t.TempDir(),
		SessionID:       "q-demo",
		State:           agentproto.StateBlocked,
		Entries:         []agentproto.Entry{active},
		PendingApproval: &activeCopy,
	})
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "codex", Cwd: t.TempDir()})
	w.pushTabIn(pane, "Questions", w.curSpaceKey())

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 900)
	tt.Frame()

	if !tt.HasText(i18n.T("gotta.question.title")) || !tt.HasText("5% traffic first") || !tt.HasText(i18n.T("gotta.question.other")) {
		t.Fatalf("expected question card header, option description, and Other row")
	}
	// Tab strip should be visible and ONLY the active first question rendered.
	if !tt.HasText("Rollout strategy") || !tt.HasText("API Token") {
		t.Fatalf("expected tab strip labels for both questions")
	}
	if tt.HasText("Enter staging token") {
		t.Fatalf("expected second question body hidden while tab 1 is active")
	}
	if !tt.HasText(i18n.T("gotta.question.next")) {
		t.Fatalf("expected Next button on first tab")
	}

	// Navigate to tab 2 via Next button.
	tt.Click(i18n.T("gotta.question.next"))
	tt.Frame()
	if !tt.HasText("Enter staging token") {
		t.Fatalf("expected second question body visible after clicking Next")
	}
	if !tt.HasText(i18n.T("gotta.question.prev")) || !tt.HasText(i18n.T("gotta.widget.submit")) {
		t.Fatalf("expected Back and Submit buttons on last tab")
	}

	// Submitting while Q1 is unanswered should jump back to tab 1 and block submit.
	tt.Click(i18n.T("gotta.widget.submit"))
	tt.Frame()
	if sess.Snapshot().PendingApproval == nil {
		t.Fatalf("expected validation error to block empty submit")
	}
	d := pane.questionDraftFor(active)
	if d.activeIdx != 0 {
		t.Fatalf("expected Submit to jump back to unanswered tab 0, got %d", d.activeIdx)
	}
	if !tt.HasText("5% traffic first") {
		t.Fatalf("expected tab 1 options visible after jumping back")
	}

	// Verify Back button works after switching to tab 2 via tab pill.
	tt.Click("API Token")
	tt.Frame()
	if d.activeIdx != 1 {
		t.Fatalf("expected clicking tab pill to switch to index 1, got %d", d.activeIdx)
	}
	tt.Click(i18n.T("gotta.question.prev"))
	tt.Frame()
	if d.activeIdx != 0 {
		t.Fatalf("expected Back button to return to index 0, got %d", d.activeIdx)
	}

	// Fill Other on Q0, switch to Q1, fill secret, and submit.
	d.otherOn["strategy"] = true
	d.otherText["strategy"] = "Blue-Green custom"
	tt.Frame()
	tt.Click(i18n.T("gotta.question.next"))
	tt.Frame()
	d.otherText["secret"] = "tok_secret_123"
	tt.Frame()
	tt.Click(i18n.T("gotta.widget.submit"))
	waitFor(t, tt, func() bool {
		return sess.Snapshot().PendingApproval == nil
	}, "question card submitted")

	snap := sess.Snapshot()
	if !snap.Entries[0].Resolved {
		t.Fatalf("expected question entry marked resolved")
	}
	if got := snap.Entries[0].QuestionAnswers["strategy"]; !reflect.DeepEqual(got, []string{"Blue-Green custom"}) {
		t.Fatalf("unexpected strategy answer: %+v", got)
	}
	if got := snap.Entries[0].QuestionAnswers["secret"]; !reflect.DeepEqual(got, []string{"••••••"}) {
		t.Fatalf("expected secret masked in resolved entry, got %+v", got)
	}
	if !tt.HasText(i18n.T("gotta.widget.submitted")) {
		t.Fatalf("expected submitted pill rendered")
	}
}

func TestApprovalCardPreservesCustomACPLabels(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	ent := agentproto.Entry{
		ID:         "acp-lbl-1",
		Kind:       agentproto.EntryApproval,
		Timestamp:  time.Now(),
		ApprovalID: "acp-lbl-1",
		ToolName:   "execute",
		Text:       "Approve custom action",
		RiskLevel:  agentproto.RiskMedium,
		Options: []agentproto.ApprovalOption{
			{ID: "run_sandbox", Label: "Run in sandbox", Kind: "allow_once"},
			{ID: "skip_once", Label: "Skip this step", Kind: "reject"},
			{ID: "generic_allow", Label: "Allow once", Kind: "allow_once"},
		},
	}
	entCopy := ent
	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:         "opencode",
		AgentName:       "OpenCode",
		Protocol:        "acp",
		TargetID:        "local",
		Cwd:             t.TempDir(),
		SessionID:       "acp-lbl",
		State:           agentproto.StateBlocked,
		Entries:         []agentproto.Entry{ent},
		PendingApproval: &entCopy,
	})
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "opencode", Cwd: t.TempDir()})
	w.pushTabIn(pane, "ACPLabels", w.curSpaceKey())

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 860)
	tt.Frame()

	if !tt.HasText("Run in sandbox") {
		t.Fatalf("expected custom allow_once label 'Run in sandbox' preserved")
	}
	if !tt.HasText("Skip this step") {
		t.Fatalf("expected custom reject label 'Skip this step' preserved")
	}
	if !tt.HasText(i18n.T("gotta.agent.allow_once")) {
		t.Fatalf("expected generic 'Allow once' label localized to %q", i18n.T("gotta.agent.allow_once"))
	}
}
