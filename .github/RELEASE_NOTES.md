## Gotta (`gotta-term`) v{{VERSION}}
{{BETA_ZH}}

### 下载选择
- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows 安装包。
- **`gotta.exe`** — 免安装便携版 Windows 可执行文件。
- **`gotta-cli.exe`** — 独立命令行工具。
- **`SHA256SUMS.txt`** — 全部 Windows 产物的 SHA-256 校验值。
- **`release-manifest.json`** — 版本与更新渠道清单。

### 本次更新
- **单画布三栏新建会话面板（`机器 → 目录 / 项目 → 启动`）**：移除下拉菜单中堆砌的 `浏览其他文件夹… (host)` 与多页来回切换；左栏支持实时搜索机器，中栏升级为标准文件浏览器交互（`‹`/`›`/`↑`、面包屑与可编辑地址栏跳转、独立筛选框、显式 `+` 行内新建文件夹、`.*` 隐藏点文件夹开关、固定 `位置` 与右键完整文件菜单），右栏常驻一键启动 `终端` 与代理。
- **远端守护进程升级提醒与安全重启**：SSH 机器行在远端 `gotta-daemon` 版本落后时展示琥珀色 **`↑`** 图标（tooltip 显示旧→新版本），点击弹出含活动会话数的确认框后安全重启升级（解决旧 daemon 导致无 TPS/TTFT 等问题）。
- **分屏修复与操作栏精简**：修复 `Tab.Split` 在远程 SSH / WSL / 本地 `AgentSessionPane` 上的分屏逻辑（复用共享 SSH 连接并自动 `cd` 到远端目录、正确迁移节点元数据并清除 `Maxed`）；移除会话右上角重复的「移交」按钮，新增纯图标 **`分屏打开终端`** 按钮（在当前标签自动分屏）。
- **流畅度与微动效优化（P0 + P1）**：缓存 `sshconfig.Hosts`（按 `modTime`/`size`）、`shell.Available()`、`os.UserHomeDir()` 与 `parseMarkdownBlocks`（上限 512 条），新建面板每帧仅计算一次 `ListEnvTargets()`，新增 `GOTTA_DEBUG=1` 单帧 `>8ms` 耗时打点；为侧栏行、三栏新建面板与操作栏按钮统一接入 `160ms` 平滑悬停/选中过渡。
- **精简 Release Notes**：自本版本起仅展示当次版本变更。

---

### Downloads (English)
{{BETA_EN}}

- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows installer.
- **`gotta.exe`** — Portable standalone Windows executable.
- **`gotta-cli.exe`** — Standalone CLI binary.
- **`SHA256SUMS.txt`** — SHA-256 checksums for all Windows binaries.
- **`release-manifest.json`** — Version and channel manifest.

### What's New
- **Single-canvas 3-column Quick Launch (`Machine → Directory / Project → Launch`)**: Eliminated per-host `Browse folder… (host)` dropdown clutter and multi-view ping-ponging. Left column filters machines live; middle column provides a standard folder browser (`‹`/`›`/`↑`, breadcrumbs + editable path bar, separate filter input, explicit `+` inline New Folder, `.*` dotfile toggle, pinned Places, and full right-click file menu); right column keeps one-click Terminal & agent launching visible at all times.
- **Outdated remote daemon upgrade indicator**: SSH machine rows now show an amber **`↑`** icon whenever the running remote `gotta-daemon` is outdated (tooltip shows `old → new`), with a confirmation dialog displaying active session counts before restarting safely.
- **Split-pane fixes & action bar cleanup**: Fixed `Tab.Split` for remote SSH/WSL/local `AgentSessionPane` leaves (reuses shared SSH transport & `cd`s into the remote CWD, migrates daemon metadata cleanly, clears `Maxed`); removed the duplicate **Hand off** button from the pane action bar and added an icon-only **Open terminal in split** button.
- **Smoothness & micro-interaction polish (P0 + P1)**: Cached `sshconfig.Hosts` (by `modTime`/`size`), `shell.Available()`, `os.UserHomeDir()`, and `parseMarkdownBlocks` (512-entry cap); computed `ListEnvTargets()` once per frame in Quick Launch; added throttled `GOTTA_DEBUG=1` slow-frame logging (`>8ms`); unified `160ms` hover/selection color transitions across sidebar rows, Quick Launch columns, and pane action icons.
- **Per-release notes**: `.github/RELEASE_NOTES.md` now lists only the current release's changes.

### SHA-256 校验和 / Checksums
```
{{CHECKSUMS}}
```
