// Package keymap holds the app's keybindings as data: each row an action
// id, a description, and the Windows/Linux default chord taken from
// Warp's sources (app/src/util/bindings.rs, app/src/workspace/mod.rs,
// app/src/pane_group/mod.rs). M3 will layer user overrides and the
// command palette over the same table.
package keymap

import (
	"fmt"
	"strings"

	"gotta/internal/i18n"

	"github.com/egoist/mygo/ui"
)

// Binding groups — the settings page sections the keybinding list by
// them: an action belongs to the surface it acts on.
const (
	GroupGeneral  = "general"
	GroupTabs     = "tabs"
	GroupPanes    = "panes"
	GroupEditor   = "editor"
	GroupTerminal = "terminal"
	GroupWindow   = "window"
)

// Groups is the settings page's section order.
var Groups = []string{GroupGeneral, GroupTabs, GroupPanes, GroupEditor, GroupTerminal, GroupWindow}

// Binding is one action's default keybinding.
type Binding struct {
	Action string // "tab:new"
	Desc   string
	Win    string // Windows/Linux chord, "" when unbound
	I18N   string // warp_i18n key for the description; "" keeps Desc
	// Group is the settings-page section the action lists under.
	Group string
	// Builtin chords show in settings but the terminal handles them
	// itself (copy needs "only with a selection" semantics): the app
	// must not claim them as shortcuts.
	Builtin bool
}

