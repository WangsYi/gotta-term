package voice

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestADPCMRoundTrip(t *testing.T) {
	// Generate 1600 samples (100ms @ 16kHz) of a 440Hz sine wave.
	in := make([]int16, 1600)
	for i := range in {
		in[i] = int16(12000 * math.Sin(2*math.Pi*440*float64(i)/16000))
	}
	enc := EncodeIMAADPCM(in, true)
	if len(enc) != len(in)/2 {
		t.Fatalf("expected 4:1 compression (%d bytes), got %d", len(in)/2, len(enc))
	}
	dec := ADPCMDecoder{HighNibbleFirst: true}
	out := dec.Decode(enc)
	if len(out) != len(in) {
		t.Fatalf("decoded len %d != %d", len(out), len(in))
	}
	var sigErr float64
	var sigPow float64
	for i := range in {
		e := float64(in[i]) - float64(out[i])
		sigErr += e * e
		sigPow += float64(in[i]) * float64(in[i])
	}
	snr := 10 * math.Log10(sigPow/sigErr)
	if snr < 22 {
		t.Fatalf("ADPCM round-trip SNR too low: %.2f dB", snr)
	}
}

func TestEncodeWAVAndRMS(t *testing.T) {
	pcm := []int16{0, 16384, -16384, 0}
	wav := EncodeWAV(pcm, 16000)
	if len(wav) != 44+len(pcm)*2 {
		t.Fatalf("unexpected wav len: %d", len(wav))
	}
	if string(wav[:4]) != "RIFF" || string(wav[8:12]) != "WAVE" {
		t.Fatalf("invalid wav header")
	}
	if got := binary.LittleEndian.Uint32(wav[24:28]); got != 16000 {
		t.Fatalf("sample rate got %d, want 16000", got)
	}
	if rms := CalcRMS(pcm); rms <= 0.3 || rms >= 0.4 {
		t.Fatalf("unexpected RMS %v", rms)
	}
}

type fakeGATT struct {
	writes [][]byte
}

func (f *fakeGATT) WriteTX(b []byte) error {
	f.writes = append(f.writes, append([]byte(nil), b...))
	return nil
}

func TestATVVStateMachineAndConfirmKey(t *testing.T) {
	gw := &fakeGATT{}
	var started, stopped, confirmed int
	var gotClip AudioClip
	sess := NewATVVSession(gw, ATVVCallbacks{
		OnVoiceStart: func() { started++ },
		OnVoiceStop:  func(c AudioClip) { stopped++; gotClip = c },
		OnConfirmKey: func() { confirmed++ },
	})

	if err := sess.SendGetCaps(); err != nil {
		t.Fatalf("SendGetCaps: %v", err)
	}
	// ATVV v0.4 caps response (2-byte BE codecs = 0x0002, 134-byte framed stream).
	sess.HandleControl([]byte{ATVVEvtCapsResponse, 0x00, 0x04, 0x00, 0x02, 0x00, 0x86, 0x00, 0x86})
	// Voice button pressed -> expects MIC_OPEN written with 16kHz codec flag.
	sess.HandleControl([]byte{ATVVEvtStartSearch})
	if len(gw.writes) != 2 || gw.writes[1][0] != ATVVCmdMicOpen || len(gw.writes[1]) != 3 || gw.writes[1][2] != 0x02 {
		t.Fatalf("expected v0.4 MIC_OPEN(16k), got %x", gw.writes)
	}
	// Audio start -> fragmented 134-byte framed ADPCM -> remote AUDIO_STOP.
	sess.HandleControl([]byte{ATVVEvtAudioStart})
	if !sess.IsRecording() || started != 1 {
		t.Fatalf("expected recording active")
	}
	pcm := make([]int16, 256)
	for i := range pcm {
		pcm[i] = int16(8000 * math.Sin(2*math.Pi*300*float64(i)/16000))
	}
	adpcm := EncodeIMAADPCM(pcm, true) // 128 bytes
	frame134 := append([]byte{0x00, 0x01, 0x00, 0x00, 0x00, 0x00}, adpcm...)
	// Feed across multiple BLE MTU chunks (20B each).
	for off := 0; off < len(frame134); off += 20 {
		end := min(off+20, len(frame134))
		sess.HandleAudio(frame134[off:end])
	}
	sess.HandleControl([]byte{ATVVEvtAudioStop, 0x02})

	if sess.IsRecording() || stopped != 1 || len(gotClip.PCM) != 256 || gotClip.SampleRate != 16000 {
		t.Fatalf("unexpected stop state: rec=%v stopped=%d len=%d sr=%d", sess.IsRecording(), stopped, len(gotClip.PCM), gotClip.SampleRate)
	}
	// Remote-initiated AUDIO_STOP must NOT echo MIC_CLOSE back.
	if len(gw.writes) != 2 {
		t.Fatalf("expected no MIC_CLOSE echo on remote AUDIO_STOP, got writes=%x", gw.writes)
	}
	// Host-initiated Stop() MUST send MIC_CLOSE.
	sess.HandleControl([]byte{ATVVEvtAudioStart})
	sess.Stop()
	if last := gw.writes[len(gw.writes)-1]; last[0] != ATVVCmdMicClose {
		t.Fatalf("expected MIC_CLOSE written on host Stop(), got %x", last)
	}
	sess.TriggerConfirm()
	if confirmed != 1 {
		t.Fatalf("expected confirm callback fired")
	}
}

