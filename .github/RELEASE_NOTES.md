## Gotta (`gotta-term`) v{{VERSION}}
{{BETA_ZH}}

### 下载选择
- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows 安装包。
- **`gotta.exe`** — 免安装便携版 Windows 可执行文件。
- **`gotta-cli.exe`** — 独立命令行工具。
- **`SHA256SUMS.txt`** — 全部 Windows 产物的 SHA-256 校验值。
- **`release-manifest.json`** — 版本与更新渠道清单。

### 本次更新
- **CLI / 终端 / Daemon 全量对标 Rex**：
  - `gotta-cli` 统一标准退出码（0/1/2/3/4/130，且 `wait`/`run --wait` 透传子进程退出码），新增 `events` 实时事件流、`send --submit`、`capture --format text|vt --unwrap`、`wait --for/--pattern/--status --json`、`focus`/`zoom`/`swap`/`resize`、`notify`/`open`、`whoami`、`agent ls|presets|inspect|send|approve|stop|rename|kill`、`api list|describe|call`、`hosts ls|check`、`forward -L|open`、`server logs|install`、`skill show|setup --server` 及全局 `-q`/`--all`。
  - Daemon 与终端协议完整支持 **OSC 7501** 层级 `id` 与紧急度汇总、**OSC 9;4** 进度条（`pane.progress`）、**OSC 9/777/99** 桌面通知（`pane.notify`）、**OSC 7577** 恢复信任策略（`resume_policy.toml`，默认剥离危险参数）、升级无头 `ScreenBuffer` 光标定位、修复 daemon 托管 Claude 漏传 `ClaudeMCPConfig` 与 `GOTTA_*` 注入、新增可选 **HTTP/SSE Web Companion** 控制台（`--http-listen` / `daemon.web_companion_addr`），并新增 `gotta-skill-v2`（含 Claude `SessionStart` hook）与 macOS `darwin/{amd64,arm64}` 远端 daemon 交叉构建。
  - 生产裸终端正式支持 `libghostty-vt` 页内搜索（`Ctrl+Shift+F`）与 **Vim 键盘复制模式**（`Ctrl+Shift+M`）；本地 GUI 标签/分屏默认走 `gotta-daemon` 持久化；新增侧栏 **Activity Mode**（`Ctrl+.`，支持优先级/会话分组）、2px 实时进度条、CLI Agent 桌面通知、**跳转下一个需关注 Agent**（`Alt+A`）、**手动标未读**（`Alt+U`）、**Go to Anything**（`Ctrl+P`）、Overview 快捷键（`Alt+O`）及全部 `ui.action` / 分屏缩放快捷键。
