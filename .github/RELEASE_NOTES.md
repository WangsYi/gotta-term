## Gotta (`gotta-term`) v{{VERSION}}
{{BETA_ZH}}

### 下载选择
- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows 安装包。
- **`gotta.exe`** — 免安装便携版 Windows 可执行文件。
- **`gotta-cli.exe`** — 独立命令行工具。
- **`SHA256SUMS.txt`** — 全部 Windows 产物的 SHA-256 校验值。
- **`release-manifest.json`** — 版本与更新渠道清单。

### 本次更新
- **独立可扩展 LSP 3.17 引擎（首批完整支持 C#、Python、Go、Rust）**：
  - 全新零 UI 依赖的 `internal/lsp/` 包：完整 JSON-RPC 2.0 传输、精确 UTF-16↔UTF-8 偏移换算、增量/全量文档同步、补全与代码片段、悬停提示、推/拉诊断、跳转定义/类型定义/实现、查找引用、跨文件重命名 `WorkspaceEdit`、Code Actions、格式化、Inlay Hints、文档/工作区符号、Signature Help、索引进度与崩溃自动重启。
  - 声明式语言注册表内置 **C#/.NET**（`csharp-ls` / Roslyn LS + `.sln`/`.slnx`/`.csproj` 自动识别 / `OmniSharp`）、**Python**（`basedpyright` / `pyright` / `pylsp` + `.venv`/conda 自动探测）、**Go**（`gopls` + `go.work`/`go.mod`）、**Rust**（`rust-analyzer` + Cargo `[workspace]` 根识别与 `rustup` shim 真实组件校验），并支持通过 `%APPDATA%\gotta\lsp.toml` 零代码扩展任意新语言。
- **LSP 一键安装与自动配置**：
  - 新增声明式多策略安装引擎与托管二进制目录 `%APPDATA%\gotta\lsp-bin\`（纯 Go 归档下载/解压，支持 `go install`、`uv tool` / `pip` / `npm`、`rustup` / GitHub Release、`dotnet tool` / 零 SDK 独立 `OmniSharp` 及自定义 `lsp.toml` 的 `install_cmd`）。
  - 设置 → 编辑器 → **语言服务器 (LSP)** 与编辑器底部 **LSP 状态胶囊** 均支持一键安装单个或全部缺失服务器、实时进度/日志、取消/重试，并在装完后自动接管当前已打开的文档，无需重启软件。
- **文档编辑器 IDE 级体验升级**：
  - 接入补全/片段/自动导入、悬停文档、波浪线诊断 + 滚动条标记、Inlay Hints、Signature Help 参数提示，新增顶部**面包屑导航**、可折叠底部 **问题 / 引用 / 大纲** 面板、内联跨文件重命名栏、Code Actions 与符号跳转浮层，以及底部可点击 LSP 状态胶囊与错误/警告计数器。
  - 补齐 `F1`–`F12` 功能键解析，内置 `F12` 跳转定义、`Shift+F12` 查找引用、`F2` 重命名、`Alt+Enter` Code Actions、`Shift+Alt+F` 格式化、`F8`/`Shift+F8` 诊断跳转与 `Ctrl+Shift+B` 运行任务等快捷键。
- **独立可扩展项目管理（C#/.NET、Python、Go、Rust）**：
  - 全新基于 `vfs.FS` 的 `internal/project/` 包，插件化分析器支持解析 C# `.sln`/`.slnx`/`.csproj`（子项目、目标框架、NuGet/项目引用与 `dotnet` 任务）、Python（`pyproject.toml`/虚拟环境/`pytest`/`ruff`）、Go（`go.work`/`go.mod`/`cmd/*`）、Rust（`Cargo.toml` workspace 成员与 `[[bin]]`），持久化项目注册表（`projects.json`）。
  - 右侧文件抽屉新增紧凑**项目条**（生态徽章、子项目/方案/虚拟环境切换下拉、一键运行构建/测试任务按钮、遵循 `.gitignore` 的内联**项目级全局搜索** `Aa`/`.*`/`ab`），并升级文件树右键完整安全 CRUD 与项目清单快捷运行。

---

### Downloads (English)
{{BETA_EN}}

- **`gotta-setup-{{VERSION}}-amd64.exe`** — Windows installer.
- **`gotta.exe`** — Portable standalone Windows executable.
- **`gotta-cli.exe`** — Standalone CLI binary.
- **`SHA256SUMS.txt`** — SHA-256 checksums for all Windows binaries.
- **`release-manifest.json`** — Version and channel manifest.

### What's New
- **Standalone, extensible LSP 3.17 engine (C#, Python, Go, Rust)**:
  - New UI-free `internal/lsp/` engine with JSON-RPC 2.0 transport, exact UTF-16↔UTF-8 byte offset mapping, incremental/full document sync, completions & snippets, hover, push + pull diagnostics, go-to definition/type/implementation, references, cross-file rename (`WorkspaceEdit`), code actions, formatting, inlay hints, document/workspace symbols, signature help, progress reporting, and crash auto-restart.
  - Built-in declarative providers for **C#/.NET** (`csharp-ls` / Roslyn LS with `.sln`/`.slnx`/`.csproj` notifications / `OmniSharp`), **Python** (`basedpyright` / `pyright` / `pylsp` + automatic `.venv`/conda detection), **Go** (`gopls` + `go.work`/`go.mod`), and **Rust** (`rust-analyzer` + Cargo `[workspace]` root detection & `rustup` shim verification), plus zero-code custom language extensibility via `%APPDATA%\gotta\lsp.toml`.
- **One-click LSP installation & auto-configuration**:
  - Declarative multi-strategy installer with managed `%APPDATA%\gotta\lsp-bin\` directory (pure-Go archive extraction, `go install`, `uv tool` / `pip` / `npm`, `rustup` / GitHub Releases, `dotnet tool` / zero-SDK standalone `OmniSharp`, and custom `install_cmd` in `lsp.toml`).
  - One-click install (single server or all missing) with live progress/logs, cancel/retry, and automatic post-install server attachment directly from **Settings → Editor → Language Servers** and the **Editor Footer LSP Status Pill**.
- **IDE-grade Document Editor upgrades**:
  - Wired native editor completions/snippets/auto-imports, hover tooltips, diagnostic squiggles & scrollbar ticks, inlay hints, signature help, top **Breadcrumb bar**, collapsible bottom **Problems / References / Outline** dock, inline cross-file Rename bar, Code Actions & Document Symbols popovers, and clickable footer LSP Status Pill + diagnostic counters.
  - Added `F1`–`F12` keymap parsing and default editor/project chords (`F12`, `Shift+F12`, `F2`, `Alt+Enter`, `Shift+Alt+F`, `F8`/`Shift+F8`, `Ctrl+Shift+B`).
- **Standalone, extensible Project Management (C#/.NET, Python, Go, Rust)**:
  - New `vfs.FS`-backed `internal/project/` engine with pluggable analyzers for C# (`.sln`/`.slnx`/`.csproj` sub-projects, TFMs, references & `dotnet` tasks), Python (`pyproject.toml`, venvs, `pytest`/`ruff`), Go (`go.work`/`go.mod`/`cmd/*`), and Rust (`Cargo.toml` workspace members & `[[bin]]`), backed by persistent `projects.json`.
  - Added a compact **Project Strip** in the Files drawer with ecosystem badge, solution/sub-project/env switcher, one-click Build/Test/Run task launcher, `.gitignore`-aware inline **Project-Wide Search** (`Aa`/`.*`/`ab`), and safe file/folder CRUD context menu actions.

### SHA-256 校验和 / Checksums
```
{{CHECKSUMS}}
```
