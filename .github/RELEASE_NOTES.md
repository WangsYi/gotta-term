## Gotta (`gotta-term`) v{{VERSION}}
{{BETA_ZH}}

### 下载选择
- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows 安装包。
- **`gotta.exe`** — 免安装便携版 Windows 可执行文件。
- **`gotta-cli.exe`** — 独立命令行工具。
- **`SHA256SUMS.txt`** — 全部 Windows 产物的 SHA-256 校验值。
- **`release-manifest.json`** — 版本与更新渠道清单。

### 本次更新
- **全操作即时反馈与代理特性补齐**：发送消息、停止、切换模型/思考等级/模式/Fast、压缩、清空、Fork、Review、Goal、Revert、重命名、重启、历史会话拉取与启动新结构化代理均改为第 0 帧乐观状态与加载提示（工作底栏实时计时、操作中 pill、`SideThreadPane` 待发送预览与错误提示）；补齐 Codex/Pi/Claude/ACP `Rename` 能力标志、远程 SSH Pi `ListSessions`（扫描 `~/.pi/agent/sessions`）、Claude `SetModel` 即时更新及 `/clear` 标题重置。
- **修复新建远程终端无反应与 SSH/WSL CLI 粘贴路径问题**：新建远程终端与远程 `SpawnDaemonTab`（规范化 `ssh:` 前缀）立即挂载连接占位窗格并支持状态提示与错误重试，断连/超时自动重连重试一次，普通远程终端在 daemon 不可用或挂载失败时自动原地降级为直连 SSH；在 daemon `attach`/`restore`/`reattach` 全链路配置 SSH/WSL 远程 `/tmp` 粘贴上传，修复 `settings.Current` 与 `CloseSources` 并发竞态。
- **修复 Codex 工具调用异常展开且无法折叠**：显式忽略 `userMessage`/`agentMessage`/`reasoning`/`plan` 的 `item/completed`，阻止幽灵工具调用与延迟 `outputDelta` 状态回退；单行截断多行命令标题与实时活动底栏，补全 `fileChange` 摘要与 diff 详情；同一轮 `turn/plan/updated` 原地更新并默认折叠计划行；`timelineItemsFor` 绑定 `Session.Rev()` 失效缓存并跳过不可见条目避免劈裂工作周期。
- **修复 Codex 子会话混入主会话与卡顿**：记录主线程轮次并拒绝读取主线程，在驱动与 `RefreshSubagentThread`（含 daemon 代理）双层剥离 fork 继承的主会话历史，改为 rune 安全截断；`SideThreadPane` 与 `SubagentsBoardPane` 按 `Session.Rev()` 缓存，默认折叠工具步骤组、prompt 与中间回复，大幅减少初始渲染输出。

---

### Downloads (English)
{{BETA_EN}}

- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows installer.
- **`gotta.exe`** — Portable standalone Windows executable.
- **`gotta-cli.exe`** — Standalone CLI binary.
- **`SHA256SUMS.txt`** — SHA-256 checksums for all Windows binaries.
- **`release-manifest.json`** — Version and channel manifest.

### What's New
- **Instant feedback & agent capability parity**: Added frame-0 optimistic states, live elapsed timer, pending action pill, resume/history loading spinners, and immediate placeholder mounting across send, stop, model/thinking/mode/fast, compact, clear, fork, review, goal, revert, rename, restart, and structured agent launch (plus pending preview in `SideThreadPane`); enabled `Rename` for Codex/Pi/Claude/ACP, implemented remote SSH Pi `ListSessions` (`~/.pi/agent/sessions`), immediate Claude `SetModel` updates, and `/clear` title resets.
- **Reliable remote terminal launch & SSH/WSL CLI paste upload**: `LaunchAgent` (`ssh:`) and `SpawnDaemonTab` (now stripping `ssh:` prefix) immediately mount a connecting placeholder pane with live status and Retry CTA, auto-reconnect once on disconnect/timeout, and fall back in-place to direct SSH for plain remote terminals when the remote daemon is unavailable; configured remote `/tmp` paste uploads across daemon attach/restore/reattach, and fixed `settings.Current` and `CloseSources` data races.
- **Fixed Codex tool-call unexpected expand & uncollapsible blocks**: Ignored non-tool `item/completed` events (`userMessage`, `agentMessage`, `reasoning`, `plan`), prevented late `outputDelta` from regressing terminal statuses, sanitized multiline command names and the live activity footer, populated `fileChange` summaries/diffs, merged same-turn `turn/plan/updated` in-place with collapsible plan rows, invalidated `timelineItemsFor` via `Session.Rev()`, and skipped invisible entries so cycles no longer split.
- **Isolated & optimized Codex subagent windows**: Filtered main-thread IDs, refused `thread/read(includeTurns=true)` on the main thread, stripped inherited parent turns in both `codexDriver.ReadSubagentThread` and `RefreshSubagentThread` (including daemon proxy responses) with rune-safe truncation, added `Session.Rev()` caching to `SideThreadPane`/`SubagentsBoardPane`, and defaulted tool step groups, user prompts, and intermediate assistant messages to collapsed summaries.

### SHA-256 校验和 / Checksums
```
{{CHECKSUMS}}
```
