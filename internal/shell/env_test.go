package shell

import (
	"strings"
	"testing"
)

func TestWSLArgs(t *testing.T) {
	p, a, e, err := CommandFor("wsl:archlinux")
	if err != nil {
		t.Fatal(err)
	}
	if p != "wsl.exe" || len(e) != 1 || !strings.HasPrefix(e[0], "WSLENV=") {
		t.Fatalf("%q %v %v", p, a, e)
	}
	if !strings.Contains(e[0], "GOTTA_NONCE") || !strings.Contains(e[0], "GOTTA_CONPTY") {
		t.Fatalf("env %v", e)
	}
	// Existing WSLENV lists merge, not duplicate.
	t.Setenv("WSLENV", "WT_SESSION:")
	_, _, e2, _ := CommandFor("wsl:archlinux")
	if e2[0] != "WSLENV=WT_SESSION:GOTTA_NONCE:GOTTA_CONPTY" {
		t.Fatalf("merged %q", e2[0])
	}
}
