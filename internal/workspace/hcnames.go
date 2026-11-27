package workspace

import (
	"encoding/json"
	"os"
	"path/filepath"

	"gotta/internal/hc"
)

// A name a person gave a terminal belongs to the core's terminal, not
// to the pane drawing it: the pane is remade whenever the terminal is
// remounted, the tab is closed and reopened, or the app restarts, and
// the name has to outlive all of that. The core keeps the terminal, so
// the name is kept beside the connection it was given on.
type hcPaneName struct {
	// CreatedMS pins the name to the terminal that carried it: an
	// address the core later hands to a new terminal must not inherit
	// the old one's name.
	CreatedMS int64  `json:"created,omitempty"`
	Name      string `json:"name"`
}

// hcNameBook is the file: connection → terminal address → name.
type hcNameBook struct {
	Conns map[string]map[string]hcPaneName `json:"conns"`
}

// hcNamesFile is where the names live: the app's config dir, beside the
// saved connections. GOTTA_HC_NAMES points elsewhere (tests).
func hcNamesFile() string {
	if p := os.Getenv("GOTTA_HC_NAMES"); p != "" {
		return p
	}
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		return ""
	}
	return filepath.Join(base, "gotta", "herdr-pane-names.json")
}

func hcLoadNames() hcNameBook {
	var b hcNameBook
	p := hcNamesFile()
	if p == "" {
		return b
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return b
	}
	if json.Unmarshal(raw, &b) != nil || b.Conns == nil {
		b.Conns = nil
	}
	return b
}

func hcWriteNames(b hcNameBook) error {
	p := hcNamesFile()
	if p == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, raw, 0o644)
}

// hcNameKey is which core a name belongs to. The hc binary is left out
// on purpose: the same core reached with an upgraded hc is the same
// core, and its terminals keep the names they were given.
func hcNameKey(opts hc.Options) string {
	return opts.Machine + "\x00" + opts.Via + "\x00" + opts.Wsl + "\x00" + opts.Session
}

// hcStoredNames is the names this core's terminals have, by address,
// for the terminals whose creation stamp still matches — an address
// reused for a newer terminal does not inherit the old name.
func hcStoredNames(opts hc.Options, terms []hc.Terminal) map[string]string {
	book := hcLoadNames()
	saved := book.Conns[hcNameKey(opts)]
	if len(saved) == 0 {
		return nil
	}
	out := map[string]string{}
	for _, t := range terms {
		e, ok := saved[t.Address]
		if !ok || e.Name == "" {
			continue
		}
		if e.CreatedMS != 0 && t.CreatedMS != 0 && e.CreatedMS != t.CreatedMS {
			continue
		}
		out[t.Address] = e.Name
	}
	return out
}

// hcRememberName stores one terminal's name; an empty name forgets it.
func hcRememberName(opts hc.Options, addr string, createdMS int64, name string) {
	book := hcLoadNames()
	if book.Conns == nil {
		book.Conns = map[string]map[string]hcPaneName{}
	}
	key := hcNameKey(opts)
	conns := book.Conns[key]
	if conns == nil {
		conns = map[string]hcPaneName{}
	}
	if name == "" {
		delete(conns, addr)
		if len(conns) == 0 {
			delete(book.Conns, key)
		} else {
			book.Conns[key] = conns
		}
	} else {
		conns[addr] = hcPaneName{CreatedMS: createdMS, Name: name}
		book.Conns[key] = conns
	}
	_ = hcWriteNames(book)
}

// seedNames gives a freshly dialed client the names its terminals were
// given before: the tree, the chips and the agents list read hu.names,
// so filling it here is what makes a rename survive a restart.
func (hu *hcUI) seedNames() {
	if hu.sub == nil {
		return
	}
	stored := hcStoredNames(hu.opts, hu.terms())
	if len(stored) == 0 {
		return
	}
	hu.ensure()
	for addr, name := range stored {
		if hu.names[addr] == "" {
			hu.names[addr] = name
		}
	}
}
