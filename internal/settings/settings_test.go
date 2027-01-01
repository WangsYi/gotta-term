package settings

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gotta/internal/fonts"
)

func TestRoundtrip(t *testing.T) {
	dir := t.TempDir()
	s := &Store{subs: map[int]func(Values){}}
	if err := s.Init(dir); err != nil {
		t.Fatal(err)
	}
	s.Set(func(v *Values) {
		v.Theme = "Dracula"
		v.FontSize = 15
		v.DimInactivePanes = false
		v.KeyOverrides["tab:new"] = "Ctrl+Shift+X"
		v.GitFollowPinned = true
		v.PaneDividerColor = "#ff8800"
		v.PaneDividerWidth = 3
		v.ChatFontSize = 17
		v.PromptSuggestions = "llm"
		v.ModalBlur = true
		v.PaletteRecents = []string{"tab:new"}
	})
	// rewrite from disk
	s2 := &Store{subs: map[int]func(Values){}}
	if err := s2.Init(dir); err != nil {
		t.Fatal(err)
	}
	v := s2.Values()
	if v.Theme != "Dracula" || v.FontSize != 15 || v.DimInactivePanes {
		t.Fatalf("roundtrip lost: %+v", v)
	}
	if v.KeyOverrides["tab:new"] != "Ctrl+Shift+X" {
		t.Fatalf("override lost: %+v", v.KeyOverrides)
	}
	if len(v.PaletteRecents) != 1 || v.PaletteRecents[0] != "tab:new" {
		t.Fatalf("recents lost: %+v", v.PaletteRecents)
	}
	if !v.GitFollowPinned {
		t.Fatal("the git panel's pin did not survive the roundtrip")
	}
	if v.PaneDividerColor != "#ff8800" || v.PaneDividerWidth != 3 {
		t.Fatalf("divider lost: %q/%v", v.PaneDividerColor, v.PaneDividerWidth)
	}
	if v.ChatFontSize != 17 {
		t.Fatalf("ChatFontSize lost: %v, want 17", v.ChatFontSize)
	}
	if v.PromptSuggestions != "llm" {
		t.Fatalf("PromptSuggestions lost: %q, want %q", v.PromptSuggestions, "llm")
	}
	if !v.ModalBlur {
		t.Fatal("ModalBlur lost: want true")
	}
}

func TestExternalEditReload(t *testing.T) {
	dir := t.TempDir()
	s := &Store{subs: map[int]func(Values){}}
	if err := s.Init(dir); err != nil {
		t.Fatal(err)
	}
	defer close(s.stop)
	got := make(chan Values, 4)
	s.Subscribe(func(v Values) { got <- v })
	// simulate an external edit: write the file with a later mtime
	f := filepath.Join(dir, "settings.toml")
	os.WriteFile(f, []byte("[appearance.themes]\ntheme = \"Dracula\"\n"), 0o644)
	os.Chtimes(f, time.Now(), time.Now().Add(2*time.Second))
	select {
	case v := <-got:
		if v.Theme != "Dracula" {
			t.Fatalf("reloaded theme = %q", v.Theme)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("external edit not reloaded")
	}
}

func TestCorruptKeepsDefaults(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "settings.toml"), []byte("not [toml"), 0o644)
	s := &Store{subs: map[int]func(Values){}}
	if err := s.Init(dir); err != nil {
		t.Fatal(err)
	}
	if s.Values().Theme != "Dark" {
		t.Fatalf("theme = %q", s.Values().Theme)
	}
}

