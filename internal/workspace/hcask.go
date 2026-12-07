package workspace

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/hc"
	"gotta/internal/i18n"
	"gotta/internal/icons"
)

// Connecting to a core answers three questions before a tab exists:
// which hc runs it, whether that hc is the one to use when the machine
// has another, and what to do when there is none at all. Each is a
// dialog of its own, asked in that order, and none of them more than
// once where the answer can be remembered.

// hcChoose picks between the resolved hc and the bundled one, and says
// when that is the user's decision rather than ours: two hcs of
// different versions, with no answer on file yet.
func hcChoose(r hc.Resolved, bundled, bundledVer string) (bin string, ask bool) {
	if bundled == "" {
		return r.Bin, false // nothing to choose
	}
	if r.Source == hc.SourceBundled {
		return r.Bin, false
	}
	if hc.SameVersion(r.Version, bundledVer) {
		return r.Bin, false // the same release either way
	}
	switch hcPreference() {
	case "bundled":
		return bundled, false
	case "system":
		return r.Bin, false
	}
	return "", true
}

// hcBundledBin, hcBinVersion and hcResolve are tested via stubs so tests
// do not depend on a local hc installation.
var (
	hcResolve    = hc.Resolve
	hcBundledBin = hc.BundledBin
	hcBinVersion = hc.Version
)

// hcResolveThen picks the hc for a connection and hands it to ready,
// off the UI thread: reading a version is a process start, and asking
// which hc to use is a dialog. A connection with no hc anywhere opens
// the install guide instead.
func (w *Workspace) hcResolveThen(opts hc.Options, ready func(bin string)) {
	w.hcResolveThenOrCancel(opts, ready, nil)
}

func (w *Workspace) hcResolveThenOrCancel(opts hc.Options, ready func(bin string), onCancel func()) {
	// A hop over ssh or wsl runs the hc on the far machine; ours is
	// not involved, so none of these questions apply.
	if opts.Via != "" || opts.Wsl != "" {
		go w.post(func() { ready("") })
		return
	}
	cfg := syncHCConfig()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		r, err := hcResolve(ctx, opts.Bin)
		bundled := hcBundledBin()
		var bundledVer string
		if bundled != "" {
			bundledVer = hcBinVersion(ctx, bundled)
		}
		w.post(func() {
			if err != nil {
				// Either nothing anywhere, or the connection named an
				// hc that is not there: both are the install guide,
				// the second with its own reason under it.
				bad := ""
				if !errors.Is(err, hc.ErrNoBin) {
					bad = err.Error()
				}
				w.noBinAsk = &hcNoBinAsk{
					open: true,
					bad:  bad,
					retry: func() {
						w.hcResolveThenOrCancel(opts, ready, onCancel)
					},
					cancel: onCancel,
				}
				w.changed()
				return
			}
			// Explicit mode selection (system / managed / custom) answers
			// which hc to use without prompting the legacy version dialog.
			if opts.Bin == "" && hc.NormalizeMode(cfg.Mode) != hc.ModeAuto {
				ready(r.Bin)
				return
			}
			bin, ask := hcChoose(r, bundled, bundledVer)
			if ask {
				w.verAsk = &hcVerAsk{
					open:    true,
					system:  r.Bin,
					sysVer:  r.Version,
					bundled: bundled,
					binVer:  bundledVer,
					ready:   ready,
					cancel:  onCancel,
				}
				w.changed()
				return
			}
			ready(bin)
		})
	}()
}

// hcNoBinAsk is the no-hc-anywhere dialog: how to get one, and where
// the bundled copy would have been.
type hcNoBinAsk struct {
	open   bool
	bad    string // why the connection's own hc was not usable, when it named one
	retry  func()
	cancel func()
}

