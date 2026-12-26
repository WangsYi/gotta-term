package project

import (
	"context"
	"path"
	"sort"
	"strings"

	"gotta/internal/vfs"
)

// RustAnalyzer detects Cargo crates and workspaces via Cargo.toml, expanding
// workspace member globs, [[bin]] targets, dependencies, and Cargo profiles.
type RustAnalyzer struct{}

func (RustAnalyzer) ID() string    { return "rust" }
func (RustAnalyzer) Priority() int { return 90 }

type cargoCrateInfo struct {
	Name        string
	Version     string
	Edition     string
	Bins        []string
	Deps        []string
	ProjectRefs []string
	HasLib      bool
}

func (RustAnalyzer) Analyze(ctx context.Context, fsys vfs.FS, root string) (*Analysis, bool) {
	if ctx.Err() != nil {
		return nil, false
	}
	rootText, ok := readTextFile(fsys, fsys.Join(root, "Cargo.toml"))
	if !ok {
		return nil, false
	}

	doc := parseTOML(rootText)
	wsTable := doc.table("workspace")
	wsPkg := doc.table("workspace", "package")
	rootPkg := doc.table("package")

	if wsTable == nil && rootPkg == nil {
		return nil, false
	}

	wsVersion := tomlString(wsPkg, "version")
	wsEdition := tomlString(wsPkg, "edition")

	var (
		solutionFile string
		projName     string
		subProjects  []SubProject
		allBins      []struct {
			name       string
			subProject string
		}
		wsMemberNames []struct {
			name string
			id   string
		}
		meta = map[string]string{}
	)

	seenSub := map[string]bool{}
	seenBin := map[string]bool{}

	addCrate := func(rel string, cDoc *tomlDoc, isWorkspaceMember bool) {
		rel = cleanRelSlash(rel)
		if seenSub[rel] {
			return
		}
		ci := parseCargoCrate(fsys, root, rel, cDoc, wsVersion, wsEdition)
		if ci.Name == "" {
			if rel == "." {
				ci.Name = fallbackProjectName(fsys, root)
			} else {
				ci.Name = path.Base(rel)
			}
		}
		seenSub[rel] = true

		outType := "Library"
		if len(ci.Bins) > 0 {
			outType = "Exe"
		}
		spID := "crate:" + rel
		editionLabel := ""
		if ci.Edition != "" {
			editionLabel = "edition " + ci.Edition
		}
		subProjects = append(subProjects, SubProject{
			ID:              spID,
			Name:            ci.Name,
			Path:            rel,
			Kind:            SubProjectCrate,
			TargetFramework: editionLabel,
			Version:         ci.Version,
			OutputType:      outType,
			Dependencies:    ci.Deps,
			ProjectRefs:     ci.ProjectRefs,
		})
		for _, binName := range ci.Bins {
			if !seenBin[binName] {
				seenBin[binName] = true
				allBins = append(allBins, struct {
					name       string
					subProject string
				}{name: binName, subProject: spID})
			}
		}
		if isWorkspaceMember {
			wsMemberNames = append(wsMemberNames, struct {
				name string
				id   string
			}{name: ci.Name, id: spID})
		}
	}

	if rootPkg != nil {
		addCrate(".", doc, false)
		projName = tomlString(rootPkg, "name")
		if ed := resolveCargoField(rootPkg, "edition", wsEdition); ed != "" {
			meta["edition"] = ed
		}
	}

	if wsTable != nil {
		solutionFile = "Cargo.toml"
		meta["workspace"] = "true"
		members := tomlStrings(wsTable, "members")
		excludes := tomlStrings(wsTable, "exclude")

		expanded := expandVFSGlobs(fsys, root, members)
		for _, memberRel := range expanded {
			if ctx.Err() != nil {
				break
			}
			if matchesAnyGlob(excludes, memberRel) {
				continue
			}
			if memberRel == "." {
				if rootPkg != nil {
					wsMemberNames = append(wsMemberNames, struct {
						name string
						id   string
					}{name: firstNonEmpty(tomlString(rootPkg, "name"), fallbackProjectName(fsys, root)), id: "crate:."})
				}
				continue
			}
			mText, ok := readTextFile(fsys, joinRel(fsys, root, memberRel+"/Cargo.toml"))
			if !ok {
				continue
			}
			addCrate(memberRel, parseTOML(mText), true)
		}
	}

	if projName == "" {
		projName = fallbackProjectName(fsys, root)
	}
	if wsEdition != "" && meta["edition"] == "" {
		meta["edition"] = wsEdition
	}

	// Cargo build profiles (dev, release, plus any custom [profile.<name>]).
	envs := []Environment{
		{ID: "cargo-profile:dev", Name: "dev", Kind: "cargo-profile", Default: true},
		{ID: "cargo-profile:release", Name: "release", Kind: "cargo-profile"},
	}
	if profiles := doc.table("profile"); profiles != nil {
		var custom []string
		for k := range profiles {
			if k != "dev" && k != "release" && k != "test" && k != "bench" {
				custom = append(custom, k)
			}
		}
		sort.Strings(custom)
		for _, p := range custom {
			envs = append(envs, Environment{
				ID:   "cargo-profile:" + p,
				Name: p,
				Kind: "cargo-profile",
			})
		}
	}

	tasks := []Task{
		{
			ID:      "cargo:check",
			Name:    "Check",
			Kind:    TaskBuild,
			Command: "cargo",
			Args:    []string{"check"},
		},
		{
			ID:      "cargo:build",
			Name:    "Build",
			Kind:    TaskBuild,
			Command: "cargo",
			Args:    []string{"build"},
		},
		{
			ID:      "cargo:test",
			Name:    "Test",
			Kind:    TaskTest,
			Command: "cargo",
			Args:    []string{"test"},
		},
		{
			ID:      "cargo:clippy",
			Name:    "Clippy",
			Kind:    TaskLint,
			Command: "cargo",
			Args:    []string{"clippy"},
		},
		{
			ID:      "cargo:fmt",
			Name:    "Format",
			Kind:    TaskFormat,
			Command: "cargo",
			Args:    []string{"fmt"},
		},
	}

	for _, b := range allBins {
		tasks = append(tasks, Task{
			ID:         "cargo:run:" + b.name,
			Name:       "Run " + b.name,
			Kind:       TaskRun,
			Command:    "cargo",
			Args:       []string{"run", "--bin", b.name},
			SubProject: b.subProject,
		})
	}
	for _, m := range wsMemberNames {
		tasks = append(tasks, Task{
			ID:         "cargo:test:" + m.name,
			Name:       "Test " + m.name,
			Kind:       TaskTest,
			Command:    "cargo",
			Args:       []string{"test", "-p", m.name},
			SubProject: m.id,
		})
	}

	return &Analysis{
		Kind:         KindRust,
		KindLabel:    KindRust.Label(),
		Name:         projName,
		SolutionFile: solutionFile,
		SubProjects:  subProjects,
		Tasks:        tasks,
		Environments: envs,
		Metadata:     meta,
	}, true
}

