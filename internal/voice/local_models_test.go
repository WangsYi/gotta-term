package voice

import (
	"context"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLocalAndNemotronProviderNormalization(t *testing.T) {
	cases := map[string]string{
		"local":        ProviderLocal,
		"sensevoice":   ProviderLocal,
		"sense-voice":  ProviderLocal,
		"nemotron":     ProviderNemotron,
		"nemotron-3.5": ProviderNemotron,
		"nemotron3.5":  ProviderNemotron,
	}
	for in, want := range cases {
		if got := NormalizeProvider(in); got != want {
			t.Errorf("NormalizeProvider(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseSherpaJSONTextAndResample(t *testing.T) {
	txt, seg, hasSeg, ok := parseSherpaJSONText(`{"text": "hello world", "segment": 2}`)
	if !ok || !hasSeg || seg != 2 || txt != "hello world" {
		t.Fatalf("unexpected parse: txt=%q seg=%d hasSeg=%v ok=%v", txt, seg, hasSeg, ok)
	}
	txt, _, hasSeg, ok = parseSherpaJSONText(`{"text": "开放时间"}`)
	if !ok || hasSeg || txt != "开放时间" {
		t.Fatalf("unexpected parse: txt=%q hasSeg=%v ok=%v", txt, hasSeg, ok)
	}
	// 24kHz -> 16kHz resample shrinks length by ~2/3.
	in := make([]int16, 2400)
	for i := range in {
		in[i] = int16(16384 * math.Sin(2*math.Pi*440*float64(i)/24000))
	}
	out := pcm16ToFloat32Bytes(in, 24000, 16000)
	if gotSamples := len(out) / 4; gotSamples < 1590 || gotSamples > 1610 {
		t.Fatalf("expected ~1600 resampled samples, got %d", gotSamples)
	}
}

func TestLocalAndNemotronStatusDetection(t *testing.T) {
	dir := t.TempDir()
	binDir := filepath.Join(dir, "sherpa-onnx-v2.0.4-win-x64-static-MT-Release-no-tts", "bin")
	svDir := filepath.Join(dir, DefaultLocalModelDirName)
	nemoDir := filepath.Join(dir, DefaultNemotronModelDirName)
	for _, d := range []string{binDir, svDir, nemoDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{
		filepath.Join(binDir, "sherpa-onnx-offline.exe"),
		filepath.Join(binDir, "sherpa-onnx-offline-websocket-server.exe"),
		filepath.Join(binDir, "sherpa-onnx.exe"),
		filepath.Join(binDir, "sherpa-onnx-online-websocket-server.exe"),
		filepath.Join(svDir, "model.int8.onnx"),
		filepath.Join(svDir, "tokens.txt"),
		filepath.Join(nemoDir, "encoder.int8.onnx"),
		filepath.Join(nemoDir, "decoder.int8.onnx"),
		filepath.Join(nemoDir, "joiner.int8.onnx"),
		filepath.Join(nemoDir, "tokens.txt"),
	} {
		if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Fake non-windows? On Windows our test verifies .exe directly.
	if strings.Contains(strings.ToLower(os.Getenv("GOOS")), "linux") {
		return
	}
	sv := LocalStatus(dir)
	if !sv.Installed || sv.WSServerPath == "" {
		t.Fatalf("expected SenseVoice installed with WS server: %+v", sv)
	}
	nm := NemotronStatus(dir)
	if !nm.Installed || nm.WSServerPath == "" {
		t.Fatalf("expected Nemotron installed with WS server: %+v", nm)
	}
}

func readWAVClip(t *testing.T, path string) AudioClip {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) < 44 || string(data[0:4]) != "RIFF" {
		t.Fatalf("invalid wav header in %s", path)
	}
	sr := int(binary.LittleEndian.Uint32(data[24:28]))
	off := 12
	for off+8 <= len(data) {
		id := string(data[off : off+4])
		sz := int(binary.LittleEndian.Uint32(data[off+4 : off+8]))
		off += 8
		if id == "data" && off+sz <= len(data) {
			n := sz / 2
			pcm := make([]int16, n)
			for i := 0; i < n; i++ {
				pcm[i] = int16(binary.LittleEndian.Uint16(data[off+i*2:]))
			}
			return AudioClip{PCM: pcm, SampleRate: sr}
		}
		off += sz
		if sz%2 == 1 {
			off++
		}
	}
	t.Fatalf("no data chunk in %s", path)
	return AudioClip{}
}

func TestLiveSenseVoiceAndNemotronWarmBenchmark(t *testing.T) {
	voiceDir := os.Getenv("GOTTA_TEST_VOICE_DIR")
	if voiceDir == "" {
		t.Skip("set GOTTA_TEST_VOICE_DIR to run live ASR benchmark")
	}
	t.Cleanup(StopAllSherpaServers)

	svInfo := LocalStatus(voiceDir)
	if !svInfo.Installed {
		t.Fatalf("SenseVoice not installed in %s: %s", voiceDir, svInfo.MissingHint)
	}
	nemoInfo := NemotronStatus(voiceDir)
	if !nemoInfo.Installed {
		t.Fatalf("Nemotron not installed in %s: %s", voiceDir, nemoInfo.MissingHint)
	}

	svZh := readWAVClip(t, filepath.Join(filepath.Dir(svInfo.ModelPath), "test_wavs", "zh.wav"))
	svEn := readWAVClip(t, filepath.Join(filepath.Dir(svInfo.ModelPath), "test_wavs", "en.wav"))
	nemoZh := readWAVClip(t, filepath.Join(filepath.Dir(nemoInfo.EncoderPath), "test_wavs", "zh.wav"))

	// 1. SenseVoice Small INT8 (cold -> warm)
	svTr, err := NewLocalTranscriber(voiceDir, 4, true, "auto")
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	txt, err := svTr.Transcribe(context.Background(), svZh, "", nil)
	if err != nil {
		t.Fatalf("SenseVoice zh cold failed: %v", err)
	}
	t.Logf("[SenseVoice] zh (cold start + infer): %v -> %q", time.Since(t0).Round(time.Millisecond), txt)

	t0 = time.Now()
	txt, err = svTr.Transcribe(context.Background(), svZh, "", nil)
	if err != nil {
		t.Fatalf("SenseVoice zh warm failed: %v", err)
	}
	t.Logf("[SenseVoice] zh (warm): %v -> %q", time.Since(t0).Round(time.Millisecond), txt)

	t0 = time.Now()
	txt, err = svTr.Transcribe(context.Background(), svEn, "", nil)
	if err != nil {
		t.Fatalf("SenseVoice en warm failed: %v", err)
	}
	t.Logf("[SenseVoice] en (warm): %v -> %q", time.Since(t0).Round(time.Millisecond), txt)

	t0 = time.Now()
	txt, err = svTr.Transcribe(context.Background(), nemoZh, "", nil)
	if err != nil {
		t.Fatalf("SenseVoice nemo-zh warm failed: %v", err)
	}
	t.Logf("[SenseVoice] nemo-zh (warm): %v -> %q", time.Since(t0).Round(time.Millisecond), txt)

	// 2. Nemotron 3.5 ASR 0.6B INT8 (cold -> warm streaming)
	nTr, err := NewNemotronTranscriber(voiceDir, 4, "auto")
	if err != nil {
		t.Fatal(err)
	}
	var partials []string
	var firstPartial time.Duration
	t0 = time.Now()
	txt, err = nTr.Transcribe(context.Background(), nemoZh, "", func(p string) {
		if firstPartial == 0 {
			firstPartial = time.Since(t0).Round(time.Millisecond)
		}
		partials = append(partials, p)
	})
	if err != nil {
		t.Fatalf("Nemotron zh cold failed: %v", err)
	}
	if strings.Count(txt, "不要问你的国家") != 1 {
		t.Fatalf("Nemotron zh duplicated output: %q", txt)
	}
	t.Logf("[Nemotron 3.5] nemo-zh (cold start + infer, firstPartial=%v, %d partials): %v -> %q", firstPartial, len(partials), time.Since(t0).Round(time.Millisecond), txt)

	partials = nil
	firstPartial = 0
	t0 = time.Now()
	txt, err = nTr.Transcribe(context.Background(), svZh, "", func(p string) {
		if firstPartial == 0 {
			firstPartial = time.Since(t0).Round(time.Millisecond)
		}
		partials = append(partials, p)
	})
	if err != nil {
		t.Fatalf("Nemotron sv-zh warm failed: %v", err)
	}
	if strings.Count(txt, "早上") != 1 {
		t.Fatalf("Nemotron sv-zh duplicated output: %q", txt)
	}
	t.Logf("[Nemotron 3.5] sv-zh (warm, firstPartial=%v, %d partials): %v -> %q", firstPartial, len(partials), time.Since(t0).Round(time.Millisecond), txt)

	partials = nil
	firstPartial = 0
	t0 = time.Now()
	txt, err = nTr.Transcribe(context.Background(), svEn, "", func(p string) {
		if firstPartial == 0 {
			firstPartial = time.Since(t0).Round(time.Millisecond)
		}
		partials = append(partials, p)
	})
	if err != nil {
		t.Fatalf("Nemotron sv-en warm failed: %v", err)
	}
	if strings.Count(txt, "fifty pieces") != 1 {
		t.Fatalf("Nemotron sv-en duplicated output: %q", txt)
	}
	t.Logf("[Nemotron 3.5] sv-en (warm, firstPartial=%v, %d partials): %v -> %q", firstPartial, len(partials), time.Since(t0).Round(time.Millisecond), txt)
}
