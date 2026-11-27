// Package sshconn provides a pure-Go multiplexed SSH client shared across a
// terminal PTY shell channel, SFTP/exec filesystem (explorer & editor), git
// commands, paste uploads and multiplexer probes — so password, 2FA and
// passphrase authentication happen once per connection instead of failing on
// separate BatchMode subprocesses.
package sshconn

import (
	"bytes"
	"context"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gotta/internal/sshconfig"
)

// ResolvedConfig holds the effective OpenSSH connection parameters for one
// target after resolving ~/.ssh/config and CLI flags.
type ResolvedConfig struct {
	Target                string // original alias or user@host
	HostName              string // resolved host or IP
	Port                  string // default "22"
	User                  string
	IdentityFiles         []string
	IdentitiesOnly        bool
	ProxyJump             string
	ProxyCommand          string
	StrictHostKeyChecking string // "ask", "no", "yes", "accept-new"
	UserKnownHostsFiles   []string
	ServerAliveInterval   time.Duration
	ServerAliveCountMax   int
	ForwardAgent          bool
	ConnectTimeout        time.Duration
}

// Address returns host:port formatted for net.Dial (brackets IPv6).
func (c *ResolvedConfig) Address() string {
	port := c.Port
	if port == "" {
		port = "22"
	}
	return net.JoinHostPort(c.HostName, port)
}

// TargetKey produces a stable pool key for (host, extraArgs).
func TargetKey(host string, args []string) string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(host))
	for _, a := range args {
		b.WriteByte('\x00')
		b.WriteString(a)
	}
	return b.String()
}

// ResolveConfig resolves target + extraArgs using `ssh -G` when available (so
// full ~/.ssh/config semantics — Include, Match, wildcards, ProxyJump,
// ProxyCommand, IdentityFile — match OpenSSH), with a pure-Go fallback.
func ResolveConfig(sshBin, target string, extraArgs []string) *ResolvedConfig {
	cfg := defaultConfig(target)
	if sshBin != "" {
		if out, err := runSSHConfigProbe(sshBin, target, extraArgs); err == nil {
			applySSHGOutput(cfg, out)
			finalizeConfig(cfg)
			return cfg
		}
	}
	applyFallbackConfig(cfg, target, extraArgs)
	finalizeConfig(cfg)
	return cfg
}

func defaultConfig(target string) *ResolvedConfig {
	u, h := sshconfig.SplitUser(target)
	if u == "" {
		u = currentUsername()
	}
	home, _ := os.UserHomeDir()
	var known []string
	if home != "" {
		known = []string{filepath.Join(home, ".ssh", "known_hosts")}
	}
	return &ResolvedConfig{
		Target:                target,
		HostName:              strings.Trim(h, "[]"),
		Port:                  "22",
		User:                  u,
		StrictHostKeyChecking: "ask",
		UserKnownHostsFiles:   known,
		ServerAliveInterval:   30 * time.Second,
		ServerAliveCountMax:   3,
		ConnectTimeout:        15 * time.Second,
	}
}

func runSSHConfigProbe(sshBin, target string, extraArgs []string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	argv := []string{"-G"}
	// Honor GOTTA_SSH_CONFIG (used in tests/scenes) unless caller passed -F.
	if envCfg := os.Getenv("GOTTA_SSH_CONFIG"); envCfg != "" && !hasFlag(extraArgs, "-F") {
		argv = append(argv, "-F", envCfg)
	}
	argv = append(argv, extraArgs...)
	argv = append(argv, target)
	cmd := exec.CommandContext(ctx, sshBin, argv...)
	hideCmd(cmd)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return out.String(), nil
}

func hasFlag(args []string, flag string) bool {
	for _, a := range args {
		if a == flag || strings.HasPrefix(a, flag+"=") {
			return true
		}
	}
	return false
}

func applySSHGOutput(cfg *ResolvedConfig, out string) {
	var idFiles []string
	var khFiles []string
	sawKH := false
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		key, val, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		val = strings.TrimSpace(val)
		switch strings.ToLower(key) {
		case "hostname":
			if val != "" {
				cfg.HostName = strings.Trim(val, "[]")
			}
		case "port":
			if val != "" {
				cfg.Port = val
			}
		case "user":
			if val != "" {
				cfg.User = val
			}
		case "identityfile":
			if val != "" && !strings.EqualFold(val, "none") {
				idFiles = append(idFiles, expandHome(val))
			}
		case "identitiesonly":
			cfg.IdentitiesOnly = strings.EqualFold(val, "yes") || strings.EqualFold(val, "true")
		case "proxyjump":
			if !strings.EqualFold(val, "none") {
				cfg.ProxyJump = val
			}
		case "proxycommand":
			if !strings.EqualFold(val, "none") {
				cfg.ProxyCommand = val
			}
		case "stricthostkeychecking":
			if val != "" {
				cfg.StrictHostKeyChecking = strings.ToLower(val)
			}
		case "userknownhostsfile":
			sawKH = true
			for _, f := range strings.Fields(val) {
				if !strings.EqualFold(f, "none") {
					khFiles = append(khFiles, expandHome(f))
				}
			}
		case "serveraliveinterval":
			if sec, err := strconv.Atoi(val); err == nil && sec > 0 {
				cfg.ServerAliveInterval = time.Duration(sec) * time.Second
			}
		case "serveralivecountmax":
			if n, err := strconv.Atoi(val); err == nil && n > 0 {
				cfg.ServerAliveCountMax = n
			}
		case "forwardagent":
			cfg.ForwardAgent = strings.EqualFold(val, "yes") || strings.EqualFold(val, "true")
		case "connecttimeout":
			if sec, err := strconv.Atoi(val); err == nil && sec > 0 {
				cfg.ConnectTimeout = time.Duration(sec) * time.Second
			}
		}
	}
	if len(idFiles) > 0 {
		cfg.IdentityFiles = idFiles
	}
	if sawKH {
		cfg.UserKnownHostsFiles = khFiles
	}
}

