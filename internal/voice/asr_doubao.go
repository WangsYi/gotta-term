package voice

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
)

const (
	// DefaultDoubaoEndpoint is Volcengine Seed-ASR / Doubao BigModel Flash HTTP endpoint.
	DefaultDoubaoEndpoint   = "https://openspeech.bytedance.com/api/v3/auc/bigmodel/recognize/flash"
	DefaultDoubaoResourceID = "volc.bigasr.auc_turbo"
)

var doubaoSeq atomic.Uint64

// DoubaoTranscriber calls Volcengine Doubao BigModel ASR 2.0 (Flash / AUC Turbo).
// It uses standard net/http JSON + base64 WAV so zero extra WebSocket deps are required.
type DoubaoTranscriber struct {
	appID      string
	accessKey  string
	resourceID string
	endpoint   string
	language   string
	client     *http.Client
}

// NewDoubaoTranscriber validates and constructs a Doubao ASR client.
func NewDoubaoTranscriber(cfg Config) (*DoubaoTranscriber, error) {
	appID := strings.TrimSpace(cfg.DoubaoAppID)
	accessKey := strings.TrimSpace(cfg.DoubaoAccessKey)
	if appID == "" || accessKey == "" {
		return nil, fmt.Errorf("Doubao AppID and AccessKey are required")
	}
	resID := strings.TrimSpace(cfg.DoubaoResourceID)
	if resID == "" {
		resID = DefaultDoubaoResourceID
	}
	ep := strings.TrimSpace(cfg.DoubaoEndpoint)
	if ep == "" {
		ep = DefaultDoubaoEndpoint
	}
	return &DoubaoTranscriber{
		appID:      appID,
		accessKey:  accessKey,
		resourceID: resID,
		endpoint:   ep,
		language:   strings.TrimSpace(cfg.Language),
		client:     &http.Client{Timeout: 60 * time.Second},
	}, nil
}

func (d *DoubaoTranscriber) Name() string { return "Doubao" }

func (d *DoubaoTranscriber) Transcribe(ctx context.Context, clip AudioClip, prompt string, _ func(string)) (string, error) {
	if len(clip.PCM) == 0 {
		return "", nil
	}
	wav := EncodeWAV(clip.PCM, clip.SampleRate)
	sr := clip.SampleRate
	if sr <= 0 {
		sr = DefaultSampleRate
	}
	reqPayload := map[string]any{
		"user": map[string]any{
			"uid": "gotta-term",
		},
		"audio": map[string]any{
			"format": "wav",
			"codec":  "raw",
			"rate":   sr,
			"bits":   16,
			"data":   base64.StdEncoding.EncodeToString(wav),
		},
		"request": map[string]any{
			"model_name": "bigmodel",
			"enable_itn": true,
			"enable_punc": true,
		},
	}
	if p := strings.TrimSpace(prompt); p != "" {
		reqPayload["request"].(map[string]any)["corpus"] = map[string]any{
			"context": p,
		}
	}
	if d.language != "" && d.language != "auto" {
		reqPayload["audio"].(map[string]any)["language"] = d.language
	}
	b, err := json.Marshal(reqPayload)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.endpoint, bytes.NewReader(b))
	if err != nil {
		return "", err
	}
	reqID := fmt.Sprintf("gotta-%d-%d", time.Now().UnixNano(), doubaoSeq.Add(1))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Api-App-Key", d.appID)
	req.Header.Set("X-Api-Access-Key", d.accessKey)
	req.Header.Set("X-Api-Resource-Id", d.resourceID)
	req.Header.Set("X-Api-Request-Id", reqID)
	req.Header.Set("X-Api-Sequence", "-1")

	resp, err := d.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("Doubao ASR request failed: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("Doubao ASR HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if apiCode := strings.TrimSpace(resp.Header.Get("X-Api-Status-Code")); apiCode != "" && apiCode != "20000000" {
		return "", fmt.Errorf("Doubao ASR error %s: %s", apiCode, strings.TrimSpace(resp.Header.Get("X-Api-Message")))
	}
	var parsed struct {
		Result struct {
			Text string `json:"text"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", fmt.Errorf("Doubao ASR invalid response: %w", err)
	}
	return strings.TrimSpace(parsed.Result.Text), nil
}
