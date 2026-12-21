package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gotta/internal/agentcli"
	"gotta/internal/config"
)

// SSHRunner abstracts the subset of *sshconn.Client needed to deploy, start,
// and tunnel to a remote host's gotta-daemon over a shared SSH transport.
type SSHRunner interface {
	Exec(script string, timeout time.Duration) ([]byte, error)
	Write(path string, data []byte) error
	DialTCP(ctx context.Context, addr string) (net.Conn, error)
}

// RemoteOptions configures ConnectSSH.
type RemoteOptions struct {
	Host       string
	AutoDeploy bool
	AutoResume bool
	BinDir     string // optional override for local resources/daemon directory
	Version    string
}

// ConnectSSH discovers, optionally deploys, starts, and connects to gotta-daemon
// on the remote SSH machine over sshCli.DialTCP without opening any extra SSH login.
func ConnectSSH(ctx context.Context, sshCli SSHRunner, opts RemoteOptions) (*Client, error) {
	if sshCli == nil {
		return nil, fmt.Errorf("daemon: ssh client is nil")
	}
	host := strings.TrimSpace(opts.Host)
	if host == "" {
		host = "remote"
	}
	wantVer := strings.TrimSpace(opts.Version)
	if wantVer == "" {
		wantVer = config.CurrentVersion()
	}

	const remoteBin = "$HOME/.local/bin/gotta-daemon"
	const remoteStateDir = "$HOME/.local/state/gotta/daemon"

	probeOut, err := sshCli.Exec(`printf '%s|%s|' "$(uname -s 2>/dev/null)" "$(uname -m 2>/dev/null)"; `+remoteBin+` --version 2>/dev/null || echo MISSING`, 12*time.Second)
	if err != nil {
		return nil, fmt.Errorf("daemon: probing remote %s: %w", host, err)
	}
	osName, archName, curVer := parseRemoteProbe(string(probeOut))
	needDeploy := curVer == "" || curVer == "MISSING" || curVer != wantVer

	if needDeploy {
		if !opts.AutoDeploy {
			return nil, fmt.Errorf("daemon: remote gotta-daemon on %s is %q (want %s) and auto-deploy is disabled", host, curVer, wantVer)
		}
		asset := remoteAssetName(osName, archName)
		localBin, findErr := findDaemonAsset(opts.BinDir, asset)
		if findErr != nil {
			return nil, fmt.Errorf("daemon: %s needs %s (%w); build on host with: CGO_ENABLED=0 GOOS=%s GOARCH=%s go build ./cmd/gotta-daemon",
				host, asset, findErr, normalizeOS(osName), normalizeArch(archName))
		}
		data, rerr := os.ReadFile(localBin)
		if rerr != nil {
			return nil, fmt.Errorf("daemon: reading %s: %w", localBin, rerr)
		}
		if _, merr := sshCli.Exec(`mkdir -p "$HOME/.local/bin" "`+remoteStateDir+`"`, 10*time.Second); merr != nil {
			return nil, fmt.Errorf("daemon: mkdir remote %s: %w", host, merr)
		}
		tmpRemote := ".local/bin/gotta-daemon.tmp-" + randomHex(4)
		// Read remote $HOME so WriteFile uses an explicit path compatible with SFTP/cat.
		homeRaw, herr := sshCli.Exec(`printf '%s' "$HOME"`, 8*time.Second)
		if herr != nil {
			return nil, fmt.Errorf("daemon: resolve remote HOME on %s: %w", host, herr)
		}
		remoteHome := strings.TrimSpace(string(homeRaw))
		tmpPath := strings.TrimRight(remoteHome, "/") + "/" + tmpRemote
		finalPath := strings.TrimRight(remoteHome, "/") + "/.local/bin/gotta-daemon"
		if werr := sshCli.Write(tmpPath, data); werr != nil {
			return nil, fmt.Errorf("daemon: upload gotta-daemon to %s: %w", host, werr)
		}
		installCmd := fmt.Sprintf(`chmod 0755 %s && mv -f %s %s`, shQuote(tmpPath), shQuote(tmpPath), shQuote(finalPath))
		if _, ierr := sshCli.Exec(installCmd, 15*time.Second); ierr != nil {
			return nil, fmt.Errorf("daemon: install on %s: %w", host, ierr)
		}
	}

	// Check if an existing remote daemon is already reachable.
	if cli, derr := tryDialRemoteState(ctx, sshCli, host, remoteStateDir); derr == nil {
		if needDeploy {
			if info, ierr := cli.ServerInfo(ctx); ierr == nil &&
				info.Version != "" && info.Version != wantVer &&
				info.Panes == 0 && info.AgentSessions == 0 {
				_ = cli.Shutdown(ctx)
				_ = cli.Close()
				time.Sleep(200 * time.Millisecond)
			} else {
				return cli, nil
			}
		} else {
			return cli, nil
		}
	}

	resumeFlag := ""
	if opts.AutoResume {
		resumeFlag = " --auto-resume"
	}
	launchCmd := fmt.Sprintf(`%smkdir -p "%s" && nohup "%s" --state-dir "%s" --host %s%s >/dev/null 2>&1 </dev/null &`,
		agentcli.PosixPathSetupScript(), remoteStateDir, remoteBin, remoteStateDir, shQuote(host), resumeFlag)
	if _, lerr := sshCli.Exec(launchCmd, 12*time.Second); lerr != nil {
		return nil, fmt.Errorf("daemon: starting remote gotta-daemon on %s: %w", host, lerr)
	}

	deadline := time.Now().Add(6 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		cli, derr := tryDialRemoteState(ctx, sshCli, host, remoteStateDir)
		if derr == nil {
			return cli, nil
		}
		lastErr = derr
		time.Sleep(150 * time.Millisecond)
	}
	return nil, fmt.Errorf("daemon: timed out connecting to remote gotta-daemon on %s (%v)", host, lastErr)
}