func TestWindowsTerminalDefaultsAndNewFontFieldsRoundTrip(t *testing.T) {
	d := Default()
	if d.FontSize != fonts.DefaultTerminalSize {
		t.Fatalf("default FontSize = %v, want %v", d.FontSize, fonts.DefaultTerminalSize)
	}
	if d.UITextScale != 1 || d.UIZoom != 1 {
		t.Fatalf("default scales = (%v, %v), want (1, 1)", d.UITextScale, d.UIZoom)
	}
	if d.EditorFontSize != fonts.DefaultEditorSize || d.EditorLineHeight != fonts.DefaultEditorLineHeight {
		t.Fatalf("default editor font = (%v, %v)", d.EditorFontSize, d.EditorLineHeight)
	}
	if d.SchemaVersion != CurrentSchemaVersion {
		t.Fatalf("SchemaVersion = %d, want %d", d.SchemaVersion, CurrentSchemaVersion)
	}
	dir := t.TempDir()
	s := &Store{subs: map[int]func(Values){}}
	if err := s.Init(dir); err != nil {
		t.Fatal(err)
	}
	s.Set(func(v *Values) {
		v.UIFontName = "Segoe UI"
		v.EditorFontName = "Cascadia Mono"
		v.EditorFontSize = 15
		v.EditorLineHeight = 1.6
	})
	s2 := &Store{subs: map[int]func(Values){}}
	if err := s2.Init(dir); err != nil {
		t.Fatal(err)
	}
	v := s2.Values()
	if v.UIFontName != "Segoe UI" || v.EditorFontName != "Cascadia Mono" || v.EditorFontSize != 15 || v.EditorLineHeight != 1.6 {
		t.Fatalf("roundtrip lost font fields: %+v", v)
	}
}

func TestLegacyDefaultMigration(t *testing.T) {
	// v0 untouched defaults (13 / 1.12) migrate once to 16 / 1.0.
	dir := t.TempDir()
	legacy := "[appearance.text]\nfont_size = 13\n\n[appearance]\nui_text_scale = 1.12\n"
	if err := os.WriteFile(filepath.Join(dir, "settings.toml"), []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	s := &Store{subs: map[int]func(Values){}}
	if err := s.Init(dir); err != nil {
		t.Fatal(err)
	}
	v := s.Values()
	if v.FontSize != fonts.DefaultTerminalSize || v.UITextScale != fonts.DefaultUITextScale {
		t.Fatalf("legacy defaults not migrated: font=%v scale=%v", v.FontSize, v.UITextScale)
	}
	if v.SchemaVersion != CurrentSchemaVersion {
		t.Fatalf("SchemaVersion = %d, want %d", v.SchemaVersion, CurrentSchemaVersion)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "settings.toml"))
	if !strings.Contains(string(data), "settings_version = 1") {
		t.Fatalf("settings_version not persisted: %s", data)
	}

	// An explicit user choice of font_size = 13 at v1 is respected.
	s.Set(func(vv *Values) { vv.FontSize = 13 })
	s2 := &Store{subs: map[int]func(Values){}}
	if err := s2.Init(dir); err != nil {
		t.Fatal(err)
	}
	if got := s2.Values().FontSize; got != 13 {
		t.Fatalf("explicit v1 font_size=13 overwritten to %v", got)
	}

	// Custom v0 settings (non-legacy-default) are preserved across migration.
	dir2 := t.TempDir()
	custom := "[appearance.text]\nfont_size = 18\n\n[appearance]\nui_text_scale = 1.25\n"
	if err := os.WriteFile(filepath.Join(dir2, "settings.toml"), []byte(custom), 0o644); err != nil {
		t.Fatal(err)
	}
	s3 := &Store{subs: map[int]func(Values){}}
	if err := s3.Init(dir2); err != nil {
		t.Fatal(err)
	}
	if v3 := s3.Values(); v3.FontSize != 18 || v3.UITextScale != 1.25 {
		t.Fatalf("custom v0 values overwritten: font=%v scale=%v", v3.FontSize, v3.UITextScale)
	}
}

func TestAutoUpdateSettingsRoundTrip(t *testing.T) {
	if !Default().AutoCheckUpdates {
		t.Fatal("Default().AutoCheckUpdates = false, want true")
	}
	dir := t.TempDir()
	s := &Store{subs: map[int]func(Values){}}
	if err := s.Init(dir); err != nil {
		t.Fatal(err)
	}
	if !s.Values().AutoCheckUpdates {
		t.Fatal("fresh Init AutoCheckUpdates = false, want true")
	}
	s.Set(func(v *Values) {
		v.AutoCheckUpdates = false
		v.SkippedUpdateVersion = "0.1.6"
	})
	s2 := &Store{subs: map[int]func(Values){}}
	if err := s2.Init(dir); err != nil {
		t.Fatal(err)
	}
	got := s2.Values()
	if got.AutoCheckUpdates {
		t.Fatal("AutoCheckUpdates = true after disabling, want false")
	}
	if got.SkippedUpdateVersion != "0.1.6" {
		t.Fatalf("SkippedUpdateVersion = %q, want %q", got.SkippedUpdateVersion, "0.1.6")
	}
}

func TestDaemonAndAgentSettingsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	s := &Store{subs: map[int]func(Values){}}
	if err := s.Init(dir); err != nil {
		t.Fatal(err)
	}
	initV := s.Values()
	if !initV.DaemonEnabled || initV.DaemonAutoResume || !initV.RemoteDaemonAutoDeploy || initV.DefaultAgent != "" || !initV.AgentExposeUIMCP {
		t.Fatalf("unexpected fresh daemon/agent defaults: %+v", initV)
	}
	s.Set(func(v *Values) {
		v.DaemonEnabled = false
		v.DaemonAutoResume = true
		v.RemoteDaemonAutoDeploy = false
		v.DefaultAgent = "codex"
		v.AgentExposeUIMCP = false
	})
	s2 := &Store{subs: map[int]func(Values){}}
	if err := s2.Init(dir); err != nil {
		t.Fatal(err)
	}
	got := s2.Values()
	if got.DaemonEnabled || !got.DaemonAutoResume || got.RemoteDaemonAutoDeploy || got.DefaultAgent != "codex" || got.AgentExposeUIMCP {
		t.Fatalf("roundtrip mismatch: %+v", got)
	}
}

func TestNotificationsSettingsRoundTrip(t *testing.T) {
	d := Default().Notifications
	if !d.Enabled || !d.OnApproval || !d.OnTurnDone || !d.OnError || d.Sound {
		t.Fatalf("unexpected default notifications: %+v", d)
	}
	dir := t.TempDir()
	s := &Store{subs: map[int]func(Values){}}
	if err := s.Init(dir); err != nil {
		t.Fatal(err)
	}
	s.Set(func(v *Values) {
		v.Notifications = Notifications{
			Enabled:    false,
			OnApproval: true,
			OnTurnDone: false,
			OnError:    true,
			Sound:      true,
		}
	})
	s2 := &Store{subs: map[int]func(Values){}}
	if err := s2.Init(dir); err != nil {
		t.Fatal(err)
	}
	got := s2.Values().Notifications
	want := Notifications{
		Enabled:    false,
		OnApproval: true,
		OnTurnDone: false,
		OnError:    true,
		Sound:      true,
	}
	if got != want {
		t.Fatalf("notifications roundtrip = %+v, want %+v", got, want)
	}
}

func TestRexParitySettingsDefaultsAndRoundTrip(t *testing.T) {
	d := Default()
	if !d.Notifications.OnCLIAgent || !d.Notifications.BadgeCount {
		t.Fatalf("unexpected default notification Rex fields: %+v", d.Notifications)
	}
	if !d.DaemonDefaultForGUITabs || d.DaemonWebCompanionAddr != "" {
		t.Fatalf("unexpected default daemon Rex fields: guiTabs=%v web=%q", d.DaemonDefaultForGUITabs, d.DaemonWebCompanionAddr)
	}
	if !d.ResumeStripDangerousFlags {
		t.Fatal("default ResumeStripDangerousFlags = false, want true")
	}
	if d.SidebarActivityMode || d.SidebarActivityGroup != "priority" {
		t.Fatalf("unexpected default sidebar activity fields: mode=%v group=%q", d.SidebarActivityMode, d.SidebarActivityGroup)
	}

	dir := t.TempDir()
	s := &Store{subs: map[int]func(Values){}}
	if err := s.Init(dir); err != nil {
		t.Fatal(err)
	}
	s.Set(func(v *Values) {
		v.Notifications.OnCLIAgent = false
		v.Notifications.BadgeCount = false
		v.DaemonDefaultForGUITabs = false
		v.DaemonWebCompanionAddr = "127.0.0.1:7681"
		v.ResumeStripDangerousFlags = false
		v.SidebarActivityMode = true
		v.SidebarActivityGroup = "session"
	})

	s2 := &Store{subs: map[int]func(Values){}}
	if err := s2.Init(dir); err != nil {
		t.Fatal(err)
	}
	got := s2.Values()
	if got.Notifications.OnCLIAgent || got.Notifications.BadgeCount {
		t.Fatalf("notification Rex fields lost: %+v", got.Notifications)
	}
	if got.DaemonDefaultForGUITabs || got.DaemonWebCompanionAddr != "127.0.0.1:7681" {
		t.Fatalf("daemon Rex fields lost: guiTabs=%v web=%q", got.DaemonDefaultForGUITabs, got.DaemonWebCompanionAddr)
	}
	if got.ResumeStripDangerousFlags {
		t.Fatal("ResumeStripDangerousFlags roundtrip lost")
	}
	if !got.SidebarActivityMode || got.SidebarActivityGroup != "session" {
		t.Fatalf("sidebar activity fields lost: mode=%v group=%q", got.SidebarActivityMode, got.SidebarActivityGroup)
	}

	// Invalid sidebar_activity_group falls back safely to "priority".
	dir2 := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir2, "settings.toml"), []byte("[appearance]\nsidebar_activity_group = \"bogus\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s3 := &Store{subs: map[int]func(Values){}}
	if err := s3.Init(dir2); err != nil {
		t.Fatal(err)
	}
	if got := s3.Values().SidebarActivityGroup; got != "priority" {
		t.Fatalf("invalid sidebar_activity_group = %q, want priority", got)
	}
}

