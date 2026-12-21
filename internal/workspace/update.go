package workspace

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/config"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/settings"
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
	case updater.StatusAvailable, updater.StatusDownloading, updater.StatusVerifying, updater.StatusReady, updater.StatusApplying:
		return true
	}
	return false
}

// setUpdateChannel persists the chosen update channel and immediately refreshes
// the updater state (and triggers a fresh check when recheck is true).
func setUpdateChannel(ch updater.Channel, recheck bool) {
	val := string(updater.ChannelStable)
	if ch == updater.ChannelBeta {
		val = string(updater.ChannelBeta)
	}
	settings.Current().Set(func(v *settings.Values) {
		v.UpdateChannel = val
	})
	upd := updater.Default()
	upd.NotifyConfigChanged()
	if recheck {
		upd.Check(true)
	}
}

// updateBadge paints a compact pill left of the app menu button whenever a
// newer version is ready or actively updating.
func (w *Workspace) updateBadge(c *ui.Context, th *theme.Theme) {
	snap := updater.Default().Snapshot()
	if !w.updateBadgeShown(snap) {
		return
	}
	t := c.Theme()
	fg := t.Accent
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
	case updater.StatusReady:
		fg = theme.StatusDone(t)
		if snap.Release != nil {
			label = "↻ v" + snap.Release.Version
			tip = i18n.T("gotta.update.ready_badge_tip", snap.Release.Version)
		}
	case updater.StatusApplying:
		label = "↻ …"
		tip = i18n.T("gotta.update.applying")
	}
	if label == "" {
		return
	}
	pill := ui.Row(c.Key("update-badge")).Height(22).Shrink(0).AlignSelf(ui.Center).
		AlignItems(ui.Center).Padding(0, 8).Margin(0, 6, 0, 0).Radius(11).
		Background(fg.Alpha(0.16)).Border(1, fg.Alpha(0.45))
	if pill.Hovered() {
		pill = pill.Background(fg.Alpha(0.28))
	}
	pill.Children(func() {
		ui.Text(c, label).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(fg).SingleLine()
	}).Cursor(ui.CursorPointer).Tooltip(tip).HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind == ui.InputPointerDown {
			w.OpenUpdateDialog()
			return true
		}
		return false
	})
}

func updateBetaPill(c *ui.Context, key string) {
	t := c.Theme()
	fg := theme.StatusBlocked(t)
	ui.Row(c.Key(key)).Height(18).Shrink(0).AlignItems(ui.Center).Padding(0, 6).Radius(9).
		Background(fg.Alpha(0.14)).Border(1, fg.Alpha(0.42)).Children(func() {
		ui.Text(c, i18n.T("gotta.update.beta_tag")).
			FontSize(fonts.Scale(fonts.SizeCaption) - 1).Bold().TextColor(fg).SingleLine()
	})
}

func updateChannelSegment(c *ui.Context, keyPrefix string, active updater.Channel, onSelect func(updater.Channel)) {
	t := c.Theme()
	ui.Row(c.Key(keyPrefix+"-wrap")).Height(24).Shrink(0).AlignItems(ui.Center).
		Padding(2, 2).Radius(7).Background(t.Background).Border(1, t.Border).Gap(2).Children(func() {
		opts := []struct {
			ch    updater.Channel
			label string
			key   string
		}{
			{updater.ChannelStable, i18n.T("gotta.update.channel_stable"), keyPrefix + "-stable"},
			{updater.ChannelBeta, i18n.T("gotta.update.channel_beta"), keyPrefix + "-beta"},
		}
		for _, opt := range opts {
			sel := active == opt.ch
			bg := ui.Color{}
			fg := t.TextMuted
			if sel {
				bg = t.Accent.Alpha(0.18)
				fg = t.Accent
				if opt.ch == updater.ChannelBeta {
					amber := theme.StatusBlocked(t)
					bg = amber.Alpha(0.18)
					fg = amber
				}
			}
			btn := ui.Row(c.Key(opt.key)).Height(20).Padding(0, 9).Radius(5).AlignItems(ui.Center).Background(bg)
			if !sel && btn.Hovered() {
				btn = btn.Background(t.Border.Alpha(0.45))
				fg = t.Text
			}
			ch := opt.ch
			btn.Children(func() {
				txt := ui.Text(c, opt.label).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(fg).SingleLine()
				if sel {
					txt.Bold()
				}
			}).Cursor(ui.CursorPointer).OnClick(func() {
				if onSelect != nil {
					onSelect(ch)
				}
			})
		}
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
	activeCh := snap.Channel
	if activeCh == "" {
		activeCh = updater.EffectiveChannel(settings.Current().Values().UpdateChannel, curVer)
	}
	ui.Modal(c, &w.updateModalOpen, func() {
		t := c.Theme()
		ui.Column(c).Width(540).Gap(12).FontSize(fonts.Scale(dialogTextSize)).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(c, i18n.T("gotta.update.title")).FontSize(fonts.Scale(dialogTitleSize)).Bold()
				if updater.IsPrerelease(curVer) {
					updateBetaPill(c, "upd-cur-beta")
				}
				ui.Spacer(c)
				ui.Text(c, "v"+curVer+" · "+updateModeLabel(snap.Mode)).
					FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted).SingleLine()
			})

			ui.Column(c).FillWidth().Gap(3).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Text(c, i18n.T("gotta.update.channel")).
						FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted).Shrink(0).SingleLine()
					updateChannelSegment(c, "upd-ch", activeCh, func(ch updater.Channel) {
						if ch != activeCh {
							setUpdateChannel(ch, true)
						}
					})
					ui.Spacer(c)
				})
				if activeCh == updater.ChannelBeta {
					ui.Text(c, i18n.T("gotta.update.channel_beta_hint")).
						FontSize(fonts.Scale(fonts.SizeCaption)-1).TextColor(t.TextMuted).Wrap()
				}
			})

			w.renderUpdateStatusAndActions(c, snap, curVer, activeCh, true)
		})
	})
}

