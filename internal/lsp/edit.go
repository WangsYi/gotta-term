package lsp

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// FileEditPlan describes the ordered edits (reverse position order) and/or
// resource operation targeting one file in a WorkspaceEdit.
type FileEditPlan struct {
	URI      string
	Path     string
	Edits    []TextEdit // sorted in reverse order so sequential application preserves offsets
	Create   bool
	Delete   bool
	RenameTo string
}

// ApplyWorkspaceEditOptions controls how ApplyWorkspaceEdit interacts with
// open editor buffers and on-disk files.
type ApplyWorkspaceEditOptions struct {
	// ReadBuffer checks whether path is currently open in an editor buffer.
	// When isOpen is true, text is transformed in-memory and returned in
	// WorkspaceEditResult.UpdatedBuffers without overwriting the disk file.
	ReadBuffer func(path string) (text string, isOpen bool)

	// WriteDisk enables modifying non-open files directly on disk (as well as
	// executing create/rename/delete resource operations). When false,
	// ApplyWorkspaceEdit computes all resulting file contents in memory and
	// populates UpdatedFiles without touching disk.
	WriteDisk bool
}

// WorkspaceEditResult summarizes the outcome of ApplyWorkspaceEdit.
type WorkspaceEditResult struct {
	// Plans contains the normalized per-file edit plans (reverse-sorted edits).
	Plans []FileEditPlan
	// UpdatedBuffers maps open buffer paths to their updated content.
	UpdatedBuffers map[string]string
	// UpdatedFiles maps all text-edited paths (open or disk) to their new text.
	UpdatedFiles map[string]string
	// ModifiedDiskFiles lists non-open paths written to disk.
	ModifiedDiskFiles []string
	// CreatedFiles lists paths created by CreateFile operations.
	CreatedFiles []string
	// DeletedFiles lists paths deleted by DeleteFile operations.
	DeletedFiles []string
	// RenamedFiles maps oldPath -> newPath for RenameFile operations.
	RenamedFiles map[string]string
}

type indexedEdit struct {
	origIdx int
	edit    TextEdit
}

type indexedByteEdit struct {
	origIdx int
	start   int
	end     int
	newText string
}

// SortTextEditsReverse returns a copy of edits sorted in strict reverse
// document order so applying them sequentially never shifts earlier positions.
// For identical positions (e.g. multiple zero-width insertions at the same
// point), higher original indices come first so lower indices end up earlier
// in the final text per the LSP specification.
func SortTextEditsReverse(edits []TextEdit) []TextEdit {
	if len(edits) <= 1 {
		out := make([]TextEdit, len(edits))
		copy(out, edits)
		return out
	}
	wrapped := make([]indexedEdit, len(edits))
	for i, e := range edits {
		wrapped[i] = indexedEdit{origIdx: i, edit: e}
	}
	sort.Slice(wrapped, func(i, j int) bool {
		a, b := wrapped[i], wrapped[j]
		if cmp := a.edit.Range.Start.Compare(b.edit.Range.Start); cmp != 0 {
			return cmp > 0
		}
		if cmp := a.edit.Range.End.Compare(b.edit.Range.End); cmp != 0 {
			return cmp > 0
		}
		return a.origIdx > b.origIdx
	})
	out := make([]TextEdit, len(edits))
	for i, w := range wrapped {
		out[i] = w.edit
	}
	return out
}

