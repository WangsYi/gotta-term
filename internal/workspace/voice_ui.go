package workspace

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/config"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/settings"
	"gotta/internal/termview"
	"gotta/internal/theme"
	"gotta/internal/voice"
)

type voiceController struct {
	w *Workspace

	state      string // "idle" | "recording" | "transcribing" | "preview" | "error"
	source     string // "mic" | "remote"
	targetPane *AgentSessionPane
	startedAt  time.Time
	levels     []float32
	partial    string
	preview    string
	errMsg     string

	mic            *voice.SystemMic
	remote         *voice.RC003Listener
	remoteOpening  bool
	remoteProbing  bool
	rc003          voice.RemoteStatus
	rc003Probed    bool
	watchStarted   bool
	watchStop      chan struct{}
	watchStopOnce  sync.Once
	dlBusy         atomic.Bool
	dlStage        string
	dlPct          int
	dlErr          string
	bufs           map[string]*string
	lastActiveView bool
}

func (w *Workspace) ensureVoice() *voiceController {
	if w.voice == nil {
		w.voice = &voiceController{
			w:     w,
			state: "idle",
			mic:   voice.NewSystemMic(),
			bufs:  map[string]*string{},
		}
	}
	return w.voice
}

func defaultVoiceLocalDir() string {
	dir, err := config.Dir()
	if err != nil || dir == "" {
		return ""
	}
	return filepath.Join(dir, "voice")
}

func currentVoiceConfig(v settings.Values) voice.Config {
	localDir := strings.TrimSpace(v.VoiceLocalDir)
	if localDir == "" {
		localDir = defaultVoiceLocalDir()
	}
	return voice.Config{
		Enabled:            v.VoiceEnabled,
		Source:             voice.NormalizeSource(v.VoiceSource),
		Provider:           voice.NormalizeProvider(v.VoiceProvider),
		ReleaseAction:      voice.NormalizeReleaseAction(v.VoiceReleaseAction),
		ConfirmKey:         v.VoiceConfirmKey,
		Language:           v.VoiceLanguage,
		Hotwords:           v.VoiceHotwords,
		DoubaoAppID:        v.VoiceDoubaoAppID,
		DoubaoAccessKey:    v.VoiceDoubaoAccessKey,
		DoubaoResourceID:   v.VoiceDoubaoResourceID,
		DoubaoEndpoint:     v.VoiceDoubaoEndpoint,
		SiliconFlowAPIKey:  v.VoiceSiliconFlowAPIKey,
		SiliconFlowBaseURL: v.VoiceSiliconFlowBaseURL,
		SiliconFlowModel:   v.VoiceSiliconFlowModel,
		OpenAIAPIKey:       v.VoiceOpenAIAPIKey,
		OpenAIBaseURL:      v.VoiceOpenAIBaseURL,
		OpenAIModel:        v.VoiceOpenAIModel,
		LocalDir:           localDir,
		LocalThreads:       v.VoiceLocalThreads,
		LocalUseITN:        v.VoiceLocalUseITN,
		PolishEnabled:      v.VoicePolishEnabled,
		PolishBaseURL:      v.VoicePolishBaseURL,
		PolishAPIKey:       v.VoicePolishAPIKey,
		PolishModel:        v.VoicePolishModel,
		RemoteBridgeCmd:    v.VoiceRemoteBridgeCmd,
	}
}

func (vc *voiceController) buf(key, cur string) *string {
	if vc.bufs == nil {
		vc.bufs = map[string]*string{}
	}
	if ptr, ok := vc.bufs[key]; ok {
		return ptr
	}
	s := cur
	vc.bufs[key] = &s
	return &s
}

func (vc *voiceController) ToggleMic(p *AgentSessionPane) {
	switch vc.state {
	case "recording":
		vc.StopAndTranscribe()
	case "transcribing":
		return
	default:
		vc.StartMic(p)
	}
}

func (vc *voiceController) StartMic(p *AgentSessionPane) {
	cfg := currentVoiceConfig(settings.Current().Values())
	if cfg.Provider == voice.ProviderSystem || !voice.IsProviderConfigured(cfg) {
		if p != nil {
			p.wantFocus = true
			if p.W != nil {
				p.W.changed()
			}
		}
		if err := voice.TriggerSystemDictation(); err != nil {
			vc.state = "error"
			vc.errMsg = err.Error()
			vc.w.changed()
			return
		}
		if cfg.Provider != voice.ProviderSystem && vc.w != nil {
			vc.w.say(i18n.T("gotta.voice.fallback_notice"))
		}
		return
	}
	if vc.mic == nil {
		vc.mic = voice.NewSystemMic()
	}
	vc.targetPane = p
	vc.source = voice.SourceMic
	vc.errMsg = ""
	vc.partial = ""
	vc.preview = ""
	vc.levels = vc.levels[:0]
	vc.startedAt = time.Now()

	err := vc.mic.Start(func(samples []int16) {
		rms := voice.CalcRMS(samples)
		vc.w.post(func() {
			if vc.state != "recording" {
				return
			}
			vc.levels = append(vc.levels, rms)
			if len(vc.levels) > 16 {
				vc.levels = vc.levels[len(vc.levels)-16:]
			}
		})
	})
	if err != nil {
		vc.state = "error"
		vc.errMsg = err.Error()
		vc.w.changed()
		return
	}
	vc.state = "recording"
	vc.w.changed()
}

