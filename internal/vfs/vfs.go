// Package vfs is the filesystem layer behind the file explorer and the
// editor: local files (including \\wsl UNC roots) or a remote host
// reached by running its `ssh` command per operation.
package vfs

import (
	"io"
	"os"
	"path/filepath"
	"time"
)

// Entry is one directory listing row: a name and what it is.
type Entry struct {
	Name    string
	Dir     bool
	Size    int64
	ModTime time.Time
}

// FS walks and edits a filesystem. Paths are opaque strings in the FS's
// own syntax — Windows/UNC locally, POSIX remotely — and Join/Rel give
// that syntax's path operations.
type FS interface {
	ReadDir(dir string) ([]Entry, error)
	Read(path string) ([]byte, error)
	// ReadRange returns up to n bytes starting at offset off — the log
	// viewer's window reads, which never pull the whole file.
	ReadRange(path string, off, n int64) ([]byte, error)
	Write(path string, b []byte) error
	// ReadTo streams a file into w; WriteFrom writes r into a file.
	// Transfers wrap these with a counting writer for progress.
	ReadTo(path string, w io.Writer) error
	WriteFrom(path string, r io.Reader) error
	Remove(path string) error
	Rename(old, new string) error
	MkdirAll(path string) error
	Stat(path string) (Entry, error)
	// Abs resolves p to the FS's absolute form: filepath.Abs locally,
	// Clean where paths are already absolute (posix UNC, remote).
	Abs(p string) (string, error)
	Clean(p string) string
	Join(elem ...string) string
	Base(p string) string
	Dir(p string) string
	Rel(root, p string) (string, error)
	IsAbs(p string) bool
	// Local reports a filesystem os calls reach (native + \\wsl UNC):
	// watchers, reveals and cd items only make sense there.
	Local() bool
}

// LocalFS is the host's filesystem: UNC roots (\\wsl.localhost\<distro>)
// work unchanged, so WSL trees need no special casing.
type LocalFS struct{}

var Local LocalFS

func (LocalFS) ReadDir(dir string) ([]Entry, error) {
	des, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(des))
	for _, de := range des {
		e := Entry{Name: de.Name(), Dir: de.IsDir()}
		if fi, err := de.Info(); err == nil {
			e.Size, e.ModTime = fi.Size(), fi.ModTime()
		}
		out = append(out, e)
	}
	return out, nil
}

func (LocalFS) Read(path string) ([]byte, error)  { return os.ReadFile(path) }
func (LocalFS) Write(path string, b []byte) error { return os.WriteFile(path, b, 0o644) }

func (LocalFS) ReadRange(path string, off, n int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, n)
	m, err := f.ReadAt(buf, off)
	return buf[:m], err
}

func (LocalFS) ReadTo(path string, w io.Writer) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(w, f)
	return err
}

func (LocalFS) WriteFrom(path string, r io.Reader) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	cerr := f.Close()
	if err != nil {
		return err
	}
	return cerr
}
func (LocalFS) Remove(path string) error     { return os.RemoveAll(path) }
func (LocalFS) Rename(old, new string) error { return os.Rename(old, new) }
func (LocalFS) MkdirAll(path string) error   { return os.MkdirAll(path, 0o755) }

func (LocalFS) Stat(path string) (Entry, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return Entry{}, err
	}
	return Entry{Name: fi.Name(), Dir: fi.IsDir(), Size: fi.Size(), ModTime: fi.ModTime()}, nil
}

func (LocalFS) Abs(p string) (string, error) { return filepath.Abs(p) }
func (LocalFS) Clean(p string) string        { return filepath.Clean(p) }
func (LocalFS) Join(e ...string) string      { return filepath.Join(e...) }
func (LocalFS) Base(p string) string         { return filepath.Base(p) }
func (LocalFS) Dir(p string) string          { return filepath.Dir(p) }
func (LocalFS) IsAbs(p string) bool          { return filepath.IsAbs(p) }
func (LocalFS) Local() bool                  { return true }
func (LocalFS) Rel(root, p string) (string, error) {
	return filepath.Rel(root, p)
}
