package agentcli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	skillVersionMarker       = "<!-- gotta-skill-v2 -->"
	claudeSessionHookMarker  = "# gotta-session-start-hook"
	claudeSessionHookCommand = `sh -c '[ -n "$GOTTA_PANE" ] && printf "Gotta terminal context: GOTTA_PANE=%s GOTTA_SESSION=%s GOTTA_HOST=%s GOTTA_SERVER=%s\n" "$GOTTA_PANE" "$GOTTA_SESSION" "$GOTTA_HOST" "$GOTTA_SERVER" || true' ` + claudeSessionHookMarker
)

// SkillSetupOptions configures SetupSkills.
type SkillSetupOptions struct {
	Agents         []string // empty or ["all"] installs all catalog agents with a SkillRelPath
	DryRun         bool
	Uninstall      bool
	SkipClaudeHook bool // when true, do not touch ~/.claude/settings.json SessionStart hook
}

// SkillTargetStatus describes the on-disk state of one agent's Gotta skill file.
type SkillTargetStatus struct {
	Agent     string `json:"agent"`
	Name      string `json:"name"`
	Path      string `json:"path"`
	Installed bool   `json:"installed"`
	Current   bool   `json:"current"`
}

// SkillResult reports what SetupSkills did (or would do under DryRun) per agent.
type SkillResult struct {
	Agent      string `json:"agent"`
	Name       string `json:"name"`
	Path       string `json:"path"`
	Action     string `json:"action"` // "installed", "updated", "unchanged", "removed", "absent"
	HookAction string `json:"hook_action,omitempty"`
	HookPath   string `json:"hook_path,omitempty"`
}