func (vc *voiceController) transcribeClipAsync(clip voice.AudioClip, target *AgentSessionPane) {
	cfg := currentVoiceConfig(settings.Current().Values())
	hints := strings.TrimSpace(cfg.Hotwords)
	if target != nil && target.CWD() != "" {
		base := filepath.Base(target.CWD())
		if hints != "" {
			hints += ", " + base
		} else {
			hints = base
		}
	}
	go func() {
		if len(clip.PCM) == 0 {
			vc.w.post(func() {
				vc.state = "idle"
				vc.w.say(i18n.T("gotta.voice.empty_result"))
			})
			return
		}
		clip.PCM = voice.NormalizeQuietPCM(clip.PCM)
		if cfg.Provider == voice.ProviderSystem {
			vc.w.post(func() {
				vc.state = "error"
				vc.errMsg = i18n.T("gotta.voice.remote_needs_asr")
				vc.w.say(vc.errMsg)
			})
			return
		}
		tr, err := voice.NewTranscriber(cfg)
		if err != nil {
			vc.w.post(func() {
				vc.state = "error"
				vc.errMsg = err.Error()
				vc.w.say(vc.errMsg)
			})
			return
		}
		raw, err := tr.Transcribe(context.Background(), clip, hints, func(part string) {
			vc.w.post(func() { vc.partial = part })
		})
		if err != nil {
			vc.w.post(func() {
				vc.state = "error"
				vc.errMsg = err.Error()
				vc.w.say(vc.errMsg)
			})
			return
		}
		final := strings.TrimSpace(raw)
		if cfg.PolishEnabled && final != "" {
			if cleaned, perr := voice.Polish(context.Background(), cfg, final, hints); perr == nil && strings.TrimSpace(cleaned) != "" {
				final = strings.TrimSpace(cleaned)
			}
		}
		vc.w.post(func() {
			if final == "" {
				vc.state = "idle"
				vc.w.say(i18n.T("gotta.voice.empty_result"))
				return
			}
			// If no agent pane was targeted (e.g. active tab is a plain terminal),
			// deliver directly into the focused terminal pane or status bar.
			if vc.targetPane == nil {
				vc.state = "idle"
				vc.preview = ""
				vc.partial = ""
				if t := vc.w.ActiveTab(); t != nil && t.Focused != nil {
					if tp, ok := t.Focused.Leaf.(*termview.Pane); ok && tp.Sess != nil {
						if it := tp.Sess.InitTerm(); it != nil {
							payload := final
							if cfg.ReleaseAction == voice.ActionSend {
								payload += "\r"
							}
							it.Paste(payload)
							vc.w.say("🎙 " + final)
							return
						}
					}
				}
				vc.w.say("🎙 " + final)
				return
			}
			vc.preview = final
			vc.partial = ""
			if cfg.ReleaseAction == voice.ActionSend {
				vc.ApplyPreview(true)
			} else {
				vc.state = "preview"
				vc.targetPane.wantFocus = true
			}
		})
	}()
}

func (vc *voiceController) StopAndTranscribe() {
	if vc.state != "recording" {
		return
	}
	if vc.source == voice.SourceRemote {
		if vc.remote != nil {
			rem := vc.remote
			go rem.StopRecording()
		}
		return
	}
	vc.state = "transcribing"
	target := vc.targetPane
	vc.w.changed()
	go func() {
		pcm, err := vc.mic.Stop()
		if err != nil {
			vc.w.post(func() {
				vc.state = "error"
				vc.errMsg = err.Error()
			})
			return
		}
		vc.transcribeClipAsync(voice.AudioClip{PCM: pcm, SampleRate: voice.DefaultSampleRate}, target)
	}()
}

func (vc *voiceController) Cancel() {
	if vc.state == "recording" {
		if vc.source == voice.SourceRemote && vc.remote != nil {
			rem := vc.remote
			go rem.CancelRecording()
		} else if vc.mic != nil {
			go func() { _, _ = vc.mic.Stop() }()
		}
	}
	vc.state = "idle"
	vc.partial = ""
	vc.preview = ""
	vc.errMsg = ""
	vc.levels = vc.levels[:0]
	vc.w.changed()
}