// hcNoBinDialog tells the user how to install herdr core themselves,
// which is the only way forward when neither the machine nor the
// installer has an hc.
func (w *Workspace) hcNoBinDialog(c *ui.Context) {
	a := w.noBinAsk
	if a == nil {
		return
	}
	u := c.Theme()
	ui.Modal(c, &a.open, func() {
		ui.Column(c).Width(520).Gap(10).Children(func() {
			ui.Text(c, i18n.T("gotta.hc.no_bin_title")).Bold()
			ui.Text(c, i18n.T("gotta.hc.no_bin_body")).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(u.TextMuted)
			ui.Column(c).FillWidth().Gap(4).Padding(10).Radius(6).
				Background(u.Background.Alpha(0.5)).Children(func() {
				ui.Text(c, i18n.T("gotta.hc.no_bin_win")).FontSize(fonts.Scale(fonts.SizeCaption)).
					TextColor(u.Text).SingleLine().Ellipsis("…")
				ui.Text(c, i18n.T("gotta.hc.no_bin_unix")).FontSize(fonts.Scale(fonts.SizeCaption)).
					TextColor(u.TextMuted.Alpha(0.85)).SingleLine().Ellipsis("…")
			})
			if a.bad != "" {
				ui.Text(c, a.bad).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(ui.Hex("#e05561")).
					SingleLine().Ellipsis("…")
			}
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				if ui.Button(c.Key("nobin-manage"), i18n.T("gotta.hc.core_open_manager")).Clicked() {
					retry := a.retry
					a.cancel = nil
					a.open = false
					w.noBinAsk = nil
					w.hcCoreUI.retryAfterInstall = retry
					w.OpenHCCoreManager()
				}
				ui.Spacer(c)
				if ui.Button(c.Key("nobin-cancel"), i18n.T("common.cancel")).Clicked() {
					a.open = false
				}
				if ui.Button(c.Key("nobin-retry"), i18n.T("gotta.hc.no_bin_retry")).Clicked() {
					a.cancel = nil
					a.open = false
					if a.retry != nil {
						a.retry()
					}
				}
				if ui.PrimaryButton(c.Key("nobin-dl"), i18n.T("gotta.hc.core_download")).Clicked() {
					retry := a.retry
					a.cancel = nil
					a.open = false
					w.noBinAsk = nil
					w.OpenHCCoreManagerAndDownload(retry)
				}
			})
		})
	})
	if !a.open {
		cancel := a.cancel
		a.cancel = nil
		w.noBinAsk = nil
		if cancel != nil {
			cancel()
		}
	}
}

// hcVerAsk is the two-hcs dialog: the machine has one, the installer
// bundled another, and they are different releases. The answer is kept,
// so this is asked once.
type hcVerAsk struct {
	open    bool
	system  string // the user's own hc
	sysVer  string
	bundled string // the one that ships with the app
	binVer  string
	ready   func(bin string) // what the choice continues
	cancel  func()
}

// hcVerDialog asks which hc to use and remembers the answer.
func (w *Workspace) hcVerDialog(c *ui.Context) {
	a := w.verAsk
	if a == nil {
		return
	}
	u := c.Theme()
	ui.Modal(c, &a.open, func() {
		ui.Column(c).Width(440).Gap(10).Children(func() {
			ui.Text(c, i18n.T("gotta.hc.ver_title", a.sysVer, a.binVer)).Bold()
			ui.Text(c, i18n.T("gotta.hc.ver_body")).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(u.TextMuted)
			ui.Row(c).Gap(8).FillWidth().Children(func() {
				w.hcVerPick(c, i18n.T("gotta.hc.ver_bundled", a.binVer), a.bundled, "bundled", a)
				w.hcVerPick(c, i18n.T("gotta.hc.ver_system", a.sysVer), a.system, "system", a)
			})
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, i18n.T("common.cancel")).Clicked() {
					a.open = false
				}
			})
		})
	})
	if !a.open {
		cancel := a.cancel
		a.cancel = nil
		w.verAsk = nil
		if cancel != nil {
			cancel()
		}
	}
}

// hcVerPick is one answer: use this hc, and remember it.
func (w *Workspace) hcVerPick(c *ui.Context, label, bin, prefer string, a *hcVerAsk) {
	if ui.Button(c, label).Grow(1).Clicked() {
		setHCPreference(prefer)
		a.cancel = nil
		a.open = false
		w.verAsk = nil
		if a.ready != nil {
			a.ready(bin)
		}
	}
}

