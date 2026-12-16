package daemon

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"
)

type fakeSSHRunner struct {
	dialCount int
}

func (f *fakeSSHRunner) Exec(script string, _ time.Duration) ([]byte, error) {
	return nil, nil
}

func (f *fakeSSHRunner) WriteFile(string, []byte) error {
	return nil
}

func (f *fakeSSHRunner) DialTCP(ctx context.Context, addr string) (net.Conn, error) {
	f.dialCount++
	var d net.Dialer
	return d.DialContext(ctx, "tcp", addr)
}

func TestDialWithCustomTunnelTransport(t *testing.T) {
	dir := t.TempDir()
	srv, err := NewServer(Options{StateDir: dir, Host: "prod-box"})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	runner := &fakeSSHRunner{}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	cli, err := DialWith(ctx, runner.DialTCP, srv.Addr(), srv.Token(), "prod-box")
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()

	if cli.Host() != "prod-box" {
		t.Fatalf("Host = %q, want prod-box", cli.Host())
	}
	p, err := cli.CreatePane(ctx, CreatePaneRequest{
		Label:   "remote-job",
		Command: echoExitCmd("TUNNEL_OK", 0),
	})
	if err != nil {
		t.Fatal(err)
	}
	wres, err := cli.Wait(ctx, WaitRequest{Target: p.ID})
	if err != nil || wres.ExitCode != 0 {
		t.Fatalf("Wait = %+v err=%v", wres, err)
	}
	capRes, err := cli.Capture(ctx, CaptureRequest{Target: p.ID, Trim: true})
	if err != nil || !strings.Contains(capRes.Text, "TUNNEL_OK") {
		t.Fatalf("Capture = %+v err=%v", capRes, err)
	}
	if runner.dialCount == 0 {
		t.Fatal("DialWith did not use custom DialTCP transport")
	}
}

func TestRemoteAssetSelection(t *testing.T) {
	cases := []struct {
		osName, arch, want string
	}{
		{"Linux", "x86_64", "gotta-daemon-linux-amd64"},
		{"Linux", "aarch64", "gotta-daemon-linux-arm64"},
		{"Darwin", "arm64", "gotta-daemon-darwin-arm64"},
		{"Linux", "unknown", "gotta-daemon-linux-amd64"},
	}
	for _, tc := range cases {
		if got := remoteAssetName(tc.osName, tc.arch); got != tc.want {
			t.Fatalf("remoteAssetName(%q, %q) = %q, want %q", tc.osName, tc.arch, got, tc.want)
		}
	}
}
