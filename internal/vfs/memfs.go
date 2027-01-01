package vfs

import (
	"fmt"
	"io"
	pathpkg "path"
	"strings"
	"sync"
	"time"
)

// MemFS is an in-memory POSIX filesystem: tests use it to exercise remote-FS
// consumers (filetree, editorpane) and a reference for FS implementers.
type MemFS struct {
	mu    sync.Mutex
	Dirs  map[string][]Entry   // dir path → entries
	Files map[string][]byte    // file path → content
	Mtime map[string]time.Time // file path → modtime
}

func NewMemFS() *MemFS {
	return &MemFS{Dirs: map[string][]Entry{}, Files: map[string][]byte{}, Mtime: map[string]time.Time{}}
}

func (m *MemFS) AddDir(dir string, entries ...Entry) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Dirs[dir] = append(m.Dirs[dir], entries...)
}
func (m *MemFS) AddFile(path, content string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Files[path] = []byte(content)
	m.Mtime[path] = time.Now()
	dir, name := pathpkg.Dir(path), pathpkg.Base(path)
	m.Dirs[dir] = append(m.Dirs[dir], Entry{Name: name, Dir: false, Size: int64(len(content)), ModTime: time.Now()})
}

func (m *MemFS) ReadDir(dir string) ([]Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ents, ok := m.Dirs[dir]
	if !ok {
		return nil, fmt.Errorf("no dir %s", dir)
	}
	return ents, nil
}
func (m *MemFS) Read(p string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if b, ok := m.Files[p]; ok {
		return b, nil
	}
	return nil, fmt.Errorf("no file %s", p)
}
func (m *MemFS) ReadRange(p string, off, n int64) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.Files[p]
	if !ok {
		return nil, fmt.Errorf("no file %s", p)
	}
	if off >= int64(len(b)) {
		return nil, io.EOF
	}
	return b[off:min(int64(len(b)), off+n)], nil
}
func (m *MemFS) Write(p string, b []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Files[p] = b
	m.Mtime[p] = time.Now()
	return nil
}
func (m *MemFS) ReadTo(p string, w io.Writer) error {
	b, err := m.Read(p)
	if err != nil {
		return err
	}
	_, err = w.Write(b)
	return err
}
func (m *MemFS) WriteFrom(p string, r io.Reader) error {
	b, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	return m.Write(p, b)
}
func (m *MemFS) Remove(p string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	prefix := p + "/"
	for k := range m.Files {
		if k == p || strings.HasPrefix(k, prefix) {
			delete(m.Files, k)
		}
	}
	for k := range m.Dirs {
		if k == p || strings.HasPrefix(k, prefix) {
			delete(m.Dirs, k)
		}
	}
	return nil
}
func (m *MemFS) Rename(old, new string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if b, ok := m.Files[old]; ok {
		m.Files[new] = b
		delete(m.Files, old)
	}
	return nil
}
func (m *MemFS) MkdirAll(string) error { return nil }
func (m *MemFS) Stat(p string) (Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if b, ok := m.Files[p]; ok {
		return Entry{Name: pathpkg.Base(p), Size: int64(len(b)), ModTime: m.Mtime[p]}, nil
	}
	if _, ok := m.Dirs[p]; ok {
		return Entry{Name: pathpkg.Base(p), Dir: true}, nil
	}
	return Entry{}, fmt.Errorf("no path %s", p)
}

func (m *MemFS) Abs(p string) (string, error) { return pathpkg.Clean(p), nil }
func (m *MemFS) Clean(p string) string        { return pathpkg.Clean(p) }
func (m *MemFS) Join(e ...string) string      { return pathpkg.Join(e...) }
func (m *MemFS) Base(p string) string         { return pathpkg.Base(p) }
func (m *MemFS) Dir(p string) string          { return pathpkg.Dir(p) }
func (m *MemFS) IsAbs(p string) bool          { return strings.HasPrefix(p, "/") }
func (m *MemFS) Local() bool                  { return false }
func (m *MemFS) Rel(root, p string) (string, error) {
	root = pathpkg.Clean(root)
	p = pathpkg.Clean(p)
	if p == root {
		return ".", nil
	}
	if root == "/" {
		if strings.HasPrefix(p, "/") && p != "/" {
			return strings.TrimPrefix(p, "/"), nil
		}
		return "", fmt.Errorf("vfs: %s not under %s", p, root)
	}
	prefix := root + "/"
	if strings.HasPrefix(p, prefix) {
		return p[len(prefix):], nil
	}
	return "", fmt.Errorf("vfs: %s not under %s", p, root)
}
