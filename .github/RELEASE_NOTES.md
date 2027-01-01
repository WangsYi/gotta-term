## Gotta (`gotta-term`) v{{VERSION}}
{{BETA_ZH}}

### 下载选择
- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows 安装包。
- **`gotta.exe`** — 免安装便携版 Windows 可执行文件。
- **`gotta-cli.exe`** — 独立命令行工具。
- **`SHA256SUMS.txt`** — 全部 Windows 产物的 SHA-256 校验值。
- **`release-manifest.json`** — 版本与更新渠道清单。

### 本次更新
- **本地网关额度查询与稳定性修复**：
  - 支持统一查询并展示可查询额度服务商的余额与滚动窗口用量（含 Kimi For Coding、CommandCode、DeepSeek、Moonshot、OpenRouter、SiliconFlow、MiniMax Coding Plan、智谱 BigModel / Z.AI，以及 New API / One API 等兼容中转站自动探测），并提供鉴权接口 `GET /v1/gotta/quotas`。
  - 修复更新重启后本地网关未随应用自启动导致 `BYOK provider custom_provider:gotta-gateway upstream error: Connection error` 的问题：启动时先拉起网关，更新重启前主动释放端口，并在端口暂占时自动重试绑定。
- **视频播放预览与链接定位增强**：
  - 编辑器新增流式 HTTP Range 视频播放预览（`.mp4`/`.m4v`/`.webm`/`.mov`/`.ogv`/`.mkv`/`.avi` 等），本地与远程大文件按需分片加载、不拉爆内存，并提供系统默认播放器/下载回退与编码异常提示。
  - 聊天 Markdown 链接、工具调用文件 chip、编辑器 Markdown 预览与文件标签页右键支持「在右侧文件栏定位」（本地/WSL/SSH，自动展开父目录、显示隐藏段并滚动定位）与「在资源管理器中打开」（仅本地）。
  - 修复文件树嵌套层级缩进不明显问题，统一行高并补充对齐的竖向层级引导线。
- **MiniMax Code 与多 Agent 体验完善**：
  - 修复 MiniMax Code `custom_provider` 主模型无法选择思考强度的问题（自动补齐 `thinking.effortOptions` 与 `reasoning: true`，并解析 ACP `_meta["minimax-code/model"]` 思考档位与上下文上限）。
  - 完善 MiniMax YOLO 开关、Claude/Pi/Agy/OMP 集成与 Swarm 面板、聊天文件/URL 链接点击、多步提问 Tab 交互、待发送队列立即发送与错误去重。
- **Windows 体验与渲染优化**：
  - 升级 MyGo `v0.11.1` 并集成 2K/RDP DirectWrite 文字平滑设置（`MYGO_TEXT_SMOOTHING`）。
  - 修复 Windows 本地启动终端闪窗及 PowerShell `Ctrl+C` 不生效问题。
  - 支持无 GPU 环境自动切换轻量 CPU+GDI 软渲染与内存诊断释放。

---

### Downloads (English)
{{BETA_EN}}

- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows installer.
- **`gotta.exe`** — Portable standalone Windows executable.
- **`gotta-cli.exe`** — Standalone CLI binary.
- **`SHA256SUMS.txt`** — SHA-256 checksums for all Windows binaries.
- **`release-manifest.json`** — Version and channel manifest.

### What's New
- **Local gateway quota dashboard & auto-start reliability**:
  - Added unified provider quota & balance queries across Kimi For Coding, CommandCode, DeepSeek, Moonshot, OpenRouter, SiliconFlow, MiniMax Coding Plan, Zhipu BigModel / Z.AI, and auto-detected New API / One API compatible relays, with rolling window progress bars, reset countdowns, and `GET /v1/gotta/quotas`.
  - Fixed the local gateway failing to start automatically after app updates/restarts (causing `Connection error` against `gotta-gateway`): starts early on launch, stops cleanly before relaunch, and retries transient port conflicts automatically.
- **Streaming video preview & link locate/reveal**:
  - Added HTTP Range streaming video preview (`.mp4`, `.m4v`, `.webm`, `.mov`, `.ogv`, `.mkv`, `.avi`, etc.) in the editor pane without buffering multi-GB local or remote files into memory, with external player and remote download fallbacks.
  - Added right-click **Locate in Files** (local, WSL, and SSH — auto-expands ancestors, reveals hidden segments, scrolls into view) and **Open in Explorer** (local only) across chat links, tool-call file chips, editor Markdown previews, and editor tabs.
  - Fixed nested file tree indentation and added aligned vertical guide lines.
- **MiniMax Code & multi-agent improvements**:
  - Fixed MiniMax Code `custom_provider` primary models missing thinking effort options (auto-emits `thinking.effortOptions` + `reasoning: true` and parses ACP `_meta["minimax-code/model"]` metadata).
  - Improved MiniMax YOLO mode, Claude/Pi/Agy/OMP integrations, Swarm panel, clickable chat links, tabbed multi-question cards, immediate queue send, and error deduplication.
- **Windows UX & rendering**:
  - Upgraded to MyGo `v0.11.1` with 2K/RDP DirectWrite text smoothing control (`MYGO_TEXT_SMOOTHING`).
  - Fixed Windows local shell launch window flashes and PowerShell `Ctrl+C` handling.
  - Added automatic lightweight CPU+GDI rendering fallback when no GPU is present and memory diagnostics/release controls.

### SHA-256 校验和 / Checksums
```
{{CHECKSUMS}}
```
