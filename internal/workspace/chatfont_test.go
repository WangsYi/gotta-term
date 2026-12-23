package workspace

import (
	"math"
	"testing"

	"gotta/internal/fonts"
	"gotta/internal/settings"
)

func TestViewAppliesIndependentChatFontSize(t *testing.T) {
	testStore(t)
	defer fonts.SetTextScale(settings.Default().UITextScale)
	defer fonts.SetChatFontSize(settings.Default().ChatFontSize)

	_, tt := newWSView(t)
	settings.Current().Set(func(v *settings.Values) {
		v.UITextScale = 1.0
		v.ChatFontSize = 19.5
	})
	tt.Frame()

	if got := fonts.TextScale(); got != 1.0 {
		t.Fatalf("UI text scale changed unexpectedly: got %v, want 1.0", got)
	}
	if got := fonts.ChatFontSize(); got != 19.5 {
		t.Fatalf("ChatFontSize = %v, want 19.5", got)
	}
	if got := fonts.ChatScale(fonts.SizeItem); math.Abs(float64(got-19.5)) > 1e-4 {
		t.Fatalf("ChatScale(SizeItem) = %v, want 19.5", got)
	}
	if got := fonts.Scale(fonts.SizeItem); got != fonts.SizeItem {
		t.Fatalf("Scale(SizeItem) affected by ChatFontSize: got %v, want %v", got, fonts.SizeItem)
	}

	// Verify clamp and NaN/zero fallback.
	fonts.SetChatFontSize(4)
	if got := fonts.ChatFontSize(); got != float32(fonts.MinChatSize) {
		t.Fatalf("clamp min = %v, want %v", got, fonts.MinChatSize)
	}
	fonts.SetChatFontSize(99)
	if got := fonts.ChatFontSize(); got != float32(fonts.MaxChatSize) {
		t.Fatalf("clamp max = %v, want %v", got, fonts.MaxChatSize)
	}
	fonts.SetChatFontSize(0)
	if got := fonts.ChatFontSize(); got != fonts.DefaultChatSize {
		t.Fatalf("zero fallback = %v, want %v", got, fonts.DefaultChatSize)
	}
	fonts.SetChatFontSize(float32(math.NaN()))
	if got := fonts.ChatFontSize(); got != fonts.DefaultChatSize {
		t.Fatalf("NaN fallback = %v, want %v", got, fonts.DefaultChatSize)
	}
}
