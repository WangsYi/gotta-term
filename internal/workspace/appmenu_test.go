package workspace

import (
	"testing"

	"gotta/internal/i18n"

	"github.com/egoist/mygo/ui"
)

// The hamburger menu carries the workspace's main features with the
// visible buttons and menus the palette alone doesn't offer.
func TestAppMenu(t *testing.T) {
	testStore(t)
	w := realWS(t)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	if err := tt.Click(i18n.T("gotta.menu.main_menu")); err != nil {
		t.Fatalf("click app menu: %v", err)
	}
	tt.Frame()
	for _, key := range []string{
		"workspace.binding.create_new_tab",
		"workspace.binding.create_new_window",
		"gotta.menu.new_session",
		"workspace.binding.toggle_command_palette",
		"workspace.binding.toggle_files_palette",
		"workspace.binding.toggle_project_explorer",
		"gotta.menu.split_pane",
		"settings.keybinding.toggle_maximize_active_pane",
		"menu.synchronize_inputs",
		"menu.settings",
		"workspace.binding.close_window",
	} {
		if want := i18n.T(key); !tt.HasText(want) {
			t.Fatalf("app menu missing %q: %v", want, tt.Texts())
		}
	}
	// Menu items drive the same actions as their shortcuts.
	if err := tt.Click(i18n.T("workspace.binding.create_new_tab")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(w.Tabs) != 2 {
		t.Fatalf("new tab via menu left %d tabs", len(w.Tabs))
	}
	if err := tt.Click(i18n.T("gotta.menu.main_menu")); err != nil {
		t.Fatalf("reopen app menu: %v", err)
	}
	tt.Frame()
	if err := tt.Click(i18n.T("workspace.binding.toggle_command_palette")); err != nil {
		t.Fatal(err)
	}
	if !w.paletteOpen {
		t.Fatal("palette did not open from the menu")
	}
}
