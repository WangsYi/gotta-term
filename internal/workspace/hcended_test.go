package workspace

import (
	"strings"
	"testing"
	"time"

	"gotta/internal/i18n"
	"gotta/internal/termview"
)

// A terminal that ended is news, not a lasting failure: it must not
// leave hu.err set, because that line is red in both footers and turns
// the empty panel into "cannot reach the core" with a Retry button.
func TestHCPaneEndedIsANoticeNotAnError(t *testing.T) {
	w, hu, tb, _ := newHCCore(t) // the core has no such terminal: gone
	w.hcPaneLost(tb, hu, &termview.Pane{}, "t10")

	if hu.err != "" {
		t.Fatalf("an ended terminal left a lasting error: %q", hu.err)
	}
	if !strings.Contains(hu.notice, "t10 ended") {
		t.Fatalf("the ended terminal was not reported: %q", hu.notice)
	}
	if time.Since(hu.noticeAt) > time.Second {
		t.Fatal("the notice was not timestamped, so it cannot fade")
	}

	tt := frameOutline(w)
	if tt.HasText(i18n.T("gotta.outline.cannot_reach")) {
		t.Fatalf("the empty panel still offers a reconnect: %v", tt.Texts())
	}
	if !tt.HasText(hu.notice) {
		t.Fatalf("the footer is missing the notice: %v", tt.Texts())
	}
}

// The notice is transient: once its 12 seconds are up, the footer goes
// back to whatever else it has to say instead of pinning the message.
func TestHCPaneEndedNoticeFades(t *testing.T) {
	w, hu, tb, _ := newHCCore(t)
	w.hcPaneLost(tb, hu, &termview.Pane{}, "t10")
	tt := frameOutline(w)
	if !tt.HasText("t10 ended") {
		t.Fatalf("setup: the notice is not shown: %v", tt.Texts())
	}

	hu.noticeAt = time.Now().Add(-13 * time.Second)
	w.changed()
	tt.Frame()
	if tt.HasText("t10 ended") {
		t.Fatalf("the ended notice never fades: %v", tt.Texts())
	}
}

// An ended pane also clears a stale error left by an earlier
// operation, so an old failure cannot outlive the pane it belonged to.
func TestHCPaneEndedClearsAStaleError(t *testing.T) {
	w, hu, tb, _ := newHCCore(t)
	hu.err = "reattach t10: boom"
	w.hcPaneLost(tb, hu, &termview.Pane{}, "t10")

	if hu.err != "" {
		t.Fatalf("a stale error survived the pane: %q", hu.err)
	}
	if !strings.Contains(hu.notice, "t10 ended") {
		t.Fatalf("the ended terminal was not reported: %q", hu.notice)
	}
}
