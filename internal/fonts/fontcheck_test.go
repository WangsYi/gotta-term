package fonts

import (
	"bytes"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestRegisterErrors(t *testing.T) {
	Register()
	var foundHack, foundUI bool
	for _, f := range ui.FontFamilies() {
		switch f.Name {
		case Family:
			foundHack = true
			if !f.Monospaced {
				t.Error("Hack not marked monospaced")
			}
		case UIPrimary:
			foundUI = true
			if !f.Registered {
				t.Errorf("%s not marked registered", UIPrimary)
			}
			if f.Monospaced {
				t.Errorf("%s unexpectedly marked monospaced", UIPrimary)
			}
		}
	}
	if !foundHack {
		t.Fatal("Hack family not registered")
	}
	if !foundUI {
		t.Fatalf("%s family not registered", UIPrimary)
	}
}

func TestUIPrimaryWeightsAndFallback(t *testing.T) {
	for i, d := range [][]byte{uiRegular, uiItalic, uiMedium, uiSemiBold, uiBold} {
		if err := ui.RegisterFont(d, UIPrimary); err != nil {
			t.Fatalf("RegisterFont %s[%d] failed: %v", UIPrimary, i, err)
		}
	}
	render := func(fam, sample string, weight int, italic bool) ([]byte, int64) {
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Box(c).Fill().Background(ui.RGB(0, 0, 0)).Padding(12).Children(func() {
				txt := ui.Text(c, sample).Font(fam).FontSize(24).FontWeight(weight).TextColor(ui.RGB(255, 255, 255))
				if italic {
					txt = txt.Italic()
				}
			})
		}, 480, 80)
		tt.Frame()
		img := tt.Image()
		var ink int64
		for i := 0; i < len(img.Pix); i += 4 {
			ink += int64(img.Pix[i]) + int64(img.Pix[i+1]) + int64(img.Pix[i+2])
		}
		return append([]byte(nil), img.Pix...), ink
	}

	pix400, ink400 := render(UIPrimary, "HHHH 12345", 400, false)
	pix500, ink500 := render(UIPrimary, "HHHH 12345", 500, false)
	pix600, ink600 := render(UIPrimary, "HHHH 12345", 600, false)
	pix700, ink700 := render(UIPrimary, "HHHH 12345", 700, false)
	pixIt, inkIt := render(UIPrimary, "HHHH 12345", 400, true)

	if ink400 == 0 || inkIt == 0 {
		t.Fatalf("%s rendered blank image: ink400=%d inkIt=%d", UIPrimary, ink400, inkIt)
	}
	if bytes.Equal(pix400, pix500) || bytes.Equal(pix500, pix600) || bytes.Equal(pix600, pix700) {
		t.Fatalf("%s weights did not render distinct glyphs: inks 400=%d 500=%d 600=%d 700=%d", UIPrimary, ink400, ink500, ink600, ink700)
	}
	if !(ink400 < ink500 && ink500 < ink600 && ink600 < ink700) {
		t.Fatalf("expected increasing ink across %s weights 400..700, got %d, %d, %d, %d", UIPrimary, ink400, ink500, ink600, ink700)
	}
	if bytes.Equal(pix400, pixIt) {
		t.Fatalf("%s italic rendered identical to regular", UIPrimary)
	}

	// Verify DefaultUIFamily actually draws Latin with UIPrimary (not Segoe UI).
	pixDef, _ := render(DefaultUIFamily, "Settings wangs archlinux 0123", 400, false)
	pixPrimary, _ := render(UIPrimary, "Settings wangs archlinux 0123", 400, false)
	pixSegoe, _ := render("Segoe UI", "Settings wangs archlinux 0123", 400, false)
	if !bytes.Equal(pixDef, pixPrimary) {
		t.Fatalf("DefaultUIFamily Latin rendering does not match %s", UIPrimary)
	}
	if bytes.Equal(pixDef, pixSegoe) {
		t.Fatalf("DefaultUIFamily Latin rendering unexpectedly matched Segoe UI instead of %s", UIPrimary)
	}

	_, inkMixed := render(DefaultUIFamily, "wangs 本机默认", 500, false)
	if inkMixed == 0 {
		t.Fatal("DefaultUIFamily rendered blank mixed Latin+CJK text")
	}

	// Verify CJK characters fall back to Microsoft YaHei UI rather than legacy SimSun.
	pixCJKDef, inkCJK := render(DefaultUIFamily, "本机默认", 400, false)
	_, inkYaHei := render("Microsoft YaHei UI", "本机默认", 400, false)
	pixSimSun, inkSimSun := render("SimSun", "本机默认", 400, false)
	if inkCJK == 0 {
		t.Fatal("DefaultUIFamily rendered blank CJK text")
	}
	if bytes.Equal(pixCJKDef, pixSimSun) {
		t.Fatal("DefaultUIFamily fell back to SimSun for CJK instead of Microsoft YaHei UI")
	}
	t.Logf("CJK ink comparison: DefaultUIFamily=%d MicrosoftYaHeiUI=%d SimSun=%d", inkCJK, inkYaHei, inkSimSun)
}

