package workspace

import (
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
)

// LazyTerminalPane is a zero-process placeholder for an inactive terminal tab
// restored at startup. It preserves the tab's title, CWD, shell, and SSH
// metadata and materializes the real PTY/daemon stream as soon as the user
// activates or displays the tab.
type LazyTerminalPane struct {
	W             *Workspace
	State         NodeState
	onExit        func()
	materializing bool
}

func newLazyTerminalPane(w *Workspace, st NodeState) *LazyTerminalPane {
	return &LazyTerminalPane{W: w, State: st}
}

func (p *LazyTerminalPane) Title() string {
	if p == nil {
		return "Terminal"
	}
	if lbl := strings.TrimSpace(p.State.DaemonLabel); lbl != "" {
		return lbl
	}
	if h := strings.TrimSpace(p.State.SSHHost); h != "" {
		return "ssh " + h
	}
	if cwd := strings.TrimSpace(p.State.Cwd); cwd != "" {
		norm := strings.TrimRight(strings.ReplaceAll(cwd, `\`, "/"), "/")
		if norm != "" {
			if base := filepath.Base(norm); base != "" && base != "." && base != "/" {
				return base
			}
		}
		return cwd
	}
	if sh := strings.TrimSpace(p.State.Shell); sh != "" {
		return sh
	}
	return "Terminal"
}

func (p *LazyTerminalPane) CWD() string {
	if p == nil {
		return ""
	}
	return p.State.Cwd
}

func (p *LazyTerminalPane) Running() bool { return false }
func (p *LazyTerminalPane) Exited() bool  { return false }
func (p *LazyTerminalPane) Close()        {}
func (p *LazyTerminalPane) OnExit(fn func()) {
	p.onExit = fn
}
func (p *LazyTerminalPane) Focus() {}

func (p *LazyTerminalPane) View(c *ui.Context) ui.Element {
	u := c.Theme()
	if !p.materializing && p.W != nil {
		p.materializing = true
		p.W.post(func() { p.W.materializeLazyLeaf(p) })
	}
	return ui.Box(c).Fill().Background(u.Background).Center().Cursor(ui.CursorPointer).
		OnClick(func() {
			if p.W != nil {
				p.W.materializeLazyLeaf(p)
			}
		}).Children(func() {
		ui.Column(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.Terminal).Size(20, 20).TextColor(u.TextMuted.Alpha(0.65))
			ui.Text(c, i18n.T("gotta.lazy.starting")).
				FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted)
		})
	})
}

func (w *Workspace) materializeLazyLeaf(lp *LazyTerminalPane) {
	if w == nil || lp == nil {
		return
	}
	for _, t := range w.Tabs {
		if t == nil {
			continue
		}
		for _, n := range t.Leaves() {
			if n.Leaf == lp {
				w.materializeLazyTab(t)
				return
			}
		}
	}
}

func (w *Workspace) materializeLazyTab(t *Tab) bool {
	if w == nil || t == nil {
		return false
	}
	changed := false
	for _, n := range t.Leaves() {
		lp, ok := n.Leaf.(*LazyTerminalPane)
		if !ok {
			continue
		}
		rebuilt, err := w.rebuildTerminalLeaf(&lp.State)
		if err != nil || rebuilt == nil || rebuilt.Leaf == nil {
			continue
		}
		n.Leaf = rebuilt.Leaf
		n.DaemonHost = rebuilt.DaemonHost
		n.DaemonPaneID = rebuilt.DaemonPaneID
		n.DaemonAgentID = rebuilt.DaemonAgentID
		n.DaemonLabel = rebuilt.DaemonLabel
		n.DaemonCwd = rebuilt.DaemonCwd
		n.TargetID = rebuilt.TargetID
		n.pendingRestore = rebuilt.pendingRestore
		n.confKey = ""
		n.entered = false
		w.wireLeaf(t, n)
		changed = true
	}
	if changed {
		if t.Focused != nil && t.Focused.Leaf != nil {
			if foc, ok := t.Focused.Leaf.(interface{ Focus() }); ok {
				foc.Focus()
			}
		}
		w.changed()
	}
	return changed
}
