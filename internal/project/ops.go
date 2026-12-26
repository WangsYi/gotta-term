package project

import (
	"errors"
	"fmt"
	"path"
	"runtime"
	"strings"

	"gotta/internal/vfs"
)

var (
	ErrInvalidName   = errors.New("project ops: invalid file or directory name")
	ErrPathTraversal = errors.New("project ops: path escapes project root")
	ErrAlreadyExists = errors.New("project ops: target already exists")
	ErrNotFound      = errors.New("project ops: path not found")
)

var windowsReservedNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true,
	"COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true,
	"LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// ValidateName checks whether name is a safe single file or directory name
// across Windows, WSL, and POSIX filesystems.
func ValidateName(name string) error {
	if name == "" || strings.TrimSpace(name) == "" {
		return fmt.Errorf("%w: empty name", ErrInvalidName)
	}
	if name == "." || name == ".." {
		return fmt.Errorf("%w: %q is reserved", ErrInvalidName, name)
	}
	if strings.ContainsAny(name, `/\`) {
		return fmt.Errorf("%w: %q contains path separator", ErrInvalidName, name)
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c < 0x20 || c == 0x7f {
			return fmt.Errorf("%w: %q contains control character", ErrInvalidName, name)
		}
	}
	if strings.ContainsAny(name, `<>:"|?*`) {
		return fmt.Errorf("%w: %q contains forbidden character", ErrInvalidName, name)
	}
	if strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
		return fmt.Errorf("%w: %q cannot end with dot or space", ErrInvalidName, name)
	}
	stem := name
	if dot := strings.IndexByte(stem, '.'); dot >= 0 {
		stem = stem[:dot]
	}
	if windowsReservedNames[strings.ToUpper(stem)] {
		return fmt.Errorf("%w: %q is a reserved Windows device name", ErrInvalidName, name)
	}
	return nil
}

