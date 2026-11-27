package workspace

import (
	"fmt"
	"math"
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/settings"
)

// The window's view applies the interface zoom every frame, so a change
// in settings takes effect at once and can be undone just as quickly.
func TestViewAppliesUIZoom(t *testing.T) {
	testStore(t)
	w := newWS(t)
	var got float32
	tt := ui.NewTester(func(c *ui.Context) {
		w.View(c)
		got = c.Zoom()
	}, 900, 600)
	defer settings.Current().Set(func(v *settings.Values) { v.UIZoom = 1 })

	settings.Current().Set(func(v *settings.Values) { v.UIZoom = 1.25 })
	tt.Frame()
	if got != 1.25 {
		t.Fatalf("view zoom = %v, want 1.25", got)
	}

	settings.Current().Set(func(v *settings.Values) { v.UIZoom = 1 })
	tt.Frame()
	if got != 1 {
		t.Fatalf("view zoom after a change = %v, want 1", got)
	}
}

// The setting is reachable: the appearance page offers the zoom control
// beside the text-only scale.
func TestSettingsPageOffersUIZoom(t *testing.T) {
	testStore(t)
	w := newWS(t)
	s := NewSettingsPane(w, "Appearance")
	tt := ui.NewTester(func(c *ui.Context) { s.View(c) }, 900, 700)
	tt.Frame()

	if !tt.HasText(i18n.T("settings.appearance.text.ui_zoom")) {
		t.Fatalf("the appearance page has no zoom setting: %v", tt.Texts())
	}
	if !tt.HasText(i18n.T("settings.appearance.text.ui_scale")) {
		t.Fatalf("the text-only scale disappeared: %v", tt.Texts())
	}
}

func TestMenuButtonAlignsWithCaptionButtonsAcrossZoomAndScale(t *testing.T) {
	testStore(t)
	defer func() {
		fonts.SetTextScale(settings.Default().UITextScale)
		settings.Current().Set(func(v *settings.Values) {
			v.UIZoom = 1
			v.UITextScale = settings.Default().UITextScale
		})
	}()

	const captionRight = float32(138)
	const winW = float32(960)

	cases := []struct {
		zoom      float32
		textScale float32
		tabs      int
		sidebar   bool
		switcher  bool
		fixedH    float32 // non-zero simulates fixed OS caption height (e.g. macOS)
	}{
		{zoom: 1.0, textScale: 1.0, tabs: 1, sidebar: true},
		{zoom: 1.0, textScale: 1.12, tabs: 1, sidebar: true},
		{zoom: 1.0, textScale: 1.6, tabs: 8, sidebar: true},
		{zoom: 1.0, textScale: 1.6, tabs: 6, switcher: true},
		{zoom: 0.8, textScale: 1.0, tabs: 1, sidebar: true},
		{zoom: 0.85, textScale: 1.12, tabs: 3, sidebar: false},
		{zoom: 1.25, textScale: 1.4, tabs: 6, sidebar: true},
		{zoom: 1.5, textScale: 1.5, tabs: 1, sidebar: true},
		{zoom: 1.5, textScale: 1.6, tabs: 8, sidebar: true},
		{zoom: 1.75, textScale: 1.6, tabs: 6, switcher: true},
		// Even if the platform keeps caption height fixed at TabBarHeight under zoom,
		// menuButton stays aligned vertically with the caption controls.
		{zoom: 1.5, textScale: 1.5, tabs: 2, fixedH: TabBarHeight},
	}

	for _, tc := range cases {
		name := fmt.Sprintf("z=%.2f_s=%.2f_tabs=%d_sb=%v_sw=%v_fix=%.0f",
			tc.zoom, tc.textScale, tc.tabs, tc.sidebar, tc.switcher, tc.fixedH)
		t.Run(name, func(t *testing.T) {
			w := realWS(t)
			if tc.sidebar {
				w.OutlineOpen()
			} else {
				w.explorerOpen = false
			}
			if tc.switcher {
				w.GroupDemo("work", "cyan")
			}
			for len(w.Tabs) < tc.tabs {
				if err := w.AddTab(""); err != nil {
					t.Fatal(err)
				}
			}

			settings.Current().Set(func(v *settings.Values) {
				v.UIZoom = tc.zoom
				v.UITextScale = tc.textScale
			})

			capH := float32(ScaledTitleBarHeight(tc.zoom))
			if tc.fixedH > 0 {
				capH = tc.fixedH
			}
			tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, int(winW), 600)
			tt.SetTitleBar(ui.TitleBar{Height: capH, Right: captionRight})
			tt.Frame()
			tt.Frame()

			r, ok := tt.Find(i18n.T("gotta.menu.main_menu"))
			if !ok {
				t.Fatalf("menu button not found: texts=%v", tt.Texts())
			}
			wantCenterY := capH / 2
			gotCenterY := r.Y + r.H/2
			if math.Abs(float64(gotCenterY-wantCenterY)) > 1.0 {
				t.Errorf("vertical center = %.2f (rect=%+v), want %.2f (captionH=%.2f)", gotCenterY, r, wantCenterY, capH)
			}
			// Must sit just left of the 6*zoom gap + 138px caption strip, never sliding onto the caption buttons.
			wantRight := winW - captionRight - 6*tc.zoom
			gotRight := r.X + r.W
			if math.Abs(float64(gotRight-wantRight)) > 1.5 {
				t.Errorf("right edge = %.2f (rect=%+v), want %.2f (caption starts at %.2f)", gotRight, r, wantRight, winW-captionRight)
			}
			// Verify the button itself still opens the menu at its zoomed coordinates.
			tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
			tt.Frame()
			if !tt.HasText(i18n.T("workspace.binding.create_new_tab")) {
				t.Fatalf("clicking menu button at (%.1f, %.1f) did not open app menu: texts=%v", r.X+r.W/2, r.Y+r.H/2, tt.Texts())
			}
		})
	}
}

