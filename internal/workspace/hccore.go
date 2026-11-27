package workspace

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/hc"
	"gotta/internal/i18n"
	"gotta/internal/settings"
)

type hcCoreUIState struct {
	pathBuf           string
	syncedPath        string
	pathErr           string
	retryAfterInstall func()
}

// syncHCConfig applies the persisted herdr-core mode/path settings to internal/hc.
func syncHCConfig() hc.Config {
	v := settings.Current().Values()
	cfg := hc.Config{
		Mode:       v.HerdrCoreMode,
		CustomPath: v.HerdrCorePath,
	}
	hc.SetConfig(cfg)
	return hc.CurrentConfig()
}

func persistManagedHCInstalled(_, _ string) {
	settings.Current().Set(func(v *settings.Values) {
		v.HerdrCoreMode = hc.ModeManaged
	})
	syncHCConfig()
}

// hcPickBinaryFile opens a native OS file picker for choosing a local `hc`
// executable. Replaced in tests so UI suites never block on an OS dialog.
var hcPickBinaryFile = func(initial string) (string, bool) {
	opts := mygo.OpenDialogOptions{
		Title:       i18n.T("gotta.hc.core_pick_title"),
		DefaultPath: hcDefaultPickPath(initial),
	}
	if runtime.GOOS == "windows" {
		opts.Filters = []mygo.FileFilter{
			{Name: "Executable (*.exe)", Extensions: []string{"exe"}},
			{Name: "All Files", Extensions: []string{"*"}},
		}
	}
	paths, err := mygo.Dialog.Open(opts)
	if err != nil || len(paths) == 0 {
		return "", false
	}
	return paths[0], true
}

func hcDefaultPickPath(initial string) string {
	p := strings.TrimSpace(strings.Trim(initial, `"`))
	if p == "" {
		return ""
	}
	if _, err := os.Stat(p); err == nil {
		return p
	}
	dir := filepath.Dir(p)
	if st, err := os.Stat(dir); err == nil && st.IsDir() {
		return dir
	}
	return ""
}

func (w *Workspace) pickHCFileAsync(initial string, onPicked func(string)) {
	go func() {
		picked, ok := hcPickBinaryFile(initial)
		if !ok || strings.TrimSpace(picked) == "" {
			return
		}
		w.post(func() {
			onPicked(picked)
			w.changed()
		})
	}()
}

func (w *Workspace) ensureHCCoreSubscribed() *hc.CoreManager {
	mgr := hc.DefaultManager()
	if w.hcCoreSubMgr != mgr {
		if w.hcCoreUnsub != nil {
			w.hcCoreUnsub()
			w.hcCoreUnsub = nil
		}
		w.hcCoreSubMgr = mgr
		mgr.SetOnInstalled(persistManagedHCInstalled)
		w.hcCoreUnsub = mgr.Subscribe(func(hc.ManagerSnapshot) { w.changed() })
	}
	return mgr
}

// OpenHCCoreManager opens the herdr-core management modal and refreshes local
// binary discovery.
func (w *Workspace) OpenHCCoreManager() {
	syncHCConfig()
	mgr := w.ensureHCCoreSubscribed()
	w.hcCoreModalOpen = true
	mgr.InspectAsync()
	w.changed()
}

// OpenHCCoreManagerAndDownload opens the herdr-core management modal and starts
// downloading/installing herdr-core right away, offering to run retry once done.
func (w *Workspace) OpenHCCoreManagerAndDownload(retry func()) {
	syncHCConfig()
	mgr := w.ensureHCCoreSubscribed()
	w.hcCoreUI.retryAfterInstall = retry
	w.hcCoreModalOpen = true
	mgr.InspectAsync()
	mgr.DownloadAndInstall()
	w.changed()
}

func cleanAndValidateCustomHCPath(raw string) (string, string) {
	p := strings.TrimSpace(raw)
	if len(p) >= 2 && ((p[0] == '"' && p[len(p)-1] == '"') || (p[0] == '\'' && p[len(p)-1] == '\'')) {
		p = strings.TrimSpace(p[1 : len(p)-1])
	}
	if p == "" {
		return "", i18n.T("gotta.hc.core_custom_invalid")
	}
	st, err := os.Stat(p)
	if err != nil || st.IsDir() {
		return "", i18n.T("gotta.hc.core_custom_invalid")
	}
	return p, ""
}