// Defaults are Warp's Windows/Linux keystrokes (see the source files
// above for the matches; bindings Warp gives only on macOS are "".
var Defaults = []Binding{
	{Action: "tab:new", Desc: "Create new tab", Win: "Ctrl+Shift+T", I18N: "workspace.binding.create_new_tab", Group: GroupTabs},
	{Action: "session:new", Desc: "New session", Win: "Ctrl+N", I18N: "gotta.newsession.title", Group: GroupTabs},
	{Action: "workspace:overview", Desc: "Open overview", Win: "Alt+O", I18N: "gotta.overview.title", Group: GroupGeneral},
	{Action: "workspace:activity-mode", Desc: "Toggle activity mode", Win: "Ctrl+.", I18N: "gotta.activity.toggle", Group: GroupGeneral},
	{Action: "agent:next-attention", Desc: "Next attention agent", Win: "Alt+A", I18N: "gotta.attention.next", Group: GroupGeneral},
	{Action: "pane:go-to", Desc: "Go to anything", Win: "Ctrl+P", I18N: "gotta.goto.title", Group: GroupGeneral},
	{Action: "session:close", Desc: "Close pane", Win: "Ctrl+Shift+W", I18N: "settings.keybinding.close_current_session", Group: GroupPanes},
	{Action: "tab:next", Desc: "Activate next tab", Win: "Ctrl+PageDown", I18N: "workspace.binding.activate_next_tab", Group: GroupTabs},
	{Action: "tab:prev", Desc: "Activate previous tab", Win: "Ctrl+PageUp", I18N: "workspace.binding.activate_prev_tab", Group: GroupTabs},
	{Action: "tab:1", Desc: "Activate tab 1", Win: "Ctrl+1", I18N: "workspace.binding.switch_tab_1", Group: GroupTabs},
	{Action: "tab:2", Desc: "Activate tab 2", Win: "Ctrl+2", I18N: "workspace.binding.switch_tab_2", Group: GroupTabs},
	{Action: "tab:3", Desc: "Activate tab 3", Win: "Ctrl+3", I18N: "workspace.binding.switch_tab_3", Group: GroupTabs},
	{Action: "tab:4", Desc: "Activate tab 4", Win: "Ctrl+4", I18N: "workspace.binding.switch_tab_4", Group: GroupTabs},
	{Action: "tab:5", Desc: "Activate tab 5", Win: "Ctrl+5", I18N: "workspace.binding.switch_tab_5", Group: GroupTabs},
	{Action: "tab:6", Desc: "Activate tab 6", Win: "Ctrl+6", I18N: "workspace.binding.switch_tab_6", Group: GroupTabs},
	{Action: "tab:7", Desc: "Activate tab 7", Win: "Ctrl+7", I18N: "workspace.binding.switch_tab_7", Group: GroupTabs},
	{Action: "tab:8", Desc: "Activate tab 8", Win: "Ctrl+8", I18N: "workspace.binding.switch_tab_8", Group: GroupTabs},
	{Action: "tab:last", Desc: "Activate last tab", Win: "Ctrl+9", I18N: "workspace.binding.switch_last_tab", Group: GroupTabs},
	{Action: "tab:move-left", Desc: "Move tab left", Win: "Ctrl+Shift+PageUp", I18N: "workspace.binding.move_tab_left", Group: GroupTabs},
	{Action: "tab:move-right", Desc: "Move tab right", Win: "Ctrl+Shift+PageDown", I18N: "workspace.binding.move_tab_right", Group: GroupTabs},
	{Action: "pane:split-right", Desc: "Split pane right", Win: "Ctrl+Shift+D", I18N: "settings.menu.split_pane_right", Group: GroupPanes},
	{Action: "pane:split-down", Desc: "Split pane down", Win: "Ctrl+Shift+E", I18N: "settings.menu.split_pane_down", Group: GroupPanes},
	{Action: "pane:split-left", Desc: "Split pane left", Win: "", I18N: "settings.menu.split_pane_left", Group: GroupPanes},
	{Action: "pane:split-up", Desc: "Split pane up", Win: "", I18N: "settings.menu.split_pane_up", Group: GroupPanes},
	{Action: "pane:focus-left", Desc: "Focus pane left", Win: "Ctrl+Alt+Left", I18N: "settings.keybinding.switch_panes_left", Group: GroupPanes},
	{Action: "pane:focus-right", Desc: "Focus pane right", Win: "Ctrl+Alt+Right", I18N: "settings.keybinding.switch_panes_right", Group: GroupPanes},
	{Action: "pane:focus-up", Desc: "Focus pane up", Win: "Ctrl+Alt+Up", I18N: "settings.keybinding.switch_panes_up", Group: GroupPanes},
	{Action: "pane:focus-down", Desc: "Focus pane down", Win: "Ctrl+Alt+Down", I18N: "settings.keybinding.switch_panes_down", Group: GroupPanes},
	{Action: "pane:next", Desc: "Activate next pane", Win: "Ctrl+Shift+]", I18N: "workspace.binding.activate_next_pane", Group: GroupPanes},
	{Action: "pane:prev", Desc: "Activate previous pane", Win: "Ctrl+Shift+[", I18N: "workspace.binding.activate_prev_pane", Group: GroupPanes},
	{Action: "pane:cycle-next", Desc: "Cycle next pane", Win: "Ctrl+Tab", Group: GroupPanes},
	{Action: "pane:cycle-prev", Desc: "Cycle previous pane", Win: "Ctrl+Shift+Tab", Group: GroupPanes},
	{Action: "pane:resize-left", Desc: "Move divider left", Win: "", I18N: "settings.keybinding.resize_pane_move_divider_left", Group: GroupPanes},
	{Action: "pane:resize-right", Desc: "Move divider right", Win: "", I18N: "settings.keybinding.resize_pane_move_divider_right", Group: GroupPanes},
	{Action: "pane:resize-up", Desc: "Move divider up", Win: "", I18N: "settings.keybinding.resize_pane_move_divider_up", Group: GroupPanes},
	{Action: "pane:resize-down", Desc: "Move divider down", Win: "", I18N: "settings.keybinding.resize_pane_move_divider_down", Group: GroupPanes},
	{Action: "pane:maximize", Desc: "Maximize pane", Win: "", I18N: "settings.keybinding.toggle_maximize_active_pane", Group: GroupPanes},
	{Action: "window:new", Desc: "New window", Win: "Ctrl+Shift+N", I18N: "workspace.binding.create_new_window", Group: GroupWindow},
	{Action: "window:close", Desc: "Close window", Win: "", I18N: "workspace.binding.close_window", Group: GroupWindow},
	{Action: "tab:rename", Desc: "Rename tab", Win: "", I18N: "workspace.binding.rename_current_tab", Group: GroupTabs},
	{Action: "tab:toggle-unread", Desc: "Toggle tab unread", Win: "Alt+U", I18N: "gotta.tab.toggle_unread", Group: GroupTabs},
	{Action: "command-palette", Desc: "Command palette", Win: "Ctrl+Shift+P", I18N: "workspace.binding.toggle_command_palette", Group: GroupGeneral},
	{Action: "settings:open", Desc: "Open settings", Win: "Ctrl+,", I18N: "workspace.binding.open_settings", Group: GroupGeneral},
	// Alt+1 is Warp's Windows/Linux toggle (util/bindings.rs:402-407).
	{Action: "explorer:toggle", Desc: "Toggle project explorer", Win: "Alt+1", I18N: "workspace.binding.toggle_project_explorer", Group: GroupGeneral},
	{Action: "git:toggle", Desc: "Toggle git panel", Win: "Alt+2", I18N: "gotta.git.toggle", Group: GroupGeneral},
	{Action: "perf:toggle", Desc: "Toggle performance panel", Win: "Alt+3", I18N: "gotta.perf.toggle", Group: GroupGeneral},
	{Action: "browser:open", Desc: "Open built-in browser", Win: "", I18N: "gotta.browser.open", Group: GroupGeneral},
	{Action: "browser:split-right", Desc: "Open browser to the side", Win: "", I18N: "gotta.browser.open_side", Group: GroupGeneral},
	// Ctrl+S saves the editor's file (Warp's code editor save).
	{Action: "editor:save", Desc: "Save file", Win: "Ctrl+S", I18N: "gotta.editor.save", Group: GroupEditor},
	// Batch B: terminal actions (util/bindings.rs keystrokes).
	{Action: "terminal:copy", Desc: "Copy", Win: "Ctrl+C", I18N: "common.copy", Group: GroupTerminal, Builtin: true},
	{Action: "terminal:paste", Desc: "Paste", Win: "Ctrl+V", I18N: "terminal.menu.paste", Group: GroupTerminal, Builtin: true},
	{Action: "terminal:find", Desc: "Find in terminal", Win: "Ctrl+Shift+F", I18N: "terminal.keybinding.find_in_terminal", Group: GroupTerminal},
	{Action: "terminal:copy-mode", Desc: "Toggle copy mode", Win: "Ctrl+Shift+M", I18N: "gotta.copymode.toggle", Group: GroupTerminal},
	{Action: "terminal:reset", Desc: "Reset terminal state", Win: "", I18N: "terminal.menu.reset_terminal", Group: GroupTerminal},
	{Action: "session:reopen", Desc: "Reopen closed session", Win: "Ctrl+Alt+T", I18N: "workspace.new_session.reopen_closed_session", Group: GroupTabs},
	{Action: "file:open-palette", Desc: "Toggle Files Palette", Win: "Ctrl+Shift+O", I18N: "workspace.binding.toggle_files_palette", Group: GroupGeneral},
	{Action: "editor:goto-line", Desc: "Go to line", Win: "Ctrl+G", I18N: "gotta.editor.goto_line", Group: GroupEditor},
	{Action: "editor:goto-definition", Desc: "Go to definition", Win: "F12", I18N: "gotta.editor.goto_definition", Group: GroupEditor},
	{Action: "editor:peek-definition", Desc: "Peek definition", Win: "Alt+F12", I18N: "gotta.editor.peek_definition", Group: GroupEditor},
	{Action: "editor:goto-type-definition", Desc: "Go to type definition", Win: "", I18N: "gotta.editor.goto_type_definition", Group: GroupEditor},
	{Action: "editor:goto-implementation", Desc: "Go to implementation", Win: "Ctrl+F12", I18N: "gotta.editor.goto_implementation", Group: GroupEditor},
	{Action: "editor:find-references", Desc: "Find references", Win: "Shift+F12", I18N: "gotta.editor.find_references", Group: GroupEditor},
	{Action: "editor:call-hierarchy", Desc: "Show call hierarchy", Win: "Shift+Alt+H", I18N: "gotta.editor.call_hierarchy", Group: GroupEditor},
	{Action: "editor:type-hierarchy", Desc: "Show type hierarchy", Win: "", I18N: "gotta.editor.type_hierarchy", Group: GroupEditor},
	{Action: "editor:navigate-back", Desc: "Navigate back", Win: "Alt+Left", I18N: "gotta.editor.navigate_back", Group: GroupEditor},
	{Action: "editor:navigate-forward", Desc: "Navigate forward", Win: "Alt+Right", I18N: "gotta.editor.navigate_forward", Group: GroupEditor},
	{Action: "editor:workspace-symbols", Desc: "Go to symbol in workspace", Win: "Ctrl+T", I18N: "gotta.editor.workspace_symbols", Group: GroupEditor},
	{Action: "editor:rename-symbol", Desc: "Rename symbol", Win: "F2", I18N: "gotta.editor.rename_symbol", Group: GroupEditor},
	{Action: "editor:code-actions", Desc: "Code actions / Quick fix", Win: "Alt+Enter", I18N: "gotta.editor.code_actions", Group: GroupEditor},
	{Action: "editor:format", Desc: "Format document", Win: "Shift+Alt+F", I18N: "gotta.editor.format_document", Group: GroupEditor},
	{Action: "editor:document-symbols", Desc: "Go to symbol in file", Win: "Ctrl+Alt+O", I18N: "gotta.editor.document_symbols", Group: GroupEditor},
	{Action: "editor:next-diagnostic", Desc: "Next problem", Win: "F8", I18N: "gotta.editor.next_diagnostic", Group: GroupEditor},
	{Action: "editor:prev-diagnostic", Desc: "Previous problem", Win: "Shift+F8", I18N: "gotta.editor.prev_diagnostic", Group: GroupEditor},
	{Action: "editor:toggle-problems", Desc: "Toggle problems panel", Win: "Ctrl+Alt+M", I18N: "gotta.editor.toggle_problems", Group: GroupEditor},
	{Action: "editor:toggle-outline", Desc: "Toggle symbol outline", Win: "", I18N: "gotta.editor.toggle_outline", Group: GroupEditor},
	{Action: "editor:toggle-side-outline", Desc: "Toggle side outline rail", Win: "", I18N: "gotta.editor.toggle_side_outline", Group: GroupEditor},
	{Action: "editor:toggle-inlay-hints", Desc: "Toggle inlay hints", Win: "", I18N: "gotta.editor.toggle_inlay_hints", Group: GroupEditor},
	{Action: "editor:split-right", Desc: "Open to the side", Win: "", I18N: "gotta.editor.split_right", Group: GroupEditor},
	{Action: "editor:fold-all", Desc: "Fold all code blocks", Win: "", I18N: "gotta.editor.fold_all", Group: GroupEditor},
	{Action: "editor:unfold-all", Desc: "Unfold all code blocks", Win: "", I18N: "gotta.editor.unfold_all", Group: GroupEditor},
	{Action: "editor:fold-imports", Desc: "Fold imports", Win: "", I18N: "gotta.editor.fold_imports", Group: GroupEditor},
	{Action: "editor:toggle-word-wrap", Desc: "Toggle word wrap", Win: "", I18N: "gotta.editor.toggle_word_wrap", Group: GroupEditor},
	{Action: "editor:restart-lsp", Desc: "Restart language server", Win: "", I18N: "gotta.editor.restart_lsp", Group: GroupEditor},
	{Action: "project:search", Desc: "Search in project", Win: "Ctrl+Alt+F", I18N: "gotta.project.search", Group: GroupGeneral},
	{Action: "project:run-task", Desc: "Run project task", Win: "Ctrl+Shift+B", I18N: "gotta.project.run_task", Group: GroupGeneral},
	{Action: "app:check-updates", Desc: "Check for updates", Win: "", I18N: "gotta.update.check", Group: GroupGeneral},
}