func parseCargoCrate(fsys vfs.FS, root, rel string, doc *tomlDoc, wsVersion, wsEdition string) cargoCrateInfo {
	var info cargoCrateInfo
	pkg := doc.table("package")
	if pkg != nil {
		info.Name = tomlString(pkg, "name")
		info.Version = resolveCargoField(pkg, "version", wsVersion)
		info.Edition = resolveCargoField(pkg, "edition", wsEdition)
	}

	// Explicit [[bin]] targets.
	binSet := map[string]bool{}
	for _, bt := range doc.arrayTable("bin") {
		if name := tomlString(bt, "name"); name != "" && !binSet[name] {
			binSet[name] = true
			info.Bins = append(info.Bins, name)
		}
	}

	// Implicit src/main.rs and src/bin/* binaries.
	crateRoot := joinRel(fsys, root, rel)
	if _, ok := statExists(fsys, fsys.Join(crateRoot, "src", "main.rs")); ok {
		binName := info.Name
		if binName != "" && !binSet[binName] {
			binSet[binName] = true
			info.Bins = append(info.Bins, binName)
		}
	}
	if _, ok := statExists(fsys, fsys.Join(crateRoot, "src", "lib.rs")); ok {
		info.HasLib = true
	}
	if binEntries, err := fsys.ReadDir(fsys.Join(crateRoot, "src", "bin")); err == nil {
		sort.Slice(binEntries, func(i, j int) bool { return binEntries[i].Name < binEntries[j].Name })
		for _, e := range binEntries {
			var bName string
			if !e.Dir && strings.HasSuffix(e.Name, ".rs") {
				bName = strings.TrimSuffix(e.Name, ".rs")
			} else if e.Dir {
				if _, ok := statExists(fsys, fsys.Join(crateRoot, "src", "bin", e.Name, "main.rs")); ok {
					bName = e.Name
				}
			}
			if bName != "" && !binSet[bName] {
				binSet[bName] = true
				info.Bins = append(info.Bins, bName)
			}
		}
	}

	// Dependencies and local path project references.
	if deps := doc.table("dependencies"); deps != nil {
		keys := make([]string, 0, len(deps))
		for k := range deps {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			switch v := deps[k].(type) {
			case string:
				info.Deps = append(info.Deps, k+"@"+v)
			case map[string]any:
				if p := tomlString(v, "path"); p != "" {
					resolved := cleanRelSlash(path.Join(rel, p))
					info.ProjectRefs = append(info.ProjectRefs, resolved)
				}
				if ver := tomlString(v, "version"); ver != "" {
					info.Deps = append(info.Deps, k+"@"+ver)
				} else if ws, ok := tomlBool(v, "workspace"); ok && ws {
					info.Deps = append(info.Deps, k+"@workspace")
				} else {
					info.Deps = append(info.Deps, k)
				}
			default:
				info.Deps = append(info.Deps, k)
			}
		}
	}

	return info
}