func (w *Workspace) applyCustomHCPath(raw string, forceCustomMode bool) {
	cleaned, errMsg := cleanAndValidateCustomHCPath(raw)
	w.hcCoreUI.pathBuf = raw
	if errMsg != "" {
		w.hcCoreUI.pathErr = errMsg
		w.changed()
		return
	}
	w.hcCoreUI.pathErr = ""
	w.hcCoreUI.pathBuf = cleaned
	w.hcCoreUI.syncedPath = cleaned
	settings.Current().Set(func(v *settings.Values) {
		v.HerdrCorePath = cleaned
		if forceCustomMode || hc.NormalizeMode(v.HerdrCoreMode) == hc.ModeCustom {
			v.HerdrCoreMode = hc.ModeCustom
		}
	})
	syncHCConfig()
	w.ensureHCCoreSubscribed().InspectAsync()
	w.changed()
}

func (w *Workspace) hcCoreDialog(c *ui.Context) {
	if !w.hcCoreModalOpen {
		return
	}
	ui.Modal(c, &w.hcCoreModalOpen, func() {
		t := c.Theme()
		ui.Column(c.Key("hc-core-modal")).Width(560).Gap(12).FontSize(fonts.Scale(dialogTextSize)).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				ui.Text(c, i18n.T("gotta.hc.core_title")).FontSize(fonts.Scale(dialogTitleSize)).Bold()
				ui.Spacer(c)
				if ver := w.ensureHCCoreSubscribed().Snapshot().Inspection.Active.Version; ver != "" {
					ui.Text(c, "v"+ver).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted).SingleLine()
				}
			})
			ui.Scroll(c.Key("hc-core-scroll")).MaxHeight(520).FillWidth().Children(func() {
				ui.Column(c).FillWidth().Gap(10).Children(func() {
					w.hcCoreSection(c, "modal")
				})
			})
			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
				snap := w.ensureHCCoreSubscribed().Snapshot()
				if snap.Status == hc.CoreStatusInstalled && w.hcCoreUI.retryAfterInstall != nil {
					if ui.Button(c.Key("hc-modal-close"), i18n.T("gotta.update.close")).Clicked() {
						w.hcCoreUI.retryAfterInstall = nil
						w.hcCoreModalOpen = false
					}
					if ui.PrimaryButton(c.Key("hc-modal-connect"), i18n.T("gotta.hc.core_connect_now")).AutoFocus().Clicked() {
						retry := w.hcCoreUI.retryAfterInstall
						w.hcCoreUI.retryAfterInstall = nil
						w.hcCoreModalOpen = false
						retry()
					}
					return
				}
				if ui.Button(c.Key("hc-modal-close"), i18n.T("gotta.update.close")).Clicked() {
					w.hcCoreUI.retryAfterInstall = nil
					w.hcCoreModalOpen = false
				}
			})
		})
	})
}

