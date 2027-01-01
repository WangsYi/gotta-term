// Package settings is the app's settings model: a typed struct persisted
// to <config dir>/settings.toml — the same file name and TOML format Warp
// uses (app/src/settings/mod.rs user_preferences_toml_file_path), with
// Warp's toml_path key names where our settings map onto Warp's.
// The file is user-editable; external edits are picked up by polling the
// mtime and applied live through Change subscribers.
package settings

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gotta/internal/fonts"
)

// CurrentSchemaVersion identifies the settings defaults generation so
// legacy untouched defaults (e.g. FontSize=13, UITextScale=1.12) migrate
// once to Windows Terminal–aligned defaults without overwriting explicit
// user customizations later.
const CurrentSchemaVersion = 1

// Notifications controls OS desktop notification behavior for agent events.
type Notifications struct {
	Enabled    bool `toml:"enabled"`
	OnApproval bool `toml:"on_approval"`
	OnTurnDone bool `toml:"on_turn_done"`
	OnError    bool `toml:"on_error"`
	OnCLIAgent bool `toml:"on_cli_agent"`
	BadgeCount bool `toml:"badge_count"`
	Sound      bool `toml:"sound"`
}

// Values mirrors the TOML file. Each field's Path is the Warp toml_path
// of the setting it replicates.
type Values struct {
	// appearance.themes.theme — theme name (builtin or custom YAML name).
	Theme string `key:"appearance.themes.theme"`
	// SyncWithOS picks SelectedLightTheme/SelectedDarkTheme by the system
	// appearance (Warp's system_theme setting).
	SyncWithOS         bool    `key:"appearance.themes.system_theme"`
	SelectedLightTheme string  `key:"appearance.themes.selected_system_themes.light"`
	SelectedDarkTheme  string  `key:"appearance.themes.selected_system_themes.dark"`
	FontName   string  `key:"appearance.text.font_name"`
	FontSize   float32 `key:"appearance.text.font_size"`
	LineHeight float32 `key:"appearance.text.line_height_ratio"`
	// TextSmoothing controls DirectWrite 2D antialiasing / ClearType behavior:
	// "auto" (default: 2D grayscale on RDP, ClearType locally, never GDI/aliased),
	// "grayscale" (Orca-like 2D grayscale everywhere), "cleartype", or "system".
	TextSmoothing string `key:"appearance.text.smoothing"`
	// UIFontName is an optional user-selected UI font family; empty uses
	// fonts.DefaultUIFamily.
	UIFontName string `key:"appearance.ui_font_name"`
	// UITextScale enlarges the UI's own text — labels, menus, dialogs,
	// the sidebar — by one factor. Terminal glyphs keep FontSize.
	UITextScale float32 `key:"appearance.ui_text_scale"`
	// UIZoom scales the whole window's content like a browser zoom:
	// text, icons, spacing and terminal glyphs together. 1 is native.
	UIZoom float32 `key:"appearance.ui_zoom"`
	// Language: "system", "en" or "zh-CN" (Warp's appearance.language).
	Language         string `key:"appearance.language"`
	DimInactivePanes bool   `key:"appearance.panes.should_dim_inactive_panes"`
	// PaneDividerColor paints a split's divider line; "" keeps the
	// theme's border color. PaneDividerWidth is its thickness in DIPs
	// (1 by default, clamped to 1–8 when drawn).
	PaneDividerColor string  `key:"appearance.panes.divider_color"`
	PaneDividerWidth float32 `key:"appearance.panes.divider_width"`
	// ChatWidth controls structured agent conversation max width:
	// "narrow" (680), "normal" (780, default), "wide" (960), "wider" (1200), "full" (100%).
	ChatWidth string `key:"appearance.chat.width"`
	// ChatFontSize sets the independent conversation content font size in DIPs
	// (default 13, clamped to 10-28). UI chrome, terminal, and editor keep their own sizes.
	ChatFontSize float32 `key:"appearance.chat.font_size"`
	// PromptSuggestions controls Orca-style composer ghost-text predictions:
	// "auto" (default: native agent events + local rules, 0 extra tokens),
	// "llm" (native + lightweight LLM over last 2 turns + local fallback), or "off".
	PromptSuggestions string `key:"appearance.chat.prompt_suggestions"`
	CursorBlink      bool    `key:"appearance.cursor.cursor_blink"`
	// WindowOpacity is appearance.window.override_opacity (0-100);
	// WindowBlur > 0 requests the acrylic window material.
	// ModalBlur enables frosted glass.Blur behind floating modals (off by default for lower GPU cost).
	WindowOpacity       float32 `key:"appearance.window.override_opacity"`
	WindowBlur          float32 `key:"appearance.window.override_blur"`
	ModalBlur           bool    `key:"appearance.window.modal_blur"`
	RenderMode          string  `key:"appearance.window.render_mode"` // "auto" | "cpu" | "gpu"
	SchemaVersion       int     `key:"general.settings_version"`
	RestoreSession        bool   `key:"general.restore_session"`
	LazyRestoreTerminals  bool   `key:"general.lazy_restore_terminals"`
	ConfirmQuit           bool   `key:"general.show_warning_before_quitting"`
	ConfirmCloseSession  bool    `key:"general.should_confirm_close_session"`
	AutoCheckUpdates     bool    `key:"general.auto_check_updates"`
	SkippedUpdateVersion string  `key:"general.skipped_update_version"`
	UpdateChannel        string  `key:"general.update_channel"`
	UpdateMirror         string  `key:"general.update_mirror"`
	CopyOnSelect        bool    `key:"terminal.copy_on_select"`
	AudibleBell         bool    `key:"terminal.use_audible_bell"`
	// Editor settings (Warp's code.editor.*; app/src/settings/code.rs).
	EditorShowHiddenFiles bool    `key:"code.editor.show_hidden_files"`
	EditorShowFileSizes   bool    `key:"code.editor.show_file_sizes"`
	EditorFontName        string  `key:"code.editor.font_name"`
	EditorFontSize        float32 `key:"code.editor.font_size"`
	EditorLineHeight      float32 `key:"code.editor.line_height_ratio"`
	EditorTabSize         int     `key:"code.editor.tab_size"`
	EditorSoftWrap        bool    `key:"code.editor.soft_wrap"`
	EditorLineNumbers     bool    `key:"code.editor.line_numbers"`
	EditorLargeFileMB     int     `key:"code.editor.large_file_mb"`
	// LSP settings (Language Server Protocol integration in the code editor).
	LSPEnabled            bool    `key:"lsp.enabled"`
	LSPInlayHints         bool    `key:"lsp.inlay_hints"`
	LSPFormatOnSave       bool    `key:"lsp.format_on_save"`
	LSPAutoStart          bool    `key:"lsp.auto_start"`
	// ExplorerFollowPinned pins the project explorer to its current root
	// instead of following the focused project; off (default) means auto-follow.
	ExplorerFollowPinned bool `key:"explorer.follow_pinned"`
	// GitFollowPinned pins the git panel to its current repo instead
	// of following the focused pane; off (default) means auto-follow.
	GitFollowPinned bool `key:"git.follow_pinned"`
	// SidebarGroupByMachine groups sidebar projects under machine headers
	// (Local / WSL / SSH); off (default) shows a flat Project -> Session list.
	SidebarGroupByMachine bool `key:"sidebar.group_by_machine"`
	// SidebarActivityMode switches the sidebar into a Rex-style live activity
	// dashboard sorted by priority or grouped by session.
	SidebarActivityMode bool `key:"appearance.sidebar_activity_mode"`
	// SidebarActivityGroup controls Activity Mode grouping: "priority" (default)
	// or "session".
	SidebarActivityGroup string `key:"appearance.sidebar_activity_group"`
	// Mux* gate the outline's multiplexer probes and jump integration —
	// each off kind is skipped entirely (no exec, no rows).
	MuxTmux   bool `key:"mux.tmux"`
	MuxZellij bool `key:"mux.zellij"`
	// KeyOverrides maps a keymap action id to a user chord.
	KeyOverrides map[string]string `key:"keys.overrides"`
	// PaletteRecents are command-palette recent action ids (Warp's
	// selected_items store), private but kept in the file for simplicity.
	PaletteRecents []string `key:"palette.recents"`
	// Persistent Rex-style daemon & CLI agent defaults.
	DaemonEnabled          bool   `key:"daemon.enabled"`
	DaemonAutoResume       bool   `key:"daemon.auto_resume"`
	RemoteDaemonAutoDeploy bool   `key:"daemon.remote_auto_deploy"`
	DaemonDefaultForGUITabs bool  `key:"daemon.default_for_gui_tabs"`
	DaemonWebCompanionAddr string `key:"daemon.web_companion_addr"`
	// ResumeStripDangerousFlags strips dangerous flags (e.g.
	// --dangerously-skip-permissions) when resuming saved OSC 7577 programs.
	ResumeStripDangerousFlags bool   `key:"resume.strip_dangerous_flags"`
	DefaultAgent              string `key:"agent.default"`
	// AgentWorkingSendMode controls what happens when sending a prompt while an
	// agent is already working: "queue" (default, wait and send next) or "steer"
	// (send immediately / steer when supported by the agent, else queue).
	AgentWorkingSendMode string `key:"agent.working_send_mode"`
	// AgentIdleSleepMinutes hibernates inactive idle structured agent sessions
	// after N minutes (0 disables auto-sleep). Transcript stays visible and
	// sending a message wakes & resumes transparently.
	AgentIdleSleepMinutes int `key:"agent.idle_sleep_minutes"`
	// AgentExposeUIMCP controls whether local structured sessions receive the
	// lightweight per-session gotta-ui MCP bridge (ui_render_widget, ui_ask_form,
	// ui_patch_state). Defaults to true so local CLIs can render native AG-UI cards.
	AgentExposeUIMCP bool `key:"agent.expose_ui_mcp"`
	// AgentExposeBrowserMCP controls whether local structured sessions receive
	// the opt-in gotta-browser MCP bridge at launch time. Default false so
	// normal coding sessions keep smaller tool lists and warm prompt caches.
	AgentExposeBrowserMCP bool `key:"agent.expose_browser_mcp"`
	// Voice input settings (system mic + Xiaomi RC003 ATVV remote, 4 ASR backends).
	VoiceEnabled            bool   `key:"voice.enabled"`
	VoiceSource             string `key:"voice.source"`
	VoiceProvider           string `key:"voice.provider"`
	VoiceReleaseAction      string `key:"voice.release_action"`
	VoiceConfirmKey         bool   `key:"voice.confirm_key"`
	VoiceLanguage           string `key:"voice.language"`
	VoiceHotwords           string `key:"voice.hotwords"`
	VoiceDoubaoAppID        string `key:"voice.doubao.app_id"`
	VoiceDoubaoAccessKey    string `key:"voice.doubao.access_key"`
	VoiceDoubaoResourceID   string `key:"voice.doubao.resource_id"`
	VoiceDoubaoEndpoint     string `key:"voice.doubao.endpoint"`
	VoiceSiliconFlowAPIKey  string `key:"voice.siliconflow.api_key"`
	VoiceSiliconFlowBaseURL string `key:"voice.siliconflow.base_url"`
	VoiceSiliconFlowModel   string `key:"voice.siliconflow.model"`
	VoiceOpenAIAPIKey       string `key:"voice.openai.api_key"`
	VoiceOpenAIBaseURL      string `key:"voice.openai.base_url"`
	VoiceOpenAIModel        string `key:"voice.openai.model"`
	VoiceLocalDir           string `key:"voice.local.dir"`
	VoiceLocalThreads       int    `key:"voice.local.threads"`
	VoiceLocalUseITN        bool   `key:"voice.local.use_itn"`
	VoicePolishEnabled      bool   `key:"voice.polish.enabled"`
	VoicePolishBaseURL      string `key:"voice.polish.base_url"`
	VoicePolishAPIKey       string `key:"voice.polish.api_key"`
	VoicePolishModel        string `key:"voice.polish.model"`
	VoiceRemoteBridgeCmd    string `key:"voice.remote.bridge_cmd"`
	// Notifications configures desktop notifications for agent events.
	Notifications Notifications `key:"notifications"`
}