// GottaSkillMarkdown returns the Rex-style SKILL.md content teaching external
// CLI agents how to drive Gotta's persistent multiplexer programmatically.
func GottaSkillMarkdown() string {
	return `---
name: gotta
description: Programmatically control persistent local and remote Gotta terminal panes, splits, structured agents, builds, tests, port forwards, and logs via the gotta / gotta-cli CLI without screen scraping.
---
` + skillVersionMarker + `

# Gotta Terminal Control Skill

You are running inside **Gotta**, a persistent client-server terminal multiplexer with Rex-parity programmatic control. Your environment exposes:
- ` + "`$GOTTA_PANE`" + ` — current pane ID
- ` + "`$GOTTA_SESSION`" + ` — current session ID
- ` + "`$GOTTA_HOST`" + ` — host label (` + "`local`" + ` or SSH host)
- ` + "`$GOTTA_SERVER`" + ` — daemon address
- ` + "`$GOTTA_AGENT`" + ` — structured agent ID (when running as a daemon-hosted structured agent)

> **Windows binary note**: On Windows, prefer ` + "`gotta-cli`" + ` (console-subsystem binary ideal for scripts, pipes, and non-interactive subshells) when available; ` + "`gotta`" + ` also dispatches all CLI subcommands identically.

Global flags: ` + "`-S/--server <host>`" + ` (target local or SSH daemon), ` + "`--state-dir <dir>`" + `, ` + "`--json`" + ` (machine-readable output), ` + "`-q`" + ` (IDs only), ` + "`--all`" + `.

## Exit Codes
- ` + "`0`" + `: success
- ` + "`1`" + `: command failure or ` + "`wait --for`" + ` timeout
- ` + "`2`" + `: usage / invalid argument error
- ` + "`3`" + `: target pane / session / agent not found or ambiguous
- ` + "`4`" + `: daemon unreachable
- ` + "`130`" + `: interrupted (SIGINT)
- ` + "`wait`" + ` and ` + "`run --wait`" + ` exit with the child process's actual exit status.

## Core Agent Workflows

1. **Run a build/test in a labeled split pane** (opens live in GUI if attached, runs persistently in daemon otherwise):
   ` + "```sh" + `
   gotta run --label tests --split below --ratio 0.35 --focus=false --keep-open -- go test ./...
   gotta wait tests --for 5m --json
   gotta capture tests --lines 80 --trim --unwrap
   ` + "```" + `
2. **Wait for output patterns or OSC 7501 agent status transitions**:
   ` + "```sh" + `
   gotta wait dev --pattern "listening on :[0-9]+" --for 30s
   gotta wait worker --status done,blocked,error --for 10m --json
   ` + "```" + `
3. **Drive interactive prompts, REPLs, and sibling coding agents**:
   ` + "```sh" + `
   gotta send worker "Summarize the failing test and propose a minimal fix." --submit
   gotta send-key worker Ctrl+C
   gotta capture worker --format text --trim --lines 60
   gotta capture worker --format vt --lines 40
   ` + "```" + `
4. **Stream live events (NDJSON)**:
   ` + "```sh" + `
   gotta events --json
   gotta events -s default --json
   gotta events --all --json
   ` + "```" + `
5. **Control daemon-hosted structured agents**:
   ` + "```sh" + `
   gotta agent ls --json
   gotta agent inspect <id> --json
   gotta agent send <id> "Run unit tests and report findings"
   gotta agent approve <id> allow
   gotta agent stop <id>
   gotta agent rename <id> "PR reviewer"
   gotta agent kill <id>
   gotta agent run codex --split right --label reviewer --prompt "Review git diff"
   ` + "```" + `

## Layout, UI, Remote & Introspection Commands
- ` + "`gotta ls [-q] [--session <s|label>] [--json]`" + ` — list panes with OSC 7501 status & OSC 9;4 progress
- ` + "`gotta new [label] [--cwd DIR] [--shell SHELL] [--session S]`" + ` — create persistent shell pane
- ` + "`gotta split [--split left|right|above|below] [--ratio 0.1..0.9] [--env K=V] [--shell SHELL|none] [--wait] [--for DUR] [-- cmd...]`" + `
- ` + "`gotta inspect <target> [--json]`" + ` — inspect pane metadata, OSC 7501 hierarchy, progress, and OSC 7577 resume
- ` + "`gotta focus <pane|next|prev|left|right|up|down>`" + ` — focus pane or direction in attached GUI
- ` + "`gotta zoom [--on|--off] [pane]`" + ` — toggle or set pane zoom
- ` + "`gotta swap <pane1> <pane2>`" + ` — swap two panes
- ` + "`gotta resize <pane> <cols> <rows>`" + ` — resize a pane PTY & screen buffer
- ` + "`gotta rename [--session] <target> <new-label>`" + ` / ` + "`gotta kill [--session] <target>`" + `
- ` + "`gotta notify <title> [body]`" + ` — send a desktop notification via attached GUI
- ` + "`gotta open <url|path>`" + ` — open URL or file path on the attached client
- ` + "`gotta whoami [--json]`" + ` — print current server, host, session, pane, agent, and version context
- ` + "`gotta resume [list|all|<id>|clear [id]]`" + ` — inspect or policy-restore saved OSC 7577 programs
- ` + "`gotta api list | describe <method> | call <method> [json-args]`" + ` — self-documenting daemon RPC introspection
- ` + "`gotta hosts ls | check [host...]`" + ` — list ` + "`~/.ssh/config`" + ` hosts and verify SSH/daemon reachability
- ` + "`gotta forward -L [bind:]port:host:port -S <ssh-host>`" + ` / ` + "`gotta forward open <port> -S <ssh-host>`" + ` — auto-reconnecting port forwarding
- ` + "`gotta server status|start|stop|logs|connect <host>|install <ssh-host>`" + `
- ` + "`gotta skill status|show|setup [--agent all|<csv>] [--server <ssh-host>] [--dry-run] [--uninstall]`" + `
`
}

// SkillStatus returns the installation status of Gotta's SKILL.md for every
// catalog preset that defines a skill path under homeDir.
func SkillStatus(homeDir string) []SkillTargetStatus {
	home := resolveHomeDir(homeDir)
	want := GottaSkillMarkdown()
	var out []SkillTargetStatus
	for _, p := range Catalog() {
		if p.SkillRelPath == "" {
			continue
		}
		target := filepath.Join(home, filepath.FromSlash(p.SkillRelPath))
		raw, err := os.ReadFile(target)
		installed := err == nil
		cur := installed && string(raw) == want
		out = append(out, SkillTargetStatus{
			Agent:     p.ID,
			Name:      p.Name,
			Path:      target,
			Installed: installed,
			Current:   cur,
		})
	}
	return out
}

