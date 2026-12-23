// Package voice provides pure-Go (CGO_ENABLED=0) audio capture, Xiaomi Remote
// 2 Pro (RC003) ATVV/ADPCM decoding, multi-provider speech-to-text (Doubao,
// SiliconFlow, OpenAI-compatible, and local offline sherpa-onnx SenseVoice),
// and optional LLM transcript polishing for coding workflows.
package voice

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"strings"
)

const (
	// DefaultSampleRate is 16 kHz mono PCM16, shared by ATVV, waveIn, SenseVoice,
	// Doubao ASR, and OpenAI transcription endpoints.
	DefaultSampleRate = 16000

	ProviderSystem      = "system"
	ProviderDoubao      = "doubao"
	ProviderSiliconFlow = "siliconflow"
	ProviderOpenAI      = "openai"
	ProviderLocal       = "local"

	SourceMic    = "mic"
	SourceRemote = "remote"
	SourceBoth   = "both"

	ActionInsert = "insert"
	ActionSend   = "send"
)

// Config holds normalized settings for voice capture, ASR, and optional polish.
type Config struct {
	Enabled       bool
	Source        string // "mic" | "remote" | "both"
	Provider      string // "doubao" | "siliconflow" | "openai" | "local"
	ReleaseAction string // "insert" | "send"
	ConfirmKey    bool   // Allow RC003 OK/Confirm button to submit active draft
	Language      string // "", "zh", "en", "auto"
	Hotwords      string // Comma-separated repo terms / identifiers

	// Doubao ASR 2.0 (Volcengine / BytePlus BigModel Flash API)
	DoubaoAppID      string
	DoubaoAccessKey  string
	DoubaoResourceID string
	DoubaoEndpoint   string

	// SiliconFlow (OpenAI-compatible SenseVoiceSmall)
	SiliconFlowAPIKey  string
	SiliconFlowBaseURL string
	SiliconFlowModel   string

	// OpenAI-compatible (OpenAI gpt-4o-transcribe / Groq Whisper / custom)
	OpenAIAPIKey  string
	OpenAIBaseURL string
	OpenAIModel   string

	// Local offline sherpa-onnx + SenseVoiceSmall INT8
	LocalDir     string
	LocalThreads int
	LocalUseITN  bool

	// Optional LLM post-edit polish
	PolishEnabled bool
	PolishBaseURL string
	PolishAPIKey  string
	PolishModel   string

	// Optional external BLE bridge command if WinRT adapter hits driver quirks.
	RemoteBridgeCmd string
}

// AudioClip stores mono signed 16-bit PCM samples.
type AudioClip struct {
	PCM        []int16
	SampleRate int
}

// DurationSeconds returns the clip duration in seconds.
func (c AudioClip) DurationSeconds() float64 {
	sr := c.SampleRate
	if sr <= 0 {
		sr = DefaultSampleRate
	}
	return float64(len(c.PCM)) / float64(sr)
}

// Transcriber converts a mono PCM16 clip into text. Streaming-capable backends
// may invoke onPartial with interim text before returning the final result.
type Transcriber interface {
	Name() string
	Transcribe(ctx context.Context, clip AudioClip, prompt string, onPartial func(string)) (string, error)
}

// NewTranscriber constructs the configured ASR backend.
func NewTranscriber(cfg Config) (Transcriber, error) {
	switch strings.ToLower(strings.TrimSpace(cfg.Provider)) {
	case ProviderSystem:
		return nil, fmt.Errorf("system voice typing uses OS dictation (Win+H), not direct PCM transcription")
	case "", ProviderDoubao:
		return NewDoubaoTranscriber(cfg)
	case ProviderSiliconFlow:
		base := strings.TrimSpace(cfg.SiliconFlowBaseURL)
		if base == "" {
			base = DefaultSiliconFlowBaseURL
		}
		mdl := strings.TrimSpace(cfg.SiliconFlowModel)
		if mdl == "" {
			mdl = DefaultSiliconFlowModel
		}
		return NewOpenAITranscriber("SiliconFlow", base, cfg.SiliconFlowAPIKey, mdl, cfg.Language)
	case ProviderOpenAI:
		base := strings.TrimSpace(cfg.OpenAIBaseURL)
		if base == "" {
			base = DefaultOpenAIBaseURL
		}
		mdl := strings.TrimSpace(cfg.OpenAIModel)
		if mdl == "" {
			mdl = DefaultOpenAIModel
		}
		return NewOpenAITranscriber("OpenAI", base, cfg.OpenAIAPIKey, mdl, cfg.Language)
	case ProviderLocal:
		return NewLocalTranscriber(cfg.LocalDir, cfg.LocalThreads, cfg.LocalUseITN, cfg.Language)
	default:
		return nil, fmt.Errorf("unknown voice ASR provider %q", cfg.Provider)
	}
}

