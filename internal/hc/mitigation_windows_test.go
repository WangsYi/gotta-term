//go:build windows

package hc

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"unicode/utf16"
)

func decodeUnicodeEnvBlock(block []uint16) []string {
	var out []string
	start := 0
	for i, c := range block {
		if c != 0 {
			continue
		}
		if i == start {
			break
		}
		out = append(out, string(utf16.Decode(block[start:i])))
		start = i + 1
	}
	return out
}

func TestBuildUnicodeEnvBlock(t *testing.T) {
	env := []string{
		"FOO=bar",
		"gotta_clean_relaunch=0",
		"CUSTOM_KEY=old",
		"EMPTY=",
	}
	block := buildUnicodeEnvBlock(env, "CUSTOM_KEY", "new")
	if n := len(block); n < 2 || block[n-1] != 0 || block[n-2] != 0 {
		t.Fatalf("env block missing double-NUL terminator: len=%d tail=%v", n, block[max(0, n-3):])
	}
	got := decodeUnicodeEnvBlock(block)
	joined := strings.Join(got, "|")
	if !strings.Contains(joined, "FOO=bar") || !strings.Contains(joined, "CUSTOM_KEY=new") {
		t.Fatalf("unexpected env block entries: %v", got)
	}
	if strings.Contains(strings.ToLower(joined), "relaunch=0") || strings.Contains(joined, "CUSTOM_KEY=old") {
		t.Fatalf("stale keys leaked into env block: %v", got)
	}
}

func TestBuildCommandLine(t *testing.T) {
	got := buildCommandLine(`C:\Program Files\gotta\gotta.exe`, []string{"--flag", "value with spaces", `quote"here`})
	if !strings.HasPrefix(got, `"C:\Program Files\gotta\gotta.exe" --flag "value with spaces"`) {
		t.Fatalf("unexpected command line: %s", got)
	}
}

func TestRedirectionTrustGuardEnv(t *testing.T) {
	t.Setenv(envNoCleanRelaunch, "")
	t.Setenv(envCleanRelaunch, "1")
	if RelaunchCleanViaShell() {
		t.Fatal("RelaunchCleanViaShell returned true with GOTTA_CLEAN_RELAUNCH=1")
	}
	if v, ok := os.LookupEnv(envCleanRelaunch); ok {
		t.Fatalf("GOTTA_CLEAN_RELAUNCH was not unset, still %q", v)
	}

	t.Setenv(envNoCleanRelaunch, "1")
	if RelaunchCleanViaShell() {
		t.Fatal("RelaunchCleanViaShell returned true with GOTTA_NO_CLEAN_RELAUNCH=1")
	}
}

func TestSpawnWithCleanShellParentClearsRedirectionTrust(t *testing.T) {
	hShell, ok := openCleanShellParent()
	if !ok {
		t.Skip("no clean desktop shell window (explorer.exe) available")
	}
	defer syscall.CloseHandle(hShell)

	sysRoot := os.Getenv("SystemRoot")
	if sysRoot == "" {
		sysRoot = `C:\Windows`
	}
	cmdExe := filepath.Join(sysRoot, "System32", "cmd.exe")
	const createSuspended = 0x00000004
	const createNoWindow = 0x08000000

	hProc, err := spawnWithParentProcess(
		hShell,
		cmdExe,
		[]string{"/c", "exit", "0"},
		t.TempDir(),
		os.Environ(),
		envCleanRelaunch,
		"1",
		createSuspended|createNoWindow,
	)
	if err != nil {
		t.Fatalf("spawnWithParentProcess: %v", err)
	}
	defer func() {
		_, _ = syscall.WaitForSingleObject(hProc, 3000)
		_ = syscall.CloseHandle(hProc)
	}()

	if processRedirectionTrustEnforcedHandle(hProc) {
		_ = syscall.TerminateProcess(hProc, 1)
		t.Fatalf("child spawned via explorer.exe inherited EnforceRedirectionTrust (parent p16=%v)", RedirectionTrustEnforced())
	}
	_ = syscall.TerminateProcess(hProc, 0)
}
