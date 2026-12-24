## Gotta (`gotta-term`) v{{VERSION}}
{{BETA_ZH}}

### 下载选择
- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows 安装包。
- **`gotta.exe`** — 免安装便携版 Windows 可执行文件。
- **`gotta-cli.exe`** — 独立命令行工具。
- **`SHA256SUMS.txt`** — 全部 Windows 产物的 SHA-256 校验值。
- **`release-manifest.json`** — 版本与更新渠道清单。

### 本次更新
- **子代理面板支持自动刷新**：`SubagentsBoardPane` 与 `SideThreadPane` 打开或新建子代理后自动拉取转录、运行中每 `2s` 自动轮询刷新并在结束时补拉最终结果（隐藏标签页或关闭窗格自动停刷）；daemon 代理的 `sub_refresh` 同步回传最新线程状态，且对话列表支持粘底自动滚动；新增 `Session.SubagentThreads()` 按创建时间稳定排序并仅在消息/状态变更时触发重绘。
- **子代理面板支持「子标签页 / 平铺」双视图切换**：标题栏新增图标化分段切换器（`PanelTop` 子标签页视图 / `LayoutGrid` 平铺网格视图）并记忆当前选择；子标签页视图提供横向子标签条与全高专注对话界面，平铺视图按窗口宽度自适应 `1 / 2 / 3` 列卡片并支持独立滚动、单卡刷新、切到子标签页或拆分为独立分屏。

---

### Downloads (English)
{{BETA_EN}}

- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows installer.
- **`gotta.exe`** — Portable standalone Windows executable.
- **`gotta-cli.exe`** — Standalone CLI binary.
- **`SHA256SUMS.txt`** — SHA-256 checksums for all Windows binaries.
- **`release-manifest.json`** — Version and channel manifest.

### What's New
- **Subagents panel auto-refresh**: `SubagentsBoardPane` and `SideThreadPane` now automatically fetch transcripts on open/spawn, poll every `2s` while running, and perform a final refresh on completion (pausing automatically when hidden or closed). Daemon proxy `sub_refresh` returns the updated thread immediately, transcript views auto-follow at the bottom unless scrolled up, and `Session.SubagentThreads()` preserves stable creation order with change-aware refresh notifications.
- **Sub-Tabs & Tiled Grid view modes**: Added an icon-first segmented view switcher (`PanelTop` sub-tabs / `LayoutGrid` tiled grid) in the subagents panel header remembered per workspace. Sub-tabs mode provides a horizontal sub-tab strip and full-height focused transcript/composer; tiled grid mode adapts across `1 / 2 / 3` responsive columns with per-card scroll, refresh, jump-to-tab, and split pop-out.

### SHA-256 校验和 / Checksums
```
{{CHECKSUMS}}
```
