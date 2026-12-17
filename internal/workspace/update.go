package workspace

import (
	"fmt"
	"math"
	"strings"

	"github.com/egoist/mygo/ui"

	"gotta/internal/config"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/theme"
	"gotta/internal/updater"
)

// CheckForUpdates opens the update dialog and starts a manual GitHub Releases check.
func (w *Workspace) CheckForUpdates() {
	w.updateModalOpen = true
	updater.Default().Check(true)
	w.changed()
}

// OpenUpdateDialog shows the update dialog for the current updater state.
func (w *Workspace) OpenUpdateDialog() {
	w.updateModalOpen = true
	w.changed()
}

func (w *Workspace) updateBadgeShown(snap updater.Snapshot) bool {
	switch snap.Status {
	case updater.StatusAvailable, updater.StatusDownloading, updater.StatusVerifying, updater.StatusApplying:
		return true
	}
	return false
}

// updateBadge paints a compact pill left of the app menu button whenever a
// newer version is ready or actively updating.
func (w *Workspace) updateBadge(c *ui.Context, th *theme.Theme) {
	snap := updater.Default().Snapshot()
	if !w.updateBadgeShown(snap) {
		return
	}
	t := c.Theme()
	label := ""
	tip := i18n.T("gotta.update.title")
	switch snap.Status {
	case updater.StatusAvailable:
		if snap.Release != nil {
			label = "↑ v" + snap.Release.Version
			tip = i18n.T("gotta.update.badge_tip", snap.Release.Version)
		}
	case updater.StatusDownloading:
		if snap.Total > 0 {
			pct := int(math.Round(float64(snap.Downloaded) * 100 / float64(snap.Total)))
			label = fmt.Sprintf("↓ %d%%", min(100, max(0, pct)))
		} else {
			label = "↓ …"
		}
		if snap.Release != nil {
			tip = i18n.T("gotta.update.downloading", snap.Release.Asset.Name)
		}
	case updater.StatusVerifying:
		label = "✓ …"
		tip = i18n.T("gotta.update.verifying")
	case updater.StatusApplying:
		label = "↻ …"
		tip = i18n.T("gotta.update.applying")
	}
	if label == "" {
		return
	}
	pill := ui.Row(c.Key("update-badge")).Height(22).Shrink(0).AlignSelf(ui.Center).
		AlignItems(ui.Center).Padding(0, 8).Margin(0, 6, 0, 0).Radius(11).
		Background(t.Accent.Alpha(0.16)).Border(1, t.Accent.Alpha(0.45))
	if pill.Hovered() {
		pill = pill.Background(t.Accent.Alpha(0.28))
	}
	pill.Children(func() {
		ui.Text(c, label).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.Accent).SingleLine()
	}).Cursor(ui.CursorPointer).Tooltip(tip).HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind == ui.InputPointerDown {
			w.OpenUpdateDialog()
			return true
		}
		return false
	})
}

