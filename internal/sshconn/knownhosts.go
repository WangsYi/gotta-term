package sshconn

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// ErrHostKeyUnknown reports that StrictHostKeyChecking requires confirmation
// for an unknown host and no interactive prompter was provided.
var ErrHostKeyUnknown = errors.New("ssh: host key verification required")

func hostKeyCallback(cfg *ResolvedConfig, prompter Prompter) ssh.HostKeyCallback {
	mode := strings.ToLower(strings.TrimSpace(cfg.StrictHostKeyChecking))
	if mode == "no" || mode == "off" || mode == "false" {
		return ssh.InsecureIgnoreHostKey()
	}

	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		var existing []string
		for _, f := range cfg.UserKnownHostsFiles {
			if f == "" || f == "/dev/null" || strings.EqualFold(f, "nul") {
				continue
			}
			if _, err := os.Stat(f); err == nil {
				existing = append(existing, f)
			}
		}

		var keyErr *knownhosts.KeyError
		if len(existing) > 0 {
			cb, err := knownhosts.New(existing...)
			if err == nil {
				err = cb(hostname, remote, key)
				if err == nil {
					return nil
				}
				if !errors.As(err, &keyErr) {
					return err
				}
				if len(keyErr.Want) > 0 {
					// Key mismatch — refuse MITM regardless of prompter.
					return fmt.Errorf(
						"REMOTE HOST IDENTIFICATION HAS CHANGED for %s (%s): got %s %s",
						hostname, remote, key.Type(), ssh.FingerprintSHA256(key),
					)
				}
			}
		}

		// Unknown host key.
		switch mode {
		case "yes", "true":
			return fmt.Errorf("host key for %s not found in known_hosts (StrictHostKeyChecking=yes)", hostname)
		case "accept-new":
			_ = appendKnownHost(cfg, hostname, key)
			return nil
		default: // "ask"
			if prompter == nil {
				return fmt.Errorf("%w: %s (%s %s)", ErrHostKeyUnknown, hostname, key.Type(), ssh.FingerprintSHA256(key))
			}
			prompter.Notice(fmt.Sprintf(
				"The authenticity of host '%s (%s)' can't be established.\n%s key fingerprint is %s.",
				hostname, remote, key.Type(), ssh.FingerprintSHA256(key),
			))
			for {
				ans, err := prompter.Prompt("Are you sure you want to continue connecting (yes/no)? ", true)
				if err != nil {
					return err
				}
				switch strings.ToLower(strings.TrimSpace(ans)) {
				case "yes", "y":
					if err := appendKnownHost(cfg, hostname, key); err != nil {
						prompter.Notice(fmt.Sprintf("Warning: could not update known_hosts: %v", err))
					} else {
						prompter.Notice(fmt.Sprintf("Warning: Permanently added '%s' (%s) to the list of known hosts.", hostname, key.Type()))
					}
					return nil
				case "no", "n":
					return errors.New("host key verification failed")
				default:
					prompter.Notice("Please type 'yes' or 'no'.")
				}
			}
		}
	}
}

func appendKnownHost(cfg *ResolvedConfig, hostname string, key ssh.PublicKey) error {
	target := ""
	for _, f := range cfg.UserKnownHostsFiles {
		if f != "" && f != "/dev/null" && !strings.EqualFold(f, "nul") {
			target = f
			break
		}
	}
	if target == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	line := knownhosts.Line([]string{knownhosts.Normalize(hostname)}, key) + "\n"
	f, err := os.OpenFile(target, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(line)
	return err
}
