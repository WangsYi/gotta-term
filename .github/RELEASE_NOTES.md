## Gotta (`gotta-term`) v{{VERSION}}
{{BETA_ZH}}

### 下载选择
- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows 安装包。
- **`gotta.exe`** — 免安装便携版 Windows 可执行文件。
- **`gotta-cli.exe`** — 独立命令行工具。
- **`SHA256SUMS.txt`** — 全部 Windows 产物的 SHA-256 校验值。
- **`release-manifest.json`** — 版本与更新渠道清单。

### 本次更新
- **新增右侧栏 btop 风格「性能」面板**：与「文件」「Git」同级显示在右侧检视面板（快捷键 `Alt+3`，支持布局持久化），自动跟随当前窗格主机并支持手动切换 / 定位跟随 / `2s` 暂停恢复与手动刷新（隐藏或切离时自动停用轮询）。基于全新零 CGO 的 `internal/sysmon` 包实现本机 Windows 纯 Win32 零闪烁采集及 WSL/SSH 单次脚本采集，展示 CPU 历史柱图与 4 列多核微条、内存/交换分段条、NVIDIA GPU（兼容 GB10 统一内存 `[N/A]` 字段显示「统一内存」）、上下行网络速率与双 sparkline、磁盘用量及可按 `CPU / MEM / PID` 排序的进程表。
- **修复已关闭后台窗格/代理重启后复活**：`daemon.killPane` 立即标记 `killed` 并删除 `resume.json` 中的对应记录（`onResume` 不再回写已 kill 窗格），`KillBackgroundPane` 与 `killDaemonLeaf` 同步调用 `ClearResume` 兼容旧版运行中的 daemon，且 `restoreResumes` 按 `(cwd, argv)` 去重并清理重复项。

---

### Downloads (English)
{{BETA_EN}}

- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows installer.
- **`gotta.exe`** — Portable standalone Windows executable.
- **`gotta-cli.exe`** — Standalone CLI binary.
- **`SHA256SUMS.txt`** — SHA-256 checksums for all Windows binaries.
- **`release-manifest.json`** — Version and channel manifest.

### What's New
- **btop-style Performance panel**: Added a primary **Perf** tab alongside **Files** and **Git** in the right inspector drawer (`Alt+3`, persisted across restarts). It auto-follows the focused pane's host with a target switcher, follow-lock toggle, `2s` pause/resume pill, and manual refresh (polling stops automatically when hidden). Powered by the new zero-CGO `internal/sysmon` package using pure Win32 syscalls on Windows (zero console flashing) and a single POSIX script over WSL/SSH, displaying CPU sparklines and 4-column per-core micro-bars, segmented RAM/Swap bars, NVIDIA GPU stats (gracefully handling GB10 unified-memory `[N/A]` fields with a `Unified` badge), dual network sparklines, disk usage bars, and a sortable `CPU / MEM / PID` process list.
- **Fixed killed background panes resurrecting on restart**: `daemon.killPane` now marks the pane `killed` and deletes its `resume.json` record immediately (preventing late `onResume` writes). `KillBackgroundPane` and `killDaemonLeaf` also call `ClearResume` for compatibility with older running daemons, and `restoreResumes` deduplicates entries by `(cwd, argv)`.

### SHA-256 校验和 / Checksums
```
{{CHECKSUMS}}
```
