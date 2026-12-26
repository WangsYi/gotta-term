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

func (DotNetAnalyzer) Analyze(ctx context.Context, fsys vfs.FS, root string) (*Analysis, bool) {
	if ctx.Err() != nil {
		return nil, false
	}
	entries, err := fsys.ReadDir(root)
	if err != nil {
		return nil, false
	}

	var slnFiles, slnxFiles, rootCSProjs []string
	var subDirs []string
	for _, e := range entries {
		if e.Dir {
			if !isDefaultSkipDir(e.Name) && !strings.HasPrefix(e.Name, ".") {
				subDirs = append(subDirs, e.Name)
			}
			continue
		}
		lower := strings.ToLower(e.Name)
		switch {
		case strings.HasSuffix(lower, ".slnx"):
			slnxFiles = append(slnxFiles, e.Name)
		case strings.HasSuffix(lower, ".sln"):
			slnFiles = append(slnFiles, e.Name)
		case strings.HasSuffix(lower, ".csproj"):
			rootCSProjs = append(rootCSProjs, e.Name)
		}
	}
	sort.Strings(slnxFiles)
	sort.Strings(slnFiles)
	sort.Strings(rootCSProjs)
	sort.Strings(subDirs)

	// Walk 1 level deep for .csproj files if we have a solution at root, OR if
	// no competing root ecosystem marker exists (e.g. multi-folder .NET repo without .sln).
	var oneLevelCSProjs []string
	hasRootDotNet := len(slnxFiles) > 0 || len(slnFiles) > 0 || len(rootCSProjs) > 0
	if hasRootDotNet || !hasCompetingRootMarker(entries) {
		for _, d := range subDirs {
			if ctx.Err() != nil {
				break
			}
			subEntries, err := fsys.ReadDir(fsys.Join(root, d))
			if err != nil {
				continue
			}
			for _, se := range subEntries {
				if !se.Dir && strings.HasSuffix(strings.ToLower(se.Name), ".csproj") {
					oneLevelCSProjs = append(oneLevelCSProjs, cleanRelSlash(d+"/"+se.Name))
				}
			}
		}
		sort.Strings(oneLevelCSProjs)
	}

	if !hasRootDotNet && len(oneLevelCSProjs) == 0 {
		return nil, false
	}

	solutionFile := pickPrimarySolution(fsys.Base(root), slnxFiles, slnFiles)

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
		if content, ok := readTextFile(fsys, joinRel(fsys, root, solutionFile)); ok {
			if strings.HasSuffix(strings.ToLower(solutionFile), ".slnx") {
				for _, pe := range parseSlnx(content) {
					addProj(pe.Name, pe.RelPath)
				}
			} else {
				for _, pe := range parseSln(content) {
					addProj(pe.Name, pe.RelPath)
				}
			}
		}
	}

	for _, cs := range rootCSProjs {
		addProj("", cs)
	}
	for _, cs := range oneLevelCSProjs {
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
		projName = strings.TrimSuffix(solutionFile, path.Ext(solutionFile))
	} else if len(rootCSProjs) == 1 {
		projName = strings.TrimSuffix(rootCSProjs[0], path.Ext(rootCSProjs[0]))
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
