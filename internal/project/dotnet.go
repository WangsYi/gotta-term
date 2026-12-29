package project

import (
	"bufio"
	"context"
	"encoding/xml"
	"io"
	"path"
	"regexp"
	"sort"
	"strings"

	"gotta/internal/vfs"
)

const solutionFolderGUID = "2150E333-8FDC-42A3-9474-1A3956D46DE8"

var slnProjectRe = regexp.MustCompile(`^Project\("\{?([0-9A-Fa-f-]+)\}?"\)\s*=\s*"([^"]+)"\s*,\s*"([^"]+)"\s*,\s*"\{?([0-9A-Fa-f-]+)\}?"`)

// DotNetAnalyzer detects C# / .NET solutions (.sln, .slnx) and projects (.csproj).
type DotNetAnalyzer struct{}

func (DotNetAnalyzer) ID() string    { return "dotnet" }
func (DotNetAnalyzer) Priority() int { return 100 }

type slnEntry struct {
	TypeGUID string
	Name     string
	RelPath  string
	ProjGUID string
}

type csprojMeta struct {
	SDK              string
	TargetFramework  string
	TargetFrameworks []string
	OutputType       string
	IsTestProject    bool
	AssemblyName     string
	Version          string
	Packages         []string
	ProjectRefs      []string
}

const (
	dotnetMaxWalkDepth = 4
	dotnetMaxWalkDirs  = 256
)

func shouldSkipDotNetDir(name string) bool {
	if isDefaultSkipDir(name) || strings.HasPrefix(name, ".") {
		return true
	}
	switch strings.ToLower(name) {
	case "bin", "obj", "packages", "testresults", "node_modules", "dist", "build", ".vs", ".git":
		return true
	}
	return false
}

// DiscoverDotNetFiles performs a bounded recursive BFS walk under root to find
// all .slnx, .sln, and .csproj files as clean forward-slash relative paths.
func DiscoverDotNetFiles(ctx context.Context, fsys vfs.FS, root string) (solutions []string, csprojs []string, ok bool) {
	entries, err := fsys.ReadDir(root)
	if err != nil {
		return nil, nil, false
	}

	type walkItem struct {
		rel   string
		depth int
		ents  []vfs.Entry
	}

	var queue []walkItem
	queue = append(queue, walkItem{rel: "", depth: 0, ents: entries})
	visitedDirs := 0

	var slnxFiles, slnFiles []string
	var rootCSProjs, nestedCSProjs []string
	hasRootMarker := false

	for len(queue) > 0 && visitedDirs < dotnetMaxWalkDirs {
		if ctx.Err() != nil {
			break
		}
		item := queue[0]
		queue = queue[1:]
		visitedDirs++

		ents := item.ents
		if ents == nil {
			var rerr error
			ents, rerr = fsys.ReadDir(joinRel(fsys, root, item.rel))
			if rerr != nil {
				continue
			}
		}

		var subDirs []string
		for _, e := range ents {
			if e.Dir {
				if item.depth < dotnetMaxWalkDepth && !shouldSkipDotNetDir(e.Name) {
					subDirs = append(subDirs, e.Name)
				}
				continue
			}
			rel := e.Name
			if item.rel != "" {
				rel = cleanRelSlash(item.rel + "/" + e.Name)
			} else {
				rel = cleanRelSlash(rel)
			}
			lower := strings.ToLower(e.Name)
			switch {
			case strings.HasSuffix(lower, ".slnx"):
				slnxFiles = append(slnxFiles, rel)
				if item.depth == 0 {
					hasRootMarker = true
				}
			case strings.HasSuffix(lower, ".sln"):
				slnFiles = append(slnFiles, rel)
				if item.depth == 0 {
					hasRootMarker = true
				}
			case strings.HasSuffix(lower, ".csproj"):
				if item.depth == 0 {
					hasRootMarker = true
					rootCSProjs = append(rootCSProjs, rel)
				} else {
					nestedCSProjs = append(nestedCSProjs, rel)
				}
			}
		}
		sort.Strings(subDirs)
		for _, d := range subDirs {
			subRel := d
			if item.rel != "" {
				subRel = cleanRelSlash(item.rel + "/" + d)
			}
			queue = append(queue, walkItem{rel: subRel, depth: item.depth + 1})
		}
	}

	if !hasRootMarker && len(slnxFiles) == 0 && len(slnFiles) == 0 && len(nestedCSProjs) == 0 {
		return nil, nil, false
	}
	// Avoid misclassifying a non-.NET monorepo whose root clearly belongs to
	// another ecosystem unless there's a .sln/.slnx or root .csproj.
	if !hasRootMarker && len(slnxFiles) == 0 && len(slnFiles) == 0 && hasCompetingRootMarker(entries) {
		return nil, nil, false
	}

	dirLower := strings.ToLower(fsys.Base(root))
	solutions = append(append([]string(nil), slnxFiles...), slnFiles...)
	sort.Slice(solutions, func(i, j int) bool {
		di := strings.Count(solutions[i], "/")
		dj := strings.Count(solutions[j], "/")
		if di != dj {
			return di < dj
		}
		bi := strings.ToLower(strings.TrimSuffix(path.Base(solutions[i]), path.Ext(solutions[i])))
		bj := strings.ToLower(strings.TrimSuffix(path.Base(solutions[j]), path.Ext(solutions[j])))
		mi := bi == dirLower
		mj := bj == dirLower
		if mi != mj {
			return mi
		}
		xi := strings.HasSuffix(strings.ToLower(solutions[i]), ".slnx")
		xj := strings.HasSuffix(strings.ToLower(solutions[j]), ".slnx")
		if xi != xj {
			return xi
		}
		return strings.ToLower(solutions[i]) < strings.ToLower(solutions[j])
	})

	sort.Strings(rootCSProjs)
	sort.Strings(nestedCSProjs)
	csprojs = append(rootCSProjs, nestedCSProjs...)
	return solutions, csprojs, len(solutions) > 0 || len(csprojs) > 0
}