func (w *Workspace) hcCoreSection(c *ui.Context, keyPfx string) {
	t := c.Theme()
	sv := settings.Current().Values()
	mode := hc.NormalizeMode(sv.HerdrCoreMode)
	if w.hcCoreUI.syncedPath != sv.HerdrCorePath {
		w.hcCoreUI.pathBuf = sv.HerdrCorePath
		w.hcCoreUI.syncedPath = sv.HerdrCorePath
		w.hcCoreUI.pathErr = ""
	}
	mgr := w.ensureHCCoreSubscribed()
	snap := mgr.Snapshot()
	if snap.Inspection.CheckedAt.IsZero() && !snap.Inspecting {
		syncHCConfig()
		mgr.InspectAsync()
	}

	// Active binary status card.
	ui.Column(c.Key(keyPfx+"-active")).FillWidth().Gap(6).Padding(10, 12).Radius(6).
		Background(t.Surface).Border(1, t.Border).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("gotta.hc.core_active")).FontSize(fonts.Scale(fonts.SizeItem)).Bold()
			if snap.Inspecting {
				ui.Text(c, i18n.T("gotta.hc.core_checking_local")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted)
			} else if snap.Inspection.Active.Exists {
				ver := snap.Inspection.Active.Version
				if ver == "" {
					ver = "?"
				} else {
					ver = "v" + ver
				}
				srcLabel := hcSourceLabel(snap.Inspection.Active.Source)
				badge := ver
				if srcLabel != "" {
					badge += " · " + srcLabel
				}
				ui.Text(c, badge).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.Accent).SingleLine()
			} else {
				ui.Text(c, i18n.T("gotta.hc.core_not_found")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.Danger)
			}
			ui.Spacer(c)
			if ui.Button(c.Key(keyPfx+"-refresh"), i18n.T("gotta.hc.core_refresh")).Clicked() {
				syncHCConfig()
				mgr.InspectAsync()
			}
		})
		if snap.Inspection.Active.Exists && snap.Inspection.Active.Path != "" {
			ui.Text(c, snap.Inspection.Active.Path).FontSize(fonts.Scale(fonts.SizeCaption)).
				TextColor(t.TextMuted).SingleLine().Ellipsis("…")
		} else if snap.Inspection.Active.Err != "" && !snap.Inspecting {
			ui.Text(c, snap.Inspection.Active.Err).FontSize(fonts.Scale(fonts.SizeCaption)).
				TextColor(t.Danger).SingleLine().Ellipsis("…")
		}
	})

	// Source mode selector.
	ui.Column(c.Key(keyPfx+"-modes")).FillWidth().Gap(6).Padding(4, 0).Children(func() {
		ui.Text(c, i18n.T("gotta.hc.core_mode_label")).FontSize(fonts.Scale(fonts.SizeBody)).Bold()
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			for _, opt := range []struct {
				id, label string
			}{
				{hc.ModeAuto, i18n.T("gotta.hc.core_mode_auto")},
				{hc.ModeSystem, i18n.T("gotta.hc.core_mode_system")},
				{hc.ModeManaged, i18n.T("gotta.hc.core_mode_managed")},
				{hc.ModeCustom, i18n.T("gotta.hc.core_mode_custom")},
			} {
				opt := opt
				var btn ui.Element
				if mode == opt.id {
					btn = ui.PrimaryButton(c.Key(keyPfx+"-mode-"+opt.id), opt.label)
				} else {
					btn = ui.Button(c.Key(keyPfx+"-mode-"+opt.id), opt.label)
				}
				if btn.Clicked() {
					w.hcCoreUI.pathErr = ""
					settings.Current().Set(func(v *settings.Values) { v.HerdrCoreMode = opt.id })
					syncHCConfig()
					mgr.InspectAsync()
				}
			}
		})
		ui.Text(c, hcModeDesc(mode)).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted)
	})

	// Custom local path editor (visible when Custom mode is active).
	if mode == hc.ModeCustom {
		ui.Column(c.Key(keyPfx+"-custom")).FillWidth().Gap(6).Padding(10, 12).Radius(6).
			Background(t.Surface).Border(1, t.Border).Children(func() {
			ui.Text(c, i18n.T("gotta.hc.core_custom_path")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted)
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.TextInput(c.Key(keyPfx+"-path"), &w.hcCoreUI.pathBuf).Grow(1).
					Placeholder(i18n.T("gotta.hc.core_custom_hint")).
					OnSubmit(func() { w.applyCustomHCPath(w.hcCoreUI.pathBuf, true) })
				if ui.Button(c.Key(keyPfx+"-browse"), i18n.T("gotta.hc.browse")).Clicked() {
					w.pickHCFileAsync(w.hcCoreUI.pathBuf, func(picked string) {
						w.applyCustomHCPath(picked, true)
					})
				}
				if ui.Button(c.Key(keyPfx+"-apply"), i18n.T("gotta.hc.core_apply")).Clicked() {
					w.applyCustomHCPath(w.hcCoreUI.pathBuf, true)
				}
			})
			if w.hcCoreUI.pathErr != "" {
				ui.Text(c, w.hcCoreUI.pathErr).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.Danger)
			}
		})
	}

	// Detected candidates summary.
	ui.Column(c.Key(keyPfx+"-detected")).FillWidth().Gap(4).Padding(2, 0).Children(func() {
		ui.Text(c, i18n.T("gotta.hc.core_sources")).FontSize(fonts.Scale(fonts.SizeItem)).Bold()
		hcCandidateRow(c, i18n.T("gotta.hc.core_src_path"), snap.Inspection.System)
		managedOrBundled := snap.Inspection.Managed
		managedLabel := i18n.T("gotta.hc.core_src_managed")
		if !managedOrBundled.Exists && snap.Inspection.Bundled.Exists {
			managedOrBundled = snap.Inspection.Bundled
			managedLabel = i18n.T("gotta.hc.core_src_bundled")
		}
		hcCandidateRow(c, managedLabel, managedOrBundled)
		if snap.Inspection.Default.Exists {
			hcCandidateRow(c, i18n.T("gotta.hc.core_src_default"), snap.Inspection.Default)
		}
	})

	// Download & Update panel.
	ui.Column(c.Key(keyPfx+"-dl")).FillWidth().Gap(8).Padding(10, 12).Radius(6).
		Background(t.Surface).Border(1, t.Border).Children(func() {
		ui.Text(c, i18n.T("gotta.hc.core_download_section")).FontSize(fonts.Scale(fonts.SizeItem)).Bold()

		switch snap.Status {
		case hc.CoreStatusChecking:
			ui.Text(c, i18n.T("gotta.hc.core_checking")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted)
			ui.Progress(c.Key(keyPfx+"-p-check"), -1).FillWidth()
		case hc.CoreStatusDownloading:
			verLabel := ""
			if snap.Latest != nil {
				verLabel = "v" + snap.Latest.Version
			}
			ui.Text(c, i18n.T("gotta.hc.core_downloading", verLabel)).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.Text)
			frac := -1.0
			if snap.Total > 0 {
				frac = math.Min(1, math.Max(0, float64(snap.Downloaded)/float64(snap.Total)))
			}
			ui.Progress(c.Key(keyPfx+"-p-dl"), frac).FillWidth()
			if snap.Total > 0 && frac >= 0 {
				pct := int(math.Round(frac * 100))
				ui.Text(c, i18n.T("gotta.update.progress", formatBytes(snap.Downloaded), formatBytes(snap.Total), pct)).
					FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted)
			} else if snap.Downloaded > 0 {
				ui.Text(c, formatBytes(snap.Downloaded)).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted)
			}
		case hc.CoreStatusVerifying:
			ui.Text(c, i18n.T("gotta.hc.core_verifying")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.Text)
			ui.Progress(c.Key(keyPfx+"-p-ver"), -1).FillWidth()
		case hc.CoreStatusInstalling:
			ui.Text(c, i18n.T("gotta.hc.core_installing")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.Text)
			ui.Progress(c.Key(keyPfx+"-p-inst"), 1).FillWidth()
		case hc.CoreStatusUpToDate:
			ver := snap.Inspection.Managed.Version
			if ver == "" {
				ver = snap.Inspection.Bundled.Version
			}
			if ver == "" && snap.Latest != nil {
				ver = snap.Latest.Version
			}
			ui.Text(c, i18n.T("gotta.hc.core_up_to_date", ver)).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.Success)
		case hc.CoreStatusAvailable:
			if snap.Latest != nil {
				msgKey := "gotta.hc.core_ready_download"
				if snap.Inspection.Managed.Exists || snap.Inspection.Bundled.Exists {
					msgKey = "gotta.hc.core_available"
				}
				ui.Text(c, i18n.T(msgKey, snap.Latest.Version)).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.Accent).Bold()
				if notes := strings.TrimSpace(snap.Latest.Notes); notes != "" {
					ui.Scroll(c.Key(keyPfx+"-notes")).MaxHeight(100).FillWidth().
						Background(t.Background).Border(1, t.Border).Radius(4).Padding(6, 8).Children(func() {
						ui.Text(c, notes).FontSize(fonts.Scale(fonts.SizeCaption)).Selectable()
					})
				}
			}
		case hc.CoreStatusInstalled:
			msg := i18n.T("gotta.hc.core_installed_plain")
			if ver := snap.Inspection.Managed.Version; ver != "" {
				msg = i18n.T("gotta.hc.core_installed", ver)
			} else if snap.Latest != nil && snap.Latest.Version != "" {
				msg = i18n.T("gotta.hc.core_installed", snap.Latest.Version)
			}
			ui.Text(c, msg).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.Success)
		case hc.CoreStatusError:
			ui.Text(c, i18n.T("gotta.hc.core_failed")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.Danger).Bold()
			if snap.Err != "" {
				ui.Text(c, snap.Err).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted).Selectable()
			}
		}

		busy := snap.Status == hc.CoreStatusChecking ||
			snap.Status == hc.CoreStatusDownloading ||
			snap.Status == hc.CoreStatusVerifying ||
			snap.Status == hc.CoreStatusInstalling
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			if busy {
				if ui.Button(c.Key(keyPfx+"-cancel"), i18n.T("common.cancel")).Clicked() {
					mgr.Cancel()
				}
				return
			}
			if ui.Button(c.Key(keyPfx+"-check"), i18n.T("gotta.hc.core_check_updates")).Clicked() {
				mgr.ResetError()
				mgr.CheckLatest()
			}
			dlLabel := hcDownloadButtonLabel(snap)
			if ui.PrimaryButton(c.Key(keyPfx+"-download"), dlLabel).Clicked() {
				mgr.ResetError()
				mgr.DownloadAndInstall()
			}
		})
	})
}

