package project

import (
	"bufio"
	"context"
	"path"
	"runtime"
	"sort"
	"strings"

	"gotta/internal/vfs"
)

// PythonAnalyzer detects Python projects via pyproject.toml, requirements.txt,
// setup.py, setup.cfg, Pipfile, uv.lock, and poetry.lock, discovering virtualenvs
// and standard Python tooling tasks.
type PythonAnalyzer struct{}

func (PythonAnalyzer) ID() string    { return "python" }
func (PythonAnalyzer) Priority() int { return 80 }

var pythonMarkers = map[string]bool{
	"pyproject.toml":   true,
	"requirements.txt": true,
	"setup.py":         true,
	"setup.cfg":        true,
	"pipfile":          true,
	"uv.lock":          true,
	"poetry.lock":      true,
}

func (PythonAnalyzer) Analyze(ctx context.Context, fsys vfs.FS, root string) (*Analysis, bool) {
	if ctx.Err() != nil {
		return nil, false
	}
	entries, err := fsys.ReadDir(root)
	if err != nil {
		return nil, false
	}

	found := map[string]string{} // lowercase name -> exact name
	dirs := map[string]string{}
	for _, e := range entries {
		low := strings.ToLower(e.Name)
		if e.Dir {
			dirs[low] = e.Name
			continue
		}
		found[low] = e.Name
	}

	matched := false
	for marker := range pythonMarkers {
		if _, ok := found[marker]; ok {
			matched = true
			break
		}
	}
	if !matched {
		return nil, false
	}

	var (
		projName       string
		projVersion    string
		requiresPython string
		deps           []string
		scripts        = map[string]string{}
		hasPytestHint  bool
		hasRuffHint    bool
		subProjects    []SubProject
		meta           = map[string]string{}
	)

	_, hasPyproject := found["pyproject.toml"]
	_, hasReqs := found["requirements.txt"]
	_, hasUvLock := found["uv.lock"]
	_, hasPoetryLock := found["poetry.lock"]

	if hasUvLock {
		meta["package_manager"] = "uv"
	} else if hasPoetryLock {
		meta["package_manager"] = "poetry"
	} else if _, ok := found["pipfile"]; ok {
		meta["package_manager"] = "pipenv"
	} else {
		meta["package_manager"] = "pip"
	}

	if _, ok := found["pytest.ini"]; ok {
		hasPytestHint = true
	}
	if _, ok := found["conftest.py"]; ok {
		hasPytestHint = true
	}
	if _, ok := dirs["tests"]; ok {
		hasPytestHint = true
	}
	if _, ok := found["ruff.toml"]; ok {
		hasRuffHint = true
	}
	if _, ok := found[".ruff.toml"]; ok {
		hasRuffHint = true
	}

	if hasPyproject {
		if content, ok := readTextFile(fsys, fsys.Join(root, found["pyproject.toml"])); ok {
			doc := parseTOML(content)

			if proj := doc.table("project"); proj != nil {
				projName = tomlString(proj, "name")
				projVersion = tomlString(proj, "version")
				requiresPython = tomlString(proj, "requires-python")
				for _, d := range tomlStrings(proj, "dependencies") {
					d = strings.TrimSpace(d)
					if d != "" {
						deps = append(deps, d)
						checkPythonToolDep(d, &hasPytestHint, &hasRuffHint)
					}
				}
				if optDeps := doc.table("project", "optional-dependencies"); optDeps != nil {
					for _, raw := range optDeps {
						if arr, ok := raw.([]any); ok {
							for _, item := range arr {
								if s, ok := item.(string); ok {
									checkPythonToolDep(s, &hasPytestHint, &hasRuffHint)
								}
							}
						}
					}
				}
			}

			if sc := doc.table("project", "scripts"); sc != nil {
				for k, v := range sc {
					if s, ok := v.(string); ok {
						scripts[k] = s
					}
				}
			}

			if poetry := doc.table("tool", "poetry"); poetry != nil {
				if projName == "" {
					projName = tomlString(poetry, "name")
				}
				if projVersion == "" {
					projVersion = tomlString(poetry, "version")
				}
				if pDeps := doc.table("tool", "poetry", "dependencies"); pDeps != nil {
					for k := range pDeps {
						if strings.EqualFold(k, "python") {
							continue
						}
						deps = append(deps, k)
						checkPythonToolDep(k, &hasPytestHint, &hasRuffHint)
					}
				}
				if pScripts := doc.table("tool", "poetry", "scripts"); pScripts != nil {
					for k, v := range pScripts {
						if s, ok := v.(string); ok {
							scripts[k] = s
						}
					}
				}
			}

			if depGroups := doc.table("dependency-groups"); depGroups != nil {
				for _, raw := range depGroups {
					if arr, ok := raw.([]any); ok {
						for _, item := range arr {
							if s, ok := item.(string); ok {
								checkPythonToolDep(s, &hasPytestHint, &hasRuffHint)
							}
						}
					}
				}
			}

			if doc.table("tool", "pytest") != nil || doc.table("tool", "pytest", "ini_options") != nil {
				hasPytestHint = true
			}
			if doc.table("tool", "ruff") != nil {
				hasRuffHint = true
			}

			// Optional uv workspace sub-packages.
			if uvWS := doc.table("tool", "uv", "workspace"); uvWS != nil {
				members := tomlStrings(uvWS, "members")
				expanded := expandVFSGlobs(fsys, root, members)
				for _, memberRel := range expanded {
					if memberRel == "." {
						continue
					}
					if mText, ok := readTextFile(fsys, joinRel(fsys, root, memberRel+"/pyproject.toml")); ok {
						mDoc := parseTOML(mText)
						mProj := mDoc.table("project")
						mName := tomlString(mProj, "name")
						if mName == "" {
							mName = path.Base(memberRel)
						}
						subProjects = append(subProjects, SubProject{
							ID:           "pypkg:" + memberRel,
							Name:         mName,
							Path:         memberRel,
							Kind:         SubProjectPackage,
							Version:      tomlString(mProj, "version"),
							OutputType:   "Library",
							Dependencies: tomlStrings(mProj, "dependencies"),
						})
					}
				}
			}
		}
	}

	if hasReqs {
		if content, ok := readTextFile(fsys, fsys.Join(root, found["requirements.txt"])); ok {
			reqDeps := parseRequirementsTxt(content)
			for _, d := range reqDeps {
				checkPythonToolDep(d, &hasPytestHint, &hasRuffHint)
			}
			if len(deps) == 0 {
				deps = reqDeps
			}
		}
	}
	if devReqName, ok := found["requirements-dev.txt"]; ok {
		if content, ok := readTextFile(fsys, fsys.Join(root, devReqName)); ok {
			for _, d := range parseRequirementsTxt(content) {
				checkPythonToolDep(d, &hasPytestHint, &hasRuffHint)
			}
		}
	}

	if projName == "" {
		projName = fallbackProjectName(fsys, root)
	}
	sort.Strings(deps)

	if hasPyproject || len(deps) > 0 || len(scripts) > 0 {
		outType := "Library"
		if len(scripts) > 0 {
			outType = "Exe"
		}
		rootPkg := SubProject{
			ID:              "pypkg:.",
			Name:            projName,
			Path:            ".",
			Kind:            SubProjectPackage,
			TargetFramework: requiresPython,
			Version:         projVersion,
			OutputType:      outType,
			Dependencies:    deps,
		}
		subProjects = append([]SubProject{rootPkg}, subProjects...)
	}

	envs := discoverPythonEnvs(fsys, root, dirs)

	if requiresPython != "" {
		meta["requires_python"] = requiresPython
	}
	if hasPytestHint {
		meta["has_pytest"] = "true"
	}
	if hasRuffHint {
		meta["has_ruff"] = "true"
	}

	tasks := buildPythonTasks(hasUvLock, hasPoetryLock, hasReqs, hasPyproject, hasPytestHint, hasRuffHint, scripts)

	return &Analysis{
		Kind:         KindPython,
		KindLabel:    KindPython.Label(),
		Name:         projName,
		SubProjects:  subProjects,
		Tasks:        tasks,
		Environments: envs,
		Metadata:     meta,
	}, true
}

