# Gotta (`gotta-term`)

**简体中文** · [English](README.en.md) · [项目主页](https://wangsyi.github.io/gotta-term/) · [下载 Releases](https://github.com/WangsYi/gotta-term/releases)

一个基于 [MyGo](https://github.com/egoist/mygo) 原生 UI 框架开发的 Windows
终端模拟器：结合结构化命令块（Blocks）与原生 ConPTY 终端体验，提供多标签页、
自由分屏、按机器分组的工作空间（Spaces）、命令面板、设置页、内置文件树与代码编辑器、
Git 面板，以及可选的 [herdr](https://releases.herdr.dev)（`hc`）多机接入能力。

本项目以 [MIT 协议](LICENSE) 开源，当前处于 `0.1.x` 早期版本阶段。主要支持平台为
Windows 10/11，底层通过随应用附带的 Windows Terminal ConPTY（`conpty.dll` 与
`OpenConsole.exe`）驱动会话。

> **维护声明：** `gotta-term` 为**个人开源维护项目，不接受外部 Pull Request**。
> 欢迎在 MIT 协议允许范围内阅读源码、自行编译使用或 Fork 二次开发。详见
> [CONTRIBUTING.md](CONTRIBUTING.md)。

## 主要特性

- **命令块（Blocks）**：每条命令独立成块，支持输出捕获、退出码标记、书签、过滤与搜索；
  通过 PowerShell、bash、zsh 集成脚本与每次会话随机 nonce 精确识别命令边界。
- **完整终端与 TUI 兼容**：Bare / Raw 会话完整保留控制台行编辑、备用屏幕（alt-screen）、
  鼠标上报、括号粘贴（bracketed paste）与窗口尺寸变更，保证全屏 TUI 和各类 Agent CLI 正常运行。
- **标签页、分屏与空间（Spaces）**：支持任意树形分屏、跨标签/跨窗口拖拽窗格；
  窗格顶部居中悬浮条仅在鼠标移入窗格时显示轻量图标，悬浮后展开分屏/拖拽/菜单/关闭按钮，
  不遮挡 TUI 工具按钮。
- **侧边栏导航（Navigator）**：以 `机器 → 空间 → 标签页` 展示工作区与正在运行的编码 Agent
  （单行紧凑显示：Agent 专属单色图标 + 标题，图标与文字颜色随运行状态实时变化），并集成 Git 视图。
- **命令面板**（`Ctrl+Shift+P`）与 **设置页**（`Ctrl+,`）：内置纯色/渐变主题，
  兼容 Warp YAML 自定义主题、可自定义快捷键、UI 缩放及分屏分割线样式。
- **文件浏览器**（`Alt+1`）与 **代码编辑器**：支持 `.gitignore` 过滤、文件系统监听、
  多标签编辑、修改状态与保存，并兼容本地、WSL 及 SSHFS 远程目录。
- **Git 面板**（`Alt+2`）：支持变更暂存、提交、分支、Stash、提交图谱以及跟随当前焦点窗格。
- **WSL 与 SSH**：原生保留 WSL `//wsl.localhost/<distro>` 语义；SSH 会话调用系统
  `ssh.exe`，并复用 SSH / SSHFS 连接驱动远程文件浏览器与 Git 面板。
- **可选 `herdr`（`hc`）联动**：可连接本机、WSL 或远程 SSH 上的 `herdr-core`，
  双向同步空间、标签页、分屏与 Agent 状态；支持在设置页或 `herdr` 菜单中管理
  `herdr-core`（支持自动检测、系统环境变量 `PATH`、本地路径浏览选择，以及一键在线下载、SHA-256 校验与不停机安全更新）。
- **文件与图片粘贴**：支持将剪贴板文件或图片落地到对应会话文件系统（`%TEMP%\gotta`、
  WSL `/tmp` 或 SSH `/tmp`）并自动转为引用路径粘贴。
- **内置自动更新**：自动检查 GitHub Releases，基于 `SHA256SUMS.txt` 进行完整性校验，
  支持 NSIS 完整/独立安装包静默就地升级以及便携版 `gotta.exe` 自动替换重启。

## 环境要求

- Windows 10/11（`x64` 或 `arm64`）。
- Go `1.27.3` 及以上版本。
- 可选：`herdr` core（`hc`），用于启用 `hc` 多机协作与远端终端接管功能。

## 构建与运行

直接基于上游 [MyGo](https://github.com/egoist/mygo) 克隆并构建：

```sh
git clone https://github.com/WangsYi/gotta-term.git
cd gotta-term

go tool mygo dev .     # 热重载开发运行
go tool mygo build .   # 编译应用并生成安装包（输出至 build/dev/）
```

编译产物默认位于 `build/dev/windows-amd64/gotta.exe`（由 [`mygo.json`](mygo.json) 指定）。

运行测试与静态检查：

```sh
CGO_ENABLED=0 go test ./...
go vet ./...
go tool mygo vet .
```

打包发布版与集成 `hc` 的安装包（需提供或在线拉取 `hc.exe` 及 Linux `herdr-core`）：

```sh
sh scripts/build-release.sh
```

构建结果输出至 `build/release/`（包含 `gotta.exe`、独立 NSIS 安装包、`-with-hc` 安装包以及 `SHA256SUMS.txt`）。

通过 GitHub Actions 发布新版本（[`.github/workflows/release.yml`](.github/workflows/release.yml)）：
1. 修改 [`mygo.json`](mygo.json) 中的版本号（如 `0.1.6`）并推送至 `main`，工作流会自动构建全部 Windows 产物、生成/更新中英双语 Release Notes，并在完成后自动刷新 GitHub Pages 宣传页。
2. 也可以直接推送标签 `git tag v0.1.6 && git push origin v0.1.6`，或在 Actions 页面手动触发 `Release` 工作流强制重新打包并更新当前版本的资产与 Release Notes。

如需发布 [`site/`](site/) 宣传页，在仓库 **Settings → Pages → Source** 中选择 **GitHub Actions**，[`.github/workflows/pages.yml`](.github/workflows/pages.yml) 会在页面变更或每次 `Release` 成功后自动更新部署。

## 配置说明

所有用户配置均存放在 `%APPDATA%\gotta`：

| 文件 | 用途 |
| --- | --- |
| `settings.toml` | 应用配置（TOML 格式，可通过 `Ctrl+,` 设置界面修改）。 |
| `themes/*.yaml` | 自定义主题（兼容 Warp YAML 主题格式）。 |
| `workspace.json` | 窗口、标签页、分屏树、空间与连接源持久化状态。 |
| `herdr-connections.json` | 已保存的 `hc` 连接配置。 |
| `herdr-pane-names.json` | 自定义 `herdr` 窗格名称。 |

在 `[herdr]` 中可配置本地 `herdr-core`（`hc`）解析策略（亦可在 `Ctrl+, → 功能` 中直接浏览选择或下载更新）：

```toml
[herdr]
core_mode = "auto"          # "auto" | "system" | "managed" | "custom"
core_path = ""              # core_mode = "custom" 时指定本地 hc 可执行文件路径
```

可在 `[appearance.panes]` 中自定义分屏分割线：

```toml
[appearance.panes]
divider_color = "#ff8800"   # 十六进制颜色，留空使用主题默认颜色
divider_width = 4           # 1–8 DIP（默认 1）
```

除非显式设置，否则开发调试环境变量（如 `GOTTA_RAW`、`GOTTA_DEBUG` 等）默认均处于关闭状态。可通过 `settings.toml` 中的 `[general] auto_check_updates = true/false` 或命令面板/设置页面开关启动自动更新检查（调试时设置 `GOTTA_NO_AUTO_UPDATE=1` 可临时禁用后台检查）。

## 默认快捷键

| 快捷键 | 功能 |
| --- | --- |
| `Ctrl+Shift+T` | 新建标签页 |
| `Ctrl+1` … `Ctrl+9` | 切换至第 1–9 个标签页（`Ctrl+9` 为最后一个标签页） |
| `Ctrl+Shift+D` / `Ctrl+Shift+E` | 向右分屏 / 向下分屏 |
| `Ctrl+Alt+←↑↓→` | 切换焦点窗格 |
| `Ctrl+Shift+W` | 关闭当前窗格 |
| `Ctrl+Shift+P` | 打开命令面板 |
| `Ctrl+,` | 打开设置 |
| `Alt+1` / `Alt+2` | 切换文件浏览器 / Git 面板 |
| `Ctrl+Shift+O` | 快速打开文件 |
| `Ctrl+Shift+N` | 新建窗口 |

所有快捷键均可在设置页面中重新绑定。

## 代码结构

| 路径 | 职责说明 |
| --- | --- |
| `main.go` | 应用入口、窗口创建、启动与工作区恢复。 |
| `internal/workspace` | 标签页、分屏树、空间管理、侧边栏导航、命令面板、设置页、文件树与 Git 面板。 |
| `internal/session` | 会话与 ConPTY 生命周期管理、命令块模型、Shell 集成。 |
| `internal/termview` | 终端窗格渲染、选区与搜索、命令输入编辑器及剪贴板粘贴处理。 |
| `internal/pty` | ConPTY 封装及附带的 Windows Terminal 组件（`conpty.dll`、`OpenConsole.exe`）。 |
| `internal/hc` | `herdr-core` 客户端通信封装。 |
| `internal/herdr` | 基于 SSH CLI 的旧版 `herdr` 桥接。 |
| `internal/agentrules` | 内置 Agent 检测规则库与屏幕状态匹配引擎。 |
| `internal/sshconn` | 原生 SSH 连接池与多路复用通道实现。 |
| `internal/filetree`, `internal/editorpane`, `internal/vfs` | 懒加载文件树、代码/日志编辑器以及本地/WSL/SSHFS 虚拟文件系统。 |
| `internal/gitcmd` | 本地与远程 SSH Git 命令封装与结果解析。 |
| `internal/theme`, `internal/icons`, `internal/fonts`, `internal/i18n` | 内置及自定义 YAML 主题、SVG 图标集、Hack / GottaSymbols 字体与中英文国际化。 |
| `internal/settings`, `internal/keymap`, `internal/history`, `internal/complete` | 配置存储、快捷键映射、历史记录及补全。 |
| `internal/shell`, `internal/sshconfig` | PowerShell/bash/zsh 集成脚本与 `~/.ssh/config` 解析。 |
| `scripts/`, `build/` | 规则刷新脚本、NSIS 安装器扩展及发布打包脚本。 |
| `site/` | 中英文宣传首页（由 GitHub Pages 自动部署）。 |
| `.github/` | CI / Release / GitHub Pages 工作流与 Issue/PR 模板。 |
| [`docs/architecture.md`](docs/architecture.md) | 架构说明文档（英文版见 [`docs/architecture.en.md`](docs/architecture.en.md)）。 |

## 维护与贡献政策

本项目作为**个人维护的开源项目**发布，**不接受任何 Pull Request**。如你需要定制功能，
欢迎依据 [MIT 协议](LICENSE) 自由 Fork。详见 [`CONTRIBUTING.md`](CONTRIBUTING.md)。

## 开源协议与第三方声明

本项目采用 [MIT License](LICENSE) 开源。内置第三方组件与依赖库保留各自原有协议，完整清单见
[`THIRD-PARTY-NOTICES.md`](THIRD-PARTY-NOTICES.md)：

- [MyGo](https://github.com/egoist/mygo) — MIT
- Windows Terminal ConPTY（`conpty.dll`, `OpenConsole.exe`）— MIT（[`internal/pty/conpty/LICENSE-WINDOWS-TERMINAL`](internal/pty/conpty/LICENSE-WINDOWS-TERMINAL)）
- [Hack](https://github.com/source-foundry/Hack) 字体 — MIT / Bitstream Vera（[`internal/fonts/LICENSE.md`](internal/fonts/LICENSE.md)）
- Gotta Symbols（Cascadia Code 子集 + Nerd Fonts 符号）— SIL OFL 1.1 / MIT（[`internal/fonts/LICENSE-SYMBOLS.md`](internal/fonts/LICENSE-SYMBOLS.md)）
- [Lucide](https://lucide.dev) 图标 — ISC；[Simple Icons](https://simpleicons.org) — CC0（[`internal/icons/LICENSE.md`](internal/icons/LICENSE.md)）
- [Ghostty](https://github.com/ghostty-org/ghostty)（`libghostty-vt`）— MIT
- `herdr` core（`hc`、`herdr-core`）— Apache-2.0（仅在构建 `-with-hc` 安装包时拉取并随包附带，未提交至本代码库）