func hcDownloadButtonLabel(snap hc.ManagerSnapshot) string {
	if snap.Latest == nil {
		return i18n.T("gotta.hc.core_download")
	}
	if snap.Status == hc.CoreStatusUpToDate {
		return i18n.T("gotta.hc.core_reinstall", snap.Latest.Version)
	}
	if snap.Inspection.Managed.Exists || snap.Inspection.Bundled.Exists {
		cur := snap.Inspection.Managed.Version
		if cur == "" {
			cur = snap.Inspection.Bundled.Version
		}
		if cur != "" && hc.CompareVersions(snap.Latest.Version, cur) > 0 {
			return i18n.T("gotta.hc.core_update_to", snap.Latest.Version)
		}
	}
	return i18n.T("gotta.hc.core_download")
}

func hcCandidateRow(c *ui.Context, label string, info hc.BinaryInfo) {
	t := c.Theme()
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted).Width(130).SingleLine()
		if !info.Exists {
			ui.Text(c, i18n.T("gotta.hc.core_not_installed")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted)
			return
		}
		ver := "?"
		if info.Version != "" {
			ver = "v" + info.Version
		}
		ui.Text(c, fmt.Sprintf("%s  ·  %s", ver, info.Path)).FontSize(fonts.Scale(fonts.SizeCaption)).
			TextColor(t.Text).Grow(1).SingleLine().Ellipsis("…")
	})
}

func hcSourceLabel(src string) string {
	switch src {
	case hc.SourcePath:
		return i18n.T("gotta.hc.core_src_path")
	case hc.SourceDefault:
		return i18n.T("gotta.hc.core_src_default")
	case hc.SourceManaged:
		return i18n.T("gotta.hc.core_src_managed")
	case hc.SourceBundled:
		return i18n.T("gotta.hc.core_src_bundled")
	case hc.SourceCustom, hc.SourceExplicit:
		return i18n.T("gotta.hc.core_src_custom")
	default:
		return ""
	}
}

func hcModeDesc(mode string) string {
	switch hc.NormalizeMode(mode) {
	case hc.ModeSystem:
		return i18n.T("gotta.hc.core_mode_system_desc")
	case hc.ModeManaged:
		return i18n.T("gotta.hc.core_mode_managed_desc")
	case hc.ModeCustom:
		return i18n.T("gotta.hc.core_mode_custom_desc")
	default:
		return i18n.T("gotta.hc.core_mode_auto_desc")
	}
}