// Default returns the settings a fresh file gets.
func Default() Values {
	return Values{
		SchemaVersion:         CurrentSchemaVersion,
		Theme:                 "Dark",
		SelectedLightTheme:    "Light",
		SelectedDarkTheme:     "Dark",
		FontName:              "",
		FontSize:              fonts.DefaultTerminalSize,
		LineHeight:            fonts.DefaultTerminalLineHeight,
		TextSmoothing:         "auto",
		UIFontName:            "",
		UITextScale:           fonts.DefaultUITextScale,
		UIZoom:                fonts.DefaultUIZoom,
		DimInactivePanes:      true,
		PaneDividerWidth:      1,
		ChatWidth:             "normal",
		ChatFontSize:          fonts.DefaultChatSize,
		PromptSuggestions:     "auto",
		CursorBlink:           true,
		WindowOpacity:         100,
		ModalBlur:             false,
		RenderMode:            "auto",
		RestoreSession:        true,
		LazyRestoreTerminals:  true,
		ConfirmQuit:           false,
		ConfirmCloseSession:   true,
		AutoCheckUpdates:      true,
		EditorShowHiddenFiles: true, EditorShowFileSizes: true,
		EditorFontName: "", EditorFontSize: fonts.DefaultEditorSize, EditorLineHeight: fonts.DefaultEditorLineHeight,
		EditorTabSize: 4, EditorSoftWrap: false, EditorLineNumbers: true, EditorLargeFileMB: 4,
		LSPEnabled: false, LSPInlayHints: false, LSPFormatOnSave: false, LSPAutoStart: false,
		MuxTmux: true, MuxZellij: true,
		SidebarActivityMode: false, SidebarActivityGroup: "priority",
		DaemonEnabled: true, DaemonAutoResume: false, RemoteDaemonAutoDeploy: true,
		DaemonDefaultForGUITabs: true, DaemonWebCompanionAddr: "",
		ResumeStripDangerousFlags: true,
		AgentWorkingSendMode:      "queue",
		AgentIdleSleepMinutes:     15,
		AgentExposeUIMCP:          true,
		VoiceEnabled:              true,
		VoiceSource:               "mic",
		VoiceProvider:             "system",
		VoiceReleaseAction:        "insert",
		VoiceConfirmKey:           true,
		VoiceLanguage:             "auto",
		VoiceLocalUseITN:          true,
		Notifications: Notifications{
			Enabled:    true,
			OnApproval: true,
			OnTurnDone: true,
			OnError:    true,
			OnCLIAgent: true,
			BadgeCount: true,
			Sound:      false,
		},
		KeyOverrides: map[string]string{},
	}
}

