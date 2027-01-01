// Package filetree is the project explorer's lazy file tree: directories
// load their children in a goroutine, .gitignore dims entries as Warp's
// italic ignored files do, and the UI drains results on its thread.
// Trees walk any vfs.FS — local disks, \\wsl UNC roots, or SSH hosts.
package filetree

import (
	"sort"
	"strings"
	"sync"
	"time"

	"gotta/internal/vfs"
)

// Entry is one file or directory in the tree.
type Entry struct {
	Path    string
	Name    string
	Dir     bool
	Ignored bool
	Size    int64 // files only
	ModTime time.Time
	// Depth is the node's nesting level below Root (0 for Root, 1 for direct children).
	Depth int
	// Children is set for expanded directories: nil while unloaded.
	Children []*Entry
	Loaded   bool
}

// Tree is a lazily-loaded file tree under Root. ReadDir calls run off
// the UI thread; Expand enqueues one and the channel from Results is
// drained by the view.
type Tree struct {
	Root       string
	FS         vfs.FS
	Ignore     *Matcher
	ShowHidden bool
	ShowSizes  bool

	mu      sync.Mutex
	nodes   map[string]*Entry
	epochs  map[string]int
	results chan loadResult
	ver     int // bumped on reload; stale results are dropped

	// OnLoad, when set, runs on the worker that finished a directory
	// load — typically services.Invalidate so the UI drains results
	// without waiting on an unrelated event.
	OnLoad func()
}

type loadResult struct {
	ver   int
	epoch int
	path  string
	kids  []*Entry
}

// New roots a tree at root on the local filesystem.
func New(root string) *Tree { return NewFS(vfs.Local, root) }

// NewFS roots a tree at root on fsys (vfs.Local or an SSH host).
func NewFS(fsys vfs.FS, root string) *Tree {
	if fsys == nil {
		fsys = vfs.Local
	}
	t := &Tree{
		Root:    fsys.Clean(root),
		FS:      fsys,
		nodes:   map[string]*Entry{},
		epochs:  map[string]int{},
		results: make(chan loadResult, 64),
	}
	t.Ignore = LoadIgnoresFS(fsys, root)
	rootEntry := &Entry{Path: t.Root, Name: fsys.Base(t.Root), Dir: true}
	t.nodes[t.Root] = rootEntry
	return t
}

// Entry returns the node for a path, or nil.
func (t *Tree) Entry(path string) *Entry {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.nodes[t.FS.Clean(path)]
}

// Expand loads a directory's children if needed (off-thread); Collapse
// hides them again.
func (t *Tree) Expand(path string) {
	p := t.FS.Clean(path)
	t.mu.Lock()
	e := t.nodes[p]
	if e == nil || e.Loaded {
		t.mu.Unlock()
		return
	}
	ver, epoch, ig, hidden, fsys, on := t.ver, t.epochs[p], t.Ignore, t.ShowHidden, t.FS, t.OnLoad
	t.mu.Unlock()
	go func() {
		kids := readDir(fsys, p, ig, hidden)
		t.results <- loadResult{ver: ver, epoch: epoch, path: p, kids: kids}
		if on != nil {
			on()
		}
	}()
}

// Collapse unloads a directory's visible children and cancels any in-flight
// Expand load for that directory or its descendants.
func (t *Tree) Collapse(path string) {
	p := t.FS.Clean(path)
	t.mu.Lock()
	t.epochs[p]++
	if e := t.nodes[p]; e != nil {
		for _, k := range collect(e) {
			t.epochs[k]++
			delete(t.nodes, k)
		}
		e.Loaded, e.Children = false, nil
	}
	t.mu.Unlock()
}

// CollapseAll collapses all expanded directories below Root while keeping
// Root itself loaded so top-level entries remain visible.
func (t *Tree) CollapseAll() {
	t.mu.Lock()
	root := t.nodes[t.Root]
	if root != nil && root.Loaded {
		for _, k := range root.Children {
			if k.Dir && k.Loaded {
				t.epochs[k.Path]++
				for _, desc := range collect(k) {
					t.epochs[desc]++
					delete(t.nodes, desc)
				}
				k.Loaded, k.Children = false, nil
			}
		}
	}
	t.mu.Unlock()
}

func collect(e *Entry) []string {
	var out []string
	for _, k := range e.Children {
		out = append(out, k.Path)
		out = append(out, collect(k)...)
	}
	return out
}

// Drain applies pending loads; call it at the top of the frame.
func (t *Tree) Drain() {
	for {
		select {
		case r := <-t.results:
			t.mu.Lock()
			if r.ver == t.ver && r.epoch == t.epochs[r.path] {
				if e := t.nodes[r.path]; e != nil {
					e.Children = r.kids
					e.Loaded = true
					for _, k := range r.kids {
						k.Depth = e.Depth + 1
						t.nodes[k.Path] = k
					}
				}
			}
			t.mu.Unlock()
		default:
			return
		}
	}
}

// ReloadPath reloads one directory in place (for fs watches and edits).
func (t *Tree) ReloadPath(path string) {
	p := t.FS.Clean(path)
	t.mu.Lock()
	t.epochs[p]++
	e := t.nodes[p]
	if e != nil && e.Loaded {
		for _, k := range collect(e) {
			t.epochs[k]++
			delete(t.nodes, k)
		}
		e.Loaded, e.Children = false, nil
	}
	t.mu.Unlock()
	t.Expand(p)
}

// Reload drops all loaded state and reloads the root.
func (t *Tree) Reload() {
	t.mu.Lock()
	t.ver++
	t.epochs = map[string]int{}
	t.nodes = map[string]*Entry{
		t.Root: {Path: t.Root, Name: t.FS.Base(t.Root), Dir: true},
	}
	ver := t.ver
	root := t.Root
	t.mu.Unlock()
	t.Expand(root)
	_ = ver
}

// Visible returns the entries to render in tree order: expanded
// directories' children inline after them.
func (t *Tree) Visible() []*Entry {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []*Entry
	root := t.nodes[t.Root]
	if root != nil {
		root.Depth = 0
	}
	out = append(out, root)
	var emit func(kids []*Entry, depth int)
	emit = func(kids []*Entry, depth int) {
		for _, k := range kids {
			k.Depth = depth
			out = append(out, k)
			if k.Dir && k.Loaded {
				emit(k.Children, depth+1)
			}
		}
	}
	if root != nil && root.Loaded {
		emit(root.Children, 1)
	}
	return out
}

// DepthOf returns the entry's depth below the root.
func (t *Tree) DepthOf(e *Entry) int {
	if e == nil || e.Path == t.Root {
		return 0
	}
	if e.Depth > 0 {
		return e.Depth
	}
	rel, err := t.FS.Rel(t.Root, e.Path)
	if err != nil || rel == "." {
		return 0
	}
	return strings.Count(rel, "/") + strings.Count(rel, "\\") + 1
}

func readDir(fsys vfs.FS, dir string, ig *Matcher, showHidden bool) []*Entry {
	des, err := fsys.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []*Entry
	for _, de := range des {
		name := de.Name
		if !showHidden && strings.HasPrefix(name, ".") {
			continue
		}
		p := fsys.Join(dir, name)
		e := &Entry{Path: p, Name: name, Dir: de.Dir, Size: de.Size, ModTime: de.ModTime}
		if ig != nil && ig.Match(p, de.Dir) {
			e.Ignored = true
		}
		out = append(out, e)
	}
	// Warp orders directories first, then files, alphabetically.
	sort.Slice(out, func(i, j int) bool {
		if out[i].Dir != out[j].Dir {
			return out[i].Dir
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}
