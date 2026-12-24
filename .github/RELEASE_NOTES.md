## Gotta (`gotta-term`) v{{VERSION}}
{{BETA_ZH}}

### 下载选择
- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows 安装包。
- **`gotta.exe`** — 免安装便携版 Windows 可执行文件。
- **`gotta-cli.exe`** — 独立命令行工具。
- **`SHA256SUMS.txt`** — 全部 Windows 产物的 SHA-256 校验值。
- **`release-manifest.json`** — 版本与更新渠道清单。

### 本次更新
- **消除 `+` / 斜杠命令 / 恢复会话等弹窗菜单卡顿**：为本地 JSONL 会话扫描新增按 `(agent, path, mtime, size)` 的单文件解析缓存与 10s TTL 异步后台刷新缓存（stale-while-revalidate），彻底消除打开菜单及悬停/滚动时每帧同步遍历磁盘造成的卡顿；新增零分配 `Session.Meta()`、原子递增 `Session.Rev()` 与按版本复用的 `AgentSessionPane` 快照缓存，消除悬停重绘时的重复深拷贝；合并 `+` / 历史 / 新建会话菜单中的重复恢复列表查询，并将斜杠命令、mention 与模式描述统一截断为单行预览。
- **自动隐藏空的 AG-UI 共享状态入口**：右侧检查器标题栏仅在当前会话存在共享状态数据或已打开状态抽屉时显示共享状态图标，平时保持标题栏精简。

---

### Downloads (English)
{{BETA_EN}}

- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows installer.
- **`gotta.exe`** — Portable standalone Windows executable.
- **`gotta-cli.exe`** — Standalone CLI binary.
- **`SHA256SUMS.txt`** — SHA-256 checksums for all Windows binaries.
- **`release-manifest.json`** — Version and channel manifest.

### What's New
- **Eliminated `+` / slash-command / resume popover menu lag**: Added per-file `(agent, path, mtime, size)` parse caching and a non-blocking 10s TTL stale-while-revalidate background scan cache in `HistoryStore` (removing per-frame synchronous JSONL disk scans on menu hover/scroll), introduced zero-allocation `Session.Meta()` / `Session.Rev()` and revision-cached `AgentSessionPane` snapshots to avoid repeated deep clones on hover passes, deduplicated resume-session queries in composer/new-session menus, and truncated long command/mention/mode descriptions cleanly.
- **Auto-hide empty AG-UI Shared State icon**: The right inspector header now hides the Shared State (`Brain`) icon tab unless the focused session has shared state data or the drawer is already on that tab.

### SHA-256 校验和 / Checksums
```
{{CHECKSUMS}}
```