func TestATVVRealXiaomiRC003V1Flow(t *testing.T) {
	gw := &fakeGATT{}
	var started, stopped int
	var gotClip AudioClip
	sess := NewATVVSession(gw, ATVVCallbacks{
		OnVoiceStart: func() { started++ },
		OnVoiceStop:  func(c AudioClip) { stopped++; gotClip = c },
	})

	// Exact wire CAPS_RESP from Xiaomi Remote 2 Pro (RC003 REV&00A4):
	// 0b 01 00 02 01 00 78 00 00 -> v1.0, codec=0x02 (16kHz), model=0x01, frame=120B.
	// Previously misread bytes [3:5] as 0x0201 -> downgraded to 8kHz!
	sess.HandleControl([]byte{0x0b, 0x01, 0x00, 0x02, 0x01, 0x00, 0x78, 0x00, 0x00})
	// Exact wire AUDIO_START on Hold-To-Talk button press: 04 03 02 16.
	sess.HandleControl([]byte{0x04, 0x03, 0x02, 0x16})
	if !sess.IsRecording() || started != 1 {
		t.Fatalf("expected recording started on HTT AUDIO_START")
	}
	// Feed two 120-byte headerless packets, including one starting with 00 00 00
	// (must NOT strip 3 bytes!).
	pkt1 := make([]byte, 120)
	pkt2 := make([]byte, 120)
	pkt2[0], pkt2[1], pkt2[2] = 0x00, 0x00, 0x00
	sess.HandleAudio(pkt1)
	sess.HandleAudio(pkt2)
	// Exact wire AUDIO_STOP on button release: 00 02.
	sess.HandleControl([]byte{0x00, 0x02})

	if sess.IsRecording() || stopped != 1 {
		t.Fatalf("expected recording stopped")
	}
	if gotClip.SampleRate != 16000 {
		t.Fatalf("SampleRate = %d, want 16000 (RC003 v1.0 16kHz ADPCM)", gotClip.SampleRate)
	}
	if len(gotClip.PCM) != 480 {
		t.Fatalf("decoded PCM len = %d, want 480 (240 bytes * 2 samples/byte)", len(gotClip.PCM))
	}
	if len(gw.writes) != 0 {
		t.Fatalf("expected zero TX writes on HTT AUDIO_STOP, got %x", gw.writes)
	}
}

func TestNormalizeQuietPCM(t *testing.T) {
	// Pure silence stays untouched.
	silent := []int16{0, 10, -20, 5}
	gotSilent := NormalizeQuietPCM(silent)
	if gotSilent[1] != 10 {
		t.Fatalf("silence should not be amplified: got %v", gotSilent)
	}
	// Quiet RC003 speech (peak ~4000) gets gently boosted to ~20000 without clipping.
	quiet := []int16{0, 2000, -4000, 1000}
	gotQuiet := NormalizeQuietPCM(quiet)
	if gotQuiet[2] != -20000 {
		t.Fatalf("quiet peak = %d, want -20000", gotQuiet[2])
	}
	// Already loud speech stays untouched.
	loud := []int16{0, 24000, -18000}
	gotLoud := NormalizeQuietPCM(loud)
	if gotLoud[1] != 24000 {
		t.Fatalf("loud audio should stay untouched: got %v", gotLoud)
	}
}