func (w *Workspace) updateDialog(c *ui.Context) {
	if !w.updateModalOpen {
		return
	}
	snap := updater.Default().Snapshot()
	curVer := snap.CurrentVersion
	if curVer == "" {
		curVer = config.CurrentVersion()
	}
	ui.Modal(c, &w.updateModalOpen, func() {
		t := c.Theme()
		ui.Column(c).Width(520).Gap(12).FontSize(fonts.Scale(dialogTextSize)).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				ui.Text(c, i18n.T("gotta.update.title")).FontSize(fonts.Scale(dialogTitleSize)).Bold()
				ui.Spacer(c)
				ui.Text(c, "v"+curVer+" · "+updateModeLabel(snap.Mode)).
					FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted).SingleLine()
			})

			switch snap.Status {
			case updater.StatusChecking:
				ui.Text(c, i18n.T("gotta.update.checking")).TextColor(t.TextMuted)
				ui.Progress(c.Key("upd-check"), -1).FillWidth().Margin(4, 0)

			case updater.StatusUpToDate, updater.StatusIdle:
				ui.Text(c, i18n.T("gotta.update.up_to_date", curVer))
				if !snap.LastCheck.IsZero() {
					ui.Text(c, i18n.T("gotta.update.last_checked", snap.LastCheck.Local().Format("2006-01-02 15:04:05"))).
						FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted)
				}

			case updater.StatusAvailable:
				if snap.Release != nil {
					rel := snap.Release
					ui.Text(c, i18n.T("gotta.update.available_title", rel.Version)).Bold()
					ui.Text(c, i18n.T("gotta.update.available_sub", curVer, updateModeLabel(snap.Mode))).
						FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted)
					ui.Text(c, i18n.T("gotta.update.notes")).
						FontSize(fonts.Scale(fonts.SizeItem)).Bold().Padding(4, 0, 0, 0)
					notes := rel.Notes
					if notes == "" {
						notes = i18n.T("gotta.update.no_notes")
					}
					ui.Scroll(c.Key("upd-notes")).MaxHeight(220).FillWidth().
						Background(t.Background).Border(1, t.Border).Radius(6).Padding(8, 10).Children(func() {
						ui.Text(c, notes).FontSize(fonts.Scale(fonts.SizeCaption)).Selectable()
					})
				}

			case updater.StatusDownloading:
				name := ""
				if snap.Release != nil {
					name = snap.Release.Asset.Name
				}
				ui.Text(c, i18n.T("gotta.update.downloading", name))
				frac := -1.0
				if snap.Total > 0 {
					frac = math.Min(1, math.Max(0, float64(snap.Downloaded)/float64(snap.Total)))
				}
				ui.Progress(c.Key("upd-dl"), frac).FillWidth().Margin(4, 0)
				if snap.Total > 0 && frac >= 0 {
					pct := int(math.Round(frac * 100))
					ui.Text(c, i18n.T("gotta.update.progress", formatBytes(snap.Downloaded), formatBytes(snap.Total), pct)).
						FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted)
				} else if snap.Downloaded > 0 {
					ui.Text(c, formatBytes(snap.Downloaded)).
						FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted)
				}

			case updater.StatusVerifying:
				ui.Text(c, i18n.T("gotta.update.verifying"))
				ui.Progress(c.Key("upd-verify"), -1).FillWidth().Margin(4, 0)

			case updater.StatusApplying:
				ui.Text(c, i18n.T("gotta.update.applying"))
				ui.Progress(c.Key("upd-apply"), 1).FillWidth().Margin(4, 0)

			case updater.StatusError:
				ui.Text(c, i18n.T("gotta.update.failed")).TextColor(t.Danger).Bold()
				if snap.Err != "" {
					ui.Text(c, snap.Err).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted).Selectable()
				}
			}

			ui.Row(c).Gap(8).FillWidth().AlignItems(ui.Center).Children(func() {
				if snap.Status == updater.StatusAvailable {
					if ui.Button(c.Key("upd-skip"), i18n.T("gotta.update.skip")).Clicked() {
						updater.Default().SkipAvailable()
						w.updateModalOpen = false
					}
				}
				if snap.Release != nil && snap.Release.HTMLURL != "" {
					if ui.Button(c.Key("upd-gh"), i18n.T("gotta.update.open_github")).Clicked() {
						w.openExternalURL(snap.Release.HTMLURL)
					}
				}
				ui.Spacer(c)
				switch snap.Status {
				case updater.StatusAvailable:
					if ui.Button(c.Key("upd-later"), i18n.T("gotta.update.later")).Clicked() {
						w.updateModalOpen = false
					}
					if ui.PrimaryButton(c.Key("upd-install"), i18n.T("gotta.update.install_now")).AutoFocus().Clicked() {
						updater.Default().DownloadAndApply()
					}
				case updater.StatusChecking, updater.StatusDownloading, updater.StatusVerifying:
					if ui.Button(c.Key("upd-cancel"), i18n.T("common.cancel")).Clicked() {
						updater.Default().Cancel()
					}
				case updater.StatusError:
					if ui.Button(c.Key("upd-close-err"), i18n.T("gotta.update.close")).Clicked() {
						updater.Default().ResetError()
						w.updateModalOpen = false
					}
					if ui.PrimaryButton(c.Key("upd-retry"), i18n.T("gotta.update.retry")).AutoFocus().Clicked() {
						if snap.Release != nil {
							updater.Default().DownloadAndApply()
						} else {
							updater.Default().Check(true)
						}
					}
				case updater.StatusUpToDate, updater.StatusIdle:
					if ui.Button(c.Key("upd-close"), i18n.T("gotta.update.close")).Clicked() {
						w.updateModalOpen = false
					}
					if ui.PrimaryButton(c.Key("upd-recheck"), i18n.T("gotta.update.check")).AutoFocus().Clicked() {
						updater.Default().Check(true)
					}
				}
			})
		})
	})
}

func (w *Workspace) openExternalURL(rawURL string) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" || !ui.SafeToOpen(rawURL) {
		return
	}
	if w != nil && w.onOpenURL != nil {
		w.onOpenURL(rawURL)
		return
	}
	w.workMu.Lock()
	svc := w.svc
	w.workMu.Unlock()
	svc.OpenURL(rawURL)
}

func updateModeLabel(m updater.InstallMode) string {
	switch m {
	case updater.ModeInstallerStandalone:
		return i18n.T("gotta.update.mode_standalone")
	default:
		return i18n.T("gotta.update.mode_portable")
	}
}

func formatBytes(n int64) string {
	const (
		kb = 1024
		mb = 1024 * kb
	)
	switch {
	case n >= mb:
		return fmt.Sprintf("%.1f MB", float64(n)/float64(mb))
	case n >= kb:
		return fmt.Sprintf("%.1f KB", float64(n)/float64(kb))
	default:
		return fmt.Sprintf("%d B", n)
	}
}