func applyFallbackConfig(cfg *ResolvedConfig, target string, extraArgs []string) {
	u, h := sshconfig.SplitUser(target)
	cfg.HostName = strings.Trim(h, "[]")
	if u != "" {
		cfg.User = u
	}
	// Apply matching ~/.ssh/config entry (exact alias match).
	if path := sshconfig.ConfigFile(); path != "" {
		for _, entry := range sshconfig.Hosts(path) {
			if strings.EqualFold(entry.Alias, h) {
				if entry.HostName != "" {
					cfg.HostName = strings.Trim(entry.HostName, "[]")
				}
				if entry.User != "" && u == "" {
					cfg.User = entry.User
				}
				if entry.Port != "" {
					cfg.Port = entry.Port
				}
				break
			}
		}
	}
	// Apply CLI flag overrides (-p, -l, -i, -J, -o).
	for i := 0; i < len(extraArgs); i++ {
		tok := extraArgs[i]
		val := ""
		if eq := strings.IndexByte(tok, '='); eq > 0 {
			val = tok[eq+1:]
			tok = tok[:eq]
		} else if i+1 < len(extraArgs) && (tok == "-p" || tok == "-l" || tok == "-i" || tok == "-J" || tok == "-o") {
			i++
			val = extraArgs[i]
		}
		switch tok {
		case "-p":
			if val != "" {
				cfg.Port = val
			}
		case "-l":
			if val != "" {
				cfg.User = val
			}
		case "-i":
			if val != "" {
				cfg.IdentityFiles = append([]string{expandHome(val)}, cfg.IdentityFiles...)
			}
		case "-J":
			if val != "" {
				cfg.ProxyJump = val
			}
		case "-o":
			applyOptionKV(cfg, val)
		}
	}
}

func applyOptionKV(cfg *ResolvedConfig, kv string) {
	var k, v string
	if i := strings.IndexByte(kv, '='); i > 0 {
		k, v = kv[:i], kv[i+1:]
	} else {
		k, v, _ = strings.Cut(kv, " ")
	}
	k, v = strings.ToLower(strings.TrimSpace(k)), strings.TrimSpace(v)
	switch k {
	case "port":
		if v != "" {
			cfg.Port = v
		}
	case "user":
		if v != "" {
			cfg.User = v
		}
	case "hostname":
		if v != "" {
			cfg.HostName = strings.Trim(v, "[]")
		}
	case "stricthostkeychecking":
		if v != "" {
			cfg.StrictHostKeyChecking = strings.ToLower(v)
		}
	case "userknownhostsfile":
		if v != "" && !strings.EqualFold(v, "none") {
			cfg.UserKnownHostsFiles = []string{expandHome(v)}
		} else if strings.EqualFold(v, "none") {
			cfg.UserKnownHostsFiles = nil
		}
	case "identitiesonly":
		cfg.IdentitiesOnly = strings.EqualFold(v, "yes") || strings.EqualFold(v, "true")
	case "proxyjump":
		if !strings.EqualFold(v, "none") {
			cfg.ProxyJump = v
		}
	case "proxycommand":
		if !strings.EqualFold(v, "none") {
			cfg.ProxyCommand = v
		}
	case "forwardagent":
		cfg.ForwardAgent = strings.EqualFold(v, "yes") || strings.EqualFold(v, "true")
	case "connecttimeout":
		if sec, err := strconv.Atoi(v); err == nil && sec > 0 {
			cfg.ConnectTimeout = time.Duration(sec) * time.Second
		}
	}
}

func finalizeConfig(cfg *ResolvedConfig) {
	if cfg.HostName == "" {
		_, h := sshconfig.SplitUser(cfg.Target)
		cfg.HostName = strings.Trim(h, "[]")
	}
	if cfg.Port == "" {
		cfg.Port = "22"
	}
	if cfg.User == "" {
		cfg.User = currentUsername()
	}
	if len(cfg.IdentityFiles) == 0 {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			cfg.IdentityFiles = []string{
				filepath.Join(home, ".ssh", "id_ed25519"),
				filepath.Join(home, ".ssh", "id_ecdsa"),
				filepath.Join(home, ".ssh", "id_rsa"),
			}
		}
	}
	if cfg.ProxyCommand != "" {
		r := strings.NewReplacer(
			"%h", cfg.HostName,
			"%p", cfg.Port,
			"%r", cfg.User,
			"%%", "%",
		)
		cfg.ProxyCommand = r.Replace(cfg.ProxyCommand)
	}
}

func expandHome(p string) string {
	p = strings.Trim(strings.TrimSpace(p), `"'`)
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Join(home, p[1:])
		}
	}
	return p
}

func currentUsername() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		// Windows returns "HOST\\user"; OpenSSH uses the bare login name.
		if i := strings.LastIndexAny(u.Username, `\/`); i >= 0 {
			return u.Username[i+1:]
		}
		return u.Username
	}
	if v := os.Getenv("USER"); v != "" {
		return v
	}
	return os.Getenv("USERNAME")
}
