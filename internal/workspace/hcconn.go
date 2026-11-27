package workspace

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gotta/internal/hc"
	"gotta/internal/shell"
	"gotta/internal/sshconfig"
)

// HCConn is one saved herdr connection: a name, which core it reaches
// and how. The local core is the zero value — Machine "" — so an
// unnamed row is this machine, the way the + menu's first entry is.
//
// A connection is what a person configures once and picks from the menu
// afterwards, the same shape an SSH host is: the menu lists them, and
// each one carries its own way in.
type HCConn struct {
	Name    string `json:"name"`
	Machine string `json:"machine,omitempty"` // an hc `machine add` name
	Via     string `json:"via,omitempty"`     // user@host, straight over ssh
	Wsl     string `json:"wsl,omitempty"`     // a WSL distro's own core
	Session string `json:"session,omitempty"`
	Bin     string `json:"bin,omitempty"` // this connection's own hc
}

// Opts is the connection as dial options.
func (c HCConn) Opts() hc.Options {
	return hc.Options{
		Bin:     c.Bin,
		Machine: c.Machine,
		Via:     c.Via,
		Wsl:     c.Wsl,
		Session: c.Session,
	}
}

// Label is the menu row: the name, annotated with where it goes. A
// connection named after its machine says it once, not twice.
func (c HCConn) Label() string {
	var detail string
	switch {
	case c.Wsl != "":
		detail = "wsl " + c.Wsl
	case c.Via != "":
		detail = "ssh " + c.Via
	case c.Machine != "":
		detail = c.Machine
	}
	if detail == "" || detail == c.Name || strings.HasSuffix(detail, " "+c.Name) {
		return c.Name
	}
	return c.Name + "  ·  " + detail
}

// key is what makes two connections the same tab: the local core reached
// over the same ssh hop and the same hc is one client, whatever it is
// called.
func (c HCConn) key() string {
	return c.Machine + "\x00" + c.Via + "\x00" + c.Wsl + "\x00" + c.Session + "\x00" + c.Bin
}

// hcConnsFile is where saved connections live: the app's config dir,
// next to settings.toml. GOTTA_HC_CONNS points elsewhere (tests).
func hcConnsFile() string {
	if p := os.Getenv("GOTTA_HC_CONNS"); p != "" {
		return p
	}
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		return ""
	}
	return filepath.Join(base, "gotta", "herdr-connections.json")
}

// LoadHCConns reads the saved connections, oldest first, [] when there
// is no file yet.
func LoadHCConns() []HCConn {
	path := hcConnsFile()
	if path == "" {
		return nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var conns []HCConn
	if err := json.Unmarshal(b, &conns); err != nil {
		return nil
	}
	return conns
}

// SaveHCConns writes the connections back, keeping the file valid JSON
// a person can also edit by hand.
func SaveHCConns(conns []HCConn) error {
	path := hcConnsFile()
	if path == "" {
		return os.ErrInvalid
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(conns, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

// upsertHCConn adds or replaces a connection by name.
func upsertHCConn(conns []HCConn, c HCConn) []HCConn {
	for i, ex := range conns {
		if ex.Name == c.Name {
			conns[i] = c
			return conns
		}
	}
	return append(conns, c)
}

// autoSaveHCConn keeps a connection in the menu once it has been used:
// connecting once is enough to make it a saved one, whatever dialog —
// or picker — it came through. A connection that is already saved is
// left alone, name and all, and this machine's plain core is not saved
// at all: the menu always has it.
func autoSaveHCConn(opts hc.Options, label string) {
	// The machine's plain core is a menu entry of its own: saving it
	// would just repeat it.
	if opts.Machine == "" && opts.Via == "" && opts.Wsl == "" && opts.Session == "" {
		return
	}
	conn := HCConn{
		Name:    label,
		Machine: opts.Machine,
		Via:     opts.Via,
		Wsl:     opts.Wsl,
		Session: opts.Session,
		Bin:     opts.Bin,
	}
	conns := LoadHCConns()
	for _, ex := range conns {
		if ex.key() == conn.key() {
			return // already saved, under whatever name the user gave it
		}
	}
	if conn.Name == "" {
		conn.Name = conn.Machine
	}
	if conn.Name == "" {
		conn.Name = conn.Via
	}
	if conn.Name == "" {
		conn.Name = "herdr"
	}
	conn.Name = uniqueHCName(conns, conn.Name)
	_ = SaveHCConns(append(conns, conn))
}

// uniqueHCName returns name, or name with a number, when another
// connection already has it: a name collision must not overwrite a
// connection the user configured on purpose.
func uniqueHCName(conns []HCConn, name string) string {
	taken := map[string]bool{}
	for _, ex := range conns {
		taken[ex.Name] = true
	}
	if !taken[name] {
		return name
	}
	for i := 2; ; i++ {
		cand := fmt.Sprintf("%s %d", name, i)
		if !taken[cand] {
			return cand
		}
	}
}

// hcWslDistros is where the distro list comes from; a test stubs it,
// having no wsl.exe to ask.
var hcWslDistros = shell.WslDistros

// hcConnOf is a connection as the options that opened it, named the
// way the tab was: what a dialog offers to retry.
func hcConnOf(opts hc.Options, label string) HCConn {
	return HCConn{
		Name:    label,
		Machine: opts.Machine,
		Via:     opts.Via,
		Wsl:     opts.Wsl,
		Session: opts.Session,
		Bin:     opts.Bin,
	}
}

// hcAutoWsl and hcAutoSSH are the connections this machine offers
// without anyone configuring them: every WSL distro and every ssh
// config host. A hop already saved is left out — the user's name for
// it wins — and once used, a hop saves itself the way any other
// connection does.
func hcAutoWsl() []HCConn {
	saved := hcConnKeys(LoadHCConns())
	var out []HCConn
	for _, d := range hcWslDistros() {
		c := HCConn{Name: d, Wsl: d}
		if saved[c.key()] {
			continue
		}
		out = append(out, c)
	}
	return out
}

func hcAutoSSH() []HCConn {
	saved := hcConnKeys(LoadHCConns())
	var out []HCConn
	for _, h := range sshconfig.Hosts(sshconfig.ConfigFile()) {
		// The alias is what ssh takes, so the config's host, user and
		// port all apply the way they do on a command line.
		c := HCConn{Name: h.Alias, Via: h.Alias}
		if saved[c.key()] {
			continue
		}
		out = append(out, c)
	}
	return out
}

func hcConnKeys(conns []HCConn) map[string]bool {
	m := map[string]bool{}
	for _, c := range conns {
		m[c.key()] = true
	}
	return m
}

// hcPreferenceFile is where the choice between the user's own hc and the
// bundled one is remembered, so the question is asked once.
func hcPreferenceFile() string {
	if p := os.Getenv("GOTTA_HC_PREF"); p != "" {
		return p
	}
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		return ""
	}
	return filepath.Join(base, "gotta", "herdr-hc.json")
}

// hcPreference is "bundled" or "system": which hc to use when the two
// differ. "" is no answer yet.
func hcPreference() string {
	path := hcPreferenceFile()
	if path == "" {
		return ""
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var v struct {
		Prefer string `json:"prefer"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return ""
	}
	switch v.Prefer {
	case "bundled", "system":
		return v.Prefer
	}
	return ""
}

// setHCPreference remembers the answer, so a version mismatch is one
// question and not one per connection.
func setHCPreference(prefer string) {
	path := hcPreferenceFile()
	if path == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	b, _ := json.Marshal(map[string]string{"prefer": prefer})
	_ = os.WriteFile(path, b, 0o644)
}
