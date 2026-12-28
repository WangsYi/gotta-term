## Gotta (`gotta-term`) v{{VERSION}}
{{BETA_ZH}}

### 下载选择
- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows 安装包。
- **`gotta.exe`** — 免安装便携版 Windows 可执行文件。
- **`gotta-cli.exe`** — 独立命令行工具。
- **`SHA256SUMS.txt`** — 全部 Windows 产物的 SHA-256 校验值。
- **`release-manifest.json`** — 版本与更新渠道清单。

### 本次更新
- **修复更新后 Codex 会话重复及回复丢失上下文的问题**：
  - `driver_codex.go` 在 `thread/resume` 失败后先等待 `300ms` 重试一次；若仍失败，不再静默回退到空的 `thread/start`，而是发出 `resume_fallback` 事件（显式记录原 `threadID` 与原因），并且不再对回退后的新线程加载旧的本地历史。
  - `session.go` 收到 `resume_fallback` 时自动生成 `BuildHandoffContext` 注入 `pendingHandoff`（确保下一条消息携带历史上下文摘要），并在时间线中追加可见警告。
  - `FallbackFreshOnResumeErr`（守护进程与直连两条路径）触发回退时统一显示中英文提示；`packNodeWithKeep` 在重连期间 `snap.SessionID` 暂时为空时保留 `pendingRestore.AgentResumeToken`。
- **修复并发重连重复挂 tab 与守护进程升级接管竞态**：
  - `ReattachBackgroundAgent` 在回到 UI 线程挂载前二次校验 `findDaemonAgentTabAndLeaf`，防止并发重连生成重复标签页。
  - `AttachDaemonClient` 替换旧的已关闭 `oldCli` 后将 `reattachPendingAgentLeafOpt` 的 `replaceLive` 由 `false` 修正为 `true`，解决新守护进程接管时关闭新连接或遇到 `not found` 卡在 `exited` 的问题（`TestEndToEndDaemonUpgradeFallbackFreshAndSendPrompt` 恢复为 `0.10s` PASS）。

---

### Downloads (English)
{{BETA_EN}}

- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows installer.
- **`gotta.exe`** — Portable standalone Windows executable.
- **`gotta-cli.exe`** — Standalone CLI binary.
- **`SHA256SUMS.txt`** — SHA-256 checksums for all Windows binaries.
- **`release-manifest.json`** — Version and channel manifest.

### What's New
- **Fixed Codex session duplication and silent context loss on update/resume**:
  - `driver_codex.go` now retries `thread/resume` once after `300ms`; if it still fails, instead of silently falling back to an empty `thread/start`, it emits a `resume_fallback` event naming the failed `threadID` and error, and skips loading stale local history for the new thread.
  - `session.go` handles `resume_fallback` by populating `pendingHandoff` via `BuildHandoffContext` (so the next user prompt carries conversation context) and appending a visible system warning.
  - Added localized `gotta.agent.resume_fallback_notice` for `FallbackFreshOnResumeErr` (both daemon and direct paths), and preserved `pendingRestore.AgentResumeToken` during saves while `snap.SessionID` is still empty.
- **Fixed concurrent reattach tab duplication and daemon upgrade reattach race**:
  - `ReattachBackgroundAgent` now re-checks `findDaemonAgentTabAndLeaf` on the UI thread before mounting, closing any duplicate session if another concurrent reattach already mounted the tab.
  - `AttachDaemonClient` now passes `replaceLive = true` to `reattachPendingAgentLeafOpt` when replacing a closed `oldCli`, preventing new sessions from being discarded or stranded in `exited` state after daemon upgrades (`TestEndToEndDaemonUpgradeFallbackFreshAndSendPrompt` now passes in `0.10s`).

### SHA-256 校验和 / Checksums
```
{{CHECKSUMS}}
```
