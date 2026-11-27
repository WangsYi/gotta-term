package workspace

import (
	"testing"

	"gotta/internal/hc"
)

// The rules read a title. For a pane streaming a core terminal the title
// the agent wrote itself is in the core's record, not in our emulator, so
// the core's wins and ours is the fallback — get this backwards and codex
// keeps its name and loses its state, because every screen rule it has
// needs prompt markers we cannot see.
func TestTheRulesReadTheTitleTheAgentWrote(t *testing.T) {
	core := &hc.Terminal{Title: "codex ⠋ Thinking"}
	if got := screenTitle("pwsh.exe", core); got != core.Title {
		t.Fatalf("a client pane reads %q, want the core's title %q", got, core.Title)
	}
	if got := screenTitle("pwsh.exe", &hc.Terminal{}); got != "pwsh.exe" {
		t.Fatalf("a core with no title overwrote ours with %q", got)
	}
	if got := screenTitle("pi", nil); got != "pi" {
		t.Fatalf("a pane of our own reads %q, want its own title", got)
	}
}