// NormalizeProvider maps arbitrary input strings to a canonical provider id.
func NormalizeProvider(p string) string {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "", ProviderSystem:
		return ProviderSystem
	case ProviderSiliconFlow:
		return ProviderSiliconFlow
	case ProviderOpenAI:
		return ProviderOpenAI
	case ProviderLocal:
		return ProviderLocal
	default:
		return ProviderDoubao
	}
}

// IsProviderConfigured reports whether the selected ASR provider has the
// minimum credentials or local files required to transcribe directly.
func IsProviderConfigured(cfg Config) bool {
	switch NormalizeProvider(cfg.Provider) {
	case ProviderSystem:
		return true
	case ProviderDoubao:
		return strings.TrimSpace(cfg.DoubaoAppID) != "" && strings.TrimSpace(cfg.DoubaoAccessKey) != ""
	case ProviderSiliconFlow:
		return strings.TrimSpace(cfg.SiliconFlowAPIKey) != ""
	case ProviderOpenAI:
		return strings.TrimSpace(cfg.OpenAIAPIKey) != ""
	case ProviderLocal:
		return LocalStatus(cfg.LocalDir).Installed
	default:
		return false
	}
}

// NormalizeSource maps arbitrary input strings to a canonical source id.
func NormalizeSource(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case SourceRemote:
		return SourceRemote
	case SourceBoth:
		return SourceBoth
	default:
		return SourceMic
	}
}

// NormalizeReleaseAction maps arbitrary input strings to "insert" or "send".
func NormalizeReleaseAction(a string) string {
	if strings.EqualFold(strings.TrimSpace(a), ActionSend) {
		return ActionSend
	}
	return ActionInsert
}

// CalcRMS computes a normalized [0, 1] RMS amplitude for waveform display.
func CalcRMS(pcm []int16) float32 {
	if len(pcm) == 0 {
		return 0
	}
	var sum float64
	for _, s := range pcm {
		v := float64(s) / 32768.0
		sum += v * v
	}
	rms := math.Sqrt(sum / float64(len(pcm)))
	if rms > 1 {
		rms = 1
	}
	return float32(rms)
}

// EncodeWAV encodes mono signed 16-bit PCM samples as a standard RIFF WAVE file.
func EncodeWAV(pcm []int16, sampleRate int) []byte {
	if sampleRate <= 0 {
		sampleRate = DefaultSampleRate
	}
	dataSize := len(pcm) * 2
	var buf bytes.Buffer
	buf.Grow(44 + dataSize)
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(36+dataSize))
	buf.WriteString("WAVEfmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16)) // PCM chunk size
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))  // PCM format
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))  // mono
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate*2)) // byte rate
	_ = binary.Write(&buf, binary.LittleEndian, uint16(2))            // block align
	_ = binary.Write(&buf, binary.LittleEndian, uint16(16))           // bits per sample
	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(dataSize))
	for _, s := range pcm {
		_ = binary.Write(&buf, binary.LittleEndian, s)
	}
	return buf.Bytes()
}

// CaptureSource abstracts a live PCM16 audio input device (system mic or RC003).
type CaptureSource interface {
	Name() string
	Start(onPCM func([]int16)) error
	Stop() ([]int16, error)
}