- **结构化聊天与工作台全量对标 Kettu**：
  - **审批安全与快捷操作**：破坏性操作审批新增二次确认护栏、空输入框支持单键 `Enter` 审批非破坏操作、实时 `cwd` 变化自动失效按目录 Allow-Always 并收紧命令前缀绑定、Info 面板支持查看与撤销 Allow-Always；修复窗口失焦通知判定并在后台完成/阻塞/报错时自动标未读。
  - **输入框防丢失、Diff 高亮与 Artifacts**：发送失败自动保留草稿与附件、20 MiB 负载预检与大图自动压缩、`Esc` 关闭 `/`/`@`/`$` 弹窗不再清空草稿、支持聊天内搜索（`OpenFind`）、队列上下重排与取消后一键恢复排空（Drain Queue）；工具卡片与 Markdown ```` ```diff ```` 新增 `+/-` 高亮，输入框上方展示可折叠实时 `DiffSummary`；新增右侧 **Artifacts** 面板（版本切换、预览/导出、行内批注一键回填聊天框）与 `ui_create_artifact`/`ui_update_artifact` MCP 工具。
  - **缓存过期环、用量汇总与 Overview 升级**：新增 Prompt 缓存过期倒计时环（5m/1h TTL）、上下文压缩计数、单轮耗时/TPS/费用、Turn Outline 跳转、窄屏自适应折叠与图标化精修；Overview“需要你处理”接入阻塞型 `ui_ask_form`、展开命令/Diff、`Allow Always`、`A`/`D` 快捷键、出错会话内联 `重试` 及今日 Token/缓存/费用汇总。
- **缺陷修复**：修复真机打开 Overview 时 `HistoryStore.listWithHomeImpl` 重入 `h.mu` 自死锁问题，以及 daemon 解析 `OSC 7` 未剥离 `;gotta=<nonce>` 后缀导致工作目录异常的问题。

---

### Downloads (English)
{{BETA_EN}}

- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows installer.
- **`gotta.exe`** — Portable standalone Windows executable.
- **`gotta-cli.exe`** — Standalone CLI binary.
- **`SHA256SUMS.txt`** — SHA-256 checksums for all Windows binaries.
- **`release-manifest.json`** — Version and channel manifest.

### What's New
- **Rex parity for CLI, Terminal & Daemon**:
  - Standardized Rex exit codes (`0`/`1`/`2`/`3`/`4`/`130`, child exit code on `wait`/`run --wait`) and expanded `gotta-cli` with global `-q`/`--all`, `events` NDJSON streaming, `send --submit`, `capture --format text|vt --unwrap`, `wait --for/--pattern/--status --json`, `focus`/`zoom`/`swap`/`resize`, `notify`/`open`, `whoami`, `agent ls|presets|inspect|send|approve|stop|rename|kill`, `api list|describe|call`, `hosts ls|check`, `forward -L|open`, `server logs|install`, and `skill show|setup --server`.
  - Upgraded daemon & terminal protocols with hierarchical **OSC 7501** status rollup/cascading clear, **OSC 9;4** progress (`pane.progress`), **OSC 9/777/99** desktop notifications (`pane.notify`), **OSC 7577** resume trust policy (`resume_policy.toml` stripping dangerous flags by default), cursor-aware headless `ScreenBuffer`, fixed `CreateAgentRequest.ClaudeMCPConfig` & `GOTTA_*` env injection, opt-in **HTTP/SSE Web Companion** UI (`--http-listen` / `daemon.web_companion_addr`), `gotta-skill-v2` (with Claude `SessionStart` hook), and `darwin/{amd64,arm64}` remote daemon builds.
  - Enabled `libghostty-vt` in-terminal search (`Ctrl+Shift+F`) and **Vim Keyboard Copy Mode** (`Ctrl+Shift+M`) on bare/daemon panes; defaulted local GUI tabs/splits to persistent `gotta-daemon`; added sidebar **Activity Mode** (`Ctrl+.`, priority/session grouping), 2px live progress bars, CLI agent desktop notifications, **Jump to Next Needs-Attention Agent** (`Alt+A`), **Mark Unread** (`Alt+U`), **Go to Anything** (`Ctrl+P`), Overview shortcut (`Alt+O`), and full `ui.action` & split-resize handling.
- **Kettu parity for Structured Chat & Workbench**:
  - **Approval safety & lifecycle**: 2-step confirmation guard for destructive approvals in chat & Overview, empty-composer single-key `Enter` approval for non-destructive prompts, live `cwd`-based Allow-Always invalidation with tightened command-prefix keys + Revoke UI in Inspector, focus-aware notification gating, and automatic background tab unread markers.
  - **Composer resilience, inline diffs & Artifacts**: Preserved drafts & attachments on send failure, 20 MiB payload preflight with automatic image compression, non-destructive `Esc` on `/`/`@`/`$` pickers, in-chat search (`OpenFind`), prompt queue reorder & post-cancel Drain CTA; `+/-` diff tinting in tool cards, markdown ```` ```diff ```` fences, and collapsible live `DiffSummary`; new **Artifacts** right drawer tab (`v1..vN` versions, preview/export, inline annotations feeding back to composer) + `ui_create_artifact`/`ui_update_artifact` MCP tools.
  - **Cache ring, usage & Overview upgrades**: Added Prompt Cache Expiry Ring (5m/1h TTL), compaction counter, per-turn metrics/cost, Turn Outline jump, narrow-width responsive composer & icon-first ghost controls; upgraded Overview "Needs You" inbox with `ui_ask_form` cards, expandable command/diff, `Allow Always`, `A`/`D` shortcuts, errored-session inline `Retry`, and daily Usage & Cost summary.
- **Bug fixes**: Fixed a production UI self-deadlock in `HistoryStore.listWithHomeImpl` when opening Overview with cached `ResumeByFile` sessions, and stripped `;gotta=<nonce>` suffixes in daemon `parseOSC7Cwd`.

### SHA-256 校验和 / Checksums
```
{{CHECKSUMS}}
```