func resolveCargoField(pkg map[string]any, key, wsDefault string) string {
	if s := tomlString(pkg, key); s != "" {
		return s
	}
	if m := tomlMap(pkg, key); m != nil {
		if ws, ok := tomlBool(m, "workspace"); ok && ws {
			return wsDefault
		}
	}
	return ""
}

// expandVFSGlobs expands Cargo/uv workspace member patterns (such as "crates/*"
// or "apps/*/pkg") over any vfs.FS.
func expandVFSGlobs(fsys vfs.FS, root string, patterns []string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(rel string) {
		rel = cleanRelSlash(rel)
		if !seen[rel] {
			seen[rel] = true
			out = append(out, rel)
		}
	}

	for _, raw := range patterns {
		pat := cleanRelSlash(raw)
		if !strings.ContainsAny(pat, "*?") {
			if ent, ok := statExists(fsys, joinRel(fsys, root, pat)); ok && ent.Dir {
				add(pat)
			}
			continue
		}
		segs := strings.Split(pat, "/")
		var matches []string
		expandGlobSegments(fsys, root, "", segs, &matches)
		sort.Strings(matches)
		for _, m := range matches {
			add(m)
		}
	}
	return out
}

func expandGlobSegments(fsys vfs.FS, root, curRel string, segs []string, out *[]string) {
	if len(segs) == 0 {
		if curRel != "" {
			*out = append(*out, curRel)
		}
		return
	}
	seg := segs[0]
	rest := segs[1:]
	if !strings.ContainsAny(seg, "*?") {
		nextRel := seg
		if curRel != "" {
			nextRel = curRel + "/" + seg
		}
		if ent, ok := statExists(fsys, joinRel(fsys, root, nextRel)); ok && ent.Dir {
			expandGlobSegments(fsys, root, nextRel, rest, out)
		}
		return
	}
	curFull := joinRel(fsys, root, curRel)
	entries, err := fsys.ReadDir(curFull)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.Dir || strings.HasPrefix(e.Name, ".") {
			continue
		}
		if matchSegmentGlob(seg, e.Name) {
			nextRel := e.Name
			if curRel != "" {
				nextRel = curRel + "/" + e.Name
			}
			expandGlobSegments(fsys, root, nextRel, rest, out)
		}
	}
}

func matchesAnyGlob(patterns []string, rel string) bool {
	rel = cleanRelSlash(rel)
	for _, p := range patterns {
		if matchPathGlob(cleanRelSlash(p), rel) {
			return true
		}
	}
	return false
}

func matchSegmentGlob(pat, name string) bool {
	matched, err := path.Match(pat, name)
	return err == nil && matched
}