// Store holds the live values plus subscribers. Use Current() for the
// process-wide store.
type Store struct {
	mu      sync.Mutex
	v       Values
	file    string
	mtime   time.Time
	subs    map[int]func(Values)
	nextSub int
	stop    chan struct{}
}

var current atomic.Pointer[Store]

func init() {
	current.Store(&Store{subs: map[int]func(Values){}})
}

// Current is the process-wide settings store.
func Current() *Store { return current.Load() }

// SetCurrent swaps the process-wide store (tests, or embedding).
func SetCurrent(s *Store) { current.Store(s) }

// Init loads (creating defaults if missing/corrupt) and starts watching.
// configDir is the app's config dir; the file is settings.toml inside it.
func (s *Store) Init(configDir string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.subs == nil {
		s.subs = map[int]func(Values){}
	}
	s.file = filepath.Join(configDir, "settings.toml")
	s.v = Default()
	if data, err := os.ReadFile(s.file); err == nil {
		if parsed, perr := parseTOML(data); perr == nil {
			applyParsed(&s.v, parsed)
			if migrateLegacyDefaults(&s.v, parsed) {
				_ = os.WriteFile(s.file, []byte(s.marshal()), 0o644)
			}
		}
	} else if os.IsNotExist(err) {
		_ = os.WriteFile(s.file, []byte(s.marshal()), 0o644)
	}
	if fi, err := os.Stat(s.file); err == nil {
		s.mtime = fi.ModTime()
	}
	if s.stop == nil {
		s.stop = make(chan struct{})
		go s.watch()
	}
	return nil
}