func checkPythonToolDep(spec string, hasPytest, hasRuff *bool) {
	pkg := extractPythonDepName(spec)
	switch pkg {
	case "pytest", "pytest-cov", "pytest-asyncio":
		*hasPytest = true
	case "ruff":
		*hasRuff = true
	}
}

func extractPythonDepName(spec string) string {
	s := strings.TrimSpace(spec)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '=' || c == '<' || c == '>' || c == '~' || c == '!' || c == '[' || c == ';' || c == ' ' || c == '@' {
			s = s[:i]
			break
		}
	}
	return strings.ToLower(strings.TrimSpace(s))
}

func parseRequirementsTxt(content string) []string {
	var out []string
	sc := bufio.NewScanner(strings.NewReader(stripBOM(content)))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if idx := strings.IndexByte(line, '#'); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		if line == "" || strings.HasPrefix(line, "-") {
			continue
		}
		out = append(out, line)
	}
	return out
}

func discoverPythonEnvs(fsys vfs.FS, root string, dirs map[string]string) []Environment {
	candidates := []string{".venv", "venv", "env", ".conda"}
	preferWindows := fsys.Local() && runtime.GOOS == "windows" && !strings.HasPrefix(root, "//")

	var probeOrder [][]string
	if preferWindows {
		probeOrder = [][]string{
			{"Scripts", "python.exe"},
			{"python.exe"},
			{"bin", "python"},
			{"bin", "python3"},
		}
	} else {
		probeOrder = [][]string{
			{"bin", "python"},
			{"bin", "python3"},
			{"Scripts", "python.exe"},
			{"python.exe"},
		}
	}

	var envs []Environment
	for _, cand := range candidates {
		dirName, ok := dirs[cand]
		if !ok {
			continue
		}
		venvRoot := fsys.Join(root, dirName)
		var interpPath string
		for _, parts := range probeOrder {
			elems := append([]string{venvRoot}, parts...)
			p := fsys.Join(elems...)
			if ent, exists := statExists(fsys, p); exists && !ent.Dir {
				interpPath = p
				break
			}
		}
		if interpPath == "" {
			continue
		}

		kind := "venv"
		if cand == ".conda" {
			kind = "conda"
		}
		ver := parsePyVenvVersion(fsys, fsys.Join(venvRoot, "pyvenv.cfg"))
		envs = append(envs, Environment{
			ID:      kind + ":" + dirName,
			Name:    dirName,
			Kind:    kind,
			Path:    interpPath,
			Version: ver,
			Env:     map[string]string{"VIRTUAL_ENV": venvRoot},
			Default: len(envs) == 0,
		})
	}
	return envs
}

