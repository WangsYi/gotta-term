package agentcli

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestPosixProbeScriptIncludesLoginShellAndToolDirs(t *testing.T) {
	s := PosixProbeScript()
	for _, want := range []string{
		`__GOTTA_P0__`,
		`__GOTTA_P1__`,
		`"$SHELL" -lic`,
		`$HOME/.pi/agent/bin`,
		`$HOME/.bun/bin`,
		`$HOME/.volta/bin`,
		`$HOME/.local/share/pnpm`,
		`$HOME/.local/share/mise/shims`,
		`/usr/share/nvm/versions/node`,
		`"$HOME"/.local/share/pi-node`,
		`export PATH`,
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("PosixProbeScript missing %q", want)
		}
	}
	if !strings.Contains(s, `case "$_c" in /*)`) {
		t.Fatalf("PosixProbeScript must reject shell builtins/non-paths: %s", s)
	}
}

func TestParsePosixProbeOutputRejectsShellBuiltins(t *testing.T) {
	raw := strings.Join([]string{
		"META\t/home/wangs\tLinux\taarch64",
		"AGENT\tcontinue\tcontinue\tnone\t\tcontinue\t",
		"AGENT\tqoder\t/home/wangs/.local/bin/qodercli\tnone\t1.2.2\t/home/wangs/.local/bin/qodercli\t",
	}, "\n")
	res := ParsePosixProbeOutput(raw)
	for _, a := range res.Agents {
		if a.Preset.ID == "continue" && a.Installed {
			t.Fatalf("shell builtin 'continue' must not be marked installed: %+v", a)
		}
		if a.Preset.ID == "qoder" && (!a.Installed || a.Path != "/home/wangs/.local/bin/qodercli") {
			t.Fatalf("real qoder binary should be detected: %+v", a)
		}
	}
}

func TestParsePosixProbeOutput(t *testing.T) {
	raw := strings.Join([]string{
		"META\t/home/wangs\tLinux\tx86_64",
		"AGENT\tpi\t/home/wangs/.pi/agent/bin/pi\tok\tpi 0.41.2",
		"AGENT\tclaude\t\tnone\t",
	}, "\n")
	res := ParsePosixProbeOutput(raw)
	if res.HomeDir != "/home/wangs" || res.OS != "Linux" || res.Arch != "x86_64" {
		t.Fatalf("unexpected meta: %+v", res)
	}
	var foundPi bool
	for _, a := range res.Agents {
		if a.Preset.ID == "pi" {
			foundPi = true
			if !a.Installed || a.Path != "/home/wangs/.pi/agent/bin/pi" || a.Version != "0.41.2" || !a.SkillInstalled || !a.SkillCurrent {
				t.Fatalf("unexpected pi detection: %+v", a)
			}
		}
		if a.Preset.ID == "claude" && a.Installed {
			t.Fatalf("claude should not be installed: %+v", a)
		}
	}
	if !foundPi {
		t.Fatal("pi missing from parsed catalog")
	}
	_ = context.Background()
}

func TestRealWSLProbeWhenRequested(t *testing.T) {
	distro := os.Getenv("GOTTA_REAL_WSL")
	if distro == "" {
		t.Skip("set GOTTA_REAL_WSL=<distro> to probe a live WSL distro")
	}
	res := ProbeWSL(context.Background(), distro)
	t.Logf("ProbeWSL(%q): home=%q os=%q arch=%q err=%q agents=%+v", distro, res.HomeDir, res.OS, res.Arch, res.Err, res.Agents)
	if res.Err != "" {
		t.Fatalf("ProbeWSL failed: %s", res.Err)
	}
	var found bool
	for _, a := range res.Agents {
		if a.Installed {
			found = true
			t.Logf("Detected agent in %s: %s version=%s path=%s", distro, a.Preset.ID, a.Version, a.Path)
		}
	}
	if !found {
		t.Fatalf("no agents detected in %s", distro)
	}
}
