package workspace

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
	"gotta/internal/i18n"
	"gotta/internal/settings"
)

func TestVoiceSettingsPageAllProvidersAndHUD(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	providers := []struct {
		id   string
		want string
	}{
		{"system", "Windows (Win+H)"},
		{"doubao", "App ID"},
		{"siliconflow", "FunAudioLLM/SenseVoiceSmall"},
		{"openai", "gpt-4o-transcribe"},
		{"local", "ITN (Inverse Text Normalization)"},
	}
	w.OpenSettingsPage("Voice")
	for _, pv := range providers {
		settings.Current().Set(func(v *settings.Values) {
			v.VoiceEnabled = true
			v.VoiceProvider = pv.id
		})
		tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
		tt.Frame()
		tt.Frame()
		if !tt.HasText(i18n.T("gotta.voice.title")) {
			t.Fatalf("Voice settings missing title for provider %s: %v", pv.id, tt.Texts())
		}
		if pv.id == "doubao" || pv.id == "local" {
			if !tt.HasText(pv.want) {
				t.Fatalf("Voice settings provider %s missing %q: %v", pv.id, pv.want, tt.Texts())
			}
		}
	}

	// Verify HUD preview -> insert vs confirm-key send flow.
	sess := agentproto.NewDemoSession(agentproto.Snapshot{AgentID: "codex", AgentName: "Codex", Protocol: "codex-rpc"})
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{AgentID: "codex", TargetID: "local", Cwd: "."})
	vc := w.ensureVoice()
	vc.targetPane = pane
	vc.source = "remote"
	vc.state = "preview"
	vc.preview = "帮我重构侧线程"
	tt := ui.NewTester(func(c *ui.Context) {
		u := c.Theme()
		ui.Column(c).Fill().Children(func() {
			pane.renderVoiceHUD(c, u)
		})
	}, 800, 120)
	tt.Frame()
	if !tt.HasText("RC003") || !tt.HasText("帮我重构侧线程") {
		t.Fatalf("voice HUD preview missing expected text: %v", tt.Texts())
	}
	vc.ApplyPreview(false)
	if pane.Prompt != "帮我重构侧线程" || vc.state != "idle" {
		t.Fatalf("expected insert into composer prompt, got prompt=%q state=%s", pane.Prompt, vc.state)
	}
	settings.Current().Set(func(v *settings.Values) { v.VoiceConfirmKey = true })
	vc.preview = "直接发送测试"
	vc.state = "preview"
	if !vc.HandleRemoteConfirm() || vc.state != "idle" {
		t.Fatalf("expected RC003 confirm key to submit active preview")
	}
	// Pressing Enter / RC003 OK via submitOrRunCommand confirms active preview too.
	pane.Prompt = ""
	vc.targetPane = pane
	vc.preview = "遥控器确认键发送"
	vc.state = "preview"
	pane.submitOrRunCommand()
	if vc.state != "idle" {
		t.Fatalf("expected submitOrRunCommand to confirm active voice preview, state=%s", vc.state)
	}

	// Verify voice i18n formatting uses {0} placeholders (no raw %s / %.0f leaks).
	dlMsg := i18n.T("gotta.voice.local_downloading", "SenseVoiceSmall INT8 42%")
	instMsg := i18n.T("gotta.voice.local_installed", "238")
	if dlMsg == "" || containsRawPrintf(dlMsg) || instMsg == "" || containsRawPrintf(instMsg) {
		t.Fatalf("voice i18n leaked raw printf placeholders: dl=%q inst=%q", dlMsg, instMsg)
	}
	if i18n.T("gotta.voice.remote_needs_asr") == "gotta.voice.remote_needs_asr" {
		t.Fatal("missing gotta.voice.remote_needs_asr translation")
	}
}

func containsRawPrintf(s string) bool {
	for i := 0; i+1 < len(s); i++ {
		if s[i] == '%' && (s[i+1] == 's' || s[i+1] == '.' || s[i+1] == 'd' || s[i+1] == 'f') {
			return true
		}
	}
	return false
}