func (vc *voiceController) ApplyPreview(sendNow bool) {
	txt := strings.TrimSpace(vc.preview)
	p := vc.targetPane
	vc.state = "idle"
	vc.preview = ""
	vc.partial = ""
	vc.errMsg = ""
	if p != nil && txt != "" {
		if strings.TrimSpace(p.Prompt) == "" {
			p.Prompt = txt
		} else {
			p.Prompt = strings.TrimRight(p.Prompt, " ") + " " + txt
		}
		p.wantFocus = true
		p.wantCaretEnd = true
		if sendNow {
			p.submitPrompt()
		}
	}
	vc.w.changed()
}

// HandleRemoteConfirm is triggered by the Xiaomi Remote 2 Pro OK/Confirm button.
// When enabled in Settings, it submits the active voice preview or focused composer draft.
func (vc *voiceController) HandleRemoteConfirm() bool {
	if !settings.Current().Values().VoiceConfirmKey {
		return false
	}
	if vc.state == "preview" && strings.TrimSpace(vc.preview) != "" {
		vc.ApplyPreview(true)
		return true
	}
	if vc.targetPane != nil && strings.TrimSpace(vc.targetPane.Prompt) != "" {
		vc.targetPane.submitPrompt()
		vc.w.changed()
		return true
	}
	return false
}

// voiceTargetAgentPane returns the focused AgentSessionPane, or if focus is on
// a sibling split (e.g. editor/terminal) in the active tab, the first agent pane
// in that tab.
func (w *Workspace) voiceTargetAgentPane() *AgentSessionPane {
	if ap := w.focusedAgentPane(); ap != nil {
		return ap
	}
	t := w.ActiveTab()
	if t == nil {
		return nil
	}
	for _, n := range t.Leaves() {
		if ap, ok := n.Leaf.(*AgentSessionPane); ok {
			return ap
		}
	}
	return nil
}

// StartVoiceRemote probes and connects a paired Xiaomi RC003 BLE voice remote
// automatically on application startup (and periodically retries if the remote
// wakes from sleep later). Safe to call multiple times.
func (w *Workspace) StartVoiceRemote() {
	if w == nil {
		return
	}
	vc := w.ensureVoice()
	if !vc.watchStarted {
		vc.watchStarted = true
		vc.watchStop = make(chan struct{})
		stopCh := vc.watchStop
		go func() {
			ticker := time.NewTicker(6 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-stopCh:
					return
				case <-ticker.C:
					w.post(func() {
						v := settings.Current().Values()
						src := voice.NormalizeSource(v.VoiceSource)
						want := v.VoiceEnabled && (src == voice.SourceRemote || src == voice.SourceBoth)
						if want && vc.remote == nil && !vc.remoteOpening && !vc.remoteProbing {
							vc.ProbeRemote()
						}
					})
				}
			}
		}()
	}
	v := settings.Current().Values()
	src := voice.NormalizeSource(v.VoiceSource)
	if v.VoiceEnabled && (src == voice.SourceRemote || src == voice.SourceBoth) {
		vc.ProbeRemote()
	}
}

func (vc *voiceController) ProbeRemote() {
	if vc.remoteProbing {
		return
	}
	vc.remoteProbing = true
	go func() {
		st := voice.ProbeRC003()
		vc.w.post(func() {
			vc.remoteProbing = false
			vc.rc003 = st
			vc.rc003Probed = true
			vc.syncRemoteListener()
		})
	}()
}

func (vc *voiceController) syncRemoteListener() {
	v := settings.Current().Values()
	src := voice.NormalizeSource(v.VoiceSource)
	want := v.VoiceEnabled && (src == voice.SourceRemote || src == voice.SourceBoth) && vc.rc003.ATVVPath != ""
	if !want {
		if vc.remote != nil {
			old := vc.remote
			vc.remote = nil
			go func() { _ = old.Close() }()
		}
		return
	}
	if vc.remote != nil && vc.remote.Path() == vc.rc003.ATVVPath {
		return
	}
	if vc.remoteOpening {
		return
	}
	if vc.remote != nil {
		old := vc.remote
		vc.remote = nil
		go func() { _ = old.Close() }()
	}
	devPath := vc.rc003.ATVVPath
	vc.remoteOpening = true
	go func() {
		l, err := voice.OpenRC003ATVV(devPath, voice.ATVVCallbacks{
			OnVoiceStart: func() {
				vc.w.post(func() {
					vc.targetPane = vc.w.voiceTargetAgentPane()
					vc.source = voice.SourceRemote
					vc.errMsg = ""
					vc.partial = ""
					vc.preview = ""
					vc.levels = vc.levels[:0]
					vc.startedAt = time.Now()
					vc.state = "recording"
					if vc.targetPane == nil {
						vc.w.say("🎙 RC003 " + i18n.T("gotta.voice.recording"))
					}
				})
			},
			OnPCM: func(_ []int16, rms float32) {
				vc.w.post(func() {
					if vc.state != "recording" || vc.source != voice.SourceRemote {
						return
					}
					vc.levels = append(vc.levels, rms)
					if len(vc.levels) > 16 {
						vc.levels = vc.levels[len(vc.levels)-16:]
					}
				})
			},
			OnVoiceStop: func(clip voice.AudioClip) {
				vc.w.post(func() {
					if vc.source != voice.SourceRemote {
						return
					}
					vc.state = "transcribing"
					if vc.targetPane == nil {
						vc.w.say("🎙 RC003 " + i18n.T("gotta.voice.transcribing"))
					}
					vc.transcribeClipAsync(clip, vc.targetPane)
				})
			},
			OnError: func(err error) {
				vc.w.post(func() {
					vc.state = "error"
					vc.errMsg = err.Error()
					vc.w.say("RC003: " + err.Error())
				})
			},
		})
		vc.w.post(func() {
			vc.remoteOpening = false
			if err != nil {
				vc.rc003.Detail = "ATVV 连接失败: " + err.Error()
				return
			}
			// Guard against source/settings changing while opening.
			vNow := settings.Current().Values()
			sNow := voice.NormalizeSource(vNow.VoiceSource)
			if !vNow.VoiceEnabled || (sNow != voice.SourceRemote && sNow != voice.SourceBoth) {
				go func() { _ = l.Close() }()
				return
			}
			vc.remote = l
		})
	}()
}