// Label is the binding's description in the active language.
func (b Binding) Label() string {
	if b.I18N != "" {
		if s := i18n.T(b.I18N); s != b.I18N {
			return s
		}
	}
	return b.Desc
}

// Chord parses "Ctrl+Shift+T" — or a bare key like "PageUp" — into
// modifiers and a key.
func Chord(s string) (ui.Modifiers, ui.Key, error) {
	var mods ui.Modifiers
	parts := strings.Split(s, "+")
	name := parts[len(parts)-1]
	for _, m := range parts[:len(parts)-1] {
		switch strings.ToLower(m) {
		case "ctrl":
			mods |= ui.Ctrl
		case "alt":
			mods |= ui.Alt
		case "shift":
			mods |= ui.Shift
		case "win", "meta":
			mods |= ui.Super
		default:
			return 0, 0, fmt.Errorf("keymap: unknown modifier %q", m)
		}
	}
	key, ok := keys[strings.ToLower(name)]
	if !ok {
		return 0, 0, fmt.Errorf("keymap: unknown key %q", name)
	}
	return mods, key, nil
}

var keys = map[string]ui.Key{
	"enter": ui.KeyEnter, "return": ui.KeyEnter,
	"tab": ui.KeyTab, "space": ui.KeySpace, "backspace": ui.KeyBackspace,
	"delete": ui.KeyDelete, "escape": ui.KeyEscape, "esc": ui.KeyEscape,
	"pageup": ui.KeyPageUp, "pagedown": ui.KeyPageDown,
	"home": ui.KeyHome, "end": ui.KeyEnd,
	"left": ui.KeyLeft, "right": ui.KeyRight, "up": ui.KeyUp, "down": ui.KeyDown,
	"[": ui.KeyBracketLeft, "]": ui.KeyBracketRight,
	"`": ui.KeyBackquote, "-": ui.KeyMinus, "=": ui.KeyEqual,
	";": ui.KeySemicolon, "'": ui.KeyQuote, ",": ui.KeyComma, ".": ui.KeyPeriod,
	"/": ui.KeySlash, "\\": ui.KeyBackslash,
	"0": ui.Key0, "1": ui.Key1, "2": ui.Key2, "3": ui.Key3, "4": ui.Key4,
	"5": ui.Key5, "6": ui.Key6, "7": ui.Key7, "8": ui.Key8, "9": ui.Key9,
	"a": ui.KeyA, "b": ui.KeyB, "c": ui.KeyC, "d": ui.KeyD, "e": ui.KeyE,
	"f": ui.KeyF, "g": ui.KeyG, "h": ui.KeyH, "i": ui.KeyI, "j": ui.KeyJ,
	"k": ui.KeyK, "l": ui.KeyL, "m": ui.KeyM, "n": ui.KeyN, "o": ui.KeyO,
	"p": ui.KeyP, "q": ui.KeyQ, "r": ui.KeyR, "s": ui.KeyS, "t": ui.KeyT,
	"u": ui.KeyU, "v": ui.KeyV, "w": ui.KeyW, "x": ui.KeyX, "y": ui.KeyY,
	"z": ui.KeyZ,
	"f1": ui.KeyF1, "f2": ui.KeyF2, "f3": ui.KeyF3, "f4": ui.KeyF4,
	"f5": ui.KeyF5, "f6": ui.KeyF6, "f7": ui.KeyF7, "f8": ui.KeyF8,
	"f9": ui.KeyF9, "f10": ui.KeyF10, "f11": ui.KeyF11, "f12": ui.KeyF12,
}

// Display renders a "Ctrl+Shift+T" chord for a chip, or "" when unbound.
func Display(chord string) string { return chord }