func tryDialRemoteState(ctx context.Context, sshCli SSHRunner, host, stateDir string) (*Client, error) {
	raw, err := sshCli.Exec(`cat "`+stateDir+`/`+stateFileName+`"`, 6*time.Second)
	if err != nil {
		return nil, err
	}
	var st DaemonState
	if err := json.Unmarshal(bytes.TrimSpace(raw), &st); err != nil {
		return nil, err
	}
	if st.Addr == "" || st.Token == "" {
		return nil, fmt.Errorf("incomplete remote daemon.json")
	}
	cli, err := DialWith(ctx, sshCli.DialTCP, st.Addr, st.Token, host)
	if err != nil {
		return nil, err
	}
	if err := cli.Ping(ctx); err != nil {
		_ = cli.Close()
		return nil, err
	}
	return cli, nil
}

func parseRemoteProbe(out string) (osName, archName, ver string) {
	parts := strings.SplitN(strings.TrimSpace(out), "|", 3)
	if len(parts) < 3 {
		return "", "", ""
	}
	return strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1]), strings.TrimSpace(parts[2])
}

func normalizeOS(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "darwin":
		return "darwin"
	default:
		return "linux"
	}
}

func normalizeArch(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "aarch64", "arm64":
		return "arm64"
	default:
		return "amd64"
	}
}

func remoteAssetName(osName, archName string) string {
	return "gotta-daemon-" + normalizeOS(osName) + "-" + normalizeArch(archName)
}

func findDaemonAsset(explicitDir, asset string) (string, error) {
	var dirs []string
	if explicitDir != "" {
		dirs = append(dirs, explicitDir)
	}
	if env := strings.TrimSpace(os.Getenv("GOTTA_DAEMON_BIN_DIR")); env != "" {
		dirs = append(dirs, env)
	}
	if exe, err := os.Executable(); err == nil {
		base := filepath.Dir(exe)
		dirs = append(dirs, filepath.Join(base, "resources", "daemon"), filepath.Join(base, "daemon"), base)
	}
	dirs = append(dirs, filepath.Join("resources", "daemon"))

	for _, d := range dirs {
		cand := filepath.Join(d, asset)
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand, nil
		}
	}
	return "", fmt.Errorf("asset %s not found in %v", asset, dirs)
}

func shQuote(p string) string {
	return "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
}
