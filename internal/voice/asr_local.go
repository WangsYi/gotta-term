package voice

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

const (
	// DefaultLocalModelDirName is stored inside %APPDATA%\gotta\voice\.
	DefaultLocalModelDirName = "sherpa-onnx-sense-voice-zh-en-ja-ko-yue-int8-2024-07-17"
	DefaultSherpaDownloadURL = "https://github.com/k2-fsa/sherpa-onnx/releases/download/v1.10.46/sherpa-onnx-v1.10.46-win-x64-static.tar.bz2"
	DefaultSenseVoiceURL     = "https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/sherpa-onnx-sense-voice-zh-en-ja-ko-yue-int8-2024-07-17.tar.bz2"
)

// LocalInfo summarizes whether the offline sherpa-onnx + SenseVoiceSmall runtime is installed.
type LocalInfo struct {
	Dir         string
	BinaryPath  string
	ModelPath   string
	TokensPath  string
	Installed   bool
	TotalBytes  int64
	MissingHint string
}

// LocalStatus inspects dir for the sherpa-onnx offline CLI and SenseVoice model files.
func LocalStatus(dir string) LocalInfo {
	info := LocalInfo{Dir: dir}
	if strings.TrimSpace(dir) == "" {
		info.MissingHint = "voice directory not configured"
		return info
	}
	binName := "sherpa-onnx-offline"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	candidates := []string{
		filepath.Join(dir, binName),
		filepath.Join(dir, "bin", binName),
	}
	if matches, _ := filepath.Glob(filepath.Join(dir, "sherpa-onnx-*", "bin", binName)); len(matches) > 0 {
		candidates = append(candidates, matches...)
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			info.BinaryPath = c
			info.TotalBytes += st.Size()
			break
		}
	}
	modelCandidates := []string{
		filepath.Join(dir, "model.int8.onnx"),
		filepath.Join(dir, DefaultLocalModelDirName, "model.int8.onnx"),
	}
	if matches, _ := filepath.Glob(filepath.Join(dir, "*sense-voice*", "model*.onnx")); len(matches) > 0 {
		modelCandidates = append(modelCandidates, matches...)
	}
	for _, c := range modelCandidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			info.ModelPath = c
			info.TokensPath = filepath.Join(filepath.Dir(c), "tokens.txt")
			info.TotalBytes += st.Size()
			break
		}
	}
	if info.TokensPath != "" {
		if st, err := os.Stat(info.TokensPath); err == nil && !st.IsDir() {
			info.TotalBytes += st.Size()
		} else {
			info.TokensPath = ""
		}
	}
	info.Installed = info.BinaryPath != "" && info.ModelPath != "" && info.TokensPath != ""
	if !info.Installed {
		var miss []string
		if info.BinaryPath == "" {
			miss = append(miss, binName)
		}
		if info.ModelPath == "" {
			miss = append(miss, "model.int8.onnx")
		}
		if info.TokensPath == "" {
			miss = append(miss, "tokens.txt")
		}
		info.MissingHint = "missing: " + strings.Join(miss, ", ")
	}
	return info
}

// LocalTranscriber invokes an on-demand sherpa-onnx-offline sidecar for pure
// offline SenseVoiceSmall INT8 transcription (zero cgo in Gotta).
type LocalTranscriber struct {
	info     LocalInfo
	threads  int
	useITN   bool
	language string
}

// NewLocalTranscriber validates the installed sherpa-onnx runtime and returns a transcriber.
func NewLocalTranscriber(dir string, threads int, useITN bool, language string) (*LocalTranscriber, error) {
	info := LocalStatus(dir)
	if !info.Installed {
		return nil, fmt.Errorf("local SenseVoice runtime not installed (%s)", info.MissingHint)
	}
	if threads <= 0 {
		threads = min(4, max(1, runtime.NumCPU()/2))
	}
	return &LocalTranscriber{
		info:     info,
		threads:  threads,
		useITN:   useITN,
		language: strings.TrimSpace(language),
	}, nil
}

func (l *LocalTranscriber) Name() string { return "Local SenseVoice" }

func (l *LocalTranscriber) Transcribe(ctx context.Context, clip AudioClip, _ string, _ func(string)) (string, error) {
	if len(clip.PCM) == 0 {
		return "", nil
	}
	tmp, err := os.CreateTemp("", "gotta-voice-*.wav")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.Write(EncodeWAV(clip.PCM, clip.SampleRate)); err != nil {
		_ = tmp.Close()
		return "", err
	}
	_ = tmp.Close()

	itn := "0"
	if l.useITN {
		itn = "1"
	}
	lang := l.language
	if lang == "" {
		lang = "auto"
	}
	args := []string{
		"--sense-voice-model=" + l.info.ModelPath,
		"--tokens=" + l.info.TokensPath,
		"--sense-voice-language=" + lang,
		"--sense-voice-use-itn=" + itn,
		"--num-threads=" + strconv.Itoa(l.threads),
		tmpPath,
	}
	cmd := exec.CommandContext(ctx, l.info.BinaryPath, args...)
	hideConsoleWindow(cmd)
	var out bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("sherpa-onnx failed: %s", msg)
	}
	// sherpa-onnx-offline prints its JSON transcript to stderr (stdout is often empty).
	if txt := ParseSherpaOutput(out.String()); txt != "" {
		return txt, nil
	}
	return ParseSherpaOutput(stderr.String()), nil
}

// ParseSherpaOutput extracts the recognized text from sherpa-onnx-offline stdout or stderr.
func ParseSherpaOutput(raw string) string {
	lines := strings.Split(raw, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "{") && strings.Contains(line, "\"text\"") {
			var obj struct {
				Text string `json:"text"`
			}
			if err := json.Unmarshal([]byte(line), &obj); err == nil {
				return strings.TrimSpace(obj.Text)
			}
		}
	}
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		low := strings.ToLower(line)
		if line == "" || strings.HasPrefix(line, "----") || strings.HasPrefix(low, "num ") ||
			strings.HasPrefix(low, "num_") || strings.HasPrefix(low, "elapsed") ||
			strings.HasPrefix(low, "real time") || strings.HasPrefix(low, "decoding method") ||
			low == "started" || low == "done!" || strings.HasPrefix(low, "creating recognizer") {
			continue
		}
		if idx := strings.Index(line, "\"text\""); idx >= 0 {
			rest := line[idx+6:]
			if col := strings.Index(rest, ":"); col >= 0 {
				rest = strings.TrimSpace(rest[col+1:])
				if strings.HasPrefix(rest, "\"") {
					rest = rest[1:]
					if end := strings.Index(rest, "\""); end >= 0 {
						return strings.TrimSpace(rest[:end])
					}
				}
			}
		}
		return line
	}
	return ""
}