// Values returns a copy of the live settings.
func (s *Store) Values() Values {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.v
	v.KeyOverrides = map[string]string{}
	for k, val := range s.v.KeyOverrides {
		v.KeyOverrides[k] = val
	}
	return v
}

// Set mutates one field through fn, saves and notifies subscribers.
func (s *Store) Set(fn func(*Values)) {
	s.mu.Lock()
	fn(&s.v)
	data := s.marshal()
	_ = os.WriteFile(s.file, []byte(data), 0o644)
	if fi, err := os.Stat(s.file); err == nil {
		s.mtime = fi.ModTime()
	}
	v := s.v
	s.mu.Unlock()
	s.notify(v)
}

// File returns the path to the backing settings.toml file (empty if uninitialized).
func (s *Store) File() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.file
}

// Stop ends the file watcher (tests; the process store never stops).
func (s *Store) Stop() chan struct{} {
	if s.stop == nil {
		s.stop = make(chan struct{})
	}
	return s.stop
}

// Subscribe registers fn for future changes (not the initial values);
// the returned func unsubscribes.
func (s *Store) Subscribe(fn func(Values)) func() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextSub++
	id := s.nextSub
	s.subs[id] = fn
	return func() {
		s.mu.Lock()
		delete(s.subs, id)
		s.mu.Unlock()
	}
}

func (s *Store) notify(v Values) {
	s.mu.Lock()
	fns := make([]func(Values), 0, len(s.subs))
	for _, f := range s.subs {
		fns = append(fns, f)
	}
	s.mu.Unlock()
	for _, f := range fns {
		f(v)
	}
}

// watch polls the mtime; external edits reload and notify.
func (s *Store) watch() {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-t.C:
		}
		s.mu.Lock()
		fi, err := os.Stat(s.file)
		if err != nil || !fi.ModTime().After(s.mtime) {
			s.mu.Unlock()
			continue
		}
		s.mtime = fi.ModTime()
		data, err := os.ReadFile(s.file)
		if err != nil {
			s.mu.Unlock()
			continue
		}
		parsed, perr := parseTOML(data)
		if perr == nil {
			applyParsed(&s.v, parsed)
		}
		v := s.v
		s.mu.Unlock()
		if perr == nil {
			s.notify(v)
		}
	}
}

// --- TOML subset ------------------------------------------------------------

// parseTOML parses our flat `[section] key = value` subset of TOML.
// Returns a map of dotted-path → raw string value.
func parseTOML(data []byte) (map[string]string, error) {
	out := map[string]string{}
	var section string
	for ln, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			if !strings.HasSuffix(line, "]") {
				return nil, fmt.Errorf("line %d: bad section", ln+1)
			}
			section = strings.Trim(line, "[]")
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("line %d: bad assignment", ln+1)
		}
		key := strings.TrimSpace(k)
		if len(key) >= 2 && key[0] == '"' && key[len(key)-1] == '"' {
			key = key[1 : len(key)-1]
		}
		if section != "" {
			key = section + "." + key
		}
		out[key] = strings.TrimSpace(v)
	}
	return out, nil
}

func tomlStr(v string) string {
	v = strings.TrimSpace(v)
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		v = v[1 : len(v)-1]
	} else {
		v = strings.Trim(v, `"`)
	}
	if !strings.ContainsRune(v, '\\') {
		return v
	}
	var b strings.Builder
	b.Grow(len(v))
	for i := 0; i < len(v); i++ {
		if v[i] == '\\' && i+1 < len(v) {
			switch v[i+1] {
			case '\\', '"':
				b.WriteByte(v[i+1])
				i++
				continue
			}
		}
		b.WriteByte(v[i])
	}
	return b.String()
}