func TestTypographyStandardsAndStacks(t *testing.T) {
	if got := PtToDIP(12); got != 16 {
		t.Fatalf("PtToDIP(12) = %v, want 16", got)
	}
	if DefaultTerminalSize != 16 {
		t.Fatalf("DefaultTerminalSize = %v, want 16 (Windows Terminal 12pt)", DefaultTerminalSize)
	}
	if DefaultUITextScale != 1 || DefaultUIZoom != 1 {
		t.Fatalf("default scales = (%v, %v), want (1, 1)", DefaultUITextScale, DefaultUIZoom)
	}
	ramp := []float32{SizeBadge, SizeCaption, SizeItem, SizeBody, SizeSubtitle, SizeTitle, SizeDisplay}
	for i := 1; i < len(ramp); i++ {
		if ramp[i-1] >= ramp[i] {
			t.Fatalf("typography ramp not strictly increasing at %d: %v", i, ramp)
		}
	}
	if got := MonoFamily(""); got != Family {
		t.Fatalf("MonoFamily(\"\") = %q, want %q", got, Family)
	}
	if got := MonoFamily("  Cascadia Mono  "); got != "Cascadia Mono" {
		t.Fatalf("MonoFamily trimmed = %q", got)
	}
	if got := MonoStack(""); got != Stack {
		t.Fatalf("MonoStack(\"\") = %q, want %q", got, Stack)
	}
	if got := MonoStack("Cascadia Mono"); got != "Cascadia Mono, "+Symbols {
		t.Fatalf("MonoStack custom = %q", got)
	}
	if got := MonoStack("Hack, " + Symbols); strings.Count(got, Symbols) != 1 {
		t.Fatalf("MonoStack duplicated symbols: %q", got)
	}
	if !strings.HasPrefix(DefaultUIFamily, UIPrimary+", ") {
		t.Fatalf("DefaultUIFamily = %q, want prefix %q", DefaultUIFamily, UIPrimary+", ")
	}
	if got := UIStack(""); got != DefaultUIFamily {
		t.Fatalf("UIStack(\"\") = %q, want %q", got, DefaultUIFamily)
	}
	if got := UIStack(UIPrimary); got != DefaultUIFamily {
		t.Fatalf("UIStack(%q) = %q, want %q", UIPrimary, got, DefaultUIFamily)
	}
	if got := UIStack("Segoe UI"); got != "Segoe UI, "+PlatformUIFallback {
		t.Fatalf("UIStack custom = %q, want %q", got, "Segoe UI, "+PlatformUIFallback)
	}
	if got := UIStack(DefaultUIFamily); got != DefaultUIFamily {
		t.Fatalf("UIStack(DefaultUIFamily) = %q, want %q", got, DefaultUIFamily)
	}
}