func TestDetachedEditorAlignsWithCaptionButtonsAcrossZoomAndScale(t *testing.T) {
	testStore(t)
	defer func() {
		fonts.SetTextScale(settings.Default().UITextScale)
		settings.Current().Set(func(v *settings.Values) {
			v.UIZoom = 1
			v.UITextScale = settings.Default().UITextScale
		})
	}()

	const captionRight = float32(138)
	const winW = float32(820)

	w := realWS(t)
	t1 := w.ActiveTab()
	ep := w.newEditorPane()
	openTestFile(t, ep)
	t1.SplitContent(w, DirH, ep, true)
	var node *PaneNode
	for _, n := range t1.Leaves() {
		if n.Leaf == ep {
			node = n
		}
	}
	d := w.detachLeaf(t1, node, ep)
	if d == nil {
		t.Fatal("detachLeaf returned nil")
	}

	for _, tc := range []struct {
		zoom, textScale float32
	}{
		{0.85, 1.0},
		{1.25, 1.4},
		{1.5, 1.6},
	} {
		settings.Current().Set(func(v *settings.Values) {
			v.UIZoom = tc.zoom
			v.UITextScale = tc.textScale
		})
		capH := float32(ScaledTitleBarHeight(tc.zoom))
		tt := ui.NewTester(func(c *ui.Context) { d.view(c) }, int(winW), 500)
		tt.SetTitleBar(ui.TitleBar{Height: capH, Right: captionRight})
		tt.Frame()
		tt.Frame()

		r, ok := tt.Find(i18n.T("gotta.editor.dock_back"))
		if !ok {
			t.Fatalf("zoom %.2f: dock_back icon not found", tc.zoom)
		}
		wantCenterY := capH / 2
		gotCenterY := r.Y + r.H/2
		if math.Abs(float64(gotCenterY-wantCenterY)) > 1.0 {
			t.Errorf("zoom %.2f: dock_back centerY = %.2f (rect=%+v), want %.2f", tc.zoom, gotCenterY, r, wantCenterY)
		}
		if r.X+r.W > winW-captionRight+0.5 {
			t.Errorf("zoom %.2f: dock_back right edge %.2f intrudes into caption strip %.2f", tc.zoom, r.X+r.W, winW-captionRight)
		}
	}
}
