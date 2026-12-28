## Gotta (`gotta-term`) v{{VERSION}}
{{BETA_ZH}}

### 下载选择
- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows 安装包。
- **`gotta.exe`** — 免安装便携版 Windows 可执行文件。
- **`gotta-cli.exe`** — 独立命令行工具。
- **`SHA256SUMS.txt`** — 全部 Windows 产物的 SHA-256 校验值。
- **`release-manifest.json`** — 版本与更新渠道清单。

### 本次更新
- **修复会话断流/挂起后卡住且点击停止无效**：
  - `AttachAgent` 事件流断开时通过 `MarkRemoteDisconnected` 立即退出 `StateWorking` 并展示断连原因，不再静默冻结在运行中状态。
  - `Session.Cancel()` 在 RPC/驱动失败时立即回滚 `__stopping__`，命中 `daemon client closed` / `ssh: not connected` / `session closed` 等断连错误时直接切到 `StateError`。
  - `AttachDaemonClient` 替换旧连接时自动重挂已挂载的 daemon 代理会话；`StopSession()` 遇到 SSH 断连或关闭错误时自动触发重挂/重连。
  - ACP 驱动（OpenCode）为 `session/prompt` 绑定可取消的 turn context，并在 `Cancel()` 发送 `session/cancel` 后加入 5 秒宽限期兜底（写管道失败时立即中止），防止远端工具卡死导致会话永久锁死。
- **优化聊天会话滚动流畅度与外网远程桌面体验**：
  - 为 Markdown 行内解析（`parseInlineRuns`）与代码语法分词高亮（`tokenizeCodeLine`）增加有界缓存，避免滚动每一帧重复解析与高亮。
  - 收紧长对话虚拟化 `overscan`（`600px` → `260px`），并将运行超过 2 分钟会话的计时刷新与时间线重分组周期从 `1s` 降为 `10s`，大幅降低外网 RDP 下的重绘开销。
- **完善 LSP 代码查看与导航体验**：
  - 新增 LSP `documentHighlight`（读写语义高亮）、`Call Hierarchy`、`Type Hierarchy` 与多服务聚合 `WorkspaceSymbols`（`Ctrl+T` / `#` 前缀）。
  - 新增导航历史（`Alt+Left` / `Alt+Right`）、内联代码速览 Peek（`Alt+F12`）、Git Diff 边栏、可折叠右侧大纲栏（含零延迟结构化回退解析）、增强 Hover 操作条、代码折叠切换、面包屑同级目录速切、底部四标签代码面板（问题 / 引用 / 层级 / 大纲，含引用实时分栏预览）与真双栏并排编辑对比。

---

### Downloads (English)
{{BETA_EN}}

- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows installer.
- **`gotta.exe`** — Portable standalone Windows executable.
- **`gotta-cli.exe`** — Standalone CLI binary.
- **`SHA256SUMS.txt`** — SHA-256 checksums for all Windows binaries.
- **`release-manifest.json`** — Version and channel manifest.

### What's New
- **Fixed stuck sessions & unresponsive Stop on disconnect or hung ACP turns**:
  - Added `MarkRemoteDisconnected` when the `AttachAgent` event stream drops unexpectedly, clearing `StateWorking` and `__stopping__` instead of freezing silently.
  - Made `Session.Cancel()` roll back `__stopping__` on RPC/driver errors and transition to `StateError` on fatal disconnect errors (`daemon client closed`, `ssh: not connected`, `session closed`).
  - `AttachDaemonClient` now reattaches already-bound daemon-backed agent leaves when replacing a closed client, and `StopSession()` triggers remote reconnect/reattach on disconnect errors.
  - Bound `session/prompt` in `acpDriver` (OpenCode) to a cancellable turn context and added a 5s cancel grace-period fallback (immediate abort on write error) so a hung subprocess or tool call cannot lock a session forever.
- **Improved chat scroll performance & reduced WAN RDP redraw load**:
  - Added bounded caches for Markdown inline run parsing (`parseInlineRuns`) and syntax-highlighted code tokenization (`tokenizeCodeLine`).
  - Tightened timeline virtualization `overscan` from `600px` to `260px` and throttled elapsed ticks and timeline regrouping from `1s` to `10s` for turns running longer than 2 minutes.
- **Complete LSP code viewing & navigation**:
  - Added LSP `documentHighlight` (read/write highlights), `Call Hierarchy`, `Type Hierarchy`, and cross-server `WorkspaceSymbols` (`Ctrl+T` / `#` prefix).
  - Added navigation history (`Alt+Left` / `Alt+Right`), inline code Peek (`Alt+F12`), Git Diff gutter bars, collapsible side outline rail (with zero-LSP fallback outline), rich Hover quick-action bar, code folding controls, breadcrumb sibling directory picker, upgraded 4-tab bottom dock (Problems / References / Hierarchy / Outline with live References preview), and true side-by-side editor splits.

### SHA-256 校验和 / Checksums
```
{{CHECKSUMS}}
```
