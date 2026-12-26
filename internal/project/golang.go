package project

import (
	"bufio"
	"context"
	"path"
	"sort"
	"strings"

	"gotta/internal/vfs"
)

// GoAnalyzer detects Go modules (go.mod) and multi-module workspaces (go.work),
// discovering cmd/* binaries and sub-modules.
type GoAnalyzer struct{}

func (GoAnalyzer) ID() string    { return "go" }
func (GoAnalyzer) Priority() int { return 85 }

type goModInfo struct {
	Module    string
	GoVersion string
	Toolchain string
	Requires  []string // direct dependencies only ("mod@ver")
}

type goWorkInfo struct {
	GoVersion string
	Toolchain string
	Uses      []string // relative module dirs
}

func (GoAnalyzer) Analyze(ctx context.Context, fsys vfs.FS, root string) (*Analysis, bool) {
	if ctx.Err() != nil {
		return nil, false
	}

	workText, hasWork := readTextFile(fsys, fsys.Join(root, "go.work"))
	modText, hasMod := readTextFile(fsys, fsys.Join(root, "go.mod"))
	if !hasWork && !hasMod {
		return nil, false
	}

	var (
		solutionFile string
		projName     string
		goVer        string
		toolchain    string
		subProjects  []SubProject
		tasks        []Task
		meta         = map[string]string{}
	)

	seenSub := map[string]bool{}
	var cmdEntries []struct {
		id         string
		name       string
		cwd        string
		subProjDir string
	}

	discoverCmds := func(modRel string) {
		cmdDir := joinRel(fsys, root, path.Join(modRel, "cmd"))
		entries, err := fsys.ReadDir(cmdDir)
		if err != nil {
			return
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
		for _, e := range entries {
			if !e.Dir || strings.HasPrefix(e.Name, ".") {
				continue
			}
			pkgFull := fsys.Join(cmdDir, e.Name)
			if !dirHasNonTestGoFile(fsys, pkgFull) {
				continue
			}
			relPath := cleanRelSlash(path.Join(modRel, "cmd", e.Name))
			id := "cmd:" + relPath
			if seenSub[id] {
				continue
			}
			seenSub[id] = true
			subProjects = append(subProjects, SubProject{
				ID:         id,
				Name:       e.Name,
				Path:       relPath,
				Kind:       SubProjectPackage,
				OutputType: "Exe",
			})
			cwd := ""
			if modRel != "." && modRel != "" {
				cwd = modRel
			}
			cmdEntries = append(cmdEntries, struct {
				id         string
				name       string
				cwd        string
				subProjDir string
			}{
				id:         id,
				name:       e.Name,
				cwd:        cwd,
				subProjDir: "./cmd/" + e.Name,
			})
		}
	}

	var workMods []SubProject
	if hasWork {
		solutionFile = "go.work"
		wi := parseGoWork(workText)
		goVer = wi.GoVersion
		toolchain = wi.Toolchain
		meta["workspace"] = "go.work"

		for _, u := range wi.Uses {
			if ctx.Err() != nil {
				break
			}
			rel := cleanRelSlash(u)
			sp := SubProject{
				ID:         "gomod:" + rel,
				Name:       path.Base(rel),
				Path:       rel,
				Kind:       SubProjectGoMod,
				OutputType: "Library",
			}
			if rel == "." {
				sp.Name = fallbackProjectName(fsys, root)
			}
			if mText, ok := readTextFile(fsys, joinRel(fsys, root, path.Join(rel, "go.mod"))); ok {
				mi := parseGoMod(mText)
				if mi.Module != "" {
					sp.Name = goModShortName(mi.Module)
				}
				sp.Version = mi.GoVersion
				sp.Dependencies = mi.Requires
				if goVer == "" && mi.GoVersion != "" {
					goVer = mi.GoVersion
				}
			}
			if dirHasMainPackage(fsys, joinRel(fsys, root, rel)) {
				sp.OutputType = "Exe"
			}
			if !seenSub[sp.ID] {
				seenSub[sp.ID] = true
				subProjects = append(subProjects, sp)
				workMods = append(workMods, sp)
			}
			discoverCmds(rel)
		}
	}

	rootHasMain := false
	if hasMod {
		mi := parseGoMod(modText)
		if mi.Module != "" {
			meta["module"] = mi.Module
			projName = goModShortName(mi.Module)
		}
		if goVer == "" {
			goVer = mi.GoVersion
		}
		if toolchain == "" {
			toolchain = mi.Toolchain
		}
		rootHasMain = dirHasMainPackage(fsys, root)
		if !seenSub["gomod:."] {
			outType := "Library"
			if rootHasMain {
				outType = "Exe"
			}
			seenSub["gomod:."] = true
			subProjects = append([]SubProject{{
				ID:           "gomod:.",
				Name:         firstNonEmpty(projName, fallbackProjectName(fsys, root)),
				Path:         ".",
				Kind:         SubProjectGoMod,
				Version:      mi.GoVersion,
				OutputType:   outType,
				Dependencies: mi.Requires,
			}}, subProjects...)
		}
		discoverCmds(".")
	}

	if projName == "" {
		projName = fallbackProjectName(fsys, root)
	}
	if goVer != "" {
		meta["go_version"] = goVer
	}
	if toolchain != "" {
		meta["toolchain"] = toolchain
	}

	var envs []Environment
	if goVer != "" {
		envName := "Go " + goVer
		if toolchain != "" {
			envName = toolchain
		}
		envs = append(envs, Environment{
			ID:      "go:" + goVer,
			Name:    envName,
			Kind:    "go-toolchain",
			Version: goVer,
			Default: true,
		})
	}

	tasks = append(tasks,
		Task{
			ID:      "go:build",
			Name:    "Build",
			Kind:    TaskBuild,
			Command: "go",
			Args:    []string{"build", "./..."},
		},
		Task{
			ID:      "go:test",
			Name:    "Test",
			Kind:    TaskTest,
			Command: "go",
			Args:    []string{"test", "./..."},
		},
		Task{
			ID:      "go:vet",
			Name:    "Vet",
			Kind:    TaskLint,
			Command: "go",
			Args:    []string{"vet", "./..."},
		},
		Task{
			ID:      "go:fmt",
			Name:    "Format",
			Kind:    TaskFormat,
			Command: "gofmt",
			Args:    []string{"-w", "."},
		},
	)

	for _, c := range cmdEntries {
		tasks = append(tasks, Task{
			ID:         "go:run:" + c.name,
			Name:       "Run " + c.name,
			Kind:       TaskRun,
			Command:    "go",
			Args:       []string{"run", c.subProjDir},
			Cwd:        c.cwd,
			SubProject: c.id,
		})
	}
	if rootHasMain && len(cmdEntries) == 0 {
		tasks = append(tasks, Task{
			ID:         "go:run:root",
			Name:       "Run " + projName,
			Kind:       TaskRun,
			Command:    "go",
			Args:       []string{"run", "."},
			SubProject: "gomod:.",
		})
	}
	for _, wm := range workMods {
		if wm.Path == "." {
			continue
		}
		tasks = append(tasks, Task{
			ID:         "go:test:" + wm.Name,
			Name:       "Test " + wm.Name,
			Kind:       TaskTest,
			Command:    "go",
			Args:       []string{"test", "./..."},
			Cwd:        wm.Path,
			SubProject: wm.ID,
		})
	}

	return &Analysis{
		Kind:         KindGo,
		KindLabel:    KindGo.Label(),
		Name:         projName,
		SolutionFile: solutionFile,
		SubProjects:  subProjects,
		Tasks:        tasks,
		Environments: envs,
		Metadata:     meta,
	}, true
}

func parseGoWork(content string) goWorkInfo {
	var info goWorkInfo
	inUse := false
	sc := bufio.NewScanner(strings.NewReader(stripBOM(content)))
	for sc.Scan() {
		raw := sc.Text()
		line := stripGoComment(raw)
		if line == "" {
			continue
		}
		if inUse {
			if line == ")" {
				inUse = false
				continue
			}
			fields := strings.Fields(line)
			if len(fields) > 0 {
				info.Uses = append(info.Uses, unquoteGoToken(fields[0]))
			}
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		switch fields[0] {
		case "go":
			if len(fields) >= 2 {
				info.GoVersion = fields[1]
			}
		case "toolchain":
			if len(fields) >= 2 {
				info.Toolchain = fields[1]
			}
		case "use":
			if len(fields) >= 2 && fields[1] == "(" {
				inUse = true
			} else if len(fields) >= 2 {
				info.Uses = append(info.Uses, unquoteGoToken(fields[1]))
			}
		}
	}
	return info
}

func parseGoMod(content string) goModInfo {
	var info goModInfo
	inRequire := false
	sc := bufio.NewScanner(strings.NewReader(stripBOM(content)))
	for sc.Scan() {
		raw := sc.Text()
		indirect := isGoIndirectComment(raw)
		line := stripGoComment(raw)
		if line == "" {
			continue
		}
		if inRequire {
			if line == ")" {
				inRequire = false
				continue
			}
			if indirect {
				continue
			}
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				info.Requires = append(info.Requires, unquoteGoToken(fields[0])+"@"+fields[1])
			}
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		switch fields[0] {
		case "module":
			if len(fields) >= 2 {
				info.Module = unquoteGoToken(fields[1])
			}
		case "go":
			if len(fields) >= 2 {
				info.GoVersion = fields[1]
			}
		case "toolchain":
			if len(fields) >= 2 {
				info.Toolchain = fields[1]
			}
		case "require":
			if len(fields) >= 2 && fields[1] == "(" {
				inRequire = true
			} else if len(fields) >= 3 && !indirect {
				info.Requires = append(info.Requires, unquoteGoToken(fields[1])+"@"+fields[2])
			}
		}
	}
	return info
}

func stripGoComment(line string) string {
	if idx := strings.Index(line, "//"); idx >= 0 {
		line = line[:idx]
	}
	return strings.TrimSpace(line)
}

func isGoIndirectComment(line string) bool {
	idx := strings.Index(line, "//")
	if idx < 0 {
		return false
	}
	return strings.Contains(strings.ToLower(line[idx+2:]), "indirect")
}

func unquoteGoToken(s string) string {
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '`' && s[len(s)-1] == '`')) {
		return s[1 : len(s)-1]
	}
	return s
}

