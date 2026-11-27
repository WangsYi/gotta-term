package workspace

import (
	"testing"

	"gotta/internal/fonts"
	"gotta/internal/settings"
)

// The window's view applies the UI scale every frame, so changing the
// setting takes effect without a restart and reaches detached windows
// and dialogs too.
func TestViewAppliesUITextScale(t *testing.T) {
	testStore(t)
	defer fonts.SetTextScale(settings.Default().UITextScale)

	_, tt := newWSView(t)
	settings.Current().Set(func(v *settings.Values) { v.UITextScale = 1.25 })
	tt.Frame()

	if got := fonts.TextScale(); got != 1.25 {
		t.Fatalf("UI text scale = %v, want 1.25", got)
	}
	settings.Current().Set(func(v *settings.Values) { v.UITextScale = 1.05 })
	tt.Frame()
	if got := fonts.TextScale(); got != 1.05 {
		t.Fatalf("UI text scale after a change = %v, want 1.05", got)
	}
}