func (w *Workspace) renderUpdateStatusAndActions(c *ui.Context, snap updater.Snapshot, curVer string, activeCh updater.Channel, inModal bool) {
	t := c.Theme()
	kp := "upd-about-"
	if inModal {
		kp = "upd-modal-"
	}
	ui.Column(c.Key(kp+"body")).FillWidth().Gap(10).Children(func() {
		switch snap.Status {
		case updater.StatusChecking:
			ui.Text(c, i18n.T("gotta.update.checking")).TextColor(t.TextMuted)
			ui.Progress(c.Key(kp+"check"), -1).FillWidth().Margin(4, 0)

		case updater.StatusUpToDate, updater.StatusIdle:
			ui.Text(c, i18n.T("gotta.update.up_to_date", curVer))
			if updater.IsPrerelease(curVer) && activeCh == updater.ChannelStable {
				ui.Text(c, i18n.T("gotta.update.running_beta_on_stable", curVer)).
					FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(theme.StatusBlocked(t)).Wrap()
			}
			if !snap.LastCheck.IsZero() {
				ui.Text(c, i18n.T("gotta.update.last_checked", snap.LastCheck.Local().Format("2006-01-02 15:04:05"))).
					FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted)
			}

		case updater.StatusAvailable:
			if snap.Release != nil {
				rel := snap.Release
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Text(c, i18n.T("gotta.update.available_title", rel.Version)).Bold()
					if rel.Prerelease || updater.IsPrerelease(rel.Version) {
						updateBetaPill(c, kp+"rel-beta")
					}
					if rel.Asset.Size > 0 {
						ui.Spacer(c)
						ui.Text(c, formatBytes(rel.Asset.Size)).
							FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted).SingleLine()
					}
				})
				ui.Text(c, i18n.T("gotta.update.available_sub", curVer, updateModeLabel(snap.Mode))).
					FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted)
				ui.Text(c, i18n.T("gotta.update.notes")).
					FontSize(fonts.Scale(fonts.SizeItem)).Bold().Padding(4, 0, 0, 0)
				notes := rel.Notes
				if notes == "" {
					notes = i18n.T("gotta.update.no_notes")
				}
				notesBg := t.Background
				if !inModal {
					notesBg = t.Surface
				}
				ui.Scroll(c.Key(kp+"notes")).MaxHeight(220).FillWidth().
					Background(notesBg).Border(1, t.Border).Radius(6).Padding(8, 10).Children(func() {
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
			ui.Progress(c.Key(kp+"dl"), frac).FillWidth().Margin(4, 0)
			if snap.Total > 0 && frac >= 0 {
				pct := int(math.Round(frac * 100))
				var msg string
				if snap.SpeedBytesPerSec > 0 && snap.Total > snap.Downloaded {
					rem := float64(snap.Total-snap.Downloaded) / float64(snap.SpeedBytesPerSec)
					msg = i18n.T("gotta.update.progress_speed",
						formatBytes(snap.Downloaded), formatBytes(snap.Total), pct,
						formatBytes(snap.SpeedBytesPerSec), formatETA(rem))
				} else {
					msg = i18n.T("gotta.update.progress", formatBytes(snap.Downloaded), formatBytes(snap.Total), pct)
				}
				ui.Text(c, msg).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted)
			} else if snap.Downloaded > 0 {
				ui.Text(c, formatBytes(snap.Downloaded)).
					FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted)
			}

		case updater.StatusVerifying:
			ui.Text(c, i18n.T("gotta.update.verifying"))
			ui.Progress(c.Key(kp+"verify"), -1).FillWidth().Margin(4, 0)

		case updater.StatusReady:
			ver := ""
			isPre := false
			if snap.Release != nil {
				ver = snap.Release.Version
				isPre = snap.Release.Prerelease || updater.IsPrerelease(ver)
			}
			doneCol := theme.StatusDone(t)
			ui.Column(c.Key(kp+"ready-box")).FillWidth().Gap(6).Padding(12, 14).Radius(8).
				Background(doneCol.Alpha(0.10)).Border(1, doneCol.Alpha(0.35)).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Text(c, i18n.T("gotta.update.ready_title", ver)).Bold().TextColor(doneCol)
					if isPre {
						updateBetaPill(c, kp+"ready-beta")
					}
				})
				ui.Text(c, i18n.T("gotta.update.ready_body")).
					FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted).Wrap()
			})

		case updater.StatusApplying:
			ui.Text(c, i18n.T("gotta.update.applying"))
			ui.Progress(c.Key(kp+"apply"), 1).FillWidth().Margin(4, 0)

		case updater.StatusError:
			ui.Text(c, i18n.T("gotta.update.failed")).TextColor(t.Danger).Bold()
			if snap.Err != "" {
				ui.Text(c, snap.Err).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted).Selectable()
			}
		}

		ui.Row(c).Gap(8).FillWidth().AlignItems(ui.Center).Wrap().Children(func() {
			if snap.Status == updater.StatusAvailable {
				if ui.Button(c.Key(kp+"skip"), i18n.T("gotta.update.skip")).Clicked() {
					updater.Default().SkipAvailable()
					if inModal {
						w.updateModalOpen = false
					}
				}
			}
			if snap.Release != nil && snap.Release.HTMLURL != "" {
				if ui.Button(c.Key(kp+"gh"), i18n.T("gotta.update.open_github")).Clicked() {
					w.openExternalURL(snap.Release.HTMLURL)
				}
			}
			ui.Spacer(c)
			switch snap.Status {
			case updater.StatusAvailable:
				if inModal && ui.Button(c.Key(kp+"later"), i18n.T("gotta.update.later")).Clicked() {
					w.updateModalOpen = false
				}
				if ui.Button(c.Key(kp+"dl-only"), i18n.T("gotta.update.download_only")).Clicked() {
					updater.Default().Download()
				}
				btn := ui.PrimaryButton(c.Key(kp+"install"), i18n.T("gotta.update.install_now"))
				if inModal {
					btn = btn.AutoFocus()
				}
				if btn.Clicked() {
					updater.Default().DownloadAndApply()
				}
			case updater.StatusDownloading, updater.StatusVerifying:
				if ui.Button(c.Key(kp+"bg"), i18n.T("gotta.update.download_bg")).Clicked() {
					updater.Default().DownloadInBackground()
					if inModal {
						w.updateModalOpen = false
					}
				}
				if ui.Button(c.Key(kp+"cancel"), i18n.T("common.cancel")).Clicked() {
					updater.Default().Cancel()
				}
			case updater.StatusReady:
				if inModal && ui.Button(c.Key(kp+"ready-later"), i18n.T("gotta.update.later")).Clicked() {
					w.updateModalOpen = false
				}
				btn := ui.PrimaryButton(c.Key(kp+"restart"), i18n.T("gotta.update.restart_now"))
				if inModal {
					btn = btn.AutoFocus()
				}
				if btn.Clicked() {
					updater.Default().ApplyReady()
				}
			case updater.StatusChecking:
				if ui.Button(c.Key(kp+"cancel"), i18n.T("common.cancel")).Clicked() {
					updater.Default().Cancel()
				}
			case updater.StatusError:
				if inModal && ui.Button(c.Key(kp+"close-err"), i18n.T("gotta.update.close")).Clicked() {
					updater.Default().ResetError()
					w.updateModalOpen = false
				}
				btn := ui.PrimaryButton(c.Key(kp+"retry"), i18n.T("gotta.update.retry"))
				if inModal {
					btn = btn.AutoFocus()
				}
				if btn.Clicked() {
					if snap.Release != nil {
						updater.Default().DownloadAndApply()
					} else {
						updater.Default().Check(true)
					}
				}
			case updater.StatusUpToDate, updater.StatusIdle:
				if inModal && ui.Button(c.Key(kp+"close"), i18n.T("gotta.update.close")).Clicked() {
					w.updateModalOpen = false
				}
				btn := ui.PrimaryButton(c.Key(kp+"recheck"), i18n.T("gotta.update.check"))
				if inModal {
					btn = btn.AutoFocus()
				}
				if btn.Clicked() {
					updater.Default().Check(true)
				}
			}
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

func formatETA(seconds float64) string {
	if seconds < 1 {
		return "1s"
	}
	d := time.Duration(math.Round(seconds)) * time.Second
	if d >= time.Minute {
		m := int(d / time.Minute)
		s := int((d % time.Minute) / time.Second)
		return fmt.Sprintf("%dm%02ds", m, s)
	}
	return fmt.Sprintf("%ds", int(d/time.Second))
}