func TestOpenAIAndSiliconFlowTranscriber(t *testing.T) {
	var gotAuth, gotModel, gotPrompt, gotLang string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/audio/transcriptions" {
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
		gotAuth = r.Header.Get("Authorization")
		if err := r.ParseMultipartForm(4 << 20); err != nil {
			t.Fatalf("ParseMultipartForm: %v", err)
		}
		gotModel = r.FormValue("model")
		gotPrompt = r.FormValue("prompt")
		gotLang = r.FormValue("language")
		f, _, err := r.FormFile("file")
		if err != nil {
			t.Fatalf("missing wav file: %v", err)
		}
		defer f.Close()
		var hdr [4]byte
		_, _ = f.Read(hdr[:])
		if string(hdr[:]) != "RIFF" {
			t.Fatalf("uploaded file is not RIFF WAVE")
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"text": "帮我检查 driver_codex.go"})
	}))
	defer srv.Close()

	tr, err := NewTranscriber(Config{
		Provider:           ProviderSiliconFlow,
		SiliconFlowBaseURL: srv.URL,
		SiliconFlowAPIKey:  "test-sf-key",
		Language:           "zh",
	})
	if err != nil {
		t.Fatalf("NewTranscriber: %v", err)
	}
	txt, err := tr.Transcribe(context.Background(), AudioClip{PCM: make([]int16, 160), SampleRate: 16000}, "driver_codex.go", nil)
	if err != nil || txt != "帮我检查 driver_codex.go" {
		t.Fatalf("got %q err=%v", txt, err)
	}
	if gotAuth != "Bearer test-sf-key" || gotModel != DefaultSiliconFlowModel || gotLang != "zh" || gotPrompt != "driver_codex.go" {
		t.Fatalf("unexpected multipart fields: auth=%q model=%q lang=%q prompt=%q", gotAuth, gotModel, gotLang, gotPrompt)
	}
}

func TestDoubaoTranscriber(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-App-Key") != "app-1" || r.Header.Get("X-Api-Access-Key") != "tok-2" || r.Header.Get("X-Api-Resource-Id") != DefaultDoubaoResourceID {
			t.Fatalf("missing Doubao auth headers: %+v", r.Header)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		w.Header().Set("X-Api-Status-Code", "20000000")
		_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"text": "运行 go test"}})
	}))
	defer srv.Close()

	tr, err := NewDoubaoTranscriber(Config{DoubaoAppID: "app-1", DoubaoAccessKey: "tok-2", DoubaoEndpoint: srv.URL})
	if err != nil {
		t.Fatalf("NewDoubaoTranscriber: %v", err)
	}
	txt, err := tr.Transcribe(context.Background(), AudioClip{PCM: make([]int16, 160), SampleRate: 16000}, "go test", nil)
	if err != nil || txt != "运行 go test" {
		t.Fatalf("got %q err=%v", txt, err)
	}
}

func TestLocalStatusAndParseOutput(t *testing.T) {
	dir := t.TempDir()
	st := LocalStatus(dir)
	if st.Installed || !strings.Contains(st.MissingHint, "sherpa-onnx-offline") {
		t.Fatalf("expected missing hint on empty dir, got %+v", st)
	}
	_ = os.WriteFile(filepath.Join(dir, "model.int8.onnx"), []byte("x"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "tokens.txt"), []byte("y"), 0o644)
	if LocalStatus(dir).Installed {
		t.Fatalf("expected incomplete without binary")
	}
	got := ParseSherpaOutput("----\nnum_threads: 4\n{\"text\": \"修复 sidepane.go 渲染\"}\nReal time factor: 0.08")
	if got != "修复 sidepane.go 渲染" {
		t.Fatalf("ParseSherpaOutput got %q", got)
	}
	stderrSample := "Creating recognizer ...\nStarted\nDone!\n\nC:\\tmp\\a.wav\n{\"lang\": \"<|zh|>\", \"text\": \"检查 \\\"driver_codex.go\\\"\", \"words\": []}\n----\nnum threads: 4\ndecoding method: greedy_search\nElapsed seconds: 0.156 s\nReal time factor (RTF): 0.022\n"
	if got2 := ParseSherpaOutput(stderrSample); got2 != `检查 "driver_codex.go"` {
		t.Fatalf("ParseSherpaOutput stderr JSON got %q", got2)
	}
}

func TestPolishSuccessAndFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(r.Body)
		if !strings.Contains(buf.String(), "driver_codex.go") {
			t.Fatalf("expected coding hints in polish prompt")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": "修改 `driver_codex.go` 的侧线程。"}}},
		})
	}))
	defer srv.Close()

	cfg := Config{PolishEnabled: true, PolishBaseURL: srv.URL, PolishAPIKey: "k", PolishModel: "m"}
	got, err := Polish(context.Background(), cfg, "嗯 修改那个驱动 codex 点 go 的侧线程", "driver_codex.go")
	if err != nil || got != "修改 `driver_codex.go` 的侧线程。" {
		t.Fatalf("got %q err=%v", got, err)
	}

	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer failSrv.Close()
	cfg.PolishBaseURL = failSrv.URL
	raw := "保持原文"
	got, err = Polish(context.Background(), cfg, raw, "")
	if err == nil || got != raw {
		t.Fatalf("expected graceful fallback to raw text on error, got %q err=%v", got, err)
	}
}