// ApplyTextEdits applies a set of LSP TextEdits to content safely in reverse
// UTF-8 byte offset order, preserving UTF-16 conversion accuracy and rejecting
// overlapping edits.
func ApplyTextEdits(content string, edits []TextEdit) (string, error) {
	if len(edits) == 0 {
		return content, nil
	}

	resolved := make([]indexedByteEdit, len(edits))
	for i, e := range edits {
		start, end := LSPRangeToUTF8Offsets(content, e.Range)
		resolved[i] = indexedByteEdit{
			origIdx: i,
			start:   start,
			end:     end,
			newText: e.NewText,
		}
	}

	// Sort descending by (start, end, origIdx).
	sort.Slice(resolved, func(i, j int) bool {
		a, b := resolved[i], resolved[j]
		if a.start != b.start {
			return a.start > b.start
		}
		if a.end != b.end {
			return a.end > b.end
		}
		return a.origIdx > b.origIdx
	})

	// Verify no overlapping ranges: since sorted descending by start,
	// resolved[i] starts at or after resolved[i+1]. Overlap occurs when
	// resolved[i+1].end > resolved[i].start.
	for i := 0; i < len(resolved)-1; i++ {
		later := resolved[i]
		earlier := resolved[i+1]
		if earlier.end > later.start {
			return "", fmt.Errorf("lsp: overlapping text edits [%d,%d) and [%d,%d)",
				earlier.start, earlier.end, later.start, later.end)
		}
	}

	buf := []byte(content)
	for _, e := range resolved {
		next := make([]byte, 0, len(buf)-(e.end-e.start)+len(e.newText))
		next = append(next, buf[:e.start]...)
		next = append(next, e.newText...)
		next = append(next, buf[e.end:]...)
		buf = next
	}
	return string(buf), nil
}

// PlanWorkspaceEdit converts a WorkspaceEdit (supporting both DocumentChanges
// and Changes) into deterministic per-file FileEditPlans with reverse-sorted
// TextEdits.
func PlanWorkspaceEdit(we WorkspaceEdit) ([]FileEditPlan, error) {
	var plans []FileEditPlan
	byNormPath := make(map[string]int)

	addEdits := func(uri string, edits []TextEdit) error {
		path, err := ParseURI(uri)
		if err != nil {
			return err
		}
		key := NormalizePath(path)
		if idx, ok := byNormPath[key]; ok {
			plans[idx].Edits = append(plans[idx].Edits, edits...)
			return nil
		}
		byNormPath[key] = len(plans)
		plans = append(plans, FileEditPlan{
			URI:   uri,
			Path:  path,
			Edits: append([]TextEdit(nil), edits...),
		})
		return nil
	}

	if len(we.DocumentChanges) > 0 {
		for _, dc := range we.DocumentChanges {
			switch {
			case dc.TextDocumentEdit != nil:
				if err := addEdits(dc.TextDocumentEdit.TextDocument.URI, dc.TextDocumentEdit.Edits); err != nil {
					return nil, err
				}
			case dc.CreateFile != nil:
				p, err := ParseURI(dc.CreateFile.URI)
				if err != nil {
					return nil, err
				}
				plans = append(plans, FileEditPlan{
					URI:    dc.CreateFile.URI,
					Path:   p,
					Create: true,
				})
			case dc.RenameFile != nil:
				oldP, err := ParseURI(dc.RenameFile.OldURI)
				if err != nil {
					return nil, err
				}
				newP, err := ParseURI(dc.RenameFile.NewURI)
				if err != nil {
					return nil, err
				}
				plans = append(plans, FileEditPlan{
					URI:      dc.RenameFile.OldURI,
					Path:     oldP,
					RenameTo: newP,
				})
			case dc.DeleteFile != nil:
				p, err := ParseURI(dc.DeleteFile.URI)
				if err != nil {
					return nil, err
				}
				plans = append(plans, FileEditPlan{
					URI:    dc.DeleteFile.URI,
					Path:   p,
					Delete: true,
				})
			}
		}
	} else if len(we.Changes) > 0 {
		uris := sortedMapKeys(we.Changes)
		for _, uri := range uris {
			if err := addEdits(uri, we.Changes[uri]); err != nil {
				return nil, err
			}
		}
	}

	for i := range plans {
		if len(plans[i].Edits) > 0 {
			plans[i].Edits = SortTextEditsReverse(plans[i].Edits)
		}
	}
	return plans, nil
}

