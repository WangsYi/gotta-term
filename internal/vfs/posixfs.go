package vfs

import (
	"fmt"
	"io"
	pathpkg "path"
	"strings"
)

// PosixFS is a local filesystem addressed by /-separated paths: WSL's
// //wsl.localhost/<distro> UNC roots only resolve in this form — Go's
// Windows path layer rewrites a leading \\ into a \\?\UNC\ name the
// wsl pseudo-provider can't resolve, while the // spelling passes
// through to Win32 unchanged.
type PosixFS struct{}

var Posix PosixFS

// IO methods delegate to the host's os calls, which accept // paths.
func (PosixFS) ReadDir(dir string) ([]Entry, error) { return LocalFS{}.ReadDir(dir) }
func (PosixFS) Read(p string) ([]byte, error)       { return LocalFS{}.Read(p) }
func (PosixFS) Write(p string, b []byte) error      { return LocalFS{}.Write(p, b) }
func (PosixFS) ReadRange(p string, off, n int64) ([]byte, error) {
	return LocalFS{}.ReadRange(p, off, n)
}
func (PosixFS) ReadTo(p string, w io.Writer) error  { return LocalFS{}.ReadTo(p, w) }
func (PosixFS) WriteFrom(p string, r io.Reader) error {
	return LocalFS{}.WriteFrom(p, r)
}
func (PosixFS) Remove(p string) error        { return LocalFS{}.Remove(p) }
func (PosixFS) Rename(o, n string) error     { return LocalFS{}.Rename(o, n) }
func (PosixFS) MkdirAll(p string) error      { return LocalFS{}.MkdirAll(p) }
func (PosixFS) Stat(p string) (Entry, error) { return LocalFS{}.Stat(p) }
func (PosixFS) Local() bool                  { return true }

// Path ops are posix with one twist: a leading // is kept — Go's
// path.Clean collapses it to /, and //wsl.localhost is the only UNC
// spelling that resolves (the \\ form fails at the OS level).
func posixClean(p string) string {
	c := pathpkg.Clean(p)
	if strings.HasPrefix(p, "//") && !strings.HasPrefix(c, "//") {
		return "/" + c
	}
	return c
}

func (PosixFS) Abs(p string) (string, error) { return posixClean(p), nil }
func (PosixFS) Clean(p string) string        { return posixClean(p) }
func (PosixFS) Join(e ...string) string {
	unc := false
	for _, s := range e {
		if s != "" {
			unc = strings.HasPrefix(s, "//")
			break
		}
	}
	p := pathpkg.Join(e...)
	if unc && strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "//") {
		return "/" + p
	}
	return p
}
func (PosixFS) Base(p string) string { return pathpkg.Base(p) }
func (PosixFS) Dir(p string) string {
	d := pathpkg.Dir(p)
	if strings.HasPrefix(p, "//") && strings.HasPrefix(d, "/") && !strings.HasPrefix(d, "//") {
		return "/" + d
	}
	return d
}
func (PosixFS) IsAbs(p string) bool          { return strings.HasPrefix(p, "/") }
func (PosixFS) Rel(root, p string) (string, error) {
	root = posixClean(root)
	p = posixClean(p)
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
