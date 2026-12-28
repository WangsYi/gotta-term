## Gotta (`gotta-term`) v{{VERSION}}
{{BETA_ZH}}

### 下载选择
- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows 安装包。
- **`gotta.exe`** — 免安装便携版 Windows 可执行文件。
- **`gotta-cli.exe`** — 独立命令行工具。
- **`SHA256SUMS.txt`** — 全部 Windows 产物的 SHA-256 校验值。
- **`release-manifest.json`** — 版本与更新渠道清单。

### 本次更新
- **修复输入框下方模型名误显示为会话名称的问题**：
  - 当 `snap.Usage.Model` 尚未返回时，不再回退到会话标题 `p.Title()`，改为按 `shortModelLabel(snap.Usage.Model, snap.AvailableModels)` → `snap.AvailableModels[0].DisplayName()` → `p.agentDisplayName()` 的优先级展示。
- **底部状态栏新增当前工作区 Git 分支显示**：
  - 新增轻量 `gitcmd.Client.CurrentBranch`（`git rev-parse --abbrev-ref HEAD`，游离 `HEAD` 回退短 SHA）及按 `(targetID, dir)` 异步 TTL 缓存的 `cachedGitBranchFor`（支持本机 / WSL / SSH，不阻塞 UI 线程，优先复用已绑定的 Git 面板实时分支）。
  - 在会话底部状态栏目录路径右侧展示可点击的分支徽章，点击即可打开该工作区的 Git 面板。

---

### Downloads (English)
{{BETA_EN}}

- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows installer.
- **`gotta.exe`** — Portable standalone Windows executable.
- **`gotta-cli.exe`** — Standalone CLI binary.
- **`SHA256SUMS.txt`** — SHA-256 checksums for all Windows binaries.
- **`release-manifest.json`** — Version and channel manifest.

### What's New
- **Fixed composer model pill showing the session title**:
  - When `snap.Usage.Model` is empty, the composer model pill now falls back to `snap.AvailableModels[0].DisplayName()` and then `p.agentDisplayName()` instead of `p.Title()`.
- **Added current Git branch badge to the session status bar**:
  - Added lightweight `gitcmd.Client.CurrentBranch` (`rev-parse --abbrev-ref HEAD` with detached short-SHA fallback) and an async TTL-cached `cachedGitBranchFor` resolver across Local, WSL, and SSH (reusing live Git panel state when bound to the same workspace).
  - Rendered a clickable branch pill beside the workspace path in `AgentSessionPane`'s bottom status strip that opens the Git inspector drawer.

### SHA-256 校验和 / Checksums
```
{{CHECKSUMS}}
```