// ApplyWorkspaceEdit computes and optionally applies all text edits and
// resource operations in we across open editor buffers and on-disk files.
func ApplyWorkspaceEdit(we WorkspaceEdit, opts ApplyWorkspaceEditOptions) (*WorkspaceEditResult, error) {
	plans, err := PlanWorkspaceEdit(we)
	if err != nil {
		return nil, err
	}

	res := &WorkspaceEditResult{
		Plans:          plans,
		UpdatedBuffers: make(map[string]string),
		UpdatedFiles:   make(map[string]string),
		RenamedFiles:   make(map[string]string),
	}

	// Track in-memory staged content if a file is created and then edited in the
	// same WorkspaceEdit sequence.
	staged := make(map[string]string)

	for _, plan := range plans {
		normKey := NormalizePath(plan.Path)

		if plan.Create {
			if opts.WriteDisk {
				if err := os.MkdirAll(filepath.Dir(plan.Path), 0o755); err != nil {
					return nil, fmt.Errorf("lsp: create parent dir for %q: %w", plan.Path, err)
				}
				if _, statErr := os.Stat(plan.Path); errors.Is(statErr, os.ErrNotExist) {
					if err := os.WriteFile(plan.Path, nil, 0o644); err != nil {
						return nil, fmt.Errorf("lsp: create file %q: %w", plan.Path, err)
					}
				}
			}
			staged[normKey] = ""
			res.CreatedFiles = append(res.CreatedFiles, plan.Path)
			continue
		}

		if plan.RenameTo != "" {
			if opts.WriteDisk {
				if err := os.MkdirAll(filepath.Dir(plan.RenameTo), 0o755); err != nil {
					return nil, fmt.Errorf("lsp: create rename target dir %q: %w", plan.RenameTo, err)
				}
				if err := os.Rename(plan.Path, plan.RenameTo); err != nil {
					return nil, fmt.Errorf("lsp: rename %q -> %q: %w", plan.Path, plan.RenameTo, err)
				}
			}
			if content, ok := staged[normKey]; ok {
				delete(staged, normKey)
				staged[NormalizePath(plan.RenameTo)] = content
			}
			res.RenamedFiles[plan.Path] = plan.RenameTo
			continue
		}

		if plan.Delete {
			if opts.WriteDisk {
				if err := os.RemoveAll(plan.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
					return nil, fmt.Errorf("lsp: delete %q: %w", plan.Path, err)
				}
			}
			delete(staged, normKey)
			res.DeletedFiles = append(res.DeletedFiles, plan.Path)
			continue
		}

		if len(plan.Edits) == 0 {
			continue
		}

		var (
			orig   string
			isOpen bool
			mode   os.FileMode = 0o644
		)
		if prev, ok := staged[normKey]; ok {
			orig = prev
		} else if opts.ReadBuffer != nil {
			if bufText, open := opts.ReadBuffer(plan.Path); open {
				orig = bufText
				isOpen = true
			}
		}

		if !isOpen {
			if _, hasStaged := staged[normKey]; !hasStaged {
				data, err := os.ReadFile(plan.Path)
				if err != nil {
					return nil, fmt.Errorf("lsp: read %q for workspace edit: %w", plan.Path, err)
				}
				if fi, statErr := os.Stat(plan.Path); statErr == nil {
					mode = fi.Mode().Perm()
				}
				orig = string(data)
			}
		}

		updated, err := ApplyTextEdits(orig, plan.Edits)
		if err != nil {
			return nil, fmt.Errorf("lsp: apply edits to %q: %w", plan.Path, err)
		}

		staged[normKey] = updated
		res.UpdatedFiles[plan.Path] = updated
		if isOpen {
			res.UpdatedBuffers[plan.Path] = updated
		} else if opts.WriteDisk {
			if err := writeFileAtomic(plan.Path, []byte(updated), mode); err != nil {
				return nil, fmt.Errorf("lsp: write %q: %w", plan.Path, err)
			}
			res.ModifiedDiskFiles = append(res.ModifiedDiskFiles, plan.Path)
		}
	}

	return res, nil
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	// On Windows os.Rename over an existing file can fail in some filesystems or
	// with open handles; direct WriteFile with preserved perms is reliable and
	// preserves hard links / ACLs.
	if strings.TrimSpace(path) == "" {
		return errors.New("empty file path")
	}
	return os.WriteFile(path, data, perm)
}
