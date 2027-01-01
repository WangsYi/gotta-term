//go:build windows

package agentproto

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestResolveWindowsShim(t *testing.T) {
	dir := t.TempDir()

	// Helper to touch a file.
	write := func(rel, content string) string {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	localNode := write("node.exe", "MZ")

	// 1. opencode.cmd: direct .exe invocation.
	opencodeExe := write(filepath.Join("node_modules", "@opencode", "cli", "bin", "opencode.exe"), "MZ")
	opencodeCmd := write("opencode.cmd", "@ECHO off\r\nGOTO start\r\n:find_dp0\r\nSET dp0=%~dp0\r\nEXIT /b\r\n:start\r\nSETLOCAL\r\nCALL :find_dp0\r\n\"%dp0%\\node_modules\\@opencode\\cli\\bin\\opencode.exe\"   %*\r\n")
	exe, args, ok := ResolveWindowsShim(opencodeCmd, []string{"acp"})
	if !ok || !strings.EqualFold(exe, opencodeExe) || !reflect.DeepEqual(args, []string{"acp"}) {
		t.Fatalf("opencode.cmd -> (%q, %v, %v), want (%q, [acp], true)", exe, args, ok, opencodeExe)
	}

	// 2. pi.cmd: SET "node=node" + "%node%" "%~dp0pi-launcher.js" %*
	piScript := write("pi-launcher.js", "")
	piCmd := write("pi.cmd", "@ECHO off\r\nSETLOCAL\r\nSET \"node=node\"\r\n\"%node%\" \"%~dp0pi-launcher.js\" %*\r\nEXIT /B %ERRORLEVEL%\r\n")
	exe, args, ok = ResolveWindowsShim(piCmd, []string{"--mode", "rpc"})
	if !ok || !strings.EqualFold(exe, localNode) || !reflect.DeepEqual(args, []string{piScript, "--mode", "rpc"}) {
		t.Fatalf("pi.cmd -> (%q, %v, %v), want (%q, [%s --mode rpc], true)", exe, args, ok, localNode, piScript)
	}

	// 3. codex.cmd: npm endLocal & goto ... & "%_prog%" "%dp0%\..." %*
	codexScript := write(filepath.Join("node_modules", "@openai", "codex", "bin", "codex.js"), "")
	codexCmd := write("codex.cmd", "@ECHO off\r\nGOTO start\r\n:find_dp0\r\nSET dp0=%~dp0\r\nEXIT /b\r\n:start\r\nSETLOCAL\r\nCALL :find_dp0\r\nIF EXIST \"%dp0%\\node.exe\" (\r\n  SET \"_prog=%dp0%\\node.exe\"\r\n) ELSE (\r\n  SET \"_prog=node\"\r\n)\r\nendLocal & goto #_undefined_# 2>NUL || title %COMSPEC% & \"%_prog%\"  \"%dp0%\\node_modules\\@openai\\codex\\bin\\codex.js\" %*\r\n")
	exe, args, ok = ResolveWindowsShim(codexCmd, []string{"app-server"})
	if !ok || !strings.EqualFold(exe, localNode) || !reflect.DeepEqual(args, []string{codexScript, "app-server"}) {
		t.Fatalf("codex.cmd -> (%q, %v, %v), want (%q, [%s app-server], true)", exe, args, ok, localNode, codexScript)
	}

	// 4. mcode.cmd: 2-level SET /P + CALL to .mcode-launcher.cmd
	write(filepath.Join("mcode", "current"), "0.9.2\r\n")
	mcodeScript := write(filepath.Join("mcode", "releases", "0.9.2", "node_modules", "@minimax-ai", "code", "cli.js"), "")
	write(filepath.Join("mcode", "releases", "0.9.2", ".mcode-launcher.cmd"), "@ECHO off\r\n\""+localNode+"\" \"%~dp0node_modules\\@minimax-ai\\code\\cli.js\" %*\r\nEXIT /B %ERRORLEVEL%\r\n")
	mcodeCmd := write(filepath.Join("mcode", "mcode.cmd"), "@ECHO off\r\nSETLOCAL\r\nSET /P MCODE_RELEASE=<\"%~dp0current\"\r\nCALL \"%~dp0releases\\%MCODE_RELEASE%\\.mcode-launcher.cmd\" %*\r\nEXIT /B %ERRORLEVEL%\r\n")
	exe, args, ok = ResolveWindowsShim(mcodeCmd, []string{"acp"})
	if !ok || !strings.EqualFold(exe, localNode) || !reflect.DeepEqual(args, []string{mcodeScript, "acp"}) {
		t.Fatalf("mcode.cmd -> (%q, %v, %v), want (%q, [%s acp], true)", exe, args, ok, localNode, mcodeScript)
	}

	// 5. Unrecognized custom .cmd returns ok=false cleanly.
	weirdCmd := write("weird.cmd", "@echo off\r\nfor /f %%i in ('dir /b') do echo %%i\r\n")
	if _, _, ok := ResolveWindowsShim(weirdCmd, nil); ok {
		t.Fatal("expected unrecognized .cmd to return ok=false")
	}
}