// hcConnAsk is the connection editor: one connection's fields, or the
// list of them all in manage mode.
type hcConnAsk struct {
	open      bool
	manage    bool
	focusName bool
	// the fields of the connection being edited
	name    string
	machine string
	via     string
	wsl     string
	session string
	bin     string
	edit    string // the saved name being edited, "" for a new one
	bad     string
	note    string // which hc this connection will use, once known
	noted   bool   // the note was asked for already
}

// hcConnDialog edits one connection, or lists them all: a name, where
// the core is and how to reach it, and whether to keep it in the menu.
func (w *Workspace) hcConnDialog(c *ui.Context) {
	a := w.connAsk
	if a == nil {
		return
	}
	u := c.Theme()
	if !a.manage && !a.noted {
		// Which hc this connection will use is worth knowing before
		// connecting: it is the one thing the dialog cannot show from
		// its own fields.
		a.noted = true
		w.hcConnNote(a)
	}
	ui.Modal(c, &a.open, func() {
		ui.Column(c).Width(440).Gap(10).Children(func() {
			if a.manage {
				w.hcConnManage(c, u, a)
				return
			}
			ui.Text(c, i18n.T("gotta.hc.conn_title")).Bold()
			ui.Text(c, i18n.T("gotta.hc.conn_name")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted)
			nameIn := ui.TextInput(c, &a.name).AutoFocus().FillWidth().
				Placeholder("ubuntu-vm").
				OnSubmit(func() { w.hcConnConnect() })
			if a.focusName {
				nameIn.Focus()
				a.focusName = false
			}
			ui.Text(c, i18n.T("gotta.hc.conn_machine")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted)
			ui.TextInput(c, &a.machine).FillWidth().
				Placeholder(i18n.T("gotta.hc.conn_machine_hint")).
				OnSubmit(func() { w.hcConnConnect() })
			ui.Text(c, i18n.T("gotta.hc.conn_via")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted)
			ui.TextInput(c, &a.via).FillWidth().
				Placeholder("user@host").
				OnSubmit(func() { w.hcConnConnect() })
			ui.Text(c, i18n.T("gotta.hc.conn_wsl")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted)
			ui.TextInput(c, &a.wsl).FillWidth().
				Placeholder(i18n.T("gotta.hc.conn_wsl_hint")).
				OnSubmit(func() { w.hcConnConnect() })
			ui.Text(c, i18n.T("gotta.hc.conn_session")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted)
			ui.TextInput(c, &a.session).FillWidth().
				Placeholder(i18n.T("gotta.hc.conn_session_hint")).
				OnSubmit(func() { w.hcConnConnect() })
			ui.Text(c, i18n.T("gotta.hc.conn_bin")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted)
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.TextInput(c, &a.bin).Grow(1).
					Placeholder(i18n.T("gotta.hc.conn_bin_hint")).
					OnSubmit(func() { w.hcConnConnect() })
				if ui.Button(c.Key("conn-bin-browse"), i18n.T("gotta.hc.browse")).Clicked() {
					w.pickHCFileAsync(a.bin, func(picked string) {
						if w.connAsk == a {
							a.bin = picked
							a.noted = false
						}
					})
				}
			})
			if a.note != "" {
				ui.Text(c, a.note).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted.Alpha(0.85)).
					SingleLine().Ellipsis("…")
			}
			if a.bad != "" {
				ui.Text(c, a.bad).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(ui.Hex("#e05561"))
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, i18n.T("common.cancel")).Clicked() {
					a.open = false
				}
				if ui.PrimaryButton(c, i18n.T("gotta.hc.connect")).Clicked() {
					w.hcConnConnect()
				}
			})
		})
	})
	if !a.open {
		w.connAsk = nil
	}
}