// ResolveSafePath resolves relPath inside root on fsys, rejecting absolute paths,
// drive-letter prefixes, NUL bytes, and any traversal outside root.
func ResolveSafePath(fsys vfs.FS, root, relPath string) (string, error) {
	if fsys == nil {
		fsys = vfs.Local
	}
	if root == "" {
		return "", fmt.Errorf("%w: empty project root", ErrPathTraversal)
	}
	if strings.ContainsRune(relPath, 0) {
		return "", fmt.Errorf("%w: NUL byte in path", ErrPathTraversal)
	}
	trimmed := strings.TrimSpace(relPath)
	if trimmed == "" {
		return "", fmt.Errorf("%w: empty relative path", ErrInvalidName)
	}
	if fsys.IsAbs(trimmed) || strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, `\`) {
		return "", fmt.Errorf("%w: absolute path %q not allowed", ErrPathTraversal, relPath)
	}
	if len(trimmed) >= 2 && trimmed[1] == ':' && ((trimmed[0] >= 'a' && trimmed[0] <= 'z') || (trimmed[0] >= 'A' && trimmed[0] <= 'Z')) {
		return "", fmt.Errorf("%w: drive-prefixed path %q not allowed", ErrPathTraversal, relPath)
	}

	rootClean := fsys.Clean(root)
	if abs, err := fsys.Abs(rootClean); err == nil && abs != "" {
		rootClean = abs
	}

	// Normalize separators and inspect segments before joining onto root.
	slash := strings.ReplaceAll(trimmed, `\`, "/")
	cleaned := path.Clean(slash)
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", fmt.Errorf("%w: %q escapes root", ErrPathTraversal, relPath)
	}
	if cleaned == "." {
		return rootClean, nil
	}

	segs := strings.Split(cleaned, "/")
	elems := make([]string, 0, 1+len(segs))
	elems = append(elems, rootClean)
	for _, seg := range segs {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return "", fmt.Errorf("%w: %q escapes root", ErrPathTraversal, relPath)
		}
		elems = append(elems, seg)
	}

	target := fsys.Clean(fsys.Join(elems...))
	rel, err := fsys.Rel(rootClean, target)
	if err != nil {
		return "", fmt.Errorf("%w: %q outside root: %v", ErrPathTraversal, relPath, err)
	}
	relSlash := strings.ReplaceAll(rel, `\`, "/")
	if relSlash == ".." || strings.HasPrefix(relSlash, "../") {
		return "", fmt.Errorf("%w: %q escapes root", ErrPathTraversal, relPath)
	}
	return target, nil
}

func validateRelSegments(relPath string) error {
	slash := strings.ReplaceAll(strings.TrimSpace(relPath), `\`, "/")
	cleaned := path.Clean(slash)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return fmt.Errorf("%w: %q", ErrPathTraversal, relPath)
	}
	for _, seg := range strings.Split(cleaned, "/") {
		if err := ValidateName(seg); err != nil {
			return err
		}
	}
	return nil
}

// CreateFile creates a new file at relPath inside root with content.
// Fails with ErrAlreadyExists if a file or directory already exists there.
func CreateFile(fsys vfs.FS, root, relPath string, content []byte) (string, error) {
	if fsys == nil {
		fsys = vfs.Local
	}
	target, err := ResolveSafePath(fsys, root, relPath)
	if err != nil {
		return "", err
	}
	if err := validateRelSegments(relPath); err != nil {
		return "", err
	}
	if _, exists := statExists(fsys, target); exists {
		return "", fmt.Errorf("%w: %s", ErrAlreadyExists, relPath)
	}
	parent := fsys.Dir(target)
	if parent != "" && parent != target {
		if err := fsys.MkdirAll(parent); err != nil {
			return "", fmt.Errorf("project ops: mkdir %s: %w", parent, err)
		}
	}
	if content == nil {
		content = []byte{}
	}
	if err := fsys.Write(target, content); err != nil {
		return "", fmt.Errorf("project ops: write %s: %w", relPath, err)
	}
	return target, nil
}

// CreateDir creates a new directory (and intermediate parents) at relPath inside root.
// Fails with ErrAlreadyExists if the target already exists.
func CreateDir(fsys vfs.FS, root, relPath string) (string, error) {
	if fsys == nil {
		fsys = vfs.Local
	}
	target, err := ResolveSafePath(fsys, root, relPath)
	if err != nil {
		return "", err
	}
	if err := validateRelSegments(relPath); err != nil {
		return "", err
	}
	if _, exists := statExists(fsys, target); exists {
		return "", fmt.Errorf("%w: %s", ErrAlreadyExists, relPath)
	}
	if err := fsys.MkdirAll(target); err != nil {
		return "", fmt.Errorf("project ops: mkdir %s: %w", relPath, err)
	}
	return target, nil
}

// Rename renames or moves oldRelPath to newRelPath within root.
// Both paths are relative to root and guarded against escaping root.
func Rename(fsys vfs.FS, root, oldRelPath, newRelPath string) (string, error) {
	if fsys == nil {
		fsys = vfs.Local
	}
	oldPath, err := ResolveSafePath(fsys, root, oldRelPath)
	if err != nil {
		return "", err
	}
	newPath, err := ResolveSafePath(fsys, root, newRelPath)
	if err != nil {
		return "", err
	}
	if err := validateRelSegments(newRelPath); err != nil {
		return "", err
	}
	rootClean := fsys.Clean(root)
	if abs, err := fsys.Abs(rootClean); err == nil && abs != "" {
		rootClean = abs
	}
	if oldPath == rootClean || newPath == rootClean {
		return "", fmt.Errorf("%w: cannot rename project root", ErrPathTraversal)
	}
	if _, exists := statExists(fsys, oldPath); !exists {
		return "", fmt.Errorf("%w: %s", ErrNotFound, oldRelPath)
	}
	if oldPath == newPath {
		return newPath, nil
	}
	caseOnlyWinRename := fsys.Local() && runtime.GOOS == "windows" && strings.EqualFold(oldPath, newPath)
	if !caseOnlyWinRename {
		if _, exists := statExists(fsys, newPath); exists {
			return "", fmt.Errorf("%w: %s", ErrAlreadyExists, newRelPath)
		}
	}
	parent := fsys.Dir(newPath)
	if parent != "" && parent != newPath {
		if err := fsys.MkdirAll(parent); err != nil {
			return "", fmt.Errorf("project ops: mkdir %s: %w", parent, err)
		}
	}
	if err := fsys.Rename(oldPath, newPath); err != nil {
		return "", fmt.Errorf("project ops: rename %s -> %s: %w", oldRelPath, newRelPath, err)
	}
	return newPath, nil
}

// Delete removes a file or directory at relPath inside root.
// Refuses to delete root itself or paths outside root.
func Delete(fsys vfs.FS, root, relPath string) error {
	if fsys == nil {
		fsys = vfs.Local
	}
	target, err := ResolveSafePath(fsys, root, relPath)
	if err != nil {
		return err
	}
	rootClean := fsys.Clean(root)
	if abs, err := fsys.Abs(rootClean); err == nil && abs != "" {
		rootClean = abs
	}
	if target == rootClean {
		return fmt.Errorf("%w: cannot delete project root", ErrPathTraversal)
	}
	if _, exists := statExists(fsys, target); !exists {
		return fmt.Errorf("%w: %s", ErrNotFound, relPath)
	}
	if err := fsys.Remove(target); err != nil {
		return fmt.Errorf("project ops: remove %s: %w", relPath, err)
	}
	return nil
}

// Duplicate copies a file or directory at relPath to a non-colliding sibling
// inside root (e.g. "app.go" -> "app copy.go", "app copy 2.go") and returns
// the created path.
func Duplicate(fsys vfs.FS, root, relPath string) (string, error) {
	if fsys == nil {
		fsys = vfs.Local
	}
	srcPath, err := ResolveSafePath(fsys, root, relPath)
	if err != nil {
		return "", err
	}
	rootClean := fsys.Clean(root)
	if abs, err := fsys.Abs(rootClean); err == nil && abs != "" {
		rootClean = abs
	}
	if srcPath == rootClean {
		return "", fmt.Errorf("%w: cannot duplicate project root", ErrPathTraversal)
	}
	ent, exists := statExists(fsys, srcPath)
	if !exists {
		return "", fmt.Errorf("%w: %s", ErrNotFound, relPath)
	}

	parent := fsys.Dir(srcPath)
	base := fsys.Base(srcPath)
	dstPath := pickDuplicatePath(fsys, parent, base, ent.Dir)

	if ent.Dir {
		if err := copyDirRecursive(fsys, srcPath, dstPath); err != nil {
			return "", fmt.Errorf("project ops: duplicate dir %s: %w", relPath, err)
		}
		return dstPath, nil
	}

	data, err := fsys.Read(srcPath)
	if err != nil {
		return "", fmt.Errorf("project ops: read %s: %w", relPath, err)
	}
	if err := fsys.Write(dstPath, data); err != nil {
		return "", fmt.Errorf("project ops: write %s: %w", dstPath, err)
	}
	return dstPath, nil
}

func pickDuplicatePath(fsys vfs.FS, parent, base string, isDir bool) string {
	stem, ext := splitStemExt(base, isDir)
	for i := 1; ; i++ {
		var name string
		if i == 1 {
			name = stem + " copy" + ext
		} else {
			name = fmt.Sprintf("%s copy %d%s", stem, i, ext)
		}
		cand := fsys.Join(parent, name)
		if _, exists := statExists(fsys, cand); !exists {
			return cand
		}
	}
}

func splitStemExt(name string, isDir bool) (string, string) {
	if isDir {
		return name, ""
	}
	// Preserve leading dot for dotfiles like ".env" (no extension).
	idx := strings.LastIndexByte(name, '.')
	if idx <= 0 {
		return name, ""
	}
	return name[:idx], name[idx:]
}

func copyDirRecursive(fsys vfs.FS, src, dst string) error {
	if err := fsys.MkdirAll(dst); err != nil {
		return err
	}
	entries, err := fsys.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range entries {
		s := fsys.Join(src, e.Name)
		d := fsys.Join(dst, e.Name)
		if e.Dir {
			if err := copyDirRecursive(fsys, s, d); err != nil {
				return err
			}
			continue
		}
		b, err := fsys.Read(s)
		if err != nil {
			return err
		}
		if err := fsys.Write(d, b); err != nil {
			return err
		}
	}
	return nil
}