func applyParsed(v *Values, m map[string]string) {
	b := func(k string, dst *bool) {
		if s, ok := m[k]; ok {
			*dst = s == "true"
		}
	}
	s := func(k string, dst *string) {
		if x, ok := m[k]; ok {
			*dst = tomlStr(x)
		}
	}
	n := func(k string, dst *int) {
		if x, ok := m[k]; ok {
			if i, err := strconv.Atoi(strings.TrimSpace(x)); err == nil {
				*dst = i
			}
		}
	}
	f := func(k string, dst *float32) {
		if x, ok := m[k]; ok {
			if n, err := strconv.ParseFloat(x, 32); err == nil {
				*dst = float32(n)
			}
		}
	}
	s("appearance.themes.theme", &v.Theme)
	b("appearance.themes.system_theme", &v.SyncWithOS)
	s("appearance.themes.selected_system_themes.light", &v.SelectedLightTheme)
	s("appearance.themes.selected_system_themes.dark", &v.SelectedDarkTheme)
	s("appearance.text.font_name", &v.FontName)
	f("appearance.text.font_size", &v.FontSize)
	f("appearance.text.line_height_ratio", &v.LineHeight)
	s("appearance.text.smoothing", &v.TextSmoothing)
	switch strings.ToLower(strings.TrimSpace(v.TextSmoothing)) {
	case "auto", "grayscale", "cleartype", "system":
		v.TextSmoothing = strings.ToLower(strings.TrimSpace(v.TextSmoothing))
	default:
		v.TextSmoothing = "auto"
	}
	s("appearance.ui_font_name", &v.UIFontName)
	f("appearance.ui_text_scale", &v.UITextScale)
	f("appearance.ui_zoom", &v.UIZoom)
	b("appearance.panes.should_dim_inactive_panes", &v.DimInactivePanes)
	s("appearance.panes.divider_color", &v.PaneDividerColor)
	f("appearance.panes.divider_width", &v.PaneDividerWidth)
	s("appearance.chat.width", &v.ChatWidth)
	f("appearance.chat.font_size", &v.ChatFontSize)
	s("appearance.chat.prompt_suggestions", &v.PromptSuggestions)
	b("appearance.cursor.cursor_blink", &v.CursorBlink)
	s("appearance.language", &v.Language)
	b("appearance.sidebar_activity_mode", &v.SidebarActivityMode)
	s("appearance.sidebar_activity_group", &v.SidebarActivityGroup)
	if v.SidebarActivityGroup != "priority" && v.SidebarActivityGroup != "session" {
		v.SidebarActivityGroup = "priority"
	}
	f("appearance.window.override_opacity", &v.WindowOpacity)
	f("appearance.window.override_blur", &v.WindowBlur)
	b("appearance.window.modal_blur", &v.ModalBlur)
	s("appearance.window.render_mode", &v.RenderMode)
	switch strings.ToLower(strings.TrimSpace(v.RenderMode)) {
	case "cpu", "gpu", "auto":
		v.RenderMode = strings.ToLower(strings.TrimSpace(v.RenderMode))
	default:
		v.RenderMode = "auto"
	}
	n("general.settings_version", &v.SchemaVersion)
	b("general.restore_session", &v.RestoreSession)
	b("general.lazy_restore_terminals", &v.LazyRestoreTerminals)
	b("general.show_warning_before_quitting", &v.ConfirmQuit)
	b("general.should_confirm_close_session", &v.ConfirmCloseSession)
	b("general.auto_check_updates", &v.AutoCheckUpdates)
	s("general.skipped_update_version", &v.SkippedUpdateVersion)
	s("general.update_channel", &v.UpdateChannel)
	s("general.update_mirror", &v.UpdateMirror)
	b("terminal.copy_on_select", &v.CopyOnSelect)
	b("terminal.use_audible_bell", &v.AudibleBell)
	b("code.editor.show_hidden_files", &v.EditorShowHiddenFiles)
	b("code.editor.show_file_sizes", &v.EditorShowFileSizes)
	s("code.editor.font_name", &v.EditorFontName)
	f("code.editor.font_size", &v.EditorFontSize)
	f("code.editor.line_height_ratio", &v.EditorLineHeight)
	n("code.editor.tab_size", &v.EditorTabSize)
	b("code.editor.soft_wrap", &v.EditorSoftWrap)
	b("code.editor.line_numbers", &v.EditorLineNumbers)
	n("code.editor.large_file_mb", &v.EditorLargeFileMB)
	b("lsp.enabled", &v.LSPEnabled)
	b("lsp.inlay_hints", &v.LSPInlayHints)
	b("lsp.format_on_save", &v.LSPFormatOnSave)
	b("lsp.auto_start", &v.LSPAutoStart)
	b("explorer.follow_pinned", &v.ExplorerFollowPinned)
	b("git.follow_pinned", &v.GitFollowPinned)
	b("sidebar.group_by_machine", &v.SidebarGroupByMachine)
	b("mux.tmux", &v.MuxTmux)
	b("mux.zellij", &v.MuxZellij)
	b("daemon.enabled", &v.DaemonEnabled)
	b("daemon.auto_resume", &v.DaemonAutoResume)
	b("daemon.remote_auto_deploy", &v.RemoteDaemonAutoDeploy)
	b("daemon.default_for_gui_tabs", &v.DaemonDefaultForGUITabs)
	s("daemon.web_companion_addr", &v.DaemonWebCompanionAddr)
	b("resume.strip_dangerous_flags", &v.ResumeStripDangerousFlags)
	s("agent.default", &v.DefaultAgent)
	s("agent.working_send_mode", &v.AgentWorkingSendMode)
	n("agent.idle_sleep_minutes", &v.AgentIdleSleepMinutes)
	if v.AgentIdleSleepMinutes < 0 {
		v.AgentIdleSleepMinutes = 0
	}
	if v.AgentIdleSleepMinutes > 240 {
		v.AgentIdleSleepMinutes = 240
	}
	b("agent.expose_ui_mcp", &v.AgentExposeUIMCP)
	b("agent.expose_browser_mcp", &v.AgentExposeBrowserMCP)
	b("voice.enabled", &v.VoiceEnabled)
	s("voice.source", &v.VoiceSource)
	s("voice.provider", &v.VoiceProvider)
	s("voice.release_action", &v.VoiceReleaseAction)
	b("voice.confirm_key", &v.VoiceConfirmKey)
	s("voice.language", &v.VoiceLanguage)
	s("voice.hotwords", &v.VoiceHotwords)
	s("voice.doubao.app_id", &v.VoiceDoubaoAppID)
	s("voice.doubao.access_key", &v.VoiceDoubaoAccessKey)
	s("voice.doubao.resource_id", &v.VoiceDoubaoResourceID)
	s("voice.doubao.endpoint", &v.VoiceDoubaoEndpoint)
	s("voice.siliconflow.api_key", &v.VoiceSiliconFlowAPIKey)
	s("voice.siliconflow.base_url", &v.VoiceSiliconFlowBaseURL)
	s("voice.siliconflow.model", &v.VoiceSiliconFlowModel)
	s("voice.openai.api_key", &v.VoiceOpenAIAPIKey)
	s("voice.openai.base_url", &v.VoiceOpenAIBaseURL)
	s("voice.openai.model", &v.VoiceOpenAIModel)
	s("voice.local.dir", &v.VoiceLocalDir)
	n("voice.local.threads", &v.VoiceLocalThreads)
	b("voice.local.use_itn", &v.VoiceLocalUseITN)
	b("voice.polish.enabled", &v.VoicePolishEnabled)
	s("voice.polish.base_url", &v.VoicePolishBaseURL)
	s("voice.polish.api_key", &v.VoicePolishAPIKey)
	s("voice.polish.model", &v.VoicePolishModel)
	s("voice.remote.bridge_cmd", &v.VoiceRemoteBridgeCmd)
	b("notifications.enabled", &v.Notifications.Enabled)
	b("notifications.on_approval", &v.Notifications.OnApproval)
	b("notifications.on_turn_done", &v.Notifications.OnTurnDone)
	b("notifications.on_error", &v.Notifications.OnError)
	b("notifications.on_cli_agent", &v.Notifications.OnCLIAgent)
	b("notifications.badge_count", &v.Notifications.BadgeCount)
	b("notifications.sound", &v.Notifications.Sound)
	// [keys] section: "tab:new" = "Ctrl+..." overrides.
	for k, x := range m {
		if strings.HasPrefix(k, "keys.") {
			if v.KeyOverrides == nil {
				v.KeyOverrides = map[string]string{}
			}
			v.KeyOverrides[strings.TrimPrefix(k, "keys.")] = tomlStr(x)
		}
	}
	if x, ok := m["palette.recents"]; ok {
		v.PaletteRecents = nil
		for _, it := range strings.Split(strings.Trim(x, "[]"), ",") {
			if t := tomlStr(it); t != "" {
				v.PaletteRecents = append(v.PaletteRecents, t)
			}
		}
	}
}