func (vc *voiceController) Close() {
	if vc == nil {
		return
	}
	if vc.watchStop != nil {
		vc.watchStopOnce.Do(func() { close(vc.watchStop) })
	}
	if vc.remote != nil {
		old := vc.remote
		vc.remote = nil
		_ = old.Close()
	}
}

func (vc *voiceController) startDownload(initialStage string, fn func(context.Context, string, string, func(string, int64, int64)) error) {
	if !vc.dlBusy.CompareAndSwap(false, true) {
		return
	}
	vc.dlErr = ""
	vc.dlStage = initialStage
	vc.dlPct = 0
	vc.w.changed()
	v := settings.Current().Values()
	dir := strings.TrimSpace(v.VoiceLocalDir)
	if dir == "" {
		dir = defaultVoiceLocalDir()
	}
	mirror := v.UpdateMirror
	go func() {
		var lastStage string
		lastPct := -1
		var lastPost time.Time
		err := fn(context.Background(), dir, mirror, func(stage string, done, total int64) {
			pct := 0
			if total > 0 {
				pct = int(done * 100 / total)
			}
			now := time.Now()
			if stage == lastStage && pct == lastPct && now.Sub(lastPost) < 150*time.Millisecond {
				return
			}
			lastStage = stage
			lastPct = pct
			lastPost = now
			vc.w.post(func() {
				vc.dlStage = stage
				vc.dlPct = pct
			})
		})
		vc.dlBusy.Store(false)
		vc.w.post(func() {
			if err != nil {
				vc.dlErr = err.Error()
			} else {
				vc.dlStage = ""
				vc.dlPct = 100
			}
		})
	}()
}

func (vc *voiceController) StartLocalDownload() {
	vc.startDownload("sherpa-onnx", voice.DownloadLocalRuntime)
}

func (vc *voiceController) StartNemotronDownload() {
	vc.startDownload("Nemotron 3.5 ASR INT8", voice.DownloadNemotronRuntime)
}

func (p *AgentSessionPane) renderVoiceComposerButton(c *ui.Context, u *ui.Theme) {
	if p.W == nil || !settings.Current().Values().VoiceEnabled {
		ui.Box(c).Size(0, 0)
		return
	}
	vc := p.W.ensureVoice()
	active := vc.targetPane == p && (vc.state == "recording" || vc.state == "transcribing")
	btn := ui.Row(c).Size(24, 24).Radius(theme.CurrentStyle().ControlRadius).
		Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
		Tooltip(i18n.T("gotta.voice.mic_tip"))
	icCol := u.TextMuted
	if vc.state == "recording" && vc.targetPane == p {
		btn = btn.Background(theme.StatusError(u).Alpha(0.18))
		icCol = theme.StatusError(u)
	} else if active {
		icCol = u.Accent
	} else if btn.Hovered() {
		btn = btn.Background(theme.PillHover(u))
		icCol = u.Text
	}
	btn.OnClick(func() { vc.ToggleMic(p) }).Children(func() {
		if vc.state == "transcribing" && vc.targetPane == p {
			ui.Spinner(c).Size(12, 12).TextColor(icCol)
		} else {
			ui.Icon(c, icons.Mic).Size(12, 12).TextColor(icCol)
		}
	})
}