func TestIsProviderConfigured(t *testing.T) {
	if !IsProviderConfigured(Config{Provider: ProviderSystem}) {
		t.Fatalf("system provider should always be configured")
	}
	if IsProviderConfigured(Config{Provider: ProviderDoubao}) {
		t.Fatalf("doubao without keys should not be configured")
	}
	if !IsProviderConfigured(Config{Provider: ProviderDoubao, DoubaoAppID: "a", DoubaoAccessKey: "k"}) {
		t.Fatalf("doubao with keys should be configured")
	}
	if IsProviderConfigured(Config{Provider: ProviderSiliconFlow}) {
		t.Fatalf("siliconflow without key should not be configured")
	}
	if !IsProviderConfigured(Config{Provider: ProviderOpenAI, OpenAIAPIKey: "sk"}) {
		t.Fatalf("openai with key should be configured")
	}
	if IsProviderConfigured(Config{Provider: ProviderLocal, LocalDir: t.TempDir()}) {
		t.Fatalf("local with empty dir should not be configured")
	}
}

func TestRC003DeviceMatchingAndDetail(t *testing.T) {
	if !isRC003Device("小米蓝牙语音遥控器", "") {
		t.Fatal("expected Chinese Xiaomi remote name to match")
	}
	if !isRC003Device("", `BTHLEDEVICE\{AB5E0001-5A21-4F05-BC7D-AF01F617B664}_DEV_VID&012717_PID&32B8_REV&00A4_C05D39F87CB7\A&0300`) {
		t.Fatal("expected ATVV/VID/PID instance ID to match")
	}
	if !isRC003Device("Bluetooth LE Device", `BTHLEDEVICE\{00001812-0000-1000-8000-00805F9B34FB}_DEV_VID&012717_PID&32B8_REV&00A4`) {
		t.Fatal("expected VID 2717 + PID 32B8 to match even without friendly name")
	}
	if isRC003Device("Logitech MX Master 3S", `BTHLE\DEV_AABBCCDDEEFF\9&1`) {
		t.Fatal("unrelated BLE device should not match RC003")
	}
	if got := formatRC003Detail(true, true, 88); got != "已连接 · 88%（ATVV 就绪）" {
		t.Fatalf("got %q", got)
	}
	if got := formatRC003Detail(false, true, 0); got != "已配对，未连接（按任意键唤醒遥控器）" {
		t.Fatalf("got %q", got)
	}
}

func TestLiveRC003ProbeWhenRequested(t *testing.T) {
	if os.Getenv("GOTTA_LIVE_RC003") != "1" {
		t.Skip("set GOTTA_LIVE_RC003=1 to probe paired Xiaomi RC003 hardware")
	}
	st := ProbeRC003()
	t.Logf("ProbeRC003: paired=%v connected=%v name=%q battery=%d detail=%q path=%q",
		st.Paired, st.Connected, st.Name, st.Battery, st.Detail, st.ATVVPath)
	if !st.Paired || st.ATVVPath == "" {
		t.Fatalf("expected paired RC003 with ATVV interface, got %+v", st)
	}
	l, err := OpenRC003ATVV(st.ATVVPath, ATVVCallbacks{
		OnError: func(err error) { t.Logf("ATVV err: %v", err) },
	})
	if err != nil {
		t.Fatalf("OpenRC003ATVV: %v", err)
	}
	if err := l.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestLiveLocalSenseVoiceWhenRequested(t *testing.T) {
	if os.Getenv("GOTTA_LIVE_SHERPA") != "1" {
		t.Skip("set GOTTA_LIVE_SHERPA=1 to test installed sherpa-onnx SenseVoice runtime")
	}
	dir := filepath.Join(os.Getenv("APPDATA"), "gotta", "voice")
	tr, err := NewLocalTranscriber(dir, 4, true, "auto")
	if err != nil {
		t.Fatalf("NewLocalTranscriber: %v", err)
	}
	wavPath := filepath.Join(dir, DefaultLocalModelDirName, "test_wavs", "en.wav")
	data, err := os.ReadFile(wavPath)
	if err != nil {
		t.Fatalf("read en.wav: %v", err)
	}
	// Strip 44-byte RIFF header to construct PCM16 AudioClip at 16kHz.
	pcm := make([]int16, (len(data)-44)/2)
	for i := range pcm {
		pcm[i] = int16(binary.LittleEndian.Uint16(data[44+i*2:]))
	}
	got, err := tr.Transcribe(context.Background(), AudioClip{PCM: pcm, SampleRate: 16000}, "", nil)
	if err != nil {
		t.Fatalf("Transcribe: %v", err)
	}
	t.Logf("SenseVoice transcript: %q", got)
	if !strings.Contains(strings.ToLower(got), "tribal chieftain") {
		t.Fatalf("unexpected transcript: %q", got)
	}
}