// migrateLegacyDefaults upgrades a v0 settings.toml (written before
// general.settings_version existed) once so untouched legacy defaults
// adopt the Windows Terminal scale/font sizes, while custom values stay
// intact. Future explicit choices (even 13) keep settings_version = 1.
func migrateLegacyDefaults(v *Values, parsed map[string]string) bool {
	if _, hasVer := parsed["general.settings_version"]; hasVer {
		return false
	}
	if parsed["appearance.text.font_size"] != "" && math.Abs(float64(v.FontSize-13)) < 1e-4 {
		v.FontSize = fonts.DefaultTerminalSize
	}
	if parsed["appearance.ui_text_scale"] != "" && math.Abs(float64(v.UITextScale-1.12)) < 1e-4 {
		v.UITextScale = fonts.DefaultUITextScale
	}
	v.SchemaVersion = CurrentSchemaVersion
	return true
}

// marshal writes settings.toml preserving Warp's section layout.
func (s *Store) marshal() string {
	v := s.v
	var b strings.Builder
	w := func(sec, key, val string) {
		fmt.Fprintf(&b, "%s = %s\n", key, val)
	}
	q := func(x string) string {
		x = strings.ReplaceAll(x, `\`, `\\`)
		x = strings.ReplaceAll(x, `"`, `\"`)
		return `"` + x + `"`
	}
	b.WriteString("[appearance.themes]\n")
	w("", "theme", q(v.Theme))
	w("", "system_theme", strconv.FormatBool(v.SyncWithOS))
	b.WriteString("\n[appearance.themes.selected_system_themes]\n")
	w("", "light", q(v.SelectedLightTheme))
	w("", "dark", q(v.SelectedDarkTheme))
	b.WriteString("\n[appearance.text]\n")
	if v.FontName != "" {
		w("", "font_name", q(v.FontName))
	}
	w("", "font_size", strconv.FormatFloat(float64(v.FontSize), 'g', -1, 32))
	w("", "line_height_ratio", strconv.FormatFloat(float64(v.LineHeight), 'g', -1, 32))
	if v.TextSmoothing == "" {
		w("", "smoothing", q("auto"))
	} else {
		w("", "smoothing", q(v.TextSmoothing))
	}
	b.WriteString("\n[appearance.panes]\n")
	w("", "should_dim_inactive_panes", strconv.FormatBool(v.DimInactivePanes))
	if v.PaneDividerColor != "" {
		w("", "divider_color", q(v.PaneDividerColor))
	}
	w("", "divider_width", strconv.FormatFloat(float64(v.PaneDividerWidth), 'g', -1, 32))
	b.WriteString("\n[appearance.chat]\n")
	if v.ChatWidth != "" {
		w("", "width", q(v.ChatWidth))
	}
	if v.ChatFontSize > 0 {
		w("", "font_size", strconv.FormatFloat(float64(v.ChatFontSize), 'g', -1, 32))
	}
	if v.PromptSuggestions != "" {
		w("", "prompt_suggestions", q(v.PromptSuggestions))
	}
	b.WriteString("\n[appearance.cursor]\n")
	w("", "cursor_blink", strconv.FormatBool(v.CursorBlink))
	b.WriteString("\n[appearance]\n")
	w("", "language", q(v.Language))
	if v.UIFontName != "" {
		w("", "ui_font_name", q(v.UIFontName))
	}
	w("", "ui_text_scale", strconv.FormatFloat(float64(v.UITextScale), 'g', -1, 32))
	w("", "ui_zoom", strconv.FormatFloat(float64(v.UIZoom), 'g', -1, 32))
	w("", "sidebar_activity_mode", strconv.FormatBool(v.SidebarActivityMode))
	if v.SidebarActivityGroup != "" {
		w("", "sidebar_activity_group", q(v.SidebarActivityGroup))
	}
	b.WriteString("\n[appearance.window]\n")
	w("", "override_opacity", strconv.FormatFloat(float64(v.WindowOpacity), 'g', -1, 32))
	w("", "override_blur", strconv.FormatFloat(float64(v.WindowBlur), 'g', -1, 32))
	w("", "modal_blur", strconv.FormatBool(v.ModalBlur))
	if v.RenderMode == "" {
		w("", "render_mode", q("auto"))
	} else {
		w("", "render_mode", q(v.RenderMode))
	}
	b.WriteString("\n[general]\n")
	w("", "settings_version", strconv.Itoa(v.SchemaVersion))
	w("", "restore_session", strconv.FormatBool(v.RestoreSession))
	w("", "show_warning_before_quitting", strconv.FormatBool(v.ConfirmQuit))
	w("", "should_confirm_close_session", strconv.FormatBool(v.ConfirmCloseSession))
	w("", "lazy_restore_terminals", strconv.FormatBool(v.LazyRestoreTerminals))
	w("", "auto_check_updates", strconv.FormatBool(v.AutoCheckUpdates))
	if v.SkippedUpdateVersion != "" {
		w("", "skipped_update_version", q(v.SkippedUpdateVersion))
	}
	if v.UpdateChannel != "" {
		w("", "update_channel", q(v.UpdateChannel))
	}
	if v.UpdateMirror != "" {
		w("", "update_mirror", q(v.UpdateMirror))
	}
	b.WriteString("\n[terminal]\n")
	w("", "copy_on_select", strconv.FormatBool(v.CopyOnSelect))
	w("", "use_audible_bell", strconv.FormatBool(v.AudibleBell))
	b.WriteString("\n[code.editor]\n")
	w("", "show_hidden_files", strconv.FormatBool(v.EditorShowHiddenFiles))
	w("", "show_file_sizes", strconv.FormatBool(v.EditorShowFileSizes))
	if v.EditorFontName != "" {
		w("", "font_name", q(v.EditorFontName))
	}
	w("", "font_size", strconv.FormatFloat(float64(v.EditorFontSize), 'g', -1, 32))
	w("", "line_height_ratio", strconv.FormatFloat(float64(v.EditorLineHeight), 'g', -1, 32))
	w("", "tab_size", strconv.Itoa(v.EditorTabSize))
	w("", "soft_wrap", strconv.FormatBool(v.EditorSoftWrap))
	w("", "line_numbers", strconv.FormatBool(v.EditorLineNumbers))
	w("", "large_file_mb", strconv.Itoa(v.EditorLargeFileMB))
	b.WriteString("\n[lsp]\n")
	w("", "enabled", strconv.FormatBool(v.LSPEnabled))
	w("", "inlay_hints", strconv.FormatBool(v.LSPInlayHints))
	w("", "format_on_save", strconv.FormatBool(v.LSPFormatOnSave))
	w("", "auto_start", strconv.FormatBool(v.LSPAutoStart))
	b.WriteString("\n[explorer]\n")
	w("", "follow_pinned", strconv.FormatBool(v.ExplorerFollowPinned))
	b.WriteString("\n[git]\n")
	w("", "follow_pinned", strconv.FormatBool(v.GitFollowPinned))
	if v.SidebarGroupByMachine {
		b.WriteString("\n[sidebar]\n")
		w("", "group_by_machine", strconv.FormatBool(v.SidebarGroupByMachine))
	}
	b.WriteString("\n[mux]\n")
	w("", "tmux", strconv.FormatBool(v.MuxTmux))
	w("", "zellij", strconv.FormatBool(v.MuxZellij))
	b.WriteString("\n[daemon]\n")
	w("", "enabled", strconv.FormatBool(v.DaemonEnabled))
	w("", "auto_resume", strconv.FormatBool(v.DaemonAutoResume))
	w("", "remote_auto_deploy", strconv.FormatBool(v.RemoteDaemonAutoDeploy))
	w("", "default_for_gui_tabs", strconv.FormatBool(v.DaemonDefaultForGUITabs))
	if v.DaemonWebCompanionAddr != "" {
		w("", "web_companion_addr", q(v.DaemonWebCompanionAddr))
	}
	b.WriteString("\n[resume]\n")
	w("", "strip_dangerous_flags", strconv.FormatBool(v.ResumeStripDangerousFlags))
	b.WriteString("\n[agent]\n")
	if v.DefaultAgent != "" {
		w("", "default", q(v.DefaultAgent))
	}
	if v.AgentWorkingSendMode != "" {
		w("", "working_send_mode", q(v.AgentWorkingSendMode))
	}
	w("", "idle_sleep_minutes", strconv.Itoa(v.AgentIdleSleepMinutes))
	w("", "expose_ui_mcp", strconv.FormatBool(v.AgentExposeUIMCP))
	if v.AgentExposeBrowserMCP {
		w("", "expose_browser_mcp", strconv.FormatBool(v.AgentExposeBrowserMCP))
	}
	b.WriteString("\n[voice]\n")
	w("", "enabled", strconv.FormatBool(v.VoiceEnabled))
	if v.VoiceSource != "" {
		w("", "source", q(v.VoiceSource))
	}
	if v.VoiceProvider != "" {
		w("", "provider", q(v.VoiceProvider))
	}
	if v.VoiceReleaseAction != "" {
		w("", "release_action", q(v.VoiceReleaseAction))
	}
	w("", "confirm_key", strconv.FormatBool(v.VoiceConfirmKey))
	if v.VoiceLanguage != "" {
		w("", "language", q(v.VoiceLanguage))
	}
	if v.VoiceHotwords != "" {
		w("", "hotwords", q(v.VoiceHotwords))
	}
	if v.VoiceDoubaoAppID != "" || v.VoiceDoubaoAccessKey != "" || v.VoiceDoubaoResourceID != "" || v.VoiceDoubaoEndpoint != "" {
		b.WriteString("\n[voice.doubao]\n")
		if v.VoiceDoubaoAppID != "" {
			w("", "app_id", q(v.VoiceDoubaoAppID))
		}
		if v.VoiceDoubaoAccessKey != "" {
			w("", "access_key", q(v.VoiceDoubaoAccessKey))
		}
		if v.VoiceDoubaoResourceID != "" {
			w("", "resource_id", q(v.VoiceDoubaoResourceID))
		}
		if v.VoiceDoubaoEndpoint != "" {
			w("", "endpoint", q(v.VoiceDoubaoEndpoint))
		}
	}
	if v.VoiceSiliconFlowAPIKey != "" || v.VoiceSiliconFlowBaseURL != "" || v.VoiceSiliconFlowModel != "" {
		b.WriteString("\n[voice.siliconflow]\n")
		if v.VoiceSiliconFlowAPIKey != "" {
			w("", "api_key", q(v.VoiceSiliconFlowAPIKey))
		}
		if v.VoiceSiliconFlowBaseURL != "" {
			w("", "base_url", q(v.VoiceSiliconFlowBaseURL))
		}
		if v.VoiceSiliconFlowModel != "" {
			w("", "model", q(v.VoiceSiliconFlowModel))
		}
	}
	if v.VoiceOpenAIAPIKey != "" || v.VoiceOpenAIBaseURL != "" || v.VoiceOpenAIModel != "" {
		b.WriteString("\n[voice.openai]\n")
		if v.VoiceOpenAIAPIKey != "" {
			w("", "api_key", q(v.VoiceOpenAIAPIKey))
		}
		if v.VoiceOpenAIBaseURL != "" {
			w("", "base_url", q(v.VoiceOpenAIBaseURL))
		}
		if v.VoiceOpenAIModel != "" {
			w("", "model", q(v.VoiceOpenAIModel))
		}
	}
	if v.VoiceLocalDir != "" || v.VoiceLocalThreads > 0 || !v.VoiceLocalUseITN {
		b.WriteString("\n[voice.local]\n")
		if v.VoiceLocalDir != "" {
			w("", "dir", q(v.VoiceLocalDir))
		}
		if v.VoiceLocalThreads > 0 {
			w("", "threads", strconv.Itoa(v.VoiceLocalThreads))
		}
		w("", "use_itn", strconv.FormatBool(v.VoiceLocalUseITN))
	}
	if v.VoicePolishEnabled || v.VoicePolishBaseURL != "" || v.VoicePolishAPIKey != "" || v.VoicePolishModel != "" {
		b.WriteString("\n[voice.polish]\n")
		w("", "enabled", strconv.FormatBool(v.VoicePolishEnabled))
		if v.VoicePolishBaseURL != "" {
			w("", "base_url", q(v.VoicePolishBaseURL))
		}
		if v.VoicePolishAPIKey != "" {
			w("", "api_key", q(v.VoicePolishAPIKey))
		}
		if v.VoicePolishModel != "" {
			w("", "model", q(v.VoicePolishModel))
		}
	}
	if v.VoiceRemoteBridgeCmd != "" {
		b.WriteString("\n[voice.remote]\n")
		w("", "bridge_cmd", q(v.VoiceRemoteBridgeCmd))
	}
	b.WriteString("\n[notifications]\n")
	w("", "enabled", strconv.FormatBool(v.Notifications.Enabled))
	w("", "on_approval", strconv.FormatBool(v.Notifications.OnApproval))
	w("", "on_turn_done", strconv.FormatBool(v.Notifications.OnTurnDone))
	w("", "on_error", strconv.FormatBool(v.Notifications.OnError))
	w("", "on_cli_agent", strconv.FormatBool(v.Notifications.OnCLIAgent))
	w("", "badge_count", strconv.FormatBool(v.Notifications.BadgeCount))
	w("", "sound", strconv.FormatBool(v.Notifications.Sound))
	if len(v.KeyOverrides) > 0 {
		b.WriteString("\n[keys]\n")
		for k, c := range v.KeyOverrides {
			fmt.Fprintf(&b, "%s = %s\n", k, q(c))
		}
	}
	if len(v.PaletteRecents) > 0 {
		b.WriteString("\n[palette]\n")
		qs := make([]string, len(v.PaletteRecents))
		for i, r := range v.PaletteRecents {
			qs[i] = q(r)
		}
		w("", "recents", "["+strings.Join(qs, ", ")+"]")
	}
	return b.String()
}
