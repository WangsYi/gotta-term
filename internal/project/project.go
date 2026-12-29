// Package project provides a standalone, VFS-backed Project Management engine
// for Gotta. It handles ecosystem detection (C#/.NET, Python, Go, Rust, plus
// custom registered analyzers), persistent project registry management,
// project-wide concurrent search, and safe VFS file operations with zero UI
// dependencies.
package project

import (
	"crypto/sha256"
	"encoding/hex"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// TargetLocal is the canonical TargetID for projects located on the host machine.
const TargetLocal = "local"

// Kind identifies a project ecosystem. It is an open string type so future
// or third-party analyzers can introduce new kinds freely.
type Kind string

const (
	KindCSharp  Kind = "csharp"
	KindPython  Kind = "python"
	KindGo      Kind = "go"
	KindRust    Kind = "rust"
	KindGeneric Kind = "generic"
)

// Label returns a human-readable display name for built-in project kinds.
func (k Kind) Label() string {
	switch k {
	case KindCSharp:
		return "C# / .NET"
	case KindPython:
		return "Python"
	case KindGo:
		return "Go"
	case KindRust:
		return "Rust"
	case KindGeneric, "":
		return "Generic"
	default:
		s := string(k)
		if len(s) == 0 {
			return "Generic"
		}
		return strings.ToUpper(s[:1]) + s[1:]
	}
}

// SubProjectKind identifies the kind of sub-project or module within a project.
type SubProjectKind string

const (
	SubProjectCSProj  SubProjectKind = "csproj"
	SubProjectGoMod   SubProjectKind = "gomod"
	SubProjectCrate   SubProjectKind = "crate"
	SubProjectPackage SubProjectKind = "package"
	SubProjectFolder  SubProjectKind = "folder"
)

// TaskKind categorizes runnable project tasks.
type TaskKind string

const (
	TaskBuild   TaskKind = "build"
	TaskTest    TaskKind = "test"
	TaskRun     TaskKind = "run"
	TaskFormat  TaskKind = "format"
	TaskLint    TaskKind = "lint"
	TaskRestore TaskKind = "restore"
	TaskClean   TaskKind = "clean"
	TaskCustom  TaskKind = "custom"
)

// Project represents a managed project rooted on a local, WSL, or remote SSH filesystem.
type Project struct {
	ID               string            `json:"id"`
	Name             string            `json:"name"`
	RootPath         string            `json:"root_path"`
	TargetID         string            `json:"target_id"`
	Kind             Kind              `json:"kind"`
	KindLabel        string            `json:"kind_label,omitempty"`
	SolutionFile     string            `json:"solution_file,omitempty"`
	Solutions        []string          `json:"solutions,omitempty"`
	SubProjects      []SubProject      `json:"sub_projects,omitempty"`
	Tasks            []Task            `json:"tasks,omitempty"`
	Environments     []Environment     `json:"environments,omitempty"`
	ActiveSubProject string            `json:"active_sub_project,omitempty"`
	ActiveEnv        string            `json:"active_env,omitempty"`
	Pinned           bool              `json:"pinned,omitempty"`
	LastOpenedAt     time.Time         `json:"last_opened_at,omitempty"`
	CustomTasks      []Task            `json:"custom_tasks,omitempty"`
	Metadata         map[string]string `json:"metadata,omitempty"`
}

// SubProject describes a nested project, module, crate, or package inside a Project.
type SubProject struct {
	ID              string         `json:"id"`
	Name            string         `json:"name"`
	Path            string         `json:"path"` // forward-slash path relative to project root
	Kind            SubProjectKind `json:"kind"`
	TargetFramework string         `json:"target_framework,omitempty"`
	Version         string         `json:"version,omitempty"`
	OutputType      string         `json:"output_type,omitempty"` // e.g. "Exe", "Library", "Test"
	Dependencies    []string       `json:"dependencies,omitempty"`
	ProjectRefs     []string       `json:"project_refs,omitempty"`
}

// Task describes a build, test, run, format, lint, restore, clean, or custom command.
type Task struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Kind       TaskKind          `json:"kind"`
	Command    string            `json:"command"`
	Args       []string          `json:"args,omitempty"`
	Cwd        string            `json:"cwd,omitempty"` // relative to project root ("" or "." = root)
	Env        map[string]string `json:"env,omitempty"`
	SubProject string            `json:"sub_project,omitempty"`
}

// CommandLine formats Command and Args as a shell-friendly display string.
func (t Task) CommandLine() string {
	parts := make([]string, 0, 1+len(t.Args))
	if t.Command != "" {
		parts = append(parts, quoteArg(t.Command))
	}
	for _, a := range t.Args {
		parts = append(parts, quoteArg(a))
	}
	return strings.Join(parts, " ")
}

func quoteArg(s string) string {
	if s == "" {
		return `""`
	}
	if !strings.ContainsAny(s, " \t\n\"'") {
		return s
	}
	return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
}

