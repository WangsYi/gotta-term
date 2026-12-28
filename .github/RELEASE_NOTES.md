## Gotta (`gotta-term`) v{{VERSION}}
{{BETA_ZH}}

### 下载选择
- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows 安装包。
- **`gotta.exe`** — 免安装便携版 Windows 可执行文件。
- **`gotta-cli.exe`** — 独立命令行工具。
- **`SHA256SUMS.txt`** — 全部 Windows 产物的 SHA-256 校验值。
- **`release-manifest.json`** — 版本与更新渠道清单。

### 本次更新
- **本地离线语音双模型升级：SenseVoice Small INT8 常驻预热 + 新增 Nemotron 3.5 ASR (0.6B) 流式引擎**：
  - 新增纯 Go RFC 6455 loopback WebSocket 客户端与驻留 sidecar 服务池（零 cgo、零新增 `go.mod` 依赖、按需懒启动、5 分钟空闲自动回收、退出时自动清理）。
  - **SenseVoice Small INT8** 优先走常驻 `sherpa-onnx-offline-websocket-server.exe`（默认运行时升级至 `sherpa-onnx v2.0.4 static MT no-tts`），彻底消除每次说话重新冷启动进程加载 230 MB 模型的延迟：**实测中文识别耗时从 `5.33s` 降至 `~186ms`（提速近 30 倍）**。
  - 新增独立 **Nemotron 3.5 ASR (0.6B 160ms INT8)** 流式引擎，走常驻 `sherpa-onnx-online-websocket-server.exe` 分块流式推理并支持实时回调 `onPartial`（实测首字延迟 `~750–880ms`）；支持自动重采样至 16 kHz 并修复 `segment` 递增时的重复文本输出。
  - 在 **设置 → 语音 → 识别引擎** 中并列独立提供 `SenseVoice` 与 `Nemotron 3.5`，各自显示安装状态与一键下载。
- **修复代理配置页「登录」按钮只打开空终端的问题**：
  - `LaunchAgentRequest` 新增 `ExtraArgs` 并透传至 `agentcli.BuildCommand`。
  - 点击 **「登录」** 现直接在新标签页执行对应认证命令（如 `mcode.cmd login`、`codex login`、`opencode auth login`、`kimi login`、`cursor-agent login`、`cline auth`、`goose configure`），并自动关闭设置弹窗，立刻显示 OAuth URL / 授权码。

---

### Downloads (English)
{{BETA_EN}}

- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows installer.
- **`gotta.exe`** — Portable standalone Windows executable.
- **`gotta-cli.exe`** — Standalone CLI binary.
- **`SHA256SUMS.txt`** — SHA-256 checksums for all Windows binaries.
- **`release-manifest.json`** — Version and channel manifest.

### What's New
- **Local offline voice upgraded with warm WS sidecars + NVIDIA Nemotron 3.5 ASR (0.6B) streaming**:
  - Added a zero-dependency pure-Go RFC 6455 loopback WebSocket client and lazy warm sidecar pool (`5m` idle auto-shutdown + clean exit via `StopAllSherpaServers`).
  - **SenseVoice Small INT8** now runs over a resident `sherpa-onnx-offline-websocket-server` (default runtime upgraded to `sherpa-onnx v2.0.4 static MT no-tts`), eliminating the `~5.3s` per-utterance cold start and cutting warm Chinese recognition to **`~186ms`**.
  - Added standalone **Nemotron 3.5 ASR (0.6B 160ms INT8)** streaming support via `sherpa-onnx-online-websocket-server` with live `onPartial` streaming callbacks (`~750–880ms` first partial), 16 kHz linear resampling, and duplicate-segment fix.
  - Exposed `SenseVoice` and `Nemotron 3.5` as separate providers in **Settings → Voice** with independent status detection and one-click download.
- **Fixed agent "Login" button opening an idle shell**:
  - Added `ExtraArgs` to `LaunchAgentRequest` and forwarded it to `agentcli.BuildCommand`.
  - Clicking **Login** now launches the exact native auth command (e.g. `mcode login`, `codex login`, `opencode auth login`, `kimi login`, `cursor-agent login`, `cline auth`, `goose configure`) in a dedicated tab and automatically closes the Settings modal.

### SHA-256 校验和 / Checksums
```
{{CHECKSUMS}}
```
