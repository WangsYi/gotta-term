package shell

import (
	"strings"
	"testing"
)

// A PowerShell pane starts with the update check off: 7.6.6/7.6.7 lay
// their "update available" banner out with PadRight widths computed
// from the English template, and in zh-Hans that is negative — the
// FailFast that ends the shell before its prompt (a "hard error" dialog
// is all a person sees of it).
func TestPowerShellEnvTurnsOffUpdateCheck(t *testing.T) {
	path, _, env, err := CommandFor("")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.ToLower(path), "powershell") {
		t.Skipf("no PowerShell here (%q)", path)
	}
	joined := strings.Join(env, ";")
	if !strings.Contains(joined, "POWERSHELL_UPDATECHECK=Off") {
		t.Fatalf("env = %v, want the update check off", env)
	}
}