// ClaudeSessionHookStatus inspects ~/.claude/settings.json under homeDir and
// reports whether Gotta's Claude Code SessionStart context hook is installed
// and up to date.
func ClaudeSessionHookStatus(homeDir string) (installed bool, current bool, path string) {
	home := resolveHomeDir(homeDir)
	path = filepath.Join(home, ".claude", "settings.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		return false, false, path
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return false, false, path
	}
	hooksMap, ok := root["hooks"].(map[string]any)
	if !ok {
		return false, false, path
	}
	entries, ok := hooksMap["SessionStart"].([]any)
	if !ok {
		return false, false, path
	}
	for _, ent := range entries {
		m, ok := ent.(map[string]any)
		if !ok {
			continue
		}
		hlist, ok := m["hooks"].([]any)
		if !ok {
			continue
		}
		for _, item := range hlist {
			hm, ok := item.(map[string]any)
			if !ok {
				continue
			}
			cmd, _ := hm["command"].(string)
			if strings.Contains(cmd, claudeSessionHookMarker) {
				return true, cmd == claudeSessionHookCommand, path
			}
		}
	}
	return false, false, path
}

// SetupSkills installs, updates, or uninstalls Gotta's SKILL.md for the
// requested agents under homeDir. When Claude Code is included (and
// SkipClaudeHook is false), it also non-destructively merges or removes
// Gotta's SessionStart context hook in ~/.claude/settings.json.
func SetupSkills(homeDir string, opts SkillSetupOptions) ([]SkillResult, error) {
	home := resolveHomeDir(homeDir)
	if home == "" {
		return nil, fmt.Errorf("agentcli: cannot determine home directory")
	}

	selected := map[string]bool{}
	all := len(opts.Agents) == 0
	for _, a := range opts.Agents {
		id := strings.ToLower(strings.TrimSpace(a))
		if id == "" || id == "all" {
			all = true
			continue
		}
		selected[id] = true
	}

	content := GottaSkillMarkdown()
	var results []SkillResult

	for _, p := range Catalog() {
		if p.SkillRelPath == "" {
			continue
		}
		if !all && !selected[p.ID] {
			continue
		}
		target := filepath.Join(home, filepath.FromSlash(p.SkillRelPath))
		existing, readErr := os.ReadFile(target)

		if opts.Uninstall {
			res := SkillResult{Agent: p.ID, Name: p.Name, Path: target}
			if readErr != nil {
				res.Action = "absent"
			} else {
				if !opts.DryRun {
					if err := os.Remove(target); err != nil {
						return results, err
					}
					_ = os.Remove(filepath.Dir(target)) // prune empty gotta/ subdir if empty
				}
				res.Action = "removed"
			}
			if p.ID == "claude" && !opts.SkipClaudeHook {
				hAct, hPath, herr := syncClaudeSessionHook(home, true, opts.DryRun)
				if herr != nil {
					return results, herr
				}
				res.HookAction = hAct
				res.HookPath = hPath
			}
			results = append(results, res)
			continue
		}

		action := "installed"
		if readErr == nil {
			if string(existing) == content {
				action = "unchanged"
			} else {
				action = "updated"
			}
		}
		if !opts.DryRun && action != "unchanged" {
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return results, err
			}
			if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
				return results, err
			}
		}
		res := SkillResult{Agent: p.ID, Name: p.Name, Path: target, Action: action}
		if p.ID == "claude" && !opts.SkipClaudeHook {
			hAct, hPath, herr := syncClaudeSessionHook(home, false, opts.DryRun)
			if herr != nil {
				return results, herr
			}
			res.HookAction = hAct
			res.HookPath = hPath
		}
		results = append(results, res)
	}
	return results, nil
}

// UninstallPosixSkillsScript builds a POSIX sh script that removes Gotta's
// SKILL.md files for the requested agents under $HOME.
func UninstallPosixSkillsScript(agents []string) string {
	sel := map[string]bool{}
	all := len(agents) == 0
	for _, a := range agents {
		id := strings.ToLower(strings.TrimSpace(a))
		if id == "" || id == "all" {
			all = true
			continue
		}
		sel[id] = true
	}
	var b strings.Builder
	b.WriteString("set -e\n")
	for _, p := range Catalog() {
		if p.SkillRelPath == "" {
			continue
		}
		if !all && !sel[p.ID] {
			continue
		}
		target := `"$HOME/` + p.SkillRelPath + `"`
		dir := `"$HOME/` + p.SkillRelPath[:strings.LastIndex(p.SkillRelPath, "/")] + `"`
		b.WriteString("rm -f " + target + "\n")
		b.WriteString("rmdir " + dir + " 2>/dev/null || true\n")
	}
	return b.String()
}

