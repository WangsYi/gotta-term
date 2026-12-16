# 架构概览

**简体中文** · [English](architecture.en.md)

Gotta（`gotta-term`）是一个基于 MyGo 原生 UI 的跨平台终端：`main.go` 负责初始化窗口（或在传入 `--daemon` / CLI 子命令时进入守护进程或编程接口），`internal/workspace` 负责界面与交互，其下全部由纯 Go（`CGO_ENABLED=0`）模块组成。

## 核心模型

```
daemon (本机或远端 SSH) → sessions → tabs → panes (带 --label)
```

- **工作空间（Space）**：Workspace-First 分组（`local/main` 与用户自定义分组）。每个标签页持有二叉树状的分屏结构，叶子节点可以是持久守护进程终端、普通本地终端、代码编辑器或 SSH 会话。
- **窗格（Pane）**：分屏树的叶子节点，支持权重拖拽、字体/配色主题切换，以及将剪贴板图片或文件落盘到本机 `%TEMP%`、WSL `/tmp` 或远端 SSH `/tmp`。
- **持久化守护进程（`internal/daemon`）**：采用 Rex 风格客户端-服务端解耦架构，由后台 `gotta --daemon`（本机）或 `gotta-daemon`（远端 SSH）真实持有所有 PTY 子进程、256 KiB ANSI 重放环形缓冲、去 ANSI 转义文本屏缓冲（`ScreenBuffer`）、OSC 7501/7577 状态及 `--label` 标签索引。关闭 Gotta GUI 窗口仅断开 `AttachStream` 套接字，不会杀掉正在运行的终端与 Coding Agent；重新打开窗口或点击导航栏“后台会话”可无损接回。

## Agent 控制面与开放协议

- **可编程 CLI（`internal/cli` + `cmd/gotta-cli`）**：提供 `status`、`ls`/`ps`、`new`、`run`、`split`、`capture`、`wait`、`send`、`send-key`、`inspect`、`rename`、`kill`/`close`、`resume`、`agent`、`skill` 与 `server`（全量支持 `--json` 与 `-S <host>`）。当 CLI 执行 `--split` 或 `gotta split` 时会向守护进程发送 `ui.action` 事件，在线 GUI 窗口会实时拆分并挂载对应窗格。
- **环境变量注入**：守护进程启动的每个窗格都会自动注入 `GOTTA_PANE`、`GOTTA_SESSION`、`GOTTA_SERVER`、`GOTTA_HOST`、`GOTTA_PANE_LABEL` 与随机 `OSC7577_TOKEN`。
- **OSC 7501（Program Status Protocol）**：Coding Agent 通过 OSC 7501 上报实时状态（`idle / working / done / blocked / error`）；对于不主动发送 7501 的代理，由 `internal/agentrules` 读取终端屏幕规则作为兜底识别。
- **OSC 7577（Program Resume Protocol）**：终端程序使用 `OSC7577_TOKEN` 计算 `SHA-256(body + ":" + token)` 签名上报自身重启命令（`argv` + `cwd`）。守护进程严格校验时间窗口（≤60s）、参数格式与签名后持久化至 `resume.json`（不存储密钥），支持重连后手动或自动（`DaemonAutoResume`）拉起。
- **CLI Agent 启动器与技能安装（`internal/agentcli`）**：内置主流 Coding Agent 预设（Claude Code、Codex CLI、Gemini CLI、OpenCode、Pi、Aider），自动扫描可执行路径（含 Windows `.cmd`/`.bat`），并通过 `gotta skill setup` 一键写入 Gotta `SKILL.md`。

## 远端 SSH 守护进程与多路复用

- **`internal/sshconn`** 为每个 SSH 目标复用单条 `golang.org/x/crypto/ssh` 连接，同时承载交互式 Shell PTY、SFTP 文件访问、`Exec` 通道以及用于守护进程隧道的 `DialTCP`（`direct-tcpip`）。
- **`internal/daemon/remote.go`** 通过 `sshconn` 探测远端系统架构（`uname -s / -m`）与 `gotta-daemon --version`，按需自动上传并后台拉起静态纯 Go 二进制 `gotta-daemon`（支持 `linux/amd64` 与 `linux/arm64`），再经 `DialTCP` 透明打通控制 RPC、事件流与终端流。

## 线程模型

窗格、会话、标签树与守护进程 UI 快照仅在 UI 线程读取与修改；所有后台任务（守护进程事件监听、SSH 连接、Agent 扫描、Git 查询与文件监听）均通过 `Workspace.post` 或在 `View` 顶部排空的缓冲通道回传到 UI 线程。

## 持久化存储

- `workspace.json`：保存窗口、标签、分屏布局及可选的 `DaemonHost` / `DaemonPaneID` / `DaemonLabel` 绑定，重启窗口后自动尝试接回仍在后台运行的守护进程窗格。
- `settings.toml`：TOML 配置文件（包含 `[daemon]` 与 `[agent]` 配置项）。
- `daemon.json` 与 `resume.json`：位于守护进程状态目录（Windows 为 `%LOCALAPPDATA%\gotta\daemon`，Linux/macOS 为 `~/.local/state/gotta/daemon`，可通过 `GOTTA_DAEMON_STATE` 覆盖）。

## 目录结构

| 包路径 | 职责 |
| --- | --- |
| `internal/workspace` | 窗口、标签、分屏、空间、侧边导航树（含后台会话/远端守护进程/可恢复程序区）、Agent 启动弹窗、设置页、命令面板与文件/Git 面板。 |
| `internal/daemon` | Rex 风格持久化守护进程：PTY 托管、256 KiB 重放缓冲、`ScreenBuffer`、OSC 7501/7577 解析与签名校验、RPC/事件/二进制 Attach 服务与 SSH 隧道客户端。 |
| `internal/cli` | 可编程控制 CLI（`run`/`split`/`wait`/`capture`/`send`/`send-key`/`skill`/`agent`/`resume`/`server`）。 |
| `cmd/gotta-daemon` | 纯 Go 独立守护进程入口（本地及 Linux/macOS 远端主机复用）。 |
| `cmd/gotta-cli` | 独立控制台子系统 CLI 可执行文件，适合脚本与 Coding Agent 调用。 |
| `internal/agentcli` | 外部 Coding Agent 目录、安装检测、命令构建与 `SKILL.md` 安装管理。 |
| `internal/agentrules` | 内置 Agent 屏幕识别规则与匹配引擎。 |
| `internal/session` | 本地/流式会话管理、OSC 7501 状态读取、Shell Integration 与提示符锚点。 |
| `internal/termview` | 终端渲染、代码块与输入交互。 |
| `internal/pty` | 跨平台 PTY 封装（Windows ConPTY 与 Unix `/dev/ptmx`）。 |
| `internal/sshconn` | 共享 SSH 连接池（PTY、SFTP、`Exec`、`DialTCP`）。 |
| `internal/filetree`, `internal/editorpane` | 懒加载文件树、代码编辑器与大日志分页阅读器。 |
| `internal/vfs`, `internal/gitcmd` | 本机/WSL/SSHFS 虚拟文件系统与 Git 客户端。 |
| `internal/theme`, `internal/icons`, `internal/fonts`, `internal/i18n`, `internal/settings`, `internal/keymap`, `internal/shell`, `internal/sshconfig` | 主题、图标包、字体、国际化、配置存储、快捷键、Shell 集成脚本与 SSH 配置解析。 |