func (DotNetAnalyzer) Analyze(ctx context.Context, fsys vfs.FS, root string) (*Analysis, bool) {
	return AnalyzeDotNetForSolution(ctx, fsys, root, "")
}

// AnalyzeDotNetForSolution analyzes a .NET workspace rooted at root using
// preferredSolution (relative path from root) when non-empty and present.
func AnalyzeDotNetForSolution(ctx context.Context, fsys vfs.FS, root, preferredSolution string) (*Analysis, bool) {
	if ctx.Err() != nil {
		return nil, false
	}
	solutions, allCSProjs, ok := DiscoverDotNetFiles(ctx, fsys, root)
	if !ok {
		return nil, false
	}

	solutionFile := ""
	prefClean := cleanRelSlash(preferredSolution)
	if prefClean != "" {
		for _, s := range solutions {
			if strings.EqualFold(s, prefClean) {
				solutionFile = s
				break
			}
		}
	}
	if solutionFile == "" && len(solutions) > 0 {
		solutionFile = solutions[0]
	}

	// Ordered deduplicated map of relative .csproj path -> optional display name from solution.
	seenProj := map[string]int{}
	var projOrder []slnEntry
	addProj := func(name, rel string) {
		rel = cleanRelSlash(rel)
		if rel == "" || rel == "." {
			return
		}
		key := strings.ToLower(rel)
		if _, exists := seenProj[key]; exists {
			return
		}
		if name == "" {
			base := path.Base(rel)
			name = strings.TrimSuffix(base, path.Ext(base))
		}
		seenProj[key] = len(projOrder)
		projOrder = append(projOrder, slnEntry{Name: name, RelPath: rel})
	}

	if solutionFile != "" {
		solDir := path.Dir(solutionFile)
		if content, ok := readTextFile(fsys, joinRel(fsys, root, solutionFile)); ok {
			var parsed []slnEntry
			if strings.HasSuffix(strings.ToLower(solutionFile), ".slnx") {
				parsed = parseSlnx(content)
			} else {
				parsed = parseSln(content)
			}
			for _, pe := range parsed {
				rel := pe.RelPath
				if solDir != "" && solDir != "." {
					rel = path.Clean(solDir + "/" + rel)
				} else {
					rel = path.Clean(rel)
				}
				addProj(pe.Name, rel)
			}
		}
	}

	for _, cs := range allCSProjs {
		addProj("", cs)
	}

	var subProjects []SubProject
	tfmSet := map[string]bool{}
	var tfmOrder []string

	for _, pe := range projOrder {
		if ctx.Err() != nil {
			break
		}
		fullPath := joinRel(fsys, root, pe.RelPath)
		content, ok := readTextFile(fsys, fullPath)
		sp := SubProject{
			ID:         "csproj:" + pe.RelPath,
			Name:       pe.Name,
			Path:       pe.RelPath,
			Kind:       SubProjectCSProj,
			OutputType: "Library",
		}
		if ok {
			meta := parseCSProj(content, path.Dir(pe.RelPath))
			if meta.AssemblyName != "" && sp.Name == "" {
				sp.Name = meta.AssemblyName
			}
			sp.Version = meta.Version
			if len(meta.TargetFrameworks) > 0 {
				sp.TargetFramework = strings.Join(meta.TargetFrameworks, ";")
				for _, tfm := range meta.TargetFrameworks {
					if !tfmSet[tfm] {
						tfmSet[tfm] = true
						tfmOrder = append(tfmOrder, tfm)
					}
				}
			} else if meta.TargetFramework != "" {
				sp.TargetFramework = meta.TargetFramework
				if !tfmSet[meta.TargetFramework] {
					tfmSet[meta.TargetFramework] = true
					tfmOrder = append(tfmOrder, meta.TargetFramework)
				}
			}
			sp.OutputType = classifyDotNetOutput(meta)
			sp.Dependencies = meta.Packages
			sp.ProjectRefs = meta.ProjectRefs
		}
		subProjects = append(subProjects, sp)
	}

	envs := make([]Environment, 0, len(tfmOrder))
	for i, tfm := range tfmOrder {
		envs = append(envs, Environment{
			ID:      "tfm:" + tfm,
			Name:    tfm,
			Kind:    "tfm",
			Version: tfm,
			Default: i == 0,
		})
	}

	tasks := buildDotNetTasks(solutionFile, subProjects)

	projName := ""
	if solutionFile != "" {
		base := path.Base(solutionFile)
		projName = strings.TrimSuffix(base, path.Ext(base))
	} else if len(allCSProjs) == 1 {
		base := path.Base(allCSProjs[0])
		projName = strings.TrimSuffix(base, path.Ext(base))
	} else {
		projName = fallbackProjectName(fsys, root)
	}

	meta := map[string]string{}
	if solutionFile != "" {
		meta["solution"] = solutionFile
	}
	if len(tfmOrder) > 0 {
		meta["target_frameworks"] = strings.Join(tfmOrder, ",")
	}

	return &Analysis{
		Kind:         KindCSharp,
		KindLabel:    KindCSharp.Label(),
		Name:         projName,
		SolutionFile: solutionFile,
		Solutions:    solutions,
		SubProjects:  subProjects,
		Tasks:        tasks,
		Environments: envs,
		Metadata:     meta,
	}, true
}