func (p *AgentSessionPane) renderVoiceHUD(c *ui.Context, u *ui.Theme) {
	if p.W == nil || p.W.voice == nil {
		return
	}
	vc := p.W.voice
	if vc.state == "idle" || (vc.targetPane != nil && vc.targetPane != p) {
		return
	}
	st := theme.CurrentStyle()
	errCol := theme.StatusError(u)
	bg := theme.ComposerBg(u)
	bd := theme.CardBorder(u)
	switch vc.state {
	case "recording":
		bd = errCol.Alpha(0.55)
		bg = errCol.Alpha(0.06)
	case "error":
		bd = errCol.Alpha(0.55)
		bg = theme.RiskDestructiveBg(u)
	}
	hud := applyChatWidth(ui.Row(c).FillWidth(), chatMaxWidth()).Margin(0, 0, 6, 0).Padding(6, 10).Gap(8).
		Radius(st.ControlRadius).Background(bg).AlignItems(ui.Center)
	if st.ControlBorderW > 0 {
		hud = hud.Border(st.ControlBorderW, bd)
	}
	hud.Children(func() {
		srcTag := "Mic"
		if vc.source == voice.SourceRemote {
			srcTag = "RC003"
		}
		ui.Row(c).Padding(1, 6).Radius(st.BadgeRadius).Background(u.Text.Alpha(0.07)).Shrink(0).Children(func() {
			ui.Text(c, srcTag).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).TextColor(u.TextMuted).SingleLine()
		})
		switch vc.state {
		case "recording":
			ui.Box(c).Size(7, 7).Radius(4).Background(errCol).Shrink(0)
			// Live compact RMS waveform bars
			ui.Row(c).Gap(2).Height(16).AlignItems(ui.Center).Shrink(0).Children(func() {
				for i := 0; i < 10; i++ {
					lv := float32(0.15)
					idx := len(vc.levels) - 10 + i
					if idx >= 0 && idx < len(vc.levels) {
						lv = vc.levels[idx]*3.2 + 0.15
					}
					if lv > 1 {
						lv = 1
					}
					ui.Box(c).Width(2).Height(lv*14 + 2).Radius(1).Background(errCol)
				}
			})
			dur := time.Since(vc.startedAt)
			ui.Text(c, fmt.Sprintf("%s %.1fs", i18n.T("gotta.voice.recording"), dur.Seconds())).
				FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.Text).SingleLine().Grow(1).MinWidth(40)
			stopBtn := ui.Row(c).Height(22).Padding(0, 8).Radius(st.ControlRadius).Background(u.Accent).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
			stopBtn.OnClick(func() { vc.StopAndTranscribe() }).Children(func() {
				ui.Text(c, i18n.T("gotta.voice.send")).FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).TextColor(u.AccentText).SingleLine()
			})
		case "transcribing":
			ui.Spinner(c).Size(12, 12).TextColor(u.Accent)
			txt := i18n.T("gotta.voice.transcribing")
			if vc.partial != "" {
				txt = vc.partial
			}
			ui.Text(c, txt).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted).Grow(1).MinWidth(40).SingleLine().Ellipsis("…")
		case "preview":
			ui.Text(c, vc.preview).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.Text).Grow(1).MinWidth(40).SingleLine().Ellipsis("…")
			ins := ui.Row(c).Height(22).Padding(0, 8).Radius(st.ControlRadius).Background(theme.PillHover(u)).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
			ins.OnClick(func() { vc.ApplyPreview(false) }).Children(func() {
				ui.Text(c, i18n.T("gotta.voice.insert")).FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).TextColor(u.Text).SingleLine()
			})
			snd := ui.Row(c).Height(22).Padding(0, 8).Radius(st.ControlRadius).Background(u.Accent).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
			snd.OnClick(func() { vc.ApplyPreview(true) }).Children(func() {
				ui.Text(c, i18n.T("gotta.voice.send")).FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).TextColor(u.AccentText).SingleLine()
			})
		case "error":
			ui.Text(c, vc.errMsg).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(errCol).Grow(1).MinWidth(40).Wrap()
		}
		cb := ui.Row(c).Size(20, 20).Radius(st.BadgeRadius).Justify(ui.Center).AlignItems(ui.Center).
			Cursor(ui.CursorPointer).Shrink(0).Tooltip(i18n.T("gotta.voice.cancel"))
		if cb.Hovered() {
			cb = cb.Background(theme.PillHover(u))
		}
		cb.OnClick(func() { vc.Cancel() }).Children(func() {
			ui.Icon(c, icons.Close).Size(10, 10).TextColor(u.TextMuted)
		})
	})
}

