## Gotta (`gotta-term`) v{{VERSION}}
{{BETA_ZH}}

### 下载选择
- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows 安装包。
- **`gotta.exe`** — 免安装便携版 Windows 可执行文件。
- **`gotta-cli.exe`** — 独立命令行工具。
- **`SHA256SUMS.txt`** — 全部 Windows 产物的 SHA-256 校验值。
- **`release-manifest.json`** — 版本与更新渠道清单。

### 本次更新
- **远端守护进程连接 singleflight 与孤儿清理**：新增 `waitOrConnectRemoteDaemon` 复用并发 SSH 连接，`LaunchStructuredAgent` 不再绕过 singleflight 并发直连顶掉旧连接；`AttachAgent` 失败时自动改用最新 client 重试，仍失败则立即 `KillAgent`，修复重复 `Pi 后台` 行及缺失 `daemon_agent_id` 问题。
- **远端守护进程一键重启升级加固与琥珀色胶囊按钮**：`RestartRemoteDaemon` 改为 `Shutdown` → 轮询 `Ping`（最长 `4s`）确认监听停止 → 经 SSH 等待记录的精确 PID 退出（超时仅对该 PID 发 `kill` 并安全清理归属 `daemon.json`）→ 再重连，确保首次点击即升级生效；侧栏机器分组与设置「代理与环境」页的升级入口统一改为高对比度琥珀色 **`↑ 升级`** 胶囊按钮。
- **远端重启后输入 `daemon client closed` 自动续传**：`isSSHDisconnectedErr` 新增匹配 `daemon client closed` / `daemon connection unavailable`；`reattachPendingAgentLeafOpt` 在 `replaceLive` 且新守护进程返回 `not found` 时自动基于当前会话快照恢复/续传（保留模型、thinking、yolo、`PriorEntries`），`submitPromptWithSteer` 优先复用活连接重挂避免误重连。
- **「代理与版本检测」升级按钮与 SSH 升级稳定性**：已最新 / 未检测 / 检测失败的 CLI 卡片不再常驻显示误导性 `[↑]` 按钮（仅在有新版本或无版本源时显示）；`UpgradeAgent` 同步进入 `Running` 状态即时展示「正在升级…」；`UpgradeSSH` / `UpgradeWSL` / `UpgradeLocal` 在命令前前置二进制所在目录至 `PATH`，并在复用失效 SSH 连接时自动关闭重连。

---

### Downloads (English)
{{BETA_EN}}

- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows installer.
- **`gotta.exe`** — Portable standalone Windows executable.
- **`gotta-cli.exe`** — Standalone CLI binary.
- **`SHA256SUMS.txt`** — SHA-256 checksums for all Windows binaries.
- **`release-manifest.json`** — Version and channel manifest.

### What's New
- **Remote daemon singleflight & orphan cleanup**: Added `waitOrConnectRemoteDaemon` so `LaunchStructuredAgent` joins in-flight SSH daemon dials instead of racing and dropping prior connections. Failed `AttachAgent` calls retry against the latest client and `KillAgent` on final failure, fixing duplicate background `Pi` rows and missing `daemon_agent_id` entries.
- **Reliable remote daemon restart & prominent amber pill**: `RestartRemoteDaemon` now sends `Shutdown`, polls `Ping` (up to `4s`) until the listener actually closes, waits over SSH for the exact recorded PID to exit (only sending `kill` to that PID if needed and cleaning `daemon.json` only when it matches that PID), and then reconnects so the first click upgrades reliably. Upgraded the sidebar machine group and Settings Agents header button to a high-contrast amber **`↑ Update`** pill.
- **Auto-resume after remote daemon restart**: `isSSHDisconnectedErr` now matches `daemon client closed` and `daemon connection unavailable`. When `replaceLive` reattach hits `not found`, `reattachPendingAgentLeafOpt` resumes from the live session snapshot (preserving model, thinking, yolo, and `PriorEntries`); `submitPromptWithSteer` prefers reattaching through the live client before triggering a reconnect.
- **Agents & Versions upgrade UI and SSH PATH fixes**: Hides the misleading permanent `[↑]` button on confirmed up-to-date, unchecked, or failed-check agent cards (showing it only when an update exists or no registry source is declared). `UpgradeAgent` marks `Running` synchronously for immediate UI feedback. `UpgradeSSH`, `UpgradeWSL`, and `UpgradeLocal` prepend the agent binary's directory to `PATH` and re-acquire dead cached SSH connections before running upgrades or probes.

### SHA-256 校验和 / Checksums
```
{{CHECKSUMS}}
```