func goModShortName(modPath string) string {
	modPath = strings.TrimRight(modPath, "/")
	if modPath == "" {
		return ""
	}
	parts := strings.Split(modPath, "/")
	last := parts[len(parts)-1]
	// Handle semantic import versioning like github.com/foo/bar/v2.
	if len(parts) >= 2 && len(last) >= 2 && last[0] == 'v' && last[1] >= '2' && last[1] <= '9' {
		return parts[len(parts)-2]
	}
	return last
}

func dirHasNonTestGoFile(fsys vfs.FS, dir string) bool {
	entries, err := fsys.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !e.Dir && strings.HasSuffix(e.Name, ".go") && !strings.HasSuffix(e.Name, "_test.go") {
			return true
		}
	}
	return false
}

func dirHasMainPackage(fsys vfs.FS, dir string) bool {
	entries, err := fsys.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.Dir || !strings.HasSuffix(e.Name, ".go") || strings.HasSuffix(e.Name, "_test.go") {
			continue
		}
		if content, ok := readTextFile(fsys, fsys.Join(dir, e.Name)); ok {
			sc := bufio.NewScanner(strings.NewReader(content))
			for sc.Scan() {
				line := strings.TrimSpace(sc.Text())
				if line == "" || strings.HasPrefix(line, "//") || strings.HasPrefix(line, "/*") {
					continue
				}
				if strings.HasPrefix(line, "package ") {
					fields := strings.Fields(line)
					if len(fields) >= 2 && fields[1] == "main" {
						return true
					}
					break
				}
			}
		}
	}
	return false
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
