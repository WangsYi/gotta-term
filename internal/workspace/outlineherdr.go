package workspace

import (
	"fmt"
	"strings"

	"gotta/internal/hc"
)

// hcKeep marks the terminals a filter keeps: a hit, or everything above
// a hit — a match deep in a tree still needs its path shown.
func (hu *hcUI) keep(roots []hc.Terminal, kids map[string][]hc.Terminal, q string) map[string]bool {
	keep := map[string]bool{}
	var walk func(t hc.Terminal) bool
	walk = func(t hc.Terminal) bool {
		hit := outlineHit(q, hu.paneName(t), t.Address, t.StatusWord(), t.AgentName())
		for _, ch := range kids[t.Address] {
			if walk(ch) {
				hit = true
			}
		}
		if hit {
			keep[t.Address] = true
		}
		return hit
	}
	for _, t := range roots {
		walk(t)
	}
	return keep
}

// hcFocus brings a core terminal on screen: the client tab that holds
// it, then that terminal's stream — in the pane already showing it, or
// in a new pane beside the focused one when it is not on screen yet.
func (w *Workspace) hcFocus(hu *hcUI, addr string) {
	w.hcActivateTab(hu)
	w.hcSelect(hu, addr)
}

// hcActivateTab brings the client tab to the front without touching
// which terminal it shows.
func (w *Workspace) hcActivateTab(hu *hcUI) {
	if hu.on == nil {
		return
	}
	if i := indexOfTab(w.Tabs, hu.on); i >= 0 {
		w.Active = i
	}
}

// paneLabel is a terminal's label as the window shows it: paneName, and
// a number when two panes of this tab carry the same name. Two shells
// started in the same folder otherwise read the same, and the tree
// lists two rows nobody can tell apart — nor match to the chips above
// the panes.
func (hu *hcUI) paneLabel(addr string) string {
	if hu == nil || addr == "" {
		return ""
	}
	if l, ok := hu.paneLabels()[addr]; ok {
		return l
	}
	if hu.sub != nil {
		if t := hu.sub.Get(addr); t != nil {
			return hu.paneName(*t)
		}
	}
	return addr
}

// paneLabels numbers this tab's panes, in the order they sit on screen:
// a name two of them share gets 1, 2, 3 — the number a person counts
// panes by. Unique names are left alone; numbering everything would
// cost a column of noise for one collision.
func (hu *hcUI) paneLabels() map[string]string {
	out := map[string]string{}
	if hu == nil || hu.sub == nil || hu.on == nil {
		return out
	}
	leaves := hu.on.Leaves()
	names := make([]string, 0, len(leaves))
	counts := map[string]int{}
	addrs := make([]string, 0, len(leaves))
	for _, n := range leaves {
		addr := hu.ids[n.Leaf]
		name := ""
		if addr != "" {
			if t := hu.sub.Get(addr); t != nil {
				name = hu.paneName(*t)
			}
		}
		addrs = append(addrs, addr)
		names = append(names, name)
		if name != "" {
			counts[name]++
		}
	}
	seen := map[string]int{}
	for i, addr := range addrs {
		name := names[i]
		if addr == "" || name == "" {
			continue
		}
		if counts[name] > 1 {
			seen[name]++
			out[addr] = fmt.Sprintf("%s %d", name, seen[name])
		} else {
			out[addr] = name
		}
	}
	return out
}

// paneName is a terminal's label in this client: the name the user gave
// its pane, else what the terminal says it is. The tree, the pane chips
// and the agents list all ask here, so a rename shows up everywhere the
// terminal does.
func (hu *hcUI) paneName(t hc.Terminal) string {
	if n := hu.names[t.Address]; n != "" {
		return n
	}
	return hcRowName(t)
}

// hcRowName is a terminal's label in the tree: its name, its title, or
// its address — never the foreground program, which is the annotation's
// job. Two unnamed shells must not both read "pwsh.exe".
//
// A shell's title is often the running program's whole path: a Store
// PowerShell opens titled
// "C:\Program Files\WindowsApps\...\pwsh.exe". The annotation beside the
// row already names the program, so a title that long spends the
// sidebar's width saying nothing — when the title is only the program,
// the folder the terminal sits in says more and costs less.
func hcRowName(t hc.Terminal) string {
	if t.Name != nil && *t.Name != "" {
		return hcShorten(*t.Name)
	}
	if title := strings.TrimSpace(t.Title); title != "" {
		if leaf := pathLeaf(title); leaf != "" && sameProgram(leaf, t.AgentName()) && termCWD(&t) != "" {
			// The folder's own name, not the road to it: a row says
			// where a terminal is, and "internal" places it as well as
			// "…\gotta\internal" does in half the width.
			return pathLeaf(termCWD(&t))
		}
		return hcShorten(title)
	}
	if t.Address != "" {
		return t.Address
	}
	return t.DisplayName()
}

// hcNameMax is the most a row's label may cost the sidebar. The row
// itself ellipsizes at the panel's edge, but a name cut by the panel
// reads as a rendering fault; cut here instead, where the cut means
// "this label is long", not "this window is narrow".
const hcNameMax = 24

// hcShorten caps a label at hcNameMax: a path keeps its last segment,
// anything else loses its middle.
func hcShorten(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return s
	}
	if strings.ContainsAny(s, `/\`) {
		return pathLeaf(s)
	}
	r := []rune(s)
	if len(r) <= hcNameMax {
		return s
	}
	return string(r[:hcNameMax-1]) + "…"
}

// sameProgram reports whether a title's file name is the program the
// annotation already names — the title is then that program's path and
// carries nothing the row does not already say.
func sameProgram(leaf, agent string) bool {
	if agent == "" {
		return false
	}
	return strings.EqualFold(trimExt(leaf), trimExt(agent))
}

func trimExt(s string) string {
	if i := strings.LastIndexByte(s, '.'); i > 0 {
		return s[:i]
	}
	return s
}

// pathLeaf is a path's last segment, "" when there is none.
func pathLeaf(p string) string {
	p = strings.TrimRight(strings.TrimSpace(p), `/\`)
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		return p[i+1:]
	}
	return p
}
