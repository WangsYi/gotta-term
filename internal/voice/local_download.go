package voice

import (
	"archive/tar"
	"compress/bzip2"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// DownloadLocalRuntime downloads the sherpa-onnx Windows CLI and SenseVoiceSmall
// INT8 tar.bz2 archives into dir using pure-Go compress/bzip2 + archive/tar.
// If mirrorPrefix is set (e.g. "https://ghproxy.net/"), it prefixes GitHub URLs.
func DownloadLocalRuntime(ctx context.Context, dir, mirrorPrefix string, onProgress func(stage string, done, total int64)) error {
	if strings.TrimSpace(dir) == "" {
		return fmt.Errorf("target voice directory is empty")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	applyMirror := func(u string) string {
		m := strings.TrimRight(strings.TrimSpace(mirrorPrefix), "/")
		if m != "" && strings.HasPrefix(u, "https://github.com/") {
			return m + "/" + u
		}
		return u
	}
	jobs := []struct {
		stage string
		url   string
	}{
		{"sherpa-onnx", applyMirror(DefaultSherpaDownloadURL)},
		{"SenseVoiceSmall INT8", applyMirror(DefaultSenseVoiceURL)},
	}
	cli := &http.Client{Timeout: 10 * time.Minute}
	for _, job := range jobs {
		if err := downloadAndExtractTarBZ2(ctx, cli, job.url, dir, job.stage, onProgress); err != nil {
			return fmt.Errorf("download %s: %w", job.stage, err)
		}
	}
	info := LocalStatus(dir)
	if !info.Installed {
		return fmt.Errorf("downloaded archive incomplete (%s)", info.MissingHint)
	}
	return nil
}

// DownloadNemotronRuntime downloads sherpa-onnx v2.0.4 (if not already present)
// and the NVIDIA Nemotron 3.5 ASR 0.6B (160ms INT8) archive into dir.
func DownloadNemotronRuntime(ctx context.Context, dir, mirrorPrefix string, onProgress func(stage string, done, total int64)) error {
	if strings.TrimSpace(dir) == "" {
		return fmt.Errorf("target voice directory is empty")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	applyMirror := func(u string) string {
		m := strings.TrimRight(strings.TrimSpace(mirrorPrefix), "/")
		if m != "" && strings.HasPrefix(u, "https://github.com/") {
			return m + "/" + u
		}
		return u
	}
	cli := &http.Client{Timeout: 15 * time.Minute}
	cur := NemotronStatus(dir)
	if cur.WSServerPath == "" && cur.BinaryPath == "" {
		if err := downloadAndExtractTarBZ2(ctx, cli, applyMirror(DefaultSherpaDownloadURL), dir, "sherpa-onnx", onProgress); err != nil {
			return fmt.Errorf("download sherpa-onnx: %w", err)
		}
	}
	if err := downloadAndExtractTarBZ2(ctx, cli, applyMirror(DefaultNemotronURL), dir, "Nemotron 3.5 ASR INT8", onProgress); err != nil {
		return fmt.Errorf("download Nemotron 3.5 ASR: %w", err)
	}
	info := NemotronStatus(dir)
	if !info.Installed {
		return fmt.Errorf("downloaded archive incomplete (%s)", info.MissingHint)
	}
	return nil
}

func downloadAndExtractTarBZ2(ctx context.Context, cli *http.Client, rawURL, dstDir, stage string, onProgress func(string, int64, int64)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	resp, err := cli.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	tmp, err := os.CreateTemp(dstDir, "dl-*.tar.bz2")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)

	total := resp.ContentLength
	buf := make([]byte, 64*1024)
	var written int64
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := tmp.Write(buf[:n]); werr != nil {
				_ = tmp.Close()
				return werr
			}
			written += int64(n)
			if onProgress != nil {
				onProgress(stage, written, total)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			_ = tmp.Close()
			return rerr
		}
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		_ = tmp.Close()
		return err
	}
	defer tmp.Close()

	cleanDst := filepath.Clean(dstDir) + string(filepath.Separator)
	tr := tar.NewReader(bzip2.NewReader(tmp))
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		name := filepath.Clean(hdr.Name)
		if filepath.IsAbs(name) || strings.HasPrefix(name, "..") {
			continue
		}
		target := filepath.Join(dstDir, name)
		if !strings.HasPrefix(filepath.Clean(target)+string(filepath.Separator), cleanDst) && filepath.Clean(target) != filepath.Clean(dstDir) {
			continue
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			mode := os.FileMode(hdr.Mode) & 0o777
			if mode == 0 {
				mode = 0o644
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
			if err != nil {
				return err
			}
			if _, err := io.Copy(f, tr); err != nil {
				_ = f.Close()
				return err
			}
			_ = f.Close()
		}
	}
	return nil
}