// hcConnNote reads which hc the dialog's connection will use and says
// so under the binary field: the installed one, the bundled one, both
// at different versions, or none anywhere. A hop over ssh or wsl runs
// the hc on the far machine, so the question does not come up.
func (w *Workspace) hcConnNote(a *hcConnAsk) {
	if a.via != "" || a.wsl != "" {
		a.note = i18n.T("gotta.hc.note_remote")
		return
	}
	cfg := syncHCConfig()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		r, err := hc.Resolve(ctx, a.bin)
		bundled := hcBundledBin()
		var bundledVer string
		if bundled != "" {
			bundledVer = hcBinVersion(ctx, bundled)
		}
		w.post(func() {
			if w.connAsk != a {
				return // the dialog went away while reading versions
			}
			ver := ""
			if err == nil {
				ver = r.Version
				if ver == "" {
					ver = r.Bin
				}
			}
			switch {
			case err != nil:
				a.note = i18n.T("gotta.hc.note_missing")
			case r.Source == hc.SourceCustom:
				a.note = i18n.T("gotta.hc.note_custom", ver)
			case r.Source == hc.SourceManaged:
				a.note = i18n.T("gotta.hc.note_managed", ver)
			case r.Source == hc.SourceBundled:
				a.note = i18n.T("gotta.hc.note_bundled", ver)
			case a.bin == "" && hc.NormalizeMode(cfg.Mode) != hc.ModeAuto:
				a.note = i18n.T("gotta.hc.note_ok", ver)
			case hc.SameVersion(r.Version, bundledVer):
				a.note = i18n.T("gotta.hc.note_ok", r.Version)
			default:
				a.note = i18n.T("gotta.hc.note_mismatch", r.Version, bundledVer)
			}
			w.changed()
		})
	}()
}

// hcConnManage lists the saved connections: edit one, drop one, or
// start a new one. The list is the whole dialog in this mode.
func (w *Workspace) hcConnManage(c *ui.Context, u *ui.Theme, a *hcConnAsk) {
	ui.Text(c, i18n.T("gotta.hc.manage_title")).Bold()
	conns := LoadHCConns()
	if len(conns) == 0 {
		ui.Text(c, i18n.T("gotta.hc.manage_empty")).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(u.TextMuted)
	}
	for _, cn := range conns {
		cn := cn
		ui.Row(c).FillWidth().Height(38).Padding(0, 8).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.Terminal).Size(14, 14).TextColor(u.TextMuted)
			ui.Text(c, cn.Label()).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(u.Text).Grow(1).
				SingleLine().Ellipsis("…")
			if ui.Button(c, i18n.T("gotta.hc.manage_edit")).Clicked() {
				a.manage = false
				a.focusName = true
				a.name, a.machine, a.via = cn.Name, cn.Machine, cn.Via
				a.wsl, a.session, a.bin, a.edit = cn.Wsl, cn.Session, cn.Bin, cn.Name
				a.bad, a.note, a.noted = "", "", false
				w.changed()
			}
			if ui.Button(c, i18n.T("gotta.hc.manage_delete")).Clicked() {
				keep := make([]HCConn, 0, len(conns))
				for _, ex := range conns {
					if ex.Name != cn.Name {
						keep = append(keep, ex)
					}
				}
				_ = SaveHCConns(keep)
				w.changed()
			}
		})
	}
	ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
		if ui.Button(c, i18n.T("gotta.hc.manage_new")).Clicked() {
			a.manage = false
			a.focusName = true
			a.name, a.machine, a.via, a.wsl, a.session, a.bin = "", "", "", "", "", ""
			a.edit, a.bad, a.note, a.noted = "", "", "", false
			w.changed()
		}
		if ui.Button(c, i18n.T("common.cancel")).Clicked() {
			a.open = false
		}
	})
}

