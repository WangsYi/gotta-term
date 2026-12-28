package voice

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultNemotronModelDirName is stored inside %APPDATA%\gotta\voice\.
	DefaultNemotronModelDirName = "sherpa-onnx-nemotron-3.5-asr-streaming-0.6b-160ms-int8-2026-06-11"
	DefaultNemotronURL          = "https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/sherpa-onnx-nemotron-3.5-asr-streaming-0.6b-160ms-int8-2026-06-11.tar.bz2"
)

// NemotronInfo summarizes whether sherpa-onnx streaming runtime and
// NVIDIA Nemotron 3.5 ASR (0.6B INT8) model files are installed.
type NemotronInfo struct {
	Dir          string
	BinaryPath   string // sherpa-onnx.exe (CLI fallback)
	WSServerPath string // sherpa-onnx-online-websocket-server.exe (warm resident sidecar)
	EncoderPath  string
	DecoderPath  string
	JoinerPath   string
	TokensPath   string
	Installed    bool
	TotalBytes   int64
	MissingHint  string
}

// NemotronStatus inspects dir for sherpa-onnx online binaries and Nemotron 3.5 model files.
func NemotronStatus(dir string) NemotronInfo {
	info := NemotronInfo{Dir: dir}
	if strings.TrimSpace(dir) == "" {
		info.MissingHint = "voice directory not configured"
		return info
	}
	info.WSServerPath = findSherpaBinary(dir, "sherpa-onnx-online-websocket-server")
	info.BinaryPath = findSherpaBinary(dir, "sherpa-onnx")
	if info.WSServerPath != "" {
		if st, err := os.Stat(info.WSServerPath); err == nil {
			info.TotalBytes += st.Size()
		}
	} else if info.BinaryPath != "" {
		if st, err := os.Stat(info.BinaryPath); err == nil {
			info.TotalBytes += st.Size()
		}
	}

	var encCands []string
	encCands = append(encCands,
		filepath.Join(dir, DefaultNemotronModelDirName, "encoder.int8.onnx"),
		filepath.Join(dir, "encoder.int8.onnx"),
	)
	if matches, _ := filepath.Glob(filepath.Join(dir, "*nemotron-3.5-asr*", "encoder*.onnx")); len(matches) > 0 {
		sort.Strings(matches)
		encCands = append(encCands, matches...)
	}
	for _, c := range encCands {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			info.EncoderPath = c
			md := filepath.Dir(c)
			info.TotalBytes += st.Size()
			for _, f := range []struct {
				dst  *string
				glob string
			}{
				{&info.DecoderPath, "decoder*.onnx"},
				{&info.JoinerPath, "joiner*.onnx"},
				{&info.TokensPath, "tokens.txt"},
			} {
				if m, _ := filepath.Glob(filepath.Join(md, f.glob)); len(m) > 0 {
					sort.Strings(m)
					if fst, err := os.Stat(m[0]); err == nil && !fst.IsDir() {
						*f.dst = m[0]
						info.TotalBytes += fst.Size()
					}
				}
			}
			break
		}
	}

	hasBin := info.WSServerPath != "" || info.BinaryPath != ""
	info.Installed = hasBin && info.EncoderPath != "" && info.DecoderPath != "" && info.JoinerPath != "" && info.TokensPath != ""
	if !info.Installed {
		var miss []string
		if !hasBin {
			miss = append(miss, "sherpa-onnx v2.0.4+")
		}
		if info.EncoderPath == "" {
			miss = append(miss, "encoder.int8.onnx")
		}
		if info.DecoderPath == "" {
			miss = append(miss, "decoder.int8.onnx")
		}
		if info.JoinerPath == "" {
			miss = append(miss, "joiner.int8.onnx")
		}
		if info.TokensPath == "" {
			miss = append(miss, "tokens.txt")
		}
		info.MissingHint = "missing: " + strings.Join(miss, ", ")
	}
	return info
}

// NemotronTranscriber runs NVIDIA Nemotron 3.5 ASR (0.6B INT8) streaming
// inference via a warm resident sherpa-onnx-online-websocket-server sidecar
// (falling back to sherpa-onnx.exe CLI if needed).
type NemotronTranscriber struct {
	info     NemotronInfo
	threads  int
	language string
}

// NewNemotronTranscriber validates the installed Nemotron 3.5 runtime.
func NewNemotronTranscriber(dir string, threads int, language string) (*NemotronTranscriber, error) {
	info := NemotronStatus(dir)
	if !info.Installed {
		return nil, fmt.Errorf("local Nemotron 3.5 ASR runtime not installed (%s)", info.MissingHint)
	}
	if threads <= 0 {
		threads = min(4, max(1, runtime.NumCPU()/2))
	}
	return &NemotronTranscriber{
		info:     info,
		threads:  threads,
		language: strings.TrimSpace(language),
	}, nil
}

