## Gotta (`gotta-term`) v{{VERSION}}
{{BETA_ZH}}

### 下载选择
- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows 安装包。
- **`gotta.exe`** — 免安装便携版 Windows 可执行文件。
- **`gotta-cli.exe`** — 独立命令行工具。
- **`SHA256SUMS.txt`** — 全部 Windows 产物的 SHA-256 校验值。
- **`release-manifest.json`** — 版本与更新渠道清单。

### 本次更新
- **项目优先双栏新建会话重构**：全新双栏项目优先启动器（左侧实时搜索/切换已有项目与 `临时 ~/gotta-scratch`，支持 `↑`/`↓`/`Enter` 键盘流；右侧置顶终端、已安装代理、分屏/Worktree/设置图标开关及当前项目最近会话一键继续），新增内嵌「浏览文件夹」子模式并修复目录选择同步问题；统一侧栏/标签栏/项目行/代理区 `+` 入口（精简项目行 `+` 菜单并修复代理区 `+` 硬编码 `local` 的问题）。
- **获取并展示会话真实标题**：Codex（`thread/start`、`thread/resume`、`thread/name/updated`、`thread/read`、`thread/list` 及 `session_index.jsonl`）、Pi（`sessionName`、`session_info`、`set_session_name`）、Claude（`custom-title`、`summary`）、ACP（`session_info_update`）全链路获取真实会话标题并过滤 `# AGENTS.md instructions` 等注入前缀；通过 daemon `AgentInfo.Title` 透传到标签页、窗格标题栏、侧栏项目树与代理列表（通用代理名不再覆盖真实标题，显式重命名优先）。
- **修复 Codex Chat Resume 漏会话**：`thread/list` 显式传入 `"modelProviders": []`、全部交互 `sourceKinds`（`cli`/`vscode`/`exec`/`appServer`）、`sortKey: "updated_at"` 与当前目录分页查询（含 Windows 盘符大小写兼容及旧版降级），提高本地历史扫描上限（Codex 200 / Claude 100），修复 `+`/历史菜单先全局截断再按目录过滤的问题，并在会话就绪后自动预拉取远程历史会话。
- **修复 Markdown 链接误判为二进制打开**：修复 `editorpane.isBinary` 在 `8192` 字节处切分多字节 UTF-8（中文/Emoji）导致 `.md` 文件被误判为二进制的问题，以及 SSH 会话点击聊天文件链接时绑定对应主机 SSHFS 的回退逻辑。

---

### Downloads (English)
{{BETA_EN}}

- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows installer.
- **`gotta.exe`** — Portable standalone Windows executable.
- **`gotta-cli.exe`** — Standalone CLI binary.
- **`SHA256SUMS.txt`** — SHA-256 checksums for all Windows binaries.
- **`release-manifest.json`** — Version and channel manifest.

### What's New
- **Project-first 2-panel New Session launcher**: Redesigned New Session into a fast 2-panel project-first modal (left: instant project/machine search, `↑`/`↓`/`Enter` keyboard flow, and 1-click `Scratch ~/gotta-scratch`; right: Terminal pinned at top, installed agents with icon-only CLI buttons, split/worktree/settings toggles, and inline recent sessions to resume), plus an inline Folder Browser sub-mode fixing directory selection sync; unified all `+` entry points across titlebar, sidebar, project rows, machine groups, and the Agents panel (fixing hardcoded `local` launch).
- **Real session titles across agents**: Extracted authoritative titles from Codex (`thread/start`, `thread/resume`, `thread/name/updated`, `thread/read`, `thread/list`, `session_index.jsonl`), Pi (`sessionName`, `session_info`, `set_session_name`), Claude (`custom-title`, `summary`), and ACP (`session_info_update`) while stripping injected prefixes like `# AGENTS.md instructions`; propagated `AgentInfo.Title` through the daemon to tabs, pane headers, sidebar project tree, and the Agents list without generic agent names masking real titles.
- **Fixed Codex Chat Resume missing directory sessions**: Updated `thread/list` to explicitly send `"modelProviders": []`, all interactive `sourceKinds` (`cli`/`vscode`/`exec`/`appServer`), `sortKey: "updated_at"`, and paginated current-directory queries (with Windows drive-letter case variants and legacy fallback); raised local scanner caps (Codex 200 / Claude 100), fixed pre-truncation before CWD filtering in `+`/History menus, and prefetched remote sessions on session start.
- **Fixed `.md` links opening as binary**: Fixed `editorpane.isBinary` slicing mid-UTF-8 rune at `8192` bytes on Chinese/emoji Markdown files, and added SSHFS fallback resolution when clicking chat file links inside SSH sessions.

### SHA-256 校验和 / Checksums
```
{{CHECKSUMS}}
```