func syncClaudeSessionHook(home string, uninstall, dryRun bool) (action string, settingsPath string, err error) {
	settingsPath = filepath.Join(home, ".claude", "settings.json")
	raw, readErr := os.ReadFile(settingsPath)
	existed := readErr == nil

	var root map[string]any
	if existed {
		trimmed := strings.TrimSpace(string(raw))
		if trimmed == "" {
			root = map[string]any{}
		} else if err := json.Unmarshal(raw, &root); err != nil {
			// Never destroy malformed user settings.json; skip hook cleanly.
			return "skipped", settingsPath, nil
		}
	} else {
		if uninstall {
			return "absent", settingsPath, nil
		}
		root = map[string]any{}
	}

	var hooksMap map[string]any
	if rawHooks, ok := root["hooks"]; ok {
		if hm, ok := rawHooks.(map[string]any); ok {
			hooksMap = hm
		}
	}
	if hooksMap == nil {
		if uninstall {
			return "absent", settingsPath, nil
		}
		hooksMap = map[string]any{}
	}

	var startList []any
	if rawStart, ok := hooksMap["SessionStart"]; ok {
		if sl, ok := rawStart.([]any); ok {
			startList = sl
		}
	}

	if uninstall {
		removed := false
		kept := make([]any, 0, len(startList))
		for _, ent := range startList {
			m, ok := ent.(map[string]any)
			if !ok {
				kept = append(kept, ent)
				continue
			}
			hlist, ok := m["hooks"].([]any)
			if !ok {
				kept = append(kept, ent)
				continue
			}
			keptHooks := make([]any, 0, len(hlist))
			for _, item := range hlist {
				hm, ok := item.(map[string]any)
				if ok {
					if cmd, _ := hm["command"].(string); strings.Contains(cmd, claudeSessionHookMarker) {
						removed = true
						continue
					}
				}
				keptHooks = append(keptHooks, item)
			}
			if len(keptHooks) > 0 {
				m["hooks"] = keptHooks
				kept = append(kept, m)
			} else if !removed {
				kept = append(kept, ent)
			}
		}
		if !removed {
			return "absent", settingsPath, nil
		}
		if len(kept) == 0 {
			delete(hooksMap, "SessionStart")
		} else {
			hooksMap["SessionStart"] = kept
		}
		if len(hooksMap) == 0 {
			delete(root, "hooks")
		} else {
			root["hooks"] = hooksMap
		}
		if !dryRun {
			if err := writeJSONFile(settingsPath, root); err != nil {
				return "", settingsPath, err
			}
		}
		return "removed", settingsPath, nil
	}

	// Install or update.
	found := false
	changed := false
	for _, ent := range startList {
		m, ok := ent.(map[string]any)
		if !ok {
			continue
		}
		hlist, ok := m["hooks"].([]any)
		if !ok {
			continue
		}
		for _, item := range hlist {
			hm, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if cmd, _ := hm["command"].(string); strings.Contains(cmd, claudeSessionHookMarker) {
				found = true
				if cmd != claudeSessionHookCommand {
					hm["type"] = "command"
					hm["command"] = claudeSessionHookCommand
					changed = true
				}
			}
		}
	}

	if found && !changed {
		return "unchanged", settingsPath, nil
	}
	if !found {
		startList = append(startList, map[string]any{
			"matcher": "",
			"hooks": []any{
				map[string]any{
					"type":    "command",
					"command": claudeSessionHookCommand,
				},
			},
		})
		action = "installed"
	} else {
		action = "updated"
	}
	hooksMap["SessionStart"] = startList
	root["hooks"] = hooksMap

	if !dryRun {
		if err := writeJSONFile(settingsPath, root); err != nil {
			return "", settingsPath, err
		}
	}
	return action, settingsPath, nil
}

func writeJSONFile(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return os.WriteFile(path, b, 0o644)
}

func resolveHomeDir(homeDir string) string {
	if strings.TrimSpace(homeDir) != "" {
		return homeDir
	}
	h, _ := os.UserHomeDir()
	return h
}
