package project

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gotta/internal/vfs"
)

func TestStore_RoundtripAndDefaultPath(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("GOTTA_CONFIG_DIR", cfgDir)

	defPath, err := DefaultStorePath()
	if err != nil {
		t.Fatalf("DefaultStorePath: %v", err)
	}
	wantDef := filepath.Join(cfgDir, "projects.json")
	if defPath != wantDef {
		t.Fatalf("DefaultStorePath got %q, want %q", defPath, wantDef)
	}

	store := NewStore(defPath)
	// Missing file loads cleanly as empty.
	initial, err := store.Load()
	if err != nil || len(initial) != 0 {
		t.Fatalf("expected empty load on missing file, got (%v, %v)", initial, err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	in := []*Project{
		{
			ID:           "abc123",
			Name:         "Demo",
			RootPath:     "/repo/demo",
			TargetID:     "ssh:prod",
			Kind:         KindRust,
			KindLabel:    "Rust",
			Pinned:       true,
			LastOpenedAt: now,
			ActiveEnv:    "cargo-profile:release",
			CustomTasks: []Task{
				{ID: "custom:deploy", Name: "Deploy", Kind: TaskCustom, Command: "cargo", Args: []string{"build", "--release"}},
			},
			Metadata: map[string]string{"edition": "2024"},
		},
	}
	if err := store.Save(in); err != nil {
		t.Fatalf("Save: %v", err)
	}

	loaded, err := store.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(loaded) != 1 {
		t.Fatalf("expected 1 loaded project, got %d", len(loaded))
	}
	got := loaded[0]
	if got.ID != "abc123" || got.Name != "Demo" || got.TargetID != "ssh:prod" || !got.Pinned || got.ActiveEnv != "cargo-profile:release" {
		t.Errorf("roundtrip mismatch: %+v", got)
	}
	if len(got.CustomTasks) != 1 || got.CustomTasks[0].ID != "custom:deploy" {
		t.Errorf("custom tasks lost in roundtrip: %+v", got.CustomTasks)
	}
}

func TestManager_LifecycleRefreshTasksAndPersistence(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "projects.json")
	mgr, err := NewManager(storePath, nil)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	baseTime := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	step := 0
	mgr.now = func() time.Time {
		step++
		return baseTime.Add(time.Duration(step) * time.Minute)
	}

	var changeCount atomic.Int32
	unsub := mgr.OnChange(func() { changeCount.Add(1) })
	defer unsub()

	fsys := vfs.NewMemFS()
	fsys.AddDir("/ws/goapp", vfs.Entry{Name: "cmd", Dir: true})
	fsys.AddDir("/ws/goapp/cmd", vfs.Entry{Name: "srv", Dir: true})
	fsys.AddDir("/ws/goapp/cmd/srv")
	fsys.AddFile("/ws/goapp/go.mod", "module example.com/goapp\n\ngo 1.24.0\n")
	fsys.AddFile("/ws/goapp/cmd/srv/main.go", "package main\nfunc main() {}\n")

	fsys.AddDir("/ws/pyapp")
	fsys.AddFile("/ws/pyapp/pyproject.toml", "[project]\nname = \"pyapp\"\nversion = \"0.1.0\"\n")

	pGo, err := mgr.Open(context.Background(), "ssh:devbox", "/ws/goapp", fsys)
	if err != nil {
		t.Fatalf("Open goapp: %v", err)
	}
	if pGo.Kind != KindGo || pGo.ActiveSubProject != "cmd:cmd/srv" {
		t.Fatalf("unexpected opened goapp: kind=%q activeSub=%q", pGo.Kind, pGo.ActiveSubProject)
	}

	pPy, err := mgr.Register(context.Background(), "ssh:devbox", "/ws/pyapp", fsys)
	if err != nil {
		t.Fatalf("Register pyapp: %v", err)
	}

	// pyapp was opened later, so it sorts first until goapp is pinned.
	list := mgr.List()
	if len(list) != 2 || list[0].ID != pPy.ID || list[1].ID != pGo.ID {
		t.Fatalf("expected pyapp before goapp by recency, got %v", []string{list[0].Name, list[1].Name})
	}

	if err := mgr.Pin(pGo.ID, true); err != nil {
		t.Fatalf("Pin: %v", err)
	}
	list = mgr.List()
	if list[0].ID != pGo.ID {
		t.Fatalf("expected pinned goapp first, got %s", list[0].Name)
	}

	// Custom task add, override auto task, and merge.
	if err := mgr.AddCustomTask(pGo.ID, Task{
		Name:    "Bench",
		Command: "go",
		Args:    []string{"test", "-bench=.", "./..."},
	}); err != nil {
		t.Fatalf("AddCustomTask: %v", err)
	}
	if err := mgr.AddCustomTask(pGo.ID, Task{
		ID:      "go:test",
		Name:    "Test Race",
		Kind:    TaskTest,
		Command: "go",
		Args:    []string{"test", "-race", "./..."},
	}); err != nil {
		t.Fatalf("AddCustomTask override: %v", err)
	}

	tasks := mgr.TasksFor(pGo.ID)
	var sawOverriddenTest, sawBench bool
	for _, tk := range tasks {
		if tk.ID == "go:test" && tk.CommandLine() == "go test -race ./..." {
			sawOverriddenTest = true
		}
		if tk.ID == "custom:bench" && tk.Kind == TaskCustom {
			sawBench = true
		}
	}
	if !sawOverriddenTest || !sawBench {
		t.Fatalf("TasksFor merge failed: %+v", tasks)
	}

	// Active subproject & env setters + persistence across Refresh.
	if err := mgr.SetActiveSubProject(pGo.ID, "gomod:."); err != nil {
		t.Fatalf("SetActiveSubProject: %v", err)
	}
	if err := mgr.SetActiveEnv(pGo.ID, "Go 1.24.0"); err != nil {
		t.Fatalf("SetActiveEnv: %v", err)
	}

	// Add a new cmd binary and Refresh.
	fsys.AddDir("/ws/goapp/cmd", vfs.Entry{Name: "worker", Dir: true})
	fsys.AddDir("/ws/goapp/cmd/worker")
	fsys.AddFile("/ws/goapp/cmd/worker/main.go", "package main\nfunc main() {}\n")

	refreshed, err := mgr.Refresh(context.Background(), pGo.ID, fsys)
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if !refreshed.Pinned || refreshed.ActiveSubProject != "gomod:." || refreshed.ActiveEnv != "go:1.24.0" {
		t.Errorf("Refresh did not preserve user state: %+v", refreshed)
	}
	if len(refreshed.CustomTasks) != 2 {
		t.Errorf("Refresh lost custom tasks: %+v", refreshed.CustomTasks)
	}
	if len(refreshed.SubProjects) != 3 {
		t.Errorf("Refresh did not pick up new worker binary: %+v", refreshed.SubProjects)
	}

	// Remove custom task.
	if err := mgr.RemoveCustomTask(pGo.ID, "custom:bench"); err != nil {
		t.Fatalf("RemoveCustomTask: %v", err)
	}
	if err := mgr.RemoveCustomTask(pGo.ID, "nonexistent"); !errors.Is(err, ErrTaskNotFound) {
		t.Fatalf("expected ErrTaskNotFound, got %v", err)
	}

	// Reload from disk in a fresh Manager to verify persistence.
	mgr2, err := NewManager(storePath, nil)
	if err != nil {
		t.Fatalf("reload NewManager: %v", err)
	}
	reloaded, ok := mgr2.Get(pGo.ID)
	if !ok {
		t.Fatalf("expected goapp in reloaded manager")
	}
	if !reloaded.Pinned || reloaded.ActiveSubProject != "gomod:." || len(reloaded.CustomTasks) != 1 {
		t.Errorf("reloaded state mismatch: %+v", reloaded)
	}

	if err := mgr2.Remove(pPy.ID); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, ok := mgr2.Get(pPy.ID); ok {
		t.Errorf("expected pyapp removed")
	}
	if changeCount.Load() == 0 {
		t.Errorf("expected OnChange notifications to fire")
	}
}

func TestManager_FindByPathAndTargetIsolation(t *testing.T) {
	mgr := NewInMemoryManager(nil)
	fsys := vfs.NewMemFS()
	fsys.AddDir("/workspace")
	fsys.AddDir("/workspace/subapp")
	fsys.AddDir("/workspace2")

	pRoot, err := mgr.Open(context.Background(), "ssh:host1", "/workspace", fsys)
	if err != nil {
		t.Fatal(err)
	}
	pSub, err := mgr.Open(context.Background(), "ssh:host1", "/workspace/subapp", fsys)
	if err != nil {
		t.Fatal(err)
	}

	// Deepest enclosing project wins.
	if got, ok := mgr.FindByPath("ssh:host1", "/workspace/subapp/src/main.go"); !ok || got.ID != pSub.ID {
		t.Fatalf("expected deepest enclosing subapp, got (%+v, %v)", got, ok)
	}
	if got, ok := mgr.FindByPath("ssh:host1", "/workspace/README.md"); !ok || got.ID != pRoot.ID {
		t.Fatalf("expected root workspace, got (%+v, %v)", got, ok)
	}
	// Prefix boundary check: /workspace2 must NOT match /workspace.
	if got, ok := mgr.FindByPath("ssh:host1", "/workspace2/foo.go"); ok {
		t.Fatalf("prefix collision: /workspace2 should not match %+v", got)
	}
	// TargetID isolation: ssh:host2 must not match ssh:host1 projects.
	if got, ok := mgr.FindByPath("ssh:host2", "/workspace/README.md"); ok {
		t.Fatalf("target isolation violated: %+v", got)
	}

	// Local Windows case-insensitive path matching.
	dir := t.TempDir()
	pLocal, err := mgr.Open(context.Background(), TargetLocal, dir, vfs.Local)
	if err != nil {
		t.Fatal(err)
	}
	nestedFile := filepath.Join(dir, "pkg", "file.go")
	if got, ok := mgr.FindByPath("", nestedFile); !ok || got.ID != pLocal.ID {
		t.Fatalf("expected local enclosing project for %s, got (%+v, %v)", nestedFile, got, ok)
	}

	// WSL UNC path matching works across // and \\ spellings (matching vfs.PosixFS).
	wslFS := uncMemFS{vfs.NewMemFS()}
	wslRoot := "//wsl.localhost/Ubuntu/home/dev/proj"
	wslFS.AddDir(wslRoot)
	pWSL, err := mgr.Open(context.Background(), "wsl:Ubuntu", wslRoot, wslFS)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := mgr.FindByPath("wsl:Ubuntu", `\\wsl.localhost\Ubuntu\home\dev\proj\src\lib.rs`); !ok || got.ID != pWSL.ID {
		t.Fatalf("expected WSL UNC FindByPath to match across slash forms, got (%+v, %v)", got, ok)
	}
}

// uncMemFS wraps vfs.MemFS preserving leading "//" just like vfs.PosixFS does for WSL UNC roots.
type uncMemFS struct{ *vfs.MemFS }

func (u uncMemFS) Abs(p string) (string, error) { return vfs.Posix.Abs(p) }
func (u uncMemFS) Clean(p string) string        { return vfs.Posix.Clean(p) }

func TestManager_ConcurrentAccess(t *testing.T) {
	mgr := NewInMemoryManager(nil)
	fsys := vfs.NewMemFS()
	fsys.AddDir("/repo")
	fsys.AddFile("/repo/go.mod", "module example.com/race\n\ngo 1.24\n")

	p, err := mgr.Open(context.Background(), "ssh:race", "/repo", fsys)
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_, _ = mgr.Get(p.ID)
				_ = mgr.List()
				_, _ = mgr.FindByPath("ssh:race", "/repo/sub/a.go")
				_ = mgr.TasksFor(p.ID)
				if n%2 == 0 {
					_ = mgr.Pin(p.ID, j%2 == 0)
				} else {
					_, _ = mgr.Refresh(context.Background(), p.ID, fsys)
				}
			}
		}(i)
	}
	wg.Wait()
}