func TestLSPSettingsDefaultsAndRoundTrip(t *testing.T) {
	d := Default()
	if d.LSPEnabled || d.LSPInlayHints || d.LSPFormatOnSave || d.LSPAutoStart {
		t.Fatalf("unexpected LSP defaults: enabled=%v inlay=%v formatOnSave=%v autoStart=%v",
			d.LSPEnabled, d.LSPInlayHints, d.LSPFormatOnSave, d.LSPAutoStart)
	}

	if got := d.EditorLargeFileMB; got != 4 {
		t.Fatalf("default EditorLargeFileMB = %d, want 4", got)
	}

	dir := t.TempDir()
	s := &Store{subs: map[int]func(Values){}}
	if err := s.Init(dir); err != nil {
		t.Fatal(err)
	}
	defer close(s.stop)

	s.Set(func(v *Values) {
		v.LSPEnabled = true
		v.LSPInlayHints = true
		v.LSPFormatOnSave = true
		v.LSPAutoStart = true
		v.EditorLargeFileMB = 12
	})

	raw, err := os.ReadFile(filepath.Join(dir, "settings.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "[lsp]") {
		t.Fatalf("expected [lsp] section in settings.toml:\n%s", raw)
	}

	s2 := &Store{subs: map[int]func(Values){}}
	if err := s2.Init(dir); err != nil {
		t.Fatal(err)
	}
	defer close(s2.stop)

	got := s2.Values()
	if !got.LSPEnabled || !got.LSPInlayHints || !got.LSPFormatOnSave || !got.LSPAutoStart {
		t.Fatalf("LSP settings roundtrip mismatch: enabled=%v inlay=%v formatOnSave=%v autoStart=%v",
			got.LSPEnabled, got.LSPInlayHints, got.LSPFormatOnSave, got.LSPAutoStart)
	}
	if got.EditorLargeFileMB != 12 {
		t.Fatalf("EditorLargeFileMB roundtrip = %d, want 12", got.EditorLargeFileMB)
	}
}

func TestTextSmoothingDefaultsRoundTripAndNormalize(t *testing.T) {
	if got := Default().TextSmoothing; got != "auto" {
		t.Fatalf("default TextSmoothing = %q, want auto", got)
	}
	dir := t.TempDir()
	s := &Store{subs: map[int]func(Values){}}
	if err := s.Init(dir); err != nil {
		t.Fatal(err)
	}
	defer close(s.stop)

	for _, mode := range []string{"grayscale", "cleartype", "system", "auto"} {
		s.Set(func(v *Values) { v.TextSmoothing = mode })
		s2 := &Store{subs: map[int]func(Values){}}
		if err := s2.Init(dir); err != nil {
			t.Fatal(err)
		}
		if got := s2.Values().TextSmoothing; got != mode {
			close(s2.stop)
			t.Fatalf("roundtrip TextSmoothing = %q, want %q", got, mode)
		}
		close(s2.stop)
	}

	// Unknown value normalizes back to "auto".
	f := filepath.Join(dir, "settings.toml")
	if err := os.WriteFile(f, []byte("[appearance.text]\nsmoothing = \"bogus\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s3 := &Store{subs: map[int]func(Values){}}
	if err := s3.Init(dir); err != nil {
		t.Fatal(err)
	}
	defer close(s3.stop)
	if got := s3.Values().TextSmoothing; got != "auto" {
		t.Fatalf("normalized TextSmoothing = %q, want auto", got)
	}
}
