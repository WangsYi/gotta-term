package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/i18n"
)

// While the herdr client is gated, nothing offers it: no palette
// entry, no keybinding row, no dialog from its action.
func TestHerdrEntryPointsAreGated(t *testing.T) {
	if herdrEnabled {
		t.Skip("the integration is enabled; this test guards the gated state")
	}
	testStore(t)
	w := newWS(t)

	for _, it := range paletteItems(w) {
		if it.ID == "herdr:connect" {
			t.Fatal("the palette still offers the gated herdr client")
		}
	}

	w.Run("herdr:connect")
	if w.herdrAsk != nil {
		t.Fatal("the gated action opened its dialog")
	}

	w.OpenSettingsPage("Keyboard shortcuts")
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 900)
	tt.Frame()
	if tt.HasText(i18n.T("gotta.herdr.connect_action")) {
		t.Fatal("the keybinding list still lists the gated action")
	}
}

// The gate is one switch over the action's label, so a re-enabled
// integration shows up everywhere again.
func TestActionGateCoversOnlyHerdr(t *testing.T) {
	if actionEnabled("tab:new") != true {
		t.Fatal("an ordinary action was gated")
	}
	if got, want := actionEnabled("herdr:connect"), herdrEnabled; got != want {
		t.Fatalf("herdr gate = %v, want %v", got, want)
	}
}

// The bridge entry points stay in the binary: a pane process and the
// diagnostic command are not UI, and gating them would strand anyone
// who is already connected.
func TestBridgeEntryPointsRemain(t *testing.T) {
	src, err := readMainSource()
	if err != nil {
		t.Skipf("no source tree here: %v", err)
	}
	for _, want := range []string{"--herdr-bridge", "--herdr-info"} {
		if !strings.Contains(src, want) {
			t.Fatalf("main.go no longer handles %s", want)
		}
	}
}

// readMainSource reads the app's main.go, the one file outside this
// package whose flags this package's panes depend on.
func readMainSource() (string, error) {
	b, err := os.ReadFile(filepath.Join("..", "..", "main.go"))
	if err != nil {
		return "", err
	}
	return string(b), nil
}
