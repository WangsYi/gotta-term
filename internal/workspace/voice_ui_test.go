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
}