func pickPrimarySolution(dirBase string, slnxFiles, slnFiles []string) string {
	dirLower := strings.ToLower(dirBase)
	for _, f := range slnxFiles {
		if strings.ToLower(strings.TrimSuffix(f, path.Ext(f))) == dirLower {
			return f
		}
	}
	for _, f := range slnFiles {
		if strings.ToLower(strings.TrimSuffix(f, path.Ext(f))) == dirLower {
			return f
		}
	}
	if len(slnxFiles) > 0 {
		return slnxFiles[0]
	}
	if len(slnFiles) > 0 {
		return slnFiles[0]
	}
	return ""
}

// parseSln parses a Visual Studio .sln file and filters out Solution Folders.
func parseSln(content string) []slnEntry {
	var out []slnEntry
	sc := bufio.NewScanner(strings.NewReader(stripBOM(content)))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		m := slnProjectRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		typeGUID := strings.ToUpper(m[1])
		if typeGUID == solutionFolderGUID {
			continue
		}
		name := strings.TrimSpace(m[2])
		rel := cleanRelSlash(m[3])
		// Keep .csproj/.fsproj/.vbproj entries; ignore non-project solution items.
		lower := strings.ToLower(rel)
		if !strings.HasSuffix(lower, ".csproj") &&
			!strings.HasSuffix(lower, ".fsproj") &&
			!strings.HasSuffix(lower, ".vbproj") {
			continue
		}
		out = append(out, slnEntry{
			TypeGUID: typeGUID,
			Name:     name,
			RelPath:  rel,
			ProjGUID: strings.ToUpper(m[4]),
		})
	}
	return out
}