// hcConnConnect validates the dialog and saves the connection: a
// connection used once is kept in the menu, the way a host typed into
// the SSH dialog once would be. Then it opens the client tab.
func (w *Workspace) hcConnConnect() {
	a := w.connAsk
	if a == nil {
		return
	}
	name := strings.TrimSpace(a.name)
	if name == "" {
		a.bad = i18n.T("gotta.hc.conn_no_name")
		return
	}
	conn := HCConn{
		Name:    name,
		Machine: strings.TrimSpace(a.machine),
		Via:     strings.TrimSpace(a.via),
		Wsl:     strings.TrimSpace(a.wsl),
		Session: strings.TrimSpace(a.session),
		Bin:     strings.TrimSpace(a.bin),
	}
	conns := LoadHCConns()
	if a.edit != "" && a.edit != name {
		// Renamed: the old entry goes, the new one takes its place.
		keep := make([]HCConn, 0, len(conns)+1)
		for _, ex := range conns {
			if ex.Name != a.edit {
				keep = append(keep, ex)
			}
		}
		conns = keep
	}
	if err := SaveHCConns(upsertHCConn(conns, conn)); err != nil {
		a.bad = err.Error()
		return
	}
	a.open = false
	w.connAsk = nil
	w.hcOpenConn(conn)
}

// hcOpenConn opens a saved connection's client tab.
func (w *Workspace) hcOpenConn(conn HCConn) {
	w.hcOpen(conn.Opts(), conn.Name)
}

// hcBundledLinux, hcRemoteArch, hcRemoteHasHC and hcDeployLinux are where
// the far side's facts and fixes come from; a test stubs them, having
// neither a WSL nor an ssh to ask.
var (
	hcBundledLinux = hc.BundledLinux
	hcRemoteArch   = func(ctx context.Context, hop hc.Hop) string { return hop.RemoteArch(ctx) }
	hcRemoteHasHC  = func(ctx context.Context, hop hc.Hop) bool { return hop.RemoteHasHC(ctx) }
	hcRemoteVer    = func(ctx context.Context, hop hc.Hop) string { return hop.RemoteVersion(ctx) }
	hcDeployLinux  = func(ctx context.Context, hop hc.Hop, bin string) error {
		return hop.DeployLinux(ctx, bin)
	}
)

// hcDeployAsk is the far-machine-has-no-hc dialog. A hop dials the core
// on the other side; when that machine has none, the answer is not a
// stack trace but the one button that puts the bundled one there.
//
// It also covers the other two cases, because they are the same
// question: the machine has the same hc this app carries (nothing to
// do), or a different one (offer to replace it — but say what stopping
// its core costs).
type hcDeployAsk struct {
	open  bool
	name  string // the distro or ssh target
	conn  HCConn // what to retry once it is there
	busy  bool   // checking the far side, or installing
	hasHC bool   // the far machine has an hc after all
	// arch is the far machine's architecture ("amd64"/"arm64"), which
	// picks the bundled core to put there.
	arch string
	// remoteVer and localVer are the two versions being compared: what
	// the machine answers with, and what this app would put there.
	remoteVer string
	localVer  string
	same      bool // the same version: nothing to install
	bad       string
}

// hcDeployOffer opens the guide when a hop cannot connect: the common
// reason is that the far machine has no hc yet, and one check tells
// that apart from a network that is simply down.
func (w *Workspace) hcDeployOffer(conn HCConn, dialErr error) {
	a := &hcDeployAsk{open: true, name: conn.Label(), conn: conn, busy: true}
	w.deployAsk = a
	w.changed()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		hop, ok := hc.HopOf(conn.Opts())
		if !ok {
			w.post(func() {
				if w.deployAsk == a {
					a.busy, a.bad = false, dialErr.Error()
					w.changed()
				}
			})
			return
		}
		local := ""
		if bin := hcBundledBin(); bin != "" {
			local = hcBinVersion(ctx, bin)
		}
		remote := hcRemoteVer(ctx, hop)
		// The bundled core to put there is the one for its processor:
		// an arm64 box cannot run the x86_64 build.
		arch := hcRemoteArch(ctx, hop)
		w.post(func() {
			if w.deployAsk != a {
				return // the dialog went away while checking
			}
			a.busy, a.remoteVer, a.localVer, a.arch = false, remote, local, arch
			a.hasHC = remote != ""
			if a.hasHC {
				// It is there and still nothing answers. Whether that is
				// worth replacing depends on the version: the same one
				// means the failure is somewhere else entirely.
				a.same = local != "" && remote == local
				a.bad = dialErr.Error()
			}
			w.changed()
		})
	}()
}

