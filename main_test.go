package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"gotta/internal/config"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/session"
	"gotta/internal/termview"
	"gotta/internal/theme"

	"github.com/egoist/mygo/ui"
)

func TestFallbackVersionMatchesMyGoJSON(t *testing.T) {
	var meta struct {
		Version    string `json:"version"`
		Identifier string `json:"identifier"`
	}
	if err := json.Unmarshal(embeddedMygoJSON, &meta); err != nil {
		t.Fatal(err)
	}
	if config.Version != meta.Version {
		t.Fatalf("config.Version = %q, mygo.json version = %q", config.Version, meta.Version)
	}
	if meta.Identifier != "com.example.gotta" {
		t.Fatalf("installer identifier = %q, want the original com.example.gotta", meta.Identifier)
	}
	script, err := os.ReadFile("build/installer.nsh")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(script), `DeleteRegKey HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\org.gotta-term.gotta"`) {
		t.Fatal("installer does not remove the transitional org.gotta-term.gotta entry")
	}
}

// The pane builds and shows the input placeholder in a tester.
func TestView(t *testing.T) {
	fonts.Register()
	sess, err := session.New(120, 32)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sess.Close)
	p, err := termview.NewOn(sess, theme.Dark)
	if err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) { p.View(c) }, 1100, 720)
	if !tt.HasText(i18n.T("gotta.input.label")) {
		t.Errorf("input editor missing, texts %q", tt.Texts())
	}
}
