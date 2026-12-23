package theme

import "testing"

func TestDesignSystemStylesAreDistinct(t *testing.T) {
	packs := Packs()
	if len(packs) < 8 {
		t.Fatalf("expected >=8 design-system packs, got %d", len(packs))
	}

	seen := map[Style]string{}
	for _, pk := range packs {
		st := StyleForPack(pk.ID)
		if prev, dup := seen[st]; dup {
			t.Errorf("pack %q shares identical Style with %q: %+v", pk.ID, prev, st)
		}
		seen[st] = pk.ID

		u := pk.Dark.Resolve().UI()
		if u.Radius != st.ControlRadius {
			t.Errorf("pack %q UI().Radius = %v, want %v", pk.ID, u.Radius, st.ControlRadius)
		}
		if u.Spacing != st.UISpacing {
			t.Errorf("pack %q UI().Spacing = %v, want %v", pk.ID, u.Spacing, st.UISpacing)
		}
		if u.ScrollbarWidth != st.ScrollbarWidth {
			t.Errorf("pack %q UI().ScrollbarWidth = %v, want %v", pk.ID, u.ScrollbarWidth, st.ScrollbarWidth)
		}
	}

	// Spot-check signature physical archetypes.
	if md3 := StyleForPack("md3"); md3.CardBorderWidth != 0 || md3.Switch != SwitchMD3 || md3.Tab != TabTonalPill {
		t.Fatalf("md3 style unexpected: %+v", md3)
	}
	if frost := StyleForPack("frostyard"); frost.Switch != SwitchBox || frost.Tab != TabRail || frost.CardRadius > 4 {
		t.Fatalf("frostyard style unexpected: %+v", frost)
	}
	if fluent := StyleForPack("fluent"); fluent.Switch != SwitchFluent || fluent.Tab != TabUnderline || fluent.Segment != SegmentLine {
		t.Fatalf("fluent style unexpected: %+v", fluent)
	}

	// Atomic active pack setter round-trips safely.
	SetActivePack("md3")
	if got := CurrentStyle(); got.Pack != "md3" || got.Switch != SwitchMD3 {
		t.Fatalf("CurrentStyle after SetActivePack(md3) = %+v", got)
	}
	SetActivePack("sunbeam")
}
