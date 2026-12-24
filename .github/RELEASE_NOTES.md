## Gotta (`gotta-term`) v{{VERSION}}
{{BETA_ZH}}

### 下载选择
- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows 安装包。
- **`gotta.exe`** — 免安装便携版 Windows 可执行文件。
- **`gotta-cli.exe`** — 独立命令行工具。
- **`SHA256SUMS.txt`** — 全部 Windows 产物的 SHA-256 校验值。
- **`release-manifest.json`** — 版本与更新渠道清单。

### 本次更新
- **新开与分屏终端默认进入当前激活项目目录**：修复 SSH `makeSSHPaneIn` / `sshIntegrateIn` 因 `seenCWD=""` 误判提前返回、跳过 `cd` 和 OSC 7 注入的 bug，新增 `sshCDCommand` 支持 `/` 绝对路径与 `~/` 家目录相对路径；在 `addTabLike`、`Tab.Split`、`AddTabSSH`、`newSessionMenu` 及会话恢复中统一按当前激活项目目录启动，并在 `LaunchAgent` SSH 分支复用 `waitOrConnectRemoteDaemon`。
- **支持重启 Agent 会话以重新加载配置**：新增 `RestartAgentSession`，自动结束旧 daemon 进程并清除 `(targetID, agentID)` 模型缓存后原位续传会话历史、模型/thinking/yolo 与草稿附件；提供窗格顶栏 `Refresh` 图标按钮、`/restart` 斜杠命令及标签/侧栏右键菜单入口。

---

### Downloads (English)
{{BETA_EN}}

- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows installer.
- **`gotta.exe`** — Portable standalone Windows executable.
- **`gotta-cli.exe`** — Standalone CLI binary.
- **`SHA256SUMS.txt`** — SHA-256 checksums for all Windows binaries.
- **`release-manifest.json`** — Version and channel manifest.

### What's New
- **Default terminal directory follows the active project**: Fixed a bug where `makeSSHPaneIn` passed `seenCWD=""` to `sshIntegrateIn`, causing `s.CWD() != seenCWD` to return immediately without sending `cd` or installing the OSC 7 hook. Added `sshCDCommand` (supporting `/` and `~/` paths) and updated `addTabLike`, `Tab.Split`, `AddTabSSH`, `newSessionMenu`, and session restore to inherit the active project's target and directory; `LaunchAgent` SSH now reuses `waitOrConnectRemoteDaemon`.
- **Restart Agent session to reload config**: Added `RestartAgentSession`, which kills any previous daemon agent entry, clears cached models for `(targetID, agentID)`, and replaces the pane in place while preserving resume token, model/thinking/yolo settings, transcript, and draft prompt/attachments. Trigger it from the pane header `Refresh` icon button, `/restart` slash command, or the tab/sidebar context menu.

### SHA-256 校验和 / Checksums
```
{{CHECKSUMS}}
```
