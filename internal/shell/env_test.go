package shell

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestWriteScriptFileReplacesCRLF(t *testing.T) {
	p := filepath.Join(t.TempDir(), "shell", "bash.sh")
	crlf := strings.ReplaceAll(bashIntegration, "\n", "\r\n")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(crlf), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeScriptFile(p, bashIntegration); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte("\r")) {
		t.Fatal("the existing CRLF integration was not rewritten with LF line endings")
	}
}

func TestWSLArgs(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("WSL launcher is Windows-only")
	}
	tmp := t.TempDir()
	t.Setenv("APPDATA", tmp)

	p, a, e, err := CommandFor("wsl:archlinux")
	if err != nil {
		t.Fatal(err)
	}
	if p != "wsl.exe" || len(e) != 1 || !strings.HasPrefix(e[0], "WSLENV=") {
		t.Fatalf("%q %v %v", p, a, e)
	}
	if len(a) != 8 || a[0] != "wsl.exe" || a[1] != "-d" || a[2] != "archlinux" || a[3] != "--exec" || a[4] != "sh" {
		t.Fatalf("unexpected args %v", a)
	}
	if !strings.HasSuffix(a[5], "/shell/wsl.sh") || !strings.HasSuffix(a[6], "/shell/bash.sh") || !strings.HasSuffix(a[7], "/shell/zdotdir") {
		t.Fatalf("unexpected script args %v", a)
	}
	if !strings.Contains(e[0], "GOTTA_NONCE") || !strings.Contains(e[0], "GOTTA_CONPTY") {
		t.Fatalf("env %v", e)
	}

	// Generated shell scripts must exist and use LF-only line endings so Linux
	// shells in WSL never choke on CR characters.
	for _, rel := range []string{
		filepath.Join("gotta", "shell", "wsl.sh"),
		filepath.Join("gotta", "shell", "bash.sh"),
		filepath.Join("gotta", "shell", "zdotdir", ".zshenv"),
		filepath.Join("gotta", "shell", "zdotdir", ".zprofile"),
		filepath.Join("gotta", "shell", "zdotdir", ".zshrc"),
	} {
		data, err := os.ReadFile(filepath.Join(tmp, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		if len(data) == 0 {
			t.Fatalf("%s is empty", rel)
		}
		if bytes.Contains(data, []byte("\r")) {
			t.Fatalf("%s contains CR bytes", rel)
		}
	}

	// Existing WSLENV lists merge, not duplicate.
	t.Setenv("WSLENV", "WT_SESSION:")
	_, _, e2, _ := CommandFor("wsl:archlinux")
	if e2[0] != "WSLENV=WT_SESSION:GOTTA_NONCE:GOTTA_CONPTY" {
		t.Fatalf("merged %q", e2[0])
	}
}