func (s *SettingsPane) voiceWidgets(v settings.Values) []widget {
	var vc *voiceController
	if s.W != nil {
		vc = s.W.ensureVoice()
		if !vc.rc003Probed {
			vc.rc003Probed = true
			vc.ProbeRemote()
		}
	}
	return []widget{
		{
			terms:  "voice speech mic microphone remote rc003 xiaomi confirm send insert 语音 麦克风 小米 遥控器 确认键 发送 插入",
			header: i18n.T("gotta.voice.title"),
			render: func(c *ui.Context) {
				t := c.Theme()
				s.switchRow(c, t, i18n.T("gotta.voice.enable"), i18n.T("gotta.voice.enable_desc"), v.VoiceEnabled, false,
					func(vv *settings.Values, b bool) {
						vv.VoiceEnabled = b
						if vc != nil {
							vc.w.post(func() {
								if b && vc.rc003.ATVVPath == "" {
									vc.ProbeRemote()
								} else {
									vc.syncRemoteListener()
								}
							})
						}
					})
				rowDivider(c, t)
				settingRow(c, t, i18n.T("gotta.voice.source"), "", func() {
					ids := []string{voice.SourceMic, voice.SourceRemote, voice.SourceBoth}
					labels := []string{i18n.T("gotta.voice.src_mic"), i18n.T("gotta.voice.src_remote"), i18n.T("gotta.voice.src_both")}
					idx := 0
					for i, id := range ids {
						if id == voice.NormalizeSource(v.VoiceSource) {
							idx = i
						}
					}
					styledSegment(c, t, labels, idx, func(i int) {
						picked := ids[i]
						settings.Current().Set(func(vv *settings.Values) { vv.VoiceSource = picked })
						if vc != nil {
							if (picked == voice.SourceRemote || picked == voice.SourceBoth) && vc.rc003.ATVVPath == "" {
								vc.ProbeRemote()
							} else {
								vc.syncRemoteListener()
							}
						}
					})
				})
				rowDivider(c, t)
				settingRow(c, t, i18n.T("gotta.voice.action"), "", func() {
					ids := []string{voice.ActionInsert, voice.ActionSend}
					labels := []string{i18n.T("gotta.voice.action_insert"), i18n.T("gotta.voice.action_send")}
					idx := 0
					if voice.NormalizeReleaseAction(v.VoiceReleaseAction) == voice.ActionSend {
						idx = 1
					}
					styledSegment(c, t, labels, idx, func(i int) {
						picked := ids[i]
						settings.Current().Set(func(vv *settings.Values) { vv.VoiceReleaseAction = picked })
					})
				})
				rowDivider(c, t)
				s.switchRow(c, t, i18n.T("gotta.voice.confirm_key"), i18n.T("gotta.voice.confirm_key_desc"), v.VoiceConfirmKey, false,
					func(vv *settings.Values, b bool) { vv.VoiceConfirmKey = b })
				rowDivider(c, t)
				rcDet := "—"
				if vc != nil && vc.rc003.Detail != "" {
					rcDet = vc.rc003.Detail
					if vc.rc003.Name != "" {
						rcDet = vc.rc003.Name + " · " + rcDet
					}
				}
				pairTip := i18n.T("gotta.voice.pairing_guide")
				if rcDet != "" && rcDet != "—" {
					pairTip = rcDet + "\n\n" + pairTip
				}
				settingRow(c, t, i18n.T("gotta.voice.remote_status"), "", func() {
					ui.Text(c, rcDet).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(t.TextMuted).
						MaxWidth(260).SingleLine().Ellipsis("…").Tooltip(pairTip)
					btn := ui.Row(c).Height(26).Padding(0, 10).Radius(theme.CurrentStyle().ControlRadius).
						Background(theme.PillHover(t)).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
						Tooltip(pairTip)
					btn.OnClick(func() {
						if vc != nil {
							vc.ProbeRemote()
						}
					}).Children(func() {
						ui.Text(c, i18n.T("gotta.voice.remote_probe")).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).TextColor(t.Text).SingleLine()
					})
				})
			},
		},
		{
			terms:  "voice asr provider doubao siliconflow openai groq whisper local sherpa sensevoice nemotron 识别引擎 豆包 硅基流动 本地 离线",
			header: i18n.T("gotta.voice.provider"),
			render: func(c *ui.Context) {
				t := c.Theme()
				prov := voice.NormalizeProvider(v.VoiceProvider)
				settingRow(c, t, i18n.T("gotta.voice.provider"), "", func() {
					ids := []string{voice.ProviderSystem, voice.ProviderDoubao, voice.ProviderSiliconFlow, voice.ProviderOpenAI, voice.ProviderLocal, voice.ProviderNemotron}
					labels := []string{
						i18n.T("gotta.voice.prov_system"),
						i18n.T("gotta.voice.prov_doubao"),
						i18n.T("gotta.voice.prov_siliconflow"),
						i18n.T("gotta.voice.prov_openai"),
						i18n.T("gotta.voice.prov_local"),
						i18n.T("gotta.voice.prov_nemotron"),
					}
					idx := 0
					for i, id := range ids {
						if id == prov {
							idx = i
						}
					}
					styledSegment(c, t, labels, idx, func(i int) {
						picked := ids[i]
						settings.Current().Set(func(vv *settings.Values) { vv.VoiceProvider = picked })
					})
				})
				rowDivider(c, t)
				voiceInputRow := func(label, key, cur, ph string, masked bool, save func(*settings.Values, string)) {
					var ptr *string
					if vc != nil {
						ptr = vc.buf(key, cur)
					} else {
						tmp := cur
						ptr = &tmp
					}
					settingRow(c, t, label, "", func() {
						inp := ui.TextInput(c.Key("vcfg-"+key), ptr).Width(240).Height(28).
							Placeholder(ph).FontSize(fonts.Scale(fonts.SizeCaption)).
							Background(theme.InputBg(t)).Border(theme.CurrentStyle().ControlBorderW, theme.CardBorder(t)).
							Radius(theme.CurrentStyle().ControlRadius).
							OnChange(func() {
								val := *ptr
								settings.Current().Set(func(vv *settings.Values) { save(vv, val) })
							})
						if masked {
							inp.Password()
						}
					})
				}
				switch prov {
				case voice.ProviderSystem:
					settingRow(c, t, "Windows (Win+H)", "", func() {
						ui.Text(c, i18n.T("gotta.voice.system_hint")).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(t.TextMuted).
							MaxWidth(360).SingleLine().Ellipsis("…").Tooltip(i18n.T("gotta.voice.system_hint"))
					})
				case voice.ProviderDoubao:
					voiceInputRow("App ID", "db_app", v.VoiceDoubaoAppID, "Volcengine AppID", false, func(vv *settings.Values, s string) { vv.VoiceDoubaoAppID = s })
					rowDivider(c, t)
					voiceInputRow("Access Key", "db_key", v.VoiceDoubaoAccessKey, "Access Token", true, func(vv *settings.Values, s string) { vv.VoiceDoubaoAccessKey = s })
					rowDivider(c, t)
					voiceInputRow("Resource ID", "db_res", v.VoiceDoubaoResourceID, voice.DefaultDoubaoResourceID, false, func(vv *settings.Values, s string) { vv.VoiceDoubaoResourceID = s })
					rowDivider(c, t)
					voiceInputRow("Endpoint", "db_ep", v.VoiceDoubaoEndpoint, voice.DefaultDoubaoEndpoint, false, func(vv *settings.Values, s string) { vv.VoiceDoubaoEndpoint = s })
				case voice.ProviderSiliconFlow:
					voiceInputRow("API Key", "sf_key", v.VoiceSiliconFlowAPIKey, "sk-…", true, func(vv *settings.Values, s string) { vv.VoiceSiliconFlowAPIKey = s })
					rowDivider(c, t)
					voiceInputRow("Model", "sf_mdl", v.VoiceSiliconFlowModel, voice.DefaultSiliconFlowModel, false, func(vv *settings.Values, s string) { vv.VoiceSiliconFlowModel = s })
					rowDivider(c, t)
					voiceInputRow("Base URL", "sf_url", v.VoiceSiliconFlowBaseURL, voice.DefaultSiliconFlowBaseURL, false, func(vv *settings.Values, s string) { vv.VoiceSiliconFlowBaseURL = s })
				case voice.ProviderOpenAI:
					voiceInputRow("API Key", "oa_key", v.VoiceOpenAIAPIKey, "sk-… / gsk_…", true, func(vv *settings.Values, s string) { vv.VoiceOpenAIAPIKey = s })
					rowDivider(c, t)
					voiceInputRow("Model", "oa_mdl", v.VoiceOpenAIModel, voice.DefaultOpenAIModel, false, func(vv *settings.Values, s string) { vv.VoiceOpenAIModel = s })
					rowDivider(c, t)
					voiceInputRow("Base URL", "oa_url", v.VoiceOpenAIBaseURL, voice.DefaultOpenAIBaseURL, false, func(vv *settings.Values, s string) { vv.VoiceOpenAIBaseURL = s })
				case voice.ProviderLocal:
					dir := strings.TrimSpace(v.VoiceLocalDir)
					if dir == "" {
						dir = defaultVoiceLocalDir()
					}
					info := voice.LocalStatus(dir)
					desc := info.MissingHint
					downloading := vc != nil && vc.dlBusy.Load()
					if info.Installed {
						desc = i18n.T("gotta.voice.local_installed", fmt.Sprintf("%.0f", float64(info.TotalBytes)/(1024*1024)))
					} else if downloading {
						stage := vc.dlStage
						if stage == "" {
							stage = "sherpa-onnx"
						}
						desc = i18n.T("gotta.voice.local_downloading", fmt.Sprintf("%s %d%%", stage, vc.dlPct))
					} else if vc != nil && vc.dlErr != "" {
						desc = vc.dlErr
					}
					settingRow(c, t, i18n.T("gotta.voice.local_status"), "", func() {
						ui.Text(c, desc).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(t.TextMuted).
							MaxWidth(240).SingleLine().Ellipsis("…").Tooltip(desc)
						if !info.Installed {
							if downloading {
								ui.Row(c).Height(26).Padding(0, 10).Gap(6).Radius(theme.CurrentStyle().ControlRadius).
									Background(theme.PillHover(t)).AlignItems(ui.Center).Shrink(0).Children(func() {
									ui.Spinner(c).Size(12, 12).TextColor(t.Accent)
									ui.Text(c, i18n.T("gotta.voice.local_downloading_btn")).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).TextColor(t.TextMuted).SingleLine()
								})
							} else {
								btn := ui.Row(c).Height(26).Padding(0, 10).Radius(theme.CurrentStyle().ControlRadius).
									Background(t.Accent).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
								btn.OnClick(func() {
									if vc != nil {
										vc.StartLocalDownload()
									}
								}).Children(func() {
									ui.Text(c, i18n.T("gotta.voice.local_download")).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).TextColor(t.AccentText).SingleLine()
								})
							}
						}
					})
					rowDivider(c, t)
					s.switchRow(c, t, "ITN (Inverse Text Normalization)", "", v.VoiceLocalUseITN, false,
						func(vv *settings.Values, b bool) { vv.VoiceLocalUseITN = b })
				case voice.ProviderNemotron:
					dir := strings.TrimSpace(v.VoiceLocalDir)
					if dir == "" {
						dir = defaultVoiceLocalDir()
					}
					info := voice.NemotronStatus(dir)
					desc := info.MissingHint
					downloading := vc != nil && vc.dlBusy.Load()
					if info.Installed {
						desc = i18n.T("gotta.voice.local_installed", fmt.Sprintf("%.0f", float64(info.TotalBytes)/(1024*1024)))
					} else if downloading {
						stage := vc.dlStage
						if stage == "" {
							stage = "Nemotron 3.5 ASR INT8"
						}
						desc = i18n.T("gotta.voice.local_downloading", fmt.Sprintf("%s %d%%", stage, vc.dlPct))
					} else if vc != nil && vc.dlErr != "" {
						desc = vc.dlErr
					}
					dlLabel := i18n.T("gotta.voice.nemotron_download")
					if info.BinaryPath != "" {
						dlLabel = i18n.T("gotta.voice.nemotron_download_model")
					}
					settingRow(c, t, i18n.T("gotta.voice.nemotron_status"), "", func() {
						ui.Text(c, desc).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(t.TextMuted).
							MaxWidth(240).SingleLine().Ellipsis("…").Tooltip(desc)
						if !info.Installed {
							if downloading {
								ui.Row(c).Height(26).Padding(0, 10).Gap(6).Radius(theme.CurrentStyle().ControlRadius).
									Background(theme.PillHover(t)).AlignItems(ui.Center).Shrink(0).Children(func() {
									ui.Spinner(c).Size(12, 12).TextColor(t.Accent)
									ui.Text(c, i18n.T("gotta.voice.local_downloading_btn")).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).TextColor(t.TextMuted).SingleLine()
								})
							} else {
								btn := ui.Row(c).Height(26).Padding(0, 10).Radius(theme.CurrentStyle().ControlRadius).
									Background(t.Accent).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
								btn.OnClick(func() {
									if vc != nil {
										vc.StartNemotronDownload()
									}
								}).Children(func() {
									ui.Text(c, dlLabel).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).TextColor(t.AccentText).SingleLine()
								})
							}
						}
					})
				}
				rowDivider(c, t)
				voiceInputRow(i18n.T("gotta.voice.hotwords"), "hotwords", v.VoiceHotwords, "gotta, mygo, driver_codex.go", false, func(vv *settings.Values, s string) { vv.VoiceHotwords = s })
				rowDivider(c, t)
				s.switchRow(c, t, i18n.T("gotta.voice.polish"), i18n.T("gotta.voice.polish_desc"), v.VoicePolishEnabled, false,
					func(vv *settings.Values, b bool) { vv.VoicePolishEnabled = b })
				if v.VoicePolishEnabled {
					rowDivider(c, t)
					voiceInputRow("Polish Base URL", "pol_url", v.VoicePolishBaseURL, "https://api.openai.com/v1", false, func(vv *settings.Values, s string) { vv.VoicePolishBaseURL = s })
					rowDivider(c, t)
					voiceInputRow("Polish API Key", "pol_key", v.VoicePolishAPIKey, "sk-…", true, func(vv *settings.Values, s string) { vv.VoicePolishAPIKey = s })
					rowDivider(c, t)
					voiceInputRow("Polish Model", "pol_mdl", v.VoicePolishModel, "gpt-4o-mini", false, func(vv *settings.Values, s string) { vv.VoicePolishModel = s })
				}
				rowDivider(c, t)
				voiceInputRow(i18n.T("gotta.voice.remote_bridge"), "rem_bridge", v.VoiceRemoteBridgeCmd, "optional RC003 bridge cmd", false, func(vv *settings.Values, s string) { vv.VoiceRemoteBridgeCmd = s })
			},
		},
	}
}
