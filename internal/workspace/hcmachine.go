package workspace

import (
	"context"
	"errors"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/hc"
	"gotta/internal/i18n"
	"gotta/internal/icons"
)

// A client tab is a window onto one machine, so opening one asks which
// machine: this one, or one the core is connected to. The list comes
// from the core itself — `machine.list` plus the terminals it can see —
// so nothing here has to know how a machine was added.

// hcMachineAsk is the pick-one-machine dialog's pending state.
type hcMachineAsk struct {
	open  bool
	busy  bool
	bad   string
	local string // this machine's own name, from the core
	rows  []hcMachineRow
}

// hcMachineRow is one machine the picker offers.
type hcMachineRow struct {
	machine string // "" is this machine
	name    string // what the row is labelled with
	host    string // where it is, when that is another thing
	state   string // connecting, connected, needs_login, unreachable
	terms   int    // how many terminals it holds
}

// hcMachineSet is what one short dial to the core reads: itself, the
// machines it knows, and the terminals spread over them.
type hcMachineSet struct {
	Local      string
	Machines   []hc.MachineView
	Terminals  []hc.Terminal
}

// hcMachines reads the machine list off the UI thread. A test stubs it,
// having no core to dial.
var hcMachines = func(w *Workspace) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		set, err := hcReadMachines(ctx)
		w.post(func() { w.hcMachinesBack(set, err) })
	}()
}

// hcReadMachines dials the local core once, reads what it knows and
// hangs up: the picker needs a list, not a client.
func hcReadMachines(ctx context.Context) (hcMachineSet, error) {
	c, sub, err := hcConnect(ctx, hc.Options{})
	if err != nil {
		return hcMachineSet{}, err
	}
	defer func() { _ = sub.Close(); _ = c.Close() }()
	set := hcMachineSet{Local: c.Hello().Core.Name, Terminals: sub.Terminals()}
	if !c.HasMethod("machine.list") {
		return set, nil // an older core still opens this machine's client
	}
	ms, err := c.Machines(ctx)
	if err != nil {
		return hcMachineSet{}, err
	}
	set.Machines = ms
	return set, nil
}

// hcMachinesBack fills the picker with what the core answered, and asks
// nothing at all when this machine is the only one there is.
func (w *Workspace) hcMachinesBack(set hcMachineSet, err error) {
	a := w.machineAsk
	if a == nil || !a.open {
		return
	}
	a.busy = false
	if err != nil {
		// No hc anywhere is not a picker problem: it is the install
		// guide, which knows what to do about it.
		if errors.Is(err, hc.ErrNoBin) {
			w.machineAsk = nil
			w.noBinAsk = &hcNoBinAsk{open: true}
			w.changed()
			return
		}
		a.bad = err.Error()
		w.changed()
		return
	}
	a.local = set.Local
	a.rows = hcMachineRows(set)
	if len(a.rows) < 2 {
		// One machine is not a choice: open it, the way this always did.
		w.machineAsk = nil
		w.hcOpen(hc.Options{}, set.Local)
		return
	}
	w.changed()
}

// hcMachineRows orders the picker: this machine first, then the others
// by name, each with the terminals it holds.
func hcMachineRows(set hcMachineSet) []hcMachineRow {
	counts := map[string]int{}
	for _, t := range set.Terminals {
		m, _ := hc.MachineOf(t.Address)
		counts[m]++
	}
	rows := []hcMachineRow{{
		machine: "",
		name:    set.Local,
		terms:   counts[""],
	}}
	for _, m := range set.Machines {
		rows = append(rows, hcMachineRow{
			machine: m.Name,
			name:    m.Name,
			host:    m.Host,
			state:   m.State,
			terms:   counts[m.Name],
		})
	}
	return rows
}

// hcMachineDialog asks which machine a client tab should show.
func (w *Workspace) hcMachineDialog(c *ui.Context) {
	a := w.machineAsk
	if a == nil {
		return
	}
	ui.Modal(c, &a.open, func() {
		u := c.Theme()
		ui.Column(c).Width(420).Gap(10).Children(func() {
			ui.Text(c, i18n.T("gotta.hc.pick_machine")).Bold()
			ui.Text(c, i18n.T("gotta.hc.pick_hint")).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(u.TextMuted)
			if a.busy {
				ui.Text(c, i18n.T("gotta.outline.connecting")).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(u.TextMuted)
			}
			if a.bad != "" {
				ui.Text(c, a.bad).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(ui.Hex("#e05561"))
			}
			for _, r := range a.rows {
				w.hcMachineRow(c, u, r)
			}
			ui.Row(c).Gap(8).AlignItems(ui.Center).Justify(ui.End).Children(func() {
				if a.bad != "" && ui.Button(c, i18n.T("gotta.outline.retry")).Clicked() {
					a.busy, a.bad = true, ""
					hcMachines(w)
				}
				if ui.Button(c, i18n.T("common.cancel")).Clicked() {
					a.open = false
				}
			})
		})
	})
	if !a.open {
		w.machineAsk = nil
	}
}

// hcMachinePick opens the client tab for one row of the picker: the
// dialog's own click, and the one place a choice becomes a tab.
func (w *Workspace) hcMachinePick(r hcMachineRow) {
	w.machineAsk = nil
	w.hcOpen(hc.Options{Machine: r.machine}, r.name)
}

// hcMachineRow is one machine: its name, where it is and how many
// terminals it holds. Clicking it opens that machine's client tab.
func (w *Workspace) hcMachineRow(c *ui.Context, u *ui.Theme, r hcMachineRow) {
	row := ui.Row(c).FillWidth().Height(44).Padding(0, 10).Gap(9).AlignItems(ui.Center).
		Radius(5).Cursor(ui.CursorPointer)
	if row.Hovered() {
		row = row.Background(u.Accent.Alpha(0.10))
	}
	row.OnClick(func() { w.hcMachinePick(r) }).Children(func() {
		mark := u.Accent
		if r.state == "connecting" || r.state == "unreachable" || r.state == "needs_login" {
			mark = u.TextMuted
		}
		ui.Icon(c, icons.Terminal).Size(14, 14).TextColor(mark)
		ui.Column(c).Grow(1).Gap(1).Children(func() {
			ui.Text(c, r.name).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(u.Text).SingleLine().Ellipsis("…")
			// Where it is, or why it cannot be reached: a machine that
			// is not connected says so instead of its host.
			detail := i18n.T("gotta.hc.this_machine")
			if r.machine != "" {
				detail = r.host
				switch r.state {
				case "", "connected":
					if detail == "" {
						detail = r.machine
					}
				default:
					detail = r.state
				}
			}
			ui.Text(c, detail).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted.Alpha(0.8)).
				SingleLine().Ellipsis("…")
		})
		if r.terms > 0 {
			ui.Text(c, i18n.T("gotta.hc.terminals", r.terms)).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted)
		}
	})
}