// Environment describes a selectable runtime or build environment for a project,
// such as a Python virtualenv, a .NET target framework, a Go toolchain, or a Cargo profile.
type Environment struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	Kind    string            `json:"kind,omitempty"`
	Path    string            `json:"path,omitempty"`
	Version string            `json:"version,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	Default bool              `json:"default,omitempty"`
}

// Analysis holds the auto-detected structure returned by an Analyzer.
type Analysis struct {
	Kind         Kind
	KindLabel    string
	Name         string
	SolutionFile string
	Solutions    []string
	SubProjects  []SubProject
	Tasks        []Task
	Environments []Environment
	Metadata     map[string]string
}

// Clone returns a deep copy of Project safe for concurrent mutation by callers.
func (p *Project) Clone() *Project {
	if p == nil {
		return nil
	}
	cp := *p
	if p.Solutions != nil {
		cp.Solutions = append([]string(nil), p.Solutions...)
	}
	if p.SubProjects != nil {
		cp.SubProjects = make([]SubProject, len(p.SubProjects))
		for i, sp := range p.SubProjects {
			cp.SubProjects[i] = sp.Clone()
		}
	}
	if p.Tasks != nil {
		cp.Tasks = make([]Task, len(p.Tasks))
		for i, t := range p.Tasks {
			cp.Tasks[i] = t.Clone()
		}
	}
	if p.CustomTasks != nil {
		cp.CustomTasks = make([]Task, len(p.CustomTasks))
		for i, t := range p.CustomTasks {
			cp.CustomTasks[i] = t.Clone()
		}
	}
	if p.Environments != nil {
		cp.Environments = make([]Environment, len(p.Environments))
		for i, e := range p.Environments {
			cp.Environments[i] = e.Clone()
		}
	}
	if p.Metadata != nil {
		cp.Metadata = cloneStringMap(p.Metadata)
	}
	return &cp
}

// Clone returns a deep copy of SubProject.
func (sp SubProject) Clone() SubProject {
	cp := sp
	if sp.Dependencies != nil {
		cp.Dependencies = append([]string(nil), sp.Dependencies...)
	}
	if sp.ProjectRefs != nil {
		cp.ProjectRefs = append([]string(nil), sp.ProjectRefs...)
	}
	return cp
}

// Clone returns a deep copy of Task.
func (t Task) Clone() Task {
	cp := t
	if t.Args != nil {
		cp.Args = append([]string(nil), t.Args...)
	}
	if t.Env != nil {
		cp.Env = cloneStringMap(t.Env)
	}
	return cp
}

// Clone returns a deep copy of Environment.
func (e Environment) Clone() Environment {
	cp := e
	if e.Env != nil {
		cp.Env = cloneStringMap(e.Env)
	}
	return cp
}

func cloneStringMap(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// NormalizeTargetID canonicalizes an empty target ID to TargetLocal.
func NormalizeTargetID(targetID string) string {
	t := strings.TrimSpace(targetID)
	if t == "" {
		return TargetLocal
	}
	return t
}

// ProjectID returns a deterministic, stable identifier for a (targetID, rootPath) pair.
func ProjectID(targetID, rootPath string) string {
	target := NormalizeTargetID(targetID)
	norm := canonicalPathForKey(target, rootPath)
	sum := sha256.Sum256([]byte(target + "\x00" + norm))
	return hex.EncodeToString(sum[:8])
}

// canonicalPathForKey produces a canonical comparison path for project identity
// and enclosing-project matching across Windows, WSL UNC, and POSIX/SSH targets.
func canonicalPathForKey(targetID, p string) string {
	target := NormalizeTargetID(targetID)
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if isWindowsLikePath(target, p) {
		p = strings.ReplaceAll(p, "/", `\`)
		p = filepath.Clean(p)
		// Strip trailing backslash except for drive roots like C:\.
		if len(p) > 3 && strings.HasSuffix(p, `\`) {
			p = strings.TrimRight(p, `\`)
		}
		return strings.ToLower(p)
	}
	// POSIX or //wsl.localhost UNC path.
	p = strings.ReplaceAll(p, `\`, "/")
	unc := strings.HasPrefix(p, "//")
	c := path.Clean(p)
	if unc && !strings.HasPrefix(c, "//") {
		c = "/" + c
	}
	if len(c) > 1 && !(unc && strings.Count(c, "/") <= 2) {
		c = strings.TrimRight(c, "/")
	}
	return c
}

func isWindowsLikePath(targetID, p string) bool {
	if strings.HasPrefix(targetID, "ssh:") || strings.HasPrefix(targetID, "wsl:") {
		return false
	}
	if strings.HasPrefix(p, "//") {
		return false
	}
	if len(p) >= 2 && p[1] == ':' && ((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z')) {
		return true
	}
	if strings.HasPrefix(p, `\\`) {
		return true
	}
	return targetID == TargetLocal && runtime.GOOS == "windows" && !strings.HasPrefix(p, "/")
}