func parsePyVenvVersion(fsys vfs.FS, cfgPath string) string {
	content, ok := readTextFile(fsys, cfgPath)
	if !ok {
		return ""
	}
	sc := bufio.NewScanner(strings.NewReader(content))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.ToLower(strings.TrimSpace(k))
		if k == "version" || k == "version_info" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func buildPythonTasks(hasUvLock, hasPoetryLock, hasReqs, hasPyproject, hasPytestHint, hasRuffHint bool, scripts map[string]string) []Task {
	var tasks []Task

	if hasUvLock {
		tasks = append(tasks, Task{
			ID:      "python:uv-sync",
			Name:    "uv sync",
			Kind:    TaskRestore,
			Command: "uv",
			Args:    []string{"sync"},
		})
	}
	if hasPoetryLock {
		tasks = append(tasks, Task{
			ID:      "python:poetry-install",
			Name:    "poetry install",
			Kind:    TaskRestore,
			Command: "poetry",
			Args:    []string{"install"},
		})
	}
	if hasReqs {
		tasks = append(tasks, Task{
			ID:      "python:pip-install",
			Name:    "pip install -r requirements.txt",
			Kind:    TaskRestore,
			Command: "pip",
			Args:    []string{"install", "-r", "requirements.txt"},
		})
	} else if !hasUvLock && !hasPoetryLock && hasPyproject {
		tasks = append(tasks, Task{
			ID:      "python:pip-editable",
			Name:    "pip install -e .",
			Kind:    TaskRestore,
			Command: "pip",
			Args:    []string{"install", "-e", "."},
		})
	}

	// Standard Python testing, linting, and formatting tasks.
	if hasPytestHint || hasPyproject || hasReqs {
		tasks = append(tasks, Task{
			ID:      "python:pytest",
			Name:    "pytest",
			Kind:    TaskTest,
			Command: "pytest",
		})
	}
	if hasRuffHint || hasPyproject {
		tasks = append(tasks,
			Task{
				ID:      "python:ruff-check",
				Name:    "ruff check",
				Kind:    TaskLint,
				Command: "ruff",
				Args:    []string{"check", "."},
			},
			Task{
				ID:      "python:ruff-format",
				Name:    "ruff format",
				Kind:    TaskFormat,
				Command: "ruff",
				Args:    []string{"format", "."},
			},
		)
	}

	// Runnable console scripts declared in pyproject.toml.
	scriptNames := make([]string, 0, len(scripts))
	for name := range scripts {
		scriptNames = append(scriptNames, name)
	}
	sort.Strings(scriptNames)
	for _, name := range scriptNames {
		if hasUvLock {
			tasks = append(tasks, Task{
				ID:      "python:run:" + name,
				Name:    "Run " + name,
				Kind:    TaskRun,
				Command: "uv",
				Args:    []string{"run", name},
			})
		} else {
			tasks = append(tasks, Task{
				ID:      "python:run:" + name,
				Name:    "Run " + name,
				Kind:    TaskRun,
				Command: name,
			})
		}
	}

	return tasks
}
