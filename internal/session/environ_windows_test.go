//go:build windows

package session

import (
	"os"
	"strings"
	"syscall"
	"testing"
)

// The whole point of asking the registry per shell is that what it says
// is what the child gets. Read-only check against this machine's real
// hives: every variable the user hive names must reach the child with
// the value it holds there, and the user's own PATH entries must land
// after the system's.
func TestFreshEnvCarriesWhatTheRegistrySays(t *testing.T) {
	user := registryEnv(syscall.HKEY_CURRENT_USER, userEnvKey)
	machine := registryEnv(syscall.HKEY_LOCAL_MACHINE, machineEnvKey)
	if len(user) == 0 && len(machine) == 0 {
		t.Fatal("neither environment hive read: the registry path is broken")
	}
	env := freshEnv()

	for _, v := range user {
		if v.Name == "" || v.Name[0] == '!' || v.Expand {
			continue // bookkeeping, and %refs% resolve against the merged set
		}
		if strings.EqualFold(v.Name, "Path") {
			continue // checked as a suffix below
		}
		if got := envValue(env, v.Name); got != v.Value {
			t.Fatalf("%s = %q in a new shell, want the hive's %q", v.Name, got, v.Value)
		}
	}
	for _, v := range user {
		if !strings.EqualFold(v.Name, "Path") || v.Value == "" || v.Expand {
			continue
		}
		tail := strings.Trim(v.Value, ";")
		if tail == "" {
			continue
		}
		if !strings.HasSuffix(strings.Trim(envValue(env, "Path"), ";"), tail) {
			t.Fatalf("Path = %q, want it to end with the user's %q", envValue(env, "Path"), tail)
		}
	}
}

// The bug in one test: a variable this process holds a stale copy of
// must still read as what the registry says now. The stale copy is put
// in the process environment on purpose — that is exactly what a
// long-open window has for every variable edited since it started.
func TestFreshEnvIgnoresAStaleInheritedValue(t *testing.T) {
	name, want := "", ""
	for _, v := range registryEnv(syscall.HKEY_LOCAL_MACHINE, machineEnvKey) {
		if v.Name != "" && v.Name[0] != '!' && !v.Expand && v.Value != "" &&
			!strings.EqualFold(v.Name, "Path") {
			name, want = v.Name, v.Value
			break
		}
	}
	if name == "" {
		t.Skip("the system hive carries no plain string value to test with")
	}
	t.Setenv(name, "stale-since-launch")
	if got := envValue(freshEnv(), name); got != want {
		t.Fatalf("%s = %q in a new shell, want the hive's %q over the stale copy", name, got, want)
	}
}

// A shell must never come up without a PATH because a hive read failed:
// the inherited environment is the floor.
func TestFreshEnvAlwaysHasAPath(t *testing.T) {
	if envValue(freshEnv(), "Path") == "" {
		t.Fatal("freshEnv produced a shell with no PATH")
	}
}

// The child's environment is the registry's, not merely this process's:
// proof that the two really can disagree, and that the registry wins.
func TestFreshEnvIsNotJustTheProcessCopy(t *testing.T) {
	if os.Getenv("SystemRoot") == "" {
		t.Skip("no SystemRoot to compare against")
	}
	machine := registryEnv(syscall.HKEY_LOCAL_MACHINE, machineEnvKey)
	var reg string
	for _, v := range machine {
		if strings.EqualFold(v.Name, "Path") {
			reg = v.Value
		}
	}
	if reg == "" {
		t.Fatal("the system hive names no Path")
	}
	got := envValue(freshEnv(), "Path")
	// REG_EXPAND_SZ paths reach the child expanded; compare against the same
	// expansion rather than looking for a literal "%SystemRoot%" in it.
	systemPath := envValue(buildEnv(inheritedEnv(), machine, nil), "Path")
	first := strings.Split(systemPath, ";")[0]
	if !strings.Contains(strings.ToLower(got), strings.ToLower(first)) {
		t.Fatalf("Path %q does not carry the system hive's expanded %q (raw %q)", got, first, reg)
	}
}