// hcDeployDialog offers the fix for a hop that cannot reach a core.
func (w *Workspace) hcDeployDialog(c *ui.Context) {
	a := w.deployAsk
	if a == nil {
		return
	}
	u := c.Theme()
	ui.Modal(c, &a.open, func() {
		ui.Column(c).Width(460).Gap(10).Children(func() {
			ui.Text(c, i18n.T("gotta.hc.deploy_title", a.name)).Bold()
			switch {
			case a.busy:
				ui.Text(c, i18n.T("gotta.hc.deploy_checking")).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(u.TextMuted)
			case a.same:
				// The machine has exactly the hc this app carries: the
				// fix is not in the binary, and replacing it would only
				// stop a core for nothing.
				ui.Text(c, i18n.T("gotta.hc.deploy_same", a.remoteVer)).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(u.TextMuted)
				if a.bad != "" {
					ui.Text(c, a.bad).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(ui.Hex("#e05561")).
						SingleLine().Ellipsis("…")
				}
			case a.hasHC:
				ui.Text(c, i18n.T("gotta.hc.deploy_replace", a.remoteVer, a.localVer)).
					FontSize(fonts.Scale(fonts.SizeItem)).TextColor(u.TextMuted)
				ui.Text(c, i18n.T("gotta.hc.deploy_replace_note")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted)
				if a.bad != "" {
					ui.Text(c, a.bad).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(ui.Hex("#e05561")).
						SingleLine().Ellipsis("…")
				}
			default:
				ui.Text(c, i18n.T("gotta.hc.deploy_missing", a.name)).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(u.TextMuted)
				ui.Text(c, i18n.T("gotta.hc.deploy_body")).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(u.TextMuted)
				ui.Column(c).FillWidth().Gap(4).Padding(10).Radius(6).
					Background(u.Background.Alpha(0.5)).Children(func() {
					ui.Text(c, hc.FarInstallLine()).FontSize(fonts.Scale(fonts.SizeCaption)).
						TextColor(u.Text).SingleLine().Ellipsis("…")
				})
				if a.bad != "" {
					ui.Text(c, a.bad).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(ui.Hex("#e05561")).
						SingleLine().Ellipsis("…")
				}
			}
			ui.Row(c).Gap(8).AlignItems(ui.Center).Justify(ui.End).Children(func() {
				if a.busy {
					ui.Text(c, i18n.T("gotta.outline.connecting")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted)
				}
				if ui.Button(c, i18n.T("common.cancel")).Clicked() {
					a.open = false
				}
				// No hc there: put one there.
				if !a.busy && !a.hasHC && hcBundledLinux(a.arch) != "" {
					if ui.PrimaryButton(c, i18n.T("gotta.hc.deploy_install")).Clicked() {
						w.hcDeployInstall(a)
					}
				}
				// A different hc there: replacing is a choice, because
				// it restarts a core that may be running something.
				if !a.busy && a.hasHC && !a.same && hcBundledLinux(a.arch) != "" {
					if ui.PrimaryButton(c, i18n.T("gotta.hc.deploy_replace_btn")).Clicked() {
						w.hcDeployInstall(a)
					}
				}
				if !a.busy && ui.Button(c, i18n.T("gotta.hc.no_bin_retry")).Clicked() {
					a.open = false
					w.hcOpenConn(a.conn)
				}
			})
		})
	})
	if !a.open {
		w.deployAsk = nil
	}
}

// hcDeployInstall puts the bundled linux hc on the far machine and
// connects again: the fix and the retry are one button.
func (w *Workspace) hcDeployInstall(a *hcDeployAsk) {
	a.busy, a.bad = true, ""
	w.changed()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		hop, _ := hc.HopOf(a.conn.Opts())
		err := hcDeployLinux(ctx, hop, hcBundledLinux(a.arch))
		w.post(func() {
			if w.deployAsk != a {
				return
			}
			a.busy = false
			if err != nil {
				a.bad = err.Error()
				w.changed()
				return
			}
			w.deployAsk = nil
			w.hcOpenConn(a.conn)
			w.changed()
		})
	}()
}