// parseSlnx parses a .NET 9+ XML solution (.slnx) file.
func parseSlnx(content string) []slnEntry {
	var out []slnEntry
	dec := xml.NewDecoder(strings.NewReader(stripBOM(content)))
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		se, ok := tok.(xml.StartElement)
		if !ok || !strings.EqualFold(se.Name.Local, "Project") {
			continue
		}
		var relPath string
		for _, attr := range se.Attr {
			if strings.EqualFold(attr.Name.Local, "Path") {
				relPath = strings.TrimSpace(attr.Value)
				break
			}
		}
		if relPath == "" {
			continue
		}
		rel := cleanRelSlash(relPath)
		base := path.Base(rel)
		name := strings.TrimSuffix(base, path.Ext(base))
		out = append(out, slnEntry{Name: name, RelPath: rel})
	}
	return out
}

// parseCSProj parses SDK-style and legacy .csproj XML files.
func parseCSProj(content, projRelDir string) csprojMeta {
	var meta csprojMeta
	dec := xml.NewDecoder(strings.NewReader(stripBOM(content)))

	// Stack tracks open XML elements so nested <PackageReference><Version> works cleanly.
	var stack []string
	var curPkgInclude string
	var curPkgVersion string
	inPkgRef := false

	for {
		tok, err := dec.Token()
		if err != nil {
			if err == io.EOF {
				break
			}
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			local := t.Name.Local
			stack = append(stack, local)
			switch {
			case len(stack) == 1 && strings.EqualFold(local, "Project"):
				for _, a := range t.Attr {
					if strings.EqualFold(a.Name.Local, "Sdk") {
						meta.SDK = strings.TrimSpace(a.Value)
					}
				}
			case strings.EqualFold(local, "PackageReference"):
				curPkgInclude = ""
				curPkgVersion = ""
				inPkgRef = true
				for _, a := range t.Attr {
					switch {
					case strings.EqualFold(a.Name.Local, "Include"):
						curPkgInclude = strings.TrimSpace(a.Value)
					case strings.EqualFold(a.Name.Local, "Version"):
						curPkgVersion = strings.TrimSpace(a.Value)
					}
				}
			case strings.EqualFold(local, "ProjectReference"):
				for _, a := range t.Attr {
					if strings.EqualFold(a.Name.Local, "Include") {
						inc := strings.ReplaceAll(strings.TrimSpace(a.Value), `\`, "/")
						if inc != "" {
							resolved := inc
							if projRelDir != "" && projRelDir != "." {
								resolved = path.Clean(projRelDir + "/" + inc)
							} else {
								resolved = path.Clean(inc)
							}
							meta.ProjectRefs = append(meta.ProjectRefs, strings.TrimPrefix(resolved, "./"))
						}
					}
				}
			}

		case xml.CharData:
			if len(stack) == 0 {
				continue
			}
			val := strings.TrimSpace(string(t))
			if val == "" {
				continue
			}
			cur := stack[len(stack)-1]
			parent := ""
			if len(stack) >= 2 {
				parent = stack[len(stack)-2]
			}
			if inPkgRef && strings.EqualFold(cur, "Version") && strings.EqualFold(parent, "PackageReference") {
				curPkgVersion = val
				continue
			}
			if strings.EqualFold(parent, "PropertyGroup") {
				switch strings.ToLower(cur) {
				case "targetframework":
					if meta.TargetFramework == "" {
						meta.TargetFramework = val
					}
				case "targetframeworks":
					for _, part := range strings.Split(val, ";") {
						part = strings.TrimSpace(part)
						if part != "" {
							meta.TargetFrameworks = append(meta.TargetFrameworks, part)
						}
					}
				case "outputtype":
					meta.OutputType = val
				case "istestproject":
					if strings.EqualFold(val, "true") {
						meta.IsTestProject = true
					}
				case "assemblyname":
					meta.AssemblyName = val
				case "version", "packageversion":
					if meta.Version == "" {
						meta.Version = val
					}
				}
			}

		case xml.EndElement:
			if inPkgRef && strings.EqualFold(t.Name.Local, "PackageReference") {
				if curPkgInclude != "" {
					if curPkgVersion != "" {
						meta.Packages = append(meta.Packages, curPkgInclude+"@"+curPkgVersion)
					} else {
						meta.Packages = append(meta.Packages, curPkgInclude)
					}
				}
				inPkgRef = false
				curPkgInclude = ""
				curPkgVersion = ""
			}
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
	return meta
}

func classifyDotNetOutput(meta csprojMeta) string {
	if meta.IsTestProject {
		return "Test"
	}
	for _, pkg := range meta.Packages {
		name := pkg
		if idx := strings.IndexByte(pkg, '@'); idx >= 0 {
			name = pkg[:idx]
		}
		switch strings.ToLower(name) {
		case "microsoft.net.test.sdk", "xunit", "xunit.v3", "nunit", "mstest.testframework", "mstest", "tunit":
			return "Test"
		}
	}
	switch strings.ToLower(meta.OutputType) {
	case "exe", "winexe":
		return "Exe"
	case "library":
		return "Library"
	}
	sdkLower := strings.ToLower(meta.SDK)
	if strings.Contains(sdkLower, "sdk.web") ||
		strings.Contains(sdkLower, "sdk.worker") ||
		strings.Contains(sdkLower, "sdk.blazorwebassembly") {
		return "Exe"
	}
	return "Library"
}

func buildDotNetTasks(solutionFile string, subProjects []SubProject) []Task {
	targetArgs := func(subcmd string) []string {
		if solutionFile != "" {
			return []string{subcmd, solutionFile}
		}
		return []string{subcmd}
	}

	tasks := []Task{
		{
			ID:      "dotnet:build",
			Name:    "Build",
			Kind:    TaskBuild,
			Command: "dotnet",
			Args:    targetArgs("build"),
		},
		{
			ID:      "dotnet:test",
			Name:    "Test",
			Kind:    TaskTest,
			Command: "dotnet",
			Args:    targetArgs("test"),
		},
		{
			ID:      "dotnet:restore",
			Name:    "Restore",
			Kind:    TaskRestore,
			Command: "dotnet",
			Args:    targetArgs("restore"),
		},
		{
			ID:      "dotnet:clean",
			Name:    "Clean",
			Kind:    TaskClean,
			Command: "dotnet",
			Args:    targetArgs("clean"),
		},
		{
			ID:      "dotnet:format",
			Name:    "Format",
			Kind:    TaskFormat,
			Command: "dotnet",
			Args:    targetArgs("format"),
		},
	}

	for _, sp := range subProjects {
		switch sp.OutputType {
		case "Exe":
			tasks = append(tasks, Task{
				ID:         "dotnet:run:" + sp.Name,
				Name:       "Run " + sp.Name,
				Kind:       TaskRun,
				Command:    "dotnet",
				Args:       []string{"run", "--project", sp.Path},
				SubProject: sp.ID,
			})
		case "Test":
			tasks = append(tasks, Task{
				ID:         "dotnet:test:" + sp.Name,
				Name:       "Test " + sp.Name,
				Kind:       TaskTest,
				Command:    "dotnet",
				Args:       []string{"test", sp.Path},
				SubProject: sp.ID,
			})
		}
	}
	return tasks
}
