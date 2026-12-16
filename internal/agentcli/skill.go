package agentcli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const skillVersionMarker = "<!-- gotta-skill-v1 -->"

// SkillSetupOptions configures SetupSkills.
type SkillSetupOptions struct {
	Agents    []string // empty or ["all"] installs all catalog agents with a SkillRelPath
	DryRun    bool
	Uninstall bool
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
	Agent  string `json:"agent"`
	Name   string `json:"name"`
	Path   string `json:"path"`
	Action string `json:"action"` // "installed", "updated", "unchanged", "removed", "absent"
}

// GottaSkillMarkdown returns the Rex-style SKILL.md content teaching external
// CLI agents how to drive Gotta's persistent multiplexer programmatically.
func GottaSkillMarkdown() string {
	return `---
name: gotta
description: Programmatically control persistent local and remote Gotta terminal panes, splits, builds, tests, and logs via the gotta CLI without screen scraping.
---
` + skillVersionMarker + `

# Gotta Terminal Control Skill

You are running inside **Gotta**, a persistent terminal multiplexer. Your environment exposes:
- ` + "`$GOTTA_PANE`" + ` — current pane ID
- ` + "`$GOTTA_SESSION`" + ` — current session ID
- ` + "`$GOTTA_HOST`" + ` — host label (` + "`local`" + ` or SSH host)
- ` + "`$GOTTA_SERVER`" + ` — daemon address

Use the ` + "`gotta`" + ` CLI (pass ` + "`--json`" + ` for structured output, or ` + "`-S <host>`" + ` to target a remote SSH daemon) instead of running blocking interactive servers inside your own chat loop.

## Core Agent Workflow

1. **Run a command in a labeled split pane** (opens live in the GUI if attached, runs in the daemon otherwise):
   ` + "```sh" + `
   gotta run --label tests --split below --focus=false --keep-open -- go test ./...
   ` + "```" + `
2. **Wait for a background task to exit and check its exit code**:
   ` + "```sh" + `
   gotta wait tests
   ` + "```" + `
3. **Read plain-text screen and scrollback output cleanly**:
   ` + "```sh" + `
   gotta capture tests --lines 80 --trim
   ` + "```" + `
4. **Interact with long-lived servers or REPLs**:
   ` + "```sh" + `
   gotta run --label dev --split right --focus=false -- npm run dev
   gotta capture dev --lines 40 --trim
   gotta send-key dev Ctrl+C
   gotta kill dev
   ` + "```" + `

## Reference Commands
- ` + "`gotta ls [--json]`" + ` — list running & background panes with labels, CWDs, PIDs, and OSC 7501 status
- ` + "`gotta inspect <target> [--json]`" + ` — inspect one pane by ID or label
- ` + "`gotta split [--split right|below] [--label NAME]`" + ` — split next to ` + "`$GOTTA_PANE`" + `
- ` + "`gotta send <target> <text> [--enter]`" + ` — send text/input to a pane
- ` + "`gotta send-key <target> <Enter|Ctrl+C|Esc|...>`" + ` — send named keys
- ` + "`gotta rename <target> <new-label>`" + ` — assign or change a pane label
- ` + "`gotta resume list`" + ` — inspect saved OSC 7577 resumable programs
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

// SetupSkills installs, updates, or uninstalls Gotta's SKILL.md for the
// requested agents under homeDir.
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
			if readErr != nil {
				results = append(results, SkillResult{Agent: p.ID, Name: p.Name, Path: target, Action: "absent"})
				continue
			}
			if !opts.DryRun {
				if err := os.Remove(target); err != nil {
					return results, err
				}
				_ = os.Remove(filepath.Dir(target)) // prune empty gotta/ subdir if empty
			}
			results = append(results, SkillResult{Agent: p.ID, Name: p.Name, Path: target, Action: "removed"})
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
		results = append(results, SkillResult{Agent: p.ID, Name: p.Name, Path: target, Action: action})
	}
	return results, nil
}

func resolveHomeDir(homeDir string) string {
	if strings.TrimSpace(homeDir) != "" {
		return homeDir
	}
	h, _ := os.UserHomeDir()
	return h
}
