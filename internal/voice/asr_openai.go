package voice

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"time"
)

const (
	DefaultOpenAIBaseURL      = "https://api.openai.com/v1"
	DefaultOpenAIModel        = "gpt-4o-transcribe"
	DefaultSiliconFlowBaseURL = "https://api.siliconflow.cn/v1"
	DefaultSiliconFlowModel   = "FunAudioLLM/SenseVoiceSmall"
)

// OpenAITranscriber talks to any OpenAI-compatible /audio/transcriptions API
// (OpenAI gpt-4o-transcribe, Groq Whisper, SiliconFlow SenseVoiceSmall, or self-hosted).
type OpenAITranscriber struct {
	name     string
	baseURL  string
	apiKey   string
	model    string
	language string
	client   *http.Client
}

// NewOpenAITranscriber validates and creates an OpenAI-compatible ASR client.
func NewOpenAITranscriber(name, baseURL, apiKey, model, language string) (*OpenAITranscriber, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	apiKey = strings.TrimSpace(apiKey)
	model = strings.TrimSpace(model)
	if baseURL == "" {
		return nil, fmt.Errorf("%s base URL is required", name)
	}
	if apiKey == "" {
		return nil, fmt.Errorf("%s API key is required", name)
	}
	if model == "" {
		return nil, fmt.Errorf("%s model is required", name)
	}
	return &OpenAITranscriber{
		name:     name,
		baseURL:  baseURL,
		apiKey:   apiKey,
		model:    model,
		language: strings.TrimSpace(language),
		client:   &http.Client{Timeout: 60 * time.Second},
	}, nil
}

func (t *OpenAITranscriber) Name() string { return t.name }

func (t *OpenAITranscriber) Transcribe(ctx context.Context, clip AudioClip, prompt string, _ func(string)) (string, error) {
	if len(clip.PCM) == 0 {
		return "", nil
	}
	wav := EncodeWAV(clip.PCM, clip.SampleRate)
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", "audio.wav")
	if err != nil {
		return "", err
	}
	if _, err := fw.Write(wav); err != nil {
		return "", err
	}
	_ = mw.WriteField("model", t.model)
	if t.language != "" && t.language != "auto" {
		_ = mw.WriteField("language", t.language)
	}
	if p := strings.TrimSpace(prompt); p != "" {
		_ = mw.WriteField("prompt", p)
	}
	if err := mw.Close(); err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.baseURL+"/audio/transcriptions", &body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+t.apiKey)
	req.Header.Set("Content-Type", mw.FormDataContentType())

	resp, err := t.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("%s request failed: %w", t.name, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("%s HTTP %d: %s", t.name, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var parsed struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", fmt.Errorf("%s invalid response: %w", t.name, err)
	}
	return strings.TrimSpace(parsed.Text), nil
}
