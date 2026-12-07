//go:build windows

package hc

import (
	"path/filepath"
	"strings"

	"gotta/internal/pty"
)

// ensureLocalConPTY self-heals Gotta's managed or bundled hc directory by
// placing Windows Terminal's ConPTY binaries beside hc.exe when missing so
// `hc hold` does not fall back to inbox conhost.exe (which drops mouse tracking).
func ensureLocalConPTY(bin string) {
	if !isRegularFile(bin) {
		return
	}
	absBin, err := filepath.Abs(bin)
	if err != nil {
		return
	}
	binDir := filepath.Clean(filepath.Dir(absBin))

	var owned []string
	if m := ManagedDir(); m != "" {
		owned = append(owned, m)
	}
	if b := BundledBin(); b != "" {
		owned = append(owned, filepath.Dir(b))
	}
	for _, cand := range owned {
		if sameDir(binDir, cand) {
			_ = pty.EnsureConPTYLayout(binDir)
			return
		}
	}
}

func sameDir(cleanAbsA, b string) bool {
	absB, err := filepath.Abs(b)
	if err != nil {
		return false
	}
	return strings.EqualFold(cleanAbsA, filepath.Clean(absB))
}
