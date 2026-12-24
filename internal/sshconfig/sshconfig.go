// Package sshconfig reads OpenSSH client config files (~/.ssh/config)
// for the host entries the new-session menu offers as sessions.
package sshconfig

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Host is one usable ssh target: the alias to connect to, plus the
// address, user and port the config assigns it.
type Host struct {
	Alias    string // the Host pattern (what `ssh` takes)
	HostName string
	User     string
	Port     string
}

// Label is the menu row: the alias, annotated when the config names a
// different user or host.
func (h Host) Label() string {
	label := h.Alias
	var detail []string
	if h.User != "" {
		detail = append(detail, h.User)
	}
	if h.HostName != "" && !strings.EqualFold(h.HostName, h.Alias) {
		detail = append(detail, h.HostName)
	}
	if len(detail) > 0 {
		label += " (" + strings.Join(detail, "@") + ")"
	}
	return label
}

// ConfigFile is the user config: ~/.ssh/config, or GOTTA_SSH_CONFIG
// when set (tests, scene runs).
func ConfigFile() string {
	if p := os.Getenv("GOTTA_SSH_CONFIG"); p != "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".ssh", "config")
}

type cachedHosts struct {
	modTime time.Time
	size    int64
	hosts   []Host
}

var (
	hostsCacheMu sync.Mutex
	hostsCache   = map[string]cachedHosts{}
)

// Hosts parses the config at path: each Host pattern line starts a block
// whose HostName/User/Port apply. Wildcard and negated patterns
// (Host *, Host !jump) configure groups and never launch.
// Results are cached by (modTime, size) so unchanged configs are never re-read
// or re-parsed on UI frames while edits take effect immediately.
func Hosts(path string) []Host {
	if path == "" {
		return nil
	}
	fi, err := os.Stat(path)
	if err != nil {
		hostsCacheMu.Lock()
		delete(hostsCache, path)
		hostsCacheMu.Unlock()
		return nil
	}
	hostsCacheMu.Lock()
	if ent, ok := hostsCache[path]; ok && fi.ModTime().Equal(ent.modTime) && fi.Size() == ent.size {
		out := slices.Clone(ent.hosts)
		hostsCacheMu.Unlock()
		return out
	}
	hostsCacheMu.Unlock()

	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	parsed := Parse(string(b))
	hostsCacheMu.Lock()
	hostsCache[path] = cachedHosts{
		modTime: fi.ModTime(),
		size:    fi.Size(),
		hosts:   parsed,
	}
	hostsCacheMu.Unlock()
	return slices.Clone(parsed)
}

// Parse is Hosts on config text (tests).
func Parse(s string) []Host {
	var (
		out  []Host
		cur  *Host
		seen = map[string]bool{}
	)
	flush := func() {
		if cur == nil {
			return
		}
		if !seen[cur.Alias] {
			seen[cur.Alias] = true
			out = append(out, *cur)
		}
		cur = nil
	}
	for _, line := range strings.Split(s, "\n") {
		line = stripComment(line)
		if line == "" {
			continue
		}
		key, val := splitKV(line)
		switch strings.ToLower(key) {
		case "host":
			flush()
			for _, alias := range strings.Fields(val) {
				if strings.ContainsAny(alias, "*?!") {
					continue // patterns configure groups, not sessions
				}
				cur = &Host{Alias: alias}
				break // first usable alias per block
			}
		case "match":
			flush()
		case "hostname":
			if cur != nil && cur.HostName == "" {
				cur.HostName = val
			}
		case "user":
			if cur != nil && cur.User == "" {
				cur.User = val
			}
		case "port":
			if cur != nil && cur.Port == "" {
				cur.Port = val
			}
		}
	}
	flush()
	return out
}

// ParseTarget splits a typed connect target of the form
// [user@]host[:port] into the single ssh argument (user@host) and an
// optional port. Bracketed IPv6 ([::1]:2222) parses; a bare
// multi-colon host keeps its colons and takes no port.
func ParseTarget(s string) (spec, port string, ok bool) {
	s = strings.TrimSpace(s)
	if s == "" || strings.HasPrefix(s, "-") || strings.ContainsAny(s, " \t") {
		return "", "", false
	}
	host := s
	// A bracketed IPv6 literal takes its port after "]:", an
	// unbracketed host after a single colon — and only a real port
	// number: a digit tail that isn't one (:0, :99999) is a mistyped
	// target, not a spec.
	if i := strings.LastIndexByte(s, ']'); i >= 0 {
		if i+1 < len(s) && s[i+1] == ':' && allDigits(s[i+2:]) {
			if !isPort(s[i+2:]) {
				return "", "", false
			}
			host, port = s[:i+1], s[i+2:]
		}
	} else if strings.Count(s, ":") == 1 {
		if h, p, _ := strings.Cut(s, ":"); allDigits(p) {
			if !isPort(p) {
				return "", "", false
			}
			host, port = h, p
		}
	}
	if _, h := SplitUser(host); h == "" || strings.HasSuffix(host, ":") {
		return "", "", false
	}
	return host, port, true
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// SplitUser breaks an ssh spec into its user and host parts; user is
// "" when the spec names no user.
func SplitUser(spec string) (user, host string) {
	if i := strings.LastIndexByte(spec, '@'); i >= 0 {
		return spec[:i], spec[i+1:]
	}
	return "", spec
}

func isPort(s string) bool {
	if s == "" || len(s) > 5 {
		return false
	}
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
		n = n*10 + int(r-'0')
	}
	return n > 0 && n <= 65535
}

// AppendHost writes a Host block for h to the config at path, creating
// the file and its directory when needed. It reports false without
// writing when the alias is already configured — the existing entry
// wins.
func AppendHost(path string, h Host) (bool, error) {
	if path == "" || h.Alias == "" {
		return false, fmt.Errorf("sshconfig: no config path or empty alias")
	}
	for _, ex := range Hosts(path) {
		if ex.Alias == h.Alias {
			return false, nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return false, err
	}
	var b strings.Builder
	b.WriteString("\nHost " + h.Alias + "\n")
	if h.HostName != "" && !strings.EqualFold(h.HostName, h.Alias) {
		b.WriteString("    HostName " + h.HostName + "\n")
	}
	if h.User != "" {
		b.WriteString("    User " + h.User + "\n")
	}
	if h.Port != "" {
		b.WriteString("    Port " + h.Port + "\n")
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return false, err
	}
	defer f.Close()
	if _, err := f.WriteString(b.String()); err != nil {
		return false, err
	}
	return true, nil
}

// stripComment removes a # comment (outside quotes) and trims space.
func stripComment(line string) string {
	var quote rune
	for i, r := range line {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case r == '"' || r == '\'':
			quote = r
		case r == '#':
			return strings.TrimSpace(line[:i])
		}
	}
	return strings.TrimSpace(line)
}

// splitKV splits "Key value" or "Key=value" (ssh accepts both, and
// "Key = value" too).
func splitKV(line string) (key, val string) {
	if i := strings.IndexByte(line, '='); i >= 0 && !strings.ContainsAny(line[:i], " \t") {
		key, val = line[:i], line[i+1:]
	} else {
		key, val, _ = strings.Cut(line, " ")
	}
	return strings.TrimSpace(key), strings.Trim(strings.TrimSpace(val), `"'`)
}