func (n *NemotronTranscriber) Name() string { return "Local Nemotron 3.5 ASR" }

func (n *NemotronTranscriber) Transcribe(ctx context.Context, clip AudioClip, _ string, onPartial func(string)) (string, error) {
	if len(clip.PCM) == 0 {
		return "", nil
	}
	if n.info.WSServerPath != "" {
		if txt, err := n.transcribeWS(ctx, clip, onPartial); err == nil {
			return txt, nil
		}
		// Fall back to CLI if WebSocket sidecar fails unexpectedly.
		if n.info.BinaryPath == "" {
			return "", fmt.Errorf("nemotron websocket server failed and CLI fallback missing")
		}
	}
	return n.transcribeCLI(ctx, clip)
}

func (n *NemotronTranscriber) transcribeWS(ctx context.Context, clip AudioClip, onPartial func(string)) (string, error) {
	args := []string{
		"--encoder=" + n.info.EncoderPath,
		"--decoder=" + n.info.DecoderPath,
		"--joiner=" + n.info.JoinerPath,
		"--tokens=" + n.info.TokensPath,
		"--num-threads=" + strconv.Itoa(n.threads),
		"--decoding-method=greedy_search",
	}
	key := "nemo-ws|" + n.info.WSServerPath + "|" + strings.Join(args, "|")
	addr, err := ensureSherpaServer(key, n.info.WSServerPath, args)
	if err != nil {
		return "", err
	}
	ws, err := dialLocalWS(addr, 5*time.Second)
	if err != nil {
		return "", err
	}
	defer ws.Close()

	// Nemotron 3.5 expects 16 kHz mono float32 PCM chunks.
	samples := pcm16ToFloat32Bytes(clip.PCM, clip.SampleRate, DefaultSampleRate)
	// Append 0.64s trailing silence so cache-aware RNNT flushes final tokens.
	tailPad := make([]byte, (DefaultSampleRate*64/100)*4)
	samples = append(samples, tailPad...)

	const chunkBytes = 2560 * 4 // 160ms @ 16kHz float32
	for off := 0; off < len(samples); off += chunkBytes {
		if ctx != nil && ctx.Err() != nil {
			return "", ctx.Err()
		}
		end := min(off+chunkBytes, len(samples))
		if err := ws.SendBinary(samples[off:end]); err != nil {
			return "", err
		}
	}
	if err := ws.SendText("Done"); err != nil {
		return "", err
	}

	var segments []string
	lastSeg := -1
	var lastText string
	for {
		if ctx != nil && ctx.Err() != nil {
			return "", ctx.Err()
		}
		msg, err := ws.ReadText(20 * time.Second)
		if err != nil {
			if err == io.EOF {
				break
			}
			// If we already collected text and server closed cleanly on Done, stop.
			if lastText != "" || len(segments) > 0 {
				break
			}
			return "", err
		}
		trim := strings.TrimSpace(msg)
		if trim == "" || trim == "Done!" {
			break
		}
		txt, seg, hasSeg, ok := parseSherpaJSONText(trim)
		if !ok {
			if txt = trim; txt != "" {
				lastText = txt
			}
			continue
		}
		if hasSeg {
			if seg > lastSeg && lastSeg >= 0 {
				if lastText != "" {
					segments = append(segments, lastText)
				}
				lastText = ""
			}
			lastSeg = seg
		}
		if txt != "" {
			lastText = txt
			if onPartial != nil {
				combined := strings.TrimSpace(strings.Join(append(append([]string(nil), segments...), lastText), " "))
				onPartial(combined)
			}
		}
	}
	if lastText != "" {
		segments = append(segments, lastText)
	}
	return strings.TrimSpace(strings.Join(segments, " ")), nil
}

func (n *NemotronTranscriber) transcribeCLI(ctx context.Context, clip AudioClip) (string, error) {
	tmp, err := os.CreateTemp("", "gotta-nemo-*.wav")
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

	args := []string{
		"--encoder=" + n.info.EncoderPath,
		"--decoder=" + n.info.DecoderPath,
		"--joiner=" + n.info.JoinerPath,
		"--tokens=" + n.info.TokensPath,
		"--num-threads=" + strconv.Itoa(n.threads),
		tmpPath,
	}
	cmd := exec.CommandContext(ctx, n.info.BinaryPath, args...)
	hideConsoleWindow(cmd)
	var out, stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("sherpa-onnx nemotron failed: %s", msg)
	}
	if txt := ParseSherpaOutput(out.String()); txt != "" {
		return txt, nil
	}
	return ParseSherpaOutput(stderr.String()), nil
}
