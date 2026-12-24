package agentcli

import (
	"context"
	"strings"
	"testing"
	"time"
)

type fakeUpgradeExecer struct {
	script string
}

func (f *fakeUpgradeExecer) Exec(script string, _ time.Duration) ([]byte, error) {
	f.script = script
	return []byte("ok\n"), nil
}

func TestUpgradeSSHPrependsAgentBinDirToPath(t *testing.T) {
	pi, ok := FindPreset("pi")
	if !ok {
		t.Fatal("pi preset not found")
	}
	ag := DetectedAgent{
		Preset:         pi,
		Installed:      true,
		Path:           "/home/wangs/.local/share/pi-node/node-v22.23.2-linux-arm64/bin/pi",
		InstallMethod:  InstallNPM,
		InstallPackage: "@earendil-works/pi-coding-agent",
	}
	fx := &fakeUpgradeExecer{}
	res := UpgradeSSH(context.Background(), fx, ag)
	if res.Err != nil {
		t.Fatalf("UpgradeSSH unexpected error: %v", res.Err)
	}
	wantPrefix := `PATH='/home/wangs/.local/share/pi-node/node-v22.23.2-linux-arm64/bin':"$PATH"; export PATH;`
	if !strings.Contains(fx.script, wantPrefix) {
		t.Fatalf("UpgradeSSH script missing bin dir PATH prefix %q:\n%s", wantPrefix, fx.script)
	}
	if !strings.Contains(fx.script, "'npm' 'install' '-g' '@earendil-works/pi-coding-agent@latest'") {
		t.Fatalf("UpgradeSSH script missing npm install command:\n%s", fx.script)
	}
}
