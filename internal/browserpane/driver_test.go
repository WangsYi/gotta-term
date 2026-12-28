package browserpane

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestTakeOverAndHandBackControlFlow(t *testing.T) {
	p := New(nil, nil, "")
	defer p.Close()

	p.SetAgentAttached(true)
	if !p.AgentAttached() {
		t.Fatal("expected AgentAttached() == true")
	}
	if p.IsUserControlling() {
		t.Fatal("expected default agent control (IsUserControlling == false)")
	}
	if err := p.CheckAgentAllowed(); err != nil {
		t.Fatalf("expected agent allowed by default, got %v", err)
	}

	p.TakeOver("Please sign in")
	if !p.IsUserControlling() {
		t.Fatal("expected IsUserControlling() == true after TakeOver")
	}
	if got := p.TakeoverReason(); got != "Please sign in" {
		t.Fatalf("TakeoverReason = %q, want %q", got, "Please sign in")
	}
	if err := p.CheckAgentAllowed(); !errors.Is(err, ErrUserTookOver) {
		t.Fatalf("expected ErrUserTookOver, got %v", err)
	}

	res, err := p.RunBatch(context.Background(), []BatchStep{{Action: "click", Ref: "e1"}})
	if !errors.Is(err, ErrUserTookOver) || len(res) != 1 || res[0].OK {
		t.Fatalf("expected batch to halt immediately on user takeover, got res=%+v err=%v", res, err)
	}

	tt := ui.NewTester(func(c *ui.Context) { p.View(c) }, 900, 600)
	tt.Frame()
	if !tt.HasText("Please sign in") {
		t.Fatalf("expected takeover reason banner rendered: %v", tt.Texts())
	}

	p.HandBack()
	if p.IsUserControlling() {
		t.Fatal("expected IsUserControlling() == false after HandBack")
	}
	if err := p.CheckAgentAllowed(); err != nil {
		t.Fatalf("expected agent allowed after HandBack, got %v", err)
	}
}

func TestSnapshotJSAndTargetLookup(t *testing.T) {
	js := SnapshotJS(40, 800)
	if !strings.Contains(js, "data-gotta-ref") || !strings.Contains(js, "MAX_REFS = 40") || !strings.Contains(js, "MAX_TEXT = 800") {
		t.Fatalf("unexpected SnapshotJS output: %s", js)
	}
	if _, err := targetLookupJS("", ""); err == nil {
		t.Fatal("expected error when both ref and selector are empty")
	}
	got, err := targetLookupJS("e7", "")
	if err != nil || !strings.Contains(got, `data-gotta-ref=\"e7\"`) {
		t.Fatalf("unexpected ref lookup JS: %q err=%v", got, err)
	}
}
